package main

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// stopChange makes of a complete backup one of a change that was stopped right before its end. The change before it
// that it restored is not restored then.
func stopChange(t *testing.T, id string) {
	t.Helper()
	receipt := func(id string) string {
		return filepath.Join(manifest.BackupsDir(manifest.DefaultStateDir()), id, "receipt.json")
	}
	edit := func(id, field string) (rec map[string]any) {
		t.Helper()
		rec = decode[map[string]any](t, readFile(t, receipt(id)))
		delete(rec, field)
		text, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, receipt(id), string(text))
		return rec
	}
	if first, _ := edit(id, "completed_at")["restore_of"].(string); first != "" {
		edit(first, "restored_at")
	}
}

// Nobody told the owner what a connect had taken before it was stopped, unless the next command was a connect or a
// disconnect of the same folder.
func TestTheNextCommandAfterAStop(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	health := func(line string) string {
		t.Helper()
		out, _ := captureRun(t, strings.Fields(line)...)
		return out
	}
	commands := []string{"render", "render --check", "render --repo mobile-app", "on linear --repo mobile-app", "off linear --repo mobile-app",
		"agents --repo mobile-app", "agents claude,codex --repo mobile-app", "agents claude --repo mobile-app", "status", "status --repo mobile-app", "audit", "audit mobile-app", "doctor"}
	quiet := func(when string) {
		t.Helper()
		for _, line := range commands {
			if out := health(line); strings.Contains(out, "stopped") {
				t.Errorf("%s: %s says %s", when, line, out)
			}
		}
	}
	succeeds(t, "adopt mobile-app --vendors claude --servers linear")
	quiet("nothing was stopped")
	succeeds(t, "remove-repo mobile-app --clean")

	writeFile(t, "mobile-app/.mcp.json", `{"mcpServers":{"notion":{"command":"my-notion"}}}`)
	id := restoreID(t, succeeds(t, "adopt mobile-app --vendors claude,codex --servers notion --takeover-foreign"))
	stopChange(t, id)
	note, way := "The last change of ~/mobile-app was stopped in the middle, and since then this is gone: the server notion in ~/mobile-app/.mcp.json.", "Take it back with: mcpscope restore "+id
	for _, line := range commands {
		if out := health(line); strings.Count(out, note) != 1 || strings.Count(out, way) != 1 || strings.Count(out, "mcpscope restore "+id) != 1 {
			t.Errorf("%s does not say it once: %s", line, out)
		}
	}
	for _, line := range []string{"render --repo web-app", "on notion --repo web-app", "audit web-app", "onboard"} {
		if out := succeeds(t, line); strings.Contains(out, "stopped") {
			t.Errorf("%s is about something else: %s", line, out)
		}
	}
	if out := health("audit mobile-app --json"); !strings.Contains(out, note) || !strings.Contains(out, way) {
		t.Error(out)
	}
	if out := health("doctor --json"); !strings.Contains(out, `"name": "change.stopped",`+"\n"+`      "status": "warn"`) {
		t.Error(out)
	}
	succeeds(t, "remove linear", note, way) // it was in the list of the repository
	refuses(t, "backups delete "+id+" --confirm delete", "nothing was deleted", id+": the server notion in ~/mobile-app/.mcp.json. Bring it back with: mcpscope restore "+id, "--confirm lost")
	succeeds(t, "restore "+id)
	if text := readFile(t, "mobile-app/.mcp.json"); !strings.Contains(text, "my-notion") {
		t.Error(text)
	}
	quiet("it is taken back")
	succeeds(t, "backups delete "+id+" --confirm delete", "Deleted 1 backup for good.")
}

// The undo of a disconnect was stopped before it saved the settings. The files had the access token again, and the
// commands only said that no repository is connected.
func TestADisconnectAfterAStoppedUndo(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "remove-repo web-app")
	succeeds(t, "remove-repo docs-site")
	succeeds(t, "adopt mobile-app --vendors claude --servers linear")
	first := restoreID(t, succeeds(t, "remove-repo mobile-app --clean"))
	settings := readFile(t, path)
	undo := restoreID(t, succeeds(t, "restore "+first))
	stopChange(t, undo)
	writeFile(t, path, settings)
	const note = "The last restore of ~/mobile-app was stopped in the middle, so a part of it can be missing."
	succeeds(t, "status", "No repository is connected yet", note, "Finish it with: mcpscope restore "+first)
	for _, ref := range []string{"mobile-app", "~/mobile-app"} {
		refuses(t, "remove-repo "+ref+" --clean", ref+" is not connected. "+note, "Take MCPScope out of it with: mcpscope restore "+undo)
	}
	refuses(t, "remove-repo api-server --clean", "no repository is connected yet")
	succeeds(t, "restore "+undo)
	if text, err := filepath.Glob("mobile-app/.mcp.json"); err != nil || len(text) > 0 {
		t.Errorf("the file of MCPScope is still there: %q %v", text, err)
	}
	refuses(t, "remove-repo mobile-app --clean", "no repository is connected yet")
}

// A second import that found nothing new said nothing about the servers that the first one had taken, and the restore of
// the first one was refused for it.
func TestAnImportAfterAStoppedOne(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	const own = `{"mcpServers":{"figma":{"type":"http","url":"https://figma.example.com/mcp"}}}`
	writeFile(t, ".claude.json", own)
	id := restoreID(t, succeeds(t, "onboard --apply --prune-global", "Imported 1 server."))
	stopChange(t, id)
	note := "The last import was stopped in the middle, and since then this is gone: the server figma in ~/.claude.json. Take it back with: mcpscope restore " + id
	succeeds(t, "onboard", note)
	succeeds(t, "onboard --apply --prune-global", "Imported 0 servers.", note)
	succeeds(t, "restore "+id)
	if text := readFile(t, ".claude.json"); !strings.Contains(text, "figma.example.com") {
		t.Error(text)
	}
	if out := succeeds(t, "onboard"); strings.Contains(out, "stopped") {
		t.Error(out)
	}
}

// A delete can start when a server is in its file and wait for the very change that takes it away.
// If that change stops, its backup must survive the delete.
func TestDeleteChecksAgainAfterItWaits(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	const file = "mobile-app/.mcp.json"
	const mine = `{"mcpServers":{"notion":{"command":"my-notion"}}}`
	writeFile(t, file, mine)
	id := restoreID(t, succeeds(t, "adopt mobile-app --vendors claude --servers notion --takeover-foreign"))
	stopChange(t, id)
	after := readFile(t, file)
	writeFile(t, file, mine)
	err := whileItWaits(t, path, "backups delete "+id+" --confirm delete", func() { writeFile(t, file, after) })
	if err == nil || !strings.Contains(err.Error(), "mcpscope restore "+id+"\nTo delete it for good: mcpscope backups delete "+id+" --confirm lost") || !strings.Contains(err.Error(), "notion") {
		t.Fatalf("the only copy could go away: %v", err)
	}
	// An age limit never names the backup to give up, even when the command has a confirmation.
	ageBackup(t, id, 31)
	writeFile(t, file, mine)
	err = whileItWaits(t, path, "backups delete --older-than 30d --confirm lost", func() { writeFile(t, file, after) })
	if err != nil || !slices.Contains(backupIDs(t), id) {
		t.Fatalf("age-based cleanup could delete the last copy: %v", err)
	}
	succeeds(t, "restore "+id)
	if !strings.Contains(readFile(t, file), "my-notion") {
		t.Error("the server did not come back")
	}
}
