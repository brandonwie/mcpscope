package migrate

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

const (
	figmaEntry  = `"figma": {"command": "my-figma"}`
	figmaIsGone = "~/web-app: this server of yours is gone, because Git or somebody else replaced or deleted the file: figma in ~/web-app/.mcp.json."
)

// lostByGit connects a repository. Then Git replaces the file that has a server of the owner by one that it
// shares, without a question, because MCPScope hides the file from it.
func lostByGit(t *testing.T) (s *sandbox, web, file string) {
	t.Helper()
	s = newSandbox(t)
	s.save(catalog("notion"))
	web = s.newRepo("web-app")
	file = filepath.Join(web, ".mcp.json")
	s.git(web, "checkout", "-q", "-b", "theirs")
	s.write(file, `{"mcpServers": {"figma": {"command": "our-figma"}}}`)
	s.git(web, "add", ".mcp.json")
	s.git(web, "commit", "-q", "-m", "share it")
	s.git(web, "checkout", "-q", "-")
	s.write(file, `{"mcpServers": {`+figmaEntry+`}}`)
	s.connect(web, with("notion"))
	s.git(web, "checkout", "-q", "theirs")
	if text := s.read(file); !strings.Contains(text, "our-figma") {
		t.Fatal(text)
	}
	return s, web, file
}

// lostNow returns what doctor and audit say about servers that are gone.
func (s *sandbox) lostNow() (notes []string) {
	s.Helper()
	rep := &audit.Report{Repos: []audit.RepoAudit{{RepoPath: s.at("web-app")}, {RepoPath: s.at("api-server")}}}
	if gone := AddLost(rep, s.settings(), true); len(gone) != 0 {
		s.Errorf("these folders are there: %+v", gone)
	}
	for _, lost := range Lost(s.settings(), s.state) {
		notes = append(notes, lost.Note+" "+lost.Repair)
	}
	if len(rep.Conflicts) != len(notes) || len(rep.Repos[0].Conflicts) != len(notes) || rep.Summary.WarningCount != len(notes) {
		s.Errorf("the review has %+v, want %q", rep, notes)
	}
	return notes
}

func (s *sandbox) lostIn(id string) string {
	return figmaIsGone + " A backup has a copy: `mcpscope restore " + id + "` puts it back, or says where it is. To go on without it: `mcpscope backups delete " + id + " --confirm lost`."
}

// What Git took away was gone for good, and no command said a word.
func TestServersThatGitTook(t *testing.T) {
	s, web, file := lostByGit(t)
	theirs := s.read(file)
	if got := s.lostNow(); !slices.Equal(got, []string{figmaIsGone + " Put a copy into a backup with: mcpscope render --repo web-app"}) {
		t.Errorf("before a render: %q", got)
	}
	s.update()
	rec := s.last()
	s.update()
	if s.last().ID != rec.ID || rec.Kind != "lost" || rec.RepoPath != web || rec.RepoSlug != "web-app" || !rec.Finished() {
		t.Fatalf("%+v", rec)
	}
	if got := s.lostNow(); !slices.Equal(got, []string{s.lostIn(rec.ID)}) {
		t.Errorf("after a render: %q", got)
	}

	copied := s.at(".mcpscope/backups/" + rec.ID + "/servers/1-mcp.json")
	_, err := RestoreBackup(s.state, rec.ID)
	s.mentions(err, "nothing was restored. figma did not come back into ~/web-app/.mcp.json, because Git shares that file. The copy is in "+renderer.Tilde(copied)+".")
	if text := s.read(copied); !strings.Contains(text, "my-figma") || s.read(file) != theirs || len(s.lostNow()) != 1 {
		t.Errorf("the copy %s, the file %s", text, s.read(file))
	}

	s.git(web, "checkout", "-q", "-") // this branch has no such file, so MCPScope writes its own one
	s.update()
	before := s.work()
	back := func(id string) *RestoreReport {
		t.Helper()
		rep, err := RestoreBackup(s.state, id)
		s.must(err)
		if text := s.read(file); !strings.Contains(text, "my-figma") || !strings.Contains(text, "/mcp/r/web-app/") || len(rep.Skipped) != 0 || !slices.Equal(rep.RestoredItems, []string{file}) {
			t.Errorf("%+v: %s", rep, text)
		}
		if got := s.lostNow(); len(got) != 0 {
			t.Errorf("after the restore: %q", got)
		}
		s.hidden("after the restore", web)
		return rep
	}
	undo, text := back(rec.ID).UndoBackupID, s.read(file)
	s.edit("web-app/.mcp.json", "my-figma", "my-other-figma")
	if got := s.lostNow(); len(got) != 0 {
		t.Errorf("the owner changed it: %q", got)
	}
	s.write(file, text)
	undone, err := RestoreBackup(s.state, undo)
	s.must(err)
	s.same("after the undo", s.work(), before)
	if got := s.lostNow(); !slices.Equal(got, []string{s.lostIn(rec.ID)}) {
		t.Errorf("after the undo: %q", got)
	}
	back(undone.UndoBackupID)

	s.git(web, "checkout", "-q", "theirs") // and it can take the server again
	s.update()
	if got := s.lostNow(); !slices.Equal(got, []string{s.lostIn(rec.ID)}) { // that copy is the same
		t.Errorf("after the next time: %q", got)
	}
}

