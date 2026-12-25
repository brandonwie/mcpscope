package audit_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

func level(dir, word string) string {
	return fmt.Sprintf("[projects.%q]\ntrust_level = %q\n", dir, word)
}

// The answers are those of the real Codex 0.180, which had each of these settings.
func TestCodexTrust(t *testing.T) {
	home := isolatedHome(t)
	webApp, worktree := newRepo(t, filepath.Join(home, "web-app")), filepath.Join(home, "web-app-login")
	git(t, "-C", webApp, "worktree", "add", "-q", "-b", "login", worktree)
	for _, tc := range []struct{ name, settings, main, linked string }{
		{"no level", "", audit.NotTrusted, audit.NotTrusted},
		{"main folder", level(webApp, "trusted"), audit.Trusted, audit.Trusted},
		{"only another repository", level(filepath.Join(home, "api-server"), "trusted"), audit.NotTrusted, audit.NotTrusted},
		{"only the folder above", level(home, "trusted"), audit.NotTrusted, audit.NotTrusted},
		{"only the worktree", level(worktree, "trusted"), audit.NotTrusted, audit.Trusted},
		{"not the worktree", level(webApp, "trusted") + level(worktree, "untrusted"), audit.Trusted, audit.Refused},
		{"a person said no", level(webApp, "untrusted"), audit.Refused, audit.Refused},
		{"with comments", "[projects.\"" + webApp + "\"] # the main folder\ntrust_level = \"trusted\" # yes\n", audit.Trusted, audit.Trusted},
		{"in single quotes", "[projects.'" + webApp + "']\ntrust_level = 'trusted'\n", audit.Trusted, audit.Trusted},
		{"an entry without a level", "[projects.\"" + webApp + "\"]\n", audit.NotTrusted, audit.NotTrusted},
		// Codex writes the level by itself when it may change files there, and uses the settings at once.
		{"a sandbox that writes", "sandbox_mode = \"workspace-write\"\n", audit.Trusted, audit.Trusted},
		{"no sandbox", "sandbox_mode = \"danger-full-access\"\n", audit.Trusted, audit.Trusted},
		{"a sandbox that reads", "sandbox_mode = \"read-only\"\n", audit.NotTrusted, audit.NotTrusted},
		{"permissions to write", "default_permissions = \":workspace\"\n", audit.Trusted, audit.Trusted},
		{"permissions to read", "default_permissions = \":read-only\"\n", audit.NotTrusted, audit.NotTrusted},
		{"a sandbox after a no", "sandbox_mode = \"workspace-write\"\n" + level(webApp, "untrusted"), audit.Refused, audit.Refused},
	} {
		trust, err := audit.ReadCodexTrust(tc.settings)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if main, linked := trust.In(webApp), trust.In(worktree); main != tc.main || linked != tc.linked {
			t.Errorf("%s: main folder %s, worktree %s", tc.name, main, linked)
		}
	}
}

// Codex looks for the name that a folder has on the disk. A saved path can have a link in it or, on a
// Mac, other letters.
func TestCodexTrustOfAFolderWithAnotherName(t *testing.T) {
	home := isolatedHome(t)
	webApp := newRepo(t, filepath.Join(home, "web-app"))
	in := func(key, dir string) string {
		t.Helper()
		trust, err := audit.ReadCodexTrust(level(key, "trusted"))
		if err != nil {
			t.Fatal(err)
		}
		return trust.In(dir)
	}
	link := filepath.Join(home, "app")
	if err := os.Symlink(webApp, link); err != nil {
		t.Fatal(err)
	}
	if got := in(webApp, link) + " " + in(link, webApp) + " " + in(link, link); got != "trusted not_trusted not_trusted" {
		t.Errorf("behind a link: %s", got)
	}
	other := filepath.Join(home, "Web-App")
	if _, err := os.Stat(other); err != nil {
		t.Skip("this file system has other folders for other letters")
	}
	if got := in(webApp, other) + " " + in(other, webApp) + " " + in(other, other); got != "trusted not_trusted not_trusted" {
		t.Errorf("with other letters: %s", got)
	}
}

func TestCodexTrustWithoutAnAnswer(t *testing.T) {
	home := isolatedHome(t)
	webApp := newRepo(t, filepath.Join(home, "web-app"))
	check := func(name, want string) {
		t.Helper()
		if got := audit.LoadCodexTrust().In(webApp); got != want {
			t.Errorf("%s: %s", name, got)
		}
	}
	check("no settings", audit.Unknown)
	write(t, filepath.Join(home, ".codex", "config.toml"), level(webApp, "trusted"))
	check("the usual place", audit.Trusted)
	t.Setenv("CODEX_HOME", filepath.Join(home, "other"))
	check("no settings in another place", audit.Unknown)
	write(t, filepath.Join(home, "other", "config.toml"), level(webApp, "untrusted"))
	check("another place", audit.Refused)
	write(t, filepath.Join(home, "other", "config.toml"), "[projects.\""+webApp+"\"\n")
	check("a mistake", audit.Unknown)
}

// The command needs a connected repository whose servers Codex gets. Any other folder needs the line in
// the settings of Codex.
func TestReviewTellsHowToTrust(t *testing.T) {
	home := isolatedHome(t)
	webApp := newRepo(t, filepath.Join(home, "web-app"))
	write(t, filepath.Join(webApp, ".codex", "config.toml"), codexLocal)
	write(t, filepath.Join(home, ".codex", "config.toml"), "")
	byHand := fmt.Sprintf("or add [projects.%q] trust_level = \"trusted\" to ~/.codex/config.toml.", webApp)
	for _, tc := range []struct {
		name  string
		repos map[string]manifest.RepoConfig
		want  string
	}{
		{"not connected", nil, byHand},
		{"connected without Codex", map[string]manifest.RepoConfig{"web-app": {Path: webApp, Vendors: []string{"claude"}}}, byHand},
		{"connected", map[string]manifest.RepoConfig{"web-app": {Path: webApp, Vendors: []string{"codex"}}}, "or run: mcpscope trust web-app"},
	} {
		advice := ""
		for _, raw := range review(t, webApp, newManifest(tc.repos))["conflicts"].([]any) {
			if c := raw.(map[string]any); c["code"] == "codex_missing_trust_row" {
				advice = c["remediation"].(string)
			}
		}
		if !strings.HasSuffix(advice, "accept its question, "+tc.want) {
			t.Errorf("%s: %q", tc.name, advice)
		}
	}
}
