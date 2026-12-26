package main

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// texts returns the files of a repository. Of the files of Git it has only the one that MCPScope changes.
func texts(t *testing.T, repo string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(repo, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == ".git":
			path = filepath.Join(path, "info", "exclude")
			found[path] = readFile(t, path)
			return fs.SkipDir
		case !d.IsDir():
			found[path] = readFile(t, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// addedRepo is what a program reads of the answer of add-repo.
type addedRepo struct {
	BackupID  string   `json:"backup_id"`
	Imported  []string `json:"imported_servers"`
	Different []string `json:"skipped_different_servers"`
	Unusable  []string `json:"skipped_unusable_servers"`
}

// Like adopt, add-repo does everything or nothing, and a backup takes it back.
func TestAddRepoDoesAllOrNothing(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	writeFile(t, "mobile-app/.mcp.json", `{"mcpServers":{"figma":{"url":"https://figma.example.com/mcp"}}}`)
	before := texts(t, "mobile-app")
	if err := os.Mkdir("mobile-app/.codex", 0o500); err != nil { // so nobody can write a file into it
		t.Fatal(err)
	}
	refuses(t, "add-repo mobile-app --servers notion", "nothing was changed", "cannot change ~/mobile-app/.codex/config.toml: permission denied")
	if got := texts(t, "mobile-app"); !maps.Equal(got, before) || len(backupIDs(t)) != 0 {
		t.Errorf("it left the backups %v and the files %v", backupIDs(t), got)
	}
	if err := os.Chmod("mobile-app/.codex", 0o700); err != nil {
		t.Fatal(err)
	}

	for _, flag := range []string{"", " --no-render"} {
		id := decode[addedRepo](t, succeeds(t, "add-repo mobile-app --servers notion --json"+flag)).BackupID
		if ids := backupIDs(t); id == "" || ids[0] != id {
			t.Fatalf("the backup is %q, and there are %v", id, ids)
		}
		if changed := !maps.Equal(texts(t, "mobile-app"), before); changed != (flag == "") {
			t.Errorf("%s: the files changed: %v", flag, changed)
		}
		succeeds(t, "restore "+id, "Put mobile-app back")
		if got := texts(t, "mobile-app"); !maps.Equal(got, before) {
			t.Errorf("%s: after the restore there are %v", flag, got)
		}
	}
	out := succeeds(t, "add-repo web-app --vendors claude")
	succeeds(t, "restore "+restoreID(t, out), "Put web-app back")
	if got := readManifest(t, manifest.DefaultManifestPath()).Repos["web-app"].Vendors; !slices.Equal(got, []string{"claude", "codex"}) {
		t.Errorf("the agents are %v", got)
	}
}

// The files of a folder that somebody moved, or disconnected and did not clean, still lead to MCPScope.
// add-repo does not look at them, and they would lose their servers.
func TestAddRepoOfAFolderThatHasServers(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "on notion --repo web-app")
	addWorktree(t, "docs-site", filepath.Join(home, "docs-site-fix"))
	succeeds(t, "render --repo docs-site")
	succeeds(t, "remove-repo docs-site")
	if err := os.Mkdir("work", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename("web-app", "work/web-app"); err != nil {
		t.Fatal(err)
	}
	before := texts(t, "work/web-app")
	refuses(t, "add-repo work/web-app", "linear, notion", "mcpscope adopt ~/work/web-app")
	refuses(t, "add-repo work/web-app --slug shop --vendors claude --servers notion --no-render", ": linear.", "mcpscope adopt ~/work/web-app --slug shop --vendors claude")
	refuses(t, "add-repo docs-site", ": linear.", "mcpscope adopt ~/docs-site")
	refuses(t, "add-repo docs-site-fix --confirm worktree", ": linear.", "mcpscope adopt ~/docs-site-fix --confirm worktree")
	if !maps.Equal(texts(t, "work/web-app"), before) {
		t.Error("the refusal changed the files")
	}
	succeeds(t, "add-repo work/web-app --servers notion,linear", "Connected web-app-2", "through MCPScope: linear, notion")
}

// A server of the same name can be another one. A name that MCPScope cannot use must not stop the others.
func TestAddRepoImportsOnlyWhatFits(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	writeFile(t, "servers.json", `{"mcpServers":{
		"notion": {"type":"http","url":"https://Notion.example.com/mcp/"},
		"linear": {"type":"http","url":"https://other.example.com/mcp"},
		"playwright": {"command":"npx","args":["-y","@playwright/mcp","--headless"]},
		"github": {"command":"github-mcp"},
		"My Server": {"type":"http","url":"https://my.example.com/mcp"},
		"figma": {"type":"http","url":"https://figma.example.com/mcp"}}}`)
	const line = "add-repo api-server --from-config servers.json"
	rep := decode[addedRepo](t, succeeds(t, line+" --json"))
	if !slices.Equal(rep.Imported, []string{"figma"}) || !slices.Equal(rep.Different, []string{"github", "linear", "playwright"}) || !slices.Equal(rep.Unusable, []string{"My Server"}) {
		t.Errorf("%+v", rep)
	}
	m := readManifest(t, path)
	if on := slices.Sorted(maps.Keys(m.Repos["api-server"].Servers)); !slices.Equal(on, []string{"figma", "notion"}) || m.Servers["linear"].URL != "https://linear.example.com/mcp" {
		t.Errorf("on: %v, linear: %+v", on, m.Servers["linear"])
	}
	succeeds(t, line, "through MCPScope: figma, notion\n", "MCPScope has another address or command for it: github, linear, playwright\n", "cannot use its name or address: My Server\n")
}

func TestAddRepoWithADamagedFile(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	writeFile(t, "broken.json", `{"mcpServers":{"x":`)
	refuses(t, "add-repo api-server --from-config broken.json", "cannot read the servers of ~/broken.json: ")
	writeFile(t, "config.toml", "[mcp_servers.figma]\nurl = \n")
	refuses(t, "add-repo api-server --from-config config.toml", "cannot read the servers of ~/config.toml: line 2")
	writeFile(t, "empty.json", `{"mcpServers":{}}`) // this was never an error
	succeeds(t, "add-repo api-server --from-config empty.json", "Connected api-server", "~/empty.json has no servers")
}

// The key of this server stays with Codex, so MCPScope could not sign in there.
func TestAddRepoLeavesAServerWithItsOwnKey(t *testing.T) {
	saveFixture(t, testHome(t))
	t.Chdir(os.Getenv("HOME"))
	writeFile(t, "config.toml", "[mcp_servers.figma]\nurl = \"https://figma.example.com/mcp\"\nbearer_token_env_var = \"FIGMA_KEY\"\n")
	succeeds(t, "add-repo api-server --from-config config.toml", "need variables or headers that this command does not copy: figma")
	if _, ok := readManifest(t, manifest.DefaultManifestPath()).Servers["figma"]; ok {
		t.Error("MCPScope has the server without its key")
	}
}

// Codex does not start in a folder when its own settings have a command for a server, and the folder an address.
func TestAddRepoKeepsCodexWorking(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	writeFile(t, ".codex/config.toml", "[mcp_servers.notion]\ncommand = \"notion-mcp\"\n")
	before := texts(t, "mobile-app")
	refuses(t, "add-repo mobile-app --servers notion", "Codex does not start in a folder with both", "codex mcp remove notion")
	if !maps.Equal(texts(t, "mobile-app"), before) {
		t.Error("the refusal changed the files")
	}
	succeeds(t, "add-repo mobile-app --servers notion --vendors claude", "through MCPScope: notion")
}

// The last sentence says what is still to do.
func TestAddRepoSaysWhatIsLeftToDo(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "add-repo api-server", "No server goes through MCPScope yet. Turn one on with: mcpscope on <server> --repo api-server\n", "Undo with: mcpscope restore ")
	succeeds(t, "add-repo mobile-app --servers notion --no-render", "This command wrote no config files. A running service may write them shortly. To write them now: mcpscope render --repo mobile-app\n")
	succeeds(t, "add-repo api-server --servers notion", "through MCPScope: notion\nNew agent sessions use it.\n")
	succeeds(t, "add-repo docs-site --servers github", "through MCPScope: linear\n", "  each agent connects to github by itself, so MCPScope has no part in it. Turn it on or off in the settings of the agents.\nNew agent sessions")
}

// An agent that leaves takes its entries with it, also one that somebody had changed.
func TestAddRepoNamesTheChangesThatGoAway(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "render")
	text := readFile(t, "web-app/.mcp.json")
	writeFile(t, "web-app/.mcp.json", strings.Replace(text, `"linear": {`, `"linear": {"timeout": 30000,`, 1))
	succeeds(t, "add-repo web-app --vendors codex", "  note: ~/web-app/.mcp.json: somebody changed the entry linear after MCPScope wrote it. Only the backup has that now.\n", "Undo with: mcpscope restore ")
}

func TestAddRepoChecksTheOtherFilesToo(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	writeFile(t, "mobile-app/.mcp.json", `{"mcpServers":{"figma":{"command":"postgres-local"}}}`)
	writeFile(t, "mobile-app/.codex/config.toml", "[mcp_servers.figma]\nurl = \"https://figma.example.org/mcp\"\n")
	before := readFile(t, path)
	writeFile(t, "servers.json", `{"mcpServers":{"figma":{"url":"https://figma.example.org/mcp"}}}`)
	for _, flags := range []string{"claude,codex --from-config mobile-app/.codex/config.toml --no-render", "claude --from-config servers.json"} {
		refuses(t, "add-repo mobile-app --vendors "+flags, "figma", "different names")
		if readFile(t, path) != before {
			t.Fatal("saved the conflicting settings")
		}
	}
}
