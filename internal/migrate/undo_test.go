package migrate

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

func (s *sandbox) backup(id string) BackupRecord {
	s.Helper()
	list, err := ListBackups(s.state)
	s.must(err)
	for _, rec := range list {
		if rec.ID == id {
			return rec
		}
	}
	s.Fatalf("there is no backup %q", id)
	return BackupRecord{}
}

// editBackup changes the record of a backup as JSON.
func (s *sandbox) editBackup(id string, edit func(rec map[string]any, items []map[string]any)) {
	s.Helper()
	path := filepath.Join(s.state, "backups", id, "receipt.json")
	var rec map[string]any
	s.must(json.Unmarshal([]byte(s.read(path)), &rec))
	var items []map[string]any
	for _, item := range rec["items"].([]any) {
		items = append(items, item.(map[string]any))
	}
	edit(rec, items)
	raw, err := json.MarshalIndent(rec, "", "  ")
	s.must(err)
	s.write(path, string(raw))
}

// asVersion03 removes from a backup what version 0.3 did not write down.
func (s *sandbox) asVersion03(id string) {
	s.Helper()
	s.editBackup(id, func(rec map[string]any, items []map[string]any) {
		delete(rec, "kind")
		for _, item := range items {
			for _, key := range []string{"new_folders", "after_rel", "after_sha256", "removed_entries", "added_entries", "by_entry", "real_dir", "stored_keys"} {
				delete(item, key)
			}
		}
	})
	s.must(os.RemoveAll(filepath.Join(backupsRoot(s.state), id, notesFile)))
}

// forgetInReceipts removes what version 0.3 did not know from the receipts of the config files.
func (s *sandbox) forgetInReceipts(key string) {
	s.Helper()
	files, _ := filepath.Glob(filepath.Join(s.state, "state", "receipts", "*.json"))
	for _, file := range files {
		s.write(file, strings.ReplaceAll(s.read(file), `"`+key+`"`, `"later_`+key+`"`))
	}
}

// withOldDigests gives the entries of some servers in a backup the digests of the preview of 0.4. These counted the order of the
// keys, and `claude mcp add` does not sort them.
func (s *sandbox) withOldDigests(id string, entries ...string) {
	s.Helper()
	path := filepath.Join(s.state, "backups", id, "receipt.json")
	text := s.read(path)
	for _, entry := range entries {
		var compact bytes.Buffer
		s.must(json.Compact(&compact, []byte(entry)))
		old := digest(compact.Bytes())
		if text = strings.ReplaceAll(text, entrySum([]byte(entry)), old); !strings.Contains(text, old) {
			s.Fatalf("the backup does not have %s: %s", entry, text)
		}
	}
	s.write(path, text)
}

// After an update, a restore and the health check took a server for another one when a backup of the preview had it. So the
// server stayed, and the report said that somebody had changed it.
func TestABackupOfThePreviewKnowsItsServers(t *testing.T) {
	const notion = `{"url": "https://mcp.notion.com/mcp", "type": "http"}`
	t.Run("the undo of a restore", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web, settings := s.newRepo("web-app"), s.at(".claude.json")
		s.write(settings, `{"numStartups": 1, "mcpServers": {"notion": `+notion+`, "postgres-local": {"command": "postgres-mcp"}}}`)
		connected := s.connect(web, with("notion"), func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} })
		undo := s.restore(connected.BackupID).UndoBackupID
		s.withOldDigests(undo, notion)
		s.edit(".claude.json", `"numStartups": 1`, `"numStartups": 2`)
		rep := s.restore(undo)
		if text := s.read(settings); strings.Contains(text, "mcp.notion.com") || !strings.Contains(text, `"numStartups": 2`) || len(rep.Skipped) > 0 || !slices.Contains(rep.RestoredItems, settings) {
			t.Errorf("%+v\n%s", rep, text)
		}
	})
	t.Run("a server that came back", func(t *testing.T) {
		s := newSandbox(t)
		web := s.newRepo("web-app")
		file := filepath.Join(web, ".mcp.json")
		id, err := keepLost(s.state, "web-app", web, []renderer.LostFile{{Agent: "claude", Path: file, Servers: []string{"notion"}, Text: []byte(`{"mcpServers": {"notion": ` + notion + `}}`)}})
		s.must(err)
		s.withOldDigests(id, notion)
		if list := lostBefore(nil, s.state); len(list) != 1 {
			t.Errorf("nobody says that it is gone: %q", list)
		}
		s.write(file, `{"mcpServers": {"notion": `+notion+`}}`)
		if list := lostBefore(nil, s.state); len(list) > 0 {
			t.Errorf("it is there: %q", list)
		}
	})
}

// says fails when the report of a restore has no sentence with all words.
func (s *sandbox) says(rep *RestoreReport, words ...string) {
	s.Helper()
	if !slices.ContainsFunc(rep.Skipped, func(line string) bool {
		return !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(line, w) })
	}) {
		s.Errorf("the report does not say %q: %q", words, rep.Skipped)
	}
}

// Every restore makes a backup of its own, and that one brings everything back again.
func TestARestoreCanBeTakenBack(t *testing.T) {
	prune := func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} }
	for _, tc := range []struct {
		name   string
		change func(s *sandbox) (id string)
	}{
		{"connect", func(s *sandbox) string {
			web := s.newRepo("web-app")
			s.worktree(web, "web-app-login")
			s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`, `+linearEntry+`}}`)
			s.write(filepath.Join(s.home, ".claude.json"), `{"mcpServers": {`+notionEntry+`}, "numStartups": 1}`)
			return s.connect(web, with("notion"), takeover, prune).BackupID
		}},
		{"connect over linked folders, and a disconnect", func(s *sandbox) string {
			web := s.newRepo("web-app")
			for path, target := range map[string]string{".codex": "shared/codex", ".agents/plugins/mcpscope-repo": "shared/plugin"} {
				s.write(filepath.Join(s.home, target, "notes.md"), "mine\n")
				s.must(os.MkdirAll(filepath.Dir(filepath.Join(web, path)), 0o700))
				s.must(os.Symlink(filepath.Join(s.home, target), filepath.Join(web, path)))
			}
			id := s.connect(web, with("notion"), takeover).BackupID
			s.disconnect("web-app", true)
			return id
		}},
		{"connect again", func(s *sandbox) string {
			web := s.newRepo("web-app")
			s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"claude", "codex"} })
			return s.connect(web, with("sentry"), func(o *AdoptOptions) { o.Vendors = []string{"codex", "agy"} }).BackupID
		}},
		{"connect with a shared Claude file", func(s *sandbox) string {
			web := s.newRepo("web-app")
			s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+notionEntry+`}}`)
			s.git(web, "add", ".mcp.json")
			s.write(filepath.Join(s.home, ".claude.json"), `{"numStartups": 1}`)
			return s.connect(web, takeover, func(o *AdoptOptions) { o.ClaudeLocalFallback = true }).BackupID
		}},
		{"read only", func(s *sandbox) string {
			web := s.newRepo("web-app")
			s.connect(web, with("notion"))
			return s.connect(web, func(o *AdoptOptions) { o.ShadowOnly, o.Confirm = true, []string{"untrack"} }).BackupID
		}},
		{"disconnect", func(s *sandbox) string {
			web := s.newRepo("web-app")
			s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
			s.connect(web, with("notion"))
			return s.disconnect("web-app", true).BackupID
		}},
		{"import", func(s *sandbox) string {
			claude := filepath.Join(s.home, ".claude.json")
			s.write(claude, `{"mcpServers": {"sentry": {"type": "http", "url": "https://mcp.sentry.dev/mcp", "headers": {"X-Api-Key": "key-1"}}}}`)
			m := s.settings()
			delete(m.Servers, "sentry")
			s.save(m)
			return s.importSentry(claude)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion", "sentry"))
			id := tc.change(s)
			if rec := s.backup(id); rec.Kind == "" || rec.CompletedAt == "" {
				t.Errorf("incomplete backup: %+v", rec)
			}
			changed := s.tree(s.home)
			first := s.restore(id)
			if reflect.DeepEqual(s.tree(s.home), changed) {
				t.Fatal("the restore changed nothing")
			}
			if first.UndoBackupID == "" || len(leftAlone(first.Skipped)) != 0 {
				t.Errorf("%+v", first)
			}
			if undo := s.backup(first.UndoBackupID); undo.Kind != "restore" || undo.RestoreOf != id || s.backup(id).RestoredAt == "" {
				t.Errorf("wrong records: %+v", undo)
			}

			second := s.restore(first.UndoBackupID)
			s.same("after the undo", s.tree(s.home), changed)
			if len(leftAlone(second.Skipped)) != 0 || s.backup(id).RestoredAt != "" {
				t.Errorf("%+v", second)
			}
			if tc.name == "import" {
				store, err := oauth.NewStore(s.state)
				s.must(err)
				if key, ok := store.GetHeader(sentryRef, "https://mcp.sentry.dev/mcp"); !ok || key != "key-1" {
					t.Error("the key did not come back")
				}
			}
			s.restore(id) // and once more
		})
	}
}

