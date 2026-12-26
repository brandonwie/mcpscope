package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

func decode[T any](t *testing.T, out string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("%v in %s", err, out)
	}
	return v
}

func TestOnAndOffFindTheRepository(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	web := filepath.Join(home, "web-app")
	worktree := filepath.Join(home, "elsewhere", "feature")
	addWorktree(t, web, worktree)
	if err := os.MkdirAll(filepath.Join(web, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		dir  string
		args []string
		repo string
		want bool
	}{
		// notion is new in this repository, so `on` also attaches it.
		{filepath.Join(web, "src"), []string{"on", "notion"}, "web-app", true},
		{worktree, []string{"off", "notion"}, "web-app", false},
		{home, []string{"on", "notion", "--repo", "docs-site"}, "docs-site", true},
		{home, []string{"off", "notion", "--repo", filepath.Join(home, "docs-site")}, "docs-site", false},
	} {
		t.Chdir(tc.dir)
		out, err := captureRun(t, append(tc.args, "--json")...)
		if err != nil {
			t.Fatalf("%v in %s: %v", tc.args, tc.dir, err)
		}
		// The same document as `toggle --json`.
		res := decode[struct {
			Repo, Server, Exposure string
			Enabled                bool
			AppliesTo              string          `json:"applies_to"`
			Render                 json.RawMessage `json:"render"`
		}](t, out)
		if res.Repo != tc.repo || res.Server != "notion" || res.Enabled != tc.want || res.AppliesTo != "new_sessions" || res.Exposure != "native" || len(res.Render) == 0 {
			t.Errorf("%v in %s printed %s", tc.args, tc.dir, out)
		}
		if got, ok := readManifest(t, path).Repos[tc.repo].Servers["notion"]; !ok || got.Enabled != tc.want {
			t.Errorf("%v in %s saved %+v", tc.args, tc.dir, got)
		}
	}
}

func TestOutsideOfAConnectedRepository(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	folder := filepath.Join(home, "api-server", "cmd")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(folder)
	// The hint names the root of the repository, because adopt takes the folder as it is.
	for _, tc := range []struct{ line, want string }{
		{"on notion", "~/api-server/cmd is not inside a connected repository. Connect it with: mcpscope adopt ~/api-server, or name one with --repo (connected: docs-site, web-app)"},
		{"on notion --repo ../../mobile-app", "Connect it with: mcpscope adopt ~/mobile-app"},
		{"on notion --repo web-ap", `Did you mean "web-app"?`},
		{"on notio --repo web-app", `Did you mean "notion"?`},
		{"pause notio", `Did you mean "notion"?`},
		{"login notio", `Did you mean "notion"?`},
	} {
		if _, err := captureRun(t, strings.Fields(tc.line)...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", tc.line, err, tc.want)
		}
	}
}

func TestAuditAndRenderTakeANameOrAPath(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	for _, ref := range []string{"web-app", "./web-app", filepath.Join(home, "web-app")} {
		out, err := captureRun(t, "render", "--repo", ref, "--json")
		if err != nil {
			t.Fatalf("render --repo %s: %v", ref, err)
		}
		type action struct{ Repo string }
		actions := decode[struct{ Actions []action }](t, out).Actions
		if len(actions) == 0 || slices.ContainsFunc(actions, func(a action) bool { return a.Repo != "web-app" }) {
			t.Errorf("render --repo %s wrote %v", ref, actions)
		}
		if out, err = captureRun(t, "audit", ref, "--json"); err != nil {
			t.Fatalf("audit %s: %v", ref, err)
		}
		type repo struct{ Slug string }
		if repos := decode[struct{ Repos []repo }](t, out).Repos; len(repos) != 1 || repos[0].Slug != "web-app" {
			t.Errorf("audit %s checked %v", ref, repos)
		}
	}
}

// The text for people says a thing once, and does not ask for what is already done.
func TestTextDoesNotRepeatItself(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	fakeService(t, home, (&serviceState{}).ServeHTTP)
	for _, tc := range []struct {
		line, want string
		times      int
		never      string
	}{
		{"render --check", "out of date", 3, "up to date"},
		{"verify web-app linear", "the config file is missing", 2, "config check failed"}, // Claude Code and Codex
		{"adopt web-app --shadow --dry-run", "--confirm untrack", 1, "Connected"},
		{"adopt web-app --shadow --confirm untrack", "Connected web-app read only", 1, "--confirm"},
	} {
		if out, _ := captureRun(t, strings.Fields(tc.line)...); strings.Count(out, tc.want) != tc.times || strings.Contains(out, tc.never) {
			t.Errorf("%s printed:\n%s", tc.line, out)
		}
	}
}

// serviceState is a service that knows linear under another ID than its name.
type serviceState struct {
	paused, signedOut bool
	browser           bool // a sign-in opens it
	calls             []string
	deepwiki          []broker.ServerStatus // what it says about that server, one after the other
	refused           *failure.RefusedCall  // what deepwiki refused to an agent
}

func (s *serviceState) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reply := func(data any) { _ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data}) }
	if r.Method == http.MethodPost {
		body, _ := io.ReadAll(r.Body)
		s.calls = append(s.calls, r.URL.Path+" "+strings.TrimSpace(string(body)))
	}
	switch r.URL.Path {
	case "/healthz":
		reply(broker.DaemonInfo{})
	case "/api/v1/servers":
		status := "authenticated"
		if s.signedOut {
			status = "sign_in_required"
		}
		servers := []broker.ServerStatus{{ID: "linear-team", Name: "linear-team", Enabled: !s.paused, OAuthStatus: status}}
		if len(s.deepwiki) > 0 {
			servers = append(servers, s.deepwiki[0])
			s.deepwiki = s.deepwiki[min(1, len(s.deepwiki)-1):]
		}
		reply(map[string]any{"servers": servers})
	case "/api/v1/servers/linear-team/login":
		reply(map[string]any{"auth_url": "https://login.example.com/x", "browser_opened": s.browser})
	case "/api/v1/servers/deepwiki/login":
		answer := map[string]any{"server": "deepwiki", "sign_in": "not_needed"}
		if s.refused != nil {
			answer["refused_call"] = s.refused
		}
		reply(answer)
	default:
		reply(map[string]any{})
	}
}

