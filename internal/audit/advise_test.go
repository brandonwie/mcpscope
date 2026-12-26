package audit_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/scanner"
	_ "github.com/brandonwie/mcpscope/internal/testenv"
)

const (
	notionEntry   = `"notion":{"type":"http","url":"https://mcp.notion.com/mcp"}`
	postgresEntry = `"postgres-local":{"command":"postgres-mcp"}`
)

func mcpJSON(entries ...string) string { return `{"mcpServers":{` + strings.Join(entries, ",") + `}}` }

// isolatedHome keeps the test away from the settings of the developer.
func isolatedHome(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("MCPSCOPE_HOME", filepath.Join(home, ".mcpscope"))
	t.Setenv("MCPSCOPE_STATE_DIR", filepath.Join(home, ".mcpscope"))
	return home
}

func git(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// newRepo makes a repository with one commit.
func newRepo(t *testing.T, path string) string {
	t.Helper()
	git(t, "init", "-q", "-b", "main", path)
	git(t, "-C", path, "commit", "-q", "--allow-empty", "-m", "start")
	return path
}

func newManifest(repos map[string]manifest.RepoConfig) *manifest.Manifest {
	return &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(), Repos: repos,
		Servers: map[string]manifest.ServerConfig{"notion": {Transport: "http", URL: "https://mcp.notion.com/mcp", AuthTier: "broker"}},
	}
}

// review returns the JSON that clients get for one folder.
func review(t *testing.T, path string, m *manifest.Manifest) map[string]any {
	t.Helper()
	rep, err := audit.Run(audit.Options{RepoPath: path, Manifest: m})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Repos []map[string]any }
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Repos) != 1 {
		t.Fatalf("%v: %s", err, raw)
	}
	return doc.Repos[0]
}

