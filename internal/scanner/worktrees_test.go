package scanner

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// Ubuntu 22.04 has a Git that does not know `worktree list -z`. Without its answer the worktrees
// would get no servers, and nobody would know why.
func TestLinkedWorktreesWithAnOldGit(t *testing.T) {
	root := realTempDir(t)
	webApp := filepath.Join(root, "web app")
	want := []string{filepath.Join(root, "fix #1"), filepath.Join(root, "login")}
	git(t, root, "init", "-q", webApp)
	git(t, webApp, "commit", "-q", "--allow-empty", "-m", "first")
	for _, folder := range append(want, filepath.Join(root, "gone")) {
		git(t, webApp, "worktree", "add", "-q", "--detach", folder)
	}
	if err := os.RemoveAll(filepath.Join(root, "gone")); err != nil {
		t.Fatal(err)
	}
	if got := LinkedWorktrees(webApp); !slices.Equal(got, want) {
		t.Fatalf("this Git: %q, want %q", got, want)
	}

	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	old := fmt.Sprintf("#!/bin/sh\ncase \" $* \" in *' worktree list '*' -z '*) echo \"error: unknown switch \\`z'\" >&2; exit 129 ;; esac\nexec '%s' \"$@\"\n", real)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(old), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if got := LinkedWorktrees(webApp); !slices.Equal(got, want) {
		t.Fatalf("an old Git: %q, want %q", got, want)
	}
	if got := LinkedWorktrees(root); len(got) != 0 {
		t.Fatalf("a folder without Git: %q", got)
	}
}
