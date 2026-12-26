package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// Another user could open the control socket between its first moment and the change of its rights. A test cannot look
// at that moment, so it looks at the rights that the socket begins with, where new files are open for everybody.
func TestTheSocketBeginsPrivate(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "mcp-") // the path of a socket has a limit
	noErr(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	before := syscall.Umask(0)
	t.Cleanup(func() { syscall.Umask(before) })
	ln, err := listenPrivate(filepath.Join(dir, "s"))
	noErr(t, err)
	defer ln.Close()
	if fi, err := os.Stat(filepath.Join(dir, "s")); err != nil || fi.Mode().Perm()&0o077 != 0 {
		t.Errorf("the socket begins with %v %v", fi.Mode(), err)
	}
	if now := syscall.Umask(0); now != 0 {
		t.Errorf("new files get other rights after that: %o", now)
	}
}

func TestTheServiceClosesItsFolders(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "mcp-")
	noErr(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("HOME", filepath.Join(dir, "home"))
	state := filepath.Join(dir, "state")
	for _, path := range []string{state, manifest.RunDir(state), manifest.VaultDir(state)} {
		noErr(t, errors.Join(os.Mkdir(path, 0o755), os.Chmod(path, 0o755)))
	}
	settings := filepath.Join(state, "manifest.json")
	noErr(t, manifest.Save(settings, &manifest.Manifest{SchemaVersion: manifest.SchemaVersion, Broker: manifest.BrokerConfig{BaseURL: "http://127.0.0.1:0"}}))
	d, err := New(Options{ManifestPath: settings, StateDir: state, ListenAddr: "127.0.0.1:0"})
	noErr(t, err)
	noErr(t, d.Start())
	t.Cleanup(func() { _ = d.Shutdown(context.Background()) })
	for path, want := range map[string]os.FileMode{state: 0o700, manifest.RunDir(state): 0o700, manifest.VaultDir(state): 0o700, d.SocketPath(): 0o600} {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", path, fi.Mode().Perm(), err, want)
		}
	}
}
