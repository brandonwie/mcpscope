package migrate

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A restore put the whole old file back and kept only the servers that came later. Everything else that the
// owner had changed in the meantime was gone, and the report did not say so.
func TestARestoreKeepsAllLaterWork(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	claude, codex, opencode := filepath.Join(web, ".mcp.json"), filepath.Join(web, ".codex", "config.toml"), filepath.Join(web, ".opencode", "opencode.json")
	s.write(claude, "{\n  \"inputs\": [],\n  \"mcpServers\": {\n    "+postgresEntry+",\n    "+notionEntry+"\n  }\n}\n")
	s.write(codex, "# mine\nmodel = \"o3\"\n\n[mcp_servers.postgres-local]\ncommand = \"postgres-mcp\"\n\n[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n")
	s.write(opencode, `{"theme": "dark", "mcp": {"servers": {"notion": {"type": "remote", "url": "https://mcp.notion.com/mcp"}}}}`)
	old := map[string]string{claude: s.read(claude), codex: s.read(codex), opencode: s.read(opencode)}
	id := s.connect(web, takeover).BackupID

	// The owner changes a setting, adds another one, and changes a server that was there before.
	changes := map[string][][2]string{
		claude:   {{`"inputs": []`, `"inputs": [{"id": "pg-host"}]`}, {`"command": "postgres-mcp"`, `"command": "postgres-mcp", "env": {"PGHOST": "db.example"}`}},
		codex:    {{`model = "o3"`, "model = \"o4\"\napproval_policy = \"never\""}, {`command = "postgres-mcp"`, "command = \"postgres-mcp\"\nargs = [\"--port\", \"5433\"]"}},
		opencode: {{`"theme": "dark"`, `"theme": "light", "keybinds": {"leader": "ctrl+x"}`}},
	}
	want := map[string]string{}
	for file, list := range changes {
		want[file] = old[file]
		for _, change := range list {
			s.edit(strings.TrimPrefix(file, s.home+"/"), change[0], change[1])
			want[file] = strings.Replace(want[file], change[0], change[1], 1)
		}
	}
	const profile = "\n[profiles.night]\nmodel = \"o4-mini\"\n"
	s.write(codex, s.read(codex)+profile)
	before := s.files()

	rep := s.restore(id)
	for file, text := range want {
		if got := s.read(file); file != codex && got != text {
			t.Errorf("%s\n got  %s\n want %s", file, got, text)
		}
	}
	got := s.read(codex) // the table goes behind the later one, so the order is another one
	for _, part := range append(strings.SplitAfter(want[codex], "\n\n"), strings.TrimPrefix(profile, "\n")) {
		if !strings.Contains(got, strings.TrimSuffix(part, "\n")) {
			t.Errorf("%s has no %q: %s", codex, part, got)
		}
	}
	if strings.Contains(got, "mcpscope") || len(rep.Skipped) != 0 { // all is there, so nobody has to know anything
		t.Errorf("%q\n%s", rep.Skipped, got)
	}
	if rep = s.restore(rep.UndoBackupID); len(leftAlone(rep.Skipped)) != 0 {
		t.Errorf("%q", rep.Skipped)
	}
	s.same("after the undo", s.files(), before)
}

// Version 0.3 wrote the whole file again, with the keys of each server in another order. A restore took that for
// work of the owner: the old layout did not come back, and the report named servers that nobody had touched.
func TestARestoreOfVersion03BringsTheOldLayoutBack(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	file := filepath.Join(web, ".mcp.json")
	s.write(file, `{"mcpServers": {"postgres-local": {"command": "postgres-mcp", "args": ["--url", "a&b"]}, `+notionEntry+`}, "inputs": []}`)
	before := s.work()
	id := s.connect(web, takeover).BackupID
	s.asVersion03(id)
	var doc any
	s.must(json.Unmarshal([]byte(s.read(file)), &doc))
	raw, err := json.MarshalIndent(doc, "", "  ")
	s.must(err)
	s.write(file, string(raw))
	if rep := s.restore(id); len(rep.Skipped) != 0 {
		t.Errorf("%q", rep.Skipped)
	}
	s.same("after the restore", s.work(), before)
}

