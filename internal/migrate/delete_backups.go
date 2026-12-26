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
// them first, so that a mistyped ID deletes nothing.
func DeleteBackups(stateDir string, ids []string) (deleted []string, err error) {
	if stateDir == "" {
		stateDir = manifest.DefaultStateDir()
	}
	deleted = []string{}
	records := map[string]*BackupRecord{}
	locks := map[string]string{} // the settings that a restore of the backup would lock
	for _, id := range ids {
		rec, err := readReceipt(stateDir, id)
		if err == nil && rec.ID != id { // so that no strange name can mean another folder
			err = fmt.Errorf("the backup in %s calls itself %q", id, rec.ID)
		}
		if err != nil {
			return deleted, err
		}
		records[id] = rec
		locks[id] = rec.lock()
	}
	for _, id := range ids {
		if slices.Contains(deleted, id) { // named twice
			continue
		}
		remove := func() error {
			bundle := filepath.Join(backupsRoot(stateDir), id)
			if openNote(filepath.Join(bundle, notesFile)) != nil { // without it, nobody finds what this change left: see stoppedIn
				renderer.RemoveTemps(renderer.Options{StateDir: stateDir})
			}
			if err := rememberMove(stateDir, records[id]); err != nil {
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

// OnlyCopies says by the ID of a backup what the owner has nowhere else: what MCPScope replaced, and what Git took. When
// two backups have it, the newer one counts. Who deletes old backups does not know that, so it has to stay.
func OnlyCopies(stateDir string) (only map[string][]string, err error) {
	if stateDir == "" {
		stateDir = manifest.DefaultStateDir()
	}
	list, err := ListBackups(stateDir)
	only, seen := map[string][]string{}, map[string]bool{}
	add := func(id, name string) {
		if !seen[name] {
			seen[name], only[id] = true, append(only[id], name)
		}
	}
	for _, rec := range list {
		if rec.RestoredAt != "" && rec.Finished() && !rec.Ahead {
			continue
		}
		if rec.Kind == "lost" {
			for _, f := range rec.stillLost() {
				for _, server := range f.Servers {
					add(rec.ID, "the server "+server+" in "+renderer.Tilde(f.Path))
				}
			}
			continue
		}
		r, err := newRestoration(stateDir, rec.ID)
		if err != nil {
			continue // it is about the folders of version 0.2
		}
		for i := range r.rec.Items {
			if item := &r.rec.Items[i]; item.lostSome() || !rec.Finished() {
				took, others, _ := r.lost(item) // a restore says it when nobody can read the copy
				if !rec.Finished() {            // it does not bring these back, and it says where they are: see nameGone
					took = append(took, others...)
				}
				for _, name := range took {
					add(rec.ID, name)
				}
			}
		}
	}
	return only, err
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

// dropRolledBack ends a change that failed and that went back completely. Its backup would say for
// ever that a change did not finish, although there is nothing to restore.
func dropRolledBack(stateDir, id string, cause error) error {
	return errors.Join(fmt.Errorf("nothing was changed, because the change failed and was rolled back: %w", cause),
		deleteBundle(filepath.Join(backupsRoot(stateDir), id)))
}
