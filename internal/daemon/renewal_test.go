package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

// renewal is an agent that uses notion while the access token has expired. The token server has the
// request for a new one, and answers when the test says so.
type renewal struct {
	d      *Daemon
	client *broker.Client
	url    string        // the address of notion
	answer func()        // lets the token server answer, now and from then on
	giveUp func()        // ends the request of the agent
	done   chan struct{} // closes with the end of that request
}

func startRenewal(t *testing.T, refuse bool) renewal {
	t.Helper()
	asked, ready := make(chan struct{}, 8), make(chan struct{})
	r := renewal{answer: sync.OnceFunc(func() { close(ready) }), done: make(chan struct{})}
	var used atomic.Int32
	tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		// As many services do, this one accepts a refresh token only once, and replaces it at once.
		n := used.Load()
		good := !refuse && req.FormValue("refresh_token") == fmt.Sprint("refresh-", n) && used.CompareAndSwap(n, n+1)
		asked <- struct{}{}
		<-ready
		if !good {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":"access-%[1]d","refresh_token":"refresh-%[1]d","token_type":"Bearer","expires_in":3600}`, n+1)
	}))
	t.Cleanup(func() { r.answer(); tokens.Close() })
	r.url, _, _ = scriptedServer(t, answers{})
	r.d, r.client = startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(r.url)}))
	noErr(t, r.d.oauth.Store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: r.url, AccessToken: "access-0", RefreshToken: "refresh-0", ClientID: "fake", TokenEndpoint: tokens.URL, ExpiresAt: time.Now().Add(-time.Hour)}))
	noErr(t, r.client.Reload(context.Background()))
	ctx, giveUp := context.WithCancel(context.Background())
	t.Cleanup(giveUp)
	r.giveUp = giveUp
	go func() {
		defer close(r.done)
		_, _ = agentAsks(ctx, r.d, "notion", "tools/list", "{}")
	}()
	<-asked
	return r
}

// lockVault takes the lock of the vault like a command that hangs while it has it.
func lockVault(t *testing.T, d *Daemon) (release func()) {
	t.Helper()
	other, err := os.OpenFile(filepath.Join(manifest.VaultDir(d.opts.StateDir), "vault.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	noErr(t, err)
	release = func() { other.Close() }
	t.Cleanup(release)
	noErr(t, syscall.Flock(int(other.Fd()), syscall.LOCK_EX))
	return release
}

// inVault returns the access token of notion that is in the file.
func inVault(t *testing.T, r renewal) string {
	t.Helper()
	store, err := oauth.NewStore(r.d.opts.StateDir)
	noErr(t, err)
	rec, _ := store.Get("notion", r.url)
	return rec.AccessToken
}

// The answer of a token server must reach the vault, whatever happens meanwhile, because the old
// tokens are gone. But it must not replace what a person did meanwhile.
func TestChangesDuringARenewal(t *testing.T) {
	signOut := func(r renewal) error { return r.client.LogoutServer(context.Background(), "notion") }
	signInAgain := func(r renewal) error { // what the end of a sign-in in the browser does
		err := r.d.oauth.Store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: r.url, AccessToken: "another", RefreshToken: "another-refresh", ExpiresAt: time.Now().Add(time.Hour)})
		r.d.oauth.OnAuthReady("notion")
		return err
	}
	for name, tc := range map[string]struct {
		act    func(renewal) error
		refuse bool
		want   string // the access token in the vault at the end
	}{
		"the agent gives up": {func(r renewal) error {
			r.giveUp()
			time.Sleep(50 * time.Millisecond) // the service notices that the agent is gone
			return nil
		}, false, "access-1"},
		"sign-out":    {signOut, false, ""},
		"new sign-in": {signInAgain, false, "another"},
		"new sign-in, and the old one is refused": {signInAgain, true, "another"},
	} {
		t.Run(name, func(t *testing.T) {
			r := startRenewal(t, tc.refuse)
			noErr(t, tc.act(r))
			r.answer()
			<-r.done
			waitFor(t, "the right account in the vault", func() bool {
				rec, _ := r.d.oauth.Store.Get("notion", r.url)
				return rec.AccessToken == tc.want
			})
			if raw, _ := os.ReadFile(refusedPath(r.d.opts.StateDir)); strings.Contains(string(raw), "notion") {
				t.Errorf("the refusal of the old sign-in counts for the new one: %s", raw)
			}
		})
	}
}

// An update of the app restarts the service, also while a token server works, or while a command that
// needs a moment has the lock of the vault.
func TestRestartDuringARenewal(t *testing.T) {
	for name, locked := range map[string]bool{"free vault": false, "locked vault": true} {
		t.Run(name, func(t *testing.T) {
			r := startRenewal(t, false)
			release := func() {}
			if locked {
				release = lockVault(t, r.d)
			}
			time.AfterFunc(100*time.Millisecond, func() {
				r.answer()
				<-r.done // by then, the service had its first try to save
				release()
			})
			d, _ := restart(t, r.d, time.Hour, time.Hour)
			if got := asAgent(t, d, "notion", "tools/list", "{}"); !strings.Contains(got, `"search"`) {
				t.Fatalf("the sign-in is lost: %s", got)
			}
		})
	}
}

