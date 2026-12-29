package gitrepo

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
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

	// A worktree that has no checkout yet must not borrow the main index.
	if hasIndex(at("empty")) || IndexState(at("empty")) != "" || !hasIndex(at("full")) {
		t.Fatal("the presence of the index must be checked in the right worktree")
	}
	before := IndexState(at("full"))
	write("another file", "full", "notes.txt")
	git(at("full"), "add", "--", "notes.txt")
	if after := IndexState(at("full")); before == "" || after == "" || after == before {
		t.Fatal("staging a file must invalidate the worktree's index state")
	}
	if !hasIndex(root) || IndexState(root) != "" || len(IndexFiles(root)) != 0 {
		t.Fatal("unknown Git state must not be mistaken for a checkout in progress")
	}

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

func TestSharedEnclosingRepoAndSubmodule(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	// Outer repo tracks web-app/.mcp.json, while inner web-app is a separate Git repo.
	outer := filepath.Join(root, "outer")
	inner := filepath.Join(outer, "web-app")
	must(t, os.MkdirAll(inner, 0o755))
	gitIn(t, root, "init", "-q", "-b", "main", "outer")
	must(t, os.WriteFile(filepath.Join(inner, ".mcp.json"), []byte("{}\n"), 0o644))
	gitIn(t, outer, "add", "web-app/.mcp.json")
	gitIn(t, outer, "commit", "-q", "-m", "outer tracks inner config")

	gitIn(t, inner, "init", "-q", "-b", "main")
	must(t, os.WriteFile(filepath.Join(inner, "README.md"), []byte("hi\n"), 0o644))
	gitIn(t, inner, "add", "README.md")
	gitIn(t, inner, "commit", "-q", "-m", "inner init")

	if got, err := Shared(inner, ".mcp.json", ".codex/config.toml"); err != nil || !slices.Equal(got, []string{".mcp.json"}) {
		t.Fatalf("enclosing repo tracked file not detected: got %q, %v", got, err)
	}

	// WatchIndex watches the enclosing repository's index by stat, but never treats an enclosing
	// repo's index.lock as a sign that the inner repo's files are changing (Settled/WaitLock ignore it).
	watch := WatchIndex(inner)
	if watch.Changed() {
		t.Fatal("fresh watch reported Changed")
	}
	outerLock := filepath.Join(outer, ".git", "index.lock")
	must(t, os.WriteFile(outerLock, nil, 0o644))
	if watch.Changed() {
		t.Error("WatchIndex falsely triggered on enclosing repo index.lock")
	}
	if got := Settled(inner, 0); got != "" {
		t.Errorf("Settled falsely waited on enclosing repo lock: got %q, want empty", got)
	}
	if got := WaitLock(inner, 0); got != "" {
		t.Errorf("WaitLock falsely waited on enclosing repo lock: got %q, want empty", got)
	}
	must(t, os.Remove(outerLock))
	must(t, os.WriteFile(filepath.Join(outer, "note.txt"), []byte("x\n"), 0o644))
	gitIn(t, outer, "add", "note.txt")
	if !watch.Changed() {
		t.Error("WatchIndex did not detect enclosing repo index change")
	}

	// A real submodule (160000 gitlink in outer) must not mark inner untracked files as shared,
	// both when outer has an index and when outer is an indexless checkout.
	src := filepath.Join(root, "sub-src")
	must(t, os.MkdirAll(src, 0o755))
	gitIn(t, src, "init", "-q", "-b", "main")
	must(t, os.WriteFile(filepath.Join(src, "README.md"), []byte("sub\n"), 0o644))
	gitIn(t, src, "add", "README.md")
	gitIn(t, src, "commit", "-q", "-m", "sub init")

	parent := filepath.Join(root, "parent")
	must(t, os.MkdirAll(parent, 0o755))
	gitIn(t, parent, "init", "-q", "-b", "main")
	gitIn(t, parent, "-c", "protocol.file.allow=always", "submodule", "-q", "add", src, "sub")
	gitIn(t, parent, "commit", "-q", "-m", "add submodule")

	sub := filepath.Join(parent, "sub")
	if got, err := Shared(sub, ".mcp.json", ".codex/config.toml"); err != nil || len(got) != 0 {
		t.Fatalf("submodule with gitlink falsely marked untracked files shared: %q, %v", got, err)
	}
	// Indexless outer worktree with the same submodule gitlink.
	outerNoIdx := filepath.Join(root, "parent-noidx")
	gitIn(t, parent, "worktree", "add", "-q", "--no-checkout", "-b", "noidx", outerNoIdx)
	subInNoIdx := filepath.Join(outerNoIdx, "sub")
	gitIn(t, root, "clone", "-q", src, subInNoIdx)
	if got, err := Shared(subInNoIdx, ".mcp.json"); err != nil || len(got) != 0 {
		t.Fatalf("indexless outer with gitlink falsely marked submodule file shared: %q, %v", got, err)
	}
}

