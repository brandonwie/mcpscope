package migrate

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

func dryRun(o *AdoptOptions) { o.DryRun = true }

// mentions fails when an error does not have all words.
func (s *sandbox) mentions(err error, words ...string) {
	s.Helper()
	if err == nil {
		s.Fatalf("no error, but one with %q was expected", words)
	}
	for _, w := range words {
		if !strings.Contains(err.Error(), w) {
			s.Errorf("the error does not say %q: %v", w, err)
		}
	}
}

// answer returns a report as the app gets it.
func (s *sandbox) answer(rep *AdoptReport) (fields map[string]any) {
	s.Helper()
	raw, err := json.Marshal(rep)
	s.must(err)
	s.must(json.Unmarshal(raw, &fields))
	for name, value := range fields {
		if value == nil {
			s.Errorf("%s is null", name)
		}
	}
	return fields
}

// An entry can say more than where its server is. Codex can have a list of the tools that it may use, and
// after a connect it could use all of them, without a word.
func TestConnectNamesTheSettingsThatGo(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	table := "[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\nenabled_tools = [\"search\"]\ntool_timeout_sec = 90\n"
	s.write(filepath.Join(web, ".codex", "config.toml"), table+"\n[mcp_servers.postgres]\ncommand = \"postgres-local\"\ncwd = \"/srv\"\n")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {"notion": {"type": "http", "url": "https://mcp.notion.com/mcp", "timeout": 5000}}}`)
	s.write(filepath.Join(s.home, ".codex", "config.toml"), table)
	const claude = "MCPScope does not keep timeout of notion in ~/web-app/.mcp.json."
	const codex = "MCPScope does not keep enabled_tools and tool_timeout_sec of notion in ~/web-app/.codex/config.toml."
	const global = "MCPScope does not keep enabled_tools and tool_timeout_sec of notion in ~/.codex/config.toml."
	const hides = "~/web-app: from now on Git can replace or delete ~/web-app/.mcp.json without a question, because MCPScope hides that file from it. Your servers in it would go into a backup."
	const hidesBoth = "~/web-app: from now on Git can replace or delete ~/web-app/.mcp.json and ~/web-app/.codex/config.toml without a question, because MCPScope hides these files from it. Your servers in them would go into a backup."
	prune := func(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} }
	agents := func(names ...string) func(*AdoptOptions) { return func(o *AdoptOptions) { o.Vendors = names } }
	for _, c := range []struct {
		change func(*AdoptOptions)
		want   []string
	}{
		{agents("claude"), []string{claude, hides}},
		{agents("claude", "codex"), []string{claude, codex, hidesBoth}},
		{prune, []string{claude, codex, global, hidesBoth}},
	} {
		for _, mode := range []func(*AdoptOptions){dryRun, func(o *AdoptOptions) {}} {
			rep := s.connect(web, takeover, c.change, mode)
			if notes := slices.Sorted(slices.Values(rep.Notes)); !slices.Equal(notes, slices.Sorted(slices.Values(c.want))) {
				t.Errorf("%s: %q, want %q", rep.Mode, notes, c.want)
			}
			if rep.BackupID != "" {
				s.restore(rep.BackupID)
			}
		}
	}
}

// Two folders can have the same name. The second one took the entry of the first, without a word.
func TestASecondFolderWithTheSameName(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	first, second := s.newRepo("one/web-app"), s.newRepo("two/web-app")
	s.connect(first, with("notion"))
	was, files := s.settings().Repos["web-app"], s.tree(first)

	plan, err := Adopt(s.options(second, with("notion"), dryRun))
	s.must(err)
	if plan.Slug != "web-app-2" {
		t.Errorf("the dry run shows the name %s", plan.Slug)
	}
	before := s.tree(s.home)
	_, err = Adopt(s.options(second, func(o *AdoptOptions) { o.Slug = "Web App" }))
	s.mentions(err, "web-app", "~/one/web-app", "--slug")
	s.same("after the refusal", s.tree(s.home), before)

	for range 2 { // the second time it has the name already
		if rep := s.connect(second, with("notion")); rep.Slug != "web-app-2" {
			t.Errorf("the second folder is called %s", rep.Slug)
		}
	}
	repos := s.settings().Repos
	if len(repos) != 2 || !reflect.DeepEqual(repos["web-app"], was) || repos["web-app-2"].Path != manifest.ContractHome(second) {
		t.Errorf("connected: %+v", repos)
	}
	s.same("the first folder", s.tree(first), files)
	if text := s.read(filepath.Join(second, ".mcp.json")); !strings.Contains(text, "/web-app-2/") {
		t.Errorf("the second folder uses another entry: %s", text)
	}

	s.must(os.Rename(first, filepath.Join(s.home, "web-app")))
	_, err = Adopt(s.options(filepath.Join(s.home, "web-app"), func(o *AdoptOptions) { o.Slug = "web-app" }))
	s.mentions(err, "~/one/web-app, which is gone", "mcpscope remove-repo web-app")
}

// Connecting a repository again gave it all agents, turned its servers on and forgot the way that
// Claude Code gets them.
func TestConnectingAgainKeepsTheChoices(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion", "linear"), func(o *AdoptOptions) { o.Vendors = []string{"claude", "codex"} })
	m := s.settings()
	was := m.Repos["web-app"]
	was.ClaudeLocalFallback, was.Worktrees = true, "none"
	was.Servers["notion"] = manifest.ServerToggle{Enabled: false}
	was.Servers["linear"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
	m.Repos["web-app"] = was
	s.save(m)
	// Both servers are in a file of the folder again.
	s.write(filepath.Join(web, ".cursor", "mcp.json"), `{"mcpServers": {`+notionEntry+`, `+linearEntry+`}}`)

	s.connect(web, takeover)
	if got := s.settings().Repos["web-app"]; !reflect.DeepEqual(got, was) {
		t.Errorf("without a flag the entry changed\n got  %+v\n want %+v", got, was)
	}
	s.connect(web, takeover, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"codex"} })
	was.Vendors, was.Servers["notion"] = []string{"codex"}, manifest.ServerToggle{Enabled: true}
	if got := s.settings().Repos["web-app"]; !reflect.DeepEqual(got, was) {
		t.Errorf("the flags changed more than they say\n got  %+v\n want %+v", got, was)
	}
	if text := s.read(filepath.Join(web, ".mcp.json")); text != "" {
		t.Errorf("Claude Code left, but its file stays: %s", text)
	}
}

// The config files of a folder can lead to MCPScope before it has an entry of its own. Connecting it
// took all these servers away from its agents, and the report did not say so.
func TestConnectKeepsTheServersThatAgentsHave(t *testing.T) {
	for name, prepare := range map[string]func(s *sandbox, web string) (folder string){
		"a worktree gets its own entry": func(s *sandbox, web string) string { return s.worktree(web, "web-app-login") },
		"somebody moved the folder": func(s *sandbox, web string) string {
			moved := filepath.Join(s.home, "work", "web-app")
			s.must(os.MkdirAll(filepath.Dir(moved), 0o755))
			s.must(os.Rename(web, moved))
			return moved
		},
		"somebody copied the folder": func(s *sandbox, web string) string {
			copied := filepath.Join(s.home, "web-app-copy")
			s.must(exec.Command("cp", "-Rp", web, copied).Run())
			return copied
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion", "linear", "sentry"))
			web := s.newRepo("web-app")
			s.connect(web, with("notion", "linear", "sentry"), func(o *AdoptOptions) { o.Vendors = []string{"claude", "codex"} })
			m := s.settings()
			old := m.Repos["web-app"]
			old.Servers["linear"] = manifest.ServerToggle{Enabled: false}
			old.Servers["sentry"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
			s.save(m)
			s.update()
			folder := prepare(s, web)
			s.update()
			others := s.tree(s.home)

			var rep *AdoptReport
			for _, change := range []func(*AdoptOptions){dryRun, func(o *AdoptOptions) { o.Confirm = []string{"worktree"} }} {
				rep = s.connect(folder, change)
				if !slices.Equal(rep.AdoptedServers, []string{"notion", "sentry"}) || !slices.Equal(rep.ServersOn, rep.AdoptedServers) || !slices.Equal(rep.Agents, []string{"claude", "codex"}) {
					t.Errorf("%s: %q for %q", rep.Mode, rep.AdoptedServers, rep.Agents)
				}
			}
			slug := connectedAt(s.settings(), folder)
			got := s.settings().Repos[slug]
			if name == "a worktree gets its own entry" {
				old.Worktrees = "none"
			}
			if old.Path = manifest.ContractHome(folder); !reflect.DeepEqual(got, old) {
				t.Errorf("the entry\n got  %+v\n want %+v", got, old)
			}
			for _, file := range []string{".mcp.json", ".codex/config.toml"} {
				text := s.read(filepath.Join(folder, file))
				for _, address := range []string{"/s/notion", "/s/linear", "/gateway"} {
					if !strings.Contains(text, "/mcp/r/"+slug+address) {
						t.Errorf("%s does not lead to %s of %s: %s", file, address, slug, text)
					}
				}
			}
			if name != "somebody moved the folder" {
				s.same("the first folder", s.tree(web), treeBelow(others, web))
			}
			s.restore(rep.BackupID)
			s.same("after the undo", s.tree(s.home), others)
		})
	}
}

// A worktree that leaves its main repository is on its own for all agents. The ones that it does not
// want lose their entries, which nobody would bring up to date any more, and MCPScope still knows
// which plain commands it wrote.
func TestAWorktreeLeavesItsMainRepository(t *testing.T) {
	alone := func(o *AdoptOptions) { o.Confirm = []string{"worktree", "untrack"} }
	prepare := func(t *testing.T) (s *sandbox, web, login string) {
		s = newSandbox(t)
		m := catalog("notion")
		m.Servers["postgres-local"] = manifest.ServerConfig{Transport: "stdio", Command: "postgres-mcp", StdioMode: "direct"}
		s.save(m)
		web = s.newRepo("web-app")
		login = s.worktree(web, "web-app-login")
		s.connect(web, with("notion", "postgres-local"))
		return s, web, login
	}
	t.Run("without some agents", func(t *testing.T) {
		s, web, login := prepare(t)
		before, main := s.tree(login), s.tree(web)
		rep := s.connect(login, alone, func(o *AdoptOptions) { o.Vendors = []string{"claude", "opencode"} })
		for _, file := range []string{".codex/config.toml", ".agents"} {
			if _, err := os.Lstat(filepath.Join(login, file)); !os.IsNotExist(err) {
				t.Errorf("%s stays: %v", file, err)
			}
		}
		was, off := s.settings(), s.settings()
		off.Repos["web-app-login"].Servers["postgres-local"] = manifest.ServerToggle{}
		if _, err := renderer.RenderChange(was, off, "web-app-login", renderer.Options{StateDir: s.state}); err != nil {
			t.Fatal(err)
		}
		for _, file := range []string{".mcp.json", ".opencode/opencode.json"} {
			if text := s.read(filepath.Join(login, file)); strings.Contains(text, "postgres") || !strings.Contains(text, "/web-app-login/s/notion") {
				t.Errorf("%s with postgres-local off: %s", file, text)
			}
		}
		s.restore(rep.BackupID)
		s.same("after the undo", s.tree(login), before)
		s.same("the main folder", s.tree(web), main)
	})
	t.Run("with more agents", func(t *testing.T) {
		s, web, login := prepare(t)
		s.connect(web, func(o *AdoptOptions) { o.Vendors = []string{"claude", "codex"} })
		m := s.settings()
		notion := m.Servers["notion"]
		notion.Vendors = []string{"claude", "codex"}
		m.Servers["notion"] = notion
		s.save(m)
		s.update()
		s.connect(login, alone, func(o *AdoptOptions) { o.Vendors = renderer.Agents })
		if got := s.settings().Servers["notion"].Vendors; !slices.Equal(got, notion.Vendors) {
			t.Errorf("notion is open for %q in every repository now", got)
		}
		if text := s.read(filepath.Join(login, ".opencode", "opencode.json")); strings.Contains(text, "notion") || !strings.Contains(text, "postgres") {
			t.Errorf("OpenCode: %s", text)
		}
	})
	t.Run("read only", func(t *testing.T) {
		s, _, login := prepare(t)
		before := s.tree(login)
		readOnly := func(o *AdoptOptions) { o.ShadowOnly = true }
		plan, err := Adopt(s.options(login, readOnly, dryRun))
		s.must(err)
		if len(plan.Risks) != 2 || plan.Risks[1].Code != "untrack" {
			t.Errorf("the main repository stops updating the files, but the question does not say so: %+v", plan.Risks)
		}
		rep := s.connect(login, readOnly, alone)
		if got := s.settings().Repos["web-app-login"]; len(got.Vendors) != 0 || !slices.Equal(rep.ServersOn, []string{"notion", "postgres-local"}) {
			t.Errorf("%+v, on: %q", got, rep.ServersOn)
		}
		s.same("the files", s.tree(login), before)
		gone, err := Disconnect(DisconnectOptions{ManifestPath: s.path, StateDir: s.state, Slug: "web-app-login"})
		s.must(err)
		if gone.WorktreeOf != "web-app" {
			t.Errorf("%+v", gone)
		}
		s.same("after the disconnect", s.tree(login), before)
	})
}

// Most Mac disks ignore upper and lower case in names. A folder that somebody typed in another way
// got a second entry, and both wrote the same files.
func TestAFolderInAnotherSpellingIsTheSame(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	login := s.worktree(web, "web-app-login")
	typed := func(dir string) string { return filepath.Join(filepath.Dir(dir), strings.ToUpper(filepath.Base(dir))) }
	if _, err := os.Stat(typed(web)); err != nil {
		t.Skip("this disk tells upper and lower case apart")
	}
	s.connect(web, with("notion"))
	before := s.tree(s.home)
	rep := s.connect(typed(web))
	if rep.Slug != "web-app" || rep.RepoPath != web || len(s.settings().Repos) != 1 {
		t.Errorf("connected again: %+v", rep)
	}
	s.restore(rep.BackupID)
	s.same("after the restore", s.tree(s.home), before)
	rep = s.connect(typed(login), dryRun)
	if len(rep.Risks) != 1 || !strings.Contains(rep.Risks[0].Message, "a worktree of web-app") {
		t.Errorf("the worktree: %+v", rep.Risks)
	}
}

// Read only, the files of the agents stay as they are. If the repository is connected for others
// later, the old ones must not keep entries that nobody updates.
func TestAgentsLeaveAlsoAfterReadOnly(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	codex, opencode := filepath.Join(web, ".codex", "config.toml"), filepath.Join(web, ".opencode", "opencode.json")
	mine := `{"mcp": {"servers": {"postgres-local": {"type": "local", "command": ["postgres-mcp"]}}}}`
	s.write(opencode, mine)
	s.connect(web, with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"claude", "codex"} })
	s.connect(web, func(o *AdoptOptions) { o.ShadowOnly, o.Confirm = true, []string{"untrack"} })
	before := s.tree(s.home)
	rep := s.connect(web, func(o *AdoptOptions) { o.Vendors = []string{"claude"} })
	if text := s.read(codex); text != "" {
		t.Errorf("Codex still has entries of MCPScope: %s", text)
	}
	s.restore(rep.BackupID)
	s.same("after the undo", s.tree(s.home), before)

	// OpenCode never had one, so its file is not in the backup and keeps later changes.
	later := strings.Replace(mine, "postgres-mcp", "postgres-mcp-2", 1)
	rep = s.connect(web, func(o *AdoptOptions) { o.Vendors = []string{"claude"} })
	s.write(opencode, later)
	s.restore(rep.BackupID)
	if text := s.read(opencode); text != later {
		t.Errorf("the restore changed a file that the connect did not touch: %s", text)
	}
}

// The file of an agent that leaves can have servers of the owner by now. The dry run did not say that a
// part of MCPScope stays for them.
func TestADryRunNamesTheFilesThatStay(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion"))
	plugin := filepath.Join(web, ".agents", "plugins", "mcpscope-repo")
	config := filepath.Join(plugin, "mcp_config.json")
	s.write(config, strings.Replace(s.read(config), `"mcpServers": {`, `"mcpServers": { `+postgresEntry+`,`, 1))
	want := []FileNote{{Agent: "agy", Path: filepath.Join(plugin, "plugin.json"), Reason: "your own servers in mcp_config.json need it", Status: "kept"}}
	for _, change := range []func(*AdoptOptions){dryRun, func(*AdoptOptions) {}} {
		rep := s.connect(web, change, func(o *AdoptOptions) { o.Vendors = []string{"claude", "codex"} })
		if !slices.Equal(rep.LeftFiles, want) {
			t.Errorf("%s: %+v", rep.Mode, rep.LeftFiles)
		}
	}
}

// A file that Git shares can come from other people. Its entries must not give the folder the
// servers of another repository.
func TestASharedFileBringsNoServersAlong(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	s.connect(s.newRepo("web-app"), with("notion", "linear"))
	docs := s.newRepo("docs-site")
	file := filepath.Join(docs, ".mcp.json")
	s.write(file, `{"mcpServers": {"notion": {"type": "http", "url": "http://127.0.0.1:8787/mcp/r/web-app/s/notion"}}}`)
	s.git(docs, "add", ".mcp.json")
	before := s.read(file)
	rep := s.connect(docs, func(o *AdoptOptions) { o.ClaudeLocalFallback = true })
	if got := s.settings().Repos["docs-site"].Servers; len(got) != 0 || len(rep.ServersOn) != 0 {
		t.Errorf("%+v, on: %q", got, rep.ServersOn)
	}
	if s.read(file) != before {
		t.Error("the shared file changed")
	}
}

// MCPScope forgets a repository that somebody disconnects, but the files can stay. The app says that
// their servers work again after the next connect. In fact that one removed them.
func TestConnectAfterADisconnectBringsTheServersBack(t *testing.T) {
	for _, flags := range [][]func(*AdoptOptions){nil, {func(o *AdoptOptions) { o.ClaudeLocalFallback = true }}} {
		s := newSandbox(t)
		s.save(catalog("notion", "linear"))
		web := s.newRepo("web-app")
		if flags != nil { // Claude Code has its servers in its own settings
			s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {}}`)
			s.git(web, "add", ".mcp.json")
			s.write(filepath.Join(s.home, ".claude.json"), `{"numStartups": 1}`)
		}
		only := func(o *AdoptOptions) { o.Vendors = []string{"claude"} }
		s.connect(web, append(flags, with("notion", "linear"), only)...)
		entry, files := s.settings().Repos["web-app"], s.tree(s.home)
		if _, err := Disconnect(DisconnectOptions{ManifestPath: s.path, StateDir: s.state, Slug: "web-app"}); err != nil {
			t.Fatal(err)
		}
		rep := s.connect(web, append(flags, only)...)
		if want := []string{"linear", "notion"}; !slices.Equal(rep.AdoptedServers, want) {
			t.Errorf("the report names %q", rep.AdoptedServers)
		}
		if got := s.settings().Repos["web-app"]; !reflect.DeepEqual(got, entry) {
			t.Errorf("the entry\n got  %+v\n want %+v", got, entry)
		}
		s.same("the files", s.tree(s.home), files)
	}
}

