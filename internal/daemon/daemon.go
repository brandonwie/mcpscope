package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/brandonwie/mcpscope/internal/cache"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

const DaemonVersion = "0.3.0-dev"

// ActivityEvent is one sanitized runtime request trace (never contains tokens or raw secrets).
type ActivityEvent struct {
	Timestamp   time.Time `json:"timestamp"`
	Server      string    `json:"server"`
	Method      string    `json:"method"`
	Tool        string    `json:"tool,omitempty"`
	CacheStatus string    `json:"cache_status,omitempty"`
	StatusCode  int       `json:"status_code"`
	LatencyMS   int64     `json:"latency_ms"`
	Error       string    `json:"error,omitempty"`
}

// ServerRuntimeView is returned by GET /api/v1/servers.
type ServerRuntimeView struct {
	ID                string     `json:"id"`
	Name              string     `json:"name"`
	URL               string     `json:"url"`
	Protocol          string     `json:"protocol"`
	Enabled           bool       `json:"enabled"`
	Quarantined       bool       `json:"quarantined"`
	Connected         bool       `json:"connected"`
	Connecting        bool       `json:"connecting"`
	Status            string     `json:"status"`
	LastError         string     `json:"last_error,omitempty"`
	ToolCount         int        `json:"tool_count"`
	ReadOnlyToolCount int        `json:"readonly_tool_count"`
	Authenticated     bool       `json:"authenticated"`
	OAuthStatus       string     `json:"oauth_status"`
	TokenExpiresAt    *time.Time `json:"token_expires_at,omitempty"`
	CacheMode         string     `json:"cache_mode"`
}

type serverState struct {
	mu              sync.Mutex
	initMu          sync.Mutex
	enabled         bool
	connected       bool
	connecting      bool
	lastError       string
	upstreamSession string
	upstreamProto   string
	instructions    string
	hasResources    bool
	hasPrompts      bool
	toolCount       int
	readOnlyTools   map[string]bool
	lastConnectedAt time.Time
}

// Options configures the standalone MCPScope daemon.
type Options struct {
	ManifestPath          string
	StateDir              string
	ListenAddr            string        // overrides manifest.Broker.BaseURL host:port if set
	SocketPath            string        // overrides manifest.Broker.SocketPath if set
	WorktreeWatchInterval time.Duration // 0 => 2s default, <0 disables automatic worktree sync
}

// Daemon is MCPScope's standalone local loopback HTTP + Unix Domain Socket MCP proxy,
// OAuth 2.1 token coordinator, and two-tier RAM-only cache engine.
type Daemon struct {
	opts       Options
	instanceID string

	mu         sync.RWMutex
	manifest   *manifest.Manifest
	manifestMT time.Time
	states     map[string]*serverState

	oauth      *oauth.Manager
	cache      *cache.Cache
	httpClient *http.Client

	actMu    sync.Mutex
	activity []ActivityEvent

	tcpServer   *http.Server
	udsServer   *http.Server
	tcpLn       net.Listener
	udsLn       net.Listener
	socketPath  string
	listenURL   string
	watchCancel context.CancelFunc
	watchWG     sync.WaitGroup
}

