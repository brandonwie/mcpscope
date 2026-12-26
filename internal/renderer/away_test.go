package renderer

import (
	"cmp"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// The folder of a worktree can be on another disk, or somebody renamed it. MCPScope called the
// repository clean and showed the files of that worktree to Git, with the access token in them.
func TestAWorktreeThatIsAwayStaysHidden(t *testing.T) {
	r := newSharedRepo(t)
	worktree, elsewhere := filepath.Join(r.home, "web-app-login"), filepath.Join(r.home, "disk/web-app-login")
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", worktree)
	exclude := r.read(".git/info/exclude")
	r.render(Options{})
	move := func(from, to string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	move(worktree, elsewhere)

	// One agent leaves, and the repository stays connected.
	repo := r.m.Repos["web-app"]
	repo.Vendors = []string{"claude", "agy", "opencode"}
	r.m.Repos["web-app"] = repo
	rep, err := CleanAgents(r.m, "web-app", []string{"codex"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	said := func(rep *Report, want string) {
		t.Helper()
		for _, a := range rep.Actions {
			if a.Path == worktree && a.Status == "skipped_missing" && a.Detail == want {
				return
			}
		}
		t.Errorf("the report does not name the worktree: %+v", rep.Actions)
	}
	again := "this worktree is not there now, so the entries of MCPScope stay in its files. To remove them when it is back, connect the repository again"
	said(rep, again)
	said(r.clean(), again+", and then disconnect it")
	if _, err := os.Stat(filepath.Join(r.dir, ".mcp.json")); !os.IsNotExist(err) {
		t.Error("the main folder is not clean", err)
	}

	move(elsewhere, worktree)
	if files := r.shown(worktree); len(files) > 0 {
		t.Errorf("the worktree is back, and Git sees the access token in %v", files)
	}
	r.clean() // the receipt still knows the files, also without connecting again
	for _, rel := range r.configs {
		if _, err := os.Stat(filepath.Join(worktree, rel)); !os.IsNotExist(err) {
			t.Errorf("%s stayed: %v", rel, err)
		}
	}
	if text := r.read(".git/info/exclude"); text != exclude {
		t.Errorf("lines stayed in the exclude file: %q", text)
	}
}

// otherNames returns paths that lead to a folder below the home folder too, and says how they differ. Which ones
// there are depends on the disk.
func (r *sharedRepo) otherNames(dir string) map[string]string {
	r.t.Helper()
	parent, name := filepath.Split(dir)
	link := filepath.Join(r.home, "link-to-"+name)
	r.must(os.Symlink(filepath.Clean(parent), link))
	names := map[string]string{
		"through a link":       filepath.Join(link, name),
		"with other letters":   filepath.Join(parent, strings.ToUpper(name)),
		"in its other form":    strings.ReplaceAll(dir, "\u00e9", "e\u0301"),
		"with all three of it": filepath.Join(link, strings.ToUpper(strings.ReplaceAll(name, "\u00e9", "e\u0301"))),
	}
	want, err := os.Stat(dir)
	r.must(err)
	maps.DeleteFunc(names, func(_, path string) bool {
		got, err := os.Stat(path)
		return path == dir || err != nil || !os.SameFile(got, want)
	})
	return names
}

// A folder that is there has one place on the disk, whatever its path looks like. One that is away has only its path.
func TestSameFolder(t *testing.T) {
	r := newSharedRepo(t)
	disk := filepath.Join(r.home, "disk")
	dir := filepath.Join(disk, "caf\u00e9", "login")
	r.must(os.MkdirAll(dir, 0o755))
	names := r.otherNames(dir)
	r.must(os.Symlink("disk/caf\u00e9", filepath.Join(r.home, "relative")))
	names["through a relative link"] = filepath.Join(r.home, "relative", "login")
	r.must(os.Symlink("loop", filepath.Join(r.home, "loop")))
	other := filepath.Join(disk, "caf\u00e9", "signup")
	for _, away := range []bool{false, true} {
		if away {
			r.must(os.Rename(disk, disk+"-away"))
			r.must(os.MkdirAll(filepath.Join(r.home, "signup"), 0o755))
			// Most disks of Linux have room for both. A worktree that is away can be on another one, so it can come back.
			loud := filepath.Join(disk, "caf\u00e9", "LOGIN")
			if _, folds := names["with other letters"]; !folds && SameFolder(dir, loud) {
				t.Errorf("%q is another folder on this disk", loud)
			}
			if find := comesBack([]string{other, dir}); find(loud) != dir || find(filepath.Dir(loud)) != "" {
				t.Errorf("%q can be the same folder: %q", loud, find(loud))
			}
		}
		for what, name := range names {
			if !SameFolder(dir, name) || !SameFolder(name, dir) {
				t.Errorf("%s, away: %t: %q", what, away, name)
			}
			if SameFolder(other, name) || SameFolder(name, r.home) || SameFolder(filepath.Dir(name), dir) {
				t.Errorf("%s, away: %t: %q is another folder", what, away, name)
			}
		}
		for _, path := range []string{"", "login", filepath.Join(r.home, "loop", "login"), filepath.Join(r.home, "signup")} {
			if SameFolder(dir, path) {
				t.Errorf("away: %t: %q is another folder", away, path)
			}
		}
	}
}

// Git writes down where a worktree is, and MCPScope does too. The two can use other names for the same folder: somebody
// made a link in its place, or typed other letters. Then MCPScope did not know that such a worktree was only away. It
// said that everything is clean, and when the disk was back, Git showed the files with the access token in them.
func TestAWorktreeThatIsAwayUnderAnotherName(t *testing.T) {
	for _, what := range []string{"through a link", "with other letters", "in its other form", "with all three of it"} {
		t.Run(what, func(t *testing.T) {
			r := newSharedRepo(t)
			disk := filepath.Join(r.home, "disk")
			worktree := filepath.Join(disk, "caf\u00e9")
			runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", worktree)
			r.write("../disk/caf\u00e9/.mcp.json", `{"mcpServers": {"postgres-local": `+r.postgres+`}}`)
			name, there := r.otherNames(worktree)[what]
			if !there {
				t.Skip("this disk tells the two names apart")
			}
			before, lost := r.files(), keeps(t)
			noted, err := filepath.Glob(filepath.Join(r.dir, ".git/worktrees/*/gitdir"))
			r.must(err)
			r.render(Options{})
			r.must(os.WriteFile(noted[0], []byte(name+"/.git\n"), 0o644))

			r.must(os.Rename(disk, disk+"-away"))
			if left := leftOf(r.clean()); len(left) != 1 || left[0].Status != "skipped_missing" || len(lost) > 0 {
				t.Errorf("the report does not say that the worktree is away: %+v %v", left, lost)
			}
			r.must(os.Rename(disk+"-away", disk))
			if files := r.shown(worktree); len(files) > 0 {
				t.Errorf("the worktree is back, and Git sees the access token in %v", files)
			}
			r.clean()
			r.must(os.WriteFile(noted[0], []byte(before[noted[0]]), 0o644))
			r.same("after the clean", r.files(), before)
		})
	}
}

// Git forgets a worktree that somebody removed. Then nobody waits for its folder any more.
func TestAWorktreeThatIsRemovedLeavesNothing(t *testing.T) {
	r := newSharedRepo(t)
	worktree := filepath.Join(r.home, "web-app-login")
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", worktree)
	exclude := r.read(".git/info/exclude")
	r.render(Options{})
	runGit(t, r.dir, "worktree", "remove", "--force", worktree)
	for _, a := range r.clean().Actions {
		if a.Status != "removed" {
			t.Errorf("%+v", a)
		}
	}
	if text := r.read(".git/info/exclude"); text != exclude {
		t.Errorf("lines stayed in the exclude file: %q", text)
	}
	if _, err := os.Stat(filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")); !os.IsNotExist(err) {
		t.Error("the receipts stayed", err)
	}
}

// When the computer goes down while Git writes its small files, they can be empty later, and Git does not work in that
// worktree until somebody repairs it. MCPScope called the repository clean, and showed the files there to Git, with the
// access token in them.
func TestAWorktreeThatGitCannotRead(t *testing.T) {
	empty := func(text string, names ...string) func(meta, dir string) (err error) {
		return func(meta, _ string) (err error) {
			for _, name := range names {
				err = errors.Join(err, os.WriteFile(filepath.Join(meta, name), []byte(text), 0o644))
			}
			return err
		}
	}
	closed := func(name string) func(meta, dir string) error {
		return func(meta, _ string) error { return os.Chmod(filepath.Join(meta, name), 0) }
	}
	for name, c := range map[string]struct {
		folder string // of the worktree
		damage func(meta, dir string) error
		stays  bool // the entries, because Git cannot say what it shares
		repair bool // MCPScope knows the command for it
	}{
		"no way to the shared folder":     {"web-app-login", empty("", "commondir"), true, true},
		"zeros on the disk":               {"web-app-login", empty("\x00\x00\x00\x00\x00\x00", "commondir"), true, true},
		"nobody may read it":              {"web-app-login", closed("commondir"), true, true},
		"no branch":                       {"web-app-login", empty("", "HEAD"), true, false},
		"no way to the worktree":          {"web-app-login", empty("", "gitdir"), false, false},
		"nothing in any of them":          {"web-app-login", empty("", "commondir", "HEAD", "gitdir"), true, false},
		"nobody may look":                 {"web-app-login", closed("."), false, false},
		"nobody may look, inside":         {"web-app/.worktrees/login", closed("."), true, false},
		"no way to the repository at all": {"web-app-login", func(_, dir string) error { return os.WriteFile(filepath.Join(dir, ".git"), nil, 0o644) }, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Skip("root may read everything")
			}
			r := newSharedRepo(t)
			dir, meta := filepath.Join(r.home, c.folder), filepath.Join(r.dir, ".git", "worktrees", filepath.Base(c.folder))
			runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", dir)
			exclude, was := r.read(".git/info/exclude"), map[string][]byte{}
			for _, file := range []string{filepath.Join(meta, "commondir"), filepath.Join(meta, "HEAD"), filepath.Join(meta, "gitdir"), filepath.Join(dir, ".git")} {
				text, err := os.ReadFile(file)
				r.must(err)
				was[file] = text
			}
			r.render(Options{})
			r.must(c.damage(meta, dir))
			check, err := Render(r.m, Options{CheckOnly: true})
			r.must(err)
			repair := ""
			for _, a := range check.Actions {
				repair = cmp.Or(repair, a.Repair)
			}
			rep, err := CleanRepo(r.m, "web-app")
			r.must(err)
			for _, rel := range r.configs {
				_, err := os.Stat(filepath.Join(dir, rel))
				named := slices.ContainsFunc(rep.Actions, func(a Action) bool {
					return strings.HasPrefix(filepath.Join(dir, rel), a.Path) && strings.HasSuffix(a.Detail, ", so the entries of MCPScope stay in it")
				})
				if (err == nil) != c.stays || named != c.stays || rep.Refused != c.stays {
					t.Errorf("%s: %v %+v", rel, err, rep)
				}
			}
			if !c.repair {
				r.must(os.Chmod(meta, 0o755))
				for file, text := range was {
					r.must(os.WriteFile(file, text, 0o644))
				}
			} else if out, err := exec.Command("sh", "-c", repair).CombinedOutput(); err != nil || repair == "" {
				t.Errorf("%s: %v %s", repair, err, out)
			}
			if files := r.shown(dir); len(files) > 0 {
				t.Errorf("Git works again, and it sees the access token in %v", files)
			}
			r.clean()
			if text := r.read(".git/info/exclude"); text != exclude || r.record() != "" {
				t.Errorf("at the end: %q %s", text, r.record())
			}
			if out, err := exec.Command("git", "-C", dir, "status", "--short").CombinedOutput(); err != nil || len(out) > 0 {
				t.Errorf("%v %s", err, out)
			}
		})
	}
}

// A stop can come after a config file and before its receipt. Then the file is newer than the receipt says,
// but nobody else changed it. MCPScope said so about Codex, and it did not write there any more.
func TestAStopBeforeTheReceipts(t *testing.T) {
	r := newSharedRepo(t)
	r.m.Servers["playwright"] = manifest.ServerConfig{Transport: "stdio", StdioMode: "direct", Command: "playwright"}
	servers := r.m.Repos["web-app"].Servers
	servers["playwright"] = manifest.ServerToggle{Enabled: true}
	r.render(Options{})
	receipts := filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")
	for _, change := range []struct {
		what string
		make func()
	}{
		{"another address", func() { r.m.Broker.BaseURL = "http://127.0.0.1:18999" }},
		{"a command that is off", func() { servers["playwright"] = manifest.ServerToggle{} }},
		{"a command that is on again", func() { servers["playwright"] = manifest.ServerToggle{Enabled: true} }},
	} {
		before, err := os.ReadFile(receipts)
		if err != nil {
			t.Fatal(err)
		}
		change.make()
		r.render(Options{})
		if err := os.WriteFile(receipts, before, 0o600); err != nil {
			t.Fatal(err)
		}
		rep, err := Render(r.m, Options{EnsureExclude: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range rep.Actions {
			if a.Status != "unchanged" || a.Detail != "" {
				t.Errorf("%s: %s %s %q", change.what, a.Path, a.Status, a.Detail)
			}
		}
	}
}

// Without its receipts, MCPScope called a repository clean, and the entry of a local server stayed.
func TestCleanWithoutTheReceipts(t *testing.T) {
	r := newSharedRepo(t)
	r.m.Servers["playwright"] = manifest.ServerConfig{Transport: "stdio", StdioMode: "direct", Command: "playwright"}
	r.m.Repos["web-app"].Servers["playwright"] = manifest.ServerToggle{Enabled: true}
	r.ownFiles()
	r.write(".git/info/exclude", "*.log\n/.mcp.json.bak\n")
	r.render(Options{Takeover: true})
	if err := os.Remove(filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")); err != nil {
		t.Fatal(err)
	}
	r.clean()
	for _, rel := range r.configs {
		if text := r.read(rel); strings.Contains(text, "playwright") || strings.Contains(text, "/mcp/r/") {
			t.Errorf("%s still has entries of MCPScope: %s", rel, text)
		}
	}
	if text := r.read(".mcp.json"); !strings.Contains(text, r.postgres) {
		t.Errorf("the server of the owner is gone: %s", text)
	}
	if text := r.read(".git/info/exclude"); text != "*.log\n/.mcp.json.bak\n" {
		t.Errorf("the lines for Git: %q", text)
	}
}

// Version 0.3 did not note its lines for Git. They stayed, and MCPScope called the repository clean. But a
// line that was there before MCPScope is the owner's.
func TestTheLinesForGitGoAway(t *testing.T) {
	r := newSharedRepo(t)
	const exclude, mine = ".git/info/exclude", "*.log\n"
	asVersion03 := func() {
		receipts := filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")
		files := readJSON(t, receipts)
		delete(files, filepath.Join(r.dir, exclude))
		if err := os.WriteFile(receipts, encode(files), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for when, after := range map[string]func(){
		"at once":            asVersion03,
		"after a new render": func() { asVersion03(); r.render(Options{}) },
	} {
		r.write(exclude, mine)
		r.render(Options{})
		after()
		r.clean()
		if text := r.read(exclude); text != mine {
			t.Errorf("%s: %q", when, text)
		}
	}
	r.write(exclude, "/.mcp.json\n"+mine)
	r.render(Options{})
	repo := r.m.Repos["web-app"]
	repo.Vendors = []string{"claude"}
	r.m.Repos["web-app"] = repo
	if _, err := CleanAgents(r.m, "web-app", []string{"codex", "agy", "opencode"}, Options{}); err != nil {
		t.Fatal(err)
	}
	r.render(Options{})
	r.clean()
	if text := r.read(exclude); text != "/.mcp.json\n"+mine {
		t.Errorf("the line of the owner: %q", text)
	}
}

// The entry of a worktree can go away while its files stay, and then they belong to the main folder. The
// lines for them stayed for good, because only the receipts of the worktree know which ones are MCPScope's.
func TestTheLinesOfAWorktreeGoAwayWithTheMainFolder(t *testing.T) {
	r := newSharedRepo(t)
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", filepath.Join(r.home, "web-app-login"))
	r.write(".git/info/exclude", "/.mcp.json\n")
	main := r.m.Repos["web-app"]
	alone := main
	alone.Path, alone.Worktrees = "$HOME/web-app-login", "none"
	r.m.Repos = map[string]manifest.RepoConfig{"web-app-login": alone}
	r.render(Options{})
	r.m.Repos = map[string]manifest.RepoConfig{"web-app": main}
	r.render(Options{})
	r.clean()
	if text := r.read(".git/info/exclude"); text != "/.mcp.json\n" { // it was there before MCPScope
		t.Errorf("%q", text)
	}
}

// Two connected folders of a repository share the lines. When neither of them uses Claude Code any more, a
// file that the owner makes later must not be hidden from Git.
func TestTheLastFolderTakesTheSharedLineBack(t *testing.T) {
	for _, order := range [][]string{{"web-app", "web-app-login"}, {"web-app-login", "web-app"}} {
		r := newSharedRepo(t)
		runGit(t, r.dir, "worktree", "add", "-q", "-b", "login", filepath.Join(r.home, "web-app-login"))
		main := r.m.Repos["web-app"]
		main.Worktrees = "none"
		login := main
		login.Path = "$HOME/web-app-login"
		r.m.Repos = map[string]manifest.RepoConfig{"web-app": main}
		r.render(Options{})
		r.m.Repos["web-app-login"] = login
		r.render(Options{})
		for i, slug := range order {
			next, repo := *r.m, r.m.Repos[slug]
			repo.Vendors = []string{"codex"}
			next.Repos = maps.Clone(r.m.Repos)
			next.Repos[slug] = repo
			if rep, err := RenderChange(r.m, &next, slug, r.opts); err != nil || rep.Refused {
				t.Fatalf("%s: %+v %v", slug, rep, err)
			}
			r.m = &next
			if hidden := hasLine(r.read(".git/info/exclude"), "/.mcp.json"); hidden != (i == 0) {
				t.Errorf("%v: after %s the line is there: %t", order, slug, hidden)
			}
		}
	}
}