// Connecting again takes over nothing new. That does not mean that the repository has no servers.
func TestConnectingAgainNamesTheServersThatAreOn(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion", "linear"))
	m := s.settings()
	m.Repos["web-app"].Servers["linear"] = manifest.ServerToggle{}
	s.save(m)
	if rep := s.connect(web); len(rep.AdoptedServers) != 0 || !slices.Equal(rep.ServersOn, []string{"notion"}) {
		t.Errorf("new: %q, on: %q", rep.AdoptedServers, rep.ServersOn)
	}
}

// The question before --prune-global named files that stay as they are, and did not name an entry
// that it removed.
func TestPruneRemovesExactlyWhatItNames(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web := s.newRepo("web-app")
	claude, codex := filepath.Join(s.home, ".claude.json"), filepath.Join(s.home, ".codex", "config.toml")
	cursor := filepath.Join(s.home, ".cursor", "mcp.json")
	vscode := filepath.Join(s.home, "Library", "Application Support", "Code", "User", "mcp.json")
	other := `"/other": {"mcpServers": {` + notionEntry + `}}`
	figma := `"figma": {"type": "http", "url": "https://mcp.figma.com/mcp"}`
	s.write(claude, `{"mcpServers": {`+notionEntry+`, `+figma+`, `+postgresEntry+`}, "projects": {"`+web+`": {"mcpServers": {`+linearEntry+`}}, `+other+`}}`)
	s.write(codex, "[mcp_servers.work-notes]\nurl = \"https://mcp.notion.com/mcp\"\n")
	s.write(cursor, `{"mcpServers": {`+notionEntry+`}}`)
	s.write(vscode, `{"servers": {`+notionEntry+`}}`)
	untouched := s.tree(filepath.Dir(cursor), filepath.Dir(vscode))
	prune := func(o *AdoptOptions) { o.PruneGlobal = true }

	plan, err := Adopt(s.options(web, with("notion", "linear"), prune, dryRun))
	s.must(err)
	want := "This removes notion from ~/.claude.json and work-notes from ~/.codex/config.toml. Every other repository loses that too, unless it is on there in MCPScope." +
		" It also removes linear from Claude Code's own entry for this folder in ~/.claude.json."
	if len(plan.Risks) != 1 || plan.Risks[0].Code != "prune" || plan.Risks[0].Message != want {
		t.Errorf("got  %+v\nwant %s", plan.Risks, want)
	}
	if _, err := Adopt(s.options(web, with("notion", "linear"), prune)); !errors.Is(err, ErrNeedsConfirmation) {
		t.Errorf("no question: %v", err)
	}
	rep := s.connect(web, with("notion", "linear"), prune, func(o *AdoptOptions) { o.Confirm = []string{"prune"} })
	if len(rep.PrunedGlobal) != 3 || !slices.Equal(plan.PrunedGlobal, rep.PrunedGlobal) {
		t.Errorf("the dry run lists %q, and the change %q", plan.PrunedGlobal, rep.PrunedGlobal)
	}
	if got, want := s.read(claude), `{"mcpServers": {`+figma+`, `+postgresEntry+`}, "projects": {"`+web+`": {"mcpServers": {}}, `+other+`}}`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if text := s.read(codex); strings.Contains(text, "mcp.notion.com") {
		t.Errorf("the entry with the same address stays: %s", text)
	}
	s.same("Cursor and VS Code", s.tree(filepath.Dir(cursor), filepath.Dir(vscode)), untouched)
}

