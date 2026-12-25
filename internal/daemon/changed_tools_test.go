package daemon

import (
	"cmp"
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
	"github.com/brandonwie/mcpscope/internal/oauth"
)

const listChanged = `{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}`

// changingServer is a remote server with one tool. It counts the calls that reach it, and tells who asked.
type changingServer struct {
	url  string
	news chan string // each one goes out to whoever listens, and an empty one ends the stream

	mu      sync.Mutex
	tool    string // in the list, see page
	calls   int
	during  func(req rpcRequest) (extra string) // runs before an answer, and returns what goes out in front of it
	gone    bool                                // it does not know its session any more
	away    bool                                // it takes no new session
	refuses int                                 // the status for whoever wants to listen, or zero
	session string                              // stands in every answer. Without it, only a new session has a name
}

// startChanging starts the server and an agent service that may keep the answers of its tools.
func startChanging(t *testing.T, srv func(url string) manifest.ServerConfig) (*changingServer, *Daemon, *broker.Client) {
	t.Helper()
	up := &changingServer{news: make(chan string), tool: page("", "get_page")}
	server := httptest.NewServer(wantsSignIn(up))
	t.Cleanup(server.Close)
	up.url = server.URL
	m := webApp(map[string]manifest.ServerConfig{"notion": srv(up.url)})
	m.Cache.Tier2ReadOnly = true
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	setPauses(d, time.Hour, time.Hour) // only the test asks the server
	signInto(t, d, client, "notion", up.url)
	return up, d, client
}

func (s *changingServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req rpcRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	known, begins := r.Header.Get("Mcp-Session-Id") != "", req.Method == "initialize"
	s.mu.Lock()
	during, tool, gone, away, refuses, session := s.during, s.tool, s.gone && known, s.away, s.refuses, s.session
	if r.Method == http.MethodPost {
		s.gone = s.gone && !gone
	}
	if known && !gone && req.Method == "tools/call" {
		s.calls++
	}
	answer, ok := map[string]string{
		"initialize":     `"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{"listChanged":true}}}`,
		"tools/list":     tool,
		"tools/call":     fmt.Sprintf(`"result":{"content":[{"type":"text","text":"call %d of %s"}]}`, s.calls, r.Header.Get("Authorization")+r.Header.Get("X-Api-Key")),
		"resources/read": `"result":{"contents":[]}`,
	}[req.Method]
	s.mu.Unlock()
	if !ok {
		answer = `"error":{"code":-32601,"message":"method not found"}`
	}
	if session != "" || begins {
		w.Header().Set("Mcp-Session-Id", cmp.Or(session, "session-1"))
	}
	switch {
	case r.Method == http.MethodGet && refuses != 0:
		w.WriteHeader(refuses)
		return
	case r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "text/event-stream")
		for {
			_ = http.NewResponseController(w).Flush()
			select {
			case event := <-s.news:
				if event == "" {
					return
				}
				fmt.Fprintf(w, "data: %s\n\n", event)
			case <-r.Context().Done():
				return
			}
		}
	case gone:
		http.Error(w, "no such session", http.StatusNotFound)
		return
	case begins && away:
		http.Error(w, "still starting", http.StatusServiceUnavailable)
		return
	case !begins && !known:
		http.Error(w, "a session is missing", http.StatusBadRequest)
		return
	case len(req.ID) == 0:
		w.WriteHeader(http.StatusAccepted)
		return
	}
	extra := ""
	if during != nil {
		extra = during(req)
	}
	if extra != "" {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\ndata: {\"jsonrpc\":\"2.0\",\"id\":%s,%s}\n\n", extra, req.ID, answer)
		return
	}
	fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,%s}`, req.ID, answer)
}

func (s *changingServer) change(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn()
}

// writesNow makes get_page a tool that changes something.
func (s *changingServer) writesNow() {
	s.change(func() { s.tool = strings.Replace(s.tool, "true", "false", 1) })
}

// holdFirst stops the first answer to a method until the test lets it go on. What the answer says is decided before that.
func (s *changingServer) holdFirst(t *testing.T, method string) (there <-chan struct{}, goOn func()) {
	stop, let := make(chan struct{}), make(chan struct{})
	var held atomic.Bool
	s.change(func() {
		s.during = func(req rpcRequest) string {
			if req.Method == method && held.CompareAndSwap(false, true) {
				close(stop)
				<-let
			}
			return ""
		}
	})
	goOn = sync.OnceFunc(func() { close(let) })
	t.Cleanup(goOn)
	return stop, goOn
}

// ask sends a request as an agent in web-app. It returns where the answer came from, and the answer.
func ask(d *Daemon, method, params string) string { return askAt(d, "s/notion", method, params) }

func askAt(d *Daemon, path, method, params string) string {
	resp, err := postMCP(d.ListenURL()+"/mcp/r/web-app/"+path, d.ownToken(), strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":%s}`, method, params)))
	if err != nil {
		return err.Error()
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.Header.Get("X-MCPScope-Cache") + " " + string(raw)
}

