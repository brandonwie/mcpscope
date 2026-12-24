package main

import (
	"os"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/migrate"
)

func TestRestoreAndUndo(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	id := restoreID(t, succeeds(t, "adopt api-server --servers notion"))
	connected := func(want bool) {
		t.Helper()
		_, repo := readManifest(t, path).Repos["api-server"]
		_, err := os.Stat("api-server/.mcp.json")
		if repo != want || (err == nil) != want {
			t.Errorf("connected: %v, file: %v, want %v", repo, err, want)
		}
	}
	connected(true)
	out := succeeds(t, "restore "+id, "Put api-server back to how it was before", "removed, because it was not there: ", "~/api-server/.mcp.json")
	connected(false)
	out = succeeds(t, "restore "+restoreID(t, out), "Put api-server back")
	connected(true)
	before, _ := migrate.ListBackups(home)
	undo := decode[migrate.RestoreReport](t, succeeds(t, "restore "+restoreID(t, out)+" --json")).UndoBackupID
	connected(false)
	after, _ := migrate.ListBackups(home)
	if len(after) != len(before)+1 || after[0].ID != undo || after[0].Kind != "restore" {
		t.Errorf("a restore makes one backup, and the JSON names it: %q in %+v", undo, after)
	}
	refuses(t, "restore nonsense", `there is no backup "nonsense"`, "mcpscope backups")
}

// A restore takes back only the change of its backup, and it names what did not go back.
func TestRestoreKeepsLaterWork(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	id := restoreID(t, succeeds(t, "adopt api-server --servers notion"))
	succeeds(t, "adopt mobile-app")
	succeeds(t, "on notion --repo web-app")
	const file = "api-server/.mcp.json"
	writeFile(t, file, strings.Replace(readFile(t, file), `"mcpServers": {`, `"mcpServers": { "figma": {"url": "https://figma.example.com/mcp"},`, 1))
	succeeds(t, "restore "+id, "Put api-server back", "~/api-server/.mcp.json stays, because it has other content now")
	if got := readFile(t, file); !strings.Contains(got, "figma") || strings.Contains(got, "notion") {
		t.Errorf("only the entries of MCPScope go away: %s", got)
	}
	m := readManifest(t, path)
	if _, there := m.Repos["mobile-app"]; !there || !m.Repos["web-app"].Servers["notion"].Enabled {
		t.Errorf("the restore took later work away: %+v", m.Repos)
	}
}

// The list says what each restore would take back.
func TestBackupsSayWhatHappened(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "backups", "There are no backups")
	id := restoreID(t, succeeds(t, "adopt web-app"))
	succeeds(t, "adopt web-app --shadow --confirm untrack")
	succeeds(t, "remove-repo web-app")
	succeeds(t, "restore "+id)
	succeeds(t, "backups", "  connected web-app", "  connected read only: web-app", "  disconnected web-app", "  restored web-app", "restored 20")

	id = restoreID(t, succeeds(t, "init --force"))
	undo := restoreID(t, succeeds(t, "restore "+id, "started over."))
	succeeds(t, "backups", "  started over ", "  took back: started over")
	succeeds(t, "restore "+undo, "took back: started over.")
	succeeds(t, "backups", "  took a restore back")
	succeeds(t, "backups delete "+undo+" "+id)
	succeeds(t, "backups", "  restored a backup") // which one it was, nobody knows any more
}
