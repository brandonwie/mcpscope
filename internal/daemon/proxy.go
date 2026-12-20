package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/cache"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (d *Daemon) handleMCPProxy(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	slug, serverID, ok := manifest.ParseBrokerPath(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	key := scope{slug, serverID}
	srv, st, g, ok := d.lookup(key)
	if !ok {
		http.NotFound(w, r)
		return
	}
	var sess *session
	if ids := r.Header.Values("Mcp-Session-Id"); len(ids) > 0 {
		if len(ids) != 1 {
			http.NotFound(w, r)
			return
		}
		sess, ok = d.hub.use(ids[0], key, r.Method == http.MethodDelete)
		if !ok {
			http.NotFound(w, r)
			return
		}
	}
	switch r.Method {
	case http.MethodGet:
		d.hub.serve(d.root, w, r, key, sess)
		return
	case http.MethodDelete:
		if sess == nil {
			http.Error(w, "missing session", 400)
			return
		}
		w.WriteHeader(200)
		return
	case http.MethodPost:
	default:
		http.Error(w, "method not allowed", 405)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		writeRPCError(w, nil, -32700, "failed to read request body")
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeRPCError(w, nil, -32700, "invalid JSON-RPC payload")
		return
	}

	// Notifications (no ID) get fast 202 Accepted.
	if len(req.ID) == 0 || string(bytes.TrimSpace(req.ID)) == "null" {
		if req.Method == "notifications/tools/list_changed" {
			d.cache.InvalidateServer(serverID)
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}

	if req.Method == "ping" {
		writeRPCResult(w, req.ID, []byte(`{}`))
		return
	}

	timeout := 60 * time.Second
	if req.Method == "tools/call" {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	stop := context.AfterFunc(g.ctx, cancel)
	defer stop()
	if g.ctx.Err() != nil {
		cancel()
	}
	r = r.WithContext(ctx)
	enabled := g.enabled && g.ctx.Err() == nil
	authOK, _ := d.oauth.HasValidOrRefreshableToken(serverID, srv.URL)

	// Handle `initialize` directly so we always stamp serverInfo.name="mcpscope"
	// and never trigger 401 OAuth storms when kill-switched or awaiting login.
	if req.Method == "initialize" {
		var initParams struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &initParams)
		proto := negotiateProtocol(initParams.ProtocolVersion)

		var instructions string
		var hasResources, hasPrompts bool
		if enabled && authOK {
			_ = d.ensureUpstreamSession(r.Context(), serverID, srv, st)
			st.mu.Lock()
			instructions = st.instructions
			hasResources = st.hasResources
			hasPrompts = st.hasPrompts
			st.mu.Unlock()
		}
		caps := map[string]any{
			"tools": map[string]any{"listChanged": true},
		}
		if hasResources {
			caps["resources"] = map[string]any{}
		}
		if hasPrompts {
			caps["prompts"] = map[string]any{}
		}
		resObj := map[string]any{
			"protocolVersion": proto,
			"capabilities":    caps,
			"serverInfo": map[string]any{
				"name":    "mcpscope",
				"version": DaemonVersion,
			},
		}
		if instructions != "" {
			resObj["instructions"] = instructions
		}
		resBytes, _ := json.Marshal(resObj)
		sid := d.hub.create(key, proto)
		w.Header().Set("Mcp-Session-Id", sid)
		w.Header().Set("X-MCPScope-Cache", "SKIP")
		writeRPCResult(w, req.ID, resBytes)
		d.recordActivity(ActivityEvent{
			Server: serverID, Method: req.Method, CacheStatus: "SKIP",
			StatusCode: http.StatusOK, LatencyMS: time.Since(started).Milliseconds(),
		})
		return
	}

	// Zero-storm kill-switch / unsigned-in policy:
	// Return HTTP 200 with empty tools/resources/prompts so Claude Code never triggers
	// 401 OAuth storms or writes stale mcp-needs-auth-cache.json blockers!
	if !enabled || !authOK {
		reason := fmt.Sprintf("MCPScope: server %q requires sign-in. Open MCPScope in your menu bar -> Accounts -> Sign In.", serverID)
		if !enabled {
			reason = fmt.Sprintf("MCPScope: server %q is currently disabled. Re-enable it in MCPScope.", serverID)
		}
		switch req.Method {
		case "tools/list":
			w.Header().Set("X-MCPScope-Cache", "SKIP")
			writeRPCResult(w, req.ID, []byte(`{"tools":[]}`))
		case "resources/list":
			writeRPCResult(w, req.ID, []byte(`{"resources":[]}`))
		case "resources/templates/list":
			writeRPCResult(w, req.ID, []byte(`{"resourceTemplates":[]}`))
		case "prompts/list":
			writeRPCResult(w, req.ID, []byte(`{"prompts":[]}`))
		case "tools/call":
			errPayload, _ := json.Marshal(map[string]any{
				"isError": true,
				"content": []map[string]string{{"type": "text", "text": reason}},
			})
			writeRPCResult(w, req.ID, errPayload)
		default:
			writeRPCError(w, req.ID, -32001, reason)
		}
		d.recordActivity(ActivityEvent{
			Server: serverID, Method: req.Method, CacheStatus: "SKIP",
			StatusCode: http.StatusOK, LatencyMS: time.Since(started).Milliseconds(), Error: reason,
		})
		return
	}

	bypass := strings.EqualFold(r.Header.Get("X-MCPScope-Cache"), "bypass")
	accountBinding := oauth.BindingKey(serverID, srv.URL)
	st.mu.Lock()
	protoVer := st.upstreamProto
	if protoVer == "" {
		protoVer = "2025-11-25"
	}
	st.mu.Unlock()

	// Tier 1 Discovery Metadata Cache (default ON for tools/list, resources/list, prompts/list).
	if isTier1Method(req.Method) && srv.CacheMode != "off" {
		canonParams := canonicalJSON(req.Params)
		key := cache.BuildScopedKey(slug, g.policyGen, st.accountGen, serverID, accountBinding, protoVer, req.Method, canonParams)
		resBytes, cacheSt, callErr := d.cache.GetOrLoad(
			r.Context(), serverID, cache.Tier1Discovery, key, true, bypass,
			func(ctx context.Context) ([]byte, bool, time.Duration, error) {
				rawRes, err := d.forwardUpstreamRPC(ctx, serverID, srv, st, req.Method, req.Params)
				if err != nil {
					return nil, false, 0, err
				}
				if req.Method == "tools/list" {
					d.updateReadOnlyIndex(st, rawRes)
				}
				return rawRes, true, extractTTL(rawRes), nil
			},
		)
		w.Header().Set("X-MCPScope-Cache", cacheSt)
		if callErr != nil {
			d.recordActivity(ActivityEvent{
				Server: serverID, Method: req.Method, CacheStatus: cacheSt,
				StatusCode: http.StatusOK, LatencyMS: time.Since(started).Milliseconds(), Error: callErr.Error(),
			})
			writeUpstreamError(w, req.ID, callErr)
			return
		}
		writeRPCResult(w, req.ID, resBytes)
		d.recordActivity(ActivityEvent{
			Server: serverID, Method: req.Method, CacheStatus: cacheSt,
			StatusCode: http.StatusOK, LatencyMS: time.Since(started).Milliseconds(),
		})
		return
	}

	// Tier 2 Opt-In Read-Only tools/call Cache + Write-Invalidation Barrier.
	if req.Method == "tools/call" {
		var callParams struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		_ = json.Unmarshal(req.Params, &callParams)
		toolName := callParams.Name

		st.mu.Lock()
		isReadOnly := st.readOnlyTools[toolName]
		st.mu.Unlock()

		// Write-invalidation barrier: ANY non-read-only tool call clears Tier 2 entries for this server!
		if !isReadOnly {
			d.cache.InvalidateServerTier2(serverID)
			defer d.cache.InvalidateServerTier2(serverID)
			rawRes, callErr := d.forwardUpstreamRPC(r.Context(), serverID, srv, st, req.Method, req.Params)
			w.Header().Set("X-MCPScope-Cache", "BYPASS")
			if callErr != nil {
				d.recordActivity(ActivityEvent{
					Server: serverID, Method: req.Method, Tool: toolName, CacheStatus: "BYPASS",
					StatusCode: http.StatusOK, LatencyMS: time.Since(started).Milliseconds(), Error: callErr.Error(),
				})
				writeUpstreamError(w, req.ID, callErr)
				return
			}
			writeRPCResult(w, req.ID, rawRes)
			d.recordActivity(ActivityEvent{
				Server: serverID, Method: req.Method, Tool: toolName, CacheStatus: "BYPASS",
				StatusCode: http.StatusOK, LatencyMS: time.Since(started).Milliseconds(),
			})
			return
		}

		// Read-only tool: serve from Tier 2 if enabled globally or per-server (and not "off");
		// otherwise record Shadow Mode hit telemetry while still calling upstream.
		serveTier2 := (d.cache.Stats().Tier2Enabled || srv.CacheMode == "read_only") && srv.CacheMode != "off"
		canonParams := canonicalJSON(req.Params)
		key := cache.BuildScopedKey(slug, g.policyGen, st.accountGen, serverID, accountBinding, protoVer, "tools/call:"+toolName, canonParams)
		resBytes, cacheSt, callErr := d.cache.GetOrLoad(
			r.Context(), serverID, cache.Tier2ReadOnly, key, serveTier2, bypass,
			func(ctx context.Context) ([]byte, bool, time.Duration, error) {
				rawRes, err := d.forwardUpstreamRPC(ctx, serverID, srv, st, req.Method, req.Params)
				if err != nil {
					return nil, false, 0, err
				}
				return rawRes, !isToolResultError(rawRes), 0, nil
			},
		)
		w.Header().Set("X-MCPScope-Cache", cacheSt)
		if callErr != nil {
			d.recordActivity(ActivityEvent{
				Server: serverID, Method: req.Method, Tool: toolName, CacheStatus: cacheSt,
				StatusCode: http.StatusOK, LatencyMS: time.Since(started).Milliseconds(), Error: callErr.Error(),
			})
			writeUpstreamError(w, req.ID, callErr)
			return
		}
		writeRPCResult(w, req.ID, resBytes)
		d.recordActivity(ActivityEvent{
			Server: serverID, Method: req.Method, Tool: toolName, CacheStatus: cacheSt,
			StatusCode: http.StatusOK, LatencyMS: time.Since(started).Milliseconds(),
		})
		return
	}

	// All other MCP methods pass straight through with OAuth bearer injection.
	rawRes, callErr := d.forwardUpstreamRPC(r.Context(), serverID, srv, st, req.Method, req.Params)
	w.Header().Set("X-MCPScope-Cache", "SKIP")
	if callErr != nil {
		d.recordActivity(ActivityEvent{
			Server: serverID, Method: req.Method, CacheStatus: "SKIP",
			StatusCode: http.StatusOK, LatencyMS: time.Since(started).Milliseconds(), Error: callErr.Error(),
		})
		writeUpstreamError(w, req.ID, callErr)
		return
	}
	writeRPCResult(w, req.ID, rawRes)
	d.recordActivity(ActivityEvent{
		Server: serverID, Method: req.Method, CacheStatus: "SKIP",
		StatusCode: http.StatusOK, LatencyMS: time.Since(started).Milliseconds(),
	})
}

