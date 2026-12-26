package renderer

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// changed returns a copy of the manifest with a change in web-app.
func (r *sharedRepo) changed(change func(m *manifest.Manifest, repo *manifest.RepoConfig)) *manifest.Manifest {
	r.t.Helper()
	raw, err := json.Marshal(r.m)
	if err != nil {
		r.t.Fatal(err)
	}
	var m manifest.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		r.t.Fatal(err)
	}
	repo := m.Repos["web-app"]
	change(&m, &repo)
	m.Repos["web-app"] = repo
	return &m
}

func (r *sharedRepo) turn(name string, toggle manifest.ServerToggle) *manifest.Manifest {
	return r.changed(func(_ *manifest.Manifest, repo *manifest.RepoConfig) { repo.Servers[name] = toggle })
}

// T16 and T26: a refusal said only that something is foreign or tracked, and one such file
// blocked every switch of the repository.
func TestRefusalNamesEachFileTheReasonAndTheRepair(t *testing.T) {
	r := newSharedRepo(t)
	r.render(Options{})
	moved := strings.Replace(r.read(".mcp.json"), "http://127.0.0.1:8787/mcp/r/web-app/s/notion", "https://mcp.notion.com/mcp", 1)
	r.write(".mcp.json", moved)
	r.write(".codex/config.toml", strings.Replace(r.read(".codex/config.toml"), "[mcp_servers.notion]\n", "[mcp_servers.notion]\ntool_timeout_sec = 9\n", 1))
	r.write(".opencode/opencode.json", "{\n  // mine\n}")
	runGit(t, r.dir, "add", "-f", agyConfig)

	rep, err := Render(r.m, Options{})
	if err != nil || !rep.Refused {
		t.Fatalf("%+v %v", rep, err)
	}
	err = rep.RefusedError()
	if !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}
	for _, want := range []string{
		"these 4 files",
		"~/web-app/.mcp.json: somebody changed the entry notion after MCPScope wrote it. Repair it with: mcpscope adopt ~/web-app --takeover-foreign\n",
		"~/web-app/.codex/config.toml: somebody changed the entry notion after MCPScope wrote it. Repair it with: mcpscope adopt ~/web-app --takeover-foreign\n",
		"~/web-app/.agents/plugins/mcpscope-repo: Git tracks this file with the access token of MCPScope in it, so MCPScope does not change it. " +
			"The command takes OpenCode out of web-app and replaces entries that MCPScope did not write, after a backup. " +
			"Repair it with: git -C ~/web-app rm --cached -f " + agyConfig + " && mcpscope adopt ~/web-app --vendors claude,codex,agy --takeover-foreign\n",
		"~/web-app/.opencode/opencode.json: it is not plain JSON (it has comments or an error), so MCPScope cannot edit it without losing something. Repair it with: mcpscope adopt ~/web-app --vendors claude,codex,agy",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q:\n%v", want, err)
		}
	}
	if ok := (&Report{Actions: []Action{{Status: "updated"}}}).RefusedError(); ok != nil {
		t.Errorf("nothing was refused: %v", ok)
	}

	// The service switches a server off without any file.
	if rep, err := RenderChange(r.m, r.turn("notion", manifest.ServerToggle{}), "web-app", Options{DryRun: true}); err != nil || rep.Refused || len(rep.Actions) != 0 {
		t.Errorf("a switch that needs no file is blocked: %+v %v", rep, err)
	}
	// Through the gateway, the agents need other files, and then each of them is in the way.
	if rep, err := RenderChange(r.m, r.turn("notion", manifest.ServerToggle{Enabled: true, Exposure: "gateway"}), "web-app", Options{DryRun: true}); err != nil || !rep.Refused {
		t.Errorf("%+v %v", rep, err)
	}
	// A server for one agent needs only the file of that agent.
	if err := os.Remove(filepath.Join(r.dir, ".opencode/opencode.json")); err != nil {
		t.Fatal(err)
	}
	next := r.changed(func(m *manifest.Manifest, repo *manifest.RepoConfig) {
		m.Servers["linear"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.linear.app/mcp", BrokerID: "linear", AuthTier: "broker", Vendors: []string{"opencode"}}
		repo.Servers["linear"] = manifest.ServerToggle{Enabled: true}
	})
	rep, err = RenderChange(r.m, next, "web-app", Options{EnsureExclude: true})
	if err != nil || rep.Refused || len(rep.Actions) != 1 || !strings.Contains(r.read(".opencode/opencode.json"), "/s/linear") {
		t.Errorf("%+v %v", rep, err)
	}
	if r.read(".mcp.json") != moved {
		t.Error("a refused file changed")
	}
}

