package migrate

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/renderer"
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

// The folder of a worktree can be on another disk. A disconnect said that everything was clean, and so
// did a restore. When the folder was back, Git saw the access token in its files.
func TestAWorktreeThatIsAwayIsNamed(t *testing.T) {
	for name, end := range map[string]func(s *sandbox, connected, folder string){
		"disconnect": func(s *sandbox, _, folder string) {
			rep := s.disconnect("web-app", true)
			if rep.Cleaned || len(rep.Left) != 1 || rep.Left[0].Agent != "" || rep.Left[0].Path != folder || !strings.Contains(rep.Left[0].Reason, "this worktree is not there now") {
				s.Errorf("%+v", rep)
			}
		},
		"an agent that leaves": func(s *sandbox, _, folder string) {
			for _, change := range []func(*AdoptOptions){dryRun, func(*AdoptOptions) {}} {
				rep := s.connect(filepath.Join(s.home, "web-app"), change, func(o *AdoptOptions) { o.Vendors = []string{"claude"} })
				if len(rep.LeftFiles) != 1 || rep.LeftFiles[0].Path != folder {
					s.Errorf("%s: %+v", rep.Mode, rep.LeftFiles)
				}
			}
		},
		"restore": func(s *sandbox, connected, folder string) {
			s.says(s.restore(connected), renderer.Tilde(folder), "is gone", "the entries of MCPScope are still in them")
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			login := s.worktree(web, "web-app-login")
			id := s.connect(web, with("notion")).BackupID
			s.must(os.Rename(login, login+"-away"))
			end(s, id, login)
			s.must(os.Rename(login+"-away", login))
			s.hidden("when the worktree is back", web, login)

			s.connect(web, with("notion"))
			if rep := s.disconnect("web-app", true); !rep.Cleaned {
				t.Errorf("%+v", rep)
			}
			for path, text := range s.tree(web, login) {
				if strings.Contains(text, "127.0.0.1") || strings.HasSuffix(path, "/exclude") && strings.Contains(text, "mcp") {
					t.Errorf("%s: %s", path, text)
				}
			}
		})
	}
}

// Git can share the plugin of B3 that Antigravity has. Connecting deleted its folder for everybody, with
// other files in it. When Git does not share it, the review has to name what goes away.
func TestThePluginOfB3IsNotTakenFromGit(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	plugin := filepath.Join(web, b3Plugin)
	s.write(filepath.Join(plugin, "mcp_config.json"), `{"mcpServers": {"figma": {"serverUrl": "https://mcp.figma.com/mcp"}}}`)
	s.write(filepath.Join(plugin, "skills", "deploy", "SKILL.md"), "# Deploy\n")
	s.git(web, "add", "-f", b3Plugin)
	shared := s.tree(plugin)
	for _, change := range []func(*AdoptOptions){dryRun, func(*AdoptOptions) {}} {
		rep := s.connect(web, with("notion"), takeover, change)
		if len(rep.SkippedAgents) != 1 || rep.SkippedAgents[0].Agent != "agy" || rep.SkippedAgents[0].Path != plugin || !strings.Contains(rep.SkippedAgents[0].Reason, "Git shares the plugin b3-repo-mcp") {
			t.Errorf("%+v", rep.SkippedAgents)
		}
	}
	s.same("the shared plugin", s.tree(plugin), shared)

	s.git(web, "rm", "-q", "-r", "--cached", b3Plugin)
	all := func(o *AdoptOptions) { o.Vendors = renderer.Agents }
	note := "~/web-app/.agents/plugins/mcpscope-repo/mcp_config.json: it takes the place of the plugin b3-repo-mcp of B3, a folder that goes away with its other files: skills."
	for _, change := range []func(*AdoptOptions){dryRun, func(*AdoptOptions) {}} {
		if rep := s.connect(web, takeover, all, change); !slices.Contains(rep.Notes, note) {
			t.Errorf("%q", rep.Notes)
		}
	}
	s.restore(s.last().ID)
	s.same("the plugin after a restore", s.tree(plugin), shared)
}

// MCPScope asked Git only for files that exist. When a team deletes a file that Git shares, a restore made it again, with the
// old text in it.
func TestARestoreLeavesTheDeletionOfASharedFile(t *testing.T) {
	for name, c := range map[string]struct {
		file   string
		change func(s *sandbox, web string) (id string)
	}{
		"of a connect": {".mcp.json", func(s *sandbox, web string) string {
			s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+notionEntry+`}}`)
			id := s.connect(web, takeover).BackupID
			s.disconnect("web-app", true)
			return id
		}},
		"of a disconnect": {".codex/config.toml", func(s *sandbox, web string) string {
			s.write(filepath.Join(web, ".codex", "config.toml"), "model = \"o3\"\n")
			s.connect(web, with("notion"))
			return s.disconnect("web-app", true).BackupID
		}},
		"of a connect over a link": {".codex", func(s *sandbox, web string) string {
			s.write(s.at("dotfiles/codex/config.toml"), "model = \"o3\"\n")
			s.must(os.Symlink(s.at("dotfiles/codex"), filepath.Join(web, ".codex")))
			id := s.connect(web, with("notion"), takeover).BackupID
			s.disconnect("web-app", true)
			return id
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			id, file := c.change(s, web), filepath.Join(web, c.file)
			s.must(os.RemoveAll(file))
			s.write(file, "{\"team\": true}\n")
			s.git(web, "add", "-f", c.file)
			s.must(os.Remove(file))
			rep := s.restore(id)
			s.says(rep, "~/web-app/"+c.file+" did not ", ", because Git shares it now.")
			if _, err := os.Lstat(file); !os.IsNotExist(err) || len(rep.Skipped) != 1 {
				t.Errorf("%v %q", err, rep.Skipped)
			}
		})
	}
}