// After a disconnect the entries of MCPScope can stay in Claude Code's own settings. No repository
// writes them again, so a restore that takes them out has to remember them.
func TestARestoreRemembersEntriesWithoutARepository(t *testing.T) {
	s := newSandbox(t)
	m := catalog("notion")
	m.Servers["postgres-local"] = manifest.ServerConfig{Transport: "stdio", Command: "postgres-mcp", StdioMode: "direct"}
	s.save(m)
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {}}`)
	s.git(web, "add", ".mcp.json")
	claude := filepath.Join(s.home, ".claude.json")
	s.write(claude, `{"numStartups": 1}`)
	id := s.connect(web, with("notion", "postgres-local"), func(o *AdoptOptions) { o.ClaudeLocalFallback = true }).BackupID
	s.disconnect("web-app", false)
	before := s.tree(s.home)

	undo := s.restore(id).UndoBackupID
	if text := s.read(claude); strings.Contains(text, "127.0.0.1") {
		t.Errorf("the restore left entries of MCPScope: %s", text)
	}
	s.write(claude, strings.Replace(s.read(claude), `"numStartups": 1`, `"numStartups": 2`, 1))
	s.restore(undo)
	before[claude] = strings.Replace(before[claude], `"numStartups": 1`, `"numStartups": 2`, 1)
	s.same("after the undo", s.tree(s.home), before)

	// This restore leaves the entries in the file, and taking it back must do so too.
	list, err := ListBackups(s.state)
	s.must(err)
	last := slices.IndexFunc(list, func(rec BackupRecord) bool { return rec.Kind == "disconnect" })
	undo = s.restore(list[last].ID).UndoBackupID
	s.restore(undo)
	maps.DeleteFunc(before, func(path, _ string) bool { return strings.Contains(path, "/receipts") })
	s.same("after the second undo", s.files(), before)
	s.git(web, "rm", "-q", "--cached", ".mcp.json")
	s.must(os.Remove(filepath.Join(web, ".mcp.json")))
	s.knowsItsOwn(web)
}

// Without ~/.claude.json, a connect makes one for the entries of its folder. The restore left it there, and
// sometimes with no text in it, which is not JSON.
func TestARestoreRemovesTheClaudeSettingsThatItsChangeMade(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {}}`)
	s.git(web, "add", ".mcp.json")
	claude := filepath.Join(s.home, ".claude.json")
	fallback := func(o *AdoptOptions) { o.ClaudeLocalFallback = true }
	id := s.connect(web, with("notion"), fallback).BackupID
	before := s.work()
	rep := s.restore(id)
	if _, err := os.Lstat(claude); !os.IsNotExist(err) || !slices.Contains(rep.RemovedPaths, claude) || slices.Contains(rep.RestoredItems, claude) {
		t.Errorf("the settings of Claude Code are still there: %q %+v", s.read(claude), rep)
	}
	s.restore(rep.UndoBackupID)
	s.same("after the undo", s.work(), before)

	// What Claude Code wrote into it since then stays.
	s.write(claude, strings.Replace(s.read(claude), "{", `{"numStartups": 3,`, 1))
	if s.restore(id); strings.Contains(s.read(claude), "127.0.0.1") || !strings.Contains(s.read(claude), `"numStartups": 3`) {
		t.Errorf("wrong settings of Claude Code: %s", s.read(claude))
	}
}

// Connecting again also saves the files that it does not have to change. What their owner writes
// there later has nothing to do with it, and a restore lost it.
func TestRestoreLeavesFilesThatTheChangeDidNotTouch(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	agents := func(agents ...string) func(*AdoptOptions) { return func(o *AdoptOptions) { o.Vendors = agents } }
	s.connect(web, with("notion"), agents("claude", "codex"))
	id := s.connect(web, agents("claude", "codex", "opencode")).BackupID
	claude, codex := filepath.Join(web, ".mcp.json"), filepath.Join(web, ".codex", "config.toml")
	s.write(claude, strings.Replace(s.read(claude), `"mcpServers": {`, `"mcpServers": { `+postgresEntry+`,`, 1))
	s.write(codex, s.read(codex)+"\n[mcp_servers.postgres-local]\ncommand = \"postgres-mcp\"\n")
	before := s.files()

	undo := s.restore(id).UndoBackupID
	for _, file := range []string{claude, codex} {
		if text := s.read(file); !strings.Contains(text, "postgres-mcp") || !strings.Contains(text, "/s/notion") {
			t.Errorf("%s: %s", file, text)
		}
	}
	if text := s.read(filepath.Join(web, ".opencode", "opencode.json")); text != "" {
		t.Errorf("the file of the new agent stays: %s", text)
	}
	s.restore(undo)
	s.same("after the undo", s.files(), before)
}

