package migrate

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// ownWork makes a repository with everything that a connect with prunes replaces: a link to a folder and one to a file,
// a plugin folder of B3, an entry under the name of a server of MCPScope, and the servers in two global configs.
func ownWork(t *testing.T) (s *sandbox, web string, connect func(change ...func(*AdoptOptions)) *AdoptReport) {
	t.Helper()
	s = newSandbox(t)
	s.save(catalog("linear"))
	web = s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+notionEntry+`, "linear": {"command": "my-linear"}, `+postgresEntry+`}}`)
	s.write(s.at("dotfiles/codex/config.toml"), "model = \"o3\"\n[mcp_servers.figma]\ncommand = \"figma\"\n")
	s.must(os.Symlink(s.at("dotfiles/codex"), filepath.Join(web, ".codex")))
	s.write(s.at("dotfiles/opencode.json"), `{"theme": "mine"}`)
	s.must(errors.Join(os.Mkdir(filepath.Join(web, ".opencode"), 0o755), os.Symlink(s.at("dotfiles/opencode.json"), filepath.Join(web, ".opencode/opencode.json"))))
	s.write(filepath.Join(web, b3Plugin, "mcp_config.json"), `{"mcpServers": {"sentry": {"command": "my-sentry"}}}`)
	s.write(s.at(".claude.json"), `{"mcpServers": {`+linearEntry+`, "github": {"command": "my-github"}}, "numStartups": 1}`)
	s.write(s.at(".codex/config.toml"), "[mcp_servers.linear]\nurl = \"https://mcp.linear.app/mcp\"\n")
	return s, web, func(change ...func(*AdoptOptions)) *AdoptReport {
		t.Helper()
		prune := func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} }
		return s.connect(web, append([]func(*AdoptOptions){with("linear"), takeover, prune}, change...)...)
	}
}

const tookBack = "The last change of this folder was stopped in the middle, so MCPScope took it back first."

// aboutStops returns the notes about changes that were stopped.
func aboutStops(notes []string) []string {
	return slices.DeleteFunc(slices.Clone(notes), func(note string) bool { return !strings.HasPrefix(note, stoppedNote) })
}

// leftAlone returns what a restore says without the note about the files that Git does not see from then on: see
// TestARestoreNamesWhatGitCanReplace.
func leftAlone(skipped []string) []string {
	return slices.DeleteFunc(slices.Clone(skipped), func(note string) bool { return strings.Contains(note, ": from now on Git can ") })
}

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
		if left := s.records(); len(left) != 0 {
			t.Errorf("after one restore MCPScope still remembers %q", left)
		}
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
		if left := s.records(); len(left) != 0 {
			t.Errorf("after the disconnect MCPScope still remembers %q", left)
		}
		if s.restore(rep.BackupID); !sameManifest(s.settings(), half) {
			t.Errorf("after the undo: %+v", s.settings().Repos)
		}
		if t.Failed() {
			t.Fatalf("stopped before step %d", step)
		}
	}
}

