package daemon

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// readyRepos connects two repositories and waits until they have all their files. When the next look is far away,
// only events tell the daemon about new worktrees after that.
func readyRepos(t *testing.T, look time.Duration) (d *Daemon, api, web string) {
	t.Helper()
	needEvents(t)
	api, web = realRepo(t)[0], realRepo(t)[0]
	m := watched(web)
	repo := m.Repos["web-app"]
	repo.Path = api
	m.Repos["api-server"] = repo // Its name comes first.
	d, _ = startEventDaemon(t, Options{WorktreeWatchInterval: look}, m)
	waitFor(t, "the files of both repositories", func() bool { return syncs(d, "api-server") == 1 && syncs(d, "web-app") == 1 })
	return d, api, web
}

// lock takes the lock of the manifest, as a command does.
func lock(t *testing.T, d *Daemon) (unlock func()) {
	t.Helper()
	waitFor(t, "the lock", func() (ok bool) { unlock, ok = tryLock(t, d); return ok })
	return unlock
}

// remembered returns the config files in a folder that the receipts of a repository name.
func remembered(t *testing.T, d *Daemon, slug, folder string) (files []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(manifest.ReceiptsDir(d.opts.StateDir), slug+".json"))
	noErr(t, err)
	for _, file := range configFiles(folder) {
		if strings.Contains(string(raw), `"`+file+`"`) {
			files = append(files, file)
		}
	}
	return files
}

// Several chats can begin at the same moment, each in a new worktree. No one waits for the files of another one.
func TestNewWorktreesDoNotWaitForEachOther(t *testing.T) {
	for _, where := range []string{"another repository", "the same repository"} {
		t.Run(where, func(t *testing.T) {
			_, api, web := readyRepos(t, time.Hour)
			slow, next := api+"-1", web+"-2"
			if where == "the same repository" {
				web, next = api, api+"-2"
			}
			pipe := holdGit(t, slow)
			runGitCmd(t, api, "worktree", "add", "--detach", slow)
			held := holdReader(t, pipe)
			runGitCmd(t, web, "worktree", "add", "--detach", next)
			waitFor(t, "the files of the next worktree", hasFiles(next))
			letGo(t, held)
			waitFor(t, "the files of the slow worktree", hasFiles(slow))
		})
	}
}

// A switch writes the files of all worktrees, and with many of them it keeps the lock of the manifest for seconds.
func TestNewWorktreeDoesNotWaitForACommand(t *testing.T) {
	d, api, _ := readyRepos(t, time.Hour)
	unlock := lock(t, d)
	folder := api + "-1"
	runGitCmd(t, api, "worktree", "add", "--detach", folder)
	waitFor(t, "the files", hasFiles(folder))
	if files := remembered(t, d, "api-server", folder); len(files) > 0 {
		t.Errorf("the daemon wrote down %v without the lock", files)
	}
	unlock()
	waitFor(t, "the news", func() bool { return syncs(d, "api-server") == 2 })
	if a := syncNews(d, "api-server")[1]; a.Tool != "2 attachment(s) updated" {
		t.Errorf("the news is %+v", a)
	}
	if files := remembered(t, d, "api-server", folder); !slices.Equal(files, configFiles(folder)) {
		t.Errorf("only these files are written down: %v", files)
	}
}

// After its start the daemon looks at the files of all folders, and with many of them that takes seconds too. A chat
// can begin in a worktree that came right before the start.
func TestNewWorktreeDoesNotWaitForTheFirstPass(t *testing.T) {
	d, api, web := readyRepos(t, time.Hour)
	noErr(t, d.Shutdown(context.Background()))
	folder := web + "-1"
	runGitCmd(t, web, "worktree", "add", "--detach", folder)
	pipe := holdGit(t, api)
	next, err := New(d.opts)
	noErr(t, err)
	start(t, next)
	held := holdReader(t, pipe)
	waitFor(t, "the files of the new worktree", hasFiles(folder))
	letGo(t, held)
	waitFor(t, "the news", func() bool { return syncs(next, "web-app") > 0 })
	if files := remembered(t, next, "web-app", folder); !slices.Equal(files, configFiles(folder)) {
		t.Errorf("only these files are written down: %v", files)
	}
}