// getPage calls the tool as often as it is told to. It returns where the answers came from, and how many of the calls reached
// the server.
func (s *changingServer) getPage(d *Daemon, times int) (string, int) {
	var from []string
	var before, after int
	s.change(func() { before = s.calls })
	for range times {
		where, _, _ := strings.Cut(ask(d, "tools/call", `{"name":"get_page","arguments":{"id":7}}`), " ")
		from = append(from, where)
	}
	s.change(func() { after = s.calls })
	return strings.Join(from, " "), after - before
}

// A tool only read, and now it writes. From the moment on in which the server tells that its tools changed, each call has to
// reach the server, whoever brings the news and also while nobody has read the new list. The status stays as it is until then.
func TestToolThatWritesAfterAChange(t *testing.T) {
	for name, tell := range map[string]func(up *changingServer, d *Daemon){
		"in the stream of events": func(up *changingServer, _ *Daemon) { up.news <- listChanged },
		"in front of an answer": func(up *changingServer, d *Daemon) {
			up.change(func() { up.during = func(rpcRequest) string { return listChanged } })
			ask(d, "resources/read", `{"uri":"page:7"}`)
			up.change(func() { up.during = nil })
		},
		"from an agent": func(_ *changingServer, d *Daemon) {
			resp, err := postMCP(d.ListenURL()+"/mcp/r/web-app/s/notion", d.ownToken(), strings.NewReader(listChanged))
			if err == nil {
				resp.Body.Close()
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			up, d, client := startChanging(t, remoteServer)
			ask(d, "tools/list", "{}")
			if from, calls := up.getPage(d, 2); from != "MISS HIT" || calls != 1 {
				t.Fatalf("a tool that only reads: %s, and %d calls", from, calls)
			}
			before, epoch := serverStatus(t, client, "notion"), d.cache.Epoch("notion")
			up.writesNow()
			tell(up, d)
			waitFor(t, "the service to hear of the change", func() bool { return d.cache.Epoch("notion") != epoch })
			d.mu.Lock() // the service does both at once, so the change is complete now
			d.mu.Unlock()
			if from, calls := up.getPage(d, 2); from != "BYPASS BYPASS" || calls != 2 {
				t.Errorf("after the change: %s, and only %d calls reached the server", from, calls)
			}
			if now := serverStatus(t, client, "notion"); now.ToolCount != before.ToolCount || now.ReadOnlyToolCount != before.ReadOnlyToolCount {
				t.Errorf("the status had %d tools, %d only read, and now %d and %d", before.ToolCount, before.ReadOnlyToolCount, now.ToolCount, now.ReadOnlyToolCount)
			}
			if list := ask(d, "tools/list", "{}"); !strings.HasPrefix(list, "MISS") || !strings.Contains(list, "get_page") {
				t.Errorf("the agent asks for the new list and gets %s", list)
			}
			if from, calls := up.getPage(d, 2); from != "BYPASS BYPASS" || calls != 2 {
				t.Errorf("with the new list: %s, and only %d calls reached the server", from, calls)
			}
			// When the server says again that it only reads, its answers can be kept once more.
			up.change(func() { up.tool = page("", "get_page") })
			d.upstreamChanged("notion")
			ask(d, "tools/list", "{}")
			if from, calls := up.getPage(d, 2); from != "MISS HIT" || calls != 1 {
				t.Errorf("a tool that only reads again: %s, and %d calls", from, calls)
			}
		})
	}
}