func (d *Daemon) warmUpstreamTools(ctx context.Context, serverID string) error {
	srv, st, enabled, ok := d.lookupServer(serverID)
	if !ok || !enabled {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if st.ctx != nil {
		stop := context.AfterFunc(st.ctx, cancel)
		defer stop()
	}
	st.mu.Lock()
	st.connecting = true
	st.mu.Unlock()
	defer func() {
		st.mu.Lock()
		st.connecting = false
		st.mu.Unlock()
	}()

	if err := d.ensureUpstreamSession(ctx, serverID, srv, st); err != nil {
		return err
	}
	st.mu.Lock()
	proto := st.upstreamProto
	st.mu.Unlock()
	key := cache.BuildScopedKey("", 0, st.accountGen, serverID, oauth.BindingKey(serverID, srv.URL), proto, "tools/list", []byte("{}"))
	_, _, err := d.cache.GetOrLoad(ctx, serverID, cache.Tier1Discovery, key, true, srv.CacheMode == "off", func(ctx context.Context) ([]byte, bool, time.Duration, error) {
		raw, err := d.forwardUpstreamRPC(ctx, serverID, srv, st, "tools/list", []byte("{}"))
		if err == nil {
			d.updateReadOnlyIndex(st, raw)
		}
		return raw, true, extractTTL(raw), err
	})
	return err
}

func (d *Daemon) ensureUpstreamSession(ctx context.Context, serverID string, srv manifest.ServerConfig, st *serverState) error {
	st.initMu.Lock()
	defer st.initMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}

	st.mu.Lock()
	hasSess := st.connected
	st.mu.Unlock()
	if hasSess {
		return nil
	}

	initParams := json.RawMessage(`{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"mcpscope","version":"0.2.0"}}`)
	raw, sessID, err := d.postUpstreamOnce(ctx, serverID, srv, "", "initialize", initParams, false)
	if err != nil {
		st.mu.Lock()
		st.connected = false
		st.lastError = err.Error()
		st.mu.Unlock()
		return err
	}

	var initRes struct {
		ProtocolVersion string                     `json:"protocolVersion"`
		Instructions    string                     `json:"instructions"`
		Capabilities    map[string]json.RawMessage `json:"capabilities"`
	}
	_ = json.Unmarshal(raw, &initRes)

	// Send notifications/initialized (best effort, ignoring 202/204).
	_ = d.postUpstreamNotification(ctx, serverID, srv, sessID, "notifications/initialized")

	st.mu.Lock()
	st.upstreamSession = sessID
	if initRes.ProtocolVersion != "" {
		st.upstreamProto = initRes.ProtocolVersion
	} else {
		st.upstreamProto = "2025-11-25"
	}
	st.instructions = initRes.Instructions
	st.hasResources = initRes.Capabilities != nil && len(initRes.Capabilities["resources"]) > 0 && string(initRes.Capabilities["resources"]) != "null"
	st.hasPrompts = initRes.Capabilities != nil && len(initRes.Capabilities["prompts"]) > 0 && string(initRes.Capabilities["prompts"]) != "null"
	st.connected = true
	st.lastError = ""
	st.lastConnectedAt = time.Now()
	proto := st.upstreamProto
	st.mu.Unlock()

	// One upstream listener per negotiated session, independent of individual
	// downstream request contexts. The global grant ends on kill, logout or removal.
	if st.stopStream != nil {
		st.stopStream()
		st.stopStream = nil
	}
	var tools struct{ ListChanged bool }
	if json.Unmarshal(initRes.Capabilities["tools"], &tools) == nil && tools.ListChanged {
		d.mu.RLock()
		if st == d.states[serverID] && !d.kills[serverID] {
			parent := st.ctx
			if parent == nil {
				parent = d.root
			}
			streamCtx, stop := context.WithCancel(parent)
			st.stopStream = stop
			go d.listenUpstream(streamCtx, serverID, srv.URL, sessID, proto)
		}
		d.mu.RUnlock()
	}
	return nil
}

