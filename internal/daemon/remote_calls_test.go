package daemon

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// message is one of the messages that reached a remote server, with the headers that matter.
type message struct {
	verb, session, version string
	rpcRequest
	Result, Error json.RawMessage
}

// wireServer is a remote server that writes down what reaches it. A test says in special what it does in another way than
// others, and returns false there for the usual answer.
type wireServer struct {
	version   string                                        // that it speaks
	picky     bool                                          // it refuses each request that does not name this version
	abilities string                                        // in its answer to initialize
	news      chan string                                   // for whoever listens
	special   func(w http.ResponseWriter, msg message) bool // see answer

	mu       sync.Mutex
	got      []message
	sessions int
}

func (s *wireServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	msg := message{verb: r.Method, session: r.Header.Get("Mcp-Session-Id"), version: r.Header.Get("MCP-Protocol-Version")}
	_ = json.NewDecoder(r.Body).Decode(&msg)
	s.mu.Lock()
	s.got = append(s.got, msg)
	if msg.Method == "initialize" {
		s.sessions++
		w.Header().Set("Mcp-Session-Id", fmt.Sprint("session-", s.sessions))
	}
	special := s.special
	s.mu.Unlock()
	switch {
	case s.picky && msg.Method != "initialize" && msg.version != s.version:
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":null,"error":{"code":-32000,"message":"Bad Request: Unsupported protocol version: %s"}}`, msg.version)
	case special != nil && special(w, msg):
	case msg.Method == "initialize":
		rpcAnswer(`"result":{"protocolVersion":%q,"capabilities":{%s}}`, s.version, s.abilities)(w, msg.ID)
	case r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "text/event-stream")
		for {
			_ = http.NewResponseController(w).Flush()
			select {
			case event := <-s.news:
				fmt.Fprintf(w, "data: %s\n\n", event)
			case <-r.Context().Done():
				return
			}
		}
	case len(msg.ID) == 0 || msg.Method == "":
		w.WriteHeader(http.StatusAccepted)
	default:
		rpcAnswer(twoTools)(w, msg.ID)
	}
}

// answer changes what is special while the server runs.
func (s *wireServer) answer(special func(w http.ResponseWriter, msg message) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.special = special
}

// heard returns the messages so far with that method, or without one the answers of the service.
func (s *wireServer) heard(method string) (all []message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, msg := range s.got {
		if msg.Method == method && msg.verb == http.MethodPost {
			all = append(all, msg)
		}
	}
	return all
}

func (s *wireServer) next(t *testing.T, method string) message {
	t.Helper()
	waitFor(t, "a message "+method, func() bool { return len(s.heard(method)) > 0 })
	return s.heard(method)[0]
}

// startWire starts the server and a service with an agent in web-app.
func startWire(t *testing.T, s *wireServer, change ...func(*manifest.Manifest)) (*Daemon, *chat) {
	t.Helper()
	if s.version == "" {
		s.version = "2025-11-25"
	}
	if s.abilities == "" {
		s.abilities = `"tools":{"listChanged":true}`
	}
	s.news = make(chan string)
	server := httptest.NewServer(wantsSignIn(s))
	t.Cleanup(server.Close)
	m := webApp(notion(server.URL))
	for _, fn := range change {
		fn(m)
	}
	d, _ := startQuiet(t, time.Minute, m)
	return d, openChat(t, d, "web-app", "notion")
}

// A server that speaks several revisions of the standard learns only from this header which one counts. Without it, it has to
// take the one of March 2025, and a server that does not speak that one refuses every request.
func TestTheRevisionStandsInEachRequest(t *testing.T) {
	server := &wireServer{version: "2025-06-18", picky: true}
	expired := false
	server.special = func(w http.ResponseWriter, msg message) bool {
		if msg.Method == "tools/call" && !expired {
			expired = true
			w.WriteHeader(http.StatusNotFound)
			return true
		}
		return false
	}
	d, agent := startWire(t, server)
	if got := agent.tools(); got != "search write" {
		t.Errorf("the agent gets %q", got)
	}
	ask(d, "tools/call", `{"name":"write"}`) // in another session
	noErr(t, d.warmUpstreamTools(t.Context(), "notion"))
	waitFor(t, "two streams for news", func() bool {
		server.mu.Lock()
		defer server.mu.Unlock()
		streams := 0
		for _, msg := range server.got {
			if msg.verb == http.MethodGet {
				streams++
			}
		}
		return streams == 2
	})
	server.mu.Lock()
	defer server.mu.Unlock()
	for _, msg := range server.got {
		if begins := msg.Method == "initialize"; begins != (msg.version == "") || begins != (msg.session == "") {
			t.Errorf("%s %s has the revision %q and the session %q", msg.verb, msg.Method, msg.version, msg.session)
		}
	}
}

