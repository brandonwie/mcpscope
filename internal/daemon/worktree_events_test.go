package daemon

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// needEvents skips a test on a system without them.
func needEvents(t *testing.T) {
	t.Helper()
	source, err := newEventSource()
	if err != nil {
		t.Skip("this system has no events")
	}
	source.close()
}

// The next look of this watcher is an hour away, so only events can bring the files. Git makes the folder that
// lists the worktrees with the first one, and takes it away with the last one.
func TestEventsBringTheFilesOfANewWorktree(t *testing.T) {
	needEvents(t)
	root := realRepo(t)[0]
	startEventDaemon(t, Options{WorktreeWatchInterval: time.Hour}, watched(root))
	waitFor(t, "the files of the repository", hasFiles(root))
	add := func(name string) {
		t.Helper()
		runGitCmd(t, root, "worktree", "add", "--detach", root+name)
		waitFor(t, "the files of "+name, hasFiles(root+name))
	}
	add("-first")
	add("-second")
	for _, name := range []string{"-first", "-second"} {
		runGitCmd(t, root, "worktree", "remove", "--force", root+name)
	}
	add("-first")
}

// T3 Code puts a complete folder in the place of the empty one, and only then takes its lock away. Another
// worktree does not have to wait for that. Git can refuse to take a lock away while somebody makes one more worktree.
func TestWatcherWaitsForAWorktreeThatSomebodyMakes(t *testing.T) {
	for _, refused := range []bool{false, true} {
		t.Run(fmt.Sprint("the lock stays: ", refused), func(t *testing.T) {
			needEvents(t)
			root := realRepo(t)[0]
			making, quick := root+"-making", root+"-quick"
			startEventDaemon(t, Options{WorktreeWatchInterval: time.Hour}, watched(root))
			waitFor(t, "the files of the repository", hasFiles(root))
			runGitCmd(t, root, "worktree", "add", "--detach", "--no-checkout", "--lock", "--reason", "t3-create-1", making)
			empty := func(when string) {
				t.Helper()
				if files := configFiles(making); len(files) > 0 {
					t.Fatalf("%s it has the files %v already", when, files)
				}
			}
			runGitCmd(t, root, "worktree", "add", "--detach", quick)
			waitFor(t, "the files of the other worktree", hasFiles(quick))
			empty("before the checkout")
			index := filepath.Join(root, ".git", "worktrees", filepath.Base(making), "index")
			runGitCmd(t, making, "read-tree", "--reset", "-u", "--index-output="+index+".new", "HEAD")
			at := time.Now().Add(time.Hour) // so it stays new, also on a slow computer
			if err := errors.Join(os.Chtimes(index+".new", at, at), os.Rename(index+".new", index)); err != nil {
				t.Fatal(err)
			}
			time.Sleep(50 * time.Millisecond)
			empty("with the lock")
			if at = time.Now(); !refused {
				runGitCmd(t, root, "worktree", "unlock", making)
			} else if err := os.Chtimes(index, at, at); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the files", hasFiles(making))
		})
	}
}

// Every commit in the main folder changes something in the Git folder. As long as a repository has no worktree,
// only the start of the first one is worth a look.
func TestCommitsCostNoLooks(t *testing.T) {
	needEvents(t)
	root := realRepo(t)[0]
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: time.Hour}, watched(root))
	waitFor(t, "the files of the repository", hasFiles(root))
	var last time.Time
	looks := func() bool {
		d.folderMu.Lock()
		defer d.folderMu.Unlock()
		f := d.folders[root]
		same := f.look == nil && !f.writing && f.since == last
		last = f.since
		return !same
	}
	waitFor(t, "the end of the first looks", func() bool { return !looks() })
	for range 20 {
		runGitCmd(t, root, "commit", "--allow-empty", "-m", "work")
	}
	time.Sleep(50 * time.Millisecond)
	if looks() {
		t.Error("the commits cost looks at the repository")
	}
	runGitCmd(t, root, "worktree", "add", "--detach", root+"-a")
	waitFor(t, "the files of the first worktree", hasFiles(root+"-a"))
}

