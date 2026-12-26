package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

const (
	wikiPath = "/mcp/r/web-app/s/deepwiki"
	// oneSearch is what a server gets from somebody who looks for its page to sign in.
	oneSearch = "POST initialize, GET, GET, GET"
	saveKey   = "save one with: mcpscope vault set-header deepwiki <header> --value-stdin"
)

// later changes the state of deepwiki as time does it. Without defer, a state that a test did not expect
// would keep the lock, and the test would hang.
func later(d *Daemon, passes func(*serverState)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.states["deepwiki"]
	st.mu.Lock()
	defer st.mu.Unlock()
	passes(st)
}

// A server can show its tools to everybody and want a key for some of them. A call of such a tool fails,
// and nothing else does: its agent reads why and what helps, and all the others go on.
func TestRefusedCallIsOneCall(t *testing.T) {
	const refused = "deepwiki refused the tool `private` (HTTP 401)"
	const words = "MCPScope: " + refused + ". Its other tools work. If this tool needs an API key, " + saveKey
	up := startOpenServer(t, answers{"tools/call private": httpAnswer(401)})
	d, client := startWith(t, up.url)
	post(t, d, wikiPath, "tools/call", `{"name":"write"}`)
	log := readEvents(t, d)
	log.next("hello")
	up.requests()
	for range 3 { // an agent that does not give up
		if got := post(t, d, wikiPath, "tools/call", `{"name":"private"}`); got != words {
			t.Errorf("the agent got\n%s, want\n%s", got, words)
		}
	}
	const again = "POST tools/call, " + oneRound + ", " + oneSearch
	if got := up.requests(); got != again+", POST tools/call, POST tools/call" {
		t.Errorf("the server got %q", got)
	}
	if a := lastActivity(t, client); a.Reason != refused || a.Error != words || a.Blocked != "" || a.Tool != "private" {
		t.Errorf("activity %+v", a)
	}
	want := failure.RefusedCall{Method: "tools/call", Tool: "private", HTTPStatus: 401}
	if got, s := log.catchUp(client), serverStatus(t, client, "deepwiki"); got != "servers" || s.OAuthStatus != "none" || !s.Connected || s.ToolCount != 2 || s.LastError != "" || s.RefusedCall == nil || *s.RefusedCall != want {
		t.Errorf("topics %q, status %+v, refused %+v", got, s, s.RefusedCall)
	}
	if nap := d.tryDue(); nap != 0 {
		t.Errorf("the service plans a check of a server that works, and looks at that in %s", nap)
	}

	later(d, func(st *serverState) { st.question.asked = time.Now().Add(-time.Minute) })
	post(t, d, wikiPath, "tools/call", `{"name":"private"}`)
	if got := up.requests(); got != again {
		t.Errorf("after a minute the server got %q", got)
	}
	_, client = restart(t, d, time.Hour, time.Hour)
	if s := answered(t, client); s.OAuthStatus != "none" || s.RefusedCall != nil {
		t.Errorf("after a restart: %+v", s)
	}
}

// A server can show its tools and let no stranger use any of them. Then nobody says that others work.
func TestServerThatOnlyShowsItsTools(t *testing.T) {
	up := startOpenServer(t, answers{"tools/call": httpAnswer(403)})
	d, client := startWith(t, up.url)
	for _, tool := range []string{"search", "write"} {
		want := "MCPScope: deepwiki refused the tool `" + tool + "` (HTTP 403). If this tool needs an API key, " + saveKey
		if got := post(t, d, wikiPath, "tools/call", fmt.Sprintf(`{"name":%q}`, tool)); got != want {
			t.Errorf("the agent got\n%s, want\n%s", got, want)
		}
	}
	// Somebody who wants to sign in hears of it, also much later.
	later(d, func(st *serverState) { st.refused.at = time.Now().Add(-refusedNews) })
	res, err := client.LoginServer(context.Background(), "deepwiki", true)
	noErr(t, err)
	if got, _ := json.Marshal(res); string(got) != `{"refused_call":{"http_status":403,"method":"tools/call","offers_sign_in":false,"tool":"write"},"server":"deepwiki","sign_in":"not_needed"}` {
		t.Errorf("the sign-in got %s", got)
	}
}

