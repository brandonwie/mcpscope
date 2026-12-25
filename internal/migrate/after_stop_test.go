package migrate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// ownWork makes a repository with everything that a connect with prunes replaces: a link, a plugin folder of B3,
// an entry under the name of a server of MCPScope, and the servers in two global configs.
func ownWork(t *testing.T) (s *sandbox, web string, connect func(change ...func(*AdoptOptions)) *AdoptReport) {
	t.Helper()
	s = newSandbox(t)
	s.save(catalog("linear"))
	web = s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+notionEntry+`, "linear": {"command": "my-linear"}, `+postgresEntry+`}}`)
	s.write(s.at("dotfiles/codex/config.toml"), "model = \"o3\"\n[mcp_servers.figma]\ncommand = \"figma\"\n")
	s.must(os.Symlink(s.at("dotfiles/codex"), filepath.Join(web, ".codex")))
	s.write(filepath.Join(web, b3Plugin, "mcp_config.json"), `{"mcpServers": {"sentry": {"command": "my-sentry"}}}`)
	s.write(s.at(".claude.json"), `{"mcpServers": {`+linearEntry+`}, "numStartups": 1}`)
	s.write(s.at(".codex/config.toml"), "[mcp_servers.linear]\nurl = \"https://mcp.linear.app/mcp\"\n")
	return s, web, func(change ...func(*AdoptOptions)) *AdoptReport {
		t.Helper()
		prune := func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} }
		return s.connect(web, append([]func(*AdoptOptions){with("linear"), takeover, prune}, change...)...)
	}
}

const tookBack = "The last change of this folder was stopped in the middle, so MCPScope took it back first."

// Nobody saw the report of a change that was stopped, so nobody knew what it had replaced. The next one began
// with what it had left, and its backup had nothing of the owner any more.
func TestAStoppedChangeGoesBackFirst(t *testing.T) {
	for step := 0; ; step++ {
		s, web, connect := ownWork(t)
		before := s.work()
		if !s.stopAt(step, func() { connect() }) {
			break
		}
		half, changed := s.files(), len(s.settings().Repos) > 0
		if rep := connect(dryRun); changed != slices.Contains(rep.Notes, strings.Replace(tookBack, "took", "takes", 1)) {
			t.Errorf("step %d, the plan: %q", step, rep.Notes)
		}
		s.same("after the dry run", s.files(), half)
		rep := connect()
		s.hidden("connected again", web)
		if changed != slices.Contains(rep.Notes, tookBack) {
			t.Errorf("step %d: %q", step, rep.Notes)
		}
		after := s.work()
		if rep := s.restore(rep.BackupID); len(rep.Skipped) != 0 {
			t.Errorf("step %d: %q", step, rep.Skipped)
		}
		s.same("after one restore", s.work(), before)
		connect()
		s.same("connected as if nothing had been stopped", after, s.work())
		if t.Failed() {
			t.Fatalf("stopped before step %d", step)
		}
	}
}

// A person who stops a connect and does not want it any more disconnects the repository.
func TestADisconnectAfterAStop(t *testing.T) {
	for step := 2; ; step++ { // before that nothing is connected
		s, _, connect := ownWork(t)
		before := s.work()
		if !s.stopAt(step, func() { connect() }) {
			break
		}
		half := s.settings()
		rep := s.disconnect("web-app", true)
		if !rep.Cleaned || !slices.Equal(rep.Notes, []string{tookBack}) || rep.Clean == nil || len(rep.Left) != 0 {
			t.Errorf("%+v", rep)
		}
		s.same("after the disconnect", s.work(), before)
		if s.restore(rep.BackupID); !sameManifest(s.settings(), half) {
			t.Errorf("after the undo: %+v", s.settings().Repos)
		}
		if t.Failed() {
			t.Fatalf("stopped before step %d", step)
		}
	}
}

// The restore of a change that was stopped can be stopped too, and so can the change after it.
func TestStoppedAgain(t *testing.T) {
	for calls := 1; ; calls++ {
		s, web, connect := ownWork(t)
		before := s.work()
		s.stopAt(3, func() { connect() })
		if !s.stopAt(-1, func() { // at one of all steps, whatever its number is
			n := 0
			atStep = func(int) error {
				if n++; n == calls {
					panic(stop{})
				}
				return nil
			}
			connect()
		}) {
			if calls < 15 {
				t.Fatalf("only %d steps", calls)
			}
			break
		}
		rep := connect()
		s.restore(rep.BackupID)
		if ids := namedBackups(rep.Notes); len(ids) == 0 {
			s.same("after one restore", s.work(), before)
		} else { // a restore cleans a file first, and nothing tells whose work that text is
			s.ownWorkIsBack(web, before, ids)
		}
		if t.Failed() {
			t.Fatalf("stopped before step %d: %q", calls, rep.Notes)
		}
	}
}

// namedBackups returns the backups that the notes of a report name, in their order.
func namedBackups(notes []string) (ids []string) {
	for _, note := range notes {
		if _, rest, found := strings.Cut(note, "`mcpscope restore "); found {
			id, _, _ := strings.Cut(rest, "`")
			ids = append(ids, id)
		}
	}
	return ids
}

