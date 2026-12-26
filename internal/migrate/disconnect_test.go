package migrate

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

func (s *sandbox) disconnect(slug string, clean bool) *DisconnectReport {
	s.Helper()
	rep, err := Disconnect(DisconnectOptions{ManifestPath: s.path, StateDir: s.state, Slug: slug, Clean: clean})
	s.must(err)
	return rep
}

// A disconnect ends the choices for a repository and changes files with work of the user, so it
// makes a backup, and a restore of that brings everything back.
func TestADisconnectCanBeTakenBack(t *testing.T) {
	for _, clean := range []bool{true, false} {
		t.Run(map[bool]string{true: "with cleaning", false: "without cleaning"}[clean], func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion", "linear"))
			web := s.newRepo("web-app")
			login := s.worktree(web, "web-app-login")
			s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}, "note": "mine"}`)
			s.connect(web, with("notion", "linear"), func(o *AdoptOptions) { o.Vendors = []string{"claude", "agy"} })
			m := s.settings()
			m.Repos["web-app"].Servers["linear"] = manifest.ServerToggle{Enabled: false}
			s.save(m)
			before := s.tree(s.home)

			rep := s.disconnect("web-app", clean)
			if rep.Removed != "web-app" || rep.Cleaned != clean || (rep.Clean != nil) != clean || rep.BackupID == "" || rep.Left == nil || len(rep.Left) != 0 {
				t.Errorf("%+v", rep)
			}
			if len(s.settings().Repos) != 0 {
				t.Error("the repository is still connected")
			}
			if clean {
				if got, want := s.read(filepath.Join(web, ".mcp.json")), `{"mcpServers": {`+postgresEntry+`}, "note": "mine"}`; got != want {
					t.Errorf("got  %s\nwant %s", got, want)
				}
				for path, text := range s.tree(web, login) {
					if strings.Contains(text, "127.0.0.1") {
						t.Errorf("an entry of MCPScope is left in %s", path)
					}
				}
			}
			if restored := s.restore(rep.BackupID); len(leftAlone(restored.Skipped)) != 0 {
				t.Errorf("%q", restored.Skipped)
			}
			s.same("after the restore", s.tree(s.home), before)
		})
	}
}

// The answer said "cleaned" although a file still had the entries of MCPScope.
func TestDisconnectSaysWhichFilesStay(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion"))
	file := filepath.Join(web, ".mcp.json")
	edited := strings.Replace(s.read(file), "{", "{ // my note", 1) // MCPScope would lose the comment
	s.write(file, edited)

	rep := s.disconnect("web-app", true)
	if rep.Cleaned || len(rep.Left) != 1 || rep.Left[0].Path != file || rep.Left[0].Agent != "claude" || !strings.Contains(rep.Left[0].Reason, "the entries of MCPScope stay in it") {
		t.Errorf("%+v", rep)
	}
	if got := s.read(file); got != edited {
		t.Errorf("the file changed: %s", got)
	}
	if text := s.read(filepath.Join(web, ".codex", "config.toml")); text != "" {
		t.Errorf("one file in the way kept the others from being cleaned: %s", text)
	}
}

// It said that too when a name was twice in a file. Claude Code reads the last one, and the first still had the token.
func TestDisconnectNamesAFileWithTheToken(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion"))
	file := filepath.Join(web, ".mcp.json")
	end := strings.LastIndex(s.read(file), "\n  }\n}")
	s.write(file, s.read(file)[:end]+",\n    \"notion\": {\"command\": \"my-notion\"}\n  }\n}\n")
	rep := s.disconnect("web-app", true)
	named := func(f FileNote) bool {
		return f.Path == file && strings.Contains(f.Reason, "line 5 still has the access token of MCPScope")
	}
	if rep.Cleaned || !slices.ContainsFunc(rep.Left, named) {
		t.Errorf("%+v\n%s", rep, s.read(file))
	}
}

// Somebody can lead an entry elsewhere and leave the header with the token in it. A disconnect said "cleaned" when that
// was in Claude Code's own settings or in a file that Git tracks. The undo of a connect never said a word about it.
func TestTheTokenInAChangedEntryIsNamed(t *testing.T) {
	elsewhere := strings.NewReplacer("http://127.0.0.1:8787/mcp/r/web-app/s/notion", "https://mcp.notion.com/mcp")
	onlyNotion := func(text string) string {
		return regexp.MustCompile(`(?s)"_comment".*?"notion"`).ReplaceAllString(elsewhere.Replace(text), `"mcpServers": { "notion"`)
	}
	twice := func(text string) string {
		entry := regexp.MustCompile(`(?s)"notion": .*?/web-app/s/notion"\s*\}`).FindString(text)
		return strings.Replace(text, entry, entry+`, "notion": {"command": "my-notion"}`, 1)
	}
	twiceFolder := func(text string) string {
		part := regexp.MustCompile(`(?s)"[^"]*web-app": \{.*?\n    \}`).FindString(text)
		name, _, _ := strings.Cut(part, ":")
		return strings.Replace(text, part, elsewhere.Replace(part)+",\n    "+name+`: {"mcpServers": {"own": {"command": "own-mcp"}}}`, 1)
	}
	for _, c := range []struct {
		name, file string
		change     func(string) string
		link       string // moved into sync and replaced by a link
		settings   bool   // of Claude Code, for a repository that shares its .mcp.json
		tracked    bool   // since the connect
	}{
		{"a file of the repository", "web-app/.mcp.json", elsewhere.Replace, "", false, false},
		{"a file that Git tracks by now", "web-app/.mcp.json", onlyNotion, "", false, true},
		{"a file with a comment", "web-app/.mcp.json", func(text string) string { return "// note\n" + onlyNotion(text) }, "", false, false},
		{"a file behind a link", "web-app/.mcp.json", elsewhere.Replace, "web-app/.mcp.json", false, false},
		{"a folder behind a link", "web-app/.codex/config.toml", elsewhere.Replace, "web-app/.codex", false, false},
		{"the settings of Claude Code", ".claude.json", elsewhere.Replace, "", true, false},
		{"a server that is twice in the settings", ".claude.json", twice, "", true, false},
		{"a folder that is twice in the settings", ".claude.json", twiceFolder, "", true, false},
	} {
		for _, way := range []string{"disconnect", "restore"} {
			t.Run(c.name+", "+way, func(t *testing.T) {
				s := newSandbox(t)
				s.save(catalog("notion"))
				web, api := s.newRepo("web-app"), s.newRepo("api-server")
				var ids []string
				for _, repo := range []string{web, api} {
					if c.settings {
						s.write(filepath.Join(repo, ".gitignore"), "!.mcp.json\n")
					}
					ids = append(ids, s.connect(repo, with("notion"), func(o *AdoptOptions) { o.ClaudeLocalFallback = c.settings }).BackupID)
				}
				if c.link != "" {
					s.must(os.Mkdir(s.at("sync"), 0o700))
					target := s.at("sync/theirs" + filepath.Ext(c.link))
					s.must(os.Rename(s.at(c.link), target))
					s.must(os.Symlink(target, s.at(c.link)))
				}
				file, err := filepath.EvalSymlinks(s.at(c.file))
				s.must(err)
				s.write(file, c.change(s.read(file)))
				if c.tracked {
					s.git(web, "add", "-f", ".mcp.json")
				}
				token, err := manifest.ReadLocalToken(s.state, "")
				s.must(err)
				line := func() string { // in the settings, web-app comes first
					before, _, _ := strings.Cut(s.read(file), token)
					return fmt.Sprintf("line %d still has the access token of MCPScope", 1+strings.Count(before, "\n"))
				}
				if way == "disconnect" {
					rep := s.disconnect("web-app", true)
					if rep.Cleaned || len(rep.Left) == 0 || rep.Left[0].Path != file || !strings.Contains(rep.Left[0].Reason, line()) {
						t.Errorf("%q: %+v\n%s", line(), rep, s.read(file))
					}
					if rep := s.disconnect("api-server", true); len(rep.Left) > 0 || !rep.Cleaned {
						t.Errorf("the token of another repository: %+v", rep)
					}
					return
				}
				rep := s.restore(ids[0])
				if text := strings.Join(rep.Skipped, "\n"); !strings.Contains(text, line()) || strings.Count(text, "still") != 1 || c.link != "" && len(rep.Skipped) != 1 {
					t.Errorf("%q: %q\n%s", line(), rep.Skipped, s.read(file))
				}
			})
		}
	}
}

