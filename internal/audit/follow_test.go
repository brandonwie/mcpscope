package audit_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

var commandRe = regexp.MustCompile(`mcpscope (?:adopt|render) [^\x60\n]+`)

// place is a home folder with one repository.
type place struct {
	home, repo, state string
}

// connect does what `mcpscope adopt` does for the repository.
func (p place) connect(t *testing.T, opts migrate.AdoptOptions) {
	t.Helper()
	opts.RepoPath = p.repo
	if err := p.adopt(opts); err != nil {
		t.Fatal(err)
	}
}

func (p place) adopt(opts migrate.AdoptOptions) error {
	opts.ManifestPath, opts.StateDir, opts.Confirm = filepath.Join(p.state, "manifest.json"), p.state, []string{"prune", "worktree"}
	_, err := migrate.Adopt(opts)
	return err
}

func (p place) load(t *testing.T) *manifest.Manifest {
	t.Helper()
	m, err := manifest.Load(filepath.Join(p.state, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// run does what the command line does with a command that a text names.
func (p place) run(t *testing.T, command string) error {
	t.Helper()
	words := strings.Fields(command)[1:]
	flags := map[string]string{}
	for i, word := range words {
		if strings.HasPrefix(word, "--") {
			flags[word] = "true"
			if i+1 < len(words) && !strings.HasPrefix(words[i+1], "--") {
				flags[word] = words[i+1]
			}
		}
	}
	if words[0] == "render" {
		rep, err := renderer.Render(p.load(t), renderer.Options{RepoFilter: flags["--repo"], EnsureExclude: true, StateDir: p.state})
		if err == nil && rep.Refused {
			return errors.New("the renderer refused a file")
		}
		return err
	}
	opts := migrate.AdoptOptions{
		RepoPath: words[1], TakeoverForeign: flags["--takeover-foreign"] != "", PruneGlobal: flags["--prune-global"] != "",
		ClaudeLocalFallback: flags["--claude-local-fallback"] != "", ShadowOnly: flags["--shadow"] != "",
	}
	if agents := flags["--vendors"]; agents != "" {
		opts.Vendors = strings.Split(agents, ",")
	}
	return p.adopt(opts)
}

// Somebody who follows a review must not end in an error, or in front of the same message again. So
// this runs every command that a review names, each in a new copy of the folder, and looks again.
func TestEveryAdviceWorks(t *testing.T) {
	claudeOnly := migrate.AdoptOptions{TakeoverForeign: true, Vendors: []string{"claude"}}
	everybody := migrate.AdoptOptions{TakeoverForeign: true}
	connected := func(opts migrate.AdoptOptions, then func(t *testing.T, p place)) func(t *testing.T, p place) {
		return func(t *testing.T, p place) {
			write(t, filepath.Join(p.repo, ".mcp.json"), mcpJSON(notionEntry))
			p.connect(t, opts)
			then(t, p)
		}
	}
	change := func(rel, from, to string) func(t *testing.T, p place) {
		return func(t *testing.T, p place) {
			raw, err := os.ReadFile(filepath.Join(p.repo, rel))
			if err != nil || !strings.Contains(string(raw), from) {
				t.Fatalf("%q is not in %s: %v", from, raw, err)
			}
			write(t, filepath.Join(p.repo, rel), strings.ReplaceAll(string(raw), from, to))
		}
	}
	do := func(step setup) func(t *testing.T, p place) {
		return func(t *testing.T, p place) {
			if err := step(p.repo); err != nil {
				t.Fatal(err)
			}
		}
	}
	files := func(files map[string]string, then ...setup) func(t *testing.T, p place) {
		return func(t *testing.T, p place) {
			for rel, body := range files {
				write(t, filepath.Join(p.home, rel), body)
			}
			do(all(then...))(t, p)
		}
	}
	const linearEntry = `"linear":{"type":"http","url":"https://mcp.linear.app/mcp"}`
	for _, tc := range []struct {
		name     string
		prepare  func(t *testing.T, p place)
		commands int    // in the explanation and in the conflicts, each one once
		code     string // of a conflict that the commands solve
	}{
		{"an entry of another repository", connected(claudeOnly, change(".mcp.json", "/r/web-app/", "/r/api-server/")), 1, "wrong_broker_endpoint"},
		{"an address of an older version", connected(everybody, change(".mcp.json", "/mcp/r/web-app/s/notion", "/mcp/notion")), 1, "legacy_broker_endpoint"},
		{"an entry that goes around MCPScope", connected(claudeOnly, change(".mcp.json", `"notion":`, linearEntry+`,"notion":`)), 1, "direct_url_bypassing_broker"},
		{"a global copy", connected(everybody, func(t *testing.T, p place) {
			write(t, filepath.Join(p.home, ".claude.json"), mcpJSON(notionEntry))
		}), 1, "global_direct_shadows_or_duplicates"},
		{"an entry of Claude Code for the folder", connected(claudeOnly, func(t *testing.T, p place) {
			write(t, filepath.Join(p.home, ".claude.json"), `{"projects":{"`+p.repo+`":`+mcpJSON(notionEntry)+`}}`)
		}), 1, "claude_project_entry_shadows"},
		{"an emptied file", connected(everybody, func(t *testing.T, p place) {
			write(t, filepath.Join(p.repo, ".mcp.json"), "")
		}), 1, ""},
		{"a deleted file", connected(everybody, do(remove(".mcp.json"))), 1, ""},
		{"a link in place of a file", connected(claudeOnly, func(t *testing.T, p place) {
			do(all(remove(".mcp.json"), link("mine.json", ".mcp.json")))(t, p)
			write(t, filepath.Join(p.repo, "mine.json"), mcpJSON(postgresEntry))
		}), 1, ""},

		{"a global copy", files(map[string]string{"web-app/.mcp.json": mcpJSON(notionEntry), ".claude.json": mcpJSON(notionEntry)}), 1, "global_direct_shadows_or_duplicates"},
		{"a global copy next to a shared file", files(map[string]string{"web-app/.mcp.json": mcpJSON(notionEntry), ".codex/config.toml": "[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n"}, share(".mcp.json")), 3, ""},
		{"an entry of Claude Code for the folder", func(t *testing.T, p place) {
			write(t, filepath.Join(p.repo, ".mcp.json"), mcpJSON(notionEntry))
			write(t, filepath.Join(p.home, ".claude.json"), `{"projects":{"`+p.repo+`":`+mcpJSON(notionEntry)+`}}`)
		}, 1, "claude_project_entry_shadows"},
		{"a shared file", files(map[string]string{"web-app/.mcp.json": mcpJSON(notionEntry)}, share(".mcp.json")), 2, "git_tracked_team_config"},
		{"a shared file next to an own one", files(map[string]string{"web-app/.mcp.json": mcpJSON(notionEntry), "web-app/.codex/config.toml": codexRemote}, share(".mcp.json")), 2, ""},
		{"a file of B3", files(map[string]string{"web-app/.codex/config.toml": "# b3-managed-mcp-ids-v1: notion\n[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n"}), 1, "foreign_managed_stub"},
		{"a file of B3 in another folder of Antigravity", files(map[string]string{"web-app/_agents/plugins/b3-repo-mcp/mcp_config.json": `{"mcpServers":{"notion":{"serverUrl":"https://mcp.notion.com/mcp"}}}`}), 0, ""},
		{"a linked folder", files(nil, link("mine", ".agents")), 1, ""},
		{"a server that would stop Codex", files(map[string]string{"web-app/.mcp.json": mcpJSON(notionEntry), ".codex/config.toml": "[mcp_servers.notion]\ncommand = \"notion-mcp\"\n"}), 1, ""},
		{"a shared file in a worktree", files(nil, func(repo string) error { return inWorktree(t, ".codex/config.toml", codexLocal, share(".codex"))(repo) }), 1, ""},
	} {
		prepare := func(t *testing.T) (place, string, []any) {
			home := isolatedHome(t)
			p := place{home, newRepo(t, filepath.Join(home, "web-app")), manifest.DefaultStateDir()}
			if err := manifest.Save(filepath.Join(p.state, "manifest.json"), newManifest(nil)); err != nil {
				t.Fatal(err)
			}
			tc.prepare(t, p)
			got := review(t, p.repo, p.load(t))
			return p, got["explanation"].(string), got["conflicts"].([]any)
		}
		t.Run(tc.name, func(t *testing.T) {
			_, text, conflicts := prepare(t)
			advice := text
			for _, c := range conflicts {
				advice += fmt.Sprintf("\n%v", c.(map[string]any)["remediation"])
			}
			commands := slices.Compact(slices.Sorted(slices.Values(commandRe.FindAllString(advice, -1))))
			if len(commands) != tc.commands {
				t.Fatalf("got %d commands, want %d: %q\n%s", len(commands), tc.commands, commands, advice)
			}
			for _, command := range commands {
				p, before, _ := prepare(t)
				agents := p.load(t).Repos["web-app"].Vendors
				if err := p.run(t, command); err != nil {
					t.Errorf("%s: %v", command, err)
					continue
				}
				got := review(t, p.repo, p.load(t))
				after, _ := got["explanation"].(string)
				if got["in_manifest"] != true || after == before || strings.Contains(after, " But ") {
					t.Errorf("after %s: %s", command, after)
				}
				for _, c := range got["conflicts"].([]any) {
					if c := c.(map[string]any); c["code"] == tc.code && c["severity"] != "info" {
						t.Errorf("after %s: %v", command, c["message"])
					}
				}
				if now := p.load(t).Repos["web-app"].Vendors; agents != nil && !slices.Equal(now, agents) {
					t.Errorf("%s: it was connected for %v, and now it is for %v", command, agents, now)
				}
			}
		})
	}
}