// After a stop, the service starts again and writes the files that the change did not come to. Nobody else worked there, so
// the change still goes back first. It did not, and a disconnect left the folder without the servers of the owner.
func TestTheServiceWritesAfterAStop(t *testing.T) {
	for name, disconnects := range map[string]bool{"and then somebody disconnects": true, "and then somebody connects": false} {
		t.Run(name, func(t *testing.T) {
			for writes, all := 0, 1; writes <= all; writes++ {
				s := newSandbox(t)
				s.save(catalog("linear"))
				web := s.newRepo("web-app")
				s.write(filepath.Join(web, ".codex/config.toml"), "model = \"o3\"\n\n[mcp_servers.linear]\nurl = \"https://mcp.linear.app/mcp\"\n\n[mcp_servers.figma]\ncommand = \"figma\"\n")
				s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}, "inputs": []}`)
				s.write(filepath.Join(web, ".opencode/opencode.json"), `{"theme": "mine"}`)
				before := s.work()
				connect := func() *AdoptReport { return s.connect(web, with("linear"), takeover) }
				id, bundle := s.cutOff(func() { connect() })
				all = s.stopAfter(writes, bundle, before)
				s.update()
				s.hidden("after the service", web)
				if disconnects {
					if rep := s.disconnect("web-app", true); !rep.Cleaned || !slices.Equal(rep.Notes, []string{tookBack}) || len(rep.Left) != 0 {
						t.Errorf("%+v", rep)
					}
				} else {
					rep := connect()
					if !slices.Equal(aboutStops(rep.Notes), []string{tookBack}) || s.backup(id).RestoredAt == "" {
						t.Errorf("%q", rep.Notes)
					}
					if rep := s.restore(rep.BackupID); len(rep.Skipped) != 0 {
						t.Errorf("%q", rep.Skipped)
					}
				}
				if s.same("after it", s.work(), before); t.Failed() {
					t.Fatalf("stopped after %d of %d writes", writes, all)
				}
			}
		})
	}
}

// stopAfter makes of a change that was cut off one that had only its first writes. It returns how many there were.
func (s *sandbox) stopAfter(writes int, bundle string, before map[string]string) (all int) {
	s.Helper()
	notes, record := filepath.Join(bundle, notesFile), filepath.Join(manifest.ReceiptsDir(s.state), "web-app.json")
	lines := strings.SplitAfter(strings.ReplaceAll(s.read(notes), "\n\n", "\n"), "\n")
	lines = slices.DeleteFunc(lines, func(line string) bool { return strings.TrimSpace(line) == "" })
	knows := map[string]any{}
	s.must(json.Unmarshal([]byte(s.read(record)), &knows))
	kept := map[string]bool{}
	for n, line := range lines {
		var w written
		if s.must(json.Unmarshal([]byte(line), &w)); n < writes || kept[w.Path] {
			kept[w.Path] = true
			continue
		}
		delete(knows, w.Path)
		s.must(os.RemoveAll(w.Path))
		if rights, text, there := strings.Cut(before[w.Path], " "); there {
			var mode os.FileMode
			for i, sign := range rights[1:] { // such as -rw-r--r--
				if sign != '-' {
					mode |= 0o400 >> i
				}
			}
			s.write(w.Path, text)
			s.must(os.Chmod(w.Path, mode))
		}
		for dir := filepath.Dir(w.Path); syscall.Rmdir(dir) == nil; dir = filepath.Dir(dir) {
		}
	}
	s.write(notes, strings.Join(lines[:writes], ""))
	text, err := json.Marshal(knows)
	s.must(err)
	s.write(record, string(text))
	return len(lines)
}

// An earlier disconnect can have left its entries in the files. They come back with the files when the connect goes
// back, and a removal has to take them out too.
func TestADisconnectAfterAStopTakesOutOldEntries(t *testing.T) {
	for step := 2; ; step++ { // before that nothing is connected
		s := newSandbox(t)
		s.save(withDirect())
		web := s.newRepo("web-app")
		s.write(filepath.Join(web, ".opencode/opencode.json"), `{"theme": "mine"}`)
		before := s.work()
		s.connect(web, with("notion", "postgres-local"))
		s.disconnect("web-app", false)
		if !s.stopAt(step, func() { s.connect(web, with("notion")) }) {
			break
		}
		half := s.settings()
		rep := s.disconnect("web-app", true)
		if !rep.Cleaned || !slices.Equal(rep.Notes, []string{tookBack}) || len(rep.Left) != 0 {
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

// Without a removal, a disconnect changes no file, so it only says what is gone.
func TestADisconnectThatLeavesTheFilesAfterAStop(t *testing.T) {
	s, _, connect := ownWork(t)
	s.stopAt(4, func() { connect() })
	first, half := s.last().ID, s.tree(s.at("web-app"))
	rep := s.disconnect("web-app", false)
	if gone := aboutStops(rep.Notes); len(gone) != 1 || !strings.Contains(gone[0], "the server notion in ~/web-app/.mcp.json") || !slices.Equal(namedBackups(gone), []string{first}) {
		t.Errorf("%q", rep.Notes)
	}
	s.same("after the disconnect", s.tree(s.at("web-app")), half)
}

// A plan that somebody reviewed after the stop still counts, although the files of the plan go back at first.
func TestThePlanAfterAStop(t *testing.T) {
	s, _, connect := ownWork(t)
	s.stopAt(3, func() { connect() })
	plan, half := connect(dryRun).PlanSHA256, s.files()
	reviewed := func(sum string) func(*AdoptOptions) { return func(o *AdoptOptions) { o.PlanSHA256 = sum } }
	if _, err := Adopt(s.options(s.at("web-app"), with("linear"), takeover, reviewed("of other files"))); !errors.Is(err, ErrPlanChanged) {
		t.Errorf("%v", err)
	}
	s.same("after a plan that is wrong", s.files(), half)
	if rep := connect(reviewed(plan)); !slices.Contains(rep.Notes, tookBack) {
		t.Errorf("%q", rep.Notes)
	}
}

// A connect can be only about the global configs. Then nothing in the folder shows that it was stopped.
func TestAStoppedPrune(t *testing.T) {
	s, _, connect := ownWork(t)
	connect(func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = false, nil })
	before := s.work()
	s.editBackup(connect().BackupID, unfinished)
	rep := connect()
	if !slices.Contains(rep.Notes, tookBack) {
		t.Errorf("%q", rep.Notes)
	}
	s.restore(rep.BackupID)
	s.same("after one restore", s.work(), before)
}

// Only what the change itself took from the owner is news.
func TestWhatAStoppedChangeDidNotTake(t *testing.T) {
	s, _, connect := ownWork(t)
	// Somebody copied this entry of MCPScope, and no receipt says whose it is.
	s.edit("web-app/.mcp.json", `{"command": "my-linear"}`, `{"type": "http", "url": "http://127.0.0.1:8787/mcp/r/web-app/s/linear"}`)
	s.editBackup(connect().BackupID, unfinished)
	s.edit("web-app/.codex/config.toml", "o3", "o4") // so everything stays as it is
	s.edit(".claude.json", `"github":`, `"github-old":`)
	s.edit("web-app/.mcp.json", "postgres-mcp", "postgres-mcp-2")
	notes := aboutStops(connect().Notes)
	if len(notes) != 1 || !strings.Contains(notes[0], "the server linear in ~/.claude.json") {
		t.Fatalf("%q", notes)
	}
	for _, word := range []string{"github", "linear in ~/web-app/.mcp.json", "postgres-local"} {
		if strings.Contains(notes[0], word) {
			t.Errorf("it names %s: %q", word, notes)
		}
	}
}

// These backups say nothing about the folder any more, or nothing that MCPScope can use.
func TestStoppedChangesThatDoNotCount(t *testing.T) {
	for name, c := range map[string]struct {
		edit  func(s *sandbox, id string)
		named bool // it still knows what is gone
	}{
		"it is taken back already": {func(s *sandbox, id string) {
			_, err := DeleteBackups(s.state, []string{s.restore(id).UndoBackupID})
			s.must(err)
			s.write(s.at("web-app/.mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`) // later work
		}, false},
		"it is about other settings": {func(s *sandbox, id string) {
			s.editBackup(id, func(rec map[string]any, _ []map[string]any) { rec["manifest_path"] = s.at("other.json") })
		}, false},
		"version 0.3 did not note its plan": {func(s *sandbox, id string) {
			s.editBackup(id, func(_ map[string]any, items []map[string]any) {
				for _, item := range items {
					delete(item, "after_rel")
				}
			})
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			s, _, connect := ownWork(t)
			s.stopAt(4, func() { connect() })
			c.edit(s, s.last().ID)
			notes := aboutStops(connect().Notes)
			if len(notes) > 1 || c.named != (len(notes) == 1) || slices.Contains(notes, tookBack) {
				t.Errorf("%q", notes)
			}
		})
	}
}

