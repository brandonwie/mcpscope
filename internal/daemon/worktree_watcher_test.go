package daemon

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	// Whoever ends the daemon sets a limit, and that counts more.
	limit, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	limited := make(chan error, 1)
	go func() { limited <- d.Shutdown(limit) }()
	select {
	case <-limited:
	case <-time.After(5 * time.Second):
		t.Error("the daemon ignores the limit for its end")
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

// Whoever reads a folder on a network drive that is gone waits for good. A pipe that nobody
// writes to does the same. Everything else must go on, also the files and the changes of the
// other repositories.
func TestLostFolderHoldsUpNothing(t *testing.T) {
	dir := t.TempDir()
	lost, healthy := filepath.Join(dir, "api-server"), filepath.Join(dir, "web-app")
	gitdir := makePipe(t, addWorktree(t, lost, lost+"-1"))
	addWorktree(t, healthy, healthy+"-1")
	m := &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"api-server": managed(lost), "web-app": managed(healthy)}}
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: 20 * time.Millisecond}, m)
	holdReader(t, gitdir)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	quickest := time.Hour
	for range 4 { // Only the first call may wait for the folder.
		before := time.Now()
		if _, err := client.ListServers(ctx); err != nil {
			t.Fatalf("status: %v", err)
		}
		quickest = min(quickest, time.Since(before))
	}
	if quickest >= folderWait {
		t.Fatalf("each status request takes %s", quickest)
	}
	waitFor(t, "the files of the healthy repository", func() bool { return syncs(d, "web-app") == 1 })
	log := readEvents(t, d)
	log.next("hello")
	noErr(t, os.Remove(healthy+"-1"))
	if ev := log.next("change"); !slices.Equal(ev.Topics, []string{"config"}) {
		t.Fatalf("a deleted worktree: topics %v", ev.Topics)
	}
	m.Servers = map[string]manifest.ServerConfig{"linear": remoteServer("https://linear.invalid/mcp")}
	noErr(t, manifest.Save(d.opts.ManifestPath, m))
	if ev := log.next("change"); !slices.Equal(ev.Topics, []string{"config"}) {
		t.Fatalf("an edit: topics %v", ev.Topics)
	}
	// Each look that waits costs a thread, and Go ends a process that has too many.
	stacks := make([]byte, 1<<20)
	if n := bytes.Count(stacks[:runtime.Stack(stacks, true)], []byte("daemon.readFolder(")); n != 1 {
		t.Fatalf("%d looks wait for the folder", n)
	}
	before := time.Now()
	noErr(t, d.Shutdown(ctx))
	if took := time.Since(before); took > time.Second {
		t.Fatalf("the daemon needed %s to end", took)
	}
}

// The first look at a folder that was lost ends when the drive is back. No client waited that
// long, so the daemon has to tell what it found. Then it writes the files that are missing.
func TestLostFolderComesBack(t *testing.T) {
	root := filepath.Join(t.TempDir(), "web-app")
	gitdir := addWorktree(t, root, root+"-1")
	content, err := os.ReadFile(gitdir)
	noErr(t, err)
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: 20 * time.Millisecond}, &manifest.Manifest{})
	log := readEvents(t, d)
	log.next("hello")
	makePipe(t, gitdir)
	noErr(t, edit(d, func(m *manifest.Manifest) { m.Repos["web-app"] = managed(root) }))
	log.next("change")
	held := holdReader(t, gitdir)
	_, err = client.ListServers(context.Background())
	noErr(t, err)
	noErr(t, errors.Join(os.Remove(gitdir), os.WriteFile(gitdir, content, 0o644)))
	release(t, held, string(content))
	if ev := log.next("change"); !slices.Equal(ev.Topics, []string{"config"}) {
		t.Fatalf("topics %v", ev.Topics)
	}
	waitFor(t, "the config files", func() bool { return syncs(d, "web-app") == 1 })
}

// A folder on a slow network drive answers, but each look at it takes longer than a client
// waits. It is not lost, so its worktrees get their files.
func TestSlowFolderGetsItsFiles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "web-app")
	gitdir := addWorktree(t, root, root+"-1")
	content, err := os.ReadFile(gitdir)
	noErr(t, err)
	makePipe(t, gitdir)
	d := newEventDaemon(t, Options{WorktreeWatchInterval: 20 * time.Millisecond}, &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"web-app": managed(root)}})
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		for range 100 { // Each reader of the pipe gets the text only after a while.
			var pipe *os.File
			for err := errors.New("no reader yet"); err != nil; {
				select {
				case <-stop:
					return
				case <-time.After(time.Millisecond):
					pipe, err = os.OpenFile(gitdir, os.O_WRONLY|syscall.O_NONBLOCK, 0)
				}
			}
			time.Sleep(folderWait + 100*time.Millisecond)
			_, _ = pipe.Write(content)
			_ = pipe.Close()
		}
	}()
	start(t, d)
	waitFor(t, "the config files", func() bool { return syncs(d, "web-app") > 0 })
}

