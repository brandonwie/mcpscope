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
