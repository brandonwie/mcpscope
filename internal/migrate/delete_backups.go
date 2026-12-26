package migrate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// DeleteBackups deletes backups for good, and returns the ones that are gone. It looks at all of
// them first, so that a mistyped ID deletes nothing. What a command that was stopped left goes away too. It does not ask
// whether somebody still needs one unless the caller gives it a check for what the backup alone has.
func DeleteBackups(stateDir string, ids []string, check ...func(id string, only []string) error) (deleted []string, err error) {
	if stateDir == "" {
		stateDir = manifest.DefaultStateDir()
	}
	deleted = []string{}
	leftovers, stay := dropLeftovers(stateDir)
	defer func() { err = errors.Join(err, stay) }()
	locks := map[string]string{} // the settings that a restore of the backup would lock
	for _, id := range ids {
		if slices.Contains(leftovers, id) {
			continue
		}
		rec, err := readReceipt(stateDir, id)
		if err == nil && rec.ID != id { // so that no strange name can mean another folder
			err = fmt.Errorf("the backup in %s calls itself %q", id, rec.ID)
		}
		if err != nil {
			return deleted, err
		}
		locks[id] = rec.lock()
	}
	for _, id := range ids {
		if slices.Contains(deleted, id) { // named twice
			continue
		}
		if slices.Contains(leftovers, id) {
			deleted = append(deleted, id)
			continue
		}
		remove := func() error {
			// A change can have taken the last copy out of a file while we waited for the lock.
			rec, err := readReceipt(stateDir, id)
			if err != nil {
				return err
			}
			if rec.ID != id || rec.lock() != locks[id] {
				return errors.New("the backup changed while MCPScope waited. Check it with: mcpscope backups")
			}
			if len(check) > 0 && len(rec.onlyCopies(stateDir)) > 0 {
				// A newer backup can hold the same entry. Keep the same one as the list does.
				only, err := OnlyCopies(stateDir)
				if err != nil {
					return err
				}
				for _, ask := range check {
					if err := ask(id, only[id]); err != nil {
						return err
					}
				}
			}
			bundle := filepath.Join(backupsRoot(stateDir), id)
			if openNote(filepath.Join(bundle, notesFile)) != nil { // without it, nobody finds what this change left: see stoppedIn
				renderer.RemoveTemps(renderer.Options{StateDir: stateDir})
			}
			if err := rememberMove(stateDir, rec); err != nil {
				return err
			}
			return deleteBundle(bundle)
		}
		if _, gone := os.Stat(filepath.Dir(locks[id])); gone != nil { // to lock creates the folder
			err = remove()
		} else { // so that no restore reads the backup now
			err = manifest.WithLock(locks[id], remove)
		}
		if err != nil {
			return deleted, fmt.Errorf("cannot delete the backup %s: %w", id, err)
		}
		deleted = append(deleted, id)
	}
	return deleted, nil
}

// Two entries of the same name in the same file can belong to different projects, or have different settings.
// Only an identical saved entry can stand in for another copy. Nothing stands in for an unreadable one.
type copyKey struct{ path, entry, digest string }

type loss struct {
	name string
	key  copyKey
}

type losses []loss

func (l losses) names() (names []string) {
	for _, what := range l {
		names = append(names, what.name)
	}
	return names
}

func serverLoss(path string, e EntryRef) loss {
	what := loss{name: "the server " + e.Name + " in " + renderer.Tilde(path)}
	if folder := e.folder(); folder != "" {
		what.name += " for " + renderer.Tilde(folder)
	}
	what.key = copyKey{path, e.key(), e.SHA256}
	return what
}

func unchecked(path string) loss {
	return loss{name: "the saved entries in " + renderer.Tilde(path) + " (MCPScope cannot check this file now)"}
}

// OnlyCopies says by the ID of a backup what the owner has nowhere else: what MCPScope replaced, and what Git took. When
// two backups have it, the newer one counts. Who deletes old backups does not know that, so it has to stay.
func OnlyCopies(stateDir string) (only map[string][]string, err error) {
	if stateDir == "" {
		stateDir = manifest.DefaultStateDir()
	}
	list, err := ListBackups(stateDir)
	only, seen := map[string][]string{}, map[copyKey]bool{}
	for i := range list {
		rec := &list[i]
		for _, what := range rec.onlyCopies(stateDir) {
			if what.key.digest == "" || !seen[what.key] {
				seen[what.key] = true
				only[rec.ID] = append(only[rec.ID], what.name)
			}
		}
	}
	return only, err
}

func (rec *BackupRecord) onlyCopies(stateDir string) (only losses) {
	switch {
	case rec.RestoredAt != "" && rec.Finished() && !rec.Ahead:
	case rec.Kind == "lost":
		for _, item := range rec.Items {
			missing, err := item.stillMissing()
			if err != nil && len(missing) > 0 {
				only = append(only, unchecked(item.OriginalPath))
				continue
			}
			for _, e := range missing {
				only = append(only, serverLoss(item.OriginalPath, e))
			}
		}
	case !rec.Finished() && rec.canTell():
		s, err := lookAt(stateDir, rec, nil)
		only = slices.Concat(s.gone, s.away)
		if err != nil {
			only = append(only, loss{name: "something that MCPScope cannot check now"})
		}
	default:
		r, err := newRestoration(stateDir, rec.ID)
		if err != nil {
			return nil // a backup of the folders of version 0.2
		}
		for i := range r.rec.Items {
			if item := &r.rec.Items[i]; item.lostSome() || !rec.Finished() {
				took, others, err := r.lost(item)
				if err != nil {
					only = append(only, unchecked(item.OriginalPath))
					continue
				}
				only = append(only, took...)
				// A completed 0.3 import or connect did not record which global entries it took.
				if !rec.Finished() || item.Kind == "global_config" && item.AfterSHA256 == "" {
					only = append(only, others...)
				}
			}
		}
	}
	return only
}

// deleteBundle deletes the folder of a backup. The receipt goes first: without it, a backup that
// is deleted only in part is not in the list any more.
func deleteBundle(dir string) error {
	if err := os.Remove(filepath.Join(dir, "receipt.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	err := os.RemoveAll(dir)
	if err == nil {
		return nil
	}
	var inside *fs.PathError // it names one of the files, and a person needs only the folder
	if errors.As(err, &inside) {
		err = inside.Err
	}
	return fmt.Errorf("some files of the backup are still in %s (%w). Delete them by hand", renderer.Tilde(dir), err)
}

// BackupSize returns how many bytes a backup takes. What it cannot read does not count.
func BackupSize(stateDir, id string) (bytes int64) {
	_ = filepath.WalkDir(filepath.Join(backupsRoot(stateDir), id), func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			bytes += info.Size()
		}
		return nil
	})
	return bytes
}

const rolledBack = "nothing was changed, because the change failed and was rolled back: "

// dropRolledBack ends a change that failed and that went back completely. Its backup would say for
// ever that a change did not finish, although there is nothing to restore.
func dropRolledBack(stateDir, id string, cause error) error {
	return errors.Join(fmt.Errorf(rolledBack+"%w", cause),
		deleteBundle(filepath.Join(backupsRoot(stateDir), id)))
}
