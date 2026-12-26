package doctor_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/doctor"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
	_ "github.com/brandonwie/mcpscope/internal/testenv"
)

// isolatedHome keeps the test away from the settings and the service of the developer. The path is
// short, because the address of a Unix socket has at most 104 characters on macOS.
func isolatedHome(t *testing.T) string {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "mcpscope-h-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	if home, err = filepath.EvalSymlinks(home); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	for name, dir := range map[string]string{
		"MCPSCOPE_HOME": ".mcpscope", "MCPSCOPE_STATE_DIR": ".mcpscope", "CODEX_HOME": ".codex", "CLAUDE_CONFIG_DIR": ".claude",
	} {
		t.Setenv(name, filepath.Join(home, dir))
	}
	t.Setenv("MCPSCOPE_MANIFEST", "")
	t.Setenv("T3CODE_HOME", "")
	return home
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func newRepo(t *testing.T, path string) string {
	t.Helper()
	git(t, "init", "-q", "-b", "main", path)
	git(t, "-C", path, "commit", "-q", "--allow-empty", "-m", "start")
	return path
}

func newManifest() *manifest.Manifest {
	return &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(), Repos: map[string]manifest.RepoConfig{},
		Servers: map[string]manifest.ServerConfig{"notion": {Transport: "http", URL: "https://mcp.notion.com/mcp", AuthTier: "broker"}},
	}
}

func connect(m *manifest.Manifest, slug, path string, agents ...string) {
	m.Repos[slug] = manifest.RepoConfig{
		Path: manifest.ContractHome(path), Vendors: agents, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}},
	}
}

// find returns the only check with a name.
func find(t *testing.T, rep *doctor.Report, name string) doctor.CheckResult {
	t.Helper()
	var got []doctor.CheckResult
	for _, c := range rep.Checks {
		if c.Name == name {
			got = append(got, c)
		}
	}
	if len(got) != 1 {
		t.Fatalf("there are %d checks with the name %s in %+v", len(got), name, rep.Checks)
	}
	return got[0]
}

// With a damaged settings file the health check printed no report at all, so nobody could show what is
// wrong. Now it is a finding with the place of the mistake and the way back.
func TestDamagedSettingsFileIsAFinding(t *testing.T) {
	home := isolatedHome(t)
	path := manifest.DefaultManifestPath()
	const head = "{\n  \"schema_version\": 1,\n"
	for _, tc := range []struct{ name, body, says, fix string }{
		{"no file", "", "no settings file yet at ~/.mcpscope/manifest.json", "mcpscope init"},
		{"broken JSON", head + "  \"servers\": {\n    \"notion\": }\n}\n", "is damaged in line 4: a value is missing or needs double quotes.", "Correct the file"},
		{"cut off", head, "is damaged in line 2: the file ends too early, so a } or ] is missing.", "Correct the file"},
		{"wrong kind", head + "  \"servers\": \"notion\"\n}\n", "is damaged in line 3: servers must not be a text.", "Correct the file"},
		{"a newer version", "{\n  \"schema_version\": 99, \"servers\": []\n}\n", "is from a newer MCPScope.", "update this one. Nothing is lost."},
		{"wrong value", head + "  \"servers\": {\"notion\": {\"transport\": \"http\", \"url\": \"http://mcp.notion.com/mcp\"}}\n}\n", "is damaged: servers.notion.url", "Correct the file"},
		{"a key in it", head + "  \"servers\": {\"notion\": {\"transport\": \"http\", \"url\": \"https://mcp.notion.com/mcp\", \"headers\": {\"password\": \"hunter2horse\"}}}\n}\n", "looks like a secret", "Correct the file"},
	} {
		if tc.body != "" {
			write(t, path, tc.body)
		}
		raw, err := json.Marshal(doctor.RunFile(context.Background(), path))
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			OK     bool
			Checks []map[string]string
		}
		if err := json.Unmarshal(raw, &got); err != nil || got.OK || len(got.Checks) != 1 {
			t.Errorf("%s: %s (%v)", tc.name, raw, err)
			continue
		}
		c := got.Checks[0]
		if c["name"] != "manifest.validate" || c["status"] != "fail" || c["detail"] == "" {
			t.Errorf("%s: %v", tc.name, c)
		}
		if !strings.Contains(c["message"], tc.says) || !strings.Contains(c["remediation"], tc.fix) || strings.Contains(c["message"], home) || strings.Contains(string(raw), "hunter2horse") {
			t.Errorf("%s: %s %s", tc.name, c["message"], c["remediation"])
		}
	}
}

