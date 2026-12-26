package renderer

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// newWorktree is a repository in which every agent has its file, and a worktree that Git made after that.
type newWorktree struct {
	*testing.T
	m                   *manifest.Manifest
	state, root, folder string
}

func withNewWorktree(t *testing.T) *newWorktree {
	t.Helper()
	root, m := repoWithServer(t)
	w := &newWorktree{t, m, t.TempDir(), root, filepath.Join(filepath.Dir(root), "new")}
	w.change(func(repo *manifest.RepoConfig) { repo.Vendors = []string{"agy", "claude", "codex", "opencode"} })
	w.render(Options{})
	runGit(t, root, "worktree", "add", "--detach", w.folder)
	return w
}

func (w *newWorktree) change(edit func(repo *manifest.RepoConfig)) {
	repo := w.m.Repos["web-app"]
	edit(&repo)
	w.m.Repos["web-app"] = repo
}

func (w *newWorktree) render(opts Options) *Report {
	w.Helper()
	opts.StateDir, opts.EnsureExclude = w.state, true
	rep, err := Render(w.m, opts)
	if err != nil || rep.Refused {
		w.Fatalf("%+v, %v", rep, err)
	}
	return rep
}

func (w *newWorktree) begin(stopped func() error) *Begun {
	return Begin(w.m, "web-app", w.folder, Options{StateDir: w.state, Stopped: stopped})
}

// owner writes a file, and a folder for it when there is none.
func (w *newWorktree) owner(path, text string) {
	w.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o644)); err != nil {
		w.Fatal(err)
	}
}

// receipts returns the config files in a folder that the receipts name.
func (w *newWorktree) receipts(folder string) (files []string) {
	for key := range everyReceipt(w.state) {
		if strings.HasPrefix(key, folder+"/") && !strings.Contains(key, "/.git/") {
			files = append(files, key)
		}
	}
	slices.Sort(files)
	return files
}

// An agent can start in a new worktree a tenth of a second after Git has made it, and a command can have the lock of
// the manifest for much longer. So the first files come without the lock, in the order in which the agents ask for
// them, and nothing changes that a command can change at the same moment. The next Render writes down whose they are.
func TestBeginOnlyMakesTheFilesOfTheWorktree(t *testing.T) {
	w := withNewWorktree(t)
	questions := countQuestions(t)
	before, receipts := filesOf(t, w.root), filesOf(t, w.state)
	if !CanBegin(w.m, "web-app", w.folder) {
		t.Fatal("a new worktree needs its files")
	}
	var order []string
	note := func() error {
		for _, v := range here(w.folder) {
			if !slices.Contains(order, v) {
				order = append(order, v)
			}
		}
		return nil
	}
	begun := w.begin(note)
	_ = note()
	if want := []string{"codex", "claude", "opencode", "agy"}; begun == nil || !slices.Equal(order, want) {
		t.Fatalf("the files came in the order %v, want %v", order, want)
	}
	if !maps.Equal(filesOf(t, w.root), before) || !maps.Equal(filesOf(t, w.state), receipts) {
		t.Error("it changed something outside of the worktree")
	}
	if CanBegin(w.m, "web-app", w.folder) || w.begin(nil) != nil {
		t.Error("the files are there, and it wants to begin again")
	}
	files := filesOf(t, w.folder)
	rep := w.render(Options{New: []string{w.folder}, Begun: []*Begun{begun}})
	if n := len(slices.DeleteFunc(rep.Actions, func(a Action) bool { return !a.changed() })); n != 5 {
		t.Errorf("the report tells about %d new files, want 5", n)
	}
	if !maps.Equal(filesOf(t, w.folder), files) || len(w.receipts(w.folder)) != 5 {
		t.Errorf("the next Render has to know the files, but the receipts have only %v", w.receipts(w.folder))
	}
	if n := questions(w.folder); n != 2 {
		t.Errorf("%d questions to Git about the worktree, want 2", n)
	}
	w.change(func(repo *manifest.RepoConfig) { repo.Servers = nil })
	w.render(Options{})
	for path, text := range filesOf(t, w.folder) {
		if strings.Contains(text, "playwright") {
			t.Errorf("a server that is off stayed in %s", path)
		}
	}
}

