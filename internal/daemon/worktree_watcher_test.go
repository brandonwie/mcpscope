package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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
			"notion": {Transport: "http", URL: "https://notion.invalid/mcp", BrokerID: "notion", AuthTier: "broker"},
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

	// A repo that opted out for its worktrees still has files of its own, and they come back.
	own := filepath.Join(repoOptOut, ".mcp.json")
	if err := os.Remove(own); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repoOptOut, "worktree", "add", "-b", "wt2", filepath.Join(repoOptOut, ".worktrees", "wt2"))
	waitFor(t, "the file of the repo that opted out", func() bool { _, err := os.Stat(own); return err == nil })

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

// syncs returns how often the activity says something about the config files of a repository.
// Without a real Git repository nobody can write them, and the first try tells that.
func syncs(d *Daemon, slug string) int { return len(syncNews(d, slug)) }

func syncNews(d *Daemon, slug string) []ActivityEvent {
	d.actMu.Lock()
	defer d.actMu.Unlock()
	var news []ActivityEvent
	for _, a := range d.activity {
		if a.Method == "worktree/sync" && a.Repo == slug {
			news = append(news, a)
		}
	}
	return news
}

// realRepo makes a Git repository with linked worktrees. It returns the main folder and then
// the others, in the order in which the watcher takes them.
func realRepo(t *testing.T, worktrees ...string) []string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	noErr(t, err)
	folders := []string{filepath.Join(dir, "web-app")}
	initTestRepo(t, folders[0])
	for _, name := range worktrees {
		folders = append(folders, filepath.Join(dir, name))
		runGitCmd(t, folders[0], "worktree", "add", "--detach", filepath.Join(dir, name))
	}
	return folders
}

// watched connects a repository with a server for two agents.
func watched(folder string) *manifest.Manifest {
	repo := manifest.RepoConfig{Path: folder, Vendors: []string{"claude", "opencode"}, Servers: map[string]manifest.ServerToggle{
		"notion": {Enabled: true}, "playwright": {Enabled: true},
	}}
	return &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{
			"notion":     remoteServer("https://notion.invalid/mcp"),
			"playwright": {Transport: "stdio", Command: "playwright-mcp", StdioMode: "direct"},
		},
		Repos: map[string]manifest.RepoConfig{"web-app": repo},
	}
}

// configFiles returns the files that the agents of watched have in a folder.
func configFiles(folder string) []string {
	var files []string
	for _, name := range []string{".mcp.json", renderer.OpenCodeConfigRel} {
		if _, err := os.Stat(filepath.Join(folder, name)); err == nil {
			files = append(files, filepath.Join(folder, name))
		}
	}
	return files
}

func hasFiles(folder string) func() bool { return func() bool { return len(configFiles(folder)) == 2 } }

