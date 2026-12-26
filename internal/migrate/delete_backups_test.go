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

func (s *sandbox) backupIDs() (ids []string) {
	s.Helper()
	list, err := ListBackups(s.state)
	s.must(err)
	for _, b := range list {
		ids = append(ids, b.ID)
	}
	return ids
}

func TestDeleteBackups(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.connect(s.newRepo("web-app"), with("notion")).BackupID
	api := s.connect(s.newRepo("api-server"), with("notion")).BackupID
	docs := s.connect(s.newRepo("docs-site"), with("notion")).BackupID
	s.write(filepath.Join(s.state, "backups", "strange", "receipt.json"), "{")
	s.write(filepath.Join(s.state, "backups", "receipt.json"), `{"id": "all"}`)
	s.write(filepath.Join(s.state, "keep", "receipt.json"), `{"id": "keep"}`)

	before, all := s.tree(s.home), s.backupIDs()
	for _, wrong := range []string{"nonsense", "strange", "", ".", "..", "../keep", web + "/objects", filepath.Join(s.state, "keep")} {
		if gone, err := DeleteBackups(s.state, []string{web, wrong}); err == nil || gone == nil || len(gone) != 0 {
			t.Errorf("%q: %v, %v", wrong, gone, err)
		}
	}
	s.same("after a wrong ID", s.tree(s.home), before)
	if got := s.backupIDs(); len(got) != 3 || !slices.Equal(got, all) {
		t.Errorf("after a wrong ID there are %v", got)
	}

	undo := s.undo(web).UndoBackupID
	settings, unfinished := s.read(s.path), filepath.Join(s.state, ".mcpscope-17.tmp")
	s.write(unfinished, "") // a command with other settings can be at work
	gone, err := DeleteBackups(s.state, []string{web, docs, web})
	s.must(err)
	s.must(os.Remove(unfinished))
	if !slices.Equal(gone, []string{web, docs}) || !slices.Equal(s.backupIDs(), []string{undo, api}) {
		t.Errorf("deleted %v, left %v", gone, s.backupIDs())
	}
	if _, err := os.Stat(filepath.Join(s.state, "backups", web)); !os.IsNotExist(err) || s.read(s.path) != settings {
		t.Errorf("the files of the backup: %v", err)
	}
	s.undo(undo) // it does not need the backup that it was made for
	if len(s.settings().Repos) != 3 {
		t.Errorf("%+v", s.settings().Repos)
	}
}

// A backup that is still there does not count as deleted.
func TestDeleteBackupsThatStay(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	id := s.connect(s.newRepo("web-app"), with("notion")).BackupID
	folder := filepath.Join(s.state, "backups", id)
	stays := func(why string, wants ...string) {
		t.Helper()
		gone, err := DeleteBackups(s.state, []string{id})
		for _, want := range append(wants, "cannot delete the backup "+id) {
			if err == nil || !strings.Contains(err.Error(), want) || gone == nil || len(gone) != 0 {
				t.Fatalf("%s: deleted %v, %v", why, gone, err)
			}
		}
	}

	lock := s.path + ".lock"
	s.must(os.Remove(lock))
	s.must(os.Mkdir(lock, 0o700)) // so nobody can get the lock
	before := s.tree(folder)
	stays("without the lock of the settings", "lock")
	s.same("without the lock of the settings", s.tree(folder), before)
	s.must(os.Remove(lock))

	objects := filepath.Join(folder, "objects")
	s.must(os.Chmod(objects, 0o500))
	t.Cleanup(func() { _ = os.Chmod(objects, 0o700) })
	stays("with files that nobody can delete", "some files of the backup are still in ~/.mcpscope/backups/"+id+" (permission denied). Delete them by hand")
	if len(s.backupIDs()) != 0 {
		t.Errorf("the list has a backup without all of its files: %v", s.backupIDs())
	}
}

// The settings of a backup can be on a disk or in a project that is gone.
func TestDeleteABackupOfSettingsThatAreGone(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	id := s.startOver(catalog())
	gone := filepath.Join(s.home, "old", "manifest.json")
	s.editBackup(id, func(_ map[string]any, items []map[string]any) { items[0]["original_path"] = gone })
	_, err := DeleteBackups(s.state, []string{id})
	s.must(err)
	if _, err := os.Stat(filepath.Dir(gone)); !os.IsNotExist(err) || len(s.backupIDs()) != 0 {
		t.Errorf("the folder is back: %v, backups: %v", err, s.backupIDs())
	}
}