// People copy the advice into a shell, so it has to work there. It names the newest copy that is not
// damaged too.
func TestTheAdviceBringsTheSettingsBack(t *testing.T) {
	home := isolatedHome(t)
	path, state := manifest.DefaultManifestPath(), manifest.DefaultStateDir()
	check := func() doctor.CheckResult {
		t.Helper()
		return find(t, doctor.RunFile(context.Background(), path), "manifest.validate")
	}
	write(t, path, "{")
	if c := check(); !strings.Contains(c.Remediation, "no backup") {
		t.Errorf("%+v", c)
	}
	if err := manifest.Save(path, newManifest()); err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Adopt(migrate.AdoptOptions{ManifestPath: path, StateDir: state, RepoPath: newRepo(t, filepath.Join(home, "web-app"))}); err != nil {
		t.Fatal(err)
	}
	newer := filepath.Join(state, "backups", "newer")
	write(t, filepath.Join(newer, "receipt.json"), `{"id":"newer","created_at":"2999-01-01T00:00:00Z","items":[{"kind":"manifest","entry_type":"file","snapshot_rel":"objects/1","original_path":"`+path+`"}]}`)
	write(t, filepath.Join(newer, "objects", "1"), "{")
	for says, lose := range map[string]func(){
		"is damaged in line 1:": func() { write(t, path, "{") },
		"is gone":               func() { _ = os.Remove(path) },
	} {
		lose()
		c := check()
		_, advice, found := strings.Cut(c.Remediation, ": ")
		if !strings.Contains(c.Message, says) || !found || !strings.HasPrefix(advice, "cp ~/.mcpscope/backups/") {
			t.Fatalf("%s: %+v", says, c)
		}
		if out, err := exec.Command("sh", "-c", advice).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", advice, err, out)
		}
		if c := check(); c.Status != "ok" {
			t.Errorf("%s: %+v", says, c)
		}
		if m, err := manifest.Load(path); err != nil || len(m.Repos) != 1 {
			t.Errorf("%s: the connected repository is lost: %+v, %v", says, m, err)
		}
	}
}

// After a typing mistake in --manifest, `mcpscope init` does not help: it makes another file.
func TestInitIsNoAdviceForAnotherPath(t *testing.T) {
	home := isolatedHome(t)
	c := find(t, doctor.RunFile(context.Background(), filepath.Join(home, "manifst.json")), "manifest.validate")
	if c.Status != "fail" || c.Message != "There is no settings file at ~/manifst.json." || c.Remediation == "" || strings.Contains(c.Remediation, "init") {
		t.Errorf("%+v", c)
	}
}

func TestOldFoldersAreNotAMissingFile(t *testing.T) {
	isolatedHome(t)
	write(t, manifest.LegacyManifestPath(), "{}")
	c := find(t, doctor.RunFile(context.Background(), manifest.DefaultManifestPath()), "manifest.validate")
	if c.Status != "fail" || !strings.Contains(c.Remediation, "mcpscope migrate-home") {
		t.Errorf("%+v", c)
	}
}

