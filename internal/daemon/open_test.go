package daemon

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
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

// openServer is a remote server that lets everybody in. It keeps the method of each request.
type openServer struct {
	url      string
	now      atomic.Pointer[answers]
	signedIn atomic.Int32 // requests with a sign-in
	mu       sync.Mutex
	asked    []string
}

func startOpenServer(t *testing.T, first answers) *openServer {
	t.Helper()
	s := &openServer{}
	s.now.Store(&first)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		s.mu.Lock()
		s.asked = append(s.asked, strings.TrimSpace(r.Method+" "+req.Method))
		s.mu.Unlock()
		if r.Header.Get("Authorization") != "" {
			s.signedIn.Add(1)
		}
		if r.Method == http.MethodPost {
			s.now.Load().reply(w, req)
		} else if page := (*s.now.Load())[r.URL.Path]; page != nil {
			page(w, nil)
		} else {
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return s
}

// requests returns what the server got since the last call.
func (s *openServer) requests() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	asked := strings.Join(s.asked, ", ")
	s.asked = nil
	return asked
}

// oneRound is what a server gets that somebody asks whether it needs a sign-in.
const oneRound = "POST initialize, POST notifications/initialized, POST tools/list"

func deepwiki(url string) map[string]manifest.ServerConfig {
	return map[string]manifest.ServerConfig{"deepwiki": remoteServer(url)}
}

// count tells how many of these requests the server got since the last call of requests.
func (s *openServer) count(request string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Count(strings.Join(s.asked, " "), request)
}

// startWith starts a daemon that has deepwiki on in web-app, and waits for the answer of that server.
func startWith(t *testing.T, url string) (*Daemon, *broker.Client) {
	t.Helper()
	d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(deepwiki(url)))
	setPauses(d, 10*time.Millisecond, 40*time.Millisecond)
	client := start(t, d)
	answered(t, client)
	return d, client
}

// nobodyKnows checks that the service says so.
func nobodyKnows(t *testing.T, client *broker.Client, want bool) {
	t.Helper()
	if got := serverStatus(t, client, "deepwiki").SignInUnknown; got != want {
		t.Errorf("sign_in_unknown is %v, want %v", got, want)
	}
}

// answered waits until the service has its answer from deepwiki, or gives up.
func answered(t *testing.T, client *broker.Client) broker.ServerStatus {
	t.Helper()
	waitFor(t, "the answer of deepwiki", func() bool { return !serverStatus(t, client, "deepwiki").Connecting })
	return serverStatus(t, client, "deepwiki")
}

// signedOut checks that deepwiki looks like a server that waits for its sign-in, and nothing else.
func signedOut(t *testing.T, client *broker.Client) {
	t.Helper()
	if s := serverStatus(t, client, "deepwiki"); s.Authenticated || s.OAuthStatus != "sign_in_required" || s.Status != "pending auth" || s.Connected || s.ToolCount != 0 || s.LastError != "" {
		t.Errorf("a server that is signed out: %+v", s)
	}
}

// A server that needs no sign-in works as soon as it is in the settings.
func TestOpenServerNeedsNoSignIn(t *testing.T) {
	up := startOpenServer(t, answers{})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(nil))
	log := readEvents(t, d)
	log.next("hello")
	noErr(t, edit(d, func(m *manifest.Manifest) {
		m.Servers = deepwiki(up.url)
		m.Repos["web-app"].Servers["deepwiki"] = manifest.ServerToggle{Enabled: true}
	}))
	noErr(t, client.Reload(context.Background()))
	for want := []string{"config", "auth", "servers"}; len(want) > 0; { // a slow service tells all of them at once
		told := log.next("change").Topics
		want = slices.DeleteFunc(want, func(topic string) bool { return slices.Contains(told, topic) })
	}
	if s := serverStatus(t, client, "deepwiki"); !s.Authenticated || s.OAuthStatus != "none" || s.Status != "ready" || !s.Connected || s.ToolCount != 2 || s.ReadOnlyToolCount != 1 {
		t.Fatalf("a server that needs no sign-in: %+v", s)
	}
	if got := up.requests(); got != oneRound {
		t.Errorf("the service asked %q", got)
	}
	if answer := asAgent(t, d, "deepwiki", "tools/list", "{}"); !strings.Contains(answer, `"search"`) {
		t.Errorf("an agent got %s", answer)
	}
	if answer := asAgent(t, d, "deepwiki", "tools/call", `{"name":"write"}`); strings.Contains(answer, "MCPScope") {
		t.Errorf("an agent got %s", answer)
	}
	if got := log.catchUp(client); got != "" {
		t.Errorf("the requests of an agent published %q", got)
	}
	if n := up.signedIn.Load(); n != 0 {
		t.Errorf("%d requests with a sign-in that nobody has", n)
	}
}

