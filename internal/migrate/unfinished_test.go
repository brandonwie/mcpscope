package migrate

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

const finished = "The last change of this folder was stopped in the middle, so MCPScope finished it first."

// unfinishedNow returns the changes that still need their owner, each with its command.
func (s *sandbox) unfinishedNow() (notes []string) {
	for _, u := range UnfinishedChanges(s.state, s.path) {
		notes = append(notes, u.Note+" "+u.Repair)
	}
	return notes
}

// repair runs the command that a note names.
func (s *sandbox) repair(note string) *RestoreReport {
	s.Helper()
	_, id, found := strings.Cut(note, ": mcpscope restore ")
	if !found {
		s.Fatalf("no command in %q", note)
	}
	list, err := ListBackups(s.state)
	s.must(err)
	if i := slices.IndexFunc(list, func(b BackupRecord) bool { return b.ID == id }); i < 0 || list[i].Later(list) != nil { // the command refuses it then
		s.Fatalf("%s is no backup to restore: %+v", id, list)
	}
	return s.restore(id)
}

// configs are the files of the owner, without the settings of MCPScope and the lines that hide its files.
func (s *sandbox) configs() map[string]string {
	files := s.work()
	maps.DeleteFunc(files, func(path, _ string) bool { return path == s.path || strings.HasSuffix(path, "/info/exclude") })
	return files
}

// Who takes a connect back wants his servers back. When that was stopped, the next change took them out of his files
// again, and neither named them nor the way to get them.
func TestAStoppedRestoreIsFinished(t *testing.T) {
	for name, next := range map[string]func(s *sandbox, connect func(...func(*AdoptOptions)) *AdoptReport) (notes []string, undo string){
		"a disconnect": func(s *sandbox, _ func(...func(*AdoptOptions)) *AdoptReport) ([]string, string) {
			rep := s.disconnect("web-app", true)
			return rep.Notes, ""
		},
		"a connect": func(_ *sandbox, connect func(...func(*AdoptOptions)) *AdoptReport) ([]string, string) {
			if rep := connect(dryRun); !slices.Contains(rep.Notes, strings.Replace(finished, "finished", "finishes", 1)) {
				t.Errorf("the plan: %q", rep.Notes)
			}
			rep := connect()
			return rep.Notes, rep.BackupID
		},
	} {
		t.Run(name, func(t *testing.T) {
			done := 0
			for step := 0; ; step++ {
				s, _, connect := ownWork(t)
				before := s.work()
				first := connect().BackupID
				connected := s.work()
				if !s.stopAt(step, func() { s.restore(first) }) {
					break
				}
				notes := s.unfinishedNow()
				if len(notes) == 0 {
					s.same("nothing was done yet", s.work(), connected)
					continue
				}
				if want := "The last restore of ~/web-app was stopped in the middle, so a part of it can be missing. Finish it with: mcpscope restore " + first; !slices.Equal(notes, []string{want}) {
					t.Errorf("%q", notes)
				}
				if len(s.settings().Repos) == 0 {
					s.repair(notes[0])
				} else {
					said, undo := next(s, connect)
					if done++; !slices.Contains(said, finished) {
						t.Errorf("%q", said)
					}
					if undo != "" {
						s.restore(undo)
					}
				}
				s.same("the owner has everything again", s.work(), before)
				if notes := s.unfinishedNow(); len(notes) > 0 {
					t.Errorf("after the end of it: %q", notes)
				}
				if t.Failed() {
					t.Fatalf("stopped before step %d", step)
				}
			}
			if done < 3 {
				t.Errorf("only %d steps left something to finish", done)
			}
		})
	}
}

// Without the backup that it restored, nobody can finish it. What the owner has again stays with him.
func TestAStoppedRestoreWithoutItsBackup(t *testing.T) {
	s, web, connect := ownWork(t)
	first := connect().BackupID
	s.stopAt(10, func() { s.restore(first) })
	file := filepath.Join(web, ".mcp.json")
	if !strings.Contains(s.read(file), "my-linear") {
		t.Fatal(s.read(file))
	}
	_, err := DeleteBackups(s.state, []string{first})
	s.must(err)
	if rep := s.disconnect("web-app", true); slices.Contains(rep.Notes, finished) || slices.Contains(rep.Notes, tookBack) || !strings.Contains(s.read(file), "my-linear") {
		t.Errorf("%q %s", rep.Notes, s.read(file))
	}
}

