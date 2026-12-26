package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

var restoreCommand = regexp.MustCompile(`mcpscope restore (\S+)`)

// restoreID returns the backup that a text offers to restore.
func restoreID(t *testing.T, text string) string {
	t.Helper()
	found := restoreCommand.FindStringSubmatch(text)
	if found == nil {
		t.Fatalf("the text names no backup:\n%s", text)
	}
	return found[1]
}

func TestOldSettingsMoveFirst(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	t.Chdir(home)
	old := manifest.LegacyManifestPath()
	if err := os.MkdirAll(filepath.Dir(old), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, old); err != nil {
		t.Fatal(err)
	}
	b3 := filepath.Join(home, "b3.json")
	if err := os.WriteFile(b3, []byte(`{"servers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"init", "init --empty --force", "import-b3 " + b3, "onboard", "adopt web-app", "add-repo web-app --no-render",
		"on notion --repo web-app", "doctor", "service install",
	} {
		if out, err := captureRun(t, strings.Fields(line)...); err == nil || !strings.Contains(out+err.Error(), "mcpscope migrate-home") {
			t.Errorf("%s: %v\n%s", line, err, out)
		}
		if _, err := os.Stat(path); err == nil {
			t.Fatalf("%s made new settings, and the move does not touch the old ones after that", line)
		}
	}
	if out, err := captureRun(t, "status"); err != nil || !strings.Contains(out, "mcpscope migrate-home") || strings.Contains(out, "service install") || !strings.Contains(out, "web-app") {
		t.Errorf("status: %v\n%s", err, out)
	}

	if out, err := captureRun(t, "migrate-home"); err != nil || !strings.HasPrefix(out, "Moved") {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := captureRun(t, "migrate-home"); err != nil || !strings.HasPrefix(out, "There is nothing to move.") || strings.Contains(out, "old settings") {
		t.Errorf("after the move: %v\n%s", err, out)
	}
	// Without the backup of a move, somebody made the new settings from nothing.
	if err := os.RemoveAll(manifest.BackupsDir(home)); err != nil {
		t.Fatal(err)
	}
	if out, err := captureRun(t, "migrate-home"); err != nil || !strings.HasPrefix(out, "Nothing moved") || !strings.HasSuffix(out, "left alone: ~/.config/mcpscope/manifest.json\n") {
		t.Errorf("next to new settings: %v\n%s", err, out)
	}
	out, err := captureRun(t, "migrate-home", "--dry-run", "--json")
	if err != nil || !slices.Contains(decode[struct{ Skipped []string }](t, out).Skipped, old) {
		t.Errorf("next to new settings: %v\n%s", err, out)
	}
}

// The old settings stay in their place, and the backup of their move can be deleted. The settings of today
// are still the same ones then, and nobody may be told to move them away.
func TestOldSettingsMoveOnlyOnce(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	old := manifest.LegacyManifestPath()
	writeFile(t, old, readFile(t, path))
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "backups delete --confirm delete "+restoreID(t, succeeds(t, "migrate-home", "Moved")), "Deleted 1 backup")
	if out := succeeds(t, "migrate-home"); out != "There is nothing to move. Everything is in ~.\n" {
		t.Errorf("without the backup of the move:\n%s", out)
	}
	if skipped := decode[struct{ Skipped []string }](t, succeeds(t, "migrate-home --json")).Skipped; skipped == nil || len(skipped) != 0 {
		t.Errorf("it skipped %v", skipped)
	}
	writeFile(t, old, readFile(t, old)+"\n") // somebody uses version 0.2 again
	succeeds(t, "migrate-home", "left alone: ~/.config/mcpscope/manifest.json")
}

func TestForceKeepsTheOldManifest(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	_, err := captureRun(t, "init")
	if err == nil || !strings.Contains(err.Error(), "with 2 repositories and 6 servers") || !strings.Contains(err.Error(), "mcpscope onboard") || strings.Contains(err.Error(), "--force") {
		t.Errorf("a second init: %v", err)
	}
	out, err := captureRun(t, "init", "--empty", "--force")
	if err != nil {
		t.Fatal(err)
	}
	if m := readManifest(t, path); len(m.Repos)+len(m.Servers) != 0 {
		t.Fatalf("not a new manifest: %+v", m)
	}
	if out, err := captureRun(t, "restore", restoreID(t, out)); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if m := readManifest(t, path); len(m.Repos) != 2 || len(m.Servers) != 6 {
		t.Errorf("the restore brought back %d repositories and %d servers", len(m.Repos), len(m.Servers))
	}

	b3 := filepath.Join(home, "b3.json")
	if err := os.WriteFile(b3, []byte(`{"servers":{"linear":{"transport":"http","url":"https://linear.example.com/mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err = captureRun(t, "import-b3", b3, "--force", "--json"); err != nil {
		t.Fatal(err)
	}
	imported := decode[map[string]any](t, out)
	id, _ := imported["backup_id"].(string)
	if _, err := os.Stat(filepath.Join(manifest.BackupsDir(home), id, "receipt.json")); err != nil || id == "" {
		t.Errorf("import-b3 --force names no backup: %s", out)
	}
	if list, ok := imported["skipped"].([]any); !ok || len(list) != 0 {
		t.Errorf("a list is never null: %s", out)
	}
	if imported["kept_file"] != "" {
		t.Errorf("there is no damaged file: %s", out)
	}

	// A program must find each of the damaged files, also after two of them in one second.
	kept := map[string]bool{}
	for _, damaged := range []string{"{1", "{2", "{3"} {
		writeFile(t, path, damaged)
		file := decode[map[string]any](t, succeeds(t, "import-b3 "+b3+" --force --json"))["kept_file"].(string)
		if kept[file] || readFile(t, file) != damaged {
			t.Errorf("%s has %q, want %q", file, readFile(t, file), damaged)
		}
		kept[file] = true
	}
}

// Settings of a newer version are not damaged, so no command starts over with them, also not with --force, and
// init does not name that way.
func TestInitWithSettingsOfANewerVersion(t *testing.T) {
	home := testHome(t)
	path, b3 := filepath.Join(home, "manifest.json"), filepath.Join(home, "b3.json")
	writeFile(t, b3, `{"servers":{}}`)
	const newer = `{"schema_version": 99, "servers": []}`
	if err := os.WriteFile(path, []byte(newer), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"init", "init --force", "import-b3 " + b3, "import-b3 " + b3 + " --force", "status", "onboard"} {
		_, err := captureRun(t, strings.Fields(line)...)
		if err == nil || !strings.Contains(err.Error(), "from a newer MCPScope. Open the newer one again, or update this one") || strings.Contains(err.Error(), "--force") {
			t.Errorf("%s: %v", line, err)
		}
	}
	if readFile(t, path) != newer {
		t.Error("the settings changed")
	}
}

// The old file moved away before the new one was there. When somebody killed the command in between, MCPScope had no settings
// at all. A link of the owner moved too, and then his own file was not the settings any more.
func TestForceLeavesTheSettingsInTheirPlace(t *testing.T) {
	home := testHome(t)
	path, mine := filepath.Join(home, "manifest.json"), filepath.Join(home, "dotfiles", "mcpscope.json")
	const damaged = `{"servers": {`
	if err := errors.Join(os.Mkdir(filepath.Dir(mine), 0o755), os.WriteFile(mine, []byte(damaged), 0o600), os.Symlink(mine, path)); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "init --force")
	if target, err := os.Readlink(path); target != mine {
		t.Errorf("the link is gone: %v", err)
	}
	if m := readManifest(t, mine); len(m.Servers) != 1 {
		t.Errorf("%+v", m)
	}
	kept, _ := filepath.Glob(path + ".2*")
	if len(kept) != 1 || readFile(t, kept[0]) != damaged {
		t.Errorf("kept %v", kept)
	}
}

func TestInitWithADamagedManifest(t *testing.T) {
	home := testHome(t)
	path := filepath.Join(home, "manifest.json")
	const damaged = `{"servers": {`
	if err := os.WriteFile(path, []byte(damaged), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := captureRun(t, "init"); err == nil || !strings.Contains(err.Error(), "cannot read it") || !strings.Contains(err.Error(), "--force") {
		t.Errorf("init: %v", err)
	}
	wrong := newManifest()
	wrong.Servers["linear"] = manifest.ServerConfig{Transport: "http"} // without an address it cannot be saved
	if _, err := createManifest(path, true, wrong); err == nil || readFile(t, path) != damaged {
		t.Errorf("after a failure, the old file is not in its place: %v", err)
	}
	out, err := captureRun(t, "init", "--force")
	if err != nil {
		t.Fatal(err)
	}
	kept, _ := filepath.Glob(path + ".2*")
	if len(kept) != 1 || !strings.Contains(out, tilde(kept[0])) {
		t.Fatalf("kept %v:\n%s", kept, out)
	}
	if raw, err := os.ReadFile(kept[0]); err != nil || string(raw) != damaged || json.Valid(raw) {
		t.Errorf("the old file: %q, %v", raw, err)
	}
}

// A start over used to move damaged settings away before saving the new ones. A stop
// between the two left only the dated copy, which neither doctor nor init mentioned.
func TestTheLastDamagedSettingsAreNamed(t *testing.T) {
	home := testHome(t)
	path := filepath.Join(home, "manifest.json")
	t.Setenv("MCPSCOPE_STATE_DIR", home)
	t.Setenv("MCPSCOPE_MANIFEST", path)
	const latest = ".20260102-100000-10"
	for _, suffix := range []string{".20260101-110000", ".20260102-100000-9", latest, ".20260102-100001.bak"} {
		if err := os.WriteFile(path+suffix, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, cmd := range []string{"doctor", "init"} {
		out, err := captureRun(t, cmd)
		if (err != nil) != (cmd == "doctor") || !strings.Contains(out, "manifest.json"+latest) {
			t.Errorf("%s: %v\n%s", cmd, err, out)
		}
	}
	if readFile(t, path+latest) != "{" {
		t.Fatal("the damaged settings changed")
	}
}

// A folder cannot have a second hard link. The fallback must not move it away.
func TestStartOverNeverMovesAFolderOfSettings(t *testing.T) {
	home := testHome(t)
	path := filepath.Join(home, "manifest.json")
	t.Setenv("MCPSCOPE_STATE_DIR", home)
	t.Setenv("MCPSCOPE_MANIFEST", path)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := replaceDamaged(path, func() error {
		t.Fatal("attempted a save without a copy of the settings")
		return nil
	}); err == nil {
		t.Fatal("replaced a folder")
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		t.Fatalf("the folder is gone: %v", err)
	}
}
