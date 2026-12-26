package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

func TestStandaloneDaemonProxyCacheKillSwitchAndWriteBarrier(t *testing.T) {
	var listCalls, readCalls, writeCalls atomic.Int32

	// Mock upstream Streamable HTTP MCP server returning SSE for tools/list and JSON for tools/call
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer valid-tok-1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "up-sess-1")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "mock-notion", "version": "1"}},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			listCalls.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":%v,\"result\":{\"tools\":[{\"name\":\"notion-search\",\"annotations\":{\"readOnlyHint\":true}},{\"name\":\"notion-create-page\",\"annotations\":{\"readOnlyHint\":false}}]}}\n\n", req.ID)
		case "tools/call":
			w.Header().Set("Content-Type", "application/json")
			if req.Params.Name == "notion-search" {
				n := readCalls.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{"content": []map[string]any{{"type": "text", "text": "hit"}, {"type": "text", "text": n}}},
				})
				return
			}
			writeCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"content": []map[string]any{{"type": "text", "text": "created"}}},
			})
		}
	}))
	defer upstream.Close()

	// Use short /tmp path for UDS (<104 bytes on macOS)
	stateDir, err := os.MkdirTemp("/tmp", "mcpscope-d-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(stateDir)
	mPath := filepath.Join(stateDir, "manifest.json")
	t.Setenv("MCPSCOPE_STATE_DIR", stateDir)
	sockPath := manifest.SocketPath(stateDir)

	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		Broker:        manifest.BrokerConfig{BaseURL: "http://127.0.0.1:0", SocketPath: manifest.DefaultBroker().SocketPath},
		Cache:         manifest.CacheConfig{Tier1TTLSec: 300, Tier2ReadOnly: true, Tier2TTLSec: 60},
		Servers: map[string]manifest.ServerConfig{
			"notion": {Transport: "http", URL: upstream.URL, BrokerID: "notion", AuthTier: "broker"},
		},
		Repos: map[string]manifest.RepoConfig{},
	}
	if err := manifest.Save(mPath, m); err != nil {
		t.Fatal(err)
	}

	d, err := New(Options{ManifestPath: mPath, StateDir: stateDir, ListenAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Shutdown(context.Background()) }()

	if d.SocketPath() != sockPath {
		t.Fatalf("unexpected socket %s", d.SocketPath())
	}
	endpoint := d.ListenURL() + "/mcp/s/notion"

	// 1. Before sign-in: MUST return HTTP 200 OK with 0 tools (zero 401 OAuth storm!)
	unauthProbe := broker.ProbeEndpointMCP(context.Background(), endpoint, d.ownToken())
	if unauthProbe.Error != "" || unauthProbe.HTTPStatus != 200 || unauthProbe.UpstreamToolCount != 0 {
		t.Fatalf("expected clean 0-tool unauth probe, got %+v", unauthProbe)
	}
	if unauthProbe.ServerInfoName != "notion (MCPScope)" || unauthProbe.InstanceHeader == "" {
		t.Fatalf("expected mcpscope fingerprint, got %+v", unauthProbe)
	}

	// 2. Store encrypted token -> warm tools -> verify Tier 1 cache MISS -> HIT
	if err := d.oauth.Store.Put(oauth.TokenRecord{
		ServerID: "notion", UpstreamURL: upstream.URL, AccessToken: "valid-tok-1", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	listTools := func() string {
		resp, err := postMCP(endpoint, d.ownToken(), strings.NewReader(`{"jsonrpc":"2.0","id":9,"method":"tools/list"}`))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.Header.Get("X-MCPScope-Cache")
	}
	if first, second := listTools(), listTools(); first != "MISS" || second != "HIT" {
		t.Errorf("expected tools/list to be a Tier 1 MISS and then a HIT, got %q and %q", first, second)
	}
	if listCalls.Load() != 1 {
		t.Errorf("expected 1 upstream tools/list call (2nd cached), got %d", listCalls.Load())
	}
	// A probe must reach the server although the cache could answer.
	probe := broker.ProbeEndpointMCP(context.Background(), endpoint, d.ownToken())
	if probe.UpstreamToolCount != 2 || probe.CacheHeader != "BYPASS" || listCalls.Load() != 2 {
		t.Errorf("expected a probe to get 2 tools from the server, got %+v after %d upstream calls", probe, listCalls.Load())
	}

	// 3. Tier 2 read-only tools/call: 1st MISS, 2nd HIT -> write tools/call triggers Write-Invalidation Barrier -> 3rd MISS!
	callTool := func(toolName string) string {
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 10, "method": "tools/call",
			"params": map[string]any{"name": toolName, "arguments": map[string]any{"q": "abc"}},
		})
		resp, err := postMCP(endpoint, d.ownToken(), bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.Header.Get("X-MCPScope-Cache")
	}

	if st := callTool("notion-search"); st != "MISS" {
		t.Fatalf("expected 1st read-only tools/call MISS, got %q", st)
	}
	if st := callTool("notion-search"); st != "HIT" {
		t.Fatalf("expected 2nd identical read-only tools/call HIT, got %q", st)
	}
	if readCalls.Load() != 1 {
		t.Fatalf("expected upstream readCalls=1, got %d", readCalls.Load())
	}
	// Mutation clears Tier 2 cache!
	if st := callTool("notion-create-page"); st != "BYPASS" {
		t.Fatalf("expected write tools/call BYPASS, got %q", st)
	}
	if st := callTool("notion-search"); st != "MISS" {
		t.Fatalf("expected read-only tools/call MISS after write barrier, got %q", st)
	}
	if readCalls.Load() != 2 || writeCalls.Load() != 1 {
		t.Fatalf("unexpected call counts read=%d write=%d", readCalls.Load(), writeCalls.Load())
	}

	// 4. Instant Kill Switch over UDS immediately cuts tools to 0 & clears cache!
	bc, err := broker.NewClient(manifest.BrokerConfig{BaseURL: d.ListenURL(), SocketPath: sockPath})
	if err != nil || bc.Transport != "unix" {
		t.Fatalf("expected unix client, got err=%v transport=%q", err, bc.Transport)
	}
	if err := bc.DisableServer(context.Background(), "notion"); err != nil {
		t.Fatal(err)
	}
	killedProbe := broker.ProbeEndpointMCP(context.Background(), endpoint, d.ownToken())
	if killedProbe.HTTPStatus != 200 || killedProbe.UpstreamToolCount != 0 {
		t.Fatalf("expected kill switch to drop tools to 0 with HTTP 200, got %+v", killedProbe)
	}
	if err := bc.EnableServer(context.Background(), "notion"); err != nil {
		t.Fatal(err)
	}
	restoredProbe := broker.ProbeEndpointMCP(context.Background(), endpoint, d.ownToken())
	if restoredProbe.UpstreamToolCount != 2 {
		t.Fatalf("expected 2 tools after re-enable, got %+v", restoredProbe)
	}
}

func TestProxyMirrorsUpstreamCapabilitiesAndPreservesRPCErrorCodes(t *testing.T) {
	// Mock upstream that ONLY supports tools (no resources, no prompts, like Atlassian/Slack).
	upstream := httptest.NewServer(wantsSignIn(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "up-sess-tools-only")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{
					"protocolVersion": "2025-11-25",
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "tools-only-srv", "version": "1"},
				},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "prompts/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"error": map[string]any{"code": -32601, "message": "Method not found: prompts/list"},
			})
		}
	})))
	defer upstream.Close()

	stateDir, err := os.MkdirTemp("/tmp", "mcpscope-cap-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(stateDir)
	mPath := filepath.Join(stateDir, "manifest.json")
	sockPath := filepath.Join(stateDir, "c.sock")

	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		Broker:        manifest.BrokerConfig{BaseURL: "http://127.0.0.1:0", SocketPath: sockPath},
		Servers: map[string]manifest.ServerConfig{
			"slack": {Transport: "http", URL: upstream.URL, BrokerID: "slack", AuthTier: "broker"},
		},
		Repos: map[string]manifest.RepoConfig{},
	}
	if err := manifest.Save(mPath, m); err != nil {
		t.Fatal(err)
	}
	d, err := New(Options{ManifestPath: mPath, StateDir: stateDir, ListenAddr: "127.0.0.1:0", SocketPath: sockPath, WorktreeWatchInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Shutdown(context.Background()) }()
	if err := d.oauth.Store.Put(oauth.TokenRecord{
		ServerID: "slack", UpstreamURL: upstream.URL, AccessToken: "tok", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	endpoint := d.ListenURL() + "/mcp/s/slack"

	// 1. initialize MUST mirror tools-only capabilities (no fake resources/prompts!)
	initBody := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	resp, err := postMCP(endpoint, d.ownToken(), bytes.NewReader(initBody))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var initResp struct {
		Result struct {
			Capabilities map[string]any `json:"capabilities"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&initResp); err != nil {
		t.Fatal(err)
	}
	if _, hasTools := initResp.Result.Capabilities["tools"]; !hasTools {
		t.Fatalf("expected tools capability, got %+v", initResp.Result.Capabilities)
	}
	if _, hasPrompts := initResp.Result.Capabilities["prompts"]; hasPrompts {
		t.Fatalf("must not advertise unsupported prompts capability: %+v", initResp.Result.Capabilities)
	}
	if _, hasResources := initResp.Result.Capabilities["resources"]; hasResources {
		t.Fatalf("must not advertise unsupported resources capability: %+v", initResp.Result.Capabilities)
	}

	// 2. Calling prompts/list MUST preserve upstream JSON-RPC error code -32601 (NOT -32002!)
	pBody := []byte(`{"jsonrpc":"2.0","id":2,"method":"prompts/list","params":{}}`)
	pResp, err := postMCP(endpoint, d.ownToken(), bytes.NewReader(pBody))
	if err != nil {
		t.Fatal(err)
	}
	defer pResp.Body.Close()
	var errDoc struct {
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(pResp.Body).Decode(&errDoc); err != nil {
		t.Fatal(err)
	}
	if errDoc.Error.Code != -32601 {
		t.Fatalf("expected preserved -32601 error code, got %+v", errDoc.Error)
	}
}

func postMCP(endpoint, token string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodPost, endpoint, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return http.DefaultClient.Do(req)
}
func TestScopedControlAndStreams(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "scope-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	var last atomic.Int64
	var push atomic.Bool
	sendPush := make(chan struct{}, 1)
	upstream := httptest.NewServer(wantsSignIn(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			if r.Header.Get("Mcp-Session-Id") != "upstream" || r.Header.Get("Authorization") != "Bearer valid" {
				t.Error("unauthenticated upstream GET")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-sendPush:
			}
			fmt.Fprint(w, "data: {\"method\":\"notifications/tools/list_changed\"}\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		var req struct {
			ID     int64
			Method string
		}
		if e := json.NewDecoder(r.Body).Decode(&req); e != nil {
			t.Error(e)
			return
		}
		if req.Method == "notifications/initialized" {
			w.WriteHeader(202)
			return
		}
		if prev := last.Swap(req.ID); prev >= req.ID {
			t.Errorf("non-monotonic upstream ID %d after %d", req.ID, prev)
		}
		if req.Method == "initialize" {
			w.Header().Set("Mcp-Session-Id", "upstream")
			fmt.Fprintf(w, `{"id":%d,"jsonrpc":"2.0","result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{"listChanged":true}}}}`, req.ID)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": heartbeat\n\ndata: {\"id\":-1,\"result\":{\"tools\":[]}}\n\n")
		if push.Swap(false) {
			fmt.Fprint(w, "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\n\n")
		}
		fmt.Fprintf(w, "event: message\ndata: {\"id\":%d,\"result\":{\"tools\":[{\"name\":\"ok\"}]}}\n\ndata: {\"id\":-2,\"result\":{}}\n\n", req.ID)
		w.(http.Flusher).Flush()
		<-r.Context().Done() // The proxy must return on the matching event before EOF.
	})))
	defer upstream.Close()
	opts := Options{ManifestPath: filepath.Join(dir, "manifest.json"), StateDir: dir, ListenAddr: "127.0.0.1:0", WorktreeWatchInterval: -1}
	m := &manifest.Manifest{SchemaVersion: 1, Broker: manifest.DefaultBroker(), Servers: map[string]manifest.ServerConfig{"alias": {Transport: "http", URL: upstream.URL, BrokerID: "notion"}}, Repos: map[string]manifest.RepoConfig{}}
	for _, slug := range []string{"a", "b", "empty"} {
		repo := manifest.RepoConfig{Path: filepath.Join(dir, slug), Servers: map[string]manifest.ServerToggle{}}
		if slug != "empty" {
			repo.Servers["alias"] = manifest.ServerToggle{Enabled: true}
		}
		m.Repos[slug] = repo
	}
	if err := manifest.Save(opts.ManifestPath, m); err != nil {
		t.Fatal(err)
	}
	start := func() *Daemon {
		d, e := New(opts)
		if e != nil {
			t.Fatal(e)
		}
		if e = d.Start(); e != nil {
			t.Fatal(e)
		}
		return d
	}
	d := start()
	defer func() { d.Shutdown(context.Background()) }()
	if err := d.oauth.Store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: upstream.URL, AccessToken: "valid", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	token := d.ownToken()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := broker.NewClient(manifest.BrokerConfig{SocketPath: d.SocketPath()})
	if err != nil {
		t.Fatal(err)
	}
	if info, e := os.Stat(d.SocketPath()); e != nil || info.Mode().Perm() != 0600 {
		t.Fatal("socket permissions")
	}
	if _, e := client.ListServers(ctx); e != nil {
		t.Fatal(e)
	}
	const a, b = "/mcp/r/a/s/notion", "/mcp/r/b/s/notion"
	request := func(method, path, session, rpc, host, origin, bearer string, status int) *http.Response {
		t.Helper()
		body := fmt.Sprintf(`{"id":1,"method":%q,"jsonrpc":"2.0"}`, rpc)
		req, e := http.NewRequestWithContext(ctx, method, d.ListenURL()+path, strings.NewReader(body))
		if e != nil {
			t.Fatal(e)
		}
		if session != "" {
			req.Header.Set("Mcp-Session-Id", session)
		}
		if host != "" {
			req.Host = host
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		if resp.StatusCode != status {
			resp.Body.Close()
			t.Fatalf("%s %s: got %d want %d", method, path, resp.StatusCode, status)
		}
		return resp
	}
	call := func(method, path, sid, rpc string, status int) (string, string) {
		t.Helper()
		resp := request(method, path, sid, rpc, "", "", token, status)
		defer resp.Body.Close()
		data, e := io.ReadAll(resp.Body)
		if e != nil {
			t.Fatal(e)
		}
		return resp.Header.Get("Mcp-Session-Id"), string(data)
	}
	for _, p := range []string{"/api/v1/servers", "/api/v1/servers/notion/disable", "/api/v1/repos/a/servers/notion/disable", "/api/v1/cache/clear", "/api/v1/activity", "/api/v1/reload", "/mcp/r/unknown/s/notion", "/mcp/r/empty/s/notion", "/mcp/r/a/s/unknown"} {
		call("POST", p, "", "tools/list", 404)
	}
	request("GET", "/healthz", "", "", "", "", "", 200).Body.Close()
	request("GET", "/healthz", "", "", "bad.example:80", "", "", 403).Body.Close()
	request("GET", "/healthz", "", "", "", "https://bad.example", "", 403).Body.Close()
	for _, method := range []string{"GET", "POST", "DELETE"} {
		request(method, a, "", "", "bad.example:80", "", token, 403).Body.Close()
		request(method, a, "", "", "localhost", "null", token, 403).Body.Close()
		request(method, a, "", "", "", "", "", 401).Body.Close()
		request(method, a, "", "", "", "", "wrong", 401).Body.Close()
	}
	request("POST", "/mcp/s/notion", "", "ping", "", "", "", 401).Body.Close()
	for _, h := range []string{"localhost", "127.0.0.1:80", "[::1]", "[::1]:8787"} {
		request("POST", a, "", "ping", h, "", token, 200).Body.Close()
	}
	sid, _ := call("POST", a, "", "initialize", 200)
	if len(sid) != 40 {
		t.Fatalf("invalid session %q", sid)
	}
	for _, method := range []string{"POST", "GET", "DELETE"} {
		call(method, b, sid, "tools/list", 404)
		call(method, a, "unknown", "tools/list", 404)
	}
	open := func(path, sid string) *bufio.Reader {
		resp := request("GET", path, sid, "", "", "", token, 200)
		t.Cleanup(func() { resp.Body.Close() })
		rd := bufio.NewReader(resp.Body)
		if line, _ := rd.ReadString('\n'); line != ": connected\n" || resp.Header.Get("Content-Type") != "text/event-stream" || resp.Header.Get("Cache-Control") != "no-cache" {
			t.Fatal("SSE handshake", line)
		}
		rd.ReadString('\n')
		return rd
	}
	changed := func(rd *bufio.Reader) {
		t.Helper()
		id, _ := rd.ReadString('\n')
		data, e := rd.ReadString('\n')
		if e != nil || !strings.HasPrefix(id, "id: ") || !strings.Contains(data, "notifications/tools/list_changed") {
			t.Fatalf("missing SSE event %q %q %v", id, data, e)
		}
		rd.ReadString('\n')
	}
	stream := open(a, sid)
	sendPush <- struct{}{}
	changed(stream)
	push.Store(true)
	if _, body := call("POST", a, sid, "tools/list", 200); !strings.Contains(body, `"name":"ok"`) {
		t.Fatal(body)
	}
	changed(stream)
	if err := flip(d, client, "a", "alias", false); err != nil {
		t.Fatal(err)
	}
	changed(stream)
	if _, body := call("POST", a, "", "tools/list", 200); !strings.Contains(body, `"tools":[]`) {
		t.Fatal(body)
	}
	if _, body := call("POST", a, sid, "tools/call", 200); !strings.Contains(body, `"isError":true`) {
		t.Fatal(body)
	}
	if _, body := call("POST", b, "", "tools/list", 200); !strings.Contains(body, `"name":"ok"`) {
		t.Fatal(body)
	}
	if err := flip(d, client, "a", "alias", true); err != nil {
		t.Fatal(err)
	}
	changed(stream)
	if err := client.DisableServer(ctx, "notion"); err != nil {
		t.Fatal(err)
	}
	changed(stream)
	if err := client.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if _, body := call("POST", b, "", "tools/list", 200); !strings.Contains(body, `"tools":[]`) {
		t.Fatal(body)
	}
	call("DELETE", a, sid, "", 200)
	if _, e := stream.ReadByte(); e != io.EOF {
		t.Fatalf("stream after DELETE: %v", e)
	}
	for _, method := range []string{"POST", "GET", "DELETE"} {
		call(method, a, sid, "tools/list", 404)
	}
	expired, _ := call("POST", a, "", "initialize", 200)
	d.hub.mu.Lock()
	d.hub.sessions[expired].lastActive = time.Now().Add(-25 * time.Hour)
	d.hub.mu.Unlock()
	call("POST", a, expired, "tools/list", 404)
	// Legacy unscoped /mcp/s/<id> MUST return 404 when repos exist unless allow_legacy_global_route is opted in.
	call("POST", "/mcp/s/notion", "", "tools/list", 404)
	active := open(b, "")
	shutdown, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	if err := d.Shutdown(shutdown); err != nil {
		t.Fatal(err)
	}
	if _, e := active.ReadByte(); e != io.EOF {
		t.Fatalf("stream after Shutdown: %v", e)
	}
	last.Store(0)
	d = start()
	if _, body := call("POST", a, "", "tools/list", 200); !strings.Contains(body, `"tools":[]`) {
		t.Fatal("lost kill on restart", body)
	}
	if fi, e := os.Stat(killsPath(dir)); e != nil || fi.Mode().Perm() != 0600 {
		t.Fatal("kill permissions")
	}
	if err := client.EnableServer(ctx, "notion"); err != nil {
		t.Fatal(err)
	}
	if _, body := call("POST", b, "", "tools/list", 200); !strings.Contains(body, `"name":"ok"`) {
		t.Fatal(body)
	}
	// Authentication transitions invalidate the account and notify active sessions.
	authStream := open(b, "")
	d.oauth.OnAuthReady("notion")
	changed(authStream)
	if err := client.LogoutServer(ctx, "notion"); err != nil {
		t.Fatal(err)
	}
	changed(authStream)
	prev := d.states["notion"]
	m.Servers["alias"] = manifest.ServerConfig{Transport: "http", BrokerID: "notion", URL: upstream.URL + "/new"}
	if err := manifest.Save(opts.ManifestPath, m); err != nil {
		t.Fatal(err)
	}
	if err := d.reloadManifest(); err != nil {
		t.Fatal(err)
	}
	if now := d.states["notion"]; now == prev || now.upstreamSession != "" || now.connected {
		t.Fatal("stale upstream after URL change")
	}
	m.Repos = nil
	m.Servers = nil
	if err := manifest.Save(opts.ManifestPath, m); err != nil {
		t.Fatal(err)
	}
	if err := d.reloadManifest(); err != nil {
		t.Fatal(err)
	}
	call("POST", "/mcp/s/notion", "", "tools/list", 404)
}

func TestGatewayLiveSession(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "gateway-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var lists, reads, writes, total atomic.Int32
	entered, revoked := make(chan struct{}, 1), make(chan struct{}, 1)
	remote := httptest.NewServer(wantsSignIn(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		total.Add(1)
		if r.Header.Get("Authorization") != "Bearer valid" {
			t.Error("missing upstream authentication")
		}
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		var result string
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}`
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/list":
			lists.Add(1)
			result = `{"tools":[{"name":"read","description":"Find notes","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}},{"name":"write","description":"Edit notes","inputSchema":{"type":"object"}}]}`
		case "tools/call":
			var p struct {
				Name      string
				Arguments map[string]any
			}
			if err := json.Unmarshal(req.Params, &p); err != nil || p.Arguments == nil {
				t.Error("missing call arguments", err)
			}
			switch p.Name {
			case "read":
				reads.Add(1)
				if p.Arguments["wait"] == true {
					entered <- struct{}{}
					select {
					case <-r.Context().Done():
						revoked <- struct{}{}
					case <-ctx.Done():
						t.Error("upstream request was not canceled")
					}
					return
				}
			case "write":
				writes.Add(1)
			default:
				t.Errorf("unexpected upstream call %s", p.Name)
			}
			result = `{"content":[{"type":"text","text":"remote"}],"structuredContent":{"ok":true},"_meta":{"source":"upstream"}}`
		default:
			t.Error(req.Method)
			return
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
	})))
	defer remote.Close()
	opts := Options{ManifestPath: filepath.Join(dir, "manifest.json"), StateDir: dir, ListenAddr: "127.0.0.1:0", WorktreeWatchInterval: -1}
	off := false
	repo := manifest.RepoConfig{Path: dir, Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"native": {Enabled: true}, "locked": {Enabled: true, Exposure: "gateway"}}}
	m := &manifest.Manifest{SchemaVersion: 1, Broker: manifest.DefaultBroker(), Servers: map[string]manifest.ServerConfig{
		"native": {Transport: "http", URL: remote.URL + "/native"},
		"locked": {Transport: "http", URL: remote.URL + "/locked"},
	}, Repos: map[string]manifest.RepoConfig{"app": repo, "off": {Path: dir, Vendors: repo.Vendors, Gateway: &off}}}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(manifest.Save(opts.ManifestPath, m))
	d, err := New(opts)
	must(err)
	must(d.Start())
	defer d.Shutdown(context.Background())
	client, err := broker.NewClient(manifest.BrokerConfig{SocketPath: d.SocketPath()})
	must(err)
	token := d.ownToken()
	const gateway = "/mcp/r/app/gateway"
	const planeA = "/mcp/r/app/s/docs-id"
	request := func(method, path, sid, body, host, origin, bearer string, status int) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, d.ListenURL()+path, strings.NewReader(body))
		must(err)
		if host != "" {
			req.Host = host
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if sid != "" {
			req.Header.Set("Mcp-Session-Id", sid)
		}
		resp, err := http.DefaultClient.Do(req)
		must(err)
		if resp.StatusCode != status {
			resp.Body.Close()
			t.Fatalf("%s %s got %d want %d", method, path, resp.StatusCode, status)
		}
		return resp
	}
	for _, method := range []string{"GET", "POST", "DELETE"} {
		request(method, gateway, "", "", "bad.example", "", token, 403).Body.Close()
		request(method, gateway, "", "", "", "null", token, 403).Body.Close()
		request(method, gateway, "", "", "", "", "", 401).Body.Close()
		request(method, gateway, "", "", "", "", "wrong", 401).Body.Close()
		request(method, gateway, "unknown", "", "", "", token, 404).Body.Close()
	}
	for _, slug := range []string{"missing", "off"} {
		request("POST", "/mcp/r/"+slug+"/gateway", "", "", "", "", token, 404).Body.Close()
	}
	post := func(path, sid, body string) (string, string) {
		t.Helper()
		resp := request("POST", path, sid, body, "", "", token, 200)
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		must(err)
		return resp.Header.Get("Mcp-Session-Id"), string(data)
	}
	check := func(body string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Fatalf("missing %q in %s", want, body)
			}
		}
	}
	sid, init := post(gateway, "", `{"id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if sid == "" {
		t.Fatal("missing gateway session")
	}
	check(init, `"name":"mcpscope"`, `"listChanged":true`, "2025-06-18", "instructions")
	stream := request("GET", gateway, sid, "", "", "", token, 200)
	defer stream.Body.Close()
	rd := bufio.NewReader(stream.Body)
	if line, _ := rd.ReadString('\n'); line != ": connected\n" {
		t.Fatal(line)
	}
	rd.ReadString('\n')
	request("POST", gateway, sid, `{"method":"notifications/initialized"}`, "", "", token, 202).Body.Close()
	for method, want := range map[string]string{"ping": `"result":{}`, "resources/list": `"resources":[]`, "resources/templates/list": `"resourceTemplates":[]`, "prompts/list": `"prompts":[]`} {
		_, body := post(gateway, sid, fmt.Sprintf(`{"id":2,"method":%q}`, method))
		check(body, want)
	}
	_, body := post(gateway, sid, `{"id":3,"method":"tools/list"}`)
	check(body, "mcpscope_list", "mcpscope_search_tools", "mcpscope_call_tool")
	if strings.Count(body, `"additionalProperties":false`) != 3 {
		t.Fatal(body)
	}
	payload := func(tool, args string) string {
		return fmt.Sprintf(`{"id":4,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, tool, args)
	}
	call := func(tool, args string) string {
		t.Helper()
		_, body := post(gateway, sid, payload(tool, args))
		return body
	}
	const list = "mcpscope_list"
	const search = "mcpscope_search_tools"
	const invoke = "mcpscope_call_tool"
	const read = `{"server":"docs","tool":"read"}`
	check(call(list, "{}"), `"server":"locked"`, `"authenticated":false`)
	check(call(search, "{}"), `"skipped_unauthenticated":["locked"]`)
	for _, name := range []string{"native", "locked", "missing"} {
		for _, tool := range []string{search, invoke} {
			args := fmt.Sprintf(`{"server":%q}`, name)
			if tool == invoke {
				args = fmt.Sprintf(`{"server":%q,"tool":"read"}`, name)
			}
			body := call(tool, args)
			check(body, `"isError":true`)
			if name == "native" {
				check(body, "native is not behind the gateway in app. Call its own tools instead")
			}
		}
	}
	// Add both catalog and repo entries after initialize, then notify over UDS.
	m.Servers["docs"] = manifest.ServerConfig{Transport: "http", BrokerID: "docs-id", URL: remote.URL, Account: "work", Notes: "notes", CacheMode: "read_only"}
	repo.Servers["docs"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
	must(manifest.Save(opts.ManifestPath, m))
	must(d.oauth.Store.Put(oauth.TokenRecord{ServerID: "docs-id", UpstreamURL: remote.URL, AccessToken: "valid", ExpiresAt: time.Now().Add(time.Hour)}))
	must(client.SetRepoServerState(ctx, "app", "docs-id", true, "gateway"))
	check(call(list, "{}"), `"server":"docs"`, `"broker_id":"docs-id"`, `"authenticated":true`, `"account":"work"`, `"notes":"notes"`)
	request("POST", planeA, sid, "", "", "", token, 404).Body.Close()
	_, body = post(planeA, "", `{"id":5,"method":"tools/list"}`)
	check(body, `"tools":[]`)
	_, body = post(planeA, "", `{"id":6,"method":"tools/call","params":{"name":"read"}}`)
	check(body, `"isError":true`, "docs is live in app, through the gateway. Use the tool mcpscope_call_tool of the server mcpscope")
	for _, bad := range []string{`{}`, `{"server":"docs","tool":" "}`, `{"server":"docs","tool":"read","arguments":[]}`, `{"server":"docs-id","tool":"read"}`} {
		check(call(invoke, bad), `"isError":true`)
	}
	if err := client.SetRepoServerState(ctx, "app", "docs-id", true, "both"); err == nil {
		t.Fatal("invalid UDS exposure accepted")
	}
	if total.Load() != 0 {
		t.Fatal("denial contacted upstream")
	}
	body = call(search, `{"server":"docs","query":"NOTES","limit":0}`)
	check(body, `"name":"read"`, `"readOnlyHint":true`, `"inputSchema":{"type":"object"}`)
	if strings.Contains(body, "write") {
		t.Fatal(body)
	}
	check(call(search, `{"query":"WRItE"}`), `"name":"write"`)
	check(call(invoke, read), `"structuredContent":{"ok":true}`, `"_meta":{"source":"upstream"}`)
	check(call(invoke, `{"server":"docs","tool":"read","arguments":null}`), "remote")
	if lists.Load() != 1 || reads.Load() != 1 {
		t.Fatalf("cache miss: lists=%d reads=%d", lists.Load(), reads.Load())
	}
	check(call(invoke, `{"server":"docs","tool":"write"}`), "remote")
	check(call(invoke, read), "remote")
	if writes.Load() != 1 || reads.Load() != 2 {
		t.Fatal("write barrier did not invalidate read")
	}
	d.actMu.Lock()
	last := d.activity[len(d.activity)-1]
	d.actMu.Unlock()
	if last.Method != "gateway/tools/call" || last.Tool != "read" || last.Server != "docs-id" {
		t.Fatal(last)
	}

	for _, change := range []string{"disable", "kill", "promote"} {
		// Hold a coalescible Tier 2 miss open so revocation must reach the loader.
		check(call(search, `{"server":"docs"}`), `"name":"read"`)
		body := payload(invoke, `{"server":"docs","tool":"read","arguments":{"wait":true}}`)
		req, err := http.NewRequestWithContext(ctx, "POST", d.ListenURL()+gateway, strings.NewReader(body))
		must(err)
		req.Header.Set("Mcp-Session-Id", sid)
		req.Header.Set("Authorization", "Bearer "+token)
		done := make(chan error, 1)
		go func() {
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				resp.Body.Close()
			}
			done <- err
		}()
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal(change, "request never reached upstream")
		}
		switch change {
		case "disable":
			must(flip(d, client, "app", "docs", false))
		case "kill":
			must(client.DisableServer(ctx, "docs-id"))
		case "promote":
			repo.Servers["docs"] = manifest.ServerToggle{Enabled: true, Exposure: "native"}
			must(manifest.Save(opts.ManifestPath, m))
			must(client.SetRepoServerState(ctx, "app", "docs-id", true, "native"))
		}
		select {
		case <-revoked:
		case <-ctx.Done():
			t.Fatal(change, "did not cancel upstream")
		}
		must(<-done)
		before := total.Load()
		check(call(invoke, read), `"isError":true`)
		check(call(search, `{"server":"docs"}`), `"isError":true`)
		if strings.Contains(call(list, "{}"), "docs-id") || total.Load() != before {
			t.Fatal(change, "revoked server still accessible")
		}
		switch change {
		case "disable":
			must(flip(d, client, "app", "docs", true))
		case "kill":
			must(client.EnableServer(ctx, "docs-id"))
		case "promote":
			_, result := post(planeA, "", `{"id":7,"method":"tools/list"}`)
			check(result, `"name":"read"`)
		}
	}
	expired, _ := post(gateway, "", `{"id":1,"method":"initialize"}`)
	d.hub.mu.Lock()
	d.hub.sessions[expired].lastActive = time.Now().Add(-2 * sessionIdle)
	d.hub.mu.Unlock()
	request("POST", gateway, expired, "", "", "", token, 404).Body.Close()
	sid2, _ := post(gateway, "", `{"id":1,"method":"initialize"}`)
	request("DELETE", gateway, sid2, "", "", "", token, 200).Body.Close()
	request("POST", gateway, sid2, "", "", "", token, 404).Body.Close()
	repo.Gateway = &off
	m.Repos["app"] = repo
	must(manifest.Save(opts.ManifestPath, m))
	must(client.Reload(ctx))
	if _, err := rd.ReadByte(); err != io.EOF {
		t.Fatal("gateway SSE still open", err)
	}
	request("POST", gateway, sid, "", "", "", token, 404).Body.Close()
	repo.Gateway = nil
	m.Repos["app"] = repo
	must(manifest.Save(opts.ManifestPath, m))
	must(client.Reload(ctx))
	request("POST", gateway, sid, "", "", "", token, 404).Body.Close()
}