// Two agents make the same call while the server is slow, so they share one request. Then the server tells that its tools
// changed. The call that never reached the server could be one that writes, so it goes there itself.
func TestSharedCallDuringAChange(t *testing.T) {
	up, d, _ := startChanging(t, remoteServer)
	ask(d, "tools/list", "{}")
	there, goOn := up.holdFirst(t, "tools/call")
	const call = `{"name":"get_page","arguments":{"id":7}}`
	answers := make(chan string, 2)
	go func() { answers <- ask(d, "tools/call", call) }()
	reached(t, there, answers)
	go func() { answers <- ask(d, "tools/call", call) }()
	time.Sleep(100 * time.Millisecond) // by then, the second one waits for the first
	up.writesNow()
	d.upstreamChanged("notion")
	goOn()
	first, second := <-answers, <-answers
	up.change(func() {
		if up.calls != 2 || first == second {
			t.Errorf("%d of 2 calls reached the server:\n%s%s", up.calls, first, second)
		}
	})
}

// An answer with the old list can come after the news that the list changed, and also after the new list.
func TestOldListAfterAChange(t *testing.T) {
	up, d, _ := startChanging(t, remoteServer)
	there, goOn := up.holdFirst(t, "tools/list")
	late := make(chan string, 1)
	go func() { late <- ask(d, "tools/list", "{}") }()
	reached(t, there, late)
	up.writesNow()
	d.upstreamChanged("notion")
	if list := ask(d, "tools/list", "{}"); !strings.Contains(list, `"readOnlyHint":false`) {
		t.Fatalf("the new list is %s", list)
	}
	goOn()
	if list := <-late; !strings.Contains(list, `"readOnlyHint":true`) {
		t.Fatalf("the late list is %s", list)
	}
	if from, calls := up.getPage(d, 2); from != "BYPASS BYPASS" || calls != 2 {
		t.Errorf("after the late list: %s, and only %d calls reached the server", from, calls)
	}
}

// The same for a list from the session before. Nobody else gets it either.
func TestOldListAfterANewSession(t *testing.T) {
	up, d, _ := startChanging(t, remoteServer)
	there, goOn := up.holdFirst(t, "tools/list")
	late := make(chan string, 1)
	go func() { late <- ask(d, "tools/list", "{}") }()
	reached(t, there, late)
	up.writesNow()
	up.change(func() { up.gone = true })
	ask(d, "resources/read", `{"uri":"page:7"}`)
	goOn()
	if list := <-late; !strings.Contains(list, `"readOnlyHint":true`) {
		t.Fatalf("the late list is %s", list)
	}
	if from, calls := up.getPage(d, 2); from != "BYPASS BYPASS" || calls != 2 {
		t.Errorf("after the late list: %s, and only %d calls reached the server", from, calls)
	}
	if list := ask(d, "tools/list", "{}"); !strings.Contains(list, `"readOnlyHint":false`) {
		t.Errorf("the next agent gets the old list: %s", list)
	}
}

