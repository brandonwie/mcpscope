package renderer

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func (r *sharedRepo) mode(rel string) os.FileMode {
	r.t.Helper()
	fi, err := os.Stat(filepath.Join(r.dir, rel))
	if err != nil {
		r.t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func (r *sharedRepo) chmod(rel string, mode os.FileMode) {
	r.t.Helper()
	if err := os.Chmod(filepath.Join(r.dir, rel), mode); err != nil {
		r.t.Fatal(err)
	}
}

// shown returns the files with the access token that Git would offer for a commit in a folder.
func (r *sharedRepo) shown(dir string) (files []string) {
	r.t.Helper()
	out, err := exec.Command("git", "-C", dir, "ls-files", "-z", "--others", "--exclude-standard").Output()
	if err != nil {
		r.t.Fatal(err)
	}
	for _, rel := range strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		if raw, _ := os.ReadFile(filepath.Join(dir, rel)); strings.Contains(string(raw), "Bearer ") {
			files = append(files, rel)
		}
	}
	return files
}

// Only the owner may read a file while the access token is in it. After that, the file kept these
// permissions, although other people could read it before.
func TestPermissionsComeBackWithoutTheToken(t *testing.T) {
	r := newSharedRepo(t)
	r.ownFiles()
	for i, rel := range r.configs {
		r.chmod(rel, []os.FileMode{0o644, 0o444, 0o600, 0o664}[i])
	}
	r.render(Options{Takeover: true})
	r.render(Options{Takeover: true}) // the second time, it finds the permissions that it gave itself
	for _, rel := range r.configs {
		if mode := r.mode(rel); mode != 0o600 {
			t.Errorf("others can read the access token in %s: %v", rel, mode)
		}
	}
	r.clean()
	for i, rel := range r.configs {
		if mode := r.mode(rel); mode != []os.FileMode{0o644, 0o444, 0o600, 0o664}[i] {
			t.Errorf("%s has other permissions than before: %v", rel, mode)
		}
	}
}

// An entry that its owner changed stays in the file, and it can still have the access token.
func TestPermissionsStayWithTheToken(t *testing.T) {
	r := newSharedRepo(t)
	r.ownFiles()
	r.render(Options{Takeover: true})
	r.write(".mcp.json", strings.Replace(r.read(".mcp.json"), "http://127.0.0.1:8787/mcp/r/web-app/s/notion", "https://mcp.notion.com/mcp", 1))
	r.chmod(".mcp.json", 0o600)
	r.clean()
	if text := r.read(".mcp.json"); !strings.Contains(text, "Bearer ") || r.mode(".mcp.json") != 0o600 {
		t.Errorf("%v: %s", r.mode(".mcp.json"), text)
	}
}

// An empty file of the owner went away, or it became an empty object.
func TestAnEmptyFileStaysEmpty(t *testing.T) {
	r := newSharedRepo(t)
	for _, rel := range r.configs {
		r.write(rel, "")
	}
	r.render(Options{})
	r.clean()
	for _, rel := range r.configs {
		if text := r.read(rel); text != "" {
			t.Errorf("%s was empty: %q", rel, text)
		}
	}
	if _, err := os.Stat(filepath.Join(r.dir, pluginDir, "plugin.json")); !os.IsNotExist(err) {
		t.Error("the file that MCPScope made is still there", err)
	}
}

// The exclude file can be a link to one with the dotfiles of its owner.
func TestALinkedExcludeFileStaysALink(t *testing.T) {
	r := newSharedRepo(t)
	r.write("../dotfiles/exclude", "*.log\n")
	if err := os.Remove(filepath.Join(r.dir, ".git/info/exclude")); err != nil {
		t.Fatal(err)
	}
	r.link("../../../dotfiles/exclude", ".git/info/exclude")
	r.render(Options{})
	if files := r.shown(r.dir); len(files) > 0 {
		t.Errorf("Git sees the access token in %v", files)
	}
	r.clean()
	if text := r.read("../dotfiles/exclude"); text != "*.log\n" {
		t.Errorf("%q", text)
	}
	if _, err := os.Readlink(filepath.Join(r.dir, ".git/info/exclude")); err != nil {
		t.Error("the link of the owner is gone", err)
	}
}

// A dry run did not name the plugin file that stays for the servers of the owner.
func TestADryRunOfCleaningNamesTheSameFiles(t *testing.T) {
	r := newSharedRepo(t)
	r.ownFiles()
	r.render(Options{Takeover: true})
	if err := os.Remove(filepath.Join(r.dir, ".opencode/opencode.json")); err != nil { // so that a file goes away too
		t.Fatal(err)
	}
	r.render(Options{})
	files := func(how Options) (paths []string) {
		rep, err := CleanAgents(r.m, "web-app", Agents, how)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range rep.Actions {
			path := strings.TrimPrefix(a.Path, r.dir+"/")
			if a.Status == "kept" {
				path += " stays"
			}
			paths = append(paths, path)
		}
		return paths
	}
	plan := files(Options{DryRun: true})
	if done := files(Options{}); !slices.Equal(plan, done) || !slices.Contains(done, pluginDir+"/plugin.json stays") {
		t.Errorf("planned %v, done %v", plan, done)
	}
}

// Claude Code writes its settings all day. The check for that came before the new text was on the
// disk, which takes some milliseconds, and a change in this time was gone.
func TestTheLookAtTheFileComesLast(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	files := func() (names []string) {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			raw, _ := os.ReadFile(filepath.Join(dir, e.Name()))
			names = append(names, string(raw))
		}
		slices.Sort(names)
		return names
	}
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stop")
	err := writeFile(path, []byte("new"), 0o600, false, true, func() error {
		if got := files(); !slices.Equal(got, []string{"new", "old"}) {
			t.Errorf("the new text is not ready yet: %q", got)
		}
		return stop
	})
	if got := files(); !errors.Is(err, stop) || !slices.Equal(got, []string{"old"}) {
		t.Errorf("%q %v", got, err)
	}

	for _, c := range []struct {
		name, read string
		want       error
		text       string
	}{
		{"a file that changed", "older", ErrFileChanged, "old"},
		{"the same file", "old", nil, "new"},
	} {
		if err := (Options{}).ReplaceFile(path, []byte(c.read), []byte("new"), 0o600); !errors.Is(err, c.want) || !slices.Equal(files(), []string{c.text}) {
			t.Errorf("%s: %q %v", c.name, files(), err)
		}
	}
	if err := (Options{}).ReplaceFile(filepath.Join(dir, "other.json"), nil, []byte("made"), 0o600); err != nil {
		t.Error(err)
	}
	if err := (Options{}).ReplaceFile(filepath.Join(dir, "other.json"), nil, []byte("again"), 0o600); !errors.Is(err, ErrFileChanged) {
		t.Errorf("a file that came in between: %v", err)
	}
}

