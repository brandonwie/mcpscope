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

// The exclude file belongs to the user: other people of a shared folder can have the right to write it.
func TestExcludeFileKeepsItsPermissions(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)
	path := filepath.Join(repo, ".git", "info", "exclude")
	if err := os.WriteFile(path, []byte("*.log\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o664); err != nil { // the umask of this computer must not matter
		t.Fatal(err)
	}
	check := func(when, text string) {
		t.Helper()
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o664 {
			t.Errorf("%s: %v %v", when, fi.Mode(), err)
		}
		if raw, err := os.ReadFile(path); err != nil || string(raw) != text {
			t.Errorf("%s: %q %v", when, raw, err)
		}
	}
	opts := Options{StateDir: t.TempDir()}
	if err := opts.AddExcludeLines(path, "/.mcp.json"); err != nil {
		t.Fatal(err)
	}
	check("after a line came", "*.log\n.mcpscope-*.tmp\n/.mcp.json\n")
	if _, err := opts.DropExcludeLines(&manifest.Manifest{}, path, repo, []string{"/.mcp.json", TempLine}); err != nil {
		t.Fatal(err)
	}
	check("after the line went", "*.log\n")
}

// The folders of a repository share the hiding lines. A connected one needs none for a file that Git shares there,
// because MCPScope does not write it. Another folder can have a file of its owner in that place.
func TestALineForASharedFileGoes(t *testing.T) {
	for name, text := range map[string]string{".mcp.json": "{}", ".gitignore": "!.mcp.json\n"} { // Git has the file, or a rule shows it
		r := newSharedRepo(t)
		worktree := filepath.Join(r.home, "web-app-login")
		runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", worktree)
		r.must(os.WriteFile(filepath.Join(worktree, name), []byte(text), 0o644))
		runGit(t, worktree, "add", name)
		m := &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"login": {Path: worktree, Vendors: []string{"claude", "codex"}, Worktrees: "none"}}}
		path, _, err := ExcludeFile(r.dir, "claude")
		r.must(err)
		opts, lines := Options{StateDir: t.TempDir()}, []string{"/.mcp.json", "/.codex/config.toml", "/.opencode/opencode.json", TempLine}
		r.must(opts.AddExcludeLines(path, lines...))
		left, err := opts.DropExcludeLines(m, path, r.dir, lines)
		r.must(err)
		if now := linesIn(path, lines); len(left) != 0 || !slices.Equal(now, []string{"/.codex/config.toml", TempLine}) {
			t.Errorf("with %s: left %v, and in the file: %v", name, left, now)
		}
	}
}

// Two connected folders of a repository share the lines. MCPScope compared their paths letter by letter. So when one was
// connected through a link or with other letters, the other one took the lines away with it, and Git saw the files.
func TestALineForAFolderWithAnotherName(t *testing.T) {
	for _, what := range []string{"through a link", "with other letters", "with all three of it"} {
		t.Run(what, func(t *testing.T) {
			r := newSharedRepo(t)
			runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", filepath.Join(r.home, "web-app-login"))
			name, there := r.otherNames(r.dir)[what]
			if !there {
				t.Skip("this disk tells the two names apart")
			}
			before := r.files()
			r.direct()
			r.onlyDirect() // nothing in the files shows that MCPScope needs the lines
			main := r.m.Repos["web-app"]
			main.Worktrees = "none"
			login := main
			main.Path, login.Path = strings.Replace(name, r.home, "$HOME", 1), "$HOME/web-app-login"
			r.m.Repos["web-app"], r.m.Repos["web-app-login"] = main, login
			r.render(Options{RepoFilter: "web-app-login"}) // it adds the lines
			r.render(Options{RepoFilter: "web-app"})
			if _, line, err := ExcludeFile(name, "claude"); err != nil || line != "/.mcp.json" {
				t.Errorf("%q %v", line, err)
			}
			_, err := CleanRepo(r.m, "web-app-login")
			r.must(err)
			delete(r.m.Repos, "web-app-login")
			if seen, err := gitrepo.Untracked(r.dir, r.configs...); err != nil || len(seen) > 0 {
				t.Errorf("Git sees %v %v", seen, err)
			}
			r.clean()
			r.same("after the last clean", r.files(), before)
		})
	}
}