// New constructs a standalone Daemon ready to Start.
func New(opts Options) (*Daemon, error) {
	if opts.ManifestPath == "" {
		opts.ManifestPath = manifest.DefaultManifestPath()
	}
	if opts.StateDir == "" {
		opts.StateDir = manifest.DefaultStateDir()
	}
	m, err := manifest.Load(opts.ManifestPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if manifest.LegacyHomePending(opts.ManifestPath) {
				return nil, errors.New("legacy MCPScope home detected, run mcpscope migrate-home before starting the daemon")
			}
			m = &manifest.Manifest{
				SchemaVersion: manifest.SchemaVersion,
				Broker:        manifest.DefaultBroker(),
				Servers:       map[string]manifest.ServerConfig{},
				Repos:         map[string]manifest.RepoConfig{},
			}
			if serr := manifest.Save(opts.ManifestPath, m); serr != nil {
				return nil, fmt.Errorf("initialize manifest: %w", serr)
			}
		} else {
			return nil, err
		}
	}

	store, err := oauth.NewStore(opts.StateDir)
	if err != nil {
		return nil, err
	}

	var idBytes [8]byte
	_, _ = rand.Read(idBytes[:])

	d := &Daemon{
		opts:       opts,
		instanceID: "mcpscope-" + hex.EncodeToString(idBytes[:]),
		manifest:   m,
		states:     map[string]*serverState{},
		oauth:      oauth.NewManager(store),
		cache: cache.New(cache.Config{
			MaxEntries:    m.Cache.MaxEntries,
			Tier1TTL:      time.Duration(m.Cache.Tier1TTLSec) * time.Second,
			Tier2TTL:      time.Duration(m.Cache.Tier2TTLSec) * time.Second,
			Tier2ReadOnly: m.Cache.Tier2ReadOnly,
		}),
		httpClient: &http.Client{Timeout: 45 * time.Second},
	}
	if fi, err := os.Stat(opts.ManifestPath); err == nil {
		d.manifestMT = fi.ModTime()
	}
	d.syncStatesLocked(m)

	d.oauth.OnAuthReady = func(serverID string) {
		d.cache.InvalidateServer(serverID)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = d.warmUpstreamTools(ctx, serverID)
	}

	return d, nil
}

// InstanceID returns this daemon's unique runtime fingerprint (returned in X-MCPScope-Instance).
func (d *Daemon) InstanceID() string { return d.instanceID }

// ListenURL returns the bound loopback HTTP base URL (e.g. http://127.0.0.1:8787).
func (d *Daemon) ListenURL() string { return d.listenURL }

// SocketPath returns the bound Unix Domain Socket path.
func (d *Daemon) SocketPath() string { return d.socketPath }

// Start binds both loopback TCP and the 0600 Unix Domain Socket and starts serving.
func (d *Daemon) Start() error {
	listenAddr := d.opts.ListenAddr
	if listenAddr == "" {
		u, err := url.Parse(d.manifest.Broker.BaseURL)
		if err != nil {
			return fmt.Errorf("parse broker.base_url: %w", err)
		}
		listenAddr = u.Host
	}
	host, _, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", listenAddr, err)
	}
	lowerHost := strings.ToLower(host)
	if lowerHost != "127.0.0.1" && lowerHost != "localhost" && lowerHost != "::1" {
		return fmt.Errorf("refusing non-loopback listen host %q", host)
	}

	tcpLn, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("listen tcp %s: %w", listenAddr, err)
	}
	d.tcpLn = tcpLn
	d.listenURL = "http://" + tcpLn.Addr().String()

	sockPath := d.opts.SocketPath
	if sockPath == "" {
		if d.manifest.Broker.SocketPath != "" && d.manifest.Broker.SocketPath != manifest.DefaultBroker().SocketPath {
			if exp, err := manifest.ExpandHome(d.manifest.Broker.SocketPath); err == nil {
				sockPath = exp
			}
		}
		if sockPath == "" {
			sockPath = manifest.SocketPath(d.opts.StateDir)
		}
	}
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		_ = tcpLn.Close()
		return err
	}
	_ = os.Remove(sockPath)
	udsLn, err := net.Listen("unix", sockPath)
	if err != nil {
		_ = tcpLn.Close()
		return fmt.Errorf("listen unix %s: %w", sockPath, err)
	}
	_ = os.Chmod(sockPath, 0o600)
	d.udsLn = udsLn
	d.socketPath = sockPath

	handler := d.routes()
	d.tcpServer = &http.Server{Handler: handler}
	d.udsServer = &http.Server{Handler: handler}

	go func() { _ = d.tcpServer.Serve(tcpLn) }()
	go func() { _ = d.udsServer.Serve(udsLn) }()

	// Warm any already-authenticated servers in the background on startup.
	go d.warmAllAuthenticated()
	// Watch managed repos' .git/worktrees so brand-new worktrees get stubs automatically.
	d.startWorktreeWatcher()
	return nil
}