// holdGit makes the first Git command in one folder wait at a named pipe. Only that one: two commands can run
// at the same time, and a Mac often does not tell the second reader of a pipe about its end.
func holdGit(t *testing.T, folder string) string {
	t.Helper()
	git, err := exec.LookPath("git")
	noErr(t, err)
	dir := t.TempDir()
	pipe := makePipe(t, filepath.Join(dir, "pipe"))
	script := fmt.Sprintf("#!/bin/sh\ncase \" $* \" in *' -C %s '*) mkdir '%s.held' 2>/dev/null && cat '%s' >/dev/null ;; esac\nexec '%s' \"$@\"\n", folder, pipe, pipe, git)
	noErr(t, os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return pipe
}

// holdFile makes the watcher wait when it reads the file of OpenCode in a folder.
func holdFile(t *testing.T, folder string) string {
	t.Helper()
	return makePipe(t, filepath.Join(folder, renderer.OpenCodeConfigRel))
}

// holdBetween waits until the watcher is at the pipe of holdFile and Claude Code has its file in that folder. A
// reader that comes before that finds an empty file.
func holdBetween(t *testing.T, folder, pipe string) *os.File {
	t.Helper()
	for {
		held := holdReader(t, pipe)
		if _, err := os.Stat(filepath.Join(folder, ".mcp.json")); err == nil {
			return held
		}
		_, _ = held.WriteString("\n") // The reader can be gone already.
		_ = held.Close()
	}
}

// letGo ends the wait at the pipe of holdGit or holdFile for good.
func letGo(t *testing.T, held *os.File) {
	t.Helper()
	noErr(t, os.Remove(held.Name()))
	release(t, held, "\n")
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
	d.lockWait = time.Minute
	unlock, ok := tryLock(t, d)
	if !ok {
		t.Fatal("the lock is not free")
	}
	client := start(t, d)
	refused := make(chan error, 1)
	go func() { _, err := client.SetCacheMode(context.Background(), true); refused <- err }()
	time.Sleep(100 * time.Millisecond) // The watcher and the request now wait for the lock.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	noErr(t, d.Shutdown(ctx))
	if ctx.Err() != nil {
		t.Error("the shutdown waited for the command")
	}
	if err := <-refused; err == nil {
		t.Error("the request got an answer that is not true")
	}
	unlock()
	time.Sleep(100 * time.Millisecond)
	m, err := manifest.Load(d.opts.ManifestPath)
	noErr(t, err)
	if n := syncs(d, "web-app"); n != 0 || m.Cache.Tier2ReadOnly {
		t.Error("the daemon wrote files after its end")
	}
}

// Whoever ends the daemon sets a limit. But a file without a receipt looks like the file of
// another tool, and then every command refuses the repository. So the daemon ends between two
// files, and the next one goes on there.
func TestShutdownBetweenTwoFiles(t *testing.T) {
	folders := realRepo(t, "a", "b", "c")
	d := newEventDaemon(t, Options{WorktreeWatchInterval: 20 * time.Millisecond}, watched(folders[0]))
	pipe := holdFile(t, folders[2])
	start(t, d)
	held := holdBetween(t, folders[2], pipe)
	ended := make(chan error, 1)
	go func() {
		limit, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		defer cancel()
		ended <- d.Shutdown(limit)
	}()
	select {
	case <-ended:
		t.Fatal("the daemon did not wait for the file that it writes")
	case <-time.After(100 * time.Millisecond):
	}
	letGo(t, held)
	noErr(t, <-ended)

	var receipts map[string]any
	raw, err := os.ReadFile(filepath.Join(manifest.ReceiptsDir(d.opts.StateDir), "web-app.json"))
	noErr(t, errors.Join(err, json.Unmarshal(raw, &receipts)))
	for i, want := range []int{2, 2, 1, 0} {
		files := configFiles(folders[i])
		if len(files) != want {
			t.Errorf("folder %d has the files %v, want %d", i, files, want)
		}
		for _, file := range files {
			if receipts[file] == nil {
				t.Errorf("no receipt for %s", file)
			}
		}
	}

	next, err := New(d.opts)
	noErr(t, err)
	start(t, next)
	waitFor(t, "the files of the last folder", hasFiles(folders[3]))
	noErr(t, tryEdit(next, func(m *manifest.Manifest) error { // as `mcpscope off` does
		m.Repos["web-app"].Servers["playwright"] = manifest.ServerToggle{}
		rep, err := renderer.Render(m, renderer.Options{StateDir: d.opts.StateDir, RepoFilter: "web-app", EnsureExclude: true})
		if err == nil && rep.Refused {
			err = fmt.Errorf("the switch was refused: %+v", rep.Actions)
		}
		return err
	}))
	for _, folder := range folders {
		for _, file := range configFiles(folder) {
			if raw, err := os.ReadFile(file); err != nil || strings.Contains(string(raw), "playwright") {
				t.Errorf("%s still starts a server that is off (%v)", file, err)
			}
		}
	}
}

// A repository can have so many worktrees that their files take half a minute. A command that
// waits for the lock of the manifest gets it before that.
func TestCommandGetsTheLockBetweenTwoFolders(t *testing.T) {
	folders := realRepo(t, "a", "b", "c")
	d := newEventDaemon(t, Options{WorktreeWatchInterval: 20 * time.Millisecond}, watched(folders[0]))
	d.lockTurn = 0
	pipe := holdGit(t, folders[0])
	start(t, d)
	held := holdReader(t, pipe)
	if unlock, ok := tryLock(t, d); ok {
		unlock()
		t.Fatal("the watcher writes without the lock")
	}
	letGo(t, held)
	var unlock func()
	waitFor(t, "the lock", func() (ok bool) { unlock, ok = tryLock(t, d); return ok })
	if len(configFiles(folders[3])) > 0 {
		t.Error("the command waited for all folders")
	}
	unlock()
	waitFor(t, "the files of the last folder", hasFiles(folders[3]))
}

// One folder that nobody can write to keeps no other one from its servers. It gets its own files
// when that is over, although nothing else changes. The activity tells both, and each only once.
func TestFolderThatMissesItsFiles(t *testing.T) {
	for name, trouble := range map[string]struct{ begin, end func(folder string) error }{
		"read only": {
			func(folder string) error { return os.Chmod(folder, 0o555) },
			func(folder string) error { return os.Chmod(folder, 0o755) },
		},
		"an entry of somebody else": {
			func(folder string) error {
				return os.WriteFile(filepath.Join(folder, ".mcp.json"), []byte(`{"mcpServers":{"notion":{"command":"other"}}}`), 0o600)
			},
			func(folder string) error { return os.Remove(filepath.Join(folder, ".mcp.json")) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "read only" && os.Geteuid() == 0 {
				t.Skip("root may write everything")
			}
			folders := realRepo(t, "a", "b")
			noErr(t, trouble.begin(folders[1]))
			t.Cleanup(func() { _ = os.Chmod(folders[1], 0o755) })
			d := newEventDaemon(t, Options{WorktreeWatchInterval: 20 * time.Millisecond}, watched(folders[0]))
			d.retries = make([]time.Duration, 1000) // a new try at each look
			start(t, d)
			waitFor(t, "the files of the next folder", hasFiles(folders[2]))
			waitFor(t, "the news", func() bool { return syncs(d, "web-app") > 0 })
			time.Sleep(200 * time.Millisecond) // time for some more tries
			if news := syncNews(d, "web-app"); len(news) != 1 || !strings.Contains(news[0].Error, folders[1]) {
				t.Fatalf("news: %+v", news)
			}
			noErr(t, trouble.end(folders[1]))
			waitFor(t, "the files", hasFiles(folders[1]))
			waitFor(t, "the good news", func() bool { return syncs(d, "web-app") > 1 })
			time.Sleep(50 * time.Millisecond)
			if news := syncNews(d, "web-app"); len(news) != 2 || news[1].Error != "" || news[1].StatusCode != http.StatusOK {
				t.Fatalf("news: %+v", news)
			}
		})
	}
}

// The news names the first problem and counts the folders. An error of no folder, such as one of
// the receipts, is not among them.
func TestNewsCountsTheFolders(t *testing.T) {
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{})
	p := &syncPass{wrong: map[string]bool{}}
	for i, want := range []struct{ folder, news string }{
		{"a", "error 0. Repair it with: rm 0"},
		{"", "error 0. Repair it with: rm 0"},
		{"b", "error 0 (2 folders miss files). Repair it with: rm 0"},
	} {
		p.fail(want.folder, fmt.Errorf("error %d", i), fmt.Sprintf("rm %d", i))
		d.recordSync("web-app", p)
		if news := syncNews(d, "web-app"); news[i].Error != want.news {
			t.Errorf("news %d is %q, want %q", i, news[i].Error, want.news)
		}
	}
}

