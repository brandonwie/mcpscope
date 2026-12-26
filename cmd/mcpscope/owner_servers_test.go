package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/migrate"
)

const theirNotion = `{"mcpServers": {"notion": {"type": "http", "url": "https://notion.example/own"}}}`

// "Delete old ones" is the advice of the list and of doctor. It deleted the only copy of what a connect had replaced.
func TestOldBackupsWithTheOnlyCopyStay(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	other := restoreID(t, succeeds(t, "adopt mobile-app"))
	writeFile(t, "api-server/.mcp.json", theirNotion)
	id := restoreID(t, succeeds(t, "adopt api-server --servers notion --takeover-foreign"))
	ageBackup(t, id, 31)
	ageBackup(t, other, 31)
	succeeds(t, "backups", "Delete old ones with: mcpscope backups delete --older-than 30d\nThat leaves "+id+", because servers of yours are only there.\n")
	list := decode[[]listedBackup](t, succeeds(t, "backups --json"))
	if i := slices.IndexFunc(list, func(b listedBackup) bool { return b.ID == id }); i < 0 || !slices.Equal(list[i].OnlyCopyOf, []string{"the server notion in ~/api-server/.mcp.json"}) {
		t.Errorf("%+v", list)
	}
	succeeds(t, "backups delete --older-than 30d", "Deleted 1 backup for good.\n"+id+" stays, because only this backup has the server notion in ~/api-server/.mcp.json. To delete it too: mcpscope backups delete "+id+" --confirm lost\n")
	got := decode[struct {
		Deleted []string
		Kept    []keptBackup
	}](t, succeeds(t, "backups delete --older-than 30d --json"))
	if len(got.Deleted) != 0 || len(got.Kept) != 1 || got.Kept[0].ID != id || len(got.Kept[0].OnlyCopyOf) != 1 {
		t.Errorf("%+v", got)
	}
	succeeds(t, "remove-repo api-server --clean", "  note: Your own server is back: notion in ~/api-server/.mcp.json.\n")
	if text := readFile(t, "api-server/.mcp.json"); !strings.Contains(text, "notion.example/own") {
		t.Error(text)
	}
	succeeds(t, "backups delete --older-than 30d", "Deleted 1 backup for good.\n") // nobody needs it any more
	if slices.Contains(backupIDs(t), id) {
		t.Error("it is still there")
	}
}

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

// Disconnecting a repository whose folder is already gone must not say that MCPScope's files are still there.
func TestDisconnectOfAGoneFolderSaysSo(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "adopt api-server --servers notion")
	if err := os.RemoveAll("api-server"); err != nil {
		t.Fatal(err)
	}
	out := succeeds(t, "remove-repo api-server", "Disconnected api-server. Its folder is gone")
	if strings.Contains(out, "still there") {
		t.Errorf("should not say files are still there: %s", out)
	}
}