// Codex keeps the table of a command that is off, so another command needs its file too.
func TestAnotherCommandReachesTheTableThatIsOff(t *testing.T) {
	r := newSharedRepo(t)
	r.m.Servers["postgres-local"] = manifest.ServerConfig{Transport: "stdio", StdioMode: "direct", Command: "postgres-mcp"}
	r.m.Repos["web-app"].Servers["postgres-local"] = manifest.ServerToggle{Enabled: true}
	r.render(Options{})
	r.m = r.turn("postgres-local", manifest.ServerToggle{})
	r.render(Options{})
	next := r.changed(func(m *manifest.Manifest, _ *manifest.RepoConfig) {
		m.Servers["postgres-local"] = manifest.ServerConfig{Transport: "stdio", StdioMode: "direct", Command: "postgres-mcp-2"}
	})
	rep, err := RenderChange(r.m, next, "web-app", Options{EnsureExclude: true})
	if err != nil || len(rep.Actions) != 1 || !strings.Contains(r.read(".codex/config.toml"), "enabled = false\ncommand = \"postgres-mcp-2\"\n") {
		t.Errorf("%+v %v\n%s", rep, err, r.read(".codex/config.toml"))
	}
}

// An agent has one entry for everything behind the gateway, so a switch there needs no file. For Codex it
// did, and then a file that a person had changed was in the way.
func TestASwitchBehindTheGatewayNeedsNoFile(t *testing.T) {
	r := newSharedRepo(t)
	r.m.Servers["linear"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.linear.app/mcp", BrokerID: "linear", AuthTier: "broker"}
	r.m.Repos["web-app"].Servers["notion"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
	r.render(Options{})
	r.write(".codex/config.toml", strings.Replace(r.read(".codex/config.toml"), "[mcp_servers.mcpscope]\n", "[mcp_servers.mcpscope]\ntool_timeout_sec = 9\n", 1))
	for _, toggle := range []manifest.ServerToggle{{Enabled: true, Exposure: "gateway"}, {Exposure: "gateway"}} {
		next := r.turn("linear", toggle)
		if rep, err := RenderChange(r.m, next, "web-app", Options{DryRun: true}); err != nil || rep.Refused || len(rep.Actions) != 0 {
			t.Errorf("%+v: %+v %v", toggle, rep, err)
		}
		r.m = next
	}
	if rep, err := RenderChange(r.m, r.turn("linear", manifest.ServerToggle{Enabled: true}), "web-app", Options{DryRun: true}); err != nil || !rep.Refused {
		t.Errorf("its own entry needs the file: %+v %v", rep, err)
	}
}

// Codex puts its own settings and the file of a repository together. With a command for a server in
// one of them and an address in the other, it does not start there. Nobody was told.
func TestAChangeThatWouldStopCodexIsRefused(t *testing.T) {
	r := newSharedRepo(t)
	r.render(Options{})
	command := manifest.ServerConfig{Transport: "stdio", Command: "linear-mcp"}
	plain := manifest.ServerConfig{Transport: "stdio", StdioMode: "direct", Command: "linear-mcp"}
	address := manifest.ServerConfig{Transport: "http", URL: "https://mcp.linear.app/mcp", BrokerID: "linear", AuthTier: "broker"}
	forClaude := address
	forClaude.Vendors = []string{"claude"}
	add := func(srv manifest.ServerConfig, on bool) *manifest.Manifest {
		return r.changed(func(m *manifest.Manifest, repo *manifest.RepoConfig) {
			m.Servers["linear"], repo.Servers["linear"] = srv, manifest.ServerToggle{Enabled: on}
		})
	}
	theirCommand, theirAddress := "command = \"linear-mcp\"\n", "url = \"https://mcp.linear.app/mcp\"\n"
	was := r.read(".mcp.json") + r.read(".codex/config.toml")
	for _, c := range []struct {
		name, table string
		next        *manifest.Manifest
		reason      string
	}{
		{"an address", theirCommand, add(address, true), "it has a command for linear, and MCPScope has an address for it"},
		{"a command that is off in Codex", "enabled = false\n" + theirCommand, add(address, true), "it has a command for linear, and MCPScope has an address for it"},
		{"a command", theirAddress, add(command, true), "it has an address for linear, and MCPScope has a command for it"},
		{"a command that is off", theirAddress, add(plain, false), "it has an address for linear, and MCPScope has a command for it"},
		{"the same address", theirAddress, add(address, true), ""},
		{"another command", theirCommand, add(command, true), ""},
		{"a server that is not for Codex", theirCommand, add(forClaude, true), ""},
		{"settings that nobody can read", "command = ", add(address, true), ""},
	} {
		r.write("../.codex/config.toml", "[mcp_servers.linear]\n"+c.table)
		rep, err := RenderChange(r.m, c.next, "web-app", Options{EnsureExclude: true})
		if err != nil || rep.Refused != (c.reason != "") {
			t.Errorf("%s: %+v %v", c.name, rep, err)
			continue
		}
		if c.reason == "" {
			r.render(Options{}) // as it was before
			continue
		}
		want := "this file:\n  ~/.codex/config.toml: " + c.reason + ". Codex does not start in a folder with both. Repair it with: codex mcp remove linear"
		if err := rep.RefusedError(); !strings.HasSuffix(err.Error(), want) {
			t.Errorf("%s: %v", c.name, err)
		}
		if r.read(".mcp.json")+r.read(".codex/config.toml") != was {
			t.Errorf("%s: a file changed", c.name)
		}
	}

	// The user can add the command later. That does not keep MCPScope from doing other changes.
	r.m = add(address, true)
	r.write("../.codex/config.toml", "[mcp_servers.linear]\n"+theirCommand)
	r.render(Options{})
	rep, err := RenderChange(r.m, r.turn("notion", manifest.ServerToggle{Enabled: true, Exposure: "gateway"}), "web-app", Options{EnsureExclude: true})
	if err != nil || rep.Refused || strings.Contains(r.read(".codex/config.toml"), "/s/notion") {
		t.Errorf("%+v %v", rep, err)
	}
}

func TestAnAgentThatLeavesLosesOnlyMCPScopesEntries(t *testing.T) {
	r := newSharedRepo(t)
	files := r.ownFiles()
	r.render(Options{Takeover: true})
	next := r.changed(func(_ *manifest.Manifest, repo *manifest.RepoConfig) { repo.Vendors = []string{"claude", "agy"} })
	claude := r.read(".mcp.json")
	rep, err := RenderChange(r.m, next, "web-app", Options{EnsureExclude: true})
	if err != nil || rep.Refused {
		t.Fatalf("%+v %v", rep, err)
	}
	for _, rel := range []string{".codex/config.toml", ".opencode/opencode.json"} {
		if r.read(rel) != files[rel] {
			t.Errorf("%s is not as it was before: %s", rel, r.read(rel))
		}
	}
	if r.read(".mcp.json") != claude {
		t.Error("the file of an agent that stays changed")
	}
	exclude := r.read(".git/info/exclude")
	if strings.Contains(exclude, "opencode") || !strings.Contains(exclude, "/.mcp.json\n") {
		t.Errorf("wrong exclude lines: %q", exclude)
	}
}

// Somebody can turn an entry of MCPScope into one of their own. Then it stays.
func TestCleanKeepsAnEntryThatNoLongerLeadsToMCPScope(t *testing.T) {
	r := newSharedRepo(t)
	r.render(Options{})
	for _, rel := range r.configs {
		text := strings.Replace(r.read(rel), "http://127.0.0.1:8787/mcp/r/web-app/s/notion", "https://mcp.notion.com/mcp", 1)
		r.write(rel, strings.Replace(text, "/mcp/r/web-app/gateway", "/mcp/r/web-app/gateway?mine", 1))
	}
	rep := r.clean()
	for _, rel := range r.configs {
		if text := r.read(rel); !strings.Contains(text, "mcp.notion.com") || strings.Contains(text, "127.0.0.1") {
			t.Errorf("%s: %s", rel, text)
		}
		if !strings.Contains(r.read(".git/info/exclude"), strings.TrimSuffix(rel, "/mcp_config.json")+"\n") {
			t.Errorf("Git sees %s, and the access token is still in that entry", rel)
		}
	}
	if note := rep.Actions[0].Detail; !strings.Contains(note, "kept the entry notion") {
		t.Errorf("the report does not say so: %+v", rep.Actions)
	}
}

func TestCleanSaysWhatItMustLeave(t *testing.T) {
	r := newSharedRepo(t)
	r.render(Options{})
	runGit(t, r.dir, "add", "-f", ".mcp.json")
	r.write(".opencode/opencode.json", "// mine\n"+r.read(".opencode/opencode.json"))
	rep, err := CleanRepo(r.m, "web-app")
	if err != nil || !rep.Refused {
		t.Fatalf("%+v %v", rep, err)
	}
	err = rep.RefusedError()
	for _, want := range []string{"Git tracks this file with the access token of MCPScope in it, so MCPScope does not change it, so the entries of MCPScope stay in it. " +
		"Take them out before the next commit, or take the file out of Git with: git -C ~/web-app rm --cached -f .mcp.json.", "opencode.json: it is not plain JSON"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q is missing in: %v", want, err)
		}
	}
	if _, err := os.Stat(filepath.Join(r.dir, ".codex")); !os.IsNotExist(err) {
		t.Error("one file in the way kept the others from being cleaned")
	}
	if exclude := r.read(".git/info/exclude"); !strings.Contains(exclude, "/.opencode/opencode.json\n") {
		t.Error("Git sees the file that still has the access token")
	} else if strings.Contains(exclude, "/.codex/config.toml") {
		t.Error("the line for a clean file is still there")
	}
}

// Some people keep the settings of an agent in a repository, and have a link to them in their home folder. What
// MCPScope wrote there for this repository counted for all their work, and it had the access token.
func TestSettingsForAllWork(t *testing.T) {
	const codex, openCode = ".codex/config.toml", ".opencode/opencode.json"
	link := func(r *sharedRepo, rel, from string) {
		r.must(os.MkdirAll(filepath.Dir(filepath.Join(r.home, from)), 0o755))
		r.must(os.Symlink(filepath.Join(r.dir, rel), filepath.Join(r.home, from)))
	}
	for name, c := range map[string]struct {
		file, others string
		share        func(r *sharedRepo)
	}{
		"a link to the folder of Codex":    {codex, "claude,agy,opencode", func(r *sharedRepo) { link(r, ".codex", ".codex") }},
		"a link to the file of Codex":      {codex, "claude,agy,opencode", func(r *sharedRepo) { link(r, codex, codex) }},
		"CODEX_HOME":                       {codex, "claude,agy,opencode", func(r *sharedRepo) { t.Setenv("CODEX_HOME", filepath.Join(r.dir, ".codex")) }},
		"a link to the folder of OpenCode": {openCode, "claude,codex,agy", func(r *sharedRepo) { link(r, ".opencode", ".config/opencode") }},
	} {
		for _, connected := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				r := newSharedRepo(t)
				t.Setenv("XDG_CONFIG_HOME", "")
				own := r.ownFiles()[c.file]
				if connected { // the owner did it later
					r.render(Options{})
				}
				c.share(r)
				before := r.read(c.file)
				rep, err := Render(r.m, r.opts)
				a := r.about(rep, c.file)
				if err != nil || a.Status != "refused_foreign" || a.Repair != "mcpscope adopt ~/web-app --vendors "+c.others || r.read(c.file) != before ||
					a.Detail != "the agent uses this file for all your work, so it cannot have the servers of one repository" {
					t.Errorf("%+v %v: %s", a, err, r.read(c.file))
				}
				if text := r.read(".mcp.json"); !strings.Contains(text, "/mcp/r/web-app/") {
					t.Errorf("the other agents: %s", text)
				}
				r.clean()
				if text := r.read(c.file); text != own {
					t.Errorf("after the clean: %s", text)
				}
			})
		}
	}
}

