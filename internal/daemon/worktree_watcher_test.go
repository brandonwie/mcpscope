package daemon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	_ "github.com/brandonwie/mcpscope/internal/testenv"
)

func runGitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func initTestRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, dir, "init", "-b", "main")
	runGitCmd(t, dir, "config", "user.email", "test@example.com")
	runGitCmd(t, dir, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, dir, "add", "README.md")
	runGitCmd(t, dir, "commit", "-m", "init")
}

func TestWorktreeWatcherAutoPropagatesNewWorktrees(t *testing.T) {
	stateDir, err := os.MkdirTemp("/tmp", "mcpscope-wtw-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(stateDir)
	t.Setenv("MCPSCOPE_STATE_DIR", stateDir)

	repoManaged := filepath.Join(stateDir, "managed-repo")
	repoTrackOnly := filepath.Join(stateDir, "track-only-repo")
	repoOptOut := filepath.Join(stateDir, "optout-repo")
	initTestRepo(t, repoManaged)
	initTestRepo(t, repoTrackOnly)
	initTestRepo(t, repoOptOut)

	mPath := filepath.Join(stateDir, "manifest.json")
	sockPath := filepath.Join(stateDir, "w.sock")
	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		Broker:        manifest.BrokerConfig{BaseURL: "http://127.0.0.1:0", SocketPath: sockPath},
		Servers: map[string]manifest.ServerConfig{
			"notion": {Transport: "http", URL: "https://mcp.notion.com/mcp", BrokerID: "notion", AuthTier: "broker"},
		},
		Repos: map[string]manifest.RepoConfig{
			"managed": {
				Path:      repoManaged,
				Vendors:   []string{"claude", "codex", "agy"},
				Worktrees: "auto",
				Servers:   map[string]manifest.ServerToggle{"notion": {Enabled: true}},
			},
			"trackonly": {
				Path:      repoTrackOnly,
				Vendors:   []string{}, // Track-Only must NEVER receive files
				Worktrees: "auto",
				Servers:   map[string]manifest.ServerToggle{"notion": {Enabled: true}},
			},
			"optout": {
				Path:      repoOptOut,
				Vendors:   []string{"claude", "codex", "agy"},
				Worktrees: "none", // explicit opt-out
				Servers:   map[string]manifest.ServerToggle{"notion": {Enabled: true}},
			},
		},
	}
	if err := manifest.Save(mPath, m); err != nil {
		t.Fatal(err)
	}
	// Initial render of root repos before any worktrees exist.
	if _, err := renderer.Render(m, renderer.Options{EnsureExclude: true}); err != nil {
		t.Fatal(err)
	}

	d, err := New(Options{
		ManifestPath:          mPath,
		StateDir:              stateDir,
		ListenAddr:            "127.0.0.1:0",
		SocketPath:            sockPath,
		WorktreeWatchInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Shutdown(context.Background()) }()

	// Now create brand-new worktrees AFTER the daemon is already running — WITHOUT calling mcpscope render!
	nestedWT := filepath.Join(repoManaged, ".worktrees", "wt-nested")
	extWT := filepath.Join(stateDir, "wt-external")
	runGitCmd(t, repoManaged, "worktree", "add", "-b", "wt-nested", nestedWT)
	runGitCmd(t, repoManaged, "worktree", "add", "-b", "wt-ext", extWT)

	trackWT := filepath.Join(repoTrackOnly, ".worktrees", "wt1")
	optOutWT := filepath.Join(repoOptOut, ".worktrees", "wt1")
	runGitCmd(t, repoTrackOnly, "worktree", "add", "-b", "wt1", trackWT)
	runGitCmd(t, repoOptOut, "worktree", "add", "-b", "wt1", optOutWT)

	// Wait up to 3s for automatic propagation into BOTH nested and external worktrees.
	deadline := time.Now().Add(3 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		_, errNestedClaude := os.Stat(filepath.Join(nestedWT, ".mcp.json"))
		_, errNestedCodex := os.Stat(filepath.Join(nestedWT, ".codex", "config.toml"))
		_, errNestedAgy := os.Stat(filepath.Join(nestedWT, ".agents", "plugins", "mcpscope-repo", "mcp_config.json"))
		_, errExtClaude := os.Stat(filepath.Join(extWT, ".mcp.json"))
		_, errExtCodex := os.Stat(filepath.Join(extWT, ".codex", "config.toml"))
		_, errExtAgy := os.Stat(filepath.Join(extWT, ".agents", "plugins", "mcpscope-repo", "mcp_config.json"))
		if errNestedClaude == nil && errNestedCodex == nil && errNestedAgy == nil && errExtClaude == nil && errExtCodex == nil && errExtAgy == nil {
			ready = true
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !ready {
		t.Fatal("timed out waiting for worktree watcher to auto-propagate stubs to new worktrees")
	}

	// Claude ALSO materializes .mcp.json in nested worktrees for per-worktree isolation.
	if f, err := os.Lstat(filepath.Join(nestedWT, ".mcp.json")); err != nil || !f.Mode().IsRegular() {
		t.Errorf("expected physical .mcp.json in nested worktree: %v", err)
	}

	// Track-Only and worktrees=none repos MUST NOT receive worktree stubs.
	if _, err := os.Lstat(filepath.Join(trackWT, ".codex", "config.toml")); !os.IsNotExist(err) {
		t.Error("Track-Only repo must not receive worktree stubs")
	}
	if _, err := os.Lstat(filepath.Join(optOutWT, ".codex", "config.toml")); !os.IsNotExist(err) {
		t.Error("worktrees=none repo must not receive worktree stubs")
	}

	// Verify daemon activity recorded the automatic worktree/sync event.
	bc, err := broker.NewClient(manifest.BrokerConfig{BaseURL: d.ListenURL(), SocketPath: sockPath})
	if err != nil {
		t.Fatal(err)
	}
	// Rendering commits the files before the watcher records its event.
	for time.Now().Before(deadline) {
		acts, err := bc.Activity(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range acts {
			if a.Method == "worktree/sync" && a.Server == "managed" && a.Repo == "managed" {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("expected worktree/sync event in daemon activity")
}
