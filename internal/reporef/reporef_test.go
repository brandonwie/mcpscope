package reporef

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	_ "github.com/brandonwie/mcpscope/internal/testenv"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestResolve(t *testing.T) {
	base := t.TempDir()
	web, api, outside := filepath.Join(base, "web-app"), filepath.Join(base, "web-app", "vendor", "api-server"), filepath.Join(base, "web-app-old")
	for _, dir := range []string{filepath.Join(web, "src", "ui"), api, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	git(t, web, "init", "-q")
	git(t, web, "commit", "-q", "--allow-empty", "-m", "init")
	worktree := filepath.Join(base, "elsewhere", "feature")
	git(t, web, "worktree", "add", "-q", "-b", "feature", worktree)
	if err := os.MkdirAll(filepath.Join(worktree, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	login := filepath.Join(base, "elsewhere", "login")
	git(t, web, "worktree", "add", "-q", "-b", "login", login)
	link := filepath.Join(base, "link")
	if err := os.Symlink(web, link); err != nil {
		t.Fatal(err)
	}
	m := &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"web-app": {Path: web}, "api-server": {Path: api}, "a-login": {Path: login, Worktrees: "none"}}}

	for _, tc := range []struct{ name, ref, dir, want string }{
		{"slug", "web-app", outside, "web-app"},
		{"current folder", "", web, "web-app"},
		{"folder below the root", "", filepath.Join(web, "src", "ui"), "web-app"},
		{"repo inside another repo", "", api, "api-server"},
		{"linked worktree", "", filepath.Join(worktree, "src"), "web-app"},
		{"worktree with an entry of its own", "", login, "a-login"}, // it does not answer for the other one
		{"path through a symlink", link, outside, "web-app"},
		{"relative path", "../web-app", outside, "web-app"},
	} {
		got, err := Resolve(m, tc.ref, tc.dir)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
	// A Mac does not look at the letter case of a path.
	typed := filepath.Join(base, "WEB-APP", "src")
	if _, err := os.Stat(typed); err == nil {
		if got, err := Resolve(m, "", typed); err != nil || got != "web-app" {
			t.Errorf("a path in other letters: got %q, %v", got, err)
		}
	}
	if _, err := Resolve(m, "", outside); !errors.Is(err, ErrNotManaged) {
		t.Errorf("a sibling with the same name prefix must not match: %v", err)
	}
	if _, err := Resolve(m, "nope", web); err == nil {
		t.Error("an unknown name must fail, not fall back to the current folder")
	}
}
