package manifest

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Folders that were there before MCPScope kept their rights, so other users could look into them.
func TestTheFoldersOfMCPScopeArePrivate(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(root, "home"))
	folders := func(mode os.FileMode, paths ...string) {
		t.Helper()
		for _, path := range paths {
			path = filepath.Join(root, path)
			if err := errors.Join(os.MkdirAll(path, 0o755), os.Chmod(path, mode)); err != nil {
				t.Fatal(err)
			}
		}
	}
	link := func(target, path string) {
		t.Helper()
		if err := os.Symlink(filepath.Join(root, target), filepath.Join(root, path)); err != nil {
			t.Fatal(err)
		}
	}
	// Set the parents explicitly too. MkdirAll applies the caller's umask to them.
	folders(0o755, "home", "dotfiles/mcpscope")
	folders(0o755, "home/.mcpscope", "home/.mcpscope/run", "home/.mcpscope/state", "home/.mcpscope/own", "disk/backups", "home/run", "dotfiles/mcpscope/run")
	folders(0o775, "home/.mcpscope/vault")
	folders(0o555, "home/.mcpscope/logs")
	link("disk/backups", "home/.mcpscope/backups")
	link("dotfiles/mcpscope", "home/linked")
	for _, dir := range []string{"home/.mcpscope", "home/linked", "home", ".", "missing"} {
		KeepPrivate(filepath.Join(root, dir))
	}
	for path, want := range map[string]os.FileMode{
		"home/.mcpscope": 0o700, "home/.mcpscope/run": 0o700, "home/.mcpscope/state": 0o700, "home/.mcpscope/vault": 0o700,
		"home/.mcpscope/logs": 0o500, // the person closed it for writing
		"home/.mcpscope/own":  0o755, // nobody gets there any more
		"disk/backups":        0o755, "dotfiles/mcpscope": 0o755, "dotfiles/mcpscope/run": 0o755, "home": 0o755, "home/run": 0o755,
	} {
		if fi, err := os.Stat(filepath.Join(root, path)); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", path, fi.Mode().Perm(), err, want)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "missing")); err == nil {
		t.Error("it made a folder")
	}
}

// The settings can be in a folder of the person, such as one that several people read.
func TestALockClosesOnlyTheFolderOfMCPScope(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	own, other := filepath.Join(root, "mcpscope"), filepath.Join(root, "dotfiles")
	t.Setenv("MCPSCOPE_HOME", own)
	for dir, want := range map[string]os.FileMode{own: 0o700, other: 0o755} {
		if err := errors.Join(os.Mkdir(dir, 0o755), os.Chmod(dir, 0o755)); err != nil {
			t.Fatal(err)
		}
		if err := WithLock(filepath.Join(dir, "manifest.json"), func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", dir, fi.Mode().Perm(), err, want)
		}
	}
}

// A home folder reached through a symlinked parent must still be recognised as HOME and never have its rights changed.
func TestKeepPrivateSkipsHomeThroughSymlinkedParent(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	realHome := filepath.Join(root, "real", "home")
	if err := errors.Join(os.MkdirAll(realHome, 0o755), os.Chmod(realHome, 0o755)); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(filepath.Join(root, "real"), alias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", realHome)
	KeepPrivate(filepath.Join(alias, "home"))
	if fi, err := os.Stat(realHome); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("home folder mode = %v %v, want 0755", fi.Mode().Perm(), err)
	}
}

// When MCPSCOPE_STATE_DIR is separate from MCPSCOPE_HOME, locking the manifest and ensuring the local token tighten it too.
func TestSeparateStateDirIsClosed(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(root, "home"))
	mhome, mstate := filepath.Join(root, "mhome"), filepath.Join(root, "mstate")
	t.Setenv("MCPSCOPE_HOME", mhome)
	t.Setenv("MCPSCOPE_STATE_DIR", mstate)
	for _, dir := range []string{mhome, mstate, RunDir(mstate), filepath.Join(mstate, "state")} {
		if err := errors.Join(os.MkdirAll(dir, 0o755), os.Chmod(dir, 0o755)); err != nil {
			t.Fatal(err)
		}
	}
	if err := WithLock(filepath.Join(mhome, "manifest.json"), func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{mhome, mstate, RunDir(mstate), filepath.Join(mstate, "state")} {
		if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v %v, want 0700", dir, fi.Mode().Perm(), err)
		}
	}
}
