package renderer

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

// Switching to a branch that tracks an agent's config file during a render must never write
// MCPScope's access token into the tracked file, for any agent or in a linked worktree.
func TestBranchSwitchDuringWriteNeverWritesTrackedFile(t *testing.T) {
	cases := []struct {
		vendor  string
		rel     string
		content string
	}{
		{"claude", ".mcp.json", `{"branch":"tracked","mcpServers":{"postgres-local":{"command":"pg-mcp"}}}` + "\n"},
		{"opencode", ".opencode/opencode.json", `{"branch":"tracked","mcp":{"servers":{"postgres-local":{"type":"local","command":["pg-mcp"]}}}}` + "\n"},
		{"codex", ".codex/config.toml", "model = \"tracked\"\n"},
		{"agy", ".agents/plugins/mcpscope-repo/mcp_config.json", `{"branch":"tracked","mcpServers":{"postgres-local":{"command":"pg-mcp"}}}` + "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.vendor, func(t *testing.T) {
			t.Setenv("MCPSCOPE_STATE_DIR", t.TempDir())
			repo := t.TempDir()
			initGitRepo(t, repo)
			runGit(t, repo, "commit", "--allow-empty", "-m", "main")
			runGit(t, repo, "checkout", "-q", "-b", "tracked")
			target := filepath.Join(repo, filepath.FromSlash(tc.rel))
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			runGit(t, repo, "add", tc.rel)
			runGit(t, repo, "commit", "-m", "track config")
			runGit(t, repo, "checkout", "-q", "main")

			m := openCodeManifest(repo)
			web := m.Repos["demo"]
			web.Vendors = []string{tc.vendor}
			m.Repos["demo"] = web

			repoReal, _ := filepath.EvalSymlinks(repo)
			targetReal := filepath.Join(repoReal, filepath.FromSlash(tc.rel))
			switched := false
			opts := Options{
				EnsureExclude: true,
				Writing: func(w Write, do func() error) error {
					if !switched && filepath.ToSlash(w.Path) == filepath.ToSlash(targetReal) {
						switched = true
						runGit(t, repo, "checkout", "-q", "-f", "tracked")
					}
					return do()
				},
			}
			rep, err := Render(m, opts)
			if err != nil {
				t.Fatalf("render: %v", err)
			}
			if !switched {
				t.Fatal("checkout hook did not fire")
			}
			if !rep.Refused {
				t.Fatalf("expected refusal after branch switch, got %+v", rep.Actions)
			}
			if out, err := exec.Command("git", "-C", repo, "status", "--porcelain").Output(); err != nil || len(out) != 0 {
				t.Fatalf("tracked file modified: git status = %q (err=%v)", out, err)
			}
			raw, err := os.ReadFile(target)
			if err != nil || string(raw) != tc.content {
				t.Fatalf("tracked file content changed: got %q, want %q (err=%v)", raw, tc.content, err)
			}
		})
	}
}

// A linked worktree has its own index. Switching the linked worktree to a branch tracking .mcp.json
// during a render must refuse the linked worktree while still rendering the main working tree.
func TestWorktreeBranchSwitchUsesOwnIndex(t *testing.T) {
	t.Setenv("MCPSCOPE_STATE_DIR", t.TempDir())
	base := t.TempDir()
	repo, wt := filepath.Join(base, "web-app"), filepath.Join(base, "docs-site")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)
	runGit(t, repo, "commit", "--allow-empty", "-m", "main")
	runGit(t, repo, "checkout", "-q", "-b", "tracked")
	trackedContent := `{"branch":"tracked","mcpServers":{}}` + "\n"
	if err := os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(trackedContent), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", ".mcp.json")
	runGit(t, repo, "commit", "-m", "track mcp")
	runGit(t, repo, "checkout", "-q", "main")
	runGit(t, repo, "worktree", "add", "-q", "--detach", wt, "main")

	m := openCodeManifest(repo)
	web := m.Repos["demo"]
	web.Vendors = []string{"claude"}
	m.Repos["demo"] = web

	wtReal, _ := filepath.EvalSymlinks(wt)
	wtTarget := filepath.Join(wtReal, ".mcp.json")
	switched := false
	rep, err := Render(m, Options{
		EnsureExclude: true,
		Writing: func(w Write, do func() error) error {
			if !switched && w.Path == wtTarget {
				switched = true
				runGit(t, wt, "checkout", "-q", "-f", "tracked")
			}
			return do()
		},
	})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !switched || !rep.Refused {
		t.Fatalf("expected worktree switch refusal (switched=%v, rep=%+v)", switched, rep)
	}
	if out, err := exec.Command("git", "-C", wt, "status", "--porcelain").Output(); err != nil || len(out) != 0 {
		t.Fatalf("worktree tracked .mcp.json modified: %q (%v)", out, err)
	}
	if raw, err := os.ReadFile(wtTarget); err != nil || string(raw) != trackedContent {
		t.Fatalf("worktree .mcp.json changed: %q", raw)
	}
	if raw, err := os.ReadFile(filepath.Join(repo, ".mcp.json")); err != nil || !strings.Contains(string(raw), "127.0.0.1") {
		t.Fatalf("main worktree should still be rendered: err=%v raw=%q", err, raw)
	}
}

