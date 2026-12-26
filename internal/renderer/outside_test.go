package renderer

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// Version 0.3 wrote its files into the main folder and into every worktree, also when only one of them was connected.
// This version looked only at the connected folder. So nobody said that Git sees the token beside it, or the message
// went away with its command, and the token stayed.
func TestFilesWithTheTokenOutsideTheConnectedFolder(t *testing.T) {
	const (
		rule   = "!.mcp.json\n"
		all    = "mcpscope remove-repo web-app --clean && mcpscope adopt ~/web-app --servers notion --vendors claude,codex,agy,opencode"
		effect = "The command connects all of ~/web-app instead of ~/web-app-fix."
	)
	only := func(path string) func(*manifest.Manifest, *manifest.RepoConfig) {
		return func(m *manifest.Manifest, repo *manifest.RepoConfig) {
			repo.Path, repo.Worktrees = "$HOME/"+path, "none"
			m.Servers["linear"] = manifest.ServerConfig{Transport: "http", URL: "https://linear.example.com/mcp", BrokerID: "linear", AuthTier: "broker"}
			repo.Servers["linear"] = manifest.ServerToggle{} // is off
		}
	}
	for _, tt := range []struct {
		name    string
		change  func(*manifest.Manifest, *manifest.RepoConfig)
		rules   map[string]string // by folder
		add     string            // a folder whose .mcp.json somebody adds to Git
		files   []string
		command string
		effect  string
	}{
		{name: "the main folder", change: only("web-app-fix"), rules: map[string]string{"web-app": rule},
			files: []string{"web-app/.mcp.json"}, command: all + " --claude-local-fallback", effect: effect},
		{name: "another worktree", change: only("web-app-fix"), rules: map[string]string{"web-app-two": "!.codex/config.toml\n"}, files: []string{"web-app-two/.codex/config.toml"},
			command: "mcpscope remove-repo web-app --clean && mcpscope adopt ~/web-app --servers notion --vendors claude,agy,opencode",
			effect:  "The command connects all of ~/web-app instead of ~/web-app-fix, without Codex. To keep it, take that rule out instead."},
		{name: "every folder", change: only("web-app-fix"), rules: map[string]string{"web-app": rule, "web-app-fix": rule, "web-app-two": rule},
			files: []string{"web-app-fix/.mcp.json", "web-app-two/.mcp.json", "web-app/.mcp.json"}, command: all + " --claude-local-fallback", effect: effect},
		{name: "in Git", change: only("web-app-fix"), add: "web-app", files: []string{"web-app/.mcp.json"},
			command: "git -C ~/web-app rm --cached -f .mcp.json && " + all, effect: effect},
		{name: "only the connected folder", change: only("web-app-fix"), rules: map[string]string{"web-app-fix": rule},
			files: []string{"web-app-fix/.mcp.json"}, command: "mcpscope adopt ~/web-app-fix --claude-local-fallback"},
		{name: "nothing is wrong", change: only("web-app-fix")},
		{name: "the worktrees are left out", change: func(_ *manifest.Manifest, repo *manifest.RepoConfig) { repo.Worktrees = "none" }, rules: map[string]string{"web-app-two": rule},
			files: []string{"web-app-two/.mcp.json"}, command: all + " --claude-local-fallback"},
		{name: "the main folder has its own entry", change: func(m *manifest.Manifest, repo *manifest.RepoConfig) {
			only("web-app-fix")(m, repo)
			main := *repo
			main.Path, main.Worktrees = "$HOME/web-app", "auto"
			m.Repos["all"] = main
		}, rules: map[string]string{"web-app": rule}, files: []string{"web-app/.mcp.json"}, command: "mcpscope adopt ~/web-app --claude-local-fallback"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newSharedRepo(t)
			runGit(t, r.dir, "commit", "-q", "--allow-empty", "-m", "first")
			for _, name := range []string{"fix", "two"} {
				runGit(t, r.dir, "worktree", "add", "-q", "-b", name, r.dir+"-"+name)
			}
			r.render(Options{})
			for dir, rules := range tt.rules {
				r.put(filepath.Join(dir, ".gitignore"), rules)
			}
			if tt.add != "" {
				runGit(t, filepath.Join(r.home, tt.add), "add", "-f", ".mcp.json")
			}
			m := r.changed(tt.change)
			for _, opts := range []Options{{CheckOnly: true}, {DryRun: true}, {EnsureExclude: true}} {
				rep, err := Render(m, opts)
				if err != nil {
					t.Fatal(err)
				}
				if files, command, effect := r.wayOut(rep); !slices.Equal(files, tt.files) || command != tt.command || effect != tt.effect {
					t.Errorf("%+v:\n%q\n%s\n%s\nwant\n%q\n%s\n%s", opts, files, command, effect, tt.files, tt.command, tt.effect)
				}
			}
		})
	}
}

// Version 0.3 also connected a part of a repository. This one does not, so connecting the same folder again fails.
func TestTheWayOutOfAPartOfARepository(t *testing.T) {
	r := newSharedRepo(t)
	r.write("packages/app/readme.txt", "")
	part := func(m *manifest.Manifest, repo *manifest.RepoConfig) { repo.Path = "$HOME/web-app/packages/app" }
	r.m = r.changed(part)
	r.render(Options{})
	r.write(".gitignore", "!.mcp.json\n")
	for name, tt := range map[string]struct {
		m               *manifest.Manifest
		command, effect string
	}{
		"alone": {r.m, "mcpscope remove-repo web-app --clean && mcpscope adopt ~/web-app --servers notion --vendors claude,codex,agy,opencode --claude-local-fallback",
			"The command connects all of ~/web-app instead of ~/web-app/packages/app."},
		"the repository is connected too": {r.changed(func(m *manifest.Manifest, repo *manifest.RepoConfig) {
			all := *repo
			all.Path = "$HOME/web-app"
			m.Repos["all"] = all
		}), "mcpscope remove-repo web-app --clean", "The command disconnects web-app. To keep it, take that rule out instead."},
	} {
		rep, err := Render(tt.m, Options{DryRun: true, RepoFilter: "web-app"})
		if err != nil {
			t.Fatal(err)
		}
		if files, command, effect := r.wayOut(rep); !slices.Equal(files, []string{"web-app/packages/app/.mcp.json"}) || command != tt.command || effect != tt.effect {
			t.Errorf("%s: %q\n%s\n%s\nwant\n%s\n%s", name, files, command, effect, tt.command, tt.effect)
		}
	}
}
