package audit_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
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
		{home, map[string]manifest.RepoConfig{"home": {Path: home, Vendors: []string{"codex"}}}, "home is your home folder. Its settings belong to all your projects, so disconnect it with: mcpscope remove-repo home --clean"},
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
	on := map[string]manifest.ServerToggle{"notion": {Enabled: true}}
	for _, tc := range []struct {
		name, settings string
		repo           *manifest.RepoConfig // nil for a folder that is not connected
		says           string
	}{
		{"a command", fmt.Sprintf(command, "notion"), nil, "MCPScope cannot connect this folder yet. " + notion + "agy,claude,opencode`."},
		{"a command for a server that nobody has here", fmt.Sprintf(command, "linear"), nil, ""},
		{"the same address", fmt.Sprintf(address, "notion"), nil, ""},
		{"a connected folder", fmt.Sprintf(command, "notion"), &manifest.RepoConfig{Vendors: []string{"claude", "codex"}}, notion + "claude`. Then: Let MCPScope take it over after a backup: "},
		{"a server that is on the list already", fmt.Sprintf(command, "notion"), &manifest.RepoConfig{Vendors: []string{"claude", "codex"}, Servers: on}, ""},
		{"a folder without Codex", fmt.Sprintf(command, "notion"), &manifest.RepoConfig{Vendors: []string{"claude"}}, ""},
	} {
		write(t, filepath.Join(home, ".codex", "config.toml"), tc.settings)
		m := newManifest(nil)
		m.Servers["postgres-local"] = manifest.ServerConfig{Transport: "stdio", StdioMode: "direct", Command: "postgres-mcp"}
		if tc.repo != nil {
			tc.repo.Path = webApp
			m.Repos = map[string]manifest.RepoConfig{"web-app": *tc.repo}
		}
		got := review(t, webApp, m)
		text := texts(got)
		if !strings.Contains(text, tc.says) || strings.Contains(text, "does not start") != (tc.says != "") || strings.Contains(text, "cannot update") {
			t.Errorf("%s: %s", tc.name, text)
		}
		if blocked := tc.repo == nil && tc.says != ""; blocked != (got["recommended_action"] == "none") || blocked == (got["can_adopt_safe"] == true) {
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
	if got := audit.WorktreeOwner(m, worktree); got != "web-app" {
		t.Errorf("the worktree belongs to %q", got)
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