// Only the main folder of a repository can be connected. For every other folder the review
// names the right one, and it never offers a folder again that MCPScope has already. The fixes of
// its conflicts do not either: they told people to connect the folder that the text above ruled out.
func TestReviewRecommendsTheFolderThatCanBeConnected(t *testing.T) {
	home := isolatedHome(t)
	webApp := newRepo(t, filepath.Join(home, "dev", "web-app"))
	sub := filepath.Join(webApp, "packages", "api")
	worktree, wtSub := filepath.Join(home, "dev", "web-app-login"), filepath.Join(home, "dev", "web-app-login", "packages", "api")
	git(t, "-C", webApp, "worktree", "add", "-q", "-b", "login", worktree)
	outside, empty := filepath.Join(home, "dev", "docs-site"), filepath.Join(home, "dev", "mobile-app")
	for _, dir := range []string{webApp, sub, worktree, wtSub, outside} {
		write(t, filepath.Join(dir, ".mcp.json"), mcpJSON(notionEntry))
	}
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	projects := []string{}
	for _, dir := range []string{webApp, sub, worktree, wtSub, outside, empty} {
		projects = append(projects, `"`+dir+`":`+mcpJSON(notionEntry))
	}
	write(t, filepath.Join(home, ".claude.json"), strings.TrimSuffix(mcpJSON(notionEntry), "}")+`,"projects":{`+strings.Join(projects, ",")+`}}`)
	on := func(path string, vendors ...string) manifest.RepoConfig {
		return manifest.RepoConfig{Path: path, Vendors: vendors, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}}
	}
	without := on(webApp, "claude")
	without.Worktrees = "none"
	type repos = map[string]manifest.RepoConfig
	for _, tc := range []struct {
		name, path     string
		connected      repos
		gitRoot, main  string
		action         string
		safe           bool
		says, saysNone string
	}{
		{"main folder", webApp, nil, webApp, webApp, "adopt_with_backup", true, "MCPScope will handle: notion", ""},
		{"subfolder", sub, nil, webApp, webApp, "none", false, "~/dev/web-app. Connect that folder", ""},
		{"worktree", worktree, nil, worktree, webApp, "none", false, "~/dev/web-app. Connect that folder", ""},
		{"subfolder of a worktree", wtSub, nil, worktree, webApp, "none", false, "~/dev/web-app. Connect that folder", ""},
		{"outside Git", outside, nil, "", "", "track_only", false, "This folder has no Git repository of its own.", "shared"},
		{"outside Git without settings", empty, nil, "", "", "none", false, "This folder has no Git repository of its own.", "shared"},

		{"connected", webApp, repos{"web-app": on(webApp, "claude")}, webApp, webApp, "verify", true, "already connected", "onnect with"},
		{"connected read only", webApp, repos{"web-app": on(webApp)}, webApp, webApp, "none", true, "already connected read only", "onnect with"},
		{"connected subfolder", sub, repos{"api-server": on(sub, "claude")}, webApp, webApp, "none", false, "Disconnect it and connect that folder", ""},
		{"connected outside Git", outside, repos{"docs-site": on(outside, "claude")}, "", "", "none", false, "its folder has no Git repository of its own, so MCPScope cannot write its files. Run `git init` there and at once `mcpscope render --repo docs-site`, which hides", ""},
		{"covered worktree", worktree, repos{"web-app": on(webApp, "claude")}, worktree, webApp, "none", false, "You do not need to connect it", ""},
		{"subfolder of a connected one", sub, repos{"web-app": on(webApp, "claude")}, webApp, webApp, "none", false, "a part of web-app, which is already connected", ""},
		{"worktree of a read-only one", worktree, repos{"web-app": on(webApp)}, worktree, webApp, "none", false, "connected read only", ""},
		{"worktree that is left out", worktree, repos{"web-app": without}, worktree, webApp, "none", false, "--confirm worktree", ""},
		{"worktree connected by itself", worktree, repos{"web-app-login": on(worktree, "claude")}, worktree, webApp, "verify", true, "already connected", ""},
		{"main folder of such a worktree", webApp, repos{"web-app-login": on(worktree, "claude")}, webApp, webApp, "adopt_with_backup", true, "MCPScope will handle: notion", "worktree"},
	} {
		got := review(t, tc.path, newManifest(tc.connected))
		if got["git_root"] != tc.gitRoot || got["main_worktree"] != tc.main {
			t.Errorf("%s: git_root %v, main_worktree %v", tc.name, got["git_root"], got["main_worktree"])
		}
		if got["recommended_action"] != tc.action || got["can_adopt_safe"] != tc.safe {
			t.Errorf("%s: action %v, safe %v", tc.name, got["recommended_action"], got["can_adopt_safe"])
		}
		text := got["explanation"].(string)
		if !strings.Contains(text, tc.says) || tc.saysNone != "" && strings.Contains(text, tc.saysNone) {
			t.Errorf("%s: %s", tc.name, text)
		}
		conflicts := got["conflicts"].([]any)
		if len(conflicts) < 2 {
			t.Errorf("%s: the entries in ~/.claude.json are missing: %v", tc.name, conflicts)
		}
		for _, c := range conflicts {
			fix := c.(map[string]any)["remediation"].(string)
			if connects := tc.action == "verify" || tc.action == "adopt_with_backup"; strings.Contains(fix, "mcpscope adopt") != connects {
				t.Errorf("%s: %s", tc.name, fix)
			}
		}
	}

	if _, err := audit.Run(audit.Options{RepoPath: filepath.Join(home, "dev", "api-server")}); err == nil {
		t.Error("a folder that does not exist got a review")
	}
}

// Worktrees of a bare repository have no main folder. The first one that is connected covers the others.
func TestReviewOfABareRepository(t *testing.T) {
	home := isolatedHome(t)
	bare := filepath.Join(home, "web-app.git")
	git(t, "clone", "-q", "--bare", newRepo(t, filepath.Join(home, "web-app")), bare)
	first, second, third := filepath.Join(home, "web-app-main"), filepath.Join(home, "web-app-login"), filepath.Join(home, "web-app-fix")
	git(t, "-C", bare, "worktree", "add", "-q", first, "main")
	git(t, "-C", bare, "worktree", "add", "-q", "-b", "login", second)
	git(t, "-C", bare, "worktree", "add", "-q", "-b", "fix", third)
	on := func(path, worktrees string) manifest.RepoConfig {
		return manifest.RepoConfig{Path: path, Worktrees: worktrees, Vendors: []string{"claude"}}
	}
	m := newManifest(map[string]manifest.RepoConfig{})
	check := func(when, dir, worktreeOf string, covers ...string) {
		t.Helper()
		out, err := audit.Run(audit.Options{RepoPath: dir, Manifest: m})
		if err != nil || len(out.Repos) != 1 || out.Repos[0].WorktreeOf != worktreeOf {
			t.Errorf("%s: %+v %v, want a worktree of %q", when, out, err, worktreeOf)
		}
		if got := audit.CoveredWorktrees(m, dir, m.Repos[filepath.Base(dir)]); !slices.Equal(got, covers) {
			t.Errorf("%s: it covers %v, want %v", when, got, covers)
		}
	}
	check("before", first, "", third, second)
	m.Repos["web-app-main"] = on(first, "auto")
	check("the connected one", first, "", third, second)
	check("another one", second, "web-app-main")
	m.Repos["web-app-login"] = on(second, "none")
	check("the first one of two", first, "", third)
	check("the second one", second, "")
	check("the third one", third, "web-app-main")
}