// A restore puts the files of a repository back as a whole. Servers that somebody added to them
// after the change were gone.
func TestRestoreKeepsServersThatCameLater(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	claude, codex, opencode := filepath.Join(web, ".mcp.json"), filepath.Join(web, ".codex", "config.toml"), filepath.Join(web, ".opencode", "opencode.json")
	s.write(claude, `{"mcpServers": {`+notionEntry+`}, "note": "mine"}`)
	s.write(codex, "model = \"o3\"\n\n[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n")
	s.write(opencode, `{"mcp": {"servers": {"notion": {"type": "remote", "url": "https://mcp.notion.com/mcp"}}}}`)
	old := map[string]string{claude: s.read(claude), codex: s.read(codex), opencode: s.read(opencode)}
	id := s.connect(web, takeover).BackupID
	s.write(claude, strings.Replace(s.read(claude), `"mcpServers": {`, `"mcpServers": { `+postgresEntry+`,`, 1))
	s.write(codex, s.read(codex)+"\n[mcp_servers.postgres-local]\ncommand = \"postgres-mcp\"\n")
	s.write(opencode, strings.Replace(s.read(opencode), `"servers": {`, `"servers": { "postgres-local": {"type": "local", "command": ["postgres-mcp"]},`, 1))
	before := s.files()

	rep := s.restore(id)
	for file, text := range old {
		s.says(rep, "postgres-local in ~/web-app/"+strings.TrimPrefix(file, web+"/")+" came later, so it stays")
		now := s.read(file)
		if !strings.Contains(now, "postgres-mcp") || strings.Contains(now, "127.0.0.1") || !strings.Contains(now, "https://mcp.notion.com/mcp") || len(now) < len(text) {
			t.Errorf("%s: %s", file, now)
		}
	}
	if len(s.settings().Repos) != 0 {
		t.Error("the repository is still connected")
	}
	if rep = s.restore(rep.UndoBackupID); len(leftAlone(rep.Skipped)) != 0 {
		t.Errorf("%q", rep.Skipped)
	}
	s.same("after the undo", s.files(), before)
}

// A restore can bring a file back that its owner deleted since then. Taking the restore back left it.
func TestTheUndoTakesAwayWhatTheRestoreBrought(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	file := filepath.Join(web, ".mcp.json")
	s.write(file, `{"mcpServers": {`+postgresEntry+`}}`)
	s.connect(web, with("notion"))
	id := s.disconnect("web-app", true).BackupID
	s.must(os.Remove(file))
	before := s.tree(s.home)

	undo := s.restore(id).UndoBackupID
	if text := s.read(file); !strings.Contains(text, "postgres-mcp") {
		t.Fatalf("the file of the user did not come back: %s", text)
	}
	if rep := s.restore(undo); len(rep.Skipped) != 0 {
		t.Errorf("%q", rep.Skipped)
	}
	s.same("after the undo", s.tree(s.home), before)

	undo = s.restore(id).UndoBackupID
	s.write(file, `{"mcpServers": {`+linearEntry+`}}`) // now it has work that came later
	s.says(s.restore(undo), "~/web-app/.mcp.json stays", "other content")
	if text := s.read(file); !strings.Contains(text, "linear") {
		t.Errorf("later work is gone: %s", text)
	}
}

// A linked worktree goes back and forth between its own entry and that of its main folder. Taking a
// restore back left files behind, or MCPScope took its own entries for changes of the user.
func TestARestoreAroundAWorktreeCanBeTakenBack(t *testing.T) {
	alone := func(agents ...string) func(*AdoptOptions) {
		return func(o *AdoptOptions) { o.Vendors, o.Confirm = agents, []string{"worktree"} }
	}
	agents := func(agents ...string) func(*AdoptOptions) {
		return func(o *AdoptOptions) { o.Vendors = agents }
	}
	for _, tc := range []struct {
		name   string
		change func(s *sandbox, web, login string) (id string)
	}{
		{"the main folder has more agents", func(s *sandbox, web, login string) string {
			id := s.connect(login, with("notion"), alone("codex")).BackupID
			s.connect(web, with("notion"), agents("codex", "opencode"))
			return id
		}},
		{"an older file comes back and goes to the main folder", func(s *sandbox, web, login string) string {
			s.connect(login, with("notion"), alone("opencode"))
			s.disconnect("web-app-login", false)
			id := s.connect(login, alone("claude")).BackupID
			s.connect(web, with("notion"), agents("opencode"))
			return id
		}},
		{"the main folder is newer than the backup", func(s *sandbox, web, login string) string {
			s.connect(login, with("notion"), alone("claude", "codex", "opencode"))
			id := s.disconnect("web-app-login", false).BackupID
			s.connect(web, with("notion"), agents("claude", "codex"))
			return id
		}},
		{"the main folder wrote into a file that is empty now", func(s *sandbox, web, login string) string {
			id := s.connect(login, with("notion"), alone("claude")).BackupID
			s.disconnect("web-app-login", true)
			main := s.connect(web, with("notion"), agents("claude", "codex")).BackupID
			s.connect(login, alone("claude"))
			s.restore(s.restore(main).UndoBackupID)
			return id
		}},
		{"the main folder left in between", func(s *sandbox, web, login string) string {
			id := s.connect(login, with("notion"), alone("claude")).BackupID
			s.disconnect("web-app-login", true)
			s.connect(web, with("notion"), agents("claude", "codex"))
			s.connect(login, alone("claude"))
			s.disconnect("web-app", false)
			s.update() // now web-app is an old name that knows the worktree
			s.connect(web, agents("claude", "codex"))
			return id
		}},
		{"a line for a worktree that is gone", func(s *sandbox, web, login string) string {
			id := s.connect(web, with("notion")).BackupID
			s.connect(login, alone())
			s.disconnect("web-app", true)
			s.must(os.Rename(login, login+"-old"))
			return id
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			login := s.worktree(web, "web-app-login")
			id := tc.change(s, web, login)
			before := s.files()
			if undo := s.restore(id).UndoBackupID; undo != "" { // else nothing was left to restore
				if rep := s.restore(undo); len(rep.Skipped) != 0 {
					t.Errorf("%q", rep.Skipped)
				}
			}
			s.same("after the undo", s.files(), before)
			check, err := renderer.Render(s.settings(), renderer.Options{StateDir: s.state, CheckOnly: true})
			if err != nil || check.Drifted || check.Refused {
				t.Errorf("MCPScope does not know its own entries any more: %+v %v", check, err)
			}
		})
	}
}