// An agent that uses a server without MCPScope gives up when the server refuses this message, and so does the service. Else
// the status calls a server connected that takes no request.
func TestAServerThatRefusesTheEndOfTheGreeting(t *testing.T) {
	d, _ := startWire(t, &wireServer{special: func(w http.ResponseWriter, msg message) bool {
		if msg.Method != "notifications/initialized" {
			return false
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		return true
	}})
	if err := d.warmUpstreamTools(t.Context(), "notion"); err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Errorf("the service connects with %v", err)
	}
}

// useKey connects the service again, with another key for the server.
func useKey(t *testing.T, d *Daemon, key string) {
	t.Helper()
	d.mu.RLock()
	st := d.states["notion"]
	d.mu.RUnlock()
	noErr(t, d.oauth.Store.PutHeader(sentryRef, st.srv.URL, key))
	d.changeServer("notion", st, func() { st.connected = false })
	noErr(t, d.warmUpstreamTools(t.Context(), "notion"))
}

// gatewayChat is an agent that uses the servers of web-app through the gateway.
func gatewayChat(t *testing.T, d *Daemon) *chat {
	t.Helper()
	c := &chat{d: d, url: d.ListenURL() + "/mcp/r/web-app/gateway"}
	first, err := c.send(t.Context(), http.MethodPost, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`)
	noErr(t, err)
	first.Body.Close()
	c.session = first.Header.Get("Mcp-Session-Id")
	return c
}

// calling sends a request that the agent goes on waiting for.
func (c *chat) calling(t *testing.T, id, method, params string) <-chan string {
	t.Helper()
	answer := make(chan string, 1)
	go func() {
		resp, err := c.send(t.Context(), http.MethodPost, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":%q,"params":%s}`, id, method, params))
		if err != nil {
			answer <- err.Error()
			return
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		answer <- string(raw)
	}()
	return answer
}

