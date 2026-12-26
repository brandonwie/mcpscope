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
// whether somebody still needs one: see OnlyCopies.
func DeleteBackups(stateDir string, ids []string) (deleted []string, err error) {
	if stateDir == "" {
		stateDir = manifest.DefaultStateDir()
	}
	deleted = []string{}
	leftovers, stay := dropLeftovers(stateDir)
	defer func() { err = errors.Join(err, stay) }()
	records := map[string]*BackupRecord{}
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
		records[id] = rec
		if m := rec.item("manifest"); m != nil {
			locks[id] = m.OriginalPath
		}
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
			if err := rememberMove(stateDir, records[id]); err != nil {
				return err
			}
			return deleteBundle(filepath.Join(backupsRoot(stateDir), id))
		}
		if _, gone := os.Stat(filepath.Dir(locks[id])); locks[id] == "" || gone != nil { // to lock creates the folder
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
