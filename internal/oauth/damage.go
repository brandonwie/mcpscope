package oauth

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/words"
)

// Damage tells a person why the key store cannot be opened, and the way out. The service does not start
// then, and without this nobody knows the reason.
type Damage struct {
	Err               error // nil when the store is fine, or when there is none yet
	Why, Way, Command string
}

// FindDamage tries to open the key store of a state folder. It makes no folders.
func FindDamage(stateDir string) (d Damage) {
	if stateDir == "" {
		stateDir = manifest.DefaultStateDir()
	}
	dir := manifest.VaultDir(stateDir)
	old, saved := dir, dir+"-damaged"
	if _, err := os.Lstat(filepath.Join(dir, "tokens.enc")); errors.Is(err, os.ErrNotExist) {
		dir = stateDir // where an old version had it
		old = filepath.Join(dir, "tokens.enc")
		if saved = old + "-damaged"; !exists(old) {
			return d
		}
	}
	for try := range 3 {
		time.Sleep(time.Duration(try) * 50 * time.Millisecond) // a restore puts the store and its key back one after the other
		if _, d.Err = NewStore(stateDir); d.Err == nil {
			return d
		}
	}
	if errors.Is(d.Err, os.ErrPermission) {
		d.Why = "MCPScope may not read its key store in " + words.Path(dir)
		d.Way = "Give your user the right to do that, and then restart the service"
		d.Command = "chmod -R u+rwX " + words.ShellPath(dir)
		return d
	}
	for n := 2; exists(saved); n++ {
		saved = fmt.Sprintf("%s-damaged-%d", old, n)
	}
	d.Why = "The key store in " + words.Path(dir) + " is damaged, or the key beside it is another one"
	d.Way = "Put back a copy of it if you have one. If not, move it away, restart the service, and sign in to your servers again"
	d.Command = "mv " + words.ShellPath(old) + " " + words.ShellPath(saved)
	return d
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
