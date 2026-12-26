package migrate

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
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

// A change can also stop between the note about a write and the write itself, or right after the write. The notes end in the
// middle then, and the file has to tell which of the two it was. It cannot do that any more when the next change wrote there
// too, so that one asks before it begins.
func TestAStopInTheMiddleOfAWrite(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web, other := s.newRepo("web-app"), s.newRepo("api-server")
	file := filepath.Join(web, ".mcp.json")
	before := s.work()
	s.stopAt(4, func() { s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"claude"} }) })
	id := s.last().ID
	notes := filepath.Join(backupsRoot(s.state), id, notesFile)
	whole, wrote := strings.TrimSuffix(s.read(notes), "\n"), s.read(file)
	touched := func(when string, want bool) {
		t.Helper()
		rec, err := readReceipt(s.state, id)
		if s.must(err); rec.at(file).touched() != want {
			t.Errorf("%s: %+v", when, rec.at(file))
		}
	}
	s.write(notes, whole)
	touched("the write came", true)
	s.must(os.Remove(file))
	touched("it did not come", false)
	s.write(notes, whole[:len(whole)-9])
	s.write(file, wrote)
	touched("the disk did not get the whole line, so the write did not begin", false)
	receipt, elsewhere := filepath.Join(filepath.Dir(notes), "receipt.json"), s.at("other/manifest.json")
	saved := s.read(receipt)
	s.write(notes, whole)
	s.must(manifest.Save(elsewhere, catalog("notion")))
	s.restore(s.connect(other, with("notion"), func(o *AdoptOptions) { o.ManifestPath = elsewhere }).BackupID)
	if s.read(notes) != whole { // it does not have the lock of these settings, so the first change can still be at work
		t.Error("a change with other settings asked too")
	}
	s.must(os.RemoveAll(filepath.Dir(elsewhere)))
	for _, came := range []bool{false, true} {
		s.write(receipt, saved)
		if s.write(notes, whole); !came {
			s.must(os.Remove(file))
		}
		s.restore(s.connect(other, with("notion")).BackupID)
		if s.write(file, wrote); came {
			s.must(os.Remove(file))
		}
		touched("the next change asked in time", came)
	}
	s.write(file, wrote)
	s.restore(id)
	s.same("after the restore", s.work(), before)
}

// cutOff makes a change, and leaves its backup as if the computer had stopped right behind the last write.
func (s *sandbox) cutOff(change func()) (id, bundle string) {
	s.Helper()
	receipt := ""
	s.meanwhile(0, func() {
		id = s.last().ID
		bundle = filepath.Join(backupsRoot(s.state), id)
		receipt = s.read(filepath.Join(bundle, "receipt.json"))
	}, change)
	s.write(filepath.Join(bundle, "receipt.json"), receipt)
	return id, bundle
}

const twoServers = "{\n  \"mcpServers\": {\n    " + notionEntry + ",\n    " + postgresEntry + "\n  },\n  \"inputs\": []\n}\n"

func onlyClaude(o *AdoptOptions) {
	o.Vendors, o.PruneGlobal, o.Confirm = []string{"claude"}, true, []string{"prune"}
}

// Whoever works in the file after such a stop leaves neither the old text nor the new one. A server that its owner took out
// came back then, because the notes say that the change was about to do that.
func TestLaterWorkAfterAStopInTheMiddleOfAWrite(t *testing.T) {
	const mcp, global = "web-app/.mcp.json", ".claude.json"
	replace := func(old, new string) func(text string) string {
		return func(text string) string { return strings.Replace(text, old, new, 1) }
	}
	setting := replace(`"inputs": []`, `"inputs": ["mine"]`)
	for name, c := range map[string]struct {
		file string // of the last write
		came bool   // that write
		work func(text string) string
		gone string
	}{
		"it did not come": {mcp, false, setting, ""},
		"it came":         {mcp, true, setting, ""},
		"it did not come, and a server went away":       {mcp, false, replace(notionEntry+",\n    ", ""), "the server notion in ~/web-app/.mcp.json"},
		"a server did not leave the global config":      {global, false, setting, ""},
		"a server left the global config":               {global, true, setting, ""},
		"the global config lost another one since then": {global, false, replace(",\n    "+postgresEntry, ""), "the server postgres-local in ~/.claude.json"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web, file := s.newRepo("web-app"), s.at(c.file)
			s.write(file, twoServers)
			id, bundle := s.cutOff(func() { s.connect(web, with("notion"), takeover, onlyClaude) })
			s.write(filepath.Join(bundle, notesFile), strings.TrimSuffix(s.read(filepath.Join(bundle, notesFile)), "\n"))
			if !c.came {
				s.write(file, twoServers)
			}
			s.write(file, c.work(s.read(file)))
			rep := s.restore(id)
			if got, want := s.read(file), c.work(twoServers); got != want {
				t.Errorf("got  %s\nwant %s", got, want)
			}
			if said := strings.Join(rep.Skipped, " "); c.gone == "" && said != "" || !strings.Contains(said, c.gone) {
				t.Errorf("the report does not name %q: %q", c.gone, said)
			}
		})
	}
}

