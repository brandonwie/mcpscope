package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

// Every command takes the name that people see. The ID that the service uses still works.
func TestServersByNameOrID(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	var calls []string
	fakeService(t, home, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			calls = append(calls, r.URL.String())
		}
		_, _ = io.WriteString(w, `{"success":true,"data":{}}`)
	})
	for _, tc := range []struct{ line, call string }{
		{"broker login %s --no-browser", "/api/v1/servers/linear-team/login"},
		{"broker logout %s", "/api/v1/servers/linear-team/logout"},
		{"cache clear --server %s", "/api/v1/cache/clear?server=linear-team"},
	} {
		for _, ref := range []string{"linear", "linear-team"} {
			calls = nil
			succeeds(t, fmt.Sprintf(tc.line, ref))
			if len(calls) != 1 || calls[0] != tc.call {
				t.Errorf(tc.line+": the service got %q, want %q", ref, calls, tc.call)
			}
		}
		refuses(t, fmt.Sprintf(tc.line, "linea"), `Did you mean "linear"?`)
	}
}

// A sign-in is not all that an agent needs. So the words at its start promise only what comes true.
func TestWhoCanUseAServerAfterTheSignIn(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	service := &serviceState{signedOut: true, browser: true}
	fakeService(t, home, service.ServeHTTP)
	says := func(words string) {
		t.Helper()
		if out := succeeds(t, "login linear"); out != "Finish the sign-in to linear in your browser. "+words+"\n" {
			t.Errorf("printed %q, want %q", out, words)
		}
	}
	says("After that, every agent can use it.")
	service.paused = true
	says("It is paused everywhere. Allow it again with: mcpscope resume linear")
	service.paused = false
	m := readManifest(t, path)
	for _, repo := range m.Repos {
		repo.Servers["linear"] = manifest.ServerToggle{}
	}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	says("Turn it on in a repository with: mcpscope on linear")
}

func TestLoginOverSSH(t *testing.T) {
	for _, tc := range []struct {
		about, server, id string
		word              string // for `broker login` there. Since version 0.4 an ID can be the name of another server
		status            string // what the other computer does for `mcpscope status --json`
		noBrowser, asJSON bool
	}{
		{"an old version there", "notion", "notion", "notion", "exit 2", false, false},
		{"another ID there", "linear", "linear-team", "linear-team", `echo '{"catalog":[{"name":"linear","broker_id":"linear-team"}]}'`, true, true},
		{"the ID is the name of another server there", "linear", "notion", "linear",
			`echo '{"cli_version":"0.4.0","catalog":[{"name":"linear","broker_id":"notion"},{"name":"notion","broker_id":"notion-2"}]}'`, true, true},
	} {
		t.Run(tc.about, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			port := ln.Addr().(*net.TCPAddr).Port
			_ = ln.Close()
			dir := t.TempDir()
			signed, opened, tunnel := filepath.Join(dir, "signed"), filepath.Join(dir, "opened"), filepath.Join(dir, "tunnel")
			stub := func(name, body string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			stub("ssh", fmt.Sprintf(`case "$*" in
-N*%[1]d:127.0.0.1:%[1]d*) touch %[3]q; exec sleep 20;;
*"mcpscope status --json") %[5]s;;
*"broker login %[6]s --no-browser --json") echo '{"auth_url":"https://login.example.com/x","redirect_uri":"http://127.0.0.1:%[1]d/oauth/callback"}';;
*"broker status --json") [ -e %[2]q ] && s=authenticated || s=sign_in_required
  echo "{\"reachable\":true,\"servers\":[{\"id\":\"%[4]s\",\"oauth_status\":\"$s\"}]}";;
*) echo "unexpected: $*" >&2; exit 9;;
esac
`, port, signed, tunnel, tc.id, tc.status, tc.word))
			for _, name := range []string{"open", "xdg-open"} {
				stub(name, fmt.Sprintf("[ \"$1\" = https://login.example.com/x ] && touch %q %q\n", signed, opened))
			}
			t.Setenv("PATH", dir+":/usr/bin:/bin")
			go func() { // the other end of the tunnel, and without a browser also the person who uses the link
				for i := 0; i < 100; i++ {
					if _, err := os.Stat(tunnel); err == nil {
						if fwd, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
							time.Sleep(300 * time.Millisecond)
							if tc.noBrowser {
								_ = os.WriteFile(signed, nil, 0o600)
							}
							time.Sleep(3 * time.Second)
							_ = fwd.Close()
						}
						return
					}
					time.Sleep(50 * time.Millisecond)
				}
			}()
			login := func(host, server string) (string, error) {
				return capture(t, func() error { return loginOverSSH(host, server, tc.noBrowser, tc.asJSON, 50*time.Millisecond) })
			}
			out, err := login("box", tc.server)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			var got oauth.LoginStartResult
			if tc.asJSON { // one object and nothing else, for the program that shows the link
				if err := json.Unmarshal([]byte(out), &got); err != nil || got.AuthURL != "https://login.example.com/x" || got.BrowserOpened {
					t.Errorf("%v: %s", err, out)
				}
			} else if !strings.Contains(out, "https://login.example.com/x") || !strings.HasSuffix(out, "box is signed in to notion\n") {
				t.Errorf("printed:\n%s", out)
			}
			if _, err := os.Stat(opened); (err == nil) == tc.noBrowser {
				t.Errorf("opened the browser: %v", err == nil)
			}
			if _, err := login("box", tc.server); err == nil || !strings.Contains(err.Error(), "already signed in") {
				t.Errorf("a second sign-in: %v", err)
			}
			for _, bad := range [][2]string{{"-oProxyCommand=x", "notion"}, {"box", "a;b"}, {"box", "stripe"}} {
				if _, err := login(bad[0], bad[1]); err == nil {
					t.Errorf("%v was accepted", bad)
				}
			}
		})
	}
}

