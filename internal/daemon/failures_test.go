package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/stdio"
)

// answers is what a remote server does with a request, by method, or by "tools/call" and the name of a
// tool. A test changes it while the server runs. The key "" stands for every other method.
type answers map[string]func(w http.ResponseWriter, id json.RawMessage)

func rpcAnswer(format string, args ...any) func(http.ResponseWriter, json.RawMessage) {
	return func(w http.ResponseWriter, id json.RawMessage) {
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,%s}`, id, fmt.Sprintf(format, args...))
	}
}

func httpAnswer(status int) func(http.ResponseWriter, json.RawMessage) {
	return func(w http.ResponseWriter, _ json.RawMessage) { http.Error(w, "no", status) }
}

// dropped ends the connection without an answer.
func dropped(http.ResponseWriter, json.RawMessage) { panic(http.ErrAbortHandler) }

const (
	twoTools = `"result":{"tools":[{"name":"search","annotations":{"readOnlyHint":true}},{"name":"write"}]}`
	refuses  = `"error":{"code":-32000,"message":"not ready"}`
)

// wantsSignIn puts a server behind a sign-in or a key.
func wantsSignIn(server http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" && r.Header.Get("X-Api-Key") == "" {
			http.Error(w, "sign in first", http.StatusUnauthorized)
			return
		}
		server.ServeHTTP(w, r)
	})
}

func (a answers) reply(w http.ResponseWriter, req rpcRequest) {
	var params struct{ Name string }
	_ = json.Unmarshal(req.Params, &params)
	answer, ok := a[req.Method+" "+params.Name]
	if !ok {
		answer, ok = a[req.Method]
	}
	if !ok {
		answer = a[""]
	}
	switch {
	case answer != nil:
		answer(w, req.ID)
	case req.Method == "initialize":
		rpcAnswer(`"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}`)(w, req.ID)
	case len(req.ID) == 0:
		w.WriteHeader(http.StatusAccepted)
	default:
		rpcAnswer(twoTools)(w, req.ID)
	}
}

// scriptedServer counts only the requests with a sign-in or a key.
func scriptedServer(t *testing.T, first answers) (url string, now *atomic.Pointer[answers], requests *atomic.Int32) {
	t.Helper()
	now, requests = new(atomic.Pointer[answers]), new(atomic.Int32)
	now.Store(&first)
	srv := httptest.NewServer(wantsSignIn(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		requests.Add(1)
		var req rpcRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		now.Load().reply(w, req)
	})))
	t.Cleanup(srv.Close)
	return srv.URL, now, requests
}

// webApp is a manifest with one repository in which these servers are on.
func webApp(servers map[string]manifest.ServerConfig) *manifest.Manifest {
	on := map[string]manifest.ServerToggle{}
	for name := range servers {
		on[name] = manifest.ServerToggle{Enabled: true}
	}
	return &manifest.Manifest{Servers: servers, Repos: map[string]manifest.RepoConfig{
		"web-app": {Path: "/tmp/web-app", Vendors: []string{"claude"}, Servers: on},
	}}
}

func keyServer(url string) manifest.ServerConfig {
	return manifest.ServerConfig{Transport: "http", URL: url, AuthTier: "vaulted_header", Headers: map[string]string{"X-Api-Key": sentryRef}}
}

func signInto(t *testing.T, d *Daemon, client *broker.Client, id, url string) {
	t.Helper()
	noErr(t, d.oauth.Store.Put(oauth.TokenRecord{ServerID: id, UpstreamURL: url, AccessToken: "fake", ExpiresAt: time.Now().Add(time.Hour)}))
	noErr(t, client.Reload(context.Background()))
}

// asAgent sends one request past the cache, as an agent in web-app, and returns the answer.
func asAgent(t *testing.T, d *Daemon, server, method, params string) string {
	t.Helper()
	answer, err := agentAsks(context.Background(), d, server, method, params)
	noErr(t, err)
	return answer
}

