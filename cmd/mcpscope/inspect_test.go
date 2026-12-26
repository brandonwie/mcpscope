package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/status"
	"github.com/brandonwie/mcpscope/internal/term"
)

func TestAuditKnowsWhatIsConnected(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	refuses(t, "audit web-ap", `Did you mean "web-app"?`)
	refuses(t, "audit ./nothing-here", "~/nothing-here is not a folder")
	succeeds(t, "audit api-server", "You can connect it.\n  Next: mcpscope adopt ~/api-server\n")
	if out := succeeds(t, "audit web-app", "`mcpscope render --repo web-app`"); strings.Contains(out, "Next:") {
		t.Errorf("it names two commands:\n%s", out)
	}
	succeeds(t, "render")
	succeeds(t, "audit web-app", "web-app is already connected.", "\n  Next: mcpscope verify web-app linear\n", "0 problems, ")
	succeeds(t, "adopt mobile-app --shadow")
	succeeds(t, "audit mobile-app", "connected read only")

	if err := os.MkdirAll("api-server/cmd", 0o755); err != nil {
		t.Fatal(err)
	}
	addWorktree(t, "api-server", "../api-server-fix")
	for _, dir := range []string{"api-server/cmd", "api-server-fix"} {
		succeeds(t, "audit "+dir, "Next: mcpscope adopt ~/api-server\n") // only whole repositories can be connected
	}

	writeFile(t, path, "{") // with these settings, nobody knows what is connected
	refuses(t, "audit api-server", "manifest")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "audit api-server", "Next: mcpscope adopt ~/api-server\n")
}

// The review names one command, and people copy it. So it has to work.
func TestTheNextCommandOfAnAuditWorks(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	m, err := manifest.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	m.Servers["figma-local"] = manifest.ServerConfig{Transport: "stdio", StdioMode: "direct", Command: "figma-mcp"}
	m.Repos["web-app"].Servers["figma-local"] = manifest.ServerToggle{Enabled: true} // the agents start it, so there is nothing to check
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "render")
	next := func(repo string) string {
		t.Helper()
		_, command, _ := strings.Cut(succeeds(t, "audit "+repo), "\n  Next: mcpscope ")
		command, _, _ = strings.Cut(command, "\n")
		return command
	}
	if got := next("web-app"); got != "verify web-app linear" {
		t.Errorf("next is %q", got)
	}
	succeeds(t, "off linear --repo web-app")
	if got := next("web-app"); got != "" {
		t.Errorf("next is %q", got)
	}

	writeFile(t, "api-server/.mcp.json", `{"mcpServers":{"figma":{"type":"http","url":"https://figma.example.com/mcp"}}}`)
	command := next("api-server")
	if command != "adopt ~/api-server --takeover-foreign" {
		t.Fatalf("next is %q", command)
	}
	succeeds(t, command)
}

func TestAuditNamesTheFilesInTheWay(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "render")
	const path = "web-app/.mcp.json"
	writeFile(t, path, strings.Replace(readFile(t, path), `"url": `, `"timeout": 5, "url": `, 1))
	const file, repair = "~/web-app/.mcp.json: somebody changed the entry linear after MCPScope wrote it.", "mcpscope adopt ~/web-app --takeover-foreign"
	succeeds(t, "audit web-app", "fail  Claude Code  "+file+"\n", repair+"\n", "1 problem, ")
	found := decode[struct {
		Repos []struct {
			Conflicts []struct{ Code, Message, Remediation string }
		}
	}](t, succeeds(t, "audit web-app --json")).Repos[0].Conflicts
	if len(found) != 1 || found[0].Code != "blocked_file" || found[0].Message != file || !strings.HasSuffix(found[0].Remediation, repair) {
		t.Errorf("the JSON says %+v", found)
	}
	succeeds(t, strings.TrimPrefix(repair, "mcpscope "))
	succeeds(t, "audit web-app", "0 problems, ")
}

