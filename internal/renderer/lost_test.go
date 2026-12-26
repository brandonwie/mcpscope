package renderer

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// said returns the details of all actions with a status.
func said(rep *Report, status string) (details []string) {
	for _, a := range rep.Actions {
		if a.Status == status && a.Detail != "" {
			details = append(details, a.Detail)
		}
	}
	return details
}

// MCPScope hides its files from Git. What Git ignores, a pull or a checkout replaces without a question. So the
// first write says once which files of the owner this is about.
func TestFilesThatGitMayReplace(t *testing.T) {
	r := newSharedRepo(t)
	wt := filepath.Join(r.home, "web-app-fix")
	runGit(t, r.dir, "worktree", "add", "-b", "fix", wt)
	r.ownFiles()
	r.write("../web-app-fix/.mcp.json", `{"mcpServers": {}}`)
	r.write(".gitignore", "opencode.json\n") // so Git can do that with this one already
	const want = "from now on Git can replace or delete ~/web-app/.mcp.json, ~/web-app/.codex/config.toml, ~/web-app/" + agyConfig +
		" and ~/web-app-fix/.mcp.json without a question, because MCPScope hides these files from it. Your servers in them would go into a backup"
	for _, o := range []Options{{DryRun: true}, {}} {
		if got := said(r.render(o), "hidden"); !slices.Equal(got, []string{want}) {
			t.Errorf("%+v: %q", o, got)
		}
	}
	if got := said(r.render(Options{}), "hidden"); len(got) != 0 {
		t.Errorf("it says it again: %q", got)
	}
	r.must(os.Remove(filepath.Join(r.dir, ".git", "info", "exclude"))) // the other files are from MCPScope
	if got := said(r.render(Options{}), "hidden"); !slices.Equal(got, []string{want}) {
		t.Errorf("after somebody showed them to Git: %q", got)
	}
	const file = "../web-app-fix/.opencode/opencode.json"
	r.write(file, strings.Replace(r.read(file), `"servers": {`, `"servers": {"figma": {"type": "local", "command": ["my-figma"]}, `, 1))
	r.render(Options{})
	r.must(os.Remove(filepath.Join(r.dir, ".git", "info", "exclude")))
	if got := said(r.render(Options{}), "hidden"); len(got) != 1 || !strings.Contains(got[0], " and ~/web-app-fix/.opencode/opencode.json without") {
		t.Errorf("with a server of the owner in a file from MCPScope: %q", got)
	}
}

// keeps replaces the backups. They get the text of each file with the servers that are gone.
func keeps(t *testing.T) (kept map[string]string) {
	kept = map[string]string{}
	old := KeepLost
	t.Cleanup(func() { KeepLost = old })
	KeepLost = func(_, slug, _ string, files []LostFile) (string, error) {
		for _, f := range files {
			if kept[f.Path] != "" {
				t.Errorf("it keeps %s again", f.Path)
			}
			kept[f.Path] = string(f.Text)
		}
		return "backup-of-" + slug, nil
	}
	return kept
}