// A changed entry that still leads to MCPScope goes away with a disconnect. After that, only the backup has the change.
func TestDisconnectNamesAChangeThatGoesAway(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion"))
	s.edit("web-app/.mcp.json", `"notion": {`, `"notion": {"timeout": 90,`)
	rep := s.disconnect("web-app", true)
	want := []string{"~/web-app/.mcp.json: somebody changed the entry notion after MCPScope wrote it. Only the backup has that now."}
	if !rep.Cleaned || !slices.Equal(rep.Notes, want) {
		t.Errorf("got  %q\nwant %q", rep.Notes, want)
	}
	s.restore(rep.BackupID)
	if text := s.read(filepath.Join(web, ".mcp.json")); !strings.Contains(text, `"timeout": 90`) {
		t.Errorf("the change did not come back: %s", text)
	}
}

// The entry of a server that the agent starts itself is a plain command, without an address of MCPScope. When
// such an entry had to stay, the answer said "cleaned" too.
func TestDisconnectNamesACommandThatStays(t *testing.T) {
	s := newSandbox(t)
	web, m, off := s.newRepo("web-app"), withDirect(), false
	m.Repos["web-app"] = manifest.RepoConfig{Path: web, Vendors: []string{"claude"}, Gateway: &off, Servers: map[string]manifest.ServerToggle{"postgres-local": {Enabled: true}}}
	s.save(m)
	s.update()
	s.git(web, "add", "-f", ".mcp.json")
	rep := s.disconnect("web-app", true)
	if rep.Cleaned || len(rep.Left) != 1 || !strings.Contains(rep.Left[0].Reason, "Git tracks this file") {
		t.Errorf("%+v", rep)
	}
}