func TestGatewayReviewRegressions(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	goodUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}}`, req.ID)
		case "notifications/initialized":
			w.WriteHeader(202)
		case "tools/list":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"healthy_ping","description":"ok","inputSchema":{"type":"object"}}]}}`, req.ID)
		}
	}))
	defer goodUpstream.Close()
	badUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream exploded", http.StatusBadGateway)
	}))
	defer badUpstream.Close()

	home := t.TempDir()
	sockDir, err := os.MkdirTemp("/tmp", "mcp-gw-reg-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockDir)
	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		Broker:        manifest.BrokerConfig{BaseURL: "http://127.0.0.1:8787", SocketPath: filepath.Join(sockDir, "d.sock"), AllowLegacyGlobalRoute: true},
		Servers: map[string]manifest.ServerConfig{
			"good": {Transport: "http", URL: goodUpstream.URL, BrokerID: "good", AuthTier: "broker"},
			"bad":  {Transport: "http", URL: badUpstream.URL, BrokerID: "bad", AuthTier: "broker"},
			"nat":  {Transport: "http", URL: goodUpstream.URL, BrokerID: "nat", AuthTier: "broker"},
		},
		Repos: map[string]manifest.RepoConfig{
			"app": {
				Path:    "$HOME/app",
				Vendors: []string{"codex"},
				Servers: map[string]manifest.ServerToggle{
					"good": {Enabled: true, Exposure: "gateway"},
					"bad":  {Enabled: true, Exposure: "gateway"},
					"nat":  {Enabled: true, Exposure: "native"},
				},
			},
		},
	}
	mPath := filepath.Join(home, "manifest.json")
	if err := manifest.Save(mPath, m); err != nil {
		t.Fatal(err)
	}
	store, err := oauth.NewStore(home)
	if err != nil {
		t.Fatal(err)
	}
	for id, u := range map[string]string{"good": goodUpstream.URL, "bad": badUpstream.URL, "nat": goodUpstream.URL} {
		if err := store.Put(oauth.TokenRecord{ServerID: id, UpstreamURL: u, AccessToken: "tok", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	d, err := New(Options{ManifestPath: mPath, StateDir: home, ListenAddr: "127.0.0.1:0", WorktreeWatchInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())

	token, err := manifest.ReadLocalToken(home, "")
	if err != nil {
		t.Fatal(err)
	}
	gwURL := d.ListenURL() + "/mcp/r/app/gateway"
	post := func(url, sid, body string) (*http.Response, string) {
		req, _ := http.NewRequestWithContext(ctx, "POST", url, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		if sid != "" {
			req.Header.Set("Mcp-Session-Id", sid)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}

	// 1. Legacy global route must NOT expose gateway-only server "good" on /mcp/s/good.
	resp, _ := post(d.ListenURL()+"/mcp/s/good", "", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for gateway-only server on legacy global route, got %d", resp.StatusCode)
	}

	// 2. Gateway tools/list exposes readOnlyHint:true on discovery tools and false on mcpscope_call_tool.
	initResp, _ := post(gwURL, "", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	sid := initResp.Header.Get("Mcp-Session-Id")
	_, listBody := post(gwURL, sid, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if !strings.Contains(listBody, `"mcpscope_list"`) || !strings.Contains(listBody, `"readOnlyHint":true`) || !strings.Contains(listBody, `"readOnlyHint":false`) {
		t.Fatalf("missing expected gateway tool annotations: %s", listBody)
	}

	// 3. Valid "arguments": null accepted on mcpscope_list and mcpscope_search_tools, and unfiltered search survives broken upstream!
	_, listNull := post(gwURL, sid, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"mcpscope_list","arguments":null}}`)
	if strings.Contains(listNull, `"isError":true`) || !strings.Contains(listNull, `"good"`) {
		t.Fatalf("mcpscope_list with arguments:null failed: %s", listNull)
	}
	_, searchNull := post(gwURL, sid, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"mcpscope_search_tools","arguments":null}}`)
	if strings.Contains(searchNull, `"isError":true`) || !strings.Contains(searchNull, `"healthy_ping"`) || !strings.Contains(searchNull, `"skipped_errors"`) {
		t.Fatalf("mcpscope_search_tools with null args & partial upstream error failed: %s", searchNull)
	}

	// 4. Plane A bypass attempt is rejected AND recorded in /api/v1/activity.
	_, bypassRes := post(gwURL, sid, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"mcpscope_call_tool","arguments":{"server":"nat","tool":"healthy_ping"}}}`)
	if !strings.Contains(bypassRes, `"isError":true`) {
		t.Fatalf("expected Plane A bypass rejection, got: %s", bypassRes)
	}
	bc, err := broker.NewClient(m.Broker)
	if err != nil {
		t.Fatal(err)
	}
	acts, err := bc.Activity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sawBypass := false
	for _, a := range acts {
		if a.Method == "gateway/mcpscope_call_tool" && a.Server == "nat" && a.Error != "" {
			sawBypass = true
		}
	}
	if !sawBypass {
		t.Fatalf("expected rejected Plane A bypass logged in activity: %+v", acts)
	}

	// 5. ProbeGatewayMCP reports real upstream tool count (1), NOT 3 gateway meta-tools.
	probe := broker.ProbeGatewayMCP(ctx, gwURL, token, "good")
	if probe.Error != "" || !probe.GatewayServerPresent || probe.UpstreamToolCount != 1 {
		t.Fatalf("expected UpstreamToolCount=1 from ProbeGatewayMCP, got %+v", probe)
	}

	// 6. Stateless GET SSE stream closes immediately when gateway:false retires scope.
	sseReq, _ := http.NewRequestWithContext(ctx, "GET", gwURL, nil)
	sseReq.Header.Set("Authorization", "Bearer "+token)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil || sseResp.StatusCode != 200 {
		t.Fatalf("stateless gateway SSE failed: %v %v", sseResp, err)
	}
	defer sseResp.Body.Close()
	br := bufio.NewReader(sseResp.Body)
	if _, err := br.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	off := false
	repo := m.Repos["app"]
	repo.Gateway = &off
	m.Repos["app"] = repo
	if err := manifest.Save(mPath, m); err != nil {
		t.Fatal(err)
	}
	if err := bc.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(br); err != nil {
		t.Fatal(err)
	}
}

func TestVaultedHeaderBothPlanes(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir, err := os.MkdirTemp("/tmp", "hdr-")
	must(err)
	defer os.RemoveAll(dir)
	t.Setenv("TEST_ORG", "org")
	initTestRepo(t, dir)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var rejected, calls atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "private" || r.Header.Get("X-Team") != "org" || r.Header.Get("X-Version") != "1" || r.Header.Get("Authorization") != "" {
			t.Error("incorrect upstream credentials")
		}
		if r.URL.Path == "/reject" {
			rejected.Add(1)
			http.Error(w, "private", 401)
			return
		}
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		var result string
		switch req.Method {
		case "initialize":
			result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}`
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/list":
			result = `{"tools":[{"name":"ping","inputSchema":{"type":"object"}}]}`
		case "tools/call":
			calls.Add(1)
			result = `{"content":[{"type":"text","text":"pong"}]}`
		default:
			t.Error(req.Method)
			return
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
	}))
	defer remote.Close()
	opts := Options{StateDir: dir, ManifestPath: filepath.Join(dir, "manifest.json"), SocketPath: filepath.Join(dir, "daemon.sock"), ListenAddr: "127.0.0.1:0", WorktreeWatchInterval: -1}
	m := &manifest.Manifest{SchemaVersion: 1, Broker: manifest.DefaultBroker(), Servers: map[string]manifest.ServerConfig{}, Repos: map[string]manifest.RepoConfig{"app": {Path: dir, Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"native": {Enabled: true}, "gw": {Enabled: true, Exposure: "gateway"}}}}}
	m.Broker.SocketPath = opts.SocketPath
	store, err := oauth.NewStore(dir)
	must(err)
	makeServer := func(id string) manifest.ServerConfig {
		ref := manifest.VaultedHeaderPrefix + id + "/key"
		endpoint := remote.URL + "/" + id
		must(store.PutHeader(ref, endpoint, "private"))
		return manifest.ServerConfig{Transport: "http", URL: endpoint, AuthTier: "vaulted_header", Headers: map[string]string{"X-Api-Key": ref, "X-Team": "${TEST_ORG}", "X-Version": "1"}}
	}
	m.Servers["native"] = makeServer("native")
	m.Servers["gw"] = makeServer("gw")
	must(manifest.Save(opts.ManifestPath, m))
	d, err := New(opts)
	must(err)
	must(d.Start())
	defer d.Shutdown(context.Background())
	m.Broker.BaseURL = d.ListenURL()
	must(manifest.Save(opts.ManifestPath, m))
	bc, err := broker.NewClient(m.Broker)
	must(err)
	must(bc.Reload(ctx))
	_, err = renderer.Render(m, renderer.Options{StateDir: dir, ClaudeConfigDir: dir})
	must(err)
	if _, err := bc.LoginServer(ctx, "native", true); err == nil || !strings.Contains(err.Error(), "vault set-header") {
		t.Fatal("expected static login guidance", err)
	}
	for _, id := range []string{"native", "gw"} {
		report, err := migrate.Verify(ctx, migrate.VerifyOptions{ManifestPath: opts.ManifestPath, StateDir: dir, HomeDir: dir, RepoRef: "app", Server: id, KillTest: true})
		must(err)
		if !report.OK || report.KillTest == nil || !report.KillTest.Passed {
			t.Fatalf("%s verify failed: %+v", id, report)
		}
		path, params := "/mcp/r/app/s/native", `{"name":"ping","arguments":{}}`
		if id == "gw" {
			path = "/mcp/r/app/gateway"
			params = `{"name":"mcpscope_call_tool","arguments":{"server":"gw","tool":"ping","arguments":{}}}`
		}
		resp, err := postMCP(d.ListenURL()+path, d.ownToken(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+params+`}`))
		must(err)
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		must(err)
		if !bytes.Contains(body, []byte("pong")) {
			t.Fatalf("failed call %s", body)
		}
		must(bc.LogoutServer(ctx, id))
		if store.HasAllVaultedHeaders(m.Servers[id]) {
			t.Fatal("logout retained secret")
		}
		for _, v := range d.listServerViews() {
			if v.ID == id && (v.OAuthStatus != "header_missing" || v.ToolCount != 0 || v.Authenticated) {
				t.Fatalf("stale status after logout: %+v", v)
			}
		}
	}
	if calls.Load() != 2 {
		t.Fatal("unexpected call count", calls.Load())
	}
	_, _, err = d.postUpstreamOnce(ctx, "reject", makeServer("reject"), "", "", "initialize", nil, false)
	if err == nil || err.Error() != "upstream reject rejected vaulted header (HTTP 401)" || rejected.Load() != 1 {
		t.Fatal("unexpected 401 behavior", err, rejected.Load())
	}
}

