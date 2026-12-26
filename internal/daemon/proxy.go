package daemon

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/cache"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/stdio"
	"github.com/brandonwie/mcpscope/internal/version"
)

// proxyMemory is what the proxy knows besides the state of each server. The zero value is ready.
type proxyMemory struct {
	userPath stdio.UserPath
	retries  retries
	refused  learned[int64] // the credentialStamp of a refused sign-in, see setRefused
	open     learned[openAnswer]
	saver    saver
	// kept has the servers whose last error is the answer to a request such as tools/call. No check
	// makes such a request, so only an agent can show that it works again. Guarded by Daemon.mu.
	kept map[*serverState]bool
	// lists has the tool lists that came in pages so far, see tools.go. Guarded by Daemon.mu.
	lists map[*serverState]*toolList
	// whole has the last whole lists of each server, by the place where a local one runs, see quiet.go. And
	// questions has what the service knows about asking for the tools. Guarded by Daemon.mu.
	whole     map[*serverState]map[place]wholeLists
	questions map[*serverState]map[place]*toolQuestions
	askers    sync.Map // by progressOf, see server_messages.go
	// For tests. Zero stands for requestLimit, searchLimit, agentPatience, longestCheck and 2s stream pause.
	listLimit, searchLimit, patience, handshakeLimit, streamPause time.Duration
}

func (p *proxyMemory) keep(st *serverState) { p.kept = remember(p.kept, st, true) }

// remember stores value for a server. It also forgets the servers that somebody reset or removed.
func remember[V any](memory map[*serverState]V, st *serverState, value V) map[*serverState]V {
	if memory == nil {
		memory = map[*serverState]V{}
	}
	maps.DeleteFunc(memory, func(old *serverState, _ V) bool { return old.ctx.Err() != nil })
	memory[st] = value
	return memory
}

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
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (d *Daemon) readMCP(w http.ResponseWriter, r *http.Request, key scope) (rpcRequest, bool) {
	var sess *session
	var ok bool
	if ids := r.Header.Values("Mcp-Session-Id"); len(ids) > 0 {
		if len(ids) != 1 {
			http.NotFound(w, r)
			return rpcRequest{}, false
		}
		sess, ok = d.hub.use(ids[0], key, r.Method)
		if !ok {
			http.NotFound(w, r)
			return rpcRequest{}, false
		}
	}
	switch r.Method {
	case http.MethodGet:
		d.hub.serve(d.root, w, r, key, sess)
		return rpcRequest{}, false
	case http.MethodDelete:
		if sess == nil {
			http.Error(w, "missing session", 400)
			return rpcRequest{}, false
		}
		w.WriteHeader(200)
		return rpcRequest{}, false
	case http.MethodPost:
	default:
		http.Error(w, "method not allowed", 405)
		return rpcRequest{}, false
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, broker.MaxAnswer))
	if err != nil {
		writeRPCError(w, nil, -32700, "failed to read request body")
		return rpcRequest{}, false
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeRPCError(w, nil, -32700, "invalid JSON-RPC payload")
		return rpcRequest{}, false
	}

	// Notifications (no ID) get 202 Accepted.
	if len(req.ID) == 0 || string(bytes.TrimSpace(req.ID)) == "null" {
		switch {
		case key.server != gatewayScopeID && req.Method == "notifications/tools/list_changed":
			d.toolsChanged(key.server)
		case sess != nil && req.Method == "notifications/cancelled":
			// Let the call pass the cancellation on before acknowledging it. A server that
			// never answers must not hold up the agent either.
			if done := sess.calls.Cancel(req.Params); done != nil {
				select {
				case <-done:
				case <-r.Context().Done():
				case <-time.After(time.Second):
				}
			}
		}
		w.WriteHeader(http.StatusAccepted)
		return rpcRequest{}, false
	}

	switch req.Method {
	case "ping":
		writeRPCResult(w, req.ID, []byte(`{}`))
		return rpcRequest{}, false
	case "server/discover", "subscriptions/listen":
		// These are about the endpoint of the agent, and that is this service. A server that knows
		// the protocol revision of these methods would answer in its place. The agent would then
		// listen to that server, and never hear about a switch.
		writeRPCError(w, req.ID, -32601, "method not found")
		return rpcRequest{}, false
	}

	return req, true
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
	if !ok || (srv.Transport == "stdio" && !srv.UsesDaemonStdio()) {
		http.NotFound(w, r)
		return
	}
	target := upstream{key: key, srv: srv, st: st, g: g}
	if srv.UsesDaemonStdio() {
		if target.worktree, ok = d.worktreeOf(w, r, slug); !ok {
			return
		}
	}
	req, ok := d.readMCP(w, r, key)
	if !ok {
		return
	}
	ctx, done := d.hub.begin(r, req.ID)
	defer done()
	ctx, w, end := withAsker(ctx, w, r, req.Params)
	defer end()
	timeout := requestLimit
	if req.Method == "tools/call" {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ctx, release := g.bind(ctx)
	defer release()
	enabled := g.enabled && g.exposure == "native" && g.ctx.Err() == nil
	authOK, _, _ := d.serverAuthState(serverID, srv)
	target.account = d.account(serverID, srv)
	ev := ActivityEvent{Server: serverID, Repo: slug, Method: req.Method, CacheStatus: "SKIP"}

	// Handle `initialize` directly so we always stamp our own serverInfo
	// and never trigger 401 OAuth storms when kill-switched or awaiting login.
	if req.Method == "initialize" {
		var instructions string
		var hasResources, hasPrompts bool
		if enabled && authOK && srv.Transport == "http" {
			err := d.connect(ctx, target)
			d.lookAfter(target, started, err)
			st.mu.Lock()
			instructions = st.instructions
			hasResources = st.hasResources
			hasPrompts = st.hasPrompts
			st.mu.Unlock()
		} else if srv.UsesDaemonStdio() {
			hasResources = true
			hasPrompts = true
		}
		d.initializeMCP(w, key, req, started, instructions, hasResources, hasPrompts)
		d.recordRPC(ev, started)
		return
	}

	// Zero-storm kill-switch / unsigned-in policy:
	// Return HTTP 200 with empty tools/resources/prompts so Claude Code never triggers
	// 401 OAuth storms or writes stale mcp-needs-auth-cache.json blockers!
	if !enabled || !authOK {
		d.refuse(w, req, ev, d.blocked(key, srv, "native"), started)
		return
	}

	bypass, worktree := bypassed(r), r.Header.Get(worktreeHeader)
	if atStart(req) && !bypass {
		d.answerList(ctx, w, target, r.Header.Get("Mcp-Session-Id"), worktree, req, ev, started)
		return
	}
	if srv.UsesDaemonStdio() {
		release, err := d.attachStdio(&target, worktree)
		if err != nil {
			d.finishRPC(w, target, req, ev, started, nil, err)
			return
		}
		defer release()
	}
	if req.Method == "tools/call" {
		var params struct{ Name string }
		_ = json.Unmarshal(req.Params, &params)
		d.callUpstreamTool(ctx, w, target, req, params.Name, bypass, started)
		return
	}
	var raw json.RawMessage
	var err error
	if isTier1Method(req.Method) {
		raw, ev.CacheStatus, err = d.callUpstreamToolsList(ctx, target, req, bypass)
	} else {
		raw, err = d.forwardGranted(ctx, target, req)
	}
	d.finishRPC(w, target, req, ev, started, raw, err)
}

