package renderer

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// Up to version 0.3, connecting a folder replaced another one with the same name, and the receipts of both are
// in one file since then. Everything that MCPScope does for the new one stays in its own repository.
func TestTheFilesOfAnotherRepositoryStay(t *testing.T) {
	r := newSharedRepo(t)
	first, second := r.dir, filepath.Join(r.home, "two/web-app")
	r.ownFiles()
	r.render(Options{Takeover: true})
	worktree := filepath.Join(r.home, "two/web-app-login")
	r.must(os.MkdirAll(second, 0o755))
	initGitRepo(t, second)
	runGit(t, second, "worktree", "add", "-q", "-b", "login", worktree)
	before := r.files()

	repo := r.m.Repos["web-app"]
	repo.Path = "$HOME/two/web-app"
	r.m.Repos["web-app"], r.dir = repo, second
	r.render(Options{})
	r.dir = first
	r.write(".codex/config.toml", strings.Replace(r.read(".codex/config.toml"), "[mcp_servers.notion]\n", "[mcp_servers.notion]\ntool_timeout_sec = 9\n", 1))
	before[filepath.Join(first, ".codex/config.toml")] = r.read(".codex/config.toml")
	places, err := Places(r.m, "web-app", Agents, Options{})
	r.must(err)
	if slices.ContainsFunc(places, func(p Place) bool { return strings.HasPrefix(p.Path, first+"/") }) {
		t.Errorf("a backup would save files of the other repository: %v", places)
	}
	if changed, err := ChangedEntries(r.m, "web-app", Agents, Options{}); err != nil || len(changed) > 0 {
		t.Errorf("a change in the other repository counts: %v %v", changed, err)
	}
	r.clean()
	r.same("after the clean", r.files(), before)
	if files := r.shown(first); len(files) > 0 {
		t.Errorf("Git sees the access token in %v", files)
	}

	// MCPScope still knows these files, for the day when the first folder is connected again.
	if got := KnownAs("", "web-app", second); got != first {
		t.Errorf("the name belongs to %q", got)
	}
	r.render(Options{})
	if got := KnownAs("", "web-app", second); got != "" { // now both have files under this name
		t.Errorf("the name belongs to %q", got)
	}
	none := func(_, _, _ string) bool { return false }
	r.must(PutReceiptsBack(r.m, "web-app", "shop", nil, none, Options{})) // a restore can give it another name
	if one, two := KnownAs("", "web-app", second), KnownAs("", "shop", first); one != first || two != second {
		t.Errorf("the names belong to %q and %q", one, two)
	}
	r.m.Repos["shop"] = repo
	r.must(PutReceiptsBack(r.m, "shop", "web-app", nil, none, Options{})) // and the old one again
	delete(r.m.Repos, "shop")
	r.clean()
	r.same("after the second clean", r.files(), before)
	repo.Path = "$HOME/web-app"
	r.m.Repos["web-app"] = repo
	r.clean()
	for _, rel := range r.configs {
		if text := r.read(rel); strings.Contains(text, "/mcp/r/") {
			t.Errorf("%s: %s", rel, text)
		}
	}
	if _, err := os.Stat(filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")); !os.IsNotExist(err) {
		t.Error("the receipts stayed", err)
	}
}

// When the folder of a repository is gone, its receipts tell what belongs to it: its worktrees, and not another
// repository.
func TestAFolderThatIsGoneDoesNotStandForAnother(t *testing.T) {
	r := newSharedRepo(t)
	first, second := r.dir, filepath.Join(r.home, "two/web-app")
	r.render(Options{})
	r.must(os.MkdirAll(second, 0o755))
	initGitRepo(t, second)
	worktree := filepath.Join(r.home, "web-app-login")
	runGit(t, second, "worktree", "add", "-q", "-b", "login", worktree)
	before := r.files()
	repo := r.m.Repos["web-app"]
	repo.Path = "$HOME/two/web-app"
	r.m.Repos["web-app"] = repo
	r.render(Options{})
	r.must(os.Rename(second, second+"-old"))
	r.must(os.WriteFile(filepath.Join(worktree, "notes.md"), nil, 0o600))
	r.clean()
	after := r.files()
	for path, text := range before {
		if strings.HasPrefix(path, first+"/") && after[path] != text {
			t.Errorf("%s changed: %q", path, after[path])
		}
	}
	for path, text := range after {
		if strings.HasPrefix(path, worktree+"/") && strings.Contains(text, "/mcp/r/") {
			t.Errorf("the worktree is not clean: %s", path)
		}
	}
}

// Git lists a worktree until somebody prunes it, also when its folder was deleted by hand and is a worktree of another
// repository by now. MCPScope wrote its access token there for the first one.
func TestAWorktreeOfAnotherRepositoryInTheSamePlace(t *testing.T) {
	r := newSharedRepo(t)
	login, other := filepath.Join(r.home, "login"), filepath.Join(r.home, "api-server")
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", login)
	r.render(Options{})
	r.has("../login", "notion")
	r.must(os.RemoveAll(login))
	r.must(os.MkdirAll(other, 0o755))
	initGitRepo(t, other)
	runGit(t, other, "worktree", "add", "-q", "-b", "login", login)
	r.must(os.WriteFile(filepath.Join(login, ".mcp.json"), []byte(`{"mcpServers": {}}`), 0o600))
	theirs := func() map[string]string {
		files := r.files()
		maps.DeleteFunc(files, func(path, _ string) bool { return strings.HasPrefix(path, r.dir+"/") })
		return files
	}
	before := theirs()
	if got := Folders(r.m, "web-app"); !slices.Equal(got, []string{r.dir}) {
		t.Errorf("the repository has %v", got)
	}
	r.places("web-app", login)
	r.render(Options{})
	r.same("after a Render", theirs(), before)
	r.clean()
	r.same("after a clean", theirs(), before)
}

// Git tells a hook its repository in the environment, and each Git command in the hook goes by that. When MCPScope
// asked for the worktrees of web-app there, it got those of the other repository, and wrote the access token into them.
func TestARenderInAHookOfAnotherRepository(t *testing.T) {
	if path := os.Getenv("HOOKED_RENDER"); path != "" { // the hook
		m, err := manifest.Load(path)
		if err == nil {
			_, err = Render(m, Options{EnsureExclude: true})
		}
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	r := newSharedRepo(t)
	path := filepath.Join(r.home, "manifest.json")
	r.must(manifest.Save(path, r.m))
	program, err := os.Executable()
	r.must(err)
	other, fix := filepath.Join(r.home, "api-server"), filepath.Join(r.home, "api-server-fix")
	r.must(os.MkdirAll(other, 0o755))
	initGitRepo(t, other)
	runGit(t, other, "worktree", "add", "-q", "-b", "fix", fix)
	hooks := filepath.Join(other, ".git", "hooks")
	r.must(os.MkdirAll(hooks, 0o755))
	r.must(os.WriteFile(filepath.Join(hooks, "post-checkout"), []byte(fmt.Sprintf("#!/bin/sh\nHOOKED_RENDER='%s' exec '%s' -test.run '^%s$'\n", path, program, t.Name())), 0o755))
	runGit(t, fix, "checkout", "-q", "-b", "topic")
	r.has(".", "/mcp/r/web-app/")
	for _, dir := range []string{other, fix} {
		if out, err := exec.Command("git", "-C", dir, "status", "--porcelain", "--ignored").CombinedOutput(); err != nil || len(out) > 0 {
			t.Errorf("%s has new files: %s %v", dir, out, err)
		}
	}
}