func TestBackupSize(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	id := s.startOver(catalog())
	size := BackupSize(s.state, id)
	s.write(filepath.Join(s.state, "backups", id, "objects", "more"), strings.Repeat("x", 1000))
	if got := BackupSize(s.state, id); size < int64(len(s.read(filepath.Join(s.state, "backups", id, "receipt.json")))) || got != size+1000 {
		t.Errorf("%d bytes, and with 1000 more %d", size, got)
	}
	if BackupSize(s.state, "nonsense") != 0 {
		t.Error("a backup that is not there has a size")
	}
}

// A change that went back completely changed nothing, so it leaves no backup in the list.
func TestAFailedChangeLeavesNoBackup(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	before := s.work()
	err := s.failAt(4, func() error { _, err := Adopt(s.options(web, with("notion"))); return err })
	s.mentions(err, "nothing was changed", "rolled back")
	if s.same("after the error", s.work(), before); len(s.backupIDs()) != 0 {
		t.Errorf("backups %v", s.backupIDs())
	}
}

// Doctor and the list of the backups tell people to delete old ones. That deleted the only copy of a server that a connect
// had replaced or that Git had taken.
func TestOnlyCopies(t *testing.T) {
	s, _, _, connect := replacing(t)
	only := func(want ...string) map[string][]string {
		t.Helper()
		got, err := OnlyCopies(s.state)
		s.must(err)
		if !slices.Equal(slices.Sorted(maps.Keys(got)), slices.Sorted(slices.Values(want))) {
			t.Errorf("%v, want those of %v", got, want)
		}
		return got
	}
	names := only(connect)[connect]
	for _, want := range []string{"the server notion in ~/web-app/.mcp.json", "the server postgres-local in ~/web-app/.mcp.json", "the server notion in ~/web-app/.codex/config.toml"} {
		if !slices.Contains(names, want) {
			t.Errorf("%q has not %q", names, want)
		}
	}
	id := s.disconnect("web-app", true).BackupID
	only()                           // they are back
	only(s.restore(id).UndoBackupID) // that took them out again
	s.restore(connect)
	only()

	s, _, _ = lostByGit(t)
	only(s.last().ID) // the connect saved the original before Git replaced it
	s.update()
	lost := s.last().ID
	only(lost)
	s.must(os.Remove(s.at("web-app/.mcp.json")))
	s.git(s.at("web-app"), "rm", "-q", "--cached", ".mcp.json")
	s.takeBack(lost)
	only()
}

// A connect backup that holds the only copy of a replaced server must still count when Git later deletes the config file.
func TestOnlyCopiesKeepsReplacedServerWhenFileIsGone(t *testing.T) {
	s, web, _, connect := replacing(t)
	s.must(os.Remove(filepath.Join(web, ".mcp.json")))
	got, err := OnlyCopies(s.state)
	s.must(err)
	if !slices.Contains(got[connect], "the server notion in ~/web-app/.mcp.json") {
		t.Errorf("OnlyCopies dropped replaced notion after file deletion: %v", got)
	}
}

// Two snapshots can keep different versions of the same server. Only identical entries share protection.
func TestOnlyCopiesOfDifferentSettings(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog())
	web := s.newRepo("web-app")
	file := filepath.Join(web, ".mcp.json")
	keep := func(text string) string {
		t.Helper()
		id, err := keepServers(s.state, "web-app", web, []renderer.LostFile{{Agent: "claude", Path: file, Text: []byte(text)}}, false)
		s.must(err)
		return id
	}
	first := keep(`{"mcpServers":{"notion":{"command":"first"}}}`)
	second := keep(`{"mcpServers":{"notion":{"command":"second"}}}`)
	same := keep(`{"mcpServers": {"notion": {"command": "second"}}}`)
	only, err := OnlyCopies(s.state)
	s.must(err)
	if len(only) != 2 || only[first] == nil || only[same] == nil || only[second] != nil {
		t.Fatalf("wanted the latest copy of each version: %v", only)
	}
	s.write(file, "{")
	only, err = OnlyCopies(s.state)
	s.must(err)
	if len(only) != 3 {
		t.Fatalf("unchecked entries cannot stand in for one another: %v", only)
	}
}

// A completed import of version 0.3 has no list of the entries that it removed.
func TestOnlyCopyAfterAnOldImport(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog())
	file := s.at(".claude.json")
	s.write(file, `{"mcpServers":{"sentry":{"type":"http","url":"https://mcp.sentry.dev/mcp","timeout":18017}}}`)
	id := s.importSentry(file)
	s.asVersion03(id)
	only, err := OnlyCopies(s.state)
	s.must(err)
	if !slices.Equal(only[id], []string{"the server sentry in ~/.claude.json"}) {
		t.Fatalf("the backup of the completed import lost its protection: %v", only)
	}
	s.restore(id)
	only, err = OnlyCopies(s.state)
	s.must(err)
	if !strings.Contains(s.read(file), "18017") || len(only[id]) != 0 {
		t.Errorf("after restoring the original: %v", only)
	}
}