// bypassed reports whether a command of MCPScope checks a server and wants the answer of the server
// itself, not one from the cache.
func bypassed(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("X-MCPScope-Cache"), "bypass")
}

func (d *Daemon) initializeMCP(w http.ResponseWriter, key scope, req rpcRequest, started time.Time, instructions string, hasResources, hasPrompts bool) {
	var initParams struct {
		ProtocolVersion string `json:"protocolVersion"`
		ClientInfo      struct{ Name string }
	}
	_ = json.Unmarshal(req.Params, &initParams)
	proto := stdio.NegotiateProtocol(initParams.ProtocolVersion)

	info := map[string]string{"name": manifest.GatewayServerName, "version": version.Version}
	// An older `mcpscope verify`, which calls itself mcpscope-verify, knows no other name.
	if key.server != gatewayScopeID && initParams.ClientInfo.Name != "mcpscope-verify" {
		info = broker.InfoForAgents(d.describe(key.server).Name, proto)
	}

	caps := map[string]any{
		"tools":        map[string]any{"listChanged": true},
		"experimental": stdio.Experimental,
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
		"serverInfo":      info,
	}
	if instructions != "" {
		resObj["instructions"] = instructions
	}
	resBytes, _ := json.Marshal(resObj)
	// Serialize session creation with scope retirement, even if a client
	// delayed sending the initialize body while the gateway was turned off.
	d.mu.RLock()
	if key.server == gatewayScopeID && !d.gateways[key.repo] {
		d.mu.RUnlock()
		w.WriteHeader(http.StatusNotFound)
		return
	}
	sid := d.hub.create(key, proto)
	d.mu.RUnlock()
	d.hub.waited(sid, time.Since(started))
	w.Header().Set("Mcp-Session-Id", sid)
	w.Header().Set("X-MCPScope-Cache", "SKIP")
	writeRPCResult(w, req.ID, resBytes)
}

// A cache flight outlives its first client. Always bind the loader itself
// to the grant as well, so revocation still cancels the upstream HTTP request.
func (g grant) bind(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(g.ctx, cancel)
	if g.ctx.Err() != nil {
		cancel()
	}
	return ctx, func() { stop(); cancel() }
}

// upstream is a server as one request reaches it. The st of a local server ends with its process
// child, and local is what stays.
type upstream struct {
	child    *stdio.Client
	local    *serverState
	worktree string // the folder where it runs
	key      scope
	srv      manifest.ServerConfig
	st       *serverState
	g        grant
	check    bool   // the service asks, and not an agent
	listing  bool   // the request is a part of a list that the service reads, see learnList
	writes   bool   // the request can change something at the server
	tool     string // that the request calls, or empty
	account  int64  // the one that was signed in when the request came, so nobody gets an answer for another one
	// epoch is the one of the cache when the service asked for a tool list, see trust.
	epoch *uint64
}

func (u upstream) cacheKey(method string, params json.RawMessage) string {
	u.st.mu.Lock()
	proto := u.st.upstreamProto
	u.st.mu.Unlock()
	if proto == "" {
		proto = "2025-11-25"
	}
	account := oauth.BindingKey(u.key.server, u.srv.URL) + strconv.FormatInt(u.account, 10)
	return cache.BuildScopedKey(u.key.repo, u.g.policyGen, u.st.accountGen, u.key.server, account, proto, method, canonicalJSON(params))
}

func (d *Daemon) forwardGranted(ctx context.Context, u upstream, req rpcRequest) (json.RawMessage, error) {
	ctx, cancel := u.g.bind(ctx)
	defer cancel()
	var raw json.RawMessage
	var err error
	if u.child != nil {
		raw, err = d.callLocal(ctx, u, req)
	} else {
		raw, err = d.forwardUpstreamRPC(ctx, u, req)
	}
	if u.g.ctx.Err() != nil {
		return nil, context.Canceled
	}
	return raw, err
}

// callLocal asks the process of a local server. A process that failed is often gone before
// somebody looks at the status, so the server itself keeps the error until a request works.
func (d *Daemon) callLocal(ctx context.Context, u upstream, req rpcRequest) (json.RawMessage, error) {
	params, done := d.followProgress(ctx, u.key.server, req.Params)
	defer done()
	reply, err := u.child.Call(ctx, stdio.Message{Method: req.Method, Params: params})
	if err != nil {
		if errors.Is(err, stdio.ErrTooLarge) {
			return nil, err
		}
		if u.child.Started() {
			err = lostAnswer{err}
		}
		if u.g.ctx.Err() == nil { // else its process had to end
			d.failed(u.key.server, u.local, err, nil)
		}
		return nil, err
	}
	d.changeServer(u.key.server, u.st, func() {
		u.st.connected = true
		u.st.lastConnectedAt = time.Now()
	})
	if len(reply.Error) > 0 {
		rpcErr := &upstreamRPCError{Message: "an error without a text"}
		_ = json.Unmarshal(reply.Error, rpcErr)
		if req.Method != "tools/list" && !rpcErr.aboutTheRequest() {
			d.failed(u.key.server, u.local, rpcErr, nil)
		}
		return nil, rpcErr
	}
	if req.Method != "tools/list" {
		d.works(u, req.Method)
	}
	return reply.Result, nil
}

