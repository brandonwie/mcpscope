package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
)

// backupIDs returns the backups as `backups --json` has them, the newest first.
func backupIDs(t *testing.T) (ids []string) {
	t.Helper()
	for _, b := range decode[[]struct {
		ID        string
		SizeBytes int64 `json:"size_bytes"`
	}](t, succeeds(t, "backups --json")) {
		if b.SizeBytes <= 0 {
			t.Errorf("%s has %d bytes", b.ID, b.SizeBytes)
		}
		ids = append(ids, b.ID)
	}
	return ids
}

// ageBackup makes a backup older.
func ageBackup(t *testing.T, id string, days int) {
	t.Helper()
	path := filepath.Join(manifest.BackupsDir(manifest.DefaultStateDir()), id, "receipt.json")
	text := readFile(t, path)
	now := decode[migrate.BackupRecord](t, text).CreatedAt
	writeFile(t, path, strings.Replace(text, now, time.Now().UTC().AddDate(0, 0, -days).Format(time.RFC3339), 1))
}

func TestDeleteBackups(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	first := restoreID(t, succeeds(t, "adopt web-app"))
	second := restoreID(t, succeeds(t, "adopt docs-site"))
	third := restoreID(t, succeeds(t, "adopt api-server"))
	last := restoreID(t, succeeds(t, "remove-repo api-server"))
	all := []string{last, third, second, first}

	for line, want := range map[string]string{
		"backups delete":                                "missing <backup-id>, or --older-than 30d",
		"backups delete --json":                         "missing <backup-id>",
		"backups delete " + first + " --older-than 30d": "not both",
		"backups delete --older-than soon":              `not "soon"`,
		"backups delete --older-than d":                 `not "d"`,
		"backups delete --older-than -3d":               `not "-3d"`,
		"backups delete --older-than 65535w":            `not "65535w"`, // too large to count with
		"backups --older-than 30d":                      "only for: mcpscope backups delete",
		"backups list " + first:                         "unexpected argument",
		"backups remove " + first:                       `"remove" is not one of list, delete`,
	} {
		out, err := captureRun(t, strings.Fields(line)...)
		var wrong *usageError
		if !errors.As(err, &wrong) || !strings.Contains(err.Error(), want) || out != "" {
			t.Errorf("%s: %v %s", line, err, out)
		}
	}
	refuses(t, "backups delete "+first+" nonsense", `there is no backup "nonsense"`, "mcpscope backups")
	succeeds(t, "backups delete --older-than 30d", "No backup is that old.")
	if got := decode[map[string]any](t, succeeds(t, "backups delete --older-than 30d --json"))["deleted"].([]any); len(got) != 0 {
		t.Errorf("deleted %v", got)
	}
	if got := backupIDs(t); !slices.Equal(got, all) {
		t.Fatalf("the backups are %v, want %v", got, all)
	}

	succeeds(t, "backups delete "+first, "Would delete "+first, "mcpscope backups delete "+first+" --confirm delete")
	succeeds(t, "backups delete --older-than 0h --json", "would_delete", "mcpscope backups delete --older-than 0h --confirm delete", first, second)
	if got := backupIDs(t); !slices.Equal(got, all) {
		t.Fatalf("a preview changed %v", got)
	}
	succeeds(t, "backups delete "+second+" "+first+" --confirm delete", "Deleted 2 backups for good.")
	ageBackup(t, third, 31)
	got := decode[struct{ Deleted []string }](t, succeeds(t, "backups delete --older-than 30d --confirm delete --json")).Deleted
	if !slices.Equal(got, []string{third}) || !slices.Equal(backupIDs(t), []string{last}) {
		t.Errorf("deleted %v, left %v", got, backupIDs(t))
	}
	succeeds(t, "restore "+last, "Put api-server back")
}

