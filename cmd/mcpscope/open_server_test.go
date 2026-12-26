package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// deepwikiIs is what the service says about that server. An account that is there also works.
func deepwikiIs(account string) broker.ServerStatus {
	return broker.ServerStatus{ID: "deepwiki", Name: "deepwiki", URL: "https://deepwiki.example.com/mcp", Enabled: true, OAuthStatus: account, AccountStatus: account, Authenticated: account != "sign_in_required"}
}

// silentDeepwiki is the state of a server that did not answer the service so far.
func silentDeepwiki() broker.ServerStatus {
	st := deepwikiIs("sign_in_required")
	st.SignInUnknown = true
	return st
}

// asksDeepwiki is the state of a server that the service still asks whether it needs a sign-in.
func asksDeepwiki() broker.ServerStatus {
	st := silentDeepwiki()
	st.Connecting = true
	return st
}

func pausedDeepwiki(account string) broker.ServerStatus {
	st := deepwikiIs(account)
	st.Enabled, st.OAuthStatus = false, "disabled"
	return st
}

// setPatience is how long the commands wait for the answer of a new server, until the end of the test.
func setPatience(t *testing.T, limit time.Duration) {
	t.Helper()
	was := answerPatience
	t.Cleanup(func() { answerPatience = was })
	answerPatience = limit
}

// Only the service knows whether a server needs a sign-in, and it has to ask the server first.
func TestAddAServerThatNeedsNoSignIn(t *testing.T) {
	const (
		added  = "Added deepwiki. It is off in every repository.\n"
		open   = added + "It needs no sign-in.\nTurn it on in a repository with: mcpscope on deepwiki\n"
		closed = added + "Sign in with: mcpscope login deepwiki\nThen turn it on in a repository with: mcpscope on deepwiki\n"
	)
	another := deepwikiIs("none")
	another.URL = "https://another.example.com/mcp"
	for name, tc := range map[string]struct {
		says     []broker.ServerStatus
		patience time.Duration
		want     string
	}{
		"needs no sign-in":  {[]broker.ServerStatus{asksDeepwiki(), asksDeepwiki(), deepwikiIs("none")}, 20 * time.Second, open},
		"needs a sign-in":   {[]broker.ServerStatus{asksDeepwiki(), deepwikiIs("sign_in_required")}, 20 * time.Second, closed},
		"does not answer":   {[]broker.ServerStatus{asksDeepwiki()}, 50 * time.Millisecond, closed},
		"is new to nobody":  {nil, 20 * time.Second, closed}, // the service did not read the settings again
		"is paused already": {[]broker.ServerStatus{pausedDeepwiki("sign_in_required")}, 20 * time.Second, closed},
		"is another one":    {[]broker.ServerStatus{another}, 20 * time.Second, closed}, // the service uses other settings
	} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t)
			saveFixture(t, home)
			setPatience(t, tc.patience)
			fakeService(t, home, (&serviceState{deepwiki: tc.says}).ServeHTTP)
			if out := succeeds(t, "add deepwiki https://deepwiki.example.com/mcp"); out != tc.want {
				t.Errorf("printed:\n%s\nwant:\n%s", out, tc.want)
			}
		})
	}
}

// openServerFixture has deepwiki in the settings, on in web-app, and a service that says these things
// about it.
func openServerFixture(t *testing.T) *serviceState {
	t.Helper()
	home := testHome(t)
	path := saveFixture(t, home)
	m := readManifest(t, path)
	m.Servers["deepwiki"] = manifest.ServerConfig{Transport: "http", URL: "https://deepwiki.example.com/mcp"}
	m.Repos["web-app"].Servers["deepwiki"] = manifest.ServerToggle{Enabled: true}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	setPatience(t, 20*time.Second)
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	return service
}