// Every other answer means that the server waits for a sign-in, as it did before. Nobody asks it
// again, whatever happens in the service.
func TestClosedServerIsAskedOnce(t *testing.T) {
	text := func(body string) func(http.ResponseWriter, json.RawMessage) {
		return func(w http.ResponseWriter, _ json.RawMessage) { _, _ = w.Write([]byte(body)) }
	}
	const handshake, session = "POST initialize", "POST initialize, POST notifications/initialized"
	for name, tc := range map[string]struct {
		does answers
		gets string
	}{
		"wants a sign-in":             {answers{"": httpAnswer(401)}, handshake},
		"forbids it":                  {answers{"": httpAnswer(403)}, handshake},
		"wants a sign-in for more":    {answers{"notifications/initialized": httpAnswer(401)}, session},
		"forbids more":                {answers{"notifications/initialized": httpAnswer(403)}, session},
		"wants a sign-in for a list":  {answers{"tools/list": httpAnswer(401)}, oneRound},
		"forbids a list":              {answers{"tools/list": httpAnswer(403)}, oneRound},
		"has nothing there":           {answers{"": httpAnswer(404)}, handshake},
		"is a web page":               {answers{"": text("<html>")}, handshake},
		"says nothing":                {answers{"": text("")}, handshake},
		"answers somebody else":       {answers{"": text(`{"jsonrpc":"2.0","id":-1,"result":{}}`)}, handshake},
		"refuses":                     {answers{"initialize": rpcAnswer(refuses)}, handshake},
		"refuses a list":              {answers{"tools/list": rpcAnswer(refuses)}, oneRound},
		"has no such method":          {answers{"tools/list": rpcAnswer(`"error":{"code":-32601,"message":"method not found"}`)}, oneRound},
		"has no list":                 {answers{"tools/list": rpcAnswer(`"result":{}`)}, oneRound},
		"has something else for list": {answers{"tools/list": rpcAnswer(`"result":{"tools":"none"}`)}, oneRound},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			up := startOpenServer(t, tc.does)
			d, client := startWith(t, up.url)
			if got := up.requests(); got != tc.gets {
				t.Errorf("the service asked %q, want %q", got, tc.gets)
			}
			signedOut(t, client)
			nobodyKnows(t, client, false)
			if got := revision(t, client); got != 1 {
				t.Errorf("%d changes that nobody can see", got-1)
			}
			if nap := d.tryDue(); nap != 0 {
				t.Errorf("the service wants to ask again, and looks at that in %s", nap)
			}

			up.now.Store(&answers{}) // It would let the service in now, but nobody asks.
			for _, method := range []string{"initialize", "tools/list", "tools/call"} {
				asAgent(t, d, "deepwiki", method, `{"name":"write"}`)
			}
			noErr(t, client.Reload(ctx))
			noErr(t, client.DisableServer(ctx, "deepwiki"))
			noErr(t, client.EnableServer(ctx, "deepwiki"))
			d.warm("deepwiki")
			answered(t, client)
			signedOut(t, client)
			_, client = restart(t, d, time.Hour, time.Hour)
			answered(t, client)
			signedOut(t, client)
			if got := up.requests(); got != "" {
				t.Errorf("the service asked again: %q", got)
			}
		})
	}
}

// A server that does not answer tells nothing. So nothing changes for whoever looks at it, and the
// service goes on with its usual pauses until it knows.
func TestSilentServerIsAskedAgain(t *testing.T) {
	type answer = func(http.ResponseWriter, json.RawMessage)
	begins := func(kind, text string) answer { // and breaks off
		return func(w http.ResponseWriter, _ json.RawMessage) {
			w.Header().Set("Content-Type", kind)
			_, _ = w.Write([]byte(text))
			w.(http.Flusher).Flush()
			dropped(w, nil)
		}
	}
	for name, does := range map[string]func(hangs answer) answers{
		"no connection":    func(answer) answers { return answers{"": dropped} },
		"no answer":        func(hangs answer) answers { return answers{"": hangs} },
		"half a handshake": func(answer) answers { return answers{"notifications/initialized": dropped} },
		"no list":          func(answer) answers { return answers{"tools/list": dropped} },
		"no list in time":  func(hangs answer) answers { return answers{"tools/list": hangs} },
		"half a list":      func(answer) answers { return answers{"tools/list": begins("application/json", `{"jsonrpc":"2.0",`)} },
		"half a stream":    func(answer) answers { return answers{"tools/list": begins("text/event-stream", ": hello\n\n")} },
	} {
		t.Run(name, func(t *testing.T) {
			end := make(chan struct{})
			defer close(end)
			up := startOpenServer(t, does(func(http.ResponseWriter, json.RawMessage) { <-end }))
			d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(deepwiki(up.url)))
			setPauses(d, 10*time.Millisecond, 40*time.Millisecond)
			d.proxy.retries.limit = 100 * time.Millisecond
			client := start(t, d)
			thirdTry := func() bool { return up.count("POST initialize") >= 3 }
			waitFor(t, "the third try", thirdTry)
			signedOut(t, client)
			nobodyKnows(t, client, true)
			if got := revision(t, client); got != 1 {
				t.Errorf("%d changes that nobody can see", got-1)
			}

			noErr(t, d.Shutdown(context.Background()))
			up.now.Store(&answers{}) // before the next start, because the first check can come at once
			d, client = restart(t, d, 10*time.Millisecond, 40*time.Millisecond)
			waitFor(t, "the server that answers", func() bool { return serverStatus(t, client, "deepwiki").Status == "ready" })
			nobodyKnows(t, client, false)
			waitFor(t, "the end of the plan", func() bool { return len(planned(d)) == 0 })
		})
	}
}