// agentAsks is asAgent for an agent that stops waiting when ctx ends.
func agentAsks(ctx context.Context, d *Daemon, server, method, params string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.ListenURL()+"/mcp/r/web-app/s/"+server, strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":%s}`, method, params)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+d.ownToken())
	req.Header.Set("X-MCPScope-Cache", "bypass")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return string(body), err
}

// giveUpAfter sends one request as an agent that waits only so long, and gets no answer.
func giveUpAfter(t *testing.T, d *Daemon, patience time.Duration, server, method string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	if answer, err := agentAsks(ctx, d, server, method, `{"name":"write"}`); err == nil {
		t.Fatalf("the agent got an answer: %s", answer)
	}
}

// changeWebApp changes the repository in the manifest and tells the daemon, as a command does.
func changeWebApp(d *Daemon, client *broker.Client, change func(*manifest.RepoConfig)) error {
	m, err := manifest.Load(d.opts.ManifestPath)
	if err != nil {
		return err
	}
	repo := m.Repos["web-app"]
	change(&repo)
	m.Repos["web-app"] = repo
	return errors.Join(manifest.Save(d.opts.ManifestPath, m), client.Reload(context.Background()))
}

func turnOffNotion(d *Daemon, client *broker.Client) error {
	return changeWebApp(d, client, func(repo *manifest.RepoConfig) { repo.Servers["notion"] = manifest.ServerToggle{} })
}

func lastActivity(t *testing.T, client *broker.Client) broker.ActivityEvent {
	t.Helper()
	list, err := client.Activity(context.Background())
	noErr(t, err)
	if len(list) == 0 {
		t.Fatal("no activity")
	}
	return list[len(list)-1]
}

// S1: a server that refuses its list of tools gives agents nothing, whatever it had before.
func TestRefusedToolListLeavesNoTools(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url)}))
	signInto(t, d, client, "notion", url)
	asAgent(t, d, "notion", "tools/list", "{}")
	if s := serverStatus(t, client, "notion"); s.ToolCount != 2 || s.ReadOnlyToolCount != 1 {
		t.Fatalf("a server that works: %+v", s)
	}
	log := readEvents(t, d)
	log.next("hello")
	now.Store(&answers{"tools/list": rpcAnswer(refuses)})
	asAgent(t, d, "notion", "tools/list", "{}")
	if got, s := log.catchUp(client), serverStatus(t, client, "notion"); got != "servers" || s.ToolCount != 0 || s.ReadOnlyToolCount != 0 || !strings.Contains(s.LastError, "not ready") {
		t.Fatalf("a refused list: %q %+v", got, s)
	}
	now.Store(&answers{})
	asAgent(t, d, "notion", "tools/list", "{}")
	if s := serverStatus(t, client, "notion"); s.ToolCount != 2 || s.LastError != "" {
		t.Fatalf("a server that works again: %+v", s)
	}
}

// S2: an agent that gives up says nothing about the server.
func TestCancelledRequestKeepsTheLastError(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{"tools/call": httpAnswer(http.StatusBadGateway)})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url)}))
	signInto(t, d, client, "notion", url)
	asAgent(t, d, "notion", "tools/list", "{}")
	const search = `{"name":"search","arguments":{}}`
	giveUp := func() {
		t.Helper()
		waiting, end := make(chan struct{}), make(chan struct{})
		defer close(end)
		now.Store(&answers{"tools/call": func(http.ResponseWriter, json.RawMessage) { close(waiting); <-end }})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { <-waiting; cancel() }()
		if _, err := agentAsks(ctx, d, "notion", "tools/call", search); err == nil {
			t.Fatal("the request ended before the agent gave up")
		}
		waitFor(t, "the cancelled request in the activity", func() bool {
			return strings.HasSuffix(lastActivity(t, client).Error, "context canceled")
		})
	}
	giveUp()
	if s := serverStatus(t, client, "notion"); s.LastError != "" || !s.Connected || len(planned(d)) != 0 {
		t.Fatalf("a cancelled request counts as a failure: %+v, plans %v", s, planned(d))
	}
	now.Store(&answers{"tools/call": httpAnswer(http.StatusBadGateway)})
	asAgent(t, d, "notion", "tools/call", search)
	giveUp()
	if s := serverStatus(t, client, "notion"); !strings.Contains(s.LastError, "HTTP 502") {
		t.Fatalf("a cancelled request hides the real failure: %+v", s)
	}
}

