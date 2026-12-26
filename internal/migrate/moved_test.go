package migrate

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// configs are the config files of the agents in a repository, each with a server of its owner.
var configs = map[string]string{
	".mcp.json":               `{"mcpServers": {"playwright": {"command": "playwright-mcp"}}, "note": "mine"}`,
	".codex/config.toml":      "# mine\nmodel = \"o3\"\n\n[mcp_servers.playwright]\ncommand = \"playwright-mcp\"\n",
	".opencode/opencode.json": `{"theme": "dark", "mcp": {"servers": {"playwright": {"type": "local", "command": ["playwright-mcp"]}}}}`,
}

// moveAway does what somebody does who keeps his config files in one place: he adds a server to the file,
// moves the file or a folder above it to ~/dot, and puts a link there.
func (s *sandbox) moveAway(repo, rel, top string) (place string) {
	s.Helper()
	file, place := filepath.Join(repo, rel), filepath.Join(s.home, "dot", strings.TrimPrefix(filepath.Base(top), "."))
	if text := s.read(file); strings.HasSuffix(rel, ".toml") {
		s.write(file, text+"\n[mcp_servers.figma]\nurl = \"https://mcp.figma.com/mcp\"\n")
	} else {
		s.write(file, strings.Replace(text, `ervers": {`, `ervers": {"figma": {"command": "figma-mcp"},`, 1))
	}
	s.must(os.MkdirAll(filepath.Dir(place), 0o755))
	s.must(os.Rename(filepath.Join(repo, top), place))
	s.must(os.Symlink(place, filepath.Join(repo, top)))
	return place
}

// After a connect the owner moved a config file to another place and put a link there. A restore put the old
// file over that link, with no word about the servers that came later. And the file behind the link kept the
// entries of MCPScope with the access token, which nobody would ever have taken out.
func TestARestoreLeavesAFileThatIsALinkNow(t *testing.T) {
	const plugin = ".agents/plugins/mcpscope-repo"
	for _, tc := range []struct{ rel, top string }{
		{".mcp.json", ".mcp.json"},
		{".codex/config.toml", ".codex/config.toml"},
		{".codex/config.toml", ".codex"},
		{".opencode/opencode.json", ".opencode/opencode.json"},
		{".opencode/opencode.json", ".opencode"},
		{plugin + "/mcp_config.json", plugin},
		{plugin + "/mcp_config.json", ".agents"},
	} {
		for _, had := range []bool{true, false} {
			if had && configs[tc.rel] == "" {
				continue // nobody but MCPScope has a plugin with its name
			}
			t.Run(tc.top+map[bool]string{true: ", with a file before", false: ""}[had], func(t *testing.T) {
				s := newSandbox(t)
				s.save(withDirect())
				web := s.newRepo("web-app")
				if had {
					s.write(filepath.Join(web, tc.rel), configs[tc.rel])
				}
				id := s.connect(web, with("notion", "postgres-local")).BackupID
				place := s.moveAway(web, tc.rel, tc.top)
				before := s.files()

				rep := s.restore(id)
				if to, err := os.Readlink(filepath.Join(web, tc.top)); err != nil || to != place {
					t.Errorf("the link is gone: %v", err)
				}
				if text := s.read(filepath.Join(web, tc.rel)); !strings.Contains(text, "figma") || had && !strings.Contains(text, "playwright") {
					t.Errorf("the servers of the owner are gone: %s", text)
				}
				s.noEntries("after the restore")
				why := "~/web-app/" + tc.rel + map[bool]string{true: " did not come back, because ", false: " stays, because "}[had]
				switch {
				case tc.rel == tc.top:
					why += "it is a link to ~/dot/" + filepath.Base(place) + " now."
				case had:
					why += "~/web-app/" + tc.top + " is a link now."
				default:
					why += "it is behind a link now."
				}
				want := []string{why + " The entries of MCPScope are out of it."}
				if strings.HasPrefix(tc.rel, plugin) {
					want = append(want, "~/web-app/"+plugin+"/plugin.json: your own servers in mcp_config.json need it.")
				}
				if !slices.Equal(rep.Skipped, want) {
					t.Errorf("%q", rep.Skipped)
				}

				if rep := s.restore(rep.UndoBackupID); len(rep.Skipped) != 0 {
					t.Errorf("the undo: %q", rep.Skipped)
				}
				s.same("after the undo", s.files(), before)
				if rep := s.disconnect("web-app", true); rep.Cleaned != (len(want) == 1) {
					t.Errorf("%+v", rep.Left)
				}
				s.noEntries("after a disconnect with removal")
			})
		}
	}
}