// A global config that MCPScope may not read or cannot edit ended with "permission denied" or "cannot edit inline or
// dotted mcp_servers", without a way on.
func TestPruneNamesAFileThatItCannotChange(t *testing.T) {
	prune := func(o *AdoptOptions) { o.PruneGlobal = true }
	for _, c := range []struct {
		rel, text      string
		mode           os.FileMode
		reason, repair string
	}{
		{".codex/config.toml", "[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n", 0, "MCPScope may not read this file", "chmod u+rw ~/.codex/config.toml"},
		{".codex/config.toml", "mcp_servers = { notion = { url = \"https://mcp.notion.com/mcp\" } }\n", 0o600, "Write each server below its own line [mcp_servers.<name>], because MCPScope cannot edit another form (cannot edit inline or dotted mcp_servers)", ""},
		{".gemini/config/mcp_config.json", "{\n  // mine\n  \"mcpServers\": {\"notion\": {\"serverUrl\": \"https://mcp.notion.com/mcp\"}}\n}\n", 0o600, "it has a mistake (line 2: a comment is not allowed in this file)", ""},
	} {
		if c.mode == 0 && os.Geteuid() == 0 {
			continue // root can read everything
		}
		s := newSandbox(t)
		s.save(catalog("notion"))
		web, path := s.newRepo("web-app"), s.at(c.rel)
		s.write(path, c.text)
		s.must(os.Chmod(path, c.mode))
		for _, change := range []func(*AdoptOptions){dryRun, func(*AdoptOptions) {}} {
			rep, err := Adopt(s.options(web, with("notion"), prune, change))
			s.mentions(err, "MCPScope may not change this file:\n  ~/"+c.rel+": "+c.reason+".", c.repair, "\nOr connect without --prune-global")
			if rep == nil || len(rep.BlockedFiles) != 1 || rep.BlockedFiles[0].Path != path || rep.BlockedFiles[0].Reason != c.reason || rep.BlockedFiles[0].Repair != c.repair {
				t.Errorf("%s: %+v", c.rel, rep)
			}
		}
		if _, connected := s.settings().Repos["web-app"]; connected {
			t.Errorf("%s: something changed", c.rel)
		}
		s.connect(web, with("notion"))
		s.must(os.Chmod(path, 0o600))
		if got := s.read(path); got != c.text {
			t.Errorf("%s changed: %s", c.rel, got)
		}
	}
}