// A worktree that is connected by itself has its own review. The review of the main folder called its
// file wrong, and proposed to write it again for the main folder.
func TestReviewLeavesOutAWorktreeThatIsConnectedByItself(t *testing.T) {
	home := isolatedHome(t)
	webApp, worktree := newRepo(t, filepath.Join(home, "web-app")), filepath.Join(home, "web-app-login")
	git(t, "-C", webApp, "worktree", "add", "-q", "-b", "login", worktree)
	for slug, dir := range map[string]string{"web-app": webApp, "web-app-login": worktree} {
		write(t, filepath.Join(dir, ".mcp.json"), mcpJSON(`"notion":{"type":"http","url":"http://127.0.0.1:8787/mcp/r/`+slug+`/s/notion"}`))
	}
	on := func(path string) manifest.RepoConfig {
		return manifest.RepoConfig{Path: path, Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}}
	}
	m := newManifest(map[string]manifest.RepoConfig{"web-app": on(webApp), "web-app-login": on(worktree)})
	for _, dir := range []string{webApp, worktree} {
		got := review(t, dir, m)
		if sources, conflicts := got["sources"].([]any), got["conflicts"].([]any); len(sources) != 1 || len(conflicts) != 0 {
			t.Errorf("%s: %d files, conflicts %v", dir, len(sources), conflicts)
		}
	}
}

const (
	codexLocal  = "[mcp_servers.postgres-local]\ncommand = \"postgres-mcp\"\n"
	codexRemote = "[mcp_servers.linear]\nurl = \"https://mcp.linear.app/mcp\"\n"
	// Codex reads all of these. A search line by line gave linear the address of notion, turned sentry
	// on, or stored a comment as a part of the address.
	codexComments = "[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"  # for the web team\n" +
		"[mcp_servers.linear]  # for the web team\nurl = \"https://mcp.linear.app/mcp\"\n" +
		"[mcp_servers.sentry]\nurl = \"https://mcp.sentry.dev/mcp\"\nenabled = false  # not now\n"
	codexTextArgs = "[mcp_servers.postgres-local]\ncommand = \"npx\"\nargs = \"postgres-mcp\"\nenv = { PGPASSWORD = \"hunter2horse\" }\n\n" + codexRemote
	codexLongText = "[mcp_servers.postgres-local]\ncommand = \"postgres-mcp\"\nnotes = \"\"\"\n[mcp_servers.figma]\nurl = \"https://mcp.figma.com/mcp\"\n\"\"\"\n"
	codexKeys     = "[mcp_servers.figma]\nurl = \"https://mcp.figma.com/mcp\"\nbearer_token_env_var = \"FIGMA_TOKEN\"\n" +
		"[mcp_servers.github]\nurl = \"https://github.example.com/mcp\"\nenv_http_headers = { X-Key = \"GITHUB_KEY\" }\n" +
		"[mcp_servers.sentry]\nurl = \"https://mcp.sentry.dev/mcp\"\n[mcp_servers.sentry.http_headers]\nAuthorization = \"Bearer hunter2horse\"\n"
)

// setup changes a new repository. A nil one is ready.
type setup func(repo string) error

func link(target, rel string) setup {
	return func(repo string) error { return os.Symlink(target, filepath.Join(repo, rel)) }
}

