package main

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
)

func TestAuditKnowsWhatIsConnected(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Chdir(home)
	refuses(t, "audit web-ap", `Did you mean "web-app"?`)
	refuses(t, "audit ./nothing-here", "~/nothing-here is not a folder")
	succeeds(t, "audit api-server", "It has no MCP settings yet. Connect it: mcpscope adopt ~/api-server")
	succeeds(t, "audit web-app", "Connected, but its config files do not have its servers. Write them with: mcpscope render --repo web-app")
	succeeds(t, "render")
	succeeds(t, "audit web-app", "Connected. Its servers go through MCPScope.")
	succeeds(t, "adopt mobile-app --shadow")
	succeeds(t, "audit mobile-app", "Connected read only.")

	writeFile(t, path, "{") // with these settings, nobody knows what is connected
	refuses(t, "audit api-server", "manifest")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "audit api-server", "Connect it: mcpscope adopt ~/api-server")
}

func TestAuditNamesTheFilesInTheWay(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "render")
	writeFile(t, "web-app/.mcp.json", `{"mcpServers":{}}`)
	const file, repair = "~/web-app/.mcp.json: it changed after MCPScope wrote it.", "mcpscope adopt ~/web-app --takeover-foreign"
	succeeds(t, "audit web-app", "fail  Claude Code  "+file, repair, "1 problem, ")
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

func TestVerifyNeedsAServerThatIsOn(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	refuses(t, "verify web-app notion --kill-test", "notion is off in web-app. Turn it on with: mcpscope on notion --repo web-app")
	refuses(t, "verify web-app github", "each agent connects to github by itself")
	refuses(t, "verify web-ap linear", `Did you mean "web-app"?`)
	succeeds(t, "adopt mobile-app --shadow")
	refuses(t, "verify mobile-app linear", "mobile-app is connected read only")

	out, _ := captureRun(t, "verify", "web-app", "notion", "--json")
	if rep := decode[migrate.VerifyReport](t, out); rep.OK || rep.RepoSlug != "web-app" || len(rep.Failures) != 1 || !strings.HasPrefix(rep.Failures[0], "notion is off in web-app.") {
		t.Errorf("the JSON says %+v", rep)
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
