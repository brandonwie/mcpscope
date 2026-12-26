package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// Status, doctor and every refusal name one command for the files in which Git sees the access token. It has to take
// the token out of all of them when somebody copies it into a shell. Before, it failed with more than one such file,
// and with a file in Git it worked, the message went away, and the token stayed there.
func TestCommandTakesTheTokenOutOfGit(t *testing.T) {
	const everyRule = "!.mcp.json\n!.codex/config.toml\n!.agents/plugins/mcpscope-repo/\n!.opencode/opencode.json\n"
	every := []string{".mcp.json", ".codex/config.toml", ".agents/plugins/mcpscope-repo", ".opencode/opencode.json"}
	vendors := func(vendors ...string) func(*manifest.RepoConfig) {
		return func(repo *manifest.RepoConfig) { repo.Vendors = vendors }
	}
	fallback := func(repo *manifest.RepoConfig) { repo.ClaudeLocalFallback = true }
	for name, state := range map[string]struct {
		rules    string   // in .gitignore
		add      []string // to Git, in a worktree
		here     []string // the same for the main folder
		settings func(*manifest.RepoConfig)
		owner    func(home, folder string) // what else the owner did
	}{
		"a rule for Claude Code":        {rules: "!.mcp.json\n"},
		"a rule for each agent":         {rules: everyRule},
		"a rule for the only agent":     {rules: "!.codex/config.toml\n", settings: vendors("codex")},
		"a rule for an agent that went": {rules: "!.codex/config.toml\n", settings: vendors("claude")}, // version 0.3 left the file
		"every file in Git":             {add: every},
		"every file in every folder":    {add: every, here: every},
		"every file in Git by a rule":   {rules: everyRule, add: every},
		"in Git, and not needed":        {add: []string{".mcp.json"}, settings: fallback},
		"a rule, and a server in the settings of Claude Code": {rules: "!.mcp.json\n", settings: fallback, owner: func(home, folder string) {
			writeFile(t, filepath.Join(home, ".claude.json"), `{"projects": {"`+folder+`": {"mcpServers": {"notion": {"command": "my-notion"}}}}}`)
		}},
		"a rule, and a changed entry": {rules: "!.mcp.json\n", settings: fallback, owner: func(_, folder string) {
			text, _ := os.ReadFile(filepath.Join(folder, ".mcp.json"))
			writeFile(t, filepath.Join(folder, ".mcp.json"), strings.Replace(string(text), `"url"`, `"timeout": 60000, "url"`, 1))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t)
			path := saveFixture(t, home)
			folder := filepath.Join(home, "mobile app")
			feature := folder + " feature"
			git(t, home, "init", "-q", "-b", "main", folder)
			git(t, folder, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-q", "--allow-empty", "-m", "first")
			git(t, folder, "worktree", "add", "-q", "-b", "feature", feature)
			if out, err := captureRun(t, "adopt", folder, "--servers", "notion"); err != nil {
				t.Fatal(out, err)
			}
			for dir, add := range map[string][]string{folder: state.here, feature: state.add} {
				writeFile(t, filepath.Join(dir, ".gitignore"), state.rules)
				for _, file := range add {
					git(t, dir, "add", "-f", file)
				}
			}
			m := readManifest(t, path)
			repo := m.Repos["mobile-app"]
			if state.settings != nil {
				state.settings(&repo)
			}
			if state.owner != nil {
				state.owner(home, folder)
			}
			m.Repos["mobile-app"] = repo
			if err := manifest.Save(path, m); err != nil {
				t.Fatal(err)
			}

			if filesWithTheToken(t, folder, feature) == "" {
				t.Fatal("Git does not see the token")
			}
			said := inShell(t, home, exposedFiles(t))
			if left := filesWithTheToken(t, folder, feature); left != "" || exposedFiles(t) != "" || strings.Contains(said, "access token") {
				t.Errorf("Git still sees the token in %q, or the last command says so:\n%s", left, said)
			}
		})
	}
}

// Nothing else is wrong with this file, so writing the files works.
func TestRenderNamesAFileThatItDoesNotNeed(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	succeeds(t, "render --repo web-app")
	git(t, filepath.Join(home, "web-app"), "add", "-f", ".mcp.json")
	const inGit = "~/web-app/.mcp.json: Git tracks this file with the access token of MCPScope in it, so MCPScope does not change it."
	const repair = " Repair it with: git -C ~/web-app rm --cached -f .mcp.json && mcpscope adopt ~/web-app"
	refuses(t, "render --repo web-app", inGit+repair)
	succeeds(t, "adopt "+home+"/web-app --claude-local-fallback", "note: "+inGit)
	for _, line := range []string{"render --repo web-app", "render --check --repo web-app"} {
		succeeds(t, line, "up to date.\n"+inGit+repair+"\n")
	}
}

// exposedFiles returns the command for the first file in which Git sees the access token.
func exposedFiles(t *testing.T) string {
	t.Helper()
	out, _ := captureRun(t, "render", "--check", "--json") // with a file in the way it ends with an error
	var rep renderer.Report
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err, out)
	}
	for _, a := range rep.Actions {
		if a.Exposed {
			return a.Repair
		}
	}
	return ""
}

// filesWithTheToken names the files with the access token that the next commit in a folder can have.
func filesWithTheToken(t *testing.T, folders ...string) (names string) {
	t.Helper()
	token, err := manifest.ReadLocalToken(manifest.DefaultStateDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range folders {
		out, err := exec.Command("git", "-C", dir, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range strings.Split(string(out), "\x00") {
			if text, _ := os.ReadFile(filepath.Join(dir, name)); strings.Contains(string(text), token) {
				names += filepath.Join(filepath.Base(dir), name) + " "
			}
		}
	}
	return names
}

// inShell runs a line as somebody types it in a terminal.
func inShell(t *testing.T, dir, line string) string {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "mcpscope"), []byte("#!/bin/sh\nMCPSCOPE_TEST_MAIN=1 exec '"+os.Args[0]+"' \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", line)
	cmd.Dir, cmd.Env = dir, append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Errorf("%s: %v\n%s", line, err, out)
	}
	return string(out)
}