// A try costs some Git commands, so the watcher does not make one at every look. New settings
// and other worktrees can be the end of the trouble, so they do not wait.
func TestPausesBetweenTwoTries(t *testing.T) {
	folders := realRepo(t, "a")
	noErr(t, os.WriteFile(filepath.Join(folders[1], ".mcp.json"), []byte(`{"mcpServers":{"notion":{"command":"other"}}}`), 0o600))
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, watched(folders[0]))
	all := map[string]*repoSync{}
	look := func() *repoSync {
		d.refreshFolders()
		d.syncWorktrees(all)
		return all["web-app"]
	}
	// Status tells it when it does not go away by itself.
	told := func() string {
		list := d.health(true)["unwritten"].([]broker.Unwritten)
		if len(list) == 0 {
			return ""
		}
		if u := list[0]; len(list) != 1 || u.Repo != "web-app" || u.Folders != 1 || !strings.Contains(u.Problem, folders[1]) || !strings.HasPrefix(u.Repair, "mcpscope ") {
			t.Fatalf("status tells %+v", list)
		}
		return list[0].Problem
	}
	for i, pause := range []time.Duration{time.Second, 10 * time.Second, time.Minute, time.Minute} {
		before := time.Now()
		s := look()
		took := time.Since(before)
		most := took + pause
		if i >= 2 { // Then a slow try makes the pause longer.
			most = took + max(pause, 100*took)
		}
		if wait := s.next.Sub(before); s.tries != i+1 || wait < pause || wait > most {
			t.Fatalf("try %d, and the next one after %s, want try %d and %s", s.tries, wait, i+1, pause)
		}
		if look().tries != i+1 {
			t.Fatalf("the look after try %d did not wait", i+1)
		}
		if known := told() != ""; known != (i >= 2) {
			t.Fatalf("status after try %d: %q", i+1, told())
		}
		s.next = time.Now()
	}
	pauses := d.retries
	d.retries = []time.Duration{0}
	if pause := time.Until(look().next); pause < 100*time.Millisecond { // the try took some milliseconds
		t.Fatalf("the next try comes after %s, so many folders like this one keep the computer busy", pause)
	}
	d.retries = pauses
	all["web-app"].next = time.Now().Add(time.Hour)
	noErr(t, os.WriteFile(filepath.Join(folders[1], ".mcp.json"), []byte(`{"mcpServers":{"playwright":{"command":"other"}}}`), 0o600))
	noErr(t, d.reloadManifest())
	if got := look().tries; got != 1 || !strings.Contains(told(), "playwright") {
		t.Fatalf("new settings: %d tries, want 1, and status tells %q", got, told())
	}
	all["web-app"].next = time.Now().Add(time.Hour)
	runGitCmd(t, folders[0], "worktree", "add", "--detach", folders[0]+"-b")
	if look(); !hasFiles(folders[0] + "-b")() {
		t.Fatal("the new worktree has to wait for the other one")
	}
	if n := syncs(d, "web-app"); n != 2 { // the entry of somebody else, and the files of the new worktree
		t.Fatalf("%d news: %+v", n, d.activity)
	}
	// Without the repository nothing is wrong any more, but it is not right again either.
	for i, move := range [][2]string{{folders[0], folders[0] + "-gone"}, {folders[0] + "-gone", folders[0]}} {
		noErr(t, os.Rename(move[0], move[1]))
		if look(); syncs(d, "web-app") != 2+i || told() != "" {
			t.Fatalf("the repository moved to %s: %+v, and status tells %q", move[1], d.activity, told())
		}
	}
	for range 3 {
		all["web-app"].next = time.Now()
		look()
	}
	if told() == "" {
		t.Fatal("status does not tell that the folder still misses its files")
	}
	// Somebody repairs it, and so well that the watcher finds nothing to do.
	noErr(t, os.Remove(filepath.Join(folders[1], ".mcp.json")))
	_, err := renderer.Render(d.currentManifest(), renderer.Options{StateDir: d.opts.StateDir})
	noErr(t, err)
	all["web-app"].next = time.Now()
	if s := look(); len(s.wrong) != 0 || syncs(d, "web-app") != 4 || d.activity[3].Error != "" || told() != "" {
		t.Fatalf("after the repair: %+v, and status tells %q", d.activity, told())
	}
	if look(); syncs(d, "web-app") != 4 {
		t.Fatalf("nothing happened, but there is news: %+v", d.activity[4:])
	}
}