// A command that has the lock knows nothing of a worktree that comes in the meantime. What it takes away does not stay
// there either: the access token is in the files, and nobody would look after them any more.
func TestCommandTakesAwayWhatANewWorktreeGot(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(m *manifest.Manifest)
		left   []string
	}{
		"the repository": {func(m *manifest.Manifest) { delete(m.Repos, "api-server") }, nil},
		"an agent": {func(m *manifest.Manifest) {
			repo := m.Repos["api-server"]
			repo.Vendors = []string{"claude"}
			m.Repos["api-server"] = repo
		}, []string{".mcp.json"}},
	} {
		t.Run(name, func(t *testing.T) {
			d, api, _ := readyRepos(t, 20*time.Millisecond)
			unlock := lock(t, d)
			folder := api + "-1"
			runGitCmd(t, api, "worktree", "add", "--detach", folder)
			waitFor(t, "the files", hasFiles(folder))
			m, err := manifest.Load(d.opts.ManifestPath)
			noErr(t, err)
			tc.change(m)
			noErr(t, manifest.Save(d.opts.ManifestPath, m))
			unlock()
			waitFor(t, "the end of the files and of their folder", func() bool {
				_, err := os.Stat(filepath.Join(folder, filepath.Dir(renderer.OpenCodeConfigRel)))
				return len(configFiles(folder)) == len(tc.left) && os.IsNotExist(err)
			})
			for _, name := range tc.left {
				if _, err := os.Stat(filepath.Join(folder, name)); err != nil {
					t.Error(err)
				}
			}
			if _, err := os.Stat(filepath.Join(folder, "README.md")); err != nil {
				t.Errorf("a file of the owner is gone: %v", err)
			}
		})
	}
}

// The daemon can end before it gets the lock. The next one has to know whose the files are.
func TestShutdownWritesDownWhatANewWorktreeGot(t *testing.T) {
	d, api, _ := readyRepos(t, time.Hour)
	unlock := lock(t, d)
	folder := api + "-1"
	runGitCmd(t, api, "worktree", "add", "--detach", folder)
	waitFor(t, "the files", hasFiles(folder))
	ended := make(chan error, 1)
	go func() { ended <- d.Shutdown(context.Background()) }()
	<-d.root.Done()
	unlock()
	noErr(t, <-ended)
	if files := remembered(t, d, "api-server", folder); !slices.Equal(files, configFiles(folder)) {
		t.Errorf("only these files are written down: %v", files)
	}
}

// Git empties a worktree before it forgets it. When the first files come at that moment, Git gives up in the middle, and
// the folder would stay for good: with the access token in it, and in the way of the next worktree.
func TestNothingStaysWhereGitGaveUp(t *testing.T) {
	for _, when := range []string{"before the daemon wrote down the files", "after that"} {
		t.Run(when, func(t *testing.T) {
			d, api, _ := readyRepos(t, time.Hour)
			unlock := lock(t, d)
			folder := api + "-1"
			runGitCmd(t, api, "worktree", "add", "--detach", folder)
			waitFor(t, "the files", hasFiles(folder))
			if when == "after that" {
				unlock()
				waitFor(t, "the news", func() bool { return syncs(d, "api-server") == 2 })
			}
			for _, path := range []string{filepath.Join(folder, "README.md"), filepath.Join(folder, ".git"), filepath.Join(api, ".git", "worktrees", "web-app-1")} {
				noErr(t, os.RemoveAll(path))
			}
			unlock()
			waitFor(t, "the end of the folder", func() bool { _, err := os.Stat(folder); return os.IsNotExist(err) })
			runGitCmd(t, api, "worktree", "add", "--detach", folder)
			waitFor(t, "the files of the next worktree", hasFiles(folder))
		})
	}
}
