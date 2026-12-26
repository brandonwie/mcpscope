package main

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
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
		refuses(t, name+"api-server-fix", "is a linked worktree", "add --confirm worktree\nTo connect the whole repository instead: mcpscope adopt ~/api-server")
		refuses(t, name+"plain", "~/plain is not a Git repository", "git init", "--shadow")
		refuses(t, name+"nothing-here", "~/nothing-here is not a folder")
	}
	refuses(t, "add-repo plain", "mcpscope adopt ~/plain --shadow")
	if out := succeeds(t, "adopt api-server-fix --dry-run --json"); !strings.Contains(out, `"code": "worktree"`) {
		t.Errorf("the dry run does not name what to confirm: %s", out)
	}
	succeeds(t, "adopt plain --shadow", "Connected plain read only")
	succeeds(t, "add-repo api-server-fix --confirm worktree --servers notion", "Connected api-server-fix")
	if _, err := os.Stat("api-server/.mcp.json"); err == nil {
		t.Error("a worktree with its own entry changed the main folder")
	}
}

// Some people have their home folder in Git, for the settings in it. That makes it no repository
// of the folders in it.
func TestConnectBelowAHomeInGit(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	git(t, home, "init", "-q")
	if err := os.MkdirAll("plain", 0o755); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"adopt plain", "add-repo plain"} {
		_, err := captureRun(t, strings.Fields(line)...)
		if err == nil || !strings.Contains(err.Error(), "~/plain is not a Git repository") || strings.Contains(err.Error(), "adopt ~") {
			t.Errorf("%s: %v", line, err)
		}
	}
	succeeds(t, "adopt api-server", "Connected api-server.") // a repository of its own
}

// A worktree of a connected repository has its servers already. Only adopt can hand them over.
func TestConnectAWorktreeOfAConnectedRepository(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	addWorktree(t, "web-app", filepath.Join(home, "web-app-fix"))
	succeeds(t, "render")
	const own = "mcpscope adopt ~/web-app-fix --confirm worktree"
	for _, line := range []string{"add-repo web-app-fix", "add-repo web-app-fix --confirm worktree"} {
		refuses(t, line, "web-app-fix is a worktree of web-app, and MCPScope already keeps its config files up to date", own)
	}
	_, err := captureRun(t, "adopt", "web-app-fix")
	if err == nil || !strings.Contains(err.Error(), "is a worktree of web-app") || strings.Contains(err.Error(), "instead: mcpscope adopt ~/web-app") {
		t.Errorf("it advises to connect a connected repository: %v", err)
	}
	succeeds(t, strings.TrimPrefix(own, "mcpscope "), "through MCPScope: linear")
	if got := readManifest(t, path).Repos["web-app-fix"]; !got.Servers["linear"].Enabled || got.Worktrees != "none" {
		t.Errorf("%+v", got)
	}
}

// A worktree goes back to its main repository, but its owner can have a server there with the same name. The
// report said that all of its agents get the servers.
func TestRemoveRepoNamesWhatTheMainRepositoryCannotWrite(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	addWorktree(t, "web-app", filepath.Join(home, "web-app-fix"))
	succeeds(t, "render")
	succeeds(t, "adopt web-app-fix --confirm worktree")
	succeeds(t, "off linear --repo web-app-fix")
	text := readFile(t, "web-app-fix/.mcp.json")
	writeFile(t, "web-app-fix/.mcp.json", strings.Replace(text, `"mcpServers": {`, `"mcpServers": {"linear": {"command": "linear-mcp"},`, 1))
	succeeds(t, "remove-repo web-app-fix --clean", "It is a worktree of web-app, so its agents get the servers of web-app now.\n"+
		"  not for Claude Code: ~/web-app-fix/.mcp.json: it already has the entry linear, and MCPScope did not write it. Repair it with: mcpscope adopt ~/web-app --takeover-foreign\n"+
		"Undo with: mcpscope restore ")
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

	git(t, home, "init", "-q", "shop-7")
	for _, line := range []string{"adopt two/shop", "adopt shop-7", "adopt api-server --slug shop-9"} {
		if out := succeeds(t, line, "Connected"); strings.Contains(out, "its name is") {
			t.Errorf("%s: this name is no surprise:\n%s", line, out)
		}
	}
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

// A folder that somebody moved starts with the agents and the servers of its old entry.
func TestAdoptAMovedFolder(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	succeeds(t, "render")
	moved := filepath.Join(home, "work", "web-app")
	if err := os.Mkdir(filepath.Dir(moved), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(home, "web-app"), moved); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"adopt --dry-run --json " + moved, "adopt --json " + moved} {
		if rep := decode[migrate.AdoptReport](t, succeeds(t, line)); !slices.Equal(rep.Agents, []string{"claude", "codex"}) || !slices.Contains(rep.ServersOn, "linear") {
			t.Errorf("%s: agents %v, servers %v", line, rep.Agents, rep.ServersOn)
		}
	}
	if got := readManifest(t, path).Repos["web-app-2"]; !slices.Equal(got.Vendors, []string{"claude", "codex"}) || !got.Servers["linear"].Enabled {
		t.Errorf("%+v", got)
	}
}