// Each problem with the config files has its own words. A file that was never MCPScope's was called
// "changed outside MCPScope" as soon as another file was out of date.
func TestHealthSaysWhatIsWrongWithTheConfigFiles(t *testing.T) {
	home := isolatedHome(t)
	m := newManifest()
	check := func(status, detail string, message ...string) {
		t.Helper()
		c := find(t, doctor.Run(context.Background(), m), "render.drift")
		if c.Status != status || !strings.Contains(c.Detail, detail) || (c.Remediation == "") != (status == "ok") {
			t.Errorf("%+v", c)
		}
		for _, text := range message {
			if !strings.Contains(c.Message, text) {
				t.Errorf("%q is missing in: %s", text, c.Message)
			}
		}
	}

	webApp := newRepo(t, filepath.Join(home, "web-app"))
	connect(m, "web-app", webApp, "claude")
	check("fail", "drifted from manifest", "out of date: ~/web-app/.mcp.json.")
	connect(m, "web-app", webApp, "claude", "codex", "agy", "opencode")
	check("fail", "drifted from manifest", "out of date: ~/web-app/.mcp.json, ~/web-app/.codex/config.toml, ", " more.")
	if _, err := renderer.Render(m, renderer.Options{EnsureExclude: true}); err != nil {
		t.Fatal(err)
	}
	check("ok", "match manifest", "All config files are up to date.")

	connect(m, "api-server", filepath.Join(home, "api-server"), "claude")
	check("warn", "not found", "gone: api-server.")

	docsSite := newRepo(t, filepath.Join(home, "docs-site"))
	write(t, filepath.Join(docsSite, ".mcp.json"), `{"mcpServers":{}}`)
	git(t, "-C", docsSite, "add", ".mcp.json")
	connect(m, "docs-site", docsSite, "claude", "codex")
	check("fail", "drifted from manifest", "out of date: ~/docs-site/.codex/config.toml.", "does not write some files: ~/docs-site/.mcp.json (", "gone: api-server.")

	raw, err := os.ReadFile(filepath.Join(webApp, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(webApp, ".mcp.json"), strings.Replace(string(raw), "/s/notion", "/s/linear", 1))
	check("fail", "changed outside MCPScope", "Somebody changed files that MCPScope wrote, so it leaves them alone: ~/web-app/.mcp.json.", "out of date")

	if os.Getuid() == 0 {
		return // root may read everything
	}
	if err := os.Chmod(filepath.Join(webApp, ".mcp.json"), 0); err != nil {
		t.Fatal(err)
	}
	check("fail", "drifted from manifest", "~/web-app/.mcp.json (MCPScope may not read this file)")
	receipts := filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")
	if err := os.Chmod(receipts, 0); err != nil {
		t.Fatal(err)
	}
	check("fail", "cannot read its record", "MCPScope could not check the config files: ", "Allow it with `chmod u+rw ~/.mcpscope/state/receipts/web-app.json`, and try again.")
}

// The first step has to work. For a damaged file it was a command that failed, and for a changed one it
// also connected the agents that the user had left out.
func TestTheAdviceRepairsTheConfigFiles(t *testing.T) {
	home := isolatedHome(t)
	path, state := manifest.DefaultManifestPath(), manifest.DefaultStateDir()
	webApp := newRepo(t, filepath.Join(home, "web-app"))
	config, record := filepath.Join(webApp, ".mcp.json"), filepath.Join(manifest.ReceiptsDir(state), "web-app.json")
	adopt := func(agents string) {
		t.Helper()
		if _, err := migrate.Adopt(migrate.AdoptOptions{ManifestPath: path, StateDir: state, RepoPath: webApp, Vendors: strings.Split(agents, ","), TakeoverForeign: true}); err != nil {
			t.Fatal(err)
		}
	}
	load := func() *manifest.Manifest {
		t.Helper()
		m, err := manifest.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	write(t, config, `{"mcpServers":{"notion":{"type":"http","url":"https://mcp.notion.com/mcp"},"postgres-local":{"command":"postgres-mcp"}}}`)
	if err := manifest.Save(path, newManifest()); err != nil {
		t.Fatal(err)
	}
	adopt("claude")
	change := func(from, to string) {
		t.Helper()
		raw, err := os.ReadFile(config)
		if err != nil || !strings.Contains(string(raw), from) {
			t.Fatalf("%q is not in %s: %v", from, raw, err)
		}
		write(t, config, strings.ReplaceAll(string(raw), from, to))
	}
	for _, tc := range []struct {
		name         string
		do           func()
		status, says string
		advice       string
		byHand       func() // what the advice asks for before its command
	}{
		{"a new server", func() {
			m := load()
			m.Servers["linear"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.linear.app/mcp", AuthTier: "broker"}
			m.Repos["web-app"].Servers["linear"] = manifest.ServerToggle{Enabled: true}
			if err := manifest.Save(path, m); err != nil {
				t.Fatal(err)
			}
		}, "fail", "Some config files are out of date: ~/web-app/.mcp.json.", "Write them again with: mcpscope render", nil},
		{"a changed entry", func() { change(`"url"`, `"timeout":5,"url"`) }, "fail", "so it leaves them alone: ~/web-app/.mcp.json.",
			"Look at them, then let MCPScope write them again after a backup: mcpscope adopt ~/web-app --takeover-foreign --vendors claude", nil},
		{"a damaged file", func() { write(t, config, "{oops") }, "fail", "so that MCPScope cannot write them any more: ~/web-app/.mcp.json.",
			"In ~/web-app: Repair .mcp.json: line 1: a name in double quotes is missing. If you need nothing else in it, you can also delete it and run `mcpscope render --repo web-app`.", func() { _ = os.Remove(config) }},
		{"a damaged record", func() { write(t, record, "{oops") }, "fail",
			"Set it aside with `mv ~/.mcpscope/state/receipts/web-app.json ~/.mcpscope/state/receipts/web-app.json-old`, and try again.",
			"Then check again with: mcpscope doctor", func() { _ = os.Rename(record, record+"-old") }},
	} {
		tc.do()
		c := find(t, doctor.Run(context.Background(), load()), "render.drift")
		if c.Status != tc.status || !strings.Contains(c.Message, tc.says) || c.Remediation != tc.advice {
			t.Errorf("%s: %+v", tc.name, c)
			continue
		}
		if tc.byHand != nil {
			tc.byHand()
		}
		if _, agents, found := strings.Cut(c.Remediation, "--vendors "); found {
			adopt(agents)
		} else if _, err := renderer.Render(load(), renderer.Options{EnsureExclude: true}); err != nil {
			t.Fatal(err)
		}
		if c := find(t, doctor.Run(context.Background(), load()), "render.drift"); c.Status != "ok" {
			t.Errorf("%s: the advice did not help: %+v", tc.name, c)
		}
	}
}

// Codex asks once for a repository, and its worktrees follow. So people get one folder to open, and no
// warning at all without Codex.
func TestHealthNamesTheFoldersToOpenInCodex(t *testing.T) {
	home := isolatedHome(t)
	m := newManifest()
	webApp, worktree := newRepo(t, filepath.Join(home, "web-app")), filepath.Join(home, "web-app-login")
	git(t, "-C", webApp, "worktree", "add", "-q", "-b", "login", worktree)
	check := func(status, detail, message string) {
		t.Helper()
		c := find(t, doctor.Run(context.Background(), m), "codex.trust")
		if c.Status != status || !strings.Contains(c.Detail, detail) || !strings.HasSuffix(c.Message, message) {
			t.Errorf("%+v", c)
		}
		if unread := strings.Contains(detail, "could not"); !unread && (status == "warn") != strings.HasSuffix(c.Remediation, "accept its question, or run there: mcpscope trust") {
			t.Errorf("the advice is %q", c.Remediation)
		}
	}
	connect(m, "web-app", webApp, "claude")
	check("ok", "uses Codex", "No connected repository uses Codex.")

	connect(m, "web-app", webApp, "claude", "codex")
	config := filepath.Join(home, ".codex", "config.toml")
	check("ok", config+" does not exist", "it asks once if you trust it.")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	check("warn", "could not read", "these folders: ~/web-app.")
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	write(t, config, "")
	check("warn", webApp+", "+worktree, "their settings: ~/web-app.")
	write(t, config, "sandbox_mode = \"workspace-write\"\n") // Codex asks nobody then, and trusts them itself
	check("ok", "trusts every", "Codex trusts all your repositories.")
	write(t, config, "[projects.\""+webApp+"\"\ntrust_level = \"trusted\"\n")
	check("warn", "could not parse", "MCPScope cannot read ~/.codex/config.toml: line 1: the name of a group is not complete, or has no ] at its end. So it does not know which folders Codex trusts.")
	write(t, config, "[projects.\""+webApp+"\"]\ntrust_level = \"trusted\"\n")
	check("ok", "trusts every", "Codex trusts all your repositories.")

	// A worktree that is connected by itself follows its main folder too, and covers no other one.
	delete(m.Repos, "web-app")
	connect(m, "web-app-login", worktree, "codex")
	check("ok", "trusts every", "Codex trusts all your repositories.")
}

// Codex can save an answer of its user when the server has left the file already, and it does not start with that.
// MCPScope takes back what is its own in a connected repository. The health check names the rest, and also a file in
// a repository that is not connected any more.
func TestHealthNamesWhatStopsCodex(t *testing.T) {
	home := isolatedHome(t)
	path, state := manifest.DefaultManifestPath(), manifest.DefaultStateDir()
	webApp, settings := newRepo(t, filepath.Join(home, "web-app")), filepath.Join(home, ".codex", "config.toml")
	config, trust := renderer.ConfigFile(webApp, "codex"), "[projects.\""+webApp+"\"]\ntrust_level = \"trusted\"\n"
	write(t, settings, trust)
	m := newManifest()
	m.Servers["linear"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.linear.app/mcp", AuthTier: "broker"}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Adopt(migrate.AdoptOptions{ManifestPath: path, StateDir: state, RepoPath: webApp, Vendors: []string{"codex"}, Servers: []string{"linear"}}); err != nil {
		t.Fatal(err)
	}
	right, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	answer := func(text []byte, server string) {
		t.Helper()
		write(t, config, string(text)+"\n[mcp_servers."+server+".tools.search]\napproval_mode = \"approve\"\n")
	}
	check := func(step, table, files string) {
		t.Helper()
		m, err := manifest.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		rep := doctor.Run(context.Background(), m)
		if c := find(t, rep, "render.drift"); c.Status != files {
			t.Errorf("%s: %+v", step, c)
		}
		i := slices.IndexFunc(rep.Checks, func(c doctor.CheckResult) bool { return c.Name == "codex.start" })
		if table == "" {
			if i >= 0 {
				t.Errorf("%s: %+v", step, rep.Checks[i])
			}
			return
		}
		const says = "Codex does not start where a config file has something about a server and not how to reach it: ~/web-app/.codex/config.toml ("
		const advice = "Delete these tables there, or the whole file when it has nothing else."
		if i < 0 || rep.Checks[i].Status != "fail" || rep.Checks[i].Message != says+table+")." || rep.Checks[i].Remediation != advice {
			t.Errorf("%s: %+v", step, rep.Checks)
		}
	}
	check("all is right", "", "ok")
	answer(right, "notion")
	check("of MCPScope, so that the next render repairs it", "", "fail")
	answer(right, "figma")
	check("of somebody else", "[mcp_servers.figma.tools.search]", "ok")
	write(t, settings, trust+"[mcp_servers.figma]\nurl = \"https://mcp.figma.com/mcp\"\n")
	check("Codex knows the server itself", "", "ok")
	write(t, settings, "")
	check("Codex does not read the file", "", "ok")
	write(t, settings, trust)
	write(t, config, string(right))
	if rep, err := migrate.Disconnect(migrate.DisconnectOptions{ManifestPath: path, StateDir: state, Slug: "web-app", Clean: true}); err != nil || !rep.Cleaned {
		t.Fatalf("%+v %v", rep, err)
	}
	check("nothing is connected", "", "ok")
	answer(nil, "linear")
	check("after the disconnect", "[mcp_servers.linear.tools.search]", "ok")
}

// startService answers like the service of MCPScope.
func startService(t *testing.T, servers string) {
	t.Helper()
	startServiceWithInfo(t, servers, "{}")
}

func startServiceWithInfo(t *testing.T, servers, info string) {
	t.Helper()
	socket := manifest.SocketPath(manifest.DefaultStateDir())
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(info)) })
	mux.HandleFunc("GET /api/v1/servers", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(servers)) })
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Close() })
}

