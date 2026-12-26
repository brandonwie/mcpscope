package status

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

const (
	trusted = "[projects.\"WEB\"]\ntrust_level = \"trusted\"\n"
	stops   = "codex_does_not_start|warning|notion||notion keeps Codex from starting|Codex does not start in web-app, because its own settings have a command for notion and MCPScope has an address for it. + The command takes notion out of Codex in every folder, with its keys.||codex mcp remove notion"
	stayed  = "codex_does_not_start|warning|notion||notion keeps Codex from starting|Codex does not start in web-app, because its own settings have a command for notion and MCPScope left an address for it there. + The command takes that away.||mcpscope adopt ~/web-app"
	leftOut = "off_in_codex|warning|notion||notion is turned off in Codex|The settings of Codex turn it off, so Codex leaves it out in web-app. MCPScope turns it on there when it writes the config files again.||mcpscope render"
)

// connected writes the file of Codex in a repository as MCPScope does it.
func connected(t *testing.T, home, slug string) {
	t.Helper()
	server := func(name, fields string) string { return "[mcp_servers." + name + "]\n" + fields + "\n" }
	address := func(name string) string {
		return server(name, "url = \"http://127.0.0.1:8787/mcp/r/"+slug+"/s/"+name+"\"")
	}
	put(t, filepath.Join(home, slug, ".codex", "config.toml"), address("linear")+address("notion")+address("sentry")+server("playwright", "command = \"npx\""))
}

// Codex puts its own settings and the file of a repository together, key by key. Both ways in which that can
// go wrong were silent: Codex did not start, or it left a server out, and everything worked here.
func TestOwnSettingsOfCodex(t *testing.T) {
	const command, off = "[mcp_servers.notion]\ncommand = \"private\"\n", "[mcp_servers.notion]\nenabled = false\n"
	repo := func(change func(*manifest.RepoConfig)) func(string, *manifest.Manifest) {
		return func(_ string, m *manifest.Manifest) {
			repo := m.Repos["web-app"]
			change(&repo)
			m.Repos["web-app"] = repo
		}
	}
	edit := func(old, new string) func(string, *manifest.Manifest) {
		return func(home string, _ *manifest.Manifest) {
			path := filepath.Join(home, "web-app", ".codex", "config.toml")
			raw, err := os.ReadFile(path)
			if err != nil || !strings.Contains(string(raw), old) {
				t.Fatalf("%v: %s", err, raw)
			}
			put(t, path, strings.Replace(string(raw), old, new, 1))
		}
	}
	turnedOff := repo(func(r *manifest.RepoConfig) {
		r.Servers = map[string]manifest.ServerToggle{"notion": {}, "playwright": {Enabled: true}}
	})
	const before = "codex_not_trusted|info||web-app|Codex does not use the servers of web-app|"
	const order = " Before you change that, take notion out of Codex in every folder, with its keys, or it will not start there.||codex mcp remove notion && mcpscope trust web-app"
	for name, tc := range map[string]struct {
		own    string
		change func(string, *manifest.Manifest)
		want   []string
	}{
		"nothing for a server":        {trusted, nil, nil},
		"a command there":             {trusted + command, nil, []string{stops}},
		"an address there":            {trusted + "[mcp_servers.playwright]\nurl = \"https://private.example.com/mcp\"\n", nil, []string{strings.NewReplacer("notion", "playwright", "a command", "an address", "an address", "a command").Replace(stops)}},
		"in another form":             {trusted + "[mcp_servers]\nnotion = { command = \"private\" }\n", nil, []string{stops}},
		"off here":                    {trusted + command, turnedOff, []string{stops}}, // the table is there all the same
		"two servers":                 {trusted + command + strings.Replace(command, "notion", "linear", 1), nil, []string{strings.ReplaceAll(stops, "notion", "linear"), stops}},
		"both are an address":         {trusted + "[mcp_servers.notion]\nurl = \"https://private.example.com/mcp\"\n", nil, nil},
		"MCPScope wrote no file":      {trusted + command, func(home string, _ *manifest.Manifest) { _ = os.RemoveAll(filepath.Join(home, "web-app", ".codex")) }, nil},
		"another server":              {trusted + strings.Replace(command, "notion", "figma", 1), nil, nil},
		"the agent signs in":          {trusted + strings.Replace(command, "notion", "github", 1), nil, nil},
		"damaged":                     {trusted + command + "[mcp_servers.linear\n", nil, nil},
		"not for Codex":               {trusted + command + off[len("[mcp_servers.notion]\n"):], repo(func(r *manifest.RepoConfig) { r.Vendors = []string{"claude"} }), []string{stayed}},
		"read only":                   {trusted + command, repo(func(r *manifest.RepoConfig) { r.Vendors = nil }), []string{stops}},
		"the folder is gone":          {trusted + command, func(home string, _ *manifest.Manifest) { _ = os.RemoveAll(filepath.Join(home, "web-app")) }, nil},
		"nobody has said yes":         {command, nil, []string{before + "It ignores the settings of a folder that it does not trust." + order}},
		"a person said no":            {strings.Replace(trusted, "trusted", "untrusted", 1) + command, nil, []string{before + "You told Codex not to trust the folder, so it ignores the settings in it." + order}},
		"a command that is off there": {trusted + command + "enabled = false\n", nil, []string{stops}},

		"off there":                         {trusted + off, nil, []string{leftOut}},
		"off there, and the file says on":   {trusted + off, edit("[mcp_servers.notion]\n", "[mcp_servers.notion]\nenabled = true\n"), nil},
		"off there and here":                {trusted + off, turnedOff, nil},
		"off there, and not in the file":    {trusted + off, edit("[mcp_servers.notion]", "[mcp_servers.other]"), nil},
		"off there, and the folder ignored": {off, nil, []string{before + "It ignores the settings of a folder that it does not trust. Codex asks for that in a terminal, and other apps do not.||mcpscope trust web-app"}},
		"on there":                          {trusted + "[mcp_servers.notion]\nenabled = true\n", nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			s := otherApps(t, "", tc.own, func(home string, m *manifest.Manifest) {
				connected(t, home, "web-app")
				if tc.change != nil {
					tc.change(home, m)
				}
			})
			if got := about(s.Attention, "codex_does_not_start", "off_in_codex", "codex_not_trusted"); !slices.Equal(got, tc.want) {
				t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
			}
			if raw, err := json.Marshal(s); err != nil || strings.Contains(string(raw), "private") {
				t.Errorf("%v: %s", err, raw)
			}
		})
	}
}