// Where somebody else needs the file behind the link, the entries of MCPScope stay in it. The sentence about
// the file says so, because they have the access token.
func TestARestoreLeavesEntriesThatSomebodyNeeds(t *testing.T) {
	for name, tc := range map[string]struct {
		now    func(s *sandbox, web, place string)
		change func(s *sandbox, web string) (id string)
		repair string
	}{
		"another repository has a link to the same file": {now: func(s *sandbox, web, place string) {
			api := s.newRepo("api-server")
			s.connect(api, with("notion"))
			s.must(os.Remove(filepath.Join(api, ".mcp.json")))
			s.must(os.Symlink(place, filepath.Join(api, ".mcp.json")))
		}},
		"Git shares the file": {now: func(s *sandbox, web, place string) {
			s.git(filepath.Dir(place), "init", "-q")
			s.git(filepath.Dir(place), "add", filepath.Base(place))
		}},
		"it is read only": {now: func(s *sandbox, web, place string) {
			if os.Geteuid() == 0 {
				s.Skip("root may write everywhere")
			}
			s.must(os.Chmod(filepath.Dir(place), 0o500))
			s.Cleanup(func() { _ = os.Chmod(filepath.Dir(place), 0o700) })
		}},
		"the repository stays connected": {change: func(s *sandbox, web string) string {
			s.connect(web, with("notion"))
			return s.connect(web, with("notion", "postgres-local")).BackupID
		}, repair: " Repair it with: mcpscope adopt ~/web-app --takeover-foreign"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(withDirect())
			web := s.newRepo("web-app")
			s.write(filepath.Join(web, ".mcp.json"), configs[".mcp.json"])
			if tc.change == nil {
				tc.change = func(s *sandbox, web string) string { return s.connect(web, with("notion", "postgres-local")).BackupID }
			}
			id := tc.change(s, web)
			place := s.moveAway(web, ".mcp.json", ".mcp.json")
			if tc.now != nil {
				tc.now(s, web, place)
			}
			text, before := s.read(place), s.files()

			rep := s.restore(id)
			if got := s.read(place); got != text {
				t.Errorf("the file changed: %s", got)
			}
			want := "~/web-app/.mcp.json did not come back, because it is a link to ~/dot/mcp.json now. The entries of MCPScope are still in it." + tc.repair
			if len(rep.Skipped) != 1 || rep.Skipped[0] != want {
				t.Errorf("%q", rep.Skipped)
			}
			if rep := s.restore(rep.UndoBackupID); len(rep.Skipped) != 0 {
				t.Errorf("the undo: %q", rep.Skipped)
			}
			s.same("after the undo", s.files(), before)
		})
	}
}

