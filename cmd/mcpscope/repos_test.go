package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
)

// MCPScope writes into the main folder of a repository and into all its worktrees, so it takes
// only whole repositories. The refusal names the folder to use.
func TestConnectOnlyWholeRepositories(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	for _, dir := range []string{"api-server/cmd", "plain"} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	addWorktree(t, "api-server", filepath.Join(home, "api-server-fix"))
	for _, name := range []string{"adopt ", "add-repo "} {
		refuses(t, name+"api-server/cmd", "~/api-server/cmd is only a part of the repository ~/api-server", "mcpscope adopt ~/api-server")
		refuses(t, name+"api-server-fix", "is a linked worktree", "mcpscope adopt ~/api-server.", "--confirm worktree")
		refuses(t, name+"plain", "~/plain is not a Git repository", "git init", "mcpscope adopt ~/plain --shadow")
		refuses(t, name+"nothing-here", "~/nothing-here is not a folder")
	}
	if out := succeeds(t, "adopt api-server-fix --dry-run --json"); !strings.Contains(out, `"code": "worktree"`) {
		t.Errorf("the dry run does not name what to confirm: %s", out)
	}
	succeeds(t, "adopt plain --shadow", "Connected plain read only")
	succeeds(t, "add-repo api-server-fix --confirm worktree --servers notion", "Connected api-server-fix")
	if _, err := os.Stat("api-server/.mcp.json"); err == nil {
		t.Error("a worktree with its own entry changed the main folder")
	}
}

func TestTwoFoldersWithOneName(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	for _, dir := range []string{"one/shop", "two/shop", "three/shop"} {
		git(t, home, "init", "-q", dir)
	}
	succeeds(t, "adopt one/shop", "Connected shop.")
	succeeds(t, "adopt two/shop", "its name is shop-2, because ~/one/shop has the other one")
	succeeds(t, "add-repo three/shop", "its name is shop-3, because ~/one/shop has the other one")
	m := readManifest(t, path)
	for slug, want := range map[string]string{"shop": "$HOME/one/shop", "shop-2": "$HOME/two/shop", "shop-3": "$HOME/three/shop"} {
		if got := m.Repos[slug].Path; got != want {
			t.Errorf("%s is %q, want %q", slug, got, want)
		}
	}
	refuses(t, "adopt mobile-app --slug shop", "the name shop belongs to ~/one/shop")
	refuses(t, "add-repo mobile-app --slug shop", "the name shop belongs to ~/one/shop")
	refuses(t, "adopt one/shop --slug store", "~/one/shop is already connected as shop")
}

// Connecting a repository again changes only what a flag names.
func TestConnectAgainKeepsTheChoices(t *testing.T) {
	for _, line := range []string{"adopt web-app --servers notion", "add-repo web-app --servers notion,linear"} {
		home := testHome(t)
		path := saveFixture(t, home)
		t.Chdir(home)
		m := readManifest(t, path)
		want := m.Repos["web-app"]
		want.Worktrees = "none"
		want.Servers["linear"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
		m.Repos["web-app"] = want
		if err := manifest.Save(path, m); err != nil {
			t.Fatal(err)
		}
		succeeds(t, line, "Connected web-app")
		want.Servers["notion"] = manifest.ServerToggle{Enabled: true}
		if got := readManifest(t, path).Repos["web-app"]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", line, got, want)
		}
	}
}

func TestReadOnlyStaysReadOnly(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "adopt mobile-app --shadow")
	refuses(t, "add-repo mobile-app --servers notion", "mobile-app is connected read only", "mcpscope adopt ~/mobile-app")
}

