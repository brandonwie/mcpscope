package migrate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// cannotHide is what a report says about the config of an agent in ~/web-app-login that has to stay out of Git.
func cannotHide(file string) string {
	return "MCPScope cannot hide this file from Git without hiding your ~/web-app/" + file + " too, and then Git could replace or delete that one without a question"
}

func (s *sandbox) gitSees(dir string, want ...string) {
	s.Helper()
	if seen, err := gitrepo.Untracked(dir, ".mcp.json", ".codex/config.toml"); err != nil || !slices.Equal(slices.Sorted(slices.Values(seen)), want) {
		s.Errorf("in %s, Git sees %v and not %v (%v)", dir, seen, want, err)
	}
}

// A worktree that somebody connects on its own shares the lines for Git with the main folder. They hid the files that the
// owner has there, and the next pull replaced them. A restore that connects the worktree again did it too.
func TestAConnectionOfAWorktreeHidesNoFileElsewhere(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	login := s.worktree(web, "web-app-login")
	own := func() {
		s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
		s.write(filepath.Join(web, ".codex", "config.toml"), "model = \"o3\"\n")
	}
	alone := func(o *AdoptOptions) { o.Confirm = []string{"worktree"} }
	fallback := func(o *AdoptOptions) { o.ClaudeLocalFallback = true }

	own()
	rep, err := Adopt(s.options(login, alone, with("notion")))
	if err == nil || len(rep.BlockedFiles) != 1 || rep.BlockedFiles[0].Reason != cannotHide(".mcp.json") || rep.BlockedFiles[0].Repair != "mcpscope adopt ~/web-app-login --claude-local-fallback" {
		t.Fatalf("%+v %v", rep, err)
	}
	rep = s.connect(login, alone, with("notion"), fallback)
	skipped := FileNote{Agent: "codex", Path: filepath.Join(login, ".codex", "config.toml"), Reason: cannotHide(".codex/config.toml")}
	if !slices.Equal(rep.SkippedAgents, []FileNote{skipped}) || !slices.Equal(rep.Agents, []string{"agy", "claude", "opencode"}) {
		t.Errorf("left out %+v, connected %v", rep.SkippedAgents, rep.Agents)
	}
	s.gitSees(web, ".codex/config.toml", ".mcp.json")
	s.gitSees(login)
	s.disconnect("web-app-login", true)

	s.must(os.RemoveAll(filepath.Join(web, ".codex")))
	s.must(os.Remove(filepath.Join(web, ".mcp.json")))
	s.connect(login, alone, with("notion"), func(o *AdoptOptions) { o.NoClaudeLocalFallback = true })
	id := s.disconnect("web-app-login", true).BackupID
	own()
	back := s.restore(id)
	s.gitSees(web, ".codex/config.toml", ".mcp.json")
	s.gitSees(login)
	for _, file := range []string{".mcp.json", ".codex/config.toml"} {
		if text, _ := os.ReadFile(filepath.Join(login, file)); renderer.HasToken(text) {
			t.Errorf("%s came back", file)
		}
		want := "~/web-app-login/" + file + " did not come back, because it has the access token of MCPScope in it. " + cannotHide(file) + "."
		if !slices.ContainsFunc(back.Skipped, func(note string) bool { return strings.HasPrefix(note, want) }) {
			t.Errorf("%q\nwant %q", back.Skipped, want)
		}
	}
}

// A restore can hide a file that its owner made since the change. Only the other commands said what Git can do with it.
func TestARestoreNamesWhatGitCanReplace(t *testing.T) {
	const can = "~/web-app: from now on Git can replace or delete ~/web-app/.mcp.json without a question, because MCPScope hides that file from it. Your servers in it would go into a backup."
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion"))
	id := s.disconnect("web-app", true).BackupID
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
	rep := s.restore(id)
	if !slices.Contains(rep.Skipped, can) {
		t.Errorf("the restore: %q", rep.Skipped)
	}
	rep = s.restore(rep.UndoBackupID)
	if slices.ContainsFunc(rep.Skipped, func(note string) bool { return strings.Contains(note, "from now on") }) {
		t.Errorf("Git sees the file again: %q", rep.Skipped)
	}
	s.gitSees(web, ".mcp.json")
	if rep = s.restore(rep.UndoBackupID); !slices.Contains(rep.Skipped, can) {
		t.Errorf("the second one: %q", rep.Skipped)
	}
}

// One connected folder needs the lines, and they count in all others too. After a disconnect everybody expects that Git
// sees the files there again.
func TestAFileThatGitStillIgnores(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	login, fix := s.worktree(web, "web-app-login"), s.worktree(web, "web-app-fix")
	alone := func(o *AdoptOptions) { o.Confirm = []string{"worktree"} }
	s.connect(login, alone, with("notion"))
	s.connect(fix, onlyClaude, with("notion"), alone)
	s.edit("web-app-login/.mcp.json", `"mcpServers": {`, `"mcpServers": {`+postgresEntry+`,`)
	want := []string{"~/web-app-login: Git still ignores ~/web-app-login/.mcp.json, because the lines for another connected folder of this repository count here too. So it can replace or delete it without a question."}
	if rep := s.disconnect("web-app-login", true); !slices.Equal(rep.Notes, want) || len(rep.Left) > 0 {
		t.Errorf("%q %+v", rep.Notes, rep.Left)
	}
	if rep := s.disconnect("web-app-fix", true); len(rep.Notes)+len(rep.Left) > 0 {
		t.Errorf("%q %+v", rep.Notes, rep.Left)
	}
	s.gitSees(login, ".mcp.json")
}