// The network can also end in the middle of an answer. That is no answer, whatever the system calls it.
func TestNetworkIsNoAnswer(t *testing.T) {
	for _, errno := range []syscall.Errno{
		syscall.ECONNRESET, syscall.ECONNABORTED, syscall.ENOTCONN, syscall.ENETRESET, syscall.ENETDOWN, syscall.ENETUNREACH,
		syscall.EHOSTUNREACH, syscall.ETIMEDOUT, syscall.EADDRNOTAVAIL, syscall.EPIPE, syscall.ENOBUFS, syscall.EPERM,
	} {
		for kind, begins := range map[string]string{"application/json": `{"jsonrpc":"2.0",`, "text/event-stream": "event: message\ndata: {"} {
			body := io.MultiReader(strings.NewReader(begins), iotest.ErrReader(&net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", errno)}))
			_, err := new(Daemon).readRPC(t.Context(), &http.Response{Header: http.Header{"Content-Type": {kind}}, Body: io.NopCloser(body)}, serverStream{id: "deepwiki"}, 1)
			if !errors.Is(err, errno) || isAnswer(err) {
				t.Errorf("%s counts as an answer of the server: %v", kind, err)
			}
		}
	}
}

// A server that is busy or has a problem just now does not say whether it needs a sign-in. When that is
// over, it is open without anybody's help.
func TestRefusalThatPasses(t *testing.T) {
	for _, status := range []int{408, 425, 429, 500, 503} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			up := startOpenServer(t, answers{"": func(w http.ResponseWriter, _ json.RawMessage) {
				if status == http.StatusTooManyRequests { // else the service waits some minutes
					w.Header().Set("Retry-After", "1")
				}
				w.WriteHeader(status)
			}})
			_, client := startWith(t, up.url)
			signedOut(t, client)
			if got := revision(t, client); got != 1 {
				t.Errorf("%d changes that nobody can see", got-1)
			}
			up.now.Store(&answers{})
			waitFor(t, "the server that answers", func() bool { return serverStatus(t, client, "deepwiki").Status == "ready" })
		})
	}
}

// Such a server gets few requests until then. The pauses add up to the clock of this test, and the server
// is off everywhere, so nobody else tries.
func TestFirstTenMinutesOfARefusal(t *testing.T) {
	for status, want := range map[int]struct{ least, most int }{503: {7, 8}, 429: {2, 3}} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			up := startOpenServer(t, answers{"": httpAnswer(status)})
			m := webApp(deepwiki(up.url))
			m.Repos["web-app"].Servers["deepwiki"] = manifest.ServerToggle{}
			d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
			answered(t, client)
			asked := []string{"POST initialize"}
			for clock := time.Duration(0); ; asked = append(asked, "POST initialize") {
				p := planned(d)["deepwiki"]
				if clock += p.due.Sub(p.last); clock > 10*time.Minute {
					break
				}
				tryNow(t, d, "deepwiki")
			}
			if got := up.requests(); got != strings.Join(asked, ", ") || len(asked) < want.least || len(asked) > want.most {
				t.Errorf("the server got %q, want %d to %d requests", got, want.least, want.most)
			}
		})
	}
}

// A sign-out, the plan of an earlier failure and somebody who wants to sign in all need the same answer.
// The server gets one question for all of them.
func TestOneQuestionAtATime(t *testing.T) {
	up := startOpenServer(t, answers{"": httpAnswer(500)})
	d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(deepwiki(up.url)))
	setPauses(d, time.Hour, time.Hour)
	client := start(t, d)
	answered(t, client)
	signInto(t, d, client, "deepwiki", up.url)
	d.warm("deepwiki") // it fails, so there is a plan for the next try
	d.proxy.retries.mu.Lock()
	p := d.proxy.retries.plans["deepwiki"]
	d.proxy.retries.mu.Unlock()
	asked, end := make(chan struct{}, 9), make(chan struct{})
	up.now.Store(&answers{"tools/list": func(w http.ResponseWriter, id json.RawMessage) {
		asked <- struct{}{}
		<-end
		rpcAnswer(twoTools)(w, id)
	}})
	up.requests()

	noErr(t, client.LogoutServer(context.Background(), "deepwiki"))
	<-asked
	tried, signedIn := make(chan struct{}), make(chan map[string]any)
	go func() { d.try("deepwiki", p); close(tried) }()
	go func() {
		res, err := client.LoginServer(context.Background(), "deepwiki", true)
		if err != nil {
			t.Error(err)
		}
		signedIn <- res
	}()
	const search = "POST initialize, GET, GET, GET" // for a page where somebody can sign in
	waitFor(t, "the end of the search", func() bool { return up.count("GET") == 3 })
	close(end)
	<-tried
	if res := <-signedIn; res["sign_in"] != "not_needed" {
		t.Errorf("the sign-in got %v", res)
	}
	if got := up.requests(); got != oneRound+", "+search {
		t.Errorf("the server got %q", got)
	}
	if s := answered(t, client); s.OAuthStatus != "none" || s.ToolCount != 2 {
		t.Errorf("after the question: %+v", s)
	}
}

// withSession is initialize at a server that forgets its sessions when a test wants it.
func withSession(w http.ResponseWriter, id json.RawMessage) {
	w.Header().Set("Mcp-Session-Id", "one")
	rpcAnswer(`"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}`)(w, id)
}

// A sign-out puts another state in the place of the old one. A question for the old state would end with
// it, and the new one would ask the server again at once.
func TestNobodyAsksDuringASignOut(t *testing.T) {
	ctx := context.Background()
	up := startOpenServer(t, answers{"": httpAnswer(401)})
	d, client := startWith(t, up.url)
	loop, stop := context.WithCancel(ctx)
	defer stop()
	lost := make(chan int, 1)
	go func() { // like the loop that tries servers again, but without a pause
		n := 0
		for loop.Err() == nil {
			if errors.Is(d.ask(ctx, "deepwiki"), context.Canceled) {
				n++
			}
		}
		lost <- n
	}()
	for i := range 20 {
		if i%2 == 0 {
			signInto(t, d, client, "deepwiki", up.url)
		}
		up.requests()
		noErr(t, client.LogoutServer(ctx, "deepwiki"))
		answered(t, client)
		if got := up.requests(); got != "POST initialize" {
			t.Errorf("sign-out %d: the server got %q", i+1, got)
		}
	}
	stop()
	if n := <-lost; n > 0 {
		t.Errorf("%d questions were for a state that was about to go", n)
	}
}

