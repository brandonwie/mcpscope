package main

import (
	"path/filepath"
	"strings"
	"testing"
)

const stopsHere = "Codex does not start with the settings of web-app, because its own ones reach linear in another way. To take linear out of Codex in every folder, with its keys: codex mcp remove linear"

// A person said yes to the settings of a folder, and after that Codex did not start there. The yes comes last.
func TestTrustComesAfterTheRepair(t *testing.T) {
	const command = "\n[mcp_servers.linear]\ncommand = \"linear-mcp\"\n"
	home, config := codexHome(t, codexModel+command)
	succeeds(t, "render --repo web-app")
	before := readFile(t, config)
	for _, line := range []string{"trust web-app --yes", "trust web-app --yes --json", "trust " + filepath.Join(home, "web-app") + " --yes"} {
		refuses(t, line, stopsHere)
	}
	if now := readFile(t, config); now != before {
		t.Errorf("the refused command changed the settings of Codex:\n%s", now)
	}
	hasBackups(t, 0)

	writeFile(t, config, codexModel) // what codex mcp remove linear leaves
	succeeds(t, "trust web-app --yes")
	succeeds(t, "trust web-app", "Codex uses the settings of web-app already, so nothing changed.")
	writeFile(t, config, readFile(t, config)+command)
	refuses(t, "trust web-app", stopsHere) // it said that Codex uses them
}

// A switch said that Codex has the server in the next chat, and there is none. And somebody whose Codex does
// not start may try to write the files again.
func TestCommandsSayThatCodexDoesNotStart(t *testing.T) {
	home, config := codexHome(t, trustEntry("WEB", "trusted"))
	fakeService(t, home, (&serviceState{}).ServeHTTP)
	succeeds(t, "on notion --repo web-app") // now its table is in the file, and only the service does the switching
	const starts = "Codex has it in the next chat."
	if out := succeeds(t, "on notion --repo web-app", starts); strings.Contains(out, "does not start") {
		t.Errorf("Codex starts:\n%s", out)
	}
	writeFile(t, config, readFile(t, config)+"[mcp_servers.linear]\ncommand = \"linear-mcp\"\n")
	for _, line := range []string{"off notion", "on notion", "off linear", "on linear"} {
		if out := succeeds(t, line+" --repo web-app", "\n"+stopsHere+"\n"); strings.Contains(out, starts) {
			t.Errorf("%s:\n%s", line, out)
		}
	}
	for _, line := range []string{"render", "render --check", "render --dry-run --repo web-app"} {
		succeeds(t, line, "up to date.\n"+stopsHere+"\n")
	}
	for _, line := range []string{"on notion --repo docs-site", "render --repo docs-site"} {
		if out := succeeds(t, line); strings.Contains(out, "Codex") {
			t.Errorf("only Claude Code is there:\n%s", out)
		}
	}
	writeFile(t, config, codexModel+"[mcp_servers.linear]\ncommand = \"linear-mcp\"\n")
	if out := succeeds(t, "on notion --repo web-app", "To change that: mcpscope trust web-app"); strings.Contains(out, "does not start") {
		t.Errorf("Codex ignores the folder, so it starts:\n%s", out)
	}
}
