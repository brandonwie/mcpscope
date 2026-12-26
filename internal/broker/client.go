package broker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/cache"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/version"
)

// Client speaks to MCPScope's built-in `mcpscope serve` daemon over its 0600 Unix
// Domain Socket (preferred) or loopback HTTP REST API.
type Client struct {
	BaseURL    string
	SocketPath string
	APIKey     string
	HTTPClient *http.Client
	Transport  string // "unix" or "http"
}

// ServerHealth mirrors optional nested health metadata.
type ServerHealth struct {
	Level   string `json:"level,omitempty"`
	Status  string `json:"status,omitempty"`
	Summary string `json:"summary,omitempty"`
	Action  string `json:"action,omitempty"`
}

// ServerStatus represents one remote server's live state in the local daemon.
type ServerStatus struct {
	ID                string        `json:"id"`
	Name              string        `json:"name"`
	URL               string        `json:"url,omitempty"`
	Protocol          string        `json:"protocol,omitempty"`
	Enabled           bool          `json:"enabled"`
	Quarantined       bool          `json:"quarantined"`
	Connected         bool          `json:"connected"`
	Connecting        bool          `json:"connecting"`
	Status            string        `json:"status"`
	LastError         string        `json:"last_error,omitempty"`
	ErrorCode         string        `json:"error_code,omitempty"`
	ToolCount         int           `json:"tool_count"`
	ReadOnlyToolCount int           `json:"readonly_tool_count"`
	Authenticated     bool          `json:"authenticated"`
	OAuthStatus       string        `json:"oauth_status,omitempty"`
	AccountStatus     string        `json:"account_status,omitempty"` // as oauth_status, but right also for a paused server
	CacheMode         string        `json:"cache_mode,omitempty"`
	Health            *ServerHealth `json:"health,omitempty"`
	TokenExpiresAt    *time.Time    `json:"token_expires_at,omitempty"`

	RefusedCall   *failure.RefusedCall `json:"refused_call,omitempty"` // of the last hour, at a server that needs no sign-in
	SignInUnknown bool                 `json:"sign_in_unknown"`        // nobody knows yet whether it needs one
}

// EffectiveOAuthStatus normalizes OAuth/connection state cleanly.
func (s ServerStatus) EffectiveOAuthStatus() string {
	if s.OAuthStatus != "" {
		return s.OAuthStatus
	}
	if !s.Enabled {
		return "disabled"
	}
	if s.Authenticated {
		return "authenticated"
	}
	if (s.Health != nil && s.Health.Status == "sign_in_required") ||
		s.ErrorCode == "MCPX_OAUTH_LOGIN_REQUIRED" ||
		strings.EqualFold(s.Status, "pending auth") {
		return "sign_in_required"
	}
	if s.Connecting {
		return "connecting"
	}
	if s.Connected {
		return "connected"
	}
	if s.Status != "" {
		return s.Status
	}
	return "unknown"
}

