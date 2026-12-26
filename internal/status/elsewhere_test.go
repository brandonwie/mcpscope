package status

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// otherApps returns the status of two repositories in a home folder with these settings of T3 Code and of
// Codex. A text that is empty makes no file. WEB in them is the folder of web-app.
func otherApps(t *testing.T, t3, codex string, change func(home string, m *manifest.Manifest)) *Snapshot {
	t.Helper()
	on := map[string]manifest.ServerToggle{"notion": {Enabled: true}, "playwright": {Enabled: true}, "github": {Enabled: true}, "linear": {}}
	m := &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{
			"notion":     {Transport: "http", URL: "https://notion.example.com/mcp"},
			"linear":     {Transport: "http", URL: "https://linear.example.com/mcp"},
			"sentry":     {Transport: "http", URL: "https://sentry.example.com/mcp"},
			"github":     {Transport: "http", URL: "https://github.example.com/mcp", AuthTier: "vendor_managed"},
			"playwright": {Transport: "stdio", Command: "npx"},
		},
		Repos: map[string]manifest.RepoConfig{
			"web-app":   {Path: "$HOME/web-app", Vendors: []string{"claude", "codex"}, Servers: on},
			"docs-site": {Path: "$HOME/docs-site", Vendors: []string{"agy", "opencode"}, Servers: map[string]manifest.ServerToggle{"sentry": {Enabled: true}}},
		},
	}
	home, path := fixture(t, m)
	home, err := filepath.EvalSymlinks(home) // Codex knows the folders by their real names
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"web-app", "docs-site"} {
		if err := os.Mkdir(filepath.Join(home, slug), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for file, text := range map[string]string{".t3/userdata/settings.json": t3, ".codex/config.toml": codex} {
		if text != "" {
			put(t, filepath.Join(home, file), strings.ReplaceAll(text, "WEB", filepath.Join(home, "web-app")))
		}
	}
	if change != nil {
		change(home, m)
		if err := manifest.Save(path, m); err != nil {
			t.Fatal(err)
		}
	}
	return collect(t, path)
}

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// about returns the rows with these codes, one line for each.
func about(items []Attention, codes ...string) (rows []string) {
	for _, a := range items {
		if slices.Contains(codes, a.Code) {
			if a.Effect != "" {
				a.Detail += " + " + a.Effect
			}
			rows = append(rows, strings.Join([]string{a.Code, a.Severity, a.Server, a.Repo, a.Title, a.Detail, a.Action, a.Command}, "|"))
		}
	}
	return rows
}

const (
	offInT3 = "off_in_t3code|info|notion||notion is turned off in T3 Code|Agents in T3 Code do not load it in web-app. Turn it on there: Settings > Tools > Found in your agents.||"
	ownInT3 = "also_in_t3code|warning|notion||T3 Code has its own notion|Agents in T3 Code use that one, so the switches of MCPScope do not count there. Take it out or rename it in T3 Code: Settings > Tools.||"
)

func TestServersInT3Code(t *testing.T) {
	const address, command = `{"transport": {"type": "http", "url": "https://private.example.com/mcp?key=private"}}`, `{"transport": {"type": "stdio", "command": "private"}}`
	vendors := func(slug string, agents ...string) func(string, *manifest.Manifest) {
		return func(_ string, m *manifest.Manifest) {
			repo := m.Repos[slug]
			repo.Vendors = agents
			m.Repos[slug] = repo
		}
	}
	gateway := func(_ string, m *manifest.Manifest) {
		m.Repos["web-app"].Servers["notion"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
	}
	liveOwn := strings.Replace(ownInT3, "also_in_t3code", "gateway_in_t3code", 1)
	liveOwn = strings.Replace(liveOwn, "its own notion", "its own mcpscope in place of the Live gateway for notion", 1)
	both := func(home string, m *manifest.Manifest) {
		gateway(home, m)
		vendors("docs-site", "codex")(home, m)
		m.Repos["docs-site"].Servers["notion"] = manifest.ServerToggle{Enabled: true}
	}
	paused := func(home string, _ *manifest.Manifest) {
		put(t, filepath.Join(home, "state", "kills.json"), `{"notion": true}`)
	}
	for name, tc := range map[string]struct {
		t3     string
		change func(string, *manifest.Manifest)
		want   []string
	}{
		"no T3 Code":              {"", nil, nil},
		"nothing set there":       {`{}`, nil, nil},
		"settings that are cut":   {`{"disabledAgentMcpServers": ["notion"]`, nil, nil},
		"off there":               {`{"disabledAgentMcpServers": ["notion"]}`, nil, []string{offInT3}},
		"off there and here":      {`{"disabledAgentMcpServers": ["linear"]}`, nil, nil},
		"off there, not known":    {`{"disabledAgentMcpServers": ["figma"]}`, nil, nil},
		"off there and paused":    {`{"disabledAgentMcpServers": ["notion"]}`, paused, nil},
		"the agent signs in":      {`{"disabledAgentMcpServers": ["github"]}`, nil, nil},
		"only for other agents":   {`{"disabledAgentMcpServers": ["sentry"]}`, nil, nil},
		"for another agent here":  {`{"disabledAgentMcpServers": ["notion"]}`, vendors("web-app", "agy", "opencode"), nil},
		"read only":               {`{"disabledAgentMcpServers": ["notion"]}`, vendors("web-app"), nil},
		"the folder is gone":      {`{"disabledAgentMcpServers": ["notion"]}`, func(home string, _ *manifest.Manifest) { _ = os.Remove(filepath.Join(home, "web-app")) }, nil},
		"through the gateway":     {`{"disabledAgentMcpServers": ["mcpscope"]}`, gateway, []string{strings.Replace(offInT3, "agents.||", "agents. It is called mcpscope there.||", 1)}},
		"not through the gateway": {`{"disabledAgentMcpServers": ["mcpscope"]}`, nil, nil},
		"its name does not count": {`{"disabledAgentMcpServers": ["notion"]}`, gateway, nil},
		"off here for Claude": {`{"disabledAgentMcpServers": ["notion"]}`, func(_ string, m *manifest.Manifest) {
			srv := m.Servers["notion"]
			srv.Vendors = []string{"agy"}
			m.Servers["notion"] = srv
		}, nil},

		"its own":                      {`{"mcpServers": {"notion": ` + address + `}}`, nil, []string{ownInT3}},
		"its own, and on the list":     {`{"mcpServers": {"notion": ` + address + `}, "disabledAgentMcpServers": ["notion"]}`, nil, []string{ownInT3}},
		"its own is off":               {`{"mcpServers": {"notion": {"enabled": false, "transport": {"type": "http"}}}}`, nil, nil},
		"its own, off here":            {`{"mcpServers": {"linear": ` + address + `}}`, nil, nil},
		"its own, paused here":         {`{"mcpServers": {"notion": ` + address + `}}`, paused, []string{ownInT3}},
		"its own, for other agents":    {`{"mcpServers": {"sentry": ` + address + `}}`, nil, nil},
		"its own, through the gateway": {`{"mcpServers": {"notion": ` + address + `}}`, gateway, nil},
		"its own gateway":              {`{"mcpServers":{"mcpscope":` + address + `}}`, gateway, []string{liveOwn}},
		"gateway only in a project": {`{"projectSettingsOverrides":{"p1":{"mcpServers":{"mcpscope":` + address + `}}}}`, gateway,
			[]string{strings.Replace(liveOwn, "use that one,", "use that one in at least one project,", 1)}},
		"a command in place of the gateway": {`{"mcpServers":{"mcpscope":` + command + `}}`, gateway,
			[]string{strings.Replace(liveOwn, "Agents in T3 Code use", "Claude Code in T3 Code uses", 1)}},
		"a command and only Codex gets the gateway": {`{"mcpServers":{"mcpscope":` + command + `}}`, func(home string, m *manifest.Manifest) {
			gateway(home, m)
			vendors("web-app", "codex")(home, m)
		}, nil},
		"both names taken":             {`{"mcpServers":{"notion":` + address + `,"mcpscope":` + address + `}}`, both, []string{ownInT3, liveOwn}},
		"native off and gateway taken": {`{"disabledAgentMcpServers":["notion"],"mcpServers":{"mcpscope":` + address + `}}`, both, []string{liveOwn, strings.Replace(offInT3, "web-app", "docs-site", 1)}},
		"both names off": {`{"disabledAgentMcpServers":["notion","mcpscope"]}`, both,
			[]string{strings.Replace(strings.Replace(offInT3, "web-app", "docs-site and web-app", 1), "agents.||", "agents. Turn on both notion and mcpscope there.||", 1)}},
		"the repo has no gateway": {`{"mcpServers":{"mcpscope":` + address + `}}`, func(home string, m *manifest.Manifest) {
			gateway(home, m)
			repo := m.Repos["web-app"]
			repo.Gateway = new(bool)
			m.Repos["web-app"] = repo
		}, nil},
		"native taken and gateway off": {`{"disabledAgentMcpServers":["mcpscope"],"mcpServers":{"notion":` + address + `}}`, both,
			[]string{ownInT3, strings.Replace(offInT3, "agents.||", "agents. It is called mcpscope there.||", 1)}},
		"its own in a project": {`{"projectSettingsOverrides": {"p1": {"mcpServers": {"notion": ` + address + `}}}}`, nil, []string{strings.Replace(ownInT3, "use that one,", "use that one in at least one project,", 1)}},
		"a command there, an address here": {`{"mcpServers": {"notion": ` + command + `}}`, nil,
			[]string{strings.Replace(ownInT3, "Agents in T3 Code use", "Claude Code in T3 Code uses", 1)}},
		"a command there, an address here, only Codex": {`{"mcpServers": {"notion": ` + command + `}}`, vendors("web-app", "codex"), nil},
		"an address for only Codex":                    {`{"mcpServers": {"notion": ` + address + `}}`, vendors("web-app", "codex"), []string{ownInT3}},
		"a command there and here":                     {`{"mcpServers": {"playwright": ` + command + `}}`, vendors("web-app", "codex"), []string{strings.ReplaceAll(ownInT3, "notion", "playwright")}},
	} {
		t.Run(name, func(t *testing.T) {
			s := otherApps(t, tc.t3, "", tc.change)
			if got := about(s.Attention, "off_in_t3code", "also_in_t3code", "gateway_in_t3code"); !slices.Equal(got, tc.want) {
				t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
			}
			raw, err := json.Marshal(s)
			if err != nil || strings.Contains(string(raw), "private") || len(tc.want) == 0 && strings.Contains(string(raw), "T3 Code") {
				t.Errorf("%v: %s", err, raw)
			}
		})
	}
}

// Only a change in the settings file can turn the gateway off while a server still needs it.
func TestAGatewayThatIsOff(t *testing.T) {
	const (
		off = "gateway_off|warning||web-app|No agent gets notion in web-app|The gateway is off. Agents need it for live servers." +
			" + After the command, new sessions get notion without the gateway.||mcpscope toggle web-app notion on --exposure native"
		both = "gateway_off|warning||web-app|No agent gets notion and sentry in web-app|The gateway is off. Agents need it for live servers." +
			" + After the command, new sessions get notion and sentry without the gateway.||mcpscope toggle web-app notion on --exposure native" +
			" && mcpscope toggle web-app sentry on --exposure native"
	)
	live := manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
	repo := func(change func(*manifest.RepoConfig)) func(string, *manifest.Manifest) {
		return func(_ string, m *manifest.Manifest) {
			repo := m.Repos["web-app"]
			repo.Gateway, repo.Servers["notion"] = new(bool), live
			change(&repo)
			m.Repos["web-app"] = repo
		}
	}
	as := func(*manifest.RepoConfig) {}
	for name, tc := range map[string]struct {
		change func(string, *manifest.Manifest)
		want   []string
	}{
		"on":                {repo(func(r *manifest.RepoConfig) { r.Gateway = nil }), nil},
		"off":               {repo(as), []string{off}},
		"two servers":       {repo(func(r *manifest.RepoConfig) { r.Servers["sentry"] = live }), []string{both}},
		"no live server":    {repo(func(r *manifest.RepoConfig) { r.Servers["notion"] = manifest.ServerToggle{Enabled: true} }), nil},
		"its switch is off": {repo(func(r *manifest.RepoConfig) { r.Servers["notion"] = manifest.ServerToggle{Exposure: "gateway"} }), nil},
		"read only":         {repo(func(r *manifest.RepoConfig) { r.Vendors = nil }), nil},
		"paused": {func(home string, m *manifest.Manifest) {
			repo(as)(home, m)
			put(t, filepath.Join(home, "state", "kills.json"), `{"notion": true}`)
		}, nil},
		"the folder is gone": {func(home string, m *manifest.Manifest) {
			repo(as)(home, m)
			if err := os.Remove(filepath.Join(home, "web-app")); err != nil {
				t.Fatal(err)
			}
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			s := otherApps(t, "", "", tc.change)
			if got := about(s.Attention, "gateway_off"); !slices.Equal(got, tc.want) {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
			if misses := slices.Contains(s.missedIn("notion"), "web-app"); misses && tc.want != nil {
				t.Error("agents there also notice every other problem of notion")
			}
		})
	}
}

func TestCodexWithoutTrust(t *testing.T) {
	const (
		other   = "[projects.\"/dev/other\"]\ntrust_level = \"trusted\"\n"
		refused = "[projects.\"WEB\"]\ntrust_level = \"untrusted\"\n"
		row     = "codex_not_trusted|info||web-app|Codex does not use the servers of web-app|"
		ignores = row + "It ignores the settings of a folder that it does not trust. Codex asks for that in a terminal, and other apps do not.||mcpscope trust web-app"
		saidNo  = row + "You told Codex not to trust the folder, so it ignores the settings in it.||mcpscope trust web-app"
	)
	repo := func(change func(*manifest.RepoConfig)) func(string, *manifest.Manifest) {
		return func(_ string, m *manifest.Manifest) {
			repo := m.Repos["web-app"]
			change(&repo)
			m.Repos["web-app"] = repo
		}
	}
	for name, tc := range map[string]struct {
		t3, codex string
		change    func(string, *manifest.Manifest)
		want      []string
	}{
		"no settings of Codex":  {"", "", nil, nil},
		"broken settings":       {"", "model = \n", nil, nil},
		"nobody has answered":   {"", other, nil, []string{ignores}},
		"with T3 Code":          {"{}", other, nil, []string{strings.Replace(ignores, "other apps", "other apps such as T3 Code", 1)}},
		"a person said no":      {"{}", refused, nil, []string{saidNo}},
		"trusted":               {"{}", strings.Replace(refused, "untrusted", "trusted", 1), nil, nil},
		"Codex does it itself":  {"", "sandbox_mode = \"workspace-write\"\n", nil, nil},
		"not for Codex":         {"", other, repo(func(r *manifest.RepoConfig) { r.Vendors = []string{"claude"} }), nil},
		"read only":             {"", other, repo(func(r *manifest.RepoConfig) { r.Vendors = nil }), nil},
		"nothing is on":         {"", other, repo(func(r *manifest.RepoConfig) { r.Servers = map[string]manifest.ServerToggle{"notion": {}} }), nil},
		"only agents' own ones": {"", other, repo(func(r *manifest.RepoConfig) { r.Servers = map[string]manifest.ServerToggle{"github": {Enabled: true}} }), nil},
		"through the gateway": {"", other, repo(func(r *manifest.RepoConfig) {
			r.Servers = map[string]manifest.ServerToggle{"notion": {Enabled: true, Exposure: "gateway"}}
		}), []string{ignores}},
		"the folder is gone": {"", other, func(home string, _ *manifest.Manifest) { _ = os.Remove(filepath.Join(home, "web-app")) }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			if got := about(otherApps(t, tc.t3, tc.codex, tc.change).Attention, "codex_not_trusted"); !slices.Equal(got, tc.want) {
				t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
			}
		})
	}
}

// What other apps do is no fault of the servers, and it does not hide a problem that MCPScope has.
func TestTextWithOtherApps(t *testing.T) {
	s := otherApps(t, `{"disabledAgentMcpServers": ["playwright"], "mcpServers": {"notion": {"transport": {"type": "http"}}}}`, "model = \"gpt-5-codex\"\n", nil)
	s.BrokerReachable, s.installed = true, true
	for i := range s.Catalog {
		if row := &s.Catalog[i]; row.OAuthStatus != "" {
			row.OAuthStatus, row.ToolCount = "authenticated", 5
		}
	}
	for i := range s.Repos {
		for k := range s.Repos[i].Servers {
			if sv := &s.Repos[i].Servers[k]; sv.OAuthStatus != "" {
				sv.OAuthStatus = "authenticated"
			}
		}
	}
	s.Attention = attention(s)
	got := text(s, "", false)
	for _, want := range []string{
		"1 thing needs your attention.\n\n  ! T3 Code has its own notion\n",
		"in T3 Code: Settings > Tools.\n\n  - playwright is turned off in T3 Code\n", // no command, and no empty line for it
		"Found in your agents.\n\n  - Codex does not use the servers of web-app\n",
		"\n    mcpscope trust web-app\n\n",
		"  on   notion      signed in       5 tools\n",
		"  on   playwright  local\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in\n%s", want, got)
		}
	}
	s.Repos = slices.DeleteFunc(s.Repos, func(r Repo) bool { return r.Slug != "docs-site" })
	if got := text(s, "docs-site", false); !strings.HasPrefix(got, "Everything works in docs-site.\n") {
		t.Errorf("another repository:\n%s", got)
	}
}