// works ends the problem of a server that answered. A check only asks for the tools, so it does not end
// the problem of another request.
func (d *Daemon) works(u upstream, method string) {
	st, home := u.home()
	var missing bool
	d.changeServer(u.key.server, st, func() {
		// A prompt or a call of one of the remaining tools says nothing about the missing page.
		missing = method != "tools/list" && strings.HasPrefix(st.lastError, incompleteList)
		if !missing && (!u.check || !d.proxy.kept[st]) {
			st.lastError = ""
		}
		if asked := d.proxy.questions[st][home]; asked != nil && asked.now != nil {
			asked.now.late = false
		}
	})
	if !missing {
		d.proxy.retries.answered(u.key.server)
	}
}

// failed keeps err as the last error of server id and makes the other changes that belong to it.
// A request that was cancelled says nothing about the server: an agent gave up, or somebody turned
// the server off. Then the error before it stays.
func (d *Daemon) failed(id string, st *serverState, err error, also func()) {
	if errors.Is(err, context.Canceled) {
		return
	}
	text := clip(failure.Clean(err.Error()))
	if failure.SignInRefused(text) {
		d.mu.RLock()
		srv, now := st.srv, d.states[id]
		d.mu.RUnlock()
		if now == st { // else somebody signed in again, and nobody refused that sign-in
			d.setRefused(id, d.credentialStamp(id, srv))
			if open, _ := d.withoutSignIn(id, srv); open {
				d.settle(id, srv, st, nil)
			}
		}
	}
	d.changeServer(id, st, func() {
		st.lastError = text
		delete(d.proxy.kept, st)
		if also != nil {
			also()
		}
	})
	var rest time.Duration
	var status *statusError
	if errors.As(err, &status) {
		rest = status.rest
	}
	if rest == 0 && strings.Contains(text, "HTTP 429") { // the server or its sign-in got too many requests
		rest = busyRest
	}
	d.proxy.retries.failed(id, rest)
}

// lookAfter plans a check after an agent waited in vain for a remote server. An agent has less patience
// than the service, so a server that hangs causes no error here.
func (d *Daemon) lookAfter(u upstream, started time.Time, err error) {
	waited := time.Since(started)
	if errors.Is(err, context.DeadlineExceeded) { // nobody stopped the request
		waited = requestLimit
	} else if !errors.Is(err, context.Canceled) {
		return
	}
	if u.g.ctx.Err() == nil && u.child == nil {
		d.proxy.retries.gaveUp(u.key.server, waited)
	}
}

// All discovery methods share the Tier 1 policy and account epochs.
func (d *Daemon) callUpstreamToolsList(ctx context.Context, u upstream, req rpcRequest, bypass bool) (json.RawMessage, string, error) {
	if err := u.g.ctx.Err(); err != nil {
		return nil, "SKIP", err
	}
	epoch := d.cache.Epoch(u.key.server)
	u.epoch = &epoch
	key := u.cacheKey(req.Method, req.Params)
	var params struct{ Cursor json.RawMessage }
	_ = json.Unmarshal(req.Params, &params)
	cursor := cursorOf(params.Cursor)
	load := func(ctx context.Context) ([]byte, bool, time.Duration, error) {
		if req.Method == "tools/list" && cursor == "" {
			defer d.asks(u)()
		}
		began := time.Now()
		raw, err := d.forwardGranted(ctx, u, req)
		if req.Method == "tools/list" {
			raw = stdio.WithoutTasks(raw) // the service offers no tasks, see initializeMCP
			if err = d.learnTools(u, cursor, raw, err); err != nil {
				raw = nil
			}
		} else if atStart(req) {
			d.keepPrompts(u, raw, time.Since(began) >= d.agentLimit())
		}
		var refusal *upstreamRPCError
		if cursor != "" && (errors.As(err, &refusal) || errors.Is(err, errBadToolPage)) {
			// The server can have forgotten this cursor since a page with it came into the cache. With
			// that page every agent would end here again.
			d.cache.InvalidateServer(u.key.server)
		}
		return raw, true, extractTTL(raw), err
	}
	raw, status, err := d.cache.GetOrLoad(ctx, u.key.server, cache.Tier1Discovery, key, true, bypass || u.srv.CacheMode == "off", load)
	if u.g.ctx.Err() != nil {
		return nil, status, context.Canceled
	}
	if status == "HIT" && req.Method == "tools/list" && !u.listing {
		d.learnCached(u, cursor, raw)
	}
	return raw, status, err
}

// readTool calls a tool that only reads. The answer can come from the cache or belong to an equal call. sent reports whether
// this one went to the server.
func (d *Daemon) readTool(ctx context.Context, u upstream, req rpcRequest, bypass bool) (raw json.RawMessage, status string, sent bool, err error) {
	serve := (d.cache.Stats().Tier2Enabled || u.srv.CacheMode == "read_only") && u.srv.CacheMode != "off"
	key := u.cacheKey("tools/call:"+u.tool, withoutMeta(req.Params))
	var loads atomic.Bool
	load := func(ctx context.Context) ([]byte, bool, time.Duration, error) {
		loads.Store(true)
		result, err := d.forwardGranted(ctx, u, req)
		return result, !isToolResultError(result), 0, err
	}
	raw, status, err = d.cache.GetOrLoad(ctx, u.key.server, cache.Tier2ReadOnly, key, serve, bypass, load)
	return raw, status, loads.Load(), err
}

// withoutMeta drops _meta from tool call parameters for the cache key, because agents put a
// different call or turn ID there on each call. The forwarded request still carries _meta.
func withoutMeta(params json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(params, &fields) != nil || fields["_meta"] == nil {
		return params
	}
	delete(fields, "_meta")
	raw, err := json.Marshal(fields)
	if err != nil {
		return params
	}
	return raw
}

