package renderer

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// Git writes the index of a new worktree last. A checkout can take long, for example with Git
// LFS, and until its end git ls-files says that the branch shares no file. MCPScope then wrote its
// entries with the access token into the shared .mcp.json.
func TestSlowCheckoutKeepsSharedFiles(t *testing.T) {
	t.Setenv("MCPSCOPE_STATE_DIR", t.TempDir())
	base := t.TempDir()
	repo, wt, release := filepath.Join(base, "web-app"), filepath.Join(base, "slow"), filepath.Join(base, "release")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)
	for name, text := range map[string]string{
		".mcp.json":      `{"mcpServers":{}}` + "\n",
		".gitattributes": "z.bin filter=slow\n",
		"z.bin":          "data\n",
	} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "share a config")
	// The checkout of z.bin ends when the test lets it, and after 20 s in any case.
	runGit(t, repo, "config", "filter.slow.smudge",
		fmt.Sprintf(`n=0; while [ ! -e '%s' ] && [ $n -lt 1000 ]; do sleep 0.02; n=$((n+1)); done; cat`, release))

	add := exec.Command("git", "-C", repo, "worktree", "add", "-q", "-b", "slow", wt)
	if err := add.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = os.WriteFile(release, nil, 0o644)
		_ = add.Wait()
	}()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(wt, ".mcp.json")); err == nil {
			break
		} else if time.Now().After(end) {
			t.Fatal("git did not start the checkout")
		}
	}

	m := openCodeManifest(repo)
	web := m.Repos["demo"]
	web.Vendors = []string{"claude", "codex"}
	m.Repos["demo"] = web
	rep, err := Render(m, Options{EnsureExclude: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range rep.Actions {
		if strings.Contains(a.Path, "/slow/") {
			t.Errorf("Git still makes the worktree, so nothing may happen there: %+v", a)
		}
	}
	// Nobody waits for good. After a while the answers of Git have to do.
	before := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(repo, ".git", "worktrees", "slow", "gitdir"), before, before); err != nil {
		t.Fatal(err)
	}
	if rep, err = Render(m, Options{EnsureExclude: true}); err != nil {
		t.Fatal(err)
	}
	shared, _ := filepath.EvalSymlinks(filepath.Join(wt, ".mcp.json"))
	refused := false
	for _, a := range rep.Actions {
		refused = refused || a.Path == shared && a.Status == "refused_tracked"
	}
	if !refused {
		t.Errorf("no refusal for %s in %+v", shared, rep.Actions)
	}
	if _, err := os.Stat(filepath.Join(wt, ".codex", "config.toml")); err != nil {
		t.Errorf("a file that the branch does not share must be there: %v", err)
	}

	if err := os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := add.Wait(); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", wt, "status", "--porcelain").Output(); err != nil || len(out) != 0 {
		t.Errorf("git status after the checkout: %q, %v", out, err)
	}
	if raw, _ := os.ReadFile(shared); strings.Contains(string(raw), "127.0.0.1") {
		t.Errorf("the shared file has an entry of MCPScope: %s", raw)
	}
}

func TestLeavesAFolderThatGitChanges(t *testing.T) {
	t.Setenv("MCPSCOPE_STATE_DIR", t.TempDir())
	repo := t.TempDir()
	initGitRepo(t, repo)
	lock := filepath.Join(repo, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	m := openCodeManifest(repo)
	rep, err := Render(m, Options{EnsureExclude: true})
	if err != nil || !rep.Refused || !strings.Contains(rep.Actions[0].Detail, "index.lock") {
		t.Fatalf("got %+v, %v", rep, err)
	}
	if _, err := os.Stat(filepath.Join(repo, OpenCodeConfigRel)); !os.IsNotExist(err) {
		t.Fatalf("a file was written: %v", err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if rep, err = Render(m, Options{EnsureExclude: true}); err != nil || rep.Refused {
		t.Fatalf("after the end of the command: %+v, %v", rep, err)
	}
}

// Each folder has a lock of its own. A clean also goes to folders that no longer are among those of the repository, and
// there the lock of the last folder before it decided.
func TestALockCountsForItsOwnFolder(t *testing.T) {
	r := newSharedRepo(t)
	fix := r.dir + "-fix"
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "fix", fix)
	for _, lock := range []string{".git/index.lock", ".git/worktrees/web-app-fix/index.lock"} {
		r.render(r.opts)
		r.write(lock, "")
		alone := r.changed(func(_ *manifest.Manifest, repo *manifest.RepoConfig) { repo.Worktrees = "none" })
		rep, err := CleanRepo(alone, "web-app")
		r.must(err)
		r.must(os.Remove(filepath.Join(r.dir, lock)))
		for i, dir := range []string{r.dir, fix} {
			_, err := os.Stat(filepath.Join(dir, ".mcp.json"))
			locked := strings.Contains(lock, "fix") == (i == 1)
			if locked != (err == nil) {
				t.Errorf("%s, and in %s the file is there: %v\n%+v", lock, dir, err == nil, rep.Actions)
			}
		}
	}
}
