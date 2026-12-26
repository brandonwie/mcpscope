package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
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
	special   func(w http.ResponseWriter, msg message) bool // see answer

	mu       sync.Mutex
	got      []message
	sessions int
	news     map[string]chan string // by session, for whoever listens there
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
		news := s.stream(msg.session)
		for {
			_ = http.NewResponseController(w).Flush()
			select {
			case event := <-news:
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

func (s *wireServer) stream(session string) chan string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.news[session] == nil {
		s.news[session] = make(chan string)
	}
	return s.news[session]
}

// says sends news in the newest session. The stream of an older one can still be open.
func (s *wireServer) says(event string) {
	s.mu.Lock()
	newest := fmt.Sprint("session-", s.sessions)
	s.mu.Unlock()
	select {
	case s.stream(newest) <- event:
	case <-time.After(10 * time.Second): // nobody listens, so the news does not arrive
	}
}

// asks sends a ping on the stream for news, and waits for its answer.
func (s *wireServer) asks(id string) message {
	s.says(fmt.Sprintf(`{"jsonrpc":"2.0","id":%q,"method":"ping"}`, id))
	return s.answerTo(fmt.Sprintf("%q", id))
}

// answerTo returns the answer of the service to a question, or nothing when none comes.
func (s *wireServer) answerTo(id string) message {
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		for _, msg := range s.heard("") {
			if string(msg.ID) == id {
				return msg
			}
		}
	}
	return message{}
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
	s.news = map[string]chan string{}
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
	streams := func(want int) {
		t.Helper()
		waitFor(t, "a stream for news", func() bool {
			server.mu.Lock()
			defer server.mu.Unlock()
			got := 0
			for _, msg := range server.got {
				if msg.verb == http.MethodGet {
					got++
				}
			}
			return got == want
		})
	}
	streams(1)
	ask(d, "tools/call", `{"name":"write"}`) // in another session
	noErr(t, d.warmUpstreamTools(t.Context(), "notion"))
	streams(2)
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
			// The server can go ahead with the write as soon as the agent hears 202.
			if len(server.heard("notifications/cancelled")) != 1 {
				t.Error("the service acknowledged the cancellation before it reached the server")
			}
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

// between is the moment in which a request knows that the service is connected and did not go out yet.
type between struct {
	context.Context
	do func()
}

func (b between) Value(key any) any {
	if key == (askerKey{}) {
		b.do()
	}
	return b.Context.Value(key)
}

// With many agents, one request learns that the session ended while another one goes out. That one still has to name a session,
// because a server refuses a request without one with other words, and the agent would get these.
func TestARequestGoesOutWithItsSession(t *testing.T) {
	server := &wireServer{}
	d, agent := startWire(t, server)
	server.answer(func(w http.ResponseWriter, msg message) bool {
		if msg.session == "" && msg.Method == "tools/call" {
			httpAnswer(http.StatusBadRequest)(w, msg.ID)
		}
		return msg.session == "" && msg.Method == "tools/call"
	})
	agent.tools()
	key := scope{"web-app", "notion"}
	srv, st, g, _ := d.lookup(key)
	ctx := between{t.Context(), func() {
		d.changeServer("notion", st, func() { st.upstreamSession, st.connected = "", false })
	}}
	call := rpcRequest{Method: "tools/call", Params: json.RawMessage(`{"name":"write","_meta":{"progressToken":1}}`)}
	if _, err := d.forwardGranted(ctx, upstream{key: key, srv: srv, st: st, g: g}, call); err != nil {
		t.Error(err)
	}
	if got := server.next(t, "tools/call").session; got != "session-1" {
		t.Errorf("the call names the session %q", got)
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

// progressing calls a tool as an agent that wants to hear of the progress. It returns all messages that came.
func (c *chat) progressing(t *testing.T, id, params string) []string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, c.url, strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":"tools/call","params":%s}`, id, params)))
	noErr(t, err)
	req.Header.Set("Authorization", "Bearer "+c.d.ownToken())
	req.Header.Set("Mcp-Session-Id", c.session)
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	noErr(t, err)
	defer resp.Body.Close()
	if resp.Header.Get("Content-Type") != "text/event-stream" {
		raw, _ := io.ReadAll(resp.Body)
		return []string{strings.TrimSpace(string(raw))}
	}
	var all []string
	_ = scanEvents(resp.Body, func(data []byte) bool {
		all = append(all, strings.TrimSpace(string(data)))
		return false
	})
	return all
}

// Two agents call a tool with the same number and the same progress token, as they do when each counts from one. Each hears of
// its own call only, on whichever stream the server sends the news, and with the answer as the last message.
func TestProgressIsForTheAgentThatAsked(t *testing.T) {
	for exposure, params := range map[string]string{
		"native":  `{"name":"write","arguments":{"who":%q},"_meta":{"progressToken":"p","claudecode/toolUseId":"x"}}`,
		"gateway": `{"name":"mcpscope_call_tool","arguments":{"server":"notion","tool":"write","arguments":{"who":%q}},"_meta":{"progressToken":"p"}}`,
	} {
		t.Run(exposure, func(t *testing.T) {
			const key = "0123456789abcdef"
			server := &wireServer{}
			both := make(chan struct{}, 2)
			server.special = func(w http.ResponseWriter, msg message) bool {
				if msg.Method != "tools/call" {
					return false
				}
				var call struct {
					Arguments struct{ Who string }
					Meta      struct{ ProgressToken json.RawMessage } `json:"_meta"`
				}
				_ = json.Unmarshal(msg.Params, &call)
				news := func(progress int) string {
					return fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":%s,"progress":%d,"message":"for %s with %s"}}`,
						call.Meta.ProgressToken, progress, call.Arguments.Who, key)
				}
				both <- struct{}{}
				for len(both) < 2 { // both calls run at the same time
					time.Sleep(time.Millisecond)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: %s\n\ndata: {\"jsonrpc\":\"2.0\",\"id\":\"first %s\",\"method\":\"ping\"}\n\n", news(1), call.Arguments.Who)
				_ = http.NewResponseController(w).Flush()
				server.answerTo(fmt.Sprintf(`"first %s"`, call.Arguments.Who)) // so the service has read all before it
				server.says(news(2))
				server.asks(call.Arguments.Who)
				fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[],\"who\":%q}}\n\n", msg.ID, call.Arguments.Who)
				return true
			}
			d, agent := startWire(t, server, func(m *manifest.Manifest) {
				m.Repos["web-app"].Servers["notion"] = manifest.ServerToggle{Enabled: true, Exposure: exposure}
			})
			useKey(t, d, key)
			agents := []*chat{agent, openChat(t, d, "web-app", "notion")}
			if exposure == "gateway" {
				agents = []*chat{gatewayChat(t, d), gatewayChat(t, d)}
			}
			got := make([][]string, 2)
			var all sync.WaitGroup
			for i, agent := range agents {
				all.Add(1)
				go func() {
					defer all.Done()
					got[i] = agent.progressing(t, "7", fmt.Sprintf(params, fmt.Sprint("agent ", i)))
				}()
			}
			all.Wait()
			for i, messages := range got {
				news := func(n int) string {
					return fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/progress","params":{"message":"for agent %d with [REDACTED]","progress":%d,"progressToken":"p"}}`, i, n)
				}
				answer := fmt.Sprintf(`{"jsonrpc":"2.0","id":7,"result":{"content":[],"who":"agent %d"}}`, i)
				if len(messages) < 3 || messages[0] != news(1) || messages[1] != news(2) || messages[len(messages)-1] != answer {
					t.Errorf("agent %d gets %s", i, strings.Join(messages, "\n"))
				}
			}
			left := 0
			d.proxy.askers.Range(func(any, any) bool { left++; return true })
			if left != 0 {
				t.Errorf("the service still knows %d calls that are over", left)
			}
		})
	}
}

// An agent without a stream, or one that does not ask for it, gets the answer as before.
func TestNoProgressForAnAgentThatDoesNotAsk(t *testing.T) {
	server := &wireServer{special: func(w http.ResponseWriter, msg message) bool {
		if msg.Method != "tools/call" {
			return false
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{\"progressToken\":1,\"progress\":1}}\n\n")
		fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{}}\n\n", msg.ID)
		return true
	}}
	_, agent := startWire(t, server)
	const answer = `{"jsonrpc":"2.0","id":5,"result":{}}`
	if got := agent.progressing(t, "5", `{"name":"write"}`); len(got) != 1 || got[0] != answer {
		t.Errorf("an agent that does not ask gets %q", got)
	}
	if got := answerOf(t, agent.calling(t, "5", "tools/call", `{"name":"write","_meta":{"progressToken":1}}`)); strings.TrimSpace(got) != answer {
		t.Errorf("an agent without a stream gets %q", got)
	}
}

// Some servers ask on their streams whether the service is still there, and end the session without an answer. A question for a
// person has no way to one, so the server hears that at once and need not wait.
func TestAServerGetsAnAnswerToItsQuestions(t *testing.T) {
	ping := make(chan string, 1)
	server := &wireServer{}
	server.special = func(w http.ResponseWriter, msg message) bool {
		if msg.Method != "tools/call" {
			return false
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"jsonrpc\":\"2.0\",\"id\":\"alive\",\"method\":\"ping\"}\n\n")
		_ = http.NewResponseController(w).Flush()
		pong := server.answerTo(`"alive"`) // before the end of the call
		ping <- pong.session + pong.version + string(pong.Result) + string(pong.Error)
		fmt.Fprint(w, "data: {\"jsonrpc\":\"2.0\",\"id\":8,\"method\":\"elicitation/create\",\"params\":{}}\n\n")
		fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[]}}\n\n", msg.ID)
		return true
	}
	_, agent := startWire(t, server)
	if got := answerOf(t, agent.calling(t, "5", "tools/call", `{"name":"write"}`)); !strings.Contains(got, `"content"`) {
		t.Errorf("the agent gets %s", got)
	}
	if got := <-ping; got != "session-12025-11-25{}" {
		t.Errorf("the ping gets %s", got)
	}
	if got := server.answerTo("8"); !strings.Contains(string(got.Error), "-32601") { // also when the call is over
		t.Errorf("the question gets %s%s", got.Result, got.Error)
	}
	if got := server.asks("9"); string(got.Result) != "{}" || got.session != "session-1" || got.version != "2025-11-25" {
		t.Errorf("a ping on the stream for news gets %+v", got)
	}
}