func TestStdioEventsAndIsolatedBridge(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir, err := os.MkdirTemp("/tmp", "mcp-stdio-")
	must(err)
	defer os.RemoveAll(dir)
	dir, err = filepath.EvalSymlinks(dir)
	must(err)
	root := filepath.Join(dir, "main")
	initTestRepo(t, root)
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	for _, wt := range []string{a, b} {
		runGitCmd(t, root, "worktree", "add", "--detach", wt)
	}
	t.Setenv("MCPSCOPE_TEST_PRIVATE", "do-not-inherit")
	const script = `
 test "$MODE" = approved && test -z "$MCPSCOPE_TEST_PRIVATE" || exit 1
 sleep 45 &
 pid=$!
 dd if=/dev/zero bs=1024 count=300 >&2 2>/dev/null
 i=0
 while [ "$i" -lt 50 ] && read -r line; do
 i=$((i+1))
 id=${line#*\"id\":}
 id=${id%%,*}
 case "$line" in
 *notifications/initialized*) continue;;
 *initialize*) result='{}';;
 *tools/list*) result='{"tools":[{"name":"read","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}]}';;
 *tools/call*) result=$(printf '{"pid":%s,"grandchild":%s,"cwd":"%s","seq":%s,"content":[]}' "$$" "$pid" "$(pwd -P)" "$i");;
 *) exit 3;;
 esac
 printf '{"jsonrpc":"2.0","id":%s,"result":%s}\n' "$id" "$result"
 done
 `
	srv := manifest.ServerConfig{Transport: "stdio", Command: "sh", Args: []string{"-c", script}, Env: map[string]string{"MODE": "approved"}, AllowDaemonStdio: true, CacheMode: "read_only"}
	repo := manifest.RepoConfig{Path: root, Vendors: []string{"codex"}, Servers: map[string]manifest.ServerToggle{"local": {Enabled: true, Exposure: "gateway"}}}
	m := &manifest.Manifest{SchemaVersion: 1, Broker: manifest.DefaultBroker(), Servers: map[string]manifest.ServerConfig{"local": srv}, Repos: map[string]manifest.RepoConfig{"r": repo}}
	opts := Options{ManifestPath: filepath.Join(dir, "manifest.json"), StateDir: dir, ListenAddr: "127.0.0.1:0", WorktreeWatchInterval: -1, StdioIdleTimeout: 800 * time.Millisecond}
	must(manifest.Save(opts.ManifestPath, m))
	d, err := New(opts)
	must(err)
	must(d.Start())
	defer d.Shutdown(context.Background())
	client, err := broker.NewClient(manifest.BrokerConfig{SocketPath: d.SocketPath()})
	must(err)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	events := "/api/v1/events/stdio?repo=r&server=local"
	resp, err := http.Get(d.ListenURL() + events)
	must(err)
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("TCP events: %d", resp.StatusCode)
	}
	resp, err = client.HTTPClient.Get("http://localhost" + events)
	must(err)
	defer resp.Body.Close()
	scan := bufio.NewScanner(resp.Body)
	var last uint64
	checkGrant := func(enabled, killed bool) {
		t.Helper()
		for scan.Scan() {
			if scan.Text() == "" {
				continue
			}
			var g stdioGrant
			must(json.Unmarshal([]byte(strings.TrimPrefix(scan.Text(), "data: ")), &g))
			if g.Enabled != enabled || g.Killed != killed || g.Generation <= last || g.Exposure != "gateway" {
				t.Fatalf("bad grant %+v", g)
			}
			last = g.Generation
			return
		}
		t.Fatalf("missing event: %v", scan.Err())
	}
	checkGrant(true, false)
	const gateway = "/mcp/r/r/gateway"
	const native = "/mcp/r/r/s/local"
	const call = `{"name":"mcpscope_call_tool","arguments":{"server":"local","tool":"read"}}`
	const search = `{"name":"mcpscope_search_tools","arguments":{"server":"local"}}`
	type info struct {
		PID, Grandchild, Seq int
		CWD                  string
	}
	token := d.ownToken()
	request := func(path, wt, params string, status int) string {
		t.Helper()
		body := `{"jsonrpc":"2.0","id":"outer","method":"tools/call","params":` + params + `}`
		req, err := http.NewRequestWithContext(ctx, "POST", d.ListenURL()+path, strings.NewReader(body))
		must(err)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(worktreeHeader, wt)
		res, err := http.DefaultClient.Do(req)
		must(err)
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		must(err)
		if res.StatusCode != status {
			t.Fatalf("status %d: %s", res.StatusCode, data)
		}
		return string(data)
	}
	get := func(path, wt, params string) info {
		t.Helper()
		data := request(path, wt, params, 200)
		var doc struct{ Result info }
		must(json.Unmarshal([]byte(data), &doc))
		if doc.Result.CWD != wt || doc.Result.PID <= 0 || doc.Result.Grandchild <= 0 {
			t.Fatalf("wrong child: %s", data)
		}
		return doc.Result
	}
	gone := func(child info) {
		t.Helper()
		for _, pid := range []int{child.PID, child.Grandchild} {
			for i := 0; i < 200 && syscall.Kill(pid, 0) == nil; i++ {
				time.Sleep(10 * time.Millisecond)
			}
			if syscall.Kill(pid, 0) != syscall.ESRCH {
				t.Fatalf("orphan pid %d", pid)
			}
		}
	}
	request(gateway, dir, call, 400)
	request(native, a, call, 404)
	if !strings.Contains(request(gateway, a, `{"name":"mcpscope_list"}`, 200), "local") {
		t.Fatal("missing gateway server")
	}
	for _, wt := range []string{a, b} {
		if result := request(gateway, wt, search, 200); !strings.Contains(result, "read") {
			t.Fatal(result)
		}
	}
	first, second := get(gateway, a, call), get(gateway, b, call)
	if first.PID == second.PID || get(gateway, a, call) != first {
		t.Fatal("shared process or missing read cache")
	}
	request(gateway, a, strings.Replace(call, "read", "write", 1), 200)
	if get(gateway, a, call).Seq == first.Seq {
		t.Fatal("missing write barrier")
	}
	fi, err := os.Stat(filepath.Join(dir, "logs", "stdio-local.log"))
	must(err)
	fi1, err := os.Stat(filepath.Join(dir, "logs", "stdio-local.log.1"))
	must(err)
	if fi.Mode().Perm() != 0600 || fi.Size() <= 0 || fi.Size() > stdioLogLimit ||
		fi1.Mode().Perm() != 0600 || fi1.Size() <= 0 || fi1.Size() > stdioLogLimit {
		t.Fatalf("stderr rotation bounds: cur=%v prev=%v", fi, fi1)
	}
	must(flip(d, client, "r", "local", false))
	checkGrant(false, false)
	gone(first)
	gone(second)
	must(flip(d, client, "r", "local", true))
	checkGrant(true, false)
	third := get(gateway, a, call)
	must(client.DisableServer(ctx, "local"))
	checkGrant(true, true)
	gone(third)
	must(client.EnableServer(ctx, "local"))
	checkGrant(true, false)
	gone(get(gateway, b, call)) // idle expiry
	live := get(gateway, a, call)
	srv.AllowDaemonStdio = false
	repo.Servers["local"] = manifest.ServerToggle{Enabled: true}
	m.Servers["local"] = srv
	must(manifest.Save(opts.ManifestPath, m))
	must(d.reloadManifest())
	gone(live)
	if _, err := d.attachStdio(&upstream{srv: srv}, a); err == nil {
		t.Fatal("unapproved execution")
	}
	if result := request(gateway, a, call, 200); !strings.Contains(result, "isError") {
		t.Fatal(result)
	}
	srv.AllowDaemonStdio = true
	srv.StdioMode = "daemon_managed"
	m.Servers["local"] = srv
	must(manifest.Save(opts.ManifestPath, m))
	must(d.reloadManifest())
	request(native, dir, call, 400)
	final := get(native, b, `{"name":"read"}`)
	must(d.Shutdown(ctx))
	gone(final)
}

