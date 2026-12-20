package audit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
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
