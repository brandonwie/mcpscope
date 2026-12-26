package doctor_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/doctor"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// npm reads .gitignore and .npmignore, but not .git/info/exclude, so npm publish sent the access token to everybody. And
// nobody said it, because Git shows nothing.
func TestHealthNamesAPackageWithTheToken(t *testing.T) {
	home, m := isolatedHome(t), newManifest()
	webApp := newRepo(t, filepath.Join(home, "web-app"))
	connect(m, "web-app", webApp, "claude", "codex")
	if rep, err := renderer.Render(m, renderer.Options{EnsureExclude: true}); err != nil || rep.Refused {
		t.Fatalf("%+v %v", rep, err)
	}
	published := func() []doctor.CheckResult {
		return slices.DeleteFunc(doctor.Run(context.Background(), m).Checks, func(c doctor.CheckResult) bool { return c.Name != "render.published" })
	}
	if got := published(); len(got) > 0 {
		t.Fatalf("there is no package: %+v", got)
	}
	if err := os.WriteFile(filepath.Join(webApp, "package.json"), []byte(`{"name": "@web/app", "version": "1.0.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	const message = "npm publish in ~/web-app would put the access token of MCPScope into the package @web/app, in .mcp.json and .codex/config.toml."
	const way = `Hide them from npm with: printf '%s\n' /.mcp.json /.codex/config.toml >> ~/web-app/.gitignore`
	if got := published(); len(got) != 1 || got[0].Status != "warn" || got[0].Message != message || got[0].Remediation != way {
		t.Fatalf("got  %+v\nwant %q %q", got, message, way)
	}
	if out, err := exec.Command("sh", "-c", strings.TrimPrefix(way, "Hide them from npm with: ")).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if got := published(); len(got) > 0 {
		t.Errorf("after the command that helps: %+v", got)
	}
}

// Two computers can use one folder, for example on a network disk. Each MCPScope wrote its own access token into the files
// and called those of the other one out of date.
func TestHealthNamesASecondMCPScope(t *testing.T) {
	home, m := isolatedHome(t), newManifest()
	webApp := newRepo(t, filepath.Join(home, "web-app"))
	connect(m, "web-app", webApp, "claude", "codex", "agy", "opencode")
	render := func() []string {
		t.Helper()
		rep, err := renderer.Render(m, renderer.Options{EnsureExclude: true})
		if err != nil || rep.Refused {
			t.Fatalf("%+v %v", rep, err)
		}
		return rep.News()
	}
	first := manifest.DefaultStateDir()
	render()
	t.Setenv("MCPSCOPE_STATE_DIR", filepath.Join(home, "second"))
	if _, err := manifest.EnsureLocalToken(manifest.DefaultStateDir(), ""); err != nil {
		t.Fatal(err)
	}
	if notes := render(); len(notes) > 0 {
		t.Errorf("the second one knows of no other: %q", notes)
	}

	t.Setenv("MCPSCOPE_STATE_DIR", first)
	const message = "~/web-app: another MCPScope, for example of a second computer, also writes the config files here, and agents can use only the last one."
	const way = "Disconnect the folder on one of the two. Repair it with: mcpscope remove-repo web-app"
	if got := find(t, doctor.Run(context.Background(), m), "render.two_writers"); got.Status != "warn" || got.Message != message || got.Remediation != way {
		t.Errorf("got  %+v\nwant %q %q", got, message, way)
	}
	if notes := render(); !slices.Equal(notes, []string{message + " " + way}) {
		t.Errorf("the render: %q", notes)
	}
	if notes := render(); len(notes) > 0 {
		t.Errorf("the files are its own again: %q", notes)
	}

	// The owner makes a new access token: that is no other MCPScope.
	if err := os.WriteFile(manifest.LocalTokenPath(first), []byte(strings.Repeat("ab", 32)), 0o600); err != nil {
		t.Fatal(err)
	}
	if notes := render(); len(notes) > 0 {
		t.Errorf("after a new access token: %q", notes)
	}
}
