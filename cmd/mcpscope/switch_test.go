package main

import (
	"net/http"
	"os"
	"os/exec"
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
	refuses(t, "on notion --repo docs-site", "~/docs-site/.mcp.json: Git tracks this file", "git -C ~/docs-site rm --cached -f .mcp.json && mcpscope adopt ~/docs-site")
}

// The status says that no agent gets a server, and its command is the way out.
func TestTheWayOutOfAGatewayThatIsOff(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	m := readManifest(t, path)
	repo := m.Repos["web-app"]
	repo.Gateway, repo.Servers["linear"] = new(bool), manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
	repo.Servers["notion"] = manifest.ServerToggle{Enabled: true} // the config file has another entry
	m.Repos["web-app"] = repo
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	const command = "mcpscope toggle web-app linear on --exposure native"
	succeeds(t, "render")
	succeeds(t, "status", "No agent gets linear in web-app", "After the command", command)
	file := filepath.Join(home, "web-app", ".mcp.json")
	if strings.Contains(readFile(t, file), "/linear") {
		t.Error("an agent gets linear")
	}
	succeeds(t, strings.TrimPrefix(command, "mcpscope "))
	if out := succeeds(t, "status --json"); strings.Contains(out, "gateway_off") {
		t.Errorf("after its command the row is still there: %s", out)
	}
	if !strings.Contains(readFile(t, file), "/linear") {
		t.Error("no agent gets linear")
	}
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

// The settings come first. When a config file cannot follow, the words say what is true now and what helps.
func TestASwitchWithAFolderThatCannotChange(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	folder := filepath.Join(home, "web-app", ".codex")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	restore := readOnly(t, folder)
	out, err := captureRun(t, "on", "notion", "--repo", "web-app", "--json")
	for _, want := range []string{"the settings changed, but not every config file did: ", "~/web-app/.codex", "mcpscope render"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("it does not say %q: %v", want, err)
		}
	}
	if res := decode[switchResult](t, out); err == nil || res.Outdated != err.Error() || !res.Enabled || res.Applies != "new_sessions" {
		t.Errorf("the answer for a program is %s", out)
	}
	if !readManifest(t, path).Repos["web-app"].Servers["notion"].Enabled {
		t.Error("the settings did not change")
	}
	restore()
	succeeds(t, "render", "~/web-app/.codex/config.toml")
}

// Somebody can change a config file between the look at it and the write. The settings have changed by then,
// so the command says that and names the file, and it does not end like a switch that worked.
func TestASwitchWithAFileThatSomebodyChangesAtThatMoment(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "render")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	writeFile(t, filepath.Join(bin, "before"), readFile(t, path))
	// This Git changes the entry of linear as soon as the settings are other ones. MCPScope asks two at the same
	// time. Only one of them may do it, or the second one can read a file that the first one has just emptied.
	script := "#!/bin/sh\n" +
		"if ! cmp -s '" + path + "' '" + bin + "/before' && mkdir '" + bin + "/once' 2>/dev/null; then\n" +
		"  sed 's#/linear#/changed#' '" + home + "/web-app/.mcp.json' > '" + bin + "/new' && cp '" + bin + "/new' '" + home + "/web-app/.mcp.json'\n" +
		"fi\nexec '" + git + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := captureRun(t, "on", "notion", "--repo", "web-app", "--json")
	for _, want := range []string{"the settings changed, but MCPScope may not change this file:", "~/web-app/.mcp.json: somebody changed the entry linear", "mcpscope adopt ~/web-app --takeover-foreign"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("it does not say %q: %v", want, err)
		}
	}
	if res := decode[switchResult](t, out); !res.Render.Refused || err == nil || res.Outdated != err.Error() {
		t.Errorf("the answer for a program is %s", out)
	}
	if !readManifest(t, path).Repos["web-app"].Servers["notion"].Enabled {
		t.Error("the settings did not change")
	}
	if text := readFile(t, "web-app/.mcp.json"); !strings.Contains(text, "/changed") {
		t.Errorf("the change of the other program is gone: %s", text)
	}
}

func TestARefusedRemovalFromTheListSaysSo(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "on postgres-local --repo docs-site")
	git(t, "docs-site", "add", "-f", ".mcp.json")
	out, err := captureRun(t, strings.Fields("off postgres-local --remove --repo docs-site --json")...)
	res := decode[map[string]any](t, out)
	if render, _ := res["render"].(map[string]any); err == nil || res["removed"] != nil || render["refused"] != true {
		t.Errorf("the refused command printed %v (%v)", res, err)
	}
	if !readManifest(t, path).Repos["docs-site"].Servers["postgres-local"].Enabled {
		t.Error("the settings changed")
	}
}

