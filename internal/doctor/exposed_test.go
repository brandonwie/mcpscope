package doctor_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/doctor"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// The check named only files that MCPScope needs. The access token stayed in Git with the file of an agent that
// went, and after the settings of Claude Code had taken the place of .mcp.json.
func TestHealthNamesEachFileInWhichGitSeesTheToken(t *testing.T) {
	home, m := isolatedHome(t), newManifest()
	webApp := newRepo(t, filepath.Join(home, "web-app"))
	connect(m, "web-app", webApp, "claude", "codex")
	if rep, err := renderer.Render(m, renderer.Options{EnsureExclude: true}); err != nil || rep.Refused {
		t.Fatalf("%+v %v", rep, err)
	}
	const inGit = " (Git tracks this file with the access token of MCPScope in it, so MCPScope does not change it)"
	is := func(status, message, remediation string) {
		t.Helper()
		if got := find(t, doctor.Run(context.Background(), m), "render.drift"); got.Status != status || got.Message != message || got.Remediation != remediation {
			t.Errorf("got  %+v\nwant %s %q %q", got, status, message, remediation)
		}
	}
	is("ok", "All config files are up to date.", "")
	if out, err := exec.Command("git", "-C", webApp, "add", "-f", ".mcp.json", ".codex/config.toml").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	is("warn", "MCPScope does not write some files: ~/web-app/.mcp.json"+inGit+" and ~/web-app/.codex/config.toml"+inGit+".", "See what you can do with: mcpscope audit ~/web-app")
	repo := m.Repos["web-app"]
	repo.Vendors, repo.ClaudeLocalFallback = []string{"claude"}, true
	m.Repos["web-app"] = repo
	if _, err := renderer.Render(m, renderer.Options{EnsureExclude: true}); err != nil {
		t.Fatal(err)
	}
	is("warn", "MCPScope does not write some files: ~/web-app/.codex/config.toml"+inGit+" and ~/web-app/.mcp.json"+inGit+".", "See what you can do with: mcpscope audit ~/web-app")
}

// That a file has a changed entry too must not hide that Git sees the token.
func TestHealthNamesTheTokenInAChangedFile(t *testing.T) {
	home, m := isolatedHome(t), newManifest()
	webApp := newRepo(t, filepath.Join(home, "web-app"))
	connect(m, "web-app", webApp, "claude")
	repo := m.Repos["web-app"]
	repo.ClaudeLocalFallback = true
	m.Repos["web-app"] = repo
	if rep, err := renderer.Render(m, renderer.Options{EnsureExclude: true}); err != nil || rep.Refused {
		t.Fatalf("%+v %v", rep, err)
	}
	file := filepath.Join(webApp, ".mcp.json")
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{file: strings.Replace(string(text), `"url"`, `"timeout": 5, "url"`, 1), filepath.Join(webApp, ".gitignore"): "!.mcp.json\n"} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := renderer.Render(m, renderer.Options{EnsureExclude: true}); err != nil { // as the service does it
		t.Fatal(err)
	}
	want := "~/web-app/.mcp.json (Git sees this file with the access token of MCPScope in it, because .gitignore has the rule !.mcp.json in line 1; somebody changed the entry "
	if got := find(t, doctor.Run(context.Background(), m), "render.drift"); !strings.Contains(got.Message, want) || !strings.Contains(got.Remediation, "mcpscope audit ~/web-app") {
		t.Errorf("%+v", got)
	}
}

// Somebody emptied .git/info/exclude. The file is as it should be, and the next `git add` takes the token along.
func TestHealthNamesAFileThatNothingHidesAnyMore(t *testing.T) {
	home, m := isolatedHome(t), newManifest()
	webApp := newRepo(t, filepath.Join(home, "web-app"))
	connect(m, "web-app", webApp, "claude")
	if rep, err := renderer.Render(m, renderer.Options{EnsureExclude: true}); err != nil || rep.Refused {
		t.Fatalf("%+v %v", rep, err)
	}
	if err := os.WriteFile(filepath.Join(webApp, ".git", "info", "exclude"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	const message = "Some config files are out of date: ~/web-app/.mcp.json (Git sees this file with the access token of MCPScope in it, because ~/web-app/.git/info/exclude has no line for it any more)."
	if got := find(t, doctor.Run(context.Background(), m), "render.drift"); got.Status != "fail" || got.Message != message || got.Remediation != "Write them again with: mcpscope render" {
		t.Errorf("got  %+v\nwant %q", got, message)
	}
}