func TestPauseAndAccountCommands(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	for _, tc := range []struct{ line, call, old string }{
		{"pause linear", "/api/v1/servers/linear-team/disable ", "kill linear on"},
		{"resume linear", "/api/v1/servers/linear-team/enable ", "kill linear off"},
		{"resume linear", "/api/v1/servers/linear-team/enable ", "kill linear-team off"},
		{"login linear --no-browser", `/api/v1/servers/linear-team/login {"no_browser":true}`, "broker login linear-team --no-browser"},
		{"logout linear", "/api/v1/servers/linear-team/logout ", "broker logout linear-team"},
	} {
		service.calls = nil
		out, err := captureRun(t, append(strings.Fields(tc.line), "--json")...)
		if err != nil || len(service.calls) != 1 || service.calls[0] != tc.call {
			t.Errorf("%s: %v, called %q, want %q", tc.line, err, service.calls, tc.call)
		}
		if old, err := captureRun(t, append(strings.Fields(tc.old), "--json")...); err != nil || old != out || !json.Valid([]byte(out)) {
			t.Errorf("%s printed %s, but %s printed %s (%v)", tc.line, out, tc.old, old, err)
		}
		// The text names the server as the person did, and the next command works as it stands.
		if text, err := captureRun(t, strings.Fields(tc.line)...); err != nil || !strings.Contains(text, "linear") || strings.Contains(text, "linear-team") {
			t.Errorf("%s: %q, %v", tc.line, text, err)
		}
	}
}

func TestServersThatCannotBePausedOrSignedIn(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	for _, tc := range []struct{ line, want string }{
		{"pause github", "each agent connects to github by itself"},
		{"pause postgres-local", "stdio_mode=direct"},
		{"login playwright", "runs on this computer"},
		{"login sentry", "mcpscope vault set-header sentry"},
		{"logout sentry", "mcpscope vault clear-headers sentry"},
		{"broker logout sentry", "mcpscope vault clear-headers sentry"}, // a key is gone for good, and no sign-in brings it back
		{"broker logout playwright", "runs on this computer"},
		{"broker logout github", "each agent connects to github by itself"},
		{"login github", "each agent connects to github by itself"},
		{"kill gone on", `MCPScope has no server named "gone"`},
		{"kill gone off", `MCPScope has no server named "gone"`},
	} {
		if _, err := captureRun(t, strings.Fields(tc.line)...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", tc.line, err, tc.want)
		}
	}
	if len(service.calls) > 0 {
		t.Errorf("the service got %q", service.calls)
	}
}

func TestOnSaysWhatIsStillMissing(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	if out, err := captureRun(t, "render"); err != nil { // the agents have it already
		t.Fatal(out, err)
	}
	for _, tc := range []struct {
		paused, signedOut bool
		want              string
	}{
		{false, false, "Turned linear on in web-app. Claude Code has it with the next message. Codex has it in the next chat.\n"},
		{true, true, "mcpscope resume linear"},
		{false, true, "mcpscope login linear"},
	} {
		service.paused, service.signedOut = tc.paused, tc.signedOut
		if out, err := captureRun(t, "on", "linear", "--repo", "web-app"); err != nil || !strings.Contains(out, tc.want) {
			t.Errorf("%+v: %q, %v", tc, out, err)
		}
	}
}