func (c *chat) stops(t *testing.T, id string) {
	t.Helper()
	resp, err := c.send(t.Context(), http.MethodPost, fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":%s,"reason":"the person stopped it"}}`, id))
	noErr(t, err)
	resp.Body.Close()
}

func answerOf(t *testing.T, answer <-chan string) string {
	t.Helper()
	select {
	case text := <-answer:
		return text
	case <-time.After(30 * time.Second):
		t.Fatal("no answer")
		return ""
	}
}

// Agents of many chats use one session of the service at a server, and each of them counts its requests from one. So the server
// has to hear of a cancelled call by the number that the service gave it, and nobody else may lose a call.
func TestACancelReachesTheServerForItsOwnCallOnly(t *testing.T) {
	for exposure, params := range map[string]string{
		"native":  `{"name":"write"}`,
		"gateway": `{"name":"mcpscope_call_tool","arguments":{"server":"notion","tool":"write"}}`,
	} {
		t.Run(exposure, func(t *testing.T) {
			server := &wireServer{}
			d, agent := startWire(t, server, func(m *manifest.Manifest) {
				m.Repos["web-app"].Servers["notion"] = manifest.ServerToggle{Enabled: true, Exposure: exposure}
			})
			other := agent
			if exposure == "gateway" {
				agent, other = gatewayChat(t, d), gatewayChat(t, d)
			} else {
				other = openChat(t, d, "web-app", "notion")
			}
			hang, held := hold(t)
			server.answer(func(w http.ResponseWriter, msg message) bool {
				if msg.Method == "tools/call" {
					hang(w, msg.ID)
				}
				return msg.Method == "tools/call"
			})
			stopped := agent.calling(t, "5", "tools/call", params)
			only(t, held)
			goesOn := other.calling(t, "5", "tools/call", params)
			second := only(t, held)
			agent.stops(t, "5")
			if got := answerOf(t, stopped); !strings.Contains(got, "The agent stopped the request") {
				t.Errorf("the agent that cancelled gets %s", got)
			}

			cancel, call := server.next(t, "notifications/cancelled"), server.heard("tools/call")[0]
			var why struct {
				RequestID json.RawMessage
				Reason    string
			}
			noErr(t, json.Unmarshal(cancel.Params, &why))
			if string(why.RequestID) != string(call.ID) || why.Reason != "the person stopped it" || cancel.session != call.session {
				t.Errorf("the server has the call %s of %s and gets %s in %s", call.ID, call.session, cancel.Params, cancel.session)
			}
			second <- rpcAnswer(`"result":{"content":[]}`)
			if got := answerOf(t, goesOn); !strings.Contains(got, `"content"`) {
				t.Errorf("the other agent gets %s", got)
			}
			if n := len(server.heard("notifications/cancelled")); n != 1 {
				t.Errorf("the server hears %d times of a cancel", n)
			}
			d.mu.RLock()
			st := d.states["notion"]
			d.mu.RUnlock()
			st.mu.Lock()
			defer st.mu.Unlock()
			if st.lastError != "" {
				t.Errorf("the status blames the server: %s", st.lastError)
			}
		})
	}
}

// Two agents that ask the same share one request. It goes on for the other one, and the server hears nothing.
func TestACancelLeavesASharedCallAlone(t *testing.T) {
	server := &wireServer{}
	d, agent := startWire(t, server, func(m *manifest.Manifest) { m.Cache.Tier2ReadOnly = true })
	other := openChat(t, d, "web-app", "notion")
	agent.tools() // so the service knows that this tool only reads
	hang, held := hold(t)
	server.answer(func(w http.ResponseWriter, msg message) bool {
		if msg.Method == "tools/call" {
			hang(w, msg.ID)
		}
		return msg.Method == "tools/call"
	})
	first := agent.calling(t, "5", "tools/call", `{"name":"search"}`)
	call := only(t, held)
	second := other.calling(t, "5", "tools/call", `{"name":"search"}`)
	agent.stops(t, "5")
	answerOf(t, first)
	call <- rpcAnswer(`"result":{"content":[]}`)
	if got := answerOf(t, second); !strings.Contains(got, `"content"`) {
		t.Errorf("the other agent gets %s", got)
	}
	if n := len(server.heard("notifications/cancelled")); n != 0 {
		t.Errorf("the server hears %d times of a cancel", n)
	}
}

// Nobody may cancel initialize, and a call that did not leave yet must not run later.
func TestACancelBeforeTheServerIsConnected(t *testing.T) {
	server := &wireServer{}
	d, agent := startWire(t, server)
	d.mu.RLock()
	st := d.states["notion"]
	d.mu.RUnlock()
	d.changeServer("notion", st, func() { st.connected = false })
	hang, held := hold(t)
	server.answer(func(w http.ResponseWriter, msg message) bool {
		if msg.Method == "initialize" {
			hang(w, msg.ID)
		}
		return msg.Method == "initialize"
	})
	call := agent.calling(t, "5", "tools/call", `{"name":"write"}`)
	only(t, held)
	agent.stops(t, "5")
	if got := answerOf(t, call); !strings.Contains(got, "The agent stopped the request") || strings.Contains(got, "may have worked") {
		t.Errorf("the agent gets %s", got)
	}
	server.answer(nil)
	ask(d, "tools/list", "{}") // the server is there again
	if calls, cancels := server.heard("tools/call"), server.heard("notifications/cancelled"); len(calls)+len(cancels) != 0 {
		t.Errorf("the server gets %d calls and %d cancels", len(calls), len(cancels))
	}
}

// A connection that ends says nothing about the call. An agent that hears "Try again" there writes a second time.
func TestACallWhoseAnswerIsLost(t *testing.T) {
	parked := func(w http.ResponseWriter, _ json.RawMessage) { // the server keeps the answer for later, see version 2025-11-25
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "id: 1\nretry: 10\ndata: \n\n")
	}
	for name, tc := range map[string]struct {
		tool   string
		answer func(http.ResponseWriter, json.RawMessage)
		warns  bool
	}{
		"the stream ends":              {"write", parked, true},
		"the connection ends":          {"write", dropped, true},
		"a tool that only reads":       {"search", parked, false},
		"the server refuses the call":  {"write", rpcAnswer(refuses), false},
		"the server is overloaded now": {"write", httpAnswer(http.StatusServiceUnavailable), false},
		"it took too long for a proxy": {"write", httpAnswer(http.StatusGatewayTimeout), true},
	} {
		t.Run(name, func(t *testing.T) {
			server := &wireServer{}
			_, agent := startWire(t, server)
			agent.tools()
			server.answer(func(w http.ResponseWriter, msg message) bool {
				if msg.Method == "tools/call" {
					tc.answer(w, msg.ID)
				}
				return msg.Method == "tools/call"
			})
			got := answerOf(t, agent.calling(t, "5", "tools/call", fmt.Sprintf(`{"name":%q}`, tc.tool)))
			if warns := strings.Contains(got, "The request may have worked, so check before you repeat it"); warns != tc.warns || warns && strings.Contains(got, "Try again") {
				t.Errorf("the agent gets %s", got)
			}
			if n := len(server.heard("tools/call")); n != 1 {
				t.Errorf("the server gets the call %d times", n)
			}
		})
	}
}