func (d *Daemon) callUpstreamTool(ctx context.Context, w http.ResponseWriter, u upstream, req rpcRequest, tool string, bypass bool, started time.Time) {
	ev := ActivityEvent{Server: u.key.server, Repo: u.key.repo, Method: req.Method, Tool: tool, CacheStatus: "BYPASS"}
	if u.g.exposure == "gateway" {
		ev.Method = "gateway/tools/call"
	}
	// Hints affect caching only. Unknown tools also pass through the write barrier.
	u.tool, u.writes = tool, !d.onlyReads(u, tool)
	var raw json.RawMessage
	var err error
	sent := false
	if !u.writes {
		raw, ev.CacheStatus, sent, err = d.readTool(ctx, u, req, bypass)
		// The tools can change meanwhile, and then the answer to another call is not enough.
		u.writes = u.g.ctx.Err() == nil && !d.onlyReads(u, tool)
	}
	if u.writes {
		d.cache.InvalidateServerTier2(u.key.server)
		if !sent {
			raw, err = d.forwardGranted(ctx, u, req)
			ev.CacheStatus = "BYPASS"
		}
		d.cache.InvalidateServerTier2(u.key.server)
	}
	d.finishRPC(w, u, req, ev, started, raw, err)
}

// finishRPC answers the agent and records the request. With raw and err, the agent does not hear of err.
func (d *Daemon) finishRPC(w http.ResponseWriter, u upstream, req rpcRequest, ev ActivityEvent, started time.Time, raw json.RawMessage, err error) {
	if u.g.ctx.Err() != nil { // somebody turned the server off meanwhile
		r := d.blocked(u.key, u.srv, u.g.exposure)
		r.sent = u.writes
		d.refuse(w, req, ev, r, started)
		return
	}
	d.lookAfter(u, started, err)
	var r *refused
	if errors.As(err, &r) {
		d.refuse(w, req, ev, r, started)
		return
	}
	w.Header().Set("X-MCPScope-Cache", ev.CacheStatus)
	var words failure.Words
	if err != nil {
		words, _ = d.inWords(u.key.server, err)
		ev.Error, ev.Reason = err.Error(), words.Cause
		if u.writes && errors.As(err, new(lostAnswer)) {
			words = mayHaveWorked(words)
		}
	}
	if err != nil && raw == nil {
		writeUpstreamError(w, req.ID, err, words)
	} else {
		writeRPCResult(w, req.ID, raw)
	}
	d.recordRPC(ev, started)
}

// warmUpstreamTools connects to a server and counts its tools, so that the status knows both
// before an agent asks.
func (d *Daemon) warmUpstreamTools(ctx context.Context, serverID string) error {
	srv, st, enabled, ok := d.lookupServer(serverID)
	if !ok || !enabled || !srv.UsesDaemonProxy() {
		return nil
	}
	if _, unknown := d.withoutSignIn(serverID, srv); unknown {
		return d.ask(ctx, serverID)
	}
	if signedIn, _, _ := d.serverAuthState(serverID, srv); !signedIn {
		return nil
	}
	ctx, done := st.connects(ctx)
	defer done()
	_, err := d.readServer(ctx, serverID, srv, st)
	return err
}

// connects shows st as connecting until done, and ends ctx with the state.
func (st *serverState) connects(ctx context.Context) (_ context.Context, done func()) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(st.ctx, cancel)
	show := func(connecting bool) {
		st.mu.Lock()
		defer st.mu.Unlock()
		st.connecting = connecting
	}
	show(true)
	return ctx, func() { show(false); stop(); cancel() }
}

// readServer connects to a server and reads its tools. Only the server knows how many pages its list
// has. So each answer has its own limit, and the whole list has the one of allTools.
func (d *Daemon) readServer(ctx context.Context, serverID string, srv manifest.ServerConfig, st *serverState) ([]gatewayTool, error) {
	u := upstream{key: scope{server: serverID}, srv: srv, st: st, g: grant{ctx: st.ctx}, check: true, listing: true, account: d.account(serverID, srv)}
	first, cancel := context.WithTimeout(ctx, d.checkTime())
	defer cancel()
	if _, _, err := d.ensureUpstreamSession(first, u); err != nil {
		return nil, err
	}
	return d.allTools(ctx, u, true)
}

// handshake is what MCPScope tells every server about itself.
var handshake, _ = json.Marshal(map[string]any{
	"protocolVersion": "2025-11-25",
	"capabilities":    struct{}{},
	"clientInfo":      map[string]string{"name": "mcpscope", "version": version.Version},
})

// ensureUpstreamSession connects to a server when that is not done. It returns the session, which can be empty, and the revision
// of the standard. Whoever looks for them only later can find that another request ended the session in between.
func (d *Daemon) ensureUpstreamSession(ctx context.Context, u upstream) (sessID, proto string, err error) {
	serverID, srv, st := u.key.server, u.srv, u.st
	unlock, err := st.lockInit(ctx)
	if err != nil {
		return "", "", err
	}
	defer unlock()

	st.mu.Lock()
	hasSess := st.connected
	sessID, proto = st.upstreamSession, st.upstreamProto
	st.mu.Unlock()
	if hasSess {
		return sessID, proto, nil
	}

	defer d.asks(u)()
	// Bound the handshake so a 5-minute tool call cannot hold everyone else behind one hung greeting.
	initCtx, cancel := context.WithTimeout(ctx, cmp.Or(d.proxy.handshakeLimit, longestCheck))
	defer cancel()
	raw, sessID, err := d.postUpstreamOnce(initCtx, serverID, srv, "", "", "initialize", handshake, "")
	var initRes struct {
		ProtocolVersion string                     `json:"protocolVersion"`
		Instructions    string                     `json:"instructions"`
		Capabilities    map[string]json.RawMessage `json:"capabilities"`
	}
	_ = json.Unmarshal(raw, &initRes)

	proto = cmp.Or(initRes.ProtocolVersion, "2025-11-25")
	if err == nil { // a server can still refuse the account or drop the connection here
		err = d.postUpstreamNotification(initCtx, serverID, srv, sessID, proto, rpcRequest{JSONRPC: "2.0", Method: "notifications/initialized"})
	}
	if err != nil {
		d.failed(serverID, st, err, func() { st.connected = false })
		return "", "", err
	}
	tells := false // when a list changes
	for _, kind := range []string{"tools", "prompts", "resources"} {
		var list struct{ ListChanged bool }
		_ = json.Unmarshal(initRes.Capabilities[kind], &list)
		tells = tells || list.ListChanged
	}
	d.changeServer(serverID, st, func() {
		st.upstreamSession = sessID
		st.upstreamProto = proto
		st.instructions = initRes.Instructions
		st.hasResources = initRes.Capabilities != nil && len(initRes.Capabilities["resources"]) > 0 && string(initRes.Capabilities["resources"]) != "null"
		st.hasPrompts = initRes.Capabilities != nil && len(initRes.Capabilities["prompts"]) > 0 && string(initRes.Capabilities["prompts"]) != "null"
		st.listChanged = tells
		st.connected = true
		if !u.listing && !d.proxy.kept[st] && !strings.HasPrefix(st.lastError, incompleteList) {
			st.lastError = ""
		}
		st.lastConnectedAt = time.Now()
	})

	d.listen(serverID, srv, st)
	return sessID, proto, nil
}