func TestOpenWithoutTheApp(t *testing.T) {
	on(t, "linux")
	for _, line := range []string{"open", "open health", "open --help", "help open"} {
		if out, err := captureRun(t, strings.Fields(line)...); err != errNoApp || out != "" {
			t.Errorf("%s: %v\n%s", line, err, out)
		}
	}
	for _, line := range []string{"help", "__complete "} {
		if out, err := captureRun(t, strings.Split(line, " ")...); err != nil || strings.Contains(out, "open") || !strings.Contains(out, "status") {
			t.Errorf("%s names a command that is only for a Mac: %v\n%s", line, err, out)
		}
	}
}

// fakeOpen stands in for the tool that starts the app. It keeps its arguments and its variables.
func fakeOpen(t *testing.T, home string) (args, variables string) {
	t.Helper()
	args, variables = filepath.Join(home, "args"), filepath.Join(home, "variables")
	was := openTool
	t.Cleanup(func() { openTool = was })
	openTool = filepath.Join(home, "open")
	script := fmt.Sprintf("#!/bin/sh\necho \"$*\" > %s\n/usr/bin/env > %s\n", args, variables)
	if err := os.WriteFile(openTool, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return args, variables
}

// The tool hands its variables on to the app. With those of an agent the app would work on the
// settings of that agent until somebody quits it.
func TestOpenKeepsTheVariablesFromTheApp(t *testing.T) {
	home := testHome(t)
	_, variables := fakeOpen(t, home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "of-an-agent"))
	t.Setenv("CODEX_HOME", filepath.Join(home, "of-an-agent"))
	succeeds(t, "open")
	if got := readFile(t, variables); strings.Contains(got, "of-an-agent") || strings.Contains(got, "MCPSCOPE") {
		t.Errorf("the app would get\n%s", got)
	}
}

func TestOpenNamesAPlaceInTheApp(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	opened, _ := fakeOpen(t, home)
	t.Chdir(filepath.Join(home, "web-app"))
	for _, tc := range []struct{ line, want string }{
		{"open", ""},
		{"open health", "mcpscope://show/health"},
		{"open servers notion", "mcpscope://show/servers/notion"},
		{"open activity notion", "mcpscope://show/activity/notion"},
		{"open repos docs-site", "mcpscope://show/repos/docs-site"},
		{"open repos .", "mcpscope://show/repos/web-app"},
	} {
		if _, err := captureRun(t, strings.Fields(tc.line)...); err != nil || strings.TrimSpace(readFile(t, opened)) != strings.TrimSpace("-b dev.brandonwie.mcpscope "+tc.want) {
			t.Errorf("%s: opened %q, %v", tc.line, readFile(t, opened), err)
		}
	}
	for _, tc := range []struct{ line, want string }{
		{"open server", `Did you mean "servers"?`},
		{"open servers notio", `Did you mean "notion"?`},
		{"open health notion", "takes no name"},
	} {
		writeFile(t, opened, "not called")
		if _, err := captureRun(t, strings.Fields(tc.line)...); err == nil || !strings.Contains(err.Error(), tc.want) || readFile(t, opened) != "not called" {
			t.Errorf("%s: opened %q, %v", tc.line, readFile(t, opened), err)
		}
	}
}

// The words of the report are for programs.
func TestRenderNamesAFolderThatIsGone(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	if err := os.Rename(filepath.Join(home, "docs-site"), filepath.Join(home, "moved")); err != nil {
		t.Fatal(err)
	}
	out := succeeds(t, "render --repo docs-site", "folder is missing  docs-site  all agents  ~/docs-site")
	if strings.Contains(out, "  all  ") {
		t.Errorf("a word of the report is in the text:\n%s", out)
	}
}

func TestPauseNamesTheRepositoriesThatStillRunTheCommand(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	m, err := manifest.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	const name = "postgres-local"
	server := m.Servers[name]
	server.AllowDaemonStdio = true
	m.Servers[name] = server
	m.Repos["web-app"].Servers[name] = manifest.ServerToggle{Enabled: true}
	m.Repos["docs-site"].Servers[name] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	out, err := captureRun(t, "pause", name)
	if err != nil || strings.Contains(out, "everywhere") || !strings.Contains(out, "web-app") || !strings.Contains(out, "Turn it off") {
		t.Errorf("mixed pause: %q, %v", out, err)
	}
}

func TestKillByIDChecksWhoStartsTheCommand(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	m := readManifest(t, path)
	s := m.Servers["postgres-local"]
	s.BrokerID, s.StdioMode = "postgres-service", "direct"
	m.Servers["postgres-local"] = s
	m.Repos["web-app"].Servers["postgres-local"] = manifest.ServerToggle{Enabled: true}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	for _, cmd := range []string{"pause postgres-local", "kill postgres-service on"} {
		refuses(t, cmd, "cannot pause it")
	}
	if len(service.calls) != 0 {
		t.Fatal("paused the service anyway")
	}
}