// A disconnect leaves a file with a server of the owner. When its undo is in place, the owner takes that server out, and then
// he takes the undo back. The server was there again, because the file had nothing else in it.
func TestTheLastServerThatItsOwnerRemoved(t *testing.T) {
	for agent, rel := range map[string]string{"claude": "web-app/.mcp.json", "agy": "web-app/.agents/plugins/mcpscope-repo/mcp_config.json"} {
		t.Run(agent, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			s.connect(s.newRepo("web-app"), with("notion"), func(o *AdoptOptions) { o.Vendors = []string{agent} })
			s.edit(rel, `"mcpServers": {`, `"mcpServers": {`+postgresEntry+`, `)
			gone := s.disconnect("web-app", true).BackupID
			left := s.work()
			undo := s.restore(gone).UndoBackupID
			s.edit(rel, postgresEntry, `"figma": {"command": "figma"}`)
			with := s.restore(undo)
			if text := s.read(s.at(rel)); !strings.Contains(text, "figma") || strings.Contains(text, "postgres") {
				t.Errorf("with another server: %s", text)
			}
			s.restore(with.UndoBackupID)
			s.edit(rel, `"figma": {"command": "figma"}, `, "")
			s.update() // now the receipts say that the file is as MCPScope left it
			before := s.work()
			rep := s.restore(undo)
			if text, err := readFile(s.at(rel)); err != nil || text != nil {
				t.Errorf("%v: %s", err, text)
			}
			s.says(rep, renderer.Tilde(s.at(rel))+" did not come back, because somebody took everything but the entries of MCPScope out of it since then. The backup has a copy in ~/.mcpscope/backups/"+undo+"/objects/")
			s.update()
			if lost := Lost(s.settings(), s.state); len(lost) != 0 {
				t.Errorf("%+v", lost)
			}
			s.restore(rep.UndoBackupID)
			s.same("after the undo", s.work(), before)
			s.must(os.Remove(s.at(rel))) // a file that is gone comes back with everything
			s.restore(undo)
			s.same("after the file was gone", s.work(), left)
		})
	}
}

// A worktree that loses its own entry belongs to its main folder again. When that one left since then, its entries came
// back with the files all the same, and led to a repository that MCPScope does not know.
func TestAWorktreeGetsNoEntriesOfAMainFolderThatLeft(t *testing.T) {
	s := newSandbox(t)
	s.save(withDirect())
	web := s.newRepo("web-app")
	login := s.worktree(web, "web-app-login")
	file, exclude := filepath.Join(login, ".mcp.json"), filepath.Join(web, ".git", "info", "exclude")
	s.write(file, `{"mcpServers": {`+figmaEntry+`}}`)
	lines := s.read(exclude)
	main := s.connect(web, with("notion", "postgres-local")).BackupID
	id := s.connect(login, func(o *AdoptOptions) { o.Confirm = []string{"worktree"} }).BackupID
	s.restore(main)
	before := s.files()

	rep := s.restore(id)
	s.says(rep, "~/web-app-login", "web-app is not connected any more")
	s.noEntries("after the restore")
	if text := s.read(file); !strings.Contains(text, "my-figma") || s.read(exclude) != lines {
		t.Errorf("the owner has %s, and Git hides %s", text, s.read(exclude))
	}
	for _, path := range rep.RestoredItems {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("the report says that %s is back", path)
		}
	}
	s.restore(rep.UndoBackupID)
	s.same("after the undo", s.files(), before)
}

// A main folder that leaves with a restore takes its entries out of a worktree that came back to it since then. It
// still knew what it had written there before that worktree got an entry of its own. The restore took this for what was
// there before the change, so the entries stayed, with the access token, and nobody kept them.
func TestARestoreCleansAWorktreeThatCameBack(t *testing.T) {
	s := newSandbox(t)
	s.save(withDirect())
	web := s.newRepo("web-app")
	login := s.worktree(web, "web-app-login")
	clean := s.tree(login)
	s.connect(web, with("notion", "postgres-local"))
	s.connect(login, func(o *AdoptOptions) { o.Confirm = []string{"worktree"} })
	id := s.restore(s.disconnect("web-app", false).BackupID).UndoBackupID
	s.disconnect("web-app-login", true)
	before := s.files()

	rep := s.restore(id)
	s.same("after the restore", s.tree(login), clean)
	s.restore(rep.UndoBackupID)
	s.same("after the undo", s.files(), before)
}

// A main folder still knows what it wrote into a worktree before that one got an entry of its own. A restore gave
// this old record to the worktree, and then MCPScope did not know its own plain command there any more.
func TestAnOldRecordStaysWithTheMainFolder(t *testing.T) {
	use := func(agents ...string) func(*AdoptOptions) {
		return func(o *AdoptOptions) { o.Vendors, o.Confirm = agents, []string{"worktree"} }
	}
	t.Run("the worktree does not get it", func(t *testing.T) {
		s := newSandbox(t)
		m := withDirect()
		notion := m.Servers["notion"]
		notion.Vendors = []string{"codex"}
		m.Servers["notion"] = notion
		s.save(m)
		web, api := s.newRepo("web-app"), s.newRepo("api-server")
		login := s.worktree(web, "login") // a backup has its records before those of the main folder
		s.connect(web, with("notion"), use("codex", "opencode"))
		s.connect(login, with("notion", "postgres-local"), use("codex", "opencode"))
		s.connect(api, with("notion"), use("codex"))
		_, id, err := s.setAgents("api-server", "codex", "opencode") // it opens notion for OpenCode, also in the other two
		s.must(err)
		s.restore(id)
		s.restore(id) // now all files are as in the backup, so only the records go back

		s.disconnect("login", true)
		if text := s.read(filepath.Join(login, ".opencode", "opencode.json")); strings.Contains(text, "postgres-mcp") {
			t.Errorf("an entry of MCPScope is left: %s", text)
		}
	})
	t.Run("the main folder gets it back", func(t *testing.T) {
		s := newSandbox(t)
		s.save(withDirect())
		web := s.newRepo("web-app")
		login := s.worktree(web, "login")
		main := s.connect(web, with("postgres-local"), use("opencode")).BackupID
		id := s.connect(login, with("notion"), use("claude")).BackupID
		s.restore(s.restore(main).UndoBackupID)
		s.change(func(m *manifest.Manifest) {
			postgres := m.Servers["postgres-local"]
			postgres.Args = []string{"--read-only"}
			m.Servers["postgres-local"] = postgres
		})
		rep := s.restore(id) // the file of OpenCode comes back with the old command, and the main folder writes the new one
		if text := s.read(filepath.Join(login, ".opencode", "opencode.json")); len(rep.Skipped) > 0 || !strings.Contains(text, "--read-only") {
			t.Errorf("%q %s", rep.Skipped, text)
		}
	})
	t.Run("the main folder keeps a newer one", func(t *testing.T) {
		s := newSandbox(t)
		s.save(withDirect())
		web := s.newRepo("web-app")
		login := s.worktree(web, "login")
		s.connect(web, with("notion"), use("opencode"))
		s.connect(login, with("notion"), use("claude"))
		id := s.connect(web, use("codex", "opencode")).BackupID
		s.disconnect("login", true)
		s.connect(web, with("postgres-local")) // login has it too now
		s.restore(id)

		s.disconnect("web-app", true)
		if text := s.read(filepath.Join(login, ".opencode", "opencode.json")); strings.Contains(text, "postgres-mcp") {
			t.Errorf("an entry of MCPScope is left: %s", text)
		}
	})
}