// An old entry can be a folder below the root of a repository, and its lines name the folders on the way. Git takes some
// signs in them for a pattern. It also knows a folder by its name on the disk, with one form for a letter with an accent.
// So these lines hid nothing, and Git saw the access token.
func TestALineForAFolderBelowTheRoot(t *testing.T) {
	for _, tc := range []struct{ what, disk, typed string }{
		{"with signs of a pattern", "docs [old]", "docs [old]"},
		{"with other letters", "docs", "Docs"},
		{"with an accent in two parts", "cafe\u0301", "cafe\u0301"},
		{"with an accent in its other form", "caf\u00e9", "cafe\u0301"},
	} {
		t.Run(tc.what, func(t *testing.T) {
			r := newSharedRepo(t)
			runGit(t, r.dir, "config", "core.ignorecase", "false") // some people set this on a Mac too
			r.must(os.Mkdir(filepath.Join(r.dir, tc.disk), 0o755))
			repo := r.m.Repos["web-app"]
			repo.Path = filepath.Join(r.dir, tc.typed)
			if _, err := os.Stat(repo.Path); err != nil {
				t.Skip("this disk tells the two names apart")
			}
			r.m.Repos["web-app"] = repo
			before := r.files()
			r.render(Options{})
			if files := r.shown(r.dir); len(files) > 0 {
				t.Errorf("Git sees the access token in %v", files)
			}
			if rep := r.render(Options{CheckOnly: true}); rep.Drifted {
				t.Errorf("not in its final state: %+v", rep)
			}
			r.clean()
			r.same("after the clean", r.files(), before)
		})
	}
}

// The agents can go one by one. After the last one, nothing of MCPScope is left there, so it remembers nothing.
func TestTheRecordsGoWithTheLastAgent(t *testing.T) {
	r := newSharedRepo(t)
	before := r.files()
	r.render(Options{})
	for n, v := range Agents {
		if r.record() == "" {
			t.Fatalf("no records before %s", v)
		}
		m := r.changed(func(_ *manifest.Manifest, repo *manifest.RepoConfig) { repo.Vendors = Agents[n:] })
		_, err := CleanAgents(m, "web-app", []string{v}, Options{})
		r.must(err)
	}
	if text := r.record(); text != "" {
		t.Errorf("still there: %s", text)
	}
	r.same("after the last agent", r.files(), before)
}

// MCPScope adds each line only when it is not there. So one that comes later, or that is there when its own ones are gone,
// is the owner's. It went away with the others, and Git saw the file that its owner had hidden.
func TestLinesOfTheOwnerStay(t *testing.T) {
	const line = "/.mcp.json\n"
	for name, c := range map[string]struct{ before, then, want string }{ // then takes the place of the whole file, + comes behind it
		"before the connect":          {"*.log\n" + line, "+", "*.log\n" + line},
		"a second one":                {"*.log\n", "+" + line, "*.log\n" + line},
		"in the place of ours":        {"*.log\n", line + "*.log\n", line + "*.log\n"},
		"beside a line that is alike": {" " + line, "+/.mcp.json\t\n", " " + line + "/.mcp.json\t\n"},
	} {
		r := newSharedRepo(t)
		r.write(".git/info/exclude", c.before)
		r.render(Options{})
		if more, behind := strings.CutPrefix(c.then, "+"); behind {
			c.then = r.read(".git/info/exclude") + more
		}
		r.write(".git/info/exclude", c.then)
		r.render(Options{}) // the service does this all day
		if seen, err := gitrepo.Untracked(r.dir, r.configs...); err != nil || len(seen) > 0 {
			t.Errorf("%s: Git sees %v (%v)", name, seen, err)
		}
		r.clean()
		if got := r.read(".git/info/exclude"); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestAMarkerDoesNotHideAnOwnersServer(t *testing.T) {
	root, m := repoWithServer(t)
	other := filepath.Join(filepath.Dir(root), "docs-site")
	runGit(t, root, "worktree", "add", "--detach", other)
	repo := m.Repos["web-app"]
	repo.Worktrees = "none"
	m.Repos["web-app"] = repo
	file := filepath.Join(other, ".mcp.json")
	for _, text := range []string{
		`{"_comment":"mcpscope-generated: old","mcpServers":{"playwright":{"command":"npx"}}}`,
		`{"_comment":"mcpscope-generated: old","customOwnerKey":{"keep":true},"mcpServers":{}}`,
	} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if why := HidesOther(m, "web-app")(root, "claude"); !strings.Contains(why, "docs-site") {
			t.Errorf("the shared ignore rule would hide %s: %s", file, why)
		}
	}
}