// Git empties a worktree folder by folder. At one that gets a file in the meantime it gives up, and then the rest of
// the checkout stays for good. So a folder comes only when its files are ready.
func TestBeginMakesNoFolderWithoutItsFiles(t *testing.T) {
	w := withNewWorktree(t)
	begun := w.begin(func() error {
		for _, v := range Agents {
			for _, file := range agentFiles[v] {
				top, _, _ := strings.Cut(file, "/")
				_, came := os.Lstat(filepath.Join(w.folder, top))
				if _, err := os.Stat(filepath.Join(w.folder, file)); came == nil && err != nil {
					t.Errorf("%s is there, and %s is not", top, file)
				}
			}
		}
		return nil
	})
	if begun == nil || len(here(w.folder)) != 4 {
		t.Errorf("only %v have their files", here(w.folder))
	}
}

// Git can also take a file away right before it gets its name.
func TestBeginLeavesNoEmptyFolder(t *testing.T) {
	w := withNewWorktree(t)
	begun := w.begin(func() error {
		ready, err := filepath.Glob(filepath.Join(w.folder, ".mcpscope-*.tmp"))
		for _, path := range ready {
			err = errors.Join(err, os.Remove(path))
		}
		return err
	})
	if entries, err := os.ReadDir(w.folder); begun != nil || err != nil || len(entries) != 2 { // .git and README.md
		t.Errorf("the worktree is not as Git made it: %v, %v", entries, err)
	}
}

// Everything that is not simple waits for the lock.
func TestWhatBeginLeavesToRender(t *testing.T) {
	all := []string{"claude", "codex", "agy", "opencode"}
	exclude := func(w *newWorktree) string { return filepath.Join(w.root, ".git", "info", "exclude") }
	for name, tc := range map[string]struct {
		before func(w *newWorktree) error
		want   []string // the agents that get their files all the same
	}{
		"nothing": {func(*newWorktree) error { return nil }, all},
		"somebody still makes the worktree": {func(w *newWorktree) error {
			return os.Remove(filepath.Join(w.root, ".git", "worktrees", "new", "index"))
		}, nil},
		"somebody removes the worktree": {func(w *newWorktree) error { return os.Remove(filepath.Join(w.folder, ".git")) }, nil},
		"the repository leaves out its worktrees": {func(w *newWorktree) error {
			w.change(func(repo *manifest.RepoConfig) { repo.Worktrees = "none" })
			return nil
		}, nil},
		"the worktree is connected on its own": {func(w *newWorktree) error {
			w.m.Repos["new"] = manifest.RepoConfig{Path: w.folder, Vendors: all}
			return nil
		}, nil},
		"a command is about to disconnect the repository": {func(w *newWorktree) error {
			return errors.Join(os.Remove(filepath.Join(w.root, ".mcp.json")), os.Remove(filepath.Join(w.root, ".codex", "config.toml")))
		}, []string{"agy", "opencode"}},
		"Git would see the file": {func(w *newWorktree) error {
			raw, err := os.ReadFile(exclude(w))
			return errors.Join(err, os.WriteFile(exclude(w), []byte(strings.ReplaceAll(string(raw), "/.codex/config.toml\n", "")), 0o644))
		}, []string{"claude", "agy", "opencode"}},
		"a folder is a link": {func(w *newWorktree) error { return os.Symlink(t.TempDir(), filepath.Join(w.folder, ".codex")) }, []string{"claude", "agy", "opencode"}},
		"Claude Code can need its own settings": {func(w *newWorktree) error {
			w.change(func(repo *manifest.RepoConfig) { repo.ClaudeLocalFallback = true })
			return nil
		}, []string{"codex", "agy", "opencode"}},
		"there is no key":         {func(w *newWorktree) error { return os.Remove(manifest.LocalTokenPath(w.state)) }, nil},
		"the main folder is gone": {func(w *newWorktree) error { return os.Rename(w.root, w.root+"-gone") }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			w := withNewWorktree(t)
			if err := tc.before(w); err != nil {
				t.Fatal(err)
			}
			if begun := w.begin(nil); (begun != nil) != (len(tc.want) > 0) || !slices.Equal(here(w.folder), tc.want) {
				t.Errorf("files of %v, want %v", here(w.folder), tc.want)
			}
		})
	}
}