// The files of a repository can stay after a disconnect, with the access token in them. All worktrees
// share the lines that hide such files from Git, so cleaning one folder uncovered those of another.
func TestFilesThatStayAreHiddenFromGit(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	login := s.worktree(web, "web-app-login")
	s.connect(web, with("notion"))
	s.connect(login, func(o *AdoptOptions) { o.Confirm = []string{"worktree"} })
	s.disconnect("web-app", false)
	if rep := s.disconnect("web-app-login", true); !rep.Cleaned {
		t.Errorf("%+v", rep)
	}
	s.hidden("after the disconnect", web, login)

	s.connect(web)
	if rep := s.disconnect("web-app", true); !rep.Cleaned {
		t.Errorf("%+v", rep)
	}
	if text := s.read(filepath.Join(web, ".git", "info", "exclude")); strings.Contains(text, "mcp") {
		t.Errorf("nothing needs these lines any more: %s", text)
	}
}

// MCPScope does not change the files of a worktree that is connected read only. They can lead to its
// main repository, and the answer said "cleaned" although they still did.
func TestDisconnectNamesTheFilesOfAReadOnlyWorktree(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	login := s.worktree(web, "web-app-login")
	s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"claude", "agy"} })
	s.connect(login, func(o *AdoptOptions) { o.ShadowOnly, o.Confirm = true, []string{"worktree", "untrack"} })
	files := s.tree(login)
	s.connect(web, func(o *AdoptOptions) { o.Vendors = []string{"claude"} })

	rep := s.disconnect("web-app", true)
	if rep.Cleaned || len(rep.Left) != 2 {
		t.Fatalf("%+v", rep)
	}
	for _, left := range rep.Left {
		if !strings.HasPrefix(left.Path, login) || !strings.Contains(left.Reason, "connected as web-app-login") || left.Repair != "mcpscope remove-repo web-app-login --clean" {
			t.Errorf("%+v", left)
		}
	}
	s.same("the worktree", s.tree(login), files)
	s.hidden("after the disconnect", web, login)
	if rep := s.disconnect("web-app-login", true); !rep.Cleaned || len(rep.Left) != 0 {
		t.Errorf("the repair does not work: %+v", rep)
	}
	for path, text := range s.tree(login) {
		if strings.Contains(text, "127.0.0.1") {
			t.Errorf("an entry of MCPScope is left in %s", path)
		}
	}
}

// Another folder can have the name by the time that a disconnect is taken back.
func TestARestoredRepositoryGetsAFreeName(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	first, second := s.newRepo("one/web-app"), s.newRepo("two/web-app")
	s.connect(first, with("notion"))
	id := s.disconnect("web-app", true).BackupID
	s.connect(second, with("notion"))
	was := s.settings().Repos["web-app"]

	s.says(s.restore(id), "~/one/web-app is called web-app-2 now", "~/two/web-app has the name web-app")
	repos := s.settings().Repos
	if !reflect.DeepEqual(repos["web-app"], was) || repos["web-app-2"].Path != manifest.ContractHome(first) {
		t.Errorf("connected: %+v", repos)
	}
	if text := s.read(filepath.Join(first, ".mcp.json")); !strings.Contains(text, "/web-app-2/") {
		t.Errorf("the file leads to the other folder: %s", text)
	}
	if rep := s.disconnect("web-app-2", true); !rep.Cleaned {
		t.Errorf("%+v", rep)
	}
}

