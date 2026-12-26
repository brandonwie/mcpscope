package migrate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// Claude Code writes its settings all day. A write in the middle of an edit was gone when that happened
// more than three times in a row.
func TestAnEditOfAGlobalConfigLosesNoOtherWrite(t *testing.T) {
	s := newSandbox(t)
	path := filepath.Join(s.home, ".claude.json")
	edit := func(writes int) (reads int, err error) {
		s.write(path, "start 0")
		_, err = withBackup(s.state, BackupRecord{}, func(c *change) error { return c.save("global_config", "claude", path) }, func(c *change) error {
			return c.editGlobal(path, func(now []byte) ([]byte, error) {
				if reads++; reads <= writes {
					s.write(path, fmt.Sprintf("start %d", reads))
				}
				return append(now, " and MCPScope"...), nil
			})
		})
		return reads, err
	}
	if _, err := edit(6); err != nil || s.read(path) != "start 6 and MCPScope" {
		t.Errorf("%q %v", s.read(path), err)
	}
	reads, err := edit(1000)
	if !errors.Is(err, renderer.ErrFileChanged) || s.read(path) != fmt.Sprintf("start %d", reads) {
		t.Errorf("%q after %d reads: %v", s.read(path), reads, err)
	}
	if left, _ := filepath.Glob(filepath.Join(s.home, ".mcpscope-*")); len(left) > 0 {
		t.Errorf("%v", left)
	}
}

// The settings of Claude Code can move into a folder with dotfiles after a connect. Its restore did
// nothing there, and reported nothing.
func TestARestoreReachesSettingsBehindALink(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {}}`)
	s.git(web, "add", ".mcp.json")
	settings, dotfile := filepath.Join(s.home, ".claude.json"), filepath.Join(s.home, "dotfiles", "claude.json")
	s.write(settings, `{"numStartups": 1}`)
	id := s.connect(web, with("notion"), func(o *AdoptOptions) { o.ClaudeLocalFallback = true }).BackupID
	s.write(dotfile, s.read(settings))
	s.must(os.Remove(settings))
	s.must(os.Symlink("dotfiles/claude.json", settings))

	rep := s.restore(id)
	if text := s.read(dotfile); strings.Contains(text, "/web-app/s/") || !strings.Contains(text, `"numStartups": 1`) {
		t.Errorf("%s\n%q", text, rep.Skipped)
	}
	if target, err := os.Readlink(settings); target != "dotfiles/claude.json" {
		t.Errorf("the link of the owner is gone: %v", err)
	}
	s.restore(rep.UndoBackupID)
	if text := s.read(dotfile); !strings.Contains(text, "/web-app/s/notion") {
		t.Errorf("after the undo: %s", text)
	}
}

// Git can also share such a folder. A connect writes no access token into settings that Git shares, but the undo of a
// disconnect gave them the entries back that they had before.
func TestARestoreWritesNoTokenIntoSettingsThatGitShares(t *testing.T) {
	for why, share := range map[string]func(s *sandbox, dotfiles string){
		"Git tracks this file, so MCPScope does not change it.": func(s *sandbox, dotfiles string) { s.git(dotfiles, "add", "-f", "claude.json") },
		"Git sees this file, because nothing hides it there, so MCPScope does not write its access token into it.": func(s *sandbox, dotfiles string) {
			s.must(os.Remove(filepath.Join(dotfiles, ".gitignore")))
		},
	} {
		t.Run(why, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web, dotfiles := s.newRepo("web-app"), s.newRepo("dotfiles")
			s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {}}`)
			s.git(web, "add", ".mcp.json")
			s.worktree(web, "web-app-login")
			settings := filepath.Join(dotfiles, "claude.json")
			s.write(settings, `{"mcpServers": {`+postgresEntry+`}}`)
			s.write(filepath.Join(dotfiles, ".gitignore"), "claude.json\n")
			s.must(os.Symlink("dotfiles/claude.json", filepath.Join(s.home, ".claude.json")))
			s.connect(web, with("notion"), func(o *AdoptOptions) { o.ClaudeLocalFallback = true })
			if text := s.read(settings); !renderer.HasToken([]byte(text)) {
				t.Fatalf("nothing of MCPScope in %s", text)
			}
			id := s.disconnect("web-app", true).BackupID
			share(s, dotfiles)
			shared := s.read(settings)

			rep := s.restore(id)
			if text := s.read(settings); text != shared {
				t.Errorf("the file that Git shares is not as it was: %s", text)
			}
			if len(rep.Skipped) != 1 || !strings.HasPrefix(rep.Skipped[0], "mcpscope and notion did not come back into ~/dotfiles/claude.json: "+why) {
				t.Errorf("no word about it: %q", rep.Skipped)
			}
			if text := s.read(filepath.Join(web, ".codex", "config.toml")); !renderer.HasToken([]byte(text)) {
				t.Errorf("the other agents have no servers: %s", text)
			}
		})
	}
}

