package renderer

import (
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// Codex starts a server with only a few variables of its own environment. One that the settings name has
// to be in the list of those that it passes on.
func TestCodexPassesOnTheVariablesOfAServer(t *testing.T) {
	r := newSharedRepo(t)
	r.m.Servers["figma"] = manifest.ServerConfig{Transport: "stdio", Command: "figma-mcp", Args: []string{"--team", "${TEAM}"}, Env: map[string]string{"API_KEY": "${FIGMA_KEY}", "MODE": "plain"}}
	r.m.Servers["playwright"] = manifest.ServerConfig{Transport: "stdio", Command: "npx", Args: []string{"-y", "@playwright/mcp"}, Env: map[string]string{"MODE": "plain"}}
	for _, name := range []string{"figma", "playwright"} {
		r.m.Repos["web-app"].Servers[name] = manifest.ServerToggle{Enabled: true}
	}
	if _, err := Render(r.m, r.opts); err != nil {
		t.Fatal(err)
	}
	doc, err := parseCodex(r.read(".codex/config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if table := doc.tables("figma"); !strings.Contains(table, "\nenv_vars = [\"FIGMA_KEY\", \"TEAM\"]\n") {
		t.Errorf("Codex does not pass on both variables:\n%s", table)
	}
	if table := doc.tables("playwright"); !strings.Contains(table, "@playwright/mcp") || strings.Contains(table, "env_vars") {
		t.Errorf("a server without variables has:\n%s", table)
	}
	again, err := Render(r.m, r.opts)
	if err != nil || slices.ContainsFunc(again.Actions, func(a Action) bool { return a.Status != "unchanged" }) {
		t.Errorf("a second time: %+v, %v", again, err)
	}
}
