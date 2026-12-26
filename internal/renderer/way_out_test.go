package renderer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// wayOut returns the command and the sentence about it that a report has for the files in which Git sees the access
// token, and names these files. All of them have the same command.
func (r *sharedRepo) wayOut(rep *Report) (files []string, command, effect string) {
	r.t.Helper()
	for _, a := range rep.Actions {
		if a.Exposed {
			file, _ := filepath.Rel(r.home, a.Path)
			files = append(files, file)
			if command != "" && (command != a.Repair || effect != a.Effect) {
				r.t.Errorf("%s has another command: %q %q", file, a.Repair, a.Effect)
			}
			command, effect = a.Repair, a.Effect
		}
	}
	slices.Sort(files)
	return files, command, effect
}

// put writes a file of the test below its home folder.
func (r *sharedRepo) put(rel, text string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.home, rel), []byte(text), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// The named command went away with the message although the token stayed, or it failed and named the next one that
// failed. A command has to end that, and the text has to say what it costs and what MCPScope cannot do.
func TestTheWayOutForFilesWithTheToken(t *testing.T) {
	const (
		again  = "mcpscope adopt ~/web-app"
		look   = "mcpscope render --repo web-app"
		config = "web-app/.codex/config.toml"
		byHand = "MCPScope cannot take %s out of ~/%s, so do that by hand first."
		claude = " --claude-local-fallback"
		keep   = " To keep it, take that rule out instead."
	)
	hand := func(entries, file string) string {
		return strings.NewReplacer("%s out", entries+" out", "~/%s", "~/"+file).Replace(byHand)
	}
	// Somebody changed the address in a copy of the entry, or in the entry. MCPScope does not know such an entry.
	copied := func(r *sharedRepo) {
		entry := strings.Replace(entryOf(r, ".mcp.json"), "/s/notion", "/my/notion", 1)
		r.write(".mcp.json", strings.Replace(r.read(".mcp.json"), `"notion": {`, `"my-notion": `+entry+`, "notion": {`, 1))
	}
	moved := func(file string) func(*sharedRepo) {
		return func(r *sharedRepo) { r.write(file, strings.Replace(r.read(file), "/s/notion", "/my/notion", 1)) }
	}
	// The person ran the first command. It took out what it could.
	ran := func(change func(*sharedRepo)) func(*sharedRepo) {
		return func(r *sharedRepo) {
			change(r)
			if _, err := CleanAgents(r.m, "web-app", []string{"codex", "agy", "opencode"}, Options{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	commit := func(r *sharedRepo) {
		runGit(t, r.dir, "add", "-f", ".mcp.json")
		runGit(t, r.dir, "commit", "-q", "-m", "oops")
	}
	for _, tt := range []struct {
		name    string
		rules   string
		agents  []string
		flag    bool // the person connects with --takeover-foreign
		answers bool // the settings of Claude Code have the servers
		change  func(*sharedRepo)
		files   []string
		command string
		effect  string
	}{
		{name: "a copy of the entry", rules: "!.mcp.json\n", change: copied, files: []string{"web-app/.mcp.json"},
			command: again + claude, effect: hand("my-notion", "web-app/.mcp.json")},
		{name: "a copy of the entry, and nothing else to do", rules: "!.mcp.json\n", answers: true, change: copied, files: []string{"web-app/.mcp.json"},
			command: look, effect: hand("my-notion", "web-app/.mcp.json")},
		{name: "another address", rules: "!.mcp.json\n", answers: true, change: moved(".mcp.json"), files: []string{"web-app/.mcp.json"},
			command: look, effect: hand("notion", "web-app/.mcp.json")},
		{name: "another address for Codex", rules: "!.codex/config.toml\n", change: moved(".codex/config.toml"), files: []string{config},
			command: again + " --vendors claude,agy,opencode", effect: hand("notion", config) + " The command takes Codex out of web-app." + keep},
		{name: "another address for Codex, which went", rules: "!.codex/config.toml\n", agents: []string{"claude"}, change: moved(".codex/config.toml"), files: []string{config},
			command: again, effect: hand("notion", config)},
		{name: "another address for Codex, and nothing else to do", rules: "!.codex/config.toml\n", agents: []string{"claude"}, change: ran(moved(".codex/config.toml")),
			files: []string{config}, command: look, effect: hand("notion", config)},
		{name: "a comment", rules: "!.mcp.json\n", change: func(r *sharedRepo) { r.write(".mcp.json", "// ours\n"+r.read(".mcp.json")) },
			files: []string{"web-app/.mcp.json"}, command: again + claude, effect: hand("its entries", "web-app/.mcp.json")},
		{name: "a comment in a file that nobody needs", rules: "!.opencode/opencode.json\n", agents: []string{"claude"},
			change: ran(func(r *sharedRepo) { r.write(".opencode/opencode.json", r.read(".opencode/opencode.json")+"oops") }),
			files:  []string{"web-app/.opencode/opencode.json"}, command: look, effect: hand("its entries", "web-app/.opencode/opencode.json")},

		{name: "an own server elsewhere", rules: "!.mcp.json\n", change: func(r *sharedRepo) {
			r.write(".codex/config.toml", "[mcp_servers.notion]\ncommand = \"my-notion\"\n")
		}, files: []string{"web-app/.mcp.json"}, command: again + " --takeover-foreign" + claude,
			effect: "The command replaces entries that MCPScope did not write, after a backup."},
		{name: "a file elsewhere that MCPScope cannot edit", rules: "!.mcp.json\n", change: func(r *sharedRepo) { r.write(".codex/config.toml", "oops") },
			files: []string{"web-app/.mcp.json"}, command: again + " --vendors claude,agy,opencode" + claude, effect: "The command takes Codex out of web-app."},
		{name: "the same after the flag for foreign entries", rules: "!.mcp.json\n", flag: true, change: func(r *sharedRepo) { r.write(".codex/config.toml", "oops") },
			files: []string{"web-app/.mcp.json"}, command: again + " --vendors claude,agy,opencode --takeover-foreign" + claude, effect: "The command takes Codex out of web-app."},

		{name: "two agents have to go", rules: "!.codex/config.toml\n!.opencode/opencode.json\n", files: []string{config, "web-app/.opencode/opencode.json"},
			command: again + " --vendors claude,agy", effect: "The command takes Codex and OpenCode out of web-app. To keep them, take the rules out instead."},
		{name: "the only agent", rules: "!.codex/config.toml\n", agents: []string{"codex"}, files: []string{config},
			command: "mcpscope remove-repo web-app --clean", effect: "The command disconnects web-app." + keep},
		{name: "an agent that went", rules: "!.codex/config.toml\n", agents: []string{"claude"}, files: []string{config}, command: again},

		{name: "in the last commit", change: commit, files: []string{"web-app/.mcp.json"}, command: "git -C ~/web-app rm --cached -f .mcp.json && " + again,
			effect: "Commit the removal afterwards. Git then no longer has the file for anybody."},
		{name: "in Git, and hidden from it", change: func(r *sharedRepo) {
			commit(r)
			runGit(t, r.dir, "update-index", "--skip-worktree", ".mcp.json")
		}, files: []string{"web-app/.mcp.json"}, command: "git -C ~/web-app update-index --force-remove -- .mcp.json && " + again,
			effect: "Commit the removal afterwards. Git then no longer has the file for anybody."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newSharedRepo(t)
			r.render(Options{})
			if tt.change != nil {
				tt.change(r)
			}
			r.write(".gitignore", tt.rules)
			m := r.changed(func(_ *manifest.Manifest, repo *manifest.RepoConfig) {
				if repo.ClaudeLocalFallback = tt.answers; tt.agents != nil {
					repo.Vendors = tt.agents
				}
			})
			for _, opts := range []Options{{CheckOnly: true}, {DryRun: true}, {EnsureExclude: true}, {EnsureExclude: true}} {
				opts.Takeover = tt.flag
				rep, err := Render(m, opts)
				if err != nil {
					t.Fatal(err)
				}
				files, command, effect := r.wayOut(rep)
				if !slices.Equal(files, tt.files) || command != tt.command || effect != tt.effect {
					t.Errorf("%+v:\n%q\n%s\n%s\nwant\n%q\n%s\n%s", opts, files, command, effect, tt.files, tt.command, tt.effect)
				}
			}
		})
	}
}

// entryOf returns the text of the only entry in a JSON file of the repository.
func entryOf(r *sharedRepo, file string) string {
	_, rest, _ := strings.Cut(r.read(file), `"notion": `)
	return rest[:strings.Index(rest, "}\n")+1]
}