// Of two changes that are over, the one that nobody took back since then tells how things are.
func TestLater(t *testing.T) {
	change := func(id, at string, edit func(*BackupRecord)) BackupRecord {
		rec := BackupRecord{ID: id, Kind: "connect", RepoPath: "/web-app", CreatedAt: at, CompletedAt: at,
			Items: []BackedUpItem{{Kind: "config", OriginalPath: "/web-app/.mcp.json", EntryType: "absent", AfterSHA256: "new"}}}
		if edit != nil {
			edit(&rec)
		}
		return rec
	}
	undoOf := func(id string) func(*BackupRecord) {
		return func(rec *BackupRecord) { rec.Kind, rec.RestoreOf = "restore", id }
	}
	stopped := change("stopped", "2026-01-02", func(rec *BackupRecord) {
		rec.CompletedAt, rec.Items = "", []BackedUpItem{{Kind: "receipt"}}
	})
	importOf := func(servers ...string) func(*BackupRecord) {
		return func(rec *BackupRecord) {
			item := BackedUpItem{Kind: "global_config", OriginalPath: "/.claude.json", EntryType: "file", SHA256: "before", AfterSHA256: "after"}
			for _, name := range servers {
				item.Removed = append(item.Removed, EntryRef{Object: []string{"mcpServers"}, Name: name})
			}
			rec.Kind, rec.RepoPath, rec.Items = "import", "", []BackedUpItem{{Kind: "manifest", AfterRel: "objects/after"}, {Kind: "vault"}, item}
		}
	}
	stoppedImport := change("stopped", "2026-01-02", importOf("notion", "linear"))
	stoppedImport.CompletedAt = ""
	for name, c := range map[string]struct {
		others []BackupRecord
		want   string
	}{
		"nothing":                    {nil, ""},
		"one before it":              {[]BackupRecord{change("old", "2026-01-01", nil)}, ""},
		"one after it":               {[]BackupRecord{change("newest", "2026-01-04", nil), change("new", "2026-01-03", nil)}, "new"},
		"one that changed nothing":   {[]BackupRecord{change("newest", "2026-01-04", nil), change("new", "2026-01-03", func(rec *BackupRecord) { rec.Items[0].AfterSHA256 = "absent" })}, "newest"},
		"of another folder":          {[]BackupRecord{change("new", "2026-01-03", func(rec *BackupRecord) { rec.RepoPath = "/api-server" })}, ""},
		"it is taken back":           {[]BackupRecord{change("new", "2026-01-03", func(rec *BackupRecord) { rec.RestoredAt = "2026-01-04" }), change("undo", "2026-01-04", undoOf("new"))}, ""},
		"one before it is back now":  {[]BackupRecord{change("old", "2026-01-01", nil), change("undo", "2026-01-03", undoOf("old"))}, "undo"},
		"servers were lost after it": {[]BackupRecord{change("lost", "2026-01-03", func(rec *BackupRecord) { rec.Kind = "lost" })}, ""},
		"that restore was the first": {[]BackupRecord{change("undo", "2026-01-03", undoOf("stopped"))}, "undo"},
		"one with nothing to do": {[]BackupRecord{change("same", "2026-01-03", func(rec *BackupRecord) {
			rec.Items = []BackedUpItem{{Kind: "manifest", EntryType: "file", SHA256: "a", AfterRel: "objects/a"}, {Kind: "vault", EntryType: "absent"},
				{Kind: "receipt", EntryType: "absent"}, {Kind: "repo_stub", EntryType: "file", SHA256: "b", AfterSHA256: "b"}}
		}), change("new", "2026-01-04", nil)}, "new"},
		"an import of other servers":    {[]BackupRecord{change("other", "2026-01-03", importOf("figma"))}, ""},
		"an import of one of them":      {[]BackupRecord{change("again", "2026-01-03", importOf("figma", "linear"))}, "again"},
		"an import that took no server": {[]BackupRecord{change("other", "2026-01-03", importOf())}, ""},
	} {
		stopped := stopped
		if strings.HasPrefix(name, "an import") {
			stopped = stoppedImport
		}
		later, id := stopped.Later(append(c.others, stopped)), ""
		if later != nil {
			id = later.ID
		}
		if id != c.want {
			t.Errorf("%s: %q, want %q", name, id, c.want)
		}
	}
}

