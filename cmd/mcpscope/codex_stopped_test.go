package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

const linearCommand = "[mcp_servers.linear]\ncommand = \"linear-mcp\"\n"

// These commands said that new sessions of the agents use the servers. Codex has none there.
func TestEveryCommandThatWritesFilesNamesWhatStopsCodex(t *testing.T) {
	home, config := codexHome(t, trustEntry("WEB", "trusted"))
	web := filepath.Join(home, "web-app")
	if out := succeeds(t, "adopt "+web, "New agent sessions use it."); strings.Contains(out, "does not start") {
		t.Errorf("Codex starts:\n%s", out)
	}
	writeFile(t, config, readFile(t, config)+linearCommand)
	says := func(line string) string {
		t.Helper()
		out := succeeds(t, line)
		if !strings.HasSuffix(out, "\n"+stopsHere+"\n") {
			t.Errorf("%s does not end with the reason:\n%s", line, out)
		}
		return out
	}
	says("restore " + restoreID(t, says("adopt "+web)))
	says("add-repo " + web + " --servers notion")
	says("agents codex --repo web-app")
	id := restoreID(t, says("remove-repo web-app"))
	says("restore " + id)
	says("adopt " + web + " --shadow --confirm untrack") // the files stay
	if out := succeeds(t, "adopt "+web+" --dry-run --vendors claude"); strings.Contains(out, "does not start") {
		t.Errorf("nothing has changed yet:\n%s", out)
	}
	if out := succeeds(t, "remove-repo web-app --clean"); strings.Contains(out, "does not start") {
		t.Errorf("the file is gone:\n%s", out)
	}
}

// The file can stay after Codex is no agent any more. Then the entry of the person is not in the way.
func TestTheFileOfCodexThatStayed(t *testing.T) {
	home, _ := codexHome(t, trustEntry("WEB", "trusted")+linearCommand)
	web := filepath.Join(home, "web-app")
	succeeds(t, "render --repo web-app", stopsHere)
	m, err := loadManifest(manifest.DefaultManifestPath())
	if err != nil {
		t.Fatal(err)
	}
	repo := m.Repos["web-app"]
	repo.Vendors = []string{"claude"} // by hand
	m.Repos["web-app"] = repo
	if err := manifest.Save(manifest.DefaultManifestPath(), m); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "render", "\nCodex does not start with the settings of web-app, because its own ones reach linear in another way."+
		" To take away what MCPScope left there: mcpscope adopt ~/web-app\n")
	if out := succeeds(t, "adopt "+web, "New agent sessions use it."); strings.Contains(out, "does not start") {
		t.Errorf("the file is gone:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(web, ".codex")); !os.IsNotExist(err) {
		t.Errorf("the file of Codex is still there: %v", err)
	}
	if out := succeeds(t, "render"); strings.Contains(out, "Codex") {
		t.Errorf("nothing is wrong any more:\n%s", out)
	}
}

// A switch says for each agent when it has the server. Codex sends its own key, so it never has it.
func TestASwitchNamesTheKeyOfCodex(t *testing.T) {
	home, config := codexHome(t, trustEntry("WEB", "trusted")+"[mcp_servers.linear]\nurl = \"https://linear.example.com/mcp\"\nbearer_token_env_var = \"LINEAR_KEY\"\n")
	fakeService(t, home, (&serviceState{}).ServeHTTP)
	succeeds(t, "render --repo web-app")
	const refused = "Codex cannot use linear in web-app, because its own settings have another key for it. To take linear out of Codex in every folder, with its keys: codex mcp remove linear"
	if out := succeeds(t, "on linear --repo web-app", "Claude Code has it with the next message.\n"+refused+"\n"); strings.Contains(out, "Codex has it") {
		t.Errorf("Codex has no linear:\n%s", out)
	}
	if out := succeeds(t, "off linear --repo web-app"); strings.Contains(out, "Codex") {
		t.Errorf("nobody needs the key of a server that is off:\n%s", out)
	}
	writeFile(t, config, strings.Replace(readFile(t, config), trustEntry(filepath.Join(home, "web-app"), "trusted"), "", 1))
	if out := succeeds(t, "on linear --repo web-app", "mcpscope trust web-app"); strings.Contains(out, "another key") {
		t.Errorf("Codex ignores the folder:\n%s", out)
	}
}

// Turning linear off also wrote a line for notion into the file of Codex. So it said that linear only stops in new
// sessions, although it stops at once.
func TestASwitchSpeaksOfItsOwnServer(t *testing.T) {
	home, config := codexHome(t, trustEntry("WEB", "trusted"))
	fakeService(t, home, (&serviceState{}).ServeHTTP)
	succeeds(t, "on notion --repo web-app")
	writeFile(t, config, readFile(t, config)+"[mcp_servers.notion]\nenabled = false\n")
	succeeds(t, "off linear --repo web-app", "Its tools stop working at once, also in running chats.")
	if got := readFile(t, filepath.Join(home, "web-app", ".codex", "config.toml")); strings.Count(got, "enabled = true") != 1 {
		t.Errorf("notion is not on in Codex:\n%s", got)
	}
	succeeds(t, "on playwright --repo web-app", "It applies to new agent sessions.") // no file has it yet
}
