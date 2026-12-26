package status

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// Codex reads the file in the folder where it starts. So it can stop in a worktree only: there the main folder
// has no file, or Codex does not trust it.
func TestCodexStopsInAWorktree(t *testing.T) {
	const command = "[mcp_servers.notion]\ncommand = \"private\"\n"
	there := strings.Replace(stops, " in web-app", " in a worktree of web-app", 1)
	trustOf := func(folder string) string { return "[projects.\"WEB" + folder + "\"]\ntrust_level = \"trusted\"\n" }
	remove := func(t *testing.T, path string) {
		t.Helper()
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		own    string
		change func(t *testing.T, home string, m *manifest.Manifest)
		want   []string
	}{
		"everywhere": {trustOf("") + command, nil, []string{stops}}, // one row
		"the main folder has no file": {trustOf("") + command, func(t *testing.T, home string, _ *manifest.Manifest) {
			remove(t, filepath.Join(home, "web-app", ".codex"))
		}, []string{there}},
		"only the worktree is trusted": {trustOf("-fix") + command, nil, []string{there}},
		"nobody is trusted":            {command, nil, nil},
		"the worktree has no file": {trustOf("-fix") + command, func(t *testing.T, home string, _ *manifest.Manifest) {
			remove(t, filepath.Join(home, "web-app-fix", ".codex"))
		}, nil},
		"MCPScope leaves the worktrees out": {trustOf("-fix") + command, func(_ *testing.T, _ string, m *manifest.Manifest) {
			repo := m.Repos["web-app"]
			repo.Worktrees = "none"
			m.Repos["web-app"] = repo
		}, nil},
		"the worktree is connected by itself": {trustOf("-fix") + command, func(_ *testing.T, _ string, m *manifest.Manifest) {
			own := m.Repos["web-app"]
			own.Path, own.Worktrees = "$HOME/web-app-fix", "none"
			m.Repos["web-app-fix"] = own
		}, []string{strings.Replace(stops, " in web-app", " in web-app-fix", 1)}},
	} {
		t.Run(name, func(t *testing.T) {
			s := otherApps(t, "", tc.own, func(home string, m *manifest.Manifest) {
				web := filepath.Join(home, "web-app")
				git(t, web, "init", "-q")
				git(t, web, "commit", "-q", "--allow-empty", "-m", "init")
				git(t, web, "worktree", "add", "-q", "-b", "fix", web+"-fix")
				for _, folder := range []string{"web-app", "web-app-fix"} {
					connected(t, home, folder)
				}
				if tc.change != nil {
					tc.change(t, home, m)
				}
			})
			if got := about(s.Attention, "codex_does_not_start"); !slices.Equal(got, tc.want) {
				t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
			}
		})
	}
}