// listen starts the one upstream listener of a negotiated session. It does not depend on the requests
// of agents, and ends with the state: on kill, logout or removal. It needs st.lockInit.
func (d *Daemon) listen(serverID string, srv manifest.ServerConfig, st *serverState) {
	if st.stopStream != nil {
		st.stopStream()
		st.stopStream = nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if !st.listChanged || st != d.states[serverID] || d.kills[serverID] {
		return
	}
	streamCtx, stop := context.WithCancel(st.ctx)
	st.stopStream = stop
	go d.listenUpstream(streamCtx, serverID, srv, st.upstreamSession, st.upstreamProto)
}

func (d *Daemon) forwardUpstreamRPC(ctx context.Context, u upstream, req rpcRequest) (json.RawMessage, error) {
	serverID, srv, st, began := u.key.server, u.srv, u.st, time.Now()
	sessID, proto, err := d.ensureUpstreamSession(ctx, u)
	if err != nil {
		return nil, err
	}
	params, done := d.followProgress(ctx, serverID, req.Params)
	defer done()
	raw, newSess, err := d.postUpstreamOnce(ctx, serverID, srv, sessID, proto, req.Method, params, "")
	if err != nil {
		// If upstream session expired, re-initialize once and retry.
		if errors.Is(err, errSessionExpired) {
			d.changeServer(serverID, st, func() {
				if st.upstreamSession == sessID { // else another request has begun the next one already
					st.upstreamSession = ""
					st.connected = false
				}
			})
			d.toolsChanged(serverID) // the server told the old session what changes, and not the next one
			if sessID, proto, err = d.ensureUpstreamSession(ctx, u); err != nil {
				return nil, err
			}
			if u.epoch != nil { // this list comes from the new session
				*u.epoch = d.cache.Epoch(serverID)
			}
			raw, newSess, err = d.postUpstreamOnce(ctx, serverID, srv, sessID, proto, req.Method, params, "")
		}
	}
	if newSess != "" && newSess != sessID { // the server goes on in another session by itself
		d.changeServer(serverID, st, func() { st.upstreamSession = newSess })
		d.toolsChanged(serverID)
	}
	var refusal *upstreamRPCError
	if errors.As(err, &refusal) && (req.Method == "tools/list" || refusal.aboutTheRequest()) || errors.Is(err, stdio.ErrTooLarge) {
		return nil, err
	}
	var stranger *strangerRefused
	if errors.As(err, &stranger) && req.Method != "tools/list" {
		if refusal := d.refusedCall(ctx, u, req.Method, stranger.status); refusal != nil {
			return nil, refusal
		}
	}
	if err != nil && !isAnswer(err) && isTier1Method(req.Method) && d.newerList(u, began) {
		// The server has answered somebody else since then, so this says nothing about the server of now.
		return nil, fmt.Errorf("%w: %w", context.Canceled, err)
	}
	if err != nil {
		d.failed(serverID, st, err, func() {
			if req.Method != "tools/list" && isAnswer(err) {
				d.proxy.keep(st)
			}
		})
		return nil, err
	}
	d.setRefused(serverID, 0)
	d.changeServer(serverID, st, func() { st.callWorks(req.Method, u.tool) })
	if req.Method != "tools/list" {
		d.works(u, req.Method)
	}
	return raw, nil
}

// isAnswer reports whether err is an answer of the server, and no problem on the way to it.
func isAnswer(err error) bool {
	var status *statusError
	var refusal *upstreamRPCError
	return errors.As(err, &status) || errors.As(err, &refusal) || errors.Is(err, errSessionExpired) || errors.Is(err, stdio.ErrTooLarge) || failure.NotMCP(err.Error())
}

// signInMissing reports that the server refused a request because nobody is signed in there. A new
// token cannot help then.
func signInMissing(srv manifest.ServerConfig, resp *http.Response) bool {
	return srv.EffectiveAuthTier() == "broker" && resp.Request.Header.Get("Authorization") == "" &&
		(resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden)
}

var errSessionExpired = errors.New("upstream mcp session expired")

// sessionGone finds the words with which servers say HTTP 400 for a session that they do not know any more. The standard has
// HTTP 404 for that, but servers with an older kit say "Bad Request: No valid session ID provided" or "Bad Request: Server not
// initialized" after each restart, and the service would never get out of that.
var sessionGone = regexp.MustCompile(`(?i)\b(no|no valid|no active|no such|not a valid|invalid|unknown|missing|expired) (mcp[ -])?session\b` +
	`|\bsession\b[^.]{0,60}\b(not found|not valid|invalid|unknown|missing|expired|required|terminated|no longer|does not exist)\b|\bserver not initialized\b`)

// httpRefusal is the error of a request that a server did not take, or nil when it took it. With HTTP 400 most servers say what is
// wrong like in any other error, and that is for the agent. The same request would get the same answer again.
func httpRefusal(resp *http.Response, serverID, sessID string, keys []string) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	refusal := &statusError{serverID, resp.StatusCode, restOf(resp.Header)}
	switch resp.StatusCode {
	case http.StatusNotFound:
		if sessID != "" {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			return errSessionExpired
		}
	case http.StatusBadGateway, http.StatusGatewayTimeout, 524: // Something in front of the server got no answer. Cloudflare says 524
		return lostAnswer{refusal}
	case http.StatusBadRequest:
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		var answer struct{ Error *rpcError }
		var said *upstreamRPCError
		if json.Unmarshal(text, &answer) == nil && answer.Error != nil && answer.Error.Code != 0 {
			said = answer.Error.fromServer(keys)
			text = []byte(said.Message)
		}
		if sessID != "" && sessionGone.Match(text) && (said == nil || !said.aboutTheRequest()) {
			return errSessionExpired
		}
		if said != nil {
			return said
		}
	}
	return refusal
}

