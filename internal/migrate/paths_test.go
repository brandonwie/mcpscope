package migrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// MCPScope took a file in ~/C# for an entry in the settings of Claude Code, because it writes a # between the two parts of
// such a name. So it wanted to save the folder ~/C beside it, and connecting again, a disconnect and every
// restore ended with "read ~/C: is a directory".
func TestAPathWithANumberSign(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web := s.newRepo("C#/web-app")
	s.must(os.Mkdir(filepath.Join(s.home, "C"), 0o755))
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
	s.git(web, "add", ".mcp.json") // so the entries of Claude Code go into its own settings
	s.write(filepath.Join(s.home, ".claude.json"), `{"numStartups": 1}`)
	login := s.worktree(web, "wt#1")
	s.write(filepath.Join(login, ".codex", "config.toml"), "model = \"o3\"\n")

	settings := func(o *AdoptOptions) { o.ClaudeLocalFallback = true }
	before := s.work()
	first := s.connect(web, with("notion"), settings).BackupID
	connected := s.work()
	if text := s.read(filepath.Join(s.home, ".claude.json")); !strings.Contains(text, "/s/notion") {
		t.Fatalf("no entry in the settings: %s", text)
	}
	s.restore(s.connect(web, with("linear")).BackupID)
	s.same("connected again, and taken back", s.work(), connected)

	rep := s.disconnect("web-app", true)
	if !rep.Cleaned {
		t.Errorf("%+v", rep.Left)
	}
	clean := s.work()
	delete(clean, s.path)
	delete(before, s.path)
	s.same("after the disconnect", clean, before)
	s.restore(rep.BackupID)
	s.same("connected by the restore", s.work(), connected)
	s.update() // it still knows its own entries
	s.same("after a render", s.work(), connected)
	s.restore(first)
	s.hidden("at the end", web, login)
	clean = s.work()
	delete(clean, s.path)
	s.same("at the end", clean, before)
}

// A restore remembers only what MCPScope wrote into the files that it puts back.
func TestARestoreRemembersNothingAboutOtherFiles(t *testing.T) {
	for _, rel := range []string{"web-app", "C#/web-app"} {
		s := newSandbox(t)
		s.save(catalog("notion"))
		web := s.newRepo(rel)
		s.connect(web, with("notion"))
		id := s.disconnect("web-app", true).BackupID
		codex := filepath.Join(web, ".codex", "config.toml")
		s.write(codex, "[mcp_servers.notion]\ncommand = \"my-notion\"\n")
		s.git(web, "add", "-f", codex)
		s.says(s.restore(id), codex[len(web):], "Git tracks this file")
		receipts := s.read(filepath.Join(manifest.ReceiptsDir(s.state), "web-app.json"))
		for file, known := range map[string]bool{codex: false, filepath.Join(web, ".mcp.json"): true} {
			if strings.Contains(receipts, file) != known {
				t.Errorf("MCPScope knows %s: %t", file, !known)
			}
		}
	}
}
