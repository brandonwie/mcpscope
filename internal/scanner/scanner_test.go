package scanner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScanRefusesHomeWithoutAllowHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	_, err = ScanRoots([]string{home}, Options{MaxDepth: 1, AllowHome: false})
	if err == nil || !strings.Contains(err.Error(), "TCC") {
		t.Fatalf("expected $HOME refusal citing TCC, got %v", err)
	}
}

func TestScanMultiVendorRedactionForeignAndCycles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()

	// 1. Repo with Claude (.mcp.json containing an inline secret) + Codex (B3 owned) + OpenCode + AGY plugin
	repoA := filepath.Join(root, "repo-a")
	mustMkdir(t, filepath.Join(repoA, ".codex"))
	mustMkdir(t, filepath.Join(repoA, ".cursor"))
	mustMkdir(t, filepath.Join(repoA, ".vscode"))
	mustMkdir(t, filepath.Join(repoA, ".agents", "plugins", "custom-plugin"))
	mustMkdir(t, filepath.Join(repoA, "node_modules", "ignored-pkg"))

	rawSecret := "ghp_1234567890abcdefghijklmnop1234"
	mustWrite(t, filepath.Join(repoA, ".mcp.json"), `{
  "mcpServers": {
    "notion": { "type": "http", "url": "https://mcp.notion.com/mcp" },
    "leaky": {
      "command": "node",
      "args": ["--token", "`+rawSecret+`"],
      "headers": { "Authorization": "Bearer supersecrettokenvalue123456" }
    }
  }
}`)
	mustWrite(t, filepath.Join(repoA, ".codex", "config.toml"), `# b3-managed-mcp-ids-v1: atlassian
[mcp_servers.atlassian]
url = "https://mcp.atlassian.com/v1/mcp"
`)
	mustWrite(t, filepath.Join(repoA, ".cursor", "mcp.json"), `{
  "mcpServers": { "slack": { "url": "https://mcp.slack.com/mcp" } }
}`)
	mustWrite(t, filepath.Join(repoA, ".vscode", "mcp.json"), `{
  "servers": { "linear": { "url": "https://mcp.linear.app/mcp" } }
}`)
	mustWrite(t, filepath.Join(repoA, "opencode.json"), `{
  "mcp": { "datadog": { "url": "https://mcp.datadoghq.com/api/unstable/mcp-server/mcp" } }
}`)
	mustWrite(t, filepath.Join(repoA, ".agents", "plugins", "custom-plugin", "mcp_config.json"), `{
  "mcpServers": { "stripe": { "serverUrl": "https://mcp.stripe.com" } }
}`)
	// Noise inside node_modules MUST be skipped
	mustWrite(t, filepath.Join(repoA, "node_modules", "ignored-pkg", ".mcp.json"), `{
  "mcpServers": { "should-not-appear": { "url": "https://evil.example/mcp" } }
}`)
	// Symlink cycle must not loop or escape
	if err := os.Symlink(root, filepath.Join(repoA, "loop-back")); err != nil {
		t.Fatal(err)
	}

	rep, err := ScanRoots([]string{root}, Options{MaxDepth: 4})
	if err != nil {
		t.Fatalf("ScanRoots failed: %v", err)
	}
	if rep.SkippedDirs < 1 {
		t.Errorf("expected node_modules to be skipped, got SkippedDirs=%d", rep.SkippedDirs)
	}
	if len(rep.Configs) != 6 {
		t.Fatalf("expected 6 discovered configs (claude, codex, cursor, vscode, opencode, agy), got %d: %+v", len(rep.Configs), rep.Configs)
	}

	byFormat := map[string]DiscoveredConfig{}
	for _, c := range rep.Configs {
		byFormat[c.Format] = c
		if len(c.SHA256) != 64 {
			t.Errorf("%s: expected 64-char sha256, got %q", c.Format, c.SHA256)
		}
	}

	claude := byFormat["claude"]
	if !claude.ContainsSecrets {
		t.Error("expected claude config to flag ContainsSecrets=true")
	}
	for _, s := range claude.Servers {
		for _, a := range s.Args {
			if strings.Contains(a, rawSecret) {
				t.Fatalf("raw secret leaked in scanned args: %s", a)
			}
		}
		if s.Name == "leaky" && !s.HasInlineSecrets {
			t.Error("expected leaky server to flag HasInlineSecrets=true")
		}
	}

	if byFormat["codex"].ForeignManager != "b3" {
		t.Errorf("expected codex ForeignManager=b3, got %q", byFormat["codex"].ForeignManager)
	}
	if len(byFormat["cursor"].Servers) != 1 || byFormat["cursor"].Servers[0].SuggestedAuthTier != "vendor_managed" {
		t.Errorf("expected cursor slack to suggest vendor_managed, got %+v", byFormat["cursor"].Servers)
	}
	if len(byFormat["vscode"].Servers) != 1 || byFormat["vscode"].Servers[0].Name != "linear" {
		t.Errorf("unexpected vscode servers: %+v", byFormat["vscode"].Servers)
	}
	if len(byFormat["opencode"].Servers) != 1 || byFormat["opencode"].Servers[0].Name != "datadog" {
		t.Errorf("unexpected opencode servers: %+v", byFormat["opencode"].Servers)
	}
	if len(byFormat["agy"].Servers) != 1 || byFormat["agy"].Servers[0].Name != "stripe" {
		t.Errorf("unexpected agy servers: %+v", byFormat["agy"].Servers)
	}
}

func mustMkdir(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, p, body string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
func TestScanAGYHomePluginsAndRepository(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	for _, p := range []string{filepath.Join(home, ".gemini/config/mcp_config.json"), filepath.Join(home, ".gemini/config/plugins/demo/mcp_config.json"), filepath.Join(repo, ".agents/mcp_config.json")} {
		mustMkdir(t, filepath.Dir(p))
		mustWrite(t, p, `{"mcpServers":{"example":{"command":"echo"}}}`)
	}
	report, err := ScanRoots([]string{repo}, Options{})
	if err != nil || len(report.Configs) != 1 || len(report.GlobalConfigs) != 2 {
		t.Fatalf("expected 1 repo config and 2 global configs, got %+v err %v", report, err)
	}
	if report.Configs[0].RepoRoot == "" {
		t.Fatalf("expected non-empty RepoRoot for workspace config: %+v", report.Configs[0])
	}
}
func TestLoopbackScopedPaths(t *testing.T) {
	for _, path := range []string{"/mcp/s/x", "/mcp/r/app/s/x"} {
		if !isLoopbackProxyPath("http://localhost:8787"+path) || isLoopbackProxyPath("https://example.org"+path) || isLoopbackProxyPath("http://localhost"+path+"/extra") {
			t.Error(path)
		}
	}
}