func TestHealthTellsWhatEachServerNeeds(t *testing.T) {
	home := isolatedHome(t)
	m := newManifest()
	key := manifest.VaultedHeaderPrefix + "account"
	remote := func(tier string, headers map[string]string) manifest.ServerConfig {
		return manifest.ServerConfig{Transport: "http", URL: "https://mcp.example.com/mcp", AuthTier: tier, Headers: headers}
	}
	m.Servers = map[string]manifest.ServerConfig{
		"notion": remote("broker", nil), "linear": remote("broker", nil), "sentry": remote("broker", nil), "deepwiki": remote("broker", nil),
		"playwright": remote("broker", nil), "notion-work": remote("broker", nil),
		"github":      remote("vaulted_header", map[string]string{"X-Key": key}),
		"figma":       remote("vaulted_header", map[string]string{"X-Key": key, "X-Team": key + "-team", "X-User": key + "-user"}),
		"github-work": remote("vaulted_header", map[string]string{"X-Key": key, "X-Org": "${GITHUB_ORG}"}),

		"postgres-local": {Transport: "stdio", Command: "postgres-mcp", StdioMode: "daemon_managed", AllowDaemonStdio: true},
	}
	store, err := oauth.NewStore(manifest.DefaultStateDir())
	if err == nil {
		err = store.PutHeader(key, "https://mcp.example.com/mcp", "FAKE")
	}
	if err != nil {
		t.Fatal(err)
	}
	down := find(t, doctor.Run(context.Background(), m), "broker.health")
	if down.Status != "warn" || down.Message != "The service is not running." || down.Remediation == "" {
		t.Errorf("%+v", down)
	}

	startService(t, `{"servers":[
		{"name":"notion","enabled":true,"connected":true,"authenticated":true,"oauth_status":"authenticated"},
		{"name":"linear","enabled":false},
		{"name":"deepwiki","enabled":true,"connected":true,"authenticated":true,"oauth_status":"none"},
		{"name":"sentry","enabled":true,"oauth_status":"sign_in_required"},
		{"name":"playwright","enabled":true,"authenticated":true,"oauth_status":"authenticated","last_error":"upstream rejected OAuth token"},
		{"name":"github","enabled":true,"oauth_status":"vaulted_header","last_error":"upstream github rejected vaulted header (HTTP 401)"},
		{"name":"figma","enabled":true,"oauth_status":"header_missing"},
		{"name":"github-work","enabled":true,"oauth_status":"header_missing"},
		{"name":"postgres-local","enabled":true,"last_error":"exec: \"postgres-mcp\": executable file not found in $PATH"}]}`)
	rep := doctor.Run(context.Background(), m)
	if !rep.OK {
		t.Error("a server that needs a person is a warning, not a failure")
	}
	for name, want := range map[string][3]string{
		"notion":         {"ok", "notion is fine.", ""},
		"deepwiki":       {"ok", "deepwiki is fine.", ""},
		"linear":         {"warn", "linear is paused everywhere.", "mcpscope resume linear"},
		"sentry":         {"warn", "sentry needs a sign-in.", "mcpscope login sentry"},
		"playwright":     {"warn", "playwright needs a sign-in.", "mcpscope login playwright"},
		"notion-work":    {"warn", "The service does not know notion-work yet.", "mcpscope broker sync"},
		"github":         {"warn", "The key for github was rejected.", "mcpscope vault set-header github X-Key --value-stdin"},
		"figma":          {"warn", "figma needs a key.", "with: mcpscope vault set-header figma X-Team --value-stdin and mcpscope vault set-header figma X-User --value-stdin"},
		"github-work":    {"warn", "github-work needs a key.", "with: mcpscope vault set-header github-work X-Org --value-stdin"},
		"postgres-local": {"warn", "The last request to postgres-local failed: exec:", "mcpscope verify"},
	} {
		c := find(t, rep, "broker.server."+name)
		if c.Status != want[0] || !strings.HasPrefix(c.Message, want[1]) || !strings.Contains(c.Remediation, want[2]) {
			t.Errorf("%+v", c)
		}
	}

	// Every other text is also for people.
	write(t, filepath.Join(home, ".claude", "mcp-needs-auth-cache.json"), `{"notion":{}}`)
	rep = doctor.Run(context.Background(), m)
	if c := find(t, rep, "claude.needs_auth_cache"); c.Status != "warn" || !strings.Contains(c.Remediation, "~/.claude/mcp-needs-auth-cache.json") {
		t.Errorf("%+v", c)
	}
	for _, c := range rep.Checks {
		for _, word := range []string{"daemon", "broker", "oauth", "vendor", "kill", "vault"} {
			if c.Message == "" || strings.Contains(strings.ToLower(c.Message), word) {
				t.Errorf("%q is no word for people: %+v", word, c)
			}
		}
	}
}

