package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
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
			_, _ = w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"tools\":[{\"name\":\"notion-search\",\"annotations\":{\"readOnlyHint\":true}},{\"name\":\"notion-create-page\",\"annotations\":{\"readOnlyHint\":false}}]}}\n\n"))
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
	unauthProbe := broker.ProbeEndpointMCP(context.Background(), endpoint, "")
	if unauthProbe.Error != "" || unauthProbe.HTTPStatus != 200 || unauthProbe.UpstreamToolCount != 0 {
		t.Fatalf("expected clean 0-tool unauth probe, got %+v", unauthProbe)
	}
	if unauthProbe.ServerInfoName != "mcpscope" || unauthProbe.InstanceHeader == "" {
		t.Fatalf("expected mcpscope fingerprint, got %+v", unauthProbe)
	}

	// 2. Store encrypted token -> warm tools -> verify Tier 1 cache MISS -> HIT
	if err := d.oauth.Store.Put(oauth.TokenRecord{
		ServerID: "notion", UpstreamURL: upstream.URL, AccessToken: "valid-tok-1", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	p1 := broker.ProbeEndpointMCP(context.Background(), endpoint, "")
	p2 := broker.ProbeEndpointMCP(context.Background(), endpoint, "")
	if p1.UpstreamToolCount != 2 || p2.UpstreamToolCount != 2 {
		t.Fatalf("expected 2 tools on authenticated probes, got p1=%+v p2=%+v", p1, p2)
	}
	if p2.CacheHeader != "HIT" {
		t.Errorf("expected 2nd tools/list to be Tier 1 HIT, got %q", p2.CacheHeader)
	}
	if listCalls.Load() != 1 {
		t.Errorf("expected 1 upstream tools/list call (2nd cached), got %d", listCalls.Load())
	}

	// 3. Tier 2 read-only tools/call: 1st MISS, 2nd HIT -> write tools/call triggers Write-Invalidation Barrier -> 3rd MISS!
	callTool := func(toolName string) string {
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 10, "method": "tools/call",
			"params": map[string]any{"name": toolName, "arguments": map[string]any{"q": "abc"}},
		})
		resp, err := http.Post(endpoint, "application/json", bytes.NewReader(body))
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
	killedProbe := broker.ProbeEndpointMCP(context.Background(), endpoint, "")
	if killedProbe.HTTPStatus != 200 || killedProbe.UpstreamToolCount != 0 {
		t.Fatalf("expected kill switch to drop tools to 0 with HTTP 200, got %+v", killedProbe)
	}
	if err := bc.EnableServer(context.Background(), "notion"); err != nil {
		t.Fatal(err)
	}
	restoredProbe := broker.ProbeEndpointMCP(context.Background(), endpoint, "")
	if restoredProbe.UpstreamToolCount != 2 {
		t.Fatalf("expected 2 tools after re-enable, got %+v", restoredProbe)
	}
}

func TestProxyMirrorsUpstreamCapabilitiesAndPreservesRPCErrorCodes(t *testing.T) {
	// Mock upstream that ONLY supports tools (no resources, no prompts, like Atlassian/Slack).
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	}))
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
	resp, err := http.Post(endpoint, "application/json", bytes.NewReader(initBody))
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
	pResp, err := http.Post(endpoint, "application/json", bytes.NewReader(pBody))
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
