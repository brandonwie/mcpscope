package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// The service blocks and allows a server by itself, so a config file that MCPScope may not write
// stops only a switch that has to change that file.
func TestASwitchNeedsOnlyTheFilesThatItChanges(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "render")
	const file, own = "web-app/.mcp.json", `"figma": {"url": "https://figma.example.com/mcp"}`
	writeFile(t, file, strings.Replace(readFile(t, file), `"mcpServers": {`, `"mcpServers": { `+own+`,`, 1))
	succeeds(t, "on notion --repo web-app", "Turned notion on") // the person's own entry is in nobody's way
	text := readFile(t, file)
	if !strings.Contains(text, own) || !strings.Contains(text, "/notion") {
		t.Errorf("the config file has %s", text)
	}
	writeFile(t, file, strings.Replace(text, "/linear", "/changed", 1))
	for _, state := range []string{"off", "on"} {
		succeeds(t, state+" linear --repo web-app", "Turned linear "+state)
		if got := readManifest(t, path).Repos["web-app"].Servers["linear"].Enabled; got != (state == "on") {
			t.Errorf("after %s, linear is on: %v", state, got)
		}
	}
	const repair = "mcpscope adopt ~/web-app --takeover-foreign"
	refuses(t, "on sentry --repo web-app", "MCPScope may not change this file", "~/web-app/.mcp.json: somebody changed the entry linear after MCPScope wrote it", repair)
	succeeds(t, strings.TrimPrefix(repair, "mcpscope "))
	succeeds(t, "on sentry --repo web-app", "Turned sentry on")

	git(t, "docs-site", "add", "-f", ".mcp.json")
	succeeds(t, "off linear --repo docs-site", "Turned linear off")
	refuses(t, "on notion --repo docs-site", "~/docs-site/.mcp.json: Git tracks this file", "mcpscope adopt ~/docs-site --claude-local-fallback")
}

// A switch also writes a config file again that somebody deleted, because without it no agent sees
// the server.
func TestASwitchBringsAMissingFileBack(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "render")
	if err := os.Remove("web-app/.mcp.json"); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "on linear --repo web-app", "Turned linear on in web-app.")
	if !strings.Contains(readFile(t, "web-app/.mcp.json"), "/linear") {
		t.Error("no agent can see linear")
	}
}

// Agents that start a server themselves read their file, so there the file has to change.
func TestOffForAServerThatAgentsStart(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "on postgres-local --repo docs-site")
	git(t, "docs-site", "add", "-f", ".mcp.json")
	refuses(t, "off postgres-local --repo docs-site", "~/docs-site/.mcp.json: Git tracks this file")
}

// With a new way to an agent the file has to change, but the service alone can keep a server off.
func TestOffWithAFileInTheWay(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "toggle docs-site linear on --exposure gateway")
	git(t, "docs-site", "add", "-f", ".mcp.json")
	refuses(t, "toggle docs-site linear on --exposure native", "~/docs-site/.mcp.json: Git tracks this file")
	said, err := commandProcess("toggle", "docs-site", "linear", "off", "--exposure", "native").CombinedOutput()
	if err != nil {
		t.Errorf("%v: %s", err, said)
	}
	for _, want := range []string{"Turned linear off", "The service blocks it, but MCPScope may not change this file:\n  ~/docs-site/.mcp.json: Git tracks"} {
		if !strings.Contains(string(said), want) {
			t.Errorf("it does not say %q:\n%s", want, said)
		}
	}
	if readManifest(t, path).Repos["docs-site"].Servers["linear"].Enabled {
		t.Error("linear is still on")
	}
}

func TestASwitchThatCannotWorkSaysWhy(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	m := readManifest(t, path)
	notion := m.Servers["notion"]
	notion.Vendors = []string{"codex"}
	m.Servers["notion"] = notion
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	git(t, home, "init", "-q", "my app")
	if _, err := captureRun(t, "adopt", "my app", "--shadow"); err != nil {
		t.Fatal(err)
	}
	refuses(t, "on linear --repo my-app", "To change that: mcpscope adopt '"+home+"/my app'") // a shell takes it as it is
	succeeds(t, "adopt mobile-app --shadow")
	refuses(t, "on github --repo web-app", "each agent connects to github by itself")
	refuses(t, "on linear --repo mobile-app", "mobile-app is connected read only", "mcpscope adopt ~/mobile-app")
	refuses(t, "on notion --repo docs-site", "notion is only for Codex, but docs-site uses Claude Code")
	if err := os.RemoveAll("docs-site"); err != nil {
		t.Fatal(err)
	}
	refuses(t, "off linear --repo docs-site", "the folder of docs-site is gone: ~/docs-site", "mcpscope remove-repo docs-site")

	// toggle saves such a switch, as in version 0.3, but it does not claim an effect.
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	succeeds(t, "toggle web-app github on", "No agent sees that: each agent connects to github by itself")
	succeeds(t, "toggle mobile-app linear on", "No agent sees that: mobile-app is connected read only")
	if out := succeeds(t, "toggle mobile-app linear on --json"); strings.Contains(out, "live") {
		t.Errorf("a read-only repository: %s", out)
	}
	if m := readManifest(t, path); !m.Repos["web-app"].Servers["github"].Enabled || !m.Repos["mobile-app"].Servers["linear"].Enabled {
		t.Errorf("toggle saved nothing: %+v", m.Repos)
	}
}