// A link that the owner changed since then stays too, and so does a folder in the place of a file. One of them
// made the whole restore fail, and through the other one the restore wrote into the folder of somebody else.
func TestARestoreGoesAroundWhatIsInItsPlace(t *testing.T) {
	for now, tc := range map[string]struct {
		put    func(s *sandbox, path string)
		repair string
	}{
		"a link to ~/dot/other": {
			func(s *sandbox, path string) { s.must(os.Symlink(filepath.Join(s.home, "dot", "other"), path)) },
			"mcpscope adopt ~/web-app --takeover-foreign",
		},
		"a file": {
			func(s *sandbox, path string) { s.write(path, "so that no folder can come here\n") },
			"mv -n ~/web-app/.codex ~/web-app/.codex-old",
		},
	} {
		t.Run(now, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			dot, claude, codex := filepath.Join(s.home, "dot"), filepath.Join(web, ".mcp.json"), filepath.Join(web, ".codex")
			s.write(filepath.Join(dot, "codex", "config.toml"), "model = \"o3\"\n")
			s.write(filepath.Join(dot, "other", "config.toml"), "model = \"o4\"\n")
			s.write(claude, configs[".mcp.json"])
			s.must(os.Symlink(filepath.Join(dot, "codex"), codex))
			undo := s.restore(s.connect(web, takeover).BackupID).UndoBackupID // so this one has a real folder, and the link is there again
			s.must(os.Remove(codex))
			tc.put(s, codex)
			s.must(os.Remove(claude))
			s.write(filepath.Join(claude, "README.md"), "a folder now\n")
			files := s.tree(dot, claude, codex)

			rep := s.restore(undo)
			s.same("the files of the owner", s.tree(dot, claude, codex), files)
			want := []string{
				"~/web-app/.codex did not come back, because it is " + now + " now. Repair it with: " + tc.repair,
				"~/web-app/.mcp.json did not come back, because it is a folder now. Repair it with: mcpscope adopt ~/web-app --vendors agy,codex,opencode",
			}
			if !slices.Equal(leftAlone(rep.Skipped), want) {
				t.Errorf("%q", rep.Skipped)
			}
			if _, there := s.settings().Repos["web-app"]; !there {
				t.Error("the repository is not connected again")
			}
		})
	}
}

// A folder in the place of a config file has no entries of MCPScope. Where the one of Antigravity was, it stopped
// every restore and every disconnect with removal.
func TestAFolderInThePlaceOfAConfigFileStopsNothing(t *testing.T) {
	for name, takeBack := range map[string]func(s *sandbox, id string){
		"restore":    func(s *sandbox, id string) { s.restore(id) },
		"disconnect": func(s *sandbox, _ string) { s.disconnect("web-app", true) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			id := s.connect(web, with("notion")).BackupID
			for _, agent := range renderer.Agents {
				file := renderer.ConfigFile(web, agent)
				s.must(os.Remove(file))
				s.write(filepath.Join(file, "README.md"), "a folder now\n")
			}
			takeBack(s, id)
			for _, agent := range renderer.Agents {
				s.read(filepath.Join(renderer.ConfigFile(web, agent), "README.md"))
			}
			if _, connected := s.settings().Repos["web-app"]; connected {
				t.Error("the repository is still connected")
			}
		})
	}
}

// A restore takes away the folders that its change made. When the owner had put a link to a folder of his own in
// the place of one, the link was gone.
func TestARestoreLeavesALinkInThePlaceOfItsFolder(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	id := s.connect(web, with("notion")).BackupID
	for _, name := range []string{".codex", ".agents", ".opencode"} {
		s.must(os.RemoveAll(filepath.Join(web, name)))
		s.write(filepath.Join(s.home, "dot", name, "notes.md"), "mine\n")
		s.must(os.Symlink(filepath.Join(s.home, "dot", name), filepath.Join(web, name)))
	}
	rep := s.restore(id)
	for _, name := range []string{".codex", ".agents", ".opencode"} {
		if _, err := os.Readlink(filepath.Join(web, name)); err != nil {
			t.Error(err)
		}
	}
	if len(rep.Skipped) != 0 { // nothing of MCPScope is there
		t.Errorf("%q", rep.Skipped)
	}
}