// Git shares a file here, and the text names two ways. The usual next command would end with an error.
func TestAuditNamesNoThirdWay(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(filepath.Join(home, "api-server"))
	writeFile(t, ".mcp.json", `{"mcpServers": {"figma": {"type": "http", "url": "https://mcp.example.com/figma"}}}`)
	git(t, ".", "add", ".mcp.json")
	writeFile(t, "opencode.json", `{"mcp": {"sentry": {"type": "remote", "url": "https://mcp.example.com/sentry"}}}`)
	if out := succeeds(t, "audit .", "--claude-local-fallback`", "--vendors agy,codex,opencode`"); strings.Contains(out, "Next:") {
		t.Errorf("it names one more command:\n%s", out)
	}
}

// The scan names the folders that can be connected: a whole repository, and nothing below it.
func TestScanGroupsByRepository(t *testing.T) {
	home := testHome(t)
	t.Chdir(home)
	const file = `{"mcpServers":{"figma":{"type":"http","url":"https://figma.example.com/mcp"}}}`
	git(t, home, "init", "-q", "dev/web-app")
	addWorktree(t, "dev/web-app", "../web-app-fix")
	writeFile(t, "dev/plain/.mcp.json", file)
	succeeds(t, "scan dev", "~/dev/plain  not in Git\n  .mcp.json  Claude Code  figma\n", "MCPScope connects Git repositories.")
	for _, dir := range []string{"web-app", "web-app/packages/shop", "web-app-fix"} {
		writeFile(t, "dev/"+dir+"/.mcp.json", file)
	}
	succeeds(t, "scan dev", "Found 4 config files in 1 folder.", "\n~/dev/web-app\n", "\n  .mcp.json ", "\n  packages/shop/.mcp.json ", "\n  ~/dev/web-app-fix/.mcp.json ",
		"\nConnect it with: mcpscope adopt ~/dev/web-app\n")
	git(t, home, "init", "-q", "dev/api-server")
	writeFile(t, "dev/api-server/.mcp.json", "{")
	writeFile(t, "dev/api-server/.opencode/opencode.json", `{"mcp":{"servers":{"notion":{"type":"remote","url":"http://127.0.0.1:8787/mcp/r/api-server/s/notion"}}}}`)
	succeeds(t, "scan dev", "has a mistake: ", "OpenCode     notion  written by MCPScope\n", "Connect one of these repositories with: mcpscope adopt <folder>")
}

// The plan says for each server what an import does with it, and under which name.
func TestOnboardSaysWhatHappensToEachServer(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	writeFile(t, home+"/.claude.json", `{"mcpServers":{
		"Figma Design": {"type":"http","url":"https://figma.example.com/mcp"},
		"linear": {"type":"http","url":"https://linear.example.com/mcp"},
		"shop": {"type":"http","url":"https://shop.example.com/mcp","headers":{"X-Api-Key":"made-up-value"}}}}`)
	out := succeeds(t, "onboard", "Found 3 servers", "figma-design  remote  Claude Code  Ready to import.", "Already in MCPScope", "--vault-headers", "Import 1 server with: mcpscope onboard --apply --plan-sha ")
	sha := strings.Fields(out[strings.Index(out, "--plan-sha "):])[1]
	succeeds(t, "onboard --servers shop", "Found 3 servers") // it needs --vault-headers, so there is no command yet
	for flags, want := range map[string]string{"--servers figma-design --prune-global": "1 server", "--vault-headers": "2 servers", "--servers shop --vault-headers": "1 server"} {
		succeeds(t, "onboard "+flags, "Import "+want+" with: mcpscope onboard --apply --plan-sha "+sha+" "+flags+"\n")
	}
	succeeds(t, "onboard --apply --prune-global --plan-sha "+sha, "Imported 1 server.", "removed from ~/.claude.json: Figma Design, linear", "mcpscope restore ")
	if m := readManifest(t, path); m.Servers["figma-design"].URL == "" {
		t.Errorf("it is not in the settings: %+v", m.Servers)
	}
}

