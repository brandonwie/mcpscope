package renderer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// The folder of a worktree can be on another disk, or somebody renamed it. MCPScope called the
// repository clean and showed the files of that worktree to Git, with the access token in them.
func TestAWorktreeThatIsAwayStaysHidden(t *testing.T) {
	r := newSharedRepo(t)
	worktree, elsewhere := filepath.Join(r.home, "web-app-login"), filepath.Join(r.home, "disk/web-app-login")
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", worktree)
	exclude := r.read(".git/info/exclude")
	r.render(Options{})
	move := func(from, to string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	move(worktree, elsewhere)

	// One agent leaves, and the repository stays connected.
	repo := r.m.Repos["web-app"]
	repo.Vendors = []string{"claude", "agy", "opencode"}
	r.m.Repos["web-app"] = repo
	rep, err := CleanAgents(r.m, "web-app", []string{"codex"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	said := func(rep *Report, want string) {
		t.Helper()
		for _, a := range rep.Actions {
			if a.Path == worktree && a.Status == "skipped_missing" && a.Detail == want {
				return
			}
		}
		t.Errorf("the report does not name the worktree: %+v", rep.Actions)
	}
	again := "this worktree is not there now, so the entries of MCPScope stay in its files. To remove them when it is back, connect the repository again"
	said(rep, again)
	said(r.clean(), again+", and then disconnect it")
	if _, err := os.Stat(filepath.Join(r.dir, ".mcp.json")); !os.IsNotExist(err) {
		t.Error("the main folder is not clean", err)
	}

	move(elsewhere, worktree)
	if files := r.shown(worktree); len(files) > 0 {
		t.Errorf("the worktree is back, and Git sees the access token in %v", files)
	}
	r.clean() // the receipt still knows the files, also without connecting again
	for _, rel := range r.configs {
		if _, err := os.Stat(filepath.Join(worktree, rel)); !os.IsNotExist(err) {
			t.Errorf("%s stayed: %v", rel, err)
		}
	}
	if text := r.read(".git/info/exclude"); text != exclude {
		t.Errorf("lines stayed in the exclude file: %q", text)
	}
}

// Git forgets a worktree that somebody removed. Then nobody waits for its folder any more.
func TestAWorktreeThatIsRemovedLeavesNothing(t *testing.T) {
	r := newSharedRepo(t)
	worktree := filepath.Join(r.home, "web-app-login")
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", worktree)
	exclude := r.read(".git/info/exclude")
	r.render(Options{})
	runGit(t, r.dir, "worktree", "remove", "--force", worktree)
	for _, a := range r.clean().Actions {
		if a.Status != "removed" {
			t.Errorf("%+v", a)
		}
	}
	if text := r.read(".git/info/exclude"); text != exclude {
		t.Errorf("lines stayed in the exclude file: %q", text)
	}
	if _, err := os.Stat(filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")); !os.IsNotExist(err) {
		t.Error("the receipts stayed", err)
	}
}

// A stop can come after a config file and before its receipt. Then the file is newer than the receipt says,
// but nobody else changed it. MCPScope said so about Codex, and it did not write there any more.
func TestAStopBeforeTheReceipts(t *testing.T) {
	r := newSharedRepo(t)
	r.m.Servers["playwright"] = manifest.ServerConfig{Transport: "stdio", StdioMode: "direct", Command: "playwright"}
	servers := r.m.Repos["web-app"].Servers
	servers["playwright"] = manifest.ServerToggle{Enabled: true}
	r.render(Options{})
	receipts := filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")
	for _, change := range []struct {
		what string
		make func()
	}{
		{"another address", func() { r.m.Broker.BaseURL = "http://127.0.0.1:18999" }},
		{"a command that is off", func() { servers["playwright"] = manifest.ServerToggle{} }},
		{"a command that is on again", func() { servers["playwright"] = manifest.ServerToggle{Enabled: true} }},
	} {
		before, err := os.ReadFile(receipts)
		if err != nil {
			t.Fatal(err)
		}
		change.make()
		r.render(Options{})
		if err := os.WriteFile(receipts, before, 0o600); err != nil {
			t.Fatal(err)
		}
		rep, err := Render(r.m, Options{EnsureExclude: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range rep.Actions {
			if a.Status != "unchanged" || a.Detail != "" {
				t.Errorf("%s: %s %s %q", change.what, a.Path, a.Status, a.Detail)
			}
		}
	}
}