// After a restore, MCPScope knows the servers again, because Git can take them away once more.
func TestServersThatGitTakesAgain(t *testing.T) {
	s, web, _ := lostByGit(t)
	s.update()
	first := s.last().ID
	s.git(web, "checkout", "-q", "-")
	s.takeBack(first)
	s.git(web, "checkout", "-q", "theirs")
	s.update()
	if id, got := s.last().ID, s.lostNow(); id == first || !slices.Equal(got, []string{s.lostIn(id)}) {
		t.Errorf("%s after %s: %q", id, first, got)
	}
}

// With a worktree, Git deletes the files in it that nobody sees.
func TestServersOfAWorktreeThatIsGone(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	fix := s.worktree(web, "web-app-fix")
	file := filepath.Join(fix, ".codex", "config.toml")
	s.write(file, "# mine\n[mcp_servers.figma]\ncommand = \"my-figma\"\n")
	s.connect(web, with("notion"))
	s.git(web, "worktree", "remove", fix)
	s.update()
	id := s.last().ID
	_, err := RestoreBackup(s.state, id)
	s.mentions(err, "figma did not come back into ~/web-app-fix/.codex/config.toml, because its folder is gone.", "/servers/1-config.toml.")
	s.git(web, "worktree", "add", "-q", fix, "web-app-fix")
	s.update()
	if _, err := RestoreBackup(s.state, id); err != nil || !strings.Contains(s.read(file), "my-figma") || !strings.Contains(s.read(file), "/mcp/r/web-app/") {
		t.Errorf("%v: %s", err, s.read(file))
	}
}

// That is so for a worktree with an entry of its own too. MCPScope only said that its folder is gone.
func TestServersOfAConnectedWorktreeThatIsGone(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	fix := s.worktree(web, "web-app-fix")
	s.write(filepath.Join(fix, ".mcp.json"), `{"mcpServers": {`+figmaEntry+`}}`)
	s.connect(fix, with("notion"), func(o *AdoptOptions) { o.Confirm = []string{"worktree"} })
	s.git(web, "worktree", "remove", fix)
	const gone = "~/web-app-fix: this server of yours is gone, because Git or somebody else replaced or deleted the file: figma in ~/web-app-fix/.mcp.json."
	says := func(repair string) {
		t.Helper()
		if got := Lost(s.settings(), s.state); len(got) != 1 || got[0].RepoPath != fix || got[0].Note != gone || !strings.Contains(got[0].Repair, repair) {
			t.Errorf("%+v, want %s %s", got, gone, repair)
		}
	}
	says("mcpscope render --repo web-app-fix")
	s.update()
	rec := s.last()
	s.update()
	if s.last().ID != rec.ID || rec.Kind != "lost" || rec.RepoPath != fix {
		t.Errorf("%+v", rec)
	}
	says("mcpscope restore " + rec.ID)
}

