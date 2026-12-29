package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/migrate"
)

func TestGlobalAppCommandsAndUndoLast(t *testing.T) {
	home := testHome(t)
	for _, key := range []string{"CODEX_HOME", "CLAUDE_CONFIG_DIR", "OPENCODE_CONFIG_DIR", "XDG_CONFIG_HOME"} {
		t.Setenv(key, "")
	}
	path := saveFixture(t, home)
	succeeds(t, "render")
	before := readFile(t, path)
	flags := "--global --json --vendors claude,codex "
	preview := decode[migrate.GlobalReport](t, succeeds(t, "on "+flags+"--dry-run -- linear"))
	if !preview.DryRun || len(preview.Blocked) > 0 || len(preview.PlanSHA256) != 64 || readFile(t, path) != before {
		t.Fatalf("unusable preview: %+v", preview)
	}
	refuses(t, "on "+flags+"--plan-sha stale -- linear", "changed after the preview")
	on := decode[migrate.GlobalReport](t, succeeds(t, "on "+flags+"--plan-sha "+preview.PlanSHA256+" -- linear"))
	if !on.Enabled || on.BackupID == "" {
		t.Fatalf("unexpected result: %+v", on)
	}
	refuses(t, "off linear --repo web-app", "Global")
	refuses(t, "toggle docs-site linear off", "Global")
	refuses(t, "off linear --global --remove", "cannot be combined")
	personal := filepath.Join(home, ".claude.json")
	if !strings.Contains(readFile(t, personal), "/mcp/g/linear-team") {
		t.Fatal("personal settings missing")
	}
	public := succeeds(t, "status --json")
	if strings.Contains(public, "Bearer ") || strings.Contains(public, "access_digest") || !strings.Contains(public, "global_by") {
		t.Fatal("unexpected public status")
	}
	off := decode[migrate.GlobalReport](t, succeeds(t, "off --json --global --dry-run -- linear"))
	if off.Enabled || len(off.Agents) != 2 || len(off.ProjectOn) != 2 {
		t.Fatalf("bad off preview: %+v", off)
	}
	succeeds(t, "restore --last")
	refuses(t, "restore --last", "taken back already")
	if readManifest(t, path).Global.Servers["linear"].Enabled {
		t.Fatal("second undo re-enabled Global")
	}
	if data, _ := os.ReadFile(personal); strings.Contains(string(data), "linear-team") {
		t.Fatal("Global entry remained after undo")
	}
}

func TestGlobalPreviewExplainsWhatWillReturn(t *testing.T) {
	home := testHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	path := saveFixture(t, home)
	succeeds(t, "render")
	succeeds(t, "off linear --repo docs-site")
	refuses(t, "on linear --global --vendors unknown", "--vendors does not know")
	refuses(t, "on linear --global --replace", "--plan-sha")
	refuses(t, "on linear --dry-run", "require --global")
	refuses(t, "on github --global", "signs in")
	refuses(t, "on postgres-local --global", "shim")
	personal := filepath.Join(home, ".claude.json")
	before := readFile(t, path)
	previous := `{"mcpServers":{"linear":{"type":"http","url":"https://personal.example/mcp"}}}`
	writeFile(t, personal, previous)
	flags := "linear --global --vendors claude "
	report := succeeds(t, "on "+flags+"--dry-run", "Preview of Global on", "blocked in claude",
		"on after Global turns off: web-app", "off after Global turns off: docs-site", "Resolve the blocked files", "plan:")
	succeeds(t, "on notion --global --vendors claude --dry-run", "no project entry after Global turns off: docs-site, web-app")
	if strings.Contains(report, "personal.example") || readFile(t, path) != before || readFile(t, personal) != previous {
		t.Fatal("preview disclosed the existing server URL or wrote to disk")
	}
	refuses(t, "on "+flags, "nothing changed")
	approval := succeeds(t, "on "+flags+"--dry-run --replace", "replace in claude")
	_, hash, ok := strings.Cut(approval, "  plan: ")
	if !ok || len(strings.TrimSpace(hash)) != 64 {
		t.Fatal("preview did not supply a usable plan")
	}
	succeeds(t, "on "+flags+"--replace --plan-sha "+strings.TrimSpace(hash), "Global is on for linear.", "undo: mcpscope restore")
	succeeds(t, "status", "Global", "global", "Global for claude")
	succeeds(t, "off linear --global", "Global is off for linear.", "restore in claude", "undo: mcpscope restore")
	if !strings.Contains(readFile(t, personal), "personal.example") || readManifest(t, path).Repos["docs-site"].Servers["linear"].Enabled {
		t.Fatal("Global did not restore the personal entry and the saved off choice")
	}
}

func TestGlobalRefusesOlderServiceBeforeWriting(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	fakeService(t, home, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) })
	refuses(t, "on linear --global --vendors claude", "does not support Global")
	if _, err := os.Stat(filepath.Join(home, ".claude.json")); !os.IsNotExist(err) {
		t.Fatal("Global touched personal settings while the older service was running")
	}
}

func TestGlobalReconnectKeepsSavedSwitches(t *testing.T) {
	for _, line := range []string{
		"adopt docs-site --servers linear --dry-run",
		"adopt docs-site --servers linear",
		"add-repo docs-site --servers linear",
		"add-repo docs-site --from-config personal.json",
		"add-repo docs-site --servers linear --vendors codex",
		"adopt docs-site --servers notion",
	} {
		t.Run(line, func(t *testing.T) {
			home := testHome(t)
			t.Setenv("CODEX_HOME", "")
			t.Setenv("CLAUDE_CONFIG_DIR", "")
			path := saveFixture(t, home)
			t.Chdir(home)
			succeeds(t, "render")
			succeeds(t, "off linear --repo docs-site")
			name := "linear"
			if strings.HasSuffix(line, " notion") {
				name = "notion"
			}
			succeeds(t, "on "+name+" --global --vendors claude")
			writeFile(t, "personal.json", `{"mcpServers":{"linear":{"type":"http","url":"https://linear.example.com/mcp"}}}`)
			personal := readFile(t, ".claude.json")
			refuses(t, line, "Global", "docs-site")
			if readFile(t, ".claude.json") != personal {
				t.Fatal("reconnect touched personal settings")
			}
			succeeds(t, "off "+name+" --global")
			saved := readManifest(t, path).Repos["docs-site"].Servers
			if entry, ok := saved["linear"]; !ok || entry.Enabled {
				t.Fatal("lost the saved off choice")
			}
			if _, listed := saved["notion"]; listed {
				t.Fatal("an unlisted server was added")
			}
		})
	}
}

func TestGlobalReconnectCanKeepTheSameSwitchOrChangeOtherAgents(t *testing.T) {
	home := testHome(t)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	path := saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "render")
	succeeds(t, "on linear --global --vendors claude")
	succeeds(t, "add-repo docs-site --servers linear,notion")
	succeeds(t, "on notion --global --vendors codex")
	succeeds(t, "off notion --repo docs-site")
	succeeds(t, "adopt docs-site --servers notion")
	succeeds(t, "off linear --global")
	succeeds(t, "off notion --global")
	saved := readManifest(t, path).Repos["docs-site"].Servers
	if !saved["linear"].Enabled || !saved["notion"].Enabled {
		t.Fatal("Global changed the saved switch of an unaffected agent")
	}
}
