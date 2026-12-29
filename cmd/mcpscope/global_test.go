package main

import (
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
