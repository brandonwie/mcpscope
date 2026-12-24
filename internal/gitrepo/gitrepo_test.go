package gitrepo

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	_ "github.com/brandonwie/mcpscope/internal/testenv"
)

func TestLocate(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := func(parts ...string) string { return filepath.Join(append([]string{root}, parts...)...) }
	git := func(dir string, args ...string) {
		t.Helper()
		full := append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)
		if out, err := exec.Command("git", full...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write(at("web-app", "services", "api", "main.go"), "package main\n")
	git(at("web-app"), "init", "-q")
	git(at("web-app"), "add", ".")
	git(at("web-app"), "commit", "-q", "-m", "first")
	git(at("web-app"), "worktree", "add", "-q", "-b", "fix", at("web-app-fix"))
	git(at("web-app"), "worktree", "add", "-q", "-b", "inner", at("web-app", ".worktrees", "inner"))
	// A submodule has a .git file too, but it is a repository of its own.
	write(at("web-app", "vendor", "lib", ".git"), "gitdir: ../../.git/modules/lib\n")
	write(at("web-app", ".git", "modules", "lib", "HEAD"), "ref: refs/heads/main\n")
	git(root, "clone", "-q", "--bare", at("web-app"), at("bare", ".git"))
	git(at("bare"), "worktree", "add", "-q", at("bare", "main-copy"), "fix")
	write(at("notes", "todo.txt"), "x")
	write(at("broken", ".git", "note"), "an empty .git folder is no repository")
	if err := os.Symlink(at("web-app"), at("link")); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, dir, top, main string
	}{
		{"the root", at("web-app"), at("web-app"), at("web-app")},
		{"a folder inside", at("web-app", "services", "api"), at("web-app"), at("web-app")},
		{"through a symlink", at("link", "services"), at("web-app"), at("web-app")},
		{"a linked worktree beside it", at("web-app-fix"), at("web-app-fix"), at("web-app")},
		{"a folder in a linked worktree inside it", at("web-app", ".worktrees", "inner", "services"), at("web-app", ".worktrees", "inner"), at("web-app")},
		{"a submodule", at("web-app", "vendor", "lib"), at("web-app", "vendor", "lib"), at("web-app", "vendor", "lib")},
		{"a worktree of a bare repository", at("bare", "main-copy"), at("bare", "main-copy"), at("bare", "main-copy")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Locate(tc.dir)
			if err != nil || got.Top != tc.top || got.Main != tc.main {
				t.Fatalf("Locate = %+v, %v\nwant top %s, main %s", got, err, tc.top, tc.main)
			}
		})
	}
	for _, dir := range []string{at("notes"), at("broken")} {
		if got, err := Locate(dir); !errors.Is(err, ErrNotGit) {
			t.Errorf("Locate(%s) = %+v, %v, want ErrNotGit", dir, got, err)
		}
	}
	if _, err := Locate(at("missing")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing folder: %v", err)
	}
}
