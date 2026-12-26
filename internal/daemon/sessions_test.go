package daemon

import (
	"bufio"
	"context"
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

const (
	notionPath  = "/mcp/r/web-app/s/notion"
	linearPath  = "/mcp/r/web-app/s/linear"
	gatewayPath = "/mcp/r/web-app/gateway"
)

// startSessions starts a service with two servers that are signed in.
func startSessions(t *testing.T) (*Daemon, *broker.Client) {
	t.Helper()
	up := startUpstream(t)
	up.tools.Store(2)
	d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{
		"notion": remoteServer(up.url + "/notion"),
		"linear": remoteServer(up.url + "/linear"),
	}))
	signIn(t, d, "notion", up.url+"/notion")
	signIn(t, d, "linear", up.url+"/linear")
	return d, start(t, d)
}

// speak sends one request of an agent that has this session. After each name of a header comes its value.
func speak(t *testing.T, d *Daemon, method, path, session, rpc string, headers ...string) *http.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, method, d.ListenURL()+path, strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q}`, rpc)))
	noErr(t, err)
	req.Header.Set("Authorization", "Bearer "+d.localToken)
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	noErr(t, err)
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// meet makes an agent say hello, and returns its session.
func meet(t *testing.T, d *Daemon, path string) string {
	t.Helper()
	session := speak(t, d, "POST", path, "", "initialize").Header.Get("Mcp-Session-Id")
	if session == "" {
		t.Fatal("no session from", path)
	}
	return session
}

// lives and lost check whether the service knows this session. The caller says which one it is.
func lives(t *testing.T, d *Daemon, which, path, session string) {
	t.Helper()
	if resp := speak(t, d, "POST", path, session, "tools/list"); resp.StatusCode != http.StatusOK {
		t.Errorf("%s: HTTP %d, want 200", which, resp.StatusCode)
	}
}

func lost(t *testing.T, d *Daemon, which, path, session string) {
	t.Helper()
	for _, method := range []string{"POST", "GET", "DELETE", "POST"} {
		if resp := speak(t, d, method, path, session, "tools/list"); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s, %s: HTTP %d, want 404", which, method, resp.StatusCode)
		}
	}
}

// stream is what an agent hears from the service.
type stream struct {
	t     *testing.T
	lines *bufio.Scanner
	close func() error
}

func openStream(t *testing.T, d *Daemon, path, session string, headers ...string) stream {
	t.Helper()
	resp := speak(t, d, "GET", path, session, "", headers...)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: HTTP %d", path, resp.StatusCode)
	}
	return stream{t, bufio.NewScanner(resp.Body), resp.Body.Close}
}

// change waits until the service says that the tools changed, and returns the number of that change.
func (s stream) change() string {
	s.t.Helper()
	number := ""
	for s.lines.Scan() {
		if id, ok := strings.CutPrefix(s.lines.Text(), "id: "); ok {
			number = id
		}
		if strings.Contains(s.lines.Text(), "notifications/tools/list_changed") {
			return number
		}
	}
	s.t.Fatal("the stream ended without a change: ", s.lines.Err())
	return ""
}

// A restart leaves no trace: an agent goes on with the session that it has. It hears once that its tools
// can have changed.
func TestSessionGoesOnAfterARestart(t *testing.T) {
	for path, key := range map[string]scope{notionPath: {"web-app", "notion"}, gatewayPath: {"web-app", gatewayScopeID}} {
		t.Run(key.server, func(t *testing.T) {
			before, _ := startSessions(t)
			session, quiet := meet(t, before, path), meet(t, before, path)
			for range 100 { // the next process must not begin with number 1 again
				before.hub.broadcast(key)
			}
			stream := openStream(t, before, path, session)
			before.hub.broadcast(key)
			last := stream.change()

			d, _ := restart(t, before, time.Hour, time.Hour)
			lives(t, d, "a session without a stream", path, quiet)
			openStream(t, d, path, quiet).change() // its agent never heard of a change, so it does not name one
			stream = openStream(t, d, path, session, "Last-Event-ID", last)
			news := stream.change()
			noErr(t, stream.close())
			stream = openStream(t, d, path, session, "Last-Event-ID", last)
			if number := stream.change(); number != news {
				t.Errorf("the agent did not get change %s, and now it hears only of %s", news, number)
			}
			noErr(t, stream.close())
			for _, header := range [][]string{{"Last-Event-ID", news}, nil} { // not every agent says what it heard
				stream = openStream(t, d, path, session, header...)
				speak(t, d, "POST", path, session, "ping") // time for a word too much
				d.hub.broadcast(key)
				if stream.change() == news {
					t.Errorf("an agent with the header %q hears of the restart again", header)
				}
				noErr(t, stream.close())
			}
		})
	}
}

// openCode is the name of the agent that has the chats of all folders in one program, in T3 Code.
const openCode = "opencode/latest/2.5.1/cli"

// The streams that rested longest make room for the new ones in a program that can have only so many. An agent without
// one comes back again and again, and hears then that its tools changed. No other agent notices anything of that.
func TestOneProgramForAllChatsHasOnlySomeStreams(t *testing.T) {
	d, _ := startSessions(t)
	d.hub.most = 2
	start := func(agent string) (string, stream) {
		session := meet(t, d, notionPath)
		return session, openStream(t, d, notionPath, session, "User-Agent", agent)
	}
	var lasting []stream
	for range 4 {
		_, other := start("claude-code/2.1.358 (cli)")
		lasting = append(lasting, other)
	}
	busy, first := start(openCode)
	rests, ends := start(openCode)
	speak(t, d, "POST", notionPath, busy, "ping")
	d.hub.broadcast(scope{"web-app", "notion"})
	_, last := start(openCode)
	short := func(what string, s stream, news int) {
		t.Helper()
		var lines []string
		for s.lines.Scan() {
			lines = append(lines, s.lines.Text())
		}
		if text := strings.Join(lines, " "); s.lines.Err() != nil || strings.Count(text, "list_changed") != news || !strings.Contains(text, "retry: 5000") {
			t.Fatalf("%s: %q, %v, want %d news and when to come back", what, text, s.lines.Err(), news)
		}
	}
	short("the one that rested longest", ends, 1)
	again := func(session string) stream { return openStream(t, d, notionPath, session, "User-Agent", openCode) }
	short("it comes back", again(rests), 0)
	d.hub.broadcast(scope{"web-app", "notion"})
	short("the tools changed", again(rests), 1)
	short("it comes back after that", again(rests), 0)
	for _, s := range append(lasting, first, last) {
		s.change()
	}
	speak(t, d, "POST", notionPath, rests, "ping")
	lasting = append(lasting, again(rests), last)
	d.hub.broadcast(scope{"web-app", "notion"})
	for _, s := range lasting {
		s.change()
	}
	short("now another one rests longest", first, 1)
}

func TestStreamsOfFortyFolders(t *testing.T) {
	const all = 40 * 9
	for agent, want := range map[string]int{openCode: mostStreams, "claude-code/2.1.358 (cli)": all, "": all} {
		h := newSessionHub()
		root, end := context.WithCancel(context.Background())
		var ended atomic.Int32
		for i := range all {
			key := scope{fmt.Sprint("folder ", i/9), fmt.Sprint("server ", i%9)}
			session, _ := h.use(h.create(key, ""), key, http.MethodPost)
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Header.Set("User-Agent", agent)
			go func() {
				h.serve(root, httptest.NewRecorder(), r, key, session)
				ended.Add(1)
			}()
		}
		waitFor(t, fmt.Sprintf("%d streams for %q", want, agent), func() bool {
			h.mu.Lock()
			defer h.mu.Unlock()
			return len(h.streams) == want && int(ended.Load()) == all-want
		})
		end()
		waitFor(t, "the end of the others", func() bool { return ended.Load() == all })
	}
}

// An agent that connects again can still have its old stream. It got each change on both, and asked twice for its tools.
func TestAChangeComesOnOneStreamOfASession(t *testing.T) {
	d, _ := startSessions(t)
	key := scope{"web-app", "notion"}
	session, other := meet(t, d, notionPath), openStream(t, d, notionPath, meet(t, d, notionPath))
	old, fresh := openStream(t, d, notionPath, session), openStream(t, d, notionPath, session)
	d.hub.broadcast(key)
	first := fresh.change()
	if got := other.change(); got != first {
		t.Errorf("another agent hears %s, want %s", got, first)
	}
	noErr(t, fresh.close())
	waitFor(t, "the end of the new stream", func() bool {
		d.hub.mu.Lock()
		defer d.hub.mu.Unlock()
		return len(d.hub.streams) == 2
	})
	d.hub.broadcast(key)
	if got, want := old.change(), other.change(); got != want {
		t.Errorf("the old stream has %s first, and not only %s", got, want)
	}
}

// listener is an agent with a stream. A broken one is gone, and nobody knows it before the next message.
type listener struct {
	*httptest.ResponseRecorder
	broken bool
	heard  chan string
}

func (l listener) Write(p []byte) (int, error) {
	if l.broken && strings.Contains(string(p), "list_changed") {
		return 0, io.ErrClosedPipe
	}
	l.heard <- string(p)
	return len(p), nil
}

func TestAChangeThatOneStreamLosesComesOnAnother(t *testing.T) {
	h, key := newSessionHub(), scope{"web-app", "notion"}
	s, _ := h.use(h.create(key, ""), key, http.MethodPost)
	root, end := context.WithCancel(context.Background())
	var ended sync.WaitGroup
	defer ended.Wait()
	defer end()
	listen := func(broken bool) (heard chan string) {
		l := listener{httptest.NewRecorder(), broken, make(chan string, 10)}
		ended.Add(1)
		go func() {
			defer ended.Done()
			h.serve(root, l, httptest.NewRequest(http.MethodGet, "/", nil), key, s)
		}()
		<-l.heard // it is connected
		return l.heard
	}
	listen(true)
	h.broadcast(key)
	waitFor(t, "the end of the broken stream", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.streams) == 0
	})
	next := listen(false)
	hears := func(which string) {
		t.Helper()
		select {
		case got := <-next:
			if !strings.Contains(got, "list_changed") {
				t.Errorf("%s hears %q", which, got)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("%s hears nothing", which)
		}
	}
	hears("the next stream")
	listen(true)
	h.broadcast(key)
	hears("the older stream")
}

// What this process ended stays ended, also for the sessions of the process before. This one does not know
// them all: some agents use theirs only after the end.
func TestSessionEndsWithItsAddress(t *testing.T) {
	disconnect := func(m *manifest.Manifest) { delete(m.Repos, "web-app") }
	for name, end := range map[string]struct {
		path   string
		change func(*manifest.Manifest)
		all    bool // it is also the end for linear
	}{
		"a server is removed": {notionPath, func(m *manifest.Manifest) {
			delete(m.Servers, "notion")
			delete(m.Repos["web-app"].Servers, "notion")
		}, false},
		"a repository loses a server":            {notionPath, func(m *manifest.Manifest) { delete(m.Repos["web-app"].Servers, "notion") }, false},
		"a repository is disconnected":           {notionPath, disconnect, true},
		"a repository and its gateway disappear": {gatewayPath, disconnect, true},
		"a gateway is turned off": {gatewayPath, func(m *manifest.Manifest) {
			repo := m.Repos["web-app"]
			repo.Gateway = new(bool)
			m.Repos["web-app"] = repo
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			before, _ := startSessions(t)
			known, late, linear := meet(t, before, end.path), meet(t, before, end.path), meet(t, before, linearPath)
			d, client := restart(t, before, time.Hour, time.Hour)
			stream, own := openStream(t, d, end.path, known), meet(t, d, end.path)
			full, err := manifest.Load(d.opts.ManifestPath)
			noErr(t, err)
			noErr(t, edit(d, end.change))
			noErr(t, client.Reload(context.Background()))
			for stream.lines.Scan() { // the service ends it
			}
			noErr(t, edit(d, func(m *manifest.Manifest) { *m = *full })) // and everything comes back
			noErr(t, client.Reload(context.Background()))

			lost(t, d, "a session of this process", end.path, own)
			lost(t, d, "a session from before", end.path, known)
			lost(t, d, "a session from before that is new here", end.path, late)
			lives(t, d, "a new session", end.path, meet(t, d, end.path))
			if end.all {
				lost(t, d, "a session of linear", linearPath, linear)
			} else {
				lives(t, d, "a session of linear", linearPath, linear)
			}
		})
	}
}

// An agent can end its session, and one that nobody used for a day has ended as well.
func TestSessionEndsForGood(t *testing.T) {
	before, _ := startSessions(t)
	fromBefore := []string{meet(t, before, notionPath), meet(t, before, notionPath), meet(t, before, notionPath)}
	d, _ := restart(t, before, time.Hour, time.Hour)
	own := []string{meet(t, d, notionPath), meet(t, d, notionPath), meet(t, d, notionPath)}
	for which, sessions := range map[string][]string{"a session of this process": own, "a session from before": fromBefore} {
		if resp := speak(t, d, "DELETE", notionPath, sessions[0], ""); resp.StatusCode != http.StatusOK {
			t.Errorf("the agent ends %s: HTTP %d", which, resp.StatusCode)
		}
		lost(t, d, which+" that the agent ended", notionPath, sessions[0])
		for _, session := range sessions[1:] {
			lives(t, d, which, notionPath, session)
			d.hub.mu.Lock()
			d.hub.sessions[session].lastActive = time.Now().Add(-25 * time.Hour)
			d.hub.mu.Unlock()
		}
		lost(t, d, which+" after a day", notionPath, sessions[1])
		d.hub.mu.Lock()
		d.hub.nextSweep = time.Time{}
		d.hub.mu.Unlock()
		meet(t, d, notionPath) // now the service forgets the old ones
		lost(t, d, which+" that the service forgot", notionPath, sessions[2])
	}
}

// Only a name that MCPScope gave goes on, and only at the address that it is for. The names of 0.3 are 32
// digits, and do not say for which address they are.
func TestWhichNamesGoOn(t *testing.T) {
	d, _ := startSessions(t)
	given := func(key scope) string { return newSessionHub().create(key, "") } // by an earlier process
	name, linear := given(scope{"web-app", "notion"}), given(scope{"web-app", "linear"})
	for what, session := range map[string]string{
		"a word":                       "unknown",
		"a name of 0.3 that is short":  strings.Repeat("a", 31),
		"a name of 0.3 that is long":   strings.Repeat("a", 33),
		"a name with other letters":    strings.Repeat("g", 32),
		"a name with capital letters":  strings.Repeat("A", 32),
		"a name that somebody changed": strings.Repeat("a", 32) + name[32:],
		"a name without its end":       name[:len(name)-1],
		"a name of linear":             linear,
		"a name of another repository": given(scope{"docs-site", "notion"}),
		"a name of the gateway":        given(scope{"web-app", gatewayScopeID}),
		"a name of all repositories":   given(scope{"", "notion"}),
	} {
		lost(t, d, what, notionPath, session)
	}
	old := strings.Repeat("0123456789abcdef", 2)
	if resp := speak(t, d, "POST", notionPath, name, "tools/list", "Authorization", "Bearer wrong"); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a session with a wrong local key: HTTP %d, want 401", resp.StatusCode)
	}
	lives(t, d, "a name from before", notionPath, name)
	lives(t, d, "a name of linear at its own address", linearPath, linear)
	lives(t, d, "a name of 0.3", notionPath, old)
	lost(t, d, "a name of 0.3 that notion has", linearPath, old)
}

// Somebody who knows the local key can make up names, and they must not fill the memory.
func TestMadeUpNamesComeToAnEnd(t *testing.T) {
	h, key := newSessionHub(), scope{"web-app", "notion"}
	last := 0
	for i := range 100_000 {
		if _, ok := h.use(fmt.Sprintf("%032x", i), key, []string{http.MethodDelete, http.MethodPost}[i%2]); ok {
			last = i
		}
	}
	if last == 0 || last > 20_000 {
		t.Errorf("the service still takes made-up name %d", last)
	}
}