func TestSharedSplitIndexSparseCheckoutAndCallerEnv(t *testing.T) {
	root := t.TempDir()
	// Split index + WatchIndex
	split := filepath.Join(root, "split")
	must(t, os.MkdirAll(split, 0o755))
	gitIn(t, split, "init", "-q", "-b", "main")
	must(t, os.WriteFile(filepath.Join(split, "README.md"), []byte("a\n"), 0o644))
	gitIn(t, split, "add", "README.md")
	gitIn(t, split, "commit", "-q", "-m", "init")
	gitIn(t, split, "update-index", "--split-index")
	watch := WatchIndex(split)
	must(t, os.WriteFile(filepath.Join(split, ".mcp.json"), []byte("{}\n"), 0o644))
	gitIn(t, split, "add", ".mcp.json")
	if !watch.Changed() {
		t.Error("WatchIndex did not detect staging in split-index repo")
	}
	if got, err := Shared(split, ".mcp.json"); err != nil || !slices.Equal(got, []string{".mcp.json"}) {
		t.Fatalf("split-index Shared failed: %q, %v", got, err)
	}

	// Caller env overrides (GIT_DIR, GIT_INDEX_FILE, GIT_WORK_TREE, GIT_LITERAL_PATHSPECS, GIT_CEILING_DIRECTORIES)
	t.Run("caller env ignored", func(t *testing.T) {
		t.Setenv("GIT_DIR", filepath.Join(root, "elsewhere"))
		t.Setenv("GIT_INDEX_FILE", filepath.Join(root, "empty-index"))
		t.Setenv("GIT_WORK_TREE", filepath.Join(root, "other-wt"))
		t.Setenv("GIT_LITERAL_PATHSPECS", "1")
		t.Setenv("GIT_CEILING_DIRECTORIES", root)
		if got, err := Shared(split, ".mcp.json"); err != nil || !slices.Equal(got, []string{".mcp.json"}) {
			t.Fatalf("Shared failed under caller git env: %q, %v", got, err)
		}
	})

	// Sparse checkout: tracked .mcp.json outside sparse cone (skip-worktree, absent from disk)
	for _, mode := range []string{"--cone", "--no-cone"} {
		t.Run("sparse "+mode, func(t *testing.T) {
			sparse := filepath.Join(root, "sparse-"+mode)
			must(t, os.MkdirAll(filepath.Join(sparse, "app"), 0o755))
			gitIn(t, sparse, "init", "-q", "-b", "main")
			must(t, os.WriteFile(filepath.Join(sparse, "app", "a.txt"), []byte("a\n"), 0o644))
			must(t, os.WriteFile(filepath.Join(sparse, ".codex-dir-placeholder"), []byte("x\n"), 0o644))
			must(t, os.MkdirAll(filepath.Join(sparse, ".codex"), 0o755))
			must(t, os.WriteFile(filepath.Join(sparse, ".codex", "config.toml"), []byte("model = \"x\"\n"), 0o644))
			must(t, os.WriteFile(filepath.Join(sparse, ".mcp.json"), []byte("{}\n"), 0o644))
			gitIn(t, sparse, "add", ".")
			gitIn(t, sparse, "commit", "-q", "-m", "init")
			gitIn(t, sparse, "sparse-checkout", "init", mode)
			gitIn(t, sparse, "sparse-checkout", "set", "app")
			if got, err := Shared(sparse, ".codex/config.toml"); err != nil || !slices.Equal(got, []string{".codex/config.toml"}) {
				t.Fatalf("sparse %s missed tracked .codex/config.toml: %q, %v", mode, got, err)
			}
		})
	}
}