// AddServerRequest matches POST /api/v1/servers payload.
type AddServerRequest struct {
	Name        string `json:"name"`
	URL         string `json:"url,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	Enabled     *bool  `json:"enabled,omitempty"`
	Quarantined *bool  `json:"quarantined,omitempty"`
}

// SyncResult reports servers registered or reloaded in the daemon.
type SyncResult struct {
	Created []string `json:"created"`
	Skipped []string `json:"skipped"`
	Errors  []string `json:"errors,omitempty"`
}

// ActivityEvent is one sanitized runtime request trace. It shows neither the keys that MCPScope sent
// nor anything else that looks like a key.
type ActivityEvent struct {
	Timestamp   time.Time `json:"timestamp"`
	Server      string    `json:"server"`
	Repo        string    `json:"repo,omitempty"` // slug; empty on the legacy global route
	Method      string    `json:"method"`
	Tool        string    `json:"tool,omitempty"`
	CacheStatus string    `json:"cache_status,omitempty"`
	StatusCode  int       `json:"status_code"`
	LatencyMS   int64     `json:"latency_ms"`
	Error       string    `json:"error,omitempty"`
	Reason      string    `json:"reason,omitempty"`  // the error in words for a person
	Blocked     string    `json:"blocked,omitempty"` // why MCPScope itself refused: paused, off, signed_out or key_missing
}

// MaxAnswer is how large one answer of a server can be. The service reads no more of it.
const MaxAnswer = 16 << 20

// MCPProbeResult captures a direct Streamable HTTP loopback probe against a local MCP endpoint.
type MCPProbeResult struct {
	GatewayServerPresent bool     `json:"gateway_server_present,omitempty"`
	Endpoint             string   `json:"endpoint"`
	HTTPStatus           int      `json:"http_status"`
	InstanceHeader       string   `json:"instance_header,omitempty"`
	SessionID            string   `json:"session_id,omitempty"`
	ServerInfoName       string   `json:"server_info_name,omitempty"`
	ServerInfoVersion    string   `json:"server_info_version,omitempty"`
	ProtocolVersion      string   `json:"protocol_version,omitempty"`
	ToolCount            int      `json:"tool_count"`
	UpstreamToolCount    int      `json:"upstream_tool_count"`
	SampleTools          []string `json:"sample_tools,omitempty"`
	CacheHeader          string   `json:"cache_header,omitempty"`
	LatencyMS            int64    `json:"latency_ms"`
	Error                string   `json:"error,omitempty"`
}

type apiEnvelope struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
	Error   string          `json:"error,omitempty"`
	Message string          `json:"message,omitempty"`
}

// ErrStdioGrantRemoved signals that the daemon explicitly removed or no longer
// recognizes this repo/server stdio grant (as opposed to a daemon restart).
var ErrStdioGrantRemoved = errors.New("stdio grant removed")

type StdioGrant struct {
	Enabled    bool   `json:"enabled"`
	Killed     bool   `json:"killed"`
	Exposure   string `json:"exposure"`
	Generation uint64 `json:"generation"`
	Mode       string `json:"stdio_mode,omitempty"`
	Removed    bool   `json:"removed,omitempty"`
}

// WatchStdio consumes one admin-only SSE stream. Transient errors (dial failure,
// daemon restart EOF) return a non-removal error so callers can preserve offline
// policy, while HTTP 404 or an explicit removed event returns ErrStdioGrantRemoved.
func WatchStdio(ctx context.Context, socket, repo, server string, emit func(StdioGrant)) error {
	query := url.Values{"repo": {repo}, "server": {server}}.Encode()
	resp, err := openStream(ctx, socket, "/api/v1/events/stdio?"+query, time.Second)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ErrStdioGrantRemoved
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("stdio events returned HTTP %d", resp.StatusCode)
	}
	scan := bufio.NewScanner(resp.Body)
	for scan.Scan() {
		line, ok := strings.CutPrefix(scan.Text(), "data:")
		if !ok {
			continue
		}
		var g StdioGrant
		if err := json.Unmarshal([]byte(line), &g); err != nil {
			return fmt.Errorf("decode stdio grant: %w", err)
		}
		emit(g)
		if g.Removed {
			return ErrStdioGrantRemoved
		}
	}
	if err := scan.Err(); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}

// NewClient constructs a daemon client from manifest.BrokerConfig.
// Administrative traffic always uses the Unix socket.
func NewClient(cfg manifest.BrokerConfig) (*Client, error) {
	baseURL := strings.TrimRight(cfg.BaseURL, "/")
	if baseURL == "" {
		baseURL = manifest.DefaultBroker().BaseURL
	}
	if err := manifest.ValidateURL(baseURL, true); err != nil {
		return nil, fmt.Errorf("broker base_url invalid: %w", err)
	}
	sockPath, err := manifest.ExpandHome(cfg.SocketPath)
	if err != nil {
		return nil, err
	}
	if cfg.SocketPath == manifest.DefaultBroker().SocketPath || sockPath == "" {
		sockPath = manifest.SocketPath(manifest.DefaultStateDir())
	}
	apiKey := ""
	if cfg.APIKeyEnv != "" {
		apiKey = strings.TrimSpace(os.Getenv(cfg.APIKeyEnv))
	}

	c := &Client{BaseURL: baseURL, SocketPath: sockPath, APIKey: apiKey, Transport: "unix",
		HTTPClient: &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialSocket(ctx, sockPath, 3*time.Second)
			},
		}}}
	return c, nil
}

// dialSocket connects to the control socket.
func dialSocket(ctx context.Context, socket string, patience time.Duration) (net.Conn, error) {
	if err := manifest.CheckSocketPath(socket); err != nil {
		return nil, &net.OpError{Op: "dial", Net: "unix", Err: err} // as when nobody listens
	}
	return (&net.Dialer{Timeout: patience}).DialContext(ctx, "unix", socket)
}

func (c *Client) endpoint(path string) string {
	if c.Transport == "unix" {
		return "http://localhost" + path
	}
	return c.BaseURL + path
}

func (c *Client) doJSON(ctx context.Context, method, path string, body any, out any) error {
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint(path), bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.APIKey != "" {
		req.Header.Set("X-API-Key", c.APIKey)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 1000 { // the command that helps stands at the end
			msg = msg[:1000]
		}
		return fmt.Errorf("daemon %s %s returned HTTP %d: %s", method, path, resp.StatusCode, msg)
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}

	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err == nil && (env.Success || len(env.Data) > 0 || env.Error != "") {
		if !env.Success && env.Error != "" {
			return errors.New(env.Error)
		}
		if len(env.Data) > 0 {
			return json.Unmarshal(env.Data, out)
		}
	}
	return json.Unmarshal(raw, out)
}

// Health verifies the local daemon is reachable.
func (c *Client) Health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint("/healthz"), nil)
	if err != nil {
		return err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("healthz returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// ListServers returns all remote servers currently managed by the daemon.
func (c *Client) ListServers(ctx context.Context) ([]ServerStatus, error) {
	var resp struct {
		Servers []ServerStatus `json:"servers"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/servers", nil, &resp); err != nil {
		return nil, err
	}
	if resp.Servers == nil {
		return []ServerStatus{}, nil
	}
	return resp.Servers, nil
}