// Backups up to version 0.3 say only how things were before.
func TestBackupsOfVersion03FollowTheSameRules(t *testing.T) {
	t.Run("connect", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web, api := s.newRepo("web-app"), s.newRepo("api-server")
		mine := `{"mcpServers": {` + postgresEntry + `, ` + linearEntry + `}}`
		s.write(filepath.Join(web, ".mcp.json"), mine)
		claude := filepath.Join(s.home, ".claude.json")
		s.write(claude, `{"mcpServers": {`+notionEntry+`, "figma": {"command": "figma-mcp"}}}`)
		id := s.connect(web, with("notion"), takeover, func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} }).BackupID
		s.asVersion03(id)
		s.connect(api, with("notion"))
		m := s.settings()
		m.Servers["sentry"] = catalog("sentry").Servers["sentry"] // added by hand, and nothing says that the connect did it
		s.save(m)
		s.write(claude, `{"numStartups": 3, "mcpServers": {`+postgresEntry+`}}`) // the owner took figma out

		s.restore(id)
		m = s.settings()
		if got := sortedKeys(m.Repos); !slices.Equal(got, []string{"api-server"}) {
			t.Errorf("connected: %v", got)
		}
		if got := sortedKeys(m.Servers); !slices.Equal(got, []string{"notion", "sentry"}) {
			t.Errorf("servers: %v", got)
		}
		if got := s.read(filepath.Join(web, ".mcp.json")); got != mine {
			t.Errorf("the file of the user did not come back: %s", got)
		}
		if got := s.read(claude); !strings.Contains(got, "mcp.notion.com") || strings.Contains(got, "figma") || !strings.Contains(got, `"numStartups": 3`) || !strings.Contains(got, "postgres-mcp") {
			t.Errorf("wrong global config: %s", got)
		}
	})
	t.Run("connect of a repository that is disconnected", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		claude, codex := filepath.Join(s.home, ".claude.json"), filepath.Join(s.home, ".codex", "config.toml")
		s.write(claude, `{"mcpServers": {`+notionEntry+`, `+linearEntry+`}}`)
		s.write(codex, "[mcp_servers.work-notes]\nurl = \"https://mcp.notion.com/mcp\"\n")
		id := s.connect(web, with("notion"), func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} }).BackupID
		s.asVersion03(id)
		s.disconnect("web-app", true)
		s.asVersion03(s.last().ID)
		s.write(claude, `{"mcpServers": {}, "numStartups": 2}`) // linear left later, by its owner

		rep := s.restore(id)
		if text := s.read(claude); !strings.Contains(text, "mcp.notion.com") || strings.Contains(text, "linear") || !strings.Contains(text, `"numStartups": 2`) {
			t.Errorf("wrong global config: %s", text)
		}
		if text := s.read(codex); !strings.Contains(text, "[mcp_servers.work-notes]") {
			t.Errorf("wrong Codex config: %s", text)
		}
		s.says(rep, "linear was in ~/.claude.json", "did not come back")
	})
	t.Run("connect of a server with a later limit", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		id := s.connect(web, with("notion")).BackupID
		s.asVersion03(id)
		m := s.settings()
		notion := m.Servers["notion"]
		notion.Vendors = []string{"claude", "codex"}
		m.Servers["notion"] = notion
		s.save(m)
		s.restore(id)
		if got := s.settings().Servers["notion"].Vendors; !slices.Equal(got, notion.Vendors) {
			t.Errorf("notion is open to %q again", got)
		}
	})
	t.Run("servers with later settings", func(t *testing.T) {
		s := newSandbox(t)
		m := catalog("notion")
		limited := m.Servers["notion"]
		limited.Vendors = []string{"claude"}
		m.Servers["notion"] = limited
		s.save(m)
		web := s.newRepo("web-app")
		s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+linearEntry+`}}`)
		codex := func(o *AdoptOptions) { o.Vendors = []string{"claude", "codex"} }
		id := s.connect(web, with("notion"), takeover, codex).BackupID
		s.asVersion03(id)
		m = s.settings()
		limited.Vendors = []string{"claude", "opencode"} // not by the connect, which had other agents
		m.Servers["notion"] = limited
		linear := m.Servers["linear"]
		linear.Vendors = []string{"claude"}
		m.Servers["linear"] = linear
		s.save(m)

		rep := s.restore(id)
		if got := s.settings(); len(got.Repos) != 0 || !sameJSON(got.Servers, m.Servers) {
			t.Errorf("the settings are %+v, and not %+v", got.Servers, m.Servers)
		}
		s.says(rep, "MCPScope still has the server linear, because its settings changed since then.")
	})
	t.Run("an import of a server with later settings", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		claude := filepath.Join(s.home, ".claude.json")
		s.write(claude, `{"mcpServers": {"sentry": {"type": "http", "url": "https://mcp.sentry.dev/mcp", "headers": {"X-Api-Key": "key-1"}}}}`)
		id := s.importSentry(claude)
		s.asVersion03(id)
		m := s.settings()
		sentry := m.Servers["sentry"]
		sentry.Vendors = []string{"claude"}
		m.Servers["sentry"] = sentry
		s.save(m)
		s.says(s.restore(id), "MCPScope still has the server sentry, because its settings changed since then.")
		if got := s.settings().Servers["sentry"]; !sameJSON(got, sentry) {
			t.Errorf("sentry is %+v", got)
		}
	})
	t.Run("connect over a plugin that Git shares", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		skill := filepath.Join(web, b3Plugin, "skills", "deploy", "SKILL.md")
		s.write(skill, "not committed\n")
		id := s.connect(web, with("notion"), takeover).BackupID
		s.write(skill, "committed\n") // version 0.3 removed the folder also when Git shared it
		s.git(web, "add", "-f", b3Plugin)
		s.must(os.RemoveAll(filepath.Join(web, b3Plugin)))
		s.asVersion03(id)
		rep := s.restore(id)
		if s.read(skill) != "" {
			t.Errorf("restore wrote into a tracked plugin folder: %q", s.read(skill))
		}
		joined := strings.Join(rep.Skipped, "\n")
		if !strings.Contains(joined, b3Plugin) || !strings.Contains(joined, id) {
			t.Errorf("expected refusal naming plugin and backup %s, got: %q", id, joined)
		}
		if s.backup(id).RestoredAt != "" {
			t.Errorf("backup marked restored despite skipped tracked plugin")
		}
	})
	t.Run("connect over files that lost a server since then", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		claude, codex, opencode := filepath.Join(web, ".mcp.json"), filepath.Join(web, ".codex", "config.toml"), filepath.Join(web, ".opencode", "opencode.json")
		postgres := "[mcp_servers.postgres-local]\ncommand = \"postgres-mcp\"\n"
		s.write(claude, `{"inputs": [], "mcpServers": {`+postgresEntry+`, `+notionEntry+`}}`)
		s.write(codex, postgres+"[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n")
		s.write(opencode, `{"mcp": {"servers": {"postgres-local": {"type": "local", "command": ["postgres-mcp"]}, "notion": {"type": "remote", "url": "https://mcp.notion.com/mcp"}}}}`)
		id := s.connect(web, takeover).BackupID
		s.asVersion03(id)
		for file, group := range map[string][]string{claude: {"mcpServers"}, opencode: {"mcp", "servers"}} {
			doc, err := renderer.ParseJSON([]byte(s.read(file)))
			s.must(err)
			doc.Drop(group, "postgres-local")
			doc.Drop(nil, "inputs") // version 0.3 took out such a key, so it comes back
			s.write(file, string(doc.Bytes()))
		}
		s.edit("web-app/.codex/config.toml", postgres, "")
		rep := s.restore(id)
		var want []string
		for _, file := range []string{claude, codex, opencode} {
			want = append(want, "postgres-local was in "+renderer.Tilde(file)+" before this change and is not there now. It did not come back, because nothing says that the change removed it.")
			if text := s.read(file); strings.Contains(text, "postgres") || !strings.Contains(text, "https://mcp.notion.com/mcp") || file == claude && !strings.Contains(text, `"inputs": []`) {
				t.Errorf("%s: %s", file, text)
			}
		}
		if slices.Sort(want); !slices.Equal(slices.Sorted(slices.Values(rep.Skipped)), want) {
			t.Errorf("%q, want %q", rep.Skipped, want)
		}
	})
	t.Run("connect over a file of OpenCode", func(t *testing.T) { // nobody noted the group that MCPScope made there
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		opencode, before := filepath.Join(web, ".opencode", "opencode.json"), `{"theme":"x","mcp":{"notion":{"type":"remote","url":"https://mcp.notion.com/mcp"}}}`
		s.write(opencode, before)
		id := s.connect(web, with("notion"), takeover).BackupID
		s.asVersion03(id)
		s.forgetInReceipts("made_objects")
		s.restore(id)
		if text := s.read(opencode); text != before {
			t.Errorf("the file is %s", text)
		}
	})
	for name, since := range map[string]bool{"connect over another folder with the same name": false, "and that folder was disconnected since then": true} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			first, second := s.newRepo("one/web-app"), s.newRepo("two/web-app")
			m := catalog("notion")
			s.save(m)
			s.connect(first, with("notion"))
			want := map[string]manifest.RepoConfig{"web-app": s.settings().Repos["web-app"]}
			id := s.connect(second, with("notion")).BackupID
			s.asVersion03(id)
			m = s.settings() // version 0.3 gave the second folder the name of the first one
			m.Repos["web-app"] = m.Repos["web-app-2"]
			delete(m.Repos, "web-app-2")
			s.save(m)
			s.editBackup(id, func(rec map[string]any, _ []map[string]any) { rec["repo_slug"] = "web-app" })
			var skipped []string
			if since {
				s.disconnect(s.connect(first, with("notion")).Slug, true)
				want, skipped = map[string]manifest.RepoConfig{}, []string{"~/one/web-app is not connected again, because it had another change since then."}
			}

			rep := s.restore(id)
			if got := s.settings().Repos; !sameJSON(got, want) || !slices.Equal(rep.Skipped, skipped) {
				t.Errorf("the repositories are %+v, and not %+v: %q", got, want, rep.Skipped)
			}
			if text := s.read(filepath.Join(second, ".mcp.json")); text != "" {
				t.Errorf("the second folder still has a file: %s", text)
			}
		})
	}
	t.Run("import", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		claude := filepath.Join(s.home, ".claude.json")
		s.write(claude, `{"mcpServers": {"sentry": {"type": "http", "url": "https://mcp.sentry.dev/mcp", "headers": {"X-Api-Key": "key-1"}}}}`)
		id := s.importSentry(claude)
		s.asVersion03(id)
		store, err := oauth.NewStore(s.state)
		s.must(err)
		s.must(store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: "https://mcp.notion.com/mcp", AccessToken: "later"}))

		s.restore(id)
		if got := sortedKeys(s.settings().Servers); !slices.Equal(got, []string{"notion"}) {
			t.Errorf("servers: %v", got)
		}
		if _, ok := store.Get("notion", "https://mcp.notion.com/mcp"); !ok {
			t.Error("the later sign-in is lost")
		}
		if _, ok := store.GetHeader(sentryRef, "https://mcp.sentry.dev/mcp"); ok {
			t.Error("the key of the import is still there")
		}
		if got := s.read(claude); !strings.Contains(got, "key-1") {
			t.Errorf("the global config did not get its entry back: %s", got)
		}
	})
}

