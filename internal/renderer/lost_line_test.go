package renderer

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// Somebody can empty .git/info/exclude, and a new `git init` makes another one. Then Git sees every config file with
// the access token, and doctor, the audit and render --check said that all is fine.
func TestTheLinesThatHideTheTokenAreGone(t *testing.T) {
	const reason = "Git sees this file with the access token of MCPScope in it, because no line in ~/web-app/.git/info/exclude hides it"
	for name, lose := range map[string]func(r *sharedRepo){
		"an empty file": func(r *sharedRepo) { r.write(".git/info/exclude", "") },
		// For Git a blank at the begin and a tab at the end belong to the name of the file.
		"lines that look like ours": func(r *sharedRepo) {
			r.write(".git/info/exclude", TempLine+"\n /.opencode/opencode.json\n/.codex/config.toml\t\n\t/"+pluginDir+" \n")
		},
		"a new repository": func(r *sharedRepo) {
			if err := os.Rename(filepath.Join(r.dir, ".git"), filepath.Join(r.home, "old.git")); err != nil {
				r.t.Fatal(err)
			}
			initGitRepo(r.t, r.dir)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newSharedRepo(t)
			r.render(Options{})
			// Nobody needs the file of an agent that went, and the token is in it all the same.
			m := r.changed(func(_ *manifest.Manifest, repo *manifest.RepoConfig) {
				repo.Vendors = []string{"claude", "codex", "agy"}
			})
			lose(r)
			r.write(".gitignore", ".mcp.json\n") // a rule of the person does the same as the line
			seen := func() string {
				t.Helper()
				out, err := exec.Command("git", "-C", r.dir, "status", "--porcelain", "-uall").CombinedOutput()
				if err != nil {
					t.Fatal(err)
				}
				return string(out)
			}
			if text := seen(); !strings.Contains(text, ".codex/config.toml") || !strings.Contains(text, ".opencode/opencode.json") {
				t.Fatalf("Git does not see the files: %s", text)
			}
			for status, opts := range map[string]Options{"drift": {CheckOnly: true}, "would_update": {DryRun: true}} {
				rep, err := Render(m, opts)
				if err != nil {
					t.Fatal(err)
				}
				var files []string
				for _, a := range rep.Actions {
					if !a.Exposed {
						continue
					}
					if files = append(files, a.Vendor); a.Detail != reason || a.Repair != "mcpscope render --repo web-app" || a.Status != status || filepath.Base(a.Path) == "mcpscope-repo" {
						t.Errorf("%s: %+v", status, a)
					}
				}
				if strings.Join(files, " ") != "opencode codex agy" || rep.Drifted != opts.CheckOnly || rep.Refused {
					t.Errorf("%s: %q %+v", status, files, rep)
				}
			}
			if rep, err := Render(m, Options{EnsureExclude: true}); err != nil || len(r.exposed(rep)) > 0 {
				t.Errorf("%+v %v", rep, err)
			}
			if text := seen(); text != "?? .gitignore\n" {
				t.Errorf("Git still sees the files:\n%s", text)
			}
			if rep, err := Render(m, Options{CheckOnly: true}); err != nil || rep.Drifted {
				t.Errorf("%+v %v", rep, err)
			}
		})
	}
}
