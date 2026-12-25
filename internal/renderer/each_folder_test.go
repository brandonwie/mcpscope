package renderer

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// repoWithServer makes a Git repository that is connected with one local server for two agents.
func repoWithServer(t *testing.T) (root string, m *manifest.Manifest) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root = filepath.Join(dir, "web-app")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, root)
	return root, &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		Broker:        manifest.DefaultBroker(),
		Servers:       map[string]manifest.ServerConfig{"playwright": {Transport: "stdio", Command: "playwright-mcp", StdioMode: "direct"}},
		Repos: map[string]manifest.RepoConfig{"web-app": {
			Path: root, Vendors: []string{"opencode", "claude"}, Servers: map[string]manifest.ServerToggle{"playwright": {Enabled: true}},
		}},
	}
}

// The service writes the files of many worktrees, and it stops between two of them when a command
// waits. The next Render has to know every file that is there, or it takes it for the file of
// another tool.
func TestEachFolder(t *testing.T) {
	state := t.TempDir()
	root, m := repoWithServer(t)
	folders := []string{root}
	for _, name := range []string{"a", "b", "c"} {
		folder := filepath.Join(filepath.Dir(root), name)
		folders = append(folders, folder)
		runGit(t, root, "worktree", "add", "--detach", folder)
	}
	if err := os.WriteFile(filepath.Join(folders[1], ".opencode"), nil, 0o600); err != nil { // so this folder is refused
		t.Fatal(err)
	}
	render := func(each func(dir string, write func() ([]Action, error)) error) (*Report, error) {
		return Render(m, Options{StateDir: state, EnsureExclude: true, EachFolder: each})
	}
	hasFiles := func() (list []bool) {
		for _, folder := range folders {
			_, err := os.Stat(filepath.Join(folder, ".mcp.json"))
			list = append(list, err == nil)
		}
		return list
	}

	var seen []string
	done := map[string][]Action{}
	if _, err := render(func(dir string, write func() ([]Action, error)) error {
		switch seen = append(seen, dir); len(seen) {
		case 1:
			return nil
		case 4: // If the program ended here, the next one would find these receipts.
			var receipts map[string]receipt
			raw, err := os.ReadFile(filepath.Join(manifest.ReceiptsDir(state), "web-app.json"))
			if err := errors.Join(err, json.Unmarshal(raw, &receipts)); err != nil {
				t.Fatal(err)
			}
			for _, file := range []string{folders[1] + "/.mcp.json", folders[2] + "/.mcp.json", folders[2] + "/.opencode/opencode.json"} {
				if receipts[file].SHA == "" {
					t.Errorf("no receipt for %s", file)
				}
			}
			return fs.SkipAll
		}
		actions, err := write()
		done[dir] = actions
		return err
	}); err != nil {
		t.Fatalf("a stop is no error: %v", err)
	}
	if !slices.Equal(seen, folders) {
		t.Fatalf("folders %v, want %v", seen, folders)
	}
	if got := hasFiles(); !slices.Equal(got, []bool{false, true, true, false}) {
		t.Fatalf("folders with files: %v", got)
	}
	if a := done[folders[1]]; len(a) != 2 || a[0].Status != "refused_foreign" || a[1].Status != "updated" {
		t.Fatalf("actions in the refused folder: %+v", a)
	}
	if a := done[folders[2]]; len(a) != 2 || a[0].Status != "updated" || a[1].Status != "updated" {
		t.Fatalf("actions in the other folder: %+v", a)
	}

	stop := errors.New("stop")
	if _, err := render(func(string, func() ([]Action, error)) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("the error of the caller got lost: %v", err)
	}
	if err := os.Remove(filepath.Join(folders[1], ".opencode")); err != nil {
		t.Fatal(err)
	}
	if rep, err := render(nil); err != nil || rep.Refused {
		t.Fatalf("a render of all folders: %+v, %v", rep, err)
	}
	if got := hasFiles(); slices.Contains(got, false) {
		t.Fatalf("folders with files: %v", got)
	}
}

// filesOf returns the files of a repository that MCPScope can change, without its temporary ones.
func filesOf(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	if err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || strings.HasSuffix(path, ".tmp") || strings.Contains(path, "/.git/") && e.Name() != "exclude" {
			return err
		}
		raw, err := os.ReadFile(path)
		files[path] = string(raw)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return files
}