// An open server can want a sign-in later. Then it is signed out from the first request on that shows it,
// and nobody asks it again. A refused call of a tool alone does not show it, see refused_call_test.go.
func TestOpenServerCanClose(t *testing.T) {
	for name, tc := range map[string]struct {
		does   answers
		method string // of an agent, or empty for a check of the service
	}{
		"its list":                       {answers{"tools/list": httpAnswer(401)}, "tools/list"},
		"its list, for good":             {answers{"tools/list": httpAnswer(403)}, "tools/list"},
		"everything":                     {answers{"": httpAnswer(401), "initialize": httpAnswer(401)}, "tools/call"},
		"its tools and its list":         {answers{"tools/call": httpAnswer(401), "tools/list": httpAnswer(403)}, "tools/call"},
		"what it keeps and its list":     {answers{"resources/read": httpAnswer(403), "tools/list": httpAnswer(401)}, "resources/read"},
		"its tools, and it has no list":  {answers{"tools/call": httpAnswer(401), "tools/list": rpcAnswer(refuses)}, "tools/call"},
		"the next session":               {answers{"initialize": httpAnswer(401), "tools/list": httpAnswer(404)}, "tools/list"},
		"the rest of the next session":   {answers{"notifications/initialized": httpAnswer(403), "tools/list": httpAnswer(404)}, "tools/list"},
		"its list, while nobody uses it": {answers{"tools/list": httpAnswer(401)}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			up := startOpenServer(t, answers{"initialize": withSession})
			d, client := startWith(t, up.url)
			if s := serverStatus(t, client, "deepwiki"); s.OAuthStatus != "none" || s.ToolCount != 2 {
				t.Fatalf("an open server: %+v", s)
			}
			log := readEvents(t, d)
			log.next("hello")
			up.now.Store(&tc.does)
			if tc.method == "" {
				d.warm("deepwiki")
			} else {
				if answer := asAgent(t, d, "deepwiki", tc.method, `{"name":"write"}`); !strings.Contains(answer, "deepwiki is signed out") || !strings.Contains(answer, "mcpscope login deepwiki") {
					t.Errorf("the agent got %s", answer)
				}
				if a := lastActivity(t, client); a.Reason != "deepwiki is signed out" {
					t.Errorf("activity %+v", a)
				}
			}
			if got := log.catchUp(client); got != "auth,servers" {
				t.Errorf("topics %q", got)
			}
			signedOut(t, client)

			up.now.Store(&answers{})
			up.requests()
			asAgent(t, d, "deepwiki", "tools/list", "{}")
			if nap := d.tryDue(); nap != 0 {
				t.Errorf("the service wants to ask again, and looks at that in %s", nap)
			}
			_, client = restart(t, d, time.Hour, time.Hour)
			signedOut(t, client)
			if got := up.requests(); got != "" {
				t.Errorf("the service asked again: %q", got)
			}
		})
	}
}

// Each request has an answer of its own, so one that is refused does not end the others.
func TestClosingLetsOtherRequestsEnd(t *testing.T) {
	up := startOpenServer(t, answers{})
	d, client := startWith(t, up.url)
	waiting, end := make(chan struct{}), make(chan struct{})
	up.now.Store(&answers{
		"tools/call": func(w http.ResponseWriter, id json.RawMessage) {
			close(waiting)
			<-end
			rpcAnswer(`"result":{"content":[]}`)(w, id)
		},
		"tools/list": httpAnswer(401),
	})
	answer := make(chan string, 1)
	go func() {
		text, err := agentAsks(context.Background(), d, "deepwiki", "tools/call", `{"name":"write"}`)
		if err != nil {
			text = err.Error()
		}
		answer <- text
	}()
	<-waiting
	asAgent(t, d, "deepwiki", "tools/list", "{}")
	signedOut(t, client)
	close(end)
	if got := <-answer; !strings.Contains(got, `"content":[]`) {
		t.Errorf("the other request got %s", got)
	}
	signedOut(t, client)
}

