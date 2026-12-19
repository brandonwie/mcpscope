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

	// Seed a hand-authored Codex table inside .local/mcpscope/codex/config.toml to verify preservation
	codexPayload := filepath.Join(repo, ".local", "mcpscope", "codex", "config.toml")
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
	if _, err := os.Readlink(filepath.Join(extWT, ".mcp.json")); err != nil {
		t.Errorf("Claude SHOULD materialize .mcp.json symlink in external worktree: %v", err)
	}

	// Codex MUST materialize .codex stub in BOTH nested AND external worktrees
	for _, wt := range []string{nestedWT, extWT} {
		if _, err := os.Readlink(filepath.Join(wt, ".codex")); err != nil {
			t.Errorf("Codex MUST materialize .codex symlink in worktree %s: %v", wt, err)
		}
		if _, err := os.Readlink(filepath.Join(wt, ".agents", "plugins", agyPluginName)); err != nil {
			t.Errorf("AGY MUST materialize plugin symlink in worktree %s: %v", wt, err)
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
	if err != nil || !strings.Contains(string(excludeRaw), ".local/mcpscope/") {
		t.Errorf("expected .git/info/exclude to contain .local/mcpscope/, got %q (err=%v)", string(excludeRaw), err)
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

func TestRenderCentralMountAndWorktrees(t *testing.T) {
	base := t.TempDir()
	stateDir := filepath.Join(base, "custom-state") // intentionally omits "mcpscope" to test custom MCPSCOPE_STATE_DIR
	t.Setenv("MCPSCOPE_STATE_DIR", stateDir)

	repo := filepath.Join(base, "central-repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)

	nestedWT := filepath.Join(repo, ".worktrees", "wt-nested")
	extWT := filepath.Join(base, "wt-ext")
	runGit(t, repo, "worktree", "add", "-b", "wt-nested", nestedWT)
	runGit(t, repo, "worktree", "add", "-b", "wt-ext", extWT)

	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		DefaultMount:  "central",
		Broker:        manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{
			"notion": {
				Transport: "http",
				URL:       "https://mcp.notion.com/mcp",
				BrokerID:  "notion",
				AuthTier:  "broker",
			},
		},
		Repos: map[string]manifest.RepoConfig{
			"centraldemo": {
				Path:      repo,
				Vendors:   []string{"claude", "codex", "agy"},
				Worktrees: "auto",
				Servers:   map[string]manifest.ServerToggle{"notion": {Enabled: true}},
			},
		},
	}

	rep, err := Render(m, Options{EnsureExclude: true})
	if err != nil {
		t.Fatalf("central Render failed: %v", err)
	}
	if rep.Refused {
		t.Fatalf("expected no refused actions in central mode, got %+v", rep.Actions)
	}

	// Zero <repo>/.local/mcpscope directory may exist inside the repository!
	if _, err := os.Stat(filepath.Join(repo, ".local", "mcpscope")); !os.IsNotExist(err) {
		t.Fatal("central mount must NOT create <repo>/.local/mcpscope")
	}

	centralRoot := filepath.Join(stateDir, "rendered", "centraldemo")
	claudeTarget, err := os.Readlink(filepath.Join(repo, ".mcp.json"))
	if err != nil || claudeTarget != filepath.Join(centralRoot, "claude.mcp.json") {
		t.Fatalf("expected .mcp.json -> %s, got %q (err=%v)", filepath.Join(centralRoot, "claude.mcp.json"), claudeTarget, err)
	}
	codexTarget, err := os.Readlink(filepath.Join(repo, ".codex"))
	if err != nil || codexTarget != filepath.Join(centralRoot, "codex") {
		t.Fatalf("expected .codex -> %s, got %q (err=%v)", filepath.Join(centralRoot, "codex"), codexTarget, err)
	}
	agyTarget, err := os.Readlink(filepath.Join(repo, ".agents", "plugins", agyPluginName))
	if err != nil || agyTarget != filepath.Join(centralRoot, "agy", agyPluginName) {
		t.Fatalf("expected agy plugin -> %s, got %q (err=%v)", filepath.Join(centralRoot, "agy", agyPluginName), agyTarget, err)
	}

	// Nested worktree: NO duplicate .mcp.json, YES .codex + AGY pointing into centralRoot
	if _, err := os.Lstat(filepath.Join(nestedWT, ".mcp.json")); !os.IsNotExist(err) {
		t.Error("Claude must not create duplicate .mcp.json in nested worktree")
	}
	for _, wt := range []string{nestedWT, extWT} {
		ct, err := os.Readlink(filepath.Join(wt, ".codex"))
		if err != nil || ct != filepath.Join(centralRoot, "codex") {
			t.Errorf("worktree %s .codex -> %q (err=%v), want %s", wt, ct, err, filepath.Join(centralRoot, "codex"))
		}
		at, err := os.Readlink(filepath.Join(wt, ".agents", "plugins", agyPluginName))
		if err != nil || at != filepath.Join(centralRoot, "agy", agyPluginName) {
			t.Errorf("worktree %s agy -> %q (err=%v), want %s", wt, at, err, filepath.Join(centralRoot, "agy", agyPluginName))
		}
	}
	extClaude, err := os.Readlink(filepath.Join(extWT, ".mcp.json"))
	if err != nil || extClaude != filepath.Join(centralRoot, "claude.mcp.json") {
		t.Errorf("external worktree .mcp.json -> %q (err=%v)", extClaude, err)
	}

	// CheckOnly immediately after central Render must report zero drift and zero refusals
	checkRep, err := Render(m, Options{CheckOnly: true})
	if err != nil || checkRep.Drifted || checkRep.Refused {
		t.Fatalf("expected clean central --check, got err=%v drifted=%v refused=%v actions=%+v", err, checkRep.Drifted, checkRep.Refused, checkRep.Actions)
	}

	// CleanRepo must remove stubs AND the central rendered folder cleanly
	if _, err := CleanRepo(m, "centraldemo"); err != nil {
		t.Fatalf("CleanRepo central failed: %v", err)
	}
	if _, err := os.Stat(centralRoot); !os.IsNotExist(err) {
		t.Errorf("expected central rendered dir %s removed by CleanRepo", centralRoot)
	}
	if _, err := os.Lstat(filepath.Join(nestedWT, ".codex")); !os.IsNotExist(err) {
		t.Errorf("expected nested worktree .codex removed by CleanRepo")
	}
}