func TestAccountOfAServerThatNeedsNoSignIn(t *testing.T) {
	const signedOut = "Signed out of deepwiki. "
	silentInAPause := pausedDeepwiki("sign_in_required")
	silentInAPause.SignInUnknown = true
	service := openServerFixture(t)
	setPatience(t, 50*time.Millisecond) // only a server that does not answer uses it up
	for name, tc := range map[string]struct {
		line string
		says []broker.ServerStatus
		want string
	}{
		"sign in":                    {"login deepwiki", []broker.ServerStatus{deepwikiIs("none")}, "deepwiki needs no sign-in. Agents can use it already.\n"},
		"sign in during a pause":     {"login deepwiki", []broker.ServerStatus{pausedDeepwiki("none")}, "deepwiki needs no sign-in. It is paused everywhere. Allow it again with: mcpscope resume deepwiki\n"},
		"sign in, for a program":     {"login deepwiki --json", []broker.ServerStatus{deepwikiIs("none")}, `{"server":"deepwiki","sign_in":"not_needed"}`},
		"sign out":                   {"logout deepwiki", []broker.ServerStatus{deepwikiIs("none")}, "deepwiki has no sign-in here.\n"},
		"sign out during a pause":    {"logout deepwiki", []broker.ServerStatus{pausedDeepwiki("none")}, "deepwiki has no sign-in here.\n"},
		"sign out, for a program":    {"logout deepwiki --json", []broker.ServerStatus{deepwikiIs("none")}, `{"logged_out":false,"server":"deepwiki"}`},
		"sign out of an account":     {"logout deepwiki", []broker.ServerStatus{deepwikiIs("authenticated"), deepwikiIs("none")}, signedOut + "It also works without a sign-in, so agents can still use it.\n"},
		"sign out, and nobody is in": {"logout deepwiki", []broker.ServerStatus{deepwikiIs("authenticated"), deepwikiIs("sign_in_required")}, signedOut + "No agent can use it until you sign in again with: mcpscope login deepwiki\n"},
		// Nobody knows yet whether these also work without a sign-in, so nobody promises that they do not.
		"sign out, and it takes long":      {"logout deepwiki", []broker.ServerStatus{deepwikiIs("authenticated"), asksDeepwiki()}, signedOut + mayBeOpen},
		"sign out, and it does not answer": {"logout deepwiki", []broker.ServerStatus{deepwikiIs("authenticated"), silentDeepwiki()}, signedOut + mayBeOpen},
		"sign out of a paused account":     {"logout deepwiki", []broker.ServerStatus{pausedDeepwiki("authenticated"), silentInAPause}, signedOut + "It is still paused. After that it may also work without a sign-in, and MCPScope will ask it.\n"},
	} {
		t.Run(name, func(t *testing.T) {
			service.deepwiki = tc.says
			out := succeeds(t, tc.line)
			if strings.HasPrefix(tc.want, "{") {
				out = strings.Join(strings.Fields(out), "")
			}
			if out != tc.want {
				t.Errorf("printed %q, want %q", out, tc.want)
			}
		})
	}
	service.deepwiki = []broker.ServerStatus{deepwikiIs("none")}
	succeeds(t, "broker status", "deepwiki  needs no sign-in  0 tools")
}

// mayBeOpen tells how to keep agents away from a server that nobody knows.
const mayBeOpen = "It may also work without a sign-in, and MCPScope will ask it. To keep agents away from it: mcpscope pause deepwiki\n"

// The service asks a server after the sign-out, and only that server knows how long its answer takes.
func TestSignOutWaitsForTheAnswer(t *testing.T) {
	service := openServerFixture(t)
	service.deepwiki = []broker.ServerStatus{deepwikiIs("authenticated"), asksDeepwiki(), asksDeepwiki(), deepwikiIs("none")}
	succeeds(t, "logout deepwiki", "It also works without a sign-in, so agents can still use it.\n")
}

