package main

import (
	"os"
	"strings"
	"testing"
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