// The service stops in the middle when it ends, or when a folder gets lost. Nothing may change after
// that, because a command can have removed the repository. And a later Render has to go on from there,
// whatever was written.
func TestStopAtEachStep(t *testing.T) {
	state := t.TempDir()
	root, m := repoWithServer(t)
	ours := []string{
		filepath.Join(root, ".mcp.json"), filepath.Join(root, OpenCodeConfigRel), filepath.Join(root, ".opencode"),
		filepath.Join(root, ".git", "info", "exclude"), filepath.Join(manifest.ReceiptsDir(state), "web-app.json"),
	}
	render := func(command string, stopped func() error) (*Report, error) {
		m.Servers["playwright"] = manifest.ServerConfig{Transport: "stdio", Command: command, StdioMode: "direct"}
		return Render(m, Options{StateDir: state, EnsureExclude: true, Stopped: stopped})
	}
	complete := func(files map[string]string) bool {
		return strings.Contains(files[ours[0]], "playwright-mcp") && strings.Contains(files[ours[1]], "playwright-mcp")
	}
	for _, start := range []string{"no files", "files with other settings"} {
		for _, stop := range []error{errors.New("stop"), ErrGivenUp} {
			look := func() map[string]string {
				files := filesOf(t, root)
				if stop == ErrGivenUp { // Then the receipts must not change either.
					maps.Copy(files, filesOf(t, state))
				}
				return files
			}
			steps, refused := 0, 0
			for stops := true; stops; steps++ {
				for _, path := range ours {
					if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
						t.Fatal(err)
					}
				}
				if start != "no files" {
					if _, err := render("an-older-one", nil); err != nil {
						t.Fatal(err)
					}
				}
				asked, late := 0, 0
				var then map[string]string
				_, err := render("playwright-mcp", func() error {
					for _, file := range ours[:2] {
						ready, _ := filepath.Glob(filepath.Join(filepath.Dir(file), ".mcpscope-*.tmp"))
						late += len(ready)
					}
					if asked++; asked <= steps {
						return nil
					}
					if then == nil {
						then = look()
					}
					return stop
				})
				files := look()
				if stops = then != nil; stops && !maps.Equal(files, then) {
					t.Fatalf("%s, %v at step %d: then came these files: %v, want %v", start, stop, steps, files, then)
				}
				if err == nil && !complete(files) || err != nil && !errors.Is(err, stop) { // After the last file a stop is no error.
					t.Fatalf("%s, %v at step %d: %v, and these files: %v", start, stop, steps, err, files)
				}
				if !stops && late != 2 { // A drive can hold up everything before that.
					t.Fatalf("%s: %d questions when a new file was ready to take its place, want 2", start, late)
				}
				switch rep, err := render("playwright-mcp", nil); {
				case err != nil:
					t.Fatalf("%s, after %v at step %d: %v", start, stop, steps, err)
				case rep.Refused && stop == ErrGivenUp:
					refused++
				case rep.Refused || !complete(filesOf(t, root)):
					t.Fatalf("%s, after %v at step %d: %+v, and these files: %v", start, stop, steps, rep, filesOf(t, root))
				}
			}
			if steps < 8 {
				t.Fatalf("%s, %v: only %d steps", start, stop, steps)
			}
			if refused > 2 { // Only the step between a file and its receipt can do that.
				t.Errorf("%s: a later Render is refused after a stop at %d of %d steps", start, refused, steps)
			}
		}
	}
}

// Old versions made a link, and behind it are also servers of the user. As soon as the link is gone,
// the file that has them all has to come.
func TestStopBehindAnOldLink(t *testing.T) {
	root, m := repoWithServer(t)
	link, old := filepath.Join(root, ".mcp.json"), filepath.Join(root, ".local", "mcpscope")
	if err := errors.Join(
		os.MkdirAll(old, 0o700),
		os.WriteFile(filepath.Join(old, "claude.mcp.json"), []byte(`{"_comment":"mcpscope-generated: old","mcpServers":{"linear":{"command":"linear-mcp"}}}`), 0o600),
		os.WriteFile(filepath.Join(old, "claude.passthrough.json"), []byte(`{"linear":{"command":"linear-mcp"}}`), 0o600),
		os.Symlink(filepath.Join(old, "claude.mcp.json"), link),
	); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stop")
	repo := m.Repos["web-app"]
	repo.Vendors = []string{"claude", "opencode"}
	m.Repos["web-app"] = repo
	_, err := Render(m, Options{StateDir: t.TempDir(), EnsureExclude: true, Stopped: func() error {
		if fi, err := os.Lstat(link); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		return stop
	}})
	if !errors.Is(err, stop) {
		t.Fatalf("the second agent got its file after the stop: %v", err)
	}
	files := filesOf(t, root)
	if text := files[link]; !strings.Contains(text, "linear-mcp") || !strings.Contains(text, "playwright-mcp") {
		t.Fatalf("the link is gone, and in its place is %q", text)
	}
	if text, ok := files[filepath.Join(root, OpenCodeConfigRel)]; ok {
		t.Fatalf("after the stop came %q", text)
	}
}