// The main folder still remembers what it wrote into a worktree before that one had an entry of its own. By the time that
// the worktree belongs to it again, the owner can have taken a server out there. MCPScope said that Git did it. What Git
// takes away in the main folder at the same time still counts.
func TestServersThatTheOwnerTookOut(t *testing.T) {
	for what, clean := range map[string]bool{"disconnected with removal": true, "disconnected": false} {
		t.Run(what, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			login := s.worktree(web, "web-app-login")
			s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"claude", "agy"} })
			mcp, plugin := filepath.Join(login, ".mcp.json"), filepath.Join(login, ".agents")
			for _, file := range []string{filepath.Join(web, ".mcp.json"), mcp, filepath.Join(plugin, "plugins", "mcpscope-repo", "mcp_config.json")} {
				s.write(file, strings.Replace(s.read(file), `"mcpServers": {`, `"mcpServers": {`+figmaEntry+`,`, 1))
			}
			s.update()
			s.connect(login, with("notion"), func(o *AdoptOptions) { o.Vendors, o.Confirm = []string{"claude"}, []string{"worktree"} })

			doc, err := renderer.ParseJSON([]byte(s.read(mcp)))
			s.must(err)
			doc.Drop([]string{"mcpServers"}, "figma")
			s.write(mcp, string(doc.Bytes()))
			s.must(os.RemoveAll(plugin))
			s.update()
			s.must(os.Remove(filepath.Join(web, ".mcp.json")))
			if rep := s.disconnect("web-app-login", clean); rep.WorktreeOf != "web-app" {
				t.Fatalf("%+v", rep)
			}
			if got := s.lostNow(); len(got) != 1 || !strings.HasPrefix(got[0], figmaIsGone) {
				t.Errorf("%q, want %s", got, figmaIsGone)
			}
			for path, text := range s.tree(login) {
				if strings.Contains(text, "figma") || strings.Contains(text, "/mcp/r/") && !strings.Contains(text, "/mcp/r/web-app/") {
					t.Errorf("%s: %s", path, text)
				}
			}
		})
	}
}

// A disconnect said that nothing was left to say.
func TestADisconnectNamesLostServers(t *testing.T) {
	s, web, _ := lostByGit(t)
	rep := s.disconnect("web-app", true)
	id := s.backupIDs()
	want := FileNote{Path: web, Status: "lost", Reason: strings.TrimPrefix(strings.TrimSuffix(figmaIsGone, "."), "~/web-app: ") + ". A backup has a copy: `mcpscope restore " + id[0] + "` puts it back, or says where it is"}
	if rep.Cleaned || !slices.Equal(rep.Left, []FileNote{want}) {
		t.Errorf("%+v, want %+v", rep.Left, want)
	}
}

// A connect names them once, and so does its plan. That one makes no backup.
func TestAConnectNamesLostServers(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+figmaEntry+`}}`)
	s.connect(web, with("notion"))
	s.must(os.Remove(filepath.Join(web, ".mcp.json")))
	before := s.backupIDs()
	leaves := func(o *AdoptOptions) { o.Vendors = []string{"codex"} }
	plan := s.connect(web, leaves, dryRun)
	if !slices.Equal(plan.Notes, []string{figmaIsGone + " A copy would go into a backup."}) || len(plan.LeftFiles) != 0 || !slices.Equal(s.backupIDs(), before) {
		t.Errorf("the plan: %q %+v", plan.Notes, plan.LeftFiles)
	}
	rep := s.connect(web, leaves)
	if id := s.last().ID; !slices.Equal(rep.Notes, []string{figmaIsGone + " A backup has a copy: `mcpscope restore " + id + "` puts it back, or says where it is."}) || len(rep.LeftFiles) != 0 {
		t.Errorf("%q %+v", rep.Notes, rep.LeftFiles)
	}
}

