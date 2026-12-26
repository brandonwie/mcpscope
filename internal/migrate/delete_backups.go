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
			if len(check) > 0 {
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
	// A restore completes its own receipt before the last write to the key store. Until the original is
	// marked restored, keep both the means to retry and the record that tells cleanup about the retry.
	for _, undo := range list {
		if undo.RestoreOf == "" || undo.RestoredAt != "" {
			continue
		}
		i := slices.IndexFunc(list, func(b BackupRecord) bool { return b.ID == undo.RestoreOf })
		if i < 0 || list[i].RestoredAt != "" {
			continue
		}
		first := list[i]
		why := "the original files (the restore did not finish)"
		if first.KeysRel != "" {
			why = "the saved key for " + first.Server + " (the restore did not finish)"
		} else if undo.Finished() {
			continue
		}
		only[first.ID] = append(only[first.ID], why)
		only[undo.ID] = append(only[undo.ID], "the record of the unfinished restore of "+first.ID)
	}
	return only, err
}

// onlyCopies checks the saved entries themselves. A receipt can omit what was removed, a restore can skip
// a file, and a later edit can take away an entry that the change left alone.
func (rec *BackupRecord) onlyCopies(stateDir string) (only []loss) {
	r := restoration{rec: rec, bundle: filepath.Join(backupsRoot(stateDir), rec.ID), state: stateDir}
	for i := range rec.Items {
		item := &rec.Items[i]
		if item.target().EntryType == "absent" {
			continue
		}
		if item.target().EntryType != "file" {
			took, others, err := r.lost(item)
			if err != nil {
				only = append(only, unchecked(item.OriginalPath))
				continue
			}
			if !rec.Finished() {
				took = append(took, others...)
			}
			for _, name := range took {
				only = append(only, loss{name: name})
			}
			continue
		}
		if item.Kind != "repo_stub" && item.Kind != "global_config" && item.Kind != lostServers && item.Kind != "legacy" {
			continue
		}
		if item.Kind == "repo_stub" && !item.isConfig() {
			continue // the plugin's own description is not a list of servers
		}
		missing, err := r.missingEntries(item)
		if err != nil {
			only = append(only, unchecked(item.OriginalPath))
			continue
		}
		for _, e := range missing {
			only = append(only, serverLoss(item.OriginalPath, e))
		}
	}
	return only
}

// missingEntries proves that the current file still has each original entry. A different entry under
// the same name cannot replace the saved one. Entries written by MCPScope itself need no protection.
func (r *restoration) missingEntries(item *BackedUpItem) ([]EntryRef, error) {
	saved, err := item.content(r.bundle)
	if err != nil {
		return nil, err
	}
	before, err := parseGlobal(item.OriginalPath, saved)
	if err != nil {
		return nil, err
	}
	var mine []EntryRef
	for _, e := range before.entries() {
		ours, known := false, false
		for _, note := range r.rec.Items {
			if note.Kind != "receipt" {
				continue
			}
			text, err := note.content(r.bundle)
			if err != nil {
				return nil, err
			}
			if found, same := renderer.SavedServer(text, item.OriginalPath, e.folder(), e.Name, e.text); found {
				known = true
				if same {
					ours = true
					break
				}
			}
		}
		if !ours && (known || !e.server().AlreadyBrokered) {
			mine = append(mine, e.EntryRef)
		}
	}
	if len(mine) == 0 {
		return nil, nil
	}
	text, err := readFile(item.OriginalPath)
	if err != nil {
		return nil, err
	}
	g, err := parseGlobal(item.OriginalPath, text)
	if err != nil {
		return nil, err
	}
	now := g.byKey()
	return slices.DeleteFunc(mine, func(e EntryRef) bool { return now[e.key()].is(e) }), nil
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