// Most agents have less patience than the service. So a server that hangs causes no error in the
// service, and nobody could see that it does not work.
func TestHangingServerIsNoticed(t *testing.T) {
	for _, method := range []string{"initialize", "tools/list", "tools/call"} {
		t.Run(method, func(t *testing.T) {
			end := make(chan struct{})
			defer close(end)
			url, _, _ := scriptedServer(t, answers{"initialize": func(http.ResponseWriter, json.RawMessage) { <-end }})
			d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url)}))
			signInto(t, d, client, "notion", url)
			setPauses(d, 20*time.Millisecond, time.Hour)
			d.proxy.retries.mu.Lock()
			d.proxy.retries.limit = 50 * time.Millisecond
			d.proxy.retries.mu.Unlock()
			if method == "initialize" { // it always gets an answer, see quiet.go
				asAgent(t, d, "notion", method, "{}")
			} else {
				giveUpAfter(t, d, 100*time.Millisecond, "notion", method)
			}
			waitFor(t, "the reason in the status", func() bool {
				return serverStatus(t, client, "notion").LastError == "context deadline exceeded"
			})
		})
	}
}

// The service ends a local command that does not answer at its start. By then the agent is often
// gone, and no request waits for the reason.
func TestSilentLocalServerIsNoticed(t *testing.T) {
	root := filepath.Join(t.TempDir(), "web-app")
	noErr(t, os.Mkdir(root, 0o755))
	m := webApp(map[string]manifest.ServerConfig{"figma": {Transport: "stdio", Command: "sh", StdioMode: "daemon_managed", AllowDaemonStdio: true,
		Args: []string{"-c", `i=0; while [ ! -e over ] && [ "$i" -lt 100 ]; do i=$((i+1)); sleep 0.05; done; exit 5`}}})
	repo := m.Repos["web-app"]
	repo.Path = root
	m.Repos["web-app"] = repo
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	log := readEvents(t, d)
	log.next("hello")
	giveUpAfter(t, d, 100*time.Millisecond, "figma", "tools/list")
	if s := serverStatus(t, client, "figma"); s.LastError != "" {
		t.Fatalf("an agent that gives up says nothing about the server: %+v", s)
	}
	noErr(t, os.WriteFile(filepath.Join(root, "over"), nil, 0o600))
	if ev := log.next("change"); strings.Join(ev.Topics, ",") != "servers" {
		t.Fatalf("topics %v", ev.Topics)
	}
	if s := serverStatus(t, client, "figma"); s.LastError != "the command ended at once (exit status 5)" {
		t.Fatalf("after the end of the command: %+v", s)
	}
}

// A check only asks for the list of tools, so it says nothing about a request of another kind that
// the server refused.
func TestCheckClearsOnlyWhatItTests(t *testing.T) {
	session := func(w http.ResponseWriter, id json.RawMessage) {
		w.Header().Set("Mcp-Session-Id", "one")
		rpcAnswer(`"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}`)(w, id)
	}
	url, now, _ := scriptedServer(t, answers{"initialize": session})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url)}))
	setPauses(d, time.Hour, time.Hour)
	signInto(t, d, client, "notion", url)
	asAgent(t, d, "notion", "tools/list", "{}")
	lastError := func() string { return serverStatus(t, client, "notion").LastError }
	for _, tc := range []struct {
		method string
		answer func(http.ResponseWriter, json.RawMessage)
		clears bool
	}{
		{"tools/call", httpAnswer(http.StatusBadGateway), false},
		{"tools/call", httpAnswer(http.StatusNotFound), false}, // the service first takes it for the end of the session
		{"tools/call", rpcAnswer(refuses), false},
		{"tools/call", func(w http.ResponseWriter, _ json.RawMessage) { fmt.Fprint(w, "<html>") }, false},
		{"resources/read", httpAnswer(http.StatusInternalServerError), false},
		{"tools/call", dropped, true}, // the way to the server is the same for every request
		{"tools/list", httpAnswer(http.StatusBadGateway), true},
		{"tools/list", rpcAnswer(refuses), true},
	} {
		now.Store(&answers{"initialize": session, tc.method: tc.answer})
		asAgent(t, d, "notion", tc.method, `{"name":"write"}`)
		failed := lastError()
		if failed == "" {
			t.Fatalf("%s: no failure", tc.method)
		}
		if tc.clears {
			now.Store(&answers{"initialize": session})
		}
		d.mu.RLock()
		st := d.states["notion"]
		d.mu.RUnlock()
		st.mu.Lock()
		st.connected = false // so the check begins with a new session
		st.mu.Unlock()
		d.warm("notion")
		if cleared := lastError() == ""; cleared != tc.clears {
			t.Errorf("%s: a check turned %q into %q", tc.method, failed, lastError())
		}
		if len(planned(d)) != 0 {
			t.Errorf("%s: the service goes on with its checks after %q", tc.method, failed)
		}
		now.Store(&answers{"initialize": session})
		asAgent(t, d, "notion", tc.method, `{"name":"write"}`)
		if s := serverStatus(t, client, "notion"); s.LastError != "" || !s.Connected {
			t.Errorf("%s: after a good request: %+v", tc.method, s)
		}
	}
}

