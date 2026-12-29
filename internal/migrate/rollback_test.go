package migrate

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/renderer"
)

// failingLast makes the last step of a change fail, and calls later before each step of the rollback.
func (s *sandbox) failingLast(last int, atFailure func(), later func(step int), change func() error) error {
	s.Helper()
	old := atStep
	defer func() { atStep = old }()
	atStep = func(n int) error {
		if n != last {
			return nil
		}
		atStep = func(step int) error { later(step); return nil }
		atFailure()
		return errors.New("the disk is full")
	}
	return change()
}

// A rollback can fail too. The error said which file was the first in its way, and not which files are
// different now.
func TestARollbackNamesWhatDidNotGoBack(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write everywhere")
	}
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	codex, claude := filepath.Join(web, ".codex", "config.toml"), filepath.Join(web, ".mcp.json")
	s.write(codex, "model = \"o3\"\n")
	s.write(claude, `{"mcpServers": {`+postgresEntry+`}}`)
	before := s.work()
	closed := filepath.Dir(codex)
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })

	err := s.failingLast(4, func() { s.must(os.Chmod(closed, 0o500)) }, func(int) {}, func() error {
		_, err := Adopt(s.options(web, with("notion")))
		return err
	})
	id := s.last().ID
	s.mentions(err, "the disk is full", "~/web-app/.codex/config.toml", "permission denied", id, "mcpscope restore "+id)
	if text := err.Error(); strings.Contains(text, "nothing was changed") || strings.Contains(text, ".mcp.json") {
		t.Errorf("the error is not exact: %v", err)
	}
	if text := s.read(claude); strings.Contains(text, "127.0.0.1") {
		t.Errorf("the other files did not go back: %s", text)
	}

	s.must(os.Chmod(closed, 0o700))
	if rep := s.restore(id); len(rep.Skipped) != 0 {
		t.Errorf("%q", rep.Skipped)
	}
	s.same("after the restore", s.work(), before)
}

// Nobody looked whether everything was as before. The error said that nothing was changed, and the only
// copy of the files went away.
func TestARollbackLooksAtTheResult(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	claude := filepath.Join(web, ".mcp.json")
	s.write(claude, `{"mcpServers": {`+postgresEntry+`}}`)
	// This rollback restores the original permissions even when another
	// program replaced the text. A private umask would skip that write.
	s.must(os.Chmod(claude, 0o644))
	err := s.failingLast(4, func() {}, func(int) {
		s.write(claude, "{}\n") // another program writes it all the time
	}, func() error {
		_, err := Adopt(s.options(web, with("notion")))
		return err
	})
	s.mentions(err, "the disk is full", "~/web-app/.mcp.json: somebody else changed it at the same time, so it stays as it is now. What was there before is in ~/.mcpscope/backups/"+s.last().ID+"/objects/")
	if strings.Contains(err.Error(), "nothing was changed") || strings.Contains(err.Error(), "mcpscope restore") {
		t.Errorf("the error is not exact: %v", err)
	}
	_, copied, _ := strings.Cut(err.Error(), "What was there before is in ~")
	if text := s.read(s.home + copied); !strings.Contains(text, "postgres-mcp") || s.read(claude) != "{}\n" {
		t.Errorf("%q, and the copy is %q", s.read(claude), text)
	}
}

// A file of the owner can be in the place of one that MCPScope made: the folder is a link now.
func TestARollbackNeverWritesThroughANewLink(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	mine := filepath.Join(s.home, "shared", "opencode")
	s.write(filepath.Join(mine, "opencode.json"), `{"theme": "mine"}`)
	shared, folder := s.tree(mine), filepath.Join(web, ".opencode")
	err := s.failingLast(4, func() {
		s.must(os.RemoveAll(folder))
		s.must(os.Symlink(mine, folder))
	}, func(int) {}, func() error {
		_, err := Adopt(s.options(web, with("notion")))
		return err
	})
	s.mentions(err, "the disk is full", "~/web-app/.opencode/opencode.json")
	s.same("the folder of the owner", s.tree(mine), shared)
}

