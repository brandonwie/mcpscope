package audit_test

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
)

// texts joins everything that a review tells people.
func texts(got map[string]any) string {
	all := fmt.Sprint(got["explanation"])
	for _, c := range got["conflicts"].([]any) {
		all += fmt.Sprint("\n", c.(map[string]any)["message"], " ", c.(map[string]any)["remediation"])
	}
	return all
}

// Connecting puts a server into the settings of MCPScope, and those refuse some names and addresses.
// The review promised to handle them all.
func TestReviewLeavesOutWhatTheSettingsRefuse(t *testing.T) {
	webApp := newRepo(t, filepath.Join(isolatedHome(t), "web-app"))
	m := newManifest(nil)
	m.Servers["github"] = manifest.ServerConfig{Transport: "http", URL: "https://github.example.com/mcp", BrokerID: "linear", AuthTier: "broker"}
	m.Servers["figma"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.figma.com/mcp", AuthTier: "vendor_managed"}
	const refused = "MCPScope cannot use its name or address"
	for _, tc := range []struct{ name, url, why string }{
		{"notion", "https://mcp.notion.com/mcp", ""},
		{"my notion", "https://notion.example.com/mcp", refused},
		{"team/notion", "https://notion.example.com/mcp", refused},
		{strings.Repeat("n", 65), "https://notion.example.com/mcp", refused},
		{"linear", "https://mcp.linear.app/mcp", refused}, // another server has this name inside MCPScope
		{"sentry", "http://sentry.example.com/mcp", refused},
		{"sentry", "wss://sentry.example.com/mcp", refused},
		{"sentry", "https:///mcp", refused},
		{"sentry", "https://hunter2horse@sentry.example.com/mcp", "its key is in the file"},
		{"sentry", "https://sentry.example.com/mcp#token=hunter2horse", "its key is in the file"},
		{"sentry", "${SENTRY_URL}", "the agent fills in its key or address"},
		{"figma", "https://mcp.figma.com/mcp", "MCPScope leaves its sign-in to the agents"},
	} {
		write(t, filepath.Join(webApp, ".mcp.json"), mcpJSON(fmt.Sprintf(`%q:{"type":"http","url":%q}`, tc.name, tc.url)))
		want := "MCPScope will handle: " + tc.name + "."
		if tc.why != "" {
			want = "Stays as it is: " + tc.name + " (" + tc.why + ")."
		}
		if text := texts(review(t, webApp, m)); !strings.Contains(text, want) || tc.why != "" && strings.Contains(text, "will handle") || strings.Contains(text, "hunter2horse") {
			t.Errorf("%s: %s", tc.url, text)
		}
	}
}

// Many people keep their home folder in Git. Connecting it would change the settings that the agents
// use in every folder, so no review may recommend it.
func TestReviewNeverRecommendsTheHomeFolder(t *testing.T) {
	home := newRepo(t, isolatedHome(t))
	webApp := filepath.Join(home, "dev", "web-app")
	write(t, filepath.Join(webApp, ".mcp.json"), mcpJSON(notionEntry))
	write(t, filepath.Join(home, ".mcp.json"), mcpJSON(notionEntry))
	write(t, filepath.Join(home, ".codex", "config.toml"), codexRemote)
	for _, tc := range []struct {
		dir       string
		connected map[string]manifest.RepoConfig
		says      string
	}{
		{home, nil, "This is your home folder. Its settings belong to all your projects."},
		{webApp, nil, "This folder has no Git repository of its own."},
		{home, map[string]manifest.RepoConfig{"home": {Path: home, Vendors: []string{"codex"}}}, "home is your home folder. Its settings belong to all your projects, so disconnect it with: `mcpscope remove-repo home --clean`."},
	} {
		got := review(t, tc.dir, newManifest(tc.connected))
		if text := texts(got); !strings.Contains(text, tc.says) || strings.Contains(text, "mcpscope adopt") {
			t.Errorf("%s: %s", tc.dir, text)
		}
		if got["recommended_action"] != "none" || got["main_worktree"] == home && tc.dir != home {
			t.Errorf("%s: %v, %v", tc.dir, got["recommended_action"], got["main_worktree"])
		}
		if tc.connected == nil && got["can_adopt_safe"] != false {
			t.Errorf("%s can be connected", tc.dir)
		}
	}
}

// Somebody moved the main folder. `git init` was the wrong advice for its worktree.
func TestReviewBringsAMovedRepositoryBack(t *testing.T) {
	home := isolatedHome(t)
	webApp, moved, worktree := newRepo(t, filepath.Join(home, "web-app")), filepath.Join(home, "dev", "web-app"), filepath.Join(home, "web-app-login")
	git(t, "-C", webApp, "worktree", "add", "-q", "-b", "login", worktree)
	if err := os.Mkdir(filepath.Dir(moved), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(webApp, moved); err != nil {
		t.Fatal(err)
	}
	for _, connected := range []map[string]manifest.RepoConfig{nil, {"web-app-login": {Path: worktree, Vendors: []string{"claude"}}}} {
		text := texts(review(t, worktree, newManifest(connected)))
		if !strings.Contains(text, "is not in its old place any more. Git looks for it at ~/web-app/.git/worktrees/web-app-login.") || strings.Contains(text, "git init") {
			t.Errorf("%s", text)
		}
	}
	_, command, _ := strings.Cut(texts(review(t, worktree, newManifest(nil))), "`")
	command, _, _ = strings.Cut(command, "`")
	repair := exec.Command("sh", "-c", command)
	repair.Dir = moved
	if out, err := repair.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", command, err, out)
	}
	if text := texts(review(t, worktree, newManifest(nil))); !strings.Contains(text, "This is a worktree of the repository ~/dev/web-app. Connect that folder instead") {
		t.Errorf("after %s: %s", command, text)
	}
}

// The advice for a bare repository was `git init`, which makes a second repository in the first one.
func TestReviewNeverWantsGitInitInABareRepository(t *testing.T) {
	home := isolatedHome(t)
	webApp, bare, worktree := newRepo(t, filepath.Join(home, "web-app")), filepath.Join(home, "bare.git"), filepath.Join(home, "web-app-login")
	git(t, "clone", "-q", "--bare", webApp, bare)
	says := func(connected map[string]manifest.RepoConfig, want string) {
		t.Helper()
		got := review(t, bare, newManifest(connected))
		if text := texts(got); !strings.Contains(text, want) || strings.Contains(text, "git init") || got["recommended_action"] != "none" {
			t.Errorf("%v: %s\nwant %s", got["recommended_action"], text, want)
		}
	}
	const why = "This folder is a bare Git repository, so no agent works in it. "
	says(nil, why+"Make a worktree of it with `git worktree add`, and connect that one.")
	git(t, "-C", bare, "worktree", "add", "-q", "-b", "login", worktree)
	says(nil, why+"Connect one of its worktrees with: `mcpscope adopt ~/web-app-login`.")
	says(map[string]manifest.RepoConfig{"web-app-login": {Path: worktree, Vendors: []string{"claude"}}}, why+"Use one of its worktrees, which are connected as web-app-login.")
	says(map[string]manifest.RepoConfig{"old": {Path: bare, Vendors: []string{"claude"}}},
		"old is connected, but its folder is a bare Git repository, so no agent works in it. Disconnect it with: `mcpscope remove-repo old --clean`.")
}

// The files of a folder that somebody moved still lead to MCPScope. A connect brings these servers along,
// but cannot replace a separate account in another agent under the same name.
func TestReviewOfAFolderThatWasConnected(t *testing.T) {
	webApp := newRepo(t, filepath.Join(isolatedHome(t), "web-app"))
	routed := func(name string) string {
		return `"` + name + `":{"type":"http","url":"http://127.0.0.1:8787/mcp/r/web-app/s/` + name + `"}`
	}
	write(t, filepath.Join(webApp, ".mcp.json"), `{"_comment":"mcpscope-generated","mcpServers":{`+routed("notion")+`,`+routed("linear")+`}}`)
	got := review(t, webApp, newManifest(nil))
	const want = "The config files point to MCPScope, but this folder is not connected. Connect it, so that MCPScope keeps them up to date. " +
		"MCPScope will handle: notion. MCPScope does not have these servers any more, so connecting removes their entries: linear."
	if got["explanation"] != want || got["recommended_action"] != "adopt" {
		t.Errorf("%v: %v", got["recommended_action"], got["explanation"])
	}
	const notion = "[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n"
	write(t, filepath.Join(webApp, ".codex", "config.toml"), notion)
	if text := review(t, webApp, newManifest(nil))["explanation"].(string); !strings.Contains(text, "MCPScope will handle: notion.") || strings.Contains(text, "Stays as it is") {
		t.Errorf("%s", text)
	}
	write(t, filepath.Join(webApp, ".codex", "config.toml"), notion+"http_headers = { X-Key = \"hunter2horse\" }\n")
	got = review(t, webApp, newManifest(nil))
	if text := got["explanation"].(string); got["recommended_action"] != "none" || !strings.Contains(text, "different account") || strings.Contains(text, "hunter2horse") {
		t.Error("a moved route must not displace the key in Codex")
	}

	// Codex has the address of a server that MCPScope lost, so nothing goes away.
	write(t, filepath.Join(webApp, ".codex", "config.toml"), codexRemote)
	if text := review(t, webApp, newManifest(nil))["explanation"].(string); !strings.Contains(text, "MCPScope will handle: linear, notion.") || strings.Contains(text, "any more") {
		t.Errorf("%s", text)
	}

	// While its old entry is there, connecting starts with the agents and switches of that one. MCPScope
	// answers for a server that is off too, so an own entry with its name cannot stay.
	write(t, filepath.Join(webApp, ".codex", "config.toml"), codexLocal)
	write(t, filepath.Join(webApp, ".mcp.json"), `{"_comment":"mcpscope-generated","mcpServers":{`+routed("notion")+`,`+routed("linear")+`,`+postgresEntry+`}}`)
	if err := os.Symlink("mine", filepath.Join(webApp, ".agents")); err != nil {
		t.Fatal(err)
	}
	m := newManifest(map[string]manifest.RepoConfig{"web-app": {Path: "/srv/web-app", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{
		"notion": {}, "postgres-local": {}, "sentry": {Enabled: true, Exposure: "gateway"},
	}}})
	m.Servers["postgres-local"] = manifest.ServerConfig{Transport: "stdio", Command: "postgres-mcp"}
	m.Servers["sentry"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.sentry.dev/mcp", AuthTier: "broker"}
	const moved = "There are MCP settings here already, so MCPScope makes a backup first. MCPScope will handle: postgres-local, sentry. " +
		"MCPScope does not have these servers any more, so connecting removes their entries: linear."
	if got := review(t, webApp, m); got["explanation"] != moved || got["can_adopt_safe"] != true || got["requires_takeover"] != true {
		t.Errorf("%v: %v", got["requires_takeover"], got["explanation"])
	}

	// It can have only agents whose files Git shares by now.
	git(t, "-C", webApp, "add", ".codex")
	m.Repos["web-app"] = manifest.RepoConfig{Path: "/srv/web-app", Vendors: []string{"codex"}}
	const shared = "MCPScope cannot connect this folder yet. Git shares the config files of all its agents, and MCPScope does not change shared files. " +
		"You can connect read only: `mcpscope adopt ~/web-app --shadow`."
	if got := review(t, webApp, m); got["explanation"] != shared || got["recommended_action"] != "none" {
		t.Errorf("%v: %v", got["recommended_action"], got["explanation"])
	}
}

// With a rule for it in .gitignore, Git would see the file that MCPScope writes, so Claude Code gets its
// servers through its own settings. It prefers them, so the same server in .mcp.json goes around nothing.
func TestReviewOfAFileThatGitWouldSee(t *testing.T) {
	home := isolatedHome(t)
	p := place{home, newRepo(t, filepath.Join(home, "web-app")), manifest.DefaultStateDir()}
	if err := manifest.Save(filepath.Join(p.state, "manifest.json"), newManifest(nil)); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(p.repo, ".gitignore"), "!.mcp.json\n")
	write(t, filepath.Join(p.repo, ".mcp.json"), mcpJSON(notionEntry))
	p.connect(t, migrate.AdoptOptions{TakeoverForeign: true, Vendors: []string{"claude"}, ClaudeLocalFallback: true})
	got := review(t, p.repo, p.load(t))
	if got["explanation"] != "web-app is already connected. Its config files point to MCPScope. Test a server to be sure." ||
		got["migration_state"] != "proxied" || got["requires_takeover"] != false || len(got["conflicts"].([]any)) != 0 {
		t.Errorf("%v: %v\n%v", got["migration_state"], got["explanation"], got["conflicts"])
	}

	// Without the entry in the settings, Claude Code really uses the one in the file.
	write(t, filepath.Join(home, ".claude.json"), "{}")
	if text := review(t, p.repo, p.load(t))["explanation"].(string); !strings.Contains(text, "agents still go around MCPScope with notion (.mcp.json)") {
		t.Errorf("%s", text)
	}
}

// The old entry of a folder is the one that its agents still use. Otherwise all servers in its files are on.
func TestReviewFindsTheOldEntryOfAFolder(t *testing.T) {
	home := isolatedHome(t)
	const (
		notion = `"notion":{"type":"http","url":"http://127.0.0.1:8787/mcp/r/web-app/s/notion"}`
		shim   = `"notion":{"command":"mcpscope","args":["stdio-shim","--repo","web-app","--server","notion","--","notion-mcp"]}`
	)
	m := newManifest(map[string]manifest.RepoConfig{"web-app": {Path: "/srv/web-app", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"sentry": {Enabled: true}}}})
	m.Servers["sentry"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.sentry.dev/mcp", AuthTier: "broker"}
	for name, tc := range map[string]struct {
		files map[string]string
		setup setup
		found bool
	}{
		"an address":     {map[string]string{".mcp.json": mcpJSON(notion)}, nil, true},
		"the gateway":    {map[string]string{".mcp.json": mcpJSON(`"mcpscope":{"type":"http","url":"http://127.0.0.1:8787/mcp/r/web-app/gateway"}`)}, nil, true},
		"a local server": {map[string]string{".codex/config.toml": "[mcp_servers.notion]\ncommand = \"mcpscope\"\nargs = [\"stdio-shim\", \"--repo\", \"web-app\", \"--server\", \"notion\", \"--\", \"notion-mcp\"]\n"}, nil, true},
		"the settings of Claude": {nil, func(repo string) error {
			write(t, filepath.Join(home, ".claude.json"), `{"projects":{"`+repo+`":`+mcpJSON(shim)+`}}`)
			return nil
		}, true},
		"a very old address":   {map[string]string{".mcp.json": mcpJSON(`"notion":{"type":"http","url":"http://127.0.0.1:8787/mcp/s/notion"}`)}, nil, false},
		"an entry that is off": {map[string]string{".mcp.json": mcpJSON(strings.Replace(notion, `{"type"`, `{"disabled":true,"type"`, 1))}, nil, false},
		"a shared file":        {map[string]string{".mcp.json": mcpJSON(notion)}, share(".mcp.json"), false},
		"a file behind another": {map[string]string{
			"opencode.json":           `{"mcp":{"servers":{"notion":{"type":"remote","url":"http://127.0.0.1:8787/mcp/r/web-app/s/notion"}}}}`,
			".opencode/opencode.json": `{"mcp":{"servers":{"notion":{"type":"local","command":["notion-mcp"]}}}}`,
		}, nil, false},
	} {
		webApp := newRepo(t, filepath.Join(home, strings.ReplaceAll(name, " ", "-"), "web-app"))
		for rel, body := range tc.files {
			write(t, filepath.Join(webApp, rel), body)
		}
		if tc.setup != nil {
			if err := tc.setup(webApp); err != nil {
				t.Fatal(err)
			}
		}
		if text := review(t, webApp, m)["explanation"].(string); strings.Contains(text, "MCPScope will handle: sentry.") != tc.found {
			t.Errorf("%s: %s", name, text)
		}
	}
}

// Codex does not start in a folder when its own settings have a command for a server and the file in
// the folder has an address, or the other way round. So connecting refuses that, and the review names it.
func TestReviewNamesAServerThatWouldStopCodex(t *testing.T) {
	home := isolatedHome(t)
	webApp := newRepo(t, filepath.Join(home, "web-app"))
	write(t, filepath.Join(webApp, ".mcp.json"), mcpJSON(notionEntry, `"postgres-local":{"command":"mcpscope","args":["stdio-shim","--repo","web-app","--server","postgres-local","--","postgres-mcp"]}`))
	const (
		command = "[mcp_servers.%s]\nenabled = false\ncommand = \"my-mcp\"\n"
		address = "[mcp_servers.%s]\nurl = \"https://mcp.example.com/mcp\"\n"
		clash   = "Codex has %s for %s in ~/.codex/config.toml, and MCPScope would give it %s. Codex does not start in a folder with both. " +
			"Remove it there with `codex mcp remove %[2]s`, or connect without Codex: `mcpscope adopt ~/web-app --takeover-foreign --vendors "
	)
	notion := fmt.Sprintf(clash, "a command", "notion", "an address")
	on, gateway := map[string]manifest.ServerToggle{"notion": {Enabled: true}}, map[string]manifest.ServerToggle{"notion": {Enabled: true, Exposure: "gateway"}}
	for _, tc := range []struct {
		name, settings string
		repo           *manifest.RepoConfig // nil when MCPScope does not know the folder
		says           string
	}{
		{"a command", fmt.Sprintf(command, "notion"), nil, "MCPScope cannot connect this folder yet. " + notion + "agy,claude,opencode`."},
		{"a command for a server that nobody has here", fmt.Sprintf(command, "linear"), nil, ""},
		{"the same address", fmt.Sprintf(address, "notion"), nil, ""},
		{"an address", fmt.Sprintf(address, "postgres-local"), nil, "MCPScope cannot connect this folder yet. " + fmt.Sprintf(clash, "an address", "postgres-local", "a command") + "agy,claude,opencode`."},
		{"a connected folder", fmt.Sprintf(command, "notion"), &manifest.RepoConfig{Vendors: []string{"claude", "codex"}}, notion + "claude`. Then: Let MCPScope take it over after a backup: "},
		{"a server that is on the list already", fmt.Sprintf(command, "notion"), &manifest.RepoConfig{Vendors: []string{"claude", "codex"}, Servers: on}, ""},
		{"a folder without Codex", fmt.Sprintf(command, "notion"), &manifest.RepoConfig{Vendors: []string{"claude"}}, ""},
		{"a moved folder", fmt.Sprintf(command, "notion"), &manifest.RepoConfig{Path: "/srv/web-app", Vendors: []string{"claude", "codex"}, Servers: on}, "MCPScope cannot connect this folder yet. " + notion + "claude`."},
		{"a command with the name of MCPScope", fmt.Sprintf(command, "mcpscope"), nil, "MCPScope cannot connect this folder yet. " + fmt.Sprintf(clash, "a command", "mcpscope", "an address") + "agy,claude,opencode`."},
		{"an address with the name of MCPScope", fmt.Sprintf(address, "mcpscope"), nil, ""},
		{"the name of MCPScope in a connected folder", fmt.Sprintf(command, "mcpscope"), &manifest.RepoConfig{Vendors: []string{"claude", "codex"}, Servers: on}, ""},
		{"the name of MCPScope in a moved folder without the gateway", fmt.Sprintf(command, "mcpscope"), &manifest.RepoConfig{Path: "/srv/web-app", Vendors: []string{"claude", "codex"}, Servers: on, Gateway: new(bool)}, ""},
		{"a moved folder where Codex asks the gateway", fmt.Sprintf(command, "notion"), &manifest.RepoConfig{Path: "/srv/web-app", Vendors: []string{"claude", "codex"}, Servers: gateway}, ""},
	} {
		write(t, filepath.Join(home, ".codex", "config.toml"), tc.settings)
		m := newManifest(nil)
		m.Servers["postgres-local"] = manifest.ServerConfig{Transport: "stdio", StdioMode: "direct", Command: "postgres-mcp"}
		if tc.repo != nil {
			tc.repo.Path = cmp.Or(tc.repo.Path, webApp)
			m.Repos = map[string]manifest.RepoConfig{"web-app": *tc.repo}
		}
		got := review(t, webApp, m)
		text := texts(got)
		if !strings.Contains(text, tc.says) || strings.Contains(text, "does not start") != (tc.says != "") || strings.Contains(text, "cannot update") {
			t.Errorf("%s: %s", tc.name, text)
		}
		if blocked := got["in_manifest"] == false && tc.says != ""; blocked != (got["recommended_action"] == "none") || blocked == (got["can_adopt_safe"] == true) {
			t.Errorf("%s: %v, %v", tc.name, got["recommended_action"], got["can_adopt_safe"])
		}
	}
}

// On a Mac, ~/DEV/Web-App is ~/dev/web-app. The review offered to connect it a second time.
func TestReviewKnowsAFolderByItsOtherName(t *testing.T) {
	home := isolatedHome(t)
	webApp, worktree := newRepo(t, filepath.Join(home, "dev", "web-app")), filepath.Join(home, "dev", "web-app-login")
	git(t, "-C", webApp, "worktree", "add", "-q", "-b", "login", worktree)
	other := filepath.Join(home, "DEV", "Web-App")
	if _, err := os.Stat(other); err != nil {
		t.Skip("this file system has other folders for other letters")
	}
	m := newManifest(map[string]manifest.RepoConfig{"web-app": {Path: webApp, Vendors: []string{"claude"}}})
	if got := review(t, other, m); got["in_manifest"] != true || got["slug"] != "web-app" || got["repo_path"] != webApp || got["recommended_action"] != "verify" {
		t.Errorf("in_manifest %v, slug %v, repo_path %v: %v", got["in_manifest"], got["slug"], got["repo_path"], got["explanation"])
	}
	m.Repos["web-app"] = manifest.RepoConfig{Path: other, Vendors: []string{"claude"}}
	if got := review(t, worktree, m)["worktree_of"]; got != "web-app" {
		t.Errorf("the worktree belongs to %v", got)
	}
}

// Without an answer from Git, nobody knows which files it shares. The review said that it shares all.
func TestReviewWithoutAnAnswerFromGit(t *testing.T) {
	webApp := newRepo(t, filepath.Join(isolatedHome(t), "web-app"))
	write(t, filepath.Join(webApp, ".mcp.json"), mcpJSON(notionEntry))
	check := func(says string) {
		t.Helper()
		got := review(t, webApp, newManifest(nil))
		text := texts(got)
		if got["recommended_action"] != "none" || got["can_adopt_safe"] != false || !strings.Contains(text, "MCPScope cannot connect this folder yet. "+says) || strings.Contains(text, "shared") {
			t.Errorf("%v: %s", got["recommended_action"], text)
		}
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1") // it can trust every folder
	t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
	check("Git gives no answer for it: ")
	t.Setenv("PATH", t.TempDir())
	check("Install Git first")
}

// The hash stands for what somebody agreed to. It stayed the same although the answer changed, so a
// connect with it did something else.
func TestPlanHashFollowsTheAnswer(t *testing.T) {
	webApp := newRepo(t, filepath.Join(isolatedHome(t), "web-app"))
	write(t, filepath.Join(webApp, ".mcp.json"), mcpJSON(notionEntry, postgresEntry))
	hash := func(m *manifest.Manifest) any { return review(t, webApp, m)["plan_sha256"] }
	first, m := hash(newManifest(nil)), newManifest(map[string]manifest.RepoConfig{"api-server": {Path: "/srv/api-server", Vendors: []string{"claude"}}})
	m.Servers["linear"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.linear.app/mcp", AuthTier: "broker"}
	if hash(m) != first {
		t.Error("another repository and another server changed the hash")
	}
	m.Servers["notion"] = manifest.ServerConfig{Transport: "http", URL: "https://notion.example.com/mcp", AuthTier: "broker"}
	if hash(m) == first {
		t.Error("MCPScope leaves notion alone now, but the hash is the same")
	}
	git(t, "-C", webApp, "add", ".mcp.json")
	if hash(newManifest(nil)) == first {
		t.Error("Git shares the file now, but the hash is the same")
	}
}

// Connecting removes only the global copies of servers that it takes over. For all others, the review
// offered a command that changed nothing, and warned that agents could load them twice.
func TestReviewOffersToRemoveOnlyWhatItCanRemove(t *testing.T) {
	home := isolatedHome(t)
	write(t, filepath.Join(home, ".claude.json"), mcpJSON(notionEntry))
	for name, body := range map[string]string{
		"no servers":            "",
		"a local server":        mcpJSON(postgresEntry),
		"another server":        mcpJSON(`"linear":{"type":"http","url":"https://mcp.linear.app/mcp"}`),
		"its own server for it": mcpJSON(`"notion":{"type":"http","url":"https://mcp.notion.com/mcp","headers":{"Authorization":"Bearer hunter2horse"}}`),
	} {
		webApp := newRepo(t, filepath.Join(home, strings.ReplaceAll(name, " ", "-"), "web-app"))
		if body != "" {
			write(t, filepath.Join(webApp, ".mcp.json"), body)
		}
		got := review(t, webApp, newManifest(nil))
		text, has := texts(got), strings.HasPrefix(name, "its own")
		if !strings.Contains(text, "Remove notion there by hand if no other repository needs it.") || strings.Contains(text, "--prune-global") {
			t.Errorf("%s: %s", name, text)
		}
		if twice := strings.Contains(text, "twice"); twice != has || (got["migration_state"] == "shadowed") != has {
			t.Errorf("%s: %v: %s", name, got["migration_state"], text)
		}
		if !has && !strings.Contains(text, "Agents also get servers around MCPScope, from their own settings: notion (Claude Code).") {
			t.Errorf("%s: %s", name, text)
		}
	}
}

// B3 writes its files again after a connect. It can also own only files that MCPScope does not need.
func TestReviewSeesB3InEveryFile(t *testing.T) {
	home := isolatedHome(t)
	const b3 = `{"_owner":"b3-managed-mcp-ids-v1: notion","mcpServers":{"notion":{"command":"notion-mcp"}}}`
	for n, tc := range []struct {
		file, more string
		agents     []string // of a connected folder
	}{
		{".cursor/mcp.json", "", nil},
		{".vscode/mcp.json", "", nil},
		{".cursor/mcp.json", "", []string{}},
		{".cursor/mcp.json", "", []string{"claude"}},
		{".cursor/mcp.json", ".mcp.json", nil}, // a damaged file is in the way
	} {
		webApp := newRepo(t, filepath.Join(home, fmt.Sprint(n), "web-app"))
		write(t, filepath.Join(webApp, tc.file), b3)
		if tc.more != "" {
			write(t, filepath.Join(webApp, tc.more), "{oops")
		}
		var repos map[string]manifest.RepoConfig
		if tc.agents != nil {
			repos = map[string]manifest.RepoConfig{"web-app": {Path: webApp, Vendors: tc.agents}}
		}
		text := texts(review(t, webApp, newManifest(repos)))
		if !strings.Contains(text, "B3 also manages this repository.") || !strings.Contains(text, "B3 manages ~/"+fmt.Sprint(n)+"/web-app/"+tc.file) || !strings.Contains(text, "MCPScope does not need this file.") {
			t.Errorf("%+v: %s", tc, text)
		}
	}
}

// The servers of a file that nobody can read are missing in the review, so it has to say that.
func TestReviewNamesTheFilesThatItCannotRead(t *testing.T) {
	webApp := newRepo(t, filepath.Join(isolatedHome(t), "web-app"))
	write(t, filepath.Join(webApp, ".cursor", "mcp.json"), `{"mcpServers":{"notion":}}`)
	write(t, filepath.Join(webApp, ".vscode", "mcp.json"), "{\n  // VS Code allows this\n  \"servers\": {\"postgres-local\": {\"command\": \"postgres-mcp\"},}\n}")
	got := review(t, webApp, newManifest(nil))
	want := "Nothing is in the way. You can connect it. Stays as it is: postgres-local (local server). MCPScope cannot read .cursor/mcp.json (line 1: a value is missing or needs double quotes), so the servers in there are missing here."
	if got["explanation"] != want || got["can_adopt_safe"] != true {
		t.Errorf("%v", got["explanation"])
	}
}