// The main repository of a worktree cannot always take it over: the worktree can have a server of its owner
// with the same name. Then its agents get nothing, and no report said so.
func TestAWorktreeThatItsMainRepositoryCannotServe(t *testing.T) {
	alone := func(o *AdoptOptions) { o.Confirm = []string{"worktree"} }
	prepare := func(t *testing.T) (s *sandbox, login, id string) {
		s = newSandbox(t)
		s.save(catalog("notion", "linear"))
		web := s.newRepo("web-app")
		login = s.worktree(web, "web-app-login")
		s.write(filepath.Join(login, ".mcp.json"), `{"mcpServers": {`+notionEntry+`}}`)
		id = s.connect(login, alone, takeover, with("notion")).BackupID
		s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}} // a note`) // its own trouble is no news
		s.connect(web, with("notion", "linear"), func(o *AdoptOptions) { o.Vendors = []string{"codex"} })
		m := s.settings()
		repo := m.Repos["web-app"]
		repo.Vendors = renderer.Agents
		m.Repos["web-app"] = repo
		s.save(m)
		return s, login, id
	}
	t.Run("restore", func(t *testing.T) {
		s, _, id := prepare(t)
		want := "~/web-app-login/.mcp.json does not have the servers of web-app, because it already has the entry notion, and MCPScope did not write it. Repair it with: mcpscope adopt ~/web-app --takeover-foreign"
		if rep := s.restore(id); !slices.Equal(rep.Skipped, []string{want}) {
			t.Errorf("%q", rep.Skipped)
		}
	})
	t.Run("disconnect", func(t *testing.T) {
		s, login, _ := prepare(t)
		s.edit("web-app-login/.mcp.json", `"mcpServers": {`, `"mcpServers": {`+linearEntry+`, `)
		rep := s.disconnect("web-app-login", true)
		if len(rep.BlockedFiles) != 1 || rep.BlockedFiles[0].Path != filepath.Join(login, ".mcp.json") || !strings.Contains(rep.BlockedFiles[0].Reason, "linear") || rep.WorktreeOf != "web-app" {
			t.Errorf("%+v", rep)
		}
		if s.restore(rep.BackupID); s.disconnect("web-app", true).BlockedFiles == nil {
			t.Error("a list is null")
		}
	})
}