// A command can write a file at any moment before Begin does it, and that one can have newer settings.
func TestBeginDoesNotChangeAFileThatIsThere(t *testing.T) {
	const text = `{"mcpServers":{"linear":{"command":"linear-mcp"}}}` + "\n"
	w := withNewWorktree(t)
	for at := 1; ; at++ {
		path := filepath.Join(w.folder, ".mcp.json")
		asked, put := 0, false
		begun := w.begin(func() error {
			_, there := os.Stat(path)
			if asked++; asked == at && there != nil {
				put = true
				w.owner(path, text)
			}
			return nil
		})
		if asked < at {
			break
		}
		if raw, _ := os.ReadFile(path); put && string(raw) != text {
			t.Errorf("at question %d: the file of the command is now\n%s", at, raw)
		}
		if left, _ := filepath.Glob(filepath.Join(w.folder, ".mcpscope-*")); len(left) > 0 {
			t.Errorf("at question %d: %v stayed", at, left)
		}
		rep := w.render(Options{Begun: []*Begun{begun}})
		if len(here(w.folder)) != 4 {
			t.Errorf("at question %d: only %v have their files", at, here(w.folder))
		}
		if n := len(slices.DeleteFunc(rep.Actions, func(a Action) bool { return a.Path != path || !a.changed() })); n != 1 {
			t.Errorf("at question %d: the report tells %d times that the file is new", at, n)
		}
		w.folder = fmt.Sprintf("%s-%d", w.root, at)
		runGit(t, w.root, "worktree", "add", "--detach", w.folder)
	}
}

// The other way round, the files can come at any moment while a command writes them. It must not fail.
func TestRenderGoesOnBesideBegin(t *testing.T) {
	w := withNewWorktree(t)
	for at := 1; ; at++ {
		asked, begun := 0, []*Begun{}
		w.render(Options{
			New: []string{w.folder},
			Stopped: func() error {
				if asked++; asked == at {
					begun = append(begun, w.begin(nil))
				}
				return nil
			},
			EachFolder: func(dir string, write func() ([]Action, error)) error {
				if dir == w.root {
					return nil
				}
				_, err := write()
				return err
			},
		})
		if asked < at {
			break
		}
		if got := here(w.folder); len(got) != 4 {
			t.Errorf("at question %d: only the files of %v", at, got)
		}
		begun = slices.DeleteFunc(begun, func(b *Begun) bool { return b == nil })
		if rep := w.render(Options{CheckOnly: true, Begun: begun}); rep.Drifted {
			t.Errorf("at question %d: there is still something to write: %+v", at, rep.Actions)
		}
		w.folder = fmt.Sprintf("%s-%d", w.root, at)
		runGit(t, w.root, "worktree", "add", "--detach", w.folder)
	}
}

// Somebody can move a worktree that misses a file. Then only the receipts of its old name tell what MCPScope wrote into
// the others, and Render looks for them in a folder that it does not know yet.
func TestBeginLeavesAMovedWorktreeToRender(t *testing.T) {
	w := withNewWorktree(t)
	w.render(Options{})
	was := w.folder
	w.folder += "-moved"
	runGit(t, w.root, "worktree", "move", was, w.folder)
	if err := os.Remove(filepath.Join(w.folder, ".mcp.json")); err != nil {
		t.Fatal(err)
	}
	begun := w.begin(nil)
	if begun != nil {
		t.Error("it wrote into a folder that somebody moved")
	}
	w.render(Options{New: []string{w.folder}})
	if now, old := w.receipts(w.folder), w.receipts(was); len(now) != 5 || len(old) > 0 || len(here(w.folder)) != 4 {
		t.Errorf("files of %v, receipts %v, and those of the old name %v", here(w.folder), now, old)
	}
}

// Somebody empties the worktree right after its first files came. A file that comes back then is in the way.
func TestFirstFilesDoNotComeBack(t *testing.T) {
	w := withNewWorktree(t)
	begun := w.begin(nil)
	if err := os.Remove(filepath.Join(w.folder, ".mcp.json")); err != nil {
		t.Fatal(err)
	}
	w.render(Options{New: []string{w.folder}, Begun: []*Begun{begun}})
	if slices.Contains(here(w.folder), "claude") {
		t.Error("the file came back")
	}
	if w.render(Options{}); !slices.Contains(here(w.folder), "claude") {
		t.Error("nobody removed the worktree, but the file is still missing")
	}
}