// statusError is an answer with an HTTP status that is no success.
type statusError struct {
	server string
	status int
	rest   time.Duration // how long the server wants no more requests, or zero when it does not say so
}

func (e *statusError) Error() string { return fmt.Sprintf("upstream %s HTTP %d", e.server, e.status) }

// passes reports that the server had no time for the request or has a problem. The same request can get
// another answer soon.
func (e *statusError) passes() bool {
	return e.status >= 500 || slices.Contains([]int{http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests}, e.status)
}

// busyRest is for a server that got too many requests and does not say how long it needs.
const busyRest = 5 * time.Minute

// restOf reads how long a server wants no more requests: some seconds, or until a date. A very long
// time ends sooner, because the status does not learn anything new about the server before.
func restOf(answer http.Header) time.Duration {
	value := answer.Get("Retry-After")
	rest, err := time.ParseDuration(value + "s")
	if at, notDate := http.ParseTime(value); err != nil && notDate == nil {
		rest = time.Until(at)
	}
	return max(0, min(rest, time.Hour))
}

type upstreamRPCError struct {
	Code    int
	Message string
	Data    json.RawMessage // what is wrong with the request, in the words of the server for the agent. No other text has it
}

// fromServer is the error of a server without the keys that it got.
func (e *rpcError) fromServer(keys []string) *upstreamRPCError {
	return &upstreamRPCError{Code: e.Code, Message: failure.Hide(e.Message, keys...), Data: hide(e.Data, keys)}
}

// hide does the same as failure.Hide in each text of a JSON value.
func hide(raw json.RawMessage, keys []string) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if dec.Decode(&value) != nil {
		return nil
	}
	clean, _ := json.Marshal(hideIn(value, keys))
	return clean
}

func hideIn(value any, keys []string) any {
	switch value := value.(type) {
	case string:
		return failure.Hide(value, keys...)
	case json.Number:
		if text := failure.Hide(value.String(), keys...); text != value.String() {
			return text
		}
	case []any:
		for i := range value {
			value[i] = hideIn(value[i], keys)
		}
	case map[string]any:
		clean := make(map[string]any, len(value))
		for name, field := range value {
			clean[failure.Hide(name, keys...)] = hideIn(field, keys)
		}
		return clean
	}
	return value
}

func (e *upstreamRPCError) Error() string {
	return fmt.Sprintf("upstream RPC error %d: %s", e.Code, e.Message)
}

// aboutTheRequest reports that the server does not know the method or the resource, or that the
// parameters are wrong. That is an answer for the agent. Nothing is wrong with the server.
func (e *upstreamRPCError) aboutTheRequest() bool {
	return slices.Contains([]int{-32601, -32602, -32002}, e.Code)
}

// writeUpstreamError gives an agent the refusal of a server as it is. Every other error is about
// the way to the server, and people read it in their agent, so it goes out in words for them.
func writeUpstreamError(w http.ResponseWriter, id json.RawMessage, err error, words failure.Words) {
	var rpcErr *upstreamRPCError
	if errors.As(err, &rpcErr) && rpcErr.Code != 0 {
		writeRefusal(w, id, &rpcError{Code: rpcErr.Code, Message: rpcErr.Message, Data: rpcErr.Data})
		return
	}
	writeRPCError(w, id, -32002, "MCPScope: "+words.String())
}

// send makes a request to a server. The error of the HTTP client begins with the address, which
// can hold a key and can be longer than the reason.
func (d *Daemon) send(req *http.Request) (*http.Response, error) {
	resp, err := d.httpClient.Do(req)
	var sent *url.Error
	if errors.As(err, &sent) {
		err = sent.Err
	}
	return resp, err
}

// lostAnswer is the error of a request that the server may have got. So nobody knows what came of it.
type lostAnswer struct{ error }

func (e lostAnswer) Unwrap() error { return e.error }

// cutOff ends a request whose answer did not come. When its agent cancelled it, the server hears that too, by the ID that it
// knows. That is never a question for several agents, because such a one goes on without the one that cancelled.
func (d *Daemon) cutOff(ctx context.Context, serverID string, srv manifest.ServerConfig, sessID, proto string, id int64, err error) error {
	if proto == "" { // The request is initialize. It changes nothing, and nobody may cancel it.
		return err
	}
	if why := maps.Clone(stdio.Cancelled(ctx)); why != nil {
		why["requestId"] = json.RawMessage(strconv.FormatInt(id, 10))
		params, _ := json.Marshal(why)
		ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), min(time.Second, d.checkTime()))
		defer stop()
		_ = d.postUpstreamNotification(ctx, serverID, srv, sessID, proto, rpcRequest{JSONRPC: "2.0", Method: "notifications/cancelled", Params: params})
	}
	return lostAnswer{err}
}

// inSession names the session of a request, and the revision of the standard on which the server and the service agreed. A
// server that speaks several ones takes the one of March 2025 when it does not hear that, and refuses the request when it
// does not speak that one. Before the answer to initialize there is neither.
func inSession(req *http.Request, sessID, proto string) {
	if sessID != "" {
		req.Header.Set("Mcp-Session-Id", sessID)
	}
	if proto != "" {
		req.Header.Set("MCP-Protocol-Version", proto)
	}
}

