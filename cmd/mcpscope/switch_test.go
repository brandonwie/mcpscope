package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// The service blocks and allows a server by itself, so a config file that MCPScope may not write
// stops only a switch that has to change that file.
func TestASwitchNeedsOnlyTheFilesThatItChanges(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "render")
	const file = "web-app/.mcp.json"
	writeFile(t, file, strings.Replace(readFile(t, file), `"mcpServers": {`, `"mcpServers": { "figma": {"url": "https://figma.example.com/mcp"},`, 1))
	for _, state := range []string{"off", "on"} {
		succeeds(t, state+" linear --repo web-app", "Turned linear "+state)
		if got := readManifest(t, path).Repos["web-app"].Servers["linear"].Enabled; got != (state == "on") {
			t.Errorf("after %s, linear is on: %v", state, got)
		}
	}
	const repair = "mcpscope adopt ~/web-app --takeover-foreign"
	refuses(t, "on notion --repo web-app", "~/web-app/.mcp.json: it changed after MCPScope wrote it", repair)
	succeeds(t, strings.TrimPrefix(repair, "mcpscope "))
	succeeds(t, "on notion --repo web-app", "Turned notion on")

	git(t, "docs-site", "add", "-f", ".mcp.json")
	succeeds(t, "off linear --repo docs-site", "Turned linear off")
	refuses(t, "on notion --repo docs-site", "~/docs-site/.mcp.json: Git tracks it", "mcpscope adopt ~/docs-site --claude-local-fallback")
}

// Agents that start a server themselves read their file, so there the file has to change.
func TestOffForAServerThatAgentsStart(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "on postgres-local --repo docs-site")
	git(t, "docs-site", "add", "-f", ".mcp.json")
	refuses(t, "off postgres-local --repo docs-site", "~/docs-site/.mcp.json: Git tracks it")
}

func TestASwitchThatCannotWorkSaysWhy(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	m := readManifest(t, path)
	notion := m.Servers["notion"]
	notion.Vendors = []string{"codex"}
	m.Servers["notion"] = notion
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "adopt mobile-app --shadow")
	refuses(t, "on github --repo web-app", "each agent connects to github by itself")
	refuses(t, "on linear --repo mobile-app", "mobile-app is connected read only", "mcpscope adopt ~/mobile-app")
	refuses(t, "on notion --repo docs-site", "notion is only for Codex, but docs-site uses Claude Code")
	if err := os.RemoveAll("docs-site"); err != nil {
		t.Fatal(err)
	}
	refuses(t, "off linear --repo docs-site", "the folder of docs-site is gone: ~/docs-site", "mcpscope remove-repo docs-site")

	// toggle saves such a switch, as in version 0.3, but it does not claim an effect.
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	succeeds(t, "toggle web-app github on", "No agent sees that: each agent connects to github by itself")
	succeeds(t, "toggle mobile-app linear on", "No agent sees that: mobile-app is connected read only")
	if out := succeeds(t, "toggle mobile-app linear on --json"); strings.Contains(out, "live") {
		t.Errorf("a read-only repository: %s", out)
	}
	if m := readManifest(t, path); !m.Repos["web-app"].Servers["github"].Enabled || !m.Repos["mobile-app"].Servers["linear"].Enabled {
		t.Errorf("toggle saved nothing: %+v", m.Repos)
	}
}

func TestASwitchWithoutAnAnswer(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	succeeds(t, "on linear --repo web-app", "Agents do not see it yet, because the MCPScope service is not running. Start it with: mcpscope service install")
	succeeds(t, "on playwright --repo web-app", "It applies to new agent sessions.") // it works without the service

	limit := switchTimeout
	defer func() { switchTimeout = limit }()
	switchTimeout = 100 * time.Millisecond
	ended := make(chan struct{})
	defer close(ended)
	fakeService(t, home, func(w http.ResponseWriter, r *http.Request) { // it hangs
		select {
		case <-ended:
		case <-r.Context().Done():
		}
	})
	succeeds(t, "on linear --repo web-app", "Agents do not see it yet, because the MCPScope service does not answer. Quit the MCPScope app")
	installServiceFile(t)
	succeeds(t, "off linear --repo web-app", "the MCPScope service does not answer. Restart it with: mcpscope service restart")
}

// render names each file that it may not write, with the command that repairs it.
func TestRenderNamesTheFilesInTheWay(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	writeFile(t, filepath.Join("docs-site", ".mcp.json"), `{"mcpServers":{"figma":{"url":"https://figma.example.com/mcp"}}}`)
	refuses(t, "render --repo docs-site", "~/docs-site/.mcp.json: MCPScope did not write it", "mcpscope adopt ~/docs-site --takeover-foreign")
}