// The owner deleted the config files, or a restore stopped behind that, and MCPScope wrote them again with
// nothing but its own entries. A restore brought back some of their servers then, and nobody heard of the rest.
func TestARestoreBringsBackAFileThatMCPScopeMadeAgain(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	claude, codex, opencode := filepath.Join(web, ".mcp.json"), filepath.Join(web, ".codex", "config.toml"), filepath.Join(web, ".opencode", "opencode.json")
	s.write(claude, `{"inputs": [], "mcpServers": {`+postgresEntry+`, `+notionEntry+`}}`)
	s.write(codex, "# mine\nmodel = \"o3\"\n\n[mcp_servers.postgres-local]\ncommand = \"postgres-mcp\"\n")
	s.write(opencode, `{"theme": "dark"}`)
	old := s.work()
	id := s.connect(web, takeover).BackupID
	for _, file := range []string{claude, codex, opencode} {
		s.must(os.Remove(file))
	}
	s.update()
	before := s.work()
	rep := s.restore(id)
	if s.same("after the restore", s.work(), old); len(rep.Skipped) != 0 {
		t.Errorf("%q", rep.Skipped)
	}
	s.restore(rep.UndoBackupID)
	s.same("after the undo", s.work(), before)
}

// The other way round too: what the owner took out of a file after the change does not come again.
func TestARestoreBringsBackOnlyWhatTheChangeTook(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	file, codex := filepath.Join(web, ".mcp.json"), filepath.Join(web, ".codex", "config.toml")
	playwright := `"playwright": {"command": "playwright-mcp"}`
	postgres, notion := "[mcp_servers.postgres-local]\ncommand = \"postgres-mcp\"\n", "[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n"
	s.write(file, "{\n  \"mcpServers\": {\n    "+notionEntry+",\n    "+postgresEntry+",\n    "+playwright+"\n  },\n  \"note\": \"mine\"\n}\n")
	s.write(codex, postgres+notion)
	id := s.connect(web, takeover).BackupID
	s.edit("web-app/.mcp.json", postgresEntry+",\n    ", "")
	s.edit("web-app/.mcp.json", ",\n  \"note\": \"mine\"", "")
	s.edit("web-app/.codex/config.toml", postgres, "") // now only MCPScope has something in it
	rep := s.restore(id)
	if got, want := s.read(file), "{\n  \"mcpServers\": {\n    "+notionEntry+",\n    "+playwright+"\n  }\n}\n"; got != want || len(rep.Skipped) != 0 {
		t.Errorf("%q\n got  %s\n want %s", rep.Skipped, got, want)
	}
	if got := s.read(codex); strings.TrimSpace(got) != strings.TrimSpace(notion) {
		t.Errorf("got  %s\nwant %s", got, notion)
	}
}

// A connect can write one file twice, and somebody can change an entry of MCPScope in between. The backup took that entry for
// the one of the owner, and his own server was in no restore any more.
func TestAnEntryThatChangesBetweenTwoWrites(t *testing.T) {
	for name, c := range map[string]struct{ old, new, says string }{
		"it has a timeout":           {`{"headers"`, `{"timeout": 60000, "headers"`, "somebody changed the entry notion after MCPScope wrote it. Only the backup UNDO has that now."},
		"it does not lead there now": {"http://127.0.0.1", "https://notion.example", "notion is in ~/.claude.json again, so that entry stays as it is now."},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
			s.git(web, "add", ".mcp.json")
			s.write(s.at(".claude.json"), `{"numStartups": 1, "mcpServers": {`+notionEntry+`}, "projects": {"`+web+`": {"mcpServers": {`+notionEntry+`, `+postgresEntry+`}}}}`)
			before, id := s.read(s.at(".claude.json")), ""
			s.meanwhile(4, func() {
				s.edit(".claude.json", c.old, c.new)
				s.edit(".claude.json", `"numStartups": 1`, `"numStartups": 2`)
				s.edit(".claude.json", postgresEntry, `"figma": {"command": "figma"}`)
			}, func() {
				id = s.connect(web, with("notion"), takeover, func(o *AdoptOptions) {
					o.ClaudeLocalFallback, o.PruneGlobal, o.Confirm = true, true, []string{"prune"}
				}).BackupID
			})
			rep, text := s.restore(id), s.read(s.at(".claude.json"))
			want := strings.NewReplacer(`"numStartups": 1`, `"numStartups": 2`, postgresEntry, `"figma": {"command": "figma"}`).Replace(before)
			s.says(rep, strings.Replace(c.says, "UNDO", rep.UndoBackupID, 1))
			if name == "it has a timeout" {
				if !sameJSON(decodeJSON([]byte(text)), decodeJSON([]byte(want))) {
					t.Errorf("got  %s\nwant %s", text, want)
				}
				return
			}
			if strings.Count(text, "https://mcp.notion.com/mcp") != 1 || !strings.Contains(text, "https://notion.example") || !strings.Contains(text, "figma") || strings.Contains(text, "postgres") {
				t.Errorf("%s", text)
			}
		})
	}
}

