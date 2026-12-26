package renderer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// A backup holds what Places lists. So nothing else may change when MCPScope writes or cleans.
func TestPlacesListsAllThatChanges(t *testing.T) {
	r := newSharedRepo(t)
	worktree := filepath.Join(r.home, "web-app-login")
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", worktree)
	r.write(".mcp.json", `{"mcpServers":{"notion":{"url":"https://mcp.notion.com/mcp"}}}`)
	runGit(t, r.dir, "add", ".mcp.json")
	r.write(".agents/plugins/b3-repo-mcp/mcp_config.json", `{"mcpServers":{"notion":{"serverUrl":"https://mcp.notion.com/mcp"}}}`)
	repo := r.m.Repos["web-app"]
	repo.ClaudeLocalFallback = true
	r.m.Repos["web-app"] = repo

	files := func() map[string]string {
		out := map[string]string{}
		err := filepath.WalkDir(r.home, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.Contains(p, "/objects/") || strings.HasSuffix(p, "local.token") ||
				strings.HasPrefix(p, filepath.Join(r.home, "state")) && d.Name() == ".gitignore" {
				return err
			}
			raw, err := os.ReadFile(p)
			out[p] = string(raw)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, step := range []struct {
		name string
		run  func() (*Report, error)
	}{
		{"writing", func() (*Report, error) { return Render(r.m, Options{Takeover: true, EnsureExclude: true}) }},
		{"cleaning", func() (*Report, error) { return CleanRepo(r.m, "web-app") }},
	} {
		places, err := Places(r.m, "web-app", Agents, Options{})
		if err != nil {
			t.Fatal(err)
		}
		before := files()
		if rep, err := step.run(); err != nil || rep.Refused {
			t.Fatalf("%s: %+v %v", step.name, rep, err)
		}
		after := files()
		changed := 0
		for _, path := range slices.Concat(sortedKeys(before), sortedKeys(after)) {
			if before[path] == after[path] {
				continue
			}
			changed++
			if !slices.ContainsFunc(places, func(p Place) bool { return p.Path == path || strings.HasPrefix(path, p.Path+"/") }) {
				t.Errorf("%s changes %s, and no backup would hold it", step.name, path)
			}
		}
		if changed == 0 {
			t.Errorf("%s changes nothing", step.name)
		}
		if slices.ContainsFunc(places, func(p Place) bool { return p.Path == filepath.Join(r.dir, ".mcp.json") }) {
			t.Error("a file that Git shares is in the list")
		}
	}
}

// Rule 8: a linked worktree that is connected on its own changes nothing outside itself.
func TestAWorktreeOnItsOwnLeavesTheOthersAlone(t *testing.T) {
	r := newSharedRepo(t)
	worktree := filepath.Join(r.home, "web-app-login")
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", worktree)
	r.m.Repos["login"] = manifest.RepoConfig{Path: "$HOME/web-app-login", Worktrees: "auto", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}}
	delete(r.m.Repos, "web-app")
	if rep, err := Render(r.m, Options{EnsureExclude: true}); err != nil || rep.Refused {
		t.Fatalf("%+v %v", rep, err)
	}
	if _, err := os.Stat(filepath.Join(worktree, ".mcp.json")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(r.dir, ".mcp.json")); !os.IsNotExist(err) {
		t.Error("the main folder has a config now", err)
	}
}

// When a worktree has no entry of its own any more, its main folder takes it back. It still has a
// record of what it wrote there before, so it took the newer entries for edits of the user.
func TestTheMainFolderTakesAWorktreeBack(t *testing.T) {
	r := newSharedRepo(t)
	r.m.Servers["postgres-local"] = manifest.ServerConfig{Transport: "stdio", StdioMode: "shim", Command: "postgres-mcp"}
	r.m.Repos["web-app"].Servers["postgres-local"] = manifest.ServerToggle{Enabled: true}
	worktree := filepath.Join(r.home, "web-app-login")
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", worktree)
	r.render(Options{})
	alone := r.m.Repos["web-app"]
	alone.Path, alone.Worktrees = "$HOME/web-app-login", "none"
	r.m.Repos["login"] = alone
	r.render(Options{RepoFilter: "login"})
	delete(r.m.Repos, "login")
	r.render(Options{})
	for _, rel := range r.configs {
		raw, err := os.ReadFile(filepath.Join(worktree, rel))
		if text := string(raw); err != nil || !strings.Contains(text, "/mcp/r/web-app/s/notion") || strings.Contains(text, "/mcp/r/login/") || strings.Contains(text, `"login"`) {
			t.Errorf("%s does not belong to the main folder: %s %v", rel, text, err)
		}
	}
}

// The receipts of the main folder still name the files of a worktree that has an entry of its own by now. Nothing that
// the main folder does changes them.
func TestPlacesWithoutAWorktreeOnItsOwn(t *testing.T) {
	r := newSharedRepo(t)
	worktree := filepath.Join(r.home, "web-app-login")
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", worktree)
	r.render(Options{})
	alone := r.m.Repos["web-app"]
	alone.Path, alone.Worktrees = "$HOME/web-app-login", "none"
	r.m.Repos["login"] = alone
	r.render(Options{RepoFilter: "login"})
	r.places("web-app", worktree)
}

// places fails when a backup of a change in a repository would hold files of some other folders.
func (r *sharedRepo) places(slug string, others ...string) {
	r.t.Helper()
	places, err := Places(r.m, slug, Agents, Options{})
	r.must(err)
	for _, dir := range others {
		for _, p := range places {
			if strings.HasPrefix(p.Path, dir+"/") {
				r.t.Errorf("%s has %s in its backup", slug, p.Path)
			}
		}
	}
}

// The folder of a bare repository holds no files, so Git cannot tell what is shared there.
func TestWorktreesOfABareRepository(t *testing.T) {
	r := newSharedRepo(t)
	bare := r.bare("one", "two")
	r.m.Repos["web-app"] = manifest.RepoConfig{Path: "$HOME/bare/one", Worktrees: "auto", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}}
	if rep, err := Render(r.m, Options{EnsureExclude: true}); err != nil || rep.Refused || len(rep.Actions) != 2 {
		t.Fatalf("%+v %v", rep, err)
	}
	if got := Folders(r.m, "web-app"); !slices.Equal(got, []string{filepath.Join(bare, "one"), filepath.Join(bare, "two")}) {
		t.Errorf("%v", got)
	}

	// An agent can also start in the folder around the worktrees. Git sees none of the files there.
	around := r.m.Repos["web-app"]
	around.Path = "$HOME/bare"
	r.m.Repos["web-app"] = around
	if rep, err := Render(r.m, Options{EnsureExclude: true}); err != nil || rep.Refused || len(rep.Actions) != 3 {
		t.Errorf("%+v %v", rep, err)
	}
}
