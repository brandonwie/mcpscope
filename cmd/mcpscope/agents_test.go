package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

func TestAgentsOfARepository(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	web := filepath.Join(home, "web-app")
	worktree := filepath.Join(home, "elsewhere", "feature")
	addWorktree(t, web, worktree)
	t.Chdir(web)
	succeeds(t, "agents", "Claude Code and Codex get the servers of web-app. Antigravity and OpenCode do not.\nTo choose, name all that should get them: mcpscope agents claude codex agy opencode --repo web-app\n")
	succeeds(t, "render")
	writeFile(t, ".codex/config.toml", readFile(t, ".codex/config.toml")+"\n[mcp_servers.figma]\nurl = \"https://figma.example.com/mcp\"\n")

	// A worktree belongs to its repository. An agent that comes needs no other command.
	t.Chdir(worktree)
	succeeds(t, "agents opencode claude,agy", "Claude Code, Antigravity and OpenCode get the servers of web-app. Codex does not.\n",
		"Antigravity and OpenCode can use them in new sessions.", "Codex loses them in new sessions. Its own servers stay.")
	if got := readManifest(t, path).Repos["web-app"].Vendors; !slices.Equal(got, []string{"agy", "claude", "opencode"}) {
		t.Errorf("the agents are %v", got)
	}
	for _, dir := range []string{web, worktree} {
		for _, file := range []string{".mcp.json", ".agents/plugins/mcpscope-repo/mcp_config.json", renderer.OpenCodeConfigRel} {
			if text := readFile(t, filepath.Join(dir, file)); !strings.Contains(text, "linear") {
				t.Errorf("%s in %s has no linear:\n%s", file, dir, text)
			}
		}
	}
	if text := readFile(t, filepath.Join(web, ".codex/config.toml")); strings.Contains(text, "linear") || !strings.Contains(text, "figma") {
		t.Errorf("Codex has to keep only its own server:\n%s", text)
	}

	for _, line := range []string{"agents claude agy opencode", "agents claude, agy , opencode"} {
		succeeds(t, line, "web-app has exactly these agents already, so nothing changed.")
	}
	res := decode[struct {
		Repo                   string
		Agents, Added, Removed []string
		Render                 struct{ Actions []any }
		BackupID               string `json:"backup_id"`
	}](t, succeeds(t, "agents claude codex --repo web-app --json"))
	if res.Repo != "web-app" || res.BackupID != "" || !slices.Equal(res.Agents, []string{"claude", "codex"}) || !slices.Equal(res.Added, []string{"codex"}) ||
		!slices.Equal(res.Removed, []string{"agy", "opencode"}) || len(res.Render.Actions) == 0 {
		t.Errorf("the report is %+v", res)
	}
	if _, err := os.Stat(filepath.Join(worktree, renderer.OpenCodeConfigRel)); !os.IsNotExist(err) {
		t.Errorf("the worktree still has the file for OpenCode: %v", err)
	}
}

// The command for the opposite does not bring back what somebody changed in an entry, and it does not
// close a server again. So the change has a way back of its own, and the text names both.
func TestAgentsWithAWayBack(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	m := readManifest(t, path)
	notion := m.Servers["notion"]
	notion.Vendors = []string{"claude", "codex"}
	m.Servers["notion"] = notion
	docs := m.Repos["docs-site"]
	docs.Vendors, docs.Servers["notion"] = []string{"agy", "claude"}, manifest.ServerToggle{Enabled: true}
	m.Repos["docs-site"], m.Repos["web-app"].Servers["notion"] = docs, manifest.ServerToggle{Enabled: true}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "render")
	const file, opened = "web-app/.mcp.json", "  notion was only for Claude Code and Codex. Antigravity can use it now too, also in docs-site.\n"
	mine := strings.Replace(readFile(t, file), `"linear": {`, `"linear": { "timeout": 5000,`, 1)
	writeFile(t, file, mine)
	before := readManifest(t, path)

	out := succeeds(t, "agents agy codex --repo web-app", opened, "  ~/"+file+": somebody changed the entry linear after MCPScope wrote it. Only the backup has that now.\n",
		"  ~/docs-site/.agents/plugins/mcpscope-repo/mcp_config.json changed too, because Antigravity can use one more server.\n")
	succeeds(t, "backups", "changed the agents of web-app")
	succeeds(t, "restore "+restoreID(t, out))
	if after := readManifest(t, path); !reflect.DeepEqual(after, before) || readFile(t, file) != mine {
		t.Errorf("the restore left %+v and\n%s", after, readFile(t, file))
	}

	// A server that opens is enough for a backup. Without one of the two there is none.
	res := decode[agentsReport](t, succeeds(t, "agents agy claude codex --repo web-app --json"))
	if res.BackupID == "" {
		t.Error("the report has no backup, but notion opened for Antigravity")
	}
	if out := succeeds(t, "agents claude codex --repo web-app"); strings.Contains(out, "Undo") || strings.Contains(out, "notion") {
		t.Errorf("a change that its opposite takes back:\n%s", out)
	}
}

