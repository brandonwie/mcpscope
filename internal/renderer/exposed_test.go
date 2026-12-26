package renderer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

const inGit = "Git tracks this file with the access token of MCPScope in it, so MCPScope does not change it"

// exposed returns what a report says about the files in which Git sees the access token, and the command.
func (r *sharedRepo) exposed(rep *Report) map[string][2]string {
	r.t.Helper()
	found := map[string][2]string{}
	for _, a := range rep.Actions {
		if !a.Exposed {
			continue
		}
		file, _ := filepath.Rel(r.home, a.Path)
		if _, twice := found[file]; twice {
			r.t.Errorf("%s is there twice", file)
		}
		found[file] = [2]string{a.Detail, a.Repair}
	}
	return found
}

// Version 0.3 wrote its access token into a file that a rule in .gitignore shows to Git, and it left the files of an
// agent that went. And anybody can add a file to Git. One command has to be enough for all files in a folder, because
// connecting again changes nothing as long as one of them is in the way.
func TestFilesInWhichGitSeesTheToken(t *testing.T) {
	const (
		again  = "mcpscope adopt ~/web-app"
		remove = "git -C ~/web-app rm --cached -f "
		plugin = pluginDir
	)
	rule := func(text, line string) string {
		return "Git sees this file with the access token of MCPScope in it, because .gitignore has the rule " + text + " in line " + line
	}
	agents := func(agents ...string) func(*manifest.RepoConfig) {
		return func(repo *manifest.RepoConfig) { repo.Vendors = agents }
	}
	fallback := func(repo *manifest.RepoConfig) { repo.ClaudeLocalFallback = true }
	for _, tt := range []struct {
		name   string
		rules  string   // in .gitignore
		add    []string // to Git
		change func(*manifest.RepoConfig)
		want   map[string]string // what the report says about each file
		repair string
	}{
		{name: "a rule for Claude Code", rules: "!.mcp.json\n", want: map[string]string{".mcp.json": rule("!.mcp.json", "1")}, repair: again + " --claude-local-fallback"},
		{name: "a rule for Codex", rules: "*.log\n!.codex/config.toml\n", want: map[string]string{".codex/config.toml": rule("!.codex/config.toml", "2")},
			repair: again + " --vendors claude,agy,opencode"},
		{name: "rules for two agents", rules: "!.mcp.json\n!" + plugin + "/\n",
			want:   map[string]string{".mcp.json": rule("!.mcp.json", "1"), plugin: rule("!"+plugin+"/", "2")},
			repair: again + " --vendors claude,codex,opencode --claude-local-fallback"},
		{name: "a rule for the only agent", rules: "!.codex/config.toml\n", change: agents("codex"),
			want: map[string]string{".codex/config.toml": rule("!.codex/config.toml", "1")}, repair: "mcpscope remove-repo web-app --clean"},
		{name: "a rule for an agent that went", rules: "!.codex/config.toml\n", change: agents("claude"),
			want: map[string]string{".codex/config.toml": rule("!.codex/config.toml", "1")}, repair: again},
		{name: "added", add: []string{".mcp.json"}, want: map[string]string{".mcp.json": inGit}, repair: remove + ".mcp.json && " + again},
		{name: "added with a plugin", add: []string{".codex/config.toml", plugin}, want: map[string]string{".codex/config.toml": inGit, plugin: inGit},
			repair: remove + plugin + "/mcp_config.json " + plugin + "/plugin.json .codex/config.toml && " + again},
		{name: "added because of a rule", rules: "!.mcp.json\n!.opencode/opencode.json\n", add: []string{".mcp.json"},
			want:   map[string]string{".mcp.json": inGit, ".opencode/opencode.json": rule("!.opencode/opencode.json", "2")},
			repair: remove + ".mcp.json && " + again + " --vendors claude,codex,agy --claude-local-fallback"},
		{name: "added, and Claude Code has it in its settings", add: []string{".mcp.json"}, change: fallback,
			want: map[string]string{".mcp.json": inGit}, repair: remove + ".mcp.json && " + again},
		{name: "added for an agent that went", add: []string{".opencode/opencode.json"}, change: agents("claude", "codex"),
			want: map[string]string{".opencode/opencode.json": inGit}, repair: remove + ".opencode/opencode.json && " + again},
		{name: "hidden"},
		{name: "a rule that the settings of Claude Code answer", rules: "!.mcp.json\n", change: fallback}, // this Render takes the token out
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newSharedRepo(t)
			r.render(Options{})
			if tt.rules != "" {
				r.write(".gitignore", tt.rules)
			}
			for _, file := range tt.add {
				runGit(t, r.dir, "add", "-f", file)
			}
			m := r.changed(func(_ *manifest.Manifest, repo *manifest.RepoConfig) {
				if tt.change != nil {
					tt.change(repo)
				}
			})
			for how, opts := range map[string]Options{"doctor": {CheckOnly: true}, "the audit": {DryRun: true}, "the service": {EnsureExclude: true}} {
				rep, err := Render(m, opts)
				if err != nil {
					t.Fatal(err)
				}
				found := r.exposed(rep)
				for file, detail := range tt.want {
					if got := found["web-app/"+file]; got != [2]string{detail, tt.repair} {
						t.Errorf("%s: %s: %q\nwant %q", how, file, got, [2]string{detail, tt.repair})
					}
				}
				if len(found) != len(tt.want) {
					t.Errorf("%s: %q", how, found)
				}
			}
		})
	}
}