// The service keeps the prompts and the resources of a server like its tools, so it has to hear of a change of them too. A
// server tells it on the stream of an answer or on the one for news, also when it never tells of other tools.
func TestAChangeOfPromptsOrResourcesReachesTheAgent(t *testing.T) {
	for method, kind := range map[string]string{"prompts/list": "prompts", "resources/list": "resources", "resources/templates/list": "resources"} {
		for _, news := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, stream for news %t", method, news), func(t *testing.T) {
				changed := fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/%s/list_changed"}`, kind)
				version := atomic.Int32{}
				server := &wireServer{abilities: fmt.Sprintf(`"tools":{},%q:{"listChanged":true}`, kind)}
				server.special = func(w http.ResponseWriter, msg message) bool {
					switch msg.Method {
					case method:
						rpcAnswer(`"result":{"version":%d}`, version.Load())(w, msg.ID)
					case "tools/call":
						w.Header().Set("Content-Type", "text/event-stream")
						fmt.Fprintf(w, "data: %s\n\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{}}\n\n", changed, msg.ID)
					default:
						return false
					}
					return true
				}
				_, agent := startWire(t, server)
				list := func(want string) {
					t.Helper()
					if got := answerOf(t, agent.calling(t, "5", method, "{}")); !strings.Contains(got, want) {
						t.Errorf("the agent gets %s, want %s", got, want)
					}
				}
				list(`"version":0`)
				version.Add(1)
				list(`"version":0`)
				if news {
					server.says(changed)
					server.asks("read") // so the service has read all before it
				} else {
					answerOf(t, agent.calling(t, "6", "tools/call", `{"name":"write"}`))
				}
				list(`"version":1`)
				if n := len(server.heard(method)); n != 2 {
					t.Errorf("the server gets %d requests for the list", n)
				}
			})
		}
	}
}