// Agents can use a server that needs no sign-in only where it is on. In a read-only repository they do
// not use MCPScope.
func TestSignInAtAnOpenServerThatIsOnNowhere(t *testing.T) {
	const turnOn = "deepwiki needs no sign-in. Turn it on in a repository with: mcpscope on deepwiki\n"
	service := openServerFixture(t)
	for name, change := range map[string]func(*manifest.RepoConfig){
		"off":          func(r *manifest.RepoConfig) { r.Servers["deepwiki"] = manifest.ServerToggle{} },
		"not in there": func(r *manifest.RepoConfig) { delete(r.Servers, "deepwiki") },
		"only readable": func(r *manifest.RepoConfig) {
			r.Servers["deepwiki"], r.Vendors = manifest.ServerToggle{Enabled: true}, nil
		},
	} {
		m := readManifest(t, manifest.DefaultManifestPath())
		repo := m.Repos["web-app"]
		change(&repo)
		m.Repos["web-app"] = repo
		if err := manifest.Save(manifest.DefaultManifestPath(), m); err != nil {
			t.Fatal(err)
		}
		service.deepwiki = []broker.ServerStatus{deepwikiIs("none")}
		if out := succeeds(t, "login deepwiki"); out != turnOn {
			t.Errorf("%s: printed %q", name, out)
		}
		service.deepwiki = []broker.ServerStatus{deepwikiIs("authenticated"), deepwikiIs("none")}
		if out := succeeds(t, "logout deepwiki"); out != "Signed out of deepwiki. It also works without a sign-in.\n" {
			t.Errorf("%s: printed %q", name, out)
		}
	}
	service.deepwiki = []broker.ServerStatus{pausedDeepwiki("none")}
	succeeds(t, "login deepwiki", "deepwiki needs no sign-in. It is paused everywhere. Allow it again with: mcpscope resume deepwiki\n")
}

// A server can let everybody see its tools and refuse a call. Then nobody says that agents can use it, and
// somebody who wants to sign in hears what helps.
func TestSignInAtAServerThatRefusedACall(t *testing.T) {
	service := openServerFixture(t)
	service.deepwiki = []broker.ServerStatus{deepwikiIs("none")}
	service.refused = &failure.RefusedCall{Method: "tools/call", Tool: "private", HTTPStatus: 401}
	want := "deepwiki shows its tools to everybody, but it refused the tool `private` (HTTP 401). " +
		"If this tool needs an API key, save one with: mcpscope vault set-header deepwiki <header> --value-stdin\n"
	if out := succeeds(t, "login deepwiki"); out != want {
		t.Errorf("printed %q, want %q", out, want)
	}
	if out := succeeds(t, "login deepwiki --json"); strings.Join(strings.Fields(out), "") != `{"refused_call":{"http_status":401,"method":"tools/call","offers_sign_in":false,"tool":"private"},"server":"deepwiki","sign_in":"not_needed"}` {
		t.Errorf("printed %s", out)
	}
}

// A person can turn a server on right after they added it. Then the answer of the server decides what
// is still missing. Nobody waits for anything else.
func TestOnWaitsForTheAnswerOfANewServer(t *testing.T) {
	const (
		signIn = "Agents cannot use it until you sign in: mcpscope login deepwiki\n"
		silent = "It did not answer yet, so agents cannot use it. If it needs a sign-in: mcpscope login deepwiki\n"
		inUse  = "has it with the next message."
	)
	service := openServerFixture(t)
	succeeds(t, "on deepwiki --repo web-app") // from now on a switch is live
	warmsUp := deepwikiIs("authenticated")
	warmsUp.Connecting = true
	for name, tc := range map[string]struct {
		says     []broker.ServerStatus
		patience time.Duration
		want     string
	}{
		"needs no sign-in":          {[]broker.ServerStatus{asksDeepwiki(), asksDeepwiki(), deepwikiIs("none")}, 20 * time.Second, inUse},
		"needs a sign-in":           {[]broker.ServerStatus{asksDeepwiki(), asksDeepwiki(), deepwikiIs("sign_in_required")}, 20 * time.Second, signIn},
		"takes long":                {[]broker.ServerStatus{asksDeepwiki()}, 50 * time.Millisecond, silent},
		"does not answer":           {[]broker.ServerStatus{silentDeepwiki()}, 20 * time.Second, silent},
		"has an account":            {[]broker.ServerStatus{warmsUp, deepwikiIs("sign_in_required")}, 20 * time.Second, inUse},
		"is unknown to the service": {nil, 20 * time.Second, inUse},
	} {
		service.deepwiki = tc.says
		setPatience(t, tc.patience)
		if out := succeeds(t, "on deepwiki --repo web-app"); !strings.Contains(out, tc.want) {
			t.Errorf("%s: printed %q, want %q", name, out, tc.want)
		}
	}
}

