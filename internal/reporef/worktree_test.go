package reporef

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// A worktree without an entry belongs to its main folder, also when another worktree has an
// entry of its own whose name comes first: `mcpscope off` there would change the other one.
func TestAWorktreeWithAnEntryDoesNotAnswerForItsSiblings(t *testing.T) {
	base := t.TempDir()
	web := filepath.Join(base, "web-app")
	git(t, base, "init", "-q", web)
	git(t, web, "commit", "-q", "--allow-empty", "-m", "init")
	login, plain := filepath.Join(base, "login"), filepath.Join(base, "plain")
	git(t, web, "worktree", "add", "-q", "-b", "login", login)
	git(t, web, "worktree", "add", "-q", "-b", "plain", plain)

	m := &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"a-login": {Path: login}, "web-app": {Path: web}}}
	for dir, want := range map[string]string{plain: "web-app", login: "a-login", web: "web-app"} {
		if got, err := Resolve(m, "", dir); err != nil || got != want {
			t.Errorf("%s: got %q, %v; want %q", filepath.Base(dir), got, err, want)
		}
	}
	delete(m.Repos, "web-app")
	if got, err := Resolve(m, "", plain); !errors.Is(err, ErrNotManaged) {
		t.Errorf("without the main folder: got %q, %v; want no repository", got, err)
	}
}
