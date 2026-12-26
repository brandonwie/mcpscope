package audit

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// The review began with the good news that the config files point to MCPScope, and the failure below it said that Git
// sees the access token in one of them.
func TestTheReviewBeginsWithTheTokenInGit(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("MCPSCOPE_HOME", filepath.Join(home, ".mcpscope"))
	web := filepath.Join(home, "web-app")
	if out, err := exec.Command("git", "init", "-q", web).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{"linear": {Transport: "http", URL: "https://linear.example.com/mcp", AuthTier: "broker"}},
		Repos:   map[string]manifest.RepoConfig{"web-app": {Path: web, Vendors: []string{"claude", "opencode"}, Servers: map[string]manifest.ServerToggle{"linear": {Enabled: true}}}},
	}
	if _, err := renderer.Render(m, renderer.Options{EnsureExclude: true}); err != nil {
		t.Fatal(err)
	}
	review := func() *Report {
		t.Helper()
		rep, err := Run(Options{Manifest: m, HomeDir: home})
		if err != nil {
			t.Fatal(err)
		}
		AddBlockedFiles(rep, m)
		return rep
	}
	for _, c := range []struct{ rules, text, remediation string }{
		{"", "web-app is already connected. Its config files point to MCPScope. Test a server to be sure.", ""},
		{"!.opencode/opencode.json\n", "web-app is already connected. But Git sees the access token of MCPScope in one of its files.",
			"The command takes OpenCode out of web-app. To keep it, take that rule out instead. Repair it with: mcpscope adopt ~/web-app --vendors claude"},
		{"!.mcp.json\n!.opencode/opencode.json\n", "web-app is already connected. But Git sees the access token of MCPScope in 2 of its files.",
			"The command takes OpenCode out of web-app. To keep it, take that rule out instead. Repair it with: mcpscope adopt ~/web-app --vendors claude --claude-local-fallback"},
	} {
		if err := os.WriteFile(filepath.Join(web, ".gitignore"), []byte(c.rules), 0o600); err != nil {
			t.Fatal(err)
		}
		rep := review()
		if r := rep.Repos[0]; r.Explanation != c.text {
			t.Errorf("%q: %q, not %q", c.rules, r.Explanation, c.text)
		}
		for _, found := range rep.Repos[0].Conflicts {
			if found.Code != "blocked_file" || found.Remediation != c.remediation {
				t.Errorf("%q: %+v\nwant %q", c.rules, found, c.remediation)
			}
		}
		if len(rep.Repos[0].Conflicts) == 0 != (c.rules == "") {
			t.Errorf("%q: %+v", c.rules, rep.Repos[0])
		}
	}

	// A file that somebody added to Git also has the finding about files that a team shares. Its command keeps them.
	if err := os.WriteFile(filepath.Join(web, ".gitignore"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", web, "add", "-f", ".mcp.json").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	const command = "git -C ~/web-app rm --cached -f .mcp.json && mcpscope adopt ~/web-app"
	const advice = "Repair it with: " + command
	rep := review()
	if text := "web-app is already connected. But Git sees the access token of MCPScope in one of its files. MCPScope does not change .mcp.json, because it is shared in Git. " +
		"Repair it with: `" + command + "`."; rep.Repos[0].Explanation != text {
		t.Errorf("%q, not %q", rep.Repos[0].Explanation, text)
	}
	if n := len(rep.Conflicts) + len(rep.Repos[0].Conflicts); n != 4 {
		t.Errorf("%d findings: %+v", n, rep.Conflicts)
	}
	for _, found := range append(rep.Conflicts, rep.Repos[0].Conflicts...) {
		if found.Remediation != advice {
			t.Errorf("%+v\nwant %q", found, advice)
		}
	}
}