// AddServer registers a remote server (or triggers manifest reload on the built-in daemon).
func (c *Client) AddServer(ctx context.Context, req AddServerRequest) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/servers", req, nil)
}

// EnableServer lifts the kill switch for one server immediately.
func (c *Client) EnableServer(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/servers/"+url.PathEscape(id)+"/enable", nil, nil)
}

// DisableServer activates the instant kill switch for one server (zero git diff).
func (c *Client) DisableServer(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/servers/"+url.PathEscape(id)+"/disable", nil, nil)
}

// LoginServer starts browser OAuth 2.1 PKCE sign-in for one remote server.
func (c *Client) LoginServer(ctx context.Context, id string, noBrowser bool) (map[string]any, error) {
	var out map[string]any
	body := map[string]any{"no_browser": noBrowser}
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/servers/"+url.PathEscape(id)+"/login", body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) SetRepoServerEnabled(ctx context.Context, repoSlug, serverID string, enabled bool) error {
	return c.SetRepoServerState(ctx, repoSlug, serverID, enabled, "")
}

func (c *Client) SetRepoServerState(ctx context.Context, repoSlug, serverID string, enabled bool, exposure string) error {
	var body any
	if exposure != "" {
		body = map[string]string{"exposure": exposure}
	}
	action := "disable"
	if enabled {
		action = "enable"
	}
	return c.doJSON(ctx, http.MethodPost, "/api/v1/repos/"+url.PathEscape(repoSlug)+"/servers/"+url.PathEscape(serverID)+"/"+action, body, nil)
}

// LogoutServer clears stored encrypted tokens and cache for one server.
func (c *Client) LogoutServer(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/servers/"+url.PathEscape(id)+"/logout", nil, nil)
}