// Another command can hang while it has the lock of the vault. Nobody waits for it, and a person
// learns that the new sign-in is not saved.
func TestRenewalWithoutTheVault(t *testing.T) {
	r := startRenewal(t, false)
	r.d.proxy.saver.notice = time.Millisecond
	release := lockVault(t, r.d)
	r.answer()
	<-r.done
	for n := range 2 { // the saver starts anew for the next renewal
		if got := asAgent(t, r.d, "notion", "tools/list", "{}"); !strings.Contains(got, `"search"`) {
			t.Fatalf("the agent got %s", got)
		}
		if !serverStatus(t, r.client, "notion").Authenticated {
			t.Error("the status calls notion signed out")
		}
		var row broker.ActivityEvent
		saved := func(ok bool) func() bool {
			return func() bool {
				row = lastActivity(t, r.client)
				return row.Method == "sign-in/save" && (row.Error == "") == ok
			}
		}
		waitFor(t, "the row about the sign-in", saved(false))
		if want := "The service could not save the new sign-in of notion yet: another mcpscope command uses the key store. " +
			"If the service stops before that works, sign in again with: mcpscope login notion"; row.Server != "notion" || row.StatusCode != 500 || row.Reason != want {
			t.Errorf("the row is %+v", row)
		}
		if got := inVault(t, r); got != fmt.Sprint("access-", n) {
			t.Errorf("the vault has %s in spite of its lock", got)
		}
		release()
		waitFor(t, "the row about the end of that", saved(true))
		if got := inVault(t, r); got != fmt.Sprint("access-", n+1) {
			t.Errorf("the vault has %s", got)
		}
		if n == 0 {
			rec, _ := r.d.oauth.Store.Get("notion", r.url)
			rec.ExpiresAt = time.Now().Add(-time.Hour)
			noErr(t, r.d.oauth.Store.Put(rec))
			release = lockVault(t, r.d)
		}
	}
}

// A damaged key store does not get better by itself. So the row about it says what a person can do, and that the
// sign-in is lost when the service stops before that.
func TestRenewalWithADamagedVault(t *testing.T) {
	r := startRenewal(t, false)
	r.d.proxy.saver.notice = time.Millisecond
	words := hurtVault(t, r.d)
	r.answer()
	<-r.done
	var row broker.ActivityEvent
	waitFor(t, "the row about the sign-in", func() bool {
		row = lastActivity(t, r.client)
		return row.Method == "sign-in/save"
	})
	if want := "The service could not save the new sign-in of notion yet: " + words + ". " +
		"If the service stops before that works, sign in again with: mcpscope login notion"; row.Server != "notion" || row.StatusCode != 500 || row.Reason != want {
		t.Errorf("the row is %+v\nwant %s", row, want)
	}
	if got := asAgent(t, r.d, "notion", "tools/list", "{}"); !strings.Contains(got, `"search"`) {
		t.Errorf("an agent got %s", got)
	}
}

// A look at the status waits behind a sign-out, which waits for the lock of the vault. That must end
// before `mcpscope status` gives up and calls the service dead.
func TestSignOutWithoutTheVault(t *testing.T) {
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer("https://notion.invalid/mcp")}))
	signInto(t, d, client, "notion", "https://notion.invalid/mcp")
	lockVault(t, d)
	signedOut := make(chan error, 1)
	go func() { signedOut <- client.LogoutServer(context.Background(), "notion") }()
	time.Sleep(100 * time.Millisecond) // by then, the sign-out waits
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := client.ListServers(ctx); err != nil {
		t.Errorf("the status: %v", err)
	}
	if err := <-signedOut; err == nil || !strings.Contains(err.Error(), "another mcpscope command uses the key store") {
		t.Errorf("the sign-out says %v", err)
	}
	if !serverStatus(t, client, "notion").Authenticated {
		t.Error("notion is signed out")
	}
}

// The service ends although somebody keeps the lock of the vault. Its log says what is lost, because
// nobody can look at the activity any more.
func TestEndWithoutTheVault(t *testing.T) {
	log, err := os.Create(filepath.Join(t.TempDir(), "service.log"))
	noErr(t, err)
	stderr := os.Stderr
	os.Stderr = log
	t.Cleanup(func() { os.Stderr = stderr; log.Close() })
	r := startRenewal(t, false)
	lockVault(t, r.d)
	answered := time.Now()
	r.answer()
	<-r.done
	started := time.Now()
	noErr(t, r.d.Shutdown(context.Background()))
	if waited := time.Since(started); waited > 30*time.Second {
		t.Errorf("the service ended after %s", waited)
	}
	r.d.actMu.Lock()
	defer r.d.actMu.Unlock()
	if row := r.d.activity[len(r.d.activity)-1]; row.Method == "sign-in/save" && row.Timestamp.Sub(answered) < 10*time.Second {
		t.Errorf("most commands need the vault for a moment only, and this row came after %s: %+v", row.Timestamp.Sub(answered), row)
	}
	raw, err := os.ReadFile(log.Name())
	noErr(t, err)
	if !strings.Contains(string(raw), "mcpscope login notion") {
		t.Errorf("the log says %q", raw)
	}
}