func share(rel string) setup {
	return func(repo string) error { return exec.Command("git", "-C", repo, "add", rel).Run() }
}

func remove(rel string) setup {
	return func(repo string) error { return os.Remove(filepath.Join(repo, rel)) }
}

func chmod(rel string, mode os.FileMode) setup {
	return func(repo string) error { return os.Chmod(filepath.Join(repo, rel), mode) }
}

func inWorktree(t *testing.T, rel, body string, then ...setup) setup {
	return func(repo string) error {
		git(t, "-C", repo, "worktree", "add", "-q", "-b", "login", repo+"-login")
		write(t, filepath.Join(repo+"-login", rel), body)
		return all(then...)(repo + "-login")
	}
}

func all(steps ...setup) setup {
	return func(repo string) error {
		for _, step := range steps {
			if err := step(repo); err != nil {
				return err
			}
		}
		return nil
	}
}

// entriesIn returns every entry in the files of a folder.
func entriesIn(t *testing.T, repo string) map[string]any {
	t.Helper()
	found := map[string]any{}
	for rel, format := range map[string]string{".mcp.json": "claude", ".codex/config.toml": "codex", "opencode.json": "opencode"} {
		raw, err := os.ReadFile(filepath.Join(repo, rel))
		if err != nil {
			continue
		}
		entries, err := scanner.Entries(format, raw)
		if err != nil {
			t.Errorf("%s: %v", rel, err)
		}
		for name, entry := range entries {
			found[name+" in "+rel] = entry
		}
	}
	return found
}

