package gitrepo

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/brandonwie/mcpscope/internal/testenv"
)

func TestLocate(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := func(parts ...string) string { return filepath.Join(append([]string{root}, parts...)...) }
	git := func(dir string, args ...string) {
		t.Helper()
		full := append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)
		if out, err := exec.Command("git", full...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write(at("web-app", "services", "api", "main.go"), "package main\n")
	git(at("web-app"), "init", "-q")
	git(at("web-app"), "add", ".")
	git(at("web-app"), "commit", "-q", "-m", "first")
	git(at("web-app"), "worktree", "add", "-q", "-b", "fix", at("web-app-fix"))
	git(at("web-app"), "worktree", "add", "-q", "-b", "inner", at("web-app", ".worktrees", "inner"))
	// A submodule has a .git file too, but it is a repository of its own.
	write(at("web-app", "vendor", "lib", ".git"), "gitdir: ../../.git/modules/lib\n")
	write(at("web-app", ".git", "modules", "lib", "HEAD"), "ref: refs/heads/main\n")
	write(at("web-app", ".git", "modules", "lib", "config"), "[core]\n\tworktree = ../../../vendor/lib\n")
	// An independent repository nested inside a submodule is subject to
	// both enclosing indexes, including the relative gitdir of the module.
	write(at("web-app", "vendor", "lib", "nested", ".git", "HEAD"), "ref: refs/heads/main\n")
	outer := Enclosing(at("web-app", "vendor", "lib", "nested"))
	if len(outer) != 2 || outer[0].Top != at("web-app", "vendor", "lib") || outer[1].Top != at("web-app") {
		t.Fatalf("expected submodule then parent, got %+v", outer)
	}
	if got := Enclosing(at("web-app")); len(got) != 0 {
		t.Fatalf("unexpected repository around the main checkout: %+v", got)
	}
	git(root, "clone", "-q", "--bare", at("web-app"), at("bare", ".git"))
	git(at("bare"), "worktree", "add", "-q", at("bare", "main-copy"), "fix")
	// The computer went down while it wrote the file with the way to the shared folder.
	git(at("web-app"), "worktree", "add", "-q", "-b", "login", at("web-app-login"))
	write(at("web-app", ".git", "worktrees", "web-app-login", "commondir"), "")
	write(at("notes", "todo.txt"), "x")
	write(at("broken", ".git", "note"), "an empty .git folder is no repository")
	if err := os.Symlink(at("web-app"), at("link")); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, dir, top, main string
	}{
		{"the root", at("web-app"), at("web-app"), at("web-app")},
		{"a folder inside", at("web-app", "services", "api"), at("web-app"), at("web-app")},
		{"through a symlink", at("link", "services"), at("web-app"), at("web-app")},
		{"a linked worktree beside it", at("web-app-fix"), at("web-app-fix"), at("web-app")},
		{"a folder in a linked worktree inside it", at("web-app", ".worktrees", "inner", "services"), at("web-app", ".worktrees", "inner"), at("web-app")},
		{"a submodule", at("web-app", "vendor", "lib"), at("web-app", "vendor", "lib"), at("web-app", "vendor", "lib")},
		{"a linked worktree that Git cannot read", at("web-app-login"), at("web-app-login"), at("web-app")},
		{"a worktree of a bare repository", at("bare", "main-copy"), at("bare", "main-copy"), at("bare", "main-copy")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Locate(tc.dir)
			if err != nil || got.Top != tc.top || got.Main != tc.main {
				t.Fatalf("Locate = %+v, %v\nwant top %s, main %s", got, err, tc.top, tc.main)
			}
		})
	}
	for _, dir := range []string{at("notes"), at("broken")} {
		if got, err := Locate(dir); !errors.Is(err, ErrNotGit) {
			t.Errorf("Locate(%s) = %+v, %v, want ErrNotGit", dir, got, err)
		}
	}
	if _, err := Locate(at("missing")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing folder: %v", err)
	}
}

// A repository without an index was a bare one for MCPScope. But a clone without a checkout has none either, and its
// worktree was connected without the question that MCPScope asks about a worktree. What Git says counts.
func TestABareRepositoryIsWhatGitSays(t *testing.T) {
	const own = "[core]\n\trepositoryformatversion = 0\n"
	for name, tc := range map[string]struct {
		config, worktree string // of the repository, and of its main folder alone
		index, bare      bool
	}{
		"a clone without a checkout":      {config: own + "\tbare = false\n"},
		"no word about it":                {config: own},
		"a bare one":                      {config: own + "\tbare = true\n", bare: true},
		"a bare one that had a checkout":  {config: own + "\tbare = true\n", index: true, bare: true},
		"a checkout, and an old setting":  {config: own + "\tbare = true\n\tbare = false\n", index: true},
		"the main folder alone is bare":   {config: "[core]\n\trepositoryformatversion = 1\n[extensions]\n\tworktreeConfig = true\n", worktree: "[core]\n\tbare = true\n", bare: true},
		"a file that Git does not read":   {config: own, worktree: "[core]\n\tbare = true\n"},
		"written by hand":                 {config: own + "[user] name = t\n[CORE] Bare = \"yes\" # for the worktrees\n", bare: true},
		"a name alone":                    {config: own + "\tbare\n", bare: true},
		"a setting of something else":     {config: own + "[tool \"core\"]\n\tbare = true\n[tool]\n\tbare = true\n"},
		"a comment, and a number instead": {config: own + "\t; bare = true\n\tbare = 0 ; no\n"},
	} {
		t.Run(name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			must(t, err)
			repo, worktree := filepath.Join(root, "web-app"), filepath.Join(root, "web-app-fix")
			gitIn(t, root, "init", "-q", "web-app")
			gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "first")
			gitIn(t, repo, "worktree", "add", "-q", "-b", "fix", worktree)
			must(t, os.WriteFile(filepath.Join(repo, ".git", "config"), []byte(tc.config), 0o644))
			if tc.worktree != "" {
				must(t, os.WriteFile(filepath.Join(repo, ".git", "config.worktree"), []byte(tc.worktree), 0o644))
			}
			if index := filepath.Join(repo, ".git", "index"); tc.index {
				must(t, os.WriteFile(index, nil, 0o644))
			} else if err := os.Remove(index); !errors.Is(err, os.ErrNotExist) {
				must(t, err)
			}

			list, err := Command(repo, "worktree", "list", "--porcelain").Output() // in a worktree, an older Git does not say it
			must(t, err)
			if first, _, _ := strings.Cut(string(list), "\n\n"); strings.HasSuffix(first, "\nbare") != tc.bare {
				t.Fatalf("Git says something else:\n%s", list)
			}
			want := repo
			if tc.bare {
				want = worktree
			}
			if got, err := Locate(worktree); err != nil || got.Main != want {
				t.Errorf("Locate = %+v, %v, want main %s", got, err, want)
			}
		})
	}
}

func TestBareFindsTheRepositoryAroundAFolder(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	gitIn(t, root, "init", "-q", "web-app")
	gitIn(t, root, "init", "-q", "--bare", "bare.git")
	gitIn(t, root, "init", "-q", "--bare", "empty")
	bare := filepath.Join(root, "bare.git")
	for dir, want := range map[string]string{
		"bare.git": bare, "bare.git/refs/heads": bare, "empty": filepath.Join(root, "empty"),
		"web-app": "", "web-app/.git": "", ".": "", "gone": "",
	} {
		if got := Bare(filepath.Join(root, dir)); got != want {
			t.Errorf("%s: %q, want %q", dir, got, want)
		}
	}
}