// meanwhile lets somebody else work right before one step of a change.
func (s *sandbox) meanwhile(step int, work func(), change func()) {
	s.Helper()
	old, worked := atStep, false
	defer func() { atStep = old }()
	atStep = func(n int) error {
		if n == step && !worked {
			worked = true
			work()
		}
		return old(n)
	}
	change()
	if !worked {
		s.Fatalf("the change has no step %d", step)
	}
}

// lastStep makes a change and returns the number of its last step.
func (s *sandbox) lastStep(change func()) (last int) {
	old := atStep
	defer func() { atStep = old }()
	atStep = func(n int) error { last = max(last, n); return nil }
	change()
	return last
}

// Somebody can change an entry of MCPScope too while a change runs. It stayed in the file when the change failed, with the
// access token in it, and the line that hides it from Git went away.
func TestARollbackShowsNoTokenToGit(t *testing.T) {
	for name, c := range map[string]struct {
		work func(s *sandbox, web string)
		stay string // the config file that does not go back
	}{
		"nobody works there": {func(*sandbox, string) {}, ""},
		"somebody adds a timeout": {func(s *sandbox, _ string) {
			s.edit("web-app/.mcp.json", `"type": "http"`, `"timeout": 60000, "type": "http"`)
		}, ""},
		"Codex saves an answer": {func(s *sandbox, web string) {
			file := filepath.Join(web, ".codex", "config.toml")
			s.write(file, s.read(file)+"\n[mcp_servers.linear.tools.search]\napproval_mode = \"approve\"\n")
		}, ""},
		"a file comes into the folder of a link": {func(s *sandbox, web string) {
			s.write(filepath.Join(web, ".codex", "prompts", "review.md"), "mine\n")
		}, ".codex/config.toml"},
		"somebody writes a comment into it": {func(s *sandbox, web string) {
			s.edit("web-app/.opencode/opencode.json", "{", "{ // mine")
		}, ".opencode/opencode.json"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("linear", "notion"))
			web := s.newRepo("web-app")
			if name == "a file comes into the folder of a link" {
				s.write(s.at("dotfiles/codex/config.toml"), "model = \"o3\"\n")
				s.must(os.Symlink(s.at("dotfiles/codex"), filepath.Join(web, ".codex")))
			}
			s.write(filepath.Join(web, ".opencode", "opencode.json"), `{"theme": "dark"}`)
			before, exclude := s.work(), s.read(s.at("web-app/.git/info/exclude"))
			err := s.failingLast(4, func() { c.work(s, web) }, func(int) {}, func() error {
				_, err := Adopt(s.options(web, with("linear", "notion"), takeover))
				return err
			})
			if s.hidden("after the rollback", web); c.stay == "" {
				s.mentions(err, "nothing was changed", "the disk is full")
				s.same("after the rollback", s.work(), before)
				return
			}
			s.mentions(err, "so it stays as it is now. The entries of MCPScope and its access token are still in it", "~/web-app/.git/info/exclude still hides /"+c.stay+" from Git.")
			if got, want := s.read(s.at("web-app/.git/info/exclude")), exclude+renderer.TempLine+"\n/"+c.stay+"\n"; got != want {
				t.Errorf("got  %q\nwant %q", got, want)
			}
			s.restore(s.last().ID)
			s.hidden("after the restore", web)
		})
	}
}

// failingAfter makes a change fail behind its last step, because nobody can save its backup. later comes right before
// the rollback.
func (s *sandbox) failingAfter(last int, later func(), change func() error) error {
	s.Helper()
	if os.Geteuid() == 0 {
		s.Skip("root can write everywhere")
	}
	old := atStep
	defer func() { atStep = old }()
	atStep = func(n int) error {
		if n != last {
			return old(n)
		}
		bundle := filepath.Join(backupsRoot(s.state), s.last().ID)
		s.must(os.Chmod(bundle, 0o500))
		atStep = func(n int) error {
			atStep = old
			s.must(os.Chmod(bundle, 0o700))
			later()
			return old(n)
		}
		return nil
	}
	return change()
}