// The review promises what connecting does. So connect every folder with what its review says, and
// compare the servers. A folder with only local servers was called clean, and then connecting failed.
func TestReviewTellsWhatConnectDoes(t *testing.T) {
	home := isolatedHome(t)
	type files = map[string]string
	for n, tc := range []struct {
		name  string
		files files
		setup setup
		state string
		works bool
		says  string
	}{
		{"no settings", nil, nil, "clean", true, "Nothing is in the way"},
		{"only local servers", files{".mcp.json": mcpJSON(postgresEntry)}, nil, "unmanaged_direct", true, "Stays as it is: postgres-local (local server)."},
		{"no servers", files{".mcp.json": mcpJSON()}, nil, "unmanaged_direct", true, "makes a backup first"},
		{"local servers in a worktree", nil, inWorktree(t, ".mcp.json", mcpJSON(postgresEntry)), "unmanaged_direct", true, "Stays as it is: postgres-local (local server)."},
		{"local Codex servers", files{".codex/config.toml": codexLocal}, nil, "clean", true, "Stays as it is: postgres-local (local server)."},
		{"all kinds", files{
			".mcp.json": mcpJSON(notionEntry, postgresEntry, `"github":{"type":"http","url":"https://api.githubcopilot.com/mcp/"}`,
				`"sentry":{"type":"http","url":"https://mcp.sentry.dev/mcp","headers":{"Authorization":"Bearer hunter2horse"}}`),
			".codex/config.toml": codexRemote,
		}, nil, "unmanaged_direct", true, "MCPScope will handle: linear, notion. Stays as it is: github (own sign-in), postgres-local (local server), sentry (its key is in the file)."},
		{"another address", files{".mcp.json": mcpJSON(`"notion":{"type":"http","url":"https://notion.example.com/mcp"}`)}, nil, "unmanaged_direct", true, "notion (MCPScope has another address for it)."},
		{"shared Cursor settings", files{".cursor/mcp.json": mcpJSON(notionEntry)}, share(".cursor"), "clean", true, "MCPScope will handle: notion."},
		{"shared Codex settings", files{".codex/config.toml": codexLocal}, share(".codex"), "tracked_only", true, "Codex is left out, because .codex/config.toml is shared in Git."},
		{"shared Claude settings", files{".mcp.json": mcpJSON(notionEntry)}, share(".mcp.json"), "tracked_only", false, "Connect read only to look at them. MCPScope will handle: notion."},
		{"shared Claude and own Codex settings", files{".mcp.json": mcpJSON(notionEntry), ".codex/config.toml": codexRemote}, share(".mcp.json"), "unmanaged_direct", false, "--claude-local-fallback"},
		{"shared Claude settings that are gone", files{".mcp.json": mcpJSON()}, all(share(".mcp.json"), remove(".mcp.json")), "tracked_only", false, "does not change .mcp.json, because it is shared in Git."},
		{"shared Codex settings in a worktree", nil, inWorktree(t, ".codex/config.toml", codexLocal, share(".codex")), "clean", false, "web-app-login/.codex/config.toml is shared in Git, and MCPScope does not change shared files. You can connect without Codex: "},

		{"Codex with comments", files{".codex/config.toml": codexComments}, nil, "unmanaged_direct", true, "MCPScope will handle: linear, notion."},
		{"Codex with a text in place of a list", files{".codex/config.toml": codexTextArgs}, nil, "unmanaged_direct", true, "MCPScope will handle: linear. Stays as it is: postgres-local (its key is in the file)."},
		{"Codex with an entry in a long text", files{".codex/config.toml": codexLongText}, nil, "clean", true, "Stays as it is: postgres-local (local server)."},
		{"Codex with keys", files{".codex/config.toml": codexKeys}, nil, "clean", true, "Stays as it is: figma (the agent fills in its key or address), github (the agent fills in its key or address), sentry (its key is in the file)."},
		{"Codex with all servers in one line", files{".codex/config.toml": "mcp_servers = { linear = { url = \"https://mcp.linear.app/mcp\" } }"}, nil, "unmanaged_direct", false, "Write each server in .codex/config.toml below its own line"},
		{"Claude Code with keys from elsewhere", files{".mcp.json": mcpJSON(
			`"figma":{"type":"http","url":"https://mcp.figma.com/mcp","headers":{"Authorization":"Bearer ${FIGMA_TOKEN}"}}`,
			`"github":{"type":"http","url":"https://github.example.com/mcp","headersHelper":"/opt/bin/get-headers.sh"}`,
			`"linear":{"type":"http","url":"https://${LINEAR_HOST}/mcp"}`,
			`"sentry":{"type":"http","url":"https://mcp.sentry.dev/mcp","headers":{"X-Region":"eu"}}`)}, nil, "unmanaged_direct", true,
			"Stays as it is: figma (the agent fills in its key or address), github (the agent fills in its key or address), linear (the agent fills in its key or address), sentry (it sends its own headers)."},

		{"broken JSON", files{".mcp.json": `{"mcpServers":{`}, nil, "unmanaged_direct", false, "Repair .mcp.json"},
		{"broken TOML", files{".codex/config.toml": "[mcp_servers.notion\nurl = 1"}, nil, "clean", false, "Repair .codex/config.toml: line 1: "},
		{"files from Windows", files{".codex/config.toml": "\ufeff" + codexLocal, ".opencode/opencode.json": "\ufeff{}"}, nil, "clean", true, "Stays as it is: postgres-local (local server)."},
		{"a list that does not end", files{".codex/config.toml": strings.Replace(codexTextArgs, `"postgres-mcp"`, `["postgres-mcp"`, 1)}, nil, "clean", false, "Repair .codex/config.toml: line 3: the list of args has no ] at its end"},
		{"a list in place of the servers", files{".mcp.json": `{"mcpServers":[]}`}, nil, "unmanaged_direct", false, "Repair .mcp.json: mcpServers must be a group."},
		{"comments", files{".opencode/opencode.json": "{\n// mine\n\"mcp\":{}}"}, nil, "clean", false, "Remove the comments"},
		{"reserved name", files{".mcp.json": mcpJSON(`"mcpscope":{"command":"postgres-mcp"}`)}, nil, "unmanaged_direct", false, "Rename the server mcpscope"},
		{"linked folder", nil, link(home, ".agents"), "clean", false, "Replace the link .agents with a normal folder"},
		{"linked Claude settings", files{"mine.json": mcpJSON(postgresEntry)}, link("mine.json", ".mcp.json"), "unmanaged_direct", true, "Stays as it is: postgres-local (local server)."},
		{"linked Codex folder", files{"mine/config.toml": codexLocal}, link("mine", ".codex"), "unmanaged_direct", true, "Stays as it is: postgres-local (local server)."},
		{"linked OpenCode settings", files{"mine.json": `{"mcp": {"postgres-local": {"type": "local", "command": ["postgres-mcp"]}}}`, ".opencode/notes.md": "mine"}, link("../mine.json", ".opencode/opencode.json"), "unmanaged_direct", true, "Stays as it is: postgres-local (local server)."},
		{"a link to nowhere", nil, link("mine.json", ".mcp.json"), "unmanaged_direct", true, "makes a backup first"},
		{"a linked Codex folder without settings", nil, link("mine", ".codex"), "unmanaged_direct", true, "makes a backup first"},
		{"a linked plugin", files{".agents/plugins/mine.txt": "mine"}, link("mine", ".agents/plugins/mcpscope-repo"), "unmanaged_direct", true, "makes a backup first"},
		{"a link to a damaged file", files{"mine.json": "{oops"}, link("mine.json", ".mcp.json"), "unmanaged_direct", false, "Repair .mcp.json: line 1: "},
		{"a file in place of a folder", files{".codex": "mine"}, nil, "clean", false, "Remove .codex, because MCPScope needs a folder with that name."},
		{"a file in place of the plugin", files{".agents/plugins/mcpscope-repo": "mine"}, nil, "clean", false, "Remove .agents/plugins/mcpscope-repo, because MCPScope needs a folder with that name."},
		{"a folder in place of a file", files{".mcp.json/mine": "mine"}, nil, "unmanaged_direct", false, "Remove .mcp.json, because MCPScope needs a file with that name."},
		{"a folder that nobody may change", nil, chmod(".", 0o500), "clean", false, "Give your user the right to write in ~/"},
		{"lines for Git that nobody may write", nil, func(repo string) error {
			info := filepath.Join(repo, ".git", "info")
			t.Cleanup(func() { _ = os.Chmod(info, 0o700) })
			if err := os.MkdirAll(info, 0o700); err != nil {
				return err
			}
			return os.Chmod(info, 0o500)
		}, "clean", false, "/.git/info/exclude, where it hides its files from Git. Allow it with: `chmod u+rwx ~/"},
		{"a file that nobody may read", files{".mcp.json": mcpJSON(notionEntry)}, chmod(".mcp.json", 0), "unmanaged_direct", false, "Repair .mcp.json: your user may not read it."},
		{"exclude file outside of the Git folder", nil, func(repo string) error {
			out := filepath.Join(home, "outside-exclude.txt")
			write(t, out, "notes.txt\n")
			exclude := filepath.Join(repo, ".git", "info", "exclude")
			_ = os.Remove(exclude)
			return os.Symlink(out, exclude)
		}, "clean", false, "leads out of the Git folder to ~/outside-exclude.txt"},
		{"exclude file outside, hidden in .gitignore", files{".gitignore": ".mcpscope-*.tmp\n/.mcp.json\n/.codex/config.toml\n/.agents/plugins/mcpscope-repo\n/.opencode/opencode.json\n"}, func(repo string) error {
			out := filepath.Join(home, "outside-exclude-ok.txt")
			write(t, out, "notes.txt\n")
			exclude := filepath.Join(repo, ".git", "info", "exclude")
			_ = os.Remove(exclude)
			return os.Symlink(out, exclude)
		}, "clean", true, "Nothing is in the way"},
		// The last one, because it leaves the settings of Codex behind.
		{"a server that would stop Codex", files{".mcp.json": mcpJSON(notionEntry)}, func(string) error {
			write(t, filepath.Join(home, ".codex", "config.toml"), "[mcp_servers.notion]\ncommand = \"notion-mcp\"\n")
			return nil
		}, "unmanaged_direct", false, "MCPScope cannot connect this folder yet. Codex has a command for notion in ~/.codex/config.toml, and MCPScope would give it an address."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "state")
			manifestPath := filepath.Join(state, "manifest.json")
			if err := manifest.Save(manifestPath, newManifest(nil)); err != nil {
				t.Fatal(err)
			}
			repo := newRepo(t, filepath.Join(home, strconv.Itoa(n), "web-app"))
			for rel, body := range tc.files {
				write(t, filepath.Join(repo, rel), body)
			}
			if strings.Contains(tc.name, "nobody") && os.Getuid() == 0 {
				t.Skip("root may do everything")
			}
			if tc.setup != nil {
				if err := tc.setup(repo); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() { _ = os.Chmod(repo, 0o700) })
			got := review(t, repo, newManifest(nil))
			text := got["explanation"].(string)
			if got["migration_state"] != tc.state || got["can_adopt_safe"] != tc.works || !strings.Contains(text, tc.says) {
				t.Errorf("state %v, safe %v: %s", got["migration_state"], got["can_adopt_safe"], text)
			}
			var before map[string]any
			if tc.works {
				before = entriesIn(t, repo)
			}
			rep, err := migrate.Adopt(migrate.AdoptOptions{
				ManifestPath: manifestPath, StateDir: state, RepoPath: repo, TakeoverForeign: got["requires_takeover"] == true,
			})
			if (err == nil) != tc.works {
				t.Fatalf("connecting ended with %v, but the review says: %s", err, text)
			}
			if err == nil && len(rep.AdoptedServers) > 0 && !strings.Contains(text, "MCPScope will handle: "+strings.Join(rep.AdoptedServers, ", ")+".") {
				t.Errorf("connecting took over %v, but the review says: %s", rep.AdoptedServers, text)
			}
			if err != nil {
				return
			}
			for _, name := range rep.PreservedDirect {
				if name, _, _ = strings.Cut(name, " "); !strings.Contains(text, name+" (") {
					t.Errorf("%s stayed as it is, but the review says: %s", name, text)
				}
			}
			m, err := manifest.Load(manifestPath)
			if err != nil {
				t.Fatal(err)
			}
			after := entriesIn(t, repo)
			for place, entry := range before {
				name, _, _ := strings.Cut(place, " ")
				address, _ := entry.(map[string]any)["url"].(string)
				if handled := slices.Contains(rep.AdoptedServers, name); handled && m.Servers[name].URL != address {
					t.Errorf("%s is %s, but MCPScope has %q", place, address, m.Servers[name].URL)
				} else if !handled && !reflect.DeepEqual(entry, after[place]) {
					t.Errorf("%s is %v now, and not %v", place, after[place], entry)
				}
			}
		})
	}
}

