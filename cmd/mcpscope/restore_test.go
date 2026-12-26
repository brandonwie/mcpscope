package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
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

// whileItWaits runs a command that waits for the lock of the settings, makes a change in the meantime, and returns what
// came of the command.
func whileItWaits(t *testing.T, path, line string, change func()) error {
	t.Helper()
	ended := make(chan error, 1)
	err := manifest.WithLock(path, func() error {
		go func() { ended <- run(strings.Fields(line)) }()
		for stacks := make([]byte, 1<<20); len(ended) == 0 && !strings.Contains(string(stacks[:runtime.Stack(stacks, true)]), "manifest.waitForLock("); {
			time.Sleep(time.Millisecond)
		}
		change()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return <-ended
}

// Two commands can run at the same moment, such as one of the app and one in a terminal. A restore waits for the other one,
// and after that it goes by what that one did. It took the same change back twice, or an older one than the last.
func TestARestoreLooksAgainAfterItWaited(t *testing.T) {
	for _, c := range []struct {
		name, says string
		other      func(rec *migrate.BackupRecord)
	}{
		{"another restore of it", "the last change is taken back already", func(rec *migrate.BackupRecord) { rec.RestoredAt = rec.CreatedAt }},
		{"another change", "another command was at work until now, and the last change is another one: connected mobile-app.", func(rec *migrate.BackupRecord) {
			rec.ID, rec.RepoSlug, rec.CreatedAt = rec.ID+"-later", "mobile-app", time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := testHome(t)
			path := saveFixture(t, home)
			t.Chdir(home)
			succeeds(t, "adopt api-server --servers notion")
			list, err := migrate.ListBackups(home)
			if err != nil || len(list) != 1 {
				t.Fatalf("%+v, %v", list, err)
			}
			err = whileItWaits(t, path, "restore --last", func() {
				rec := list[0]
				c.other(&rec)
				raw, err := json.Marshal(rec)
				if err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Join(manifest.BackupsDir(home), rec.ID, "receipt.json"), string(raw))
			})
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Errorf("got %v, want %s", err, c.says)
			}
			if _, connected := readManifest(t, path).Repos["api-server"]; !connected {
				t.Error("the restore took something back")
			}
		})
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
	succeeds(t, "backups delete "+undo+" "+id+" --confirm delete")
	succeeds(t, "backups", "  restored a backup") // which one it was, nobody knows any more
}

// The list has the changes of one second in any order, and it leaves out what it cannot read. So restore --last could
// disconnect another repository than the one that somebody had connected last.
func TestRestoreLastDoesNotGuess(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	receipt := func(id string) string { return filepath.Join(home, "backups", id, "receipt.json") }
	first := restoreID(t, succeeds(t, "adopt api-server --servers notion"))
	last := restoreID(t, succeeds(t, "adopt mobile-app --servers notion"))
	connected := func(want ...string) {
		t.Helper()
		m := readManifest(t, path)
		for _, name := range []string{"api-server", "mobile-app"} {
			if _, there := m.Repos[name]; there != slices.Contains(want, name) {
				t.Errorf("%s is connected: %t", name, there)
			}
		}
	}
	created := func(id string) string {
		return `"created_at": "` + decode[migrate.BackupRecord](t, readFile(t, receipt(id))).CreatedAt + `"`
	}

	text := readFile(t, receipt(last))
	writeFile(t, receipt(last), text[:len(text)/2])
	refuses(t, "restore --last", "nothing was restored", "cannot read a backup that can be the newest one: ", last+".", "mcpscope backups")
	writeFile(t, receipt(last), text)
	writeFile(t, receipt("20200102-030405-docs-site-1a2b3c4d"), "{") // this one cannot be the last

	// Version 0.3 could make both in one second.
	text = strings.Replace(readFile(t, receipt(first)), created(first), created(last), 1)
	writeFile(t, receipt(first), text)
	refuses(t, "restore --last", "in the same second", "connected api-server (mcpscope restore "+first+")", "connected mobile-app (mcpscope restore "+last+")")
	connected("api-server", "mobile-app")

	// The first one failed and went back, and then somebody tried again.
	writeFile(t, receipt(first), strings.Replace(text, `"completed_at"`, `"restored_at"`, 1))
	succeeds(t, "restore --last", "This took back: connected mobile-app.")
	connected("api-server")
}

// A burst of changes can put the last receipt a minute ahead of the wall clock.
func TestRestoreLastAfterABurst(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	first := restoreID(t, succeeds(t, "adopt api-server --servers notion"))
	file := filepath.Join(home, "backups", first, "receipt.json")
	text := readFile(t, file)
	when := decode[migrate.BackupRecord](t, text).CreatedAt
	writeFile(t, file, strings.Replace(text, when, time.Now().UTC().Add(time.Hour).Format(time.RFC3339), 1))
	last := restoreID(t, succeeds(t, "adopt mobile-app --servers notion"))
	if got := backupIDs(t)[0]; got != last {
		t.Errorf("the last backup is %s, not %s", last, got)
	}
	succeeds(t, "restore --last", "This took back: connected mobile-app.")
}
