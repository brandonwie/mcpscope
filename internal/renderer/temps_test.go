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

// left makes what commands leave that end in the middle of a write: files, and folders of a restore. Some are
// beside the settings of an agent for all work, the hiding lines, the receipts and the settings of MCPScope.
func (r *sharedRepo) left(repos ...string) (paths []string) {
	r.t.Helper()
	state := manifest.DefaultStateDir()
	places := []string{r.home, filepath.Join(r.home, ".codex"), filepath.Join(r.home, ".gemini", "config"), filepath.Join(r.dir, ".git", "info"), state, manifest.ReceiptsDir(state)}
	for _, dir := range repos {
		for _, place := range []string{"", ".codex", ".opencode", ".agents/plugins", pluginDir} {
			places = append(places, filepath.Join(dir, place))
		}
	}
	for _, place := range places {
		file, folder := filepath.Join(place, ".mcpscope-17.tmp"), filepath.Join(place, ".mcpscope-bk-4.tmp")
		r.must(os.MkdirAll(filepath.Join(folder, ".codex"), 0o755))
		r.must(os.WriteFile(file, []byte("Bearer 1"), 0o600))
		r.must(os.WriteFile(filepath.Join(folder, ".codex", "config.toml"), []byte("Bearer 1"), 0o600))
		paths = append(paths, file, folder)
	}
	slices.Sort(paths)
	return paths
}

// A command that ends in the middle of a write leaves a file with the access token in it. Git saw these files, and
// they went away only with another write in the same folder, more than an hour later.
func TestWhatAStoppedCommandLeaves(t *testing.T) {
	r := newSharedRepo(t)
	worktree := filepath.Join(r.home, "web-app-login")
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", worktree)
	mine := []string{".mcpscope-notes.tmp", "docs/.mcpscope-1.tmp"} // another name, and another folder
	for _, rel := range mine {
		r.write(rel, "mine")
	}
	before, shown := r.files(), 0
	_, err := Render(r.m, Options{EnsureExclude: true, Stopped: func() error {
		for _, dir := range []string{r.dir, worktree} {
			if files := r.shown(dir); len(files) > 0 {
				t.Errorf("Git sees the access token in %v", files)
			}
		}
		if temps, _ := filepath.Glob(filepath.Join(r.dir, ".mcpscope-[0-9]*.tmp")); len(temps) > 0 {
			shown++
		}
		return nil
	}})
	if err != nil || shown == 0 {
		t.Fatalf("no question while a new file was complete: %v", err)
	}

	for _, step := range []struct {
		status string
		run    func() (*Report, error)
	}{
		{"drift", func() (*Report, error) { return Render(r.m, Options{CheckOnly: true}) }},
		{"removed", func() (*Report, error) { return Render(r.m, Options{EnsureExclude: true}) }},
		{"removed", func() (*Report, error) { return CleanRepo(r.m, "web-app") }},
	} {
		left := r.left(r.dir, worktree)
		if files := append(r.shown(r.dir), r.shown(worktree)...); len(files) > 0 {
			t.Errorf("Git sees the access token in %v", files)
		}
		rep, err := step.run()
		r.must(err)
		var told []string
		for _, a := range rep.Actions {
			if a.Vendor == "all" && a.Status == step.status && strings.Contains(a.Detail, "stopped") {
				told = append(told, a.Path)
			}
		}
		if slices.Sort(told); !slices.Equal(told, left) {
			t.Errorf("%s: it tells %v, want %v", step.status, told, left)
		}
		for _, path := range left {
			if _, err := os.Lstat(path); os.IsNotExist(err) != (step.status == "removed") {
				t.Errorf("%s: %s: %v", step.status, path, err)
			}
			r.must(os.RemoveAll(path))
		}
	}
	r.same("after the clean", r.files(), before)
	for _, rel := range mine {
		r.read(rel)
	}
}