// A server that a restore brought back into a global config, and that its owner changed then, went away with
// the undo, and nobody said it.
func TestTheUndoKeepsAnEntryThatChanged(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	global := filepath.Join(s.home, ".claude.json")
	s.write(global, `{"mcpServers": {`+notionEntry+`}}`)
	id := s.connect(s.newRepo("web-app"), with("notion"), func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} }).BackupID
	undo := s.restore(id).UndoBackupID
	s.edit(".claude.json", `"type": "http"`, `"type": "http", "timeout": 30000`)
	changed := s.read(global)
	s.says(s.restore(undo), "notion in ~/.claude.json changed since then, so it stays.")
	if got := s.read(global); got != changed {
		t.Errorf("got  %s\nwant %s", got, changed)
	}
}

// The saved file and the later servers came back in two writes. A restore that stopped between them and was
// made again took the first write for the work of the owner, and the server was gone without a word.
func TestARestoreThatIsMadeAgainLosesNothing(t *testing.T) {
	for step, stopped := 0, true; stopped; step++ {
		s := newSandbox(t)
		s.save(catalog("notion", "linear"))
		web := s.newRepo("web-app")
		claude, codex := filepath.Join(web, ".mcp.json"), filepath.Join(web, ".codex", "config.toml")
		s.write(claude, `{"mcpServers": {`+postgresEntry+`, `+notionEntry+`}}`)
		s.write(codex, "model = \"o3\"\n")
		id := s.connect(web, takeover).BackupID
		s.edit("web-app/.mcp.json", `"mcpServers": {`, `"mcpServers": { "playwright": {"command": "playwright-mcp"},`)
		s.write(codex, strings.Replace(s.read(codex), "o3", "o4", 1)+"\n[mcp_servers.playwright]\ncommand = \"playwright-mcp\"\n")

		stopped = s.stopAt(step, func() { s.restore(id) })
		if stopped {
			s.restore(id)
		}
		for file, texts := range map[string][]string{claude: {"playwright-mcp", "postgres-mcp", "https://mcp.notion.com/mcp"}, codex: {"playwright-mcp", `model = "o4"`}} {
			if got := s.read(file); strings.Contains(got, "127.0.0.1") || slices.ContainsFunc(texts, func(text string) bool { return !strings.Contains(got, text) }) {
				t.Errorf("%s: %s", file, got)
			}
		}
		if t.Failed() {
			t.Fatalf("stopped before step %d", step)
		}
	}
}

// Somebody can write a comment into a file since the change. MCPScope cannot edit such a file, and it must
// not put the old one over it.
func TestARestoreLeavesAFileThatItCannotEdit(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	file := filepath.Join(web, ".mcp.json")
	s.write(file, `{"mcpServers": {`+notionEntry+`}}`)
	id := s.connect(web, takeover).BackupID
	mine := "{\n  // only for the tests\n  \"mcpServers\": {" + linearEntry + "}\n}\n"
	s.write(file, mine)
	rep := s.restore(id)
	s.says(rep, "~/web-app/.mcp.json", "did not come back", "it has comments")
	if got := s.read(file); got != mine {
		t.Errorf("the file of the owner changed: %s", got)
	}
	if _, err := os.Stat(filepath.Join(web, ".codex")); !os.IsNotExist(err) {
		t.Errorf("one file kept the others from going back: %v", err)
	}
}

