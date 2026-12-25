package migrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// withDirect returns settings with a remote server and one that each agent starts itself. The entry of that
// one is a plain command, so only the records of MCPScope tell that it is its own.
func withDirect() *manifest.Manifest {
	m := catalog("notion")
	m.Servers["postgres-local"] = manifest.ServerConfig{Transport: "stdio", Command: "postgres-mcp", StdioMode: "direct"}
	return m
}

// knowsItsOwn connects a repository again and disconnects it. Then nothing of MCPScope may be left in the
// home folder, or it does not know its own entries any more.
func (s *sandbox) knowsItsOwn(repo string) {
	s.Helper()
	s.connect(repo)
	if rep := s.disconnect(connectedAt(s.settings(), repo), true); !rep.Cleaned {
		s.Errorf("not clean: %+v", rep.Left)
	}
	s.noEntries("after a disconnect with removal")
}

// noEntries fails when a config file has an entry of MCPScope.
func (s *sandbox) noEntries(when string) {
	s.Helper()
	for path, text := range s.tree(s.home) {
		if !strings.HasPrefix(path, s.state) && (strings.Contains(text, "127.0.0.1") || strings.Contains(text, "postgres-mcp")) {
			s.Errorf("%s: an entry of MCPScope is left in %s: %s", when, path, text)
		}
	}
}

// Taking a change back cleaned the config files of every agent, also those that the change did not touch. So
// the restore of a disconnect that left the files alone deleted them, when the repository had been read only.
func TestARestoreTouchesOnlyWhatItsChangeTouched(t *testing.T) {
	only := func(agents ...string) func(*AdoptOptions) { return func(o *AdoptOptions) { o.Vendors = agents } }
	readOnly := func(o *AdoptOptions) { o.ShadowOnly, o.Confirm = true, []string{"untrack"} }
	for name, tc := range map[string]struct {
		before func(s *sandbox, web string)
		change func(s *sandbox, web string) (id string)
	}{
		"a disconnect of a repository that was read only": {
			func(s *sandbox, web string) {
				s.connect(web, with("notion", "postgres-local"))
				s.connect(web, readOnly)
			},
			func(s *sandbox, web string) string { return s.disconnect("web-app", false).BackupID },
		},
		"a disconnect that left a file without the access token": { // Git hides that one too
			func(s *sandbox, web string) {
				s.connect(web, only("codex"), with("postgres-local"))
				m, off := s.settings(), false
				repo := m.Repos["web-app"]
				repo.Gateway = &off
				m.Repos["web-app"] = repo
				s.save(m)
				s.update()
				s.connect(web, readOnly)
			},
			func(s *sandbox, web string) string { return s.disconnect("web-app", false).BackupID },
		},
		"a connect for one agent, over the files that a disconnect left": {
			func(s *sandbox, web string) {
				s.connect(web, with("notion", "postgres-local"))
				s.disconnect("web-app", false)
			},
			func(s *sandbox, web string) string { return s.connect(web, only("claude"), with("notion")).BackupID },
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(withDirect())
			web := s.newRepo("web-app")
			tc.before(s, web)
			before := s.work()
			id := tc.change(s, web)
			after := s.work()

			rep := s.restore(id)
			s.same("after the restore", s.work(), before)
			if rep = s.restore(rep.UndoBackupID); len(rep.Skipped) != 0 {
				t.Errorf("%q", rep.Skipped)
			}
			s.same("after the undo", s.work(), after)
			s.knowsItsOwn(web)
		})
	}
}

// The records of a repository keep its name for its folder. After the restore of its connect nothing of MCPScope
// is left there, so nobody needs them.
func TestARestoreOfAConnectLeavesNoRecords(t *testing.T) {
	for _, agents := range [][]string{renderer.Agents, {"codex"}} {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		s.restore(s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = agents }).BackupID)
		if left, _ := os.ReadDir(manifest.ReceiptsDir(s.state)); len(left) != 0 {
			t.Errorf("%q: %s", agents, s.read(filepath.Join(manifest.ReceiptsDir(s.state), left[0].Name())))
		}
	}
}