// The service starts no tasks, so an agent that saw a tool that runs only as one would get an error for each call.
func TestAToolThatRunsOnlyAsATask(t *testing.T) {
	server := &wireServer{}
	server.special = func(w http.ResponseWriter, msg message) bool {
		if msg.Method == "tools/list" {
			rpcAnswer(`"result":{"tools":[{"name":"look"},{"name":"export","execution":{"taskSupport":"required"}},
				{"name":"count","execution":{"taskSupport":"optional"}},{"name":"draw","execution":"soon"}]}`)(w, msg.ID)
		}
		return msg.Method == "tools/list"
	}
	if _, agent := startWire(t, server); agent.tools() != "look count draw" {
		t.Errorf("the agent gets %q", agent.tools())
	}
}

// startLocal starts a service with a local server that answers each request with its number. cases are the lines of a shell for
// what it does in another way.
func startLocal(t *testing.T, cases string) *Daemon {
	t.Helper()
	m := webApp(map[string]manifest.ServerConfig{"postgres-local": {Transport: "stdio", Command: "sh", StdioMode: "daemon_managed", AllowDaemonStdio: true, Args: []string{"-c", `
i=0
while [ "$i" -lt 40 ] && read -r line; do
  i=$((i+1))
  id=${line#*\"id\":}
  id=${id%%,*}
  reply='"result":{"message":'"$i"'}'
  case "$line" in
    *notifications/initialized*) continue;;
` + cases + `
  esac
  printf '{"jsonrpc":"2.0","id":%s,%s}\n' "$id" "$reply"
done
`}}})
	repo := m.Repos["web-app"]
	repo.Path = t.TempDir()
	m.Repos["web-app"] = repo
	d, _ := startQuiet(t, time.Minute, m)
	return d
}