// The service passes on what a server or the network said. A person needs the cause and what helps.
func TestSignInThatCannotStart(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	var reason string
	fakeService(t, home, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": reason})
	})
	for _, tc := range []struct{ reason, want string }{
		{"oauth discovery failed for https://linear.example.com/mcp?api_key=private-value: dial tcp: lookup linear.example.com on 1.1.1.1:53: no such host",
			"linear.example.com was not found. Check the address https://linear.example.com/mcp, or your network"},
		{"oauth discovery failed for https://linear.example.com/mcp: HTTP 404 from https://linear.example.com/.well-known/oauth-protected-resource",
			"linear does not say where to sign in (HTTP 404). Check the address https://linear.example.com/mcp. If it uses an API key, save one with: mcpscope vault set-header linear <header> --value-stdin"},
		// The client of the service cuts a reply of this length.
		{"dynamic client registration for linear-team: HTTP 500: " + strings.Repeat(`{"error":"süß"}`, 60),
			"linear has a problem of its own (HTTP 500). Try again later"},
	} {
		reason = tc.reason
		_, err := captureRun(t, "login", "linear")
		if err == nil || err.Error() != tc.want {
			t.Errorf("got %v\nwant %s", err, tc.want)
		}
		out, err := captureRun(t, "login", "linear", "--json")
		if err == nil || err.Error() != tc.want || strings.Contains(out, "private-value") {
			t.Errorf("with --json: %v\n%s", err, out)
		}
		if raw := decode[map[string]string](t, out); raw["server"] != "linear-team" || !strings.HasPrefix(raw["error"], tc.reason[:30]) {
			t.Errorf("the raw text is gone: %s", out)
		}
	}
}