// busy is a repository with files in which somebody else works at the same time as MCPScope. connect changes each of them,
// and so does work. files are those where a person has to look at it.
func busy(t *testing.T) (s *sandbox, connect func() (*AdoptReport, error), work func(), files map[string]string) {
	t.Helper()
	s = newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	mcp, codex, claude, exclude := ".mcp.json", ".codex/config.toml", ".claude.json", ".git/info/exclude"
	s.write(filepath.Join(web, mcp), "{\n  \"mcpServers\": {\n    "+postgresEntry+",\n    "+notionEntry+"\n  }\n}\n")
	s.write(filepath.Join(web, codex), "# mine\nmodel = \"o3\"\n\n[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n")
	s.write(s.at("dotfiles/claude.json"), "{\n  \"numStartups\": 1,\n  \"mcpServers\": {\n    "+notionEntry+"\n  }\n}\n")
	s.must(os.Symlink(s.at("dotfiles/claude.json"), s.at(claude)))
	s.write(s.at(codex), "[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n")
	s.write(filepath.Join(web, exclude), "*.log\n!important.log\n")
	connect = func() (*AdoptReport, error) {
		return Adopt(s.options(web, takeover, func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} }))
	}
	work = func() {
		s.edit("web-app/"+mcp, "{\n", "{\n  \"inputs\": [\"mine\"],\n")
		s.edit("web-app/"+codex, `model = "o3"`, `model = "o4"`)
		s.edit(claude, `"numStartups": 1`, `"numStartups": 2`)
		s.write(s.at(codex), "[mcp_servers.playwright]\ncommand = \"playwright-mcp\"\n\n"+s.read(s.at(codex)))
		s.edit("web-app/"+exclude, "*.log\n", "*.log\n*.mine\n")
	}
	files = map[string]string{} // Claude Code counts its starts all day, and that is not worth a word
	for _, rel := range []string{"web-app/" + mcp, "web-app/" + codex, codex, "web-app/" + exclude} {
		files[s.at(rel)] = "~/" + rel
	}
	return s, connect, work, files
}

// theirs returns how all files are when only somebody else works in them, and puts them back.
func (s *sandbox) theirs(work func()) map[string]string {
	s.Helper()
	old := s.work()
	work()
	now := s.work()
	for path, text := range old {
		if _, text, _ = strings.Cut(text, " "); now[path] != old[path] {
			s.write(path, text)
		}
	}
	return now
}

// Somebody else can write into a file while MCPScope changes it. A rollback put the old text over that, the backup went
// away, and the error said that nothing was changed.
func TestARollbackKeepsTheWorkOfOthers(t *testing.T) {
	for when, early := range map[string]bool{"before MCPScope wrote": true, "after it": false} {
		t.Run(when, func(t *testing.T) {
			s, connect, work, files := busy(t)
			before, want := s.work(), s.theirs(work)
			fail := func(later func()) error {
				return s.failingAfter(4, later, func() error { _, err := connect(); return err })
			}
			var err error
			if early {
				s.meanwhile(2, work, func() { err = fail(func() {}) })
			} else {
				err = fail(work)
			}
			id := s.last().ID
			s.mentions(err, "permission denied", "not everything is as it was before the change")
			if text := err.Error(); strings.Contains(text, "nothing was changed") || strings.Contains(text, "mcpscope restore") || strings.Count(text, "somebody else") != len(files) {
				t.Errorf("the error is not exact: %v", err)
			}
			for path, file := range files {
				says := file + ": somebody else changed it at the same time, so it stays as it is now. What was there before is in ~"
				_, rest, _ := strings.Cut(err.Error(), says)
				copied, _, _ := strings.Cut(rest, "\n")
				if text := s.read(s.home + copied); !strings.HasPrefix(copied, "/.mcpscope/backups/"+id+"/objects/") || !strings.HasSuffix(before[path], text) || text == "" {
					t.Errorf("the error does not say %q: %v", says, err)
				}
			}
			s.same("after the rollback", s.work(), want)
			if rep := s.restore(id); len(rep.Skipped) != 0 { // nothing of the change is left to take back
				t.Errorf("%q", rep.Skipped)
			}
			s.same("after a restore of its backup", s.work(), want)
		})
	}
}

