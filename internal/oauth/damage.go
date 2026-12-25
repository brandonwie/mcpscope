package oauth

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/words"
)

// Damage tells a person why the key store cannot be used, and the way out. It is also the error of a Store, so
// every command, the service and its log say the same.
type Damage struct {
	Err               error // nil when the store is fine, or when there is none yet
	Why, Way, Command string
}

func (d Damage) Error() string { return d.Why + ". " + d.Way + ": " + d.Command }
func (d Damage) Unwrap() error { return d.Err }

// FindDamage tries to open the key store of a state folder. The service does not start when that fails. It
// makes no folders.
func FindDamage(stateDir string) (d Damage) {
	if stateDir == "" {
		stateDir = manifest.DefaultStateDir()
	}
	if _, _, there := findStore(stateDir); there {
		_, err := NewStore(stateDir)
		errors.As(err, &d)
	}
	return d
}

// findStore returns the folder of the key store, and what a person can move away to start a new one. An old
// version had the store beside everything else, so there it is only the file.
func findStore(stateDir string) (dir, away string, there bool) {
	dir = manifest.VaultDir(stateDir)
	if _, err := os.Lstat(filepath.Join(dir, "tokens.enc")); !errors.Is(err, os.ErrNotExist) {
		return dir, dir, true
	}
	if old := filepath.Join(stateDir, "tokens.enc"); exists(old) {
		return stateDir, old, true
	}
	return dir, dir, false
}

// damage gives the error of a store that nobody can open the words for a person.
func (s *Store) damage(err error) error {
	switch {
	case err == nil, errors.As(err, new(Damage)): // it has them already
		return err
	case errors.Is(err, syscall.EMFILE), errors.Is(err, syscall.ENFILE): // a busy service; the store itself can be good
		return err
	}
	return unreadable(s.dir, s.away, err)
}

func unreadable(dir, away string, err error) Damage {
	if errors.Is(err, os.ErrPermission) {
		return Damage{err, "MCPScope may not read its key store in " + words.Path(dir),
			"Give your user the right to do that, and then restart the service", "chmod -R u+rwX " + words.ShellPath(dir)}
	}
	saved := away + "-damaged"
	for n := 2; exists(saved); n++ {
		saved = fmt.Sprintf("%s-damaged-%d", away, n)
	}
	return Damage{err, "The key store in " + words.Path(dir) + " is damaged, or the key beside it is another one",
		"Put back a copy of it if you have one. If not, move it away, restart the service, and sign in to your servers again",
		"mv " + words.ShellPath(away) + " " + words.ShellPath(saved)}
}

// unwritable does the same for a store that nobody may change. The service works without that right, but it can
// save nothing.
func unwritable(dir string, err error) error {
	if !errors.Is(err, os.ErrPermission) {
		return err
	}
	return Damage{err, "MCPScope may not write into its key store in " + words.Path(dir),
		"Give your user the right to do that", "chmod -R u+rwX " + words.ShellPath(dir)}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