func TestAFolderWithoutGitIsRefusedInWords(t *testing.T) {
	r := newSharedRepo(t)
	if err := os.Rename(filepath.Join(r.dir, ".git"), filepath.Join(r.home, "gone")); err != nil {
		t.Fatal(err)
	}
	rep, err := Render(r.m, Options{})
	if err != nil || !rep.Refused || rep.Actions[0].Status != "refused_no_git" || !strings.Contains(rep.RefusedError().Error(), "not a Git repository") {
		t.Fatalf("%+v %v", rep, err)
	}
	// What MCPScope wrote while there was a Git repository can still go away.
	if err := os.Rename(filepath.Join(r.home, "gone"), filepath.Join(r.dir, ".git")); err != nil {
		t.Fatal(err)
	}
	r.render(Options{})
	if err := os.Rename(filepath.Join(r.dir, ".git"), filepath.Join(r.home, "gone")); err != nil {
		t.Fatal(err)
	}
	r.clean()
	if _, err := os.Stat(filepath.Join(r.dir, ".mcp.json")); !os.IsNotExist(err) {
		t.Error("the file stayed", err)
	}
}

// T13, for a folder below the root that version 0.3 connected: the exclude line did not
// match, so Git offered the file with the access token for a commit.
func TestConfigBelowTheRootIsHiddenFromGit(t *testing.T) {
	r := newSharedRepo(t)
	repo := r.m.Repos["web-app"]
	repo.Path = "$HOME/web-app/services/api server"
	r.m.Repos["web-app"] = repo
	if err := os.MkdirAll(filepath.Join(r.dir, "services/api server"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.render(Options{})
	if text := r.read(".git/info/exclude"); !strings.Contains(text, "\n/services/api server/.mcp.json\n") {
		t.Errorf("%s", text)
	}
}

func TestShellPath(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	for path, want := range map[string]string{
		"/home/me/dev/web-app": "~/dev/web-app",
		"/home/me/my app":      "'/home/me/my app'",
		"/srv/it's":            `'/srv/it'\''s'`,
		"/srv/web-app":         "/srv/web-app",
		"/home/me":             "/home/me",
	} {
		if got := ShellPath(path); got != want {
			t.Errorf("ShellPath(%s) = %s, want %s", path, got, want)
		}
	}
}

// B3 writes its files as a whole, so entries that MCPScope adds there would vanish without a word.
// Codex had this check already.
func TestFilesOfB3AreTakenOverOnlyAfterAReview(t *testing.T) {
	r := newSharedRepo(t)
	for _, rel := range []string{".mcp.json", agyConfig} {
		r.write(rel, `{"_comment": "b3-generated: do not edit", "mcpServers": {"postgres-local": `+r.postgres+`}}`)
	}
	rep, err := Render(r.m, Options{})
	if err != nil {
		t.Fatal(err)
	}
	refused := map[string]Action{}
	for _, a := range rep.Actions {
		if a.refused() {
			refused[strings.TrimPrefix(a.Path, r.dir+"/")] = a
		}
	}
	for _, rel := range []string{".mcp.json", agyConfig} {
		if a := refused[rel]; a.Detail != "B3 manages this file" || !strings.HasSuffix(a.Repair, "--takeover-foreign") {
			t.Errorf("%s: %+v", rel, a)
		}
	}
	r.render(Options{Takeover: true})
	r.render(Options{}) // B3 no longer claims the files
	for _, rel := range []string{".mcp.json", agyConfig} {
		if text := r.read(rel); strings.Contains(text, "b3-generated") || !strings.Contains(text, r.postgres) {
			t.Errorf("%s: %s", rel, text)
		}
	}
}

// The error of the system named a temporary file that nobody knows.
func TestAWriteErrorNamesTheFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write everywhere")
	}
	r := newSharedRepo(t)
	if err := os.Mkdir(filepath.Join(r.dir, ".codex"), 0o500); err != nil {
		t.Fatal(err)
	}
	_, err := Render(r.m, Options{})
	if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), "cannot change ~/web-app/.codex/config.toml: ") || !strings.HasSuffix(err.Error(), ". Allow it with: chmod u+rwx ~/web-app/.codex") {
		t.Fatal(err)
	}
}