// The same for a local server, whose news comes from its process.
func TestALocalServerChangesItsPrompts(t *testing.T) {
	d := startLocal(t, `*tools/call*) echo '{"jsonrpc":"2.0","method":"notifications/prompts/list_changed"}';;`)
	list := func() string {
		_, answer, _ := strings.Cut(askAt(d, "s/postgres-local", "prompts/list", "{}"), " ")
		return answer
	}
	first := list()
	if !strings.Contains(first, `"message"`) {
		t.Fatalf("the agent gets %s", first)
	}
	if again := list(); again != first {
		t.Errorf("without news the agent gets %s after %s", again, first)
	}
	askAt(d, "s/postgres-local", "tools/call", `{"name":"write"}`)
	if next := list(); next == first || !strings.Contains(next, `"message"`) {
		t.Errorf("after the news the agent gets %s", next)
	}
}

// The data of an error comes from a local server too.
func TestTheDataOfAnErrorOfALocalServer(t *testing.T) {
	const refusal = `"error":{"code":-32602,"message":"Invalid arguments","data":{"allowed":["en","ko"]}}`
	d := startLocal(t, `*prompts/get*) reply='`+refusal+`';;`)
	if got := askAt(d, "s/postgres-local", "prompts/get", `{"name":"translate"}`); !strings.Contains(got, refusal) {
		t.Errorf("the agent gets %s", got)
	}
}

// A local server can end in the middle of a change. An agent that only reads that the server ended does it once more.
func TestALocalServerThatEndsInACall(t *testing.T) {
	d := startLocal(t, `*tools/call*) exit 3;;`)
	got := askAt(d, "s/postgres-local", "tools/call", `{"name":"write"}`)
	if !strings.Contains(got, "exit status 3") || !strings.Contains(got, "The request may have worked, so check before you repeat it") {
		t.Errorf("the agent gets %s", got)
	}
	d = startLocal(t, `*initialize*) exit 3;;`)
	if got := askAt(d, "s/postgres-local", "tools/call", `{"name":"write"}`); !strings.Contains(got, "exit status 3") || strings.Contains(got, "may have worked") {
		t.Errorf("a server that did not start gets no request, but the agent gets %s", got)
	}
}

// The agents of one folder share the process of a local server, and each hears of its own call only.
func TestProgressOfALocalServer(t *testing.T) {
	d := startLocal(t, `*tools/call*)
      token=${line#*\"progressToken\":}
      who=${line#*\"who\":}
      printf '{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":%s,"progress":1,"message":%s}}\n' "${token%%[,\}]*}" "${who%%\}*}";;`)
	agents := []*chat{openChat(t, d, "web-app", "postgres-local"), openChat(t, d, "web-app", "postgres-local")}
	got := make([][]string, len(agents))
	var all sync.WaitGroup
	for i, agent := range agents {
		all.Add(1)
		go func() {
			defer all.Done()
			got[i] = agent.progressing(t, "7", fmt.Sprintf(`{"name":"query","arguments":{"who":"agent %d"},"_meta":{"progressToken":"p"}}`, i))
		}()
	}
	all.Wait()
	for i, messages := range got {
		news := fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/progress","params":{"message":"agent %d","progress":1,"progressToken":"p"}}`, i)
		if len(messages) != 2 || messages[0] != news || !strings.Contains(messages[1], `"id":7,"result"`) {
			t.Errorf("agent %d gets %q", i, messages)
		}
	}
}

// A line with the right ID but no answer must not turn a write into an apparent success.
func TestLocalCallWithNoResult(t *testing.T) {
	d := startLocal(t, `*tools/call*) printf '{"jsonrpc":"2.0","id":%s}\n' "$id"; continue;;`)
	got := askAt(d, "s/postgres-local", "tools/call", `{"name":"write"}`)
	if !strings.Contains(got, "may have worked") || !strings.Contains(got, `"error"`) {
		t.Errorf("the agent gets %s", got)
	}
}