// A file that comes at the wrong moment can stop a change too. Its owner lost it.
func TestARefusalLeavesTheFileThatIsInTheWay(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	file := filepath.Join(web, ".mcp.json")
	before, mine := s.work(), `{"mcpServers": {"notion": {"command": "my-notion"}}}`
	s.meanwhile(2, func() { s.write(file, mine) }, func() {
		_, err := Adopt(s.options(web, with("notion")))
		s.mentions(err, "mcpscope adopt ~/web-app --servers notion --takeover-foreign", "~/web-app/.mcp.json: somebody else changed it at the same time")
		if text := err.Error(); strings.Contains(text, "nothing was changed") || strings.Contains(text, "What was there before") {
			t.Errorf("the error is not exact: %v", err)
		}
	})
	if s.read(file) != mine {
		t.Errorf("the file of the owner is %q", s.read(file))
	}
	s.must(os.Remove(file))
	s.same("the rest", s.work(), before)
}

// What nobody can take apart stays as somebody else left it: a file that is gone, one that is no config any more, and a
// folder where a link was.
func TestARollbackLeavesWhatItCannotTakeApart(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	claude, codex, opencode := filepath.Join(web, ".mcp.json"), filepath.Join(web, ".codex"), filepath.Join(web, ".opencode", "opencode.json")
	s.write(claude, `{"mcpServers": {`+postgresEntry+`}}`)
	s.write(s.at("dotfiles/codex/config.toml"), "model = \"o3\"\n")
	s.must(os.Symlink(s.at("dotfiles/codex"), codex))
	s.write(opencode, `{"theme": "dark"}`)
	var theirs map[string]string
	err := s.failingLast(4, func() {
		s.must(os.Remove(claude))
		s.write(filepath.Join(codex, "prompts", "review.md"), "mine\n")
		s.write(opencode, "{\n  // mine\n}\n")
		theirs = s.tree(web)
	}, func(int) {}, func() error {
		_, err := Adopt(s.options(web, with("notion"), takeover))
		return err
	})
	s.mentions(err, "~/web-app/.mcp.json: somebody else", "~/web-app/.codex: somebody else", "~/web-app/.opencode/opencode.json: somebody else", "mcpscope restore "+s.last().ID)
	now := s.tree(web)
	for _, path := range []string{claude, filepath.Join(codex, "config.toml"), filepath.Join(codex, "prompts", "review.md"), opencode} {
		if now[path] != theirs[path] {
			t.Errorf("%s\n got  %q\n want %q", path, now[path], theirs[path])
		}
	}
}

// Somebody can make a worktree in the middle of a change. It gets its files too, and a rollback left them there, because the
// backup did not have the new folder.
func TestAWorktreeThatComesDuringAChange(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web, login := s.newRepo("web-app"), s.at("web-app-login")
	var before, connected map[string]string
	err := s.failingLast(4, func() { connected = s.tree(login) }, func(int) {}, func() (err error) {
		s.meanwhile(2, func() {
			s.worktree(web, "web-app-login")
			before = s.tree(login)
		}, func() { _, err = Adopt(s.options(web, with("notion"))) })
		return err
	})
	s.mentions(err, "nothing was changed", "the disk is full")
	if s.same("after the rollback", s.tree(login), before); len(connected) <= len(before) {
		t.Errorf("the worktree got no files: %q", connected)
	}
}