// A token server that never answers must not hold up the end of the service for long.
func TestRenewalEndsWithTheService(t *testing.T) {
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(nil))
	ctx, done, err := d.renewal(50 * time.Millisecond)
	noErr(t, err)
	var ended atomic.Bool
	go func() {
		<-ctx.Done()
		ended.Store(true)
		done()
	}()
	started := time.Now()
	noErr(t, d.Shutdown(context.Background()))
	if waited := time.Since(started); !ended.Load() || waited > 10*time.Second {
		t.Errorf("the renewal is over: %v, after %s", ended.Load(), waited)
	}
	if _, _, err := d.renewal(time.Second); err == nil {
		t.Error("a renewal starts after the end of the service")
	}
}

// Many calls can leave with an access token right before another request renews it. On a server
// that ends the older access token at each renewal, each of those calls gets HTTP 401. None of
// them may start another renewal when the vault already holds a newer token.
func TestOneRenewalServesAllInFlightCalls(t *testing.T) {
	var current, renewals atomic.Int64
	current.Store(1)
	tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("refresh_token") != fmt.Sprint("refresh-", current.Load()) {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		n := current.Add(1)
		renewals.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":"access-%d","refresh_token":"refresh-%d","token_type":"Bearer","expires_in":3600}`, n, n)
	}))
	defer tokens.Close()

	const inFlight = 6
	arrived := make(chan struct{}, inFlight)
	release := make(chan struct{})
	var holdCalls atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req rpcRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if req.Method == "tools/call" && holdCalls.Load() && r.Header.Get("Authorization") == "Bearer access-1" {
			arrived <- struct{}{}
			<-release
		}
		if r.Header.Get("Authorization") != fmt.Sprint("Bearer access-", current.Load()) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"tools":[{"name":"search"}],"content":[]}}`, req.ID)
	}))
	defer up.Close()

	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"github": remoteServer(up.URL)}))
	noErr(t, d.oauth.Store.Put(oauth.TokenRecord{
		ServerID: "github", UpstreamURL: up.URL, AccessToken: "access-1", RefreshToken: "refresh-1",
		ClientID: "fake", TokenEndpoint: tokens.URL, ExpiresAt: time.Now().Add(time.Hour),
	}))
	noErr(t, client.Reload(context.Background()))
	waitFor(t, "initial tools", func() bool {
		return strings.Contains(asAgent(t, d, "github", "tools/list", "{}"), `"search"`)
	})

	// Hold six calls in flight with access-1, then have one request renew to access-2.
	holdCalls.Store(true)
	results := make(chan string, inFlight)
	for range inFlight {
		go func() {
			got, err := agentAsks(context.Background(), d, "github", "tools/call", `{"name":"search"}`)
			if err != nil {
				results <- err.Error()
				return
			}
			results <- got
		}()
	}
	for range inFlight {
		<-arrived
	}

	// Expire access-1 in the store so one new call renews access-1 -> access-2, revoking access-1.
	noErr(t, d.oauth.Store.Put(oauth.TokenRecord{
		ServerID: "github", UpstreamURL: up.URL, AccessToken: "access-1", RefreshToken: "refresh-1",
		ClientID: "fake", TokenEndpoint: tokens.URL, ExpiresAt: time.Now().Add(-time.Minute),
	}))
	holdCalls.Store(false)
	if got := asAgent(t, d, "github", "tools/call", `{"name":"search"}`); strings.Contains(got, `"error"`) {
		t.Fatalf("triggering renewal failed: %s", got)
	}
	if renewals.Load() != 1 {
		t.Fatalf("expected 1 renewal before releasing held calls, got %d", renewals.Load())
	}

	// Release all six held calls: each gets HTTP 401 for access-1 and must reuse access-2.
	close(release)
	for range inFlight {
		if got := <-results; strings.Contains(got, `"error"`) || !strings.Contains(got, `"content"`) {
			t.Errorf("in-flight call failed after renewal: %s", got)
		}
	}
	if n := renewals.Load(); n != 1 {
		t.Errorf("server got %d renewals, want 1", n)
	}
	if s := serverStatus(t, client, "github"); s.LastError != "" {
		t.Errorf("status kept an error after clean renewal: %+v", s)
	}
}
