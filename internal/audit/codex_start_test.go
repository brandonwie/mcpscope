package audit_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// A repository that an older version connected can keep Codex from starting, and so can a server that the
// person adds to the settings of Codex later. The review of it said that everything points to MCPScope.
func TestReviewTellsThatCodexDoesNotStart(t *testing.T) {
	home := isolatedHome(t)
	webApp, docs := newRepo(t, filepath.Join(home, "web-app")), newRepo(t, filepath.Join(home, "docs-site"))
	worktree := filepath.Join(home, "web-app-fix")
	git(t, "-C", webApp, "worktree", "add", "-q", "-b", "fix", worktree)
	const ours, command = "[mcp_servers.notion]\nurl = \"http://127.0.0.1:8787/mcp/r/web-app/s/notion\"\n", "[mcp_servers.notion]\ncommand = \"notion-mcp\"\n"
	for dir, slug := range map[string]string{webApp: "web-app", worktree: "web-app", docs: "docs-site"} {
		write(t, filepath.Join(dir, ".codex", "config.toml"), strings.Replace(ours, "web-app", slug, 1))
	}
	noGateway, on := false, map[string]manifest.ServerToggle{"notion": {Enabled: true}}
	m := newManifest(map[string]manifest.RepoConfig{
		"web-app":   {Path: webApp, Vendors: []string{"codex"}, Servers: on, Gateway: &noGateway},
		"docs-site": {Path: docs, Vendors: []string{"codex"}, Servers: on, Gateway: &noGateway},
	})
	look := func(dir, own string) (text string, rows []string) {
		t.Helper()
		write(t, filepath.Join(home, ".codex", "config.toml"), level(webApp, "trusted")+own)
		r := review(t, dir, m)
		for _, raw := range r["conflicts"].([]any) {
			c := raw.(map[string]any)
			server, _ := c["server"].(string)
			rows = append(rows, strings.Join([]string{c["severity"].(string), c["code"].(string), server, c["message"].(string), c["remediation"].(string)}, "|"))
		}
		return r["explanation"].(string), rows
	}

	text, rows := look(webApp, "")
	if len(rows) != 0 || text != "web-app is already connected. Its config files point to MCPScope. Test a server to be sure." {
		t.Errorf("nothing is wrong yet: %q %q", text, rows)
	}
	text, rows = look(webApp, command)
	if want := "critical|codex_does_not_start|notion|Codex does not start in ~/web-app, because ~/.codex/config.toml has a command for notion and MCPScope has an address for it.|Take notion out of Codex in every folder, with its keys: codex mcp remove notion"; len(rows) != 1 || rows[0] != want {
		t.Errorf("the conflicts are %q, not %q", rows, want)
	}
	if want := "web-app is already connected. But Codex does not start here because of notion."; text != want {
		t.Errorf("the text is %q, not %q", text, want)
	}

	// Codex ignores the settings of this folder, so it starts. It would not after a yes.
	text, rows = look(docs, command)
	if want := "warning|codex_missing_trust_row||Codex does not trust ~/docs-site yet, so it ignores the settings in its .codex/config.toml.|" +
		"First run `codex mcp remove notion`, because Codex would not start there otherwise. That takes notion out of Codex in every folder, with its keys. Open Codex once in that folder and accept its question, or run: mcpscope trust docs-site"; len(rows) != 1 || rows[0] != want {
		t.Errorf("the conflicts are %q, not %q", rows, want)
	}
	if strings.Contains(text, "does not start") {
		t.Errorf("Codex starts there: %q", text)
	}
}
