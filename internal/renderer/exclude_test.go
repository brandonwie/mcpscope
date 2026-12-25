package renderer

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// The exclude file belongs to the user: other people of a shared folder can have the right to write it.
func TestExcludeFileKeepsItsPermissions(t *testing.T) {
	repo := t.TempDir()
	initGitRepo(t, repo)
	path := filepath.Join(repo, ".git", "info", "exclude")
	if err := os.WriteFile(path, []byte("*.log\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o664); err != nil { // the umask of this computer must not matter
		t.Fatal(err)
	}
	check := func(when, text string) {
		t.Helper()
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o664 {
			t.Errorf("%s: %v %v", when, fi.Mode(), err)
		}
		if raw, err := os.ReadFile(path); err != nil || string(raw) != text {
			t.Errorf("%s: %q %v", when, raw, err)
		}
	}
	opts := Options{StateDir: t.TempDir()}
	if err := opts.AddExcludeLines(path, "/.mcp.json"); err != nil {
		t.Fatal(err)
	}
	check("after a line came", "*.log\n.mcpscope-*.tmp\n/.mcp.json\n")
	if _, err := opts.DropExcludeLines(&manifest.Manifest{}, path, repo, []string{"/.mcp.json", TempLine}); err != nil {
		t.Fatal(err)
	}
	check("after the line went", "*.log\n")
}

// The folders of a repository share the hiding lines. A connected one needs none for a file that Git shares there,
// because MCPScope does not write it. Another folder can have a file of its owner in that place.
func TestALineForASharedFileGoes(t *testing.T) {
	for name, text := range map[string]string{".mcp.json": "{}", ".gitignore": "!.mcp.json\n"} { // Git has the file, or a rule shows it
		r := newSharedRepo(t)
		worktree := filepath.Join(r.home, "web-app-login")
		runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", worktree)
		r.must(os.WriteFile(filepath.Join(worktree, name), []byte(text), 0o644))
		runGit(t, worktree, "add", name)
		m := &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"login": {Path: worktree, Vendors: []string{"claude", "codex"}, Worktrees: "none"}}}
		path, _, err := ExcludeFile(r.dir, "claude")
		r.must(err)
		opts, lines := Options{StateDir: t.TempDir()}, []string{"/.mcp.json", "/.codex/config.toml", "/.opencode/opencode.json", TempLine}
		r.must(opts.AddExcludeLines(path, lines...))
		left, err := opts.DropExcludeLines(m, path, r.dir, lines)
		r.must(err)
		if now := linesIn(path, lines); len(left) != 0 || !slices.Equal(now, []string{"/.codex/config.toml", TempLine}) {
			t.Errorf("with %s: left %v, and in the file: %v", name, left, now)
		}
	}
}

// The agents can go one by one. After the last one, nothing of MCPScope is left there, so it remembers nothing.
func TestTheRecordsGoWithTheLastAgent(t *testing.T) {
	r := newSharedRepo(t)
	before := r.files()
	r.render(Options{})
	for n, v := range Agents {
		if r.record() == "" {
			t.Fatalf("no records before %s", v)
		}
		m := r.changed(func(_ *manifest.Manifest, repo *manifest.RepoConfig) { repo.Vendors = Agents[n:] })
		_, err := CleanAgents(m, "web-app", []string{v}, Options{})
		r.must(err)
	}
	if text := r.record(); text != "" {
		t.Errorf("still there: %s", text)
	}
	r.same("after the last agent", r.files(), before)
}