// A remote server writes a part of the error that the service keeps. Its words are no lost sign-in and
// no refused key. They must not act on a terminal, and the address in front of them can hold a key.
func TestHealthReadsTheLastErrorWithCare(t *testing.T) {
	isolatedHome(t)
	m := newManifest()
	cases := map[string]struct{ state, lastError, says string }{
		"linear": {`"oauth_status":"authenticated","connected":true,"tool_count":3`, "upstream RPC error -32000: upstream billing HTTP 401", "linear is fine."},
		"github": {`"oauth_status":"vaulted_header","connected":true,"tool_count":3`, "upstream RPC error -32000: HTTP 401", "github is fine."},
		"figma":  {`"oauth_status":"authenticated","connected":true,"tool_count":3`, "context canceled", "figma is fine."},
		// This one has no tools at all, but agents get nothing from the next one.
		"playwright": {`"oauth_status":"authenticated","connected":true`, "upstream RPC error -32601: Method not found", "playwright is fine."},
		"sentry":     {`"oauth_status":"authenticated","connected":true`, "upstream RPC error -32001: not allowed", "The last request to sentry failed: upstream RPC error -32001: not allowed."},
		// An agent gave up, because the server never answered.
		"notion":      {`"oauth_status":"authenticated"`, `Post "https://mcp.example.com/mcp?key=FAKE": context canceled`, "The last request to notion failed: context canceled."},
		"notion-work": {`"oauth_status":"authenticated"`, "see https://mcp.example.com/help?id=FAKE\x1b[2J\r\nfor help", "The last request to notion-work failed: see https://mcp.example.com/help for help."},
	}
	var live []string
	for name, tc := range cases {
		srv := manifest.ServerConfig{Transport: "http", URL: "https://mcp.example.com/mcp", AuthTier: "broker"}
		if name == "github" {
			srv.AuthTier, srv.Headers = "vaulted_header", map[string]string{"X-Key": manifest.VaultedHeaderPrefix + "account"}
		}
		m.Servers[name] = srv
		text, _ := json.Marshal(tc.lastError)
		live = append(live, fmt.Sprintf(`{"name":%q,"enabled":true,"authenticated":true,%s,"last_error":%s}`, name, tc.state, text))
	}
	startService(t, `{"servers":[`+strings.Join(live, ",")+`]}`)
	rep := doctor.Run(context.Background(), m)
	for name, tc := range cases {
		c := find(t, rep, "broker.server."+name)
		if c.Message != tc.says || strings.Contains(c.Detail, "FAKE") || strings.Contains(c.Detail, "\x1b") {
			t.Errorf("%+v", c)
		}
	}
}