// Even a change that did not touch the owner's entry can hold its last copy.
func TestOnlyCopyOfAnEntryThatWasLeftAlone(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("linear"))
	web := s.newRepo("web-app")
	file := filepath.Join(web, ".mcp.json")
	own := `{"mcpServers":{"notion":{"command":"first"}}}`
	s.write(file, own)
	id := s.connect(web, with("linear")).BackupID
	check := func(want ...string) {
		t.Helper()
		only, err := OnlyCopies(s.state)
		s.must(err)
		if !slices.Equal(only[id], want) {
			t.Errorf("got %v, want %v", only[id], want)
		}
	}
	check()
	s.write(file, strings.Replace(own, "first", "second", 1))
	check() // the owner replaced it
	s.must(os.Rename(web, web+".away"))
	check("the server notion in ~/web-app/.mcp.json")
	s.must(os.Rename(web+".away", web))
	s.write(file, own)
	check()
}

// The restore writes the settings and completes its own receipt before it puts back the encrypted key.
// Losing power at that point must leave both sides of the interrupted restore available to a retry.
func TestOnlyCopyWhileRestoringARemovedServer(t *testing.T) {
	s := newSandbox(t)
	s.keyed()
	id := s.remove("sentry").BackupID
	only, err := OnlyCopies(s.state)
	s.must(err)
	if len(only[id]) != 0 {
		t.Fatalf("intentional removal: %v", only[id])
	}
	undo := s.takeBack(id).UndoBackupID
	s.must(s.keys().DeleteHeader(sentryRef, sentry.URL))
	s.editBackup(id, func(rec map[string]any, _ []map[string]any) { delete(rec, "restored_at") })
	only, err = OnlyCopies(s.state)
	s.must(err)
	if !strings.Contains(strings.Join(only[id], " "), "key for sentry") || len(only[undo]) == 0 {
		t.Fatalf("the two receipts of the interrupted restore: %v", only)
	}
	if retry := s.takeBack(id); retry.UndoBackupID != undo {
		t.Errorf("the key retry needs the original undo, got %q", retry.UndoBackupID)
	}
	if _, ok := s.keys().GetHeader(sentryRef, sentry.URL); !ok {
		t.Fatal("the retry could not recover the key")
	}
	only, err = OnlyCopies(s.state)
	s.must(err)
	if len(only[id])+len(only[undo]) != 0 {
		t.Fatalf("the retry finished: %v", only)
	}
}

// A receipt names the entry MCPScope wrote, but somebody can add settings to that entry later.
func TestOnlyCopyOfAPersonalEdit(t *testing.T) {
	for _, edit := range []bool{false, true} {
		s := newSandbox(t)
		s.save(catalog("notion"))
		s.connect(s.newRepo("web-app"), with("notion"))
		if edit {
			s.edit("web-app/.mcp.json", `"notion": {`, `"notion": {"timeout": 30000,`)
		}
		_, id, err := s.setAgents("web-app", "codex")
		s.must(err)
		only, err := OnlyCopies(s.state)
		s.must(err)
		if edit != slices.Contains(only[id], "the server notion in ~/web-app/.mcp.json") {
			t.Errorf("edited %v, protected %v", edit, only[id])
		}
	}
}

func TestBackupListAfterMovingTheMainRepository(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	fix := s.worktree(web, "mobile-app")
	file := filepath.Join(fix, ".mcp.json")
	s.write(file, `{"mcpServers":{`+figmaEntry+`}}`)
	s.connect(fix, onlyClaude, with("notion"), func(o *AdoptOptions) { o.Confirm = []string{"worktree"} })
	s.disconnect("mobile-app", false)
	s.must(os.Rename(web, s.at("docs-site")))
	s.must(os.Remove(file))
	ahead := s.ahead()
	if len(ahead) != 1 {
		t.Fatal("the backup in advance is missing")
	}
	_ = ahead[0].AheadRestoreProblem()
	_, err := OnlyCopies(s.state)
	s.must(err)
}