func TestASwitchWithoutAnAnswer(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	succeeds(t, "on linear --repo web-app", "Agents do not see it yet, because the MCPScope service is not running. Start it with: mcpscope service install")
	succeeds(t, "on playwright --repo web-app", "It applies to new agent sessions.") // it works without the service

	limit := switchTimeout
	defer func() { switchTimeout = limit }()
	switchTimeout = 100 * time.Millisecond
	ended := make(chan struct{})
	defer close(ended)
	fakeService(t, home, func(w http.ResponseWriter, r *http.Request) { // it hangs
		select {
		case <-ended:
		case <-r.Context().Done():
		}
	})
	succeeds(t, "on linear --repo web-app", "Agents do not see it yet, because the MCPScope service does not answer. Quit the MCPScope app")
	installServiceFile(t)
	succeeds(t, "off linear --repo web-app", "the MCPScope service does not answer. Restart it with: mcpscope service restart")
}

// Agents start a local server themselves. What MCPScope puts in front of it reads the settings, so a
// switch works at once without the service.
func TestASwitchOfALocalServerWithoutTheService(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	succeeds(t, "on playwright --repo web-app", "It applies to new agent sessions.") // no agent has it yet
	succeeds(t, "off playwright --repo web-app", "Turned playwright off in web-app. Running agents see it now.\n")
	succeeds(t, "on playwright --repo web-app", "Turned playwright on in web-app. Running agents see it now.\n")
	if res := decode[switchResult](t, succeeds(t, "off playwright --repo web-app --json")); res.Applies != "live" {
		t.Errorf("the report is %+v", res)
	}
	for _, state := range []string{"on", "off"} { // nothing stands in front of this one
		succeeds(t, state+" postgres-local --repo web-app", "It applies to new agent sessions.")
	}
	writeFile(t, filepath.Join(home, "state", "kills.json"), `{"playwright":true}`)
	succeeds(t, "on playwright --repo web-app", "It is paused everywhere. Allow it again with: mcpscope resume playwright")

	defer func(limit time.Duration) { switchTimeout = limit }(switchTimeout)
	switchTimeout = 50 * time.Millisecond
	fakeService(t, home, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	succeeds(t, "off playwright --repo web-app", "Agents do not see it yet, because the MCPScope service does not answer.")
}

func TestOffTakesAServerOffTheList(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "adopt mobile-app --shadow")
	t.Chdir("web-app")
	m := readManifest(t, path)
	m.Repos["web-app"].Servers["github"] = manifest.ServerToggle{Enabled: true}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"notion", "sentry", "postgres-local"} {
		succeeds(t, "on "+name)
	}
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	succeeds(t, "off linear --remove", "Took linear off the list of web-app. Running agents see it now.\n")
	succeeds(t, "off linear --remove", "linear is not on the list of web-app, so nothing changed.\n")
	res := decode[map[string]any](t, succeeds(t, "off notion --remove --json"))
	if res["repo"] != "web-app" || res["server"] != "notion" || res["enabled"] != false || res["removed"] != true || res["applies_to"] != "live" || res["exposure"] != "native" {
		t.Errorf("the report is %v", res)
	}
	succeeds(t, "off postgres-local --remove", "Took postgres-local off the list of web-app. It applies to new agent sessions.\n") // agents start it themselves
	succeeds(t, "off github --remove", "Took github off the list of web-app. No agent sees that: each agent connects to github by itself")
	if got := readManifest(t, path).Repos["web-app"].Servers; len(got) != 1 || !got["sentry"].Enabled {
		t.Errorf("only sentry stays, but the list is %v", got)
	}
	for _, file := range []string{".mcp.json", ".codex/config.toml"} {
		text := readFile(t, file)
		if !strings.Contains(text, "sentry") || strings.Contains(text, "linear") || strings.Contains(text, "notion") || strings.Contains(text, "postgres") {
			t.Errorf("%s has to keep only sentry:\n%s", file, text)
		}
	}

	refuses(t, "off sentry --remove --repo=", "--repo is empty") // and not the repository around this folder
	for _, line := range []string{"on linear", "off linear", "off linear --remove"} {
		refuses(t, line+" --repo mobile-app", "mobile-app is connected read only", "mcpscope adopt ~/mobile-app")
	}
}

// render names each file that it may not write, with the command that repairs it.
func TestRenderNamesTheFilesInTheWay(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	writeFile(t, filepath.Join("docs-site", ".mcp.json"), `{"mcpServers":{"linear":{"url":"https://linear.example.com/mcp"}}}`)
	const says, repair = "~/docs-site/.mcp.json: it already has the entry linear, and MCPScope did not write it", "mcpscope adopt ~/docs-site --takeover-foreign"
	refuses(t, "render --repo docs-site", says, repair)
	refuses(t, "render --repo docs-site --check", says, repair) // render cannot repair it
}

// Scripts that worked with version 0.3 still get a report, now next to an error.
func TestRenderOfAnUnknownRepository(t *testing.T) {
	saveFixture(t, testHome(t))
	out, err := captureRun(t, "render", "--repo", "shop", "--json")
	if err == nil || !strings.Contains(err.Error(), "shop") {
		t.Errorf("no word about the repository: %v", err)
	}
	if rep := decode[map[string]any](t, out); rep["actions"] == nil || rep["refused"] != false {
		t.Errorf("%s", out)
	}
}