// Agents remove worktrees all the time, and a sync can be on its way there.
func TestWorktreeGoesDuringASync(t *testing.T) {
	folders := realRepo(t, "a", "b")
	d := newEventDaemon(t, Options{WorktreeWatchInterval: 20 * time.Millisecond}, watched(folders[0]))
	pipe := holdGit(t, folders[1])
	start(t, d)
	held := holdReader(t, pipe)
	runGitCmd(t, folders[0], "worktree", "remove", "--force", folders[2])
	letGo(t, held)
	waitFor(t, "the news", func() bool { return syncs(d, "web-app") > 0 })
	time.Sleep(100 * time.Millisecond)
	if news := syncNews(d, "web-app"); len(news) != 1 || news[0].Error != "" {
		t.Errorf("news: %+v", news)
	}
	if _, err := os.Stat(folders[2]); err == nil {
		t.Error("the removed worktree came back")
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
	noErr(t, os.Remove(receipt))
	release(t, held, "{}")
	noErr(t, <-ended)
}

func TestSyncRunsOncePerChange(t *testing.T) {
	folders := realRepo(t, "a")
	root, file := folders[0], filepath.Join(folders[0], ".mcp.json")
	docs := realRepo(t, "a")
	optedOut := managed(docs[0])
	optedOut.Worktrees = "none"
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{Repos: map[string]manifest.RepoConfig{
		"web-app": managed(root), "docs-site": optedOut,
	}})
	d.quiet = time.Hour
	all, longAgo := map[string]*repoSync{}, time.Now().Add(-2*time.Hour)
	// sync looks once, and reports whether the watcher wrote the file of the repository itself. A missing file
	// shows that.
	sync := func() bool {
		_, _ = os.Remove(file), os.Chtimes(root, longAgo, longAgo)
		d.refreshFolders()
		d.syncWorktrees(all)
		_, err := os.Stat(file)
		return err == nil
	}
	// The daemon has not read these edits yet, but it writes files. So it looks once more.
	good, err := os.ReadFile(d.opts.ManifestPath)
	noErr(t, err)
	for name, change := range map[string]func(*manifest.Manifest){
		"removed":   func(m *manifest.Manifest) { delete(m.Repos, "web-app") },
		"read only": func(m *manifest.Manifest) { m.Repos["web-app"] = manifest.RepoConfig{Path: root} },
	} {
		noErr(t, edit(d, change))
		if sync() {
			t.Fatalf("%s: the watcher wrote files", name)
		}
		noErr(t, os.WriteFile(d.opts.ManifestPath, good, 0o600))
	}
	noErr(t, os.WriteFile(d.opts.ManifestPath, []byte("{"), 0o600))
	if sync() {
		t.Fatal("a damaged manifest: the watcher wrote files")
	}
	noErr(t, os.WriteFile(d.opts.ManifestPath, good, 0o600))
	quiet := func() error { all["web-app"].repair = time.Now(); return nil }
	for _, step := range []struct {
		name   string
		change func() error
		writes int  // the files that the watcher writes
		own    bool // one of them is that of the repository itself
	}{
		{"the first look", func() error { return nil }, 2, true},
		{"no change", func() error { return nil }, 0, false},
		{"a new worktree", func() error {
			runGitCmd(t, root, "worktree", "add", "--detach", root+"-b")
			return nil
		}, 1, false},
		{"a worktree is made again at its old place", func() error {
			runGitCmd(t, root, "worktree", "remove", "--force", root+"-b")
			runGitCmd(t, root, "worktree", "add", "--detach", root+"-b")
			return nil
		}, 1, false},
		{"still no change", func() error { return nil }, 0, false},
		{"nothing changed for some time", quiet, 1, true},
		{"somebody removes the repository", func() error {
			return errors.Join(edit(d, func(m *manifest.Manifest) { delete(m.Repos, "web-app") }), d.reloadManifest())
		}, 0, false},
		{"somebody connects it again", func() error {
			return errors.Join(os.WriteFile(d.opts.ManifestPath, good, 0o600), d.reloadManifest())
		}, 1, true},
		{"its worktrees go", func() error {
			runGitCmd(t, root, "worktree", "remove", "--force", folders[1])
			runGitCmd(t, root, "worktree", "remove", "--force", root+"-b")
			return nil
		}, 0, false},
		{"and then nothing changes for some time", quiet, 1, true},
		{"the repository is gone", func() error { return os.Rename(root, root+"-gone") }, 0, false},
		{"the repository is back", func() error { return os.Rename(root+"-gone", root) }, 1, true},
	} {
		before := syncs(d, "web-app")
		noErr(t, step.change())
		if own := sync(); own != step.own || syncs(d, "web-app") > before != (step.writes > 0) {
			t.Fatalf("%s: the repository got its own file: %v, want %v: %+v", step.name, own, step.own, d.activity)
		}
		if step.writes == 0 {
			continue
		}
		if a := syncNews(d, "web-app")[before]; a.Server != "web-app" || a.Tool != fmt.Sprintf("%d attachment(s) updated", step.writes) {
			t.Fatalf("%s: activity %+v, want %d files", step.name, a, step.writes)
		}
	}
	// Somebody left out the worktrees of this one, and nothing changed there after the first look.
	if own, other := configFiles(docs[0]), configFiles(docs[1]); len(own) != 1 || len(other) != 0 || syncs(d, "docs-site") != 1 {
		t.Fatalf("the repository without its worktrees has %v and %v: %+v", own, other, syncNews(d, "docs-site"))
	}
}