// The renderer can put a link back that a command took away before somebody killed it. That is a write of the change too.
func TestALinkThatAChangeMakesGoesBack(t *testing.T) {
	s := newSandbox(t)
	link := s.at("web-app/.codex")
	s.must(os.MkdirAll(s.at("web-app"), 0o755))
	before := s.tree(s.at("web-app"))
	_, err := withBackup(s.state, BackupRecord{}, func(c *change) error { return c.save("repo_stub", "codex", link) }, func(c *change) error {
		s.must(c.writing(renderer.Write{Agent: "codex", Path: link, Link: "dotfiles"}, func() error { return os.Symlink("dotfiles", link) }))
		return errors.New("the disk is full")
	})
	s.mentions(err, "nothing was changed")
	s.same("after the rollback", s.tree(s.at("web-app")), before)
}

// A link comes back in the place of a folder, and that takes two steps on the disk. When the second one failed, the rollback
// took the work of the first one for that of somebody else.
func TestARollbackAfterHalfOfAStep(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.shareFiles(web)
	id := s.connect(web, with("notion"), takeover).BackupID
	before := s.work()
	s.editBackup(id, func(_ map[string]any, items []map[string]any) {
		for _, item := range items {
			if item["entry_type"] == "symlink" && item["vendor"] == "codex" {
				item["symlink_target"] = strings.Repeat("x", 5000) // no link can be that long
			}
		}
	})
	_, err := Restore(s.state, id)
	s.mentions(err, "nothing was changed", "~/web-app/.codex")
	s.same("after the rollback", s.work(), before)
}

// A write that fails can have made the folder for its file already.
func TestARollbackLeavesNoEmptyFolder(t *testing.T) {
	s := newSandbox(t)
	web := s.newRepo("web-app")
	path := filepath.Join(web, ".agents", "plugins", "mcp_config.json")
	before := s.tree(web)
	_, err := withBackup(s.state, BackupRecord{}, func(c *change) error { return c.save("repo_stub", "agy", path) }, func(c *change) error {
		return c.writing(renderer.Write{Agent: "agy", Path: path, Text: []byte("{}")}, func() error {
			s.must(os.MkdirAll(filepath.Dir(path), 0o755))
			return errors.New("the disk is full")
		})
	})
	s.mentions(err, "nothing was changed", "the disk is full")
	s.same("after the rollback", s.tree(web), before)
}

// Files of the owner can come into the folder that was a link right before the link comes back.
func TestAFileThatComesIntoTheFolderOfALink(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.shareFiles(web)
	id := s.connect(web, with("notion"), takeover).BackupID
	later, folder := filepath.Join(web, ".codex", "prompts.md"), filepath.Join(web, ".codex")
	s.meanwhile(3, func() { s.write(later, "later\n") }, func() {
		s.says(s.restore(id), "~/web-app/.codex did not become a link to ~/shared/codex again, because there are other files in it now.")
	})
	if text := s.read(later); text != "later\n" || len(s.tree(folder)) != 3 {
		t.Errorf("%q %q", text, s.tree(folder))
	}

	now, _, err := describe(folder)
	s.must(err)
	s.write(filepath.Join(folder, "review.md"), "even later\n")
	files := s.tree(web)
	if err := (&BackedUpItem{EntryType: "absent", OriginalPath: folder}).putBack("", now); !errors.Is(err, errOthers) {
		t.Errorf("%v", err)
	}
	s.same("after the last look", s.tree(web), files)
}