// MCPScope does not write over an entry that somebody changed, so only connecting again repairs it. The
// advice has to be the one that works.
func TestReviewRepairsAChangedEntry(t *testing.T) {
	home := isolatedHome(t)
	state := manifest.DefaultStateDir()
	path := filepath.Join(state, "manifest.json")
	if err := manifest.Save(path, newManifest(nil)); err != nil {
		t.Fatal(err)
	}
	webApp := newRepo(t, filepath.Join(home, "web-app"))
	config := filepath.Join(webApp, ".mcp.json")
	write(t, config, mcpJSON(notionEntry))
	connect := func() {
		t.Helper()
		if _, err := migrate.Adopt(migrate.AdoptOptions{ManifestPath: path, StateDir: state, RepoPath: webApp, TakeoverForeign: true}); err != nil {
			t.Fatal(err)
		}
	}
	reviewed := func() (text string, conflicts []any) {
		t.Helper()
		m, err := manifest.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		got := review(t, webApp, m)
		return got["explanation"].(string), got["conflicts"].([]any)
	}
	connect()
	if text, conflicts := reviewed(); len(conflicts) != 0 || !strings.Contains(text, "Its config files point to MCPScope.") {
		t.Fatalf("%s %v", text, conflicts)
	}
	raw, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	write(t, config, strings.ReplaceAll(string(raw), "/r/web-app/", "/r/api-server/"))
	text, conflicts := reviewed()
	if len(conflicts) != 2 || !strings.Contains(text, "But these entries belong to another repository or server: mcpscope (.mcp.json), notion (.mcp.json).") {
		t.Fatalf("%s %v", text, conflicts)
	}
	if c := conflicts[0].(map[string]any); c["code"] != "wrong_broker_endpoint" || !strings.HasSuffix(c["remediation"].(string), "mcpscope adopt ~/web-app --takeover-foreign") {
		t.Errorf("%v", c)
	}
	connect()
	if text, conflicts := reviewed(); len(conflicts) != 0 {
		t.Errorf("the advice did not help: %s %v", text, conflicts)
	}
}

