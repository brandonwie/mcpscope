package daemon

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// After its start the watcher writes the files of all folders, and that can take a minute. An agent in a new
// worktree does not wait that long.
func TestNewWorktreeGoesBeforeTheOthers(t *testing.T) {
	folders := realRepo(t, "a", "b")
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, watched(folders[0]))
	other := realRepo(t)[0] // Its name comes first.
	noErr(t, edit(d, func(m *manifest.Manifest) {
		repo := m.Repos["web-app"]
		repo.Path = other
		m.Repos["api-server"] = repo
	}))
	noErr(t, d.reloadManifest())
	fresh := folders[0] + "-z" // It comes last in every list.
	pipe := holdFile(t, folders[1])
	all := map[string]*repoSync{}
	d.refreshFolders()
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.syncWorktrees(all) // It ends early, because the next look finds something new.
		d.syncWorktrees(all)
	}()
	held := holdBetween(t, folders[1], pipe)
	runGitCmd(t, folders[0], "worktree", "add", "--detach", fresh)
	d.refreshFolders()
	letGo(t, held)
	<-done
	var order []string
	made := map[string]time.Time{}
	for _, folder := range []string{other, folders[0], folders[1], folders[2], fresh} {
		fi, err := os.Stat(filepath.Join(folder, ".mcp.json"))
		noErr(t, err)
		order, made[folder] = append(order, folder), fi.ModTime()
	}
	slices.SortStableFunc(order, func(a, b string) int { return made[a].Compare(made[b]) })
	if want := []string{other, folders[0], folders[1], fresh, folders[2]}; !slices.Equal(order, want) {
		t.Errorf("the order was\n%v, want\n%v", order, want)
	}
}

func TestWhichFoldersAPassVisits(t *testing.T) {
	settings, other := &manifest.Manifest{}, &manifest.Manifest{}
	set := func(folders ...string) map[string]bool {
		m := map[string]bool{}
		for _, f := range folders {
			m[f] = true
		}
		return m
	}
	past, future := time.Now().Add(-time.Minute), time.Now().Add(time.Minute)
	for _, tc := range []struct {
		name           string
		before         repoSync
		found          map[string]int64
		settings       *manifest.Manifest
		first, skipped map[string]bool // nil without a pass
		repairs, waits bool            // the pass is a repair, and one is still to come
	}{
		{"the first look", repoSync{}, map[string]int64{"/a": 1}, settings, set(), set(), false, false},
		{"no change", repoSync{worktrees: map[string]int64{"/a": 1}, right: set("/", "/a")}, map[string]int64{"/a": 1}, settings, nil, nil, false, false},
		{"a new worktree", repoSync{worktrees: map[string]int64{"/a": 1}, right: set("/", "/a")}, map[string]int64{"/a": 1, "/b": 2}, settings,
			set("/b"), set("/", "/a"), false, true},
		{"another worktree at the old place", repoSync{worktrees: map[string]int64{"/a": 1}, right: set("/", "/a")}, map[string]int64{"/a": 2}, settings,
			set("/a"), set("/", "/a"), false, true},
		{"a worktree goes", repoSync{worktrees: map[string]int64{"/a": 1}, right: set("/", "/a")}, map[string]int64{}, settings, nil, nil, false, true},
		{"a worktree goes, and a folder misses files", repoSync{worktrees: map[string]int64{"/a": 1}, right: set("/a"), wrong: set("/"), next: future}, map[string]int64{}, settings,
			set(), set("/a"), false, true},
		{"nothing changed for some time", repoSync{worktrees: map[string]int64{}, right: set("/"), repair: past}, map[string]int64{}, settings, set(), set(), true, false},
		{"that time is not over", repoSync{worktrees: map[string]int64{}, right: set("/"), repair: future}, map[string]int64{}, settings, nil, nil, false, true},
		{"a change in the middle of a repair",
			repoSync{worktrees: map[string]int64{"/a": 1}, right: set("/", "/a", "/c"), pass: &syncPass{repair: true, right: set("/"), wrong: set("/a"), first: set()}},
			map[string]int64{"/a": 1, "/b": 2}, settings, set("/b"), set("/", "/c"), false, true},
		{"a change in the middle of the first pass",
			repoSync{worktrees: map[string]int64{"/a": 1}, pass: &syncPass{right: set("/"), first: set("/c")}},
			map[string]int64{"/a": 1, "/b": 2}, settings, set("/b", "/c"), set("/"), false, true},
		{"a folder misses files, but it is too soon", repoSync{worktrees: map[string]int64{}, settings: settings, wrong: set("/"), next: future}, map[string]int64{}, settings, nil, nil, false, false},
		{"it is time for the next try", repoSync{worktrees: map[string]int64{}, settings: settings, right: set("/a"), wrong: set("/"), next: past}, map[string]int64{}, settings,
			set(), set("/a"), false, false},
		{"new settings", repoSync{worktrees: map[string]int64{}, settings: settings, wrong: set("/"), next: future}, map[string]int64{}, other, set(), set(), false, false},
	} {
		s := tc.before
		s.update(tc.found, false, tc.settings, time.Hour)
		if waits := !s.repair.IsZero(); waits != tc.waits || (s.pass == nil) != (tc.first == nil) || !maps.Equal(s.worktrees, tc.found) {
			t.Errorf("%s: a repair waits: %v, want %v; pass %+v", tc.name, waits, tc.waits, s.pass)
		} else if p := s.pass; p != nil && (!maps.Equal(p.first, tc.first) || !maps.Equal(p.right, tc.skipped) || p.repair != tc.repairs) {
			t.Errorf("%s: %+v", tc.name, p)
		}
	}
}