// What the files of a connected folder have is from MCPScope already, so nobody else worked on them.
func TestASecondConnectThatStops(t *testing.T) {
	s, _, connect := ownWork(t)
	connect()
	m, both := s.settings(), with("linear", "sentry")
	m.Servers["sentry"] = catalog("sentry").Servers["sentry"]
	s.save(m)
	before := s.work()
	s.editBackup(connect(both).BackupID, unfinished)
	rep := connect(both)
	if !slices.Contains(rep.Notes, tookBack) {
		t.Errorf("%q", rep.Notes)
	}
	s.restore(rep.BackupID)
	s.same("after one restore", s.work(), before)
}

// The restore of a change that was stopped can be stopped too, and so can the change after it.
func TestStoppedAgain(t *testing.T) {
	for calls := 1; ; calls += 3 { // all steps would take minutes on a slow computer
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
	for _, path := range []string{filepath.Join(web, ".codex"), filepath.Join(web, ".opencode/opencode.json"), filepath.Join(web, b3Plugin, "mcp_config.json"), s.at(".claude.json"), s.at(".codex/config.toml")} {
		if now[path] != before[path] {
			s.Errorf("%s: %q, want %q", path, now[path], before[path])
		}
	}
	file := filepath.Join(web, ".mcp.json")
	servers := func(files map[string]string) (doc struct{ McpServers map[string]any }) { // other keys in it can be newer
		_, text, _ := strings.Cut(files[file], " ")
		s.must(json.Unmarshal([]byte(text), &doc))
		return doc
	}
	if got, want := servers(now), servers(before); !sameJSON(got, want) {
		s.Errorf("%s: %v, want %v", file, got, want)
	}
}

// A disconnect that was stopped took out what MCPScope wrote, plain commands too. None of it was the owner's, so the next
// connect names nothing.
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
	if rep := s.connect(web); !slices.Equal(aboutStops(rep.Notes), []string{tookBack}) || s.read(file) != connected || !strings.Contains(connected, "playwright") {
		t.Errorf("%q %s", rep.Notes, s.read(file))
	}
}