// A server that begins again knows nobody, so it cannot tell that its tools are other ones now. The service hears of that in many
// ways, and each of them ends what rests on the old list. The status stays as it is until somebody reads the new one.
func TestToolsOfAServerThatBeginsAgain(t *testing.T) {
	const page7 = `{"uri":"page:7"}`
	nextStream := func(change func(up *changingServer)) func(up *changingServer, d *Daemon) {
		return func(up *changingServer, d *Daemon) {
			up.news <- "{}" // so the stream is open
			up.change(func() { change(up) })
			epoch := d.cache.Epoch("notion")
			up.news <- ""
			// The service waits 2 s before it asks for another one.
			for end := time.Now().Add(20 * time.Second); d.cache.Epoch("notion") == epoch && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			}
		}
	}
	for name, begin := range map[string]func(up *changingServer, d *Daemon){
		"a request gets a 404": func(up *changingServer, d *Daemon) {
			up.change(func() { up.gone = true })
			ask(d, "resources/read", page7)
		},
		"it takes no new session yet": func(up *changingServer, d *Daemon) {
			up.change(func() { up.gone, up.away = true, true })
			ask(d, "resources/read", page7)
			up.change(func() { up.away = false })
		},
		"an answer names another session": func(up *changingServer, d *Daemon) {
			up.change(func() { up.session = "session-2" })
			ask(d, "resources/read", page7)
		},
		"an error names another session": func(up *changingServer, d *Daemon) {
			up.change(func() { up.session = "session-2" })
			ask(d, "prompts/get", `{"name":"hello"}`)
		},
		"the stream of events gets a 404":            nextStream(func(up *changingServer) { up.refuses = http.StatusNotFound }),
		"the stream of events gets a 400":            nextStream(func(up *changingServer) { up.refuses = http.StatusBadRequest }), // from older servers
		"the stream of events names another session": nextStream(func(up *changingServer) { up.session = "session-2" }),
	} {
		t.Run(name, func(t *testing.T) {
			up, d, client := startChanging(t, remoteServer)
			ask(d, "tools/list", "{}")
			if from, calls := up.getPage(d, 2); from != "MISS HIT" || calls != 1 {
				t.Fatalf("a tool that only reads: %s, and %d calls", from, calls)
			}
			before := serverStatus(t, client, "notion")
			up.writesNow()
			begin(up, d)
			if from, calls := up.getPage(d, 2); from != "BYPASS BYPASS" || calls != 2 {
				t.Errorf("after that: %s, and only %d calls reached the server", from, calls)
			}
			if now := serverStatus(t, client, "notion"); now.ToolCount != before.ToolCount || now.ReadOnlyToolCount != before.ReadOnlyToolCount {
				t.Errorf("the status had %d tools, %d only read, and now %d and %d", before.ToolCount, before.ReadOnlyToolCount, now.ToolCount, now.ReadOnlyToolCount)
			}
			if list := ask(d, "tools/list", "{}"); !strings.Contains(list, `"readOnlyHint":false`) {
				t.Errorf("an agent asks for the list again and gets %s", list)
			}
		})
	}
}

// Many servers forget a session that nobody used for a while, and nothing else is new. The next list brings the cache back, also when
// the request for it is the one that finds out.
func TestCacheAfterANewSession(t *testing.T) {
	for name, first := range map[string]func(d *Daemon){
		"another request finds out": func(d *Daemon) { ask(d, "resources/read", `{"uri":"page:7"}`) },
		"the list itself":           func(d *Daemon) { d.cache.Clear() },
	} {
		t.Run(name, func(t *testing.T) {
			up, d, _ := startChanging(t, remoteServer)
			ask(d, "tools/list", "{}")
			up.change(func() { up.gone = true })
			first(d)
			if list := ask(d, "tools/list", "{}"); !strings.HasPrefix(list, "MISS") {
				t.Errorf("the list is from the session before: %s", list)
			}
			if from, calls := up.getPage(d, 2); from != "MISS HIT" || calls != 1 {
				t.Errorf("a tool that only reads: %s, and %d calls", from, calls)
			}
		})
	}
}

// The answer to a slow request can come from a session that the server does not know any more, while it takes no new one yet. The
// service is not connected then: the server would refuse everything that comes without a session.
func TestLateAnswerFromTheSessionBefore(t *testing.T) {
	for name, method := range map[string]string{"an answer": "resources/read", "a refusal": "prompts/get"} {
		t.Run(name, func(t *testing.T) {
			up, d, _ := startChanging(t, remoteServer)
			there, goOn := up.holdFirst(t, method)
			late := make(chan string, 1)
			go func() { late <- ask(d, method, "{}") }()
			reached(t, there, late)
			up.change(func() { up.gone, up.away = true, true })
			if _, calls := up.getPage(d, 1); calls != 0 {
				t.Fatal("the server knows the session")
			}
			up.change(func() { up.away = false })
			goOn()
			<-late
			if answer := ask(d, "tools/call", `{"name":"get_page"}`); !strings.Contains(answer, "call 1 of") {
				t.Errorf("the server is back, and an agent gets %s", answer)
			}
		})
	}
}