func (d *Daemon) forwardUpstreamRPC(ctx context.Context, serverID string, srv manifest.ServerConfig, st *serverState, method string, params json.RawMessage) (json.RawMessage, error) {
	if err := d.ensureUpstreamSession(ctx, serverID, srv, st); err != nil {
		return nil, err
	}
	st.mu.Lock()
	sessID := st.upstreamSession
	st.mu.Unlock()

	raw, newSess, err := d.postUpstreamOnce(ctx, serverID, srv, sessID, method, params, false)
	if err != nil {
		// If upstream session expired (404/400), re-initialize once and retry.
		if errors.Is(err, errSessionExpired) {
			st.mu.Lock()
			st.upstreamSession = ""
			st.connected = false
			st.mu.Unlock()
			if ierr := d.ensureUpstreamSession(ctx, serverID, srv, st); ierr != nil {
				return nil, ierr
			}
			st.mu.Lock()
			sessID = st.upstreamSession
			st.mu.Unlock()
			raw, newSess, err = d.postUpstreamOnce(ctx, serverID, srv, sessID, method, params, false)
		}
	}
	if err != nil {
		st.mu.Lock()
		st.lastError = err.Error()
		st.mu.Unlock()
		return nil, err
	}
	st.mu.Lock()
	if newSess != "" {
		st.upstreamSession = newSess
	}
	st.connected = true
	st.lastError = ""
	st.mu.Unlock()
	return raw, nil
}