// The end of a restore can fail too, and then everything goes back. The list of backups said all the same that this one is
// restored, so the next connect did not take back the change that was stopped.
func TestARestoreThatFailsAtItsEndLeavesNoMark(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+notionEntry+`}}`)
	before := s.work()
	if !s.stopAt(3, func() { s.connect(web, takeover) }) {
		t.Fatal("it was not stopped")
	}
	id, half := s.last().ID, s.work()
	var undo string
	last := s.lastStep(func() { undo = s.restore(id).UndoBackupID })
	s.restore(undo)
	s.same("after the undo", s.work(), half)

	newest := s.last().ID
	err := s.failingAfter(last, func() {}, func() error { _, err := Restore(s.state, id); return err })
	s.mentions(err, "the restore failed: nothing was changed", "permission denied")
	s.same("after the error", s.work(), half)
	if s.backup(id).RestoredAt != "" || s.last().ID != newest {
		t.Errorf("%+v", s.backup(id))
	}
	rep := s.connect(web, takeover)
	if !slices.Contains(rep.Notes, tookBack) {
		t.Errorf("%q", rep.Notes)
	}
	s.restore(rep.BackupID)
	s.same("after one restore", s.work(), before)
}

// The undo of a restore takes the mark away. When it fails, the first change is still restored.
func TestAnUndoThatFailsAtItsEndLeavesTheMark(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	id := s.connect(s.newRepo("web-app"), with("notion")).BackupID
	undo := s.restore(id).UndoBackupID
	last := s.lastStep(func() { s.restore(undo) })
	undo = s.restore(id).UndoBackupID
	marked := s.backup(id).RestoredAt
	err := s.failingAfter(last, func() {}, func() error { _, err := Restore(s.state, undo); return err })
	s.mentions(err, "the restore failed: nothing was changed", "permission denied")
	if got := s.backup(id).RestoredAt; got == "" || got != marked || s.backup(undo).RestoredAt != "" {
		t.Errorf("%q, want %q: %+v", got, marked, s.backup(undo))
	}
}

// A restore cleans the repository before it puts the old files back. If it fails then, even the
// rollback must wait for the exclude lines before it writes a file with the access token.
func TestARollbackWaitsForTheExcludeLines(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may write everywhere")
	}
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	login := s.worktree(web, "web-app-login")
	id := s.connect(web, with("notion")).BackupID
	before := s.work()
	info := filepath.Join(web, ".git", "info")
	t.Cleanup(func() { _ = os.Chmod(info, 0o755) })
	err := s.failingLast(1, func() { s.must(os.Chmod(info, 0o555)) }, func(int) {
		s.hidden("during the rollback", web, login)
	}, func() error {
		_, err := Restore(s.state, id)
		return err
	})
	s.hidden("after the rollback", web, login)
	undo := s.last().ID
	s.mentions(err, "the disk is full", ".git/info/exclude", "permission denied", "mcpscope restore "+undo)
	s.must(os.Chmod(info, 0o755))
	s.restore(undo)
	s.hidden("after the restore", web, login)
	s.same("after the restore", s.work(), before)
}

// A temporary copy can be the only file that did not go back. A folder kept because
// somebody made another one in its place must stay hidden even after a restore.
func TestARollbackKeepsTemporaryCopiesHidden(t *testing.T) {
	for _, name := range []string{".mcpscope-17.tmp", ".mcpscope-bk-17-kept.tmp/config.toml"} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			left := filepath.Join(web, name)
			err := s.failingLast(4, func() {
				s.write(left, s.read(filepath.Join(web, ".mcp.json")))
			}, func(int) {}, func() error {
				_, err := Adopt(s.options(web, with("notion")))
				return err
			})
			s.hidden("after the rollback", web)
			if _, stat := os.Stat(left); os.IsNotExist(stat) && name == ".mcpscope-17.tmp" {
				return
			}
			s.mentions(err, "the disk is full", ".git/info/exclude", "temporary files")
			s.restore(s.last().ID)
			s.hidden("after the restore", web)
			if _, err := os.Stat(left); os.IsNotExist(err) != (name == ".mcpscope-17.tmp") {
				t.Errorf("after the restore: %s: %v", left, err)
			}
		})
	}
}