// Claude Code's own settings got the command of a direct server back, but MCPScope forgot that it had written
// it. From then on it was a server of the user: it stayed when it was off, and after a disconnect with removal.
func TestARestoreRemembersItsEntriesInTheClaudeSettings(t *testing.T) {
	for name, around := range map[string]func(s *sandbox, web, id string){
		"a disconnect and back": func(s *sandbox, _, _ string) { s.restore(s.disconnect("web-app", true).BackupID) },
		"a restore and back":    func(s *sandbox, _, id string) { s.restore(s.restore(id).UndoBackupID) },
		"an old backup of version 0.3": func(s *sandbox, web, _ string) {
			id := s.connect(web).BackupID
			s.asVersion03(id)
			s.disconnect("web-app", true)
			s.restore(id)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(withDirect())
			web := s.newRepo("web-app")
			s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {}}`)
			s.git(web, "add", ".mcp.json")
			claude := filepath.Join(s.home, ".claude.json")
			s.write(claude, `{"numStartups": 1}`)
			id := s.connect(web, with("notion", "postgres-local"), func(o *AdoptOptions) { o.ClaudeLocalFallback = true }).BackupID
			before := s.work()
			around(s, web, id)
			s.same("after going back and forth", s.work(), before)

			m := s.settings()
			m.Repos["web-app"].Servers["postgres-local"] = manifest.ServerToggle{Enabled: false}
			s.save(m)
			s.update()
			if text := s.read(claude); strings.Contains(text, "postgres-mcp") {
				t.Errorf("a server that is off stays: %s", text)
			}
			s.knowsItsOwn(web)
		})
	}
}

// A plain command does not show whose it is. When the restore of a removed server stopped between a file and
// its record, the entry looked like one of the owner from then on, and nothing took it out again.
func TestACommandThatComesBackIsKnownAtOnce(t *testing.T) {
	s := newSandbox(t)
	s.spread("postgres-local", manifest.ServerConfig{Transport: "stdio", Command: "postgres-mcp", StdioMode: "direct", AllowDaemonStdio: true})
	id := s.remove("postgres-local").BackupID
	removed := s.work()
	for step := 0; s.stopAt(step, func() { s.takeBack(id) }); step++ {
		if _, back := s.settings().Servers["postgres-local"]; back {
			return // from here on the entries belong into the files
		}
		s.update() // as the service does when it starts again
		s.same("after the next start", s.work(), removed)
		if t.Failed() {
			t.Fatalf("stopped before step %d", step)
		}
		s.forget(s.last().ID)
	}
}

// Version 0.3 wrote into the main folder too when somebody connected a linked worktree. When that worktree is
// gone, no entry lists the main folder. The restore put the files with the access token back there, but not
// the lines that hide them from Git.
func TestARestoreHidesFilesThatNoEntryLists(t *testing.T) {
	s := newSandbox(t)
	s.save(withDirect())
	web := s.newRepo("web-app")
	login := s.worktree(web, "web-app-login")
	s.connect(web, with("notion", "postgres-local"))
	files := s.tree(web)
	id := s.disconnect("web-app", true).BackupID
	s.asVersion03(id)
	s.editBackup(id, func(rec map[string]any, items []map[string]any) {
		rec["repo_slug"], rec["repo_path"] = "web-app-login", login
		text := s.read(filepath.Join(s.state, "backups", id, items[0]["snapshot_rel"].(string)))
		text = strings.Replace(text, manifest.ContractHome(web)+`"`, manifest.ContractHome(login)+`"`, 1)
		items[0]["sha256"] = digest([]byte(text))
		items[0]["snapshot_rel"] = "objects/" + digest([]byte(text))
		s.write(filepath.Join(s.state, "backups", id, items[0]["snapshot_rel"].(string)), text)
	})
	s.git(web, "worktree", "remove", login)

	s.says(s.restore(id), "~/web-app-login is gone")
	s.same("after the restore", s.tree(web), files)
	s.hidden("after the restore", web)
	s.disconnect(connectedAt(s.settings(), login), true) // it still knows what it has in the main folder
	s.noEntries("after the disconnect")
	if _, err := os.Stat(login); err == nil {
		t.Error("the worktree is there again")
	}
}

// Where nobody can hide a file with the access token from Git, it does not come back. Its sentence says why.
func TestARestoreLeavesOutWhatGitWouldSee(t *testing.T) {
	for name, tc := range map[string]struct {
		later  func(s *sandbox, web string)
		reason string
	}{
		"the folder left Git": {
			func(s *sandbox, web string) { s.must(os.RemoveAll(filepath.Join(web, ".git"))) },
			"is not a Git repository",
		},
		"a rule shows the files": {
			func(s *sandbox, web string) {
				s.write(filepath.Join(web, ".gitignore"), "!.mcp.json\n!.codex/\n!.codex/config.toml\n!.agents/**\n!.opencode/**\n")
			},
			"has the rule !.mcp.json in line 1",
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(withDirect())
			web := s.newRepo("web-app")
			s.connect(web, with("notion", "postgres-local"))
			id := s.disconnect("web-app", true).BackupID
			tc.later(s, web)
			before := s.files()

			rep := s.restore(id)
			for _, file := range []string{".mcp.json", ".codex/config.toml", ".agents/plugins/mcpscope-repo", ".opencode/opencode.json"} {
				s.says(rep, "~/web-app/"+file)
			}
			s.says(rep, tc.reason)
			s.noEntries("after the restore")
			s.restore(rep.UndoBackupID)
			s.same("after the undo", s.files(), before)
		})
	}
}