// B3 writes its files again after a connect. The review has to say so in every state.
func TestReviewWarnsAboutB3NextToGlobalEntries(t *testing.T) {
	home := isolatedHome(t)
	webApp := newRepo(t, filepath.Join(home, "web-app"))
	write(t, filepath.Join(webApp, ".codex", "config.toml"), "# b3-managed-mcp-ids-v1: notion\n[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n")
	write(t, filepath.Join(home, ".claude.json"), mcpJSON(notionEntry))
	got := review(t, webApp, newManifest(nil))
	if text := got["explanation"].(string); got["migration_state"] != "shadowed" || got["requires_takeover"] != true || !strings.Contains(text, "B3 also manages") {
		t.Errorf("%v: %s", got["migration_state"], text)
	}
}

// Messages are read one by one, so each has to name its server, agent and file.
func TestConflictMessagesNameTheFile(t *testing.T) {
	home := isolatedHome(t)
	webApp := newRepo(t, filepath.Join(home, "web-app"))
	worktree := filepath.Join(home, "web-app-login")
	git(t, "-C", webApp, "worktree", "add", "-q", "-b", "login", worktree)
	for _, dir := range []string{webApp, worktree} {
		write(t, filepath.Join(dir, ".mcp.json"), mcpJSON(notionEntry))
		write(t, filepath.Join(dir, ".cursor", "mcp.json"), mcpJSON(notionEntry))
		write(t, filepath.Join(dir, ".codex", "config.toml"), "[mcp_servers.notion]\nurl = \"http://127.0.0.1:8787/mcp/r/api-server/s/notion\"\n")
	}
	write(t, filepath.Join(home, ".codex", "config.toml"), "[mcp_servers.notion-work]\nurl = \"https://mcp.notion.com/mcp\"\n")
	write(t, filepath.Join(home, ".claude.json"), `{`+strings.Trim(mcpJSON(notionEntry), "{}")+`}},"projects":{"`+webApp+`":`+mcpJSON(notionEntry)+`}}`)

	got := review(t, webApp, newManifest(map[string]manifest.RepoConfig{"web-app": {Path: webApp, Vendors: []string{"claude", "codex"}}}))
	seen, codes := map[string]bool{}, map[string]bool{}
	for _, raw := range got["conflicts"].([]any) {
		c := raw.(map[string]any)
		message, _ := c["message"].(string)
		if seen[message] {
			t.Errorf("two conflicts look the same: %s", message)
		}
		seen[message], codes[c["code"].(string)] = true, true
		if !strings.Contains(message, "~/") || strings.Contains(message, home) || c["remediation"] == nil {
			t.Errorf("%v: %s (%v)", c["code"], message, c["remediation"])
		}
		for _, word := range []string{"broker", "stub", "shadow", "vendor", "adopt "} {
			if strings.Contains(strings.ToLower(message), word) {
				t.Errorf("%q is no word for people: %s", word, message)
			}
		}
	}
	want := []string{"claude_project_entry_shadows", "codex_missing_trust_row", "direct_url_bypassing_broker", "global_direct_shadows_or_duplicates", "wrong_broker_endpoint"}
	if have := slices.Sorted(maps.Keys(codes)); !slices.Equal(have, want) {
		t.Errorf("got the codes %v, want %v", have, want)
	}
}

// Anybody can have written the names in a config file. They must not act on the terminal in which
// somebody reads the review.
func TestAServerNameCannotRewriteTheReview(t *testing.T) {
	home := isolatedHome(t)
	webApp := newRepo(t, filepath.Join(home, "web-app"))
	write(t, filepath.Join(webApp, ".mcp.json"), mcpJSON(`"notion\u001b[2J":{"type":"http","url":"https://mcp.notion.com/mcp"}`, `"linear\r":{"command":"linear-mcp"}`))
	for _, repos := range []map[string]manifest.RepoConfig{nil, {"web-app": {Path: webApp, Vendors: []string{"claude"}}}} {
		got := review(t, webApp, newManifest(repos))
		texts := fmt.Sprint(got["explanation"])
		for _, c := range got["conflicts"].([]any) {
			texts += fmt.Sprint(c.(map[string]any)["message"], c.(map[string]any)["remediation"])
		}
		if !strings.Contains(texts, "notion") || strings.ContainsAny(texts, "\x1b\r") {
			t.Errorf("%q", texts)
		}
	}
}