var errSessionExpired = errors.New("upstream mcp session expired")

type upstreamRPCError struct {
	Code    int
	Message string
}

func (e *upstreamRPCError) Error() string {
	return fmt.Sprintf("upstream RPC error %d: %s", e.Code, e.Message)
}

func writeUpstreamError(w http.ResponseWriter, id json.RawMessage, err error) {
	var rpcErr *upstreamRPCError
	if errors.As(err, &rpcErr) && rpcErr.Code != 0 {
		writeRPCError(w, id, rpcErr.Code, rpcErr.Message)
		return
	}
	writeRPCError(w, id, -32002, err.Error())
}

func (d *Daemon) postUpstreamOnce(ctx context.Context, serverID string, srv manifest.ServerConfig, sessID, method string, params json.RawMessage, refreshed bool) (json.RawMessage, string, error) {
	tok, err := d.oauth.GetValidToken(ctx, serverID, srv.URL, refreshed)
	if err != nil {
		return nil, "", err
	}
	if len(bytes.TrimSpace(params)) == 0 {
		params = json.RawMessage(`{}`)
	}
	rpcID := d.rpcSeq.Add(1)
	envelope := map[string]any{
		"jsonrpc": "2.0",
		"id":      rpcID,
		"method":  method,
		"params":  json.RawMessage(params),
	}
	payload, _ := json.Marshal(envelope)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, bytes.NewReader(payload))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+tok)
	if sessID != "" {
		req.Header.Set("Mcp-Session-Id", sessID)
	}

	resp, err := d.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized && !refreshed {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return d.postUpstreamOnce(ctx, serverID, srv, sessID, method, params, true)
	}
	if (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusBadRequest) && sessID != "" {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, "", errSessionExpired
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 240))
		return nil, "", fmt.Errorf("upstream %s HTTP %d: %s", serverID, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	newSess := resp.Header.Get("Mcp-Session-Id")
	rpcResp, err := d.readRPC(resp, serverID, rpcID)
	if err != nil {
		return nil, newSess, err
	}
	if rpcResp.Error != nil {
		return nil, newSess, &upstreamRPCError{Code: rpcResp.Error.Code, Message: rpcResp.Error.Message}
	}
	return rpcResp.Result, newSess, nil
}

