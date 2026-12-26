// Package stdioshim implements the client-spawned, policy-aware MCP server.
package stdioshim

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/stdio"
)

func isNotificationID(id json.RawMessage) bool {
	trimmed := bytes.TrimSpace(id)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

type Options struct {
	Repo, Server, ManifestPath, StateDir, Socket string
	Command                                      []string
}

func (o Options) offline() bool {
	m, err := manifest.Load(o.ManifestPath)
	if err != nil {
		return false
	}
	srv := m.Servers[o.Server]
	t := m.Repos[o.Repo].Servers[o.Server]
	if srv.EffectiveStdioMode() != "shim" || !t.Enabled || t.EffectiveExposure() != "native" {
		return false
	}
	paused, ok := o.pauses()
	return ok && !paused[srv.EffectiveBrokerID(o.Server)]
}

// pauses returns the servers that are paused everywhere, and false when nobody can read them.
func (o Options) pauses() (paused map[string]bool, ok bool) {
	b, err := os.ReadFile(filepath.Join(o.StateDir, "state", "kills.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, true
	}
	return paused, err == nil && json.Unmarshal(b, &paused) == nil && paused != nil
}

func (o Options) watch(ctx context.Context, updates chan<- bool) {
	if o.Socket == "" {
		o.Socket = manifest.SocketPath(o.StateDir)
		if m, err := manifest.Load(o.ManifestPath); err == nil && m.Broker.SocketPath != "" && m.Broker.SocketPath != manifest.DefaultBroker().SocketPath {
			o.Socket, _ = manifest.ExpandHome(m.Broker.SocketPath)
		}
	}
	send := func(on bool) {
		select {
		case updates <- on:
		case <-ctx.Done():
		}
	}
	delay := 100 * time.Millisecond
	for ctx.Err() == nil {
		err := broker.WatchStdio(ctx, o.Socket, o.Repo, o.Server, func(g broker.StdioGrant) {
			send(!g.Removed && g.Enabled && !g.Killed && (g.Exposure == "" || g.Exposure == "native") && (g.Mode == "" || g.Mode == "shim"))
			delay = 100 * time.Millisecond
		})
		if errors.Is(err, broker.ErrStdioGrantRemoved) {
			send(false)
		} else {
			send(o.offline())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, 3*time.Second)
	}
}

// disabled answers for a server that this agent may not use now, and says what helps.
func (o Options) disabled(req stdio.Message) stdio.Message {
	msg := stdio.Message{JSONRPC: "2.0", ID: req.ID}
	why := failure.Off
	if m, err := manifest.Load(o.ManifestPath); err == nil {
		if paused, _ := o.pauses(); paused[m.Servers[o.Server].EffectiveBrokerID(o.Server)] {
			why = failure.Paused
		}
	}
	reason := "MCPScope: " + failure.Server{Name: o.Server}.Blocked(why, o.Repo).String()
	switch req.Method {
	case "tools/list":
		msg.Result = json.RawMessage(`{"tools":[]}`)
	case "resources/list":
		msg.Result = json.RawMessage(`{"resources":[]}`)
	case "resources/templates/list":
		msg.Result = json.RawMessage(`{"resourceTemplates":[]}`)
	case "prompts/list":
		msg.Result = json.RawMessage(`{"prompts":[]}`)
	case "tools/call":
		msg.Result, _ = json.Marshal(map[string]any{"isError": true, "content": []map[string]string{{"type": "text", "text": reason}}})
	default:
		msg.Error, _ = json.Marshal(map[string]any{"code": -32001, "message": reason})
	}
	return msg
}

// initialize answers for the server. hello is its own answer, or empty when nobody has it. An agent may only use what
// it hears of here, and it reads the instructions of the server only here.
func (o Options) initialize(req stdio.Message, hello json.RawMessage) stdio.Message {
	var p struct{ ProtocolVersion string }
	_ = json.Unmarshal(req.Params, &p)
	p.ProtocolVersion = stdio.NegotiateProtocol(p.ProtocolVersion)
	var own struct {
		Instructions string
		Capabilities map[string]any
	}
	_ = json.Unmarshal(hello, &own)
	can := map[string]any{"resources": map[string]any{}, "prompts": map[string]any{}}
	maps.Copy(can, own.Capabilities)
	can["tools"], can["experimental"] = map[string]bool{"listChanged": true}, stdio.Experimental
	answer := map[string]any{
		"protocolVersion": p.ProtocolVersion,
		"capabilities":    can,
		"serverInfo":      broker.InfoForAgents(o.Server, p.ProtocolVersion),
	}
	if own.Instructions != "" {
		answer["instructions"] = own.Instructions
	}
	result, _ := json.Marshal(answer)
	return stdio.Message{JSONRPC: "2.0", ID: req.ID, Result: result}
}

// hasTasks reports whether an agent can call tools as tasks after this answer to "initialize".
func hasTasks(hello json.RawMessage) bool {
	var p struct {
		Capabilities struct {
			Tasks struct {
				Requests struct{ Tools struct{ Call any } }
			}
		}
	}
	return json.Unmarshal(hello, &p) == nil && p.Capabilities.Tasks.Requests.Tools.Call != nil
}

// withoutTasks takes the tools out of a list that run only as a task.
func withoutTasks(list json.RawMessage) json.RawMessage {
	var page map[string]json.RawMessage
	var tools []json.RawMessage
	if json.Unmarshal(list, &page) != nil || json.Unmarshal(page["tools"], &tools) != nil {
		return list
	}
	page["tools"], _ = json.Marshal(slices.DeleteFunc(tools, func(tool json.RawMessage) bool {
		var t struct{ Execution struct{ TaskSupport string } }
		return json.Unmarshal(tool, &t) == nil && t.Execution.TaskSupport == "required"
	}))
	list, _ = json.Marshal(page)
	return list
}

// command returns the command of the server. For a key, the settings and the config file have only the name
// of a variable. Some agents put its value there themselves, and for the others the shim does.
func (o Options) command() (*exec.Cmd, error) {
	texts := map[string]string{}
	if m, err := manifest.Load(o.ManifestPath); err == nil {
		_, _, env := m.Servers[o.Server].ExpandStdio()
		for name, text := range env {
			value, set := os.LookupEnv(name)
			// Most config files leave out PATH=/opt/bin:${PATH}, and then this is still the PATH of the agent.
			before, after, itself := strings.Cut(text, "${"+name+"}")
			outer := itself && !(strings.HasPrefix(value, before) && strings.HasSuffix(value, after))
			if !set || value == text || outer {
				texts[name] = text
			}
		}
	}
	words, env, err := stdio.FillIn(o.Command, texts, func(name string) (string, bool) {
		value, set := os.LookupEnv(name)
		text, own := texts[name]
		return value, set && !(own && value == text) // here the text stands in the place of the value
	})
	if err != nil {
		return nil, fmt.Errorf("MCPScope cannot start %s: %w. Set it where your agents start", o.Server, err)
	}
	for name, value := range env { // for the search for the program too, because PATH can be one of them
		if err := os.Setenv(name, value); err != nil {
			return nil, err
		}
	}
	cmd := exec.Command(words[0], words[1:]...)
	cmd.Stderr = os.Stderr
	return cmd, nil
}

// helloLimit is how long an agent waits for what a server says about itself. The service waits as long for a remote one.
// The chat does not begin later: the agent asks for the tools next, and waits for the same start of the server.
var helloLimit = 5 * time.Second

type session struct {
	ctx    context.Context
	revoke context.CancelFunc
	child  *stdio.Client
}

func (s *session) start(ctx context.Context) {
	s.ctx, s.revoke = context.WithCancel(ctx)
}

func (s *session) stop(reapers *sync.WaitGroup) {
	if s.revoke != nil {
		s.revoke()
	}
	if s.child != nil {
		// A TERM-resistant process must not delay list_changed or blocked calls.
		reapers.Add(1)
		go func(child *stdio.Client) { defer reapers.Done(); child.Close() }(s.child)
	}
	*s = session{}
}

// Run serializes policy transitions and replies. Each pending call carries
// its original grant so a quick OFF/ON cannot release an old response.
func Run(parent context.Context, o Options, in io.Reader, out io.Writer) error {
	if o.Repo == "" || o.Server == "" || len(o.Command) == 0 {
		return errors.New("usage: mcpscope stdio-shim --repo REPO --server SERVER -- COMMAND [ARGS...]")
	}
	if o.ManifestPath == "" {
		o.ManifestPath = manifest.DefaultManifestPath()
	}
	if o.StateDir == "" {
		o.StateDir = manifest.DefaultStateDir()
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	updates := make(chan bool)
	go o.watch(ctx, updates)
	requests := make(chan stdio.Message)
	stdinClosed := make(chan struct{})
	go func() {
		defer close(stdinClosed)
		defer close(requests)
		scan := bufio.NewScanner(in)
		scan.Buffer(make([]byte, 4096), 16<<20)
		for scan.Scan() {
			var msg stdio.Message
			if json.Unmarshal(scan.Bytes(), &msg) != nil {
				continue
			}
			select {
			case requests <- msg:
			case <-ctx.Done():
				return
			}
		}
	}()
	type response struct {
		grant          context.Context
		request, reply stdio.Message
	}
	replies := make(chan response)
	deliver := func(r response) {
		select {
		case replies <- r:
		case <-ctx.Done():
		}
	}
	enc := json.NewEncoder(out)
	var active session
	var calls stdio.Calls
	var init json.RawMessage
	var reapers sync.WaitGroup
	defer reapers.Wait()
	defer active.stop(&reapers)
	var on, known, initialized, tasks bool
	var hello json.RawMessage // the ID of an "initialize" that waits for the server
	var later []stdio.Message // what must not reach the agent before that answer
	// Wait for the initial policy before dispatching calls, while still
	// exiting promptly if stdin reaches immediate EOF with zero unread requests.
	var input <-chan stdio.Message
	eofWait := stdinClosed
	for {
		var reply stdio.Message
		select {
		case <-ctx.Done():
			return nil
		case <-eofWait:
			return nil
		case enabled := <-updates:
			if known && enabled == on {
				continue
			}
			active.stop(&reapers)
			on = enabled
			if on {
				active.start(ctx)
			}
			input = requests
			eofWait = nil
			known = true
			if !initialized {
				continue
			}
			reply = stdio.Message{JSONRPC: "2.0", Method: "notifications/tools/list_changed"}
		case r := <-replies:
			reply = r.reply
			if r.request.Method == "tools/list" && !tasks {
				reply.Result = withoutTasks(reply.Result)
			}
			if r.grant.Err() != nil && r.request.Method != "initialize" {
				if isNotificationID(r.request.ID) {
					continue
				}
				reply = o.disabled(r.request)
			}
		case req, ok := <-input:
			if !ok {
				return nil
			}
			if req.Method == "initialize" {
				init, initialized = req.Params, true
				if !isNotificationID(req.ID) {
					hello = req.ID
				}
			}
			switch {
			case req.Method == "notifications/initialized":
				continue
			case req.Method == "ping":
				reply = stdio.Message{JSONRPC: "2.0", ID: req.ID, Result: json.RawMessage("{}")}
			case req.Method == "server/discover" || req.Method == "subscriptions/listen":
				if isNotificationID(req.ID) {
					continue
				}
				reply = stdio.Message{JSONRPC: "2.0", ID: req.ID, Error: json.RawMessage(`{"code":-32601,"message":"method not found"}`)}
			case req.Method == "notifications/cancelled":
				calls.Cancel(req.Params)
				continue
			case isNotificationID(req.ID) || req.Method == "":
				if on && active.child != nil {
					if req.Method == "" {
						go active.child.SendResponse(active.ctx, req)
					} else {
						go active.child.Send(active.ctx, req)
					}
				}
				continue
			case !initialized:
				reply = stdio.Message{JSONRPC: "2.0", ID: req.ID, Error: json.RawMessage(`{"code":-32002,"message":"server not initialized"}`)}
			case !on:
				reply = o.disabled(req)
			default:
				if active.child != nil {
					select {
					case <-active.child.Done():
						active.child = nil
					default:
					}
				}
				if active.child == nil {
					cmd, err := o.command()
					if err != nil {
						why, _ := json.Marshal(map[string]any{"code": -32002, "message": err.Error()})
						reply = stdio.Message{JSONRPC: "2.0", ID: req.ID, Error: why}
						break
					}
					g := active.ctx
					active.child, err = stdio.Start(g, cmd, init, func(msg stdio.Message) { deliver(response{grant: g, reply: msg}) })
					if err != nil {
						reply = stdio.Message{JSONRPC: "2.0", ID: req.ID, Error: json.RawMessage(`{"code":-32002,"message":"failed to start stdio server"}`)}
						break
					}
				}
				ctx, done := calls.Begin(active.ctx, req.ID) // here, so that no cancel comes before it
				go func(g context.Context, c *stdio.Client) {
					defer done()
					if req.Method == "initialize" {
						deliver(response{g, req, o.initialize(req, c.Hello(helloLimit))})
						return
					}
					res, err := c.Call(ctx, req)
					if err != nil {
						if ctx.Err() != nil && g.Err() == nil {
							return // the agent cancelled it and waits for no answer
						}
						msg := "stdio request failed"
						if errors.Is(err, stdio.ErrTooLarge) {
							msg = "MCPScope: " + failure.Server{Name: o.Server}.Explain(err.Error()).String()
						}
						why, _ := json.Marshal(map[string]any{"code": -32002, "message": msg})
						res = stdio.Message{JSONRPC: "2.0", ID: req.ID, Error: why}
					}
					deliver(response{g, req, res})
				}(active.ctx, active.child)
				continue
			}
			// After an error here the agent leaves the server out. The answer to its next request says what is wrong.
			if req.Method == "initialize" && len(reply.Error) > 0 {
				reply = o.initialize(req, nil)
			}
		}
		if hello != nil && reply.Method != "" {
			later = append(later, reply)
			continue
		}
		if err := enc.Encode(reply); err != nil {
			return err
		}
		if hello != nil && bytes.Equal(reply.ID, hello) {
			hello, tasks = nil, hasTasks(reply.Result)
			for _, msg := range later {
				if err := enc.Encode(msg); err != nil {
					return err
				}
			}
			later = nil
		}
	}
}
