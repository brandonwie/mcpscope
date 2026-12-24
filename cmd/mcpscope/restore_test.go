package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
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
	undo := decode[struct {
		ID string `json:"undo_backup_id"`
	}](t, succeeds(t, "restore "+restoreID(t, out)+" --json")).ID
	connected(false)
	if _, err := os.Stat(filepath.Join(manifest.BackupsDir(home), undo, "receipt.json")); err != nil || undo == "" {
		t.Errorf("the JSON names no backup: %q", undo)
	}
	refuses(t, "restore nonsense", `there is no backup "nonsense"`, "mcpscope backups")
}

// A restore takes back the change of its backup. Later work stays, or a person has to accept that
// it goes away too.
func TestRestoreKeepsLaterWork(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	id := restoreID(t, succeeds(t, "adopt api-server"))
	succeeds(t, "adopt mobile-app")
	succeeds(t, "on notion --repo web-app")
	if _, err := captureRun(t, "restore", id); err != nil {
		t.Log(err) // TestRestoreNamesWhatWouldBeLost looks at the text
	}
	m := readManifest(t, path)
	if _, there := m.Repos["mobile-app"]; !there || !m.Repos["web-app"].Servers["notion"].Enabled {
		t.Errorf("the restore took later work away: %+v", m.Repos)
	}
}