// Shutdown gracefully stops both listeners, the worktree watcher, and zeroes RAM-only cache entries.
func (d *Daemon) Shutdown(ctx context.Context) error {
	d.stopWorktreeWatcher()
	d.cache.Clear()
	var errs []error
	if d.tcpServer != nil {
		if err := d.tcpServer.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if d.udsServer != nil {
		if err := d.udsServer.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if d.socketPath != "" {
		_ = os.Remove(d.socketPath)
	}
	return errors.Join(errs...)
}

func (d *Daemon) warmAllAuthenticated() {
	d.mu.RLock()
	var ids []string
	for name, srv := range d.manifest.Servers {
		if srv.Transport == "http" && srv.EffectiveAuthTier() == "broker" {
			bid := srv.EffectiveBrokerID(name)
			if authOK, _ := d.oauth.HasValidOrRefreshableToken(bid, srv.URL); authOK {
				ids = append(ids, bid)
			}
		}
	}
	d.mu.RUnlock()

	for _, id := range ids {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		_ = d.warmUpstreamTools(ctx, id)
		cancel()
	}
}

func (d *Daemon) maybeReloadManifest() {
	fi, err := os.Stat(d.opts.ManifestPath)
	if err != nil {
		return
	}
	d.mu.RLock()
	changed := fi.ModTime().After(d.manifestMT)
	d.mu.RUnlock()
	if !changed {
		return
	}
	_ = d.reloadManifest()
}

func (d *Daemon) reloadManifest() error {
	m, err := manifest.Load(d.opts.ManifestPath)
	if err != nil {
		return err
	}
	fi, _ := os.Stat(d.opts.ManifestPath)
	d.mu.Lock()
	d.manifest = m
	if fi != nil {
		d.manifestMT = fi.ModTime()
	}
	d.syncStatesLocked(m)
	d.mu.Unlock()
	d.cache.UpdateConfig(cache.Config{
		MaxEntries:    m.Cache.MaxEntries,
		Tier1TTL:      time.Duration(m.Cache.Tier1TTLSec) * time.Second,
		Tier2TTL:      time.Duration(m.Cache.Tier2TTLSec) * time.Second,
		Tier2ReadOnly: m.Cache.Tier2ReadOnly,
	})
	return nil
}

func (d *Daemon) syncStatesLocked(m *manifest.Manifest) {
	for name, srv := range m.Servers {
		if srv.Transport != "http" || srv.EffectiveAuthTier() != "broker" {
			continue
		}
		bid := srv.EffectiveBrokerID(name)
		if _, exists := d.states[bid]; !exists {
			d.states[bid] = &serverState{
				enabled:       true,
				readOnlyTools: map[string]bool{},
			}
		}
	}
}

func (d *Daemon) lookupBrokerServer(brokerID string) (manifest.ServerConfig, *serverState, bool) {
	d.maybeReloadManifest()
	d.mu.RLock()
	defer d.mu.RUnlock()
	for name, srv := range d.manifest.Servers {
		if srv.Transport == "http" && srv.EffectiveAuthTier() == "broker" && srv.EffectiveBrokerID(name) == brokerID {
			st := d.states[brokerID]
			if st == nil {
				st = &serverState{enabled: true, readOnlyTools: map[string]bool{}}
			}
			return srv, st, true
		}
	}
	return manifest.ServerConfig{}, nil, false
}

func (d *Daemon) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", d.handleHealthz)
	mux.HandleFunc("/api/v1/servers", d.handleServersCollection)
	mux.HandleFunc("/api/v1/servers/", d.handleServerAction)
	mux.HandleFunc("/api/v1/cache/stats", d.handleCacheStats)
	mux.HandleFunc("/api/v1/cache/clear", d.handleCacheClear)
	mux.HandleFunc("/api/v1/cache/mode", d.handleCacheMode)
	mux.HandleFunc("/api/v1/activity", d.handleActivity)
	mux.HandleFunc("/api/v1/reload", d.handleReload)
	mux.HandleFunc("/mcp/s/", d.handleMCPProxy)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-MCPScope-Instance", d.instanceID)
		mux.ServeHTTP(w, r)
	})
}

