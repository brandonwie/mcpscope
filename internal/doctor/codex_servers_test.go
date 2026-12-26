package doctor_test

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/brandonwie/mcpscope/internal/doctor"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// The own settings of Codex can keep it from starting in a repository, and can turn a server off that is on
// there. The check said that everything is healthy.
func TestHealthReadsTheOwnSettingsOfCodex(t *testing.T) {
	home, m := isolatedHome(t), newManifest()
	webApp := newRepo(t, filepath.Join(home, "web-app"))
	connect(m, "web-app", webApp, "codex")
	render := func() {
		t.Helper()
		if rep, err := renderer.Render(m, renderer.Options{EnsureExclude: true}); err != nil || rep.Refused {
			t.Fatalf("%+v %v", rep, err)
		}
	}
	render()
	trust := "[projects.\"" + webApp + "\"]\ntrust_level = \"trusted\"\n"
	settings := func(text string) *doctor.Report {
		t.Helper()
		write(t, filepath.Join(home, ".codex", "config.toml"), text)
		return doctor.Run(context.Background(), m)
	}
	starts := func(rep *doctor.Report) bool {
		return !slices.ContainsFunc(rep.Checks, func(c doctor.CheckResult) bool { return c.Name == "codex.servers" })
	}
	is := func(got doctor.CheckResult, status, message, remediation string) {
		t.Helper()
		if got.Status != status || got.Message != message || got.Remediation != remediation {
			t.Errorf("got  %+v\nwant %s %q %q", got, status, message, remediation)
		}
	}
	const fine, command = "All config files are up to date.", "[mcp_servers.notion]\ncommand = \"notion-mcp\"\n"

	rep := settings(trust)
	is(find(t, rep, "render.drift"), "ok", fine, "")
	if !starts(rep) {
		t.Errorf("Codex starts: %+v", rep.Checks)
	}

	rep = settings(trust + command)
	is(find(t, rep, "codex.servers"), "fail", "Codex does not start in web-app, because its own settings have a command for notion and MCPScope has an address for it. The command takes notion out of Codex in every folder, with its keys.",
		"Repair it with: codex mcp remove notion")
	is(find(t, rep, "render.drift"), "ok", fine, "")
	is(find(t, rep, "codex.trust"), "ok", "Codex trusts all your repositories.", "")

	// It starts where it ignores the file of MCPScope. It would not after a yes.
	rep = settings(command)
	is(find(t, rep, "codex.trust"), "warn", "Codex does not trust these folders yet, so it ignores their settings: ~/web-app.",
		"First run `codex mcp remove notion`, because Codex would not start there otherwise. That takes notion out of Codex in every folder, with its keys. Open Codex once in each of these folders and accept its question, or run there: mcpscope trust")
	if !starts(rep) {
		t.Errorf("Codex starts: %+v", rep.Checks)
	}

	rep = settings(trust + "[mcp_servers.notion]\nenabled = false\n")
	is(find(t, rep, "render.drift"), "fail", "Some config files are out of date: ~/web-app/.codex/config.toml.", "Write them again with: mcpscope render")
	render()
	is(find(t, doctor.Run(context.Background(), m), "render.drift"), "ok", fine, "")
}