// A stale index.lock that appears right before the rename must stop after one bounded wait
// with a refusal naming the lock file instead of retrying endlessly.
func TestStaleIndexLockDuringWriteRefusesBounded(t *testing.T) {
	t.Setenv("MCPSCOPE_STATE_DIR", t.TempDir())
	repo := t.TempDir()
	initGitRepo(t, repo)
	runGit(t, repo, "commit", "--allow-empty", "-m", "main")

	m := openCodeManifest(repo)
	web := m.Repos["demo"]
	web.Vendors = []string{"claude"}
	m.Repos["demo"] = web

	lock := filepath.Join(repo, ".git", "index.lock")
	target, _ := filepath.EvalSymlinks(repo)
	target = filepath.Join(target, ".mcp.json")
	created := false
	start := time.Now()
	rep, err := Render(m, Options{
		EnsureExclude: true,
		Writing: func(w Write, do func() error) error {
			if !created && w.Path == target {
				created = true
				if err := os.WriteFile(lock, nil, 0o644); err != nil {
					return err
				}
			}
			return do()
		},
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !created || !rep.Refused {
		t.Fatalf("expected refusal on stale index.lock (created=%v, rep=%+v)", created, rep)
	}
	if !strings.Contains(rep.RefusedError().Error(), "index.lock") {
		t.Fatalf("refusal should name index.lock: %v", rep.RefusedError())
	}
	if elapsed > 5*time.Second {
		t.Fatalf("stale lock retry took too long (%v); expected one bounded wait", elapsed)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf(".mcp.json should not be written while index.lock is held: %v", err)
	}
}

// In a repository without an index file yet, creating the index with a tracked file during
// a write must still be detected before the rename.
func TestIndexlessRepoSwitchDuringWriteRefuses(t *testing.T) {
	t.Setenv("MCPSCOPE_STATE_DIR", t.TempDir())
	repo := t.TempDir()
	initGitRepo(t, repo)
	trackedContent := `{"branch":"tracked","mcpServers":{}}` + "\n"
	if err := os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(trackedContent), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", ".mcp.json")
	runGit(t, repo, "commit", "-m", "track mcp")
	runGit(t, repo, "checkout", "-q", "--orphan", "empty")
	runGit(t, repo, "rm", "-rfq", ".")
	// Remove .git/index so the repository has no index file when askGit runs.
	_ = os.Remove(filepath.Join(repo, ".git", "index"))

	m := openCodeManifest(repo)
	web := m.Repos["demo"]
	web.Vendors = []string{"claude"}
	m.Repos["demo"] = web

	target, _ := filepath.EvalSymlinks(repo)
	target = filepath.Join(target, ".mcp.json")
	switched := false
	rep, err := Render(m, Options{
		EnsureExclude: true,
		Writing: func(w Write, do func() error) error {
			if !switched && w.Path == target {
				switched = true
				runGit(t, repo, "checkout", "-q", "-f", "main")
			}
			return do()
		},
	})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !switched || !rep.Refused {
		t.Fatalf("expected refusal after checkout from indexless repo (switched=%v, rep=%+v)", switched, rep)
	}
	if out, err := exec.Command("git", "-C", repo, "status", "--porcelain").Output(); err != nil || len(out) != 0 {
		t.Fatalf("tracked .mcp.json modified: %q (%v)", out, err)
	}
}

// Begin (lockless worktree setup) must abort before publishing if the worktree's index
// changes or index.lock appears after askGit ran.
func TestBeginAbortsWhenWorktreeIndexChanges(t *testing.T) {
	t.Setenv("MCPSCOPE_STATE_DIR", t.TempDir())
	base := t.TempDir()
	repo, wt := filepath.Join(base, "web-app"), filepath.Join(base, "docs-site")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)
	runGit(t, repo, "commit", "--allow-empty", "-m", "main")
	runGit(t, repo, "checkout", "-q", "-b", "tracked")
	trackedContent := `{"branch":"tracked","mcpServers":{}}` + "\n"
	if err := os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(trackedContent), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", ".mcp.json")
	runGit(t, repo, "commit", "-m", "track mcp")
	runGit(t, repo, "checkout", "-q", "main")

	m := openCodeManifest(repo)
	web := m.Repos["demo"]
	web.Vendors = []string{"claude"}
	m.Repos["demo"] = web
	if _, err := Render(m, Options{EnsureExclude: true}); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "worktree", "add", "-q", "--detach", wt, "main")
	wtReal, _ := filepath.EvalSymlinks(wt)

	switched := false
	begun := Begin(m, "demo", wtReal, Options{
		Stopped: func() error {
			if !switched {
				switched = true
				runGit(t, wtReal, "checkout", "-q", "-f", "tracked")
			}
			return nil
		},
	})
	if !switched {
		t.Fatal("Begin did not invoke Stopped hook")
	}
	if begun != nil {
		t.Fatalf("expected Begin to abort after worktree branch switch, got %+v", begun)
	}
	if raw, err := os.ReadFile(filepath.Join(wtReal, ".mcp.json")); err != nil || string(raw) != trackedContent {
		t.Fatalf("tracked worktree .mcp.json modified by Begin: err=%v raw=%q", err, raw)
	}
}

