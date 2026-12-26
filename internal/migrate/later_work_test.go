package migrate

import (
	"encoding/json"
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
	if rep = s.restore(rep.UndoBackupID); len(rep.Skipped) != 0 {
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
	file := filepath.Join(web, ".mcp.json")
	playwright := `"playwright": {"command": "playwright-mcp"}`
	s.write(file, "{\n  \"mcpServers\": {\n    "+notionEntry+",\n    "+postgresEntry+",\n    "+playwright+"\n  },\n  \"note\": \"mine\"\n}\n")
	id := s.connect(web, takeover).BackupID
	s.edit("web-app/.mcp.json", postgresEntry+",\n    ", "")
	s.edit("web-app/.mcp.json", ",\n  \"note\": \"mine\"", "")
	rep := s.restore(id)
	if got, want := s.read(file), "{\n  \"mcpServers\": {\n    "+notionEntry+",\n    "+playwright+"\n  }\n}\n"; got != want || len(rep.Skipped) != 0 {
		t.Errorf("%q\n got  %s\n want %s", rep.Skipped, got, want)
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
