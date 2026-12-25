package oauth

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/words"
)

// Damage tells a person why the key store cannot be used, and the way out. It is also the error of a Store, so
// every command, the service and its log say the same.
type Damage struct {
	Err               error // nil when the store is fine, or when there is none yet
	Why, Way, Command string
	Hidden            bool // something keeps only this program away, such as a sandbox, so the service can be fine
}

// The first words about a store that does not open. Repaired finds them in the log of the service.
const (
	isDamaged  = "The key store in "
	mayNotRead = "MCPScope may not read its key store in "
	isAway     = "MCPScope cannot find its key store: "
)

func (d Damage) Error() string { return d.Why + ". " + d.Way + ": " + d.Command }
func (d Damage) Unwrap() error { return d.Err }

// FindDamage tries to open the key store of a state folder. The service does not start when that fails. It
// makes no folders.
func FindDamage(stateDir string) (d Damage) {
	if HasStore(stateDir) {
		_, err := NewStore(stateDir)
		errors.As(err, &d)
	}
	return d
}

// CannotSave says why nothing can be saved in a key store that opens. The service works without that, but what it
// renews is lost when it ends. This only looks: it makes no file and waits for no lock.
func CannotSave(stateDir string) (d Damage) {
	dir, _, _ := findStore(stateDir)
	if !exists(dir) {
		return d
	}
	s, err := NewStore(stateDir)
	if err == nil {
		err = s.checkKey()
	}
	if err == nil {
		err = unwritable(dir, syscall.Access(dir, 2|1)) // to write into the folder, and to go into it
	}
	if lock := filepath.Join(dir, "vault.lock"); err == nil && exists(lock) {
		err = unwritable(dir, syscall.Access(lock, 4|2)) // to read and to write
	}
	errors.As(err, &d)
	return d
}

// Repaired reports that text is the error of a key store that opens now. The log of the service ends with it until the
// next start.
func Repaired(text string) bool {
	return slices.ContainsFunc([]string{isDamaged, mayNotRead, isAway}, func(first string) bool { return strings.HasPrefix(text, first) }) &&
		FindDamage("").Err == nil
}

// HasStore reports whether there is a key store. To open one that is not there creates its folder.
func HasStore(stateDir string) bool {
	_, _, there := findStore(stateDir)
	return there
}

// findStore returns the folder of the key store, and what a person can move away to start a new one. An old
// version had the store beside everything else, so there it is only the file. A store on a disk that is away is
// there too.
func findStore(stateDir string) (dir, away string, there bool) {
	if stateDir == "" {
		stateDir = manifest.DefaultStateDir()
	}
	dir = manifest.VaultDir(stateDir)
	file := filepath.Join(dir, "tokens.enc")
	if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) || gone(file).Err != nil {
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
	away := s.away
	if !exists(away) { // an old version, and only the key is left of its store
		away = s.keyPath
	}
	return unreadable(s.dir, away, err)
}

func unreadable(dir, away string, err error) Damage {
	if d := gone(filepath.Join(dir, "vault.key")); d.Err != nil {
		return d
	}
	if errors.Is(err, os.ErrPermission) {
		return forbidden(dir, err, mayNotRead, "Give your user the right to do that, and then restart the service")
	}
	saved := away + "-damaged"
	for n := 2; exists(saved); n++ {
		saved = fmt.Sprintf("%s-damaged-%d", away, n)
	}
	return Damage{Err: err, Why: isDamaged + words.Path(dir) + " is damaged, or the key beside it is another one",
		Way:     "Put back a copy of it if you have one. If not, move it away, restart the service, and sign in to your servers again",
		Command: "mv " + words.ShellPath(away) + " " + words.ShellPath(saved)}
}

// unwritable does the same for a store that nobody may change. The service works without that right, but it can
// save nothing.
func unwritable(dir string, err error) error {
	if d := gone(dir); d.Err != nil {
		return d
	}
	if !errors.Is(err, os.ErrPermission) {
		return err
	}
	return forbidden(dir, err, "MCPScope may not write into its key store in ", "Give your user the right to do that")
}

// gone finds a link on the way to path that leads nowhere, such as to a disk that is not connected. To the system that
// is a file that does not exist, and it would look like a computer without a key store.
func gone(path string) (d Damage) {
	for !exists(path) && path != filepath.Dir(path) {
		path = filepath.Dir(path)
	}
	place, err := os.Readlink(path)
	if err != nil {
		return d
	}
	if !filepath.IsAbs(place) {
		place = filepath.Join(filepath.Dir(path), place)
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		d = Damage{Err: err, Why: isAway + words.Path(path) + " is a link to " + words.Path(place) + ", and nothing is there now",
			Way: "Connect the disk that it is on, or put it back. Then look again", Command: "mcpscope status"}
	}
	return d
}

// forbidden says how a user gets the right that is missing. With EPERM, or when none is missing, something else keeps
// this program away. The store can be fine then, so nobody should move it or change its rights.
func forbidden(dir string, err error, why, way string) Damage {
	command := ""
	if errors.Is(err, syscall.EACCES) {
		command = giveRights(dir)
	}
	if command == "" {
		return Damage{Err: err, Why: "The system keeps this program away from the key store in " + words.Path(dir) + ", as it does in a sandbox or for a locked folder",
			Way: "The key store itself can be fine. Unlock the folder if it is locked, or look in a normal terminal", Command: "mcpscope doctor", Hidden: true}
	}
	return Damage{Err: err, Why: why + words.Path(dir), Way: way, Command: command}
}

// userID is a variable, because a test cannot make a file of somebody else.
var userID = os.Getuid

// giveRights returns the command for the rights that are missing, or nothing. Whoever starts mcpscope once with sudo has
// files of root afterwards.
func giveRights(dir string) (command string) {
	inside := words.ShellPath(dir) + "/" // on a Mac, chmod and chown do nothing to a link without the slash
	for _, name := range []string{"", "tokens.enc", "vault.key", "vault.lock"} {
		fi, err := os.Stat(filepath.Join(dir, name))
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err == nil && int(fi.Sys().(*syscall.Stat_t).Uid) != userID():
			return `sudo chown -R "$(id -un)" ` + inside
		case err != nil, fi.Mode()&0o600 != 0o600, fi.IsDir() && fi.Mode()&0o100 == 0:
			command = "chmod -R u+rwX " + inside
		}
	}
	return command
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