// In a sandbox nobody may connect to the service, although it runs. The advice was to install it.
func TestABlockedServiceIsNotAStoppedOne(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may connect to every socket")
	}
	isolatedHome(t)
	startService(t, `{"servers":[]}`)
	if err := os.Chmod(manifest.SocketPath(manifest.DefaultStateDir()), 0); err != nil {
		t.Fatal(err)
	}
	c := find(t, doctor.Run(context.Background(), newManifest()), "broker.health")
	if c.Status != "warn" || !strings.Contains(c.Message, "blocks the connection") || !strings.Contains(c.Remediation, "normal terminal") {
		t.Errorf("%+v", c)
	}
}

// A command can restart only an installed service. Every other one belongs to the program that started it.
func TestAServiceThatIsNotInstalledGetsNoCommand(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("XDG_CONFIG_HOME", "")
	startService(t, `[`)
	fix := func() string {
		return find(t, doctor.Run(context.Background(), newManifest()), "broker.servers").Remediation
	}
	if got := fix(); runtime.GOOS != "darwin" && (strings.Contains(got, "MCPScope app") || !strings.Contains(got, "mcpscope serve")) {
		t.Errorf("wrong platform advice: %s", got)
	}
	if got := fix(); strings.Contains(got, "mcpscope service") || !strings.HasSuffix(got, "then start it again.") {
		t.Errorf("not installed: %s", got)
	}
	write(t, filepath.Join(home, "Library", "LaunchAgents", "dev.brandonwie.mcpscope.daemon.plist"), "")
	write(t, filepath.Join(home, ".config", "systemd", "user", "dev.brandonwie.mcpscope.daemon.service"), "")
	if got := fix(); got != "Restart it with: mcpscope service restart" {
		t.Errorf("installed: %s", got)
	}
}