// Git empties a worktree before it forgets it. When a file of MCPScope comes at that moment, Git gives up in the
// middle: the folder stays, with the access token in it, and no new worktree fits there.
func TestTakesBackWhatGitLeft(t *testing.T) {
	for name, tc := range map[string]struct {
		leave func(w *newWorktree) error // what is there besides the files of MCPScope
		stays []string
	}{
		"nothing else":    {func(w *newWorktree) error { return os.RemoveAll(filepath.Join(w.folder, ".git")) }, nil},
		"the file of Git": {func(w *newWorktree) error { return nil }, []string{".git"}},
		"a file of the checkout": {func(w *newWorktree) error {
			w.owner(filepath.Join(w.folder, "src", "a.txt"), "a")
			return os.RemoveAll(filepath.Join(w.folder, ".git"))
		}, []string{"src"}},
		"a server of the owner too": {func(w *newWorktree) error {
			return errors.Join(os.RemoveAll(filepath.Join(w.folder, ".git")), addServer(filepath.Join(w.folder, ".mcp.json")))
		}, []string{".mcp.json"}},
	} {
		for _, when := range []string{"before the receipts name them", "after that"} {
			for _, place := range []string{"beside the repository", "in the repository"} {
				t.Run(name+", "+when+", "+place, func(t *testing.T) {
					w := withNewWorktree(t)
					if place == "in the repository" {
						w.folder = filepath.Join(w.root, ".worktrees", "inside")
						runGit(t, w.root, "worktree", "add", "--detach", w.folder)
					}
					begun := []*Begun{w.begin(nil)}
					if when == "after that" {
						w.render(Options{Begun: begun})
						begun = nil
					}
					entries, err := os.ReadDir(w.folder)
					if err != nil {
						t.Fatal(err)
					}
					for _, e := range entries {
						if !strings.HasPrefix(e.Name(), ".") {
							err = errors.Join(err, os.RemoveAll(filepath.Join(w.folder, e.Name())))
						}
					}
					if err := errors.Join(err, tc.leave(w), os.RemoveAll(filepath.Join(w.root, ".git", "worktrees", filepath.Base(w.folder)))); err != nil {
						t.Fatal(err)
					}
					if when == "after that" {
						if rep := w.render(Options{CheckOnly: true}); !rep.Drifted {
							t.Error("the check does not see the files")
						}
					}
					w.render(Options{New: []string{w.folder}, Begun: begun})
					var left []string
					entries, err = os.ReadDir(w.folder)
					for _, e := range entries {
						left = append(left, e.Name())
					}
					if !slices.Equal(left, tc.stays) || (len(tc.stays) == 0) != os.IsNotExist(err) {
						t.Errorf("%v stayed (%v), want %v", left, err, tc.stays)
					}
					if files := w.receipts(w.folder); len(files) > 0 {
						t.Errorf("the receipts still name %v", files)
					}
				})
			}
		}
	}
}

// Git can take the second of two files of an agent away right before it gets its name. The first one does not stay then.
func TestTakesBackTheFirstOfTwoFiles(t *testing.T) {
	w := withNewWorktree(t)
	begun := w.begin(func() error {
		ready, err := filepath.Glob(filepath.Join(w.folder, ".mcpscope-*.tmp"))
		for _, path := range ready {
			if raw, _ := os.ReadFile(path); strings.Contains(string(raw), pluginNote) {
				err = errors.Join(err, os.Remove(path))
			}
		}
		return err
	})
	for _, path := range []string{filepath.Join(w.folder, "README.md"), filepath.Join(w.folder, ".git"), filepath.Join(w.root, ".git", "worktrees", "new")} {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
	if len(here(w.folder)) != 4 {
		t.Fatalf("only the files of %v came", here(w.folder))
	}
	w.render(Options{Begun: []*Begun{begun}})
	if entries, err := os.ReadDir(w.folder); !os.IsNotExist(err) {
		t.Errorf("%v stayed (%v)", entries, err)
	}
}

func addServer(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strings.Replace(string(raw), `"mcpServers": {`, `"mcpServers": {"linear": {"command": "linear-mcp"},`, 1)), 0o600)
}