func TestIndexWatchDetectsSameSecondSameSizeChange(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "same-sec")
	must(t, os.MkdirAll(repo, 0o755))
	gitIn(t, repo, "init", "-q", "-b", "main")
	must(t, os.WriteFile(filepath.Join(repo, "aaaa.txt"), []byte("1234\n"), 0o644))
	gitIn(t, repo, "add", "aaaa.txt")
	gitIn(t, repo, "commit", "-q", "-m", "init")

	// First stage aaaa.txt over cccc.txt so both snapshots have identical index layout (no TREE cache),
	// then replace aaaa.txt with bbbb.txt (same filename length -> exact same byte size) and overwrite
	// the index file in place with the original mtime (same inode, same size, same mtime, different checksum).
	gitIn(t, repo, "rm", "-q", "aaaa.txt")
	must(t, os.WriteFile(filepath.Join(repo, "cccc.txt"), []byte("1234\n"), 0o644))
	gitIn(t, repo, "add", "cccc.txt")
	idx := IndexFile(repo)
	beforeData, err := os.ReadFile(idx)
	must(t, err)
	fiBefore, err := os.Stat(idx)
	must(t, err)
	watch := WatchIndex(repo)

	gitIn(t, repo, "rm", "-q", "-f", "cccc.txt")
	must(t, os.WriteFile(filepath.Join(repo, "bbbb.txt"), []byte("5678\n"), 0o644))
	gitIn(t, repo, "add", "bbbb.txt")
	afterData, err := os.ReadFile(idx)
	must(t, err)
	if len(afterData) != len(beforeData) {
		t.Fatalf("expected identical index size, got %d vs %d", len(afterData), len(beforeData))
	}
	// Restore beforeData in place to preserve inode, then overwrite in place with afterData + original mtime.
	must(t, os.WriteFile(idx, afterData, 0o644))
	must(t, os.Chtimes(idx, fiBefore.ModTime(), fiBefore.ModTime()))
	if !watch.Changed() {
		t.Fatalf("WatchIndex missed same-mtime same-size index change (len=%d)", len(afterData))
	}

	// Same-mtime same-size HEAD switch on an indexless worktree.
	noidx := filepath.Join(root, "noidx")
	gitIn(t, repo, "branch", "br-a")
	gitIn(t, repo, "branch", "br-b")
	gitIn(t, repo, "worktree", "add", "-q", "--no-checkout", noidx, "br-a")
	head := filepath.Join(gitDir(noidx), "HEAD")
	hBefore, err := os.Stat(head)
	must(t, err)
	wNoIdx := WatchIndex(noidx)
	must(t, os.WriteFile(head, []byte("ref: refs/heads/br-b\n"), 0o644))
	must(t, os.Chtimes(head, hBefore.ModTime(), hBefore.ModTime()))
	if !wNoIdx.Changed() {
		t.Fatal("WatchIndex missed same-mtime same-size HEAD change on indexless worktree")
	}
}

