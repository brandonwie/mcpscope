package doctor_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/brandonwie/mcpscope/internal/doctor"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// A server that Codex cannot use, and a file of Codex that nobody needs any more: doctor uses the words of status.
func TestHealthNamesWhatCodexCannotUse(t *testing.T) {
	home, m := isolatedHome(t), newManifest()
	webApp := newRepo(t, filepath.Join(home, "web-app"))
	connect(m, "web-app", webApp, "codex")
	if rep, err := renderer.Render(m, renderer.Options{EnsureExclude: true}); err != nil || rep.Refused {
		t.Fatalf("%+v %v", rep, err)
	}
	check := func(own, message, remediation string) {
		t.Helper()
		write(t, filepath.Join(home, ".codex", "config.toml"), "[projects.\""+webApp+"\"]\ntrust_level = \"trusted\"\n[mcp_servers.notion]\n"+own)
		if got := find(t, doctor.Run(context.Background(), m), "codex.servers"); got.Status != "fail" || got.Message != message || got.Remediation != remediation {
			t.Errorf("got  %+v\nwant %q %q", got, message, remediation)
		}
	}
	check("url = \"https://mcp.notion.com/mcp\"\nbearer_token_env_var = \"NOTION_KEY\"\n",
		"Codex cannot use notion in web-app, because its own settings have a key for it, and MCPScope does not know that one. The command takes notion out of Codex in every folder, with its keys.",
		"Repair it with: codex mcp remove notion")

	repo := m.Repos["web-app"]
	repo.Vendors = []string{"claude"}
	m.Repos["web-app"] = repo
	check("command = \"notion-mcp\"\n",
		"Codex does not start in web-app, because its own settings have a command for notion and MCPScope left an address for it there. The command takes that away.",
		"Repair it with: mcpscope adopt ~/web-app")
}