func (d *Daemon) handleHealthz(w http.ResponseWriter, r *http.Request) {
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"status":      "ok",
		"version":     DaemonVersion,
		"instance_id": d.instanceID,
	})
}

func (d *Daemon) handleServersCollection(w http.ResponseWriter, r *http.Request) {
	d.maybeReloadManifest()
	switch r.Method {
	case http.MethodGet:
		views := d.listServerViews()
		writeAPIJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"data": map[string]any{
				"servers":     views,
				"cache":       d.cache.Stats(),
				"instance_id": d.instanceID,
			},
		})
	case http.MethodPost:
		// Accept reload/idempotent registration for compatibility with `mcpscope broker sync`.
		_ = d.reloadManifest()
		writeAPIJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"data":    map[string]any{"reloaded": true},
		})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (d *Daemon) listServerViews() []ServerRuntimeView {
	d.mu.RLock()
	defer d.mu.RUnlock()

	type pair struct {
		bid string
		srv manifest.ServerConfig
	}
	var list []pair
	seen := map[string]bool{}
	for name, srv := range d.manifest.Servers {
		if srv.Transport != "http" || srv.EffectiveAuthTier() != "broker" {
			continue
		}
		bid := srv.EffectiveBrokerID(name)
		if seen[bid] {
			continue
		}
		seen[bid] = true
		list = append(list, pair{bid: bid, srv: srv})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].bid < list[j].bid })

	views := make([]ServerRuntimeView, 0, len(list))
	for _, p := range list {
		st := d.states[p.bid]
		enabled := true
		connected := false
		connecting := false
		lastErr := ""
		toolCount := 0
		roCount := 0
		if st != nil {
			st.mu.Lock()
			enabled = st.enabled
			connected = st.connected
			connecting = st.connecting
			lastErr = st.lastError
			toolCount = st.toolCount
			roCount = len(st.readOnlyTools)
			st.mu.Unlock()
		}
		authOK, exp := d.oauth.HasValidOrRefreshableToken(p.bid, p.srv.URL)
		oauthStatus := "sign_in_required"
		status := "pending auth"
		if !enabled {
			oauthStatus = "disabled"
			status = "disabled"
		} else if authOK {
			oauthStatus = "authenticated"
			if connected {
				status = "ready"
			} else if connecting {
				status = "connecting"
			} else {
				status = "authenticated"
			}
		}
		cm := p.srv.CacheMode
		if cm == "" {
			if d.cache.Stats().Tier2Enabled {
				cm = "read_only"
			} else {
				cm = "tier1_only"
			}
		}
		views = append(views, ServerRuntimeView{
			ID:                p.bid,
			Name:              p.bid,
			URL:               p.srv.URL,
			Protocol:          "streamable-http",
			Enabled:           enabled,
			Quarantined:       false,
			Connected:         connected && enabled,
			Connecting:        connecting,
			Status:            status,
			LastError:         lastErr,
			ToolCount:         toolCount,
			ReadOnlyToolCount: roCount,
			Authenticated:     authOK,
			OAuthStatus:       oauthStatus,
			TokenExpiresAt:    exp,
			CacheMode:         cm,
		})
	}
	return views
}

