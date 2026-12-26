package main

import (
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

func defaultFixture(t *testing.T) string {
	t.Helper()
	home := testHome(t)
	t.Chdir(home)
	t.Setenv("MCPSCOPE_STATE_DIR", home)
	t.Setenv("MCPSCOPE_MANIFEST", filepath.Join(home, "manifest.json"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	return saveFixture(t, home)
}

func TestComputerDefaultAndRepositoryChoices(t *testing.T) {
	path := defaultFixture(t)
	var reloads atomic.Int32
	stop := fakeService(t, filepath.Dir(path), func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/reload" {
			t.Errorf("unexpected request %s", r.URL)
		}
		reloads.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	out := succeeds(t, "default notion on --json")
	stop()
	res := decode[switchResult](t, out)
	if res.Repo != "" || res.Server != "notion" || !res.Enabled || res.Exposure != "native" || res.Applies != "new_sessions" ||
		res.Render == nil || len(res.Render.Actions) == 0 || res.Problem != "" || res.Outdated != "" || reloads.Load() != 1 {
		t.Fatalf("got %d reloads and %s", reloads.Load(), out)
	}
	check := func(slug string, want manifest.ServerToggle) {
		t.Helper()
		if got, ok := readManifest(t, path).Repos[slug].Servers["notion"]; !ok || got != want {
			t.Errorf("%s: listed %v, got %+v, want %+v", slug, ok, got, want)
		}
	}
	inherited := manifest.ServerToggle{Enabled: true, Inherited: true}
	for _, slug := range []string{"docs-site", "web-app"} {
		check(slug, inherited)
		if !strings.Contains(readFile(t, slug+"/.mcp.json"), "/notion") {
			t.Errorf("%s did not get notion", slug)
		}
	}
	succeeds(t, "off notion --repo web-app")
	refuses(t, "off notion --remove --repo web-app", "on by default", "mcpscope off notion --repo web-app")
	succeeds(t, "on notion --repo docs-site")
	succeeds(t, "default notion off --json")
	succeeds(t, "default notion on --json")
	check("web-app", manifest.ServerToggle{})
	check("docs-site", manifest.ServerToggle{Enabled: true})
	succeeds(t, "toggle web-app notion on --exposure gateway --json")
	succeeds(t, "toggle web-app notion inherit --json", `"enabled": true`, `"exposure": "native"`)
	check("web-app", inherited)
	succeeds(t, "default notion off --json")
	check("docs-site", manifest.ServerToggle{Enabled: true})
	succeeds(t, "toggle docs-site notion inherit --json", `"enabled": false`, `"removed": true`)
	for slug, repo := range readManifest(t, path).Repos {
		if _, ok := repo.Servers["notion"]; ok || strings.Contains(readFile(t, slug+"/.mcp.json"), "/notion") {
			t.Errorf("%s still has notion", slug)
		}
	}
}

func TestDefaultAppliesWhenAddingARepository(t *testing.T) {
	path := defaultFixture(t)
	succeeds(t, "default playwright on --json")
	succeeds(t, "add-repo api-server --vendors claude")
	succeeds(t, "add-repo mobile-app --vendors claude --servers playwright")
	m := readManifest(t, path)
	if m.Servers["playwright"].AllowDaemonStdio || !m.Repos["api-server"].Servers["playwright"].Inherited ||
		m.Repos["mobile-app"].Servers["playwright"].Inherited {
		t.Fatal("applying the default changed a local permission or an explicit choice")
	}
	succeeds(t, "default playwright off --json")
	m = readManifest(t, path)
	if _, ok := m.Repos["api-server"].Servers["playwright"]; ok || !m.Repos["mobile-app"].Servers["playwright"].Enabled {
		t.Fatal("turning the default off must remove only inherited entries")
	}
}

func TestDisabledImportOverridesOnlyInheritedDefaults(t *testing.T) {
	path := defaultFixture(t)
	writeFile(t, "off.toml", `[mcp_servers.notion]
url = "https://notion.example.com/mcp"
enabled = false
[mcp_servers.figma]
url = "https://figma.example.com/mcp"
enabled = false
`)
	succeeds(t, "default notion on --json")
	succeeds(t, "on notion --repo web-app")
	succeeds(t, "add-repo api-server --vendors claude --from-config off.toml", "notion is turned off in ~/off.toml, so it stays off for this repository.")
	succeeds(t, "add-repo docs-site --from-config off.toml")
	succeeds(t, "add-repo web-app --from-config off.toml")
	succeeds(t, "add-repo mobile-app --vendors claude --from-config off.toml --servers notion")

	m := readManifest(t, path)
	if _, exists := m.Servers["figma"]; exists {
		t.Error("import added a disabled server to the catalog")
	}
	for _, slug := range []string{"api-server", "docs-site", "web-app", "mobile-app"} {
		want := manifest.ServerToggle{Enabled: slug == "web-app" || slug == "mobile-app"}
		if got, ok := m.Repos[slug].Servers["notion"]; !ok || got != want {
			t.Errorf("%s: listed %v, got %+v, want %+v", slug, ok, got, want)
		}
	}
	// A service-backed entry stays in the file even while the switch is off.
	// Check the actual switch again after the default changes.
	succeeds(t, "default notion off --json")
	succeeds(t, "default notion on --json")
	for _, slug := range []string{"api-server", "docs-site"} {
		if got, ok := readManifest(t, path).Repos[slug].Servers["notion"]; !ok || got.Enabled || got.Inherited {
			t.Errorf("%s lost its imported off switch: %+v", slug, got)
		}
	}
}

func TestDefaultChecksAllRepositoriesBeforeSaving(t *testing.T) {
	defaultFixture(t)
	succeeds(t, "render")
	before := texts(t, "docs-site")
	writeFile(t, ".codex/config.toml", "[mcp_servers.sentry]\ncommand = \"example-server\"\n")
	refuses(t, "default sentry on --json", "Codex does not start", "codex mcp remove sentry")
	git(t, "web-app", "add", "-f", ".mcp.json")
	refuses(t, "default notion on --json", "Git tracks this file")
	refuses(t, "default github on", "each agent connects")
	if !maps.Equal(before, texts(t, "docs-site")) {
		t.Error("a refusal in web-app changed files in docs-site")
	}
}

func TestDefaultSkipsMissingRepositories(t *testing.T) {
	path := defaultFixture(t)
	if err := os.Rename("web-app", "moved"); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "default notion on --json")
	m := readManifest(t, path)
	if _, ok := m.Repos["web-app"].Servers["notion"]; ok || !m.Repos["docs-site"].Servers["notion"].Inherited {
		t.Fatal("only the connected repository with a folder should have inherited the default")
	}
	refuses(t, "toggle web-app notion inherit --json", "folder of web-app is gone")
	if err := os.Rename("moved", "web-app"); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "toggle web-app notion inherit --json")
	if !readManifest(t, path).Repos["web-app"].Servers["notion"].Inherited {
		t.Fatal("the returned repository did not get the default when asked")
	}
}

func TestDefaultReportsLateWriteFailures(t *testing.T) {
	path := defaultFixture(t)
	readOnly(t, "docs-site")
	out, err := captureRun(t, "default", "notion", "on", "--json")
	res := decode[switchResult](t, out)
	if err == nil || res.Outdated != err.Error() || !strings.Contains(res.Outdated, "mcpscope render") {
		t.Fatalf("expected a warning after saving, got %v and %s", err, out)
	}
	if !readManifest(t, path).Servers["notion"].DefaultEnabled || !strings.Contains(readFile(t, "web-app/.mcp.json"), "/notion") {
		t.Fatal("one late failure prevented writing the rest of the change")
	}
}