func TestDaemonManagedStdioServerRequestsAndStatus(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "mcp-s2c-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	repoDir := filepath.Join(dir, "repo")
	if err := os.MkdirAll(repoDir, 0o700); err != nil {
		t.Fatal(err)
	}
	repoReal, err := filepath.EvalSymlinks(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	// Child sends server-to-client ping (expect {}) and roots/list (expect -32601)
	// while handling tools/call, proving daemon_managed never deadlocks.
	const script = `
read -r init
echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}}'
read -r initialized
while read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *tools/list*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"echo_s2c","annotations":{"readOnlyHint":true}}]}}\n' "$id"
      ;;
    *tools/call*)
      echo '{"jsonrpc":"2.0","id":77,"method":"ping"}'
      read -r ping_reply
      echo '{"jsonrpc":"2.0","id":78,"method":"roots/list"}'
      read -r roots_reply
      case "$ping_reply" in *'"id":77'*'{}'*) ;; *) exit 10;; esac
      case "$roots_reply" in *'"id":78'*'-32601'*) ;; *) exit 11;; esac
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"s2c-ok"}]}}\n' "$id"
      ;;
  esac
done
`
	mPath := filepath.Join(dir, "manifest.json")
	m := &manifest.Manifest{
		SchemaVersion: 1,
		Broker:        manifest.BrokerConfig{BaseURL: "http://127.0.0.1:8787", SocketPath: filepath.Join(dir, "d.sock")},
		Servers: map[string]manifest.ServerConfig{
			"s2c": {Transport: "stdio", Command: "sh", Args: []string{"-c", script}, StdioMode: "daemon_managed", AllowDaemonStdio: true},
		},
		Repos: map[string]manifest.RepoConfig{
			"r": {Path: repoReal, Vendors: []string{"codex"}, Servers: map[string]manifest.ServerToggle{"s2c": {Enabled: true, Exposure: "native"}}},
		},
	}
	if err := manifest.Save(mPath, m); err != nil {
		t.Fatal(err)
	}
	d, err := New(Options{ManifestPath: mPath, StateDir: dir, ListenAddr: "127.0.0.1:0", SocketPath: m.Broker.SocketPath, WorktreeWatchInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())

	token, err := manifest.ReadLocalToken(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	nativeURL := d.ListenURL() + "/mcp/r/r/s/s2c"
	post := func(body string) string {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, "POST", nativeURL, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(worktreeHeader, repoReal)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("status %d: %s", resp.StatusCode, b)
		}
		return string(b)
	}

	// 1. initialize on daemon_managed Plane A advertises resources and prompts.
	initBody := post(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`)
	if !strings.Contains(initBody, `"resources":{}`) || !strings.Contains(initBody, `"prompts":{}`) {
		t.Fatalf("missing resources/prompts on daemon_managed initialize: %s", initBody)
	}

	// 2. tools/list + tools/call succeed with server-to-client ping & roots/list handled.
	if listBody := post(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`); !strings.Contains(listBody, "echo_s2c") {
		t.Fatalf("unexpected tools/list: %s", listBody)
	}
	if callBody := post(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo_s2c","arguments":{}}}`); !strings.Contains(callBody, "s2c-ok") {
		t.Fatalf("server-to-client request handling failed: %s", callBody)
	}

	// 3. /api/v1/servers reports live connected=true and tool_count=1 from active stdio bridge.
	views := d.listServerViews()
	if len(views) != 1 || !views[0].Connected || views[0].ToolCount != 1 || views[0].Status != "ready" {
		t.Fatalf("expected connected ready stdio view with 1 tool, got %+v", views)
	}
}