// S3 and D9: the server accepts initialize and fails right after it.
func TestFailureAfterInitializeIsKept(t *testing.T) {
	newSignIn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"access_token":"fake-2","refresh_token":"fake-3","token_type":"Bearer","expires_in":3600}`)
	}))
	defer newSignIn.Close()
	for name, tc := range map[string]struct {
		answer  func(http.ResponseWriter, json.RawMessage)
		key     bool
		refresh string
		topics  string
		want    string
	}{
		"dropped connection":                {dropped, false, "", "servers", "EOF"},
		"refused sign-in":                   {httpAnswer(http.StatusUnauthorized), false, "", "auth,servers", "oauth sign-in required"},
		"refused sign-in, also the new one": {httpAnswer(http.StatusUnauthorized), false, newSignIn.URL, "auth,servers", "upstream rejected OAuth token"},
		"refused key":                       {httpAnswer(http.StatusUnauthorized), true, "", "servers", "upstream notion rejected vaulted header (HTTP 401)"},
	} {
		t.Run(name, func(t *testing.T) {
			url, now, _ := scriptedServer(t, answers{"notifications/initialized": tc.answer})
			srv := remoteServer(url)
			if tc.key {
				srv = keyServer(url)
			}
			d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": srv}))
			if tc.key {
				noErr(t, d.oauth.Store.PutHeader(sentryRef, url, "fake"))
			} else {
				noErr(t, d.oauth.Store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: url, AccessToken: "fake", ExpiresAt: time.Now().Add(time.Hour), RefreshToken: "fake", ClientID: "fake", TokenEndpoint: tc.refresh}))
			}
			noErr(t, client.Reload(context.Background()))
			log := readEvents(t, d)
			log.next("hello")
			asAgent(t, d, "notion", "tools/list", "{}")
			if got, s := log.catchUp(client), serverStatus(t, client, "notion"); got != tc.topics || s.LastError != tc.want || s.Connected {
				t.Fatalf("%q %+v", got, s)
			}
			now.Store(&answers{})
			asAgent(t, d, "notion", "tools/list", "{}")
			if s := serverStatus(t, client, "notion"); s.LastError != "" || !s.Connected {
				t.Fatalf("after a good request: %+v", s)
			}
		})
	}
}

// S3 and D8: a local server that cannot run. Its process is gone when somebody asks for the status.
func TestLocalServerThatCannotRunIsAFailure(t *testing.T) {
	const script = `
test -e works || exit 3
i=0
while [ "$i" -lt 20 ] && read -r line; do
  i=$((i+1))
  id=${line#*\"id\":}
  id=${id%%,*}
  case "$line" in
    *notifications/initialized*) continue;;
    *initialize*) result='{}';;
    *) result='{"tools":[{"name":"query"}]}';;
  esac
  printf '{"jsonrpc":"2.0","id":%s,"result":%s}\n' "$id" "$result"