// A server that leaves all repositories is no reason to touch one that never had it.
func TestARemovalNamesLostServers(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+figmaEntry+`}}`)
	s.connect(web, with("notion"))
	s.connect(s.newRepo("api-server"), with("linear"))
	s.must(os.Remove(filepath.Join(web, ".mcp.json")))
	before := s.tree(web)
	if rep := s.remove("linear"); len(rep.Skipped) != 0 {
		t.Errorf("%q", rep.Skipped)
	}
	s.same("without the server", s.tree(web), before)
	rep := s.remove("notion")
	if id := s.last().ID; !slices.Equal(rep.Skipped, []string{figmaIsGone + " A backup has a copy: `mcpscope restore " + id + "` puts it back, or says where it is."}) {
		t.Errorf("%q", rep.Skipped)
	}
}

// The restore of a connect brings a file back that is gone, and then nothing is lost. It leaves one that Git
// shares now, and says where the servers of the owner are.
func TestARestoreNamesLostServers(t *testing.T) {
	s, web, file := lostByGit(t)
	id := s.last().ID
	theirs := s.read(file)
	_, err := renderer.KeepLost(s.state, "api-server", s.at("api-server"), []renderer.LostFile{{Agent: "claude", Path: s.at("api-server/.mcp.json"), Servers: []string{"github"}, Text: []byte(`{"mcpServers": {"github": {"command": "my-github"}}}`)}})
	s.must(err) // that is about another repository
	rep := s.restore(id)
	var lost []string
	for _, rec := range func() []BackupRecord { list, _ := ListBackups(s.state); return list }() {
		if rec.Kind == "lost" && rec.RepoPath == web {
			lost = append(lost, s.lostIn(rec.ID))
		}
	}
	if len(lost) != 1 || len(rep.Skipped) != 2 ||
		!strings.HasPrefix(rep.Skipped[0], "~/web-app/.mcp.json stays as it is, because Git shares it now. The backup has a copy in ~/.mcpscope/backups/"+id+"/") ||
		rep.Skipped[1] != lost[0] || s.read(file) != theirs {
		t.Errorf("%q, want tracked-file copy note + %q", rep.Skipped, lost)
	}

	s = newSandbox(t)
	s.save(catalog("notion"))
	web = s.newRepo("web-app")
	file = filepath.Join(web, ".mcp.json")
	s.write(file, `{"mcpServers": {`+figmaEntry+`}}`)
	before := s.work()
	connect := s.connect(web, with("notion")).BackupID
	s.must(os.Remove(file))
	if rep := s.restore(connect); len(rep.Skipped) != 0 || len(s.lostNow()) != 0 {
		t.Errorf("%q, and lost are %q", rep.Skipped, s.lostNow())
	}
	s.same("after the restore", s.work(), before)
}

// The servers also come back when MCPScope has nothing to do with the folder any more. Then only they are in the file.
func TestLostServersWithoutAConnection(t *testing.T) {
	for agent, file := range map[string]struct{ path, text string }{
		"claude":   {".mcp.json", "{\n  \"mcpServers\": {\n    \"figma\": {\"command\": \"my-figma <a&b>\"}\n  }\n}\n"},
		"codex":    {".codex/config.toml", "[mcp_servers.figma]\ncommand = \"my-figma <a&b>\"\n"},
		"agy":      {".agents/plugins/mcpscope-repo/mcp_config.json", "{\n  \"mcpServers\": {\n    \"figma\": {\"command\": \"my-figma <a&b>\"}\n  }\n}\n"},
		"opencode": {".opencode/opencode.json", "{\n  \"mcp\": {\n    \"servers\": {\n      \"figma\": {\"type\": \"local\", \"command\": [\"my-figma <a&b>\"]}\n    }\n  }\n}\n"},
	} {
		t.Run(agent, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			path := filepath.Join(web, file.path)
			s.write(path, file.text)
			s.connect(web, with("notion"))
			s.must(os.Remove(path))
			s.disconnect("web-app", true)
			id := s.last().ID
			s.must(os.RemoveAll(filepath.Join(web, ".git"))) // it does not have to be in Git either
			before := s.tree(web)
			rep, err := RestoreBackup(s.state, id)
			s.must(err)
			plain := strings.NewReplacer(" ", "", "\n", "").Replace // the layout is MCPScope's
			if got := s.read(path); plain(got) != plain(file.text) || len(rep.Skipped) != 0 {
				t.Errorf("%q, want %q: %q", got, file.text, rep.Skipped)
			}
			rep, err = RestoreBackup(s.state, rep.UndoBackupID)
			s.must(err)
			s.same("after the undo", s.tree(web), before)
			if !slices.Equal(rep.RemovedPaths, []string{path}) {
				t.Errorf("after the undo: %+v", rep)
			}
		})
	}
}