// Nobody told the owner what a connect had taken before it was stopped, unless he connected or disconnected the same
// folder again. Then he follows the one command, and everything is as before.
func TestEachStopOfAConnectIsNamed(t *testing.T) {
	named := 0
	for step := 0; ; step++ {
		s, _, connect := ownWork(t)
		before, configs := s.work(), s.configs()
		if !s.stopAt(step, func() { connect() }) {
			if notes := s.unfinishedNow(); len(notes) > 0 {
				t.Errorf("nothing was stopped: %q", notes)
			}
			break
		}
		notes := s.unfinishedNow()
		switch {
		case len(notes) == 0: // `mcpscope doctor` names the config files that are not there yet
			s.same("nobody says a word", s.configs(), configs)
		case len(notes) > 1 || !strings.HasPrefix(notes[0], "The last change of ~/web-app was stopped in the middle, "):
			t.Errorf("%q", notes)
		default:
			if named++; strings.Contains(s.read(s.at("web-app/.mcp.json")), "my-linear") != !strings.Contains(notes[0], "the server linear in ~/web-app/.mcp.json") {
				t.Errorf("%q", notes)
			}
			s.repair(notes[0])
			s.same("after the command", s.work(), before)
		}
		if notes := s.unfinishedNow(); len(notes) > 0 {
			t.Errorf("after the command: %q", notes)
		}
		if t.Failed() {
			t.Fatalf("stopped before step %d", step)
		}
	}
	if named < 2 {
		t.Errorf("only %d stops were named", named)
	}
}

// The undo of a disconnect was stopped. The files have the access token again, and nobody told that, because no
// repository is connected.
func TestAFolderWithEntriesThatIsNotConnected(t *testing.T) {
	said := 0
	for step := 0; ; step++ {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
		s.connect(web, with("notion"))
		id := s.disconnect("web-app", true).BackupID
		before, configs := s.work(), s.configs()
		if !s.stopAt(step, func() { s.restore(id) }) {
			break
		}
		list := UnfinishedChanges(s.state, s.path)
		if len(list) == 0 {
			s.same("nobody says a word", s.configs(), configs)
			continue
		}
		if len(list) > 1 || list[0].Repair != "Finish it with: mcpscope restore "+id {
			t.Errorf("%+v", list)
		}
		s.must(os.Rename(web, web+"-away"))
		if notes := s.unfinishedNow(); len(notes) > 0 {
			t.Errorf("the whole folder is away: %q", notes)
		}
		s.must(os.Rename(web+"-away", web))
		if out := list[0].Out; len(s.settings().Repos) > 0 {
			if out != "" {
				t.Errorf("it is connected again, so a disconnect works: %+v", list)
			}
		} else if said++; out != "mcpscope restore "+s.last().ID {
			t.Errorf("%+v", list)
		} else {
			s.repair("Take MCPScope out of it with: " + out)
			s.same("after the way out", s.work(), before)
		}
		if t.Failed() {
			t.Fatalf("stopped before step %d", step)
		}
	}
	if said == 0 {
		t.Error("no stop left entries without a repository")
	}
}

// A change that is at work looks like one that was stopped, but it holds the lock of the settings.
func TestAChangeAtWorkIsNotUnfinished(t *testing.T) {
	s, _, connect := ownWork(t)
	looked := false
	atStep = func(n int) error {
		if n == 4 {
			looked = len(openChanges(s.state, s.path)) > 0
			if notes := s.unfinishedNow(); len(notes) > 0 {
				t.Errorf("%q", notes)
			}
		}
		return nil
	}
	defer func() { atStep = func(int) error { return nil } }()
	if connect(); !looked {
		t.Error("this step comes before the change did anything")
	}
}