done
`
	root := filepath.Join(t.TempDir(), "web-app")
	noErr(t, os.Mkdir(root, 0o755))
	local := func(command string, args ...string) manifest.ServerConfig {
		return manifest.ServerConfig{Transport: "stdio", Command: command, Args: args, StdioMode: "daemon_managed", AllowDaemonStdio: true}
	}
	m := webApp(map[string]manifest.ServerConfig{
		"figma":          local("/opt/no-such-program"),
		"playwright":     local("no-such-program"),
		"postgres-local": local("sh", "-c", script),
		"github":         local("sh", "-c", "echo 'no licence' >&2; exit 4"),
	})
	repo := m.Repos["web-app"]
	repo.Path = root
	m.Repos["web-app"] = repo
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	log := readEvents(t, d)
	log.next("hello")
	for server, tc := range map[string]struct{ want, help string }{
		"figma":          {"fork/exec /opt/no-such-program: no such file or directory", "Install what is missing"},
		"playwright":     {`exec: "no-such-program": executable file not found in $PATH`, "Install it. If it is installed, restart the service"},
		"postgres-local": {"the command ended at once (exit status 3)", "Try the command in a terminal"},
		"github":         {"the command ended at once (exit status 4)", "Read its messages in " + stdio.LogFile(d.opts.StateDir, "github")},
	} {
		want := tc.want
		if answer := asAgent(t, d, server, "tools/list", "{}"); !strings.Contains(answer, ". "+tc.help+`"`) {
			t.Errorf("%s: the answer does not say %q: %s", server, tc.help, answer)
		}
		if a := lastActivity(t, client); a.Server != server || a.Method != "tools/list" || a.Error != want {
			t.Errorf("%s: activity %+v, want the error %q", server, a, want)
		}
		waitFor(t, "the end of the process", func() bool {
			d.mu.RLock()
			defer d.mu.RUnlock()
			return len(d.bridges) == 0
		})
		if got, s := log.catchUp(client), serverStatus(t, client, server); got != "servers" || s.LastError != want || s.Connected {
			t.Errorf("%s: %q %+v, want the error %q", server, got, s, want)
		}
	}
	noErr(t, os.WriteFile(filepath.Join(root, "works"), nil, 0o600))
	asAgent(t, d, "postgres-local", "tools/list", "{}")
	if s := serverStatus(t, client, "postgres-local"); s.LastError != "" || !s.Connected || s.ToolCount != 1 {
		t.Fatalf("after a good request: %+v", s)
	}
}

// S4: the address of a server can hold its key, and it must not push the reason out of the text.
func TestErrorsDoNotShowTheAddress(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	url := closed.URL + "/FAKE-PATH?k=FAKE-KEY&" + strings.Repeat("x", 1500)
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url)}))
	signInto(t, d, client, "notion", url)
	for _, method := range []string{"tools/list", "tools/call", "resources/read"} {
		answer := asAgent(t, d, "notion", method, `{"name":"search"}`)
		act, last := lastActivity(t, client).Error, serverStatus(t, client, "notion").LastError
		for where, text := range map[string]string{"answer": answer, "activity": act, "status": last} {
			if strings.Contains(text, "FAKE") || !strings.Contains(text, "refused") {
				t.Errorf("%s of %s: %.300s", where, method, text)
			}
		}
	}
}