// Git took servers away together with the file that they were in, and only the receipts still knew them.
func TestServersThatWentWithTheirFile(t *testing.T) {
	const own = `{"command": "my-figma"}`
	files := map[string]string{
		".mcp.json": `{"mcpServers": {"figma": ` + own + `}}`, ".codex/config.toml": "# mine\n[mcp_servers.figma]\ncommand = \"my-figma\"\n",
		agyConfig: `{"mcpServers": {"figma": ` + own + `}}`, ".opencode/opencode.json": `{"mcp": {"servers": {"figma": {"type": "local", "command": ["my-figma"]}}}}`,
	}
	share := func(r *sharedRepo, rel, text string) {
		r.write(rel, text)
		runGit(t, r.dir, "add", "-f", rel)
		runGit(t, r.dir, "commit", "-q", "-m", "share it")
	}
	for name, c := range map[string]struct {
		then func(r *sharedRepo, rel string)
		gone bool
	}{
		"deleted":                      {func(r *sharedRepo, rel string) { r.must(os.Remove(filepath.Join(r.dir, rel))) }, true},
		"empty after a power failure":  {func(r *sharedRepo, rel string) { r.write(rel, "") }, true},
		"another one is shared":        {func(r *sharedRepo, rel string) { share(r, rel, strings.ReplaceAll(files[rel], "figma", "github")) }, true},
		"its server is another one":    {func(r *sharedRepo, rel string) { share(r, rel, strings.ReplaceAll(files[rel], "my-", "our-")) }, true},
		"the owner shares it":          {func(r *sharedRepo, rel string) { share(r, rel, files[rel]) }, false},
		"the owner takes a server out": {func(r *sharedRepo, rel string) { r.write(rel, strings.ReplaceAll(files[rel], "figma", "github")) }, false},
	} {
		for _, rel := range newSharedRepo(t).configs {
			t.Run(name+" "+rel, func(t *testing.T) {
				r := newSharedRepo(t)
				kept := keeps(t)
				r.write(rel, files[rel])
				r.render(Options{})
				c.then(r, rel)
				const text = "this server of yours is gone, because Git or somebody else replaced or deleted the file: figma in "
				want := []string{text + "~/web-app/" + rel + ". A copy would go into a backup"}
				if !c.gone {
					want = nil
				}
				for _, o := range []Options{{DryRun: true}, {CheckOnly: true}} {
					if rep, err := Render(r.m, o); err != nil || !slices.Equal(said(rep, "lost"), want) || len(kept) != 0 {
						t.Errorf("%+v: %+v %v, kept %q", o, rep, err, kept)
					}
				}
				rep, err := Render(r.m, r.opts)
				if c.gone {
					want = []string{text + "~/web-app/" + rel + ". A backup has a copy: `mcpscope restore backup-of-web-app` puts it back, or says where it is"}
				}
				if err != nil || !slices.Equal(said(rep, "lost"), want) {
					t.Errorf("%+v %v", rep, err)
				}
				if text := kept[filepath.Join(r.dir, rel)]; c.gone != strings.Contains(text, "my-figma") || strings.Contains(text, "notion") {
					t.Errorf("the backup has %q", text)
				}
				if rep, err := Render(r.m, r.opts); err != nil || len(said(rep, "lost")) != 0 {
					t.Errorf("it says it again: %+v %v", rep, err)
				}
			})
		}
	}
}

// Version 1 of OpenCode has the servers directly under mcp, and version 2 still reads them there. The connect promised
// a backup for them too, but no command said a word when Git took them.
func TestServersInTheOldFormOfOpenCode(t *testing.T) {
	const (
		rel = ".opencode/opencode.json"
		own = `{"type": "local", "command": ["my-figma"]}`
		now = `{"type": "local", "command": ["my-github"]}`
	)
	r := newSharedRepo(t)
	kept := keeps(t)
	r.write(rel, `{"mcp": {"timeout": 5, "figma": `+own+`, "servers": {"github": `+now+`}}}`)
	r.render(Options{})
	if got := said(r.render(Options{}), "lost"); len(got) != 0 {
		t.Errorf("nothing is gone: %q", got)
	}
	r.must(os.Remove(filepath.Join(r.dir, rel)))
	const want = "these servers of yours are gone, because Git or somebody else replaced or deleted the file: github and figma in ~/web-app/" + rel
	if got := said(r.render(Options{}), "lost"); len(got) != 1 || !strings.HasPrefix(got[0], want+". A backup has a copy") {
		t.Errorf("%q, want %q", got, want)
	}
	plain := strings.NewReplacer(" ", "", "\n", "").Replace
	if got := kept[filepath.Join(r.dir, rel)]; plain(got) != plain(`{"mcp": {"servers": {"github": `+now+`}, "figma": `+own+`}}`) {
		t.Errorf("each one goes back to its own place, and not to %s", got)
	}
}