// An enclosing repository that already tracks web-app/.mcp.json must block writing MCPScope's
// token into it, while a normal Git submodule (160000 gitlink in outer) still renders normally.
func TestRenderRefusesEnclosingTrackedFileAndAllowsSubmodule(t *testing.T) {
	t.Setenv("MCPSCOPE_STATE_DIR", t.TempDir())
	base := t.TempDir()
	outer := filepath.Join(base, "outer")
	inner := filepath.Join(outer, "web-app")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, outer)
	tracked := `{"mcpServers":{}}` + "\n"
	if err := os.WriteFile(filepath.Join(inner, ".mcp.json"), []byte(tracked), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, outer, "add", "web-app/.mcp.json")
	runGit(t, outer, "commit", "-m", "track nested config")

	initGitRepo(t, inner)
	if err := os.WriteFile(filepath.Join(inner, "README.md"), []byte("inner\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, inner, "add", "README.md")
	runGit(t, inner, "commit", "-m", "inner init")

	m := openCodeManifest(inner)
	web := m.Repos["demo"]
	web.Vendors = []string{"claude", "codex"}
	m.Repos["demo"] = web
	rep, err := Render(m, Options{EnsureExclude: true})
	if err != nil {
		t.Fatalf("render nested: %v", err)
	}
	if !rep.Refused {
		t.Fatalf("expected refusal when enclosing repo tracks .mcp.json, got %+v", rep)
	}
	if raw, err := os.ReadFile(filepath.Join(inner, ".mcp.json")); err != nil || string(raw) != tracked || HasToken(raw) {
		t.Fatalf("enclosing tracked .mcp.json was modified: err=%v raw=%q", err, raw)
	}
	if out, err := exec.Command("git", "-C", outer, "status", "--porcelain", "--", "web-app/.mcp.json").Output(); err != nil || len(out) != 0 {
		t.Fatalf("outer git status dirty: %q (%v)", out, err)
	}

	// Normal submodule (gitlink 160000 in parent) must render cleanly.
	src := filepath.Join(base, "sub-src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, src)
	if err := os.WriteFile(filepath.Join(src, "README.md"), []byte("sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "add", "README.md")
	runGit(t, src, "commit", "-m", "sub init")

	parent := filepath.Join(base, "parent")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, parent)
	runGit(t, parent, "-c", "protocol.file.allow=always", "submodule", "-q", "add", src, "sub")
	runGit(t, parent, "commit", "-m", "add submodule")

	sub := filepath.Join(parent, "sub")
	mSub := openCodeManifest(sub)
	sRepo := mSub.Repos["demo"]
	sRepo.Vendors = []string{"claude"}
	mSub.Repos["demo"] = sRepo
	repSub, err := Render(mSub, Options{EnsureExclude: true})
	if err != nil || repSub.Refused {
		t.Fatalf("submodule render should succeed, got err=%v rep=%+v", err, repSub)
	}
	if raw, err := os.ReadFile(filepath.Join(sub, ".mcp.json")); err != nil || !HasToken(raw) {
		t.Fatalf("expected rendered .mcp.json in submodule, err=%v raw=%q", err, raw)
	}
}

// Calling r.hide after r.look must not silently replace the pinned IndexWatch from r.look.
func TestHideDoesNotOverwriteLookWatch(t *testing.T) {
	t.Setenv("MCPSCOPE_STATE_DIR", t.TempDir())
	repo := t.TempDir()
	initGitRepo(t, repo)
	orig := `{"mcpServers":{}}` + "\n"
	if err := os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "commit", "--allow-empty", "-m", "init")
	repoReal, _ := filepath.EvalSymlinks(repo)
	excludePath := filepath.Join(repoReal, ".git", "info", "exclude")

	m := openCodeManifest(repoReal)
	web := m.Repos["demo"]
	web.Vendors = []string{"claude"}
	m.Repos["demo"] = web

	staged := false
	rep, err := Render(m, Options{
		EnsureExclude: true,
		Writing: func(w Write, do func() error) error {
			if !staged && w.Path == excludePath {
				staged = true
				runGit(t, repoReal, "add", "-f", ".mcp.json")
			}
			return do()
		},
	})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !staged || !rep.Refused {
		t.Fatalf("expected refusal when .mcp.json staged during hide (staged=%v, rep=%+v)", staged, rep)
	}
	if raw, err := os.ReadFile(filepath.Join(repoReal, ".mcp.json")); err != nil || string(raw) != orig || HasToken(raw) {
		t.Fatalf("staged .mcp.json was modified: err=%v raw=%q", err, raw)
	}
}

// Claude local fallback behind a symlink into another repository must watch the target repo's
// index and lock from before WhyShared until the write, refuse on timed staging or stale lock,
// and leave a tracked target untouched (reporting it) on Clean.
func TestClaudeFallbackBehindSymlinkGuardsTrackedAndLocked(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not in PATH")
	}

	setup := func(t *testing.T) (stateDir, claudeDir, web, docs, prefs string, m *manifest.Manifest) {
		t.Helper()
		stateDir = t.TempDir()
		t.Setenv("MCPSCOPE_STATE_DIR", stateDir)
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		claudeDir = filepath.Join(base, "claude-home")
		if err := os.MkdirAll(claudeDir, 0o755); err != nil {
			t.Fatal(err)
		}
		web = filepath.Join(base, "web-app")
		docs = filepath.Join(base, "docs-site")
		if err := os.MkdirAll(web, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(docs, 0o755); err != nil {
			t.Fatal(err)
		}
		initGitRepo(t, web)
		if err := os.WriteFile(filepath.Join(web, ".mcp.json"), []byte(`{"mcpServers":{}}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, web, "add", ".mcp.json")
		runGit(t, web, "commit", "-m", "track mcp")

		initGitRepo(t, docs)
		prefs = filepath.Join(docs, "prefs.json")
		if err := os.WriteFile(prefs, []byte(`{"numStartups":10}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(docs, ".gitignore"), []byte("/prefs.json\n.mcpscope-*.tmp\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, docs, "add", ".gitignore")
		runGit(t, docs, "commit", "-m", "ignore prefs")
		if err := os.Symlink(prefs, filepath.Join(claudeDir, ".claude.json")); err != nil {
			t.Fatal(err)
		}

		m = openCodeManifest(web)
		repo := m.Repos["demo"]
		repo.Vendors = []string{"claude"}
		repo.ClaudeLocalFallback = true
		m.Repos["demo"] = repo
		return stateDir, claudeDir, web, docs, prefs, m
	}

	t.Run("timed staging during check-ignore refuses write", func(t *testing.T) {
		stateDir, claudeDir, _, docs, prefs, m := setup(t)
		// Initial render succeeds while prefs.json is ignored.
		if rep, err := Render(m, Options{StateDir: stateDir, ClaudeConfigDir: claudeDir, EnsureExclude: true}); err != nil || rep.Refused {
			t.Fatalf("initial render failed: err=%v rep=%+v", err, rep)
		}
		orig := `{"numStartups":10}` + "\n"
		if err := os.WriteFile(prefs, []byte(orig), 0o644); err != nil {
			t.Fatal(err)
		}
		bin := t.TempDir()
		marker := filepath.Join(bin, "staged")
		script := fmt.Sprintf(`#!/bin/sh
tmp="%s/out.$$"
"%s" "$@" > "$tmp"
rc=$?
if [ ! -f "%s" ]; then
  case "$*" in
    *"check-ignore -q -- prefs.json"*)
      : > "%s"
      "%s" -C "%s" add -f -- prefs.json >/dev/null 2>&1
      ;;
  esac
fi
cat "$tmp"
rm -f "$tmp"
exit $rc
`, bin, realGit, marker, marker, realGit, docs)
		if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

		rep, err := Render(m, Options{StateDir: stateDir, ClaudeConfigDir: claudeDir, EnsureExclude: true})
		if err != nil {
			t.Fatalf("render error: %v", err)
		}
		if _, err := os.Stat(marker); err != nil {
			t.Fatal("git wrapper did not trigger on check-ignore")
		}
		if !rep.Refused {
			t.Fatalf("expected refusal after prefs.json staged during WhyShared, got %+v", rep)
		}
		if raw, err := os.ReadFile(prefs); err != nil || string(raw) != orig || HasToken(raw) {
			t.Fatalf("staged prefs.json was modified: err=%v raw=%q", err, raw)
		}
	})

	t.Run("stale index.lock in symlink target repo refuses bounded", func(t *testing.T) {
		stateDir, claudeDir, _, docs, prefs, m := setup(t)
		orig := `{"numStartups":10}` + "\n"
		lock := filepath.Join(docs, ".git", "index.lock")
		if err := os.WriteFile(lock, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		rep, err := Render(m, Options{StateDir: stateDir, ClaudeConfigDir: claudeDir, EnsureExclude: true})
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("render error: %v", err)
		}
		if !rep.Refused || elapsed > 5*time.Second {
			t.Fatalf("expected bounded refusal on stale lock (elapsed=%v), got %+v", elapsed, rep)
		}
		if raw, err := os.ReadFile(prefs); err != nil || string(raw) != orig || HasToken(raw) {
			t.Fatalf("locked prefs.json was modified: err=%v raw=%q", err, raw)
		}
		if !slices.ContainsFunc(rep.Actions, func(a Action) bool { return strings.Contains(a.Detail, lock) }) {
			t.Errorf("expected refusal to name lock file %q, got %+v", lock, rep.Actions)
		}
	})

	t.Run("clean leaves tracked fallback target untouched and reports it", func(t *testing.T) {
		stateDir, claudeDir, _, docs, prefs, m := setup(t)
		if rep, err := Render(m, Options{StateDir: stateDir, ClaudeConfigDir: claudeDir, EnsureExclude: true}); err != nil || rep.Refused {
			t.Fatalf("initial render failed: err=%v rep=%+v", err, rep)
		}
		before, err := os.ReadFile(prefs)
		if err != nil || !HasToken(before) {
			t.Fatalf("expected token in prefs.json before clean: err=%v", err)
		}
		runGit(t, docs, "add", "-f", "prefs.json")

		rep, err := CleanAgents(m, "demo", Agents, Options{StateDir: stateDir, ClaudeConfigDir: claudeDir})
		if err != nil {
			t.Fatalf("clean error: %v", err)
		}
		if !rep.Refused {
			t.Fatalf("expected clean to refuse tracked prefs.json, got %+v", rep)
		}
		if after, err := os.ReadFile(prefs); err != nil || string(after) != string(before) {
			t.Fatalf("clean modified tracked prefs.json: err=%v", err)
		}
		if out, err := exec.Command("git", "-C", docs, "diff", "--name-only").Output(); err != nil || len(out) != 0 {
			t.Fatalf("docs-site diff dirty after clean: %q (%v)", out, err)
		}
	})
}

// Claude local fallback targeting a file inside a subdirectory that does not exist yet
// (sparse checkout, locally deleted tracked dir, CLAUDE_CONFIG_DIR missing subdir, unignored
// missing subdir, multi-hop dangling link, or symlink loop) must query Git at the nearest
// existing ancestor with the full relative path and refuse rather than creating the file.
func TestFallbackRefusesMissingSubdirTrackedOrUnignored(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}

	makeWeb := func(t *testing.T, base string) (string, *manifest.Manifest) {
		t.Helper()
		web := filepath.Join(base, "web-app")
		if err := os.MkdirAll(web, 0o755); err != nil {
			t.Fatal(err)
		}
		initGitRepo(t, web)
		if err := os.WriteFile(filepath.Join(web, ".mcp.json"), []byte(`{"mcpServers":{}}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, web, "add", ".mcp.json")
		runGit(t, web, "commit", "-m", "track mcp")

		m := openCodeManifest(web)
		repo := m.Repos["demo"]
		repo.Vendors = []string{"claude"}
		repo.ClaudeLocalFallback = true
		m.Repos["demo"] = repo
		return web, m
	}

	t.Run("sparse checkout tracked missing subdir", func(t *testing.T) {
		stateDir := t.TempDir()
		t.Setenv("MCPSCOPE_STATE_DIR", stateDir)
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		_, m := makeWeb(t, base)
		claudeDir := filepath.Join(base, "claude-home")
		docs := filepath.Join(base, "docs-site")
		if err := os.MkdirAll(claudeDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(docs, "keep"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(docs, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		initGitRepo(t, docs)
		if err := os.WriteFile(filepath.Join(docs, "keep", "a.txt"), []byte("keep\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(docs, "sub", "prefs.json"), []byte(`{"numStartups":1}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, docs, "add", "keep/a.txt", "sub/prefs.json")
		runGit(t, docs, "commit", "-m", "init")
		runGit(t, docs, "sparse-checkout", "set", "keep")
		if _, err := os.Stat(filepath.Join(docs, "sub")); !os.IsNotExist(err) {
			t.Fatalf("expected sparse checkout to hide sub/, err=%v", err)
		}
		if err := os.Symlink(filepath.Join(docs, "sub", "prefs.json"), filepath.Join(claudeDir, ".claude.json")); err != nil {
			t.Fatal(err)
		}

		rep, err := Render(m, Options{StateDir: stateDir, ClaudeConfigDir: claudeDir, EnsureExclude: true})
		if err != nil {
			t.Fatalf("render error: %v", err)
		}
		if !rep.Refused {
			t.Fatalf("expected refusal for sparse-tracked missing subdir, got %+v", rep)
		}
		if _, err := os.Stat(filepath.Join(docs, "sub", "prefs.json")); !os.IsNotExist(err) {
			t.Fatalf("sparse-tracked sub/prefs.json was created")
		}
	})

	t.Run("locally deleted tracked subdir single hop and multi-hop", func(t *testing.T) {
		for _, multiHop := range []bool{false, true} {
			stateDir := t.TempDir()
			t.Setenv("MCPSCOPE_STATE_DIR", stateDir)
			base, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			_, m := makeWeb(t, base)
			claudeDir := filepath.Join(base, "claude-home")
			docs := filepath.Join(base, "docs-site")
			if err := os.MkdirAll(claudeDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(docs, "sub"), 0o755); err != nil {
				t.Fatal(err)
			}
			initGitRepo(t, docs)
			if err := os.WriteFile(filepath.Join(docs, "sub", "prefs.json"), []byte(`{"numStartups":1}`+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runGit(t, docs, "add", "sub/prefs.json")
			runGit(t, docs, "commit", "-m", "track sub/prefs.json")
			if err := os.RemoveAll(filepath.Join(docs, "sub")); err != nil {
				t.Fatal(err)
			}
			dest := filepath.Join(docs, "sub", "prefs.json")
			if multiHop {
				hop := filepath.Join(base, "hop.json")
				if err := os.Symlink(dest, hop); err != nil {
					t.Fatal(err)
				}
				dest = hop
			}
			if err := os.Symlink(dest, filepath.Join(claudeDir, ".claude.json")); err != nil {
				t.Fatal(err)
			}

			rep, err := Render(m, Options{StateDir: stateDir, ClaudeConfigDir: claudeDir, EnsureExclude: true})
			if err != nil {
				t.Fatalf("multiHop=%v render error: %v", multiHop, err)
			}
			if !rep.Refused {
				t.Fatalf("multiHop=%v expected refusal for deleted tracked subdir, got %+v", multiHop, rep)
			}
			if _, err := os.Stat(filepath.Join(docs, "sub", "prefs.json")); !os.IsNotExist(err) {
				t.Fatalf("multiHop=%v deleted tracked sub/prefs.json was recreated", multiHop)
			}
		}
	})

	t.Run("CLAUDE_CONFIG_DIR inside deleted tracked subdir", func(t *testing.T) {
		stateDir := t.TempDir()
		t.Setenv("MCPSCOPE_STATE_DIR", stateDir)
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		_, m := makeWeb(t, base)
		docs := filepath.Join(base, "docs-site")
		if err := os.MkdirAll(filepath.Join(docs, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		initGitRepo(t, docs)
		if err := os.WriteFile(filepath.Join(docs, "sub", ".claude.json"), []byte(`{"numStartups":1}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, docs, "add", "sub/.claude.json")
		runGit(t, docs, "commit", "-m", "track sub/.claude.json")
		if err := os.RemoveAll(filepath.Join(docs, "sub")); err != nil {
			t.Fatal(err)
		}

		rep, err := Render(m, Options{StateDir: stateDir, ClaudeConfigDir: filepath.Join(docs, "sub"), EnsureExclude: true})
		if err != nil {
			t.Fatalf("render error: %v", err)
		}
		if !rep.Refused {
			t.Fatalf("expected refusal for CLAUDE_CONFIG_DIR tracked missing subdir, got %+v", rep)
		}
		if _, err := os.Stat(filepath.Join(docs, "sub", ".claude.json")); !os.IsNotExist(err) {
			t.Fatalf("deleted tracked sub/.claude.json was recreated")
		}
	})

	t.Run("unignored missing subdir refuses", func(t *testing.T) {
		stateDir := t.TempDir()
		t.Setenv("MCPSCOPE_STATE_DIR", stateDir)
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		_, m := makeWeb(t, base)
		claudeDir := filepath.Join(base, "claude-home")
		docs := filepath.Join(base, "docs-site")
		if err := os.MkdirAll(claudeDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(docs, 0o755); err != nil {
			t.Fatal(err)
		}
		initGitRepo(t, docs)
		if err := os.Symlink(filepath.Join(docs, "sub", "prefs.json"), filepath.Join(claudeDir, ".claude.json")); err != nil {
			t.Fatal(err)
		}

		rep, err := Render(m, Options{StateDir: stateDir, ClaudeConfigDir: claudeDir, EnsureExclude: true})
		if err != nil {
			t.Fatalf("render error: %v", err)
		}
		if !rep.Refused {
			t.Fatalf("expected refusal for unignored missing subdir, got %+v", rep)
		}
		if _, err := os.Stat(filepath.Join(docs, "sub", "prefs.json")); !os.IsNotExist(err) {
			t.Fatalf("unignored sub/prefs.json was created")
		}
	})

	t.Run("symlink loop fails closed", func(t *testing.T) {
		stateDir := t.TempDir()
		t.Setenv("MCPSCOPE_STATE_DIR", stateDir)
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		_, m := makeWeb(t, base)
		claudeDir := filepath.Join(base, "claude-home")
		if err := os.MkdirAll(claudeDir, 0o755); err != nil {
			t.Fatal(err)
		}
		loopA := filepath.Join(claudeDir, ".claude.json")
		loopB := filepath.Join(base, "loop-b.json")
		if err := os.Symlink(loopB, loopA); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(loopA, loopB); err != nil {
			t.Fatal(err)
		}

		rep, err := Render(m, Options{StateDir: stateDir, ClaudeConfigDir: claudeDir, EnsureExclude: true})
		if err != nil {
			t.Fatalf("render error: %v", err)
		}
		if !rep.Refused {
			t.Fatalf("expected refusal on symlink loop, got %+v", rep)
		}
	})
}

// Render must never wait for or refuse because of an index.lock in an enclosing repository,
// and when multiple entries share the same stale owning index.lock it waits at most once per Render.
func TestRenderIgnoresEnclosingLockAndWaitsOnceForOwnLock(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}
	stateDir := t.TempDir()
	t.Setenv("MCPSCOPE_STATE_DIR", stateDir)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// Enclosing repo with an old index.lock must not block or slow an inner repo + worktrees.
	outer := filepath.Join(base, "home-outer")
	web := filepath.Join(outer, "web-app")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, outer)
	if err := os.WriteFile(filepath.Join(outer, "dotfile"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, outer, "add", "dotfile")
	runGit(t, outer, "commit", "-m", "dotfile")
	outerLock := filepath.Join(outer, ".git", "index.lock")
	if err := os.WriteFile(outerLock, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	initGitRepo(t, web)
	if err := os.WriteFile(filepath.Join(web, "README.md"), []byte("web\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, web, "add", "README.md")
	runGit(t, web, "commit", "-m", "init")
	for i := range 3 {
		wt := filepath.Join(web, ".worktrees", fmt.Sprintf("wt-%d", i+1))
		runGit(t, web, "worktree", "add", "-q", "-b", fmt.Sprintf("br-%d", i+1), wt)
	}

	m := openCodeManifest(web)
	repo := m.Repos["demo"]
	repo.Vendors = []string{"claude"}
	m.Repos["demo"] = repo

	start := time.Now()
	rep, err := Render(m, Options{StateDir: stateDir, EnsureExclude: true})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("render under enclosing lock failed: %v", err)
	}
	if rep.Refused {
		t.Fatalf("enclosing index.lock falsely refused inner render: %+v", rep)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("render waited on enclosing index.lock: elapsed=%v", elapsed)
	}
	if raw, err := os.ReadFile(filepath.Join(web, ".mcp.json")); err != nil || !HasToken(raw) {
		t.Fatalf("expected token rendered in web-app/.mcp.json, err=%v", err)
	}

	// Multiple manifest repos sharing the same owning index.lock (subdirectories of one repo)
	// must wait at most once (~1s), not once per folder.
	shared := filepath.Join(base, "shared-repo")
	for _, sub := range []string{"a", "b", "c", "d"} {
		if err := os.MkdirAll(filepath.Join(shared, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	initGitRepo(t, shared)
	if err := os.WriteFile(filepath.Join(shared, "README.md"), []byte("shared\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, shared, "add", "README.md")
	runGit(t, shared, "commit", "-m", "init")
	sharedLock := filepath.Join(shared, ".git", "index.lock")
	if err := os.WriteFile(sharedLock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	m2 := openCodeManifest(filepath.Join(shared, "a"))
	baseServers := m2.Repos["demo"].Servers
	m2.Repos = map[string]manifest.RepoConfig{}
	for _, sub := range []string{"a", "b", "c", "d"} {
		m2.Repos["shared-"+sub] = manifest.RepoConfig{
			Path:    filepath.Join(shared, sub),
			Vendors: []string{"claude"},
			Servers: baseServers,
		}
	}
	start2 := time.Now()
	rep2, err := Render(m2, Options{StateDir: stateDir, EnsureExclude: true})
	elapsed2 := time.Since(start2)
	if err != nil {
		t.Fatalf("render shared-repo error: %v", err)
	}
	if !rep2.Refused {
		t.Fatalf("expected refusal on own index.lock, got %+v", rep2)
	}
	if elapsed2 >= 2500*time.Millisecond {
		t.Fatalf("waited more than once for same owning index.lock across 4 folders: elapsed=%v", elapsed2)
	}
}