func TestBackupKeepsEditsAroundTheServers(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".codex/config.toml"), "# my settings\nmodel = \"o3\"\n")
	s.write(filepath.Join(web, ".opencode/opencode.json"), `{"theme":"dark","mcp":{"servers":{}}}`)
	id := s.connect(web, with("notion")).BackupID
	s.must(os.Remove(filepath.Join(web, ".codex/config.toml")))
	s.must(os.Remove(filepath.Join(web, ".opencode/opencode.json")))
	only, err := OnlyCopies(s.state)
	s.must(err)
	for _, path := range []string{"config.toml", "opencode.json"} {
		if !strings.Contains(strings.Join(only[id], " "), path) {
			t.Errorf("missing %s in %v", path, only[id])
		}
	}
}

func TestBackupDoesNotRelyOnADamagedOrUnfinishedCopy(t *testing.T) {
	for _, problem := range []string{"unfinished", "damaged"} {
		t.Run(problem, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			file := filepath.Join(web, ".mcp.json")
			save := func() string {
				s.write(file, `{"mcpServers":{"notion":{"command":"mine"}}}`)
				return s.connect(web, onlyClaude, with("notion"), takeover).BackupID
			}
			first, newer := save(), save()
			if problem == "unfinished" {
				s.editBackup(newer, func(rec map[string]any, _ []map[string]any) { delete(rec, "completed_at") })
			} else {
				rec := s.backup(newer)
				s.write(filepath.Join(backupsRoot(s.state), newer, rec.item("manifest").SnapshotRel), "damaged")
			}
			only, err := OnlyCopies(s.state)
			s.must(err)
			if len(only[first]) == 0 || len(only[newer]) == 0 {
				t.Fatalf("the older original needs protection too: %v", only)
			}
		})
	}
}

func TestBackupKeepsAReplacedLinkAndFolder(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	link := filepath.Join(web, ".mcp.json")
	s.write(s.at("mine.json"), `{"mcpServers":{"notion":{"command":"mine"}}}`)
	s.must(os.Symlink("../mine.json", link))
	folder := filepath.Join(web, ".agents/plugins/b3-repo-mcp")
	s.write(filepath.Join(folder, "mcp_config.json"), `{"mcpServers":{}}`)
	s.write(filepath.Join(folder, "SKILL.md"), "my instructions")
	id := s.connect(web, with("notion"), takeover).BackupID
	s.must(os.Remove(link))
	s.must(os.Symlink("../other.json", link))
	s.must(os.MkdirAll(folder, 0o700))
	only, err := OnlyCopies(s.state)
	s.must(err)
	for _, what := range []string{"the link", "the folder"} {
		if !strings.Contains(strings.Join(only[id], " "), what) {
			t.Errorf("missing %s in %v", what, only)
		}
	}
}

// All checks use the same view of the store, even when a settings folder is gone.
func TestDeleteChecksTheSelectionOnceUnderOneLock(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	file := filepath.Join(web, ".mcp.json")
	own := `{"mcpServers":{"figma":{"command":"mine"}}}`
	s.write(file, own)
	first := s.connect(web, with("notion")).BackupID
	second := s.connect(web, with("notion")).BackupID
	s.editBackup(first, func(_ map[string]any, items []map[string]any) {
		for _, it := range items {
			if it["kind"] == "manifest" {
				it["original_path"] = s.at("gone/manifest.json")
			}
		}
	})
	s.must(os.Remove(file))
	var checks int
	_, err := DeleteBackups(s.state, []string{first, second}, func(id string, only []string) error {
		checks++
		if !manifest.Locked(backupsRoot(s.state)) || !manifest.Locked(s.path) {
			t.Fatal("a lock was missing during the checks")
		}
		if id == first {
			s.write(file, own)
			return nil
		}
		if len(only) == 0 || !slices.Contains(s.backupIDs(), first) {
			t.Fatal("the checks did not share one view of the selection")
		}
		return ErrKeepBackup
	})
	s.must(err)
	if checks != 2 || !slices.Equal(s.backupIDs(), []string{second}) {
		t.Fatalf("checked %d, left %v", checks, s.backupIDs())
	}
}

func TestRetryRestoresTheOriginalAndUsesTheFirstUndo(t *testing.T) {
	s := newSandbox(t)
	s.keyed()
	id := s.remove("sentry").BackupID
	undo := s.takeBack(id).UndoBackupID
	s.must(s.keys().DeleteHeader(sentryRef, sentry.URL))
	s.editBackup(id, func(rec map[string]any, _ []map[string]any) { delete(rec, "restored_at") })
	s.editBackup(undo, func(rec map[string]any, _ []map[string]any) { delete(rec, "completed_at") })
	before := s.backupIDs()
	rep := s.takeBack(id)
	if rep.UndoBackupID != undo || s.backup(id).RestoredAt == "" || !slices.Equal(before, s.backupIDs()) {
		t.Errorf("the retry left another undo: %s, %v", rep.UndoBackupID, s.backupIDs())
	}
}