// The folder of a repository can be away for some time, such as with a drive. Its worktrees keep their files.
func TestKeepsTheFilesWhileTheRepositoryIsAway(t *testing.T) {
	w := withNewWorktree(t)
	begun := w.begin(nil)
	before := filesOf(t, w.folder)
	if err := os.Rename(w.root, w.root+"-away"); err != nil {
		t.Fatal(err)
	}
	for _, opts := range []Options{{Begun: []*Begun{begun}}, {}} {
		if w.render(opts); !maps.Equal(filesOf(t, w.folder), before) || len(w.receipts(w.folder)) != 5 {
			t.Fatalf("only %v have their files, and there are receipts for %v", here(w.folder), w.receipts(w.folder))
		}
	}
}

// The folder of a removed worktree can hold another repository by now.
func TestLeavesAnotherRepositoryAlone(t *testing.T) {
	w := withNewWorktree(t)
	w.render(Options{Begun: []*Begun{w.begin(nil)}})
	runGit(t, w.root, "worktree", "remove", "--force", w.folder)
	runGit(t, w.root, "init", "-q", w.folder)
	path := filepath.Join(w.folder, ".mcp.json")
	w.owner(path, "{}")
	if w.render(Options{}); len(here(w.folder)) != 1 {
		t.Errorf("the other repository has files of %v", here(w.folder))
	}
}

// Nobody had the lock when the first files came. A command that has it can take the repository or an agent away, and it
// does not know them.
func TestTakesBackWhatNobodyWantsAnyMore(t *testing.T) {
	t.Run("an agent", func(t *testing.T) {
		w := withNewWorktree(t)
		begun := w.begin(nil)
		w.change(func(repo *manifest.RepoConfig) { repo.Vendors = []string{"claude", "agy"} })
		w.render(Options{New: []string{w.folder}, Begun: []*Begun{begun}})
		if got := here(w.folder); !slices.Equal(got, []string{"claude", "agy"}) || len(w.receipts(w.folder)) != 3 {
			t.Errorf("files of %v, and receipts for %v", got, w.receipts(w.folder))
		}
	})
	t.Run("the repository", func(t *testing.T) {
		w := withNewWorktree(t)
		begun := w.begin(nil)
		if err := begun.TakeBack(nil); err != nil {
			t.Fatal(err)
		}
		if entries, err := os.ReadDir(w.folder); err != nil || len(entries) != 2 { // .git and README.md
			t.Errorf("the worktree is not as Git made it: %v, %v", entries, err)
		}
	})
}

// closed makes a folder read only until open is called. Nobody can stop root that way.
func closed(t *testing.T, folder string, mode os.FileMode) (open func()) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root can write everywhere")
	}
	open = func() {
		if err := os.Chmod(folder, 0o755); err != nil && !os.IsNotExist(err) {
			t.Error(err)
		}
	}
	t.Cleanup(open)
	if err := os.Chmod(folder, mode); err != nil {
		t.Fatal(err)
	}
	return open
}

// What cannot go away now has to go later, so TakeBack must not say that it is done.
func TestTakesBackTheRestLater(t *testing.T) {
	for name, tc := range map[string]struct {
		folder string // the one that nobody can write to
		mode   os.FileMode
		left   []string
	}{
		"the folder of one agent": {".codex", 0o500, []string{"codex"}},
		"the worktree":            {".", 0o500, []string{"claude"}},
		"nobody can look inside":  {".", 0, Agents},
	} {
		t.Run(name, func(t *testing.T) {
			w := withNewWorktree(t)
			begun := w.begin(nil)
			open := closed(t, filepath.Join(w.folder, tc.folder), tc.mode)
			for range 2 {
				err := begun.TakeBack(nil)
				if err == nil || !strings.HasPrefix(err.Error(), "MCPScope cannot take its config files out of "+Tilde(w.folder)+": ") || !strings.HasSuffix(err.Error(), ": permission denied") {
					t.Fatal(err)
				}
			}
			if open(); !slices.Equal(here(w.folder), tc.left) {
				t.Errorf("the files of %v are left, want %v", here(w.folder), tc.left)
			}
			if err := begun.TakeBack(nil); err != nil || len(here(w.folder)) > 0 {
				t.Errorf("then those of %v are left, %v", here(w.folder), err)
			}
		})
	}
	t.Run("a file that MCPScope cannot edit", func(t *testing.T) {
		w := withNewWorktree(t)
		begun, path := w.begin(nil), filepath.Join(w.folder, OpenCodeConfigRel)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		w.owner(path, string(raw)+`"http://127.0.0.1:8787/mcp/r/web-app/s/notion"`)
		if err := begun.TakeBack(nil); !errors.Is(err, ErrRefused) || !slices.Equal(here(w.folder), []string{"opencode"}) {
			t.Errorf("the files of %v are left, %v", here(w.folder), err)
		}
	})
}