func pruned(o *AdoptOptions) { o.PruneGlobal, o.Confirm = true, []string{"prune"} }

// In a folder that nobody may open, a connect did not see the config, and it did not say so. Then the server stayed in the
// global settings, and its agent had it twice.
func TestPruneNamesAFolderThatIsClosed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read everything")
	}
	const codex, agy = "[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n", `{"mcpServers": {"notion": {"serverUrl": "https://mcp.notion.com/mcp"}}}`
	for _, c := range []struct{ rel, text, closed, named string }{
		{".codex/config.toml", codex, ".codex", ".codex/config.toml"},
		{".gemini/config/mcp_config.json", agy, ".gemini/config", ".gemini/config/mcp_config.json"},
		{".gemini/config/plugins/notes/mcp_config.json", agy, ".gemini/config/plugins", ".gemini/config/plugins"},
		{".gemini/config/plugins/notes/mcp_config.json", agy, ".gemini/config/plugins/notes", ".gemini/config/plugins/notes/mcp_config.json"},
	} {
		t.Run(c.closed, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog("notion"))
			web := s.newRepo("web-app")
			s.write(s.at(c.rel), c.text)
			open := func() error { return os.Chmod(s.at(c.closed), 0o700) }
			t.Cleanup(func() { _ = open() })
			s.must(os.Chmod(s.at(c.closed), 0))
			for _, change := range []func(*AdoptOptions){dryRun, func(*AdoptOptions) {}} {
				_, err := Adopt(s.options(web, with("notion"), pruned, change))
				s.mentions(err, "MCPScope may not change this file:\n  ~/"+c.named+": MCPScope may not read this file. Repair it with: chmod u+rwx ~/"+c.closed+"\nOr connect without --prune-global")
			}
			s.must(open())
			if rep := s.connect(web, with("notion"), pruned); len(rep.PrunedGlobal) != 1 || strings.Contains(s.read(s.at(c.rel)), "notion") {
				t.Errorf("after the repair: %q %s", rep.PrunedGlobal, s.read(s.at(c.rel)))
			}
		})
	}
}

