package renderer

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
	_ "github.com/brandonwie/mcpscope/internal/testenv"
)

func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "README.md")
	runGit(t, dir, "commit", "-m", "init")
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestRenderAllVendorsWorktreesRetirementAndClean(t *testing.T) {
	t.Setenv("MCPSCOPE_STATE_DIR", t.TempDir())
	base := t.TempDir()
	repo := filepath.Join(base, "demo-repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)

	// Create BOTH a nested worktree (.worktrees/wt-nested) AND an external worktree (../wt-ext)
	nestedWT := filepath.Join(repo, ".worktrees", "wt-nested")
	extWT := filepath.Join(base, "wt-ext")
	runGit(t, repo, "worktree", "add", "-b", "wt-nested", nestedWT)
	runGit(t, repo, "worktree", "add", "-b", "wt-ext", extWT)

	// Seed a hand-authored Codex table inside .codex/config.toml to verify preservation
	codexPayload := filepath.Join(repo, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(codexPayload), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexPayload, []byte("[custom_user_section]\nkeep_me = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		Broker:        manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{
			"notion": {
				Transport: "http",
				URL:       "https://mcp.notion.com/mcp",
				BrokerID:  "notion",
				AuthTier:  "broker",
			},
			"slack": {
				Transport: "http",
				URL:       "https://mcp.slack.com/mcp",
				AuthTier:  "vendor_managed", // intentionally skipped from broker rendering
			},
			"local-tool": {
				Transport:      "stdio",
				StdioMode:      "direct",
				Command:        "$HOME/bin/local-mcp",
				Args:           []string{"--cfg", "$HOME/.config/local.json"},
				Env:            map[string]string{"DATA_DIR": "$HOME/data"},
				StartupTimeout: 20,
			},
		},
		Repos: map[string]manifest.RepoConfig{
			"demo": {
				Path:      repo,
				Vendors:   []string{"claude", "codex", "agy"},
				Worktrees: "auto",
				Servers: map[string]manifest.ServerToggle{
					"notion":     {Enabled: true},
					"slack":      {Enabled: true},
					"local-tool": {Enabled: true},
				},
			},
		},
	}

	rep, err := Render(m, Options{EnsureExclude: true})
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if rep.Refused {
		t.Fatalf("expected no refused actions, got %+v", rep.Actions)
	}

	// Verify Claude payload + $HOME expansion + vendor_managed exclusion
	claudeRaw, err := os.ReadFile(filepath.Join(repo, ".mcp.json"))
	if err != nil {
		t.Fatalf("read .mcp.json: %v", err)
	}
	var claudeDoc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(claudeRaw, &claudeDoc); err != nil {
		t.Fatal(err)
	}
	if claudeDoc.MCPServers["notion"]["url"] != "http://127.0.0.1:8787/mcp/r/demo/s/notion" {
		t.Fatalf("unexpected notion url: %+v", claudeDoc.MCPServers["notion"])
	}
	if _, hasSlack := claudeDoc.MCPServers["slack"]; hasSlack {
		t.Fatal("vendor_managed server slack should not be proxied into .mcp.json")
	}
	home, _ := os.UserHomeDir()
	if claudeDoc.MCPServers["local-tool"]["command"] != filepath.Join(home, "bin", "local-mcp") {
		t.Fatalf("expected $HOME expanded in command, got %v", claudeDoc.MCPServers["local-tool"]["command"])
	}

	// All three vendors materialize physical attachments in BOTH nested and external
	// worktrees so per-worktree headers (e.g. X-MCPScope-Worktree) stay isolated.
	for _, wt := range []string{nestedWT, extWT} {
		if f, err := os.Lstat(filepath.Join(wt, ".mcp.json")); err != nil || !f.Mode().IsRegular() {
			t.Errorf("Claude SHOULD materialize .mcp.json physically in worktree %s: %v", wt, err)
		}
		if f, err := os.Lstat(filepath.Join(wt, ".codex")); err != nil || !f.IsDir() {
			t.Errorf("Codex MUST materialize .codex physically in worktree %s: %v", wt, err)
		}
		if f, err := os.Lstat(filepath.Join(wt, ".agents", "plugins", agyPluginName)); err != nil || !f.IsDir() {
			t.Errorf("AGY MUST materialize plugin physically in worktree %s: %v", wt, err)
		}
	}

	// Codex preserves hand-authored table and renders env
	codexRaw, err := os.ReadFile(codexPayload)
	if err != nil {
		t.Fatal(err)
	}
	codexText := string(codexRaw)
	if !strings.Contains(codexText, "[custom_user_section]\nkeep_me = true") {
		t.Errorf("Codex hand-authored section was lost:\n%s", codexText)
	}
	if !strings.Contains(codexText, `env = { "DATA_DIR" =`) {
		t.Errorf("Codex stdio env was not rendered:\n%s", codexText)
	}

	// Verify .git/info/exclude was updated (not .gitignore)
	if _, err := os.Stat(filepath.Join(repo, ".gitignore")); !os.IsNotExist(err) {
		t.Error("renderer must never create or modify tracked .gitignore")
	}
	excludeRaw, err := os.ReadFile(filepath.Join(repo, ".git", "info", "exclude"))
	for _, line := range []string{"/.mcp.json", "/.codex/config.toml", "/.agents/plugins/mcpscope-repo"} {
		if err != nil || !strings.Contains("\n"+string(excludeRaw), "\n"+line+"\n") {
			t.Errorf("expected .git/info/exclude to contain the line %s, got %q (err=%v)", line, string(excludeRaw), err)
		}
	}

	// --check immediately after Render must report zero drift
	checkRep, err := Render(m, Options{CheckOnly: true})
	if err != nil || checkRep.Drifted || checkRep.Refused {
		t.Fatalf("expected clean --check, got err=%v drifted=%v refused=%v", err, checkRep.Drifted, checkRep.Refused)
	}

	// Broker registrations survive disable. Direct stdio entries still retire.
	m.Repos["demo"].Servers["notion"] = manifest.ServerToggle{Enabled: false}
	if check, err := Render(m, Options{CheckOnly: true}); err != nil || check.Drifted || check.Refused {
		t.Fatalf("broker toggle drift: %+v %v", check, err)
	}
	token, err := manifest.ReadLocalToken(manifest.DefaultStateDir(), "")
	if err != nil || !strings.Contains(codexText, "Bearer "+token) {
		t.Fatal("missing local bearer")
	}
	m.Repos["demo"].Servers["local-tool"] = manifest.ServerToggle{Enabled: false}
	if _, err := Render(m, Options{EnsureExclude: true}); err != nil {
		t.Fatal(err)
	}
	codexAfter, _ := os.ReadFile(codexPayload)
	if !strings.Contains(string(codexAfter), "[mcp_servers.local-tool]\nenabled = false") {
		t.Error("expected retired stdio server")
	}

	// CleanRepo removes ONLY mcpscope-owned stubs & .local/mcpscope
	cleanRep, err := CleanRepo(m, "demo")
	if err != nil {
		t.Fatalf("CleanRepo failed: %v", err)
	}
	if len(cleanRep.Actions) == 0 {
		t.Fatal("expected CleanRepo to record removed items")
	}
	if _, err := os.Lstat(filepath.Join(repo, ".mcp.json")); !os.IsNotExist(err) {
		t.Error("expected .mcp.json stub removed")
	}
	if _, err := os.Lstat(filepath.Join(nestedWT, ".mcp.json")); !os.IsNotExist(err) {
		t.Error("expected nested worktree .mcp.json stub removed")
	}
	if _, err := os.Lstat(filepath.Join(nestedWT, ".codex")); !os.IsNotExist(err) {
		t.Error("expected nested worktree .codex stub removed")
	}
	if _, err := os.Stat(filepath.Join(repo, ".local", "mcpscope")); !os.IsNotExist(err) {
		t.Error("expected .local/mcpscope removed")
	}
}

func TestRenderRefusesForeignB3AndGitTrackedAndUnknownSymlink(t *testing.T) {
	t.Setenv("MCPSCOPE_STATE_DIR", t.TempDir())
	base := t.TempDir()
	repo := filepath.Join(base, "guarded-repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)

	// 1. Track .mcp.json in git -> refused_tracked
	if err := os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(`{"mcpServers":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", ".mcp.json")
	runGit(t, repo, "commit", "-m", "track team mcp")

	// 2. B3-managed .codex -> .local/codex symlink -> refused_foreign
	b3Codex := filepath.Join(repo, ".local", "codex")
	if err := os.MkdirAll(b3Codex, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b3Codex, "config.toml"), []byte("# b3-managed-mcp-ids-v1: notion\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(".local", "codex"), filepath.Join(repo, ".codex")); err != nil {
		t.Fatal(err)
	}

	// 3. Unknown user symlink on AGY plugin path -> refused_foreign
	if err := os.MkdirAll(filepath.Join(repo, ".agents", "plugins"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/nonexistent/custom/plugin", filepath.Join(repo, ".agents", "plugins", agyPluginName)); err != nil {
		t.Fatal(err)
	}

	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		Broker:        manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{
			"notion": {Transport: "http", URL: "https://mcp.notion.com/mcp", AuthTier: "broker"},
		},
		Repos: map[string]manifest.RepoConfig{
			"guarded": {
				Path:    repo,
				Vendors: []string{"claude", "codex", "agy"},
				Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}},
			},
		},
	}

	rep, err := Render(m, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Refused {
		t.Fatal("expected Refused=true for foreign/tracked targets")
	}
	statuses := map[string]string{}
	for _, a := range rep.Actions {
		statuses[a.Vendor] = a.Status
	}
	if statuses["claude"] != "refused_foreign" && statuses["claude"] != "refused_tracked" {
		t.Errorf("expected claude refused, got %q", statuses["claude"])
	}
	if statuses["codex"] != "refused_foreign" {
		t.Errorf("expected codex refused_foreign (B3), got %q", statuses["codex"])
	}
	if statuses["agy"] != "refused_foreign" {
		t.Errorf("expected agy refused_foreign (unknown symlink), got %q", statuses["agy"])
	}

	// 4. B3 sibling AGY plugin (.agents/plugins/b3-repo-mcp) must also refuse duplicate mcpscope-repo plugin
	repoB3Agy := filepath.Join(base, "b3-agy-repo")
	if err := os.MkdirAll(filepath.Join(repoB3Agy, ".agents", "plugins", "b3-repo-mcp"), 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repoB3Agy)
	m.Repos["b3agy"] = manifest.RepoConfig{
		Path:    repoB3Agy,
		Vendors: []string{"agy"},
		Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}},
	}
	rep2, err := Render(m, Options{RepoFilter: "b3agy"})
	if err != nil {
		t.Fatal(err)
	}
	if !rep2.Refused || len(rep2.Actions) == 0 || rep2.Actions[0].Status != "refused_foreign" {
		t.Fatalf("expected B3 sibling AGY plugin to trigger refused_foreign, got %+v", rep2)
	}
}
func TestPhysicalAttachmentsOwnershipAndFallback(t *testing.T) {
	state, repo, home := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("MCPSCOPE_STATE_DIR", state)
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	initGitRepo(t, repo)
	repo, _ = filepath.EvalSymlinks(repo)
	m := &manifest.Manifest{SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(), Servers: map[string]manifest.ServerConfig{"tool": {Transport: "stdio", Command: "echo"}}, Repos: map[string]manifest.RepoConfig{"app": {Path: repo, Vendors: []string{"claude", "codex", "agy"}, Servers: map[string]manifest.ServerToggle{"tool": {Enabled: true}}}}}
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		t.Helper()
		b, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	codex := filepath.Join(repo, ".codex/config.toml")
	keep := filepath.Join(repo, ".codex/skills/keep.md")
	keeps(t) // Git shares .mcp.json later
	original := `# root
model = "local"
instructions = """
[mcp_servers.tool]
"""
[projects."/tmp/a.b"] # preserve
trust_level = 'trusted'
["mcp_servers".'other.id'] # untouched
args = [
  "a",
  "b"
]
`
	write(codex, original)
	write(keep, "keep")
	claude := filepath.Join(repo, ".mcp.json")
	write(claude, `{"mcpServers":{"only-claude":{"command":"private"}}}`)
	rep, err := Render(m, Options{Takeover: true, EnsureExclude: true})
	if err != nil || rep.Refused {
		t.Fatal(rep, err)
	}
	if !strings.HasPrefix(read(codex), original) || !strings.Contains(read(claude), "only-claude") || strings.Contains(read(filepath.Join(repo, pluginDir, "mcp_config.json")), "only-claude") {
		t.Fatal("vendor preservation failed")
	}
	if !strings.Contains(read(filepath.Join(manifest.ReceiptsDir(state), "app.json")), digest([]byte(read(claude)))) {
		t.Fatal("missing receipt hash")
	}
	write(claude, "foreign")
	rep, err = Render(m, Options{})
	if err != nil || !rep.Refused || rep.Actions[0].Status != "refused_drift" || read(claude) != "foreign" {
		t.Fatal(rep, err)
	}
	runGit(t, repo, "add", "-f", ".mcp.json")
	cfg := m.Repos["app"]
	cfg.ClaudeLocalFallback = true
	m.Repos["app"] = cfg
	global := ClaudeConfigPath("")
	write(global, `{"unrelated":1234567890123456789,"projects":{"`+repo+`":{"mcpServers":{"keep":{"command":"other"}}}}}`)
	rep, err = Render(m, Options{})
	if err != nil || rep.Refused || read(claude) != "foreign" || !strings.Contains(read(global), "1234567890123456789") || !strings.Contains(read(global), `"tool"`) {
		t.Fatal(rep, err)
	}
	if _, err := CleanRepo(m, "app"); err != nil {
		t.Fatal(err)
	}
	if read(codex) != original || read(keep) != "keep" || strings.Contains(read(global), `"tool"`) || !strings.Contains(read(global), `"keep"`) {
		t.Fatal("cleanup damaged shared settings")
	}
	if !IsGitTracked(t.TempDir(), "unknown") {
		t.Fatal("git failure must block writes")
	}
}

func TestTOMLRefusesAmbiguousStructures(t *testing.T) {
	for _, src := range []string{"[mcp_servers.x", "key = [1,2", "mcp_servers.x.command = 'echo'", "[mcp_servers]", "bad = \"\"\"open"} {
		if _, err := parseCodex(src); err == nil {
			t.Errorf("accepted %q", src)
		}
	}
}

func TestReceiptDriftRefusesMarkerRetainingUserEditsAndAllowsUnrelatedCodexTables(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(home, "app")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)
	state := filepath.Join(home, "state")
	m := &manifest.Manifest{
		SchemaVersion: 1,
		Broker:        manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{
			"notion": {Transport: "http", URL: "https://mcp.notion.com/mcp", AuthTier: "broker"},
		},
		Repos: map[string]manifest.RepoConfig{
			"app": {Path: repo, Vendors: []string{"claude", "codex", "agy"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}},
		},
	}
	if rep, err := Render(m, Options{StateDir: state, EnsureExclude: true}); err != nil || rep.Refused {
		t.Fatalf("initial render failed: rep=%+v err=%v", rep, err)
	}
	// User edits .mcp.json while keeping the mcpscope-generated comment marker -> MUST refuse drift!
	mcpPath := filepath.Join(repo, ".mcp.json")
	if err := os.WriteFile(mcpPath, []byte(`{"_comment":"mcpscope-generated: managed by MCPScope","mcpServers":{"notion":{"type":"http","url":"http://127.0.0.1:8787/mcp/s/notion"},"hand-added":{"command":"echo"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, err := Render(m, Options{StateDir: state, EnsureExclude: true})
	if err != nil || !rep.Refused || !rep.Drifted {
		t.Fatalf("expected refused_drift on marker-retaining .mcp.json edit, got %+v err=%v", rep, err)
	}
	// Restore .mcp.json cleanly with Takeover so we can test Codex table-scoped drift.
	if rep, err := Render(m, Options{StateDir: state, Takeover: true}); err != nil || rep.Refused {
		t.Fatalf("takeover render failed: %+v err=%v", rep, err)
	}
	// Adding an unrelated user table to .codex/config.toml MUST succeed without drift!
	codexPath := filepath.Join(repo, ".codex", "config.toml")
	raw, _ := os.ReadFile(codexPath)
	withCustom := string(raw) + "\n[mcp_servers.custom]\ncommand = \"echo\"\n"
	if err := os.WriteFile(codexPath, []byte(withCustom), 0o600); err != nil {
		t.Fatal(err)
	}
	if rep, err := Render(m, Options{StateDir: state}); err != nil || rep.Refused {
		t.Fatalf("unrelated codex table edit should be preserved, got %+v err=%v", rep, err)
	}
	// Editing an MCPScope-owned [mcp_servers.notion] table MUST refuse drift!
	raw2, _ := os.ReadFile(codexPath)
	editedOwned := strings.Replace(string(raw2), "http://127.0.0.1:8787/mcp/r/app/s/notion", "https://example.com/override", 1)
	if err := os.WriteFile(codexPath, []byte(editedOwned), 0o600); err != nil {
		t.Fatal(err)
	}
	rep2, err := Render(m, Options{StateDir: state})
	if err != nil || !rep2.Refused || !rep2.Drifted {
		t.Fatalf("expected refused_drift when editing owned codex table, got %+v err=%v", rep2, err)
	}
}

func TestTakeoverReplacesB3SymlinksAndPlugin(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(home, "b3app")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)
	state := filepath.Join(home, "state")

	// Simulate B3 .codex -> .local/codex symlink + .agents/plugins/b3-repo-mcp
	b3Codex := filepath.Join(repo, ".local", "codex")
	if err := os.MkdirAll(b3Codex, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b3Codex, "config.toml"), []byte("# b3-managed\n[mcp_servers.keepme]\ncommand = \"echo\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(".local", "codex"), filepath.Join(repo, ".codex")); err != nil {
		t.Fatal(err)
	}
	b3Agy := filepath.Join(repo, ".agents", "plugins", "b3-repo-mcp")
	if err := os.MkdirAll(b3Agy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b3Agy, "mcp_config.json"), []byte(`{"mcpServers":{"notion":{"url":"https://mcp.notion.com/mcp"},"browser":{"command":"npx","args":["-y","browser-mcp"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	m := &manifest.Manifest{
		SchemaVersion: 1,
		Broker:        manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{
			"notion": {Transport: "http", URL: "https://mcp.notion.com/mcp", AuthTier: "broker"},
		},
		Repos: map[string]manifest.RepoConfig{
			"b3app": {Path: repo, Vendors: []string{"codex", "agy"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}},
		},
	}
	// Without Takeover -> must refuse both B3 fixtures.
	if rep, err := Render(m, Options{StateDir: state}); err != nil || !rep.Refused {
		t.Fatalf("expected refusal without takeover, got %+v err=%v", rep, err)
	}
	// With Takeover -> must convert .codex to physical dir preserving keepme and replace b3-repo-mcp!
	if rep, err := Render(m, Options{StateDir: state, Takeover: true, EnsureExclude: true}); err != nil || rep.Refused {
		t.Fatalf("expected takeover success, got %+v err=%v", rep, err)
	}
	if fi, err := os.Lstat(filepath.Join(repo, ".codex")); err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("expected real physical .codex dir after takeover, got fi=%v err=%v", fi, err)
	}
	if raw, err := os.ReadFile(filepath.Join(repo, ".codex", "config.toml")); err != nil || !strings.Contains(string(raw), "[mcp_servers.keepme]") {
		t.Fatalf("expected preserved keepme table, got %q err=%v", string(raw), err)
	}
	if _, err := os.Lstat(b3Agy); !os.IsNotExist(err) {
		t.Fatalf("expected b3-repo-mcp removed on takeover, err=%v", err)
	}
	// The plugin's unmanaged server must survive takeover and later renders, and
	// its managed server must go through the proxy.
	checkAGY := func(when string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(repo, ".agents", "plugins", "mcpscope-repo", "mcp_config.json"))
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Servers map[string]struct {
				URL     string   `json:"url"`
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		if b := doc.Servers["browser"]; b.Command != "npx" || len(b.Args) != 2 || b.Args[1] != "browser-mcp" {
			t.Fatalf("%s: AGY lost the unmanaged server: %s", when, raw)
		}
		if n := doc.Servers["notion"]; !strings.HasPrefix(n.URL, m.Broker.BaseURL) {
			t.Fatalf("%s: notion bypasses the proxy: %s", when, raw)
		}
	}
	checkAGY("takeover")
	if rep, err := Render(m, Options{StateDir: state}); err != nil || rep.Refused || rep.Drifted {
		t.Fatalf("expected a clean re-render, got %+v err=%v", rep, err)
	}
	checkAGY("re-render")

	// A plugin that cannot be read must stay in place.
	if err := os.MkdirAll(b3Agy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b3Agy, "mcp_config.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rep, err := Render(m, Options{StateDir: state, Takeover: true}); err != nil || !rep.Refused {
		t.Fatalf("expected takeover to refuse an unreadable B3 plugin, got %+v err=%v", rep, err)
	}
	if _, err := os.Lstat(filepath.Join(b3Agy, "mcp_config.json")); err != nil {
		t.Fatalf("unreadable plugin was removed: %v", err)
	}
}

func TestClaudeLocalFallbackNoFalseDriftOnKeyOrderOrHTMLChars(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(home, "tracked")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)
	if err := os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(`{"mcpServers":{"notion":{"url":"https://mcp.notion.com/mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", ".mcp.json")
	runGit(t, repo, "commit", "-q", "-m", "track mcp")

	state := filepath.Join(home, "state")
	m := &manifest.Manifest{
		SchemaVersion: 1,
		Broker:        manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{
			"notion": {Transport: "http", URL: "https://mcp.notion.com/mcp", AuthTier: "broker"},
		},
		Repos: map[string]manifest.RepoConfig{
			"tracked": {Path: repo, Vendors: []string{"claude"}, ClaudeLocalFallback: true, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}},
		},
	}
	if rep, err := Render(m, Options{StateDir: state, ClaudeConfigDir: home}); err != nil || rep.Refused {
		t.Fatalf("initial fallback render failed: %+v err=%v", rep, err)
	}
	// Simulate Claude Code rewriting ~/.claude.json with unsorted keys and unescaped '<tag>'!
	realRepo, _ := filepath.EvalSymlinks(repo)
	claudePath := filepath.Join(home, ".claude.json")
	token, err := manifest.ReadLocalToken(state, "")
	if err != nil {
		t.Fatal(err)
	}
	customOrder := fmt.Sprintf("{\n  \"zKey\": \"<keep&me>\",\n  \"aKey\": 1,\n  \"projects\": {\n    %q: {\n      \"mcpServers\": {\n        \"mcpscope\": {\"type\":\"http\",\"url\":%q,\"headers\":{\"Authorization\":\"Bearer %s\",\"X-MCPScope-Worktree\":%q}},\n        \"notion\": {\n          \"url\": \"http://127.0.0.1:8787/mcp/r/tracked/s/notion\",\n          \"headers\": {\"Authorization\":\"Bearer %s\"},\n          \"type\": \"http\"\n        }\n      }\n    }\n  }\n}\n", realRepo, m.BrokerGatewayEndpointURL("tracked"), token, realRepo, token)
	if err := os.WriteFile(claudePath, []byte(customOrder), 0o600); err != nil {
		t.Fatal(err)
	}
	// CheckOnly MUST report zero drift, and Render MUST NOT rewrite ~/.claude.json!
	chk, err := Render(m, Options{StateDir: state, ClaudeConfigDir: home, CheckOnly: true})
	if err != nil || chk.Drifted || chk.Refused {
		t.Fatalf("expected zero drift for reordered ~/.claude.json, got %+v err=%v", chk, err)
	}
	rep, err := Render(m, Options{StateDir: state, ClaudeConfigDir: home})
	if err != nil || rep.Refused {
		t.Fatalf("unexpected render error: %+v err=%v", rep, err)
	}
	after, _ := os.ReadFile(claudePath)
	if string(after) != customOrder {
		t.Fatalf("expected ~/.claude.json untouched when managed entries match, got:\n%s", string(after))
	}
}

func TestGatewayAttachmentsAndRetirement(t *testing.T) {
	repo, state := t.TempDir(), t.TempDir()
	t.Setenv("MCPSCOPE_STATE_DIR", state)
	initGitRepo(t, repo)
	cfg := manifest.RepoConfig{Path: repo, Vendors: []string{"claude", "codex", "agy"}, Servers: map[string]manifest.ServerToggle{}}
	m := &manifest.Manifest{SchemaVersion: 1, Broker: manifest.DefaultBroker(), Servers: map[string]manifest.ServerConfig{"docs": {Transport: "http", URL: "https://example.org"}}, Repos: map[string]manifest.RepoConfig{}}
	paths := []string{".mcp.json", ".codex/config.toml", ".agents/plugins/mcpscope-repo/mcp_config.json"}
	render := func(gateway, native bool) {
		t.Helper()
		m.Repos["demo"] = cfg
		if rep, err := Render(m, Options{}); err != nil || rep.Refused {
			t.Fatalf("%+v %v", rep, err)
		}
		token, err := manifest.ReadLocalToken(state, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			raw, err := os.ReadFile(filepath.Join(repo, path))
			if err != nil {
				t.Fatal(err)
			}
			body := string(raw)
			if strings.Contains(body, m.BrokerGatewayEndpointURL("demo")) != gateway || strings.Contains(body, "docs") != native || strings.Contains(body, "Bearer "+token) != (gateway || native) || !gateway && strings.Contains(body, "mcp_servers.mcpscope") {
				t.Fatalf("wrong attachments for %s (gateway=%v native=%v)", path, gateway, native)
			}
		}
	}
	render(true, false) // Even an empty catalog assignment needs a token.
	cfg.Servers["docs"] = manifest.ServerToggle{Enabled: true}
	render(true, true)
	cfg.Servers["docs"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
	render(true, false)
	off := false
	cfg.Gateway = &off
	render(false, false)
	cfg.Gateway = nil
	render(true, false)
	if rep, err := CleanRepo(m, "demo"); err != nil || rep.Refused {
		t.Fatalf("clean: %+v %v", rep, err)
	}
	for _, path := range paths {
		if _, err := os.Stat(filepath.Join(repo, path)); !os.IsNotExist(err) {
			t.Errorf("%s survived clean: %v", path, err)
		}
	}
}

func TestStdioPlanes(t *testing.T) {
	dir := t.TempDir()
	initGitRepo(t, dir)
	real, _ := filepath.EvalSymlinks(dir)
	repo := manifest.RepoConfig{Path: dir, Vendors: []string{"codex", "claude", "agy"}, Servers: map[string]manifest.ServerToggle{
		"local": {}, "direct": {Enabled: true}, "managed": {}, "dynamic": {Exposure: "gateway", Enabled: true},
	}}
	m := &manifest.Manifest{SchemaVersion: 1, Broker: manifest.DefaultBroker(), Repos: map[string]manifest.RepoConfig{"r": repo}, Servers: map[string]manifest.ServerConfig{
		"local":   {Transport: "stdio", Command: "example", Args: []string{"arg"}, Env: map[string]string{"MODE": "test"}},
		"direct":  {Transport: "stdio", Command: "raw", StdioMode: "direct"},
		"managed": {Transport: "stdio", Command: "hidden", StdioMode: "daemon_managed", AllowDaemonStdio: true},
		"dynamic": {Transport: "stdio", Command: "hidden", AllowDaemonStdio: true},
	}}
	opts := Options{StateDir: t.TempDir(), BinaryPath: "/opt/bin/mcpscope", EnsureExclude: true}
	if report, err := Render(m, opts); err != nil || report.Refused {
		t.Fatal(report, err)
	}
	for v, path := range map[string]string{"claude": ".mcp.json", "codex": ".codex/config.toml", "agy": filepath.Join(pluginDir, "mcp_config.json")} {
		file := filepath.Join(dir, path)
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text, folders := string(b), 2
		if v == "agy" { // its two commands start in the folder of the repository, not of the plugin
			folders = 4
			if strings.Count(text, `"cwd": "`+real+`"`) != 2 {
				t.Errorf("agy starts a command in another folder:\n%s", text)
			}
		}
		if strings.Count(text, "X-MCPScope-Worktree") != 2 || strings.Count(text, real) != folders || strings.Contains(text, "hidden") || strings.Contains(text, "dynamic") || !strings.Contains(text, "/mcp/r/r/s/managed") || !strings.Contains(text, "raw") {
			t.Fatalf("%s wrong routing", v)
		}
		cfg, err := scanner.InspectConfigFile(dir, file, v)
		if err != nil || cfg.ContainsSecrets || len(cfg.Servers) != 4 {
			t.Fatalf("%s: %+v %v", v, cfg, err)
		}
		found := false
		for _, s := range cfg.Servers {
			if s.Name == "local" {
				found = s.AlreadyBrokered && s.Command == opts.BinaryPath && strings.Join(s.Args, " ") == "stdio-shim --repo r --server local -- example arg"
			}
		}
		if !found {
			t.Fatalf("%s: missing shim %+v", v, cfg.Servers)
		}
	}
	repo.Servers["local"] = manifest.ServerToggle{Enabled: true}
	opts.CheckOnly = true
	if rep, err := Render(m, opts); err != nil || rep.Drifted || rep.Refused {
		t.Fatal("shim toggle changed files", rep, err)
	}
}

func openCodeManifest(repo string) *manifest.Manifest {
	return &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		Broker:        manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{
			"notion": {Transport: "http", URL: "https://mcp.notion.com/mcp", BrokerID: "notion", AuthTier: "broker"},
			"local":  {Transport: "stdio", StdioMode: "direct", Command: "uvx", Args: []string{"tool", "--ro"}, Env: map[string]string{"MODE": "ro"}},
		},
		Repos: map[string]manifest.RepoConfig{"demo": {
			Path: repo, Vendors: []string{"opencode"}, Worktrees: "auto",
			Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}, "local": {Enabled: true}},
		}},
	}
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("%v in %s", err, raw)
	}
	return doc
}

func TestOpenCodeSharesItsProjectFile(t *testing.T) {
	t.Setenv("MCPSCOPE_STATE_DIR", t.TempDir())
	repo := filepath.Join(t.TempDir(), "demo")
	if err := os.MkdirAll(filepath.Join(repo, ".opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)
	wt := filepath.Join(repo, ".worktrees", "wt")
	runGit(t, repo, "worktree", "add", "-b", "wt", wt)
	path := filepath.Join(repo, OpenCodeConfigRel)
	own := `{"theme":"mine","mcp":{"timeout":5,"servers":{"private":{"type":"local","command":["x"]}}}}`
	if err := os.WriteFile(path, []byte(own), 0o644); err != nil {
		t.Fatal(err)
	}
	m := openCodeManifest(repo)
	render := func(o Options) *Report {
		t.Helper()
		o.EnsureExclude = true
		rep, err := Render(m, o)
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	if rep := render(Options{}); rep.Refused {
		t.Fatalf("refused: %+v", rep.Actions)
	}

	for _, p := range []string{path, filepath.Join(wt, OpenCodeConfigRel)} {
		servers := readJSON(t, p)["mcp"].(map[string]any)["servers"].(map[string]any)
		remote := servers["notion"].(map[string]any)
		headers, _ := remote["headers"].(map[string]any)
		if remote["type"] != "remote" || remote["url"] != "http://127.0.0.1:8787/mcp/r/demo/s/notion" || remote["oauth"] != false || !strings.HasPrefix(fmt.Sprint(headers["Authorization"]), "Bearer ") {
			t.Fatalf("%s: unexpected remote entry %+v", p, remote)
		}
		local := servers["local"].(map[string]any)
		if local["type"] != "local" || fmt.Sprint(local["command"]) != "[uvx tool --ro]" || fmt.Sprint(local["environment"]) != "map[MODE:ro]" || local["args"] != nil || local["env"] != nil {
			t.Fatalf("%s: unexpected local entry %+v", p, local)
		}
	}
	doc := readJSON(t, path)
	mcp := doc["mcp"].(map[string]any)
	if doc["theme"] != "mine" || mcp["timeout"] != 5.0 || mcp["servers"].(map[string]any)["private"] == nil {
		t.Fatalf("user content lost: %+v", doc)
	}
	if out, err := exec.Command("git", "-C", wt, "status", "--porcelain").Output(); err != nil || len(out) != 0 {
		t.Fatalf("worktree is not clean: %s %v", out, err)
	}
	for _, a := range render(Options{CheckOnly: true}).Actions {
		if a.Status != "unchanged" {
			t.Fatalf("second render is not stable: %+v", a)
		}
	}

	// An edit of an entry that MCPScope owns is drift. Other edits are not.
	raw, _ := os.ReadFile(path)
	if err := os.WriteFile(path, []byte(strings.Replace(string(raw), "/s/notion", "/s/other", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if rep := render(Options{}); !rep.Refused {
		t.Fatalf("edited entry was not refused: %+v", rep.Actions)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(raw), "mine", "other", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if rep := render(Options{}); rep.Refused {
		t.Fatalf("unrelated edit was refused: %+v", rep.Actions)
	}

	if _, err := CleanRepo(m, "demo"); err != nil {
		t.Fatal(err)
	}
	left := readJSON(t, path)
	servers := left["mcp"].(map[string]any)["servers"].(map[string]any)
	if left["theme"] != "other" || len(servers) != 1 || servers["private"] == nil {
		t.Fatalf("clean touched user content: %+v", left)
	}
	if _, err := os.Stat(filepath.Join(wt, ".opencode")); !os.IsNotExist(err) {
		t.Fatalf("clean left the file it created: %v", err)
	}
}

func TestOpenCodeRefusesFilesItCannotEditSafely(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T, repo string){
		"refused_tracked": func(t *testing.T, repo string) {
			if err := os.WriteFile(filepath.Join(repo, OpenCodeConfigRel), []byte("{}"), 0o644); err != nil {
				t.Fatal(err)
			}
			runGit(t, repo, "add", "-f", OpenCodeConfigRel)
			runGit(t, repo, "commit", "-m", "track")
		},
		"refused_foreign": func(t *testing.T, repo string) {
			if err := os.WriteFile(filepath.Join(repo, OpenCodeConfigRel), []byte("{\n // note\n}"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("MCPSCOPE_STATE_DIR", t.TempDir())
			repo := t.TempDir()
			initGitRepo(t, repo)
			if err := os.MkdirAll(filepath.Join(repo, ".opencode"), 0o755); err != nil {
				t.Fatal(err)
			}
			setup(t, repo)
			before, _ := os.ReadFile(filepath.Join(repo, OpenCodeConfigRel))
			rep, err := Render(openCodeManifest(repo), Options{EnsureExclude: true})
			if err != nil || !rep.Refused || rep.Actions[0].Status != name {
				t.Fatalf("got %+v, %v", rep, err)
			}
			if after, _ := os.ReadFile(filepath.Join(repo, OpenCodeConfigRel)); string(after) != string(before) {
				t.Fatalf("refused file changed: %s", after)
			}
		})
	}
}