// A file that MCPScope cannot open, and a file where a folder belongs, ended in the words of the system
// without a way out.
func TestFilesThatCannotBeOpenedHaveARepair(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read everything")
	}
	r := newSharedRepo(t)
	r.write(".mcp.json", "{}")
	r.chmod(".mcp.json", 0)
	r.write(".codex", "x")
	r.write(".agents", "x")
	r.write(".opencode/opencode.json", "{}")
	r.chmod(".opencode", 0)
	t.Cleanup(func() { r.chmod(".opencode", 0o755) })
	rep, err := Render(r.m, Options{Takeover: true})
	if err != nil || !rep.Refused {
		t.Fatalf("%+v %v", rep, err)
	}
	for _, want := range []string{
		"these 4 files",
		"~/web-app/.mcp.json: MCPScope may not read this file. Repair it with: chmod u+rw ~/web-app/.mcp.json\n",
		"~/web-app/.codex: it is a file, and a folder has to be here. Repair it with: mv -n ~/web-app/.codex ~/web-app/.codex-old\n",
		"~/web-app/.agents: it is a file, and a folder has to be here. Repair it with: mv -n ~/web-app/.agents ~/web-app/.agents-old\n",
		"~/web-app/.opencode/opencode.json: MCPScope may not read this file. Repair it with: chmod u+rwx ~/web-app/.opencode",
	} {
		if text := rep.RefusedError().Error(); !strings.Contains(text, want) {
			t.Errorf("the refusal does not say %q:\n%s", want, text)
		}
	}
	rep, err = CleanRepo(r.m, "web-app")
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{".mcp.json", ".opencode/opencode.json"} {
		if a := r.about(rep, rel); a.Detail != "MCPScope may not read this file, so the entries of MCPScope can still be in it" {
			t.Errorf("%+v", a)
		}
	}
}