// Other agents are a change too, and it can keep no backup of its own. Then the next one finds the change that was
// stopped as well.
func TestOtherAgentsAfterAStop(t *testing.T) {
	for name, opens := range map[string]bool{"no server opens": false, "a server opens": true} {
		t.Run(name, func(t *testing.T) {
			s, web, connect := ownWork(t)
			s.must(os.Remove(filepath.Join(web, ".opencode/opencode.json"))) // else it needs a takeover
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
			if (id != "") != opens || !said {
				t.Errorf("the backup %q, %+v", id, rep.Actions)
			}
			if named := namedBackups(s.connect(web).Notes); slices.Contains(named, first) == opens {
				t.Errorf("the next connect names %q", named)
			}
		})
	}
}

// unfinished makes of a complete backup one of a change that was stopped right before its end.
func unfinished(rec map[string]any, items []map[string]any) { delete(rec, "completed_at") }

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
		"another setting of Codex, and then MCPScope was there": func(s *sandbox) {
			s.edit("web-app/.codex/config.toml", "o3", "o4")
			s.update()
		},
		"another key for Claude Code, and then MCPScope was there": func(s *sandbox) {
			s.edit("web-app/.mcp.json", `"mcpServers": {`, `"inputs": ["mine"], "mcpServers": {`)
			s.update()
		},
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
				"the link ~/web-app/.codex to ~/dotfiles/codex", "the link ~/web-app/.opencode/opencode.json to ~/dotfiles/opencode.json", "the folder ~/web-app/" + b3Plugin,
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

