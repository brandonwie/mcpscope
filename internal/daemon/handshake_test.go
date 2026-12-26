package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// One handshake that hangs must not hold up other agents for the 5-minute timeout of tools/call,
// and a caller that cancels while waiting for the handshake must stop at once.
func TestSlowHandshakeDoesNotBlockOtherAgents(t *testing.T) {
	var (
		inits atomic.Int32
		hang  atomic.Bool
	)
	hung := make(chan struct{}, 1)
	end := make(chan struct{})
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
		if req.Method == "initialize" {
			inits.Add(1)
			if hang.CompareAndSwap(true, false) {
				hung <- struct{}{}
				select {
				case <-r.Context().Done():
				case <-end:
				}
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"tools":[{"name":"search"}],"content":[{"type":"text","text":"ok"}]}}`, req.ID)
	}))
	defer func() { close(end); up.Close() }()

	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(up.URL)}))
	d.proxy.retries.mu.Lock()
	d.proxy.retries.limit = 400 * time.Millisecond
	d.proxy.retries.mu.Unlock()
	signInto(t, d, client, "notion", up.URL)
	if got := asAgent(t, d, "notion", "tools/list", "{}"); !strings.Contains(got, `"search"`) {
		t.Fatalf("initial tools: %s", got)
	}
	waitFor(t, "initial connection", func() bool { return serverStatus(t, client, "notion").Connected })

	// Drop the session (as after a server restart), then let a tools/call trigger a hung handshake.
	d.mu.RLock()
	st := d.states["notion"]
	srv := st.srv
	d.mu.RUnlock()
	d.changeServer("notion", st, func() { st.connected = false })
	hang.Store(true)

	firstDone := make(chan string, 1)
	go func() {
		got, err := agentAsks(context.Background(), d, "notion", "tools/call", `{"name":"search"}`)
		if err != nil {
			firstDone <- err.Error()
			return
		}
		firstDone <- got
	}()
	<-hung

	// A second caller waiting for the handshake lock must stop immediately when its context ends.
	cancelCtx, cancel := context.WithCancel(context.Background())
	waitDone := make(chan error, 1)
	go func() {
		u := upstream{key: scope{server: "notion"}, srv: srv, st: st, g: grant{ctx: st.ctx}}
		waitDone <- d.ensureUpstreamSession(cancelCtx, u)
	}()
	time.Sleep(40 * time.Millisecond)
	cancel()
	select {
	case err := <-waitDone:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("waiting caller got %v, want context.Canceled", err)
		}
	case <-time.After(250 * time.Millisecond):
		t.Fatal("waiting caller stayed stuck behind handshake lock after cancel")
	}

	// Agent 3 calls while Agent 1's handshake times out at checkTime (400ms), then connects cleanly.
	ctx3, cancel3 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel3()
	got, err := agentAsks(ctx3, d, "notion", "tools/call", `{"name":"search"}`)
	if err != nil || !strings.Contains(got, `"ok"`) {
		t.Fatalf("second agent could not get through after hung handshake: %s %v (inits=%d)", got, err, inits.Load())
	}
	<-firstDone
}

// A server may answer notifications/initialized with HTTP 200 and an open event stream. Reading
// that body to EOF would stall the handshake until its timeout expires.
func TestOpenStreamAnswerToInitializedDoesNotHang(t *testing.T) {
	end := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req rpcRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.ID) == 0 {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-end:
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"tools":[{"name":"search"}]}}`, req.ID)
	}))
	defer func() { close(end); up.Close() }()

	d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"sentry": remoteServer(up.URL)}))
	d.proxy.retries.mu.Lock()
	d.proxy.retries.limit = 10 * time.Second
	d.proxy.retries.mu.Unlock()
	signIn(t, d, "sentry", up.URL)
	client := start(t, d)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got, err := agentAsks(ctx, d, "sentry", "tools/list", "{}")
	if err != nil || !strings.Contains(got, `"search"`) {
		t.Fatalf("server with open notification stream stalled handshake: %s %v", got, err)
	}
	if s := serverStatus(t, client, "sentry"); !s.Connected || s.LastError != "" {
		t.Errorf("status after open notification stream: %+v", s)
	}
}
