package broker

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

type mockBroker struct {
	mu      sync.Mutex
	servers map[string]ServerStatus
}

func newMockBroker() *mockBroker {
	return &mockBroker{
		servers: map[string]ServerStatus{
			"existing": {
				ID:            "existing",
				Name:          "existing",
				URL:           "https://mcp.existing.example/mcp",
				Enabled:       true,
				Connected:     true,
				Authenticated: true,
				OAuthStatus:   "authenticated",
				ToolCount:     5,
			},
		},
	}
}

func (mb *mockBroker) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/api/v1/servers", func(w http.ResponseWriter, r *http.Request) {
		mb.mu.Lock()
		defer mb.mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			list := make([]ServerStatus, 0, len(mb.servers))
			for _, s := range mb.servers {
				list = append(list, s)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"servers": list},
			})
		case http.MethodPost:
			var req AddServerRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			en := true
			if req.Enabled != nil {
				en = *req.Enabled
			}
			mb.servers[req.Name] = ServerStatus{
				ID:          req.Name,
				Name:        req.Name,
				URL:         req.URL,
				Protocol:    req.Protocol,
				Enabled:     en,
				OAuthStatus: "unauthenticated",
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": mb.servers[req.Name]})
		}
	})
	mux.HandleFunc("/api/v1/servers/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/servers/"), "/")
		if len(parts) != 2 {
			http.NotFound(w, r)
			return
		}
		id, action := parts[0], parts[1]
		mb.mu.Lock()
		defer mb.mu.Unlock()
		s, ok := mb.servers[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		switch action {
		case "disable":
			s.Enabled = false
			s.Connected = false
		case "enable":
			s.Enabled = true
			s.Connected = true
		case "login":
			s.Authenticated = true
			s.OAuthStatus = "authenticated"
			mb.servers[id] = s
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"auth_url": "https://oauth.example/authorize"}})
			return
		case "logout":
			s.Authenticated = false
			s.OAuthStatus = "unauthenticated"
		default:
			http.NotFound(w, r)
			return
		}
		mb.servers[id] = s
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": s})
	})
	return mux
}