// A restore reads its backup under the lock of the settings, so to delete one waits for that lock.
func TestDeleteBackupsNeedsTheLock(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	id := restoreID(t, succeeds(t, "adopt "+filepath.Join(home, "api-server")))
	receipt := filepath.Join(manifest.BackupsDir(home), id, "receipt.json")

	lock := path + ".lock"
	if err := errors.Join(os.Remove(lock), os.Mkdir(lock, 0o700)); err != nil { // so nobody can get it
		t.Fatal(err)
	}
	out, err := captureRun(t, "backups", "delete", "--confirm", "delete", id, "--json")
	if got := decode[struct{ Deleted []string }](t, out).Deleted; err == nil || got == nil || len(got) != 0 {
		t.Errorf("without the lock: deleted %v, %v", got, err)
	}
	if out, err := captureRun(t, "backups", "delete", "--confirm", "delete", id); err == nil || strings.Contains(out, "Deleted") {
		t.Errorf("without the lock: %v\n%s", err, out)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}

	running := whileLocked(t, path, func() { readFile(t, receipt) }, []string{"backups", "delete", "--confirm", "delete", id})[0]
	if code := running.exitCode(t); code != 0 || len(backupIDs(t)) != 0 {
		t.Errorf("exit %d, %s left %v", code, running.stderr.String(), backupIDs(t))
	}
}

func TestRestoreTheLastChange(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	for line, want := range map[string]string{"restore": "missing <backup-id>, or --last", "restore some-id --last": "not both"} {
		_, err := captureRun(t, strings.Fields(line)...)
		var wrong *usageError
		if !errors.As(err, &wrong) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", line, err)
		}
	}
	// A switch has no backup, so a person must read here how to take it back.
	refuses(t, "restore --last", "there is no backup to restore. Connecting, ", "Take a switch back with mcpscope on or off")
	succeeds(t, "backups", "There are no backups. Connecting, ", "Take a switch back with mcpscope on or off.\n")
	succeeds(t, "adopt api-server")
	id := restoreID(t, succeeds(t, "adopt mobile-app"))
	rep := decode[migrate.RestoreReport](t, succeeds(t, "restore --last --json"))
	if rep.BackupID != id || rep.UndoBackupID == "" {
		t.Errorf("%+v", rep)
	}
	m := readManifest(t, path)
	if _, there := m.Repos["mobile-app"]; there || m.Repos["api-server"].Path == "" {
		t.Errorf("%+v", m.Repos)
	}
	// The newest backup is that of the restore now, and the change before it is taken back.
	refuses(t, "restore --last", "taken back already", "connected mobile-app", "mcpscope restore <backup-id>")
	succeeds(t, "restore "+rep.UndoBackupID, "Put mobile-app back")
	succeeds(t, "restore --last", "Put mobile-app back", " This took back: connected mobile-app.\n", "Undo with: ") // it is there again, so this takes it back again
	if out := succeeds(t, "restore "+id, "Nothing had to change. The backup is of ", ": connected mobile-app.\n"); strings.Contains(out, "Undo with") {
		t.Errorf("there is nothing to undo:\n%s", out)
	}
}

// A connect of version 0.3 that failed left its backup. After the next try had worked, a restore of the
// failed one disconnected the repository.
func TestRestoreAChangeThatDidNotFinish(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	failed := restoreID(t, succeeds(t, "adopt mobile-app"))
	receipt := filepath.Join(manifest.BackupsDir(manifest.DefaultStateDir()), failed, "receipt.json")
	edit := func(change func(rec map[string]any)) {
		t.Helper()
		rec := decode[map[string]any](t, readFile(t, receipt))
		change(rec)
		text, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, receipt, string(text))
	}
	// The app shows what the list says, and does not work it out again.
	listed := func(why string) {
		t.Helper()
		for _, b := range decode[[]listedBackup](t, succeeds(t, "backups --json")) {
			if b.ID == failed && (b.CanRestore != (why == "") || !strings.HasPrefix(b.WhyNot, why) || strings.Contains(b.WhyNot, "mcpscope ")) {
				t.Errorf("can restore: %v, because %q, want %q", b.CanRestore, b.WhyNot, why)
			}
		}
	}
	listed("")
	edit(func(rec map[string]any) { delete(rec, "completed_at") })
	ageBackup(t, failed, 1)
	succeeds(t, "backups", "connected mobile-app  did not finish\n")
	listed("")
	succeeds(t, "adopt api-server")                                                             // another repository
	succeeds(t, "restore "+restoreID(t, succeeds(t, "restore "+failed, "Put mobile-app back"))) // alone it can go back, and again

	edit(func(rec map[string]any) { rec["restored_at"] = rec["created_at"] })
	succeeds(t, "backups", "connected mobile-app  did not finish, taken back\n")
	refuses(t, "restore "+failed, "there is nothing to restore. This change did not finish (", ": connected mobile-app), and it is taken back already")
	listed("There is nothing to restore. This change did not finish, and it is taken back already.")

	later := restoreID(t, succeeds(t, "adopt mobile-app --servers linear"))
	edit(func(rec map[string]any) { delete(rec, "restored_at") })
	if list := decode[[]listedBackup](t, succeeds(t, "backups --json")); list[0].Later != "" || list[len(list)-1].Later != later {
		t.Errorf("the list does not name the backup to restore first: %+v", list)
	}
	refuses(t, "restore "+failed, "there is nothing to restore. ", "and a later one worked (", "Take that one back with: mcpscope restore "+later)
	listed("There is nothing to restore. This change did not finish, and a later one worked (")
	if m := readManifest(t, path); m.Repos["mobile-app"].Path == "" {
		t.Errorf("%+v", m.Repos)
	}
	succeeds(t, "restore "+later)
	listed("") // the restore of the later one is no later change
	succeeds(t, "restore "+failed, "Put mobile-app back")
}