// ownWorkIsBack restores the named backups, and fails when something of the owner did not come back.
func (s *sandbox) ownWorkIsBack(web string, before map[string]string, ids []string) {
	s.Helper()
	for _, id := range ids {
		list, err := ListBackups(s.state)
		s.must(err)
		if i := slices.IndexFunc(list, func(b BackupRecord) bool { return b.ID == id }); i < 0 || list[i].Later(list) != nil { // the command refuses it then
			s.Errorf("%s: %+v", id, list)
		}
		s.restore(id)
	}
	now := s.work()
	for _, path := range []string{filepath.Join(web, ".codex"), filepath.Join(web, ".mcp.json"), filepath.Join(web, b3Plugin, "mcp_config.json"), s.at(".claude.json"), s.at(".codex/config.toml")} {
		if now[path] != before[path] {
			s.Errorf("%s: %q, want %q", path, now[path], before[path])
		}
	}
}

// A disconnect that was stopped took out what MCPScope wrote, plain commands too. None of it was the owner's.
func TestAStoppedDisconnect(t *testing.T) {
	s := newSandbox(t)
	m := catalog("linear")
	m.Servers["playwright"] = manifest.ServerConfig{Transport: "stdio", Command: "playwright-mcp", StdioMode: "direct", AuthTier: "none"}
	s.save(m)
	web := s.newRepo("web-app")
	file := filepath.Join(web, ".mcp.json")
	s.write(file, `{"mcpServers": {`+postgresEntry+`}}`)
	s.connect(web, with("linear", "playwright"))
	connected, settings := s.read(file), s.read(s.path)
	s.editBackup(s.disconnect("web-app", true).BackupID, unfinished)
	s.write(s.path, settings) // it was stopped before it saved them
	if rep := s.connect(web); len(rep.Notes) != 0 || s.read(file) != connected || !strings.Contains(connected, "playwright") {
		t.Errorf("%q %s", rep.Notes, s.read(file))
	}
}

// Other agents are a change too, and it can keep no backup of its own. Then the next one still finds the change that
// was stopped.
func TestOtherAgentsAfterAStop(t *testing.T) {
	for name, opens := range map[string]bool{"no server opens": false, "a server opens": true} {
		t.Run(name, func(t *testing.T) {
			s, web, connect := ownWork(t)
			if m := s.settings(); opens {
				srv := m.Servers["linear"]
				srv.Vendors = []string{"claude"}
				m.Servers["linear"] = srv
				s.save(m)
			}
			if !s.stopAt(4, func() { connect(func(o *AdoptOptions) { o.Vendors = []string{"claude"} }) }) {
				t.Fatal("it was not stopped")
			}
			first := s.last().ID
			rep, id, err := s.setAgents("web-app", "claude", "opencode")
			s.must(err)
			said := slices.ContainsFunc(rep.Actions, func(a renderer.Action) bool {
				return a.Path == web && strings.Contains(a.Detail, "the server notion in ~/web-app/.mcp.json") && strings.Contains(a.Detail, "mcpscope restore "+first)
			})
			if (id != "") != opens || said != opens {
				t.Errorf("the backup %q, %+v", id, rep.Actions)
			}
			if named := namedBackups(s.connect(web).Notes); slices.Contains(named, first) == opens {
				t.Errorf("the next connect names %q", named)
			}
		})
	}
}

// unfinished makes of a complete backup one of a change that was stopped right before its end.
func unfinished(rec map[string]any, items []map[string]any) {
	delete(rec, "completed_at")
	for _, item := range items {
		delete(item, "after_sha256")
	}
}

// Whoever works on after a stop must not lose that. So everything stays, and the report names what is gone.
func TestLaterWorkAfterAStop(t *testing.T) {
	const gone = "The last change of this folder was stopped in the middle, and since then this is gone: "
	for name, work := range map[string]func(s *sandbox){
		"another server": func(s *sandbox) {
			m := s.settings()
			repo := m.Repos["web-app"]
			delete(repo.Servers, "linear")
			m.Repos["web-app"] = repo
			s.save(m)
			s.update()
		},
		"another setting of Codex": func(s *sandbox) { s.edit("web-app/.codex/config.toml", "o3", "o4") },
	} {
		t.Run(name, func(t *testing.T) {
			s, web, connect := ownWork(t)
			before := s.work()
			first := connect().BackupID
			s.editBackup(first, unfinished)
			work(s)
			now := s.work()
			rep := connect(func(o *AdoptOptions) { o.Servers = nil })
			note := ""
			for _, n := range rep.Notes {
				if strings.HasPrefix(n, gone) {
					note = n
				}
			}
			for _, word := range []string{
				"the link ~/web-app/.codex to ~/dotfiles/codex", "the folder ~/web-app/" + b3Plugin,
				"the server linear in ~/web-app/.mcp.json", "the server notion in ~/web-app/.mcp.json",
				"the server linear in ~/.claude.json", "the server linear in ~/.codex/config.toml", "mcpscope restore " + first,
			} {
				if !strings.Contains(note, word) {
					t.Errorf("the note does not say %q: %q", word, note)
				}
			}
			if strings.Contains(note, "postgres-local") || strings.Contains(note, "figma") {
				t.Errorf("these are still there: %q", note)
			}
			s.same("the later work", s.work(), now)
			s.restore(rep.BackupID)
			if ids := namedBackups(rep.Notes); !slices.Equal(ids, []string{first}) {
				t.Errorf("%q, want %s", ids, first)
			}
			s.ownWorkIsBack(web, before, []string{first})
		})
	}
}