func (d *Daemon) postUpstreamOnce(ctx context.Context, serverID string, srv manifest.ServerConfig, sessID, proto, method string, params json.RawMessage, refused string) (json.RawMessage, string, error) {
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
	if err = d.applyUpstreamAuth(req, serverID, srv, refused); err != nil {
		return nil, "", err
	}
	inSession(req, sessID, proto)

	var sent atomic.Bool
	trace := &httptrace.ClientTrace{WroteHeaders: func() { sent.Store(true) }}
	resp, err := d.send(req.WithContext(httptrace.WithClientTrace(ctx, trace)))
	if err != nil && sent.Load() {
		err = d.cutOff(ctx, serverID, srv, sessID, proto, rpcID, err)
	}
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	if signInMissing(srv, resp) {
		return nil, "", &strangerRefused{resp.StatusCode}
	}
	if resp.StatusCode == http.StatusUnauthorized && srv.EffectiveAuthTier() == "vaulted_header" {
		return nil, "", vaultRejected(serverID)
	}
	if resp.StatusCode == http.StatusUnauthorized && refused == "" && srv.EffectiveAuthTier() == "broker" {
		if tok := bearer(req); tok != "" {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			return d.postUpstreamOnce(ctx, serverID, srv, sessID, proto, method, params, tok)
		}
	}
	if err := httpRefusal(resp, serverID, sessID, sentKeys(req, srv)); err != nil {
		return nil, "", err
	}
	newSess := resp.Header.Get("Mcp-Session-Id")
	sessID = cmp.Or(newSess, sessID)
	rpcResp, err := d.readRPC(ctx, resp, newServerStream(req, serverID, srv, sessID, proto), rpcID)
	if err != nil {
		if errors.Is(err, stdio.ErrTooLarge) {
			return nil, newSess, err
		}
		return nil, newSess, d.cutOff(ctx, serverID, srv, sessID, proto, rpcID, err)
	}
	if rpcResp.Error != nil {
		return nil, newSess, rpcResp.Error.fromServer(sentKeys(req, srv))
	}
	return rpcResp.Result, newSess, nil
}

// sentKeys returns what can be a key in a request to srv: the values that its settings only refer
// to, the token of the sign-in, and the values in the query of the address.
func sentKeys(req *http.Request, srv manifest.ServerConfig) []string {
	headers := []string{"Authorization"}
	for name, value := range srv.Headers {
		if manifest.IsSafeSecretRef(value) {
			headers = append(headers, name)
		}
	}
	var keys []string
	for _, name := range headers {
		value := req.Header.Get(name)
		_, key, _ := strings.Cut(value, " ") // without a word such as Bearer
		keys = append(keys, value, key)
	}
	for _, param := range strings.Split(req.URL.RawQuery, "&") {
		_, value, ok := strings.Cut(param, "=")
		if !ok {
			value = param
		}
		decoded, _ := url.QueryUnescape(value)
		keys = append(keys, value, decoded)
	}
	return keys
}

// postUpstreamNotification sends a message that gets no answer.
func (d *Daemon) postUpstreamNotification(ctx context.Context, serverID string, srv manifest.ServerConfig, sessID, proto string, message any) error {
	for refused := ""; ; {
		payload, _ := json.Marshal(message)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if err = d.applyUpstreamAuth(req, serverID, srv, refused); err != nil {
			return err
		}
		inSession(req, sessID, proto)
		resp, err := d.send(req)
		if err != nil {
			return err
		}
		refusal := httpRefusal(resp, serverID, "", sentKeys(req, srv))
		resp.Body.Close()
		if signInMissing(srv, resp) {
			return &strangerRefused{resp.StatusCode}
		}
		if resp.StatusCode != http.StatusUnauthorized {
			return refusal
		}
		if srv.EffectiveAuthTier() == "vaulted_header" {
			return vaultRejected(serverID)
		}
		if refused != "" {
			return errors.New("upstream rejected OAuth token")
		}
		refused = bearer(req)
		if refused == "" {
			return errors.New("upstream rejected OAuth token")
		}
	}
}

// scanEvents yields complete SSE data records without waiting for the stream to close.
func scanEvents(body io.Reader, visit func([]byte) bool) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), broker.MaxAnswer)
	var event bytes.Buffer
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			if event.Len() > 0 && visit(event.Bytes()) {
				return nil
			}
			event.Reset()
		} else if data, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			if event.Len()+len(data) > broker.MaxAnswer {
				return stdio.ErrTooLarge
			}
			event.Write(bytes.TrimPrefix(data, []byte(" ")))
			event.WriteByte('\n')
		}
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return stdio.ErrTooLarge
		}
		return err
	}
	if event.Len() > 0 && visit(event.Bytes()) {
		return nil
	}
	return io.EOF
}

func (d *Daemon) listenUpstream(ctx context.Context, id string, srv manifest.ServerConfig, sid, proto string) {
	base := cmp.Or(d.proxy.streamPause, 2*time.Second)
	backoff, maxPause := base, max(base, 30*time.Second)
	refused, again := "", false
	defer func() {
		if again && ctx.Err() == nil { // the server refuses what it took before, so it does not know the session any more
			d.toolsChanged(id)
		}
	}()
	rest := func(extra time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(max(backoff, extra)):
			again = true
			backoff = min(backoff*2, maxPause)
			return true
		}
	}
	for ctx.Err() == nil {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
		if err != nil {
			return
		}
		req.Header.Set("Accept", "text/event-stream")
		if err := d.applyUpstreamAuth(req, id, srv, refused); err != nil {
			if failure.SignInRefused(err.Error()) || !rest(0) {
				return
			}
			continue
		}
		inSession(req, sid, proto)
		resp, err := d.httpClient.Do(req)
		if err != nil {
			refused = ""
			if !rest(0) {
				return
			}
			continue
		}
		switch {
		case resp.StatusCode == http.StatusUnauthorized:
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			// An open server can refuse this stream and answer every request. So this is not enough
			// to call it signed out.
			if refused != "" || srv.EffectiveAuthTier() != "broker" || signInMissing(srv, resp) {
				return
			}
			refused = bearer(req)
			if refused == "" {
				return
			}
			continue
		case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed:
			resp.Body.Close()
			return
		case resp.StatusCode == http.StatusOK && strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream"):
			refused = ""
			backoff = base
			if got := resp.Header.Get("Mcp-Session-Id"); got != "" && got != sid {
				d.toolsChanged(id)
			}
			from := newServerStream(req, id, srv, sid, proto)
			_ = scanEvents(resp.Body, func(data []byte) bool {
				var msg rpcRequest
				if json.Unmarshal(data, &msg) == nil && ctx.Err() == nil {
					d.hear(ctx, from, msg)
				}
				return false
			})
			resp.Body.Close()
			if !rest(0) {
				return
			}
		case (&statusError{status: resp.StatusCode}).passes():
			refused = ""
			wait := restOf(resp.Header)
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if !rest(wait) {
				return
			}
		default:
			resp.Body.Close()
			return
		}
	}
}