// D4: a server repeats the key that it got. Some keys look like one, also with a colour for a
// terminal. The others are safe because the service knows what it sent.
func TestErrorsDoNotShowKeys(t *testing.T) {
	const looksLikeOne, key = "ghp_" + "0123456789abcdefghijABCDEFGHIJ012345", "swordfish-in-the-blue-lagoon"
	t.Setenv("MCPSCOPE_TEST_KEY", key)
	withHeaders := func(headers map[string]string) manifest.ServerConfig {
		return manifest.ServerConfig{Transport: "http", AuthTier: "vaulted_header", Headers: headers}
	}
	for name, tc := range map[string]struct {
		srv   manifest.ServerConfig // without the address
		query string
		saved string // the token of the sign-in, or the value of the header in the vault
		says  string // what the server calls the key
	}{
		"a key that looks like one":  {remoteServer(""), "", "fake", `\u001b[31m` + looksLikeOne},
		"the token of a sign-in":     {remoteServer(""), "", key, key},
		"a header":                   {withHeaders(map[string]string{"X-Api-Key": sentryRef}), "", key, key},
		"a header with a first word": {withHeaders(map[string]string{"Authorization": sentryRef}), "", "Bearer " + key, key},
		"a variable":                 {withHeaders(map[string]string{"X-Api-Key": sentryRef, "X-Team": "${MCPSCOPE_TEST_KEY}"}), "", "fake", key},
		"the address":                {remoteServer(""), "?k=" + key, "fake", key},
		"the address, decoded":       {remoteServer(""), "?k=blue%20lagoon%2Fkey", "fake", "blue lagoon/key"},
	} {
		t.Run(name, func(t *testing.T) {
			url, _, _ := scriptedServer(t, answers{"tools/list": rpcAnswer(`"error":{"code":-32000,"message":"the key %s has no access"}`, tc.says)})
			srv := tc.srv
			srv.URL = url + "/mcp" + tc.query
			d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": srv}))
			if srv.Headers == nil {
				noErr(t, d.oauth.Store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: srv.URL, AccessToken: tc.saved}))
			} else {
				noErr(t, d.oauth.Store.PutHeader(sentryRef, srv.URL, tc.saved))
			}
			noErr(t, client.Reload(context.Background()))
			log := readEvents(t, d)
			log.next("hello")
			answer := asAgent(t, d, "notion", "tools/list", "{}")
			const want = "the key [REDACTED] has no access"
			if !strings.Contains(tc.says, looksLikeOne) && !strings.Contains(answer, `"`+want+`"`) {
				t.Errorf("the agent got %s", answer)
			}
			event, act := log.next("activity").Activity, lastActivity(t, client)
			for where, got := range map[string]string{"event": event.Error, "activity": act.Error, "status": serverStatus(t, client, "notion").LastError} {
				if got != "upstream RPC error -32000: "+want {
					t.Errorf("%s: %q", where, got)
				}
			}
			if reason := `notion answered "` + want + `"`; event.Reason != reason || act.Reason != reason {
				t.Errorf("the reason: %q, %q", event.Reason, act.Reason)
			}
		})
	}
}

// The token server gets a key of its own.
func TestErrorsDoNotShowRefreshTokens(t *testing.T) {
	const key = "swordfish-in-the-blue-lagoon"
	tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nobody knows "+r.FormValue("refresh_token"), http.StatusBadRequest)
	}))
	defer tokens.Close()
	url, _, _ := scriptedServer(t, answers{})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url)}))
	noErr(t, d.oauth.Store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: url, AccessToken: "fake", RefreshToken: key, ClientID: "fake", TokenEndpoint: tokens.URL, ExpiresAt: time.Now().Add(-time.Hour)}))
	noErr(t, client.Reload(context.Background()))
	asAgent(t, d, "notion", "tools/list", "{}")
	const want = "refresh token failed (oauth sign-in required): token endpoint HTTP 400: nobody knows [REDACTED]"
	if act, last := lastActivity(t, client).Error, serverStatus(t, client, "notion").LastError; act != want || last != want {
		t.Errorf("activity %q, status %q", act, last)
	}
}

// An agent writes these texts, and `mcpscope activity` prints them in a terminal.
func TestActivityHasNoControlCharacters(t *testing.T) {
	url, _, _ := scriptedServer(t, answers{})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url)}))
	signInto(t, d, client, "notion", url)
	asAgent(t, d, "notion", "tools/call", `{"name":"write\u001b[2J"}`)
	if act := lastActivity(t, client); act.Tool != "write [2J" {
		t.Errorf("the tool %q", act.Tool)
	}
	asAgent(t, d, "notion", "tools/\u202etsil", "{}")
	if act := lastActivity(t, client); act.Method != "tools/ tsil" {
		t.Errorf("the method %q", act.Method)
	}
}