// Under the name of a server of MCPScope, such a server is one of the owner as in every other place: the connect asks
// for it. OpenCode takes the one under mcp.servers when there are two, so it can stay where it is.
func TestTheOldFormOfOpenCodeUnderOurName(t *testing.T) {
	const rel = ".opencode/opencode.json"
	const own = `{"mcp": {"notion": {"type": "local", "command": ["my-notion"]}}}`
	r := newSharedRepo(t)
	r.write(rel, own)
	rep, err := Render(r.m, r.opts)
	r.must(err)
	i := slices.IndexFunc(rep.Actions, func(a Action) bool { return a.Vendor == "opencode" })
	if a := rep.Actions[i]; a.Status != "refused_foreign" || a.Detail != "it already has the entry notion, and MCPScope did not write it" || r.read(rel) != own {
		t.Errorf("%+v\n%s", a, r.read(rel))
	}
	r.render(Options{Takeover: true})
	r.render(Options{}) // and it does not ask again
	if text := r.read(rel); !strings.Contains(text, "my-notion") || !strings.Contains(text, "/mcp/r/web-app/s/notion") {
		t.Error(text)
	}
	r.clean()
	if got := r.read(rel); got != own {
		t.Errorf("got %s, want %s", got, own)
	}
}

// A worktree has files of its own. When it goes away, a server that the main folder has too is not lost.
func TestServersOfAWorktree(t *testing.T) {
	const figma, github = `"figma": {"command": "my-figma"}`, `"github": {"command": "my-github"}`
	alone := func(r *sharedRepo, wt string) {
		r.m.Repos["fix"] = manifest.RepoConfig{Path: wt, Vendors: []string{"claude"}, Worktrees: "none"}
		r.must(TakeReceipts(r.m, "web-app", "fix", Options{StateDir: filepath.Join(r.home, "state")}))
	}
	for name, c := range map[string]struct {
		then func(r *sharedRepo, wt string)
		lost string
	}{
		"Git removed it": {func(r *sharedRepo, wt string) { runGit(r.t, r.dir, "worktree", "remove", wt) }, "github in ~/web-app-fix/.mcp.json"},
		"Git removed it, and every server is still there": {func(r *sharedRepo, wt string) {
			r.write("../web-app-fix/.mcp.json", `{"mcpServers": {`+figma+`}}`)
			r.render(Options{})
			runGit(r.t, r.dir, "worktree", "remove", wt)
		}, ""},
		"somebody moved it": {func(r *sharedRepo, wt string) { runGit(r.t, r.dir, "worktree", "move", wt, wt+"-2") }, ""},
		"it is away":        {func(r *sharedRepo, wt string) { r.must(os.Rename(wt, wt+"-away")) }, ""},
		"it was away, and Git replaced the file": {func(r *sharedRepo, wt string) {
			r.must(os.Rename(wt, wt+"-away"))
			r.render(Options{})
			r.must(os.Rename(wt+"-away", wt))
			r.must(os.Remove(filepath.Join(wt, ".mcp.json")))
		}, "figma and github in ~/web-app-fix/.mcp.json"},
		"MCPScope has the repository without it now": {func(r *sharedRepo, wt string) {
			r.must(os.Remove(filepath.Join(wt, ".mcp.json")))
			repo := r.m.Repos["web-app"]
			repo.Worktrees = "none"
			r.m.Repos["web-app"] = repo
		}, ""},
		"it has its own entry": {func(r *sharedRepo, wt string) {
			alone(r, wt)
			r.must(os.Remove(filepath.Join(wt, ".mcp.json")))
		}, "figma and github in ~/web-app-fix/.mcp.json"},
		"it has its own entry, and Git removed it": {func(r *sharedRepo, wt string) {
			alone(r, wt)
			runGit(r.t, r.dir, "worktree", "remove", wt)
		}, "github in ~/web-app-fix/.mcp.json"},
		"it has its own entry, and somebody moved it": {func(r *sharedRepo, wt string) {
			alone(r, wt)
			runGit(r.t, r.dir, "worktree", "move", wt, wt+"-2")
		}, ""},
		"it has its own entry, and it is away": {func(r *sharedRepo, wt string) {
			alone(r, wt)
			r.must(os.Rename(wt, wt+"-away"))
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r, wt := newSharedRepo(t), ""
			keeps(t)
			wt = filepath.Join(r.home, "web-app-fix")
			runGit(t, r.dir, "worktree", "add", "-q", "-b", "fix", wt)
			r.write(".mcp.json", `{"mcpServers": {`+figma+`}}`)
			r.write("../web-app-fix/.mcp.json", `{"mcpServers": {`+figma+`, `+github+`}}`)
			r.render(Options{})
			c.then(r, wt)
			var want, got []string
			for _, f := range append(LostServers(r.m, "web-app", Options{}), LostServers(r.m, "fix", Options{})...) {
				got = append(got, inWords(f.Servers)+" in "+Tilde(f.Path))
			}
			if c.lost != "" {
				want = []string{c.lost}
			}
			if !slices.Equal(got, want) {
				t.Errorf("before the render: %q, want %q", got, want)
			}
			got = nil
			for _, detail := range said(r.render(Options{}), "lost") {
				_, names, _ := strings.Cut(detail, ": ")
				names, _, _ = strings.Cut(names, ". ")
				got = append(got, names)
			}
			if !slices.Equal(got, want) {
				t.Errorf("%q, want %q", got, want)
			}
			r.write(".mcp.json", `{"mcpServers": {}}`) // the owner does not need figma any more
			if got := said(r.render(Options{}), "lost"); len(got) != 0 {
				t.Errorf("the owner took it out: %q", got)
			}
			if got := said(r.clean(), "lost"); (len(got) > 0) != strings.HasPrefix(name, "MCPScope has") { // nobody looked there since then
				t.Errorf("the disconnect: %q", got)
			}
		})
	}
}

