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
	r.render(r.opts)
	doc, err := parseCodex(r.read(".codex/config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if table := doc.entries()["figma"]; !strings.Contains(table, "\nenv_vars = [\"FIGMA_KEY\", \"TEAM\"]\n") {
		t.Errorf("Codex does not pass on both variables:\n%s", table)
	}
	if table := doc.entries()["playwright"]; !strings.Contains(table, "@playwright/mcp") || strings.Contains(table, "env_vars") {
		t.Errorf("a server without variables has:\n%s", table)
	}
	r.unchanged()
}

// API_KEY=${API_KEY} is the usual way to name a key. Only Claude Code puts the value there itself. In the
// entry of any other agent that text would hide the value from the server.
func TestAnEntryDoesNotHideTheVariableOfTheAgent(t *testing.T) {
	r := newSharedRepo(t)
	for name, mode := range map[string]string{"github": "shim", "playwright": "direct"} {
		r.m.Servers[name] = manifest.ServerConfig{Transport: "stdio", Command: name + "-mcp", StdioMode: mode,
			Env: map[string]string{"API_KEY": "${API_KEY}", "PATH": "/opt/tools:${PATH}", "MODE": "plain"}}
		r.m.Repos["web-app"].Servers[name] = manifest.ServerToggle{Enabled: true}
	}
	r.render(r.opts)
	for _, file := range r.configs {
		text := r.read(file)
		keys, paths := 0, 1 // nobody can put the path of a server together that the agent starts itself
		if file == ".mcp.json" {
			keys, paths = 2, 2
		}
		if strings.Count(text, "${API_KEY}") != keys || strings.Count(text, "/opt/tools:${PATH}") != paths || strings.Count(text, "MODE") != 2 {
			t.Errorf("%s has the wrong variables:\n%s", file, text)
		}
	}
	if text := r.read(".codex/config.toml"); strings.Count(text, "\nenv_vars = [\"API_KEY\", \"PATH\"]\n") != 2 {
		t.Errorf("Codex does not pass on the variables:\n%s", text)
	}
	r.unchanged()
}

// unchanged renders once more, and nothing may change.
func (r *sharedRepo) unchanged() {
	r.t.Helper()
	if again := r.render(r.opts); slices.ContainsFunc(again.Actions, func(a Action) bool { return a.Status != "unchanged" }) {
		r.t.Errorf("a second time: %+v", again)
	}
}