// Many people keep a bare repository in web-app/.bare, with its worktrees beside it. Codex asks once for all of
// them, for the folder web-app. MCPScope looked for the worktree in the answers and said that Codex ignores it.
func TestTheWorktreesOfABareRepository(t *testing.T) {
	for name, own := range map[string]string{"Codex starts": "", "Codex does not start": "[mcp_servers.notion]\ncommand = \"private\"\n"} {
		s := otherApps(t, "", "[projects.\"WEB\"]\ntrust_level = \"trusted\"\n"+own, func(home string, m *manifest.Manifest) {
			web, source := filepath.Join(home, "web-app"), filepath.Join(home, "source")
			if err := os.Mkdir(source, 0o700); err != nil {
				t.Fatal(err)
			}
			git(t, source, "init", "-q", "-b", "main")
			git(t, source, "commit", "-q", "--allow-empty", "-m", "init")
			git(t, home, "clone", "-q", "--bare", source, filepath.Join(web, ".bare"))
			put(t, filepath.Join(web, ".git"), "gitdir: ./.bare\n")
			git(t, web, "worktree", "add", "-q", filepath.Join(web, "main"), "main")
			connected(t, web, "main")
			repo := m.Repos["web-app"]
			repo.Path = "$HOME/web-app/main"
			m.Repos["web-app"] = repo
		})
		var want []string
		if own != "" {
			want = []string{stops}
		}
		if got := about(s.Attention, "codex_does_not_start", "codex_not_trusted"); !slices.Equal(got, want) {
			t.Errorf("%s: got\n  %s\nwant\n  %s", name, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
		}
	}
}

// The file of Codex can stay in several repositories. Each one needs its own command, and a path can have a space.
// Where another repository still gives the server to Codex, one command helps all of them.
func TestFilesOfCodexThatStayed(t *testing.T) {
	const command = "[mcp_servers.notion]\ncommand = \"private\"\n"
	for name, tc := range map[string]struct {
		agents []string // of web-app
		want   string
	}{
		"all":  {[]string{"claude"}, strings.NewReplacer(" in web-app,", " in docs-site and web-app,", "adopt ~/web-app", "adopt '$HOME/docs site' && mcpscope adopt ~/web-app").Replace(stayed)},
		"some": {[]string{"claude", "codex"}, strings.Replace(stops, " in web-app,", " in docs-site and web-app,", 1)},
	} {
		t.Run(name, func(t *testing.T) {
			s := otherApps(t, "", trusted+"[projects.\"HOME/docs site\"]\ntrust_level = \"trusted\"\n"+command, func(home string, m *manifest.Manifest) {
				config := filepath.Join(home, ".codex", "config.toml")
				raw, err := os.ReadFile(config)
				if err != nil {
					t.Fatal(err)
				}
				put(t, config, strings.ReplaceAll(string(raw), "HOME", home))
				web := m.Repos["web-app"]
				m.Repos["docs-site"] = manifest.RepoConfig{Path: "$HOME/docs site", Vendors: []string{"claude"}, Servers: web.Servers}
				web.Vendors = tc.agents
				m.Repos["web-app"] = web
				connected(t, home, "web-app")
				put(t, filepath.Join(home, "docs site", ".codex", "config.toml"), "[mcp_servers.notion]\nurl = \"http://127.0.0.1:8787/mcp/r/docs-site/s/notion\"\n")
			})
			want := []string{os.ExpandEnv(tc.want)}
			if got := about(s.Attention, "codex_does_not_start"); !slices.Equal(got, want) {
				t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
			}
		})
	}
}

// Codex sends its own key to MCPScope, which does not know it. Everything worked here.
func TestCodexHasAnotherKey(t *testing.T) {
	const entry = "[mcp_servers.notion]\nurl = \"https://private.example.com/mcp\"\nbearer_token_env_var = \"NOTION_KEY\"\n"
	want := []string{"own_key_in_codex|warning|notion||Codex has another key for notion|Codex cannot use notion in web-app, because its own settings have a key for it, " +
		"and MCPScope does not know that one. + The command takes notion out of Codex in every folder, with its keys.||codex mcp remove notion"}
	for name, tc := range map[string]struct {
		own  string
		want []string
	}{
		"on":                       {trusted + entry, want},
		"off":                      {trusted + entry + "enabled = false\n", want}, // to write that it is on would only bring an error
		"Codex ignores the folder": {entry, nil},
	} {
		s := otherApps(t, "", tc.own, func(home string, _ *manifest.Manifest) { connected(t, home, "web-app") })
		if got := about(s.Attention, "codex_does_not_start", "own_key_in_codex", "off_in_codex"); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got\n  %s\nwant\n  %s", name, strings.Join(got, "\n  "), strings.Join(tc.want, "\n  "))
		}
	}
}

func TestCodexRefusesOnlyAWorktree(t *testing.T) {
	const settings = "[projects.\"WEB\"]\ntrust_level = \"trusted\"\n[projects.\"WEB fix\"]\ntrust_level = \"untrusted\"\n[projects.\"WEB-own\"]\ntrust_level = \"untrusted\"\n"
	s := otherApps(t, "", settings, func(home string, m *manifest.Manifest) {
		web := filepath.Join(home, "web-app")
		git(t, web, "init", "-q")
		git(t, web, "commit", "-q", "--allow-empty", "-m", "init")
		git(t, web, "worktree", "add", "-q", "-b", "fix", web+" fix")
		git(t, web, "worktree", "add", "-q", "-b", "own", web+"-own")
		m.Repos["mobile-app"] = manifest.RepoConfig{Path: web + "-own", Vendors: []string{"claude"}, Worktrees: "none"}
	})
	if !slices.ContainsFunc(s.Attention, func(a Attention) bool {
		return a.Code == "codex_worktree_refused" && a.Repo == "web-app" && strings.Contains(a.Detail, "web-app fix") &&
			strings.Contains(a.Command, "mcpscope trust '") && strings.HasSuffix(a.Command, "web-app fix'") && !strings.Contains(a.Detail, "web-app-own")
	}) {
		t.Error("missing a trust notice for the worktree")
	}
}