// Without the lock nothing can be written, and without the receipts the files count for nothing.
// The activity tells it once, although the watcher tries again. Then each folder gets its turn,
// also one that had its files already.
func TestSyncWithoutItsOwnFiles(t *testing.T) {
	for name, trouble := range map[string]struct{ begin, end func(path string) error }{
		"manifest.json.lock": { // Nobody can open a folder to write.
			func(path string) error { return os.Mkdir(path, 0o700) },
			os.Remove,
		},
		"state/receipts": {
			func(path string) error { return errors.Join(os.MkdirAll(path, 0o700), os.Chmod(path, 0o500)) },
			func(path string) error { return os.Chmod(path, 0o700) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Skip("root may write everything")
			}
			folders := realRepo(t, "a")
			d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"web-app": managed(folders[0])}})
			d.retries = make([]time.Duration, 1000)
			path := filepath.Join(d.opts.StateDir, name)
			noErr(t, trouble.begin(path))
			d.refreshFolders()
			all := map[string]*repoSync{}
			for pass, want := range []int{1, 1, 2, 2} {
				if pass == 2 {
					noErr(t, trouble.end(path))
				}
				d.syncWorktrees(all)
				raw, _ := os.ReadFile(filepath.Join(manifest.ReceiptsDir(d.opts.StateDir), "web-app.json"))
				known := strings.Contains(string(raw), filepath.Join(folders[0], ".mcp.json")) && strings.Contains(string(raw), filepath.Join(folders[1], ".mcp.json"))
				if n := syncs(d, "web-app"); n != want || !strings.Contains(d.activity[0].Error, name) || known != (pass >= 2) {
					t.Fatalf("pass %d: %d activities, want %d: %+v, and the receipts are %s", pass, n, want, d.activity, raw)
				}
			}
		})
	}
}