// A file that nobody was to change got new entries without a word. So did one with a second name, such as one that a tool for
// dotfiles made, and the text behind the other name stayed as it was.
func TestAFileThatIsNotLikeOthersIsNamed(t *testing.T) {
	for want, make := range map[string]func(path string) error{
		"": func(string) error { return nil },
		"it was write-protected, and a disconnect makes it so again":                           func(path string) error { return os.Chmod(path, 0o444) },
		"it has another name on the disk too (a hard link), and the text there stays as it is": func(path string) error { return os.Link(path, path+".copy") },
	} {
		r := newSharedRepo(t)
		r.write(".mcp.json", `{"mcpServers": {"postgres-local": `+r.postgres+`}}`)
		path := filepath.Join(r.dir, ".mcp.json")
		r.must(make(path))
		mode := modeOf(path, 0)
		if a := r.about(r.render(Options{}), ".mcp.json"); a.Detail != want {
			t.Errorf("%q, want %q", a.Detail, want)
		}
		if a := r.about(r.render(Options{}), ".mcp.json"); a.Detail != "" {
			t.Errorf("it says it again: %q", a.Detail)
		}
		if r.clean(); modeOf(path, 0) != mode {
			t.Errorf("%q: the file has mode %v, want %v", want, modeOf(path, 0), mode)
		}
	}
}
