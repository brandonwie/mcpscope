package renderer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// besideMain connects only a worktree of a repository. The main folder has files of its owner, and Git sees them.
func besideMain(t *testing.T) (r *sharedRepo, main string) {
	r = newSharedRepo(t)
	main = r.dir
	r.ownFiles()
	r.dir = filepath.Join(r.home, "web-app-login")
	runGit(t, main, "worktree", "add", "-q", "-b", "login", r.dir)
	repo := r.m.Repos["web-app"]
	repo.Path = r.dir
	delete(r.m.Repos, "web-app")
	r.m.Repos["web-app-login"] = repo
	return r, main
}

// All worktrees of a repository share the lines that hide files from Git. So a worktree that was connected on its own also
// hid the files of the owner in the main folder and in the other worktrees. A pull replaced them without a question.
func TestAWorktreeHidesNoFileOfAnotherOne(t *testing.T) {
	r, main := besideMain(t)
	fix := filepath.Join(r.home, "web-app-fix")
	runGit(t, main, "worktree", "add", "-q", "-b", "fix", fix)
	r.must(os.Rename(filepath.Join(main, ".mcp.json"), filepath.Join(fix, ".mcp.json")))
	reason := func(other string) string {
		return "MCPScope cannot hide this file from Git without hiding your ~/" + other + " too, and then Git could replace or delete that one without a question"
	}
	want := map[string][2]string{
		"claude":   {reason("web-app-fix/.mcp.json"), "mcpscope adopt ~/web-app-login --claude-local-fallback"},
		"codex":    {reason("web-app/.codex/config.toml"), "mcpscope adopt ~/web-app-login --vendors claude,agy,opencode"},
		"agy":      {reason("web-app/" + agyConfig), "mcpscope adopt ~/web-app-login --vendors claude,codex,opencode"},
		"opencode": {reason("web-app/.opencode/opencode.json"), "mcpscope adopt ~/web-app-login --vendors claude,codex,agy"},
	}
	for _, o := range []Options{{DryRun: true}, {CheckOnly: true}, {}} {
		o.EnsureExclude = true
		rep, err := Render(r.m, o)
		r.must(err)
		for v, w := range want {
			i := slices.IndexFunc(rep.Actions, func(a Action) bool { return a.Vendor == v })
			if i < 0 || len(rep.Actions) != 4 || rep.Actions[i].Status != "refused_tracked" || rep.Actions[i].Detail != w[0] || rep.Actions[i].Repair != w[1] {
				t.Errorf("%+v, %s: %+v", o, v, rep.Actions)
			}
			if why := HidesOther(r.m, "web-app-login")(r.dir, v); why != w[0] {
				t.Errorf("before the connect, %s: %q", v, why)
			}
		}
	}
	for dir, n := range map[string]int{main: 3, fix: 1, r.dir: 0} {
		if seen, err := gitrepo.Untracked(dir, r.configs...); err != nil || len(seen) != n {
			t.Errorf("Git sees in %s: %v %v", dir, seen, err)
		}
	}
	repo := r.m.Repos["web-app-login"]
	repo.ClaudeLocalFallback, repo.Vendors = true, []string{"claude"}
	r.m.Repos["web-app-login"] = repo
	r.render(Options{})
	r.render(Options{CheckOnly: true})
	if _, err := os.Stat(filepath.Join(r.dir, ".mcp.json")); err == nil || !UsesClaudeSettings(repo, r.dir) {
		t.Errorf("the entries are not in the settings of Claude Code: %v", err)
	}
	r.must(os.Remove(filepath.Join(fix, ".mcp.json")))
	r.render(Options{})
	if !strings.Contains(r.read(".mcp.json"), "/mcp/r/web-app-login/") || UsesClaudeSettings(repo, r.dir) {
		t.Error("nothing is in the way any more, and the entries are still in the settings")
	}
}

// A line that would hide nothing of the owner, or that is not needed, is no reason to refuse a file.
func TestAWorktreeWithNothingToHideElsewhere(t *testing.T) {
	const own = ".mcp.json"
	for name, c := range map[string]struct {
		prepare func(r *sharedRepo, main string)
		main    bool // Git still sees the file there
	}{
		"the owner hides his file himself": {func(r *sharedRepo, main string) {
			r.write("../web-app/.git/info/exclude", "/.mcp.json\n")
		}, false},
		"Git shares it there": {func(r *sharedRepo, main string) { runGit(r.t, main, "add", "-f", own) }, false},
		"the main folder is connected too": {func(r *sharedRepo, main string) {
			r.m.Repos["web-app"] = manifest.RepoConfig{Path: main, Vendors: []string{"claude"}, Servers: r.m.Repos["web-app-login"].Servers}
			r.render(Options{RepoFilter: "web-app"})
		}, false},
		"a rule hides the file here": {func(r *sharedRepo, main string) { r.write(".gitignore", ".mcp.json\n") }, true},
	} {
		r, main := besideMain(t)
		repo := r.m.Repos["web-app-login"]
		repo.Vendors = []string{"claude"}
		r.m.Repos["web-app-login"] = repo
		c.prepare(r, main)
		for range 2 {
			if notes := said(r.render(Options{RepoFilter: "web-app-login"}), "hidden"); len(notes) > 0 {
				t.Errorf("%s: %q", name, notes)
			}
		}
		r.write(".mcpscope-1.tmp", "")
		if seen, err := gitrepo.Untracked(r.dir, own, ".mcpscope-1.tmp"); err != nil || len(seen) > 0 || !HasToken([]byte(r.read(own))) {
			t.Errorf("%s: Git sees %v in the worktree, %v", name, seen, err)
		}
		if seen, err := gitrepo.Untracked(main, own); err != nil || (len(seen) > 0) != c.main {
			t.Errorf("%s: Git sees %v in the main folder, %v", name, seen, err)
		}
	}
}

// Somebody can take the lines away. Then the access token in the worktree counts more, and the report names what Git can
// replace from now on, also in the other worktrees. No receipt has the servers there, so it promises no backup of them.
func TestTheTokenCountsMoreThanAFileElsewhere(t *testing.T) {
	r, main := besideMain(t)
	r.must(os.Rename(filepath.Join(main, ".mcp.json"), filepath.Join(r.home, "later.json")))
	repo := r.m.Repos["web-app-login"]
	repo.Vendors = []string{"claude"}
	r.m.Repos["web-app-login"] = repo
	r.write(".mcp.json", `{"mcpServers": {"figma": {"command": "my-figma"}}}`)
	r.render(Options{})
	r.must(os.Rename(filepath.Join(r.home, "later.json"), filepath.Join(main, ".mcp.json")))
	r.write("../web-app/.git/info/exclude", "")
	const want = "from now on Git can replace or delete ~/web-app-login/.mcp.json and ~/web-app/.mcp.json without a question, " +
		"because MCPScope hides these files from it. Your servers in ~/web-app-login/.mcp.json would go into a backup"
	if got := said(r.render(Options{}), "hidden"); !slices.Equal(got, []string{want}) {
		t.Errorf("%q", got)
	}
	if seen, err := gitrepo.Untracked(r.dir, ".mcp.json"); err != nil || len(seen) > 0 {
		t.Errorf("Git sees the access token: %v %v", seen, err)
	}
}