// Nobody saw what a change replaced when somebody stopped it. So each next change of the repository says it.
func TestTheNextChangeAfterAStop(t *testing.T) {
	const own = `{"mcpServers":{"notion":{"command":"my-notion"}}}`
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	stopped := func(repo string) {
		t.Helper()
		writeFile(t, repo+"/.mcp.json", own)
		id := restoreID(t, succeeds(t, "adopt "+repo+" --servers notion --takeover-foreign"))
		receipt := filepath.Join(manifest.BackupsDir(manifest.DefaultStateDir()), id, "receipt.json")
		rec := decode[map[string]any](t, readFile(t, receipt))
		delete(rec, "completed_at")
		text, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, receipt, string(text))
	}
	stopped("mobile-app")
	gone := "note: The last change of this folder was stopped in the middle, and since then this is gone: the server notion in ~/mobile-app/.mcp.json."
	succeeds(t, "add-repo mobile-app --servers linear", gone)
	if out := succeeds(t, "add-repo mobile-app --servers sentry"); strings.Contains(out, "stopped in the middle") {
		t.Errorf("it says it again: %s", out)
	}
	back := "note: The last change of this folder was stopped in the middle, so MCPScope took it back first."
	stopped("api-server")
	id := restoreID(t, succeeds(t, "adopt api-server", "Connected api-server.\n", back))
	if text := readFile(t, "api-server/.mcp.json"); !strings.Contains(text, "my-notion") {
		t.Errorf("the connect does not keep it: %s", text)
	}
	succeeds(t, "restore "+id)
	if text := readFile(t, "api-server/.mcp.json"); text != own {
		t.Errorf("after one undo: %s", text)
	}
	stopped("api-server")
	succeeds(t, "remove-repo api-server --clean", "Disconnected api-server and removed what MCPScope wrote into it.\n", back)
	if text := readFile(t, "api-server/.mcp.json"); text != own {
		t.Errorf("after the disconnect: %s", text)
	}
}

// Version 0.3 did not write down which servers an import added.
func TestRestoreAnImportOfAnOldVersion(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	config := filepath.Join(home, ".claude.json")
	writeFile(t, config, `{"mcpServers":{"figma":{"url":"https://figma.example.com/mcp"},"stripe":{"url":"https://stripe.example.com/mcp"}}}`)
	id := decode[struct {
		BackupID string `json:"backup_id"`
	}](t, succeeds(t, "onboard --apply --json")).BackupID
	receipt := filepath.Join(manifest.BackupsDir(home), id, "receipt.json")
	rec := decode[map[string]any](t, readFile(t, receipt))
	for _, item := range rec["items"].([]any) {
		delete(item.(map[string]any), "after_rel")
	}
	old, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, receipt, string(old))
	writeFile(t, config, `{"mcpServers":{"stripe":{"url":"https://stripe.example.com/mcp"}}}`) // the person took figma out

	const stays = "figma stays, because MCPScope cannot tell whether this import added it. Remove it with: mcpscope remove figma"
	succeeds(t, "restore "+id, "Took back what MCPScope did at ", ": imported servers.\n", "  "+stays+"\n")
	if m := readManifest(t, path); m.Servers["figma"].URL == "" || m.Servers["stripe"].URL != "" {
		t.Errorf("%+v", m.Servers)
	}
	succeeds(t, "restore "+id, "Nothing had to change.", "  "+stays+"\n")
	if rep := decode[migrate.RestoreReport](t, succeeds(t, "restore "+id+" --json")); !slices.Contains(rep.Skipped, stays) {
		t.Errorf("%+v", rep)
	}
}

