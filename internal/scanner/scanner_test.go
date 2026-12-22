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

func TestLoopbackBrokerBearerHeaderNotFlaggedAsInlineSecret(t *testing.T) {
	repo := t.TempDir()
	// 1. Clean Phase 2 .mcp.json + .codex/config.toml with loopback Bearer token -> MUST NOT flag ContainsSecrets / HasInlineSecrets!
	mcpJSON := `{"_comment":"mcpscope-generated: managed by MCPScope","mcpServers":{"notion":{"type":"http","url":"http://127.0.0.1:8787/mcp/r/demo/s/notion","headers":{"Authorization":"Bearer 0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}}}}`
	mcpPath := filepath.Join(repo, ".mcp.json")
	mustWrite(t, mcpPath, mcpJSON)
	cfg, err := InspectConfigFile(repo, mcpPath, "claude")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ContainsSecrets || len(cfg.Servers) != 1 || cfg.Servers[0].HasInlineSecrets || !cfg.Servers[0].AlreadyBrokered {
		t.Fatalf("expected clean brokered .mcp.json without secret flags, got %+v", cfg)
	}

	codexTOML := "# mcpscope-managed-mcp-ids-v1: notion\n[mcp_servers.notion]\nurl = \"http://127.0.0.1:8787/mcp/r/demo/s/notion\"\nhttp_headers = { \"Authorization\" = \"Bearer 0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\" }\n"
	codexPath := filepath.Join(repo, ".codex", "config.toml")
	mustMkdir(t, filepath.Dir(codexPath))
	mustWrite(t, codexPath, codexTOML)
	ccfg, err := InspectConfigFile(repo, codexPath, "codex")
	if err != nil {
		t.Fatal(err)
	}
	if ccfg.ContainsSecrets || len(ccfg.Servers) != 1 || ccfg.Servers[0].HasInlineSecrets || !ccfg.Servers[0].AlreadyBrokered {
		t.Fatalf("expected clean brokered codex config without secret flags, got %+v", ccfg)
	}

	// 2. Mixed file with a REAL non-brokered upstream Bearer token MUST STILL flag ContainsSecrets=true and HasInlineSecrets=true!
	mixedJSON := `{"mcpServers":{"notion":{"type":"http","url":"http://127.0.0.1:8787/mcp/r/demo/s/notion","headers":{"Authorization":"Bearer 0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}},"direct":{"type":"http","url":"https://api.example.com/mcp","headers":{"Authorization":"Bearer real-upstream-secret-token-9999"}}}}`
	mixedPath := filepath.Join(repo, "mixed.mcp.json")
	mustWrite(t, mixedPath, mixedJSON)
	mcfg, err := InspectConfigFile(repo, mixedPath, "claude")
	if err != nil {
		t.Fatal(err)
	}
	if !mcfg.ContainsSecrets {
		t.Fatalf("expected mixed file with real upstream Bearer secret to flag ContainsSecrets=true: %+v", mcfg)
	}
	for _, s := range mcfg.Servers {
		if s.Name == "notion" && s.HasInlineSecrets {
			t.Fatalf("brokered server should not be flagged HasInlineSecrets: %+v", s)
		}
		if s.Name == "direct" && !s.HasInlineSecrets {
			t.Fatalf("direct server with real Bearer token MUST be flagged HasInlineSecrets: %+v", s)
		}
	}
}
func TestLoopbackScopedPaths(t *testing.T) {
	for _, path := range []string{"/mcp/s/x", "/mcp/r/app/s/x"} {
		if !isLoopbackProxyPath("http://localhost:8787"+path) || isLoopbackProxyPath("https://example.org"+path) || isLoopbackProxyPath("http://localhost"+path+"/extra") {
			t.Error(path)
		}
	}
}

func TestGatewayAlreadyBrokered(t *testing.T) {
	repo := t.TempDir()
	for format, body := range map[string]string{
		"claude": `{"mcpServers":{"mcpscope":{"type":"http","url":"http://127.0.0.1:8787/mcp/r/demo/gateway","headers":{"Authorization":"Bearer 0123456789abcdef0123456789abcdef"}}}}`,
		"codex": `[mcp_servers.mcpscope]
url = "http://localhost:8787/mcp/r/demo/gateway"
http_headers = { "Authorization" = "Bearer 0123456789abcdef0123456789abcdef" }`,
	} {
		path := filepath.Join(repo, format)
		mustWrite(t, path, body)
		cfg, err := InspectConfigFile(repo, path, format)
		if err != nil || cfg.ContainsSecrets || len(cfg.Servers) != 1 || !cfg.Servers[0].AlreadyBrokered || cfg.Servers[0].HasInlineSecrets {
			t.Fatalf("%s: %+v %v", format, cfg, err)
		}
	}
	if isLoopbackProxyPath("https://example.org/mcp/r/demo/gateway") {
		t.Fatal("non-loopback exemption")
	}
}