// An agent that leaves keeps its own servers, and with them the file that makes it look for servers.
func TestAnAgentThatLeavesKeepsItsPlugin(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "agents claude agy --repo docs-site")
	const plugin = "docs-site/.agents/plugins/mcpscope-repo/"
	writeFile(t, plugin+"mcp_config.json", strings.Replace(readFile(t, plugin+"mcp_config.json"), `"mcpServers": {`, `"mcpServers": { "figma": {"command": "figma-mcp"},`, 1))
	succeeds(t, "agents claude --repo docs-site", "Antigravity loses them in new sessions. Its own servers stay.\n  ~/"+plugin+"plugin.json: your own servers in mcp_config.json need it.\n")
	if text := readFile(t, plugin+"mcp_config.json"); strings.Contains(text, "linear") || !strings.Contains(text, "figma-mcp") {
		t.Errorf("Antigravity has to keep only its own server:\n%s", text)
	}
}

// A worktree on a disk that is not there keeps the entries of the agent that leaves, and the text says so.
func TestAnAgentThatLeavesAWorktreeThatIsAway(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	addWorktree(t, "web-app", filepath.Join(home, "elsewhere", "feature"))
	succeeds(t, "render")
	if err := os.Rename("elsewhere", "away"); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "agents claude --repo web-app", "Codex loses them in new sessions. Its own servers stay.\n", "  ~/elsewhere/feature: this worktree is not there now, so the entries of MCPScope stay in its files.")
}

// Codex does not start when its own settings and those of the folder reach a server in two ways, so
// the settings of the user have to change first.
func TestAgentsWithAClashInCodex(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	writeFile(t, filepath.Join(home, ".codex", "config.toml"), "[mcp_servers.linear]\ncommand = \"linear-mcp\"\n")
	t.Chdir(home)
	refuses(t, "agents claude codex --repo docs-site", "  ~/.codex/config.toml: it has a command for linear, and MCPScope has an address for it.",
		" Repair it with: codex mcp remove linear\nTo leave Codex out: mcpscope agents claude --repo docs-site")
}

// The look before the change finds nothing in the way, and then a file is there. That refusal has no report, only its error.
func TestAgentsWithAFileThatComesAtThatMoment(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "render")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin, file := t.TempDir(), filepath.Join(home, "docs-site", ".opencode", "opencode.json")
	const own = `{"mcp": {"servers": {"linear": {"type": "local", "command": ["my-linear"]}}}}`
	writeFile(t, filepath.Join(bin, "own"), own)
	// This Git writes the file as soon as the change has a backup. See TestASwitchWithAFileThatSomebodyChangesAtThatMoment.
	script := "#!/bin/sh\n" +
		"if ls '" + home + "'/backups/*/receipt.json >/dev/null 2>&1 && mkdir '" + bin + "/once' 2>/dev/null; then\n" +
		"  mkdir -p '" + filepath.Dir(file) + "' && cp '" + bin + "/own' '" + file + "'\n" +
		"fi\nexec '" + git + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	refuses(t, "agents claude opencode --repo docs-site --json", "~/docs-site/.opencode/opencode.json: it already has the entry linear, and MCPScope did not write it",
		"mcpscope adopt ~/docs-site --takeover-foreign")
	if text := readFile(t, file); text != own {
		t.Errorf("the file of the owner is now %s", text)
	}
}