// Following advice from a different store must never clean up the default one.
func TestBackupAdviceKeepsTheStore(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	first := restoreID(t, succeeds(t, "adopt web-app"))
	ageBackup(t, first, 31)
	other := filepath.Join(home, "other's store")
	t.Setenv("MCPSCOPE_STATE_DIR", other)
	second := restoreID(t, succeeds(t, "adopt mobile-app"))
	ageBackup(t, second, 31)
	writeFile(t, "api-server/.mcp.json", theirNotion)
	keep := restoreID(t, succeeds(t, "adopt api-server --servers notion --takeover-foreign"))
	ageBackup(t, keep, 31)
	t.Setenv("MCPSCOPE_STATE_DIR", home)
	list, err := captureRun(t, "backups", "--state-dir", other)
	if err != nil {
		t.Fatal(err)
	}
	suffix := " --state-dir " + shellPath(other)
	_, line, ok := strings.Cut(list, "Preview deletion with: ")
	if !ok || !strings.Contains(list, "mcpscope restore <backup-id>"+suffix) {
		t.Fatal(list)
	}
	clean, _, _ := strings.Cut(line, "\n")
	if !strings.HasSuffix(clean, suffix) {
		t.Fatal(clean)
	}
	preview := inShell(t, home, clean)
	if !strings.Contains(preview, "Would delete "+second) {
		t.Fatal(preview)
	}
	out := inShell(t, home, clean+" --confirm delete")
	if !strings.Contains(out, "mcpscope backups delete "+keep+" --confirm lost"+suffix) || !slices.Equal(backupIDs(t), []string{first}) {
		t.Fatalf("the wrong store: %s", out)
	}
	if _, err := captureRun(t, "backups", "delete", "--confirm", "delete", keep, "--state-dir", other); err == nil || !strings.Contains(err.Error(), "mcpscope restore "+keep+suffix) {
		t.Fatalf("the wrong restore command: %v", err)
	}
	t.Setenv("MCPSCOPE_STATE_DIR", other)
	if !slices.Equal(backupIDs(t), []string{keep}) {
		t.Errorf("cleanup missed %s", second)
	}
	t.Setenv("MCPSCOPE_STATE_DIR", home)
	out, err = captureRun(t, "restore", keep, "--state-dir", other)
	if err != nil || !strings.Contains(out, "Undo with: mcpscope restore ") || !strings.Contains(out, suffix) {
		t.Fatalf("the wrong undo command: %s, %v", out, err)
	}
	if _, err := captureRun(t, "restore", "--last", "--state-dir", other); err == nil || !strings.Contains(err.Error(), "mcpscope backups"+suffix) {
		t.Fatalf("the wrong advice after an undo: %v", err)
	}
}

func TestBackupDeletionTellsOnlyItsService(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	other := filepath.Join(home, "other")
	id := restoreID(t, succeeds(t, "adopt mobile-app --state-dir "+other))
	var changes atomic.Int32
	fakeService(t, home, func(w http.ResponseWriter, r *http.Request) { t.Error("not the default store") })
	fakeService(t, other, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/backups/changed" {
			t.Errorf("unexpected change: %s %s", r.Method, r.URL.Path)
		}
		changes.Add(1)
		_, _ = w.Write([]byte(`{"success":true}`))
	})
	succeeds(t, "backups delete --older-than 30d --state-dir "+other)
	refuses(t, "backups delete missing --state-dir "+other, "no backup")
	if changes.Load() != 0 {
		t.Fatal("a deletion that took nothing announced a change")
	}
	succeeds(t, "backups delete "+id+" --confirm delete --state-dir "+other)
	if changes.Load() != 1 {
		t.Errorf("got %d announcements, want one", changes.Load())
	}
}

// Repeating the connection changes no settings, so a manifest reload alone gives readers no news.
func TestReconnectAnnouncesANewBackup(t *testing.T) {
	for _, verb := range []string{"adopt", "add-repo"} {
		t.Run(verb, func(t *testing.T) {
			home := testHome(t)
			saveFixture(t, home)
			t.Chdir(home)
			line := verb + " mobile-app --vendors claude --servers notion"
			first := restoreID(t, succeeds(t, line))
			var changes atomic.Int32
			fakeService(t, home, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/reload" && r.URL.Query().Get("backups") == "changed" {
					changes.Add(1)
				}
				_, _ = w.Write([]byte(`{"success":true}`))
			})
			second := restoreID(t, succeeds(t, line))
			if changes.Load() != 1 || first == second || !slices.Equal(backupIDs(t), []string{second, first}) {
				t.Errorf("got %d announcements for the new backup", changes.Load())
			}
		})
	}
}