// What is in the way stays, and so does everything else after an error.
func TestLostServersThatCannotComeBack(t *testing.T) {
	s, web, file := lostByGit(t)
	s.update()
	id := s.last().ID
	s.git(web, "checkout", "-q", "-")
	s.write(s.at("dotfiles/mcp.json"), "{}")
	s.must(os.Symlink(s.at("dotfiles/mcp.json"), file))
	_, err := RestoreBackup(s.state, id)
	s.mentions(err, "because there is something else in its place.")
	s.must(os.Remove(file))
	s.write(file, `{"mcpServers": `)
	_, err = RestoreBackup(s.state, id)
	s.mentions(err, "the restore failed: ~/web-app/.mcp.json: ")
	copied := s.at(".mcpscope/backups/" + id + "/servers/1-mcp.json")
	s.write(copied, strings.Replace(s.read(copied), "my-figma", "a-figma", 1))
	s.write(file, "{}")
	if _, err = RestoreBackup(s.state, id); err == nil || s.read(file) != "{}" || s.read(s.at("dotfiles/mcp.json")) != "{}" {
		t.Errorf("%v: %s", err, s.read(file))
	}
	if left := s.last().ID; left != id {
		t.Errorf("a restore that did nothing left the backup %s", left)
	}
}

// Somebody can stop a command right after it made the backup. The next one uses the same.
func TestLostServersGetOneBackup(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	keep := func(text string) string {
		t.Helper()
		id, err := renderer.KeepLost(s.state, "web-app", s.at("web-app"), []renderer.LostFile{{Agent: "claude", Path: s.at("web-app/.mcp.json"), Servers: []string{"figma"}, Text: []byte(text)}})
		s.must(err)
		return id
	}
	mine, other := `{"mcpServers": {`+figmaEntry+`}}`, `{"mcpServers": {"figma": {"command": "another"}}}`
	first := keep(mine)
	if second, third := keep(mine), keep(other); second != first || third == first || keep(mine) != first {
		t.Errorf("%s %s %s", first, second, third)
	}
	s.must(os.MkdirAll(s.at("web-app"), 0o755))
	if _, err := RestoreBackup(s.state, first); err != nil || !strings.Contains(s.read(s.at("web-app/.mcp.json")), "my-figma") {
		t.Errorf("%v", err)
	}
	if again := keep(mine); again == first {
		t.Error("a new loss has the backup of one that is over")
	}
}

// They belong to their repository, and not to the one that has the folder by now.
func TestLostServersOfAFolderThatIsAnotherRepository(t *testing.T) {
	for now, put := range anotherPlace {
		t.Run(now, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			fix := s.worktree(web, "web-app-fix")
			file := filepath.Join(fix, ".mcp.json")
			s.write(file, `{"mcpServers": {`+figmaEntry+`}}`)
			s.connect(web, with("notion"))
			s.git(web, "worktree", "remove", "--force", fix)
			s.update()
			id := s.last().ID
			says := put(s, fix)
			_, err := RestoreBackup(s.state, id)
			s.mentions(err, "nothing was restored. figma did not come back into ~/web-app-fix/.mcp.json, because ~/web-app-fix"+says+". The copy is in ~/.mcpscope/backups/"+id+"/servers/1-mcp.json.")
			if lost := Lost(s.settings(), s.state); s.read(file) != "" || len(lost) != 1 || !strings.Contains(lost[0].Repair, id) {
				t.Errorf("%s %+v", s.read(file), lost)
			}
		})
	}
}

