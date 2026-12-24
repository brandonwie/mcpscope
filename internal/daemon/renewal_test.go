package daemon

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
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

// An update of the app restarts the service, also while a token server works.
func TestRestartDuringARenewal(t *testing.T) {
	r := startRenewal(t, false)
	time.AfterFunc(100*time.Millisecond, r.answer)
	d, _ := restart(t, r.d, time.Hour, time.Hour)
	if got := asAgent(t, d, "notion", "tools/list", "{}"); !strings.Contains(got, `"search"`) {
		t.Fatalf("the sign-in is lost: %s", got)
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