// A server can work without a sign-in and offer one, for example for more requests in an hour. Then
// the stored sign-in counts, also while it does not work.
func TestStoredSignInWins(t *testing.T) {
	up := startOpenServer(t, answers{})
	d, client := startWith(t, up.url)
	otherProcess, err := oauth.NewStore(d.opts.StateDir)
	noErr(t, err)
	for _, signOut := range []struct {
		name string
		do   func() error
	}{
		{"sign out", func() error { return client.LogoutServer(context.Background(), "deepwiki") }},
		{"sign out in another process", func() error {
			return errors.Join(otherProcess.Delete("deepwiki", up.url), client.Reload(context.Background()))
		}},
	} {
		up.requests()
		signInto(t, d, client, "deepwiki", up.url)
		nobodyKnows(t, client, false) // the sign-in counts
		if s := serverStatus(t, client, "deepwiki"); s.OAuthStatus != "authenticated" || !s.Authenticated {
			t.Fatalf("signed in: %+v", s)
		}
		before := up.signedIn.Load()
		asAgent(t, d, "deepwiki", "tools/list", "{}")
		if got, n := up.requests(), up.signedIn.Load()-before; got != oneRound || n != 3 {
			t.Errorf("the account needs a session of its own: %q, %d requests with the sign-in", got, n)
		}

		noErr(t, d.oauth.Store.Put(oauth.TokenRecord{ServerID: "deepwiki", UpstreamURL: up.url, AccessToken: "fake", ExpiresAt: time.Now().Add(-time.Hour)}))
		noErr(t, client.Reload(context.Background()))
		if answer := asAgent(t, d, "deepwiki", "tools/call", `{"name":"write"}`); !strings.Contains(answer, "deepwiki is signed out") {
			t.Errorf("a sign-in that ended: %s", answer)
		}
		if s, got := answered(t, client), up.requests(); s.OAuthStatus != "sign_in_required" || got != "" {
			t.Errorf("a sign-in that ended: %+v, and the server got %q", s, got)
		}

		before = up.signedIn.Load()
		noErr(t, signOut.do())
		if s := answered(t, client); s.OAuthStatus != "none" || s.ToolCount != 2 {
			t.Errorf("%s: %+v", signOut.name, s)
		}
		if got, n := up.requests(), up.signedIn.Load()-before; got != oneRound || n != 0 {
			t.Errorf("%s: the service asked %q, %d times with a sign-in", signOut.name, got, n)
		}
	}
	// There is no sign-in to delete, so agents go on.
	before := revision(t, client)
	noErr(t, client.LogoutServer(context.Background(), "deepwiki"))
	if s, got := answered(t, client), up.requests(); s.OAuthStatus != "none" || !s.Connected || got != "" || revision(t, client) != before {
		t.Errorf("a sign-out without a sign-in: %+v, and the server got %q", s, got)
	}
}

// Somebody can want to sign in at a server that offers no sign-in. When it is open, there is nothing to
// do. An older answer of the server can be wrong by then, so the service asks it again first.
func TestSignInThatNobodyNeeds(t *testing.T) {
	ctx := context.Background()
	const search = "POST initialize, GET, GET, GET" // for a page where somebody can sign in
	pause := func(_ *Daemon, c *broker.Client, _ string) { noErr(t, c.DisableServer(ctx, "deepwiki")) }
	for name, tc := range map[string]struct {
		first, now answers
		also       func(d *Daemon, c *broker.Client, url string)
		err        string // or nothing when nobody needs the sign-in
		gets       string
		status     string // after the end of a pause
	}{
		"open":              {answers{}, answers{}, nil, "", search, "none"},
		"open and paused":   {answers{}, answers{}, pause, "", search, "none"},
		"open by now":       {answers{"": httpAnswer(401)}, answers{}, nil, "", search + ", " + oneRound, "none"},
		"answers by now":    {answers{"": dropped}, answers{}, nil, "", search + ", " + oneRound, "none"},
		"closed":            {answers{"": httpAnswer(401)}, answers{"": httpAnswer(401)}, nil, "HTTP 405", search + ", POST initialize", "sign_in_required"},
		"closed and paused": {answers{"": httpAnswer(401)}, answers{}, pause, "HTTP 405", search, "none"},
		"has a sign-in":     {answers{}, answers{}, func(d *Daemon, c *broker.Client, url string) { signInto(t, d, c, "deepwiki", url) }, "HTTP 405", search, "authenticated"},
		"can have one":      {answers{}, answers{"/.well-known/openid-configuration": httpAnswer(503)}, nil, "HTTP 503", search, "none"},
	} {
		t.Run(name, func(t *testing.T) {
			up := startOpenServer(t, tc.first)
			d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(deepwiki(up.url)))
			setPauses(d, time.Hour, time.Hour)
			client := start(t, d)
			answered(t, client)
			if tc.also != nil {
				tc.also(d, client, up.url)
			}
			up.now.Store(&tc.now)
			up.requests()
			res, err := client.LoginServer(ctx, "deepwiki", true)
			if got := up.requests(); got != tc.gets {
				t.Errorf("the server got %q, want %q", got, tc.gets)
			}
			if tc.err == "" && (err != nil || len(res) != 2 || res["server"] != "deepwiki" || res["sign_in"] != "not_needed") {
				t.Errorf("got %v and %v", res, err)
			} else if tc.err != "" && (err == nil || !strings.Contains(err.Error(), "oauth discovery failed") || !strings.Contains(err.Error(), tc.err)) {
				t.Errorf("the error is %v, want %q", err, tc.err)
			}
			noErr(t, client.EnableServer(ctx, "deepwiki"))
			if s := answered(t, client); s.OAuthStatus != tc.status {
				t.Errorf("after the sign-in: %+v", s)
			}
		})
	}
}

// An open server can also offer a sign-in. Then somebody can use it, and agents need not wait for that.
func TestSignInAtAnOpenServer(t *testing.T) {
	up := startOpenServer(t, answers{})
	up.now.Store(&answers{"/.well-known/oauth-authorization-server": func(w http.ResponseWriter, _ json.RawMessage) {
		fmt.Fprintf(w, `{"issuer":%[1]q,"authorization_endpoint":"%[1]s/authorize","token_endpoint":"%[1]s/token"}`, up.url)
	}})
	srv := remoteServer(up.url)
	srv.OAuth = &manifest.OAuthConfig{ClientID: "mcpscope"}
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"deepwiki": srv}))
	answered(t, client)
	res, err := client.LoginServer(context.Background(), "deepwiki", true)
	noErr(t, err)
	defer d.oauth.CancelLogin("deepwiki")
	if page, _ := res["auth_url"].(string); !strings.HasPrefix(page, up.url+"/authorize?") {
		t.Errorf("the sign-in did not start: %v", res)
	}
	if s := serverStatus(t, client, "deepwiki"); s.OAuthStatus != "none" || s.Status != "ready" {
		t.Errorf("during the sign-in: %+v", s)
	}
}

