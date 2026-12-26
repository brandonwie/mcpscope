package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/migrate"
)

const theirNotion = `{"mcpServers": {"notion": {"type": "http", "url": "https://notion.example/own"}}}`

// "Its own servers stay" was not true for a server that a connect had replaced.
func TestAgentsNamesReplacedServers(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	writeFile(t, "api-server/.mcp.json", theirNotion)
	succeeds(t, "adopt api-server --servers notion --takeover-foreign")
	succeeds(t, "agents codex --repo api-server", "Their own servers stay.", "  ~/api-server: Your own server is back: notion in ~/api-server/.mcp.json.\n")
	succeeds(t, "adopt api-server --vendors claude,codex --takeover-foreign")
	if err := os.Remove("api-server/.mcp.json"); err != nil {
		t.Fatal(err)
	}
	out := succeeds(t, "agents codex --repo api-server", "MCPScope took your own server out, and it is not back: notion in ~/api-server/.mcp.json. A copy is in ")
	if strings.Contains(out, "own servers stay") {
		t.Error(out)
	}
}

// add-repo takes agents away too.
func TestAddRepoGivesReplacedServersBack(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	writeFile(t, "api-server/.mcp.json", theirNotion)
	succeeds(t, "adopt api-server --servers notion --takeover-foreign")
	id := restoreID(t, succeeds(t, "add-repo api-server --vendors codex", "  note: Your own server is back: notion in ~/api-server/.mcp.json.\n"))
	succeeds(t, "restore "+id)
	if text := readFile(t, "api-server/.mcp.json"); strings.Contains(text, "notion.example/own") {
		t.Error(text)
	}
}

// A command that is off still started when somebody had added a time limit to its entry, and off, render, doctor and the
// disconnect said that all is well.
func TestAnEntryThatStillStartsIsNamed(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "on postgres-local --repo docs-site")
	const file = "docs-site/.mcp.json"
	writeFile(t, file, strings.Replace(readFile(t, file), `"command": "postgres-mcp"`, `"timeout": 5000, "command": "postgres-mcp"`, 1))
	const note = "~/docs-site/.mcp.json: kept the entry postgres-local, because somebody changed it, and the agent still starts it. Take it out by hand."
	succeeds(t, "off postgres-local --repo docs-site", "Turned postgres-local off", "  note: "+note+"\n")
	succeeds(t, "render", "  note: "+note+"\n")
	out, _ := captureRun(t, "doctor") // it also says that there is no service
	if !strings.Contains(out, "An agent still starts a server that MCPScope does not give it: ~/docs-site/.mcp.json (kept the entry postgres-local") {
		t.Error(out)
	}
	succeeds(t, "remove-repo docs-site --clean", "Disconnected docs-site, but not everything there is as it was before MCPScope:\n", "  "+note+"\n")
}

// A disconnect without --clean and a start over leave files that Git still ignores, with servers of the owner in them.
func TestTheWayOutNamesHiddenServers(t *testing.T) {
	for _, line := range []string{"remove-repo api-server", "init --force"} {
		t.Run(line, func(t *testing.T) {
			home := testHome(t)
			saveFixture(t, home)
			t.Chdir(home)
			writeFile(t, "api-server/.mcp.json", `{"mcpServers": {"figma": {"command": "my-figma"}}}`)
			succeeds(t, "adopt api-server --servers notion")
			out := succeeds(t, line, "  note: Git ignores this file, so a pull or a clean can still take your own servers away with it: figma in ~/api-server/.mcp.json. A backup has a copy. When they are gone, bring them back with: mcpscope restore ")
			succeeds(t, "backups", "copied your servers in api-server")
			if err := os.Remove("api-server/.mcp.json"); err != nil {
				t.Fatal(err)
			}
			list := decode[[]migrate.BackupRecord](t, succeeds(t, "backups --json"))
			i := slices.IndexFunc(list, func(rec migrate.BackupRecord) bool { return rec.Ahead })
			if i < 0 || !strings.Contains(out, list[i].ID) {
				t.Fatalf("%s\n%+v", out, list)
			}
			doctor, _ := captureRun(t, "doctor")
			if !strings.Contains(doctor, "~/api-server: this server of yours is gone") || !strings.Contains(doctor, "mcpscope restore "+list[i].ID) {
				t.Error(doctor)
			}
			succeeds(t, "restore "+list[i].ID, "Put servers of api-server back that had gone away with their file.")
			if text := readFile(t, "api-server/.mcp.json"); !strings.Contains(text, "my-figma") {
				t.Error(text)
			}
		})
	}
}