// In the meantime somebody else can look after the files.
func TestWhoseTheFirstFilesAre(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(w *newWorktree, m *manifest.Manifest) error
		ours   bool
	}{
		"nobody":               {func(*newWorktree, *manifest.Manifest) error { return nil }, true},
		"the worktree is gone": {func(w *newWorktree, _ *manifest.Manifest) error { return os.RemoveAll(w.folder) }, false},
		"the repository has a new name": {func(w *newWorktree, m *manifest.Manifest) error {
			m.Repos["docs-site"] = w.m.Repos["web-app"]
			return nil
		}, false},
		"the worktree has the old name": {func(w *newWorktree, m *manifest.Manifest) error {
			m.Repos["web-app"] = manifest.RepoConfig{Path: w.folder, Vendors: []string{"claude"}}
			return nil
		}, false},
		"another repository": {func(w *newWorktree, m *manifest.Manifest) error {
			m.Repos["web-app"] = manifest.RepoConfig{Path: filepath.Dir(w.root), Vendors: []string{"claude"}}
			return nil
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			w := withNewWorktree(t)
			begun, now := w.begin(nil), *w.m
			now.Repos = map[string]manifest.RepoConfig{}
			if err := tc.change(w, &now); err != nil {
				t.Fatal(err)
			}
			if got := begun.Ours(&now); got != tc.ours {
				t.Errorf("ours: %v", got)
			}
		})
	}
}

// A folder that Git gave up can be read only. It held up all others, and nobody heard of it.
func TestAStuckFolderHoldsUpNoOther(t *testing.T) {
	w := withNewWorktree(t)
	folders := []string{w.folder}
	for _, name := range []string{"a", "z"} { // before and after it
		folders = append(folders, filepath.Join(filepath.Dir(w.root), name))
		runGit(t, w.root, "worktree", "add", "--detach", folders[len(folders)-1])
	}
	w.render(Options{})
	for _, folder := range folders {
		for _, path := range []string{filepath.Join(folder, "README.md"), filepath.Join(folder, ".git"), filepath.Join(w.root, ".git", "worktrees", filepath.Base(folder))} {
			if err := os.RemoveAll(path); err != nil {
				t.Fatal(err)
			}
		}
	}
	open := closed(t, w.folder, 0o500)
	rep := w.render(Options{})
	if err := rep.Stuck[w.folder]; len(rep.Stuck) != 1 || err == nil || !strings.HasSuffix(err.Error(), ": permission denied") {
		t.Errorf("stuck: %v", rep.Stuck)
	}
	if !slices.ContainsFunc(rep.Actions, func(a Action) bool {
		return strings.HasPrefix(a.Path, w.folder+"/") && a.Status == "kept" && a.Detail != ""
	}) {
		t.Errorf("the report does not tell it: %+v", rep.Actions)
	}
	if got := here(w.folder); !slices.Equal(got, []string{"claude"}) || len(w.receipts(w.folder)) != 1 {
		t.Errorf("the files of %v are left, and receipts for %v", got, w.receipts(w.folder))
	}
	for _, folder := range folders[1:] {
		if _, err := os.Stat(folder); !os.IsNotExist(err) {
			t.Errorf("%s is still there", folder)
		}
	}
	open()
	if rep := w.render(Options{}); len(rep.Stuck) > 0 || len(here(w.folder)) > 0 {
		t.Errorf("the files of %v are left: %v", here(w.folder), rep.Stuck)
	}
}