// One command repairs all repositories, so there is one row. A folder that Codex ignores is not in it.
func TestOneRowForAllRepositories(t *testing.T) {
	const more = "[projects.\"HOME/docs-site\"]\ntrust_level = \"trusted\"\n[projects.\"HOME/api-server\"]\ntrust_level = \"trusted\"\n"
	own := trusted + more + "[mcp_servers.notion]\ncommand = \"notion\"\n[mcp_servers.sentry]\nenabled = false\n"
	s := otherApps(t, "", own, func(home string, m *manifest.Manifest) {
		on := map[string]manifest.ServerToggle{"notion": {Enabled: true}, "sentry": {Enabled: true}}
		for _, slug := range []string{"api-server", "docs-site", "mobile-app", "web-app"} {
			m.Repos[slug] = manifest.RepoConfig{Path: "$HOME/" + slug, Vendors: []string{"claude", "codex"}, Servers: on}
			connected(t, home, slug)
		}
		// The table is there all the same, so Codex does not start there either.
		api := m.Repos["api-server"]
		api.Servers = map[string]manifest.ServerToggle{"notion": {}, "sentry": {Enabled: true}}
		m.Repos["api-server"] = api
		config := filepath.Join(home, ".codex", "config.toml")
		raw, err := os.ReadFile(config)
		if err != nil {
			t.Fatal(err)
		}
		put(t, config, strings.ReplaceAll(string(raw), "HOME", home))
	})
	all := func(row string) string {
		return strings.Replace(row, " in web-app", " in api-server, docs-site and web-app", 1)
	}
	want := []string{all(stops), strings.ReplaceAll(all(leftOut), "notion", "sentry")}
	if got := about(s.Attention, "codex_does_not_start", "off_in_codex"); !slices.Equal(got, want) {
		t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	// The app marks these repositories. It cannot tell them from the server, which is off in one of them.
	raw, err := json.Marshal(s.Attention)
	if err != nil || strings.Count(string(raw), `"repos":["api-server","docs-site","web-app"]`) != len(want) {
		t.Errorf("%v: %s", err, raw)
	}
	if out := text(s, "", false); !strings.Contains(out, "codex mcp remove notion") {
		t.Errorf("the terminal shows\n%s", out)
	}
}

// When MCPScope may not write the file, that is the reason, and writing the files again does not help. The file of
// another agent is no reason.
func TestAFileThatCannotBeWrittenIsTheReason(t *testing.T) {
	r := unwritten("web-app", "mcpscope adopt")
	r.trust, r.leftOut, r.stops = "trusted", []string{"notion"}, []renderer.CodexClash{{Server: "sentry", Own: "a command", Ours: "an address"}}
	r.unwritten.Codex = true
	codes := func(r Repo) (codes []string) {
		for _, a := range attention(online(nil, r)) {
			codes = append(codes, a.Code+" "+a.Server)
		}
		return codes
	}
	if got, want := codes(r), []string{"codex_does_not_start sentry", "files_not_written "}; !slices.Equal(got, want) {
		t.Errorf("%q, not %q", got, want)
	}
	r.unwritten.Codex = false
	if got, want := codes(r), []string{"off_in_codex notion", "codex_does_not_start sentry", "files_not_written "}; !slices.Equal(got, want) {
		t.Errorf("%q, not %q", got, want)
	}
	r.unwritten = broker.Unwritten{}
	if got, want := codes(r), []string{"off_in_codex notion", "codex_does_not_start sentry"}; !slices.Equal(got, want) {
		t.Errorf("%q, not %q", got, want)
	}
}