func TestCodexDottedIDHeaderOrderAndIDEFormatsScrubbing(t *testing.T) {
	repo := t.TempDir()
	// Codex dotted server ID with http_headers appearing BEFORE url.
	codexBody := "[mcp_servers.\"a.b\"]\nhttp_headers = { \"Authorization\" = \"Bearer 0123456789abcdef0123456789abcdef\" }\nurl = \"http://127.0.0.1:8787/mcp/r/demo/s/a.b\"\n"
	codexPath := filepath.Join(repo, ".codex", "config.toml")
	mustMkdir(t, filepath.Dir(codexPath))
	mustWrite(t, codexPath, codexBody)
	ccfg, err := InspectConfigFile(repo, codexPath, "codex")
	if err != nil || ccfg.ContainsSecrets || len(ccfg.Servers) != 1 || ccfg.Servers[0].Name != "a.b" || !ccfg.Servers[0].AlreadyBrokered || ccfg.Servers[0].HasInlineSecrets {
		t.Fatalf("dotted codex id / header-before-url failed: %+v err=%v", ccfg, err)
	}

	// VS Code (`servers`) and OpenCode (`mcp.servers`) loopback Bearer scrubbing.
	vscodePath := filepath.Join(repo, ".vscode", "mcp.json")
	mustMkdir(t, filepath.Dir(vscodePath))
	mustWrite(t, vscodePath, `{"servers":{"mcpscope":{"url":"http://127.0.0.1:8787/mcp/r/demo/gateway","headers":{"Authorization":"Bearer 0123456789abcdef0123456789abcdef"}}}}`)
	vcfg, err := InspectConfigFile(repo, vscodePath, "vscode")
	if err != nil || vcfg.ContainsSecrets || len(vcfg.Servers) != 1 || !vcfg.Servers[0].AlreadyBrokered {
		t.Fatalf("vscode brokered bearer scrubbing failed: %+v err=%v", vcfg, err)
	}

	ocPath := filepath.Join(repo, "opencode.json")
	mustWrite(t, ocPath, `{"mcp":{"servers":{"mcpscope":{"url":"http://127.0.0.1:8787/mcp/r/demo/gateway","headers":{"Authorization":"Bearer 0123456789abcdef0123456789abcdef"}}}}}`)
	ocfg, err := InspectConfigFile(repo, ocPath, "opencode")
	if err != nil || ocfg.ContainsSecrets || len(ocfg.Servers) != 1 || !ocfg.Servers[0].AlreadyBrokered {
		t.Fatalf("opencode brokered bearer scrubbing failed: %+v err=%v", ocfg, err)
	}
}

func TestOpenCodeReadsCommentsAndBothSchemas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.jsonc")
	mustWrite(t, path, `{
  // comment with "quotes" and a trailing comma below
  "mcp": {
    "timeout": 5000,
    "old": { "type": "remote", "url": "https://old.example.com/mcp" }, /* version 1 */
    "servers": {
      "new": { "type": "remote", "url": "https://new.example.com/mcp?a=,}" },
      "tool": { "type": "local", "command": ["uvx", "tool"], "environment": { "MODE": "ro" }, },
    },
  },
}`)
	cfg, err := InspectConfigFile("", path, "opencode")
	if err != nil || cfg.ParseError != "" {
		t.Fatalf("%v %q", err, cfg.ParseError)
	}
	got := map[string]DiscoveredServer{}
	for _, s := range cfg.Servers {
		got[s.Name] = s
	}
	if len(got) != 3 || got["old"].URL != "https://old.example.com/mcp" || got["new"].URL != "https://new.example.com/mcp?a=,}" || got["tool"].Command != "uvx" || len(got["tool"].EnvKeys) != 1 {
		t.Fatalf("unexpected servers: %+v", got)
	}
}