func TestReplyOfTheService(t *testing.T) {
	for _, tc := range []struct{ err, want string }{
		{`daemon POST /api/v1/reload returned HTTP 500: {"success":false,"error":"a \"quoted\" reason"}`, `a "quoted" reason`},
		{`daemon POST /api/v1/reload returned HTTP 500: {"error":"cut in the mid`, "cut in the mid..."},
		{`daemon POST /api/v1/reload returned HTTP 500: {"error":"cut in an escape \u00`, "cut in an escape..."},
		{`daemon POST /api/v1/reload returned HTTP 500: {"error":"cut after a backslash \`, "cut after a backslash..."},
		{`daemon GET /api/v1/activity returned HTTP 404: 404 page not found`, ""},
		{`linear said: {"error":"no reply of the service"}`, ""},
	} {
		if got := answered(errors.New(tc.err)); got != tc.want {
			t.Errorf("%s\ngot  %q\nwant %q", tc.err, got, tc.want)
		}
	}
}

func TestBrokerStatusExplainsTheLastError(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	servers := []broker.ServerStatus{
		{ID: "linear-team", Name: "linear-team", Enabled: true, OAuthStatus: "authenticated", URL: "https://linear.example.com/mcp?api_key=private-value",
			LastError: `Post "https://linear.example.com/mcp?api_key=private-value": dial tcp: lookup linear.example.com: no such host`},
		{ID: "notion", Name: "notion", Enabled: true, OAuthStatus: "authenticated", Connected: true, ToolCount: 3, LastError: "context canceled"}, // harmless
	}
	fakeService(t, home, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"servers": servers}})
	})
	out := succeeds(t, "broker status", "linear  signed in  0 tools  linear.example.com was not found\n", "notion  signed in  3 tools\n")
	if strings.Contains(out, "private-value") {
		t.Errorf("a key is on the screen:\n%s", out)
	}
	if out := succeeds(t, "broker status --json", "no such host"); strings.Contains(out, "private-value") {
		t.Errorf("a key is in the output:\n%s", out)
	}
}

// ssh can wait for the person who started the login, and says so. They must read it before it gives up, and
// it must not start to wait again.
func TestLoginOverSSHShowsWhatSSHWaitsFor(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	seen := filepath.Join(dir, "seen")
	const words = "To allow this login, visit https://login.example.com/a/123"
	script := fmt.Sprintf(`#!/bin/sh
echo %q >&2
for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do [ -e %q ] && break; sleep 0.2; done
exit 255
`, words, seen)
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	screen, stderr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer screen.Close()
	patience, was := sshPatience, os.Stderr
	sshPatience, os.Stderr = 100*time.Millisecond, stderr
	defer func() { sshPatience, os.Stderr = patience, was }()
	printed := make(chan string, 1)
	go func() {
		line := make([]byte, len(words)+1)
		_, _ = io.ReadFull(screen, line)
		_ = os.WriteFile(seen, nil, 0o600)
		rest, _ := io.ReadAll(screen)
		printed <- string(line) + string(rest)
	}()
	_, err = captureRun(t, "login", "linear", "--ssh", "box")
	_ = stderr.Close()
	if err == nil || err.Error() != "ssh could not connect to box. Try it with: ssh box" {
		t.Errorf("the error repeats it, or says something else: %v", err)
	}
	if _, late := os.Stat(seen); late != nil {
		t.Error("the words came after ssh gave up")
	}
	if got := <-printed; got != words+"\n" {
		t.Errorf("printed %q", got)
	}
}

func TestLoginOverSSHNamesTheCause(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	for _, tc := range []struct{ ssh, want string }{
		{"echo 'ssh: connect to host box port 22: Connection refused' >&2; exit 255",
			"ssh could not connect to box: ssh: connect to host box port 22: Connection refused\nTry it with: ssh box"},
		{"echo 'sh: mcpscope: command not found' >&2; exit 127", "box has no mcpscope command. Install MCPScope there first"},
		{"echo Welcome >&2; echo 'mcpscope: there is no manifest. Create one with: mcpscope init' >&2; exit 1",
			"box says: there is no manifest. Create one with: mcpscope init"},
		{"echo Killed >&2; exit 137", "mcpscope failed on box: Killed"},
		{"exit 1", "mcpscope failed on box: exit status 1"},
		{"echo Welcome", "the answer of box is not from mcpscope. Look what its shell prints with: ssh box true"},
		{`echo '{"reachable":false}'`, "the MCPScope service on box is not running. See there how to start it with: mcpscope service status"},
	} {
		if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\n"+tc.ssh+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := captureRun(t, "login", "linear", "--ssh", "box"); err == nil || err.Error() != tc.want {
			t.Errorf("%s\ngot  %v\nwant %s", tc.ssh, err, tc.want)
		}
	}
}

func TestInvalidSSHArgumentsAreUsageErrors(t *testing.T) {
	for _, tc := range [][2]string{{"-invalid", "notion"}, {"example", "bad name"}} {
		if err := loginOverSSH(tc[0], tc[1], true, false, 0); err == nil || exitCode(err) != 2 {
			t.Errorf("invalid arguments: %v", err)
		}
	}
}