// After a stop, the owner works on. What he takes away then is no work of the change, so it has to stay away. The next
// connect takes the change back first, and that brought it back without a word, and so did a restore.
func TestWhatIsGoneAfterAStopStaysAway(t *testing.T) {
	for what, work := range map[string]func(s *sandbox){
		"the file ~/web-app/.mcp.json with the servers notion, linear and postgres-local": func(s *sandbox) { s.must(os.Remove(s.at("web-app/.mcp.json"))) },
		"the server postgres-local in ~/web-app/.mcp.json":                                func(s *sandbox) { s.edit("web-app/.mcp.json", "postgres-local", "postgres-mine") },
		"the server linear in ~/.claude.json":                                             func(s *sandbox) { s.edit(".claude.json", linearEntry+", ", "") },
		"the file ~/.codex/config.toml with the server linear":                            func(s *sandbox) { s.must(os.Remove(s.at(".codex/config.toml"))) },
	} {
		for step, again := range map[int]bool{2: false, 4: true} { // before the files change, and before the global configs do
			s, web, connect := ownWork(t)
			want := s.theirs(func() { work(s) })
			if !s.stopAt(step, func() { connect() }) {
				t.Fatalf("no step %d", step)
			}
			stopped := s.last().ID
			work(s)
			sentence := "This is gone since then, and that change did not take it away, so it stays away: " + what + ". The backup has a copy in ~/.mcpscope/backups/" + stopped + "/objects/"
			if again {
				rep := connect()
				said := strings.Join(rep.Notes, " ")
				if strings.HasPrefix(what, "the server postgres") { // that is new work in the file, so nothing goes back first
					if strings.Contains(said, tookBack) || strings.Contains(s.read(s.at("web-app/.mcp.json")), "postgres-local") {
						t.Errorf("%q", said)
					}
					continue
				}
				if !strings.Contains(said, tookBack+" "+sentence) {
					t.Errorf("the report does not say %q: %q", sentence, said)
				}
				s.hidden("connected again", web)
				s.restore(rep.BackupID)
			} else if rep := s.restore(stopped); !slices.ContainsFunc(rep.Skipped, func(note string) bool { return strings.HasPrefix(note, sentence) }) {
				t.Errorf("the report does not say %q: %q", sentence, rep.Skipped)
			}
			now, file := s.work(), s.at("web-app/.mcp.json")
			now[file], want[file] = strings.ReplaceAll(now[file], ", ", ","), strings.ReplaceAll(want[file], ", ", ",") // the layout is MCPScope's
			if s.same("after the restore", now, want); t.Failed() {
				t.Fatalf("%s, stopped before step %d", what, step)
			}
		}
	}
}

// The record of a file that stays away stays away too. It said that the servers in the file are lost, and asked to bring them
// back or to delete one more backup.
func TestWhatStaysAwayIsNotLost(t *testing.T) {
	s, _, connect := ownWork(t)
	id := connect().BackupID
	if !s.stopAt(3, func() { s.restore(id) }) { // the entries of MCPScope are out of the files
		t.Fatal("it was not stopped")
	}
	s.must(os.Remove(s.at("web-app/.mcp.json")))
	rep := s.restore(s.last().ID)
	if len(rep.Skipped) != 1 || !strings.Contains(rep.Skipped[0], "so it stays away: the server postgres-local in ~/web-app/.mcp.json.") {
		t.Errorf("%q", rep.Skipped)
	}
	_, err := renderer.Render(s.settings(), renderer.Options{StateDir: s.state})
	s.must(err)
	if lost := lostBefore(s.settings(), s.state); len(lost) != 0 {
		t.Errorf("%+v", lost)
	}
}

// After a stop the service writes its files again, also one that the owner deleted in the meantime. Then the whole old file
// came back, because only entries of MCPScope were in the new one.
func TestAFileThatTheServiceWroteAgain(t *testing.T) {
	for name, had := range map[string]string{"the change took nothing": "", "the change took a server": notionEntry + ", "} {
		s, _, connect := ownWork(t)
		file := s.at("web-app/.mcp.json")
		s.write(file, `{"mcpServers": {`+had+postgresEntry+`}}`)
		if !s.stopAt(4, func() { connect() }) {
			t.Fatal("it was not stopped")
		}
		stopped := s.last().ID
		s.must(os.Remove(file))
		_, err := renderer.Render(s.settings(), renderer.Options{StateDir: s.state})
		s.must(err)
		rep := s.restore(stopped)
		text, err := readFile(file)
		s.must(err)
		if had == "" {
			s.says(rep, "so it stays away: the file ~/web-app/.mcp.json with the server postgres-local.")
			if text != nil {
				t.Errorf("%s: %s", name, text)
			}
			continue
		}
		s.says(rep, "so it stays away: the server postgres-local in ~/web-app/.mcp.json.")
		if !bytes.Contains(text, []byte("mcp.notion.com")) || bytes.Contains(text, []byte("postgres")) {
			t.Errorf("%s: %s", name, text)
		}
	}
}