func TestVerifyNeedsAServerThatIsOn(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	refuses(t, "verify web-app linear", "the MCPScope service is not running. Start it with: mcpscope service install")
	out, _ := captureRun(t, "verify", "web-app", "linear", "--json")
	if rep := decode[migrate.VerifyReport](t, out); rep.OK || len(rep.VendorChecks) != 2 {
		t.Errorf("without a service the JSON says %+v", rep)
	}
	succeeds(t, "on playwright --repo web-app") // each agent starts it, so the service has no answer for it
	refuses(t, "verify web-app playwright", "each agent connects to playwright by itself")
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	refuses(t, "verify web-app notion --kill-test", "notion is off in web-app. Turn it on with: mcpscope on notion --repo web-app")
	refuses(t, "verify web-app github", "each agent connects to github by itself")
	refuses(t, "verify web-ap linear", `Did you mean "web-app"?`)
	succeeds(t, "adopt mobile-app --shadow")
	refuses(t, "verify mobile-app linear", "mobile-app is connected read only")

	out, err := captureRun(t, "verify", "api-server", "linear", "--json")
	if rep := decode[migrate.VerifyReport](t, out); err == nil || rep.OK || rep.RepoSlug != "api-server" || rep.RepoPath != filepath.Join(home, "api-server") || len(rep.Failures) != 1 || rep.Failures[0] != err.Error() {
		t.Errorf("for a repository that is not connected the JSON says %+v, and the error %v", rep, err)
	}

	out, _ = captureRun(t, "verify", "web-app", "notion", "--json")
	if rep := decode[migrate.VerifyReport](t, out); rep.OK || rep.RepoSlug != "web-app" || len(rep.Failures) != 1 || !strings.HasPrefix(rep.Failures[0], "notion is off in web-app.") {
		t.Errorf("the JSON says %+v", rep)
	}

	out, err = captureRun(t, "verify", "web-app", "playwright", "--json")
	if rep := decode[migrate.VerifyReport](t, out); err == nil || rep.OK || rep.Verdict != "FAILED" || rep.Server != "playwright" || len(rep.Failures) != 1 || rep.Failures[0] != err.Error() {
		t.Errorf("the JSON says %+v, and the error %v", rep, err)
	}
}

func TestDoctorCountsAMissingService(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	succeeds(t, "render")
	out, err := captureRun(t, "doctor")
	if err == nil || !strings.Contains(out, "\n1 problem, ") {
		t.Errorf("without a service: %v\n%s", err, out)
	}
	report := decode[struct {
		OK     bool
		Checks []struct{ Name, Status string }
	}](t, func() string { out, _ := captureRun(t, "doctor", "--json"); return out }())
	for _, c := range report.Checks {
		if c.Name == "broker.health" && (c.Status != "fail" || report.OK) {
			t.Errorf("the JSON says %+v, ok %v", c, report.OK)
		}
	}
}

// Settings that are gone or damaged are a finding with a way out, also in the JSON.
func TestDoctorWithoutUsableSettings(t *testing.T) {
	path := filepath.Join(testHome(t), "manifest.json")
	check := func(message, repair string) {
		t.Helper()
		out, err := captureRun(t, "doctor")
		if err == nil || !strings.Contains(out, "fail  settings  "+message) || !strings.Contains(out, "\n                "+repair) || !strings.Contains(out, "\n1 problem, ") {
			t.Errorf("%v\n%s", err, out)
		}
		out, err = captureRun(t, "doctor", "--json")
		rep := decode[struct {
			OK     bool
			Checks []struct{ Message, Remediation string }
		}](t, out)
		if err == nil || rep.OK || len(rep.Checks) != 1 || !strings.HasPrefix(rep.Checks[0].Message, message) || !strings.HasPrefix(rep.Checks[0].Remediation, repair) {
			t.Errorf("the JSON says %+v, %v", rep, err)
		}
	}
	check("There is no settings file yet at ~/manifest.json.", "Make one with: mcpscope init")
	writeFile(t, path, "{\n\"servers\": oops")
	check("MCPScope's settings file ~/manifest.json is damaged in line 2", "Correct the file.")
}