// Somebody signs in while the service still waits for the answer of the server. The rest of the question
// goes on without that sign-in, and its answer does not count.
func TestSignInDuringTheQuestion(t *testing.T) {
	waiting, end := make(chan struct{}), make(chan struct{})
	up := startOpenServer(t, answers{"notifications/initialized": func(w http.ResponseWriter, _ json.RawMessage) {
		close(waiting)
		<-end
	}})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(deepwiki(up.url)))
	<-waiting
	noErr(t, d.oauth.Store.Put(oauth.TokenRecord{ServerID: "deepwiki", UpstreamURL: up.url, AccessToken: "fake"}))
	close(end)
	waitFor(t, "the end of the question", func() bool {
		d.mu.RLock()
		defer d.mu.RUnlock()
		st := d.states["deepwiki"]
		st.mu.Lock()
		defer st.mu.Unlock()
		return !st.connecting
	})
	if got, n := up.requests(), up.signedIn.Load(); got != oneRound || n != 0 {
		t.Errorf("the service asked %q, %d times with a sign-in", got, n)
	}
	if s := serverStatus(t, client, "deepwiki"); s.OAuthStatus != "authenticated" || s.Connected {
		t.Errorf("signed in: %+v", s)
	}
	if raw, err := os.ReadFile(openPath(d.opts.StateDir)); err == nil {
		t.Errorf("the service keeps an answer that nobody needs: %s", raw)
	}
}

// The answer can come after somebody changed the server. Then it is about another one.
func TestLateAnswerChangesNothing(t *testing.T) {
	for name, act := range map[string]func(d *Daemon, client *broker.Client) error{
		"paused": func(_ *Daemon, c *broker.Client) error { return c.DisableServer(context.Background(), "deepwiki") },
		"another address": func(d *Daemon, _ *broker.Client) error {
			return edit(d, func(m *manifest.Manifest) { m.Servers = deepwiki("https://deepwiki.invalid/mcp") })
		},
	} {
		t.Run(name, func(t *testing.T) {
			up := startOpenServer(t, answers{"": dropped})
			d, client := startWith(t, up.url)
			d.mu.Lock()
			old, late := d.states["deepwiki"], d.newStateLocked(remoteServer(up.url))
			d.mu.Unlock()
			noErr(t, act(d, client))
			noErr(t, client.Reload(context.Background()))
			before := revision(t, client)
			if used := d.settle("deepwiki", remoteServer(up.url), old, late); used || revision(t, client) != before {
				t.Error("the old answer counts")
			}
			if raw, err := os.ReadFile(openPath(d.opts.StateDir)); err == nil {
				t.Errorf("the service keeps the old answer: %s", raw)
			}
		})
	}
}

// Only the pauses decide when a silent server is asked again. Else every switch of every other server
// would cost a request.
func TestChangesDoNotHurryTheService(t *testing.T) {
	ctx := context.Background()
	up := startOpenServer(t, answers{"": dropped})
	d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(deepwiki(up.url)))
	setPauses(d, time.Hour, time.Hour)
	client := start(t, d)
	answered(t, client)
	up.requests()
	noErr(t, edit(d, func(m *manifest.Manifest) { m.Servers["linear"] = remoteServer("https://linear.invalid/mcp") }))
	noErr(t, client.Reload(ctx))
	noErr(t, client.DisableServer(ctx, "linear"))
	noErr(t, flip(d, client, "web-app", "deepwiki", false))
	noErr(t, flip(d, client, "web-app", "deepwiki", true))
	answered(t, client)
	if got := up.requests(); got != "" {
		t.Errorf("the service asked %q", got)
	}
}

// The service asks a server again when somebody gives it a reason, and only then.
func TestWhenTheServiceAsksAgain(t *testing.T) {
	ctx := context.Background()
	toggle := func(m *manifest.Manifest, on bool) {
		m.Repos["web-app"].Servers["deepwiki"] = manifest.ServerToggle{Enabled: on}
	}
	server := func(m *manifest.Manifest, change func(*manifest.ServerConfig)) {
		srv := m.Servers["deepwiki"]
		change(&srv)
		m.Servers["deepwiki"] = srv
	}
	var was manifest.ServerConfig
	for name, tc := range map[string]struct {
		changes []func(*manifest.Manifest)
		also    func(*broker.Client) error
		asks    bool
	}{
		"sign out": {nil, func(c *broker.Client) error { return c.LogoutServer(ctx, "deepwiki") }, true},
		"another address": {[]func(*manifest.Manifest){
			func(m *manifest.Manifest) { server(m, func(s *manifest.ServerConfig) { s.URL += "/mcp" }) },
		}, nil, true},
		"remove and add": {[]func(*manifest.Manifest){
			func(m *manifest.Manifest) {
				was = m.Servers["deepwiki"]
				delete(m.Servers, "deepwiki")
				delete(m.Repos["web-app"].Servers, "deepwiki")
			},
			func(m *manifest.Manifest) {
				m.Servers = map[string]manifest.ServerConfig{"deepwiki": was}
				toggle(m, true)
			},
		}, nil, true},
		"another header": {[]func(*manifest.Manifest){
			func(m *manifest.Manifest) {
				server(m, func(s *manifest.ServerConfig) { s.Headers = map[string]string{"X-Team": "docs"} })
			},
		}, nil, false},
		"turn it off and on": {[]func(*manifest.Manifest){
			func(m *manifest.Manifest) { toggle(m, false) },
			func(m *manifest.Manifest) { toggle(m, true) },
		}, nil, false},
		"pause and resume": {nil, func(c *broker.Client) error {
			return errors.Join(c.DisableServer(ctx, "deepwiki"), c.EnableServer(ctx, "deepwiki"))
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			up := startOpenServer(t, answers{"": httpAnswer(401)})
			d, client := startWith(t, up.url)
			up.now.Store(&answers{})
			up.requests()
			for _, change := range tc.changes {
				noErr(t, errors.Join(edit(d, change), client.Reload(ctx)))
			}
			if tc.also != nil {
				noErr(t, tc.also(client))
			}
			s, got := answered(t, client), up.requests()
			if tc.asks && (got != oneRound || s.OAuthStatus != "none" || s.ToolCount != 2) || !tc.asks && (got != "" || s.OAuthStatus != "sign_in_required") {
				t.Errorf("the server got %q, and the status is %+v", got, s)
			}
		})
	}
}

