package status

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/brandonwie/mcpscope/internal/daemon"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
	"github.com/brandonwie/mcpscope/internal/testenv"
)

func init() { daemon.Dial = testenv.Dial }

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func gitRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
}

func TestWorktrees(t *testing.T) {
	t.Setenv("GIT_DEFAULT_REF_FORMAT", "files") // a newer git may default to reftable
	base := realPath(t.TempDir())
	at := func(name string) string { return filepath.Join(base, name) }
	gitRepo(t, at("web-app"))
	git(t, at("web-app"), "worktree", "add", "-q", "-b", "feature/login", at("login"))
	git(t, at("web-app"), "worktree", "add", "-q", "--detach", at("review"))
	git(t, at("web-app"), "worktree", "add", "-q", "-b", "gone", at("gone"))
	git(t, base, "clone", "-q", "--bare", at("web-app"), at("bare/.git"))
	git(t, at("bare/.git"), "worktree", "add", "-q", at("bare/main"), "main")
	git(t, at("bare/.git"), "worktree", "add", "-q", "-b", "fix", at("bare/fix"))
	git(t, base, "clone", "-q", "--no-checkout", at("web-app"), at("empty")) // without an index
	git(t, at("empty"), "worktree", "add", "-q", "-b", "fix", at("empty-fix"))
	for _, err := range []error{
		os.RemoveAll(at("gone")), // without `git worktree prune`
		os.Symlink(at("web-app"), at("link")),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	login, review := Worktree{Path: at("login"), Branch: "feature/login"}, Worktree{Path: at("review"), Branch: "detached"}
	check := func(name, root string, want ...Worktree) {
		t.Helper()
		got := worktrees(root)
		if got == nil {
			t.Errorf("%s: the list is null in JSON, want []", name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
	check("main folder", at("web-app"), login, review)
	check("through a symlink", at("link"), login, review)
	check("a linked worktree lists the main folder, not itself", at("login"), review, Worktree{Path: at("web-app"), Branch: "main"})
	check("a bare repo has no main folder", at("bare/main"), Worktree{Path: at("bare/fix"), Branch: "fix"})
	check("a folder inside a repo is not a Git root", at("web-app/docs"))
	check("a missing folder", at("nowhere"))

	// The status must name the folders that MCPScope really keeps up to date.
	roots := []string{at("web-app"), at("login"), at("empty-fix")}
	if _, err := os.Stat(at("LOGIN")); err == nil { // the disk takes this for the same name, and so do the settings
		check("with other letters", at("LOGIN"), review, Worktree{Path: at("web-app"), Branch: "main"})
		roots = append(roots, at("LOGIN"), at("WEB-APP"))
	}
	for _, root := range roots {
		var paths []string
		for _, wt := range worktrees(root) {
			paths = append(paths, wt.Path)
		}
		if want := scanner.LinkedWorktrees(root); !slices.Equal(paths, want) {
			t.Errorf("%s: got %v, but git lists %v", root, paths, want)
		}
	}

	// `git worktree add --relative-paths` writes paths relative to each file.
	for file, path := range map[string]string{
		at("web-app/.git/worktrees/login/gitdir"): "../../../../login/.git\n",
		at("login/.git"): "gitdir: ../web-app/.git/worktrees/login\n",
	} {
		if err := os.WriteFile(file, []byte(path), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	check("relative path to a worktree", at("web-app"), login, review)
	check("relative path to the main repo", at("login"), review, Worktree{Path: at("web-app"), Branch: "main"})

	// In a repo with the reftable format, git writes this instead of the branch.
	if err := os.WriteFile(at("web-app/.git/worktrees/login/HEAD"), []byte("ref: refs/heads/.invalid\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	check("branch that git hides", at("web-app"), Worktree{Path: at("login"), Branch: ""}, review)
}

func TestWorktreeScopes(t *testing.T) {
	dir := realPath(t.TempDir())
	root, one, two := filepath.Join(dir, "web"), filepath.Join(dir, "one"), filepath.Join(dir, "two")
	gitRepo(t, root)
	git(t, root, "worktree", "add", "-q", "-b", "one", one)
	git(t, root, "worktree", "add", "-q", "-b", "two", two)
	m := &manifest.Manifest{Repos: map[string]manifest.RepoConfig{
		"web": {Path: root, Vendors: []string{"codex"}},
		"fix": {Path: two, Vendors: []string{"claude"}, Worktrees: "none"},
	}}
	check := func(shared string) {
		t.Helper()
		s := Snapshot{Repos: []Repo{
			{Slug: "web", AbsPath: root, Worktrees: worktrees(root)},
			{Slug: "fix", AbsPath: two, Worktrees: worktrees(two)},
		}}
		s.setWorktreeScopes(m)
		if s.Repos[0].WorktreeOf != "" || s.Repos[1].WorktreeOf != shared {
			t.Fatalf("expected only fix to inherit %q on disconnect, got %+v", shared, s.Repos)
		}
		want := map[string]string{root: "web", one: shared, two: "fix"}
		for _, row := range s.Repos {
			if len(row.Worktrees) != 2 {
				t.Fatalf("%s: missing worktrees: %+v", row.Slug, row.Worktrees)
			}
			for _, wt := range row.Worktrees {
				if wt.Scope != want[wt.Path] {
					t.Errorf("%s: %s belongs to %q, want %q", row.Slug, wt.Path, wt.Scope, want[wt.Path])
				}
			}
		}
	}
	check("web")
	m.Repos["web"] = manifest.RepoConfig{Path: root, Vendors: []string{"codex"}, Worktrees: "none"}
	check("")
}