// When such a file cannot go away, it has to stay hidden from Git, and the report names it.
func TestALeftoverThatCannotGoAway(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can remove everything")
	}
	r := newSharedRepo(t)
	repo := r.m.Repos["web-app"]
	repo.Vendors = []string{"claude"}
	r.m.Repos["web-app"] = repo
	r.render(Options{})
	left := ".agents/plugins/.mcpscope-17.tmp"
	r.write(left, "Bearer 1")
	locked := filepath.Dir(filepath.Join(r.dir, left))
	r.must(os.Chmod(locked, 0o500))
	defer os.Chmod(locked, 0o700)
	rep := r.clean()
	if i := slices.IndexFunc(rep.Actions, func(a Action) bool { return a.Path == filepath.Join(r.dir, left) }); i < 0 || rep.Actions[i].Status != "kept" || !strings.Contains(rep.Actions[i].Detail, "permission denied") {
		t.Errorf("%+v", rep.Actions)
	}
	if files := r.shown(r.dir); len(files) > 0 {
		t.Errorf("Git sees the access token in %v", files)
	}
	r.must(os.Chmod(locked, 0o700))
	r.clean()
	if text := r.read(".git/info/exclude"); strings.Contains(text, "mcpscope") {
		t.Errorf("nothing needs these lines any more: %s", text)
	}
}

// The next write takes away what an older one left beside other files, such as the settings of an agent.
func TestAWriteRemovesOldTemps(t *testing.T) {
	r := newSharedRepo(t)
	dir := filepath.Join(r.home, "web-app[1]") // the brackets are no pattern
	left, other := filepath.Join(dir, ".mcpscope-1.tmp"), filepath.Join(r.home, "web-app1", ".mcpscope-3.tmp")
	mine, path := filepath.Join(dir, ".mcpscope-notes.tmp"), filepath.Join(dir, "settings.json")
	for _, path := range []string{left, other, mine} {
		r.must(os.MkdirAll(filepath.Dir(path), 0o700))
		r.must(os.WriteFile(path, []byte("Bearer 1"), 0o600))
	}
	check := func(when string, there ...string) {
		t.Helper()
		for _, path := range []string{left, other, mine, path} {
			if _, err := os.Lstat(path); os.IsNotExist(err) == slices.Contains(there, path) {
				t.Errorf("%s: %s: %v", when, path, err)
			}
		}
	}
	if err := (Options{}).ReplaceFile(path, []byte("old"), []byte("{}"), 0o600); !errors.Is(err, ErrFileChanged) {
		t.Error(err)
	}
	check("without a write", left, other, mine)
	r.must(Options{}.ReplaceFile(path, nil, []byte("{}"), 0o600))
	check("after a write", other, mine, path)
}

// A restore that puts a whole folder in the place of a link completes it beside the link. When it was stopped, nobody
// looked there for what it left, because the config of the agent is behind the link.
func TestALeftoverBesideALinkGoes(t *testing.T) {
	r := newSharedRepo(t)
	plugins, shared := filepath.Join(r.dir, ".agents", "plugins"), filepath.Join(r.home, "shared")
	left, mine := filepath.Join(plugins, ".mcpscope-bk-4.tmp"), filepath.Join(shared, ".mcpscope-bk-4.tmp")
	r.must(os.RemoveAll(filepath.Join(r.dir, pluginDir)))
	r.must(os.MkdirAll(left, 0o755))
	r.must(os.MkdirAll(mine, 0o755))
	r.must(os.Symlink(shared, filepath.Join(r.dir, pluginDir)))
	RemoveTemps(Options{}, r.dir)
	if _, err := os.Lstat(left); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%v", err)
	}
	if _, err := os.Lstat(mine); err != nil { // that folder belongs to the owner
		t.Error(err)
	}
}