// A paused server gets no request at all, so the service asks when the pause ends.
func TestPausedServerIsNotAsked(t *testing.T) {
	ctx := context.Background()
	waiting, end := make(chan struct{}), make(chan struct{})
	up := startOpenServer(t, answers{"tools/list": func(w http.ResponseWriter, id json.RawMessage) {
		close(waiting)
		<-end
		rpcAnswer(twoTools)(w, id)
	}})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(deepwiki(up.url)))
	<-waiting
	noErr(t, client.DisableServer(ctx, "deepwiki"))
	close(end)
	answered(t, client)
	up.now.Store(&answers{})
	up.requests()
	noErr(t, client.Reload(ctx))
	d, client = restart(t, d, time.Hour, time.Hour)
	if nap := d.tryDue(); nap != 0 {
		t.Errorf("the service wants to ask a paused server, and looks at that in %s", nap)
	}
	if s, got := answered(t, client), up.requests(); s.OAuthStatus != "disabled" || got != "" {
		t.Errorf("a paused server got %q: %+v", got, s)
	}
	nobodyKnows(t, client, true)
	noErr(t, client.EnableServer(ctx, "deepwiki"))
	if s, got := answered(t, client), up.requests(); s.OAuthStatus != "none" || got != oneRound {
		t.Errorf("after the pause the server got %q: %+v", got, s)
	}
}

// Nobody uses a server that is off everywhere. It is asked once, as a server with a sign-in is
// contacted once, and the service does not go on when it hears nothing.
func TestServerThatIsOffIsAskedOnce(t *testing.T) {
	up := startOpenServer(t, answers{"": dropped})
	m := webApp(deepwiki(up.url))
	m.Repos["web-app"].Servers["deepwiki"] = manifest.ServerToggle{}
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	answered(t, client)
	if got := up.requests(); got != "POST initialize" {
		t.Errorf("the service asked %q", got)
	}
	due := func() time.Duration {
		d.proxy.retries.mu.Lock()
		for _, p := range d.proxy.retries.plans {
			p.due = time.Now()
		}
		d.proxy.retries.mu.Unlock()
		return d.tryDue()
	}
	if nap := due(); nap != longestNap {
		t.Errorf("the next look at the plan is in %s, want %s", nap, longestNap)
	}
	if got := up.requests(); got != "" {
		t.Errorf("nobody wants the server, and it got %q", got)
	}
	up.now.Store(&answers{})
	noErr(t, flip(d, client, "web-app", "deepwiki", true))
	due()
	waitFor(t, "the server that somebody wants", func() bool { return serverStatus(t, client, "deepwiki").Status == "ready" })
}

// The first request after a restart gets an answer, also when the server has a problem just then. The
// file for it is as private as its neighbours, and holds no key.
func TestOpenServerIsRemembered(t *testing.T) {
	up := startOpenServer(t, answers{})
	d, _ := startWith(t, up.url+"/FAKE-PATH?key=FAKE-KEY")
	path := openPath(d.opts.StateDir)
	raw, err := os.ReadFile(path)
	noErr(t, err)
	if !strings.Contains(string(raw), `"deepwiki"`) || !strings.Contains(string(raw), `"open":true`) || strings.Contains(string(raw), "FAKE") {
		t.Errorf("the file holds %s", raw)
	}
	for name, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		if info, err := os.Stat(name); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %o", name, info.Mode(), err, want)
		}
	}
	up.now.Store(&answers{"": dropped})
	d, client := restart(t, d, time.Hour, time.Hour)
	if answer := asAgent(t, d, "deepwiki", "tools/list", "{}"); !strings.Contains(answer, "deepwiki closed the connection") {
		t.Errorf("the first request after a restart got %s", answer)
	}
	if s := serverStatus(t, client, "deepwiki"); s.OAuthStatus != "none" || s.LastError != "EOF" {
		t.Errorf("an open server that does not answer: %+v", s)
	}

	noErr(t, os.WriteFile(path, []byte("{"), 0o600)) // so nobody knows any more
	up.now.Store(&answers{})
	_, client = restart(t, d, time.Hour, time.Hour)
	if s := answered(t, client); s.OAuthStatus != "none" {
		t.Errorf("with a damaged file: %+v", s)
	}
}

