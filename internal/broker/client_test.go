package broker

import (
	"context"
	"encoding/json"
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

	// 2. Loopback HTTP fallback when socket path does not exist
	ts := httptest.NewServer(mb.handler())
	defer ts.Close()
	cHTTP, err := NewClient(manifest.BrokerConfig{
		BaseURL:    ts.URL,
		SocketPath: filepath.Join(sockDir, "missing.sock"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if cHTTP.Transport != "http" {
		t.Fatalf("expected http fallback, got %q", cHTTP.Transport)
	}
	if err := cHTTP.Health(ctx); err != nil {
		t.Fatalf("Health over HTTP failed: %v", err)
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