func (d *Daemon) postUpstreamNotification(ctx context.Context, serverID string, srv manifest.ServerConfig, sessID, method string) error {
	tok, err := d.oauth.GetValidToken(ctx, serverID, srv.URL, false)
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+tok)
	if sessID != "" {
		req.Header.Set("Mcp-Session-Id", sessID)
	}
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return nil
}

// scanEvents yields complete SSE data records without waiting for the stream to close.
func scanEvents(body io.Reader, visit func([]byte) bool) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), 16<<20)
	var event bytes.Buffer
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			if event.Len() > 0 && visit(event.Bytes()) {
				return nil
			}
			event.Reset()
		} else if data, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			if event.Len()+len(data) > 16<<20 {
				return errors.New("upstream SSE event too large")
			}
			event.Write(bytes.TrimPrefix(data, []byte(" ")))
			event.WriteByte('\n')
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if event.Len() > 0 && visit(event.Bytes()) {
		return nil
	}
	return io.EOF
}

func (d *Daemon) listenUpstream(ctx context.Context, id, endpoint, sid, proto string) {
	backoff := 2 * time.Second
	forceRefresh := false
	for ctx.Err() == nil {
		token, err := d.oauth.GetValidToken(ctx, id, endpoint, forceRefresh)
		forceRefresh = false
		if err != nil {
			return
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return
		}
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("MCP-Protocol-Version", proto)
		if sid != "" {
			req.Header.Set("Mcp-Session-Id", sid)
		}
		resp, err := d.httpClient.Do(req)
		if err == nil {
			switch {
			case resp.StatusCode == http.StatusUnauthorized:
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				resp.Body.Close()
				forceRefresh = true
				continue
			case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed:
				resp.Body.Close()
				return
			case resp.StatusCode == http.StatusOK && strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream"):
				backoff = 2 * time.Second
				_ = scanEvents(resp.Body, func(data []byte) bool {
					var msg struct{ Method string }
					if json.Unmarshal(data, &msg) == nil && msg.Method == "notifications/tools/list_changed" && ctx.Err() == nil {
						d.upstreamChanged(id)
					}
					return false
				})
				resp.Body.Close()
			case resp.StatusCode >= 500:
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				resp.Body.Close()
			default:
				resp.Body.Close()
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
			if backoff < 30*time.Second {
				backoff *= 2
				if backoff > 30*time.Second {
					backoff = 30 * time.Second
				}
			}
		}
	}
}

func (d *Daemon) upstreamChanged(id string) {
	d.cache.InvalidateServer(id)
	d.hub.broadcast(scope{server: id})
}

func (d *Daemon) readRPC(resp *http.Response, serverID string, id int64) (rpcResponse, error) {
	var result rpcResponse
	want := strconv.FormatInt(id, 10)
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		err := scanEvents(resp.Body, func(data []byte) bool {
			var msg struct {
				rpcResponse
				Method string
			}
			if json.Unmarshal(data, &msg) != nil {
				return false
			}
			if msg.Method == "notifications/tools/list_changed" {
				d.upstreamChanged(serverID)
			}
			if msg.Method != "" || string(msg.ID) != want {
				return false
			}
			result = msg.rpcResponse
			return true
		})
		if err != nil {
			return result, fmt.Errorf("reading upstream SSE response %d: %w", id, err)
		}
	} else {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&result); err != nil {
			return result, fmt.Errorf("decode upstream JSON-RPC: %w", err)
		}
		if string(result.ID) != want {
			return result, errors.New("unexpected upstream JSON-RPC ID")
		}
	}
	if result.Error == nil && len(result.Result) == 0 {
		return result, errors.New("missing upstream JSON-RPC result")
	}
	return result, nil
}