// Nothing from before counts after a pause or at another address.
func TestAnswersEndWithTheirServer(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]func(t *testing.T, up *changingServer, d *Daemon, client *broker.Client){
		"a pause": func(t *testing.T, _ *changingServer, _ *Daemon, client *broker.Client) {
			noErr(t, client.DisableServer(ctx, "notion"))
			noErr(t, client.EnableServer(ctx, "notion"))
		},
		"another address": func(t *testing.T, up *changingServer, d *Daemon, client *broker.Client) {
			noErr(t, edit(d, func(m *manifest.Manifest) { m.Servers["notion"] = remoteServer(up.url + "/v2") }))
			signInto(t, d, client, "notion", up.url+"/v2")
		},
	} {
		t.Run(name, func(t *testing.T) {
			up, d, client := startChanging(t, remoteServer)
			ask(d, "tools/list", "{}")
			if from, calls := up.getPage(d, 2); from != "MISS HIT" || calls != 1 {
				t.Fatalf("a tool that only reads: %s, and %d calls", from, calls)
			}
			change(t, up, d, client)
			if from, calls := up.getPage(d, 1); from == "HIT" || calls != 1 {
				t.Errorf("afterwards: %s, and %d calls", from, calls)
			}
		})
	}
}

// Each process of a local server says itself which of its tools only read, and gives no answers of the one before.
func TestAnswersEndWithTheirProcess(t *testing.T) {
	m := webApp(map[string]manifest.ServerConfig{"notion": localRecords})
	repo := m.Repos["web-app"]
	repo.Path = t.TempDir()
	m.Repos["web-app"] = repo
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	const call = `{"name":"get_record","arguments":{"id":7}}`
	for _, step := range []struct {
		process string
		then    func()
	}{
		{"the first process", func() { d.toolsChanged("notion") }},
		{"the same one with other tools", func() {
			d.mu.Lock()
			for _, b := range d.bridges {
				b.state.cancel()
			}
			d.mu.Unlock()
			waitFor(t, "the process to end", func() bool {
				d.mu.RLock()
				defer d.mu.RUnlock()
				return len(d.bridges) == 0
			})
		}},
		{"the next process", func() {}},
	} {
		var from []string
		for _, answer := range []string{ask(d, "tools/call", call), ask(d, "tools/list", "{}"), ask(d, "tools/call", call), ask(d, "tools/call", call)} {
			where, _, _ := strings.Cut(answer, " ")
			from = append(from, where)
		}
		if got := strings.Join(from, " "); got != "BYPASS MISS MISS HIT" {
			t.Errorf("%s: %s", step.process, got)
		}
		step.then()
	}
}