// Without its settings the service forgets every server. When somebody removed the whole folder, that
// must not bring a part of it back.
func TestRemovedFolderStaysAway(t *testing.T) {
	open, closed := startOpenServer(t, answers{}), startOpenServer(t, answers{"": httpAnswer(401)})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{
		"deepwiki": remoteServer(open.url), "linear": remoteServer(closed.url),
	}))
	waitFor(t, "both answers", func() bool {
		return serverStatus(t, client, "deepwiki").OAuthStatus == "none" && !serverStatus(t, client, "linear").SignInUnknown
	})
	folder := d.opts.StateDir
	waitFor(t, "the end of the folder", func() bool { return os.RemoveAll(folder) == nil })
	waitFor(t, "the end of the servers", func() bool {
		d.refresh()
		return len(d.listServerViews()) == 0
	})
	noErr(t, d.Shutdown(context.Background()))
	if left, err := filepath.Glob(filepath.Join(folder, "*", "*")); err != nil || left != nil {
		t.Errorf("the service made %q (%v)", left, err)
	}
	if _, err := os.Stat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder is back: %v", err)
	}
}

// A list can be empty or come in pages. A server that gives one is open, whatever becomes of the
// rest, as long as it does not want a sign-in for it.
func TestWhatCountsAsAList(t *testing.T) {
	for name, tc := range map[string]struct {
		pages             map[string]string
		status, lastError string
		tools             int
	}{
		"no tools":               {map[string]string{"": `"result":{"tools":[]}`}, "none", "", 0},
		"two pages":              {map[string]string{"": `"result":{"tools":[{"name":"a"}],"nextCursor":"2"}`, "2": `"result":{"tools":[{"name":"b"}]}`}, "none", "", 2},
		"one of two pages":       {map[string]string{"": `"result":{"tools":[{"name":"a"}],"nextCursor":"2"}`, "2": `"error":{"code":-32000,"message":"not ready"}`}, "none", "incomplete tool list: upstream RPC error -32000: not ready", 1},
		"a sign-in for page two": {map[string]string{"": `"result":{"tools":[{"name":"a"}],"nextCursor":"401"}`}, "sign_in_required", "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			up := &pagedServer{pages: tc.pages}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if strings.Contains(string(body), `"401"`) {
					http.Error(w, "sign in first", http.StatusUnauthorized)
					return
				}
				r.Body = io.NopCloser(bytes.NewReader(body))
				up.ServeHTTP(w, r)
			}))
			defer srv.Close()
			_, client := startWith(t, srv.URL)
			if s := serverStatus(t, client, "deepwiki"); s.OAuthStatus != tc.status || s.LastError != tc.lastError || s.ToolCount != tc.tools {
				t.Errorf("the status is %+v", s)
			}
		})
	}
}

// Agents that were there before hear of the tools of an open server, and of each change that the
// server tells.
func TestAgentsHearOfAnOpenServer(t *testing.T) {
	open, changed := make(chan struct{}), make(chan struct{})
	var streams atomic.Int32
	var noStream atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			streams.Add(1)
			if noStream.Load() {
				http.Error(w, "sign in first", http.StatusUnauthorized)
				return
			}
			select {
			case <-changed:
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, `data: {"method":"notifications/tools/list_changed"}`+"\n\n")
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			case <-r.Context().Done():
			}
			return
		}
		var req rpcRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		answers{
			"initialize": rpcAnswer(`"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{"listChanged":true}}}`),
			"tools/list": func(w http.ResponseWriter, id json.RawMessage) { <-open; rpcAnswer(twoTools)(w, id) },
		}.reply(w, req)
	}))
	t.Cleanup(up.Close) // after the end of the daemon, which has a stream there
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(deepwiki(up.URL)))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.ListenURL()+"/mcp/r/web-app/s/deepwiki", nil)
	noErr(t, err)
	req.Header.Set("Authorization", "Bearer "+d.ownToken())
	agent, err := http.DefaultClient.Do(req)
	noErr(t, err)
	defer agent.Body.Close()
	told := bufio.NewScanner(agent.Body)
	hears := func(what string) {
		t.Helper()
		for told.Scan() {
			if strings.Contains(told.Text(), "notifications/tools/list_changed") {
				return
			}
		}
		t.Fatalf("the agent does not hear %s: %v", what, told.Err())
	}
	close(open)
	hears("that the server is open")
	close(changed)
	hears("that the tools changed")
	cancel()

	noStream.Store(true) // but everything else is still for everybody
	before := streams.Load()
	_, client = restart(t, d, time.Hour, time.Hour)
	waitFor(t, "the refused stream", func() bool { return streams.Load() > before })
	if s := answered(t, client); s.OAuthStatus != "none" || s.ToolCount != 2 || streams.Load() != before+1 {
		t.Errorf("an open server that has no stream for strangers: %+v, asked %d times for the stream", s, streams.Load()-before)
	}
}

// Nobody waits for the first question to a server. So each page of its tools has a time of its own, and a
// long list is no server that does not answer.
func TestQuestionHasTimeForALongList(t *testing.T) {
	up := httptest.NewServer(&pagedServer{pages: threePages()})
	t.Cleanup(up.Close)
	d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(deepwiki(up.URL)))
	pages := &pageTimes{next: d.httpClient.Transport}
	d.httpClient.Transport = pages
	client := start(t, d)
	if s := answered(t, client); s.ToolCount != 4 || len(pages.ends) != 3 || !pages.ends[1].After(pages.ends[0]) || !pages.ends[2].After(pages.ends[1]) {
		t.Errorf("status %+v, the pages can wait until %v", s, pages.ends)
	}
}