func (d *Daemon) updateReadOnlyIndex(st *serverState, rawToolsResult []byte) {
	var doc struct {
		Tools []struct {
			Name        string `json:"name"`
			Annotations *struct {
				ReadOnlyHint    *bool `json:"readOnlyHint"`
				DestructiveHint *bool `json:"destructiveHint"`
			} `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(rawToolsResult, &doc); err != nil {
		return
	}
	ro := make(map[string]bool)
	for _, t := range doc.Tools {
		if t.Annotations != nil && t.Annotations.ReadOnlyHint != nil && *t.Annotations.ReadOnlyHint {
			if t.Annotations.DestructiveHint == nil || !*t.Annotations.DestructiveHint {
				ro[t.Name] = true
			}
		}
	}
	st.mu.Lock()
	st.toolCount = len(doc.Tools)
	st.readOnlyTools = ro
	st.mu.Unlock()
}

func isTier1Method(method string) bool {
	switch method {
	case "tools/list", "resources/list", "resources/templates/list", "prompts/list":
		return true
	default:
		return false
	}
}

func isToolResultError(raw []byte) bool {
	var doc struct {
		IsError bool `json:"isError"`
	}
	return json.Unmarshal(raw, &doc) == nil && doc.IsError
}

func extractTTL(raw []byte) time.Duration {
	var doc struct {
		TTLMS int64 `json:"ttlMs"`
	}
	if json.Unmarshal(raw, &doc) == nil && doc.TTLMS > 0 {
		d := time.Duration(doc.TTLMS) * time.Millisecond
		if d > 30*time.Minute {
			return 30 * time.Minute
		}
		return d
	}
	return 0
}

func canonicalJSON(raw json.RawMessage) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []byte("{}")
	}
	var v any
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return trimmed
	}
	if v == nil {
		return []byte("{}")
	}
	// Strip null cursor/meta fields so Claude (`{}`) and Codex (`{"cursor":null}` or `null`)
	// share the exact same Tier 1 tools/list cache key!
	if obj, ok := v.(map[string]any); ok {
		for k, val := range obj {
			if val == nil {
				delete(obj, k)
			}
		}
	}
	out, err := json.Marshal(v) // Go's encoding/json deterministically sorts map keys!
	if err != nil {
		return trimmed
	}
	return out
}

func negotiateProtocol(clientVer string) string {
	switch clientVer {
	case "2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05":
		return clientVer
	default:
		return "2025-11-25"
	}
}

func writeRPCResult(w http.ResponseWriter, id json.RawMessage, result json.RawMessage) {
	resp := rpcResponse{JSONRPC: "2.0", ID: id, Result: result}
	var buf bytes.Buffer
	_ = json.NewEncoder(&buf).Encode(resp)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func writeRPCError(w http.ResponseWriter, id json.RawMessage, code int, msg string) {
	resp := rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
	var buf bytes.Buffer
	_ = json.NewEncoder(&buf).Encode(resp)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}