// A change that was stopped in the middle, such as by a power cut, leaves a backup that says only
// how things were before.
func TestRestoreOfAChangeThatWasStopped(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	mine := `{"mcpServers": {` + postgresEntry + `, ` + linearEntry + `}}`
	s.write(filepath.Join(web, ".mcp.json"), mine)
	s.write(filepath.Join(s.home, ".claude.json"), `{"mcpServers": {`+notionEntry+`}}`)
	before := s.read(s.path)
	id := s.connect(web, with("notion"), takeover, func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} }).BackupID
	s.write(s.path, before) // the settings are the last step
	s.asVersion03(id)
	s.editBackup(id, func(rec map[string]any, _ []map[string]any) {
		rec["kind"] = "connect"
		delete(rec, "completed_at")
	})

	s.restore(id)
	if got := s.read(filepath.Join(web, ".mcp.json")); got != mine {
		t.Errorf("the file of the user did not come back: %s", got)
	}
	if got := s.read(filepath.Join(web, ".codex", "config.toml")); got != "" {
		t.Errorf("a new file stays: %s", got)
	}
	if got := s.read(s.path); got != before {
		t.Errorf("the settings changed: %s", got)
	}
}

// A restore names everything that it leaves alone, and says why.
func TestRestoreSaysWhatItLeavesAlone(t *testing.T) {
	t.Run("servers and keys", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web, api := s.newRepo("web-app"), s.newRepo("api-server")
		s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+linearEntry+`, "figma": {"type": "http", "url": "https://mcp.figma.com/mcp"}}}`)
		id := s.connect(web, takeover).BackupID
		s.connect(api, with("linear"))
		m := s.settings()
		figma := m.Servers["figma"]
		figma.CacheMode = "off"
		m.Servers["figma"] = figma
		s.save(m)
		rep := s.restore(id)
		s.says(rep, "linear", "api-server uses it")
		s.says(rep, "figma", "its settings changed since then")
	})
	t.Run("an import whose server is in use", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		claude := filepath.Join(s.home, ".claude.json")
		s.write(claude, `{"mcpServers": {"sentry": {"type": "http", "url": "https://mcp.sentry.dev/mcp", "headers": {"X-Api-Key": "key-1"}}}}`)
		id := s.importSentry(claude)
		s.connect(s.newRepo("web-app"), with("sentry"))
		s.says(s.restore(id), "sentry", "web-app uses it")
		store, err := oauth.NewStore(s.state)
		s.must(err)
		if _, ok := store.GetHeader(sentryRef, "https://mcp.sentry.dev/mcp"); !ok {
			t.Error("a repository uses the server, but its key is gone")
		}
		if got := s.settings().Servers["sentry"].URL; got == "" {
			t.Error("a repository uses the server, but it is gone")
		}
	})
	t.Run("a key that was stored later", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		claude := filepath.Join(s.home, ".claude.json")
		s.write(claude, `{"mcpServers": {"sentry": {"type": "http", "url": "https://mcp.sentry.dev/mcp", "headers": {"X-Api-Key": "key-1"}}}}`)
		id := s.importSentry(claude)
		store, err := oauth.NewStore(s.state)
		s.must(err)
		s.must(store.PutHeader(sentryRef, "https://mcp.sentry.dev/mcp", "key-2"))
		s.says(s.restore(id), "sentry", "its key changed since then")
		if key, _ := store.GetHeader(sentryRef, "https://mcp.sentry.dev/mcp"); key != "key-2" {
			t.Errorf("the later key is lost: %q", key)
		}
	})
	t.Run("a global entry that is there again", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		claude := filepath.Join(s.home, ".claude.json")
		s.write(claude, `{"mcpServers": {`+notionEntry+`}}`)
		id := s.connect(s.newRepo("web-app"), with("notion"), func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} }).BackupID
		again := `{"mcpServers": {"notion": {"command": "my-notion"}}}`
		s.write(claude, again)
		s.says(s.restore(id), "notion", "~/.claude.json", "stays as it is now")
		if got := s.read(claude); got != again {
			t.Errorf("the newer entry changed: %s", got)
		}
	})
	t.Run("agents of a server", func(t *testing.T) {
		s := newSandbox(t)
		m := catalog("notion", "figma")
		figma := m.Servers["figma"]
		figma.Vendors = []string{"claude"}
		m.Servers["figma"] = figma
		s.save(m)
		agents := func(agents ...string) func(*AdoptOptions) { return func(o *AdoptOptions) { o.Vendors = agents } }
		web, api, docs := s.newRepo("web-app"), s.newRepo("api-server"), s.newRepo("docs-site")
		s.connect(api, with("figma"), agents("claude", "codex"))
		s.connect(web, with("figma"), agents("claude"))
		wants := "figma was not open to Codex and OpenCode. Now it is, also in api-server."
		var rep *AdoptReport
		for _, change := range []func(*AdoptOptions){dryRun, func(*AdoptOptions) {}} {
			if rep = s.connect(web, agents("claude", "codex", "opencode"), change); !slices.Equal(rep.Notes, []string{wants}) {
				t.Errorf("%s: %q", rep.Mode, rep.Notes)
			}
		}
		back := s.restore(rep.BackupID) // api-server had Codex before, and did not get figma for it
		if got := s.settings().Servers["figma"].Vendors; !slices.Equal(got, []string{"claude"}) || len(back.Skipped) != 0 {
			t.Errorf("figma is open to %q: %q", got, back.Skipped)
		}

		rep = s.connect(web, agents("claude", "codex", "opencode"))
		s.connect(docs, with("figma"), agents("opencode"))
		s.says(s.restore(rep.BackupID), "figma stays open to OpenCode, because docs-site began to use it there")
		if got := s.settings().Servers["figma"].Vendors; !slices.Equal(got, []string{"claude", "opencode"}) {
			t.Errorf("figma is open to %q", got)
		}
	})
	t.Run("files", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		s.write(filepath.Join(web, ".codex", "config.toml"), "model = \"o3\"\n")
		s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
		id := s.connect(web, with("notion")).BackupID
		// Now the owner shares one file, and uses another one that MCPScope made.
		s.git(web, "add", "-f", ".codex/config.toml")
		shared := s.read(filepath.Join(web, ".codex", "config.toml"))
		opencode := filepath.Join(web, ".opencode", "opencode.json")
		s.write(opencode, strings.Replace(s.read(opencode), "{", "{\n  \"theme\": \"mine\",", 1))

		rep := s.restore(id)
		s.says(rep, "~/web-app/.codex/config.toml", "Git")
		if got := s.read(filepath.Join(web, ".codex", "config.toml")); got != shared {
			t.Errorf("a file that Git shares changed: %s", got)
		}
		s.says(rep, "~/web-app/.opencode/opencode.json", "other content")
		if got := s.read(opencode); !strings.Contains(got, `"theme": "mine"`) || strings.Contains(got, "127.0.0.1") {
			t.Errorf("wrong file: %s", got)
		}
	})
	t.Run("a file that MCPScope writes again", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		file := filepath.Join(web, ".mcp.json")
		s.connect(web, with("notion"))
		s.must(os.Remove(file))
		id := s.connect(web).BackupID
		s.write(file, strings.Replace(s.read(file), `"mcpServers": {`, `"mcpServers": { `+postgresEntry+`,`, 1))
		rep := s.restore(id)
		s.says(rep, "~/web-app/.mcp.json stays", "other content")
		if text := s.read(file); !strings.Contains(text, "/s/notion") || !strings.Contains(text, "postgres-mcp") || strings.Contains(strings.Join(rep.Skipped, " "), "are out of it") {
			t.Errorf("the entries of MCPScope are in the file: %q\n%s", rep.Skipped, text)
		}
	})
	t.Run("a file that MCPScope cannot write again", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		s.connect(web, with("notion"))
		id := s.disconnect("web-app", true).BackupID
		s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+notionEntry+`}}`)
		s.says(s.restore(id), "notion is in ~/web-app/.mcp.json again", "Repair it with: mcpscope adopt ~/web-app --takeover-foreign")
	})
	t.Run("a worktree with an entry of its own", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		login := s.worktree(web, "web-app-login")
		s.write(filepath.Join(login, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
		id := s.connect(web, with("notion")).BackupID
		s.connect(login, with("notion"), func(o *AdoptOptions) { o.Confirm = []string{"worktree"} })
		files := s.tree(login)
		s.says(s.restore(id), "~/web-app-login", "an entry of its own now")
		s.same("the worktree", s.tree(login), files)
		if _, there := s.settings().Repos["web-app-login"]; !there {
			t.Error("the worktree is not connected any more")
		}
	})
	t.Run("a folder where a link was", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		s.write(filepath.Join(s.home, "shared", "codex", "config.toml"), "model = \"o3\"\n")
		s.must(os.Symlink(filepath.Join(s.home, "shared", "codex"), filepath.Join(web, ".codex")))
		id := s.connect(web, with("notion"), takeover).BackupID
		later := s.connect(web, func(o *AdoptOptions) { o.Vendors = []string{"claude"} }).BackupID
		if rep := s.restore(later); len(rep.Skipped) != 0 { // the link was gone before that change
			t.Errorf("%q", rep.Skipped)
		}
		s.write(filepath.Join(web, ".codex", "prompts", "review.md"), "later\n")
		want := []string{"~/web-app/.codex did not become a link to ~/shared/codex again, because there are other files in it now."}
		if rep := s.restore(id); !slices.Equal(rep.Skipped, want) {
			t.Errorf("%q", rep.Skipped)
		}
	})
	t.Run("a link or a file where a folder was", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		shared := filepath.Join(s.home, "shared", "config.toml")
		plugin := filepath.Join(s.home, "shared", "plugins", "mcpscope-repo", "mcp_config.json")
		s.write(filepath.Join(web, ".codex", "config.toml"), "model = \"o3\"\n")
		s.write(filepath.Join(web, ".opencode", "opencode.json"), `{"theme": "mine"}`)
		id := s.connect(web, with("notion")).BackupID
		s.write(shared, "model = \"o4\"\n")
		s.write(plugin, "{}\n")
		for _, dir := range []string{".codex", ".agents", ".opencode"} {
			s.must(os.Rename(filepath.Join(web, dir), filepath.Join(s.home, "old"+dir)))
		}
		s.must(os.Symlink(filepath.Dir(shared), filepath.Join(web, ".codex")))
		s.must(os.Symlink(filepath.Dir(shared), filepath.Join(web, ".agents"))) // nothing was there, so nothing is missing
		s.write(filepath.Join(web, ".opencode"), "a note\n")
		want := []string{
			"~/web-app/.codex/config.toml did not come back, because ~/web-app/.codex is a link now.",
			"~/web-app/.opencode/opencode.json did not come back, because ~/web-app/.opencode is a file now.",
		}
		if rep := s.restore(id); !slices.Equal(rep.Skipped, want) {
			t.Errorf("%q", rep.Skipped)
		}
		if got := s.read(shared) + s.read(plugin) + s.read(filepath.Join(web, ".opencode")); got != "model = \"o4\"\n{}\na note\n" {
			t.Errorf("a file of the user changed: %s", got)
		}
	})
	t.Run("a folder that is gone", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo("web-app")
		s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
		id := s.connect(web, with("notion")).BackupID
		s.must(os.Rename(web, web+"-old"))
		s.says(s.restore(id), "~/web-app", "is gone")
		if len(s.settings().Repos) != 0 {
			t.Error("the folder is still connected")
		}
	})
}