// The service does not always hear whether the server is still open. Then the last answer counts.
func TestRefusedCallAndNoAnswer(t *testing.T) {
	for name, now := range map[string]answers{
		"no connection": {"tools/call": httpAnswer(401), "initialize": dropped},
		"no time":       {"tools/call": httpAnswer(401), "initialize": httpAnswer(503)},
		"no list":       {"tools/call": httpAnswer(401), "tools/list": httpAnswer(429)},
	} {
		t.Run(name, func(t *testing.T) {
			up := startOpenServer(t, answers{})
			d, client := startWith(t, up.url)
			up.now.Store(&now)
			if got := post(t, d, wikiPath, "tools/call", `{"name":"write"}`); !strings.HasPrefix(got, "MCPScope: deepwiki refused the tool `write` (HTTP 401). ") || !strings.HasSuffix(got, saveKey) {
				t.Errorf("the agent got %s", got)
			}
			if s := answered(t, client); s.OAuthStatus != "none" || s.ToolCount != 2 || s.LastError != "" {
				t.Errorf("status %+v", s)
			}
			if got := up.count("GET"); got != 0 {
				t.Errorf("the service looked for a page to sign in, %d times", got)
			}
		})
	}
}

// The question gets the list of tools on a connection of its own. That does not end an earlier problem with
// the list, so the service still tries it again by itself.
func TestRefusedCallKeepsThePlanForAProblem(t *testing.T) {
	up := startOpenServer(t, answers{})
	d, client := startWith(t, up.url)
	setPauses(d, time.Hour, time.Hour)
	up.now.Store(&answers{"tools/list": httpAnswer(502)})
	d.warm("deepwiki")
	if s := serverStatus(t, client, "deepwiki"); s.ToolCount != 0 || s.LastError == "" || len(planned(d)) != 1 {
		t.Fatalf("a server without its list: %+v, plans %v", s, planned(d))
	}
	setPauses(d, 10*time.Millisecond, 40*time.Millisecond)
	up.now.Store(&answers{"tools/call": httpAnswer(401)})
	post(t, d, wikiPath, "tools/call", `{"name":"write"}`)
	waitFor(t, "the list", func() bool {
		s := serverStatus(t, client, "deepwiki")
		return s.ToolCount == 2 && s.LastError == ""
	})
}

// The refusal can come from a session that the server does not know any more, while it takes no new one
// yet. The next call then begins with another session.
func TestRefusedCallFromTheSessionBefore(t *testing.T) {
	there, let := make(chan struct{}), make(chan struct{})
	up := startOpenServer(t, answers{"initialize": withSession, "tools/call private": func(w http.ResponseWriter, id json.RawMessage) {
		close(there)
		<-let
		httpAnswer(401)(w, id)
	}})
	d, _ := startWith(t, up.url)
	setPauses(d, time.Hour, time.Hour)
	refused := make(chan string, 1)
	go func() {
		answer, _ := agentAsks(context.Background(), d, "deepwiki", "tools/call", `{"name":"private"}`)
		refused <- answer
	}()
	reached(t, there, refused)
	up.now.Store(&answers{"initialize": httpAnswer(503), "": httpAnswer(404)})
	post(t, d, wikiPath, "tools/call", `{"name":"write"}`)
	up.now.Store(&answers{"initialize": withSession})
	close(let)
	if got := <-refused; !strings.Contains(got, "refused the tool") {
		t.Fatalf("the slow agent got %s", got)
	}
	up.requests()
	post(t, d, wikiPath, "tools/call", `{"name":"write"}`)
	if got := up.requests(); got != "POST initialize, POST notifications/initialized, POST tools/call" {
		t.Errorf("for the next call the server got %q", got)
	}
}

// Where somebody can sign in, that is the way to the tool.
func TestRefusedCallWhereSomebodyCanSignIn(t *testing.T) {
	up := startOpenServer(t, answers{})
	d, client := startWith(t, up.url)
	up.now.Store(&answers{"tools/call": httpAnswer(401), "/.well-known/oauth-authorization-server": func(w http.ResponseWriter, _ json.RawMessage) {
		fmt.Fprintf(w, `{"issuer":%[1]q,"authorization_endpoint":"%[1]s/authorize","token_endpoint":"%[1]s/token"}`, up.url)
	}})
	const want = "MCPScope: deepwiki refused the tool `write` (HTTP 401). Sign in for this tool with: mcpscope login deepwiki"
	if got := post(t, d, wikiPath, "tools/call", `{"name":"write"}`); got != want {
		t.Errorf("the agent got\n%s, want\n%s", got, want)
	}
	if s := serverStatus(t, client, "deepwiki"); s.OAuthStatus != "none" || s.RefusedCall == nil || !s.RefusedCall.OffersSignIn {
		t.Errorf("status %+v, refused %+v", s, s.RefusedCall)
	}
}

