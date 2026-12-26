package migrate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// After a disconnect without cleaning, the files of a folder keep the entries of MCPScope, and MCPScope remembers
// them under the name of the repository. Another folder got this name as soon as it was free. Then a
// disconnect of the new one took the entries out of the old one too, and showed its files to Git.
func TestANameBelongsToTheFilesThatStayed(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	first, second := s.newRepo("one/web-app"), s.newRepo("two/web-app")
	login := s.worktree(first, "one/web-app-login")
	s.write(filepath.Join(first, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
	s.connect(first, with("notion"))
	s.disconnect("web-app", false)
	stayed, before := s.tree(first, login), s.work()

	_, err := Adopt(s.options(second, func(o *AdoptOptions) { o.Slug = "web-app" }))
	s.mentions(err, "the name web-app belongs to ~/one/web-app, which still has files of MCPScope", "--slug")
	why := "It is called web-app-2, because ~/one/web-app still has files of MCPScope from the time when it was web-app."
	var id string
	for _, change := range []func(*AdoptOptions){dryRun, func(*AdoptOptions) {}} {
		rep := s.connect(second, with("notion"), change)
		if id = rep.BackupID; rep.Slug != "web-app-2" || !slices.Equal(rep.Notes, []string{why}) {
			t.Errorf("%s: %s %q", rep.Mode, rep.Slug, rep.Notes)
		}
	}
	if rep := s.connect(second); rep.Slug != "web-app-2" || len(rep.Notes) != 0 { // it has the name now
		t.Errorf("connected again: %s %q", rep.Slug, rep.Notes)
	}
	s.same("the first folder after a connect", s.tree(first, login), stayed)
	if rep := s.disconnect("web-app-2", true); !rep.Cleaned {
		t.Errorf("%+v", rep.Left)
	}
	s.same("the first folder after a disconnect", s.tree(first, login), stayed)
	s.hidden("after the disconnect", first, login, second)
	s.restore(s.last().ID)
	s.restore(id)
	s.same("after the restores", s.work(), before)

	if rep := s.connect(first); rep.Slug != "web-app" || len(rep.Notes) != 0 {
		t.Errorf("the first folder is called %s now: %q", rep.Slug, rep.Notes)
	}
	if rep := s.disconnect("web-app", true); !rep.Cleaned {
		t.Errorf("%+v", rep.Left)
	}
	if text := s.read(filepath.Join(first, ".mcp.json")); strings.Contains(text, "127.0.0.1") || !strings.Contains(text, "postgres-mcp") {
		t.Errorf("the first folder is not clean: %s", text)
	}
	if rep := s.connect(second); rep.Slug != "web-app" { // nobody needs the name any more
		t.Errorf("the second folder is called %s", rep.Slug)
	}
}

// The files of a worktree that was away at the disconnect are the only ones that stayed. They have to stay hidden
// from Git until its folder is back and somebody cleans it.
func TestANameBelongsToAWorktreeThatIsAway(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	first, second := s.newRepo("one/web-app"), s.newRepo("two/web-app")
	login := s.worktree(first, "one/web-app-login")
	s.connect(first, with("notion"))
	s.must(os.Rename(login, login+"-away"))
	s.disconnect("web-app", true)
	rep := s.connect(second)
	if rep.Slug != "web-app-2" || len(rep.Notes) != 1 || !strings.Contains(rep.Notes[0], "~/one/web-app still has files of MCPScope") {
		t.Errorf("%s %q", rep.Slug, rep.Notes)
	}
	s.disconnect("web-app-2", true)
	s.connect(first)
	s.disconnect("web-app", true) // the worktree is still away
	s.must(os.Rename(login+"-away", login))
	s.hidden("the worktree is back", login)
	s.connect(first)
	if rep := s.disconnect("web-app", true); !rep.Cleaned {
		t.Errorf("%+v", rep.Left)
	}
	if text := s.read(filepath.Join(login, ".mcp.json")); text != "" {
		t.Errorf("the worktree is not clean: %s", text)
	}
}

// Somebody moved the folder, and disconnected the old place. The files that MCPScope still knows are gone with that,
// so the new place can have the name.
func TestAMovedFolderKeepsItsName(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion"))
	moved := filepath.Join(s.home, "work", "web-app")
	s.must(os.Mkdir(filepath.Dir(moved), 0o755))
	s.must(os.Rename(web, moved))
	s.disconnect("web-app", false)
	if rep := s.connect(moved); rep.Slug != "web-app" || len(rep.Notes) != 0 {
		t.Errorf("%s %q", rep.Slug, rep.Notes)
	}
	if rep := s.disconnect("web-app", true); !rep.Cleaned {
		t.Errorf("%+v", rep.Left)
	}
}

// The backup of a restore has the name that the change before it was about, and another folder can have that one
// by then. When its owner had disconnected it since, a restore of this backup connected it again.
func TestARestoreConnectsNoOtherFolder(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	first, second := s.newRepo("one/web-app"), s.newRepo("two/web-app")
	rep := s.restore(s.connect(second, with("notion")).BackupID)
	s.connect(first, with("notion"))
	rep = s.restore(rep.UndoBackupID)
	s.says(rep, "~/two/web-app is called web-app-2 now, because ~/one/web-app has the name web-app")
	s.disconnect("web-app", true)
	clean := s.tree(first)

	rep = s.restore(rep.UndoBackupID)
	if got := sortedKeys(s.settings().Repos); len(got) != 0 {
		t.Errorf("connected: %v", got)
	}
	s.same("the first folder", s.tree(first), clean)
	s.restore(rep.UndoBackupID)
	if got := s.settings().Repos; len(got) != 1 || repoFolder(got["web-app-2"]) != second {
		t.Errorf("only the second folder comes back: %+v", got)
	}
	s.same("the first folder after the undo", s.tree(first), clean)
}

// A disconnect can leave the files of a folder, and MCPScope remembers them for the day when it is connected again. By
// then it can get another name, and MCPScope found nothing under that one. So it took its own server for one of the
// owner as soon as the settings of it had changed, and the files kept their new permissions after a disconnect.
func TestAFolderThatGetsAnotherName(t *testing.T) {
	for what, slug := range map[string]string{"the first one is free again": "web-app", "the owner wants another one": "shop"} {
		t.Run(what, func(t *testing.T) {
			s := newSandbox(t)
			m := catalog("notion")
			m.Servers["playwright"] = manifest.ServerConfig{Transport: "stdio", Command: "playwright-mcp", StdioMode: "direct", AuthTier: "none"}
			s.save(m)
			first, second := s.newRepo("one/web-app"), s.newRepo("two/web-app")
			s.write(filepath.Join(second, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
			before := s.tree(second)
			s.connect(first, with("notion"))
			s.connect(second, with("notion", "playwright"))
			s.disconnect("web-app-2", false)
			s.disconnect("web-app", true)
			s.change(func(m *manifest.Manifest) {
				srv := m.Servers["playwright"]
				srv.Args = []string{"--headless"}
				m.Servers["playwright"] = srv
			})
			stayed := s.tree(second)
			again := func(o *AdoptOptions) { o.Servers, o.Slug = []string{"notion", "playwright"}, slug }
			s.connect(second, again, dryRun)
			s.restore(s.connect(second, again).BackupID)
			s.same("after the restore", s.tree(second), stayed)
			if rep := s.connect(second, again); rep.Slug != slug {
				t.Errorf("it is called %s", rep.Slug)
			}
			if rep := s.disconnect(slug, true); !rep.Cleaned {
				t.Errorf("%+v", rep.Left)
			}
			s.same("after the disconnect", s.tree(second), before)
			if left, _ := os.ReadDir(manifest.ReceiptsDir(s.state)); len(left) != 0 {
				t.Errorf("MCPScope still remembers %v", left)
			}
		})
	}
}

// The files of a worktree can stay after a disconnect too, and later its main folder keeps them. What that one had written
// there before is older, and the plain command that only the worktree had stayed in its files for good.
func TestTheFilesOfADisconnectedWorktree(t *testing.T) {
	s := newSandbox(t)
	m := catalog("notion")
	for _, name := range []string{"playwright", "postgres-local"} {
		m.Servers[name] = manifest.ServerConfig{Transport: "stdio", Command: name, StdioMode: "direct", AuthTier: "none"}
	}
	s.save(m)
	web := s.newRepo("web-app")
	login := s.worktree(web, "web-app-login")
	before := s.tree(web, login)
	main := func(o *AdoptOptions) { o.Servers, o.Vendors = []string{"notion", "postgres-local"}, []string{"claude"} }
	alone := func(o *AdoptOptions) { // it needs another line for Git
		o.Servers, o.Vendors, o.Confirm = []string{"notion", "playwright"}, []string{"claude", "codex"}, []string{"worktree"}
	}
	s.connect(web, main)
	s.connect(login, alone)
	s.disconnect("web-app", false)
	s.disconnect("web-app-login", false)
	s.connect(login, alone)
	if text := s.read(filepath.Join(manifest.ReceiptsDir(s.state), "web-app.json")); strings.Contains(text, login) || !strings.Contains(text, web) {
		t.Errorf("only what is about the worktree belongs to it now: %s", text)
	}
	s.disconnect("web-app-login", false)
	s.connect(web, main)
	if text := s.read(filepath.Join(login, ".mcp.json")); strings.Contains(text, "playwright") || !strings.Contains(text, "/mcp/r/web-app/") {
		t.Errorf("the worktree does not belong to the main folder: %s", text)
	}
	if rep := s.disconnect("web-app", true); !rep.Cleaned {
		t.Errorf("%+v", rep.Left)
	}
	s.same("after the disconnect", s.tree(web, login), before)
	if left, _ := os.ReadDir(manifest.ReceiptsDir(s.state)); len(left) != 0 {
		t.Errorf("MCPScope still remembers %v", left)
	}
}

// On most disks of Linux, Docs-site and docs-site are two folders. While their disk was away, both names led to the same
// repository, so the undo for one of them changed the other one.
func TestTwoNamesOnADiskThatIsAway(t *testing.T) {
	s := newSandbox(t)
	m := catalog()
	m.Repos = map[string]manifest.RepoConfig{"big": {Path: s.at("disk/Docs-site")}, "small": {Path: s.at("disk/docs-site")}}
	for _, slug := range []string{"big", "small"} {
		if got := connectedAt(m, m.Repos[slug].Path); got != slug {
			t.Errorf("%s is %q", m.Repos[slug].Path, got)
		}
	}
}