// The settings of MCPScope can be a link into a folder that the user keeps in Git, and every command writes through
// it. A restore put its file over a link that was new, so the file in Git was not the settings any more.
func TestARestoreWritesTheSettingsThroughTheirLink(t *testing.T) {
	changes := map[string]func(s *sandbox) (id string){
		"connect":    func(s *sandbox) string { return s.connect(s.newRepo("web-app"), with("notion")).BackupID },
		"start over": func(s *sandbox) string { return s.startOver(catalog("figma")) },
	}
	for name, change := range changes {
		for _, linked := range []string{"before", "after"} {
			t.Run("linked "+linked+" the "+name, func(t *testing.T) {
				s := newSandbox(t)
				s.save(catalog("notion"))
				var own bytes.Buffer
				s.must(json.Compact(&own, []byte(s.read(s.path)))) // the layout of the user
				s.write(s.path, own.String())
				file := filepath.Join(s.home, "dot", "mcpscope.json")
				move := func() {
					s.must(os.MkdirAll(filepath.Dir(file), 0o755))
					s.must(os.Rename(s.path, file))
					s.must(os.Symlink(file, s.path))
				}
				check := func(when, want string) {
					t.Helper()
					if to, err := os.Readlink(s.path); err != nil || to != file {
						t.Errorf("%s: the link of the user is gone: %q, %v", when, to, err)
					}
					if got := s.read(file); got != want {
						t.Errorf("%s: %s\n---- want ----\n%s", when, got, want)
					}
				}
				if linked == "before" {
					move()
				}
				id := change(s)
				if linked == "after" {
					move()
				}
				changed := s.read(file)
				undo := s.undo(id).UndoBackupID
				check("after the restore", own.String())
				s.undo(undo)
				check("after its undo", changed)
			})
		}
	}
}

// Git makes .git/info/exclude only from a template. When MCPScope had made it, and the user put a link to a file of
// his own there, a restore removed that link together with the lines. MCPScope does not change that file.
func TestARestoreLeavesALinkInThePlaceOfTheExcludeFile(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	exclude, own := filepath.Join(web, ".git", "info", "exclude"), filepath.Join(s.home, "dot", "ignore")
	s.must(os.RemoveAll(filepath.Dir(exclude)))
	id := s.connect(web, with("notion")).BackupID
	text := "*.swp\n" + s.read(exclude)
	s.write(own, text)
	s.must(os.Remove(exclude))
	s.must(os.Symlink(own, exclude))
	rep := s.restore(id)
	if to, err := os.Readlink(exclude); err != nil || to != own || s.read(own) != text {
		t.Errorf("%q, %v: %q", to, err, s.read(own))
	}
	if len(rep.Skipped) != 1 || !strings.Contains(rep.Skipped[0], "You can take out these lines of MCPScope yourself: .mcpscope-*.tmp, /.") {
		t.Errorf("%q", rep.Skipped)
	}
}

// The owner moved a repository and put a link at its old place, so it is still the folder of the change. A restore
// took it for another repository that has an entry of its own now, and left all of its files as they were.
func TestARestoreFindsARepositoryBehindALink(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web, moved := s.newRepo("web-app"), filepath.Join(s.home, "work", "web-app")
	for rel, text := range configs {
		s.write(filepath.Join(web, rel), text)
	}
	mine := `{"mcpServers": {` + notionEntry + `, ` + postgresEntry + `}}`
	s.write(filepath.Join(web, ".mcp.json"), mine)
	before := s.tree(web)
	id := s.connect(web, with("notion"), takeover).BackupID
	connected := s.tree(web)
	s.must(os.MkdirAll(filepath.Dir(moved), 0o755))
	s.must(os.Rename(web, moved))
	s.must(os.Symlink(moved, web))
	files := func() map[string]string { // with the name of the old place, which some entries have in a header
		now := map[string]string{}
		for path, text := range s.tree(moved) {
			now[web+strings.TrimPrefix(path, moved)] = strings.ReplaceAll(text, moved, web)
		}
		return now
	}

	rep := s.restore(id)
	s.same("after the restore", files(), before)
	if len(rep.Skipped) != 0 {
		t.Errorf("%q", rep.Skipped)
	}
	s.restore(rep.UndoBackupID)
	s.same("after its undo", files(), connected)
}

