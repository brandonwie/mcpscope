package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/renderer"
)

func TestAgentsOfARepository(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	web := filepath.Join(home, "web-app")
	worktree := filepath.Join(home, "elsewhere", "feature")
	addWorktree(t, web, worktree)
	t.Chdir(web)
	succeeds(t, "agents", "Claude Code and Codex get the servers of web-app. Antigravity and OpenCode do not.\nTo choose, name all that should get them: mcpscope agents claude codex agy opencode --repo web-app\n")
	succeeds(t, "render")
	writeFile(t, ".codex/config.toml", readFile(t, ".codex/config.toml")+"\n[mcp_servers.figma]\nurl = \"https://figma.example.com/mcp\"\n")

	// A worktree belongs to its repository. An agent that comes needs no other command.
	t.Chdir(worktree)
	succeeds(t, "agents opencode claude,agy", "Claude Code, Antigravity and OpenCode get the servers of web-app. Codex does not.\n",
		"Antigravity and OpenCode can use them in new sessions.", "Codex loses them in new sessions. Its own servers stay.")
	if got := readManifest(t, path).Repos["web-app"].Vendors; !slices.Equal(got, []string{"agy", "claude", "opencode"}) {
		t.Errorf("the agents are %v", got)
	}
	for _, dir := range []string{web, worktree} {
		for _, file := range []string{".mcp.json", ".agents/plugins/mcpscope-repo/mcp_config.json", renderer.OpenCodeConfigRel} {
			if text := readFile(t, filepath.Join(dir, file)); !strings.Contains(text, "linear") {
				t.Errorf("%s in %s has no linear:\n%s", file, dir, text)
			}
		}
	}
	if text := readFile(t, filepath.Join(web, ".codex/config.toml")); strings.Contains(text, "linear") || !strings.Contains(text, "figma") {
		t.Errorf("Codex has to keep only its own server:\n%s", text)
	}

	succeeds(t, "agents claude agy opencode", "web-app has exactly these agents already, so nothing changed.")
	res := decode[struct {
		Repo                   string
		Agents, Added, Removed []string
		Render                 struct{ Actions []any }
	}](t, succeeds(t, "agents claude codex --repo web-app --json"))
	if res.Repo != "web-app" || !slices.Equal(res.Agents, []string{"claude", "codex"}) || !slices.Equal(res.Added, []string{"codex"}) ||
		!slices.Equal(res.Removed, []string{"agy", "opencode"}) || len(res.Render.Actions) == 0 {
		t.Errorf("the report is %+v", res)
	}
	if _, err := os.Stat(filepath.Join(worktree, renderer.OpenCodeConfigRel)); !os.IsNotExist(err) {
		t.Errorf("the worktree still has the file for OpenCode: %v", err)
	}
}

func TestAgentsThatCannotCome(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "adopt mobile-app --shadow")
	const readOnly = "mobile-app is connected read only, so its agents get nothing from MCPScope. To change that: mcpscope adopt ~/mobile-app"
	refuses(t, "agents claude --repo mobile-app", readOnly)
	succeeds(t, "agents --repo mobile-app", readOnly)
	refuses(t, "agents claude --repo api-server", "mcpscope adopt ~/api-server")

	// Each file has its reason, and each way to go on works as it stands.
	succeeds(t, "render")
	writeFile(t, "docs-site/.codex/config.toml", "[mcp_servers.linear]\nurl = \"https://linear.example.com/mcp\"\n")
	const takeover = "mcpscope adopt ~/docs-site --vendors claude,codex --takeover-foreign"
	refuses(t, "agents claude codex --repo docs-site", "~/docs-site/.codex/config.toml: it already has the entry linear, and MCPScope did not write it.",
		"\nTo leave Codex out: mcpscope agents claude --repo docs-site\nTo let MCPScope write them, after a backup: "+takeover)
	succeeds(t, "agents claude --repo docs-site", "nothing changed")
	out, err := captureRun(t, strings.Fields("agents claude codex --repo docs-site --json")...)
	if res := decode[agentsReport](t, out); err == nil || !res.Render.Refused || len(res.Added) > 0 || !slices.Equal(res.Agents, []string{"claude"}) {
		t.Errorf("the refused change printed %s (%v)", out, err)
	}
	succeeds(t, strings.TrimPrefix(takeover, "mcpscope "))
	if got := readManifest(t, path).Repos["docs-site"].Vendors; !slices.Equal(got, []string{"claude", "codex"}) {
		t.Errorf("the agents are %v", got)
	}

	git(t, "docs-site", "add", "-f", ".mcp.json")
	succeeds(t, "agents codex --repo docs-site", "Claude Code loses them in new sessions. Its own servers stay.\n  But Claude Code still reads ~/docs-site/.mcp.json: Git tracks this file")
	const local = "mcpscope adopt ~/docs-site --vendors claude,codex --claude-local-fallback"
	refuses(t, "agents claude codex --repo docs-site", "~/docs-site/.mcp.json: Git tracks this file, so MCPScope does not change it.",
		"\nTo leave Claude Code out: mcpscope agents codex --repo docs-site\nTo use your own Claude Code settings instead of the shared file: "+local)
	succeeds(t, strings.TrimPrefix(local, "mcpscope "))
}