// The advice was only to delete the backup, and that was the only place with the servers of the owner.
func TestAStopThatCannotGoBackYet(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	file, codex := filepath.Join(web, ".mcp.json"), filepath.Join(web, ".codex")
	s.write(file, `{"mcpServers": {"notion": {"command": "my-notion"}}}`)
	s.write(filepath.Join(codex, "config.toml"), "model = \"o3\"\n")
	before := s.work()
	s.editBackup(s.connect(web, with("notion"), takeover).BackupID, unfinished)
	id := s.last().ID
	s.must(os.Chmod(codex, 0o500))
	t.Cleanup(func() { _ = os.Chmod(codex, 0o700) })
	_, err := Adopt(s.options(web, with("notion"), takeover))
	s.mentions(err, "MCPScope cannot take it back yet: web-app: cannot change ~/web-app/.codex/config.toml: permission denied. Allow it with: chmod u+rwx ~/web-app/.codex.", "run the same command again.",
		" Only its backup still has the server notion in ~/web-app/.mcp.json. To go on without that: mcpscope backups delete "+id+" --confirm lost")
	if only, err := OnlyCopies(s.state); err != nil || len(only) != 1 || !slices.Equal(only[id], []string{"the server notion in ~/web-app/.mcp.json"}) {
		t.Errorf("%q", only)
	}
	s.must(os.Chmod(codex, 0o755))
	rep := s.connect(web, with("notion"), takeover)
	if !slices.Contains(rep.Notes, tookBack) {
		t.Errorf("%q", rep.Notes)
	}
	if only, _ := OnlyCopies(s.state); len(only[id]) > 0 { // it went back, and the next report said what it took
		t.Errorf("%q", only)
	}
	s.restore(rep.BackupID)
	s.same("after the repair", s.work(), before)
}

// A second import that finds nothing new ends well, but it does not bring back what the first one took. The restore of
// the first one led to the second one, and that one led nowhere.
func TestAnImportAfterAStop(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog())
	global := s.at(".claude.json")
	s.write(global, `{"mcpServers": {"sentry": {"type": "http", "url": "https://mcp.sentry.dev/mcp"}}}`)
	before := s.read(global)
	stopped := s.importSentry(global)
	s.editBackup(stopped, unfinished)
	want := "The last import was stopped in the middle, and since then this is gone: the server sentry in ~/.claude.json. Take it back with: mcpscope restore " + stopped
	if notes := s.unfinishedNow(); !slices.Equal(notes, []string{want}) {
		t.Errorf("%q", notes)
	}
	m := s.settings()
	_, err := OnboardTransaction(s.state, s.path, filepath.Join(s.state, "vault.enc"), "", m, []string{global}, func() error { return nil }, func(opts renderer.Options) error { return manifest.Save(s.path, m) })
	s.must(err)
	notes := s.unfinishedNow()
	if !slices.Equal(notes, []string{want}) {
		t.Fatalf("after the second import: %q", notes)
	}
	if s.repair(notes[0]); s.read(global) != before || len(s.settings().Servers) > 0 {
		t.Errorf("after the command: %s, %+v", s.read(global), s.settings().Servers)
	}
}

// A 0.3 connect could take servers from the global files without changing anything in the repository.
// Its receipt did not say which servers it took. Their only copies still need protection.
func TestAStoppedPruneOfVersion03(t *testing.T) {
	s, _, connect := ownWork(t)
	connect(func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = false, nil })
	before := s.configs()
	id := connect().BackupID
	s.asVersion03(id)
	s.editBackup(id, unfinished)

	notes := s.unfinishedNow()
	only, err := OnlyCopies(s.state)
	s.must(err)
	for _, file := range []string{"~/.claude.json", "~/.codex/config.toml"} {
		want := "the server linear in " + file
		if len(notes) != 1 || !strings.Contains(notes[0], want) || !strings.Contains(notes[0], "mcpscope restore "+id) {
			t.Errorf("no way to recover %s in %q", want, notes)
		}
		if !slices.Contains(only[id], want) {
			t.Errorf("the backup with %s can be deleted without a warning: %q", want, only[id])
		}
	}
	s.restore(id)
	s.same("after the restore", s.configs(), before)
}

// The first restore had done all its work. The next try stopped before it did anything, so its backup
// cannot take that work back.
func TestAStoppedRetryNamesTheRestoreThatDidTheWork(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	id := s.connect(web, with("notion")).BackupID
	before := s.work()
	first := s.restore(id).UndoBackupID
	s.editBackup(first, unfinished)
	s.editBackup(id, func(rec map[string]any, _ []map[string]any) { delete(rec, "restored_at") })
	if !s.stopAt(0, func() { s.restore(id) }) {
		t.Fatal("the second restore did not stop")
	}
	rep := s.restore(id)
	if s.backup(id).RestoredAt == "" {
		t.Fatal("the retry did not mark the original restored")
	}
	s.says(rep, "Take that one back with: mcpscope restore "+first)
	s.repair(strings.Join(rep.Skipped, " "))
	s.same("after taking the restore back", s.work(), before)
}
