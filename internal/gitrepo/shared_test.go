package gitrepo

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestShared(t *testing.T) {
	root := t.TempDir()
	at := func(parts ...string) string { return filepath.Join(append([]string{root}, parts...)...) }
	git := func(dir string, args ...string) {
		t.Helper()
		full := append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)
		if out, err := exec.Command("git", full...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(text string, parts ...string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(at(parts...)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at(parts...), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(root, "init", "-q", "web-app")
	write("{}", "web-app", ".mcp.json")
	write("x", "web-app", ".agents", "skills", "review.md")
	write("x", "web-app", "[a]*.json")
	if err := os.Symlink("agent", at("web-app", ".codex")); err != nil {
		t.Fatal(err)
	}
	git(at("web-app"), "add", ".")
	git(at("web-app"), "commit", "-q", "-m", "first")
	git(at("web-app"), "worktree", "add", "-q", "-b", "full", at("full"))
	// Without a checkout there is never an index, as in the middle of a slow checkout.
	git(at("web-app"), "worktree", "add", "-q", "--no-checkout", "-b", "empty", at("empty"))
	git(root, "init", "-q", "new")
	git(root, "init", "-q", "other")

	for _, tc := range []struct {
		name  string
		dir   string
		paths []string
		want  []string
	}{
		{"a file", at("full"), []string{".mcp.json"}, []string{".mcp.json"}},
		{"a file, no index yet", at("empty"), []string{".mcp.json"}, []string{".mcp.json"}},
		{"nothing", at("full"), []string{".opencode/opencode.json"}, nil},
		{"nothing, no index yet", at("empty"), []string{".opencode/opencode.json"}, nil},
		{"below a folder", at("full"), []string{".agents"}, []string{".agents/skills/review.md"}},
		{"below a folder, no index yet", at("empty"), []string{".agents"}, []string{".agents/skills/review.md"}},
		{"another file in the same folder, no index yet", at("empty"), []string{".agents/plugins/mine/plugin.json"}, nil},
		{"a link", at("full"), []string{".codex"}, []string{".codex"}},
		{"a link that will stand in the place of the folder, no index yet", at("empty"), []string{".codex/config.toml"}, []string{".codex"}},
		{"several, no index yet", at("empty"), []string{".codex/config.toml", ".mcp.json", "missing"}, []string{".codex", ".mcp.json"}},
		{"a name with a pattern in it, no index yet", at("empty"), []string{"[a]*.json"}, []string{"[a]*.json"}},
		{"a repository without a commit", at("new"), []string{".mcp.json"}, nil},
	} {
		if got, err := Shared(tc.dir, tc.paths...); err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, %v, want %q", tc.name, got, err, tc.want)
		}
	}

	t.Run("a HEAD that names nothing yet", func(t *testing.T) {
		head := filepath.Join(gitDir(at("empty")), "HEAD")
		before, err := os.ReadFile(head)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(head, []byte("0000000000000000000000000000000000000000\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := Shared(at("empty"), ".mcp.json"); err == nil {
			t.Errorf("got %q without an error", got)
		}
		if err := os.WriteFile(head, before, 0o644); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("no repository", func(t *testing.T) {
		if got, err := Shared(root, ".mcp.json"); err == nil {
			t.Errorf("got %q without an error", got)
		}
	})

	t.Run("started from a hook of another repository", func(t *testing.T) {
		t.Setenv("GIT_DIR", at("other", ".git"))
		t.Setenv("GIT_WORK_TREE", at("other"))
		t.Setenv("GIT_INDEX_FILE", at("other", ".git", "index"))
		if got, err := Shared(at("full"), ".mcp.json"); err != nil || len(got) != 1 {
			t.Errorf("got %q, %v", got, err)
		}
	})
}

// Most Mac disks take .MCP.json and .mcp.json for the same file, and Git compares every letter. So MCPScope wrote its
// access token into a file that Git shares under the other name.
func TestSharedWithOtherLetters(t *testing.T) {
	root := t.TempDir()
	repo, making := filepath.Join(root, "web-app"), filepath.Join(root, "making")
	write := func(rel string) {
		t.Helper()
		must(t, os.MkdirAll(filepath.Dir(filepath.Join(repo, rel)), 0o755))
		must(t, os.WriteFile(filepath.Join(repo, rel), []byte("{}"), 0o644))
	}
	gitIn(t, root, "init", "-q", "web-app")
	for _, rel := range []string{".MCP.json", ".Codex/Config.toml", ".Agents/plugins/mcpscope-repo/Plugin.json", "docs/.OpenCode/opencode.json", "Guides/.mcp.json", "caf\u00e9/.mcp.json", "Men\u00fc/.mcp.json", "[A]*.json"} {
		write(rel)
	}
	must(t, os.Symlink("settings", filepath.Join(repo, ".OpenCode")))
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "update-index", "--add", "--cacheinfo", "100644,9e26dfeeb6e641a33dae4961196235bdb965b21b,.agents/mine.md") // from Linux
	gitIn(t, repo, "commit", "-q", "-m", "first")
	gitIn(t, repo, "worktree", "add", "-q", "--no-checkout", "-b", "making", making)
	must(t, os.Remove(filepath.Join(repo, ".MCP.json"))) // Git shares it as long as nobody commits that
	write(".Zed/settings.json")
	must(t, os.Rename(filepath.Join(repo, "Guides"), filepath.Join(repo, "guides"))) // Git on a Mac sees no change
	must(t, os.Rename(filepath.Join(repo, "Men\u00fc"), filepath.Join(repo, "menu\u0308")))
	for _, dir := range []string{"docs", "guides", "caf\u00e9", "menu\u0308"} {
		must(t, os.Mkdir(filepath.Join(making, dir), 0o755))
	}

	_, err := os.Stat(filepath.Join(root, "WEB-APP"))
	folds := err == nil
	for _, tc := range []struct{ below, path, want string }{
		{"", ".mcp.json", ".mcp.json"},
		{"", ".codex/config.toml", ".codex/config.toml"},
		{"", ".codex", ".codex/Config.toml"},
		{"", ".agents/plugins/mcpscope-repo", ".agents/plugins/mcpscope-repo/Plugin.json"},
		{"", ".opencode/opencode.json", ".opencode"},
		{"docs", ".opencode/opencode.json", ".opencode/opencode.json"},
		{"guides", ".mcp.json", ".mcp.json"},
		{"menu\u0308", ".mcp.json", ".mcp.json"},
		{"", "[a]*.json", "[a]*.json"},
	} {
		for _, dir := range []string{repo, making} {
			var want []string
			if folds && (dir == making || tc.want != ".opencode") { // with an index, Git names no link above a path
				want = []string{tc.want}
			}
			if got, err := Shared(filepath.Join(dir, tc.below), "missing", tc.path); err != nil || !slices.Equal(got, want) {
				t.Errorf("%s in %s: got %q, %v, want %q", tc.path, filepath.Base(dir), got, err, want)
			}
		}
	}
	for _, dir := range []string{repo, making} { // beside a folder .Agents
		if got, err := Shared(dir, ".agents/mine.md"); err != nil || len(got) != 1 {
			t.Errorf("one of two folders in %s: %q, %v", filepath.Base(dir), got, err)
		}
		other := filepath.Join(dir, "cafe\u0301") // on a Mac, Git itself knows both forms of such a letter
		if _, err := os.Stat(other); err != nil {
			continue
		}
		if got, err := Shared(other, ".mcp.json"); err != nil || !slices.Equal(got, []string{".mcp.json"}) {
			t.Errorf("below a folder with an accent in %s: %q, %v", filepath.Base(dir), got, err)
		}
	}
	if got, err := Untracked(repo, ".zed/settings.json"); err != nil || slices.Equal(got, []string{".zed/settings.json"}) != folds {
		t.Errorf("a file that Git sees and does not share: %q, %v", got, err)
	}
	// A program that runs in a hook can get this from Git.
	t.Setenv("GIT_LITERAL_PATHSPECS", "1")
	if got, err := Shared(repo, "[A]*.json"); err != nil || len(got) != 1 {
		t.Errorf("with the setting of another command: %q, %v", got, err)
	}
}

func TestSettled(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	index, lock := filepath.Join(root, ".git", "index"), filepath.Join(root, ".git", "index.lock")
	touch := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	touch(lock)
	if got := Settled(root, time.Minute); got != "" { // it must not wait for a first checkout
		t.Errorf("without an index: %q", got)
	}
	touch(index)
	if got := Settled(root, 0); got == "" {
		t.Error("the lock was not seen")
	}
	time.AfterFunc(50*time.Millisecond, func() { _ = os.Remove(lock) })
	if got := Settled(root, 10*time.Second); got != "" {
		t.Errorf("after the end of the command: %q", got)
	}
	if got := Settled(filepath.Dir(root), time.Minute); got != "" {
		t.Errorf("outside of Git: %q", got)
	}
}