func TestClientOverUDSAndLoopbackHTTP(t *testing.T) {
	mb := newMockBroker()

	// 1. Short-path Unix Domain Socket (<104 bytes on macOS)
	sockDir, err := os.MkdirTemp("/tmp", "mcpscope-uds-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sockDir)
	t.Setenv("MCPSCOPE_STATE_DIR", sockDir)
	sockPath := manifest.SocketPath(sockDir)
	if err := os.MkdirAll(filepath.Dir(sockPath), 0700); err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	srv := &http.Server{Handler: mb.handler()}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	c, err := NewClient(manifest.BrokerConfig{
		BaseURL:    "http://127.0.0.1:19999",
		SocketPath: manifest.DefaultBroker().SocketPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.Transport != "unix" {
		t.Fatalf("expected unix transport when socket is alive, got %q", c.Transport)
	}

	ctx := context.Background()
	if err := c.Health(ctx); err != nil {
		t.Fatalf("Health over UDS failed: %v", err)
	}

	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		Broker:        manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{
			"existing": {Transport: "http", URL: "https://mcp.existing.example/mcp", AuthTier: "broker"},
			"notion":   {Transport: "http", URL: "https://mcp.notion.com/mcp", AuthTier: "broker"},
			"slack":    {Transport: "http", URL: "https://mcp.slack.com/mcp", AuthTier: "vendor_managed"},
			"local":    {Transport: "stdio", Command: "npx"},
		},
		Repos: map[string]manifest.RepoConfig{},
	}

	syncRes, err := c.SyncCatalog(ctx, m)
	if err != nil {
		t.Fatalf("SyncCatalog failed: %v", err)
	}
	if len(syncRes.Created) != 1 || syncRes.Created[0] != "notion" {
		t.Fatalf("expected only notion created, got %+v", syncRes)
	}
	if len(syncRes.Skipped) != 1 || syncRes.Skipped[0] != "existing" {
		t.Fatalf("expected existing skipped, got %+v", syncRes)
	}

	// Kill switch ON / OFF
	if err := c.DisableServer(ctx, "notion"); err != nil {
		t.Fatalf("DisableServer failed: %v", err)
	}
	list, err := c.ListServers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list {
		if s.Name == "notion" && s.Enabled {
			t.Fatal("expected notion disabled after kill switch")
		}
	}
	if err := c.EnableServer(ctx, "notion"); err != nil {
		t.Fatalf("EnableServer failed: %v", err)
	}
	loginRes, err := c.LoginServer(ctx, "notion", true)
	if err != nil || loginRes["auth_url"] == "" {
		t.Fatalf("LoginServer failed: res=%v err=%v", loginRes, err)
	}
	if err := c.LogoutServer(ctx, "notion"); err != nil {
		t.Fatalf("LogoutServer failed: %v", err)
	}

	// A missing socket must never redirect administrative calls to TCP.
	ts := httptest.NewServer(mb.handler())
	defer ts.Close()
	cHTTP, err := NewClient(manifest.BrokerConfig{
		BaseURL:    ts.URL,
		SocketPath: filepath.Join(sockDir, "missing.sock"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := cHTTP.DisableServer(ctx, "notion"); err == nil {
		t.Fatal("admin fell back to TCP")
	}
}

func TestEffectiveOAuthStatusMatchesMCPProxyV077(t *testing.T) {
	raw := `{"id":"notion","name":"notion","enabled":true,"connected":false,"authenticated":false,"status":"pending auth","error_code":"MCPX_OAUTH_LOGIN_REQUIRED","health":{"level":"degraded","status":"sign_in_required","action":"login"}}`
	var st ServerStatus
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		t.Fatal(err)
	}
	if got := st.EffectiveOAuthStatus(); got != "sign_in_required" {
		t.Fatalf("expected sign_in_required, got %q", got)
	}
	st.Authenticated = true
	if got := st.EffectiveOAuthStatus(); got != "authenticated" {
		t.Fatalf("expected authenticated, got %q", got)
	}
	st.Enabled = false
	if got := st.EffectiveOAuthStatus(); got != "disabled" {
		t.Fatalf("expected disabled, got %q", got)
	}
}

// checkTools checks a server that answers with these lists. Each answer stands in form.
func checkTools(t *testing.T, form string, list func(cursor string) string) *MCPProbeResult {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any
			Method string
			Params struct{ Cursor json.RawMessage }
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		result := `{"protocolVersion":"2025-11-25","serverInfo":{"name":"mcpscope","version":"0"}}`
		if req.Method == "tools/list" {
			result = list(string(req.Params.Cursor))
		}
		if strings.HasPrefix(form, "data:") {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		_, _ = fmt.Fprintf(w, form, fmt.Sprintf(`{"jsonrpc":"2.0","id":%v,"result":%s}`, req.ID, result))
	}))
	defer server.Close()
	return ProbeEndpointMCP(t.Context(), server.URL, "")
}

// A server can send its tools in pages. The check counted only the first one, so it said less than the
// status. A server that never ends its list must not hold the check.
func TestTheCheckReadsEveryPageOfTools(t *testing.T) {
	for name, tc := range map[string]struct {
		next  map[string]string // the cursor behind each page
		tools int
	}{
		"three pages":     {map[string]string{"": `"a"`, `"a"`: `7`, `7`: `null`}, 6},
		"no cursor":       {map[string]string{}, 2},
		"an empty cursor": {map[string]string{"": `""`}, 2},
		"a circle":        {map[string]string{"": `"a"`, `"a"`: `"a"`}, 4},
	} {
		t.Run(name, func(t *testing.T) {
			got := checkTools(t, "%s", func(cursor string) string {
				more := ""
				if next := tc.next[cursor]; next != "" {
					more = `,"nextCursor":` + next
				}
				return fmt.Sprintf(`{"tools":[{"name":%q},{"name":%q}]%s}`, "one of "+cursor, "two of "+cursor, more)
			})
			if got.Error != "" || got.UpstreamToolCount != tc.tools || got.ToolCount != tc.tools {
				t.Errorf("got %d of %d tools, %q", got.UpstreamToolCount, tc.tools, got.Error)
			}
		})
	}
}

// Nobody can count these tools, so the server does not pass.
func TestTheCheckOfAListWithoutEnd(t *testing.T) {
	pages := 0
	got := checkTools(t, "%s", func(string) string {
		pages++
		return fmt.Sprintf(`{"tools":[{"name":"get_page"}],"nextCursor":%d}`, pages)
	})
	if pages != 100 || !strings.Contains(got.Error, "more than 100 pages") {
		t.Errorf("%d pages, %d tools, %q", pages, got.UpstreamToolCount, got.Error)
	}
}

// A healthy gateway can still have a broken upstream. Its own three tools
// must never stand in for the tools of the server that the user asked about.
func TestGatewayCheckExplainsWhichRequestFailed(t *testing.T) {
	const (
		hello = `{"result":{"serverInfo":{"name":"mcpscope"}}}`
		tools = `{"result":{"tools":[{"name":"mcpscope_list"},{"name":"mcpscope_search_tools"},{"name":"mcpscope_call_tool"}]}}`
		names = `{"result":{"structuredContent":{"servers":[{"server":"notes"}]}}}`
	)
	for _, tc := range []struct {
		step, response, problem string
		present                 bool
	}{
		{"initialize", "{", "decode initialize", false},
		{"initialize", `{"error":{"message":"initialization failed"}}`, "initialization failed", false},
		{"tools/list", "{", "decode tools/list", false},
		{"tools/list", `{"result":{"tools":[{"name":"other"}]}}`, "unexpected gateway identity or tool list", false},
		{"mcpscope_list", `{"result":{"isError":true}}`, "invalid mcpscope_list response", false},
		{"mcpscope_search_tools", "{", "invalid mcpscope_search_tools response", true},
		{"mcpscope_search_tools", `{"error":{"message":"search failed"}}`, "search failed", true},
		{"mcpscope_search_tools", `{"result":{"isError":true}}`, "mcpscope_search_tools returned error", true},
		{"mcpscope_search_tools", `{"result":{"isError":true,"content":[{"text":"command exited"}]}}`, "command exited", true},
	} {
		t.Run(tc.problem, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Method string
					Params struct{ Name string }
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				step := req.Method
				if step == "tools/call" {
					step = req.Params.Name
				}
				if step == tc.step {
					fmt.Fprint(w, tc.response)
					return
				}
				switch step {
				case "initialize":
					fmt.Fprint(w, hello)
				case "notifications/initialized":
					w.WriteHeader(http.StatusAccepted)
				case "tools/list":
					fmt.Fprint(w, tools)
				case "mcpscope_list":
					fmt.Fprint(w, names)
				default:
					t.Errorf("unexpected request %q", step)
				}
			}))
			defer server.Close()
			got := ProbeGatewayMCP(t.Context(), server.URL, "", "notes")
			if !strings.Contains(got.Error, tc.problem) || got.GatewayServerPresent != tc.present || got.UpstreamToolCount != 0 {
				t.Errorf("expected %q with no upstream tools, got %+v", tc.problem, got)
			}
		})
	}
}

// The check stopped after 4 MB, while the service passes on 16 MB and agents read them. It also left out a tool with the
// name of one that mcpproxy-go had, so a server with only that one had none.
func TestTheCheckCountsWhatAnAgentGets(t *testing.T) {
	wide := `{"tools":[{"name":"describe_tool","description":"` + strings.Repeat("how to read a page ", 300_000) + `"},{"name":"get_page"}]}`
	for name, form := range map[string]string{"an answer": "%s", "a stream": "data: %s\n\n"} {
		if got := checkTools(t, form, func(string) string { return wide }); got.Error != "" || got.UpstreamToolCount != 2 {
			t.Errorf("%s of %d MB: %d of 2 tools, %q", name, len(wide)>>20, got.UpstreamToolCount, got.Error)
		}
	}
	got := checkTools(t, "%s", func(string) string { return `{"tools":[{"name":"` + strings.Repeat("a", MaxAnswer) + `"}]}` })
	if !strings.Contains(got.Error, "larger than 16 MB") {
		t.Errorf("a list that is too large: %q", got.Error)
	}
}