// A server without its variables or headers would fail later, and nobody would know why.
func TestAddRepoLeavesOutWhatItCannotCopy(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	m := readManifest(t, path)
	m.Servers, m.Repos = map[string]manifest.ServerConfig{"linear": m.Servers["linear"]}, map[string]manifest.RepoConfig{}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	t.Chdir(home)
	writeFile(t, "servers.json", `{"mcpServers":{
		"postgres-local": {"command":"postgres-mcp","args":["--read-only"]},
		"playwright": {"command":"npx","env":{"LOG_LEVEL":"debug"}},
		"sentry": {"type":"http","url":"https://sentry.example.com/mcp","headers":{"X-Team":"web"}},
		"linear": {"type":"http","url":"https://linear.example.com/mcp","headers":{"X-Team":"web"}},
		"figma": {"command":"figma-mcp","env":{"FIGMA_API_KEY":"made-up-value"}}}}`)
	out := succeeds(t, "add-repo web-app --from-config servers.json --json")
	rep := decode[map[string]any](t, out)
	for key, want := range map[string][]any{"imported_servers": {"postgres-local"}, "skipped_secret_servers": {"figma"}, "skipped_incomplete_servers": {"playwright", "sentry"}} {
		if !reflect.DeepEqual(rep[key], want) {
			t.Errorf("%s is %v, want %v", key, rep[key], want)
		}
	}
	m = readManifest(t, path)
	if on := slices.Sorted(maps.Keys(m.Repos["web-app"].Servers)); !slices.Equal(on, []string{"linear", "postgres-local"}) || len(m.Servers) != 2 {
		t.Errorf("on: %v, servers: %v", on, m.Servers)
	}
	succeeds(t, "add-repo docs-site --from-config servers.json", "left out, because they need variables or headers that this command does not copy: playwright, sentry\n")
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

// The usual first day: the repository has a config file, and MCPScope does not know its servers.
// Only an entry that MCPScope takes over needs a question.
func TestAdoptWithAFileOfTheUser(t *testing.T) {
	for name, c := range map[string]struct {
		entry string
		says  string
		asks  bool
	}{
		"remote":        {`{"type":"http","url":"https://figma.example.com/mcp"}`, "through MCPScope: own", true},
		"local":         {`{"command":"npx","args":["-y","@playwright/mcp"]}`, "left as they are: own", false},
		"holds a key":   {`{"type":"http","url":"https://figma.example.com/mcp","headers":{"X-Api-Key":"made-up-value"}}`, "left as they are, because they hold a key: own", false},
		"other address": {`{"type":"http","url":"http://192.168.1.2/mcp"}`, "left as they are: own (MCPScope cannot use its name or address)", false},
		"known name":    {`{"type":"http","url":"https://figma.example.com/mcp"},"linear":{"type":"http","url":"https://other.example.com/mcp"}`, "left as they are: linear (MCPScope has another address for it)", true},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t)
			saveFixture(t, home)
			t.Chdir(home)
			const file = "api-server/.mcp.json"
			writeFile(t, file, `{"mcpServers":{"own":`+c.entry+`}}`)
			before := readFile(t, file)
			line := "adopt api-server --vendors claude"
			if c.asks {
				refuses(t, line, "~/api-server/.mcp.json: it already has the entry own, and MCPScope did not write it", "--takeover-foreign", "--shadow")
				line += " --takeover-foreign"
			}
			succeeds(t, line+" --dry-run", "Nothing was changed.", c.says, "writes in ~/api-server: .mcp.json\n")
			if readFile(t, file) != before || readManifest(t, manifest.DefaultManifestPath()).Repos["api-server"].Path != "" {
				t.Error("the dry run changed something")
			}
			succeeds(t, line, "Connected api-server.", c.says)
			if kept := strings.Contains(readFile(t, file), `"own":`+c.entry); kept == c.asks {
				t.Errorf("the config file has %s", readFile(t, file))
			}
		})
	}
}

