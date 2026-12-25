package renderer

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// bare makes a bare repository with some worktrees, and returns the folder around them.
func (r *sharedRepo) bare(worktrees ...string) string {
	r.t.Helper()
	r.write("README.md", "x")
	runGit(r.t, r.dir, "add", "README.md")
	runGit(r.t, r.dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "first")
	dir := filepath.Join(r.home, "bare")
	runGit(r.t, r.home, "clone", "-q", "--bare", r.dir, filepath.Join(dir, ".git"))
	for _, name := range worktrees {
		runGit(r.t, dir, "worktree", "add", "-q", filepath.Join(dir, name), "-b", name)
	}
	return dir
}

// Every connected worktree of a bare repository kept the files of all the others. With two of them, each Render
// changed what the other one had just written, and a clean took the entries of the other one out.
func TestABareRepositoryHasOneKeeper(t *testing.T) {
	r := newSharedRepo(t)
	bare := r.bare("fix", "login", "search")
	fix, login, search := filepath.Join(bare, "fix"), filepath.Join(bare, "login"), filepath.Join(bare, "search")
	repo := r.m.Repos["web-app"]
	delete(r.m.Repos, "web-app")
	for _, name := range []string{"search", "login"} { // search had all of them, so it still remembers their files
		repo.Path = "$HOME/bare/" + name
		r.m.Repos[name] = repo
		if name == "login" { // it has not written yet, so a clean of search takes its entries out of all of them
			if places, err := Places(r.m, "search", Agents, Options{}); err != nil || !slices.Contains(places, Place{Kind: "repo_stub", Agent: "claude", Path: filepath.Join(fix, ".mcp.json")}) {
				t.Errorf("%+v %v", places, err)
			}
		}
		r.render(Options{})
	}
	if rep := r.render(Options{}); slices.ContainsFunc(rep.Actions, Action.changed) {
		t.Errorf("the second Render changes files again: %+v", rep.Actions)
	}
	for slug, want := range map[string][]string{"login": {login, fix}, "search": {search}} {
		if got := Folders(r.m, slug); !slices.Equal(got, want) {
			t.Errorf("%s keeps %v", slug, got)
		}
	}
	for dir, want := range map[string]string{fix: "login", login: "", search: "", bare: ""} {
		if got := KeptBy(r.m, dir); got != want {
			t.Errorf("%s belongs to %q", dir, got)
		}
	}
	r.places("search", login, fix)
	others := func() map[string]string {
		files := r.files()
		maps.DeleteFunc(files, func(path, _ string) bool { return strings.HasPrefix(path, search+"/") })
		return files
	}
	before := others()
	if rep, err := CleanRepo(r.m, "search"); err != nil || rep.Refused {
		t.Fatalf("%+v %v", rep, err)
	}
	r.same("the others after a clean", others(), before)
	delete(r.m.Repos, "search")
	repo.Path, repo.Vendors = "$HOME/bare/search", nil // read only, it keeps nothing
	r.m.Repos["a-search"] = repo
	if got := Folders(r.m, "login"); !slices.Equal(got, []string{login, fix}) {
		t.Errorf("login keeps %v", got)
	}
	delete(r.m.Repos, "a-search")
	if rep, err := CleanRepo(r.m, "login"); err != nil || rep.Refused {
		t.Fatalf("%+v %v", rep, err)
	}
	for path, text := range r.files() {
		if strings.Contains(text, "/mcp/r/") || strings.HasSuffix(path, "info/exclude") && strings.Contains(text, "mcp") {
			t.Errorf("%s still has %q", path, text)
		}
	}
}

// A worktree that is connected on its own keeps nothing outside itself, whatever its name is.
func TestAWorktreeOnItsOwnIsNoKeeper(t *testing.T) {
	r := newSharedRepo(t)
	login := filepath.Join(r.home, "web-app-login")
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", login)
	repo := r.m.Repos["web-app"]
	repo.Path = "$HOME/web-app-login"
	r.m.Repos["a-login"] = repo // made by hand, without "worktrees": "none"
	for _, dir := range []string{r.dir, login} {
		if got := Keeper(r.m, dir); got != "web-app" {
			t.Errorf("%s: %q", dir, got)
		}
	}
	repo = r.m.Repos["web-app"]
	repo.Worktrees = "none"
	r.m.Repos["web-app"] = repo
	if got := Keeper(r.m, login); got != "" {
		t.Errorf("nobody keeps the worktrees, and not %q", got)
	}
}

// What a repository remembers about a file counts as long as something of it is there. Else the owner of a worktree
// did away with it while that one had an entry of its own.
func TestWhatIsLeftOfAReceipt(t *testing.T) {
	file := filepath.Join(t.TempDir(), ".mcp.json")
	const entry, asItWas, without = `"playwright": {"command": "playwright-mcp"}`, `{"mcpServers": {"playwright": {"command": "playwright-mcp"}}}`, `{"mcpServers": {}}`
	wrote := receipt{Vendor: "claude", SHA: digest([]byte(asItWas)), Servers: map[string]string{"playwright": entryHash(map[string]any{"command": "playwright-mcp"})}}
	for what, tc := range map[string]struct {
		rec  receipt
		text string
		want bool
	}{
		"as it was":                      {wrote, asItWas, false},
		"the owner added a server":       {wrote, `{"mcpServers": {"figma": {"command": "my-figma"}, ` + entry + `}}`, false},
		"the owner took it out":          {wrote, without, true},
		"the file is gone":               {wrote, "", true},
		"nothing was in it":              {receipt{Vendor: "claude", SHA: digest([]byte(without))}, without, false},
		"a stopped command took it away": {receipt{Vendor: "claude", SHA: wrote.SHA, Gone: "somewhere"}, "", false},
	} {
		_ = os.Remove(file)
		if tc.text != "" {
			if err := os.WriteFile(file, []byte(tc.text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := tc.rec.outdated(file); got != tc.want {
			t.Errorf("%s: %v", what, got)
		}
	}
}
