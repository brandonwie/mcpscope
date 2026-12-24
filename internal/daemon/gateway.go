package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// This scope cannot collide with a valid catalog or broker ID.
const gatewayScopeID = "\x00gateway"

const gatewayTools = `{"tools":[
 {"name":"mcpscope_list","description":"List active gateway servers and sign-in status.","inputSchema":{"type":"object","properties":{},"additionalProperties":false},"annotations":{"readOnlyHint":true,"destructiveHint":false,"idempotentHint":true,"openWorldHint":false}},
 {"name":"mcpscope_search_tools","description":"Find gateway tools by server or text.","inputSchema":{"type":"object","properties":{"server":{"type":"string"},"query":{"type":"string"},"limit":{"type":"integer","default":20}},"additionalProperties":false},"annotations":{"readOnlyHint":true,"destructiveHint":false,"idempotentHint":true,"openWorldHint":false}},
 {"name":"mcpscope_call_tool","description":"Call one gateway tool with its arguments.","inputSchema":{"type":"object","properties":{"server":{"type":"string"},"tool":{"type":"string"},"arguments":{"type":"object"}},"required":["server","tool"],"additionalProperties":false},"annotations":{"readOnlyHint":false,"openWorldHint":true}}
]}`

func (d *Daemon) handleGatewayMCP(w http.ResponseWriter, r *http.Request, slug string) {
	started := time.Now()
	d.maybeReloadManifest()
	d.mu.RLock()
	active := d.gateways[slug]
	d.mu.RUnlock()
	if !active {
		http.NotFound(w, r)
		return
	}
	if !d.validWorktreeHeader(w, r, slug) {
		return
	}
	key := scope{slug, gatewayScopeID}
	req, ok := d.readMCP(w, r, key)
	if !ok {
		return
	}
	switch req.Method {
	case "initialize":
		d.initializeMCP(w, key, req, "List gateway servers, search tools, then call by server and tool name. Use native servers directly.", false, false)
	case "resources/list":
		writeRPCResult(w, req.ID, []byte(`{"resources":[]}`))
	case "resources/templates/list":
		writeRPCResult(w, req.ID, []byte(`{"resourceTemplates":[]}`))
	case "prompts/list":
		writeRPCResult(w, req.ID, []byte(`{"prompts":[]}`))
	case "tools/list":
		writeRPCResult(w, req.ID, []byte(gatewayTools))
	case "tools/call":
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
		defer cancel()
		bypass := strings.EqualFold(r.Header.Get("X-MCPScope-Cache"), "bypass")
		d.gatewayCall(ctx, w, slug, r.Header.Get(worktreeHeader), req, bypass, started)
	default:
		writeRPCError(w, req.ID, -32601, "method not found")
	}
}

func gatewayResult(w http.ResponseWriter, id json.RawMessage, data any) {
	text, _ := json.Marshal(data)
	result, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": string(text)}}, "structuredContent": data})
	writeRPCResult(w, id, result)
}

func gatewayError(w http.ResponseWriter, id json.RawMessage, msg string) {
	result, _ := json.Marshal(map[string]any{"isError": true, "content": []map[string]string{{"type": "text", "text": "MCPScope: " + msg}}})
	writeRPCResult(w, id, result)
}

// Resolve catalog names, never caller-supplied broker IDs. Snapshot the
// assignment and its revocable grant together before doing any upstream I/O.
func (d *Daemon) gatewayTarget(slug, name string) (upstream, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	repo := d.manifest.Repos[slug]
	t, assigned := repo.Servers[name]
	srv := d.manifest.Servers[name]
	key := scope{slug, srv.EffectiveBrokerID(name)}
	g := d.grants[key]
	if assigned && (t.EffectiveExposure() == "native" || g.exposure == "native") {
		return upstream{}, fmt.Errorf("server %q is exposed natively on Plane A. Plane B cannot access Plane A servers", name)
	}
	for _, rv := range repo.Vendors {
		if !srv.AllowsVendor(rv) {
			return upstream{}, fmt.Errorf("server %q restricts vendor %q and cannot be served via shared repo gateway", name, rv)
		}
	}
	st := d.states[key.server]
	eligible := d.gateways[slug] && assigned && t.Enabled && t.EffectiveExposure() == "gateway" &&
		(srv.UsesDaemonProxy() || (srv.Transport == "stdio" && srv.AllowDaemonStdio))
	if !eligible || st == nil || d.kills[key.server] || !g.enabled || g.exposure != "gateway" || g.ctx.Err() != nil {
		return upstream{}, fmt.Errorf("server %q is unavailable in this gateway", name)
	}
	return upstream{key: key, srv: srv, st: st, g: g}, nil
}