// T3 Code can keep servers from its agents, and nobody without it reads its name.
func TestHealthNamesWhatIsOffInT3Code(t *testing.T) {
	home := isolatedHome(t)
	m := newManifest()
	connect(m, "web-app", newRepo(t, filepath.Join(home, "web-app")), "claude", "codex")
	check := func(settings string) (lines []string) {
		if settings != "" {
			write(t, filepath.Join(home, ".t3", "userdata", "settings.json"), settings)
		}
		rep := doctor.Run(context.Background(), m)
		for _, c := range rep.Checks {
			if c.Name == "t3code.servers" {
				lines = append(lines, c.Status+": "+c.Message+" "+c.Remediation)
			} else if strings.Contains(c.Message+c.Remediation+c.Detail, "T3 Code") {
				t.Errorf("%s: %+v", settings, c)
			}
		}
		return lines
	}
	for settings, want := range map[string][]string{
		"":                 nil,
		`{"mcpServers": `:  nil, // T3 Code cannot use that either
		`{"theme": "dark"`: nil,
		`{}`:               {"ok: T3 Code leaves your servers as they are. "},
		`{"disabledAgentMcpServers": ["notion", "linear"]}`: {
			"warn: notion is turned off in T3 Code. Agents in T3 Code do not load it in web-app. Turn it on there: Settings > Tools > Found in your agents."},
		`{"mcpServers": {"notion": {"transport": {"type": "http", "url": "https://mcp.example.com"}}}}`: {
			"warn: T3 Code has its own notion. Agents in T3 Code use that one, so the switches of MCPScope do not count there. Take it out or rename it in T3 Code: Settings > Tools."},
	} {
		if settings == "" {
			if err := os.RemoveAll(filepath.Join(home, ".t3")); err != nil {
				t.Fatal(err)
			}
		}
		if got := check(settings); !slices.Equal(got, want) {
			t.Errorf("%s:\n got  %q\n want %q", settings, got, want)
		}
	}
}

