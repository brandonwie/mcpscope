package migrate

import (
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// edit changes a file by hand.
func (s *sandbox) edit(rel, old, new string) {
	s.Helper()
	text := s.read(s.at(rel))
	if !strings.Contains(text, old) {
		s.Fatalf("%s has no %s: %s", rel, old, text)
	}
	s.write(s.at(rel), strings.Replace(text, old, new, 1))
}

// linear of a team: its address in MCPScope has another word than its name.
func (s *sandbox) team(repos map[string]manifest.RepoConfig) {
	s.Helper()
	m := catalog("notion", "linear")
	linear := m.Servers["linear"]
	linear.BrokerID = "linear-team"
	m.Servers["linear"] = linear
	for slug, repo := range repos {
		repo.Path = manifest.ContractHome(s.newRepo(slug))
		m.Repos[slug] = repo
	}
	s.save(m)
	s.update()
}

// An earlier change can have left an entry in a file that MCPScope may not write, or does not write any
// more. Nobody answers for it after the removal, so the report has to name each one.
func TestARemovalNamesEveryEntryThatStays(t *testing.T) {
	all := []string{"agy", "claude", "codex", "opencode"}
	leads := regexp.MustCompile(`/s/linear-team|"--server",\s*"linear"`)
	for name, tc := range map[string]struct {
		repo  manifest.RepoConfig
		setup func(s *sandbox)
		left  map[string]string // file and reason
	}{
		"an agent that left a file of Git": {
			manifest.RepoConfig{Vendors: []string{"claude", "codex"}, Servers: on("notion", "linear")},
			func(s *sandbox) {
				s.git(s.at("web-app"), "add", "-f", ".mcp.json")
				_, _, err := s.setAgents("web-app", "codex")
				s.must(err)
			},
			map[string]string{"web-app/.mcp.json": "Git tracks this file with the access token of MCPScope in it, so MCPScope does not change it"},
		},
		"an entry that somebody changed, after the server left the list": {
			manifest.RepoConfig{Vendors: all, Servers: on("notion", "linear")},
			func(s *sandbox) {
				s.edit("web-app/.opencode/opencode.json", `"linear": {`, `"linear": {"timeout": 30000,`)
				m := s.settings()
				delete(m.Repos["web-app"].Servers, "linear")
				s.save(m)
				s.update()
			},
			map[string]string{"web-app/.opencode/opencode.json": "somebody changed the entry linear after MCPScope wrote it"},
		},
		"an entry that somebody changed": {
			manifest.RepoConfig{Vendors: all, Servers: on("notion", "linear")},
			func(s *sandbox) {
				s.edit("web-app/.codex/config.toml", "[mcp_servers.linear]\n", "[mcp_servers.linear]\nenabled = false\n")
				s.edit("web-app/.mcp.json", `"linear": {`, `"linear": {"timeout": 30000,`)
			},
			map[string]string{
				"web-app/.codex/config.toml": "somebody changed the entry linear after MCPScope wrote it",
				"web-app/.mcp.json":          "somebody changed the entry linear after MCPScope wrote it",
			},
		},
		"an entry with another name": {
			manifest.RepoConfig{Vendors: all, Servers: on("notion", "linear")},
			func(s *sandbox) {
				s.edit("web-app/.mcp.json", `"linear": {`, `"linear-mine": {`)
				s.update() // the one of MCPScope comes back beside it
				s.edit("web-app/.codex/config.toml", "[mcp_servers.linear]\n", "[mcp_servers.linear-mine]\n")
			},
			map[string]string{
				"web-app/.codex/config.toml": "the entry linear-mine leads to it too, and MCPScope did not give it this name",
				"web-app/.mcp.json":          "the entry linear-mine leads to it too, and MCPScope did not give it this name",
			},
		},
		"files that MCPScope has no record of": {
			manifest.RepoConfig{Vendors: all, Servers: on("notion", "linear")},
			func(s *sandbox) { s.must(os.Remove(s.at(".mcpscope/state/receipts/web-app.json"))) },
			nil,
		},
		"a repository that is read only now": {
			manifest.RepoConfig{Vendors: []string{"claude", "opencode"}, Servers: on("linear")},
			func(s *sandbox) {
				m := s.settings()
				web := m.Repos["web-app"]
				web.Vendors, web.Servers = []string{}, map[string]manifest.ServerToggle{}
				m.Repos["web-app"] = web
				s.save(m)
				s.edit("web-app/.mcp.json", "{", "{ // my note")
			},
			map[string]string{
				"web-app/.mcp.json":               "so MCPScope cannot edit it without losing something",
				"web-app/.opencode/opencode.json": "MCPScope does not write this file for web-app any more",
			},
		},
		"a file of Git beside Claude Code's own settings": {
			manifest.RepoConfig{Vendors: []string{"claude"}, Servers: on("notion", "linear")},
			func(s *sandbox) {
				s.git(s.at("web-app"), "add", "-f", ".mcp.json")
				s.write(s.at(".claude.json"), `{}`)
				s.change(func(m *manifest.Manifest) {
					web := m.Repos["web-app"]
					web.ClaudeLocalFallback = true
					m.Repos["web-app"] = web
				})
				if !leads.MatchString(s.read(s.at(".claude.json"))) {
					s.Fatal("Claude Code's own settings do not have the server")
				}
			},
			map[string]string{"web-app/.mcp.json": "Git tracks this file with the access token of MCPScope in it, so MCPScope does not change it"},
		},
		"a server of the user with the same name": {
			manifest.RepoConfig{Vendors: []string{"claude"}, Servers: on("notion")},
			func(s *sandbox) {
				s.edit("web-app/.mcp.json", `"mcpServers": {`, `"mcpServers": { "linear": {"command": "my-linear"},`)
				s.write(s.at("web-app/.opencode/opencode.json"), `{"mcp": {"servers": {"linear": {"type": "local", "command": ["my-linear"]}}}} // mine`)
			},
			nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.team(map[string]manifest.RepoConfig{"web-app": tc.repo, "docs-site": {Vendors: []string{"claude"}, Servers: on("notion")}})
			tc.setup(s)
			before := s.tree(s.home)
			dry, err := RemoveServer(RemoveOptions{ManifestPath: s.path, StateDir: s.state, Server: "linear", DryRun: true})
			s.must(err)
			s.same("after the dry run", s.tree(s.home), before)
			rep := s.remove("linear")
			if !reflect.DeepEqual(dry.Left, rep.Left) {
				t.Errorf("the dry run says %+v, the removal %+v", dry.Left, rep.Left)
			}
			var named []string
			for _, note := range rep.Left {
				rel := strings.TrimPrefix(note.Path, s.home+"/")
				if want := tc.left[rel]; want == "" || !strings.Contains(note.Reason, want) {
					t.Errorf("%s: %q, want %q", rel, note.Reason, want)
				}
				named = append(named, note.Path)
			}
			if len(named) != len(tc.left) {
				t.Errorf("the report names %q", named)
			}
			for path, text := range s.tree(s.home) {
				if stays := leads.MatchString(text) && !strings.Contains(path, "/receipts/"); stays != slices.Contains(named, path) {
					t.Errorf("an entry is in %s: %v, and the report says %v\n%s", path, stays, !stays, text)
				}
			}
			s.takeBack(rep.BackupID)
			if srv := s.settings().Servers["linear"]; srv.BrokerID != "linear-team" {
				t.Errorf("the server is not back: %+v", srv)
			}
		})
	}
}

