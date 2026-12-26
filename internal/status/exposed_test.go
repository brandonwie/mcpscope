package status

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// Version 0.3 wrote its access token into files that Git sees, and only doctor said so. Only the service asks Git,
// so status has it from there: it has no time for a Git command in every repository.
func TestGitSeesTheToken(t *testing.T) {
	folder := func() manifest.RepoConfig { return manifest.RepoConfig{Path: t.TempDir(), Vendors: []string{"claude"}} }
	home, path := fixture(t, &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"api-server": folder(), "docs-site": folder(), "web-app": folder()}})
	stub(t, home, map[string]http.HandlerFunc{
		"/healthz": reply(strings.TrimSuffix(upToDate, "}") + `,"unwritten":[
			{"repo":"api-server","folders":1,"problem":"~/api-server/.mcp.json: Git sees this file with the access token of MCPScope in it, because .gitignore has the rule !.mcp.json in line 1","repair":"mcpscope adopt ~/api-server --claude-local-fallback","exposed":1},
			{"repo":"docs-site","folders":2,"problem":"~/docs-site/.codex/config.toml: Git tracks this file with the access token of MCPScope in it, so MCPScope does not change it","repair":"git -C ~/docs-site rm --cached -f .codex/config.toml && mcpscope adopt ~/docs-site","exposed":2,
				"effect":"Commit the removal afterwards. Git then no longer has the file for anybody."},
			{"repo":"web-app","folders":1,"problem":"~/web app/.mcp.json: Git sees this file with the access token of MCPScope in it, because .gitignore has the rule !*.json in line 3","repair":"mcpscope adopt '/code/web app' --vendors claude --claude-local-fallback","exposed":4}]}`),
		"/api/v1/servers": reply(`{"success":true,"data":{"servers":[]}}`),
	})
	want := []Attention{{
		Code: "git_sees_token", Severity: Warning, Repo: "api-server", Command: "mcpscope adopt ~/api-server --claude-local-fallback",
		Title: "Git sees the access token of MCPScope in api-server",
		Detail: "~/api-server/.mcp.json: Git sees this file with the access token of MCPScope in it, because .gitignore has the rule !.mcp.json in line 1. " +
			"Whoever gets a commit with it gets the token too.",
	}, {
		Code: "git_sees_token", Severity: Warning, Repo: "docs-site", Command: "git -C ~/docs-site rm --cached -f .codex/config.toml && mcpscope adopt ~/docs-site",
		Title:  "Git sees the access token of MCPScope in 2 files of docs-site",
		Detail: "~/docs-site/.codex/config.toml: Git tracks this file with the access token of MCPScope in it, so MCPScope does not change it.",
		Effect: "Commit the removal afterwards. Git then no longer has the file for anybody.",
	}, {
		Code: "git_sees_token", Severity: Warning, Repo: "web-app", Command: "mcpscope adopt '/code/web app' --vendors claude --claude-local-fallback",
		Title: "Git sees the access token of MCPScope in 4 files of web-app",
		Detail: "~/web app/.mcp.json: Git sees this file with the access token of MCPScope in it, because .gitignore has the rule !*.json in line 3. " +
			"Whoever gets a commit with it gets the token too.",
	}}
	if got := collect(t, path).Attention; !slices.Equal(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}