// Claude Code's own settings can have entries for a worktree that is not there now. A clean takes these out, and then
// it said that the servers in the other files of the worktree are gone.
func TestServersOfAWorktreeThatIsAway(t *testing.T) {
	for _, alone := range []bool{false, true} { // whether the worktree is connected on its own
		r := newSharedRepo(t)
		keeps(t)
		wt := filepath.Join(r.home, "web-app-fix")
		runGit(t, r.dir, "worktree", "add", "-q", "-b", "fix", wt)
		r.write("../web-app-fix/.mcp.json", "{}")
		runGit(t, wt, "add", ".mcp.json")
		r.write("../web-app-fix/.codex/config.toml", "[mcp_servers.figma]\ncommand = \"my-figma\"\n")
		repo, slug := r.m.Repos["web-app"], "web-app"
		repo.ClaudeLocalFallback = true
		if alone {
			repo.Path, repo.Worktrees, slug = wt, "none", "fix"
		}
		r.m.Repos[slug] = repo
		r.render(Options{})
		r.must(os.Rename(wt, wt+"-away"))
		rep, err := CleanRepo(r.m, slug)
		r.must(err)
		if got := said(rep, "lost"); len(got) != 0 {
			t.Errorf("connected on its own: %v: %q", alone, got)
		}
	}
}