func TestMissingKeyStaysProtectedWithoutTheUndo(t *testing.T) {
	s := newSandbox(t)
	s.keyed()
	id := s.remove("sentry").BackupID
	undo := s.takeBack(id).UndoBackupID
	s.must(s.keys().DeleteHeader(sentryRef, sentry.URL))
	s.editBackup(id, func(rec map[string]any, _ []map[string]any) { delete(rec, "restored_at") })
	_, err := DeleteBackups(s.state, []string{undo})
	s.must(err)
	only, err := OnlyCopies(s.state)
	s.must(err)
	if len(only[id]) == 0 {
		t.Fatal("the only key could be discarded")
	}
}

// After a render the current command need not match the one that originally
// replaced the owner's server. A direct command looks like any other command.
func TestOnlyCopyAfterRenderingADirectServer(t *testing.T) {
	const local = `{"mcpServers":{"postgres-local":{"command":"mine"}}}`
	for _, tc := range []struct{ agent, path, original string }{
		{"claude", ".mcp.json", local},
		{"codex", ".codex/config.toml", "[mcp_servers.postgres-local]\ncommand = \"mine\"\n"},
		{"opencode", ".opencode/opencode.json", `{"mcp":{"servers":{"postgres-local":{"type":"local","command":["mine"]}}}}`},
		{"agy", ".agents/plugins/mcpscope-repo/mcp_config.json", local},
		{"claude", ".claude.json", local},
	} {
		t.Run(tc.path, func(t *testing.T) {
			s := newSandbox(t)
			s.save(withDirect())
			web := s.newRepo("web-app")
			fallback := tc.path == ".claude.json"
			file, original := filepath.Join(web, tc.path), tc.original
			if fallback {
				s.write(filepath.Join(web, ".mcp.json"), "{}")
				s.git(web, "add", ".mcp.json")
				file = s.at(tc.path)
				original = `{"projects":{"` + web + `":` + local + `}}`
			}
			s.write(file, original)
			id := s.connect(web, with("postgres-local"), takeover, func(o *AdoptOptions) {
				o.Vendors, o.ClaudeLocalFallback = []string{tc.agent}, fallback
			}).BackupID
			m := s.settings()
			srv := m.Servers["postgres-local"]
			srv.Args = []string{"updated"}
			m.Servers["postgres-local"] = srv
			s.save(m)
			s.update()
			if !strings.Contains(s.read(file), "updated") {
				t.Fatal("the renderer did not change the direct entry")
			}
			only, err := OnlyCopies(s.state)
			s.must(err)
			if len(only[id]) != 1 || !strings.Contains(only[id][0], "postgres-local") {
				t.Errorf("the original command lost its protection: %v", only[id])
			}
			if tc.agent == "codex" {
				s.write(file, s.read(file)+"\n[mcp_servers.postgres-local.tools.query]\napproval_mode = \"approve\"\n")
				only, err = OnlyCopies(s.state)
				s.must(err)
				if len(only[id]) == 0 {
					t.Error("changing an approval did not replace the direct command")
				}
			}
			s.write(file, strings.Replace(original, "mine", "manual", 1))
			only, err = OnlyCopies(s.state)
			s.must(err)
			if len(only[id]) != 0 {
				t.Errorf("the owner replaced the entry by hand: %v", only[id])
			}
		})
	}
}

func TestOnlyCopyWithoutACurrentReceipt(t *testing.T) {
	for _, version := range []string{"0.3", "preview", "current"} {
		t.Run(version, func(t *testing.T) {
			s := newSandbox(t)
			s.save(withDirect())
			web := s.newRepo("web-app")
			s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers":{"postgres-local":{"command":"mine"}}}`)
			id := s.connect(web, with("postgres-local"), onlyClaude, takeover).BackupID
			m := s.settings()
			srv := m.Servers["postgres-local"]
			srv.Command = "updated"
			m.Servers["postgres-local"] = srv
			s.save(m)
			s.update()
			switch version {
			case "0.3":
				s.asVersion03(id)
			case "preview":
				s.editBackup(id, func(_ map[string]any, items []map[string]any) {
					for _, item := range items {
						delete(item, "by_entry")
						delete(item, "added_entries")
						delete(item, "removed_entries")
					}
				})
			}
			for _, name := range s.records() {
				s.write(filepath.Join(manifest.ReceiptsDir(s.state), name), "{")
			}
			only, err := OnlyCopies(s.state)
			s.must(err)
			if len(only[id]) == 0 {
				t.Fatal("an unreadable receipt cost the original command its protection")
			}
		})
	}
}
