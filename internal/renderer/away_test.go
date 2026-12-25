package renderer

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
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

// Without its receipts, MCPScope called a repository clean, and the entry of a local server stayed.
func TestCleanWithoutTheReceipts(t *testing.T) {
	r := newSharedRepo(t)
	r.m.Servers["playwright"] = manifest.ServerConfig{Transport: "stdio", StdioMode: "direct", Command: "playwright"}
	r.m.Repos["web-app"].Servers["playwright"] = manifest.ServerToggle{Enabled: true}
	r.ownFiles()
	r.write(".git/info/exclude", "*.log\n/.mcp.json.bak\n")
	r.render(Options{Takeover: true})
	if err := os.Remove(filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")); err != nil {
		t.Fatal(err)
	}
	r.clean()
	for _, rel := range r.configs {
		if text := r.read(rel); strings.Contains(text, "playwright") || strings.Contains(text, "/mcp/r/") {
			t.Errorf("%s still has entries of MCPScope: %s", rel, text)
		}
	}
	if text := r.read(".mcp.json"); !strings.Contains(text, r.postgres) {
		t.Errorf("the server of the owner is gone: %s", text)
	}
	if text := r.read(".git/info/exclude"); text != "*.log\n/.mcp.json.bak\n" {
		t.Errorf("the lines for Git: %q", text)
	}
}

// Version 0.3 did not note its lines for Git. They stayed, and MCPScope called the repository clean. But a
// line that was there before MCPScope is the owner's.
func TestTheLinesForGitGoAway(t *testing.T) {
	r := newSharedRepo(t)
	const exclude, mine = ".git/info/exclude", "*.log\n"
	asVersion03 := func() {
		receipts := filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")
		files := readJSON(t, receipts)
		delete(files, filepath.Join(r.dir, exclude))
		if err := os.WriteFile(receipts, encode(files), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for when, after := range map[string]func(){
		"at once":            asVersion03,
		"after a new render": func() { asVersion03(); r.render(Options{}) },
	} {
		r.write(exclude, mine)
		r.render(Options{})
		after()
		r.clean()
		if text := r.read(exclude); text != mine {
			t.Errorf("%s: %q", when, text)
		}
	}
	r.write(exclude, "/.mcp.json\n"+mine)
	r.render(Options{})
	repo := r.m.Repos["web-app"]
	repo.Vendors = []string{"claude"}
	r.m.Repos["web-app"] = repo
	if _, err := CleanAgents(r.m, "web-app", []string{"codex", "agy", "opencode"}, Options{}); err != nil {
		t.Fatal(err)
	}
	r.render(Options{})
	r.clean()
	if text := r.read(exclude); text != "/.mcp.json\n"+mine {
		t.Errorf("the line of the owner: %q", text)
	}
}

// The entry of a worktree can go away while its files stay, and then they belong to the main folder. The
// lines for them stayed for good, because only the receipts of the worktree know which ones are MCPScope's.
func TestTheLinesOfAWorktreeGoAwayWithTheMainFolder(t *testing.T) {
	r := newSharedRepo(t)
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", filepath.Join(r.home, "web-app-login"))
	r.write(".git/info/exclude", "/.mcp.json\n")
	main := r.m.Repos["web-app"]
	alone := main
	alone.Path, alone.Worktrees = "$HOME/web-app-login", "none"
	r.m.Repos = map[string]manifest.RepoConfig{"web-app-login": alone}
	r.render(Options{})
	r.m.Repos = map[string]manifest.RepoConfig{"web-app": main}
	r.render(Options{})
	r.clean()
	if text := r.read(".git/info/exclude"); text != "/.mcp.json\n" { // it was there before MCPScope
		t.Errorf("%q", text)
	}
}

// Two connected folders of a repository share the lines. When neither of them uses Claude Code any more, a
// file that the owner makes later must not be hidden from Git.
func TestTheLastFolderTakesTheSharedLineBack(t *testing.T) {
	for _, order := range [][]string{{"web-app", "web-app-login"}, {"web-app-login", "web-app"}} {
		r := newSharedRepo(t)
		runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", filepath.Join(r.home, "web-app-login"))
		main := r.m.Repos["web-app"]
		main.Worktrees = "none"
		login := main
		login.Path = "$HOME/web-app-login"
		r.m.Repos = map[string]manifest.RepoConfig{"web-app": main}
		r.render(Options{})
		r.m.Repos["web-app-login"] = login
		r.render(Options{})
		for i, slug := range order {
			next, repo := *r.m, r.m.Repos[slug]
			repo.Vendors = []string{"codex"}
			next.Repos = maps.Clone(r.m.Repos)
			next.Repos[slug] = repo
			if rep, err := RenderChange(r.m, &next, slug, r.opts); err != nil || rep.Refused {
				t.Fatalf("%s: %+v %v", slug, rep, err)
			}
			r.m = &next
			if hidden := hasLine(r.read(".git/info/exclude"), "/.mcp.json"); hidden != (i == 0) {
				t.Errorf("%v: after %s the line is there: %t", order, slug, hidden)
			}
		}
	}
}