// A pull of the dotfiles can bring a repository into the settings, and then the service is the one that hides the files of
// the owner from Git. No command ran that could say it, so the activity does. It says it once.
func TestTheActivityNamesWhatGitCanReplace(t *testing.T) {
	folder := realRepo(t)[0]
	own := filepath.Join(folder, ".mcp.json")
	noErr(t, os.WriteFile(own, []byte(`{"mcpServers": {"postgres-local": {"command": "postgres-mcp"}}}`), 0o600))
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, watched(folder))
	d.refreshFolders()
	for range 2 {
		d.syncWorktrees(map[string]*repoSync{})
	}
	news := syncNews(d, "web-app")
	want := "2 attachment(s) updated. " + renderer.Tilde(folder) + ": from now on Git can replace or delete " + renderer.Tilde(own) + " without a question,"
	if len(news) != 1 || !strings.HasPrefix(news[0].Tool, want) || news[0].Error != "" {
		t.Errorf("%+v\nwant %q", news, want)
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
	// Each look that waits costs a thread, and Go ends a process that has too many. A look at the
	// other repository can run at this moment, but that one ends.
	waitFor(t, "the end of all looks but one", func() bool {
		stacks := make([]byte, 1<<20)
		return bytes.Count(stacks[:runtime.Stack(stacks, true)], []byte("daemon.readFolder(")) == 1
	})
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
		release(t, sync, "{}")
		waitFor(t, "the end of the sync", idle(d, lost))
	}
}