// The service manager starts a service that ends at once again and again. Nothing but the log said why.
func TestAServiceThatCannotStartSaysWhy(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	succeeds(t, "render")
	log := filepath.Join(home, "logs", "daemon.log")
	const why = "node (process 4242) has the address of the service, 127.0.0.1:8787. Quit that program"
	writeFile(t, log, "mcpscope: "+why+"\n")
	shows := func(want bool) {
		t.Helper()
		out, _ := captureRun(t, "doctor")
		text := succeeds(t, "status")
		for _, sentence := range []string{"fail  service       The service cannot start. It ended with this error: " + why + ".\n", "! The MCPScope service cannot start\n"} {
			if strings.Contains(out+text, sentence) != want {
				t.Errorf("%q, want %t:\n%s\n%s", sentence, want, out, text)
			}
		}
	}
	// Where nobody can install it, a script of the owner starts it. Elsewhere the log is an old one.
	shows(!status.CanInstallService(context.Background()))
	for _, file := range []string{"Library/LaunchAgents/dev.brandonwie.mcpscope.daemon.plist", ".config/systemd/user/dev.brandonwie.mcpscope.daemon.service"} {
		writeFile(t, filepath.Join(home, file), "")
	}
	shows(true)
	writeFile(t, log, readFile(t, log)+"mcpscope service 0.4.0 listens on http://127.0.0.1:8787\n")
	shows(false) // it ran since then
}

// Without its key store the service ends at once, and only its log said so. The advice was to start it.
func TestADamagedKeyStoreIsNamed(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	succeeds(t, "render")
	store := filepath.Join(manifest.VaultDir(manifest.DefaultStateDir()), "tokens.enc")
	writeFile(t, store, "no longer a key store")
	const why, repair = "damaged, or the key beside it is another one", "mv ~/vault ~/vault-damaged"
	out, err := captureRun(t, "doctor")
	if err == nil || !strings.Contains(out, "\nfail  key store     The key store in ~/vault is "+why+", so the service does not start.\n") || !strings.Contains(out, ": "+repair+"\n") {
		t.Errorf("%v\n%s", err, out)
	}
	out = succeeds(t, "status", "MCPScope is not working.", "MCPScope cannot open its key store", "The service does not start without it.", repair)
	if strings.Contains(out, "service install") {
		t.Errorf("the advice does not help here:\n%s", out)
	}
	_, err = captureRun(t, "serve")
	if fmt.Sprint(err) != damagedStore {
		t.Errorf("serve\ngot  %v\nwant %s", err, damagedStore)
	}
	if err := os.Rename(filepath.Dir(store), filepath.Dir(store)+"-damaged"); err != nil {
		t.Fatal(err)
	}
	if out, _ := captureRun(t, "doctor"); !strings.Contains(out, "\nok    key store     MCPScope can open its key store.\n") {
		t.Errorf("after the repair:\n%s", out)
	}
	// The last words of the service are still in its log then, until somebody starts it.
	log := filepath.Join(home, "logs", "daemon.log")
	for _, why := range []string{damagedStore, diskAway, "MCPScope may not read its key store in ~/vault. Give your user the right to do that, and then restart the service: chmod -R u+rwX ~/vault/"} {
		writeFile(t, log, "mcpscope: "+why+"\n")
		installServiceFile(t)
		out, _ := captureRun(t, "doctor")
		for _, line := range []string{"status", "service status"} {
			out += succeeds(t, line)
		}
		if strings.Contains(out, "ended with this error") || strings.Contains(out, "~/vault") {
			t.Errorf("all is well again, but that says\n%s", out)
		}
	}
}

