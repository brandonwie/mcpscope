package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// setPauses makes a daemon try again as fast as a test can wait.
func setPauses(d *Daemon, first, longest time.Duration) {
	d.proxy.retries.mu.Lock()
	defer d.proxy.retries.mu.Unlock()
	d.proxy.retries.first, d.proxy.retries.longest = first, longest
}

// restart ends a daemon and starts the next one on the same files.
func restart(t *testing.T, old *Daemon, first, longest time.Duration) (*Daemon, *broker.Client) {
	t.Helper()
	noErr(t, old.Shutdown(context.Background()))
	d, err := New(old.opts)
	noErr(t, err)
	setPauses(d, first, longest)
	noErr(t, d.Start())
	t.Cleanup(func() { _ = d.Shutdown(context.Background()) })
	client, err := broker.NewClient(manifest.BrokerConfig{SocketPath: d.SocketPath()})
	noErr(t, err)
	return d, client
}

func planned(d *Daemon) map[string]plan {
	d.proxy.retries.mu.Lock()
	defer d.proxy.retries.mu.Unlock()
	plans := map[string]plan{}
	for id, p := range d.proxy.retries.plans {
		plans[id] = *p
	}
	return plans
}

// S5: the service starts before the network is up, and no agent uses the server.
func TestFailedServerIsTriedAgain(t *testing.T) {
	url, now, requests := scriptedServer(t, answers{"": dropped, "initialize": dropped})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url)}))
	signInto(t, d, client, "notion", url)
	d, client = restart(t, d, 10*time.Millisecond, 40*time.Millisecond)
	waitFor(t, "the third try", func() bool { return requests.Load() >= 3 })
	if s := serverStatus(t, client, "notion"); s.Connected || s.LastError == "" {
		t.Fatalf("a server that does not answer: %+v", s)
	}
	log := readEvents(t, d)
	log.next("hello")
	now.Store(&answers{})
	if ev := log.next("change"); strings.Join(ev.Topics, ",") != "servers" {
		t.Fatalf("topics %v", ev.Topics)
	}
	waitFor(t, "the server that works again", func() bool {
		s := serverStatus(t, client, "notion")
		return s.Connected && s.ToolCount == 2 && s.LastError == ""
	})
	waitFor(t, "the end of the plan", func() bool { return len(planned(d)) == 0 })
	before := requests.Load()
	time.Sleep(200 * time.Millisecond)
	if n := requests.Load() - before; n != 0 {
		t.Errorf("%d requests to a server that works", n)
	}
	if list, err := client.Activity(context.Background()); err != nil || len(list) != 0 {
		t.Errorf("a try is no activity of an agent: %+v %v", list, err)
	}
}

func TestPausesGrow(t *testing.T) {
	url, _, requests := scriptedServer(t, answers{"initialize": dropped})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url)}))
	signInto(t, d, client, "notion", url)
	asAgent(t, d, "notion", "tools/list", "{}")
	p := planned(d)["notion"]
	for _, seconds := range []int{5, 10, 20, 40, 80, 160, 320, 600, 600} {
		want := time.Duration(seconds) * time.Second
		if left := p.due.Sub(p.last); p.pause != want || left < want*4/5 || left > want*6/5 {
			t.Fatalf("a pause of %s, and the next try after %s; want about %s", p.pause, left, want)
		}
		before := requests.Load()
		d.try("notion", &p)
		if requests.Load() != before+1 {
			t.Fatal("no request")
		}
	}
}

// tryNow does not wait for the next try of server id.
func tryNow(t *testing.T, d *Daemon, id string) {
	t.Helper()
	d.proxy.retries.mu.Lock()
	p := d.proxy.retries.plans[id]
	d.proxy.retries.mu.Unlock()
	if p == nil {
		t.Fatalf("no try of %s is planned", id)
	}
	d.try(id, p)
}

// lastPageFails drops the connection at the last of threePages.
func lastPageFails(cursor string, _ *http.Request) {
	if cursor == "b" {
		panic(http.ErrAbortHandler)
	}
}