// Behind a link of the owner, the entries of an agent go away together with the agent. A restore that brought the
// agent back found the link as it was, and did not say that the servers are missing behind it.
func TestARestoreNamesAMovedFileWithoutItsServers(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".codex", "config.toml"), "model = \"o3\"\n")
	s.connect(web, with("notion"))
	id := s.connect(web, func(o *AdoptOptions) { o.Vendors = []string{"opencode"} }).BackupID
	s.moveAway(web, ".codex/config.toml", ".codex/config.toml")
	rep := s.restore(id)
	if agents := s.settings().Repos["web-app"].Vendors; !slices.Contains(agents, "codex") {
		t.Fatalf("%q", agents)
	}
	s.says(rep, "~/web-app/.codex/config.toml", "mcpscope adopt ~/web-app --vendors agy,claude,opencode")
	if len(rep.Skipped) != 1 {
		t.Errorf("%q", rep.Skipped)
	}
}

// Where the owner has a link to a file of his own now, nothing of MCPScope is left. The record of what MCPScope wrote
// there stayed after a disconnect.
func TestADisconnectForgetsWhatItsOwnerReplaced(t *testing.T) {
	const plugin = ".agents/plugins/mcpscope-repo"
	for _, tc := range []struct{ top, rel, text string }{
		{".mcp.json", ".mcp.json", `{"mcpServers": {` + postgresEntry + `}}`},
		{".codex", ".codex/config.toml", "[mcp_servers.playwright]\ncommand = \"playwright-mcp\"\n"},
		{".codex/config.toml", ".codex/config.toml", "[mcp_servers.playwright]\ncommand = \"playwright-mcp\"\n"},
		{plugin, plugin + "/mcp_config.json", `{"mcpServers": {` + postgresEntry + `}}`},
		{plugin + "/mcp_config.json", plugin + "/mcp_config.json", `{"mcpServers": {` + postgresEntry + `}}`},
		{".opencode", ".opencode/opencode.json", `{"theme": "mine"}`},
		{".opencode/opencode.json", ".opencode/opencode.json", `{"theme": "mine"}`},
	} {
		t.Run(tc.top, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			s.connect(web, with("notion"))
			top, mine := filepath.Join(web, tc.top), filepath.Join(s.home, "mine")
			s.must(os.RemoveAll(top))
			s.write(mine+strings.TrimPrefix(tc.rel, tc.top), tc.text)
			s.must(os.Symlink(mine, top))
			rep := s.disconnect("web-app", true)
			left := slices.DeleteFunc(rep.Left, func(f FileNote) bool { return filepath.Base(f.Path) == "plugin.json" }) // a config beside it needs it
			if text := s.read(filepath.Join(web, tc.rel)); text != tc.text || len(left) != 0 {
				t.Errorf("%+v\n%s", left, text)
			}
			if left := s.records(); len(left) != 0 {
				t.Errorf("%s", s.read(filepath.Join(manifest.ReceiptsDir(s.state), left[0])))
			}
		})
	}
}

// The links of a repository and of its worktrees often lead to one file. All of these folders leave together, so
// none of them needs the entries any more.
func TestEntriesLeaveAFileThatWorktreesShare(t *testing.T) {
	for name, takeBack := range map[string]func(s *sandbox, id string) []string{
		"restore": func(s *sandbox, id string) []string { return s.restore(id).Skipped },
		"disconnect": func(s *sandbox, _ string) (left []string) {
			for _, note := range s.disconnect("web-app", true).Left {
				left = append(left, note.Reason)
			}
			return left
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(withDirect())
			web := s.newRepo("web-app")
			login := s.worktree(web, "web-app-login")
			id := s.connect(web, with("notion", "postgres-local")).BackupID
			place := s.moveAway(web, ".mcp.json", ".mcp.json")
			s.must(os.Remove(filepath.Join(login, ".mcp.json")))
			s.must(os.Symlink(place, filepath.Join(login, ".mcp.json")))
			before := s.files()
			for _, note := range takeBack(s, id) {
				if strings.Contains(note, "still in it") || strings.Contains(note, "stay in it") {
					t.Error(note)
				}
			}
			s.noEntries("after the " + name)
			if text := s.read(place); !strings.Contains(text, "figma") {
				t.Errorf("the server of the owner is gone: %s", text)
			}
			if rep := s.restore(s.last().ID); len(rep.Skipped) != 0 {
				t.Errorf("%q", rep.Skipped)
			}
			s.same("after the way back", s.files(), before)
		})
	}
}