func TestAgentsThatCannotCome(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "adopt mobile-app --shadow")
	const readOnly = "mobile-app is connected read only, so its agents get nothing from MCPScope. To change that: mcpscope adopt ~/mobile-app"
	refuses(t, "agents claude --repo mobile-app", readOnly)
	succeeds(t, "agents --repo mobile-app", readOnly)
	refuses(t, "agents claude --repo api-server", "mcpscope adopt ~/api-server")

	// Each file has its reason, and each way to go on works as it stands.
	succeeds(t, "render")
	writeFile(t, "docs-site/.codex/config.toml", "[mcp_servers.linear]\nurl = \"https://linear.example.com/mcp\"\n")
	const takeover = "mcpscope adopt ~/docs-site --vendors claude,codex --takeover-foreign"
	refuses(t, "agents claude codex --repo docs-site", "~/docs-site/.codex/config.toml: it already has the entry linear, and MCPScope did not write it.",
		"\nTo leave Codex out: mcpscope agents claude --repo docs-site\nTo let MCPScope write them, after a backup: "+takeover)
	succeeds(t, "agents claude --repo docs-site", "nothing changed")
	out, err := captureRun(t, strings.Fields("agents claude codex --repo docs-site --json")...)
	if res := decode[agentsReport](t, out); err == nil || !res.Render.Refused || len(res.Added) > 0 || !slices.Equal(res.Agents, []string{"claude"}) {
		t.Errorf("the refused change printed %s (%v)", out, err)
	}
	succeeds(t, strings.TrimPrefix(takeover, "mcpscope "))
	if got := readManifest(t, path).Repos["docs-site"].Vendors; !slices.Equal(got, []string{"claude", "codex"}) {
		t.Errorf("the agents are %v", got)
	}

	git(t, "docs-site", "add", "-f", ".mcp.json")
	succeeds(t, "agents codex --repo docs-site", "Claude Code loses them in new sessions. Its own servers stay.\n  But Claude Code still reads ~/docs-site/.mcp.json: Git tracks this file")
	refuses(t, "agents claude codex --repo docs-site", "~/docs-site/.mcp.json: Git tracks this file with the access token of MCPScope in it, so MCPScope does not change it. "+
		"Repair it with: git -C ~/docs-site rm --cached -f .mcp.json && mcpscope adopt ~/docs-site\nTo leave Claude Code out: mcpscope agents codex --repo docs-site")
	writeFile(t, "docs-site/.mcp.json", `{"mcpServers":{}}`)
	const local = "mcpscope adopt ~/docs-site --vendors claude,codex --claude-local-fallback"
	refuses(t, "agents claude codex --repo docs-site", "~/docs-site/.mcp.json: Git tracks this file, so MCPScope does not change it.",
		"\nTo leave Claude Code out: mcpscope agents codex --repo docs-site\nTo use your own Claude Code settings instead of the shared file: "+local)
	succeeds(t, strings.TrimPrefix(local, "mcpscope "))
}

// While the command waits for the lock, the worktree can get its own connection. Its main folder must keep
// its agents and switches.
func TestAWorktreeConnectedWhileTheCommandWaits(t *testing.T) {
	for _, line := range []string{"agents claude", "off linear"} {
		t.Run(line, func(t *testing.T) {
			home := testHome(t)
			path := saveFixture(t, home)
			dir := filepath.Join(home, "feature")
			addWorktree(t, filepath.Join(home, "web-app"), dir)
			t.Chdir(dir)
			before := readManifest(t, path).Repos["web-app"]
			err := whileItWaits(t, path, line, func() {
				m := readManifest(t, path)
				repo := m.Repos["web-app"]
				repo.Path, repo.Worktrees = dir, "none"
				m.Repos["feature"] = repo
				if err := manifest.Save(path, m); err != nil {
					t.Fatal(err)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			m := readManifest(t, path)
			if !reflect.DeepEqual(m.Repos["web-app"], before) {
				t.Errorf("the command changed the main folder: %+v", m.Repos["web-app"])
			}
			if repo := m.Repos["feature"]; line == "agents claude" && !slices.Equal(repo.Vendors, []string{"claude"}) ||
				line == "off linear" && repo.Servers["linear"].Enabled {
				t.Errorf("the command missed the worktree: %+v", repo)
			}
		})
	}
}