// The main folder of a worktree can have another place by now. It is still the same repository.
func TestLostServersAfterTheMainFolderMoved(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	fix := s.worktree(web, "web-app-fix")
	file := filepath.Join(fix, ".mcp.json")
	s.write(file, `{"mcpServers": {`+figmaEntry+`}}`)
	s.connect(web, with("notion"))
	s.must(os.Remove(file))
	s.update()
	id := s.last().ID
	s.must(os.Rename(web, s.at("web-app-2")))
	s.git(s.at("web-app-2"), "worktree", "repair", fix)
	rep, err := RestoreBackup(s.state, id)
	if s.must(err); len(rep.Skipped) != 0 || !strings.Contains(s.read(file), "my-figma") {
		t.Errorf("%q: %s", rep.Skipped, s.read(file))
	}
}

// A restore can bring back a part of the lost servers. The others are still lost, and nobody said so any more.
func TestAPartOfTheLostServersComesBack(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	claude, codex := filepath.Join(web, ".mcp.json"), filepath.Join(web, ".codex", "config.toml")
	s.write(claude, `{"mcpServers": {`+figmaEntry+`}}`)
	s.write(codex, "[mcp_servers.playwright]\ncommand = \"playwright-mcp\"\n")
	s.connect(web, with("notion"))
	s.must(os.Remove(claude))
	s.must(os.Remove(codex))
	s.update()
	id := s.last().ID
	s.git(web, "add", "-f", ".codex/config.toml")
	back := func(skipped ...string) (undo string) {
		t.Helper()
		rep, err := RestoreBackup(s.state, id)
		s.must(err)
		if !slices.Equal(rep.Skipped, skipped) || !strings.Contains(s.read(claude), "my-figma") {
			t.Errorf("%q: %s", rep.Skipped, s.read(claude))
		}
		return rep.UndoBackupID
	}
	shared := "playwright did not come back into ~/web-app/.codex/config.toml, because Git shares that file. The copy is in ~/.mcpscope/backups/" + id + "/servers/1-config.toml."
	undo := back(shared)
	if lost := s.lostNow(); len(lost) != 1 || !strings.Contains(lost[0], "playwright in ~/web-app/.codex/config.toml. A backup has a copy: `mcpscope restore "+id) || strings.Contains(lost[0], "figma") || s.backup(id).RestoredAt != "" {
		t.Errorf("%q", lost)
	}
	if _, err := RestoreBackup(s.state, undo); err != nil || strings.Contains(s.read(claude), "my-figma") {
		t.Errorf("after the undo: %v %s", err, s.read(claude))
	}
	if lost := s.lostNow(); len(lost) != 1 || !strings.Contains(lost[0], "figma") || !strings.Contains(lost[0], "playwright") {
		t.Errorf("after the undo: %q", lost)
	}
	back(shared)
	s.git(web, "rm", "-q", "--cached", ".codex/config.toml")
	if back(); !strings.Contains(s.read(codex), "playwright-mcp") || len(s.lostNow()) != 0 || s.backup(id).RestoredAt == "" {
		t.Errorf("%q: %s", s.lostNow(), s.read(codex))
	}
}

// The first backup after an upgrade can come from the renderer before any command makes a change.
func TestLostServersInANewBackupFolder(t *testing.T) {
	s := newSandbox(t)
	web := s.newRepo("web-app")
	file := renderer.LostFile{Agent: "claude", Path: filepath.Join(web, ".mcp.json"), Text: []byte(`{"mcpServers": {` + figmaEntry + `}}`)}
	_, err := keepLost(s.state, "web-app", web, []renderer.LostFile{file})
	s.must(err)
	if got := s.read(filepath.Join(backupsRoot(s.state), ".gitignore")); got != "*\n" {
		t.Errorf("the first backup is not hidden from Git: %q", got)
	}
}

// ahead returns the backups that a disconnect made of servers that are still there.
func (s *sandbox) ahead() (list []BackupRecord) {
	s.Helper()
	all, err := ListBackups(s.state)
	s.must(err)
	return slices.DeleteFunc(all, func(rec BackupRecord) bool { return !rec.Ahead })
}

