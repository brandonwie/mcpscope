package migrate

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type stop struct{}

// stopAt stops a change before one of its steps, like a power cut: nothing is put back, and only the
// locks go away. It reports false when the change has no such step, and then it is complete.
func (s *sandbox) stopAt(step int, change func()) (stopped bool) {
	s.Helper()
	defer func() {
		atStep = func(int) error { return nil }
		if cause := recover(); cause != nil && cause != any(stop{}) {
			panic(cause)
		} else {
			stopped = cause != nil
		}
	}()
	atStep = func(n int) error {
		if n == step {
			panic(stop{})
		}
		return nil
	}
	change()
	return false
}

// failAt makes a step of a change fail. The change that has no such step works. The steps of the
// rollback go on as the last atStep says.
func (s *sandbox) failAt(step int, change func() error) error {
	old := atStep
	defer func() { atStep = old }()
	atStep = func(n int) error {
		if n != step {
			return nil
		}
		atStep = old
		return errors.New("the disk is full")
	}
	return change()
}

// The servers of the owner left the global configs before MCPScope knew the repository, and the entries
// of MCPScope came into its files before MCPScope knew their servers. A stop in between lost both, and
// neither a restore nor the next connect brought them back.
func TestAConnectThatStopsLosesNothing(t *testing.T) {
	for step, stopped := 0, true; stopped; step++ {
		s := newSandbox(t)
		s.save(catalog("linear"))
		web := s.newRepo("web-app")
		file, claude, codex := filepath.Join(web, ".mcp.json"), filepath.Join(s.home, ".claude.json"), filepath.Join(s.home, ".codex", "config.toml")
		s.write(file, `{"mcpServers": {`+notionEntry+`, `+postgresEntry+`}}`)
		s.write(claude, `{"mcpServers": {`+linearEntry+`}, "numStartups": 1}`)
		s.write(codex, "[mcp_servers.linear]\nurl = \"https://mcp.linear.app/mcp\"\n")
		before := s.work()
		connect := func() *AdoptReport {
			return s.connect(web, with("linear"), takeover, func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} })
		}
		stopped = s.stopAt(step, func() { connect() })
		s.hidden("after the stop", web)
		m := s.settings()
		if _, known := m.Servers["notion"]; !known && !strings.Contains(s.read(file), "mcp.notion.com") {
			t.Errorf("step %d: notion is lost: %s", step, s.read(file))
		}
		for _, global := range []string{claude, codex} {
			if !m.Repos["web-app"].Servers["linear"].Enabled && !strings.Contains(s.read(global), "mcp.linear.app") {
				t.Errorf("step %d: linear is lost in %s", step, global)
			}
		}
		stop := s.last()
		if (stop.CompletedAt == "") != stopped {
			t.Errorf("step %d: %+v", step, stop)
		}

		rep := connect()
		if text := s.read(file); !strings.Contains(text, "/s/notion") || !strings.Contains(text, "/s/linear") || !strings.Contains(text, "postgres-mcp") || !slices.Equal(rep.ServersOn, []string{"linear", "notion"}) {
			t.Errorf("step %d, connected again: %q\n%s", step, rep.ServersOn, text)
		}
		if text := s.read(claude) + s.read(codex); strings.Contains(text, "mcp.linear.app") {
			t.Errorf("step %d, connected again: %s", step, text)
		}
		s.restore(rep.BackupID)
		if rep := s.restore(stop.ID); len(rep.Skipped) != 0 {
			t.Errorf("step %d: %q", step, rep.Skipped)
		}
		s.same("after both restores", s.work(), before)
		if t.Failed() {
			t.Fatalf("stopped before step %d", step)
		}
	}
}

// restorable are changes with a restore that writes many files. Some have the access token in them,
// and one is a whole folder.
var restorable = map[string]func(s *sandbox, web string) (id string){
	"connect over the plugin of B3": func(s *sandbox, web string) string {
		s.write(filepath.Join(web, b3Plugin, "mcp_config.json"), `{"mcpServers": {"figma": {"serverUrl": "https://mcp.figma.com/mcp"}}}`)
		s.write(filepath.Join(web, b3Plugin, "skills", "deploy", "SKILL.md"), "# Deploy\n")
		s.write(filepath.Join(s.home, ".claude.json"), `{"mcpServers": {`+notionEntry+`}}`)
		s.write(filepath.Join(s.home, ".codex", "config.toml"), "[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n")
		return s.connect(web, with("notion"), takeover, func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} }).BackupID
	},
	"disconnect": func(s *sandbox, web string) string {
		s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
		s.connect(web, with("notion"))
		return s.disconnect("web-app", true).BackupID
	},
}