// Nobody has a reason to write the settings when the folder is not connected after an undo. So nobody said it there.
func TestARestoreNamesWhatStaysOutOfSharedSettings(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web, dotfiles := s.newRepo("web-app"), s.newRepo("dotfiles")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {}}`)
	s.git(web, "add", ".mcp.json")
	settings := filepath.Join(dotfiles, "claude.json")
	shared := `{"mcpServers": {` + postgresEntry + `}}`
	s.write(settings, shared)
	s.write(filepath.Join(dotfiles, ".gitignore"), "claude.json\n")
	s.must(os.Symlink("dotfiles/claude.json", filepath.Join(s.home, ".claude.json")))
	s.connect(web, with("notion"), func(o *AdoptOptions) { o.ClaudeLocalFallback = true })
	s.disconnect("web-app", false)
	s.git(web, "rm", "-q", "--cached", ".mcp.json")
	id := s.connect(web, with("notion"), func(o *AdoptOptions) { o.NoClaudeLocalFallback = true }).BackupID
	if s.git(dotfiles, "add", "-f", "claude.json"); s.read(settings) != shared {
		t.Fatalf("the connect did not take the old entries out: %s", s.read(settings))
	}
	want := []string{"mcpscope and notion did not come back into ~/dotfiles/claude.json: Git tracks this file, so MCPScope does not change it."}
	if rep := s.restore(id); s.read(settings) != shared || !slices.Equal(rep.Skipped, want) {
		t.Errorf("got  %q\nwant %q\n%s", rep.Skipped, want, s.read(settings))
	}
}

// But an undo also took entries out of such settings that the change had never touched.
func TestARestoreLeavesSharedSettingsAsTheyAre(t *testing.T) {
	for name, entry := range map[string]string{
		"of version 0.2": `{"type": "http", "url": "http://127.0.0.1:8787/mcp/s/notion"}`,
		"with a token":   `{"type": "http", "url": "http://127.0.0.1:8787/mcp/r/web-app/s/notion", "headers": {"Authorization": "Bearer TOKEN"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web, api, dotfiles := s.newRepo("web-app"), s.newRepo("api-server"), s.newRepo("dotfiles")
			s.connect(api, with("notion")) // this makes the token
			token, err := manifest.ReadLocalToken(s.state, "")
			s.must(err)
			settings := filepath.Join(dotfiles, "claude.json")
			before := `{"projects": {"` + web + `": {"mcpServers": {"notion": ` + strings.Replace(entry, "TOKEN", token, 1) + `, ` + postgresEntry + `}}}}`
			s.write(settings, before)
			s.must(os.Symlink("dotfiles/claude.json", filepath.Join(s.home, ".claude.json")))
			s.git(dotfiles, "add", "claude.json")
			id := s.connect(web, with("notion"), takeover).BackupID
			if text := s.read(settings); text != before {
				t.Fatalf("the connect changed the settings: %s", text)
			}
			if rep := s.restore(id); s.read(settings) != before || len(rep.Skipped) > 0 {
				t.Errorf("%q\n%s", rep.Skipped, s.read(settings))
			}
		})
	}
}