// A file without the token is no news for anybody, and Git sees only where a link leads.
func TestGitSeesNoToken(t *testing.T) {
	r := newSharedRepo(t)
	r.render(Options{})
	text := r.read(".mcp.json")
	token, err := manifest.ReadLocalToken(manifest.DefaultStateDir(), "")
	if err != nil || !strings.Contains(text, token) {
		t.Fatal(err, text)
	}
	none := func(name, detail string) {
		t.Helper()
		rep, err := Render(r.m, Options{})
		if err != nil {
			t.Fatal(err)
		}
		a := r.about(rep, ".mcp.json")
		if want := (Action{Repo: "web-app", Vendor: "claude", Path: a.Path, Status: "refused_tracked", Detail: detail, Repair: "mcpscope adopt ~/web-app --claude-local-fallback"}); a != want {
			t.Errorf("%s: %+v\nwant %+v", name, a, want)
		}
	}
	const shown = "Git sees this file, because .gitignore has the rule !.mcp.json in line 1, so MCPScope does not write its access token into it"
	r.write(".gitignore", "!.mcp.json\n")
	r.write(".mcp.json", strings.ReplaceAll(text, token, "${MCPSCOPE_KEY}"))
	none("a file of the team", shown)
	runGit(t, r.dir, "add", "-f", ".mcp.json")
	none("a file of the team in Git", trackedReason)

	runGit(t, r.dir, "rm", "-q", "--cached", ".mcp.json")
	file := filepath.Join(r.dir, ".mcp.json")
	if err := os.Rename(file, filepath.Join(r.home, "mine.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.home, "mine.json"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(r.home, "mine.json"), file); err != nil {
		t.Fatal(err)
	}
	none("a link", shown)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	none("no file", shown)

	// An old token opens nothing.
	r.write(".mcp.json", text)
	if rep, err := Render(r.m, Options{}); err != nil || len(r.exposed(rep)) != 1 {
		t.Errorf("the token is in the file again: %+v %v", rep, err)
	}
	if err := os.WriteFile(filepath.Join(manifest.DefaultStateDir(), "run", "local.token"), []byte(strings.Repeat("0", 64)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	none("an old token", shown)
}

// Each worktree has an index and a .gitignore of its own. The command is one for all of them: when it leaves a file in
// the way, connecting again fails.
func TestWorktreesInWhichGitSeesTheToken(t *testing.T) {
	r := newSharedRepo(t)
	runGit(t, r.dir, "commit", "-q", "--allow-empty", "-m", "first")
	feature := filepath.Join(r.home, "web app feature")
	runGit(t, r.dir, "worktree", "add", "-q", "-b", "feature", feature)
	r.render(Options{})
	runGit(t, feature, "add", "-f", ".codex/config.toml")
	runGit(t, r.dir, "add", "-f", ".mcp.json")
	if err := os.WriteFile(filepath.Join(feature, ".gitignore"), []byte("!.opencode/opencode.json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, err := Render(r.m, Options{})
	if err != nil {
		t.Fatal(err)
	}
	command := "git -C ~/web-app rm --cached -f .mcp.json && git -C '" + feature + "' rm --cached -f .codex/config.toml && mcpscope adopt ~/web-app --vendors claude,codex,agy"
	found := r.exposed(rep)
	for file, detail := range map[string]string{"web-app/.mcp.json": inGit, "web app feature/.codex/config.toml": inGit,
		"web app feature/.opencode/opencode.json": "Git sees this file with the access token of MCPScope in it, because .gitignore has the rule !.opencode/opencode.json in line 1"} {
		if want := [2]string{detail, command}; found[file] != want || len(found) != 3 {
			t.Errorf("%s: %q\nwant %q", file, found, want)
		}
	}
	// The two files that Git shares stay as they are, and the token with them.
	if rep, err := CleanRepo(r.m, "web-app"); err != nil || len(r.exposed(rep)) != 2 {
		t.Errorf("%+v %v", rep, err)
	}
}
