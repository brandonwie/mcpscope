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