// A worktree that came after the connect also has files of MCPScope.
func TestRestoreCleansNewWorktrees(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	id := s.connect(web, with("notion")).BackupID
	login := s.worktree(web, "web-app-login")
	s.connect(web) // writes the files there, as the service does
	if s.read(filepath.Join(login, ".mcp.json")) == "" {
		t.Fatal("the new worktree has no file")
	}
	s.restore(id)
	for path := range s.tree(login) {
		if file := strings.TrimPrefix(path, login); strings.Contains(file, "mcp") || strings.Contains(file, ".codex") || strings.Contains(file, ".opencode") {
			t.Errorf("a file of MCPScope is left: %s", path)
		}
	}
	if len(s.settings().Repos) != 0 {
		t.Error("the repository is still connected")
	}
}

// The list of settings was unreadable after a restore, or a restore of damaged settings lost all of
// them. Now nothing changes, and the error says what to do.
func TestRestoreWithDamagedSettings(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	id := s.connect(s.newRepo("web-app"), with("notion")).BackupID
	s.write(s.path, `{"servers": {`)
	before := s.tree(s.home)
	if _, err := Restore(s.state, id); err == nil || !strings.Contains(err.Error(), "nothing was restored") || !strings.Contains(err.Error(), "mcpscope doctor") {
		t.Fatal(err)
	}
	s.same("after the refusal", s.tree(s.home), before)
	s.must(os.Remove(s.path)) // gone is not damaged: the entry comes from the backup
	s.restore(id)
	if _, err := manifest.Load(s.path); err != nil {
		t.Error(err)
	}
}

