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
		_, errNestedCodex := os.Readlink(filepath.Join(nestedWT, ".codex"))
		_, errNestedAgy := os.Readlink(filepath.Join(nestedWT, ".agents", "plugins", "mcpscope-repo"))
		_, errExtClaude := os.Readlink(filepath.Join(extWT, ".mcp.json"))
		_, errExtCodex := os.Readlink(filepath.Join(extWT, ".codex"))
		_, errExtAgy := os.Readlink(filepath.Join(extWT, ".agents", "plugins", "mcpscope-repo"))
		if errNestedCodex == nil && errNestedAgy == nil && errExtClaude == nil && errExtCodex == nil && errExtAgy == nil {
			ready = true
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !ready {
		t.Fatal("timed out waiting for worktree watcher to auto-propagate stubs to new worktrees")
	}

	// Claude MUST NOT create a duplicate .mcp.json in nested worktree (Claude walks up!).
	if _, err := os.Lstat(filepath.Join(nestedWT, ".mcp.json")); !os.IsNotExist(err) {
		t.Error("expected no duplicate .mcp.json in nested worktree")
	}

	// Track-Only and worktrees=none repos MUST NOT receive worktree stubs.
	if _, err := os.Lstat(filepath.Join(trackWT, ".codex")); !os.IsNotExist(err) {
		t.Error("Track-Only repo must not receive worktree stubs")
	}
	if _, err := os.Lstat(filepath.Join(optOutWT, ".codex")); !os.IsNotExist(err) {
		t.Error("worktrees=none repo must not receive worktree stubs")
	}

	// Verify daemon activity recorded the automatic worktree/sync event.
	bc, err := broker.NewClient(manifest.BrokerConfig{BaseURL: d.ListenURL(), SocketPath: sockPath})
	if err != nil {
		t.Fatal(err)
	}
	acts, err := bc.Activity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	foundSync := false
	for _, a := range acts {
		if a.Method == "worktree/sync" && a.Server == "managed" {
			foundSync = true
			break
		}
	}
	if !foundSync {
		t.Errorf("expected worktree/sync event in daemon activity, got %+v", acts)
	}
}

func TestWorktreeWatcherCentralMountAutoPropagates(t *testing.T) {
	stateDir, err := os.MkdirTemp("/tmp", "mcpscope-wtwc-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(stateDir)
	t.Setenv("MCPSCOPE_STATE_DIR", stateDir)

	repoDir := filepath.Join(stateDir, "central-repo")
	initTestRepo(t, repoDir)

	mPath := filepath.Join(stateDir, "manifest.json")
	sockPath := filepath.Join(stateDir, "wc.sock")
	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		DefaultMount:  "central",
		Broker:        manifest.BrokerConfig{BaseURL: "http://127.0.0.1:0", SocketPath: sockPath},
		Servers: map[string]manifest.ServerConfig{
			"notion": {Transport: "http", URL: "https://mcp.notion.com/mcp", BrokerID: "notion", AuthTier: "broker"},
		},
		Repos: map[string]manifest.RepoConfig{
			"centralapp": {
				Path:      repoDir,
				Vendors:   []string{"claude", "codex", "agy"},
				Worktrees: "auto",
				Servers:   map[string]manifest.ServerToggle{"notion": {Enabled: true}},
			},
		},
	}
	if err := manifest.Save(mPath, m); err != nil {
		t.Fatal(err)
	}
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

	wtPath := filepath.Join(repoDir, ".worktrees", "wt-central")
	runGitCmd(t, repoDir, "worktree", "add", "-b", "wt-central", wtPath)

	wantCodexTarget := filepath.Join(stateDir, "rendered", "centralapp", "codex")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if target, err := os.Readlink(filepath.Join(wtPath, ".codex")); err == nil && target == wantCodexTarget {
			if _, lerr := os.Stat(filepath.Join(repoDir, ".local", "mcpscope")); !os.IsNotExist(lerr) {
				t.Fatal("central mode must not create .local/mcpscope in repo")
			}
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for central worktree .codex -> %s", wantCodexTarget)
}