// A rollback can stop there too. It was about to leave nothing of the change in the file, and its note says so.
func TestLaterWorkAfterARollbackThatStopsInTheMiddleOfAWrite(t *testing.T) {
	for name, c := range map[string]struct {
		file  string
		begin func(s *sandbox, web string) (change func())
	}{
		"of a connect": {"web-app/.mcp.json", func(s *sandbox, web string) func() {
			return func() { s.connect(web, with("notion"), takeover, onlyClaude) }
		}},
		"of a restore": {".claude.json", func(s *sandbox, web string) func() {
			id := s.connect(web, with("notion"), takeover, onlyClaude).BackupID
			return func() { s.restore(id) }
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web, file := s.newRepo("web-app"), s.at(c.file)
			s.write(s.at("web-app/.mcp.json"), twoServers)
			s.write(s.at(".claude.json"), twoServers)
			begin := c.begin(s, web)
			work := func() { s.edit(c.file, `"inputs": []`, `"inputs": ["mine"]`) }
			want := s.theirs(work)
			id, bundle := s.cutOff(begin)
			rec, err := readReceipt(s.state, id)
			s.must(err)
			back := &change{BackupRecord: rec, bundle: bundle, wrote: map[string]string{file: rec.at(file).AfterSHA256}}
			if !s.stopAt(-1, func() { s.must(back.put(file, rec.at(file), nil, func() error { panic(stop{}) })) }) {
				t.Fatal("it was not stopped")
			}
			work()
			s.restore(id)
			s.same("after the restore", s.work(), want)
		})
	}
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

// The restore of an import that was stopped left out the servers that MCPScope had before. It only guessed what
// the import had taken out of the global settings.
func TestAnImportThatStopsCanBeTakenBack(t *testing.T) {
	for step, stopped := 0, true; stopped; step++ {
		s := newSandbox(t)
		s.save(catalog("notion"))
		claude := filepath.Join(s.home, ".claude.json")
		s.write(claude, `{"mcpServers": {`+notionEntry+`, "sentry": {"type": "http", "url": "https://mcp.sentry.dev/mcp", "headers": {"X-Api-Key": "key-1"}}}}`)
		before, settings := s.read(claude), s.read(s.path)
		stopped = s.stopAt(step, func() { s.importSentry(claude) })
		rep := s.restore(s.last().ID)
		if len(rep.Skipped) != 0 || s.read(claude) != before || s.read(s.path) != settings {
			t.Fatalf("stopped before step %d: %q\n%s\n%s", step, rep.Skipped, s.read(claude), s.read(s.path))
		}
	}
}

// shareFiles puts links to a folder of the owner where the agents have their config files. Several
// repositories can use such a folder.
func (s *sandbox) shareFiles(web string) (shared string) {
	s.Helper()
	shared = filepath.Join(s.home, "shared")
	s.write(filepath.Join(shared, "web-app.mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
	s.write(filepath.Join(shared, "codex", "config.toml"), "model = \"o3\"\n\n[mcp_servers.playwright]\ncommand = \"playwright-mcp\"\n")
	s.write(filepath.Join(shared, "plugin", "plugin.json"), `{"name": "mine"}`)
	s.write(filepath.Join(shared, "plugin", "mcp_config.json"), `{"mcpServers": {`+postgresEntry+`}}`)
	for path, target := range map[string]string{".mcp.json": "web-app.mcp.json", ".codex": "codex", ".agents/plugins/mcpscope-repo": "plugin"} {
		link := filepath.Join(web, path)
		s.must(os.MkdirAll(filepath.Dir(link), 0o755))
		s.must(os.Symlink(filepath.Join(shared, target), link))
	}
	return shared
}

// restorable are changes with a restore that writes many files. Some have the access token in them,
// one is a whole folder, and links lead to files of the owner.
var restorable = map[string]func(s *sandbox, web string) (id string){
	"connect over links": func(s *sandbox, web string) string {
		s.shareFiles(web)
		return s.connect(web, with("notion"), takeover).BackupID
	},
	"connect over the plugin of B3": func(s *sandbox, web string) string {
		s.write(filepath.Join(web, b3Plugin, "mcp_config.json"), `{"mcpServers": {"figma": {"serverUrl": "https://mcp.figma.com/mcp"}}}`)
		s.write(filepath.Join(web, b3Plugin, "skills", "deploy", "SKILL.md"), "# Deploy\n")
		s.write(filepath.Join(s.home, ".claude.json"), `{"mcpServers": {`+notionEntry+`}}`)
		s.write(filepath.Join(s.home, ".codex", "config.toml"), "[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n")
		return s.connect(web, with("notion"), takeover, func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} }).BackupID
	},
	"connect before the owner moved files": func(s *sandbox, web string) string {
		s.write(filepath.Join(web, ".mcp.json"), configs[".mcp.json"])
		id := s.connect(web, with("notion")).BackupID
		s.moveAway(web, ".mcp.json", ".mcp.json")
		s.moveAway(web, ".codex/config.toml", ".codex")
		return id
	},
	"connect of a file that has only another mode now": func(s *sandbox, web string) string {
		file := filepath.Join(web, ".mcp.json")
		s.write(file, `{"mcpServers": {`+postgresEntry+`}}`)
		s.must(os.Chmod(file, 0o644))
		id := s.connect(web, with("notion")).BackupID
		s.disconnect("web-app", true)
		s.must(os.Chmod(file, 0o600))
		return id
	},
	"disconnect": func(s *sandbox, web string) string {
		s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
		s.connect(web, with("notion"))
		return s.disconnect("web-app", true).BackupID
	},
	"disconnect that came back already": func(s *sandbox, web string) string {
		s.connect(web, with("notion"))
		s.edit("web-app/.mcp.json", "\n  }\n", ",\n    "+postgresEntry+"\n  }\n") // behind the entries of MCPScope
		id := s.disconnect("web-app", true).BackupID
		s.restore(id)
		return id
	},
}

// The files with the access token came back before the lines that hide them from Git, so a stop in
// between let Git see them. Nothing could take back a restore that stopped behind a folder.
func TestARestoreThatStopsCanBeTakenBack(t *testing.T) {
	for name, change := range restorable {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			id := change(s, web)
			before, records, newest := s.work(), s.records(), s.last().ID
			for step, stopped := 0, true; stopped; step++ { // each one begins where the undo of the last one ended
				stopped = s.stopAt(step, func() { s.restore(id) })
				s.hidden("after the stop", web)
				undo := s.last()
				if undo.ID == newest && !stopped { // nothing was left to restore
					s.same("after the restore", s.work(), before)
					break
				}
				if undo.RestoreOf != id || (undo.CompletedAt == "") != stopped {
					t.Errorf("%+v", undo)
				}
				notes := filepath.Join(backupsRoot(s.state), undo.ID, notesFile)
				if text, _ := os.ReadFile(notes); stopped && len(text) > 0 { // nobody noted the end of the last write
					s.write(notes, strings.TrimSuffix(string(text), "\n"))
				}
				rep := s.restore(undo.ID)
				if len(rep.Skipped) != 0 {
					t.Errorf("%q", rep.Skipped)
				}
				s.same("after the undo", s.work(), before)
				if left := s.records(); !slices.Equal(left, records) {
					t.Errorf("the records are %q, and they were %q", left, records)
				}
				if t.Failed() {
					t.Fatalf("stopped before step %d", step)
				}
				s.forget(undo.ID, rep.UndoBackupID)
			}
		})
	}
}