// asPreview leaves in a backup only what the last version before 0.4 wrote down: at the end of a change, how the files of
// the repository were then, and which servers had left a global config. A change that was stopped has only its plan.
func (s *sandbox) asPreview(id string, stopped bool) {
	s.Helper()
	s.editBackup(id, func(rec map[string]any, items []map[string]any) {
		if stopped {
			delete(rec, "completed_at")
		}
		for _, item := range items {
			for _, key := range []string{"real_dir", "after_mode", "by_entry", "moved"} {
				delete(item, key)
			}
			file, global := slices.Contains([]any{"repo_stub", "legacy", "vault"}, item["kind"]), item["kind"] == "global_config"
			if !file || stopped {
				delete(item, "after_sha256")
			}
			if !global {
				delete(item, "removed_entries")
			}
			if added, _ := item["added_entries"].([]any); file && !stopped || global {
				item["added_entries"] = slices.DeleteFunc(added, func(entry any) bool { // it did not note its own ones
					return slices.Contains([]any{"mcpscope", "notion", "linear"}, entry.(map[string]any)["name"])
				})
			} else {
				delete(item, "added_entries")
			}
		}
	})
	s.must(os.RemoveAll(filepath.Join(backupsRoot(s.state), id, notesFile)))
}

// The last version before 0.4 is installed on real computers, and its backups still work.
func TestBackupsOfThePreview(t *testing.T) {
	for name, stopped := range map[string]bool{"finished": false, "stopped at its end": true} {
		t.Run(name+" connect", func(t *testing.T) {
			s, web, connect := ownWork(t)
			if stopped { // nothing would say whose the server in the plugin of B3 was
				s.must(os.RemoveAll(filepath.Join(web, ".agents")))
			}
			before := s.work()
			id := connect().BackupID
			s.asPreview(id, stopped)
			connected := s.work()
			rep := s.restore(id)
			if s.same("after the restore", s.work(), before); len(rep.Skipped) != 0 {
				t.Errorf("%q", rep.Skipped)
			}
			s.restore(rep.UndoBackupID)
			s.same("after the undo", s.work(), connected)
		})
		t.Run(name+" connect with a shared Claude file", func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {}}`)
			s.git(web, "add", ".mcp.json")
			s.write(s.at(".claude.json"), `{"numStartups": 1, "projects": {"`+web+`": {"mcpServers": {`+notionEntry+`, `+postgresEntry+`}}}}`)
			before := s.work()
			id := s.connect(web, takeover, func(o *AdoptOptions) { o.ClaudeLocalFallback = true }).BackupID
			s.asPreview(id, stopped)
			connected := s.work()
			rep := s.restore(id)
			if s.same("after the restore", s.work(), before); len(rep.Skipped) != 0 {
				t.Errorf("%q", rep.Skipped)
			}
			s.restore(rep.UndoBackupID)
			s.same("after the undo", s.work(), connected)
		})
		t.Run(name+" disconnect", func(t *testing.T) {
			s, _, connect := ownWork(t)
			s.forget(connect().BackupID) // else the disconnect gives servers back, and the preview did not do that
			connected := s.work()
			id := s.disconnect("web-app", true).BackupID
			s.asPreview(id, stopped)
			if rep := s.restore(id); len(leftAlone(rep.Skipped)) != 0 {
				t.Errorf("%q", rep.Skipped)
			}
			s.same("after the restore", s.work(), connected)
		})
	}
}

// A restore of a disconnect puts MCPScope's marker lines back into a Codex config. When the file starts with a
// byte order mark, those lines must come behind it; otherwise the mark lands in the middle and breaks TOML parsing.
func TestAByteOrderMarkStaysAtTheStartOfCodexAfterARestore(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	codex := filepath.Join(web, ".codex", "config.toml")
	s.write(codex, "\ufeffmodel = \"gpt-5\"\n")
	s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"codex"} })
	id := s.disconnect("web-app", true).BackupID
	s.write(codex, s.read(codex)+"[mcp_servers.own]\ncommand = \"own-mcp\"\n")
	s.restore(id)
	text := s.read(codex)
	if !strings.HasPrefix(text, "\ufeff") || strings.Count(text, "\ufeff") != 1 {
		t.Errorf("the byte order mark moved: %q", text)
	}
	if entries, err := scanner.Entries("codex", []byte(text)); err != nil || entries["notion"] == nil || entries["own"] == nil {
		t.Errorf("the restored file does not parse: %v, %v\n%q", entries, err, text)
	}
}