func idle(d *Daemon, path string) func() bool {
	return func() bool {
		d.folderMu.Lock()
		defer d.folderMu.Unlock()
		f := d.folders[path]
		return f == nil || !f.writing
	}
}

// Every command that changes something needs the lock of the manifest, so a lost folder must
// not keep it. The files there are not complete then, so the daemon writes once more when the
// folder is back.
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
	waitFor(t, "the second sync", func() bool { return syncs(d, "api-server") == 1 })
}

// So a command can remove the repository in the meantime. Then nobody looks after a file that the
// daemon still writes when the folder is back, and receipts of files that are gone are wrong.
func TestNoFilesForALostFolderThatWasRemoved(t *testing.T) {
	folders := realRepo(t, "a")
	m := watched(folders[0])
	d := newEventDaemon(t, Options{WorktreeWatchInterval: 20 * time.Millisecond}, m)
	d.lostAfter = 200 * time.Millisecond
	written := func() []string {
		receipts, _ := filepath.Glob(filepath.Join(manifest.ReceiptsDir(d.opts.StateDir), "*"))
		return slices.Concat(configFiles(folders[0]), configFiles(folders[1]), receipts)
	}
	// These files are right already, but their receipts are gone. The daemon saves them with the
	// next change or at the end, so it still has some to save when it gives up.
	_, err := renderer.Render(m, renderer.Options{StateDir: d.opts.StateDir})
	noErr(t, errors.Join(err, os.Remove(filepath.Join(manifest.ReceiptsDir(d.opts.StateDir), "web-app.json"))))
	gitdir := filepath.Join(folders[0], ".git", "worktrees", "a", "gitdir")
	content, err := os.ReadFile(gitdir)
	noErr(t, err)
	pipe := holdFile(t, folders[0])
	start(t, d)
	write := holdBetween(t, folders[0], pipe)
	makePipe(t, gitdir)
	look := holdReader(t, gitdir)
	noErr(t, edit(d, func(m *manifest.Manifest) { // as `mcpscope remove-repo --clean` does
		for _, file := range written() {
			noErr(t, os.Remove(file))
		}
		delete(m.Repos, "web-app")
	}))
	noErr(t, errors.Join(os.Remove(gitdir), os.WriteFile(gitdir, content, 0o644)))
	release(t, look, string(content))
	release(t, write, "{}")
	waitFor(t, "the end of the sync", idle(d, folders[0]))
	if files := written(); len(files) > 0 {
		t.Errorf("these files came after the removal: %v", files)
	}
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
	waitFor(t, "the end of the folder", func() bool { return os.RemoveAll(manifest.RunDir(state)) == nil })
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(manifest.RunDir(state)); err == nil {
		t.Error("the folder of the daemon came back")
	}
}
