package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// The service runs for weeks. A colleague's rule in .gitignore, or a file that somebody adds to Git, came after it had
// looked at the folder, and nobody heard of it before its next start.
func TestTheServiceHearsWhenGitCanSeeOtherFiles(t *testing.T) {
	folders := realRepo(t, "a", "b")
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, watched(folders[0]))
	d.retries = []time.Duration{time.Hour} // so only the change of a folder begins a pass
	all := map[string]*repoSync{}
	look := func() string {
		t.Helper()
		d.refreshFolders()
		d.syncWorktrees(all)
		told := d.health(true)["unwritten"].([]broker.Unwritten)
		if len(told) == 0 {
			return ""
		}
		return told[0].Problem
	}
	// later is a look after the pause between two such passes.
	later := func() string {
		t.Helper()
		all["web-app"].again = time.Time{}
		return look()
	}
	if told := look() + later() + later(); told != "" || !hasFiles(folders[2])() {
		t.Fatalf("nothing is wrong: %s", told)
	}

	rules := filepath.Join(folders[2], ".gitignore")
	noErr(t, os.WriteFile(rules, []byte("!.mcp.json\n"), 0o600))
	if told := look(); !strings.HasPrefix(told, filepath.Join(folders[2], ".mcp.json")+": Git sees this file with the access token") {
		t.Errorf("after a new rule: %q", told)
	}
	noErr(t, os.Remove(rules))
	if told := look(); told == "" {
		t.Error("Git writes its index all day, and one more pass has to wait")
	}
	if told := later(); told != "" {
		t.Errorf("the rule is gone: %s", told)
	}
	runGitCmd(t, folders[1], "add", "-f", ".mcp.json")
	if told := later(); !strings.HasPrefix(told, filepath.Join(folders[1], ".mcp.json")+": Git tracks this file with the access token") {
		t.Errorf("after git add: %q", told)
	}
	runGitCmd(t, folders[1], "rm", "-q", "--cached", ".mcp.json")
	if told := later(); told != "" {
		t.Errorf("the file is out of Git: %s", told)
	}

	exclude := filepath.Join(folders[0], ".git", "info", "exclude")
	noErr(t, os.WriteFile(exclude, nil, 0o600))
	told := later()
	if lines, err := os.ReadFile(exclude); told != "" || !strings.Contains(string(lines), "/.mcp.json") {
		t.Errorf("nothing hides the files any more: %q %q %v", told, lines, err)
	}
}

// Only a folder with config files is worth a pass, and one that is there already does the work too.
func TestLookAgain(t *testing.T) {
	settings := &manifest.Manifest{}
	set := func(folders ...string) map[string]bool {
		m := map[string]bool{}
		for _, folder := range folders {
			m[folder] = true
		}
		return m
	}
	// looks("/a1", "/b2") found the state 1 in /a and the state 2 in /b.
	looks := func(found ...string) map[string]gitLook {
		m := map[string]gitLook{}
		for _, f := range found {
			m[f[:2]] = gitLook{state: f[2:]}
		}
		return m
	}
	for _, tc := range []struct {
		name  string
		s     repoSync
		now   map[string]gitLook
		right map[string]bool // the folders that the pass leaves out, nil without a pass
	}{
		{"the first look", repoSync{}, looks("/a1"), nil},
		{"nothing changed", repoSync{git: looks("/a1"), right: set("/a")}, looks("/a1"), nil},
		{"one of two", repoSync{git: looks("/a1", "/b1"), right: set("/a", "/b")}, looks("/a1", "/b2"), set("/a")},
		{"one that misses files", repoSync{git: looks("/a1", "/b1"), right: set("/a"), wrong: set("/b")}, looks("/a1", "/b2"), set("/a")},
		{"a folder that no pass looks at", repoSync{git: looks("/a1"), right: set("/a")}, looks("/a1", "/b2"), nil},
		{"too early", repoSync{git: looks("/a1"), right: set("/a"), again: time.Now().Add(time.Hour)}, looks("/a2"), nil},
	} {
		tc.s.lookAgain(tc.now, settings, time.Hour)
		if p := tc.s.pass; (p == nil) != (tc.right == nil) || p != nil && (!p.repair || len(p.right) != len(tc.right) || !p.right["/a"] || p.git["/a"].state != "1" || len(p.git) != 1) {
			t.Errorf("%s: %+v", tc.name, p)
		}
	}

	pass := &syncPass{}
	s := repoSync{git: looks("/a1"), right: set("/a"), pass: pass}
	s.lookAgain(looks("/a2"), settings, 0)
	if s.pass != pass || s.git["/a"].state != "1" {
		t.Errorf("the pass at work can be past the folder: %+v", s)
	}
}

// A look can begin before a pass and end after it. And whoever removes one worktree often removes more of them, so
// that alone begins no pass.
func TestLookForRules(t *testing.T) {
	folder := t.TempDir()
	rules := filepath.Join(folder, ".gitignore")
	noErr(t, os.WriteFile(rules, []byte("!.mcp.json\n"), 0o600))
	look := gitLook{files: []string{rules}, state: "as it was"}
	later, gone := look, filepath.Join(folder, "gone")
	later.at = time.Now().Add(time.Hour)
	for name, tc := range map[string]struct {
		folder string
		last   gitLook
		news   bool
	}{
		"a look after the pass":      {folder, look, true},
		"a pass after the look":      {folder, later, false},
		"a folder that is not there": {gone, look, false},
	} {
		d, f := &Daemon{manifest: &manifest.Manifest{}}, &repoFolder{git: map[string]gitLook{tc.folder: tc.last}}
		d.folders = map[string]*repoFolder{folder: f}
		d.lookForRules(folder, f)
		if now := d.gitLooks(folder)[tc.folder]; (now.state != "as it was") != tc.news || len(now.files) != 1 {
			t.Errorf("%s: %+v", name, now)
		}
	}
}