func (d *Daemon) handleServerAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/servers/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	id, err := url.PathUnescape(parts[0])
	if err != nil || id == "" {
		http.NotFound(w, r)
		return
	}
	action := parts[1]

	srv, st, ok := d.lookupBrokerServer(id)
	if !ok {
		writeAPIError(w, http.StatusNotFound, fmt.Sprintf("unknown broker server %q", id))
		return
	}

	switch action {
	case "disable":
		st.mu.Lock()
		st.enabled = false
		st.connected = false
		st.mu.Unlock()
		d.cache.InvalidateServer(id)
		writeAPIJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"id": id, "enabled": false}})
	case "enable":
		st.mu.Lock()
		st.enabled = true
		st.mu.Unlock()
		d.cache.InvalidateServer(id)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			_ = d.warmUpstreamTools(ctx, id)
		}()
		writeAPIJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"id": id, "enabled": true}})
	case "login":
		var body struct {
			NoBrowser bool `json:"no_browser"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		loginOpts := oauth.LoginOptions{NoBrowser: body.NoBrowser}
		if srv.OAuth != nil {
			loginOpts.ClientID = srv.OAuth.ClientID
			loginOpts.CallbackPort = srv.OAuth.CallbackPort
			loginOpts.CallbackPath = srv.OAuth.CallbackPath
			loginOpts.Scopes = srv.OAuth.Scopes
		}
		res, err := d.oauth.StartLoginWithOptions(r.Context(), id, srv.URL, loginOpts)
		if err != nil {
			writeAPIError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeAPIJSON(w, http.StatusOK, map[string]any{"success": true, "data": res})
	case "logout":
		if err := d.oauth.Logout(id, srv.URL); err != nil {
			writeAPIError(w, http.StatusInternalServerError, err.Error())
			return
		}
		st.mu.Lock()
		st.connected = false
		st.upstreamSession = ""
		st.toolCount = 0
		st.readOnlyTools = map[string]bool{}
		st.lastError = ""
		st.mu.Unlock()
		d.cache.InvalidateServer(id)
		writeAPIJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"id": id, "logged_out": true}})
	default:
		http.NotFound(w, r)
	}
}

func (d *Daemon) handleCacheStats(w http.ResponseWriter, r *http.Request) {
	writeAPIJSON(w, http.StatusOK, map[string]any{"success": true, "data": d.cache.Stats()})
}

func (d *Daemon) handleCacheClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	srvID := strings.TrimSpace(r.URL.Query().Get("server"))
	var cleared int
	if srvID != "" {
		cleared = d.cache.InvalidateServer(srvID)
	} else {
		cleared = d.cache.Clear()
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{"cleared": cleared, "stats": d.cache.Stats()},
	})
}

func (d *Daemon) handleCacheMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Tier2ReadOnly bool `json:"tier2_read_only"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	d.mu.Lock()
	d.manifest.Cache.Tier2ReadOnly = body.Tier2ReadOnly
	mCopy := *d.manifest
	d.mu.Unlock()
	_ = manifest.Save(d.opts.ManifestPath, &mCopy)
	d.cache.UpdateConfig(cache.Config{Tier2ReadOnly: body.Tier2ReadOnly})
	writeAPIJSON(w, http.StatusOK, map[string]any{"success": true, "data": d.cache.Stats()})
}

func (d *Daemon) handleActivity(w http.ResponseWriter, r *http.Request) {
	d.actMu.Lock()
	out := make([]ActivityEvent, len(d.activity))
	copy(out, d.activity)
	d.actMu.Unlock()
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{"activities": out},
	})
}

func (d *Daemon) handleReload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := d.reloadManifest(); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"reloaded": true}})
}

func (d *Daemon) recordActivity(ev ActivityEvent) {
	ev.Timestamp = time.Now().UTC()
	d.actMu.Lock()
	defer d.actMu.Unlock()
	d.activity = append(d.activity, ev)
	if len(d.activity) > 100 {
		d.activity = d.activity[len(d.activity)-100:]
	}
}

func writeAPIJSON(w http.ResponseWriter, status int, payload any) {
	var buf bytes.Buffer
	_ = json.NewEncoder(&buf).Encode(payload)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func writeAPIError(w http.ResponseWriter, status int, msg string) {
	writeAPIJSON(w, status, map[string]any{"success": false, "error": msg})
}
