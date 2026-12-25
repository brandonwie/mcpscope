package migrate

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A .gitignore file can take in again what MCPScope hides from Git. Connecting wrote the access token
// into such files, and no report said so.
func TestConnectKeepsTheTokenOutOfFilesThatGitWouldSee(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".gitignore"), "!.mcp.json\n!.codex/config.toml\n")
	before := s.work()
	reason := func(rule string, line int) string {
		return fmt.Sprintf("Git sees this file, because .gitignore has the rule %s in line %d, so MCPScope does not write its access token into it", rule, line)
	}
	for _, change := range []func(*AdoptOptions){dryRun, takeover} {
		rep, err := Adopt(s.options(web, with("notion"), change))
		s.mentions(err, "~/web-app/.mcp.json: "+reason("!.mcp.json", 1), "mcpscope adopt ~/web-app --claude-local-fallback")
		if len(rep.BlockedFiles) != 1 || rep.BlockedFiles[0].Agent != "claude" || !strings.HasSuffix(rep.BlockedFiles[0].Repair, " --claude-local-fallback") {
			t.Errorf("%+v", rep.BlockedFiles)
		}
		if want := []FileNote{{Agent: "codex", Path: filepath.Join(web, ".codex/config.toml"), Reason: reason("!.codex/config.toml", 2)}}; !slices.Equal(rep.SkippedAgents, want) {
			t.Errorf("%+v", rep.SkippedAgents)
		}
	}
	s.same("after the refusals", s.work(), before)

	fallback := func(o *AdoptOptions) { o.ClaudeLocalFallback = true }
	id := s.connect(web, with("notion"), fallback).BackupID
	s.hidden("after the connect", web)
	settings := filepath.Join(s.home, ".claude.json")
	if text := s.read(settings); !strings.Contains(text, "/web-app/s/notion") || s.read(filepath.Join(web, ".mcp.json")) != "" {
		t.Errorf("Claude Code does not get the server from its own settings: %s", text)
	}
	if rep := s.restore(s.restore(id).UndoBackupID); len(rep.Skipped) != 0 {
		t.Errorf("%q", rep.Skipped)
	}
	if text := s.read(settings); !strings.Contains(text, "/web-app/s/notion") {
		t.Errorf("after a restore and its undo: %s", text)
	}
	if rep := s.disconnect("web-app", true); !rep.Cleaned || strings.Contains(s.read(settings), "/web-app/") {
		t.Errorf("%+v: %s", rep, s.read(settings))
	}
}

// Such a rule can come after a disconnect. Then a restore must not bring the access token back into the
// file.
func TestARestoreKeepsTheTokenOutOfFilesThatGitSees(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	mine := `{"mcpServers": {` + postgresEntry + `}}`
	s.write(filepath.Join(web, ".mcp.json"), mine)
	s.connect(web, with("notion"))
	id := s.disconnect("web-app", true).BackupID
	s.write(filepath.Join(web, ".gitignore"), "!.mcp.json\n")
	rep := s.restore(id)
	s.hidden("after the restore", web)
	s.says(rep, "~/web-app/.mcp.json", ".gitignore has the rule !.mcp.json in line 1")
	if got := s.read(filepath.Join(web, ".mcp.json")); got != mine {
		t.Errorf("the file of the owner changed: %s", got)
	}
	if got := s.read(filepath.Join(web, ".codex/config.toml")); !strings.Contains(got, "/web-app/s/notion") {
		t.Errorf("another file did not come back: %s", got)
	}
}
