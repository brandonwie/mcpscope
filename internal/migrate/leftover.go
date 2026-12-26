package migrate

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
)

// A command can be stopped while it writes a backup, or while it deletes one. Then the folder of the backup has no
// receipt, so it is in no list, although it can have copies of config files with keys in them. While a change is at work
// it holds a lock on this folder, and a command that is gone holds none.

// holdBundle takes the lock on the folder of a new backup. The change keeps it until it calls done.
func holdBundle(dir string) (done func()) {
	folder, err := os.Open(dir)
	if err != nil {
		return func() {}
	}
	_ = syscall.Flock(int(folder.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) // on a disk without locks, dropLeftovers gets none either
	return func() { _ = folder.Close() }
}

// bundleName is the form of newBackupID. Somebody can keep a folder of his own beside the backups.
var bundleName = regexp.MustCompile(`^\d{8}-\d{6}-[A-Za-z0-9_-]*-[0-9a-f]{8}$`)

// IsLeftover reports whether a command that was stopped left the folder of a backup without a receipt.
func IsLeftover(stateDir, id string) bool {
	dir := filepath.Join(backupsRoot(stateDir), id)
	if !bundleName.MatchString(id) {
		return false
	}
	if _, err := os.Lstat(filepath.Join(dir, "receipt.json")); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	folder, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer folder.Close()
	return syscall.Flock(int(folder.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil // else its change is still at work
}

// dropLeftovers deletes these folders. No report ever named them, and before the receipt of a backup is there, its
// change does nothing.
func dropLeftovers(stateDir string) (gone []string, err error) {
	entries, _ := os.ReadDir(backupsRoot(stateDir))
	for _, folder := range entries {
		id := folder.Name()
		if !folder.IsDir() || !IsLeftover(stateDir, id) {
			continue
		}
		if stays := deleteBundle(filepath.Join(backupsRoot(stateDir), id)); stays != nil {
			err = errors.Join(err, stays)
		} else {
			gone = append(gone, id)
		}
	}
	return gone, err
}
