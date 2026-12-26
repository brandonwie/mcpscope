package status

import (
	"encoding/json"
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
	login := Worktree{Path: at("login"), Branch: "feature/login"}
	review := Worktree{Path: at("review"), Branch: "detached"}
	main := Worktree{Path: at("web-app"), Branch: "main"}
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
	check("a linked worktree lists the main folder, not itself", at("login"), review, main)
	check("a bare repo has no main folder", at("bare/main"), Worktree{Path: at("bare/fix"), Branch: "fix"})
	check("a folder inside a repo is not a Git root", at("web-app/docs"))
	check("a missing folder", at("nowhere"))

	// The status must name the folders that MCPScope really keeps up to date.
	roots := []string{at("web-app"), at("login"), at("empty-fix")}
	if _, err := os.Stat(at("LOGIN")); err == nil { // the disk takes this for the same name, and so do the settings
		check("with other letters", at("LOGIN"), review, main)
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
	check("relative path to the main repo", at("login"), review, main)

	// In a repo with the reftable format, git writes this instead of the branch.
	if err := os.WriteFile(at("web-app/.git/worktrees/login/HEAD"), []byte("ref: refs/heads/.invalid\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	check("branch that git hides", at("web-app"), Worktree{Path: at("login")}, review)
}

func TestWorktreeOwners(t *testing.T) {
	m := &manifest.Manifest{Repos: map[string]manifest.RepoConfig{}}
	home, path := fixture(t, m)
	t.Setenv("MCPSCOPE_MANIFEST", path)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	at := func(name string) string { return filepath.Join(realPath(home), name) }
	gitRepo(t, at("web"))
	for _, name := range []string{"fix", "review"} {
		git(t, at("web"), "worktree", "add", "-q", "-b", name, at(name))
	}
	if err := os.Symlink(at("fix"), at("alias")); err != nil {
		t.Fatal(err)
	}

	// The separate checkout sorts first. Its siblings still belong to the main
	// entry, even when seen from the separate checkout.
	main := manifest.RepoConfig{Path: "$HOME/web", Vendors: []string{"claude"}}
	fix := manifest.RepoConfig{Path: "$HOME/alias", Vendors: []string{"codex"}}
	m.Repos["fix-only"] = fix
	check := func(want map[string]string) {
		t.Helper()
		var s Snapshot
		s.addRepos(m)
		if len(s.Repos) != len(m.Repos) {
			t.Fatalf("got %d repositories, want %d", len(s.Repos), len(m.Repos))
		}
		for _, repo := range s.Repos {
			if len(repo.Worktrees) != 2 {
				t.Fatalf("%s: want two other checkouts, got %v", repo.Slug, repo.Worktrees)
			}
			for _, tree := range repo.Worktrees {
				raw, err := json.Marshal(tree)
				if err != nil {
					t.Fatal(err)
				}
				var fields map[string]string
				if err := json.Unmarshal(raw, &fields); err != nil {
					t.Fatal(err)
				}
				got, present := fields["owner"]
				owner := want[filepath.Base(tree.Path)]
				if got != owner || present != (owner != "") {
					t.Errorf("%s: got %s, want owner %q", repo.Slug, raw, owner)
				}
			}
		}
	}
	check(nil) // a connected linked checkout owns neither its main nor its sibling
	m.Repos["site"] = main
	check(map[string]string{"web": "site", "review": "site", "fix": "fix-only"})
	main.Worktrees = "none"
	m.Repos["site"] = main
	check(map[string]string{"web": "site", "fix": "fix-only"})
	fix.Vendors = nil
	m.Repos["fix-only"] = fix
	check(map[string]string{"web": "site"})
}
