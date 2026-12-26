package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

// A passing failure on the news stream (a token server unreachable right after wake, or HTTP 429
// or 408) must not stop the service from listening for good. A refused sign-in still stops it.
func TestListenerSurvivesTransientAuthAndBusyStatuses(t *testing.T) {
	type mode int
	const (
		transientRefresh mode = iota
		busy429
		timeout408
		refusedRefresh
	)
	for name, tc := range map[string]mode{
		"unreachable token server": transientRefresh,
		"HTTP 429 on stream":       busy429,
		"HTTP 408 on stream":       timeout408,
		"refused refresh stops":    refusedRefresh,
	} {
		t.Run(name, func(t *testing.T) {
			var (
				tokenCalls  atomic.Int32
				streamCalls atomic.Int32
				tokenUp     atomic.Bool
				streamCode  atomic.Int32
			)
			tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := tokenCalls.Add(1)
				if tc == refusedRefresh {
					http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
					return
				}
				if !tokenUp.Load() {
					panic(http.ErrAbortHandler)
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"access_token":"access-%d","refresh_token":"refresh-%d","token_type":"Bearer","expires_in":3600}`, n+1, n+1)
			}))
			defer tokens.Close()

			var (
				mu      sync.Mutex
				streams = map[chan string]bool{}
			)
			cutStreams := func() {
				mu.Lock()
				defer mu.Unlock()
				for ch := range streams {
					close(ch)
					delete(streams, ch)
				}
			}
			sendNews := func() int {
				mu.Lock()
				defer mu.Unlock()
				for ch := range streams {
					ch <- `{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}`
				}
				return len(streams)
			}
			openStreams := func() int {
				mu.Lock()
				defer mu.Unlock()
				return len(streams)
			}

			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					streamCalls.Add(1)
					if code := streamCode.Swap(0); code != 0 {
						w.WriteHeader(int(code))
						return
					}
					w.Header().Set("Content-Type", "text/event-stream")
					w.WriteHeader(http.StatusOK)
					w.(http.Flusher).Flush()
					ch := make(chan string, 4)
					mu.Lock()
					streams[ch] = true
					mu.Unlock()
					defer func() {
						mu.Lock()
						delete(streams, ch)
						mu.Unlock()
					}()
					for {
						select {
						case msg, ok := <-ch:
							if !ok {
								return
							}
							fmt.Fprintf(w, "data: %s\n\n", msg)
							w.(http.Flusher).Flush()
						case <-r.Context().Done():
							return
						}
					}
				}
				var req rpcRequest
				_ = json.NewDecoder(r.Body).Decode(&req)
				if len(req.ID) == 0 {
					w.WriteHeader(http.StatusAccepted)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{"listChanged":true}},"tools":[{"name":"search"}]}}`, req.ID)
			}))
			defer func() { cutStreams(); up.Close() }()

			d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(up.URL)}))
			d.proxy.streamPause = 20 * time.Millisecond
			noErr(t, d.oauth.Store.Put(oauth.TokenRecord{
				ServerID: "notion", UpstreamURL: up.URL, AccessToken: "access-1", RefreshToken: "refresh-1",
				ClientID: "fake", TokenEndpoint: tokens.URL, ExpiresAt: time.Now().Add(time.Hour),
			}))
			start(t, d)
			agent := openChat(t, d, "web-app", "notion")
			waitFor(t, "initial stream", func() bool { return openStreams() == 1 })
			if got := agent.tools(); got != "search" {
				t.Fatalf("initial tools: %q", got)
			}

			switch tc {
			case transientRefresh, refusedRefresh:
				// Expire the access token so reconnect hits the token server while it fails.
				noErr(t, d.oauth.Store.Put(oauth.TokenRecord{
					ServerID: "notion", UpstreamURL: up.URL, AccessToken: "access-1", RefreshToken: "refresh-1",
					ClientID: "fake", TokenEndpoint: tokens.URL, ExpiresAt: time.Now().Add(-time.Minute),
				}))
				cutStreams()
				waitFor(t, "token server tried", func() bool { return tokenCalls.Load() >= 1 })
				if tc == refusedRefresh {
					// After an invalid_grant refusal, the listener must stop instead of looping.
					time.Sleep(150 * time.Millisecond)
					if n := tokenCalls.Load(); n != 1 {
						t.Errorf("listener kept retrying after SignInRefused: %d token calls", n)
					}
					if openStreams() != 0 {
						t.Error("listener still open after SignInRefused")
					}
					return
				}
				tokenUp.Store(true)
			case busy429:
				streamCode.Store(http.StatusTooManyRequests)
				cutStreams()
			case timeout408:
				streamCode.Store(http.StatusRequestTimeout)
				cutStreams()
			}

			waitFor(t, "listener reconnect", func() bool { return openStreams() == 1 })
			before := agent.told.Load()
			if n := sendNews(); n == 0 {
				t.Fatal("no open stream to deliver news")
			}
			waitFor(t, "agent receives tools/list_changed", func() bool { return agent.told.Load() > before })
		})
	}
}
