package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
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

// begunWorktrees connects a repository, and then new worktrees get their first files. The watcher only works when the test
// says so: look is one of its turns.
func begunWorktrees(t *testing.T, names ...string) (d *Daemon, folders []string, look func()) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root can write everywhere")
	}
	folders = realRepo(t)
	d = newEventDaemon(t, Options{WorktreeWatchInterval: -1}, watched(folders[0]))
	d.lostAfter = time.Minute
	start(t, d)
	all := map[string]*repoSync{}
	look = func() {
		t.Helper()
		noErr(t, d.reloadManifest())
		d.refreshFolders()
		d.syncWorktrees(all)
	}
	waitFor(t, "the files of the main folder", func() bool { look(); return hasFiles(folders[0])() })
	for _, name := range names {
		folder := filepath.Join(filepath.Dir(folders[0]), name)
		runGitCmd(t, folders[0], "worktree", "add", "--detach", folder)
		d.begin(folders[0], d.folders[folders[0]], folder)
		if folders = append(folders, folder); !hasFiles(folder)() {
			t.Fatalf("%s got no files", folder)
		}
	}
	return d, folders, look
}

// readOnly makes a folder read only until the end of the test, or until somebody makes it writable again.
func readOnly(t *testing.T, folder string) {
	t.Helper()
	t.Cleanup(func() { _ = os.Chmod(folder, 0o755) })
	noErr(t, os.Chmod(folder, 0o500))
}

// A folder can be read only when its repository goes. The daemon forgot the files there after one try: an agent still got
// the servers, with the access token, and nobody heard of it.
func TestFirstFilesThatCannotGoAwayYet(t *testing.T) {
	for how, end := range map[string]func(t *testing.T, d *Daemon, folder string){
		"somebody opens it": func(t *testing.T, _ *Daemon, folder string) { noErr(t, os.Chmod(folder, 0o755)) },
		"somebody removes it": func(t *testing.T, _ *Daemon, folder string) {
			noErr(t, errors.Join(os.Chmod(folder, 0o755), os.RemoveAll(folder)))
		},
		"somebody connects the worktree": func(t *testing.T, d *Daemon, folder string) {
			noErr(t, os.Chmod(folder, 0o755))
			noErr(t, edit(d, func(m *manifest.Manifest) {
				repo := watched(folder).Repos["web-app"]
				repo.Servers = map[string]manifest.ServerToggle{"playwright": {Enabled: true}}
				m.Repos["login"] = repo
			}))
		},
		"somebody connects the repository again": func(t *testing.T, d *Daemon, folder string) {
			noErr(t, edit(d, func(m *manifest.Manifest) {
				m.Repos["web-app"] = watched(filepath.Join(filepath.Dir(folder), "web-app")).Repos["web-app"]
			}))
		},
	} {
		t.Run(how, func(t *testing.T) {
			d, folders, look := begunWorktrees(t, "one", "two")
			main, stuck := folders[0], folders[1]
			readOnly(t, stuck)
			noErr(t, edit(d, func(m *manifest.Manifest) { delete(m.Repos, "web-app") }))
			before := syncs(d, "web-app")
			state := func() *repoSync {
				t.Helper()
				f := d.folders[main]
				if f == nil || len(f.begun) != 1 || f.stuck[f.begun[0]] == nil {
					t.Fatalf("the daemon forgot the files: %+v", f)
				}
				return f.stuck[f.begun[0]]
			}
			told := func() []broker.Unwritten { return d.health(true)["unwritten"].([]broker.Unwritten) }
			for i, pause := range []time.Duration{time.Second, 10 * time.Second, time.Minute, time.Minute} {
				before := time.Now()
				look()
				s := state()
				if wait := s.next.Sub(before); s.tries != i+1 || wait < pause {
					t.Fatalf("try %d: the next one comes after %v", s.tries, wait)
				}
				s.next = before.Add(time.Hour) // a slow computer can need longer than the pause
				if look(); state().tries != i+1 {
					t.Fatal("one more try before its time")
				}
				if n := len(told()); n != 0 && i < 2 || n != 1 && i >= 2 {
					t.Errorf("after try %d status tells %+v", i+1, told())
				}
				s.next = time.Now()
			}
			if len(configFiles(stuck)) != 1 || len(configFiles(folders[2])) != 0 {
				t.Errorf("the files %v and %v are left", configFiles(stuck), configFiles(folders[2]))
			}
			news := syncNews(d, "web-app")[before:]
			if len(news) != 1 || news[0].StatusCode != 500 || !strings.Contains(news[0].Error, stuck) || !strings.Contains(news[0].Error, "permission denied") {
				t.Errorf("the activity tells %+v", news)
			}
			if u := told()[0]; u.Repo != "web-app" || u.Folders != 1 || !strings.Contains(u.Problem, stuck) {
				t.Errorf("status tells %+v", u)
			}

			end(t, d, stuck)
			look()
			if f := d.folders[main]; f != nil && len(f.begun)+len(f.stuck) > 0 || len(told()) > 0 {
				t.Errorf("the daemon still waits: %+v, and status tells %+v", f, told())
			}
			switch files := configFiles(stuck); how {
			case "somebody opens it", "somebody removes it":
				if len(files) > 0 {
					t.Errorf("%v stayed", files)
				}
			default:
				if look(); len(configFiles(stuck)) == 0 {
					t.Errorf("only %v is there", files)
				}
			}
		})
	}
}

// With the repository still there, a Render takes the files back. It has to come again for the ones that stay.
func TestFilesOfAnAgentThatCannotGoAwayYet(t *testing.T) {
	d, folders, look := begunWorktrees(t, "one")
	readOnly(t, filepath.Join(folders[1], filepath.Dir(renderer.OpenCodeConfigRel)))
	noErr(t, edit(d, func(m *manifest.Manifest) {
		repo := m.Repos["web-app"]
		repo.Vendors = []string{"claude"}
		m.Repos["web-app"] = repo
	}))
	f, before := d.folders[folders[0]], syncs(d, "web-app")
	for range 3 {
		if look(); len(configFiles(folders[1])) != 2 || len(f.begun) != 1 {
			t.Fatalf("%v is there, and the daemon knows %d worktrees", configFiles(folders[1]), len(f.begun))
		}
	}
	if news := syncNews(d, "web-app")[before:]; len(news) != 1 || !strings.Contains(news[0].Error, "cannot take its config files out of") {
		t.Errorf("the activity tells %+v", news)
	}
	noErr(t, os.Chmod(filepath.Join(folders[1], filepath.Dir(renderer.OpenCodeConfigRel)), 0o755))
	noErr(t, edit(d, func(m *manifest.Manifest) { m.Repos["web-app"].Servers["notion"] = manifest.ServerToggle{} })) // so nothing has to wait
	if look(); len(configFiles(folders[1])) != 1 || len(f.begun) != 0 {
		t.Errorf("%v is there, and the daemon knows %d worktrees", configFiles(folders[1]), len(f.begun))
	}
}