// Version 0.3 did not note what it took out of the global settings. After a stop of it, nobody said that a server is gone
// there, and an undo of the next connect does not bring it back.
func TestAStopOfVersion03NamesTheGlobalServers(t *testing.T) {
	s, web, connect := ownWork(t)
	before := s.work()
	first := connect().BackupID
	s.asVersion03(first)
	s.editBackup(first, unfinished)
	rep := connect(func(o *AdoptOptions) { o.Servers = nil })
	want := "The last change of this folder was stopped in the middle, and it can have taken this away: the server linear in ~/.claude.json and the server linear in ~/.codex/config.toml. After an undo of this change, `mcpscope restore " + first + "` brings it back."
	if !slices.Contains(rep.Notes, want) {
		t.Errorf("the notes are %q, and none is %q", rep.Notes, want)
	}
	s.restore(rep.BackupID)
	s.ownWorkIsBack(web, before, []string{first})
}

// Git can take files away that a stopped change left. Then render, doctor and audit said that all is well, and only the
// next change of the folder knew better.
func TestWhatIsGoneSinceAStop(t *testing.T) {
	for _, when := range []string{"at once", "after a render"} {
		t.Run(when, func(t *testing.T) {
			named := 0
			for step := 0; ; step++ {
				s := newSandbox(t)
				s.save(catalog("notion"))
				web := s.newRepo("web-app")
				s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
				if !s.stopAt(step, func() { s.connect(web, with("notion"), takeover) }) {
					break
				}
				s.git(web, "clean", "-q", "-fdX")
				gone := !strings.Contains(s.read(filepath.Join(web, ".mcp.json")), "postgres-mcp")
				if when != "at once" { // the service does that
					s.update()
				}
				if list := Lost(s.settings(), s.state); s.names(list) != gone {
					t.Fatalf("stopped before step %d: gone is %v, and it says %+v", step, gone, list)
				}
				if s.names(LostSinceStop(s.state)) {
					named++
				}
			}
			if named == 0 {
				t.Error("no stop took a server away")
			}
		})
	}
}

// names reports whether a list has the owner's postgres-local.
func (s *sandbox) names(list []LostServers) bool {
	return slices.ContainsFunc(list, func(l LostServers) bool {
		return strings.Contains(l.Note, "postgres-local") && strings.Contains(l.Note, "~/web-app/.mcp.json") && l.RepoPath == s.at("web-app")
	})
}

// A change can also be stopped right before its end. A disconnect has put everything in its place by then, and Git still
// ignores the files.
func TestWhatIsGoneSinceAStopAtTheEnd(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	file := filepath.Join(web, ".mcp.json")
	s.write(file, `{"mcpServers": {`+postgresEntry+`}}`)
	s.connect(web, with("notion"))
	id := s.disconnect("web-app", true).BackupID
	s.editBackup(id, unfinished)
	if list := LostSinceStop(s.state); len(list) != 0 {
		t.Errorf("nothing is gone: %+v", list)
	}
	s.must(os.Remove(file))
	list := LostSinceStop(s.state)
	if len(list) != 1 || !s.names(list) || !strings.Contains(list[0].Repair, "`mcpscope restore "+id+"`") || !strings.Contains(list[0].Repair, "`mcpscope backups delete "+id+" --confirm lost`") {
		t.Fatalf("%+v", list)
	}
	if only, err := OnlyCopies(s.state); err != nil || only[id] == nil {
		t.Errorf("%v %v", only, err)
	}
	s.must(manifest.WithLock(s.path, func() error {
		if list := LostSinceStop(s.state); len(list) != 0 {
			t.Errorf("a change is at work: %+v", list)
		}
		return nil
	}))
	s.must(os.RemoveAll(web))
	if list := LostSinceStop(s.state); len(list) != 0 {
		t.Errorf("the owner deleted the whole repository: %+v", list)
	}
}