// Many agents can get a refusal at the same moment. The server hears one question for all of them.
func TestManyRefusedCalls(t *testing.T) {
	up := startOpenServer(t, answers{"tools/call": httpAnswer(401)})
	d, _ := startWith(t, up.url)
	up.requests()
	var agents sync.WaitGroup
	for range 10 {
		agents.Add(1)
		go func() {
			defer agents.Done()
			if answer, err := agentAsks(context.Background(), d, "deepwiki", "tools/call", `{"name":"write"}`); err != nil || !strings.Contains(answer, "refused the tool") {
				t.Errorf("an agent got %s, %v", answer, err)
			}
		}()
	}
	agents.Wait()
	if n, m := up.count("POST initialize"), up.count("POST tools/list"); n != 2 || m != 1 { // one of them for the page to sign in
		t.Errorf("%d connections and %d lists", n, m)
	}
}

// A tool is not the only thing that a server can refuse. A list is empty then, so that the agent does not
// give up on the server.
func TestRefusedRequestIsOneRequest(t *testing.T) {
	up := startOpenServer(t, answers{"resources/read": httpAnswer(401), "resources/list": httpAnswer(403)})
	d, client := startWith(t, up.url)
	post(t, d, wikiPath, "tools/call", `{"name":"write"}`)
	const want = "MCPScope: deepwiki refused the request `resources/read` (HTTP 401). Its tools work. If this request needs an API key, " + saveKey
	if got := post(t, d, wikiPath, "resources/read", `{"uri":"wiki://one"}`); got != want {
		t.Errorf("the agent got\n%s, want\n%s", got, want)
	}
	if got := asAgent(t, d, "deepwiki", "resources/list", "{}"); !strings.Contains(got, `"resources":[]`) {
		t.Errorf("the agent got %s", got)
	}
	if s := serverStatus(t, client, "deepwiki"); s.OAuthStatus != "none" || s.RefusedCall == nil || s.RefusedCall.Method != "resources/list" || s.RefusedCall.HTTPStatus != 403 {
		t.Errorf("status %+v, refused %+v", s, s.RefusedCall)
	}
}

// The words are the same behind the gateway.
func TestRefusedCallBehindTheGateway(t *testing.T) {
	up := startOpenServer(t, answers{"tools/call": httpAnswer(401)})
	m := webApp(deepwiki(up.url))
	m.Repos["web-app"].Servers["deepwiki"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	answered(t, client)
	const want = "MCPScope: deepwiki refused the tool `write` (HTTP 401). If this tool needs an API key, " + saveKey
	if got := post(t, d, "/mcp/r/web-app/gateway", "tools/call", `{"name":"mcpscope_call_tool","arguments":{"server":"deepwiki","tool":"write"}}`); got != want {
		t.Errorf("the agent got\n%s, want\n%s", got, want)
	}
	if s := serverStatus(t, client, "deepwiki"); s.OAuthStatus != "none" || s.RefusedCall == nil || s.RefusedCall.Tool != "write" {
		t.Errorf("status %+v, refused %+v", s, s.RefusedCall)
	}
}

// The status shows a refused call until the same call works, or for an hour.
func TestRefusedCallIsForgotten(t *testing.T) {
	up := startOpenServer(t, answers{"tools/call private": httpAnswer(401), "resources/read": httpAnswer(401)})
	d, client := startWith(t, up.url)
	log := readEvents(t, d)
	log.next("hello")
	shown := func() string {
		if c := serverStatus(t, client, "deepwiki").RefusedCall; c != nil {
			return strings.TrimSpace(c.Method + " " + c.Tool)
		}
		return ""
	}
	post(t, d, wikiPath, "tools/call", `{"name":"private"}`)
	post(t, d, wikiPath, "tools/call", `{"name":"write"}`)
	if got := shown(); got != "tools/call private" {
		t.Errorf("another tool works, and the status shows %q", got)
	}
	up.now.Store(&answers{"resources/read": httpAnswer(401)})
	post(t, d, wikiPath, "tools/call", `{"name":"private"}`)
	if got, topics := shown(), log.catchUp(client); got != "" || topics != "servers" {
		t.Errorf("the tool works, and the status shows %q, topics %q", got, topics)
	}

	post(t, d, wikiPath, "resources/read", `{"uri":"wiki://one"}`)
	if got, topics := shown(), log.catchUp(client); got != "resources/read" || topics != "servers" {
		t.Errorf("the next refusal: the status shows %q, topics %q", got, topics)
	}
	later(d, func(st *serverState) { st.refused.at = time.Now().Add(-refusedNews) })
	d.refresh() // the watcher does this every 2 s
	if topics, got := log.catchUp(client), shown(); got != "" || topics != "servers" {
		t.Errorf("after an hour the status shows %q, topics %q", got, topics)
	}
	d.refresh()
	if topics := log.catchUp(client); topics != "" {
		t.Errorf("the end of the hour came twice: %q", topics)
	}
}