// The report said that a file of MCPScope has to stay, although the link of the owner was in the place of its folder again.
func TestARestoreOverLinksNeedsNoWords(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.shareFiles(web)
	before := s.work()
	if rep := s.restore(s.connect(web, with("notion"), takeover).BackupID); len(rep.Skipped) != 0 {
		t.Errorf("%q", rep.Skipped)
	}
	s.same("after the restore", s.work(), before)
}

// Who sees that a restore stopped makes it again, and then there are two backups to take it back with.
func TestARestoreThatIsMadeAgainCanBeTakenBack(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	id := restorable["connect over links"](s, web)
	before := s.work()
	for step := 0; s.stopAt(step, func() { s.restore(id) }); step++ {
		first := s.last().ID
		second, third := s.restore(id).UndoBackupID, ""
		if second != "" { // it did the rest
			third = s.restore(second).UndoBackupID
		}
		rep := s.restore(first)
		if len(rep.Skipped) != 0 {
			t.Errorf("%q", rep.Skipped)
		}
		s.same("after both ways back", s.work(), before)
		if t.Failed() {
			t.Fatalf("stopped before step %d", step)
		}
		s.forget(first, second, third, rep.UndoBackupID)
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
			err := s.failAt(12, func() error { _, err := Restore(s.state, id); return err }) // its last step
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
	for name, change := range restorable {
		t.Run("restore of a "+name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			id := change(s, web)
			before, newest := s.work(), s.last().ID
			for step := 0; ; step++ {
				err := s.failAt(step, func() error { _, err := Restore(s.state, id); return err })
				if err == nil {
					break
				}
				s.mentions(err, "nothing was changed", "the disk is full")
				s.same("after the error", s.work(), before)
				if last := s.last(); last.ID != newest {
					t.Errorf("the restore failed, but its backup is in the list: %+v", last)
				}
				if t.Failed() {
					t.Fatalf("step %d failed", step)
				}
			}
		})
	}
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

// behindALink connects a repository, and then its owner moves the config file into a folder of his own and makes a link to it.
// undo takes back a disconnect after that.
func behindALink(t *testing.T) (s *sandbox, web, mine, undo string) {
	t.Helper()
	s = newSandbox(t)
	s.save(catalog("notion"))
	web, mine = s.newRepo("web-app"), s.at("dotfiles/config.toml")
	config := filepath.Join(web, ".codex/config.toml")
	s.write(config, "model = \"o3\"\n")
	s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"codex"} })
	s.must(errors.Join(os.Mkdir(filepath.Dir(mine), 0o755), os.Rename(config, mine), os.Symlink(mine, config)))
	return s, web, mine, s.disconnect("web-app", true).BackupID
}