// The question said that only repositories that are not connected lose the servers. A connected one
// without them loses them as well.
func TestPruneSaysWhoLosesTheServersToo(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	agents := func(agents ...string) func(*AdoptOptions) { return func(o *AdoptOptions) { o.Vendors = agents } }
	s.write(filepath.Join(s.home, ".claude.json"), `{"mcpServers": {`+notionEntry+`}}`)
	web := s.newRepo("web-app")
	s.connect(s.newRepo("api-server"), with("linear"))
	s.connect(s.newRepo("docs-site"), with("notion"))
	s.connect(s.newRepo("mobile-app"), with("notion"), agents("codex")) // Claude Code has it only from its global config
	question := func(servers ...string) string {
		t.Helper()
		plan := s.connect(web, with(servers...), dryRun, func(o *AdoptOptions) { o.PruneGlobal = true })
		if len(plan.Risks) != 1 {
			t.Fatalf("%+v", plan.Risks)
		}
		return plan.Risks[0].Message
	}
	want := "This removes notion from ~/.claude.json. Every other repository loses that too, unless it is on there in MCPScope. It is not on in api-server and mobile-app."
	if got := question("notion"); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	s.write(filepath.Join(s.home, ".claude.json"), `{"mcpServers": {`+notionEntry+`, `+linearEntry+`}}`)
	if got := question("notion", "linear"); !strings.HasSuffix(got, "Not all of them are on in api-server, docs-site and mobile-app.") {
		t.Error(got)
	}
}

// Claude Code can have a server for this folder in its own settings. When MCPScope writes there, it takes the
// place of that one. Only the dry run named it.
func TestPruneNamesTheServerThatMCPScopeReplaces(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".mcp.json"), "{}")
	s.git(web, "add", ".mcp.json")
	claude := filepath.Join(s.home, ".claude.json")
	s.write(claude, `{"projects": {"`+web+`": {"mcpServers": {`+notionEntry+`, `+linearEntry+`}}}}`)
	change := func(o *AdoptOptions) { o.ClaudeLocalFallback, o.PruneGlobal, o.Confirm = true, true, []string{"prune"} }
	want := []string{claude + "#project:linear", claude + "#project:notion"}
	if plan := s.connect(web, with("notion", "linear"), takeover, change, dryRun); !slices.Equal(plan.PrunedGlobal, want) {
		t.Errorf("the plan: %q", plan.PrunedGlobal)
	}
	if rep := s.connect(web, with("notion", "linear"), takeover, change); !slices.Equal(rep.PrunedGlobal, want) {
		t.Errorf("the change: %q", rep.PrunedGlobal)
	}
	if text := s.read(claude); strings.Contains(text, "https://mcp.notion.com") || strings.Contains(text, "https://mcp.linear.app") || !strings.Contains(text, "/s/notion") {
		t.Errorf("the settings: %s", text)
	}
}