// A worktree that was connected on its own belongs to its main repository again. Without that, its
// agents had no servers until the next start of the service.
func TestAWorktreeGoesBackToItsMainRepository(t *testing.T) {
	alone := func(o *AdoptOptions) { o.Confirm = []string{"worktree"} }
	belongs := func(s *sandbox, worktree string) {
		s.Helper()
		if text := s.read(filepath.Join(worktree, ".mcp.json")); !strings.Contains(text, "/mcp/r/web-app/s/linear") || strings.Contains(text, "/mcp/r/web-app-login/") {
			s.Errorf("the worktree does not belong to the main repository: %s", text)
		}
	}
	t.Run("disconnect", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion", "linear"))
		web := s.newRepo("web-app")
		login := s.worktree(web, "web-app-login")
		s.connect(web, with("linear"))
		covered := s.tree(web, login)
		s.connect(login, with("notion"), alone)
		own := s.tree(login)
		for _, clean := range []bool{true, false} {
			rep := s.disconnect("web-app-login", clean)
			if rep.WorktreeOf != "web-app" || rep.Cleaned != clean {
				t.Errorf("%+v", rep)
			}
			belongs(s, login)
			if clean { // else the entries change in place, and their order differs
				s.same("after the disconnect", s.tree(web, login), covered)
			}
			s.restore(rep.BackupID)
			s.same("the worktree on its own again", s.tree(login), own)
		}
	})
	t.Run("with fewer agents", func(t *testing.T) { // the files of the others led to a name that was gone
		s := newSandbox(t)
		s.save(catalog("notion", "linear"))
		web := s.newRepo("web-app")
		login := s.worktree(web, "web-app-login")
		codex := filepath.Join(login, ".codex", "config.toml")
		s.connect(web, with("linear"), func(o *AdoptOptions) { o.Vendors = []string{"claude"} })
		covered := s.tree(web, login)
		s.write(codex, "model = \"gpt-5\"\n")
		s.connect(login, with("notion"), alone, func(o *AdoptOptions) { o.Vendors = []string{"claude", "codex", "agy"} })
		s.write(codex, strings.Replace(s.read(codex), "url = ", "startup_timeout_sec = 90\nurl = ", 1))
		own := s.tree(web, login)

		rep := s.disconnect("web-app-login", false)
		belongs(s, login)
		if text := s.read(codex); text != "model = \"gpt-5\"\n" {
			t.Errorf("Codex still has servers of MCPScope: %s", text)
		}
		s.must(os.RemoveAll(filepath.Dir(codex)))
		s.same("after the disconnect", s.tree(web, login), covered)
		if rep.WorktreeOf != "web-app" || rep.Cleaned || rep.Clean != nil || len(rep.Left) > 0 || len(rep.Notes) != 2 ||
			!strings.HasPrefix(rep.Notes[0], "The entries of MCPScope went out of ~/web-app-login/.agents/plugins/mcpscope-repo/mcp_config.json, ") ||
			!strings.HasSuffix(rep.Notes[0], " and ~/web-app-login/.codex/config.toml, because web-app has no servers for Antigravity and Codex.") ||
			!strings.HasPrefix(rep.Notes[1], "~/web-app-login/.codex/config.toml: somebody changed ") || !strings.HasSuffix(rep.Notes[1], ". Only the backup has that now.") {
			t.Errorf("%+v", rep)
		}
		s.write(codex, "model = \"gpt-5\"\n")
		s.restore(rep.BackupID)
		s.same("the worktree on its own again", s.tree(web, login), own)
	})
	t.Run("with a local server", func(t *testing.T) { // its entry is a plain command and names no repository
		s := newSandbox(t)
		m := catalog("linear")
		m.Servers["playwright"] = manifest.ServerConfig{Transport: "stdio", Command: "playwright-mcp", StdioMode: "direct"}
		s.save(m)
		web := s.newRepo("web-app")
		login := s.worktree(web, "web-app-login")
		s.connect(login, with("linear", "playwright"), alone)
		s.connect(web, with("linear", "playwright"))
		s.disconnect("web-app-login", false)
		belongs(s, login)
		m = s.settings()
		m.Repos["web-app"].Servers["playwright"] = manifest.ServerToggle{Enabled: false}
		s.save(m)
		s.update()
		for path, text := range s.tree(login) {
			off := strings.Contains(text, "enabled = false\ncommand = \"playwright-mcp\"") // Codex keeps its table
			if strings.Contains(text, "playwright-mcp") && !off {
				t.Errorf("a server that is off stays in %s: %s", path, text)
			}
		}
	})
	t.Run("restore", func(t *testing.T) {
		s := newSandbox(t)
		s.save(catalog("notion", "linear"))
		web := s.newRepo("web-app")
		login := s.worktree(web, "web-app-login")
		id := s.connect(login, with("notion"), alone).BackupID
		own := s.tree(login)
		s.connect(web, with("linear"))
		undo := s.restore(id).UndoBackupID
		belongs(s, login)
		s.restore(undo)
		s.same("the worktree on its own again", s.tree(login), own)
	})
}

