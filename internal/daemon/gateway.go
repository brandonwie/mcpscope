package daemon

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/failure"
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
	if _, ok := d.worktreeOf(w, r, slug); !ok {
		return
	}
	key := scope{slug, gatewayScopeID}
	req, ok := d.readMCP(w, r, key)
	if !ok {
		return
	}
	switch req.Method {
	case "initialize":
		d.initializeMCP(w, key, req, started, "List gateway servers, search tools, then call by server and tool name. Use native servers directly.", false, false)
	case "resources/list", "resources/templates/list", "prompts/list":
		writeRPCResult(w, req.ID, []byte(emptyLists[req.Method]))
	case "tools/list":
		writeRPCResult(w, req.ID, []byte(gatewayTools))
	case "tools/call":
		ctx, done := d.hub.begin(r, req.ID)
		defer done()
		ctx, w, end := withAsker(ctx, w, r, req.Params)
		defer end()
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		bypass := bypassed(r)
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

// mistake is a request that no server could answer.
func mistake(text string) error { return &refused{words: failure.Words{Cause: text}} }

// Resolve catalog names, never caller-supplied broker IDs. Snapshot the
// assignment and its revocable grant together before doing any upstream I/O.
// The key is right also when an error comes back.
func (d *Daemon) gatewayTarget(slug, name string) (upstream, error) {
	d.mu.RLock()
	repo := d.manifest.Repos[slug]
	t, assigned := repo.Servers[name]
	srv, known := d.manifest.Servers[name]
	u := upstream{key: scope{slug, srv.EffectiveBrokerID(name)}, srv: srv}
	g, granted := d.grants[u.key]
	u.st, u.g = d.states[u.key.server], g
	eligible := d.gateways[slug] && t.Enabled && (srv.UsesDaemonProxy() || (srv.Transport == "stdio" && srv.AllowDaemonStdio)) &&
		u.st != nil && !d.kills[u.key.server] && u.g.enabled && u.g.exposure == "gateway" && u.g.ctx.Err() == nil
	d.mu.RUnlock()
	switch {
	case !known:
		return u, &refused{words: failure.Words{Cause: fmt.Sprintf("There is no server %q in MCPScope", clip(failure.Printable(name))), Fix: "List the servers with the tool mcpscope_list"}}
	case !assigned:
		off := failure.Server{Name: name}.Blocked(failure.Off, slug)
		off.Command = "mcpscope toggle " + slug + " " + name + " on --exposure gateway" // running agents get it at once
		return u, &refused{why: failure.Off, words: off}
	case t.Enabled && !granted: // agents reach it without the service
		return u, notLive(name, slug)
	case !eligible:
		return u, d.blocked(u.key, srv, "gateway")
	case slices.ContainsFunc(repo.Vendors, func(agent string) bool { return !srv.AllowsVendor(agent) }):
		return u, mistake(name + " is only for some agents of " + slug + ", and all of them use the gateway")
	}
	return u, nil
}

// attachGateway makes u ready for a request: its account is signed in, and a local server runs.
func (d *Daemon) attachGateway(u *upstream, worktree string) (release func(), err error) {
	if signedIn, _, _ := d.serverAuthState(u.key.server, u.srv); !signedIn {
		return nil, d.blocked(u.key, u.srv, "gateway")
	}
	u.account = d.account(u.key.server, u.srv)
	if u.srv.Transport != "stdio" {
		return func() {}, nil
	}
	release, err = d.attachStdio(u, worktree)
	if err != nil && u.g.ctx.Err() != nil { // somebody turned the server off meanwhile
		err = d.blocked(u.key, u.srv, "gateway")
	}
	return release, err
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
	ev := ActivityEvent{Server: "gateway:" + slug, Repo: slug, Method: "gateway/", CacheStatus: "SKIP"}
	fail := func(err error) {
		words, blocked := d.inWords(ev.Server, err)
		writeRPCResult(w, req.ID, toolError("MCPScope: "+words.String()))
		ev.Error, ev.Reason, ev.Blocked = err.Error(), words.Cause, blocked
		d.recordRPC(ev, started)
	}
	if json.Unmarshal(req.Params, &call) != nil {
		fail(mistake("invalid tool parameters"))
		return
	}
	ev.Method += call.Name
	rawArgs := bytes.TrimSpace(call.Arguments)
	if len(rawArgs) == 0 || bytes.Equal(rawArgs, []byte("null")) {
		rawArgs = json.RawMessage("{}")
	}
	decode := func(dst any) bool {
		if rawArgs[0] != '{' {
			fail(mistake("invalid arguments for " + call.Name))
			return false
		}
		dec := json.NewDecoder(bytes.NewReader(rawArgs))
		dec.DisallowUnknownFields()
		if dec.Decode(dst) != nil || dec.Decode(&struct{}{}) != io.EOF {
			fail(mistake("invalid arguments for " + call.Name))
			return false
		}
		return true
	}
	switch call.Name {
	case "mcpscope_list":
		if decode(&struct{}{}) {
			gatewayResult(w, req.ID, map[string]any{"servers": d.gatewayList(slug, worktree)})
			d.recordRPC(ev, started)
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
		if args.Server != nil {
			u, _ := d.gatewayTarget(slug, *args.Server)
			ev.Server = u.key.server
		}
		result, err := d.gatewaySearch(ctx, slug, worktree, args.Server, strings.ToLower(args.Query), max(1, min(50, args.Limit)), bypass)
		if err != nil {
			fail(err)
			return
		}
		gatewayResult(w, req.ID, result)
		d.recordRPC(ev, started)
	case "mcpscope_call_tool":
		var args struct {
			Server, Tool string
			Arguments    json.RawMessage
		}
		if !decode(&args) {
			return
		}
		ev.Tool = args.Tool
		if strings.TrimSpace(args.Server) == "" || strings.TrimSpace(args.Tool) == "" {
			fail(mistake("server and tool are required"))
			return
		}
		u, err := d.gatewayTarget(slug, args.Server)
		ev.Server = u.key.server
		innerArgs := bytes.TrimSpace(args.Arguments)
		if len(innerArgs) == 0 || bytes.Equal(innerArgs, []byte("null")) {
			innerArgs = json.RawMessage("{}")
		}
		if innerArgs[0] != '{' {
			fail(mistake("arguments must be an object"))
			return
		}
		release := func() {}
		if err == nil {
			release, err = d.attachGateway(&u, worktree)
		}
		if err != nil {
			fail(err)
			return
		}
		defer release()
		inner := map[string]any{"name": args.Tool, "arguments": json.RawMessage(innerArgs)}
		if _, meta := metaOf(req.Params); meta["progressToken"] != nil {
			inner["_meta"] = map[string]any{"progressToken": meta["progressToken"]}
		}
		req.Params, _ = json.Marshal(inner)
		ctx, cancel := u.g.bind(ctx)
		defer cancel()
		d.callUpstreamTool(ctx, w, u, req, args.Tool, bypass, started)
	default:
		fail(mistake("unknown gateway tool"))
	}
}

type gatewayTool struct {
	Name, Description string
	InputSchema       json.RawMessage
	Annotations       struct{ ReadOnlyHint bool }
	Execution         any // of any form, because a list must not fail for it
}

// gatewayTools lists the tools of one server behind the gateway. It can return some of them together
// with an error.
func (d *Daemon) gatewayTools(ctx context.Context, u upstream, worktree string, bypass bool) ([]gatewayTool, error) {
	release, err := d.attachGateway(&u, worktree)
	if err != nil {
		return nil, err
	}
	defer release()
	ctx, cancel := u.g.bind(ctx)
	defer cancel()
	started := time.Now()
	tools, err := d.allTools(ctx, u, bypass)
	d.lookAfter(u, started, err)
	if err != nil && u.g.ctx.Err() != nil {
		return nil, d.blocked(u.key, u.srv, "gateway")
	}
	return tools, err
}

// searchLimit is how long a search over all servers waits. Most agents give up after a minute, and one
// server that takes long must not keep the tools of the others from them.
const searchLimit = 15 * time.Second

// found is the answer of one server to a search.
type found struct {
	name, id string
	tools    []gatewayTool
	err      error
}

// gatewaySearch asks the servers side by side. The first ones by name fill the answer up to its limit. In
// each server, the tool that has the query as its name comes first: many longer names can contain it.
func (d *Daemon) gatewaySearch(ctx context.Context, slug, worktree string, server *string, query string, limit int, bypass bool) (map[string]any, error) {
	names := d.gatewayNames(slug)
	patience, stop := context.WithCancel(ctx)
	defer stop()
	if server != nil {
		names = []string{*server}
	} else {
		// This is no deadline, because a server that needs longer did not fail. What it still answers
		// comes into the cache, and lookAfter plans a check.
		defer time.AfterFunc(cmp.Or(d.proxy.searchLimit, searchLimit), stop).Stop()
	}
	skipped := []string{}
	var answers []chan found
	for _, name := range names {
		u, err := d.gatewayTarget(slug, name)
		if err != nil {
			if server != nil {
				return nil, err
			}
			continue
		}
		if signedIn, _, _ := d.serverAuthState(u.key.server, u.srv); !signedIn && server == nil {
			skipped = append(skipped, name)
			continue
		}
		answer := make(chan found, 1)
		answers = append(answers, answer)
		go func() {
			tools, err := d.gatewayTools(patience, u, worktree, bypass)
			answer <- found{name, u.key.server, tools, err}
		}()
	}
	tools, cut := []map[string]any{}, false
	result, skippedErrors := map[string]any{}, map[string]string{}
	for _, answer := range answers {
		if len(tools) == limit {
			cut = true
			break
		}
		from := <-answer
		if from.err != nil {
			if server != nil && len(from.tools) == 0 {
				return nil, from.err
			}
			words, _ := d.inWords(from.id, from.err)
			if errors.Is(from.err, context.Canceled) && patience.Err() != nil && ctx.Err() == nil {
				words = failure.Words{Cause: from.name + " did not answer in time", Fix: "Search only in " + from.name + " to wait longer for it"}
			}
			skippedErrors[from.name] = words.String()
		}
		matches := []map[string]any{}
		for _, t := range from.tools {
			name, place := strings.ToLower(t.Name), len(matches)
			execution, _ := t.Execution.(map[string]any)
			switch {
			case execution["taskSupport"] == "required": // mcpscope_call_tool cannot start a task
				continue
			case name == query:
				place = 0
			case !strings.Contains(name, query) && !strings.Contains(strings.ToLower(t.Description), query):
				continue
			}
			matches = slices.Insert(matches, place, map[string]any{
				"server": from.name, "name": t.Name, "description": t.Description,
				"inputSchema": t.InputSchema, "readOnlyHint": t.Annotations.ReadOnlyHint,
			})
		}
		if server != nil {
			result["matches"] = len(matches)
		}
		room := min(limit-len(tools), len(matches))
		tools, cut = append(tools, matches[:room]...), room < len(matches)
	}
	result["tools"] = tools
	if cut {
		result["more"] = "There can be more tools that match. Search for other words, name one server, or set the limit to 50"
	}
	if server == nil {
		result["skipped_unauthenticated"] = skipped
	}
	if len(skippedErrors) > 0 {
		result["skipped_errors"] = skippedErrors
	}
	return result, nil
}