// The first page of a list comes after the agent got an empty one in its place. Nobody has the cursor of the next page then, so
// the service reads on, and the agent hears of the whole list once. When a later page fails, a try is planned for the rest.
func TestALateListWithPagesReachesTheAgent(t *testing.T) {
	for name, fails := range map[string]bool{"all pages come": false, "a later page fails": true} {
		t.Run(name, func(t *testing.T) {
			up := startPages(t, threePages())
			d, _ := startQuiet(t, 300*time.Millisecond, webApp(notion(up.url)))
			agent := openChat(t, d, "web-app", "notion")
			late := make(chan struct{})
			up.react(func(cursor string, _ *http.Request) {
				if cursor == "" {
					<-late
				} else if fails {
					panic(http.ErrAbortHandler)
				}
			})
			if got := agent.tools(); got != "" {
				t.Fatalf("before the answer the agent gets %q", got)
			}
			close(late)
			if fails {
				waitFor(t, "a plan for a try after the second page", func() bool {
					up.mu.Lock()
					asked := len(up.asked)
					up.mu.Unlock()
					d.proxy.retries.mu.Lock()
					defer d.proxy.retries.mu.Unlock()
					return asked == 2 && d.proxy.retries.plans["notion"] != nil
				})
				if agent.told.Load() != 0 {
					t.Error("the agent hears of half a list")
				}
				up.react(nil)
				d.warm("notion") // as the try does it
			}
			waitFor(t, "the notice", func() bool { return agent.told.Load() == 1 })
			if asked := up.news(); !fails && asked != "<><a><b>" {
				t.Errorf("the service asks for the pages %s", asked)
			}
			var got []string
			for _, params := range []string{`{}`, `{"cursor":"a"}`, `{"cursor":"b"}`} {
				got = append(got, agent.list(t.Context(), "tools/list", params))
			}
			if all := strings.Join(got, " "); all != "get_page add_page ... get_user ... drop_page" {
				t.Errorf("the agent reads %q", all)
			}
			if n := agent.told.Load(); n != 1 {
				t.Errorf("the agent hears of the list %d times", n)
			}
		})
	}
}

