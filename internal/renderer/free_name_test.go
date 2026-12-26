package renderer

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// lastMoment lets somebody work right before a file gets its name: MCPScope has just found nothing there, and the new
// text is ready in dir.
func lastMoment(t *testing.T, dir, path string, work func()) (stopped func() error) {
	t.Helper()
	worked, text := false, "playwright-mcp"
	if filepath.Base(path) == "plugin.json" {
		text = pluginNote
	}
	t.Cleanup(func() {
		if !worked {
			t.Errorf("nobody made %s", path)
		}
	})
	return func() error {
		_, err := os.Lstat(path)
		if !worked && err != nil && slices.ContainsFunc(tempsIn(dir), func(file string) bool {
			raw, _ := os.ReadFile(file)
			return strings.Contains(string(raw), text)
		}) {
			worked = true
			work()
		}
		return nil
	}
}

// An editor can save a file of its own right before MCPScope puts a new one there. The rename took its place without a
// word, and the backup did not have it either.
func TestAFileThatComesAtTheLastMomentStays(t *testing.T) {
	servers := `{"mcpServers": {"linear": {"command": "linear-mcp"}}}`
	for file, text := range map[string]string{
		".mcp.json":                          servers,
		".codex/config.toml":                 "[mcp_servers.linear]\ncommand = \"linear-mcp\"\n",
		OpenCodeConfigRel:                    `{"mcp": {"linear": {"command": ["linear-mcp"]}}}`,
		agentFiles["agy"][0]:                 servers,
		agentFiles["agy"][1]:                 `{"name": "linear-mcp"}`,
		".mcp.json, as a link":               "",
		agentFiles["agy"][1] + ", as a link": "",
	} {
		t.Run(file, func(t *testing.T) {
			w := withNewWorktree(t)
			file, link := strings.CutSuffix(file, ", as a link")
			path, nowhere := filepath.Join(w.folder, file), filepath.Join(w.root, "nowhere")
			rep, err := Render(w.m, Options{StateDir: w.state, EnsureExclude: true, Stopped: lastMoment(t, filepath.Dir(path), path, func() {
				if link {
					if err := os.Symlink(nowhere, path); err != nil {
						t.Error(err)
					}
					return
				}
				w.owner(path, text)
			})})
			if err != nil {
				t.Fatal(err)
			}
			if target, _ := os.Readlink(path); link && target != nowhere {
				t.Errorf("the link leads to %q", target)
			}
			raw, _ := os.ReadFile(path)
			if !link && !strings.Contains(string(raw), "linear-mcp") {
				t.Errorf("the text of the owner is gone:\n%s", raw)
			}
			// A file of servers gets those of MCPScope too, and the others are none of its business.
			refused := link || file == agentFiles["agy"][1]
			if rep.Refused != refused || !refused && !strings.Contains(string(raw), "playwright-mcp") {
				t.Errorf("refused is %v, and the file is\n%s\n%v", rep.Refused, raw, rep.RefusedError())
			}
			if got := here(w.folder); !link && len(got) != 4 {
				t.Errorf("only the files of %v came", got)
			}
		})
	}
}

// Such a file can have the same servers as the one that was to come. It belongs to its owner all the same, also when
// MCPScope ends right there.
func TestAFileThatCameFirstHasNoReceipt(t *testing.T) {
	w := withNewWorktree(t)
	path, stop := filepath.Join(w.folder, ".mcp.json"), error(nil)
	const mine = `{"mcpServers": {"playwright": {"command": "playwright-mcp", "args": []}}}`
	came := lastMoment(t, w.folder, path, func() { w.owner(path, mine) })
	_, err := Render(w.m, Options{StateDir: w.state, EnsureExclude: true, Stopped: func() error {
		if stop == nil && came() == nil {
			if _, there := os.Lstat(path); there == nil {
				stop = errors.New("the service stops")
				return nil
			}
		}
		return stop
	}})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if files := w.receipts(w.folder); slices.Contains(files, path) {
		t.Errorf("the receipts name %v", files)
	}
	if _, err := CleanAgents(w.m, "web-app", Agents, Options{StateDir: w.state}); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != mine {
		t.Errorf("the file of the owner is\n%s", raw)
	}
}

