package audit_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// What the own settings of Codex do to a server of a repository, besides the plain case that both have it in
// another form. The review said each time that everything points to MCPScope.
func TestReviewReadsTheOwnSettingsOfCodex(t *testing.T) {
	home := isolatedHome(t)
	webApp := newRepo(t, filepath.Join(home, "web-app"))
	worktree := filepath.Join(home, "web-app-fix")
	git(t, "-C", webApp, "worktree", "add", "-q", "-b", "fix", worktree)
	for _, dir := range []string{webApp, worktree} {
		write(t, filepath.Join(dir, ".codex", "config.toml"), "[mcp_servers.notion]\nurl = \"http://127.0.0.1:8787/mcp/r/web-app/s/notion\"\n")
	}
	noGateway := false
	look := func(own string, agents ...string) (text string, rows []string) {
		t.Helper()
		write(t, filepath.Join(home, ".codex", "config.toml"), level(webApp, "trusted")+own)
		if len(agents) == 0 {
			agents = []string{"codex"}
		}
		m := newManifest(map[string]manifest.RepoConfig{"web-app": {
			Path: webApp, Vendors: agents, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}, Gateway: &noGateway}})
		r := review(t, webApp, m)
		for _, raw := range r["conflicts"].([]any) {
			c := raw.(map[string]any)
			server, _ := c["server"].(string)
			rows = append(rows, strings.Join([]string{c["severity"].(string), c["code"].(string), server, c["message"].(string), c["remediation"].(string)}, "|"))
		}
		return r["explanation"].(string), rows
	}
	const command, address, key = "[mcp_servers.notion]\ncommand = \"notion-mcp\"\n", "[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n", "bearer_token_env_var = \"NOTION_KEY\"\n"

	// Codex is no agent any more, and its file is still there. Connecting the folder again takes it away.
	text, rows := look(command, "claude")
	if want := []string{"critical|codex_does_not_start|notion|Codex does not start in ~/web-app, because ~/.codex/config.toml has a command for notion and MCPScope left an address for it there.|" +
		"Take away what MCPScope left: mcpscope adopt ~/web-app"}; !slices.Equal(rows, want) {
		t.Errorf("the conflicts are %q, not %q", rows, want)
	}
	if !strings.HasPrefix(text, "web-app is already connected. But Codex does not start here because of notion.") {
		t.Errorf("the text is %q", text)
	}

	// One line for both folders, because one command repairs them.
	if text, rows = look(address + key + "enabled = false\n"); !slices.Equal(rows, []string{
		"critical|own_key_in_codex|notion|Codex cannot use notion in ~/web-app, because ~/.codex/config.toml has another key for it.|Take notion out of Codex in every folder, with its keys: codex mcp remove notion",
	}) {
		t.Errorf("an entry with a key that is off: %q", rows)
	}
	if !strings.HasPrefix(text, "web-app is already connected. But Codex cannot use notion here.") {
		t.Errorf("the text is %q", text)
	}
	if _, rows = look(address + key); len(rows) != 1 || !strings.HasPrefix(rows[0], "critical|global_direct_shadows_or_duplicates|notion|") {
		t.Errorf("an entry with a key that is on has its own line already: %q", rows)
	}
	if _, rows = look("[mcp_servers.notion]\nenabled = false\n"); !slices.Equal(rows, []string{
		"warning|off_in_codex|notion|Codex leaves notion out in ~/web-app, because ~/.codex/config.toml turns it off and the file there does not say yet that it is on.|Write the files again: mcpscope render --repo web-app",
	}) {
		t.Errorf("a server that is off: %q", rows)
	}
	if _, rows = look(""); len(rows) != 0 {
		t.Errorf("nothing is wrong: %q", rows)
	}
}