// The whole way with the real service, from the address of a server to its tools.
func TestServerThatNeedsNoSignInFromTheStart(t *testing.T) {
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch {
		case r.URL.Path != "/mcp" || r.Method != http.MethodPost:
			http.NotFound(w, r)
		case req.Method == "initialize":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}}`, req.ID)
		case req.Method == "tools/list":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"ask"},{"name":"read"}]}}`, req.ID)
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	defer remote.Close()
	home := testHome(t)
	path := saveFixture(t, home)
	m := readManifest(t, path)
	m.Servers = map[string]manifest.ServerConfig{} // so that the service asks nobody else
	for slug, repo := range m.Repos {
		repo.Servers = nil
		m.Repos[slug] = repo
	}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	setPatience(t, 20*time.Second)
	realService(t, home)
	succeeds(t, "add deepwiki "+remote.URL+"/mcp", "It needs no sign-in.\n")
	succeeds(t, "on deepwiki --repo web-app", "Turned deepwiki on in web-app. It applies to new agent sessions.\n")
	succeeds(t, "login deepwiki", "deepwiki needs no sign-in. Agents can use it already.\n")
	succeeds(t, "broker status", "deepwiki  needs no sign-in  2 tools\n")
	succeeds(t, "status", "on  deepwiki  remote  2 tools\n")
	succeeds(t, "pause deepwiki")
	if row := decode[struct {
		Catalog []struct {
			Account string `json:"account_status"`
			Status  string `json:"oauth_status"`
		}
	}](t, succeeds(t, "status --json")).Catalog[0]; row.Account != "none" || row.Status != "disabled" {
		t.Errorf("during a pause: %+v", row)
	}
	succeeds(t, "login deepwiki", "deepwiki needs no sign-in. It is paused everywhere. Allow it again with: mcpscope resume deepwiki\n")
	succeeds(t, "resume deepwiki")
	succeeds(t, "logout deepwiki", "deepwiki has no sign-in here.\n")
	succeeds(t, "verify web-app deepwiki")
}

// The other computer knows where its agents have the server.
func TestLoginOverSSHAtAServerThatNeedsNoSignIn(t *testing.T) {
	const call = `,"refused_call":{"method":"tools/call","tool":"private","http_status":401,"offers_sign_in":false}`
	dir := t.TempDir()
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	for name, tc := range map[string]struct{ usage, refused, want string }{
		"on":         {`"killed":false,"used_by":["web-app"]`, "", "deepwiki needs no sign-in. Agents on box can use it already.\n"},
		"on nowhere": {`"killed":false,"used_by":[]`, "", "deepwiki needs no sign-in. Turn it on in a repository on box with: mcpscope on deepwiki\n"},
		"paused":     {`"killed":true,"used_by":["web-app"]`, "", "deepwiki needs no sign-in. It is paused everywhere. Allow it again on box with: mcpscope resume deepwiki\n"},
		"refused a call": {`"killed":false,"used_by":["web-app"]`, call, "deepwiki shows its tools to everybody, but it refused the tool `private` (HTTP 401). " +
			"If this tool needs an API key, save one on box with: mcpscope vault set-header deepwiki <header> --value-stdin\n"},
	} {
		if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(`#!/bin/sh
case "$*" in
*"mcpscope status --json") echo '{"catalog":[{"name":"deepwiki","broker_id":"deepwiki",`+tc.usage+`}]}';;
*"broker status --json") echo '{"reachable":true,"servers":[{"id":"deepwiki","oauth_status":"none"}]}';;
*"broker login deepwiki --no-browser --json") echo '{"server":"deepwiki","sign_in":"not_needed"`+tc.refused+`}';;
*) echo "unexpected: $*" >&2; exit 9;;
esac
`), 0o755); err != nil {
			t.Fatal(err)
		}
		if out := succeeds(t, "login deepwiki --ssh box"); out != tc.want {
			t.Errorf("%s: printed %q, want %q", name, out, tc.want)
		}
		if out := succeeds(t, "login deepwiki --ssh box --json"); strings.Join(strings.Fields(out), "") != `{"server":"deepwiki","sign_in":"not_needed"`+tc.refused+`}` {
			t.Errorf("%s: printed %q", name, out)
		}
	}
}