// MCPScope writes into the main folder of a repository and into all of its worktrees. A folder
// below it was connected all the same: the files went elsewhere, and its own ones stayed visible
// to Git with the access token in them.
func TestOnlyWholeRepositoriesAreConnected(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	below := filepath.Join(web, "services", "api")
	s.write(filepath.Join(below, ".mcp.json"), `{"mcpServers": {`+notionEntry+`}}`)
	plain := filepath.Join(s.home, "docs-site")
	s.write(filepath.Join(plain, ".mcp.json"), `{"mcpServers": {`+notionEntry+`}}`)
	before := s.tree(s.home)

	for _, change := range []func(*AdoptOptions){dryRun, takeover} {
		rep, err := Adopt(s.options(below, change))
		s.mentions(err, "~/web-app/services/api", "mcpscope adopt ~/web-app")
		if got := s.answer(rep)["use_path"]; got != web {
			t.Errorf("the answer names %v and not the repository", got)
		}
		_, err = Adopt(s.options(plain, change))
		s.mentions(err, "~/docs-site is not a Git repository", "git init", "--shadow")
	}
	s.same("after the refusals", s.tree(s.home), before)

	// Read only, MCPScope writes nothing there, so it does not need Git.
	s.connect(plain, func(o *AdoptOptions) { o.ShadowOnly = true })
	if got := s.settings().Repos["docs-site"]; len(got.Vendors) != 0 || !got.Servers["notion"].Enabled {
		t.Errorf("%+v", got)
	}
}

// A linked worktree that was connected before its main folder wrote into the main folder too.
func TestAWorktreeOnItsOwnChangesNothingOutside(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web := s.newRepo("web-app")
	login, search := s.worktree(web, "web-app-login"), s.worktree(web, "web-app-search")
	outside := s.tree(web, search)
	alone := func(o *AdoptOptions) { o.Confirm = []string{"worktree"} }

	_, err := Adopt(s.options(login, with("notion")))
	s.mentions(err, "web-app-login is a linked worktree", "~/web-app", "--confirm worktree")
	if !errors.Is(err, ErrNeedsConfirmation) {
		t.Errorf("wrong error: %v", err)
	}
	s.connect(login, with("notion"), alone)
	files := s.tree(web, search)
	exclude := filepath.Join(web, ".git", "info", "exclude") // all worktrees share it
	outside[exclude] = files[exclude]
	s.same("the other folders", files, outside)

	// The main folder can come later. It leaves this worktree alone and keeps the other one.
	own := s.tree(login)
	s.connect(web, with("linear"))
	s.same("the worktree on its own", s.tree(login), own)
	if text := s.read(filepath.Join(search, ".mcp.json")); !strings.Contains(text, "/web-app/") {
		t.Errorf("the other worktree does not belong to the main folder: %s", text)
	}
}

// A bare repository has no main folder, so the first connected worktree keeps the others too. The second one did
// the same without a question, and from then on both wrote into every other worktree.
func TestASecondWorktreeOfABareRepository(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web, bare := s.newRepo("web-app"), s.at("bare")
	s.git(web, "clone", "-q", "--bare", web, filepath.Join(bare, ".git"))
	first, login, fix := s.worktree(bare, "bare/first"), s.worktree(bare, "bare/login"), s.worktree(bare, "bare/fix")
	s.connect(first, with("notion"))
	before, kept := s.tree(s.home), s.tree(first, fix)

	_, err := Adopt(s.options(login))
	s.mentions(err, "login is a worktree of first, and MCPScope already keeps its config files up to date", "--confirm worktree")
	if !errors.Is(err, ErrNeedsConfirmation) {
		t.Errorf("wrong error: %v", err)
	}
	id := s.connect(login, with("linear"), func(o *AdoptOptions) { o.Confirm = []string{"worktree"} }).BackupID
	s.update()
	s.same("the other folders", s.tree(first, fix), kept)
	if got := s.settings().Repos["login"]; got.Worktrees != "none" || !slices.Equal(sortedKeys(got.Servers), []string{"linear", "notion"}) {
		t.Errorf("%+v", got) // it starts with the switches of the first one
	}
	// The folder around them is no worktree, so there is nothing to ask. It keeps only its own files too.
	if f, err := CheckFolder(s.settings(), s.state, bare, "", false); err != nil || f.Risk != nil || !f.Alone {
		t.Errorf("%+v %v", f, err)
	}

	if rep := s.disconnect("login", true); !rep.Cleaned || rep.WorktreeOf != "first" {
		t.Errorf("%+v", rep)
	}
	s.same("the worktree belongs to the first one again", s.tree(login), treeBelow(before, login))
	s.restore(s.last().ID)
	s.restore(id)
	s.same("after the restores", s.tree(s.home), before)
}

// MCPScope still knew what the main folder had written into a worktree before that one got an entry of its own. A
// change of the main folder put these files into its backup, and the restore told the worktree that they were its own.
func TestAWorktreeKnowsOnlyItsOwnFiles(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	login := s.worktree(web, "web-app-login")
	s.connect(web, with("notion"))
	s.connect(login, func(o *AdoptOptions) { o.Vendors, o.Confirm = []string{"codex"}, []string{"worktree"} })
	record := s.at(".mcpscope/state/receipts/web-app-login.json")
	before, files := s.read(record), s.tree(login)

	rep := s.connect(web, func(o *AdoptOptions) { o.Vendors = []string{"claude", "codex"} })
	for _, item := range s.backup(rep.BackupID).Items {
		if strings.HasPrefix(item.OriginalPath, login+"/") {
			t.Errorf("the backup of the main folder has %s", item.OriginalPath)
		}
	}
	s.restore(s.restore(rep.BackupID).UndoBackupID)
	s.same("the worktree", s.tree(login), files)
	if now := s.read(record); now != before {
		t.Errorf("MCPScope remembers\n%s\nand before that\n%s", now, before)
	}
}