// The files with the access token came back before the lines that hide them from Git, so a stop in
// between let Git see them. Nothing could take back a restore that stopped behind a folder.
func TestARestoreThatStopsCanBeTakenBack(t *testing.T) {
	for name, change := range restorable {
		t.Run(name, func(t *testing.T) {
			for step, stopped := 0, true; stopped; step++ {
				s := newSandbox(t)
				s.save(catalog("notion"))
				web := s.newRepo("web-app")
				id := change(s, web)
				before := s.work()
				stopped = s.stopAt(step, func() { s.restore(id) })
				s.hidden("after the stop", web)
				undo := s.last()
				if undo.RestoreOf != id || (undo.CompletedAt == "") != stopped {
					t.Errorf("%+v", undo)
				}
				if rep := s.restore(undo.ID); len(rep.Skipped) != 0 {
					t.Errorf("%q", rep.Skipped)
				}
				s.same("after the undo", s.work(), before)
				if t.Failed() {
					t.Fatalf("stopped before step %d", step)
				}
			}
		})
	}
}

// The files with the access token came back before the lines that hide them from Git also when a change
// failed, so a stop in the middle of that let Git see them.
func TestARollbackThatStopsCanBeTakenBack(t *testing.T) {
	for step, stopped := 0, true; stopped; step++ {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		id := s.connect(web, with("notion")).BackupID
		before := s.work()
		stopped = s.stopAt(step, func() {
			err := s.failAt(9, func() error { _, err := Restore(s.state, id); return err }) // its last step
			s.mentions(err, "nothing was changed", "the disk is full")
		})
		s.hidden("after the stop", web)
		if stopped {
			s.restore(s.last().ID)
		}
		s.same("after the rollback", s.work(), before)
		if t.Failed() {
			t.Fatalf("stopped before step %d", step)
		}
	}
}

// After an error everything goes back. The backup of the change stayed in the list, and a restore of it
// took back later work.
func TestAChangeThatFailsLeavesNothing(t *testing.T) {
	t.Run("restore", func(t *testing.T) {
		for step := 0; ; step++ {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			id := restorable["connect over the plugin of B3"](s, web)
			before := s.work()
			err := s.failAt(step, func() error { _, err := Restore(s.state, id); return err })
			if err == nil {
				break
			}
			s.mentions(err, "nothing was changed", "the disk is full")
			s.same("after the error", s.work(), before)
			if s.last().ID != id {
				t.Errorf("the restore failed, but its backup is in the list: %+v", s.last())
			}
			if t.Failed() {
				t.Fatalf("step %d failed", step)
			}
		}
	})
	t.Run("connect", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		s.write(filepath.Join(web, ".codex", "config.toml"), "model = \"o3\"\n")
		before := s.work()
		err := s.failAt(3, func() error { _, err := Adopt(s.options(web, with("notion"))); return err })
		s.mentions(err, "nothing was changed", "the disk is full")
		s.same("after the error", s.work(), before)
		if list, err := ListBackups(s.state); err != nil || len(list) != 0 {
			t.Errorf("%+v %v", list, err)
		}
	})
}

// A command that is killed in the middle of a write leaves a file or a folder with the access token in it. The next
// restore took it for a file of the owner, so a link did not come back.
func TestARestoreRemovesWhatAStoppedOneLeft(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(s.at("shared/codex/config.toml"), "model = \"o3\"\n")
	s.must(os.Symlink(s.at("shared/codex"), filepath.Join(web, ".codex")))
	before := s.work()
	id := s.connect(web, with("notion"), takeover).BackupID
	s.write(filepath.Join(web, ".codex", ".mcpscope-17.tmp"), "Bearer 1")
	s.write(filepath.Join(web, ".agents", "plugins", ".mcpscope-bk-4.tmp", "mcpscope-repo", "mcp_config.json"), "Bearer 1")
	s.write(filepath.Join(web, ".git", "info", ".mcpscope-5.tmp"), "/.mcp.json\n")
	if rep := s.restore(id); len(rep.Skipped) != 0 {
		t.Errorf("%q", rep.Skipped)
	}
	s.same("after the restore", s.work(), before)

	// An import is about no repository, and it writes the settings that the agents use for all work.
	global, left := s.at(".gemini/config/mcp_config.json"), s.at(".gemini/config/.mcpscope-17.tmp")
	s.write(global, `{"mcpServers": {`+notionEntry+`}}`)
	id = s.importSentry(global)
	s.write(left, `{"mcpServers": {}}`)
	s.restore(id)
	if _, err := os.Lstat(left); !os.IsNotExist(err) || !strings.Contains(s.read(global), "notion") {
		t.Errorf("after the restore of an import: %v %s", err, s.read(global))
	}
}

// The error of a full disk had a second line about a file that never came.
func TestAPlanThatCannotBeSaved(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "backup")
	if err := os.WriteFile(bundle, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (&change{&BackupRecord{}, bundle}).plan(catalog("notion")); err == nil || strings.Contains(err.Error(), "remove") || strings.Contains(err.Error(), "\n") {
		t.Errorf("%v", err)
	}
}