func TestPauseOnlyReachesLiveUsesOfADirectCommand(t *testing.T) {
	s := otherApps(t, `{"disabledAgentMcpServers":["playwright"]}`, "", func(home string, m *manifest.Manifest) {
		srv := m.Servers["playwright"]
		srv.StdioMode, srv.AllowDaemonStdio = "direct", true
		m.Servers["playwright"] = srv
		m.Repos["docs-site"].Servers["playwright"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
		put(t, filepath.Join(home, "state", "kills.json"), `{"playwright": true}`)
	})
	for _, r := range s.Repos {
		for _, sv := range r.Servers {
			if sv.Name == "playwright" && sv.Killed != (r.Slug == "docs-site") {
				t.Errorf("paused in %s: %v", r.Slug, sv.Killed)
			}
		}
	}
	if !slices.ContainsFunc(s.Attention, func(a Attention) bool {
		return a.Code == "server_paused" && !strings.Contains(a.Title, "everywhere") && strings.Contains(a.Detail, "web-app") &&
			strings.Contains(a.Detail, "Turn it off") && a.Repos != nil && slices.Equal(*a.Repos, []string{"docs-site"})
	}) {
		t.Errorf("missing the exception for web-app: %+v", s.Attention)
	}
	if !slices.ContainsFunc(s.Attention, func(a Attention) bool {
		return a.Code == "off_in_t3code" && a.Repos != nil && slices.Equal(*a.Repos, []string{"web-app"})
	}) {
		t.Error("T3 Code still hides the direct command")
	}
	s.Repos = slices.DeleteFunc(s.Repos, func(r Repo) bool { return r.Slug != "web-app" })
	if strings.Contains(text(s, "web-app", false), "paused for Live") {
		t.Error("the Live pause has no effect in web-app")
	}
}

func TestT3CodeNamesOnlyRepositoriesUsingTheAffectedEntry(t *testing.T) {
	for name, slug := range map[string]string{"notion": "web-app", "mcpscope": "docs-site"} {
		s := otherApps(t, `{"disabledAgentMcpServers":["`+name+`"]}`, "", func(_ string, m *manifest.Manifest) {
			repo := m.Repos["docs-site"]
			repo.Vendors = []string{"codex"}
			repo.Servers["notion"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
			m.Repos["docs-site"] = repo
		})
		if !slices.ContainsFunc(s.Attention, func(a Attention) bool {
			return a.Code == "off_in_t3code" && a.Repos != nil && slices.Equal(*a.Repos, []string{slug}) && strings.Contains(a.Detail, slug)
		}) {
			t.Errorf("%s should name only %s", name, slug)
		}
	}
}