func TestHealthReportsAnOldServiceAndARefusedSignIn(t *testing.T) {
	isolatedHome(t)
	m := newManifest()
	state := manifest.DefaultStateDir()
	store, err := oauth.NewStore(state)
	if err != nil {
		t.Fatal(err)
	}
	url := m.Servers["notion"].URL
	if err := store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: url, AccessToken: "made-up", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	record, ok := store.Get("notion", url)
	if !ok {
		t.Fatal("could not read the fixture")
	}
	write(t, filepath.Join(state, "state", "refused.json"), fmt.Sprintf(`{"notion":%d}`, record.UpdatedAt.UnixNano()))
	startServiceWithInfo(t, `{"servers":[{"name":"notion","enabled":true,"authenticated":true,"oauth_status":"authenticated"}]}`, `{"version":"0.3.0"}`)
	report := doctor.Run(context.Background(), m)
	if c := find(t, report, "broker.health"); c.Status != "warn" || !strings.Contains(c.Message, "0.3.0") {
		t.Errorf("the running version: %+v", c)
	}
	if c := find(t, report, "broker.server.notion"); c.Status != "warn" || !strings.Contains(c.Remediation, "mcpscope login notion") {
		t.Errorf("the refused sign-in: %+v", c)
	}
}

func TestNoPauseWarningWhenOnlyAgentsStartTheCommand(t *testing.T) {
	isolatedHome(t)
	m := newManifest()
	m.Servers["playwright"] = manifest.ServerConfig{Transport: "stdio", Command: "npx", StdioMode: "direct", AllowDaemonStdio: true}
	startServiceWithInfo(t, `{"servers":[{"name":"playwright","enabled":false}]}`, `{"version":"0.4.0"}`)
	report := doctor.Run(context.Background(), m)
	if c := find(t, report, "broker.server.playwright"); c.Status != "ok" || strings.Contains(c.Message, "paused") {
		t.Errorf("no Live use here: %+v", c)
	}
}