func TestDeleteChecksAllApprovedLossesBeforeRemovingAnything(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	ordinary := restoreID(t, succeeds(t, "adopt mobile-app"))
	writeFile(t, "api-server/.mcp.json", theirNotion)
	keep := restoreID(t, succeeds(t, "adopt api-server --servers notion --takeover-foreign"))
	line := "backups delete " + ordinary + " " + keep
	succeeds(t, line, "Nothing was deleted", "Would delete "+ordinary, keep+" stays", "--confirm lost")
	refuses(t, line+" --confirm delete", "--confirm lost")
	input(t, `{"`+keep+`":["the server linear"]}`)
	refuses(t, line+" --confirm lost --check-loss-stdin", "changed list")
	if got := backupIDs(t); !slices.Equal(got, []string{keep, ordinary}) {
		t.Fatalf("a stale confirmation removed part of the selection: %v", got)
	}
	input(t, `{"`+keep+`":["the server notion in ~/api-server/.mcp.json"]}`)
	succeeds(t, line+" --confirm lost --check-loss-stdin", "Deleted 2 backups for good.")
}

func TestTrustAndRestoreAnnounceBackups(t *testing.T) {
	home, _ := codexHome(t, codexModel)
	var changes atomic.Int32
	fakeService(t, home, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/reload" && r.URL.Query().Get("backups") == "changed" {
			changes.Add(1)
		}
		_, _ = w.Write([]byte(`{"success":true}`))
	})
	id := restoreID(t, succeeds(t, "trust web-app --yes"))
	succeeds(t, "restore "+id)
	if changes.Load() != 2 {
		t.Fatalf("got %d announcements for trust and restore", changes.Load())
	}
}

func TestRemoveRestoresAnEntryInClaudeSettings(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	writeFile(t, "api-server/.mcp.json", "{}")
	git(t, "api-server", "add", ".mcp.json")
	writeFile(t, ".claude.json", `{"projects":{"`+home+`/api-server":`+theirNotion+`}}`)
	succeeds(t, "adopt api-server --vendors claude --servers notion --takeover-foreign --claude-local-fallback")
	connected := readFile(t, ".claude.json")
	id := restoreID(t, succeeds(t, "remove notion"))
	if readFile(t, ".claude.json") == connected {
		t.Fatal("the removal did not change the fallback")
	}
	succeeds(t, "restore "+id)
	if got := readFile(t, ".claude.json"); !strings.Contains(got, "/mcp/r/api-server/s/notion") || strings.Contains(got, "notion.example/own") {
		t.Errorf("the fallback after the restore: %s", got)
	}
}

func TestRemoveRestoresCodexApprovalAfterAnotherEdit(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	const path = "mobile-app/.codex/config.toml"
	writeFile(t, path, "[mcp_servers.linear]\ncommand = \"first\"\n")
	succeeds(t, "adopt mobile-app --vendors codex --servers notion")
	writeFile(t, path, readFile(t, path)+"\n[mcp_servers.notion.tools.search]\napproval_mode = \"approve\"\n")
	id := restoreID(t, succeeds(t, "remove notion"))
	writeFile(t, path, strings.Replace(readFile(t, path), "first", "second", 1))
	succeeds(t, "restore "+id)
	if got := readFile(t, path); !strings.Contains(got, "second") || !strings.Contains(got, `approval_mode = "approve"`) {
		t.Errorf("the approval or later edit went away: %s", got)
	}
}

func TestZeroAgeIncludesChangesInTheSameSecond(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	first := restoreID(t, succeeds(t, "adopt web-app"))
	ageBackup(t, first, -1)
	second := restoreID(t, succeeds(t, "adopt mobile-app"))
	list := decode[[]listedBackup](t, succeeds(t, "backups --json"))
	if list[0].ID != second || list[0].CreatedAt > list[0].CompletedAt {
		t.Errorf("the change ended before it began")
	}
	succeeds(t, "backups delete --older-than 0h --confirm delete", "Deleted 2 backups")
}