// Ctrl-C in the pause test must not leave the server paused in every repository.
func TestStoppedPauseTestAllowsTheServer(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m := readManifest(t, path)
	m.Broker.BaseURL = "http://" + ln.Addr().String()
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "render --repo docs-site")

	paused, allowed := make(chan struct{}), make(chan struct{})
	fakeService(t, home, func(w http.ResponseWriter, r *http.Request) {
		var data any
		switch r.URL.Path {
		case "/api/v1/servers":
			data = map[string]any{"servers": []broker.ServerStatus{{ID: "linear-team", Name: "linear-team", Enabled: true, Authenticated: true, OAuthStatus: "authenticated"}}}
		case "/api/v1/servers/linear-team/disable":
			close(paused)
		case "/api/v1/servers/linear-team/enable":
			close(allowed)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
	})
	agents := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { // where the agents get the server
		var call struct {
			ID     any
			Method string
		}
		_ = json.NewDecoder(r.Body).Decode(&call)
		select {
		case <-paused:
			<-r.Context().Done() // the test calls take their time, and the person does not wait
			return
		default:
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-MCPScope-Instance", "test")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": call.ID, "result": map[string]any{
			"protocolVersion": "2025-11-25", "serverInfo": map[string]string{"name": "mcpscope"}, "tools": []map[string]string{{"name": "search"}},
		}})
	})}
	go agents.Serve(ln)
	defer agents.Close()

	cmd := launch(t, commandProcess("verify", "docs-site", "linear", "--kill-test"))
	select {
	case <-paused:
	case <-cmd.ended:
		t.Fatalf("no pause test: %s", cmd.stderr.String())
	case <-time.After(10 * time.Second):
		t.Fatal("no pause test")
	}
	_ = cmd.cmd.Process.Signal(os.Interrupt)
	select {
	case <-allowed:
	case <-time.After(5 * time.Second):
		t.Error("the server is still paused")
	}
	_ = cmd.cmd.Process.Signal(os.Interrupt) // a second Ctrl-C ends the command at once
	if code := cmd.exitCode(t); code == 0 {
		t.Error("a stopped check says that all is well")
	}
}

// The report of a check has texts for programs. A person gets a cause and a command.
func TestVerifySpeaksToPeople(t *testing.T) {
	testHome(t)
	rep := &migrate.VerifyReport{
		RepoSlug: "web-app", Server: "linear",
		VendorChecks: []migrate.VendorConfigCheck{{Vendor: "claude", OK: true, Detail: "points to MCPScope"}, {Vendor: "codex", Detail: "the entry is switched off in the file"}},
		LiveProbe:    &broker.MCPProbeResult{Error: "Post \"http://127.0.0.1:8787/mcp/r/web-app/s/linear\": context deadline exceeded"},
		Warnings:     []string{"claude uses a legacy unscoped broker endpoint. Re-render this repository.", "repo is in Track-Only mode (vendors=[]); no rendered stubs checked"},
		Failures: []string{
			"codex config check failed: the entry is switched off in the file",
			`server "linear-team" is not registered in daemon`,
			`server "linear-team" is currently disabled (kill switch ON)`,
			`server "linear-team" requires sign-in (oauth=sign_in_required)`,
			`server "linear-team" is missing a vaulted header secret (status=missing); run ` + "`mcpscope vault set-header`",
			"loopback MCP probe failed: Post \"http://127.0.0.1:8787/mcp/r/web-app/s/linear\": context deadline exceeded",
			"loopback endpoint missing X-MCPScope-Instance header (another service may be on this port)",
			`unexpected MCP serverInfo.name "other" (expected mcpscope)`,
			`mcpscope_list does not include "linear"`,
			"loopback endpoint returned 0 upstream tools",
			"read local token: lstat /srv/run/local.token: no such file or directory",
		},
	}
	out, _ := capture(t, func() error { printVerdict(term.New(os.Stdout), rep); return nil })
	for _, raw := range []string{"daemon", "loopback", "kill switch", "oauth", "vaulted", "linear-team", "serverInfo", "mcpscope_list", "unscoped", "Track-Only", "vendors", "deadline", "config check", "lstat"} {
		if strings.Contains(out, raw) {
			t.Errorf("it says %q:\n%s", raw, out)
		}
	}
	for _, words := range []string{
		"fail  Codex        the entry is switched off in the file\n", "The service does not know linear yet. Quit the MCPScope app or the terminal that runs it, then start it again", "linear is paused everywhere", "mcpscope login linear",
		"mcpscope vault set-header linear", "linear did not answer in time", "Another program answers", "linear has no tools", "web-app is connected read only",
		"Claude Code uses an address of an older version. Write its config files again with: mcpscope render --repo web-app",
	} {
		if !strings.Contains(out, words) {
			t.Errorf("it does not say %q:\n%s", words, out)
		}
	}
	if n := strings.Count(out, "did not answer in time"); n != 1 {
		t.Errorf("it says %d times that the server did not answer:\n%s", n, out)
	}
	installServiceFile(t) // only then a command can restart the service
	if out, _ := capture(t, func() error { printVerdict(term.New(os.Stdout), rep); return nil }); strings.Count(out, "Restart it with: mcpscope service restart") != 2 {
		t.Errorf("an installed service:\n%s", out)
	}
	rep = &migrate.VerifyReport{Server: "linear", LiveProbe: &broker.MCPProbeResult{UpstreamToolCount: 2, Error: `MCPScope: The request to linear failed with "cursor expired"`}}
	out, _ = capture(t, func() error { printVerdict(term.New(os.Stdout), rep); return nil })
	if out != "  fail  test call  The request to linear failed with \"cursor expired\"\n" {
		t.Errorf("the words of the service came as:\n%s", out)
	}
}

