package daemon

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// The header names the folder of the agent. New files have it percent-encoded, and files of version 0.4.0 as it is, also
// with a percent sign of its own.
func TestTheFolderInTheHeader(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	noErr(t, err)
	root := filepath.Join(dir, "작업", "web-app")
	initTestRepo(t, root)
	d := &Daemon{manifest: &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"web-app": {Path: root}}}}
	check := func(value, want string) {
		t.Helper()
		if got, err := d.resolveWorktree("web-app", value); got != want || (err == nil) != (want != "") {
			t.Errorf("%q leads to %q (%v), not to %q", value, got, err, want)
		}
	}
	check(root, root)
	check(manifest.InHeader(root), root)
	check(strings.NewReplacer("%EC", "%ec", "%9E", "%9e").Replace(manifest.InHeader(root)), root)
	for _, name := range []string{"Café", "로그인", "a b", "50%", "a%20b", "last "} {
		folder := filepath.Join(dir, name)
		check(manifest.InHeader(folder), "")
		runGitCmd(t, root, "worktree", "add", "--detach", folder)
		check(manifest.InHeader(folder), folder)
		if name != "a%20b" { // as it is, this one names the folder "a b"
			check(folder, folder)
		}
	}
	runGitCmd(t, root, "worktree", "remove", filepath.Join(dir, "a b"))
	check(filepath.Join(dir, "a%20b"), filepath.Join(dir, "a%20b"))
	noErr(t, os.Mkdir(filepath.Join(dir, "다른"), 0o755))
	for _, folder := range []string{"다른", "작업", "작업/web-app/.git"} {
		check(manifest.InHeader(filepath.Join(dir, folder)), "")
	}

	// A client that sends Korean letters as they are still gets an answer.
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.Header.Set(worktreeHeader, root)
	w := httptest.NewRecorder()
	if got, ok := d.worktreeOf(w, r, "web-app"); !ok || got != root {
		t.Errorf("got %q (%v): %s", got, ok, w.Body)
	}
}