// A server can give the first pages of its tools and then fail, each time. That is no answer: the pauses
// grow, no other server gets a request because of it, and the problem stays in the status meanwhile.
func TestPausesGrowWhileALaterPageFails(t *testing.T) {
	up := startPages(t, threePages())
	closed, _, _ := scriptedServer(t, answers{"initialize": dropped})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(up.url), "linear": remoteServer(closed)}))
	setPauses(d, time.Hour, 100*time.Hour)
	signInto(t, d, client, "notion", up.url)
	signInto(t, d, client, "linear", closed)
	d.warm("notion")
	up.react(lastPageFails)
	d.warm("notion")
	d.warm("linear")
	tryNow(t, d, "linear") // so its pause is longer than the first one
	linear := planned(d)["linear"]
	log := readEvents(t, d)
	log.next("hello")
	for _, hours := range []time.Duration{2, 4, 8} {
		tryNow(t, d, "notion")
		if p := planned(d)["notion"]; p.pause != hours*time.Hour {
			t.Fatalf("the next pause is %s, want %s", p.pause, hours*time.Hour)
		}
	}
	if p := planned(d)["linear"]; p != linear {
		t.Errorf("the plan for the other server: %+v, want %+v", p, linear)
	}
	if got, s := log.catchUp(client), serverStatus(t, client, "notion"); got != "" || s.LastError == "" || s.ToolCount != 4 {
		t.Errorf("the status moves with each check: %q %+v", got, s)
	}

	// A new connection is no answer either.
	_, st, _, _ := d.lookupServer("notion")
	st.mu.Lock()
	st.connected = false
	st.mu.Unlock()
	up.react(func(cursor string, _ *http.Request) {
		st.mu.Lock()
		defer st.mu.Unlock()
		if st.lastError == "" {
			t.Errorf("the problem is over before page %q came", cursor)
		}
	})
	tryNow(t, d, "notion")
	if s, plans := serverStatus(t, client, "notion"), planned(d); s.LastError != "" || s.ToolCount != 4 || len(plans) != 1 || !plans["linear"].due.Before(linear.due) {
		t.Errorf("after the whole list: %+v, plans %+v", s, plans)
	}
}

// The gateway reads all pages for an agent, so there a list is one request too.
func TestSearchThatFailsKeepsThePause(t *testing.T) {
	up := startPages(t, threePages())
	d, client := startGateway(t, up, 0)
	setPauses(d, time.Hour, 100*time.Hour)
	up.react(lastPageFails)
	d.warm("figma")
	tryNow(t, d, "figma")
	log := readEvents(t, d)
	log.next("hello")
	if got, words := search(t, d, ""); got != "get_page add_page get_user" || words == "" {
		t.Errorf("got %q %q", got, words)
	}
	if got, p := log.catchUp(client), planned(d)["figma"]; got != "" || p.pause != 2*time.Hour {
		t.Errorf("topics %q, the next pause is %s", got, p.pause)
	}
	up.react(nil)
	search(t, d, "")
	if s := serverStatus(t, client, "figma"); s.LastError != "" || s.ToolCount != 4 || len(planned(d)) != 0 {
		t.Errorf("after the whole list: %+v, plans %v", s, planned(d))
	}
}

// The refusal of a list matters when the server has no tools any more. The loop can look at the plans in
// the moment before that, and drop the one for it.
func TestRefusedListIsAskedAgain(t *testing.T) {
	url, _, _ := scriptedServer(t, answers{})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url)}))
	setPauses(d, time.Hour, time.Hour)
	signInto(t, d, client, "notion", url)
	asAgent(t, d, "notion", "tools/list", "{}")
	_, st, _, _ := d.lookupServer("notion")
	refusal := &upstreamRPCError{Code: -32000, Message: "not ready"}
	d.failed("notion", st, refusal, nil)
	waitFor(t, "the look at the plans", func() bool { return len(planned(d)) == 0 })
	d.learnTools(upstream{key: scope{server: "notion"}, st: st}, "", nil, refusal)
	if s := serverStatus(t, client, "notion"); s.ToolCount != 0 || s.LastError == "" || len(planned(d)) != 1 {
		t.Errorf("status %+v, plans %v", s, planned(d))
	}
}