func TestImportCommandsKeepTheSelectedFolders(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	dir := filepath.Join(home, "Other store")
	path := filepath.Join(dir, "sample.json")
	writeFile(t, path, readFile(t, manifest.DefaultManifestPath()))
	writeFile(t, filepath.Join(home, ".claude.json"), `{"mcpServers":{"figma":{"url":"https://figma.example.org/mcp"}}}`)
	flags := []string{"--manifest", path, "--state-dir", dir}
	chosen := " --manifest " + shellPath(path) + " --state-dir " + shellPath(dir)
	out, err := captureRun(t, append([]string{"onboard"}, flags...)...)
	if err != nil || !strings.Contains(out, chosen) {
		t.Errorf("plan: %v, %s", err, out)
	}
	out, err = captureRun(t, append([]string{"onboard", "--apply", "--prune-global"}, flags...)...)
	if err != nil || !strings.Contains(out, "mcpscope adopt <folder>"+chosen) || !strings.Contains(out, " --state-dir "+shellPath(dir)+"\n") {
		t.Fatalf("apply: %v, %s", err, out)
	}
	id := strings.Fields(strings.Split(out, "mcpscope restore ")[1])[0]
	out, err = captureRun(t, "restore", id, "--state-dir", dir)
	if err != nil || !strings.Contains(out, " --state-dir "+shellPath(dir)) {
		t.Errorf("undo: %v, %s", err, out)
	}
}

func TestImportNamesTheGlobalCopiesItWillRemove(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	const local = `"playwright":{"command":"npx"}`
	file := filepath.Join(home, ".claude.json")
	writeFile(t, file, `{"mcpServers":{`+local+`,"notion":{"url":"https://notion.example.com/mcp"}}}`)
	succeeds(t, "onboard --dry-run --prune-global", "would remove from ~/.claude.json: notion")
	succeeds(t, "onboard --apply --prune-global", "removed from ~/.claude.json: notion")
	if !strings.Contains(readFile(t, file), local) {
		t.Fatal("the local command is gone")
	}
}

func TestDoctorWarnsWhenTheServiceIsRunningAnOlderBuild(t *testing.T) {
	home := testHome(t)
	succeeds(t, "init --empty")
	fakeService(t, home, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			fmt.Fprint(w, `{"version":"0.3.2","instance_id":"one"}`)
			return
		}
		fmt.Fprint(w, `{"success":true,"data":{"servers":[]}}`)
	})
	out, err := captureRun(t, "doctor", "--json")
	report := decode[struct {
		OK     bool
		Checks []struct{ Name, Status, Message string }
	}](t, out)
	for _, c := range report.Checks {
		if c.Name == "broker.health" && c.Status == "warn" && strings.Contains(c.Message, "0.3.2") && report.OK && err == nil {
			return
		}
	}
	t.Errorf("expected only a warning for the running build: %v, %+v", err, report)
}