// With its own entry go the entries of the worktree, and what Codex saved below them. The main repository wrote its own
// ones in their place after the change had ended, so no backup had the answers. It also wrote into the other worktrees.
func TestTheUndoKnowsWhatTheMainRepositoryWrote(t *testing.T) {
	prepare := func(t *testing.T) (s *sandbox, login, codex, id string) {
		s = newSandbox(t)
		s.save(catalog("notion", "linear"))
		web := s.newRepo("web-app")
		login, docs := s.worktree(web, "web-app-login"), s.worktree(web, "web-app-docs")
		id = s.connect(login, with("notion"), func(o *AdoptOptions) { o.Confirm, o.Vendors = []string{"worktree"}, []string{"claude", "codex"} }).BackupID
		s.connect(web, with("linear"))
		s.must(os.Remove(filepath.Join(docs, ".mcp.json")))
		return s, login, filepath.Join(login, ".codex", "config.toml"), id
	}
	after := func(s *sandbox, login, id string) {
		s.Helper()
		if text := s.read(filepath.Join(login, ".mcp.json")); !strings.Contains(text, "/mcp/r/web-app/s/linear") {
			s.Fatalf("the worktree does not belong to the main repository: %s", text)
		}
		if text := s.read(s.at("web-app-docs/.mcp.json")); text != "" {
			s.Errorf("another worktree got a file: %s", text)
		}
		rec := s.backup(id)
		for _, agent := range renderer.Agents {
			path := renderer.ConfigFile(login, agent)
			if item := rec.at(path); item == nil || item.AfterSHA256 != digest([]byte(s.read(path))) {
				s.Errorf("the backup does not say what the change left in %s: %+v", path, item)
			}
		}
	}
	for _, clean := range []bool{false, true} {
		t.Run(map[bool]string{false: "disconnect", true: "disconnect with cleaning"}[clean], func(t *testing.T) {
			s, login, codex, _ := prepare(t)
			s.write(codex, s.read(codex)+"\n[mcp_servers.notion.tools.search]\napproval_mode = \"approve\"\n")
			before := s.files()
			rep := s.disconnect("web-app-login", clean)
			after(s, login, rep.BackupID)
			without := s.files()

			back := s.takeBack(rep.BackupID)
			s.same("after the undo", s.files(), before)
			again := s.takeBack(back.UndoBackupID)
			s.same("after the undo of the undo", s.files(), without)
			lost := "~/web-app-login/.codex/config.toml: somebody changed the entry notion after MCPScope wrote it. Only the backup " + again.UndoBackupID + " has that now."
			if len(back.Skipped) > 0 || !slices.Equal(again.Skipped, []string{lost}) {
				t.Errorf("%q, %q", back.Skipped, again.Skipped)
			}
		})
	}
	t.Run("restore", func(t *testing.T) {
		s, login, codex, id := prepare(t)
		s.write(codex, s.read(codex)+"\n[mcp_servers.notion.tools.search]\napproval_mode = \"approve\"\n")
		before := s.files()
		undo := s.takeBack(id).UndoBackupID
		after(s, login, undo)
		if back := s.takeBack(undo); len(back.Skipped) > 0 {
			t.Errorf("%q", back.Skipped)
		}
		s.same("after the undo", s.files(), before)
	})
}

// Git and the entry can name the same folder in two ways, because most disks of a Mac take upper and lower case for the
// same. The report said that the worktree belongs to its main repository, but the files still had the servers of the entry.
func TestAWorktreeWithTwoNamesGoesBackToItsMainRepository(t *testing.T) {
	for _, how := range []string{"disconnect", "disconnect with cleaning", "restore"} {
		t.Run(how, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion", "linear"))
			web := s.newRepo("web-app")
			login := s.worktree(web, "web-app-login")
			typed := filepath.Join(filepath.Dir(login), strings.ToUpper(filepath.Base(login)))
			if _, err := os.Stat(typed); err != nil {
				t.Skip("this disk tells upper and lower case apart")
			}
			id := s.connect(typed, with("notion"), func(o *AdoptOptions) { o.Slug, o.Confirm = "login", []string{"worktree"} }).BackupID
			s.connect(web, with("linear"))
			before := s.files()
			if how == "restore" {
				id = s.takeBack(id).UndoBackupID
			} else {
				id = s.disconnect("login", how != "disconnect").BackupID
			}
			for _, agent := range renderer.Agents {
				if text := s.read(renderer.ConfigFile(login, agent)); strings.Contains(text, "/mcp/r/login/") || !strings.Contains(text, "/mcp/r/web-app/") {
					t.Errorf("%s does not get the servers of the main repository: %s", agent, text)
				}
			}
			without := s.files()
			back := s.takeBack(id)
			s.same("after the undo", s.files(), before)
			again := s.takeBack(back.UndoBackupID)
			s.same("after the undo of the undo", s.files(), without)
			if len(back.Skipped)+len(again.Skipped) > 0 {
				t.Errorf("%q, %q", back.Skipped, again.Skipped)
			}
		})
	}
}

// What the main repository remembers can be damaged. That is no reason to keep a worktree connected.
func TestAWorktreeLeavesAMainRepositoryWithADamagedRecord(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web := s.newRepo("web-app")
	login := s.worktree(web, "web-app-login")
	s.connect(login, with("notion"), func(o *AdoptOptions) { o.Confirm = []string{"worktree"} })
	s.connect(web, with("linear"))
	record := filepath.Join(manifest.ReceiptsDir(s.state), "web-app.json")
	s.write(record, "{")
	files := s.tree(login)
	rep := s.disconnect("web-app-login", false)
	if len(s.settings().Repos) != 1 || rep.WorktreeOf != "web-app" || len(rep.BlockedFiles) != 1 || !strings.Contains(rep.BlockedFiles[0].Reason, "cannot read its record") {
		t.Errorf("%+v, connected are %v", rep, s.settings().Repos)
	}
	if s.same("the worktree", s.tree(login), files); s.read(record) != "{" {
		t.Error("the record changed")
	}
}

