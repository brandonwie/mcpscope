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
	if err == nil || len(rep.BlockedFiles) != 1 || rep.BlockedFiles[0].Reason != cannotHide(".mcp.json") || rep.BlockedFiles[0].Repair != "mcpscope adopt ~/web-app-login --confirm worktree --servers notion --claude-local-fallback" {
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
	rep := s.disconnect("web-app-login", true)
	ahead := s.ahead()
	if len(ahead) != 1 {
		t.Fatalf("expected 1 ahead backup, got %+v", ahead)
	}
	want := []string{"~/web-app-login: Git still ignores ~/web-app-login/.mcp.json, because the lines for another connected folder of this repository count here too. So it can replace or delete it without a question. A backup has a copy. When they are gone, bring them back with: mcpscope restore " + ahead[0].ID + "."}
	if !slices.Equal(rep.Notes, want) || len(rep.Left) > 0 {
		t.Errorf("%q %+v", rep.Notes, rep.Left)
	}
	if rep := s.disconnect("web-app-fix", true); len(rep.Notes)+len(rep.Left) > 0 {
		t.Errorf("%q %+v", rep.Notes, rep.Left)
	}
	s.gitSees(login, ".mcp.json")
}

// When a worktree gets its own entry with fewer agents, the main folder's lines in .git/info/exclude still hide its files
// for the other agents. Git can then take those files away with git worktree remove or git clean -fdX without a question,
// so MCPScope copies their servers ahead and names them when they are gone.
func TestWorktreeWithFewerAgentsCopiesHiddenServers(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web := s.newRepo("web-app")
	fix := s.worktree(web, "web-app-fix")
	file := filepath.Join(fix, ".mcp.json")
	s.write(file, `{"mcpServers": {`+postgresEntry+`}}`)
	s.connect(web, with("notion"))
	alone := func(o *AdoptOptions) { o.Confirm, o.Vendors = []string{"worktree"}, []string{"codex"} }
	rep := s.connect(fix, with("linear"), alone)
	ahead := s.ahead()
	if len(ahead) != 1 {
		t.Fatalf("expected 1 ahead backup, got %+v (notes: %q)", ahead, rep.Notes)
	}
	id := ahead[0].ID
	if !slices.ContainsFunc(rep.Notes, func(n string) bool {
		return strings.Contains(n, "Git still ignores") && strings.Contains(n, "mcpscope restore "+id)
	}) {
		t.Errorf("notes do not name the copy: %q", rep.Notes)
	}
	if got := Lost(s.settings(), s.state); len(got) != 0 {
		t.Errorf("nothing is gone yet: %+v", got)
	}
	// Editing the server out by hand is not a loss by Git.
	s.write(file, `{"mcpServers": {"other": {"command": "other-mcp"}}}`)
	if got := Lost(s.settings(), s.state); len(got) != 0 {
		t.Errorf("owner edited the file: %+v", got)
	}
	s.write(file, `{"mcpServers": {`+postgresEntry+`}}`)

	// Removing the worktree deletes the ignored file without a question; Lost and OnlyCopies must name it.
	s.git(web, "worktree", "remove", fix)
	got := Lost(s.settings(), s.state)
	if len(got) != 1 || !strings.Contains(got[0].Note, "postgres-local in ~/web-app-fix/.mcp.json") || !strings.Contains(got[0].Repair, "`mcpscope restore "+id+"`") {
		t.Fatalf("after git worktree remove: %+v", got)
	}
	if only, err := OnlyCopies(s.state); err != nil || only[id] == nil {
		t.Errorf("OnlyCopies should protect %s: %v %v", id, only, err)
	}
	// Removing the whole repository clears the warning.
	s.must(os.RemoveAll(web))
	if got := Lost(s.settings(), s.state); len(got) != 0 {
		t.Errorf("whole repository is gone: %+v", got)
	}
}
