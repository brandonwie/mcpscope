package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// MCPScope hides its config files from Git, so Git replaces and deletes them without a question. A connect says
// that, and whoever comes first after it happened says which servers of the owner are gone, and who has a copy.
func TestLostServers(t *testing.T) {
	const (
		file  = "mobile-app/.mcp.json"
		hides = "  note: ~/mobile-app: from now on Git can replace or delete ~/mobile-app/.mcp.json without a question, because MCPScope hides that file from it. Your servers in it would go into a backup.\n"
		gone  = "~/mobile-app: this server of yours is gone, because Git or somebody else replaced or deleted the file: figma in ~/mobile-app/.mcp.json."
	)
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	writeFile(t, file, `{"mcpServers": {"figma": {"command": "my-figma"}}}`)
	succeeds(t, "adopt mobile-app --servers notion --dry-run", hides)
	succeeds(t, "adopt mobile-app --servers notion", hides)
	ageBackup(t, backupIDs(t)[0], 32) // keep the original connection older than the lost-server backup below
	lose := func(command string) {
		t.Helper()
		succeeds(t, "render") // the command before this one can have no reason to write the file again
		if text := readFile(t, file); !strings.Contains(text, command) {
			writeFile(t, file, strings.Replace(text, `"mcpServers": {`, `"mcpServers": {"figma": {"command": "`+command+`"}, `, 1))
		}
		if out := succeeds(t, "render"); strings.Contains(out, "note") {
			t.Fatal(out)
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}
	// health returns what a line says, also when it fails: there is no service here.
	health := func(line string) string {
		t.Helper()
		out, _ := captureRun(t, strings.Fields(line)...)
		return out
	}
	lose("my-figma")
	succeeds(t, "render --dry-run", "  note: "+gone+" A copy would go into a backup.\n")
	const next = "Put a copy into a backup with: mcpscope render --repo mobile-app"
	succeeds(t, "audit mobile-app", gone, next, "1 warning")
	if out := health("doctor"); !strings.Contains(out, "config files  "+gone) || !strings.Contains(out, next) {
		t.Error(out)
	}
	if out := health("doctor --json"); !strings.Contains(out, `"name": "render.lost",`+"\n"+`      "status": "warn"`) {
		t.Error(out)
	}

	out := succeeds(t, "render", "  note: "+gone+" A backup has a copy: `mcpscope restore ")
	id := backupIDs(t)[0]
	way := "A backup has a copy: `mcpscope restore " + id + "` puts it back, or says where it is. To go on without it: `mcpscope backups delete " + id + " --confirm lost`."
	succeeds(t, "audit mobile-app", gone, way)
	if out := health("doctor"); !strings.Contains(out, gone) || !strings.Contains(out, way) {
		t.Error(out)
	}
	if again := succeeds(t, "render"); strings.Contains(again, "note") || !strings.Contains(out, id) || strings.Count(out, "figma in ") != 1 {
		t.Errorf("%s, and then again: %s", out, again)
	}
	succeeds(t, "backups", "kept lost servers of mobile-app")
	undo := restoreID(t, succeeds(t, "restore "+id, "Put servers of mobile-app back that had gone away with their file.\n  put back: ~/"+file+"\n"))
	if text := readFile(t, file); !strings.Contains(text, "my-figma") || strings.Contains(health("doctor"), "figma") {
		t.Error(text)
	}
	// Undo itself saved the same original. Its newer copy protects the entry until that backup goes away.
	newer := restoreID(t, succeeds(t, "restore "+undo))
	refuses(t, "backups delete "+newer+" --confirm delete", "the server figma", "--confirm lost")
	succeeds(t, "backups delete "+newer+" --confirm lost")
	refuses(t, "backups delete "+id+" --confirm delete", "nothing was deleted", id+": the server figma in ~/"+file+". Bring it back with: mcpscope restore "+id, "--confirm lost")
	ageBackup(t, id, 31)
	succeeds(t, "backups delete --older-than 30d --confirm delete", id+" stays, because only this backup has the server figma", "mcpscope backups delete "+id+" --confirm lost")
	succeeds(t, "backups delete "+id+" --confirm lost")
	if text := readFile(t, file); strings.Contains(text, "my-figma") || strings.Contains(health("doctor"), "figma") {
		t.Error(text)
	}

	m := readManifest(t, path)
	srv := m.Servers["playwright"]
	srv.AllowDaemonStdio = true
	m.Servers["playwright"] = srv
	m.Repos["mobile-app"].Servers["playwright"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"on linear --repo mobile-app", "agents claude opencode --repo mobile-app", "add-repo mobile-app --servers postgres-local",
		"adopt mobile-app", "disallow playwright", "remove notion", "restore --last",
	} {
		lose("my-figma")
		if out := health(line); !strings.Contains(out, gone+" A backup has a copy: `mcpscope restore ") {
			t.Errorf("%s: %s", line, out)
		}
	}
	lose("another-figma")
	succeeds(t, "remove-repo mobile-app --clean", "~/mobile-app: "+gone[len("~/mobile-app: "):len(gone)-1])
	// The newest change is the disconnect, although a backup of lost servers came after its backup.
	succeeds(t, "restore --last", "This took back: disconnected mobile-app.")
}

// An audit leaves out a repository whose folder is gone. But when Git removed a worktree that is connected on its own,
// the servers of its owner went with it.
func TestLostServersOfARemovedWorktree(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	addWorktree(t, "api-server", filepath.Join(home, "api-server-fix"))
	writeFile(t, "api-server-fix/.mcp.json", `{"mcpServers": {"figma": {"command": "my-figma"}}}`)
	succeeds(t, "adopt api-server-fix --servers notion --confirm worktree")
	git(t, "api-server", "worktree", "remove", filepath.Join(home, "api-server-fix"))
	const gone = "~/api-server-fix: this server of yours is gone, because Git or somebody else replaced or deleted the file: figma in ~/api-server-fix/.mcp.json."
	succeeds(t, "audit", gone, "Put a copy into a backup with: mcpscope render --repo api-server-fix")
	succeeds(t, "render", "  note: "+gone+" A backup has a copy: `mcpscope restore ")
	succeeds(t, "audit", gone+"\n", "A backup has a copy: `mcpscope restore "+backupIDs(t)[0]+"`")
	if out := succeeds(t, "audit web-app"); strings.Contains(out, "figma") {
		t.Errorf("a review of another repository says it too: %s", out)
	}
	var rep struct {
		Summary struct {
			WarningCount int `json:"warning_count"`
		}
		Repos     []struct{ Conflicts []any }
		Conflicts []struct {
			Code string
			Path string `json:"repo_path"`
		}
	}
	if err := json.Unmarshal([]byte(succeeds(t, "audit --json")), &rep); err != nil {
		t.Fatal(err)
	}
	all := 0
	for _, r := range rep.Repos {
		all += len(r.Conflicts)
	}
	if last := rep.Conflicts[len(rep.Conflicts)-1]; last.Code != "lost_servers" || last.Path != filepath.Join(home, "api-server-fix") || len(rep.Conflicts) != all+1 || rep.Summary.WarningCount == 0 {
		t.Errorf("%+v", rep)
	}
}

// A disconnect can copy a server before Git takes it away. Only a missing server needs a restore.
func TestBackupMadeInAdvance(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	const file = "mobile-app/.mcp.json"
	writeFile(t, file, `{"mcpServers":{"figma":{"command":"my-figma"}}}`)
	succeeds(t, "adopt mobile-app --vendors claude --servers notion")
	succeeds(t, "remove-repo mobile-app")
	succeeds(t, "backups list", "copied your servers in mobile-app")
	copyNow := func() listedBackup {
		t.Helper()
		for _, b := range decode[[]listedBackup](t, succeeds(t, "backups --json")) {
			if b.Ahead {
				return b
			}
		}
		t.Fatal("no copy in advance")
		return listedBackup{}
	}
	b := copyNow()
	if b.CanRestore || !strings.Contains(b.WhyNot, "still in their files") {
		t.Errorf("offered Restore before anything went missing: %v, %q", b.CanRestore, b.WhyNot)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if b = copyNow(); !b.CanRestore || b.WhyNot != "" || len(b.OnlyCopyOf) == 0 {
		t.Fatalf("no way back for the missing server: %v, %q, %v", b.CanRestore, b.WhyNot, b.OnlyCopyOf)
	}
	succeeds(t, "restore "+b.ID)
	if copyNow().CanRestore || !strings.Contains(readFile(t, file), "my-figma") {
		t.Error("the server should be back in its file")
	}
}

func TestRenderForOneRepoNamesWhatWasLostAfterAStop(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	file := filepath.Join(home, "mobile-app", ".mcp.json")
	writeFile(t, file, `{"mcpServers":{"figma":{"command":"figma"}}}`)
	id := restoreID(t, succeeds(t, "adopt mobile-app --servers notion"))
	path := filepath.Join(manifest.BackupsDir(home), id, "receipt.json")
	rec := decode[map[string]any](t, readFile(t, path))
	delete(rec, "completed_at")
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(raw))
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"render", "--check"}, {"render", "--check", "--repo", "mobile-app"}} {
		out, _ := captureRun(t, args...)
		if !strings.Contains(out, "mcpscope restore "+id) {
			t.Errorf("%v did not name the backup: %s", args, out)
		}
	}
}