func TestUnknownAgent(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	for _, name := range []string{"adopt", "add-repo"} {
		_, err := captureRun(t, name, "api-server", "--vendors", "claud")
		var wrong *usageError
		if !errors.As(err, &wrong) || !strings.Contains(err.Error(), `"claud"`) || !strings.Contains(err.Error(), "claude, codex, agy, opencode") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The usual first day: the repository has a config file of its own.
func TestAdoptWithAFileOfTheUser(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	for repo, server := range map[string]string{
		"api-server": `{"command":"npx","args":["-y","@playwright/mcp"]}`,
		"mobile-app": `{"url":"https://figma.example.com/mcp"}`,
	} {
		writeFile(t, repo+"/.mcp.json", `{"mcpServers":{"own":`+server+`}}`)
		repair := "adopt ~/" + repo + " --takeover-foreign"
		succeeds(t, "audit "+repo, "mcpscope "+repair)
		refuses(t, "adopt "+repo, "MCPScope did not write", "--takeover-foreign", "--shadow")
		succeeds(t, repair, "Connected "+repo)
	}
}

func TestAdoptSaysWhatItDoes(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	addWorktree(t, "web-app", filepath.Join(home, "web-app-fix"))
	succeeds(t, "adopt web-app --servers notion --dry-run", "what connecting ~/web-app would do", "name: web-app", "through MCPScope: linear, notion",
		"writes in ~/web-app: .mcp.json, .codex/config.toml", "writes in ~/web-app-fix: .mcp.json, .codex/config.toml")
	// linear is on already, so this run takes no server over.
	succeeds(t, "adopt web-app", "Connected web-app.", "through MCPScope: linear", "New agent sessions use it.")
	succeeds(t, "adopt mobile-app", "No server goes through MCPScope yet. Turn one on with: mcpscope on <server> --repo mobile-app")
	succeeds(t, "adopt docs-site --shadow --confirm untrack", "Connected docs-site read only", "servers: linear")
	writeFile(t, "api-server/.codex/config.toml", "")
	git(t, "api-server", "add", ".codex/config.toml")
	succeeds(t, "adopt api-server --vendors codex", "MCPScope writes no config file there", "tracked by Git, so not changed: ~/api-server/.codex/config.toml")
}

// Disconnecting always goes through, because the person asked for it. What MCPScope may not clean
// stays, and the report names it.
func TestRemoveRepoNamesWhatStays(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "render")
	files := map[string]string{}
	for _, name := range []string{"web-app/.mcp.json", "web-app/.codex/config.toml"} {
		files[name] = readFile(t, name)
	}
	connected := func(when string) {
		t.Helper()
		if _, ok := readManifest(t, path).Repos["web-app"]; !ok {
			t.Errorf("%s: web-app is not connected", when)
		}
		for name, want := range files {
			if raw, err := os.ReadFile(name); err != nil || string(raw) != want {
				t.Errorf("%s: %s changed: %v", when, name, err)
			}
		}
	}

	refuses(t, "remove-repo web-ap --clean", `Did you mean "web-app"?`)
	if left, err := migrate.ListBackups(home); err != nil || len(left) > 0 {
		t.Errorf("nothing was changed, but there are backups: %v %v", left, err)
	}
	git(t, "web-app", "add", "-f", ".mcp.json")
	got := decode[migrate.DisconnectReport](t, succeeds(t, "remove-repo web-app --clean --json"))
	if got.Removed != "web-app" || got.Cleaned || len(got.Left) != 1 || got.Left[0].Path != filepath.Join(home, "web-app/.mcp.json") {
		t.Errorf("%+v", got)
	}
	if _, ok := readManifest(t, path).Repos["web-app"]; ok {
		t.Error("web-app is still connected")
	}
	if _, err := os.Stat("web-app/.codex/config.toml"); err == nil || readFile(t, "web-app/.mcp.json") != files["web-app/.mcp.json"] {
		t.Errorf("only the file in Git stays: %v", err)
	}
	succeeds(t, "restore "+got.BackupID, "Put web-app back")
	connected("after the first restore")

	out := succeeds(t, "remove-repo web-app --clean", "could not remove everything", "~/web-app/.mcp.json: Git tracks this file", "Take out by hand: linear")
	succeeds(t, "restore "+restoreID(t, out), "Put web-app back")
	connected("after the second restore")

	git(t, "web-app", "rm", "-q", "--cached", ".mcp.json")
	out = succeeds(t, "remove-repo web-app --clean", "Disconnected web-app and removed what MCPScope wrote into it.")
	for name := range files {
		if _, err := os.Stat(name); err == nil {
			t.Errorf("%s is still there", name)
		}
	}
	succeeds(t, "restore "+restoreID(t, out), "Put web-app back")
	connected("after the last restore")
}

// The files of a worktree belong to its main repository again when its own entry goes.
func TestRemoveRepoOfAWorktree(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	addWorktree(t, "web-app", filepath.Join(home, "web-app-fix"))
	succeeds(t, "adopt web-app-fix --servers notion --confirm worktree")
	succeeds(t, "remove-repo web-app-fix --clean", "It is a worktree of web-app, so its agents get the servers of web-app now.")
	if got := readFile(t, "web-app-fix/.mcp.json"); !strings.Contains(got, "/web-app/") || strings.Contains(got, "/web-app-fix/") {
		t.Errorf("the worktree does not have the servers of web-app: %s", got)
	}
}

func TestRemoveRepoWithoutFilesOfMCPScope(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	const own = `{"mcpServers":{"figma":{"url":"https://figma.example.com/mcp"}}}`
	writeFile(t, "docs-site/.mcp.json", own) // nobody rendered here
	succeeds(t, "remove-repo docs-site --clean", "Disconnected docs-site")
	if got := readFile(t, "docs-site/.mcp.json"); got != own {
		t.Errorf("a file that MCPScope did not write is now %s", got)
	}
	succeeds(t, "adopt mobile-app --shadow")
	succeeds(t, "remove-repo mobile-app", "read only, so its files stay as they are")
	if err := os.RemoveAll("web-app"); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "remove-repo web-app --clean", "Disconnected web-app", "folder", "is gone")
	if m := readManifest(t, path); len(m.Repos) != 0 {
		t.Errorf("still connected: %v", m.Repos)
	}
}

// The advice to connect a folder only helps where that works.
func TestOutsideOfGit(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	if err := os.MkdirAll("plain", 0o755); err != nil {
		t.Fatal(err)
	}
	const orName = ". Go to a connected repository, or name one with --repo (connected: docs-site, web-app)"
	check := func(line, want string) {
		t.Helper()
		if _, err := captureRun(t, strings.Fields(line)...); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %s", line, err, want)
		}
	}
	check("on notion", "~ is not in a Git repository"+orName)
	git(t, home, "init", "-q") // for the settings in it, and still nobody wants to connect it
	check("on notion", "~ is not inside a connected repository"+orName)
	for _, line := range []string{"on notion --repo plain", "render --repo plain", "status --repo plain"} {
		check(line, "~/plain is not in a Git repository")
	}
	t.Chdir("plain")
	check("on notion", "~/plain is not in a Git repository"+orName)
}