// Git shares .mcp.json here, so MCPScope can use Claude Code's own settings, and go back again.
func TestAdoptWithTheClaudeFallback(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	writeFile(t, "api-server/.mcp.json", `{"mcpServers":{}}`)
	git(t, "api-server", "add", ".mcp.json")
	const line = "adopt api-server --vendors claude --servers notion"
	refuses(t, line, "~/api-server/.mcp.json: Git tracks this file", "mcpscope "+strings.Replace(line, "api-server", "~/api-server", 1)+" --claude-local-fallback")
	succeeds(t, line+" --claude-local-fallback --dry-run", "writes ~/.claude.json")
	succeeds(t, line+" --claude-local-fallback", "Connected api-server.")
	succeeds(t, "restore --last", "removed, because it was not there: ~/.claude.json\n")
	succeeds(t, line+" --claude-local-fallback")
	git(t, "api-server", "rm", "-q", "--cached", ".mcp.json")
	uses := func() bool { return readManifest(t, path).Repos["api-server"].ClaudeLocalFallback }
	succeeds(t, line)
	if !uses() {
		t.Error("connecting again forgot the choice")
	}
	for _, back := range []string{" --no-claude-local-fallback", " --claude-local-fallback=false"} {
		succeeds(t, line+" --claude-local-fallback")
		succeeds(t, line+back)
		if uses() {
			t.Errorf("%s changes nothing", back)
		}
	}
	_, err := captureRun(t, strings.Fields(line+" --claude-local-fallback --no-claude-local-fallback")...)
	var wrong *usageError
	if !errors.As(err, &wrong) {
		t.Errorf("both flags at once: %v", err)
	}
}