// Codex does not start when its own settings and those of the folder reach a server in two ways. A
// server that goes through the service stays in the files when it is off, so off can do that too.
func TestASwitchThatWouldStopCodex(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	writeFile(t, filepath.Join(home, ".codex", "config.toml"), "[mcp_servers.notion]\ncommand = \"notion-mcp\"\n\n[mcp_servers.linear]\ncommand = \"linear-mcp\"\n")
	t.Chdir(home)
	succeeds(t, "render")
	file := readFile(t, "web-app/.codex/config.toml")
	for _, line := range []string{"on notion", "off notion"} {
		refuses(t, line+" --repo web-app", "~/.codex/config.toml: it has a command for notion, and MCPScope has an address for it.", "codex mcp remove notion")
	}
	out, err := captureRun(t, strings.Fields("off notion --repo web-app --json")...)
	if res := decode[switchResult](t, out); err == nil || !res.Render.Refused || len(res.Render.Actions) != 1 {
		t.Errorf("the refused switch printed %s (%v)", out, err)
	}
	if now := readFile(t, "web-app/.codex/config.toml"); now != file {
		t.Errorf("a refused switch changed the file for Codex:\n%s", now)
	}
	succeeds(t, "toggle web-app notion on --exposure gateway") // that is not in the file
	for _, word := range []string{"on", "off"} {
		refuses(t, "toggle web-app notion "+word+" --exposure native", "it has a command for notion", "codex mcp remove notion")
	}
	succeeds(t, "off linear --repo web-app") // that clash was there before
	succeeds(t, "on linear --repo web-app")
	succeeds(t, "off notion --repo docs-site") // only Claude Code is there
	if _, listed := readManifest(t, path).Repos["docs-site"].Servers["notion"]; !listed {
		t.Error("notion is not on the list of docs-site")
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

// An older version can still run after an update, and it can know less than the new command saves. It says so, and goes on
// with the settings that it had. So nothing changed for the agents.
func TestAServiceThatRefusesTheSettings(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	installServiceFile(t)
	fakeService(t, home, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"success":false,"error":"manifest x rejected: potential inline secret"}`, http.StatusBadRequest)
	})
	const why = "because the MCPScope service does not accept the new settings: manifest x rejected: potential inline secret. Restart it with: mcpscope service restart\n"
	succeeds(t, "off linear --repo web-app", "Turned linear off in web-app. Agents do not see it yet, "+why)
	if res := decode[switchResult](t, succeeds(t, "off linear --repo web-app --json")); "because "+res.Problem+"\n" != why {
		t.Errorf("the report is %+v", res)
	}

	defer func(f *os.File) { os.Stderr = f }(os.Stderr)
	warnings, err := os.Create(filepath.Join(home, "warnings"))
	if err != nil {
		t.Fatal(err)
	}
	defer warnings.Close()
	os.Stderr = warnings
	succeeds(t, "remove linear")
	succeeds(t, "remove-repo web-app")
	want := "Agents that run now can still reach linear, " + why + "For now, agents get the same as before, " + why
	if text := readFile(t, warnings.Name()); text != want {
		t.Errorf("the warnings are %q", text)
	}
}

// Agents start a local server themselves. What MCPScope puts in front of it reads the settings, so a
// switch works at once without the service.
func TestASwitchOfALocalServerWithoutTheService(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	succeeds(t, "on playwright --repo web-app", "It applies to new agent sessions.") // no agent has it yet
	succeeds(t, "off playwright --repo web-app", "Turned playwright off in web-app. Its tools stop working at once, also in running chats.\n")
	succeeds(t, "on playwright --repo web-app", "Turned playwright on in web-app. Claude Code has it with the next message. Codex has it in the next chat.\n")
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

// Each agent notices a server that comes back at another time, so the text names only those that can
// use it here.
func TestOnNamesTheAgentsThatNoticeIt(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	succeeds(t, "on playwright --repo web-app")
	for _, tc := range []struct{ agents, only, want string }{
		{"claude,codex,agy,opencode", "", "Claude Code, Antigravity and OpenCode have it with the next message. Codex has it in the next chat."},
		{"claude,codex,opencode", "codex,agy", "Codex has it in the next chat."},
		{"codex,opencode", "claude,opencode", "OpenCode has it with the next message."},
	} {
		m := readManifest(t, path)
		repo, srv := m.Repos["web-app"], m.Servers["playwright"]
		repo.Vendors, srv.Vendors = splitList(tc.agents), splitList(tc.only)
		m.Repos["web-app"], m.Servers["playwright"] = repo, srv
		if err := manifest.Save(path, m); err != nil {
			t.Fatal(err)
		}
		succeeds(t, "render")
		succeeds(t, "on playwright --repo web-app", "Turned playwright on in web-app. "+tc.want+"\n")
	}
	succeeds(t, "toggle docs-site playwright on --exposure gateway --approve-stdio", "Agents reach it through the gateway at once, also in running chats.\n")
}

// Nobody has to allow a command for a switch that cannot work.
func TestTheGatewayAndAClosedServer(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	m := readManifest(t, path)
	only := m.Servers["playwright"]
	only.Vendors = []string{"claude"}
	m.Servers["playwright"] = only
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"toggle web-app playwright on --exposure gateway", "toggle web-app playwright on --exposure gateway --approve-stdio"} {
		refuses(t, line, "playwright is closed for Codex, and the gateway serves every agent of the repository")
	}
	refuses(t, "toggle docs-site playwright on --exposure gateway", "Allow that with --approve-stdio")
	succeeds(t, "toggle docs-site playwright on --exposure gateway --approve-stdio")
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
	succeeds(t, "off linear --remove", "Took linear off the list of web-app. Its tools stop working at once, also in running chats.\n")
	succeeds(t, "off linear --remove", "linear is not on the list of web-app, so nothing changed.\n")
	if res := decode[map[string]any](t, succeeds(t, "off linear --remove --json")); res["removed"] != nil || res["applies_to"] != "live" || res["enabled"] != false {
		t.Errorf("nothing was removed, but the report is %v", res)
	}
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

// The report can look fine when MCPScope could not write a file, because the rest never had its turn. So it has the error too.
func TestRenderThatStopsInTheMiddle(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	stopped := func(line string) (says string) {
		t.Helper()
		out, err := captureRun(t, strings.Fields(line)...)
		says, _ = decode[map[string]any](t, out)["error"].(string)
		if says != "" && (err == nil || err.Error() != says) {
			t.Errorf("%s: the report says %q, and the error is %v", line, says, err)
		}
		return says
	}
	restore := readOnly(t, "docs-site")
	if says := stopped("render --json"); !strings.Contains(says, "docs-site") || !strings.Contains(says, "permission denied") {
		t.Errorf("the report does not say what stopped it: %q", says)
	}
	if says := stopped("render --check --json"); says != "" { // a file that is out of date is an answer
		t.Errorf("a check: %q", says)
	}
	restore()
	if says := stopped("render --json"); says != "" {
		t.Errorf("nothing is wrong any more, but it says %q", says)
	}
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

// Retrying `off <server> --remove` after a stop between saving the manifest and rendering must
// finish updating drifted config files and remove leftover temporary files instead of reporting
// that nothing changed.
func TestOffRemoveRetryFinishesDriftedConfigAndTemp(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "on postgres-local --repo web-app")

	// Simulate a stop right after manifest.Save deleted postgres-local from web-app, while
	// .mcp.json and .codex/config.toml still contain it and a temp file sits beside them.
	m := readManifest(t, path)
	delete(m.Repos["web-app"].Servers, "postgres-local")
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(home, "web-app", ".codex", ".mcpscope-12345.tmp")
	writeFile(t, tmp, "partial")

	out := succeeds(t, "off postgres-local --remove --repo web-app", "Took postgres-local off the list of web-app.")
	if strings.Contains(out, "nothing changed") {
		t.Fatalf("retry reported nothing changed: %s", out)
	}
	for _, rel := range []string{".mcp.json", ".codex/config.toml"} {
		if text := readFile(t, filepath.Join(home, "web-app", rel)); strings.Contains(text, "postgres-local") {
			t.Errorf("stale postgres-local remained in %s:\n%s", rel, text)
		}
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Errorf("leftover temp file still exists: %v", err)
	}
	// A subsequent retry with clean files reports nothing changed.
	succeeds(t, "off postgres-local --remove --repo web-app", "postgres-local is not on the list of web-app, so nothing changed.")
}

// `off <unlisted> --remove` must not repair unrelated drift (such as a deleted .mcp.json)
// and must not report removing a server that was never in any config file.
func TestOffUnlistedDoesNotRepairUnrelatedDrift(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "render --repo web-app")

	// Delete .mcp.json to introduce unrelated repo drift while postgres-local is not on web-app's list.
	mcpPath := filepath.Join(home, "web-app", ".mcp.json")
	if err := os.Remove(mcpPath); err != nil {
		t.Fatal(err)
	}
	out := succeeds(t, "off postgres-local --remove --repo web-app", "postgres-local is not on the list of web-app, so nothing changed.")
	if strings.Contains(out, "Took postgres-local off") {
		t.Fatalf("falsely reported removing unlisted server: %s", out)
	}
	if _, err := os.Stat(mcpPath); !os.IsNotExist(err) {
		t.Fatalf("off unlisted --remove recreated unrelated deleted .mcp.json (err=%v)", err)
	}
}