// Most answers with HTTP 400 are about the request, and the agent needs to know what is wrong with it. In another session the
// server would not know the agent any more, and would say the same once more. Only when the server does not know the session, a
// new one helps.
func TestHTTP400IsAnAnswerOfTheServer(t *testing.T) {
	for name, tc := range map[string]struct {
		status   int
		body     string
		calls    int
		expected string
	}{
		"a wrong parameter":        {400, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"Missing query","data":{"field":"query"}}}`, 1, `"error":{"code":-32602,"message":"Missing query","data":{"field":"query"}}`},
		"another code":             {400, `{"jsonrpc":"2.0","id":null,"error":{"code":-32000,"message":"Missing query"}}`, 1, `"error":{"code":-32000,"message":"Missing query"}`},
		"no JSON":                  {400, `Missing query`, 1, "HTTP 400"},
		"a parameter named so":     {400, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"Missing session ID"}}`, 1, `"message":"Missing session ID"`},
		"an older kit":             {400, `{"jsonrpc":"2.0","id":null,"error":{"code":-32000,"message":"Bad Request: No valid session ID provided"}}`, 2, `"found"`},
		"a restart":                {400, `{"jsonrpc":"2.0","id":null,"error":{"code":-32000,"message":"Bad Request: Server not initialized"}}`, 2, `"found"`},
		"its own words":            {400, `Invalid or missing session ID`, 2, `"found"`},
		"as the standard wants it": {404, `{"jsonrpc":"2.0","id":null,"error":{"code":-32001,"message":"Session not found"}}`, 2, `"found"`},
	} {
		t.Run(name, func(t *testing.T) {
			server := &wireServer{}
			server.special = func(w http.ResponseWriter, msg message) bool {
				if msg.Method != "tools/call" {
					return false
				}
				if msg.session != "session-1" {
					rpcAnswer(`"result":{"content":[{"type":"text","text":"found"}]}`)(w, msg.ID)
					return true
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, strings.Replace(tc.body, "%s", string(msg.ID), 1))
				return true
			}
			_, agent := startWire(t, server)
			got := answerOf(t, agent.calling(t, "5", "tools/call", `{"name":"write"}`))
			if !strings.Contains(got, tc.expected) {
				t.Errorf("the agent gets %s", got)
			}
			agent.tools()
			lists := server.heard("tools/list")
			if calls, begins := len(server.heard("tools/call")), len(server.heard("initialize")); calls != tc.calls || begins != tc.calls || lists[len(lists)-1].session != fmt.Sprint("session-", tc.calls) {
				t.Errorf("the server gets the call %d times and %d sessions, and then %s", calls, begins, lists[len(lists)-1].session)
			}
		})
	}
}

// A server that begins again forgets the session in which many agents wait. One new session is enough for all of them, and the
// second call must not end the one that the first call has begun.
func TestCallsThatLoseTheirSessionTogether(t *testing.T) {
	server := &wireServer{}
	d, agent := startWire(t, server)
	other := openChat(t, d, "web-app", "notion")
	hang, held := hold(t)
	server.answer(func(w http.ResponseWriter, msg message) bool {
		if msg.Method != "tools/call" {
			return false
		}
		if msg.session == "session-1" {
			hang(w, msg.ID)
		} else {
			rpcAnswer(`"result":{"content":[{"type":"text","text":"found"}]}`)(w, msg.ID)
		}
		return true
	})
	first := agent.calling(t, "5", "tools/call", `{"name":"write"}`)
	waiting := []chan<- func(http.ResponseWriter, json.RawMessage){only(t, held)}
	second := other.calling(t, "5", "tools/call", `{"name":"write"}`)
	waiting = append(waiting, only(t, held))
	for i, answer := range []<-chan string{first, second} {
		waiting[i] <- httpAnswer(http.StatusNotFound)
		if got := answerOf(t, answer); !strings.Contains(got, `"found"`) {
			t.Errorf("agent %d gets %s", i, got)
		}
	}
	if n := len(server.heard("initialize")); n != 2 {
		t.Errorf("the service begins %d sessions, want 2", n)
	}
}

// Data says which field of a request is wrong and what fits there. A server can repeat a key of the service in it, as in the
// message. The status and the activity have only the message.
func TestTheDataOfAnErrorReachesTheAgent(t *testing.T) {
	const key = "0123456789abcdef"
	server := &wireServer{special: func(w http.ResponseWriter, msg message) bool {
		if msg.Method != "prompts/get" {
			return false
		}
		rpcAnswer(`"error":{"code":-32602,"message":"Invalid arguments","data":{"allowed":["en","ko"],"id":9007199254740993,"sent":["key %s"],"%s":true}}`, key, key)(w, msg.ID)
		return true
	}}
	d, agent := startWire(t, server)
	useKey(t, d, key)
	got := answerOf(t, agent.calling(t, "5", "prompts/get", `{"name":"translate"}`))
	const want = `"error":{"code":-32602,"message":"Invalid arguments","data":{"[REDACTED]":true,"allowed":["en","ko"],"id":9007199254740993,"sent":["key [REDACTED]"]}}`
	if !strings.Contains(got, want) {
		t.Errorf("the agent gets %s", got)
	}
	client, err := broker.NewClient(manifest.BrokerConfig{SocketPath: d.SocketPath()})
	noErr(t, err)
	if ev := lastActivity(t, client); ev.Error != "upstream RPC error -32602: Invalid arguments" {
		t.Errorf("the activity has %q", ev.Error)
	}
}