// While a worktree is connected read only, its files stay as its main folder left them. So what that one remembers is still
// right when the worktree belongs to it again. Nothing else tells which files the owner made.
func TestAReadOnlyWorktreeGoesBackToItsMainRepository(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	login := s.worktree(web, "web-app-login")
	s.write(filepath.Join(login, ".mcp.json"), `{"mcpServers": {}}`)
	before := s.tree(web, login)
	s.connect(web, with("notion"))
	s.connect(login, func(o *AdoptOptions) { o.ShadowOnly, o.Confirm = true, []string{"worktree", "untrack"} })
	if rep := s.disconnect("web-app-login", false); rep.WorktreeOf != "web-app" {
		t.Fatalf("%+v", rep)
	}
	if rep := s.disconnect("web-app", true); !rep.Cleaned {
		t.Errorf("%+v", rep.Left)
	}
	s.same("after both disconnects", s.tree(web, login), before)
}

// A folder can be gone, or lie on a disk that is not there.
func TestDisconnectWithoutTheFolder(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+notionEntry+`}}`)
	s.git(web, "add", ".mcp.json")
	claude := filepath.Join(s.home, ".claude.json")
	s.write(claude, `{"numStartups": 1}`)
	s.connect(web, takeover, func(o *AdoptOptions) { o.ClaudeLocalFallback = true })
	if text := s.read(claude); !strings.Contains(text, "127.0.0.1") {
		t.Fatalf("no entry for the folder: %s", text)
	}
	s.must(os.Rename(web, web+"-old"))
	rep := s.disconnect("web-app", true)
	if text := s.read(claude); strings.Contains(text, "127.0.0.1") || !strings.Contains(text, `"numStartups": 1`) {
		t.Errorf("%+v\n%s", rep, text)
	}
	if !slices.Equal(sortedKeys(s.settings().Repos), nil) {
		t.Error("the repository is still connected")
	}
	// The other files moved along, and they still have the entries.
	if rep.Cleaned || len(rep.Left) != 1 || rep.Left[0].Path != web || rep.Left[0].Agent != "" || !strings.Contains(rep.Left[0].Reason, "is gone") {
		t.Errorf("%+v", rep)
	}
}

// The lines that hide the files of a worktree from Git are in its main folder. They have to stay
// when nobody can take the access token out of these files.
func TestDisconnectKeepsTheFilesOfAGoneWorktreeHidden(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	login := s.worktree(web, "web-app-login")
	s.connect(login, with("notion"), func(o *AdoptOptions) { o.Confirm = []string{"worktree"} })
	exclude := s.read(filepath.Join(web, ".git", "info", "exclude"))
	s.must(os.Rename(login, login+"-old"))
	before := s.tree(s.home)
	rep := s.disconnect("web-app-login", true)
	if got := s.read(filepath.Join(web, ".git", "info", "exclude")); got != exclude || !strings.Contains(got, "/.mcp.json") {
		t.Errorf("Git sees the files again when the folder comes back: %s", got)
	}
	if rep.Cleaned || len(rep.Left) != 1 {
		t.Errorf("%+v", rep)
	}
	s.restore(rep.BackupID)
	s.same("after the undo", s.tree(s.home), before)
}

