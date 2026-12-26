package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// In these states the named command failed, or it worked and Git still saw the token.
func TestCommandTakesTheTokenOutOfHarderPlaces(t *testing.T) {
	const shown = "!.mcp.json\n"
	type repository struct{ Path, Agents string }
	all := repository{"$HOME/web-app", "claude codex"}
	for name, state := range map[string]struct {
		path string // what version 0.3 connected. It wrote into every folder of the repository
		make func(t *testing.T, web string)
		says string                         // the sentence before the command
		hand func(t *testing.T, web string) // what the person has to do first
		want repository
	}{
		"another agent has a server of the person": {make: func(t *testing.T, web string) {
			writeFile(t, filepath.Join(web, ".gitignore"), shown)
			config := filepath.Join(web, ".codex", "config.toml")
			writeFile(t, config, readFile(t, config)+"\n[mcp_servers.docs]\nurl = \"https://docs.example.com/mcp\"\n")
		}, says: "The command replaces entries that MCPScope did not write, after a backup.", want: all},
		"only a worktree is connected": {path: "$HOME/web-app-fix", make: func(t *testing.T, web string) {
			writeFile(t, filepath.Join(web, ".gitignore"), shown)
		}, says: "The command connects all of ~/web-app instead of ~/web-app-fix.", want: all},
		"only a part is connected": {path: "$HOME/web-app/packages/app", make: func(t *testing.T, web string) {
			writeFile(t, filepath.Join(web, ".gitignore"), shown)
		}, says: "The command connects all of ~/web-app instead of ~/web-app/packages/app.", want: all},
		"in Git, and Git does not look at it": {make: func(t *testing.T, web string) {
			git(t, web, "add", "-f", ".mcp.json")
			git(t, web, "commit", "-q", "-m", "oops")
			git(t, web, "update-index", "--skip-worktree", ".mcp.json")
		}, says: "Commit the removal afterwards. Git then no longer has the file for anybody.", want: all},
		"a copy of an entry, with another address": {make: func(t *testing.T, web string) {
			config := filepath.Join(web, ".codex", "config.toml")
			_, entry, _ := strings.Cut(readFile(t, config), "/s/linear")
			entry, _, _ = strings.Cut(entry, "\n[") // the rest of the address, and the token
			writeFile(t, config, readFile(t, config)+"\n[mcp_servers.my-linear]\nurl = \"https://my.example.com/mcp"+entry+"\n")
			writeFile(t, filepath.Join(web, ".gitignore"), "!.codex/config.toml\n")
		}, says: "MCPScope cannot take my-linear out of ~/web-app/.codex/config.toml, so do that by hand first. " +
			"The command takes Codex out of web-app. To keep it, take that rule out instead.",
			hand: func(t *testing.T, web string) {
				config := filepath.Join(web, ".codex", "config.toml")
				text, _, _ := strings.Cut(readFile(t, config), "\n[mcp_servers.my-linear]")
				writeFile(t, config, text)
			}, want: repository{"$HOME/web-app", "claude"}},
		"nothing hides the files": {make: func(t *testing.T, web string) {
			writeFile(t, filepath.Join(web, ".git", "info", "exclude"), "")
		}, want: all},
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t)
			path := saveFixture(t, home)
			web := filepath.Join(home, "web-app")
			git(t, web, "commit", "-q", "--allow-empty", "-m", "first")
			git(t, web, "worktree", "add", "-q", "-b", "fix", web+"-fix")
			writeFile(t, filepath.Join(web, "packages", "app", "readme.txt"), "")
			succeeds(t, "render")
			connected := web
			if state.path != "" {
				m := readManifest(t, path)
				repo := m.Repos["web-app"]
				repo.Path, repo.Worktrees = state.path, "none"
				m.Repos["web-app"] = repo
				if err := manifest.Save(path, m); err != nil {
					t.Fatal(err)
				}
				succeeds(t, "render")
				connected = os.ExpandEnv(state.path)
			}
			state.make(t, web)
			folders := []string{web, web + "-fix"}
			if filesWithTheToken(t, folders...) == "" {
				t.Fatal("Git does not see the token")
			}

			command := exposedFiles(t)
			succeeds(t, "audit "+connected, strings.TrimSpace(state.says+" Repair it with: "+command))
			if state.hand != nil {
				state.hand(t, web)
			}
			said := inShell(t, home, command)
			if left := filesWithTheToken(t, folders...); left != "" || exposedFiles(t) != "" || strings.Contains(said, "access token") {
				t.Errorf("Git still sees the token in %q, or the last command says so:\n%s", left, said)
			}
			repo := readManifest(t, path).Repos["web-app"]
			if got := (repository{repo.Path, strings.Join(repo.Vendors, " ")}); got != state.want || !repo.Servers["linear"].Enabled {
				t.Errorf("connected is %+v with %+v", got, repo.Servers)
			}
		})
	}
}

// Two files were in the way, and each refusal named only the flag for its own file. So the second command failed because
// of the first file, and the third one was the first one again.
func TestRefusalsEndWithACommandThatWorks(t *testing.T) {
	for name, pick := range map[string]func(commands []string) string{
		"the first command": func(commands []string) string { return commands[0] },
		"the last command":  func(commands []string) string { return commands[len(commands)-1] },
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t)
			saveFixture(t, home)
			api := filepath.Join(home, "api-server")
			writeFile(t, filepath.Join(api, ".gitignore"), "!.mcp.json\n")
			writeFile(t, filepath.Join(api, ".codex", "config.toml"), "[mcp_servers.docs]\nurl = \"https://docs.example.com/mcp\"\n")
			var typed []string
			for line := "mcpscope adopt ~/api-server"; ; {
				typed = append(typed, line)
				out, err := captureRun(t, strings.Fields(strings.ReplaceAll(line, "~", home))[1:]...)
				if err == nil {
					break
				}
				var commands []string
				for _, text := range strings.Split(out+err.Error(), "Repair it with: ")[1:] {
					command, _, _ := strings.Cut(text, "\n")
					commands = append(commands, command)
				}
				if len(commands) == 0 || len(typed) > 3 {
					t.Fatalf("%q: %v\n%s", typed, err, out)
				}
				line = pick(commands)
			}
			if last := typed[len(typed)-1]; len(typed) != 3 || !strings.Contains(last, " --claude-local-fallback") || !strings.Contains(last, " --takeover-foreign") {
				t.Errorf("the commands were %q", typed)
			}
		})
	}
}