func (d *Daemon) upstreamChanged(id string) {
	d.toolsChanged(id)
	d.hub.broadcast(scope{server: id})
}

// toolsChanged ends all that rests on the old tool list of a server. It is one step, so a page from before the change is either
// forgotten here or comes too late for trust.
func (d *Daemon) toolsChanged(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cache.InvalidateServer(id)
	d.proxy.listChanged(d.states[id])
	d.changeServerLocked(id, func() {
		for _, asked := range d.proxy.questions[d.states[id]] {
			if asked.now != nil {
				asked.end(nil, false) // its answer can be the old list
			}
		}
	})
	for key, b := range d.bridges { // each process of a local server has its own list
		if key.server == id {
			d.proxy.listChanged(b.state)
		}
	}
}

func (d *Daemon) readRPC(ctx context.Context, resp *http.Response, from serverStream, id int64) (rpcResponse, error) {
	var result rpcResponse
	want := strconv.FormatInt(id, 10)
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		err := scanEvents(resp.Body, func(data []byte) bool {
			var msg struct {
				rpcResponse
				Method string
				Params json.RawMessage
			}
			if json.Unmarshal(data, &msg) != nil {
				return false
			}
			if msg.Method != "" {
				d.hear(ctx, from, rpcRequest{ID: msg.ID, Method: msg.Method, Params: msg.Params})
				return false
			}
			if string(msg.ID) != want {
				return false
			}
			result = msg.rpcResponse
			return true
		})
		if err != nil {
			if errors.Is(err, stdio.ErrTooLarge) {
				return result, stdio.ErrTooLarge
			}
			return result, fmt.Errorf("reading upstream SSE response %d: %w", id, err)
		}
	} else {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, broker.MaxAnswer+1))
		if err != nil {
			return result, fmt.Errorf("decode upstream JSON-RPC: %w", err)
		}
		if len(raw) > broker.MaxAnswer {
			return result, stdio.ErrTooLarge
		}
		if err := json.NewDecoder(bytes.NewReader(raw)).Decode(&result); err != nil {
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

func isTier1Method(method string) bool {
	_, list := emptyLists[method]
	return list
}

func isToolResultError(raw []byte) bool {
	var doc struct {
		IsError bool `json:"isError"`
	}
	return json.Unmarshal(raw, &doc) == nil && doc.IsError
}

// longestTTL is for a server that lets agents keep its lists for very long.
const longestTTL = 30 * time.Minute

func extractTTL(raw []byte) time.Duration {
	var doc struct {
		TTLMS int64 `json:"ttlMs"`
	}
	if json.Unmarshal(raw, &doc) == nil && doc.TTLMS > 0 {
		return time.Duration(min(doc.TTLMS, longestTTL.Milliseconds())) * time.Millisecond
	}
	return 0
}

// canonicalJSON gives requests that ask the same the same text, and two others never. So a number
// stays the text that it is, because a float64 rounds a long ID.
func canonicalJSON(raw json.RawMessage) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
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
		// Some agents number their requests here for news of progress. Of a shared question, only the first agent hears it.
		if meta, ok := obj["_meta"].(map[string]any); ok {
			if delete(meta, "progressToken"); len(meta) == 0 {
				delete(obj, "_meta")
			}
		}
	}
	out, err := json.Marshal(v) // Go's encoding/json deterministically sorts map keys!
	// Go reads each half of a character as the same U+FFFD. Then only the text itself is exact.
	if err != nil || bytes.ContainsRune(out, utf8.RuneError) {
		return trimmed
	}
	return out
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
	writeRefusal(w, id, &rpcError{Code: code, Message: msg})
}

func writeRefusal(w http.ResponseWriter, id json.RawMessage, refusal *rpcError) {
	resp := rpcResponse{JSONRPC: "2.0", ID: id, Error: refusal}
	var buf bytes.Buffer
	_ = json.NewEncoder(&buf).Encode(resp)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

var errNoVariable = errors.New("missing header environment variable")

func vaultRejected(id string) error {
	return fmt.Errorf("upstream %s rejected vaulted header (HTTP 401)", id)
}

func bearer(req *http.Request) string {
	tok, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return tok
}

func (d *Daemon) applyUpstreamAuth(req *http.Request, serverID string, srv manifest.ServerConfig, refused string) error {
	broker := srv.EffectiveAuthTier() == "broker"
	open, _ := d.withoutSignIn(serverID, srv)
	if broker && !open && req.Context().Value(asStranger{}) == nil {
		renewal, done, err := d.renewal(renewalGrace)
		if err != nil {
			return err
		}
		tok, err := d.oauth.GetValidToken(renewal, serverID, srv.URL, refused)
		done()
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for _, k := range slices.Sorted(maps.Keys(srv.Headers)) {
		if manifest.IsForbiddenUpstreamHeader(k) {
			return fmt.Errorf("forbidden upstream header %q", k)
		}
		if broker && strings.EqualFold(k, "Authorization") {
			continue
		}
		v := srv.Headers[k]
		switch {
		case strings.HasPrefix(v, manifest.VaultedHeaderPrefix):
			if broker {
				return errors.New("vaulted header requires vaulted_header tier")
			}
			var ok bool
			v, ok = d.oauth.Store.GetHeader(v, srv.URL)
			if !ok {
				return errors.New("missing vaulted header secret")
			}
		case strings.HasPrefix(v, "${") && manifest.IsSafeSecretRef(v):
			v = os.Getenv(v[2 : len(v)-1])
			if v == "" {
				return errNoVariable
			}
		case manifest.IsSafeSecretRef(v):
			return fmt.Errorf("unsupported secret reference in header %q", k)
		}
		if strings.ContainsAny(v, "\r\n") {
			return errors.New("invalid upstream header value")
		}
		req.Header.Set(k, v)
	}
	return nil
}
