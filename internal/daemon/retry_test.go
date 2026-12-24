package daemon

import (
	"context"
	"errors"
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
	setRepo := func(change func(*manifest.RepoConfig)) func(*Daemon, *broker.Client) error {
		return func(d *Daemon, client *broker.Client) error {
			m, err := manifest.Load(d.opts.ManifestPath)
			if err != nil {
				return err
			}
			repo := m.Repos["web-app"]
			change(&repo)
			m.Repos["web-app"] = repo
			return errors.Join(manifest.Save(d.opts.ManifestPath, m), client.Reload(ctx))
		}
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
		"off":               {answers{"": httpAnswer(503)}, false, setRepo(func(r *manifest.RepoConfig) { r.Servers["notion"] = manifest.ServerToggle{} }), true, false},
		"read only":         {answers{"": httpAnswer(503)}, false, setRepo(func(r *manifest.RepoConfig) { r.Vendors = nil }), true, false},
		"signed out":        {answers{"": httpAnswer(503)}, false, func(_ *Daemon, c *broker.Client) error { return c.LogoutServer(ctx, "notion") }, false, false},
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
			if useful, wanted := d.mayTry("notion"); useful != tc.useful || wanted != tc.wanted {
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
	if useful, _ := d.mayTry("figma"); useful {
		t.Error("the service starts a local server without an agent")
	}
	waitFor(t, "no plan", func() bool { return len(planned(d)) == 0 })
}