// loseFolder starts a daemon and lets the folder of a repository get lost while the daemon
// writes config files there. comeBack ends that and waits for the end of the sync.
func loseFolder(t *testing.T) (d *Daemon, comeBack func()) {
	t.Helper()
	dir := t.TempDir()
	lost, healthy := filepath.Join(dir, "api-server"), filepath.Join(dir, "web-app")
	gitdir := addWorktree(t, lost, lost+"-1")
	addWorktree(t, healthy, healthy+"-1")
	content, err := os.ReadFile(gitdir)
	noErr(t, err)
	d = newEventDaemon(t, Options{WorktreeWatchInterval: 20 * time.Millisecond}, &manifest.Manifest{
		Repos: map[string]manifest.RepoConfig{"api-server": managed(lost), "web-app": managed(healthy)},
	})
	if d.lostAfter > 2*time.Second {
		t.Fatalf("a daemon that ends waits %s for a lost folder", d.lostAfter)
	}
	d.lostAfter = 200 * time.Millisecond
	receipt := holdSync(t, d, "api-server")
	start(t, d)
	sync := holdReader(t, receipt)
	makePipe(t, gitdir)
	look := holdReader(t, gitdir)
	return d, func() {
		t.Helper()
		noErr(t, errors.Join(os.Remove(receipt), os.Remove(gitdir), os.WriteFile(gitdir, content, 0o644)))
		release(t, look, string(content))
		release(t, sync, "{")
		waitFor(t, "the end of the sync", func() bool { return syncs(d, "api-server") > 0 })
	}
}

// Every command that changes something needs the lock of the manifest, so a lost folder must
// not keep it. What the daemon wrote there after that can be old, so it writes once more.
func TestFolderGetsLostDuringASync(t *testing.T) {
	d, comeBack := loseFolder(t)
	waitFor(t, "the files of the next repository", func() bool { return syncs(d, "web-app") == 1 })
	waitFor(t, "the lock", func() bool {
		unlock, ok := tryLock(t, d)
		if ok {
			unlock()
		}
		return ok
	})
	if n := syncs(d, "api-server"); n != 0 {
		t.Fatalf("%d syncs of a folder that does not answer", n)
	}
	comeBack()
	waitFor(t, "the second sync", func() bool { return syncs(d, "api-server") == 2 })
}

// The daemon looked at the folder, and then it had to wait for a command.
func TestFolderGetsLostBeforeASync(t *testing.T) {
	root := filepath.Join(t.TempDir(), "web-app")
	gitdir := addWorktree(t, root, root+"-1")
	d := newEventDaemon(t, Options{WorktreeWatchInterval: 20 * time.Millisecond}, &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"web-app": managed(root)}})
	d.lostAfter = 100 * time.Millisecond
	unlock, ok := tryLock(t, d)
	if !ok {
		t.Fatal("the lock is not free")
	}
	start(t, d)
	time.Sleep(100 * time.Millisecond) // The watcher now waits for the lock.
	makePipe(t, gitdir)
	holdReader(t, gitdir)
	time.Sleep(2 * d.lostAfter)
	unlock()
	time.Sleep(100 * time.Millisecond)
	if n := syncs(d, "web-app"); n != 0 {
		t.Errorf("%d syncs of a folder that does not answer", n)
	}
}

func TestShutdownLeavesALostFolder(t *testing.T) {
	d, comeBack := loseFolder(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	noErr(t, d.Shutdown(ctx))
	if ctx.Err() != nil {
		t.Error("the daemon waited for the folder until somebody ended it")
	}
	comeBack()
}

// The local token is in the config files of every repository. So a running daemon puts its file back,
// before a command that writes config files makes another token, and a daemon that starts with
// another token writes the files of all repositories, also of one without a worktree.
func TestConfigFilesKeepTheTokenOfTheDaemon(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	noErr(t, err)
	m := &manifest.Manifest{Servers: map[string]manifest.ServerConfig{"notion": remoteServer("https://notion.invalid/mcp")}, Repos: map[string]manifest.RepoConfig{}}
	var files []string
	for _, slug := range []string{"web-app", "api-server"} {
		folder := filepath.Join(dir, slug)
		initTestRepo(t, folder)
		repo := managed(folder)
		repo.Servers = map[string]manifest.ServerToggle{"notion": {Enabled: true}}
		m.Repos[slug] = repo
		files = append(files, filepath.Join(folder, ".mcp.json"))
	}
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: 20 * time.Millisecond}, m)
	state := d.opts.StateDir
	allHave := func(token string) func() bool {
		return func() bool {
			return !slices.ContainsFunc(files, func(file string) bool {
				raw, _ := os.ReadFile(file)
				return !strings.Contains(string(raw), token)
			})
		}
	}
	own := d.ownToken()
	waitFor(t, "the files of both repositories", allHave(own))

	noErr(t, os.Remove(manifest.LocalTokenPath(state)))
	waitFor(t, "the file of the token", func() bool {
		token, err := manifest.ReadLocalToken(state, "")
		return err == nil && token == own
	})
	if !allHave(own)() {
		t.Error("the config files changed")
	}

	const other = "a-token-that-somebody-else-made"
	noErr(t, os.WriteFile(manifest.LocalTokenPath(state), []byte(other), 0o600))
	waitFor(t, "the files with the other token", allHave(other))
	if d.ownToken() != other {
		t.Error("the daemon does not accept what the config files say")
	}

	// Somebody removed the whole folder. It must not come back by itself.
	noErr(t, os.RemoveAll(manifest.RunDir(state)))
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(manifest.RunDir(state)); err == nil {
		t.Error("the folder of the daemon came back")
	}
}