func (d *Daemon) gatewayNames(slug string) []string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	names := []string{}
	for name := range d.manifest.Repos[slug].Servers {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func (d *Daemon) gatewayList(slug, worktree string) []map[string]any {
	resolvedWT, wtErr := d.resolveWorktree(slug, worktree)
	servers := []map[string]any{}
	for _, name := range d.gatewayNames(slug) {
		u, err := d.gatewayTarget(slug, name)
		if err != nil {
			continue
		}
		auth, _, _ := d.serverAuthState(u.key.server, u.srv)
		connected := false
		connecting := false
		count := 0
		if u.srv.Transport == "stdio" {
			d.mu.RLock()
			for bk, b := range d.bridges {
				if bk.repo != slug || bk.server != u.key.server {
					continue
				}
				if wtErr == nil && bk.worktree != resolvedWT {
					continue
				}
				select {
				case <-b.client.Done():
					continue
				default:
				}
				b.state.mu.Lock()
				if b.state.connected {
					connected = true
				}
				if b.state.toolCount > count {
					count = b.state.toolCount
				}
				b.state.mu.Unlock()
			}
			d.mu.RUnlock()
		} else {
			u.st.mu.Lock()
			connected = u.st.connected
			connecting = u.st.connecting
			count = u.st.toolCount
			u.st.mu.Unlock()
		}
		status := connectionStatus(auth, connected, connecting)
		servers = append(servers, map[string]any{
			"server": name, "broker_id": u.key.server, "authenticated": auth,
			"status": status, "tool_count": count, "account": u.srv.Account, "notes": u.srv.Notes,
		})
	}
	return servers
}

func (d *Daemon) gatewayCall(ctx context.Context, w http.ResponseWriter, slug, worktree string, req rpcRequest, bypass bool, started time.Time) {
	var call struct {
		Name      string
		Arguments json.RawMessage
	}
	record := func(server, tool, errMsg string) {
		if server == "" {
			server = "gateway:" + slug
		}
		d.recordActivity(ActivityEvent{
			Server:      server,
			Repo:        slug,
			Method:      "gateway/" + call.Name,
			Tool:        tool,
			CacheStatus: "SKIP",
			StatusCode:  http.StatusOK,
			LatencyMS:   time.Since(started).Milliseconds(),
			Error:       errMsg,
		})
	}
	fail := func(server, tool, msg string) {
		gatewayError(w, req.ID, msg)
		record(server, tool, msg)
	}
	if json.Unmarshal(req.Params, &call) != nil {
		fail("", "", "invalid tool parameters")
		return
	}
	rawArgs := bytes.TrimSpace(call.Arguments)
	if len(rawArgs) == 0 || bytes.Equal(rawArgs, []byte("null")) {
		rawArgs = json.RawMessage("{}")
	}
	decode := func(dst any) bool {
		if rawArgs[0] != '{' {
			fail("", "", "invalid arguments for "+call.Name)
			return false
		}
		dec := json.NewDecoder(bytes.NewReader(rawArgs))
		dec.DisallowUnknownFields()
		if dec.Decode(dst) != nil || dec.Decode(&struct{}{}) != io.EOF {
			fail("", "", "invalid arguments for "+call.Name)
			return false
		}
		return true
	}
	switch call.Name {
	case "mcpscope_list":
		if decode(&struct{}{}) {
			gatewayResult(w, req.ID, map[string]any{"servers": d.gatewayList(slug, worktree)})
			record("", "", "")
		}
	case "mcpscope_search_tools":
		var args struct {
			Server *string
			Query  string
			Limit  int
		}
		args.Limit = 20
		if !decode(&args) {
			return
		}
		targetSrv := ""
		if args.Server != nil {
			targetSrv = *args.Server
		}
		result, err := d.gatewaySearch(ctx, slug, worktree, args.Server, strings.ToLower(args.Query), max(1, min(50, args.Limit)), bypass)
		if err != nil {
			fail(targetSrv, "", err.Error())
			return
		}
		gatewayResult(w, req.ID, result)
		record(targetSrv, "", "")
	case "mcpscope_call_tool":
		var args struct {
			Server, Tool string
			Arguments    json.RawMessage
		}
		if !decode(&args) {
			return
		}
		if strings.TrimSpace(args.Server) == "" || strings.TrimSpace(args.Tool) == "" {
			fail(args.Server, args.Tool, "server and tool are required")
			return
		}
		innerArgs := bytes.TrimSpace(args.Arguments)
		if len(innerArgs) == 0 || bytes.Equal(innerArgs, []byte("null")) {
			innerArgs = json.RawMessage("{}")
		}
		if innerArgs[0] != '{' {
			fail(args.Server, args.Tool, "arguments must be an object")
			return
		}
		u, err := d.gatewayTarget(slug, args.Server)
		if err != nil {
			fail(args.Server, args.Tool, err.Error())
			return
		}
		if auth, _, _ := d.serverAuthState(u.key.server, u.srv); !auth {
			msg := "server requires sign-in"
			if u.srv.EffectiveAuthTier() == "vaulted_header" {
				msg = fmt.Sprintf("server %q is missing a vaulted header secret (run: mcpscope vault set-header)", args.Server)
			}
			fail(u.key.server, args.Tool, msg)
			return
		}
		if u.srv.Transport == "stdio" {
			release, err := d.attachStdio(&u, worktree)
			if err != nil {
				fail(u.key.server, args.Tool, err.Error())
				return
			}
			defer release()
		}
		req.Params, _ = json.Marshal(map[string]any{"name": args.Tool, "arguments": json.RawMessage(innerArgs)})
		ctx, cancel := u.g.bind(ctx)
		defer cancel()
		d.callUpstreamTool(ctx, w, u, req, args.Tool, bypass, started)
	default:
		fail("", "", "unknown gateway tool")
	}
}

func (d *Daemon) gatewaySearch(ctx context.Context, slug, worktree string, server *string, query string, limit int, bypass bool) (map[string]any, error) {
	names := d.gatewayNames(slug)
	if server != nil {
		names = []string{*server}
	}
	tools := []map[string]any{}
	skipped := []string{}
	skippedErrors := map[string]string{}
	for _, name := range names {
		u, err := d.gatewayTarget(slug, name)
		if err != nil {
			if server != nil {
				return nil, err
			}
			continue
		}
		if auth, _, _ := d.serverAuthState(u.key.server, u.srv); !auth {
			if server != nil {
				if u.srv.EffectiveAuthTier() == "vaulted_header" {
					return nil, fmt.Errorf("server %q is missing a vaulted header secret (run: mcpscope vault set-header)", name)
				}
				return nil, fmt.Errorf("server %q requires sign-in", name)
			}
			skipped = append(skipped, name)
			continue
		}
		if len(tools) >= limit {
			continue
		}
		release := func() {}
		if u.srv.Transport == "stdio" {
			release, err = d.attachStdio(&u, worktree)
			if err != nil {
				if server != nil {
					return nil, err
				}
				skippedErrors[name] = err.Error()
				continue
			}
		}
		sctx, scancel := u.g.bind(ctx)
		raw, _, err := d.callUpstreamToolsList(sctx, u, rpcRequest{Method: "tools/list", Params: json.RawMessage("{}")}, bypass)
		scancel()
		release()
		if err != nil {
			if server != nil {
				return nil, err
			}
			skippedErrors[name] = err.Error()
			continue
		}
		var list struct {
			Tools []struct {
				Name, Description string
				InputSchema       json.RawMessage
				Annotations       struct{ ReadOnlyHint bool }
			}
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			if server != nil {
				return nil, err
			}
			skippedErrors[name] = err.Error()
			continue
		}
		for _, t := range list.Tools {
			if !strings.Contains(strings.ToLower(t.Name), query) && !strings.Contains(strings.ToLower(t.Description), query) {
				continue
			}
			tools = append(tools, map[string]any{
				"server": name, "name": t.Name, "description": t.Description,
				"inputSchema": t.InputSchema, "readOnlyHint": t.Annotations.ReadOnlyHint,
			})
			if len(tools) == limit {
				break
			}
		}
	}
	result := map[string]any{"tools": tools}
	if server == nil {
		result["skipped_unauthenticated"] = skipped
		if len(skippedErrors) > 0 {
			result["skipped_errors"] = skippedErrors
		}
	}
	return result, nil
}