func TestDeleteCommandMatchesThePreview(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	writeFile(t, "api-server/.mcp.json", theirNotion)
	keep := restoreID(t, succeeds(t, "adopt api-server --servers notion --takeover-foreign"))
	ordinary := restoreID(t, succeeds(t, "adopt mobile-app"))
	line := "backups delete " + ordinary + " " + keep
	type preview struct {
		WouldDelete []string `json:"would_delete"`
		Kept        []keptBackup
		Command     string
	}
	view := decode[preview](t, succeeds(t, line+" --json"))
	want := "mcpscope backups delete " + ordinary + " --confirm delete"
	text := succeeds(t, line, "mcpscope backups delete "+keep+" --confirm lost")
	if !slices.Equal(view.WouldDelete, []string{ordinary}) || view.Command != want || !strings.Contains(text, "To delete for good: "+want+"\n") {
		t.Errorf("the confirmation must cover just the preview: %+v\n%s", view, text)
	}
	inShell(t, home, view.Command)
	if !slices.Equal(backupIDs(t), []string{keep}) {
		t.Fatal("the suggested command deleted the protected backup")
	}
	ageBackup(t, keep, 35)
	for _, selection := range []string{keep, "--older-than 30d"} {
		line = "backups delete " + selection
		view = decode[preview](t, succeeds(t, line+" --json"))
		text = succeeds(t, line, "mcpscope backups delete "+keep+" --confirm lost")
		if len(view.WouldDelete) != 0 || len(view.Kept) != 1 || view.Command != "" || strings.Contains(text, "To delete for good:") {
			t.Errorf("nothing to delete: %+v\n%s", view, text)
		}
	}
}

func TestOnlyServerEntriesMatterInGlobalCodexSettings(t *testing.T) {
	for _, edit := range []string{"model", "trust"} {
		t.Run(edit, func(t *testing.T) {
			home := testHome(t)
			t.Chdir(home)
			succeeds(t, "init --empty")
			const path = ".codex/config.toml"
			writeFile(t, path, "model = \"first\"\n\n[mcp_servers.notion]\nurl = \"https://notion.example.org/mcp\"\n")
			id := restoreID(t, succeeds(t, "onboard --apply --prune-global"))
			switch edit {
			case "model":
				writeFile(t, path, "model = \"second\"\n")
				succeeds(t, "restore --last")
				refuses(t, "restore --last", "already")
			case "trust":
				git(t, home, "init", "-q", "web-app")
				succeeds(t, "adopt web-app --vendors codex --servers notion")
				succeeds(t, "trust web-app --yes")
				succeeds(t, "restore "+id)
			}
			list := decode[[]listedBackup](t, succeeds(t, "backups --json"))
			i := slices.IndexFunc(list, func(b listedBackup) bool { return b.ID == id })
			if i < 0 || list[i].RestoredAt == "" || len(list[i].OnlyCopyOf) > 0 {
				t.Errorf("a global setting kept a restored backup open")
			}
			text := readFile(t, path)
			if !strings.Contains(text, "notion.example.org") || edit == "model" && !strings.Contains(text, "second") || edit == "trust" && !strings.Contains(text, "trusted") {
				t.Errorf("a server or later setting was lost: %s", text)
			}
		})
	}
}

func TestDeletionKeepsAnUnfinishedRemoval(t *testing.T) {
	home := testHome(t)
	t.Chdir(home)
	succeeds(t, "init --empty")
	add := func() {
		succeeds(t, "add sentry https://sentry.example.org/mcp")
		input(t, "test-value\n")
		succeeds(t, "vault set-header sentry X-Api-Key --value-stdin")
	}
	add()
	id := restoreID(t, succeeds(t, "remove sentry"))
	// Recreate a stop between saving the settings and erasing the stored key.
	path := manifest.DefaultManifestPath()
	after := readFile(t, path)
	add()
	writeFile(t, path, after)
	stopChange(t, id)
	ageBackup(t, id, 35)
	const reason = "unfinished removal of sentry"
	succeeds(t, "backups delete --older-than 30d --confirm delete", id+" stays", reason, "--confirm lost")
	refuses(t, "backups delete "+id+" --confirm delete", reason, "--confirm lost")
	succeeds(t, "backups delete "+id+" --confirm lost", "Deleted 1 backup")
}