// A disconnect without a removal leaves the lines that hide the files from Git. After it no render looked at these
// files, so Git took the servers of the owner away and nobody said a word.
func TestADisconnectCopiesHiddenServers(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	fix := s.worktree(web, "web-app-fix")
	mcp, codex, fixed := filepath.Join(web, ".mcp.json"), filepath.Join(web, ".codex/config.toml"), filepath.Join(fix, ".mcp.json")
	opencode, agy := filepath.Join(web, ".opencode/opencode.json"), filepath.Join(web, ".agents/plugins/mcpscope-repo/mcp_config.json")
	s.write(mcp, `{"mcpServers": {`+figmaEntry+`}}`)
	s.write(codex, "[mcp_servers.github]\ncommand = \"gh-mcp\"\n")
	s.write(opencode, `{"mcp": {"linear": {"type": "local", "command": ["my-linear"]}}}`) // the older form
	s.write(agy, `{"mcpServers": {"sentry": {"command": "my-sentry"}}}`)
	s.connect(web, with("notion"))
	s.edit("web-app-fix/.mcp.json", `"mcpServers": {`, `"mcpServers": {`+postgresEntry+`,`) // and no render came after that
	rep := s.disconnect("web-app", false)
	ahead := s.ahead()
	if len(ahead) != 1 {
		t.Fatalf("%+v", ahead)
	}
	id := ahead[0].ID
	const all = "postgres-local in ~/web-app-fix/.mcp.json; sentry in ~/web-app/.agents/plugins/mcpscope-repo/mcp_config.json; github in ~/web-app/.codex/config.toml; figma in ~/web-app/.mcp.json; linear in ~/web-app/.opencode/opencode.json"
	want := "Git ignores these files, so a pull or a clean can still take your own servers away with them: " + all + ". A backup has a copy. When they are gone, bring them back with: mcpscope restore " + id
	if !slices.Equal(rep.Notes, []string{want}) {
		t.Errorf("%q, want %q", rep.Notes, want)
	}
	if got := s.lostNow(); len(got) != 0 {
		t.Errorf("nothing is gone: %q", got)
	}
	if _, err := RestoreBackup(s.state, id); err == nil || !strings.Contains(err.Error(), "your servers are all in their files") || s.backup(id).RestoredAt != "" {
		t.Errorf("a restore of what is there: %v", err)
	}
	s.edit("web-app/.mcp.json", figmaEntry, `"figma-2": {"command": "my-figma"}`)
	if got := s.lostNow(); len(got) != 0 {
		t.Errorf("the owner took it out himself: %q", got)
	}

	s.git(web, "clean", "-q", "-fdX")
	s.git(web, "worktree", "remove", fix)
	got := s.lostNow()
	if len(got) != 1 || !strings.Contains(got[0], all) || !strings.Contains(got[0], "`mcpscope restore "+id+"`") {
		t.Errorf("after Git: %q", got)
	}
	back := s.takeBack(id)
	for path, server := range map[string]string{mcp: "my-figma", codex: "gh-mcp", opencode: `"linear"`, agy: "my-sentry"} {
		if text := s.read(path); !strings.Contains(text, server) {
			t.Errorf("after the restore: %s has %q", path, text)
		}
	}
	if len(back.Skipped) != 1 || !strings.Contains(back.Skipped[0], "The copy is in ") || s.read(fixed) != "" {
		t.Errorf("the folder of one is gone: %q", back.Skipped)
	}
	s.git(web, "clean", "-q", "-fdX")
	if got := s.lostNow(); len(got) != 1 || !strings.Contains(got[0], "figma in ~/web-app/.mcp.json") {
		t.Errorf("Git took it a second time: %q", got)
	}
}