// Where an access token lives for a minute, the service renews the sign-in before each request. That is no other account, so the
// cache works as for any other server. Only after a new sign-in, nothing from before counts.
func TestCacheWithShortTokens(t *testing.T) {
	for name, tc := range map[string]struct {
		path       string
		list, call [2]string
	}{
		"native": {"s/notion", [2]string{"tools/list", "{}"}, [2]string{"tools/call", `{"name":"get_page"}`}},
		"through the gateway": {"gateway", [2]string{"tools/call", `{"name":"mcpscope_search_tools","arguments":{"server":"notion"}}`},
			[2]string{"tools/call", `{"name":"mcpscope_call_tool","arguments":{"server":"notion","tool":"get_page"}}`}},
	} {
		t.Run(name, func(t *testing.T) {
			up, d, client := startChanging(t, remoteServer)
			if tc.path == "gateway" {
				noErr(t, edit(d, func(m *manifest.Manifest) {
					m.Repos["web-app"].Servers["notion"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
				}))
				noErr(t, client.Reload(t.Context()))
			}
			var renewals, lists atomic.Int32
			tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"access_token":"access-%[1]d","refresh_token":"refresh-%[1]d","token_type":"Bearer","expires_in":60}`, renewals.Add(1))
			}))
			t.Cleanup(tokens.Close)
			up.change(func() {
				up.during = func(req rpcRequest) string {
					if req.Method == "tools/list" {
						lists.Add(1)
					}
					return ""
				}
			})
			for _, signIn := range []string{"the first sign-in", "the next one"} {
				noErr(t, d.oauth.Store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: up.url, AccessToken: "access-0", RefreshToken: "refresh-0",
					ClientID: "fake", TokenEndpoint: tokens.URL, ExpiresAt: time.Now().Add(time.Minute)}))
				lists.Store(0)
				var from []string
				for _, request := range [][2]string{tc.list, tc.list, tc.list, tc.call, tc.call, tc.call} {
					where, _, _ := strings.Cut(askAt(d, tc.path, request[0], request[1]), " ")
					from = append(from, where)
				}
				if got, sent := strings.Join(from[3:], " "), lists.Load(); got != "MISS HIT HIT" || sent != 1 {
					t.Errorf("%s: the calls are %s, and the server had to send its list %d times", signIn, got, sent)
				}
			}
			if n := renewals.Load(); n < 4 {
				t.Errorf("only %d renewals, so this test shows nothing", n)
			}
		})
	}
}

// The answers of one account are not for another one, and what its tools do says nothing about the ones of another. The service
// hears later of what another process did, and the browser can show the end of a sign-in a moment before the service has done
// everything else.
func TestAnswersBelongToOneAccount(t *testing.T) {
	signIn := func(store *oauth.Store, url, account string) error {
		return store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: url, AccessToken: account})
	}
	setKey := func(store *oauth.Store, url, account string) error { return store.PutHeader(sentryRef, url, account) }
	for name, tc := range map[string]struct {
		srv        func(url string) manifest.ServerConfig
		use        func(store *oauth.Store, url, account string) error
		path       string
		list, call [2]string
	}{
		"another sign-in": {remoteServer, signIn, "s/notion", [2]string{"tools/list", "{}"}, [2]string{"tools/call", `{"name":"get_page"}`}},
		"another key":     {keyServer, setKey, "s/notion", [2]string{"tools/list", "{}"}, [2]string{"tools/call", `{"name":"get_page"}`}},
		"through the gateway": {remoteServer, signIn, "gateway", [2]string{"tools/call", `{"name":"mcpscope_search_tools","arguments":{"server":"notion"}}`},
			[2]string{"tools/call", `{"name":"mcpscope_call_tool","arguments":{"server":"notion","tool":"get_page"}}`}},
	} {
		t.Run(name, func(t *testing.T) {
			up, d, client := startChanging(t, tc.srv)
			otherProcess, err := oauth.NewStore(d.opts.StateDir)
			noErr(t, err)
			noErr(t, tc.use(otherProcess, up.url, "account-1"))
			if tc.path == "gateway" {
				noErr(t, edit(d, func(m *manifest.Manifest) {
					m.Repos["web-app"].Servers["notion"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
				}))
			}
			noErr(t, client.Reload(t.Context()))
			list := askAt(d, tc.path, tc.list[0], tc.list[1])
			for _, want := range []string{"MISS", "HIT"} {
				if answer := askAt(d, tc.path, tc.call[0], tc.call[1]); !strings.HasPrefix(answer, want) || !strings.Contains(answer, "account-1") {
					t.Fatalf("the first account gets %s, want a %s", answer, want)
				}
			}
			noErr(t, tc.use(otherProcess, up.url, "account-2"))
			for _, want := range []string{"BYPASS", "BYPASS", "MISS", "HIT"} {
				if want == "MISS" { // nobody knew before what the tools do for this account
					if again := askAt(d, tc.path, tc.list[0], tc.list[1]); again != list {
						t.Errorf("the second account gets another list, or the one of the first: %s", again)
					}
				}
				if answer := askAt(d, tc.path, tc.call[0], tc.call[1]); !strings.HasPrefix(answer, want) || !strings.Contains(answer, "account-2") {
					t.Errorf("the second account gets %s, want a %s", answer, want)
				}
			}
		})
	}
}
