package audit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	_ "github.com/brandonwie/mcpscope/internal/testenv"
)

func TestAGYSourcesAndGlobalPlanHash(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	global := filepath.Join(home, ".gemini/config/mcp_config.json")
	for _, p := range []string{global, filepath.Join(home, ".gemini/config/plugins/demo/mcp_config.json"), filepath.Join(repo, ".agents/mcp_config.json")} {
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(`{"mcpServers":{"example":{"command":"echo"}}}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	opts := Options{RepoPath: repo, HomeDir: home}
	a, err := Run(opts)
	if err != nil || len(a.GlobalSources) != 2 || len(a.Repos) != 1 || len(a.Repos[0].Sources) != 1 {
		t.Fatalf("%+v %v", a, err)
	}
	if err := os.WriteFile(global, []byte(`{"mcpServers":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := Run(opts)
	if err != nil || a.Repos[0].PlanSHA256 == b.Repos[0].PlanSHA256 {
		t.Fatal("stale plan after global edit", err)
	}
}

func TestAGYDisabledPluginDoesNotShadowRepo(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	dir := filepath.Join(home, ".gemini/config")
	plugin := filepath.Join(dir, "plugins/notes-pack/mcp_config.json")
	if err := os.MkdirAll(filepath.Dir(plugin), 0o700); err != nil {
		t.Fatal(err)
	}
	const address = "https://notes.example/mcp"
	if err := os.WriteFile(plugin, []byte(`{"mcpServers":{"notes":{"serverUrl":"`+address+`"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{"notes": {Transport: "http", URL: address, AuthTier: "broker"}},
		Repos: map[string]manifest.RepoConfig{"demo": {Path: repo, Vendors: []string{"agy"},
			Servers: map[string]manifest.ServerToggle{"notes": {Enabled: true}}}},
	}
	check := func(settings string, wantConflict bool) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(settings), 0o600); err != nil {
			t.Fatal(err)
		}
		r, err := Run(Options{RepoPath: repo, HomeDir: home, Manifest: m})
		if err != nil || len(r.Repos) != 1 {
			t.Fatalf("audit: %+v, %v", r, err)
		}
		found := false
		for _, c := range r.Conflicts {
			if c.Code == "global_direct_shadows_or_duplicates" && c.Server == "notes" && c.Vendor == "agy" && c.Severity == "critical" {
				found = true
			}
		}
		if found != wantConflict {
			t.Fatalf("settings %q, want conflict %t, got %+v", settings, wantConflict, r.Conflicts)
		}
		return r.Repos[0].PlanSHA256
	}
	on := check(`{"plugins":{"notes-pack":{"enabled":true}}}`, true)
	off := check(`{"plugins":{"notes-pack":{"enabled":false}}}`, false)
	if on == off {
		t.Fatal("disabling a plugin must invalidate the old review")
	}
	check(`{"plugins":{"notes-pack":{"enabled":true}}}`, true)
	check(`{"plugins":{"other":{"enabled":false}}}`, true)
	check(`{"plugins":{"notes-pack":{}}}`, true)
	check(`{"plugins":{"notes-pack":{"enabled":"false"}}}`, true)
	check(`{"plugins":{"notes-pack":{"enabled":false}}`, true) // incomplete settings
}

// Claude and Codex rewrite their global files all the time. Only a change to the
// MCP entries may invalidate a reviewed plan.
func TestPlanHashTracksOnlyMCPEntriesOfGlobalConfigs(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if real, err := filepath.EvalSymlinks(repo); err == nil {
		repo = real
	}
	claude, codex := filepath.Join(home, ".claude.json"), filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(codex), 0o700); err != nil {
		t.Fatal(err)
	}
	plan := func(claudeText, codexText string) string {
		t.Helper()
		if err := os.WriteFile(claude, []byte(claudeText), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(codex, []byte(codexText), 0o600); err != nil {
			t.Fatal(err)
		}
		rep, err := Run(Options{RepoPath: repo, HomeDir: home})
		if err != nil || len(rep.Repos) != 1 {
			t.Fatalf("%+v %v", rep, err)
		}
		return rep.Repos[0].PlanSHA256
	}
	claudeDoc := func(startups, global, project string) string {
		return `{"numStartups":` + startups + `,"mcpServers":{"a":{"command":"` + global + `"}},"projects":{"` + repo + `":{"mcpServers":{"b":{"command":"` + project + `"}}}}}`
	}
	const codexDoc = "model = \"one\"\n\n[mcp_servers.c]\ncommand = \"echo\"\nstartup_timeout_sec = 10\n"
	base := plan(claudeDoc("1", "echo", "echo"), codexDoc)

	same := map[string]string{
		"claude state": plan(claudeDoc("2", "echo", "echo"), codexDoc),
		"codex state":  plan(claudeDoc("1", "echo", "echo"), strings.Replace(codexDoc, "one", "two", 1)+"\n[projects.\"/tmp/x\"]\ntrust_level = \"trusted\"\n"),
	}
	for name, got := range same {
		if got != base {
			t.Errorf("%s changed the plan", name)
		}
	}
	changed := map[string]string{
		"claude global server":  plan(claudeDoc("1", "other", "echo"), codexDoc),
		"claude project server": plan(claudeDoc("1", "echo", "other"), codexDoc),
		"codex server":          plan(claudeDoc("1", "echo", "echo"), strings.Replace(codexDoc, "= 10", "= 20", 1)),
	}
	for name, got := range changed {
		if got == base {
			t.Errorf("%s did not change the plan", name)
		}
	}
}

func TestAuditGatewayAndClaudeLocalFallbackExternalWorktreeClassifiedProxied(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", home)

	repo := filepath.Join(home, "repo")
	extWT := filepath.Join(home, "ext-wt")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "t@e.com"},
		{"config", "user.name", "T"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(`{"mcpServers":{"notion":{"url":"https://mcp.notion.com/mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", ".mcp.json"},
		{"commit", "-q", "-m", "init"},
		{"worktree", "add", "-q", "-b", "ext", extWT},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}

	m := &manifest.Manifest{
		SchemaVersion: 1,
		Broker:        manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{
			"notion": {Transport: "http", URL: "https://mcp.notion.com/mcp", AuthTier: "broker"},
		},
		Repos: map[string]manifest.RepoConfig{
			"repo": {Path: repo, Vendors: []string{"claude"}, ClaudeLocalFallback: true, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}},
		},
	}
	if rep, err := renderer.Render(m, renderer.Options{StateDir: filepath.Join(home, "state"), ClaudeConfigDir: home}); err != nil || rep.Refused {
		t.Fatalf("render fallback failed: %+v err=%v", rep, err)
	}
	aud, err := Run(Options{RepoPath: repo, HomeDir: home, ClaudeConfigDir: home, Manifest: m})
	if err != nil || len(aud.Repos) != 1 {
		t.Fatalf("audit failed: %+v err=%v", aud, err)
	}
	ra := aud.Repos[0]
	if ra.MigrationState != "proxied" {
		t.Fatalf("expected MigrationState=proxied for claude_local_fallback repo, got %q (conflicts=%+v)", ra.MigrationState, ra.Conflicts)
	}
	for _, c := range ra.Conflicts {
		if c.Code == "direct_url_bypassing_broker" || c.Code == "claude_project_entry_shadows" || c.Code == "wrong_broker_endpoint" {
			t.Fatalf("unexpected conflict on overridden worktree: %+v", c)
		}
	}

	path := renderer.ClaudeConfigPath(home)
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), m.BrokerGatewayEndpointURL("repo")) {
		t.Fatalf("missing gateway: %v", err)
	}
	wrong := strings.ReplaceAll(string(raw), m.BrokerGatewayEndpointURL("repo"), m.BrokerGatewayEndpointURL("other"))
	if err := os.WriteFile(path, []byte(wrong), 0600); err != nil {
		t.Fatal(err)
	}
	aud, err = Run(Options{RepoPath: repo, HomeDir: home, ClaudeConfigDir: home, Manifest: m})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range aud.Conflicts {
		if c.Server == manifest.GatewayServerName && c.Code == "wrong_broker_endpoint" {
			return
		}
	}
	t.Fatal("missed wrong gateway repo", aud.Conflicts)
}

func TestAuditRenderedStdioShimCleanAndClaudeLocalFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", home)

	repo := filepath.Join(home, "shim-repo")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "t@e.com"},
		{"config", "user.name", "T"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(`{"mcpServers":{"local":{"command":"echo","args":["hi"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", ".mcp.json"}, {"commit", "-q", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}

	m := &manifest.Manifest{
		SchemaVersion: 1,
		Broker:        manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{
			"local": {Transport: "stdio", Command: "echo", Args: []string{"hi"}},
		},
		Repos: map[string]manifest.RepoConfig{
			"shim-repo": {
				Path:                repo,
				Vendors:             []string{"claude", "codex", "agy"},
				ClaudeLocalFallback: true,
				Servers:             map[string]manifest.ServerToggle{"local": {Enabled: true}},
			},
		},
	}
	stateDir := filepath.Join(home, "state")
	if rep, err := renderer.Render(m, renderer.Options{StateDir: stateDir, ClaudeConfigDir: home, BinaryPath: "/usr/local/bin/mcpscope"}); err != nil || rep.Refused {
		t.Fatalf("render failed: %+v err=%v", rep, err)
	}
	aud, err := Run(Options{RepoPath: repo, HomeDir: home, ClaudeConfigDir: home, Manifest: m})
	if err != nil || len(aud.Repos) != 1 {
		t.Fatalf("audit failed: %+v err=%v", aud, err)
	}
	for _, c := range aud.Repos[0].Conflicts {
		if c.Code == "wrong_broker_endpoint" || c.Code == "claude_project_entry_shadows" {
			t.Fatalf("unexpected conflict for rendered stdio-shim: %+v", c)
		}
	}

	// Mutating the rendered shim --repo flag in AGY must trigger wrong_broker_endpoint.
	agyPath := filepath.Join(repo, ".agents", "plugins", "mcpscope-repo", "mcp_config.json")
	raw, err := os.ReadFile(agyPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agyPath, []byte(strings.ReplaceAll(string(raw), `"shim-repo"`, `"wrong-repo"`)), 0o600); err != nil {
		t.Fatal(err)
	}
	aud2, err := Run(Options{RepoPath: repo, HomeDir: home, ClaudeConfigDir: home, Manifest: m})
	if err != nil {
		t.Fatal(err)
	}
	foundWrong := false
	for _, c := range aud2.Conflicts {
		if c.Server == "local" && c.Vendor == "agy" && c.Code == "wrong_broker_endpoint" {
			foundWrong = true
		}
	}
	if !foundWrong {
		t.Fatalf("expected wrong_broker_endpoint for mismatched shim --repo, got %+v", aud2.Conflicts)
	}
}

func TestOpenCodeOverrideAndWorktreeOwner(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(base, "app")
	wt := filepath.Join(base, "wt")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", repo},
		{"-C", repo, "-c", "user.email=t@example.com", "-c", "user.name=T", "commit", "-q", "--allow-empty", "-m", "init"},
		{"-C", repo, "worktree", "add", "-q", "-b", "wt", wt},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{"notion": {Transport: "http", URL: "https://mcp.notion.com/mcp", BrokerID: "notion", AuthTier: "broker"}},
		Repos:   map[string]manifest.RepoConfig{"app": {Path: repo, Vendors: []string{"opencode"}, Worktrees: "auto", Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}}},
	}
	put := func(rel, url string) {
		t.Helper()
		p := filepath.Join(repo, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(`{"mcp":{"servers":{"notion":{"type":"remote","url":"`+url+`"}}}}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	direct := func() (files []string) {
		t.Helper()
		rep, err := Run(Options{RepoPath: repo, HomeDir: base, Manifest: m})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range rep.Repos[0].Conflicts {
			if c.Code == "direct_url_bypassing_broker" {
				rel, _ := filepath.Rel(repo, c.RepoConfigPath)
				files = append(files, rel)
			}
		}
		return files
	}
	put("opencode.json", "https://mcp.notion.com/mcp")
	if got := direct(); len(got) != 1 || got[0] != "opencode.json" {
		t.Fatalf("direct entry not reported: %v", got)
	}
	put(filepath.Join(".opencode", "opencode.json"), "http://127.0.0.1:8787/mcp/r/app/s/notion")
	if got := direct(); len(got) != 0 {
		t.Fatalf("overridden entry still reported: %v", got)
	}
	put(filepath.Join(".opencode", "opencode.jsonc"), "https://mcp.notion.com/mcp")
	if got := direct(); len(got) != 1 || got[0] != filepath.Join(".opencode", "opencode.jsonc") {
		t.Fatalf("stronger direct entry not reported: %v", got)
	}

	rep, err := Run(Options{RepoPath: wt, HomeDir: base, Manifest: m})
	if err != nil || rep.Repos[0].WorktreeOf != "app" {
		t.Fatalf("worktree owner not found: %+v %v", rep, err)
	}
}