// Agents that a repository no longer has lose the entries of MCPScope, and only these.
func TestConnectWithFewerAgents(t *testing.T) {
	for _, command := range []string{"adopt", "add-repo"} {
		t.Run(command, func(t *testing.T) {
			home := testHome(t)
			saveFixture(t, home)
			t.Chdir(home)
			const file, own = "web-app/.codex/config.toml", "[mcp_servers.figma]\nurl = \"https://figma.example.com/mcp\"\n"
			writeFile(t, file, own)
			succeeds(t, "render")
			if !strings.Contains(readFile(t, file), "linear") {
				t.Fatal("Codex did not get linear")
			}
			succeeds(t, command+" web-app --vendors claude", "Connected web-app")
			if got := readFile(t, file); strings.Contains(got, "linear") || !strings.Contains(got, own) {
				t.Errorf("Codex has left, and its file is\n%s", got)
			}
		})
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
	succeeds(t, "adopt web-app --dry-run", "no config file has to change")
	succeeds(t, "adopt mobile-app", "No server goes through MCPScope yet. Turn one on with: mcpscope on <server> --repo mobile-app")
	succeeds(t, "adopt docs-site --shadow --confirm untrack", "Connected docs-site read only", "servers: linear")
	writeFile(t, "api-server/.codex/config.toml", "")
	git(t, "api-server", "add", ".codex/config.toml")
	refuses(t, "adopt api-server --vendors codex", "Git shares the config files of all these agents", "--shadow")
	succeeds(t, "adopt api-server --vendors claude,codex", "Connected api-server.", "not for Codex: ~/api-server/.codex/config.toml: Git shares this file")
}

// MCPScope answers for a server that is off here, so a takeover replaces the one of the owner. Then the agent has none, and
// no list of the report shows that.
func TestAdoptNamesAServerThatIsOff(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	addWorktree(t, "web-app", filepath.Join(home, "web-app-fix"))
	m := readManifest(t, path)
	m.Repos["web-app"].Servers["linear"], m.Repos["web-app"].Servers["notion"] = manifest.ServerToggle{}, manifest.ServerToggle{Enabled: true}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	const own = `"%s": {"type": "http", "url": "https://%s.example.com/mcp", "headers": {"X-Own": "key-1"}}`
	entry := func(name string) string { return strings.ReplaceAll(own, "%s", name) }
	writeFile(t, "web-app/.mcp.json", `{"mcpServers": {`+entry("linear")+`, `+entry("notion")+`, `+entry("figma")+`}}`)
	writeFile(t, "web-app/.codex/config.toml", "[mcp_servers.linear]\nurl = \"https://linear.example.com/mcp\"\nhttp_headers = { \"X-Own\" = \"key-1\" }\n")
	writeFile(t, "web-app-fix/.mcp.json", `{"mcpServers": {`+entry("linear")+`}}`)
	const line, gone = "adopt web-app --takeover-foreign", ": it loses your own entry linear, because linear is off here. The backup keeps it."
	wants := []string{"  note: ~/web-app/.mcp.json" + gone + "\n", "  note: ~/web-app/.codex/config.toml" + gone + "\n", "  note: ~/web-app-fix/.mcp.json" + gone + "\n"}
	succeeds(t, line+" --dry-run", wants...)
	if notes := decode[migrate.AdoptReport](t, succeeds(t, line+" --dry-run --json")).Notes; !slices.Contains(notes, "~/web-app/.mcp.json"+gone) {
		t.Errorf("the answer for a program has %q", notes)
	}
	out := succeeds(t, line, wants...)
	succeeds(t, line+" --dry-run", "no config file has to change")
	if again := succeeds(t, line); strings.Contains(again, "it loses") {
		t.Errorf("the second time there is nothing to lose:\n%s", again)
	}
	if succeeds(t, "restore "+restoreID(t, out)); !strings.Contains(readFile(t, "web-app/.mcp.json"), entry("linear")) {
		t.Errorf("the backup does not have it: %s", readFile(t, "web-app/.mcp.json"))
	}
}

// What a connect leaves alone, because it cannot read it, and what it turns on again were not in its report.
func TestAdoptNamesWhatItCannotReadAndWhatWasOff(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	const (
		off    = "[mcp_servers.linear]\nurl = \"https://linear.example.com/mcp\"\nenabled = false\n"
		line   = "adopt web-app --takeover-foreign"
		broken = "~/web-app/.cursor/mcp.json: MCPScope cannot read this file (line 1: the file ends too early, so a } or ] is missing), so the servers in it stay as they are."
		on     = "~/web-app/.codex/config.toml: linear is turned off in this file, but Codex gets it through MCPScope. The backup keeps your own entry."
	)
	writeFile(t, "web-app/.cursor/mcp.json", `{"mcpServers": {"figma": {"url": "https://figma.example.com/mcp"}`)
	writeFile(t, "web-app/.codex/config.toml", off)
	succeeds(t, line+" --dry-run", "  note: "+broken+"\n", "  note: "+on+"\n")
	if notes := decode[migrate.AdoptReport](t, succeeds(t, line+" --json")).Notes; !slices.Contains(notes, broken) || !slices.Contains(notes, on) {
		t.Errorf("the answer for a program has %q", notes)
	}
	if out := succeeds(t, line); strings.Contains(out, "turned off") {
		t.Errorf("linear is on there now:\n%s", out)
	}
	succeeds(t, "adopt docs-site --vendors claude", "Connected docs-site.\n  through MCPScope: linear\nNew agent sessions use it.\n")
	writeFile(t, "off.toml", off)
	succeeds(t, "add-repo api-server --from-config off.toml", "  note: linear is turned off in ~/off.toml, so it was left out.\n")
}

// A link of the owner in the place of a config folder is replaced. Only a restore brings it back, so a
// person must read about it before and after a connect, and again when the agent leaves.
func TestConnectNamesAReplacedLink(t *testing.T) {
	const before, stays = "  note: ~/mobile-app/.codex", "  ~/mobile-app/.codex: MCPScope replaced a link to ~/shared/codex here, and only a restore of that change brings it back.\n"
	for _, command := range []string{"adopt", "add-repo"} {
		t.Run(command, func(t *testing.T) {
			home := testHome(t)
			saveFixture(t, home)
			t.Chdir(home)
			writeFile(t, "shared/codex/config.toml", "model = \"o3\"\n")
			if err := os.Symlink(filepath.Join(home, "shared", "codex"), "mobile-app/.codex"); err != nil {
				t.Fatal(err)
			}
			succeeds(t, "adopt mobile-app --servers linear --takeover-foreign --dry-run", "Nothing was changed.", before)
			succeeds(t, "adopt mobile-app --servers linear --takeover-foreign", "Connected mobile-app.", before)
			succeeds(t, "adopt mobile-app --vendors claude --dry-run", "Nothing was changed.", "For the agents that leave, not everything would be as it was before MCPScope:\n"+stays)
			succeeds(t, command+" mobile-app --vendors claude", "Connected mobile-app", "\nFor the agents that left, not everything is as it was before MCPScope:\n"+stays)
		})
	}
}

// What leaves the global settings is named with its file.
func TestAdoptNamesWhatLeavesTheGlobalSettings(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	const linear = `{"mcpServers":{"linear":{"type":"http","url":"https://linear.example.com/mcp"}}`
	writeFile(t, ".claude.json", linear+`,"projects":{"`+home+`/web-app":`+linear+`}}}`)
	const line = "adopt web-app --prune-global"
	refuses(t, line, "This removes linear from ~/.claude.json", "--confirm prune")
	succeeds(t, line+" --dry-run", "Accept it with: --confirm prune")
	succeeds(t, line+" --confirm prune", "removed from your global settings: linear from ~/.claude.json for this folder, linear from ~/.claude.json")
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

	out := succeeds(t, "remove-repo web-app --clean", "Disconnected web-app, but not everything there is as it was before MCPScope:\n", "~/web-app/.mcp.json: Git tracks this file", "Take out by hand: linear")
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

// A command that takes the entries out is better than to do it by hand.
func TestWhatStaysNamesItsRepair(t *testing.T) {
	home := testHome(t)
	file := filepath.Join(home, "web-app", ".mcp.json")
	writeFile(t, file, `{"mcpServers":{"linear":{"type":"http","url":"http://127.0.0.1:8787/mcp/r/web-app/s/linear"}}}`)
	note := migrate.FileNote{Agent: "claude", Path: file, Reason: "its folder is connected as shop"}
	for repair, want := range map[string]string{
		"":                                  "  ~/web-app/.mcp.json: its folder is connected as shop. Take out by hand: linear\n",
		"mcpscope remove-repo shop --clean": "  ~/web-app/.mcp.json: its folder is connected as shop. Remove them with: mcpscope remove-repo shop --clean\n",
	} {
		note.Repair = repair
		if out, _ := capture(t, func() error { sayLeft([]migrate.FileNote{note}); return nil }); out != want {
			t.Errorf("%q, want %q", out, want)
		}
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

// A server from a config file comes without the settings that only its agent knows.
func TestAddRepoNamesTheSettingsThatItDoesNotCopy(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	writeFile(t, "servers.toml", "[mcp_servers.stripe]\nurl = \"https://stripe.example.com/mcp\"\nenabled_tools = [\"search\"]\n")
	const note = "MCPScope does not keep enabled_tools of stripe in ~/servers.toml."
	succeeds(t, "add-repo mobile-app --from-config servers.toml", "new servers in MCPScope: stripe\n", "  note: "+note+"\n")
	rep := decode[struct{ Notes []string }](t, succeeds(t, "add-repo api-server --from-config servers.toml --json"))
	if rep.Notes == nil || len(rep.Notes) != 0 { // MCPScope has this server already
		t.Errorf("%q", rep.Notes)
	}
}