// Git can also have taken them before the disconnect, and no render found that yet.
func TestADisconnectThatLeavesTheFilesNamesLostServers(t *testing.T) {
	s, _, _ := lostByGit(t)
	rep := s.disconnect("web-app", false)
	list, err := ListBackups(s.state)
	s.must(err)
	i := slices.IndexFunc(list, func(rec BackupRecord) bool { return rec.Kind == "lost" })
	if i < 0 || list[i].Ahead || !slices.Equal(rep.Notes, []string{figmaIsGone + " A backup has a copy: `mcpscope restore " + list[i].ID + "` puts it back, or says where it is."}) {
		t.Fatalf("%q\n%+v", rep.Notes, list)
	}
	if got := s.lostNow(); !slices.Equal(got, []string{s.lostIn(list[i].ID)}) {
		t.Errorf("%q", got)
	}
}

// Nothing of the copy counts any more as soon as the folder is connected again. The next disconnect knows it better.
func TestACopyOfHiddenServersOnlyCountsForTheLastDisconnect(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	file := filepath.Join(web, ".mcp.json")
	s.write(file, `{"mcpServers": {`+figmaEntry+`, `+postgresEntry+`}}`)
	s.connect(web, with("notion"))
	s.disconnect("web-app", false)
	s.connect(web, with("notion"))
	s.disconnect("web-app", false)
	if got := s.ahead(); len(got) != 1 {
		t.Errorf("two copies of the same servers: %+v", got)
	}
	s.connect(web, with("notion"))
	s.edit("web-app/.mcp.json", figmaEntry, `"sentry": {"command": "my-sentry"}`)
	s.update()
	if got := s.lostNow(); len(got) != 0 {
		t.Errorf("connected: %q", got)
	}
	s.disconnect("web-app", false)
	s.must(os.Remove(file))
	if got := s.lostNow(); len(got) != 1 || strings.Contains(got[0], "figma") || !strings.Contains(got[0], "sentry") {
		t.Errorf("%q", got)
	}
	s.must(os.RemoveAll(web))
	if got := s.lostNow(); len(got) != 0 {
		t.Errorf("the owner deleted the whole repository: %q", got)
	}
}

// A new repository got the servers of another one that had the same name, and that its owner had disconnected and deleted.
func TestLostServersOfAnotherRepositoryWithThisName(t *testing.T) {
	for _, version := range []string{"0.4", "0.3"} {
		t.Run(version, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			one := s.newRepo("one/web-app")
			s.write(filepath.Join(one, ".mcp.json"), `{"mcpServers": {`+figmaEntry+`}}`)
			if version == "0.4" {
				fix := s.worktree(one, "one/web-app-fix")
				s.write(filepath.Join(fix, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
			}
			s.connect(one, with("notion"))
			s.disconnect("web-app", false)
			if version == "0.3" {
				file := filepath.Join(manifest.ReceiptsDir(s.state), "web-app.json")
				s.write(file, regexp.MustCompile(`\s*"git": "[^"]*",`).ReplaceAllString(s.read(file), ""))
			}
			s.must(os.RemoveAll(s.at("one")))
			rep := s.connect(s.newRepo("two/web-app"), with("notion"))
			if rep.Slug != "web-app" {
				t.Fatalf("the name is %s", rep.Slug)
			}
			if got := about(rep.Notes, "gone"); len(got) != 0 {
				t.Errorf("%q", got)
			}
			if got := Lost(s.settings(), s.state); len(got) != 0 {
				t.Errorf("%+v", got)
			}
		})
	}
}

// The repository can have moved in the meantime. Then a worktree that is gone still is one of its own.
func TestLostServersOfAWorktreeAfterAMove(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	fix := s.worktree(web, "web-app-fix")
	s.write(filepath.Join(fix, ".mcp.json"), `{"mcpServers": {`+figmaEntry+`}}`)
	s.connect(web, with("notion"))
	s.git(web, "worktree", "remove", "--force", fix)
	s.must(os.Rename(web, s.at("docs-site")))
	m := s.settings()
	repo := m.Repos["web-app"]
	repo.Path = s.at("docs-site")
	m.Repos["web-app"] = repo
	s.save(m)
	if got := Lost(s.settings(), s.state); len(got) != 1 || !strings.Contains(got[0].Note, "figma in ~/web-app-fix/.mcp.json") {
		t.Errorf("%+v", got)
	}
}