// The descriptor of a repository goes with it. Two entries can share the same Git folder.
func TestEventsOfAFolder(t *testing.T) {
	source, err := newEventSource()
	if err != nil {
		t.Skip("this system has no events")
	}
	e := &listEvents{source: source, folders: map[string]eventFolder{}}
	defer e.close()
	dir := filepath.Join(t.TempDir(), "worktrees")
	made := 0
	hears := func(want ...string) {
		t.Helper()
		made++
		noErr(t, os.Mkdir(filepath.Join(dir, string(rune('a'+made))), 0o755))
		got := e.next(30 * time.Second)
		if slices.Sort(got); !slices.Equal(got, want) {
			t.Fatalf("change %d reached %v, want %v", made, got, want)
		}
		if again := e.next(0); len(again) > 0 {
			t.Fatalf("change %d reached %v twice", made, again)
		}
	}
	if e.watch("web-app", dir) {
		t.Fatal("there is no such folder")
	}
	noErr(t, os.Mkdir(dir, 0o755))
	for range 2 { // Every look asks again.
		for _, repo := range []string{"api-server", "web-app"} {
			if !e.watch(repo, dir) {
				t.Fatalf("no events for %s", repo)
			}
		}
	}
	if len(e.next(0)) > 0 {
		t.Fatal("nothing changed yet")
	}
	hears("api-server", "web-app")
	e.forget("api-server")
	hears("web-app")
	noErr(t, os.Rename(dir, dir+"-old"))
	if got := e.next(30 * time.Second); !slices.Equal(got, []string{"web-app"}) || len(e.folders) != 0 {
		t.Fatalf("the folder is gone: %v, and there are still events for %v", got, e.folders)
	}
	noErr(t, os.Mkdir(dir, 0o755))
	if !e.watch("web-app", dir) {
		t.Fatal("no events for the folder in its place")
	}
	hears("web-app")
}

func TestEventsEndWithTheRepository(t *testing.T) {
	needEvents(t)
	root := realRepo(t)[0]
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: 20 * time.Millisecond}, watched(root))
	folders := func(want int) func() bool {
		return func() bool {
			d.lists.mu.Lock()
			defer d.lists.mu.Unlock()
			return len(d.lists.folders) == want
		}
	}
	waitFor(t, "the events of the repository", folders(1))
	noErr(t, edit(d, func(m *manifest.Manifest) { delete(m.Repos, "web-app") }))
	waitFor(t, "their end", folders(0))
}

// Git writes a file of the commit in the middle of a slow checkout, and MCPScope must not take it for a missing one.
func TestSlowCheckoutIsLeftAlone(t *testing.T) {
	needEvents(t)
	root := realRepo(t)[0]
	// Neither the large commit nor the checkout should leave background
	// maintenance recreating .git/objects/info during test cleanup.
	runGitCmd(t, root, "config", "gc.auto", "0")
	runGitCmd(t, root, "config", "maintenance.auto", "false")
	noErr(t, os.WriteFile(filepath.Join(root, ".mcp.json"), []byte("{}\n"), 0o644))
	for i := range 2000 {
		name := filepath.Join(root, "src", strconv.Itoa(i%20), strconv.Itoa(i))
		noErr(t, os.MkdirAll(filepath.Dir(name), 0o755))
		noErr(t, os.WriteFile(name, []byte(name), 0o644))
	}
	runGitCmd(t, root, "add", ".")
	runGitCmd(t, root, "commit", "-q", "-m", "share a config")
	startEventDaemon(t, Options{WorktreeWatchInterval: time.Hour}, watched(root))
	opencode := func(folder string) func() bool {
		return func() bool { _, err := os.Stat(filepath.Join(folder, renderer.OpenCodeConfigRel)); return err == nil }
	}
	waitFor(t, "the files of the repository", opencode(root))
	runGitCmd(t, root, "worktree", "add", "-q", "--detach", root+"-a")
	waitFor(t, "the file that the branch does not share", opencode(root+"-a"))
	time.Sleep(50 * time.Millisecond)
	if out, err := exec.Command("git", "-C", root+"-a", "status", "--porcelain").Output(); err != nil || len(out) > 0 {
		t.Errorf("the worktree is not as Git made it: %s, %v", out, err)
	}
}