// One file in the way ended with "renderer refused one or more target paths", or with an advice
// that did not name the file.
func TestConnectNamesTheFilesInTheWay(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	login := s.worktree(web, "web-app-login")
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {"notion": {"command": "my-notion"}}}`)
	s.write(filepath.Join(login, ".codex", "config.toml"), "[mcp_servers.notion]\ncommand = \"my-notion\"\n")
	before := s.tree(s.home)
	for _, change := range []func(*AdoptOptions){dryRun, func(*AdoptOptions) {}} {
		_, err := Adopt(s.options(web, with("notion"), change))
		s.mentions(err, "~/web-app/.mcp.json", "~/web-app-login/.codex/config.toml", "the entry notion", "mcpscope adopt ~/web-app --servers notion --takeover-foreign")
		if !errors.Is(err, ErrTakeoverRequired) {
			t.Errorf("wrong error: %v", err)
		}
	}
	s.same("after the refusals", s.tree(s.home), before)
	if list, err := ListBackups(s.state); err != nil || len(list) != 0 {
		t.Errorf("a change that never began left a backup: %v %v", list, err)
	}
	s.connect(web, with("notion"), takeover)
}

// A server that Codex's own settings have in another form stops Codex in the whole repository, so
// connecting names it. Before, it wrote the file, and Codex did not start there any more.
func TestConnectNamesTheServerThatWouldStopCodex(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "linear"))
	web := s.newRepo("web-app")
	codex := filepath.Join(s.home, ".codex", "config.toml")
	linear := "[mcp_servers.linear]\nurl = \"https://mcp.linear.app/mcp\"\n"
	s.write(codex, linear+"[mcp_servers.notion]\ncommand = \"my-notion\"\n")
	before := s.tree(s.home)
	agents := func(names ...string) func(*AdoptOptions) { return func(o *AdoptOptions) { o.Vendors = names } }
	refused := func(change ...func(*AdoptOptions)) {
		t.Helper()
		rep, err := Adopt(s.options(web, change...))
		s.mentions(err, "~/.codex/config.toml: it has a command for notion, and MCPScope has an address for it", "codex mcp remove notion")
		if errors.Is(err, ErrTakeoverRequired) || len(rep.BlockedFiles) != 1 || rep.BlockedFiles[0].Path != codex || rep.BlockedFiles[0].Repair != "codex mcp remove notion" {
			t.Errorf("%v %+v", err, rep.BlockedFiles)
		}
	}
	refused(with("notion", "linear"), dryRun)
	refused(with("notion", "linear"), takeover)
	s.same("after the refusals", s.tree(s.home), before)

	s.connect(web, with("notion", "linear"), agents("claude"))
	refused(agents("claude", "codex"))
	s.write(codex, linear)
	s.connect(web, agents("claude", "codex"))

	// The user can add the command later. That does not keep MCPScope from doing other changes.
	s.write(codex, "[mcp_servers.notion]\ncommand = \"my-notion\"\n")
	s.connect(web, agents("codex"))
}

// The move of the old data stops at the same files.
func TestMoveNamesTheFilesInTheWay(t *testing.T) {
	s := newSandbox(t)
	web := s.newRepo("web-app")
	m := catalog("notion")
	m.Repos["web-app"] = manifest.RepoConfig{Path: web, Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}}
	s.must(manifest.Save(manifest.LegacyManifestPath(), m))
	s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers": {"notion": {"command": "my-notion"}}}`)
	before := s.tree(s.home)
	_, err := MigrateHome(s.path, false)
	s.mentions(err, "nothing was moved", "~/web-app/.mcp.json", "the entry notion", "mcpscope migrate-home")
	if strings.Contains(err.Error(), "mcpscope adopt") {
		t.Error("adopt cannot run until the move has finished")
	}
	s.same("after the refusal", s.tree(web), treeBelow(before, web))
	if s.read(s.path) != "" {
		t.Error("the new settings exist already")
	}
}

func treeBelow(files map[string]string, dir string) map[string]string {
	below := map[string]string{}
	for path, text := range files {
		if path == dir || strings.HasPrefix(path, dir+"/") {
			below[path] = text
		}
	}
	return below
}

// The connect screen of the app shows these lists. It also looks for the note behind a name that
// MCPScope knows with another address.
func TestConnectSaysWhatHappensToEachServer(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion", "figma"))
	web := s.newRepo("web-app")
	stay := []string{
		`"notion": {"type": "http", "url": "https://notion.example.com/mcp"}`, postgresEntry,
		`"github": {"type": "http", "url": "https://api.githubcopilot.com/mcp"}`,
		`"sentry": {"type": "http", "url": "https://mcp.sentry.dev/mcp", "headers": {"X-Api-Key": "key-1"}}`,
	}
	file := filepath.Join(web, ".mcp.json")
	s.write(file, `{"mcpServers": {`+strings.Join(append([]string{linearEntry}, stay...), ", ")+`}}`)
	for _, change := range []func(*AdoptOptions){dryRun, func(*AdoptOptions) {}} {
		rep := s.connect(web, with("figma"), takeover, change)
		if want := []string{"figma", "linear"}; !slices.Equal(rep.AdoptedServers, want) {
			t.Errorf("through MCPScope: %q", rep.AdoptedServers)
		}
		if want := []string{"github", "notion (catalog URL mismatch)", "postgres-local", "sentry"}; !slices.Equal(rep.PreservedDirect, want) {
			t.Errorf("as before: %q", rep.PreservedDirect)
		}
		if !slices.Equal(rep.SkippedSecretServers, []string{"sentry"}) {
			t.Errorf("with a key: %q", rep.SkippedSecretServers)
		}
	}
	text := s.read(file)
	for _, entry := range stay {
		if !strings.Contains(text, entry) {
			t.Errorf("%s changed: %s", entry, text)
		}
	}
	if strings.Contains(text, "mcp.linear.app") || !strings.Contains(text, "/web-app/s/linear") || !strings.Contains(text, "/web-app/s/figma") {
		t.Errorf("not through MCPScope: %s", text)
	}
}

// The answer did not say which agents MCPScope left out because Git shares their file.
func TestConnectSaysWhichAgentsItLeavesOut(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.write(filepath.Join(web, ".codex", "config.toml"), "model = \"o3\"\n")
	s.git(web, "add", ".codex/config.toml")
	for _, change := range []func(*AdoptOptions){dryRun, func(*AdoptOptions) {}} {
		answer := s.answer(s.connect(web, with("notion"), change))
		skipped, _ := answer["skipped_agents"].([]any)
		if len(skipped) != 1 {
			t.Fatalf("skipped_agents: %v", answer["skipped_agents"])
		}
		note := skipped[0].(map[string]any)
		if note["agent"] != "codex" || note["path"] != filepath.Join(web, ".codex", "config.toml") || !strings.Contains(note["reason"].(string), "Git shares this file") {
			t.Errorf("%v", note)
		}
		if got := answer["agents"]; !reflect.DeepEqual(got, []any{"agy", "claude", "opencode"}) {
			t.Errorf("agents: %v", got)
		}
	}
	if got := s.read(filepath.Join(web, ".codex", "config.toml")); got != "model = \"o3\"\n" {
		t.Errorf("a shared file changed: %s", got)
	}
}