// Somebody else can write into a file in the same second as MCPScope. The backup said that MCPScope did that too, so a
// restore took it away, and nobody heard of it.
func TestARestoreKeepsWhatCameDuringTheChange(t *testing.T) {
	for when, step := range map[string]int{"before MCPScope wrote": 2, "after it": 4} {
		t.Run(when, func(t *testing.T) {
			s, connect, work, _ := busy(t)
			want := s.theirs(work)
			var id string
			s.meanwhile(step, work, func() {
				rep, err := connect()
				s.must(err)
				id = rep.BackupID
			})
			connected := s.work()
			rep := s.restore(id)
			if s.same("after the restore", s.work(), want); len(rep.Skipped) != 0 {
				t.Errorf("%q", rep.Skipped)
			}
			s.restore(rep.UndoBackupID)
			s.same("after the undo", s.work(), connected)
		})
	}
}

// A connect can write into the settings of Claude Code two times, and Claude Code writes there in between.
func TestARestoreKeepsWhatCameBetweenTwoWrites(t *testing.T) {
	for name, linked := range map[string]bool{"a file": false, "a link": true} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {}}`)
			s.git(web, "add", ".mcp.json")
			if linked {
				s.must(errors.Join(os.Mkdir(s.at("dotfiles"), 0o755), os.Symlink(s.at("dotfiles/claude.json"), s.at(".claude.json"))))
			}
			s.write(s.at(".claude.json"), `{"mcpServers": {`+notionEntry+`}, "numStartups": 1}`)
			work := func() {
				s.edit(".claude.json", `}, "numStartups": 1`, `, "playwright": {"command": "playwright-mcp"}}, "numStartups": 2`)
			}
			want, id := s.theirs(work), ""
			s.meanwhile(4, work, func() {
				id = s.connect(web, with("notion"), func(o *AdoptOptions) {
					o.ClaudeLocalFallback, o.PruneGlobal, o.Confirm = true, true, []string{"prune"}
				}).BackupID
			})
			if text := s.read(s.at(".claude.json")); !strings.Contains(text, "/s/notion") || strings.Contains(text, "mcp.notion.com") {
				t.Fatalf("not two writes: %s", text)
			}
			rep := s.restore(id)
			if s.same("after the restore", s.work(), want); len(rep.Skipped) != 0 {
				t.Errorf("%q", rep.Skipped)
			}
		})
	}
}

// In .git/info/exclude the last line that fits a file counts, and the owner writes there too. A restore gave the file the
// old text back when it had the same lines in another order, and it took a line of the owner away that MCPScope could have
// written.
func TestARestoreTakesOnlyItsLinesOutOfTheExcludeFile(t *testing.T) {
	const before = "*.log\n!important.log\n"
	for name, c := range map[string]struct {
		before string
		later  func(text string) string
		want   string
	}{
		"nothing came later": {before, func(text string) string { return text }, before},
		"another order": {before, func(text string) string {
			return strings.Replace(text, before, "!important.log\n*.log\n", 1)
		}, "!important.log\n*.log\n"},
		"a line twice":             {before, func(text string) string { return text + "*.log\n" }, before + "*.log\n"},
		"a line for another agent": {before, func(text string) string { return "/.codex/config.toml\n" + text }, "/.codex/config.toml\n" + before},
		"a line that was there":    {"/.mcp.json\n" + before, func(text string) string { return text + "# mine\n" }, "/.mcp.json\n" + before + "# mine\n"},
		"without a last newline":   {"*.log", func(text string) string { return text }, "*.log"},
		"without its line":         {before, func(text string) string { return strings.Replace(text, "/.mcp.json\n", "", 1) }, before},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			file := filepath.Join(web, ".git", "info", "exclude")
			s.write(file, c.before)
			id := s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"claude"} }).BackupID
			s.write(file, c.later(s.read(file)))
			now := s.read(file)
			rep := s.restore(id)
			if got := s.read(file); got != c.want || len(rep.Skipped) != 0 {
				t.Errorf("%q\n got  %q\n want %q", rep.Skipped, got, c.want)
			}
			s.restore(rep.UndoBackupID)
			if got := s.read(file); !slices.Equal(lineSet([]byte(got)), lineSet([]byte(now))) && name != "without its line" {
				t.Errorf("after the undo\n got  %q\n want %q", got, now)
			}
			s.hidden("after the undo", web)
		})
	}
}

// The receipts can know a line that is not in the file any more: a disconnect left the files, and then their owner cleaned
// one of them up. A restore put that line back, so Git did not see the file of the owner.
func TestARestoreBringsNoOldLineBack(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"claude", "codex"} })
	s.disconnect("web-app", false)
	s.write(filepath.Join(web, ".codex", "config.toml"), "model = \"o3\"\n")
	s.edit("web-app/.git/info/exclude", "/.codex/config.toml\n", "")
	before := s.work()
	rep := s.restore(s.connect(web, with("notion"), onlyClaude).BackupID)
	if len(rep.Skipped) != 0 {
		t.Errorf("%q", rep.Skipped)
	}
	s.same("after the restore", s.work(), before)
}

// The lines of MCPScope need no order among each other. Still the file goes back word for word when only they have another
// place: some of them were there again before the restore.
func TestTheLinesOfMCPScopeGoBackToTheirPlace(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	file := filepath.Join(web, ".git", "info", "exclude")
	s.write(file, "*.log\n")
	s.connect(web, with("notion"))
	s.write(file, s.read(file)+"!important.log\n")
	before := s.work()
	id := s.disconnect("web-app", true).BackupID
	s.write(file, s.read(file)+"/.mcp.json\n")
	if rep := s.restore(id); len(rep.Skipped) != 0 {
		t.Errorf("%q", rep.Skipped)
	}
	s.same("after the restore", s.work(), before)
}

// An empty group says something too. A restore took those of the owner away, together with those that MCPScope had made.
func TestARestoreLeavesTheEmptyGroupsOfTheOwner(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	made, had, global := filepath.Join(web, ".mcp.json"), filepath.Join(web, ".opencode", "opencode.json"), s.at(".claude.json")
	s.write(had, "{\n  \"mcp\": {},\n  \"theme\": \"dark\"\n}\n")
	s.write(global, `{"mcpServers": {`+notionEntry+`}}`)
	id := s.connect(web, with("notion"), func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} }).BackupID
	s.edit("web-app/.mcp.json", "{\n", "{\n  \"mySettings\": {},\n")
	s.edit("web-app/.opencode/opencode.json", `"theme": "dark"`, `"theme": "dark", "keybinds": {}`)
	s.edit(".claude.json", "{", `{"projects": {"/new": {}}, `)
	before := s.work()
	rep := s.restore(id)
	for path, want := range map[string]string{
		made:   "{\n  \"mySettings\": {}\n}\n",
		had:    "{\n  \"mcp\": {},\n  \"theme\": \"dark\", \"keybinds\": {}\n}\n",
		global: `{"projects": {"/new": {}}, "mcpServers": {` + notionEntry + `}}`,
	} {
		if got := s.read(path); got != want {
			t.Errorf("%s\n got  %s\n want %s", path, got, want)
		}
	}
	s.restore(rep.UndoBackupID)
	s.same("after the undo", s.work(), before)
}

// When MCPScope has taken its lines out, one that comes after that is the owner's, also when it is word for word like one
// of a change from before. A restore of that change took it away, and Git saw the file that its owner had hidden.
func TestARestoreLeavesALineOfTheOwner(t *testing.T) {
	for name, out := range map[string]func(s *sandbox, id string){
		"after the same restore":        func(s *sandbox, id string) { s.restore(id) },
		"after a disconnect":            func(s *sandbox, id string) { s.disconnect("web-app", true) },
		"a second one, still connected": func(*sandbox, string) {},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			file := filepath.Join(web, ".git", "info", "exclude")
			s.write(file, "*.log\n")
			id := s.connect(web, with("notion"), onlyClaude).BackupID
			out(s, id)
			s.write(file, s.read(file)+"/.mcp.json\n")
			s.restore(id)
			if got := s.read(file); got != "*.log\n/.mcp.json\n" {
				t.Errorf("%q", got)
			}
		})
	}
}