// Begin looks once more at the first file of an agent. Antigravity has two.
func TestBeginLeavesASecondFileThatIsThere(t *testing.T) {
	for name, text := range map[string]string{"a file": `{"name": "mine"}`, "an empty file": "", "a link": "nowhere"} {
		for _, then := range []string{"the repository goes", "it stays"} {
			t.Run(name+", "+then, func(t *testing.T) {
				w := withNewWorktree(t)
				config, plugin := filepath.Join(w.folder, agentFiles["agy"][0]), filepath.Join(w.folder, agentFiles["agy"][1])
				same := func(when string) {
					raw, err := os.ReadFile(plugin)
					if target, _ := os.Readlink(plugin); target != "" {
						raw, err = []byte(target), nil
					}
					if err != nil || string(raw) != text {
						t.Errorf("%s: it is %q now, %v", when, raw, err)
					}
				}
				begun := w.begin(lastMoment(t, w.folder, plugin, func() {
					if w.owner(plugin, text); name == "a link" {
						if err := errors.Join(os.Remove(plugin), os.Symlink(text, plugin)); err != nil {
							t.Error(err)
						}
					}
				}))
				if same("after Begin"); len(tempsIn(w.folder)) > 0 {
					t.Errorf("%v stayed", tempsIn(w.folder))
				}
				if then == "the repository goes" {
					if err := begun.TakeBack(nil); err != nil {
						t.Fatal(err)
					}
					if same("after that"); len(here(w.folder)) > 0 {
						t.Errorf("the files of %v stayed", here(w.folder))
					}
					return
				}
				rep, err := Render(w.m, Options{StateDir: w.state, EnsureExclude: true, Begun: []*Begun{begun}})
				if err != nil {
					t.Fatal(err)
				}
				if name == "an empty file" { // that says nothing, so it becomes the one of MCPScope
					if raw, _ := os.ReadFile(plugin); rep.Refused || !marked("agy", plugin, raw) {
						t.Errorf("%q, %v", raw, rep.RefusedError())
					}
					return
				}
				if same("after Render"); !rep.Refused || !strings.Contains(rep.RefusedError().Error(), "plugin.json: ") {
					t.Errorf("%v", rep.RefusedError())
				}
				if _, err := os.Stat(config); err != nil {
					t.Error(err)
				}
			})
		}
	}
}

// Whatever comes to a path in between stays there, and nothing else is left in the folder.
func TestANewFileOnlyComesWhereNothingIs(t *testing.T) {
	for name, comes := range map[string]func(path string) error{
		"nothing":       func(string) error { return nil },
		"a file":        func(path string) error { return os.WriteFile(path, []byte("mine"), 0o644) },
		"an empty file": func(path string) error { return os.WriteFile(path, nil, 0o644) },
		"a link":        func(path string) error { return os.Symlink("nowhere", path) },
		"a folder":      func(path string) error { return os.Mkdir(path, 0o755) },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, ".mcp.json")
			var before os.FileInfo
			err := writeFile(path, []byte("new"), 0o640, true, true, func() error {
				err := comes(path)
				before, _ = os.Lstat(path)
				return err
			})
			now, there := os.Lstat(path)
			if entries, _ := os.ReadDir(dir); len(entries) != 1 || there != nil {
				t.Fatalf("%v, %v", entries, there)
			}
			if before != nil {
				if !errors.Is(err, ErrFileChanged) || !os.SameFile(before, now) || now.Size() != before.Size() {
					t.Errorf("%v: %v is %v now", err, before, now)
				}
				return
			}
			if raw, _ := os.ReadFile(path); err != nil || string(raw) != "new" || now.Mode().Perm() != 0o640 {
				t.Errorf("%q with %v, %v", raw, now.Mode(), err)
			}
		})
	}
}

// Not every file system can give a file two names. No one can do that with a folder, so a folder shows what comes then.
func TestAFileSystemWithoutHardLinks(t *testing.T) {
	dir := t.TempDir()
	tmp, path := filepath.Join(dir, "tmp"), filepath.Join(dir, "name")
	if err := errors.Join(os.Mkdir(tmp, 0o700), os.Symlink("nowhere", path)); err != nil {
		t.Fatal(err)
	}
	if err := publish(tmp, path); !errors.Is(err, ErrFileChanged) {
		t.Errorf("something is there: %v", err)
	}
	if err := errors.Join(os.Remove(path), publish(tmp, path)); err != nil {
		t.Error(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 || entries[0].Name() != "name" {
		t.Errorf("the folder has %v", entries)
	}
}

// A link of the owner that leads nowhere made way for the file that names the plugin.
func TestAPluginFileThatIsALink(t *testing.T) {
	w := withNewWorktree(t)
	plugin := filepath.Join(w.folder, agentFiles["agy"][1])
	if err := errors.Join(os.MkdirAll(filepath.Dir(plugin), 0o755), os.Symlink("nowhere", plugin)); err != nil {
		t.Fatal(err)
	}
	rep, err := Render(w.m, Options{StateDir: w.state, EnsureExclude: true})
	if err != nil || !rep.Refused || !strings.Contains(rep.RefusedError().Error(), "plugin.json: it is not a regular file") {
		t.Errorf("%v, %v", rep.RefusedError(), err)
	}
	if target, _ := os.Readlink(plugin); target != "nowhere" || slices.Contains(here(w.folder), "agy") {
		t.Errorf("the link leads to %q, and there are files of %v", target, here(w.folder))
	}
	w.change(func(repo *manifest.RepoConfig) { repo.Vendors = []string{"claude", "codex", "opencode"} })
	if rep, err := CleanAgents(w.m, "web-app", []string{"agy"}, Options{StateDir: w.state}); err != nil || rep.Refused {
		t.Errorf("%v, %v", rep, err)
	}
}