func TestEnclosingBorrowedAndUnreadableGit(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)

	// Ancestor has a Borrowed .git pointing at an unrelated sibling repo.
	// Inner repo is valid and untracked by that sibling repo -> must succeed.
	// If the borrowed repo DOES track inner's file -> must detect it.
	home := filepath.Join(root, "home")
	other := filepath.Join(root, "other-repo")
	inner := filepath.Join(home, "web-app")
	must(t, os.MkdirAll(inner, 0o755))
	must(t, os.MkdirAll(other, 0o755))
	gitIn(t, other, "init", "-q", "-b", "main")
	must(t, os.WriteFile(filepath.Join(other, "README.md"), []byte("other\n"), 0o644))
	gitIn(t, other, "add", "README.md")
	gitIn(t, other, "commit", "-q", "-m", "other init")
	must(t, os.WriteFile(filepath.Join(home, ".git"), []byte("gitdir: "+filepath.Join(other, ".git")+"\n"), 0o644))

	gitIn(t, inner, "init", "-q", "-b", "main")
	must(t, os.WriteFile(filepath.Join(inner, "README.md"), []byte("web\n"), 0o644))
	gitIn(t, inner, "add", "README.md")
	gitIn(t, inner, "commit", "-q", "-m", "inner init")

	if got, err := Shared(inner, ".mcp.json"); err != nil || len(got) != 0 {
		t.Fatalf("borrowed ancestor that does not track inner file should succeed: got %q, err=%v", got, err)
	}
	if w := WatchIndex(inner); w.Changed() {
		t.Fatal("fresh WatchIndex under borrowed ancestor reported Changed")
	}
	// If the borrowed repo actually tracks web-app/.mcp.json, Shared must report it.
	must(t, os.MkdirAll(filepath.Join(other, "web-app"), 0o755))
	must(t, os.WriteFile(filepath.Join(other, "web-app", ".mcp.json"), []byte("{}\n"), 0o644))
	gitIn(t, other, "add", "web-app/.mcp.json")
	if got, err := Shared(inner, ".mcp.json"); err != nil || !slices.Equal(got, []string{".mcp.json"}) {
		t.Fatalf("borrowed ancestor tracking web-app/.mcp.json must be detected: got %q, err=%v", got, err)
	}

	// Unreadable enclosing .git/index or .git dir must fail closed and name the enclosing folder.
	if os.Geteuid() != 0 {
		outer := filepath.Join(root, "outer-unreadable")
		nested := filepath.Join(outer, "web-app")
		must(t, os.MkdirAll(nested, 0o755))
		gitIn(t, outer, "init", "-q", "-b", "main")
		must(t, os.WriteFile(filepath.Join(outer, "a.txt"), []byte("a\n"), 0o644))
		gitIn(t, outer, "add", "a.txt")
		gitIn(t, outer, "commit", "-q", "-m", "init")
		gitIn(t, nested, "init", "-q", "-b", "main")
		must(t, os.WriteFile(filepath.Join(nested, "b.txt"), []byte("b\n"), 0o644))
		gitIn(t, nested, "add", "b.txt")
		gitIn(t, nested, "commit", "-q", "-m", "init")

		outerIdx := filepath.Join(outer, ".git", "index")
		must(t, os.Chmod(outerIdx, 0o000))
		t.Cleanup(func() { _ = os.Chmod(outerIdx, 0o644) })
		_, err := Shared(nested, ".mcp.json")
		if err == nil || !strings.Contains(err.Error(), outer) {
			t.Fatalf("unreadable enclosing index must fail naming %q, got: %v", outer, err)
		}
		must(t, os.Chmod(outerIdx, 0o644))

		outerGit := filepath.Join(outer, ".git")
		must(t, os.Chmod(outerGit, 0o000))
		t.Cleanup(func() { _ = os.Chmod(outerGit, 0o755) })
		_, err = Shared(nested, ".mcp.json")
		if err == nil || !strings.Contains(err.Error(), outer) {
			t.Fatalf("unreadable enclosing .git dir must fail naming %q, got: %v", outer, err)
		}
	}
}