// Some servers have no tools, and say that they do not know the question. That is an answer too.
func TestCheckOfAServerWithoutTools(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{"initialize": dropped})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url)}))
	setPauses(d, time.Hour, time.Hour)
	signInto(t, d, client, "notion", url)
	d.warm("notion")
	if s := serverStatus(t, client, "notion"); s.LastError == "" || len(planned(d)) != 1 {
		t.Fatalf("a server that does not answer: %+v, plans %v", s, planned(d))
	}
	now.Store(&answers{"tools/list": rpcAnswer(`"error":{"code":-32601,"message":"method not found"}`)})
	tryNow(t, d, "notion")
	if s := serverStatus(t, client, "notion"); s.LastError != "" || !s.Connected || len(planned(d)) != 0 {
		t.Errorf("a server without tools: %+v, plans %v", s, planned(d))
	}
}

// A server that got too many requests says when it wants the next one, or it needs some minutes.
func TestBusyServerGetsTime(t *testing.T) {
	inTenMinutes := time.Now().Add(10 * time.Minute)
	for name, tc := range map[string]struct {
		retryAfter string
		want       time.Duration
	}{
		"no time":     {"", 5 * time.Minute},
		"seconds":     {"120", 2 * time.Minute},
		"a date":      {inTenMinutes.UTC().Format(http.TimeFormat), 10 * time.Minute},
		"a whole day": {"86400", time.Hour}, // the status must not wait that long
		"nonsense":    {"soon", 5 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			url, _, _ := scriptedServer(t, answers{"tools/list": func(w http.ResponseWriter, _ json.RawMessage) {
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				http.Error(w, "slow down", http.StatusTooManyRequests)
			}})
			closed, _, _ := scriptedServer(t, answers{"initialize": dropped})
			d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url), "linear": remoteServer(closed)}))
			signInto(t, d, client, "notion", url)
			signInto(t, d, client, "linear", closed)
			asAgent(t, d, "notion", "tools/list", "{}")
			check := func(when string) {
				t.Helper()
				if left := time.Until(planned(d)["notion"].due); left < tc.want-10*time.Second || left > tc.want*5/4 {
					t.Errorf("%s: the next check is in %s, want about %s", when, left, tc.want)
				}
			}
			check("after the refusal")
			asAgent(t, d, "linear", "tools/list", "{}")
			d.proxy.retries.answered("linear")
			check("after another server answered")
			d.proxy.retries.mu.Lock()
			p := d.proxy.retries.plans["notion"]
			d.proxy.retries.mu.Unlock()
			d.try("notion", p)
			check("after a check")
		})
	}
}

// The first server that answers again shows that the network is back.
func TestOneAnswerWakesTheOthers(t *testing.T) {
	urlA, nowA, _ := scriptedServer(t, answers{"initialize": dropped})
	urlB, nowB, _ := scriptedServer(t, answers{"initialize": dropped})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(urlA), "linear": remoteServer(urlB)}))
	setPauses(d, time.Hour, time.Hour)
	signInto(t, d, client, "notion", urlA)
	signInto(t, d, client, "linear", urlB)
	asAgent(t, d, "notion", "tools/list", "{}")
	asAgent(t, d, "linear", "tools/list", "{}")
	if plans := planned(d); len(plans) != 2 {
		t.Fatalf("%d plans", len(plans))
	}
	nowA.Store(&answers{})
	nowB.Store(&answers{})
	setPauses(d, 50*time.Millisecond, time.Hour)
	asAgent(t, d, "notion", "tools/list", "{}")
	waitFor(t, "the other server", func() bool { return serverStatus(t, client, "linear").ToolCount == 2 })
}