// Version 0.3 put files where links of the owner were, and it told nobody. A disconnect says it, once.
func TestDisconnectNamesALinkThatVersion03Replaced(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web, shared, old := s.newRepo("web-app"), s.at("shared.json"), s.at(".mcpscope/rendered/web-app/opencode.json")
	s.write(shared, `{"mcpServers": {`+postgresEntry+`}}`)
	s.write(old, `{}`)
	s.must(os.Symlink(shared, filepath.Join(web, ".mcp.json")))
	id := s.connect(web, with("notion"), takeover).BackupID
	s.asVersion03(id)
	s.editBackup(id, func(_ map[string]any, items []map[string]any) { // and this one led to a file of version 0.2
		for _, item := range items {
			if strings.HasSuffix(item["original_path"].(string), "opencode.json") {
				item["entry_type"], item["symlink_target"] = "symlink", old
			}
		}
	})
	s.forgetInReceipts("link")

	rep := s.disconnect("web-app", true)
	if len(rep.Left) != 1 || rep.Cleaned || rep.Left[0].Path != filepath.Join(web, ".mcp.json") || !strings.Contains(rep.Left[0].Reason, "MCPScope replaced a link to ~/shared.json here") {
		t.Errorf("the first disconnect: %+v", rep)
	}
	s.connect(web, with("notion"))
	if rep = s.disconnect("web-app", true); len(rep.Left) != 0 || !rep.Cleaned {
		t.Errorf("the second one: %+v", rep)
	}
}

// Without the permission to read a file there is no backup of it. The error of the system named neither
// the reason nor a repair, and it did not say that nothing had changed.
func TestDisconnectNamesAFileThatItCannotSave(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read everything")
	}
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion"))
	before, file := s.tree(s.home), filepath.Join(web, ".codex", "config.toml")
	s.must(os.Chmod(file, 0))
	_, err := Disconnect(DisconnectOptions{ManifestPath: s.path, StateDir: s.state, Slug: "web-app", Clean: true})
	s.must(os.Chmod(file, 0o600))
	s.mentions(err, "nothing was changed, because MCPScope may not read ~/web-app/.codex/config.toml for the backup. Repair it with: chmod u+rw ~/web-app/.codex/config.toml")
	s.same("after the refusal", s.tree(s.home), before)
}

func TestDisconnectOfAnUnknownRepository(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	if rep, err := Disconnect(DisconnectOptions{ManifestPath: s.path, StateDir: s.state, Slug: "docs-site"}); err == nil || rep != nil {
		t.Errorf("%+v", rep)
	}
	if list, _ := ListBackups(s.state); len(list) != 0 {
		t.Errorf("backups: %+v", list)
	}
}

// Disconnecting without --clean leaves the config files in place. When Git already sees or tracks one of them with
// the access token, the report has to say so, because after the disconnect doctor and render no longer look there.
func TestDisconnectWithoutCleanNamesExposedToken(t *testing.T) {
	for name, expose := range map[string]struct {
		setup func(s *sandbox, web string)
		want  string
	}{
		"tracked with git add -f": {
			func(s *sandbox, web string) { s.git(web, "add", "-f", ".mcp.json") },
			"rm --cached -f .mcp.json",
		},
		"shown by .gitignore": {
			func(s *sandbox, web string) { s.write(filepath.Join(web, ".gitignore"), "!.mcp.json\n") },
			"Git sees this file with the access token",
		},
		"missing exclude line": {
			func(s *sandbox, web string) { s.write(filepath.Join(web, ".git/info/exclude"), "# empty\n") },
			"no line in ~/web-app/.git/info/exclude hides it",
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			s.connect(web, with("notion"))
			expose.setup(s, web)
			rep := s.disconnect("web-app", false)
			if !slices.ContainsFunc(rep.Notes, func(n string) bool {
				return strings.Contains(n, "~/web-app/.mcp.json") && strings.Contains(n, "access token") && strings.Contains(n, expose.want)
			}) {
				t.Errorf("notes do not warn about exposed token: %q", rep.Notes)
			}
		})
	}
}

func TestCleanWorktreeReturnsServersForAgentsThatLeave(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"codex"} })
	tree := s.worktree(web, "mobile-app")
	file := filepath.Join(tree, ".mcp.json")
	const mine = `{"other":"keep","mcpServers":{"notion":{"command":"my-notion","timeout":18017}}}`
	s.write(file, mine)
	s.connect(tree, with("notion"), takeover, func(o *AdoptOptions) {
		o.Vendors, o.Confirm = []string{"claude"}, []string{"worktree"}
	})
	if strings.Contains(s.read(file), "18017") {
		t.Fatal("the connection did not replace the entry")
	}
	rep := s.disconnect("mobile-app", true)
	if rep.WorktreeOf != "web-app" || !strings.Contains(strings.Join(rep.Notes, " "), "notion in ~/mobile-app/.mcp.json") {
		t.Errorf("no report of the original: %v", rep.Notes)
	}
	s.update()
	if !sameJSON(decodeJSON([]byte(s.read(file))), decodeJSON([]byte(mine))) {
		t.Error("the original Claude entry did not come back with its settings")
	}
}
