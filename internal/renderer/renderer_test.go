package renderer

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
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
	if claudeDoc.MCPServers["notion"]["url"] != "http://127.0.0.1:8787/mcp/s/notion" {
		t.Fatalf("unexpected notion url: %+v", claudeDoc.MCPServers["notion"])
	}
	if _, hasSlack := claudeDoc.MCPServers["slack"]; hasSlack {
		t.Fatal("vendor_managed server slack should not be proxied into .mcp.json")
	}
	home, _ := os.UserHomeDir()
	if claudeDoc.MCPServers["local-tool"]["command"] != filepath.Join(home, "bin", "local-mcp") {
		t.Fatalf("expected $HOME expanded in command, got %v", claudeDoc.MCPServers["local-tool"]["command"])
	}

	// Worktree asymmetry check:
	// Claude MUST skip nested .worktrees/wt-nested (Claude walks up) AND link external wt-ext
	if _, err := os.Lstat(filepath.Join(nestedWT, ".mcp.json")); !os.IsNotExist(err) {
		t.Errorf("Claude should NOT materialize .mcp.json inside nested worktree")
	}
	if f, err := os.Lstat(filepath.Join(extWT, ".mcp.json")); err != nil || !f.Mode().IsRegular() {
		t.Errorf("Claude SHOULD materialize .mcp.json physically in external worktree: %v", err)
	}

	// Codex MUST materialize .codex stub in BOTH nested AND external worktrees
	for _, wt := range []string{nestedWT, extWT} {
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
	if err != nil || !strings.Contains(string(excludeRaw), "/.mcp.json\n/.codex/config.toml\n/.agents/plugins/mcpscope-repo\n") {
		t.Errorf("expected .git/info/exclude to contain anchored patterns, got %q (err=%v)", string(excludeRaw), err)
	}

	// --check immediately after Render must report zero drift
	checkRep, err := Render(m, Options{CheckOnly: true})
	if err != nil || checkRep.Drifted || checkRep.Refused {
		t.Fatalf("expected clean --check, got err=%v drifted=%v refused=%v", err, checkRep.Drifted, checkRep.Refused)
	}

	// Disable notion -> re-render -> Codex must retain ownership & emit `enabled = false`
	m.Repos["demo"].Servers["notion"] = manifest.ServerToggle{Enabled: false}
	if _, err := Render(m, Options{EnsureExclude: true}); err != nil {
		t.Fatal(err)
	}
	codexAfter, _ := os.ReadFile(codexPayload)
	if !strings.Contains(string(codexAfter), "[mcp_servers.notion]\nenabled = false") {
		t.Errorf("expected retired Codex server to have enabled = false:\n%s", string(codexAfter))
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
	if !strings.HasPrefix(read(codex), original) || !strings.Contains(read(claude), "only-claude") || strings.Contains(read(filepath.Join(repo, pluginDir, "mcp_config.json")), "private") {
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
	if !isGitTracked(t.TempDir(), "unknown") {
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