// A file has other permissions while the access token is in it. The same text with those is not yet what
// the backup has.
func TestARestoreBringsThePermissionsBack(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	file, text := filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`
	s.write(file, text)
	s.must(os.Chmod(file, 0o644))
	id := s.connect(web, with("notion")).BackupID
	s.write(file, text) // the owner took the entries out by hand
	s.restore(id)
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o644 || s.read(file) != text {
		t.Errorf("%v %v: %s", fi, err, s.read(file))
	}
}

// A server that a connect took out of a global config cannot come back into a folder, or through a link that leads
// nowhere. The report called both a folder.
func TestARestoreSaysWhyAGlobalConfigCannotChange(t *testing.T) {
	for why, put := range map[string]func(path string) error{
		"a folder is in its place":            func(path string) error { return os.Mkdir(path, 0o755) },
		"it is a link to a file that is gone": func(path string) error { return os.Symlink("dotfiles/claude.json", path) },
	} {
		s := newSandbox(t)
		s.save(catalog("linear"))
		settings := filepath.Join(s.home, ".claude.json")
		s.write(settings, `{"mcpServers": {`+linearEntry+`}}`)
		id := s.connect(s.newRepo("web-app"), with("linear"), func(o *AdoptOptions) {
			o.PruneGlobal, o.Confirm = true, []string{"prune"}
		}).BackupID
		s.must(os.Remove(settings))
		s.must(put(settings))
		s.says(s.restore(id), "~/.claude.json did not come back", why)
	}
}

// A name can be twice in one group of a JSON file, such as after a merge by hand. Its agent uses the last one, but the owner
// can mean the other one. A prune took both, and a restore brought one back. Now both stay until a person has decided.
func TestAServerThatIsThereTwiceStays(t *testing.T) {
	const own = `"notion": {"command": "my-notion"}`
	const why = "the file has the entry notion twice, and MCPScope does not know which one counts for you. Delete the other one"
	prune := func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} }
	claude := func(o *AdoptOptions) { o.Vendors = []string{"claude"} }
	for name, test := range map[string]func(s *sandbox, web, file, global string){
		"a prune": func(s *sandbox, web, _, global string) {
			s.write(global, `{"mcpServers": {`+own+`, `+notionEntry+`, `+linearEntry+`}}`)
			before := s.work()
			rep := s.connect(web, with("notion", "linear"), prune)
			if s.read(global) != `{"mcpServers": {`+own+`, `+notionEntry+`}}` || !slices.Equal(rep.PrunedGlobal, []string{global + ":linear"}) ||
				!slices.Contains(rep.Notes, "~/.claude.json: "+why+". Until then they stay.") {
				s.Errorf("%q %q: %s", rep.PrunedGlobal, rep.Notes, s.read(global))
			}
			s.restore(rep.BackupID)
			s.same("after the restore", s.work(), before)
		},
		"one that comes in the middle of a prune": func(s *sandbox, web, _, global string) {
			s.write(global, `{"mcpServers": {`+notionEntry+`}}`)
			work := func() { s.edit(".claude.json", notionEntry, own+", "+notionEntry) }
			want := s.theirs(work)
			var rep *AdoptReport
			s.meanwhile(4, work, func() { rep = s.connect(web, with("notion"), prune) })
			if got := s.read(global); got != `{"mcpServers": {`+own+`, `+notionEntry+`}}` || len(rep.PrunedGlobal) != 0 {
				s.Errorf("%q: %s", rep.PrunedGlobal, got)
			}
			s.restore(rep.BackupID)
			s.same("after the restore", s.work(), want)
		},
		"the removal of a server": func(s *sandbox, web, file, _ string) {
			s.connect(web, with("notion"), claude)
			s.write(file, strings.TrimSuffix(s.read(file), "\n  }\n}\n")+",\n    "+own+"\n  }\n}\n")
			before := s.read(file)
			rep := s.remove("notion")
			if want := []FileNote{{Agent: "claude", Path: file, Status: "kept", Reason: "kept the entry notion, because " + why}}; !slices.Equal(rep.Left, want) || s.read(file) != before {
				s.Errorf("%+v\n got  %s\n want %s", rep.Left, s.read(file), before)
			}
		},
		"the restore of a connect": func(s *sandbox, web, file, _ string) {
			id := s.connect(web, with("notion"), claude).BackupID
			s.write(file, strings.TrimSuffix(s.read(file), "\n  }\n}\n")+",\n    "+own+"\n  }\n}\n")
			rep := s.restore(id)
			if s.says(rep, "~/web-app/.mcp.json: "+why); strings.Count(s.read(file), `"notion"`) != 2 {
				s.Errorf("%s", s.read(file))
			}
		},
		"the restore of a disconnect": func(s *sandbox, web, file, _ string) {
			s.connect(web, with("notion"), claude)
			s.edit("web-app/.mcp.json", `"notion": {`, own+`, "notion": {`)
			connected := s.work()
			id := s.disconnect("web-app", true).BackupID
			undo := s.restore(id).UndoBackupID
			s.same("after the restore", s.work(), connected)
			s.restore(undo)
			s.edit("web-app/.mcp.json", `"mcpServers": {`, `"mcpServers": {`+postgresEntry+", ")
			rep := s.restore(id)
			if got := s.read(file); !strings.Contains(got, own) || !strings.Contains(got, postgresEntry) {
				s.Errorf("%s", got)
			}
			s.says(rep, "notion is in ~/web-app/.mcp.json again, so that entry stays as it is now.")
		},
		"another one that comes after the change": func(s *sandbox, web, file, global string) {
			s.write(file, `{"mcpServers": {`+postgresEntry+`}}`)
			s.write(global, `{"mcpServers": {`+notionEntry+`, `+postgresEntry+`}}`)
			id := s.connect(web, with("notion"), prune).BackupID
			both := `"postgres-local": {"command": "my-postgres"}, ` + postgresEntry
			s.edit("web-app/.mcp.json", postgresEntry, both)
			s.edit(".claude.json", postgresEntry, both)
			rep := s.restore(id)
			for path, want := range map[string]string{file: `{"mcpServers": {` + both + `}}`, global: `{"mcpServers": {` + notionEntry + `,` + both + `}}`} {
				if got := s.read(path); got != want || len(rep.Skipped) > 0 {
					s.Errorf("%q\n got  %s\n want %s", rep.Skipped, got, want)
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion", "linear"))
			web := s.newRepo("web-app")
			test(s, web, filepath.Join(web, ".mcp.json"), s.at(".claude.json"))
		})
	}
}