// A link that leads to itself, a folder in the place of a file, and a damaged file with servers that have
// to move: they ended in the words of the system, and no other file got written.
func TestAFileThatNobodyCanReadIsRefused(t *testing.T) {
	damaged := "it is not plain JSON (it has comments or an error), so MCPScope cannot take over the servers in it"
	for _, tc := range []struct {
		name         string
		do           func(*sharedRepo)
		path, reason string
	}{
		{"a link to itself", func(r *sharedRepo) { r.link(".mcp.json", ".mcp.json") },
			".mcp.json", "MCPScope cannot read this file (too many levels of symbolic links)"},
		{"a folder", func(r *sharedRepo) { r.write(pluginDir+"/plugin.json/notes.txt", "x") },
			pluginDir + "/plugin.json", "MCPScope cannot read this file (it is a folder and not a file)"},
		{"the plugin of B3", func(r *sharedRepo) { r.write(b3PluginDir+"/mcp_config.json", "{") },
			b3PluginDir + "/mcp_config.json", damaged},
		{"the plugin of B3 with a server twice", func(r *sharedRepo) {
			r.write(b3PluginDir+"/mcp_config.json", `{"mcpServers": {"figma": {"command": "my-figma"}, "figma": {"command": "our-figma"}}}`)
		}, b3PluginDir + "/mcp_config.json", "it has the entry figma twice, so MCPScope cannot take over the servers in it"},
		{"what an old version kept", func(r *sharedRepo) {
			r.write(".local/mcpscope/claude.mcp.json", `{"_comment":"mcpscope-generated: old","mcpServers":{}}`)
			r.write(".local/mcpscope/claude.passthrough.json", "[]")
			r.link(".local/mcpscope/claude.mcp.json", ".mcp.json")
		}, ".local/mcpscope/claude.passthrough.json", "it is not a JSON object, so MCPScope cannot take over the servers in it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newSharedRepo(t)
			tc.do(r)
			rep, err := Render(r.m, Options{Takeover: true})
			if err != nil || !rep.Refused {
				t.Fatalf("%+v %v", rep, err)
			}
			if a := r.about(rep, tc.path); a.Detail != tc.reason || !strings.HasPrefix(a.Repair, "mcpscope adopt ~/web-app --takeover-foreign --vendors ") {
				t.Errorf("%+v", a)
			}
			if !strings.Contains(r.read(OpenCodeConfigRel), "/mcp/r/") {
				t.Error("another agent did not get its file")
			}
			rep, err = CleanRepo(r.m, "web-app")
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range rep.Actions {
				if a.Repair != "" {
					t.Errorf("nobody wants to connect while cleaning: %+v", a)
				}
			}
			if _, err := os.Stat(filepath.Join(r.dir, OpenCodeConfigRel)); !os.IsNotExist(err) {
				t.Error("the file of another agent stayed", err)
			}
		})
	}
}