// A pass can have work that is in none of the folders, such as the receipts of what a new worktree got at once. Like
// every other try, it does not come at each look when something is wrong.
func TestPassWithoutAFolder(t *testing.T) {
	settings, right := &manifest.Manifest{}, map[string]bool{"/": true}
	for _, tc := range []struct {
		name string
		s    repoSync
		want bool
	}{
		{"everything is right", repoSync{}, true},
		{"the worktrees changed too", repoSync{worktrees: map[string]int64{"/a": 1}}, true},
		{"a folder misses files, and the next try is not due", repoSync{wrong: map[string]bool{"/a": true}, next: time.Now().Add(time.Hour)}, false},
	} {
		s := tc.s
		if s.worktrees == nil {
			s.worktrees = map[string]int64{}
		}
		s.settings, s.right = settings, right
		s.update(map[string]int64{}, true, settings, time.Hour)
		if s.pass != nil != tc.want || tc.want && !maps.Equal(s.pass.right, right) {
			t.Errorf("%s: the pass is %+v", tc.name, s.pass)
		}
	}
}

// T3 Code empties the folder of a worktree and then removes it. When a file comes back in the meantime, that
// fails, and T3 Code puts everything back.
func TestRepairLeavesAFolderThatSomebodyEmpties(t *testing.T) {
	folders := realRepo(t, "a", "b")
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, watched(folders[0]))
	all, longAgo := map[string]*repoSync{}, time.Now().Add(-time.Hour)
	repair := func() {
		t.Helper()
		d.refreshFolders()
		if s := all["web-app"]; s != nil {
			s.repair = time.Now()
		}
		d.syncWorktrees(all)
	}
	repair()
	for _, folder := range folders {
		if !hasFiles(folder)() {
			t.Fatalf("%s has only %v", folder, configFiles(folder))
		}
		for _, name := range []string{".mcp.json", ".opencode"} {
			noErr(t, os.RemoveAll(filepath.Join(folder, name)))
		}
	}
	for _, folder := range folders[:2] {
		noErr(t, os.Chtimes(folder, longAgo, longAgo))
	}
	repair()
	if got := []int{len(configFiles(folders[0])), len(configFiles(folders[1])), len(configFiles(folders[2]))}; !slices.Equal(got, []int{2, 2, 0}) {
		t.Fatalf("files after the repair: %v, want 2 2 0", got)
	}
	if entries, err := os.ReadDir(folders[2]); err != nil || len(entries) != 2 { // .git and README.md
		t.Fatalf("something new is in the folder that somebody empties: %v, %v", entries, err)
	}
	if all["web-app"].repair.IsZero() || len(all["web-app"].wrong) != 0 {
		t.Fatalf("the folder has to get one more look, and it is nobody's problem: %+v", all["web-app"])
	}
	noErr(t, os.Chtimes(folders[2], longAgo, longAgo))
	if repair(); !hasFiles(folders[2])() {
		t.Fatal("nobody removed the folder, but its files are still missing")
	}
}
