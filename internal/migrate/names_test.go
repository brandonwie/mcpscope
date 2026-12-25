package migrate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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