// If a saved file is out of reach, deleting the backup could lose the only copy of
// the owner's servers. Once the file is readable again the same backup still works.
func TestAStoppedChangeKeepsItsOnlyCopy(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	file := filepath.Join(web, ".mcp.json")
	s.write(file, twoServers)
	before := s.work()
	if !s.stopAt(4, func() { s.connect(web, with("notion"), takeover) }) {
		t.Fatal("the change did not stop")
	}
	rec := s.last()
	saved := filepath.Join(backupsRoot(s.state), rec.ID, rec.at(file).SnapshotRel)
	s.must(os.Rename(saved, saved+".away"))
	_, err := Adopt(s.options(web, with("notion"), takeover))
	s.mentions(err, "mcpscope restore "+rec.ID)
	if err != nil && strings.Contains(err.Error(), "backups delete") {
		t.Errorf("unsafe advice: %v", err)
	}
	s.must(os.Rename(saved+".away", saved))
	s.restore(rec.ID)
	s.same("after the restore", s.work(), before)
}

// A finished import of a different server must not hide an earlier stopped import
// that already wrote a key to the vault before saving manifest.json; only a finished
// import covering the same server (or restoring the stopped one) settles it.
func TestStoppedImportNotHiddenByLaterImportOfDifferentServer(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("linear"))
	global := s.at(".claude.json")
	s.write(global, `{"mcpServers":{"sentry":{"type":"http","url":"https://sentry.example/mcp"},"github":{"type":"http","url":"https://github.example/mcp"}}}`)

	store, err := oauth.NewStore(s.state)
	s.must(err)

	// Start an import of sentry that writes sentry's key to the vault, then stops before manifest.Save.
	if !s.stopAt(1, func() { s.importSentry(global) }) {
		t.Fatal("importSentry did not stop before manifest.Save")
	}
	list, err := ListBackups(s.state)
	s.must(err)
	if len(list) != 1 || list[0].Finished() {
		t.Fatalf("expected 1 unfinished sentry backup, got %+v", list)
	}
	stoppedID := list[0].ID

	// Before any later import, UnfinishedChanges reports the stopped sentry import.
	if got := UnfinishedChanges(s.state, s.path); len(got) != 1 || !strings.Contains(got[0].Repair, stoppedID) {
		t.Fatalf("expected stopped sentry import before github import, got %+v", got)
	}

	// Now finish an unrelated import of github.
	githubURL := "https://github.example/mcp"
	githubRef := manifest.VaultedHeaderPrefix + "github/x-api-key"
	afterGithub := s.settings()
	afterGithub.Servers["github"] = manifest.ServerConfig{
		Transport: "http",
		URL:       githubURL,
		BrokerID:  "github",
		AuthTier:  "vaulted_header",
		Headers: map[string]string{
			"X-Api-Key": githubRef,
		},
	}
	s.must(manifest.WithLock(s.path, func() error {
		return store.WithWriteLock(func(w *oauth.Writer) error {
			_, err := OnboardTransaction(s.state, s.path, w.Path(), "plan-github", afterGithub, []string{global}, func() error { return nil }, func(opts renderer.Options) error {
				if err := w.PutHeader(githubRef, githubURL, "github-secret"); err != nil {
					return err
				}
				return manifest.Save(s.path, afterGithub)
			})
			return err
		})
	}))

	// The stopped sentry import must STILL be open (not hidden by github's finished import).
	list, err = ListBackups(s.state)
	s.must(err)
	idx := slices.IndexFunc(list, func(b BackupRecord) bool { return b.ID == stoppedID })
	if idx < 0 {
		t.Fatalf("stopped backup %s vanished", stoppedID)
	}
	if later := list[idx].Later(list); later != nil {
		t.Fatalf("unrelated github import %s falsely replaced stopped sentry import %s", later.ID, stoppedID)
	}
	if got := UnfinishedChanges(s.state, s.path); len(got) != 1 || !strings.Contains(got[0].Repair, stoppedID) {
		t.Fatalf("UnfinishedChanges hid stopped sentry import after github import: %+v", got)
	}

	// Finishing an import of sentry itself DOES settle the earlier stopped sentry import.
	s.importSentry(global)
	list, err = ListBackups(s.state)
	s.must(err)
	idx = slices.IndexFunc(list, func(b BackupRecord) bool { return b.ID == stoppedID })
	if later := list[idx].Later(list); later == nil {
		t.Fatalf("finished import of same server sentry did not settle stopped sentry import %s", stoppedID)
	}
}