// A Git command that runs right now keeps MCPScope out of a folder only for a moment, so nobody has to take
// the entries there out by hand.
func TestARemovalWhileGitWorks(t *testing.T) {
	s := newSandbox(t)
	s.spread("sentry", sentry)
	lock := s.at("web-app/.git/index.lock")
	s.write(lock, "")
	left := s.remove("sentry").Left
	if len(left) != 4 || slices.ContainsFunc(left, func(note FileNote) bool { return note.Repair != "mcpscope render" }) {
		t.Errorf("%+v", left)
	}
	s.must(os.Remove(lock))
	s.update()
	for path, text := range s.tree(s.at("web-app")) {
		if entryOf("sentry").MatchString(text) {
			t.Errorf("%s still has it: %s", path, text)
		}
	}
}

// Files of agents that do not have the server stay as they are, also when they are out of date.
func TestARemovalLooksOnlyForItsServer(t *testing.T) {
	s := newSandbox(t)
	s.team(map[string]manifest.RepoConfig{
		"web-app":   {Vendors: []string{"claude"}, Servers: on("linear")},
		"docs-site": {Vendors: []string{"claude"}, Servers: on("notion")},
	})
	s.edit("docs-site/.mcp.json", `"notion": {`, `"notion": {"timeout": 30000,`)
	before := s.tree(s.at("docs-site"))
	rep := s.remove("linear")
	if len(rep.Left) > 0 || !slices.Equal(rep.Repos, []string{"web-app"}) {
		t.Errorf("%+v", rep)
	}
	s.same("a repository without the server", s.tree(s.at("docs-site")), before)
	for _, item := range s.backup(rep.BackupID).Items {
		if strings.HasPrefix(item.OriginalPath, s.at("docs-site")) {
			t.Errorf("the backup has %s", item.OriginalPath)
		}
	}
	if _, err := renderer.Render(s.settings(), renderer.Options{StateDir: s.state}); err != nil {
		t.Error(err)
	}
}
