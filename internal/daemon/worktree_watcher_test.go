package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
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

// syncs returns how often the daemon wrote the config files of a repository, or tried it.
// Without a real Git repository each try fails and leaves an activity.
func syncs(d *Daemon, slug string) int {
	d.actMu.Lock()
	defer d.actMu.Unlock()
	n := 0
	for _, a := range d.activity {
		if a.Method == "worktree/sync" && a.Repo == slug {
			n++
		}
	}
	return n
}

// holdSync makes the next sync of a repository wait at its receipt, before it writes the
// first config file.
func holdSync(t *testing.T, d *Daemon, slug string) string {
	t.Helper()
	return makePipe(t, filepath.Join(manifest.ReceiptsDir(d.opts.StateDir), slug+".json"))
}

// tryLock takes the lock of the manifest if it is free.
func tryLock(t *testing.T, d *Daemon) (unlock func(), ok bool) {
	t.Helper()
	f, err := os.OpenFile(d.opts.ManifestPath+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	noErr(t, err)
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		noErr(t, f.Close())
		return nil, false
	}
	return func() { _ = f.Close() }, true
}

func managed(path string) manifest.RepoConfig {
	return manifest.RepoConfig{Path: path, Vendors: []string{"claude"}}
}

// A command removes a repository while the watcher is about to write there. The files that
// the watcher writes after that would stay for good, because nobody looks after them.
func TestWatcherDoesNotUndoACommand(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	noErr(t, err)
	root, docs := filepath.Join(dir, "web-app"), filepath.Join(dir, "docs")
	initTestRepo(t, root)
	runGitCmd(t, root, "worktree", "add", "--detach", docs)
	files := []string{filepath.Join(root, ".mcp.json"), filepath.Join(docs, ".mcp.json")}
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: 20 * time.Millisecond}, &manifest.Manifest{})
	receipt := holdSync(t, d, "web-app")
	noErr(t, edit(d, func(m *manifest.Manifest) { m.Repos["web-app"] = managed(root) }))
	held := holdReader(t, receipt)

	removed := make(chan error, 1)
	go func() { // as `mcpscope remove-repo --clean` does
		removed <- edit(d, func(m *manifest.Manifest) {
			for _, file := range files {
				_ = os.Remove(file)
			}
			delete(m.Repos, "web-app")
		})
	}()
	time.Sleep(100 * time.Millisecond) // enough for a command that does not have to wait
	release(t, held, "{}")
	noErr(t, <-removed)
	waitFor(t, "the end of the sync", func() bool { return syncs(d, "web-app") == 1 })
	for _, file := range files {
		if _, err := os.Stat(file); err == nil {
			t.Errorf("%s came back", file)
		}
	}
}

// After a start the watcher writes the files of every repository. A command that comes then
// waits for the one that the watcher is at, and not for the others. In return the daemon
// waits for the command, and goes on with everything else.
func TestCommandsAndTheWatcherTakeTurns(t *testing.T) {
	dir := t.TempDir()
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: 20 * time.Millisecond}, &manifest.Manifest{})
	receipts := map[string]string{}
	noErr(t, edit(d, func(m *manifest.Manifest) {
		for _, slug := range []string{"api-server", "web-app"} {
			root := filepath.Join(dir, slug)
			addWorktree(t, root, root+"-1")
			receipts[slug] = holdSync(t, d, slug)
			m.Repos[slug] = managed(root)
		}
	}))
	held := holdReader(t, receipts["api-server"])
	if unlock, ok := tryLock(t, d); ok {
		unlock()
		t.Fatal("the watcher writes without the lock, so a command can change the same repository")
	}
	release(t, held, "{")
	var unlock func()
	waitFor(t, "the lock", func() bool {
		time.Sleep(20 * time.Millisecond)
		var ok bool
		unlock, ok = tryLock(t, d)
		return ok
	})
	if n := syncs(d, "web-app"); n != 0 {
		t.Fatal("the command waited for the next repository too")
	}

	log := readEvents(t, d)
	log.next("hello")
	m, err := manifest.Load(d.opts.ManifestPath)
	noErr(t, err)
	m.Servers["linear"] = remoteServer("https://linear.invalid/mcp")
	noErr(t, manifest.Save(d.opts.ManifestPath, m))
	if ev := log.next("change"); !slices.Equal(ev.Topics, []string{"config"}) {
		t.Fatalf("topics %v", ev.Topics)
	}
	serverStatus(t, client, "linear")
	unlock()
	release(t, holdReader(t, receipts["web-app"]), "{")
}

func TestShutdownDoesNotWaitForACommand(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "web-app")
	addWorktree(t, root, root+"-1")
	d := newEventDaemon(t, Options{WorktreeWatchInterval: 10 * time.Millisecond}, &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"web-app": managed(root)}})
	unlock, ok := tryLock(t, d)
	if !ok {
		t.Fatal("the lock is not free")
	}
	start(t, d)
	time.Sleep(100 * time.Millisecond) // The watcher now waits for the lock.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	noErr(t, d.Shutdown(ctx))
	if ctx.Err() != nil {
		t.Error("the shutdown waited for the command")
	}
	unlock()
	time.Sleep(100 * time.Millisecond)
	if n := syncs(d, "web-app"); n != 0 {
		t.Error("the watcher wrote config files after the end of the daemon")
	}
}