// Only a request that can help, and that somebody wants, is worth a try.
func TestWhoIsTriedAgain(t *testing.T) {
	ctx := context.Background()
	readOnly := func(d *Daemon, client *broker.Client) error {
		return changeWebApp(d, client, func(repo *manifest.RepoConfig) { repo.Vendors = nil })
	}
	signOut := func(_ *Daemon, client *broker.Client) error {
		err := client.LogoutServer(ctx, "notion")
		waitFor(t, "the answer to the question without a sign-in", func() bool { return !serverStatus(t, client, "notion").Connecting })
		return err
	}
	for name, tc := range map[string]struct {
		answers        answers
		key            bool
		act            func(*Daemon, *broker.Client) error
		useful, wanted bool
	}{
		"on":                {answers{"": httpAnswer(503)}, false, nil, true, true},
		"refused sign-in":   {answers{"initialize": httpAnswer(401)}, false, nil, false, true},
		"refused key":       {answers{"initialize": httpAnswer(401)}, true, nil, false, true},
		"one bad request":   {answers{"tools/call": rpcAnswer(refuses)}, false, nil, false, true},
		"refused tool list": {answers{"tools/list": rpcAnswer(refuses), "tools/call": rpcAnswer(refuses)}, false, nil, true, true},
		"paused":            {answers{"": httpAnswer(503)}, false, func(_ *Daemon, c *broker.Client) error { return c.DisableServer(ctx, "notion") }, false, false},
		"off":               {answers{"": httpAnswer(503)}, false, turnOffNotion, true, false},
		"read only":         {answers{"": httpAnswer(503)}, false, readOnly, true, false},
		"signed out":        {answers{"": httpAnswer(503)}, false, signOut, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			url, _, requests := scriptedServer(t, tc.answers)
			srv := remoteServer(url)
			if tc.key {
				srv = keyServer(url)
			}
			d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": srv}))
			if tc.key {
				noErr(t, d.oauth.Store.PutHeader(sentryRef, url, "fake"))
				noErr(t, client.Reload(ctx))
			} else {
				signInto(t, d, client, "notion", url)
			}
			asAgent(t, d, "notion", "tools/list", "{}")
			asAgent(t, d, "notion", "tools/call", `{"name":"write"}`)
			if tc.act != nil {
				noErr(t, tc.act(d, client))
			}
			if useful, wanted := d.mayTry("notion", false); useful != tc.useful || wanted != tc.wanted {
				t.Fatalf("useful %v, wanted %v", useful, wanted)
			}
			// The same answer decides about a real request.
			before := requests.Load()
			d.proxy.retries.mu.Lock()
			for _, p := range d.proxy.retries.plans {
				p.due = time.Now()
			}
			d.proxy.retries.mu.Unlock()
			nap := d.tryDue()
			if tc.useful && tc.wanted {
				waitFor(t, "a request", func() bool { return requests.Load() > before })
				return
			}
			if want := map[bool]time.Duration{true: longestNap}[tc.useful]; nap != want {
				t.Errorf("the loop sleeps for %s, want %s", nap, want)
			}
			time.Sleep(50 * time.Millisecond)
			if n := requests.Load() - before; n != 0 {
				t.Errorf("%d requests that nobody wants", n)
			}
		})
	}
}

// The process of a local server runs only for an agent.
func TestLocalServerIsNotTriedAgain(t *testing.T) {
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{
		"figma": {Transport: "stdio", Command: "/opt/no-such-program", StdioMode: "daemon_managed", AllowDaemonStdio: true},
	}))
	asAgent(t, d, "figma", "tools/list", "{}")
	if useful, _ := d.mayTry("figma", true); useful {
		t.Error("the service starts a local server without an agent")
	}
	waitFor(t, "no plan", func() bool { return len(planned(d)) == 0 })
}

// When the system clock was ahead and moves back, planned retries must be rescheduled from now
// instead of waiting hours for the future wall time.
func TestRetryRecoversWhenClockMovesBackward(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{"initialize": dropped})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url)}))
	setPauses(d, 20*time.Millisecond, 50*time.Millisecond)
	signInto(t, d, client, "notion", url)
	d.warm("notion")
	waitFor(t, "initial retry plan", func() bool { return planned(d)["notion"].pause > 0 })

	// Move the plan 6 hours into the future, as if the clock was 6 hours ahead and stepped back.
	now.Store(&answers{})
	r := &d.proxy.retries
	r.mu.Lock()
	p := r.plans["notion"]
	p.last = p.last.Add(6 * time.Hour)
	p.due = p.due.Add(6 * time.Hour)
	p.notBefore = p.last.Add(20 * time.Millisecond)
	r.mu.Unlock()
	r.wakeLoop()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if s := serverStatus(t, client, "notion"); s.Connected && s.ToolCount == 2 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("server was not retried after clock stepped backward: status=%+v plans=%+v", serverStatus(t, client, "notion"), planned(d))
}