func TestConnectRefusesTwoServersWithTheSameName(t *testing.T) {
	for _, entry := range []string{`{"command":"postgres-local"}`, `{"url":"https://linear.example.org/mcp"}`} {
		s := newSandbox(t)
		s.save(catalog())
		web := s.newRepo("web-app")
		s.write(filepath.Join(web, ".mcp.json"), `{"mcpServers":{"notion":`+entry+`}}`)
		s.write(filepath.Join(web, ".codex", "config.toml"), "[mcp_servers.notion]\nurl = \"https://notion.example.org/mcp\"\n")
		before := s.tree(web)
		for _, preview := range []bool{true, false} {
			rep, err := Adopt(s.options(web, takeover, func(o *AdoptOptions) { o.DryRun = preview }))
			s.mentions(err, "notion", ".mcp.json", "config.toml", "different names")
			if !errors.Is(err, renderer.ErrRefused) || rep == nil || len(rep.BlockedFiles) == 0 {
				t.Fatalf("missing refusal: %v", err)
			}
			if !strings.Contains(rep.Audit.InTheWay, "different names") {
				t.Errorf("the review and connect should both refuse: %v, %v", rep.Audit.InTheWay, err)
			}
			s.same("after the refusal", s.tree(web), before)
		}
		s.connect(web, takeover, func(o *AdoptOptions) { o.Vendors = []string{"codex"} })
		if got := s.settings().Servers["notion"].URL; got != "https://notion.example.org/mcp" {
			t.Errorf("picked the other agent's server: %s", got)
		}
	}
}

func TestPruneKeepsADifferentAddressWithTheSameName(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion"))
	file := filepath.Join(s.home, ".claude.json")
	const other = `{"mcpServers":{"notion":{"type":"http","url":"https://linear.example.org/mcp"}}}`
	s.write(file, other)
	for _, preview := range []bool{true, false} {
		rep := s.connect(web, func(o *AdoptOptions) { o.PruneGlobal, o.DryRun, o.Confirm = true, preview, []string{"prune"} })
		if len(rep.PrunedGlobal) != 0 || len(rep.Risks) != 0 || s.read(file) != other {
			t.Errorf("treated a different address as a duplicate: %v, %v", rep.PrunedGlobal, rep.Risks)
		}
	}
}

func TestMoveRefusesLinkedBackupInThePreviewToo(t *testing.T) {
	s := newSandbox(t)
	s.must(manifest.Save(manifest.LegacyManifestPath(), catalog()))
	old := filepath.Join(manifest.LegacyStateDir(), "backups")
	s.must(os.MkdirAll(old, 0o700))
	s.write(s.at("original"), "keep")
	s.must(os.Symlink(s.at("original"), filepath.Join(old, "saved")))
	for _, dry := range []bool{true, false} {
		_, err := MigrateHome(s.path, dry)
		s.mentions(err, "saved", "link", "migrate-home")
	}
}

func TestConnectChecksAllDestinations(t *testing.T) {
	for _, which := range []string{"fallback", "account", "from-config", "one destination"} {
		t.Run(which, func(t *testing.T) {
			s := newSandbox(t)
			s.save(catalog())
			web := s.newRepo("web-app")
			claude, codex := filepath.Join(web, ".mcp.json"), filepath.Join(web, ".codex", "config.toml")
			s.write(codex, "[mcp_servers.notion]\nurl = \"https://notion.example.org/mcp\"\n")
			o := s.options(web, takeover)
			o.Vendors = []string{"claude", "codex"}
			switch which {
			case "fallback":
				o.ClaudeLocalFallback = true
				s.write(claude, "{}")
				s.git(web, "add", ".mcp.json")
				claude = filepath.Join(s.home, ".claude.json")
				s.write(claude, `{"projects":{"`+web+`":{"mcpServers":{"notion":{"url":"https://linear.example.org/mcp"}}}}}`)
			case "account":
				s.write(claude, `{"mcpServers":{"notion":{"url":"https://notion.example.org/mcp","headers":{"Authorization":"Bearer example-only"}}}}`)
			case "from-config", "one destination":
				if which == "one destination" {
					o.Vendors = []string{"claude"}
				}
				o.FromConfig = codex
				s.write(claude, `{"mcpServers":{"notion":{"command":"postgres-local"}}}`)
			}
			before, original := s.tree(web), s.read(claude)
			for _, preview := range []bool{true, false} {
				o.DryRun = preview
				rep, err := Adopt(o)
				s.mentions(err, "notion", filepath.Base(claude), "config.toml", "different names")
				conflict := func(c audit.ShadowConflict) bool { return c.Code == "server_name_conflict" }
				if !errors.Is(err, renderer.ErrRefused) || !strings.Contains(rep.Audit.InTheWay, "different names") ||
					!slices.ContainsFunc(rep.Audit.Conflicts, conflict) {
					t.Fatalf("expected a refusal in review and connect: %v, %s", err, rep.Audit.InTheWay)
				}
				if which == "account" && (!strings.Contains(err.Error(), "account") || strings.Contains(err.Error(), "example-only")) {
					t.Fatal("explain the different accounts without the key")
				}
				s.same("after refusal", s.tree(web), before)
				if s.read(claude) != original {
					t.Fatal("Claude's settings changed")
				}
			}
		})
	}
}

func TestCatalogSelectionCannotReplaceAnInlineKey(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	file := filepath.Join(web, ".mcp.json")
	const original = `{"mcpServers":{"notion":{"url":"https://mcp.notion.com/mcp","headers":{"Authorization":"Bearer example-only"}}}}`
	s.write(file, original)
	_, err := Adopt(s.options(web, takeover, with("notion")))
	s.mentions(err, "notion", ".mcp.json", "account")
	if s.read(file) != original || strings.Contains(err.Error(), "example-only") {
		t.Fatal("a key was replaced or printed")
	}
}