// Writing the config files of many worktrees takes seconds. Here a pipe in the place of the
// receipt makes it take as long as the test wants. Only the end of the daemon may wait for it.
func TestEditIsSeenWhileWorktreesGetTheirFiles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "web-app")
	addWorktree(t, root, root+"-1")
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: 20 * time.Millisecond}, &manifest.Manifest{})
	receipt := holdSync(t, d, "web-app")
	log := readEvents(t, d)
	log.next("hello")

	m := emptyManifest()
	m.Repos["web-app"] = managed(root)
	noErr(t, manifest.Save(d.opts.ManifestPath, m))
	log.next("change")
	held := holdReader(t, receipt)
	m.Servers["linear"] = remoteServer("https://linear.invalid/mcp")
	noErr(t, manifest.Save(d.opts.ManifestPath, m))
	if ev := log.next("change"); !slices.Equal(ev.Topics, []string{"config"}) {
		t.Fatalf("topics %v", ev.Topics)
	}

	ended := make(chan error, 1)
	go func() { ended <- d.Shutdown(context.Background()) }()
	select {
	case <-ended:
		t.Fatal("the daemon ended with a repository half written")
	case <-time.After(50 * time.Millisecond):
	}
	noErr(t, errors.Join(os.Remove(receipt), held.Close(), <-ended))
}

func TestSyncRunsOncePerChange(t *testing.T) {
	dir := t.TempDir()
	folder := func(name string) string { return filepath.Join(dir, name) }
	optedOut := managed(folder("docs-site"))
	optedOut.Worktrees = "none"
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{Repos: map[string]manifest.RepoConfig{
		"web-app": managed(folder("web-app")), "docs-site": optedOut,
	}})
	for _, slug := range []string{"web-app", "docs-site"} {
		addWorktree(t, folder(slug), folder(slug+"-1"))
	}
	synced := map[string]string{}
	sync := func() int {
		d.refreshFolders()
		d.syncWorktrees(synced)
		return syncs(d, "web-app") + syncs(d, "docs-site")
	}
	// The daemon has not read these edits yet, but it writes files. So it looks once more.
	good, err := os.ReadFile(d.opts.ManifestPath)
	noErr(t, err)
	for name, change := range map[string]func(*manifest.Manifest){
		"removed":   func(m *manifest.Manifest) { delete(m.Repos, "web-app") },
		"read only": func(m *manifest.Manifest) { m.Repos["web-app"] = manifest.RepoConfig{Path: folder("web-app")} },
		"opted out": func(m *manifest.Manifest) { m.Repos["web-app"] = optedOut },
	} {
		noErr(t, edit(d, change))
		if n := sync(); n != 0 {
			t.Fatalf("%s: %d syncs", name, n)
		}
		noErr(t, os.WriteFile(d.opts.ManifestPath, good, 0o600))
	}
	noErr(t, os.WriteFile(d.opts.ManifestPath, []byte("{"), 0o600))
	if n := sync(); n != 0 {
		t.Fatalf("a damaged manifest: %d syncs", n)
	}
	noErr(t, os.WriteFile(d.opts.ManifestPath, good, 0o600))
	for pass, want := range []int{1, 1, 2, 2, 2, 3} {
		switch pass {
		case 2:
			addWorktree(t, folder("web-app"), folder("web-app-2"))
		case 4:
			noErr(t, errors.Join(edit(d, func(m *manifest.Manifest) { delete(m.Repos, "web-app") }), d.reloadManifest()))
		case 5: // Somebody connects the repository again.
			noErr(t, errors.Join(os.WriteFile(d.opts.ManifestPath, good, 0o600), d.reloadManifest()))
		}
		if n := sync(); n != want {
			t.Fatalf("pass %d: %d syncs, want %d: %+v", pass, n, want, d.activity)
		}
	}
	if a := d.activity[0]; a.Repo != "web-app" || a.Server != "web-app" || a.Error == "" {
		t.Fatalf("activity %+v", a)
	}
}

// Without the lock nothing can be written. The activity tells it once, and each pass tries again.
func TestSyncWithoutTheLock(t *testing.T) {
	root := filepath.Join(t.TempDir(), "web-app")
	addWorktree(t, root, root+"-1")
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"web-app": managed(root)}})
	lock := d.opts.ManifestPath + ".lock"
	noErr(t, os.Mkdir(lock, 0o700)) // Nobody can open a folder to write.
	d.refreshFolders()
	synced := map[string]string{}
	for pass, want := range []int{1, 1, 2, 2} {
		if pass == 2 {
			noErr(t, os.Remove(lock))
		}
		d.syncWorktrees(synced)
		if n := syncs(d, "web-app"); n != want || !strings.Contains(d.activity[0].Error, filepath.Base(lock)) {
			t.Fatalf("pass %d: %d activities, want %d: %+v", pass, n, want, d.activity)
		}
	}
}
