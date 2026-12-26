package gitrepo

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	full := append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)
	if out, err := exec.Command("git", full...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// As long as Git makes one worktree, `git worktree list` can fail for all of them.
func TestWorktrees(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	root, common := filepath.Join(dir, "web-app"), filepath.Join(dir, "web-app", ".git")
	entry := func(name string) string { return filepath.Join(common, "worktrees", name) }
	gitIn(t, dir, "init", "-q", root)
	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "first")
	if got := Worktrees(common); len(got) != 0 {
		t.Fatalf("without a worktree: %+v", got)
	}
	gitIn(t, root, "worktree", "add", "-q", "--detach", filepath.Join(dir, "b"))
	gitIn(t, root, "-c", "worktree.useRelativePaths=true", "worktree", "add", "-q", "--detach", filepath.Join(dir, "a"))
	gitIn(t, root, "worktree", "add", "-q", "--detach", filepath.Join(dir, "deleted"))
	must(t, os.RemoveAll(filepath.Join(dir, "deleted")))
	must(t, os.WriteFile(entry(".DS_Store"), nil, 0o644))
	must(t, os.Mkdir(entry("new"), 0o755)) // Git begins like this, and then it makes one file after the other.
	must(t, os.Mkdir(entry("newer"), 0o755))
	must(t, os.WriteFile(filepath.Join(entry("newer"), "gitdir"), []byte(dir+"/newer/.git\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(entry("newer"), "commondir"), nil, 0o644))
	want := []Worktree{
		{entry("a"), filepath.Join(dir, "a")}, {entry("b"), filepath.Join(dir, "b")},
		{entry("deleted"), filepath.Join(dir, "deleted")}, {entry("new"), ""}, {entry("newer"), filepath.Join(dir, "newer")},
	}
	if got := Worktrees(common); !slices.Equal(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestBeingMade(t *testing.T) {
	young, old := time.Second, makingLimit+time.Second
	for _, tc := range []struct {
		name  string
		files map[string]string // the index is a second old, or "new"
		age   time.Duration
		want  bool
	}{
		{"only its folder is there", nil, young, true},
		{"only its folder is there, for long", nil, old, false},
		{"Git has not begun with the files", map[string]string{"gitdir": "x", "locked": "initializing"}, young, true},
		{"Git writes the files", map[string]string{"gitdir": "x", "locked": "initializing", "index.lock": ""}, young, true},
		{"T3 Code copies the files", map[string]string{"gitdir": "x", "locked": "t3-create-1"}, young, true},
		{"T3 Code has them", map[string]string{"gitdir": "x", "locked": "t3-create-1", "index": "new"}, young, true},
		{"T3 Code changes them after that", map[string]string{"gitdir": "x", "locked": "t3-create-1", "index": "", "index.lock": ""}, young, true},
		{"T3 Code could not unlock it", map[string]string{"gitdir": "x", "locked": "t3-create-1", "index": ""}, young, false},
		{"T3 Code has unlocked it", map[string]string{"gitdir": "x", "index": ""}, young, false},
		{"T3 Code takes it back after an error", map[string]string{"gitdir": "x"}, young, true},
		{"T3 Code ended in the middle", map[string]string{"gitdir": "x", "locked": "t3-create-1"}, old, false},
		{"Git has not taken its own lock away yet", map[string]string{"gitdir": "x", "locked": "initializing", "index": ""}, young, false},
		{"somebody locked it", map[string]string{"gitdir": "x", "locked": "on a stick", "index": ""}, young, false},
		{"somebody does not want the files", map[string]string{"gitdir": "x"}, old, false},
		{"the clock of the drive is a day ahead", map[string]string{"gitdir": "x"}, -24 * time.Hour, false},
	} {
		meta := t.TempDir()
		for name, text := range tc.files {
			must(t, os.WriteFile(filepath.Join(meta, name), []byte(text), 0o644))
		}
		index := time.Now().Add(-young)
		if tc.files["index"] == "new" { // The time of the test does not count when the index comes from the future.
			index = time.Now().Add(time.Hour)
		}
		for path, at := range map[string]time.Time{"gitdir": time.Now().Add(-tc.age), "": time.Now().Add(-tc.age), "index": index} {
			if err := os.Chtimes(filepath.Join(meta, path), at, at); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
		if got := (Worktree{Meta: meta}).BeingMade(); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	if (Worktree{Meta: filepath.Join(t.TempDir(), "gone")}).BeingMade() {
		t.Error("nobody makes a worktree that Git does not know")
	}
}

// The files and their texts are Git's own, so Git has to write them like that.
func TestBeingMadeAsGitDoesIt(t *testing.T) {
	dir := t.TempDir()
	root, linked := filepath.Join(dir, "web-app"), filepath.Join(dir, "linked")
	gitIn(t, dir, "init", "-q", root)
	gitIn(t, root, "commit", "-q", "--allow-empty", "-m", "first")
	made := func(want bool, args ...string) {
		t.Helper()
		gitIn(t, root, args...)
		if list := Worktrees(filepath.Join(root, ".git")); len(list) != 1 || list[0].BeingMade() == want {
			t.Errorf("after git %v: %+v, want made %v", args, list, want)
		}
	}
	made(true, "worktree", "add", "-q", "--detach", linked)
	gitIn(t, root, "worktree", "remove", linked)
	made(false, "worktree", "add", "-q", "--no-checkout", "--lock", "--reason", "t3-create-1", linked)
	gitIn(t, linked, "read-tree", "HEAD")
	index := filepath.Join(root, ".git", "worktrees", "linked", "index")
	must(t, os.Chtimes(index, time.Time{}, time.Now().Add(time.Hour)))
	made(false, "worktree", "prune")
	made(true, "worktree", "unlock", linked)
	made(true, "worktree", "lock", "--reason", "on a stick", linked)
}

func TestFutureFilesSettleAfterOneQuietPeriod(t *testing.T) {
	now := time.Now()
	path := t.TempDir()
	for _, limit := range []time.Duration{lockedLimit, 10 * time.Second, time.Minute} {
		modified := now.Add(time.Hour + limit).Round(0)
		if !recentAt(path, modified, limit, now) || recentAt(path, modified, limit, now.Add(limit)) ||
			recentAt(path, modified, limit, now.Add(2*limit)) {
			t.Errorf("a future modification should delay work just once for %s", limit)
		}
	}
	if recentAt(path, now.Add(-2*time.Minute), time.Minute, now) {
		t.Error("a past modification inherited the wait")
	}
}