// CacheStats returns live RAM-only cache statistics from the daemon.
func (c *Client) CacheStats(ctx context.Context) (*cache.Stats, error) {
	var st cache.Stats
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/cache/stats", nil, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// ClearCache clears all (or one server's) RAM-only cached entries.
func (c *Client) ClearCache(ctx context.Context, serverID string) (int, error) {
	path := "/api/v1/cache/clear"
	if serverID != "" {
		path += "?server=" + url.QueryEscape(serverID)
	}
	var res struct {
		Cleared int `json:"cleared"`
	}
	if err := c.doJSON(ctx, http.MethodPost, path, nil, &res); err != nil {
		return 0, err
	}
	return res.Cleared, nil
}

// SetCacheMode enables or disables Tier 2 read-only tools/call caching live.
func (c *Client) SetCacheMode(ctx context.Context, tier2ReadOnly bool) (*cache.Stats, error) {
	var st cache.Stats
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/cache/mode", map[string]bool{"tier2_read_only": tier2ReadOnly}, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// Activity returns recent sanitized proxy request traces.
func (c *Client) Activity(ctx context.Context) ([]ActivityEvent, error) {
	var res struct {
		Activities []ActivityEvent `json:"activities"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/activity", nil, &res); err != nil {
		return nil, err
	}
	if res.Activities == nil {
		return []ActivityEvent{}, nil
	}
	return res.Activities, nil
}

// BackupsChanged tells readers that the list changed, even when the manifest stayed the same.
func (c *Client) BackupsChanged(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/backups/changed", nil, nil)
}

// ReloadAfterBackup reports the new backup in the same request as the settings change.
func (c *Client) ReloadAfterBackup(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/reload?backups=changed", nil, nil)
}

// Reload tells the running daemon to re-read manifest.json immediately.
func (c *Client) Reload(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/reload", nil, nil)
}

// SyncCatalog ensures every Tier-1 "broker" HTTP server in m is registered in the daemon.
func (c *Client) SyncCatalog(ctx context.Context, m *manifest.Manifest) (*SyncResult, error) {
	_ = c.Reload(ctx) // Hot-reload built-in daemon if supported.
	existing, err := c.ListServers(ctx)
	if err != nil {
		return nil, err
	}
	present := make(map[string]bool, len(existing))
	for _, s := range existing {
		present[s.Name] = true
		if s.ID != "" {
			present[s.ID] = true
		}
	}

	res := &SyncResult{
		Created: []string{},
		Skipped: []string{},
	}
	enabled := true
	quarantined := false
	names := make([]string, 0, len(m.Servers))
	for name := range m.Servers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		srv := m.Servers[name]
		if !srv.UsesDaemonProxy() {
			continue
		}
		brokerID := srv.EffectiveBrokerID(name)
		if present[brokerID] {
			res.Skipped = append(res.Skipped, brokerID)
			continue
		}
		err := c.AddServer(ctx, AddServerRequest{
			Name:        brokerID,
			URL:         srv.URL,
			Protocol:    "streamable-http",
			Enabled:     &enabled,
			Quarantined: &quarantined,
		})
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", brokerID, err))
			continue
		}
		res.Created = append(res.Created, brokerID)
	}
	return res, nil
}

// NameForAgents is the name that a server behind MCPScope has for an agent. A person can read it.
func NameForAgents(server string) string { return server + " (MCPScope)" }

// InfoForAgents is how such a server introduces itself in this version of the protocol.
func InfoForAgents(server, protocol string) map[string]string {
	info := map[string]string{"name": NameForAgents(server), "version": version.Version}
	if protocol >= "2025-06-18" { // the first one that has a title
		info["title"] = info["name"]
	}
	return info
}

// ProbeEndpointMCP sends a real Streamable HTTP MCP `initialize` + `tools/list` probe
// directly over loopback TCP to the exact rendered endpoint URL (never via UDS).
func ProbeEndpointMCP(ctx context.Context, endpointURL, localToken string) *MCPProbeResult {
	return probeEndpoint(ctx, endpointURL, localToken, "", "")
}

// ProbeEndpointMCPWithWorktree sends a Plane A probe carrying X-MCPScope-Worktree.
func ProbeEndpointMCPWithWorktree(ctx context.Context, endpointURL, localToken, worktree string) *MCPProbeResult {
	return probeEndpoint(ctx, endpointURL, localToken, "", worktree)
}

// ProbeGatewayMCP checks the fixed tool surface and the target's live membership.
func ProbeGatewayMCP(ctx context.Context, endpointURL, localToken, server string) *MCPProbeResult {
	return probeEndpoint(ctx, endpointURL, localToken, server, "")
}

// ProbeGatewayMCPWithWorktree checks the gateway carrying X-MCPScope-Worktree.
func ProbeGatewayMCPWithWorktree(ctx context.Context, endpointURL, localToken, server, worktree string) *MCPProbeResult {
	return probeEndpoint(ctx, endpointURL, localToken, server, worktree)
}

func probeEndpoint(ctx context.Context, endpointURL, localToken, server, worktree string) *MCPProbeResult {
	started := time.Now()
	res := &MCPProbeResult{Endpoint: endpointURL}

	if err := manifest.ValidateURL(endpointURL, true); err != nil {
		res.Error = fmt.Sprintf("refusing to probe non-loopback endpoint: %v", err)
		return res
	}
	httpClient := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	postRPC := func(sessID string, payload map[string]any) (*http.Response, []byte, error) {
		b, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(b))
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("X-MCPScope-Cache", "bypass") // an answer from the cache proves nothing about the server
		if localToken != "" {
			req.Header.Set("Authorization", "Bearer "+localToken)
		}
		if worktree != "" {
			req.Header.Set("X-MCPScope-Worktree", worktree)
		}
		if sessID != "" {
			req.Header.Set("Mcp-Session-Id", sessID)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			return nil, nil, err
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxAnswer+1))
		if err == nil && len(raw) > MaxAnswer {
			err = fmt.Errorf("the answer is larger than %d MB", MaxAnswer>>20)
		}
		return resp, raw, err
	}

	// 1. initialize
	initResp, initRaw, err := postRPC("", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-11-25",
			"capabilities":    map[string]any{},
			// Not mcpscope-verify: older versions say that, and the service gives them the older name.
			"clientInfo": map[string]any{"name": "mcpscope", "version": version.Version},
		},
	})
	if err != nil {
		res.Error = err.Error()
		res.LatencyMS = time.Since(started).Milliseconds()
		return res
	}
	res.HTTPStatus = initResp.StatusCode
	res.InstanceHeader = firstNonEmpty(initResp.Header.Get("X-MCPScope-Instance"), initResp.Header.Get("X-Mcpproxy-Instance"))
	res.SessionID = initResp.Header.Get("Mcp-Session-Id")
	if initResp.StatusCode != http.StatusOK {
		res.Error = fmt.Sprintf("initialize returned HTTP %d", initResp.StatusCode)
		res.LatencyMS = time.Since(started).Milliseconds()
		return res
	}

	initJSON := extractSSEOrJSON(initResp.Header.Get("Content-Type"), initRaw)
	var initDoc struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
			ServerInfo      struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(initJSON, &initDoc); err != nil {
		res.Error = fmt.Sprintf("decode initialize: %v", err)
		res.LatencyMS = time.Since(started).Milliseconds()
		return res
	}
	if initDoc.Error != nil {
		res.Error = initDoc.Error.Message
		res.LatencyMS = time.Since(started).Milliseconds()
		return res
	}
	if res.SessionID != "" {
		defer func() {
			req, e := http.NewRequestWithContext(ctx, http.MethodDelete, endpointURL, nil)
			if e != nil {
				return
			}
			req.Header.Set("Mcp-Session-Id", res.SessionID)
			req.Header.Set("X-MCPScope-Cache", "bypass") // the service knows a check by it
			if localToken != "" {
				req.Header.Set("Authorization", "Bearer "+localToken)
			}
			if worktree != "" {
				req.Header.Set("X-MCPScope-Worktree", worktree)
			}
			if resp, e := httpClient.Do(req); e == nil {
				resp.Body.Close()
			}
		}()
	}
	res.ProtocolVersion = initDoc.Result.ProtocolVersion
	res.ServerInfoName = initDoc.Result.ServerInfo.Name
	res.ServerInfoVersion = initDoc.Result.ServerInfo.Version

	// 2. notifications/initialized (best effort)
	_, _, _ = postRPC(res.SessionID, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})

	// 3. tools/list, with all its pages
	params, asked := map[string]any{}, map[string]bool{"": true}
	for more := true; more; {
		listResp, listRaw, err := postRPC(res.SessionID, map[string]any{
			"jsonrpc": "2.0",
			"id":      1 + len(asked),
			"method":  "tools/list",
			"params":  params,
		})
		res.LatencyMS = time.Since(started).Milliseconds()
		if err != nil {
			res.Error = err.Error()
			return res
		}
		res.CacheHeader = listResp.Header.Get("X-MCPScope-Cache")
		if listResp.StatusCode != http.StatusOK {
			res.Error = fmt.Sprintf("tools/list returned HTTP %d", listResp.StatusCode)
			return res
		}
		listJSON := extractSSEOrJSON(listResp.Header.Get("Content-Type"), listRaw)
		var listDoc struct {
			Result struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
				NextCursor json.RawMessage `json:"nextCursor"`
			} `json:"result"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(listJSON, &listDoc); err != nil {
			res.Error = fmt.Sprintf("decode tools/list: %v", err)
			return res
		}
		if listDoc.Error != nil {
			res.Error = listDoc.Error.Message
			return res
		}
		res.ToolCount += len(listDoc.Result.Tools)
		for _, t := range listDoc.Result.Tools {
			res.UpstreamToolCount++
			if len(res.SampleTools) < 6 {
				res.SampleTools = append(res.SampleTools, t.Name)
			}
		}
		// Some servers write null or an empty text behind the last page, and one can go round in circles.
		next := string(listDoc.Result.NextCursor)
		more = next != "null" && next != `""` && !asked[next]
		if more && len(asked) == 100 { // the service reads no more either
			res.Error = "the server has more than 100 pages of tools"
			return res
		}
		asked[next], params = true, map[string]any{"cursor": listDoc.Result.NextCursor}
	}
	if server == "" {
		return res
	}
	// Reset UpstreamToolCount for gateway probes — the 3 fixed meta-tools are
	// gateway plumbing, not upstream tools of the target server.
	metaTools := append([]string(nil), res.SampleTools...)
	res.UpstreamToolCount = 0
	res.SampleTools = nil
	if res.ServerInfoName != manifest.GatewayServerName || res.ToolCount != 3 ||
		!slices.Contains(metaTools, "mcpscope_list") ||
		!slices.Contains(metaTools, "mcpscope_search_tools") ||
		!slices.Contains(metaTools, "mcpscope_call_tool") {
		res.Error = "unexpected gateway identity or tool list"
		return res
	}
	resp, raw, err := postRPC(res.SessionID, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "mcpscope_list", "arguments": map[string]any{}},
	})
	res.LatencyMS = time.Since(started).Milliseconds()
	if err != nil {
		res.Error = err.Error()
		return res
	}
	var doc struct {
		Result struct {
			IsError           bool
			StructuredContent struct{ Servers []struct{ Server string } }
		}
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(extractSSEOrJSON(resp.Header.Get("Content-Type"), raw), &doc) != nil || doc.Result.IsError || doc.Result.StructuredContent.Servers == nil {
		res.Error = "invalid mcpscope_list response"
		return res
	}
	for _, entry := range doc.Result.StructuredContent.Servers {
		if entry.Server == server {
			res.GatewayServerPresent = true
			break
		}
	}
	if !res.GatewayServerPresent {
		return res
	}
	// Prove live upstream connectivity and populate real upstream tool count via mcpscope_search_tools.
	sResp, sRaw, err := postRPC(res.SessionID, map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/call",
		"params": map[string]any{"name": "mcpscope_search_tools", "arguments": map[string]any{"server": server, "limit": 50}},
	})
	res.LatencyMS = time.Since(started).Milliseconds()
	if err != nil {
		res.Error = err.Error()
		return res
	}
	var searchDoc struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			StructuredContent struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
				Matches       int               `json:"matches"`        // also the ones that found no place in Tools
				SkippedErrors map[string]string `json:"skipped_errors"` // why tools of a server are missing
			} `json:"structuredContent"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if sResp.StatusCode != http.StatusOK || json.Unmarshal(extractSSEOrJSON(sResp.Header.Get("Content-Type"), sRaw), &searchDoc) != nil {
		res.Error = "invalid mcpscope_search_tools response"
		return res
	}
	if searchDoc.Error != nil {
		res.Error = searchDoc.Error.Message
		return res
	}
	if searchDoc.Result.IsError {
		if len(searchDoc.Result.Content) > 0 && searchDoc.Result.Content[0].Text != "" {
			res.Error = searchDoc.Result.Content[0].Text
		} else {
			res.Error = "mcpscope_search_tools returned error"
		}
		return res
	}
	found := searchDoc.Result.StructuredContent
	res.UpstreamToolCount = max(found.Matches, len(found.Tools)) // an older service does not count them
	if why := found.SkippedErrors[server]; why != "" {
		res.Error = "MCPScope: " + why
	}
	for _, t := range found.Tools {
		if len(res.SampleTools) < 6 {
			res.SampleTools = append(res.SampleTools, t.Name)
		}
	}
	return res
}

func extractSSEOrJSON(ct string, body []byte) []byte {
	trimmed := bytes.TrimSpace(body)
	if !strings.Contains(strings.ToLower(ct), "text/event-stream") && !bytes.HasPrefix(trimmed, []byte("event:")) && !bytes.HasPrefix(trimmed, []byte("data:")) {
		return trimmed
	}
	var last []byte
	for line := range bytes.Lines(body) {
		if data, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			if d := bytes.TrimSpace(data); len(d) > 0 && d[0] == '{' {
				last = d
			}
		}
	}
	if len(last) > 0 {
		return last
	}
	return trimmed
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