// The backup of a restore did not say that such a file belongs to the repository. When somebody stopped the restore and made
// it again, nobody could take that one back: MCPScope took the file for the settings of Codex for all work.
func TestTheUndoOfARestoreBehindALink(t *testing.T) {
	for _, step := range []int{3, 4} { // the receipts are back, and the settings are not
		s, _, mine, undo := behindALink(t)
		before := s.read(mine)
		if !s.stopAt(step, func() { s.restore(undo) }) {
			t.Fatal("the restore has no such step")
		}
		again := s.restore(undo).UndoBackupID
		if s.read(mine) == before {
			t.Error("the entries did not come back")
		}
		if s.restore(again); s.read(mine) != before {
			t.Errorf("step %d: %s", step, s.read(mine))
		}
	}
}

// The owner can keep a config file in a folder of his own, with a link to it. A restore writes there too, and when it is
// killed, a file with the access token stays there. No command looked into that folder again, and no line of MCPScope
// hides it in his other repository.
func TestWhatAStopLeavesBehindALink(t *testing.T) {
	for name, next := range map[string]func(s *sandbox, web, id string){
		"a render":     func(s *sandbox, _, _ string) { s.update() },
		"a restore":    func(s *sandbox, _, id string) { s.restore(id) },
		"a connect":    func(s *sandbox, web, _ string) { s.connect(web, with("notion"), onlyClaude) },
		"another one":  func(s *sandbox, _, _ string) { s.connect(s.newRepo("api-server"), with("notion")) },
		"a disconnect": func(s *sandbox, _, _ string) { s.disconnect("web-app", true) },
		"backups delete": func(s *sandbox, _, id string) {
			_, err := DeleteBackups(s.state, []string{id})
			s.must(err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, web, mine, undo := behindALink(t)
			id, bundle := s.cutOff(func() { s.restore(undo) })
			notes := filepath.Join(bundle, notesFile)
			before, there, ok := strings.Cut(s.read(notes), `{"path":"`+mine)
			if !ok {
				t.Fatalf("nothing was written behind the link: %s", before)
			}
			line, _, _ := strings.Cut(there, "\n")
			s.write(notes, before+`{"path":"`+mine+line)
			left := filepath.Join(filepath.Dir(mine), ".mcpscope-17.tmp")
			s.write(left, "Bearer 1")

			rep, err := renderer.Render(s.settings(), renderer.Options{StateDir: s.state, CheckOnly: true})
			if err != nil || !slices.ContainsFunc(rep.Actions, func(a renderer.Action) bool { return a.Path == left && a.Status == "drift" }) {
				t.Errorf("a check does not name it: %+v %v", rep, err)
			}
			next(s, web, id)
			if _, err := os.Lstat(left); !os.IsNotExist(err) {
				t.Error("it is still there", err)
			}
		})
	}
}

// The error of a full disk had a second line about a file that never came.
func TestAPlanThatCannotBeSaved(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "backup")
	if err := os.WriteFile(bundle, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (&change{BackupRecord: &BackupRecord{}, bundle: bundle}).plan(catalog("notion")); err == nil || strings.Contains(err.Error(), "remove") || strings.Contains(err.Error(), "\n") {
		t.Errorf("%v", err)
	}
}