// A folder that cannot go stays as a whole, and nobody ever finds a part of it. When it goes, a read-only folder in it does
// not stay behind either.
func TestAFolderGoesInOneStep(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "b3-repo-mcp")
	file := filepath.Join(folder, "skills", "deploy", "SKILL.md")
	if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, []byte("deploy\n"), 0o644), os.Chmod(filepath.Dir(file), 0o555)); err != nil {
		t.Fatal(err)
	}
	for _, reason := range []error{ErrFileChanged, nil} {
		err := RemoveFolder(folder, func(aside string) error {
			_, gone := os.Lstat(folder)
			text, err := os.ReadFile(filepath.Join(aside, "skills", "deploy", "SKILL.md"))
			if !os.IsNotExist(gone) || err != nil || string(text) != "deploy\n" {
				t.Errorf("%v %v %q", gone, err, text)
			}
			return reason
		})
		if !errors.Is(err, reason) {
			t.Errorf("%v", err)
		}
		left, _ := filepath.Glob(filepath.Join(dir, "*"))
		hidden, _ := filepath.Glob(filepath.Join(dir, ".*"))
		text, _ := os.ReadFile(file)
		if len(hidden) != 0 || (len(left) == 1 && string(text) == "deploy\n") != (reason != nil) {
			t.Errorf("%v: %q %q %q", reason, left, hidden, text)
		}
	}
}

// Another program can write into the plugin of B3 right before it goes, when the backup has it already.
func TestAPluginThatChangesBeforeItGoes(t *testing.T) {
	r := newSharedRepo(t)
	file, texts := b3PluginDir+"/skills/deploy.md", []string{}
	r.write(b3PluginDir+"/plugin.json", `{"name": "b3-repo-mcp"}`)
	r.write(file, "old\n")
	r.render(Options{Takeover: true, Writing: func(w Write, do func() error) error {
		if w.Path == filepath.Join(r.dir, b3PluginDir) {
			if texts = append(texts, r.read(file)); len(texts) == 1 {
				r.write(file, "new\n")
			}
		}
		return do()
	}})
	if _, err := os.Lstat(filepath.Join(r.dir, b3PluginDir)); !os.IsNotExist(err) || !slices.Equal(texts, []string{"old\n", "new\n"}) {
		t.Errorf("%v: a backup could see %q", err, texts)
	}
}

// The error of the system names a folder that nobody knows.
func TestAFolderThatNobodyMayMove(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may write everywhere")
	}
	for _, closed := range []string{".", "b3-repo-mcp"} { // the one around it, and on Linux the folder itself
		dir := t.TempDir()
		folder := filepath.Join(dir, "b3-repo-mcp")
		if err := errors.Join(os.Mkdir(folder, 0o755), os.Chmod(filepath.Join(dir, closed), 0o555)); err != nil {
			t.Fatal(err)
		}
		err := RemoveFolder(folder, func(string) error { return nil })
		if err != nil && !strings.HasPrefix(err.Error(), "cannot change "+folder+": permission denied") || err == nil && closed == "." {
			t.Errorf("%s: %v", closed, err)
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if left := tempsIn(dir); len(left) != 0 {
			t.Errorf("%s: %q", closed, left)
		}
	}
}

// Somebody can also make a new folder there before the old one is back. Then nobody may lose what is in the old one.
func TestAFolderThatCannotComeBackIsKept(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "b3-repo-mcp")
	write := func(text string) error {
		return errors.Join(os.MkdirAll(folder, 0o755), os.WriteFile(filepath.Join(folder, "mine.md"), []byte(text), 0o644))
	}
	if err := write("old\n"); err != nil {
		t.Fatal(err)
	}
	err := RemoveFolder(folder, func(string) error { return errors.Join(ErrFileChanged, write("new\n")) })
	if err == nil {
		t.Fatal("no error")
	}
	for _, path := range tempsIn(dir) {
		t.Errorf("the next command removes %s", path)
	}
	kept, _ := filepath.Glob(filepath.Join(dir, TempLine, "b3-repo-mcp", "mine.md"))
	if len(kept) != 1 || !strings.Contains(err.Error(), filepath.Dir(filepath.Dir(kept[0]))) {
		t.Fatalf("%v: %q", err, kept)
	}
	for path, want := range map[string]string{filepath.Join(folder, "mine.md"): "new\n", kept[0]: "old\n"} {
		if text, _ := os.ReadFile(path); string(text) != want {
			t.Errorf("%s: %q", path, text)
		}
	}
}