// anotherPlace puts something else where a worktree of web-app was. says is how a report calls it.
var anotherPlace = map[string]func(s *sandbox, dir string) (says string){
	"another repository": func(s *sandbox, dir string) string {
		s.newRepo(filepath.Base(dir))
		return " is another repository now"
	},
	"a worktree of another one": func(s *sandbox, dir string) string {
		s.worktree(s.newRepo("docs-site"), filepath.Base(dir))
		return " belongs to ~/docs-site now"
	},
	"a folder without Git": func(s *sandbox, dir string) string {
		s.must(os.MkdirAll(dir, 0o755))
		return " is no worktree of this repository any more"
	},
}

// The folder of a worktree can belong to another repository by the time of a restore. The restore wrote old entries of
// MCPScope into it, and no disconnect took them out again.
func TestARestoreLeavesTheFolderOfAnotherRepository(t *testing.T) {
	for what, change := range map[string]func(s *sandbox, web, login string) (id string){
		"the restore of a disconnect": func(s *sandbox, web, _ string) string {
			s.connect(web, with("notion"))
			return s.disconnect("web-app", true).BackupID
		},
		"the restore of a connect": func(s *sandbox, web, login string) string {
			s.write(filepath.Join(login, ".codex", "config.toml"), "model = \"o3\"\n\n[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n")
			id := s.connect(web, with("notion"), takeover).BackupID
			s.disconnect("web-app", true)
			return id
		},
		"the restore of a server": func(s *sandbox, web, _ string) string { // it goes to the worktrees of today
			s.connect(web, with("notion"))
			return s.remove("notion").BackupID
		},
	} {
		for now, put := range anotherPlace {
			t.Run(what+" and "+now, func(t *testing.T) {
				s := newSandbox(t)
				s.save(catalog("notion"))
				web := s.newRepo("web-app")
				login := s.worktree(web, "web-app-login")
				id := change(s, web, login)
				s.git(web, "worktree", "remove", "--force", login)
				want := []string{"~/web-app-login" + put(s, login) + ", so its files stay as they are."}
				if what == "the restore of a server" {
					want = nil
				}
				s.write(filepath.Join(login, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
				s.write(filepath.Join(login, ".codex", "config.toml"), "model = \"o4\"\n")
				before := s.tree(login)
				rep := s.undo(id)
				if s.same("the other folder", s.tree(login), before); !slices.Equal(rep.Skipped, want) {
					t.Errorf("%q, want %q", rep.Skipped, want)
				}
				if rep.UndoBackupID == "" { // nothing was left to restore
					return
				}
				if rep = s.undo(rep.UndoBackupID); len(rep.Skipped) != 0 {
					t.Errorf("after the undo: %q", rep.Skipped)
				}
				s.same("the other folder after the undo", s.tree(login), before)
			})
		}
	}
}

// The owner can move the main folder and tell its worktrees with `git worktree repair`. They counted as worktrees of another
// repository then, so the entries of MCPScope stayed in them, and nobody said that.
func TestAWorktreeAfterItsMainFolderMoved(t *testing.T) {
	for name, c := range map[string]struct {
		alone bool                         // the worktree has an entry of its own
		work  func(s *sandbox, api string) // after the move
		stays string
	}{
		"nothing else":               {},
		"it is connected on its own": {alone: true},
		"the new place is connected": {work: func(s *sandbox, _ string) { s.connect(s.at("web-app-2"), with("notion")) }, stays: "~/web-app-2"},
		"another repository has it by now": {work: func(s *sandbox, api string) {
			s.git(s.at("web-app-2"), "worktree", "remove", "--force", s.at("web-login"))
			s.connect(api, with("notion"))
			s.worktree(api, "web-login")
			s.update()
		}, stays: "~/api-server"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web, api := s.newRepo("web-app"), s.newRepo("api-server")
			login, folder := s.worktree(web, "web-login"), web
			s.write(filepath.Join(login, ".codex", "config.toml"), "model = \"o3\"\n")
			before := s.tree(login)
			if c.alone {
				folder = login
			}
			id := s.connect(folder, with("notion"), func(o *AdoptOptions) { o.Confirm = []string{"worktree"} }).BackupID
			s.must(os.Rename(web, s.at("web-app-2")))
			s.git(s.at("web-app-2"), "worktree", "repair", login)
			if c.work != nil {
				c.work(s, api)
				before = s.tree(login)
			}
			before[filepath.Join(login, ".git")] = s.tree(login)[filepath.Join(login, ".git")] // it leads to the new place
			rep := s.restore(id)
			s.hidden("after the restore", login)
			s.same("after the restore", s.tree(login), before)
			about := slices.DeleteFunc(rep.Skipped, func(note string) bool { return !strings.HasPrefix(note, "~/web-login ") })
			if c.stays == "" && len(about) != 0 || c.stays != "" && !slices.Equal(about, []string{"~/web-login belongs to " + c.stays + " now, so its files stay as they are."}) {
				t.Errorf("%q", about)
			}
		})
	}
}

// The report said only that the files of such a folder stay as they are. The entries of MCPScope were still in them, or had
// left them.
func TestAFolderThatIsAnotherRepositorySaysWhatIsInIt(t *testing.T) {
	for rel, c := range map[string]struct {
		says  string
		clean bool
	}{
		"web-login": {"so only the entries of MCPScope went out of its files.", true},
		"web-app":   {"so its files stay as they are. The entries of MCPScope are still in them.", false},
	} {
		s := newSandbox(t)
		s.save(catalog("notion"))
		login := s.worktree(s.newRepo("web-app"), "web-login")
		id := s.connect(s.at(rel), with("notion"), func(o *AdoptOptions) { o.Confirm = []string{"worktree"} }).BackupID
		s.must(os.Remove(filepath.Join(login, ".git")))
		initGitRepo(t, login)
		s.says(s.restore(id), "~/web-login is another repository now, "+c.says)
		if text := s.read(filepath.Join(login, ".mcp.json")); (text == "") != c.clean {
			t.Errorf("%s: %s", rel, text)
		}
	}
}

// The folder that was connected can be the worktree of another repository too. The restore of its disconnect connected it.
func TestARestoreConnectsNoFolderOfAnotherRepository(t *testing.T) {
	for name, connected := range map[string]bool{"that is connected": true, "that is not": false} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web, api := s.newRepo("web-app"), s.newRepo("api-server")
			s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {`+postgresEntry+`}}`)
			s.connect(web, with("notion"))
			id := s.disconnect("web-app", true).BackupID
			s.must(os.Rename(web, web+"-old"))
			s.worktree(api, "web-app")
			if connected {
				s.connect(api, with("notion"))
			}
			before := s.files()
			rep := s.restore(id)
			want := []string{"~/web-app belongs to ~/api-server now, so MCPScope does not connect it again.", "~/web-app belongs to ~/api-server now, so its files stay as they are."}
			if s.same("after the restore", s.files(), before); !slices.Equal(rep.Skipped, want) || len(rep.RestoredItems)+len(rep.RemovedPaths) != 0 {
				t.Errorf("%q %+v", rep.Skipped, rep)
			}
		})
	}
}