// MCPScope writes a server of its own with the same text again, so that one is not lost.
func TestAServerThatMCPScopeWritesToo(t *testing.T) {
	r := newSharedRepo(t)
	kept := keeps(t)
	r.direct(".")
	r.render(Options{})
	for _, rel := range r.configs {
		r.must(os.Remove(filepath.Join(r.dir, rel)))
	}
	if rep := r.render(Options{}); len(said(rep, "lost")) != 0 || len(kept) != 0 {
		t.Errorf("%+v, kept %q", rep, kept)
	}
	r.has(".", "postgres-local")

	// With the same name alone it is another server.
	r.write(".mcp.json", strings.Replace(r.read(".mcp.json"), `"mcpServers": {`, `"mcpServers": {"figma": {"command": "my-figma"}, `, 1))
	r.render(Options{})
	r.m.Servers["figma"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.figma.com/mcp", BrokerID: "figma", AuthTier: "broker"}
	r.m.Repos["web-app"].Servers["figma"] = manifest.ServerToggle{Enabled: true}
	r.must(os.Remove(filepath.Join(r.dir, ".mcp.json")))
	if rep := r.render(Options{}); len(said(rep, "lost")) != 1 || !strings.Contains(kept[filepath.Join(r.dir, ".mcp.json")], "my-figma") || !strings.Contains(r.read(".mcp.json"), "/s/figma") {
		t.Errorf("%+v, kept %q", rep, kept)
	}
}

// The receipts forget a server only when a backup has it.
func TestLostServersThatNoBackupHasYet(t *testing.T) {
	lost := func(t *testing.T) *sharedRepo {
		r := newSharedRepo(t)
		r.write(".mcp.json", `{"mcpServers": {"figma": {"command": "my-figma"}}}`)
		r.render(Options{})
		r.must(os.Remove(filepath.Join(r.dir, ".mcp.json")))
		return r
	}
	next := func(r *sharedRepo, kept map[string]string) {
		r.t.Helper()
		if rep := r.render(Options{}); len(said(rep, "lost")) != 1 || !strings.Contains(kept[filepath.Join(r.dir, ".mcp.json")], "my-figma") {
			r.t.Errorf("%+v, kept %q", rep, kept)
		}
	}
	t.Run("the backup fails", func(t *testing.T) {
		r := lost(t)
		if _, err := Render(r.m, r.opts); err == nil || !strings.Contains(err.Error(), "this program has no backups") {
			t.Errorf("%v", err)
		}
		next(r, keeps(t))
	})
	t.Run("the caller gives up", func(t *testing.T) {
		r, kept := lost(t), keeps(t)
		if _, err := Render(r.m, Options{Stopped: func() error { return ErrGivenUp }}); len(kept) != 0 {
			t.Errorf("%v, kept %q", err, kept)
		}
		next(r, kept)
	})
	t.Run("the caller waits, because somebody can be about to remove the folder", func(t *testing.T) {
		r, kept, wait := lost(t), keeps(t), errors.New("wait")
		if _, err := Render(r.m, Options{Missing: func() error { return wait }}); !errors.Is(err, wait) || len(kept) != 0 {
			t.Errorf("%v, kept %q", err, kept)
		}
		next(r, kept)
	})
	t.Run("Git is still at work", func(t *testing.T) {
		r, kept := lost(t), keeps(t)
		r.write(".git/index.lock", "")
		if rep, err := Render(r.m, r.opts); err != nil || len(said(rep, "lost")) != 0 {
			t.Errorf("%+v %v", rep, err)
		}
		r.must(os.Remove(filepath.Join(r.dir, ".git", "index.lock")))
		next(r, kept)
	})
	t.Run("a disconnect", func(t *testing.T) {
		r, kept := lost(t), keeps(t)
		if rep := r.clean(); len(said(rep, "lost")) != 1 || len(kept) != 1 {
			t.Errorf("%+v, kept %q", rep, kept)
		}
	})
}

// What a program only wants to know changes nothing.
func TestLostServers(t *testing.T) {
	r := newSharedRepo(t)
	r.write(".mcp.json", `{"mcpServers": {"figma": {"command": "my-figma"}}}`)
	r.render(Options{})
	if files := LostServers(r.m, "web-app", Options{}); len(files) != 0 {
		t.Errorf("%+v", files)
	}
	r.must(os.Remove(filepath.Join(r.dir, ".mcp.json")))
	before := r.record()
	for range 2 {
		if files := LostServers(r.m, "web-app", Options{}); len(files) != 1 || files[0].Agent != "claude" || !slices.Equal(files[0].Servers, []string{"figma"}) || r.record() != before {
			t.Errorf("%+v", files)
		}
	}

	// In a repository that moved since the last render, it is about the files where they are now.
	repo := r.m.Repos["web-app"]
	repo.Path = r.dir + "-2"
	r.m.Repos["web-app"] = repo
	r.must(os.Rename(r.dir, repo.Path))
	if files := LostServers(r.m, "web-app", Options{}); len(files) != 1 || files[0].Path != filepath.Join(repo.Path, ".mcp.json") {
		t.Errorf("%+v", files)
	}
	r.must(os.RemoveAll(repo.Path)) // nobody asks for the files of a repository that is gone as a whole
	if files := LostServers(r.m, "web-app", Options{}); len(files) != 0 {
		t.Errorf("%+v", files)
	}
}
