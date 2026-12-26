package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// chat is an agent as the real ones are: it has a session, its lists can come from the cache, and it
// hears that a list changed.
type chat struct {
	d                      *Daemon
	url, worktree, session string
	told                   atomic.Int32 // how often it heard of a changed list
}

func openChat(t *testing.T, d *Daemon, repo, server string) *chat {
	t.Helper()
	return openChatIn(t, d, repo, "", server)
}

func openChatIn(t *testing.T, d *Daemon, repo, worktree, server string) *chat {
	t.Helper()
	return openChatAt(t, d, "/mcp/r/"+repo+"/s/"+server, worktree)
}

func openChatAt(t *testing.T, d *Daemon, path, worktree string) *chat {
	t.Helper()
	c := &chat{d: d, url: d.ListenURL() + path, worktree: worktree}
	first, err := c.send(t.Context(), http.MethodPost, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`)
	noErr(t, err)
	first.Body.Close()
	c.session = first.Header.Get("Mcp-Session-Id")
	stream, err := c.send(t.Context(), http.MethodGet, "")
	noErr(t, err)
	t.Cleanup(func() { stream.Body.Close() })
	lines := bufio.NewScanner(stream.Body)
	if !lines.Scan() { // from the first line on, no notice gets lost
		t.Fatal(lines.Err())
	}
	go func() {
		for lines.Scan() {
			if strings.HasPrefix(lines.Text(), "data:") {
				c.told.Add(1)
			}
		}
	}()
	return c
}

func (c *chat) send(ctx context.Context, method, body string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.url, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.d.ownToken())
	if c.worktree != "" {
		req.Header.Set(worktreeHeader, c.worktree)
	}
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
	}
	return http.DefaultClient.Do(req)
}

// list returns what stands in a list, or the error in its place. Three dots stand for one more page.
func (c *chat) list(ctx context.Context, method, params string) string {
	resp, err := c.send(ctx, http.MethodPost, fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":%q,"params":%s}`, method, params))
	if err != nil {
		return "no answer"
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var reply struct {
		Result struct {
			Tools, Prompts *[]struct{ Name string }
			NextCursor     any
		}
		Error *struct{ Message string }
	}
	_ = json.Unmarshal(raw, &reply)
	list := reply.Result.Tools
	if method == "prompts/list" {
		list = reply.Result.Prompts
	}
	if reply.Error != nil || list == nil {
		return "error: " + string(raw)
	}
	names := []string{}
	for _, entry := range *list {
		names = append(names, entry.Name)
	}
	if reply.Result.NextCursor != nil {
		names = append(names, "...")
	}
	return strings.Join(names, " ")
}

func (c *chat) tools() string   { return c.first("tools/list") }
func (c *chat) prompts() string { return c.first("prompts/list") }

// first gives up after some time, because in some tests the patience of the agents never ends.
func (c *chat) first(method string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return c.list(ctx, method, "{}")
}

// startQuiet starts a daemon that asks no server by itself. Its agents wait for a server only that long.
func startQuiet(t *testing.T, patience time.Duration, m *manifest.Manifest) (*Daemon, *broker.Client) {
	t.Helper()
	d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	d.proxy.patience = patience
	setPauses(d, time.Hour, time.Hour)
	client := start(t, d)
	for id, srv := range m.Servers {
		if srv.EffectiveAuthTier() == "vaulted_header" {
			noErr(t, d.oauth.Store.PutHeader(sentryRef, srv.URL, "fake"))
		} else if srv.UsesDaemonProxy() {
			signInto(t, d, client, id, srv.URL)
		}
	}
	noErr(t, client.Reload(context.Background()))
	return d, client
}

const onePrompt = `"result":{"prompts":[{"name":%q}]}`

func notion(url string) map[string]manifest.ServerConfig {
	return map[string]manifest.ServerConfig{"notion": keyServer(url)}
}

// twoRepos is a manifest with a server that two repositories use.
func twoRepos(server manifest.ServerConfig) *manifest.Manifest {
	m := webApp(map[string]manifest.ServerConfig{"notion": server})
	m.Repos["api-server"] = manifest.RepoConfig{Path: "/tmp/api-server", Vendors: []string{"claude"}, Servers: m.Repos["web-app"].Servers}
	return m
}

// held is a request that waits at a server until the test answers it.
type held chan func(http.ResponseWriter, json.RawMessage)

// hold is the answer of a server that hangs. Call it after the start of the server, which waits for the
// end of all requests.
func hold(t *testing.T) (hang func(http.ResponseWriter, json.RawMessage), requests chan held) {
	requests = make(chan held, 100)
	end := make(chan struct{})
	t.Cleanup(func() { close(end) })
	return func(w http.ResponseWriter, id json.RawMessage) {
		request := make(held)
		requests <- request
		select {
		case answer := <-request:
			answer(w, id)
		case <-end:
		}
	}, requests
}

// only returns the next request that a server holds, and no other one may wait there.
func only(t *testing.T, requests <-chan held) held {
	t.Helper()
	select {
	case request := <-requests:
		if n := len(requests); n != 0 {
			t.Errorf("%d more requests", n)
		}
		return request
	case <-time.After(30 * time.Second):
		t.Fatal("the server got no request")
		return nil
	}
}

// fresh waits until the service has a whole list of server id with this tool.
func fresh(t *testing.T, d *Daemon, id, tool string) {
	t.Helper()
	waitFor(t, "a list with "+tool, func() bool {
		d.mu.RLock()
		defer d.mu.RUnlock()
		for _, lists := range d.proxy.whole[d.states[id]] {
			if lists.tools != nil && strings.Contains(string(lists.tools.page), `"`+tool+`"`) {
				return true
			}
		}
		return false
	})
}

// Agents ask for the tools at the start of a chat. T3 Code shows an error there as "Failed to start",
// with a button that takes the server out of every repository. So the agent gets the last list, and the
// status, the activity and a command that checks the server say what is wrong.
func TestToolsAreNeverAnErrorForAnAgent(t *testing.T) {
	for name, tc := range map[string]struct {
		answer  func(http.ResponseWriter, json.RawMessage)
		problem string // in the status, or nothing when the server is fine
	}{
		"it is broken":           {httpAnswer(http.StatusInternalServerError), "HTTP 500"},
		"it is too slow":         {httpAnswer(http.StatusRequestTimeout), "HTTP 408"},
		"it is not ready":        {httpAnswer(http.StatusTooEarly), "HTTP 425"},
		"it is busy":             {httpAnswer(http.StatusTooManyRequests), "HTTP 429"},
		"it refuses the key":     {httpAnswer(http.StatusUnauthorized), "HTTP 401"},
		"it forbids it":          {httpAnswer(http.StatusForbidden), "HTTP 403"},
		"it hangs up":            {dropped, "EOF"},
		"it refuses the request": {rpcAnswer(refuses), "not ready"},
		"it has no tools":        {rpcAnswer(`"error":{"code":-32601,"message":"no such method"}`), ""},
	} {
		t.Run(name, func(t *testing.T) {
			url, now, _ := scriptedServer(t, answers{"tools/list": tc.answer})
			d, client := startQuiet(t, time.Minute, webApp(notion(url)))
			agent := openChat(t, d, "web-app", "notion")
			if got := agent.tools(); got != "" {
				t.Errorf("before the first list the agent gets %q", got)
			}
			now.Store(&answers{})
			if got := agent.tools(); got != "search write" {
				t.Fatalf("a server that works: %q", got)
			}
			now.Store(&answers{"tools/list": tc.answer})
			d.cache.InvalidateServer("notion") // as some minutes later
			if got := agent.tools(); got != "search write" {
				t.Errorf("after a good list the agent gets %q", got)
			}
			if ev := lastActivity(t, client); ev.Method != "tools/list" || ev.Error == "" || ev.Reason == "" || ev.Blocked != "" {
				t.Errorf("the activity hides the problem: %+v", ev)
			}
			if s := serverStatus(t, client, "notion"); !strings.Contains(s.LastError, tc.problem) || (s.LastError == "") != (tc.problem == "") || s.ToolCount != 0 {
				t.Errorf("the status hides the problem: %+v", s)
			}
			if got := asAgent(t, d, "notion", "tools/list", "{}"); !strings.Contains(got, `"error"`) {
				t.Errorf("a command that checks the server gets %s", got)
			}
		})
	}
}

// Ten agents ask at once, and the server takes its time. None of them waits for long. The answer still
// counts: the next request gets it from the cache, and the ten hear of it once.
func TestALateListReachesTheAgents(t *testing.T) {
	late, asked := make(chan struct{}), new(atomic.Int32)
	url, now, _ := scriptedServer(t, answers{"tools/list": func(w http.ResponseWriter, id json.RawMessage) {
		asked.Add(1)
		<-late
		rpcAnswer(twoTools)(w, id)
	}})
	d, client := startQuiet(t, 100*time.Millisecond, webApp(notion(url)))
	agents, got := make([]*chat, 10), make([]string, 10)
	for i := range agents {
		agents[i] = openChat(t, d, "web-app", "notion")
	}
	var all sync.WaitGroup
	for i, agent := range agents {
		all.Add(1)
		go func() { defer all.Done(); got[i] = agent.tools() }()
	}
	all.Wait()
	if tools := strings.Join(got, ""); tools != "" || asked.Load() != 1 {
		t.Errorf("before the answer the agents got %q, with %d requests", tools, asked.Load())
	}
	if ev := lastActivity(t, client); ev.Reason != "notion did not answer in time" {
		t.Errorf("the activity does not name the reason: %+v", ev)
	}
	before := d.hub.seq.Load()
	close(late)
	for _, agent := range agents {
		waitFor(t, "the notice", func() bool { return agent.told.Load() == 1 })
		if tools := agent.tools(); tools != "search write" {
			t.Errorf("after the notice the agent gets %q", tools)
		}
	}
	if notices := d.hub.seq.Load() - before; notices != 1 || asked.Load() != 1 {
		t.Errorf("%d notices and %d requests for one list", notices, asked.Load())
	}

	// From now on a server that hangs costs an agent nothing but the wait.
	end := make(chan struct{})
	defer close(end)
	now.Store(&answers{"tools/list": func(http.ResponseWriter, json.RawMessage) { <-end }})
	d.cache.InvalidateServer("notion")
	if tools := agents[0].tools(); tools != "search write" {
		t.Errorf("a server that hangs: %q", tools)
	}
}

// Claude Code offers the tools of a server only after it has an answer about the prompts, too. After an error
// it asks for them three times more, and each time it would wait for a server that hangs.
func TestPromptsWithoutAnAnswerAreNoError(t *testing.T) {
	for name, tc := range map[string]struct {
		patience time.Duration
		answer   func(http.ResponseWriter, json.RawMessage) // or nothing for a server that hangs
		want     string
		reason   string
	}{
		"it hangs":     {50 * time.Millisecond, nil, "", "notion did not answer in time"},
		"it hangs up":  {time.Minute, dropped, "", "notion closed the connection"},
		"it is broken": {time.Minute, httpAnswer(http.StatusBadGateway), "error: ", "HTTP 502"},
	} {
		t.Run(name, func(t *testing.T) {
			url, now, _ := scriptedServer(t, answers{})
			hang, _ := hold(t)
			if tc.answer == nil {
				tc.answer = hang
			}
			now.Store(&answers{"prompts/list": tc.answer})
			d, client := startQuiet(t, tc.patience, webApp(notion(url)))
			if got := openChat(t, d, "web-app", "notion").prompts(); !strings.HasPrefix(got, tc.want) || tc.want == "" && got != "" {
				t.Errorf("the agent gets %q", got)
			}
			if ev := lastActivity(t, client); ev.Method != "prompts/list" || !strings.Contains(ev.Reason, tc.reason) {
				t.Errorf("the activity hides the problem: %+v", ev)
			}
		})
	}
}

// The answer to an agent that went away belongs to the next one, also without a cache.
func TestAListForAnAgentThatWentAway(t *testing.T) {
	for _, mode := range []string{"", "off"} {
		t.Run("cache "+mode, func(t *testing.T) {
			waiting, late := make(chan struct{}), make(chan struct{})
			url, now, _ := scriptedServer(t, answers{"tools/list": func(w http.ResponseWriter, id json.RawMessage) {
				close(waiting)
				<-late
				rpcAnswer(twoTools)(w, id)
			}})
			srv := keyServer(url)
			srv.CacheMode = mode
			d, _ := startQuiet(t, time.Minute, webApp(map[string]manifest.ServerConfig{"notion": srv}))
			agent := openChat(t, d, "web-app", "notion")
			ctx, leave := context.WithCancel(t.Context())
			go func() { <-waiting; leave() }()
			if got := agent.list(ctx, "tools/list", "{}"); got != "no answer" {
				t.Fatalf("the agent got %q", got)
			}
			now.Store(&answers{"tools/list": httpAnswer(http.StatusBadGateway)})
			close(late)
			fresh(t, d, "notion", "search")
			d.cache.InvalidateServer("notion")
			if got := agent.tools(); got != "search write" {
				t.Errorf("the next request gets %q", got)
			}
		})
	}
}

// A server that takes no connection must not hold up an agent either. All that an agent asks at the
// start of a chat has one limit together.
func TestAnAgentDoesNotWaitForAConnection(t *testing.T) {
	late := make(chan struct{})
	url, _, _ := scriptedServer(t, answers{"initialize": func(w http.ResponseWriter, id json.RawMessage) {
		<-late
		rpcAnswer(`"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}`)(w, id)
	}})
	d, _ := startQuiet(t, 200*time.Millisecond, webApp(notion(url)))
	started := time.Now()
	agent := openChat(t, d, "web-app", "notion")
	if left := d.hub.patience(agent.session, 6*time.Second); left >= 6*time.Second {
		t.Errorf("after the first answer the agent still has %s for its lists", left)
	}
	if got := agent.tools(); got != "" || time.Since(started) > requestLimit/2 {
		t.Errorf("the agent got %q after %s", got, time.Since(started))
	}
	close(late)
	waitFor(t, "the notice", func() bool { return agent.told.Load() == 1 })
	if got := agent.tools(); got != "search write" {
		t.Errorf("after the notice the agent gets %q", got)
	}
}

func TestTheStartOfAChatHasOneLimit(t *testing.T) {
	h := newSessionHub()
	for waited, left := range map[time.Duration]time.Duration{
		0:                6 * time.Second,
		2 * time.Second:  4 * time.Second,
		5 * time.Second:  time.Second,
		20 * time.Second: time.Second, // enough for a list in the cache
	} {
		id := h.create(scope{"web-app", "notion"}, "2025-11-25")
		h.waited(id, waited)
		if got := h.patience(id, 6*time.Second); got != left {
			t.Errorf("an agent that waited for %s has %s left, want %s", waited, got, left)
		}
	}
	if got := h.patience("", 6*time.Second); got != 6*time.Second {
		t.Errorf("an agent without a session has %s", got)
	}
}

// The agent of a server that hangs has an answer, so only the end of its patience tells the status about
// the problem. The next answer of the server counts, however late it is, and nothing else stays.
func TestTheStatusNamesAServerThatHangs(t *testing.T) {
	for name, tc := range map[string]struct {
		hangs   string
		answer  func(http.ResponseWriter, json.RawMessage)
		problem string // after the answer
	}{
		"a late connection": {"initialize", rpcAnswer(`"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}`), ""},
		"a late list":       {"tools/list", rpcAnswer(twoTools), ""},
		"a late refusal":    {"tools/list", rpcAnswer(`"error":{"code":-32601,"message":"no such method"}`), ""},
		"a late error":      {"tools/list", httpAnswer(http.StatusInternalServerError), "upstream notion HTTP 500"},
	} {
		t.Run(name, func(t *testing.T) {
			url, now, _ := scriptedServer(t, answers{})
			hang, requests := hold(t)
			// Long enough that a busy computer reaches the server within it.
			d, client := startQuiet(t, 500*time.Millisecond, webApp(notion(url)))
			log := readEvents(t, d)
			log.next("hello")
			now.Store(&answers{tc.hangs: hang})
			if got := openChat(t, d, "web-app", "notion").tools(); got != "" {
				t.Errorf("the agent got %q", got)
			}
			waitFor(t, "the problem in the status", func() bool {
				return serverStatus(t, client, "notion").LastError == "context deadline exceeded"
			})
			if got := log.catchUp(client); got != "servers" {
				t.Errorf("after the wait the topics are %q", got)
			}
			now.Store(&answers{})
			only(t, requests) <- tc.answer
			noQuestion(t, d, "notion")
			if s := serverStatus(t, client, "notion"); s.LastError != tc.problem {
				t.Errorf("after the answer the status says %+v", s)
			}
			if got := log.catchUp(client); got != "servers" {
				t.Errorf("after the answer the topics are %q", got)
			}
		})
	}
}

// Without another chat nobody would find out that such a server works again.
func TestAServerThatHangsIsAskedAgain(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{})
	hang, requests := hold(t)
	d, client := startQuiet(t, 20*time.Millisecond, webApp(notion(url)))
	setPauses(d, 20*time.Millisecond, time.Hour)
	d.proxy.retries.mu.Lock()
	d.proxy.retries.limit = time.Second // the first check can come before the server works
	d.proxy.retries.mu.Unlock()
	now.Store(&answers{"tools/list": hang})
	openChat(t, d, "web-app", "notion").tools()
	<-requests
	now.Store(&answers{})
	waitFor(t, "a good check", func() bool {
		s := serverStatus(t, client, "notion")
		return s.LastError == "" && s.ToolCount == 2
	})
}

// An agent hears of the tools that it missed, and of nothing else.
func TestAnAgentHearsOfTheToolsThatItMissed(t *testing.T) {
	broken := &answers{"tools/list": httpAnswer(http.StatusBadGateway)}
	url, now, _ := scriptedServer(t, *broken)
	d, _ := startQuiet(t, time.Minute, twoRepos(keyServer(url)))
	agent, other := openChat(t, d, "web-app", "notion"), openChat(t, d, "api-server", "notion")
	for _, step := range []struct {
		name   string
		before string // what the agent has when the server fails
		answer *answers
		told   int32
		after  string
	}{
		{"the first list", "", &answers{}, 1, "search write"},
		{"another list", "search write", &answers{"tools/list": rpcAnswer("%s", page("", "add_page"))}, 1, "add_page"},
		{"the first list again", "add_page", &answers{}, 1, "search write"},
		{"the same list", "search write", &answers{}, 0, "search write"},
		{"the same list in another order", "search write", &answers{"tools/list": rpcAnswer(`"result":{"tools":[{"name":"write"},{"annotations":{"readOnlyHint":true},"name":"search"}]}`)}, 0, "write search"},
	} {
		now.Store(broken)
		d.cache.InvalidateServer("notion")
		if got := agent.tools(); got != step.before {
			t.Errorf("%s: before it the agent has %q", step.name, got)
		}
		told := agent.told.Load()
		now.Store(step.answer)
		before := d.hub.seq.Load()
		tryNow(t, d, "notion") // the service finds out that the server works again
		if notices := d.hub.seq.Load() - before; notices != uint64(step.told) {
			t.Errorf("%s: %d notices", step.name, notices)
		}
		waitFor(t, "the notice of "+step.name, func() bool { return agent.told.Load() == told+step.told })
		if got := agent.tools(); got != step.after {
			t.Errorf("%s: after it the agent has %q", step.name, got)
		}
	}
	if other.told.Load() != 0 {
		t.Error("an agent that asked for nothing got a notice")
	}
}

// Without a cache, each request makes the server write its list again. When that takes long and the list
// is another one each time, a notice must not lead to the next one.
func TestNoticesDoNotGoRoundInCircles(t *testing.T) {
	release, n := make(chan struct{}), 0
	url, _, _ := scriptedServer(t, answers{"tools/list": func(w http.ResponseWriter, id json.RawMessage) {
		<-release
		n++
		rpcAnswer("%s", page("", fmt.Sprintf("get_%d", n)))(w, id)
	}})
	srv := keyServer(url)
	srv.CacheMode = "off"
	d, _ := startQuiet(t, 50*time.Millisecond, webApp(map[string]manifest.ServerConfig{"notion": srv}))
	agent := openChat(t, d, "web-app", "notion")
	before := d.hub.seq.Load()
	for round := 1; round <= 4; round++ {
		want := ""
		if round > 1 {
			want = fmt.Sprintf("get_%d", round-1)
		}
		if got := agent.tools(); got != want {
			t.Errorf("round %d: the agent gets %q, want %q", round, got, want)
		}
		release <- struct{}{}
		fresh(t, d, "notion", fmt.Sprintf("get_%d", round))
		waitFor(t, "the notice", func() bool { return agent.told.Load() == 1 })
	}
	if notices := d.hub.seq.Load() - before; notices != 1 {
		t.Errorf("%d notices", notices)
	}
}

// The last lists belong to one account at one address. Everything else that a person does leaves them.
func TestTheLastListBelongsToOneAccount(t *testing.T) {
	broken := &answers{"tools/list": httpAnswer(http.StatusBadGateway), "prompts/list": dropped}
	ctx := context.Background()
	for name, tc := range map[string]struct {
		change func(d *Daemon, client *broker.Client, url string) error
		want   string
	}{
		"nothing": {func(*Daemon, *broker.Client, string) error { return nil }, "search write"},
		"another key": {func(d *Daemon, client *broker.Client, url string) error {
			if err := d.oauth.Store.PutHeader(sentryRef, url, "another"); err != nil {
				return err
			}
			return client.Reload(ctx)
		}, ""},
		"another address": {func(d *Daemon, client *broker.Client, url string) error {
			if err := edit(d, func(m *manifest.Manifest) { m.Servers["notion"] = keyServer(url + "/other") }); err != nil {
				return err
			}
			if err := d.oauth.Store.PutHeader(sentryRef, url+"/other", "fake"); err != nil {
				return err
			}
			return client.Reload(ctx)
		}, ""},
		"removed and added again": {func(d *Daemon, client *broker.Client, url string) error {
			var repo manifest.RepoConfig
			if err := edit(d, func(m *manifest.Manifest) {
				repo = m.Repos["web-app"]
				delete(m.Servers, "notion")
				m.Repos["web-app"] = manifest.RepoConfig{Path: repo.Path, Vendors: repo.Vendors}
			}); err != nil {
				return err
			}
			if err := client.Reload(ctx); err != nil {
				return err
			}
			if err := edit(d, func(m *manifest.Manifest) { m.Servers["notion"], m.Repos["web-app"] = keyServer(url), repo }); err != nil {
				return err
			}
			return client.Reload(ctx)
		}, ""},
		"another name": {func(d *Daemon, client *broker.Client, url string) error {
			if err := edit(d, func(m *manifest.Manifest) {
				srv := m.Servers["notion"]
				srv.BrokerID = "notion"
				delete(m.Servers, "notion")
				m.Servers["wiki"] = srv
				repo := m.Repos["web-app"]
				repo.Servers = map[string]manifest.ServerToggle{"wiki": {Enabled: true}}
				m.Repos["web-app"] = repo
			}); err != nil {
				return err
			}
			return client.Reload(ctx)
		}, "search write"},
		"off and on": {func(d *Daemon, client *broker.Client, _ string) error {
			if err := flip(d, client, "web-app", "notion", false); err != nil {
				return err
			}
			return flip(d, client, "web-app", "notion", true)
		}, "search write"},
		"paused and resumed": {func(_ *Daemon, client *broker.Client, _ string) error {
			if err := client.DisableServer(ctx, "notion"); err != nil {
				return err
			}
			return client.EnableServer(ctx, "notion")
		}, "search write"},
	} {
		t.Run(name, func(t *testing.T) {
			url, now, _ := scriptedServer(t, answers{"prompts/list": rpcAnswer(onePrompt, "search")})
			d, client := startQuiet(t, time.Minute, webApp(notion(url)))
			agent := openChat(t, d, "web-app", "notion")
			if tools, prompts := agent.tools(), agent.prompts(); tools != "search write" || prompts != "search" {
				t.Fatalf("a server that works: %q and %q", tools, prompts)
			}
			now.Store(broken)
			noErr(t, tc.change(d, client, url))
			d.cache.InvalidateServer("notion")
			agent = openChat(t, d, "web-app", "notion")
			if got := agent.tools(); got != tc.want {
				t.Errorf("the agent gets %q, want %q", got, tc.want)
			}
			if got := agent.prompts(); got != strings.TrimSuffix(tc.want, " write") {
				t.Errorf("the prompts are %q", got)
			}
		})
	}
}

// The last list is one page with all tools, because nobody can ask for the next page of a server that does not
// answer. An agent that reads a page behind the first one still gets the error.
func TestTheLastListHasAllPages(t *testing.T) {
	readAll := func(agent *chat) {
		for _, params := range []string{`{}`, `{"cursor":"a"}`, `{"cursor":"b"}`} {
			agent.list(context.Background(), "tools/list", params)
		}
	}
	for name, tc := range map[string]struct {
		read func(*Daemon, *chat, *pagedServer)
		want string
	}{
		"read by an agent":    {func(_ *Daemon, agent *chat, _ *pagedServer) { readAll(agent) }, "add_page drop_page get_page get_user"},
		"read by the service": {func(d *Daemon, _ *chat, _ *pagedServer) { d.warm("notion") }, "add_page drop_page get_page get_user"},
		"later pages from the cache": {func(d *Daemon, agent *chat, up *pagedServer) {
			readAll(agent)
			up.set(map[string]string{"": page(`"a"`, "get_page", "new_page")})
			time.Sleep(2 * time.Millisecond) // the first page leaves the cache
			readAll(agent)
		}, "drop_page get_page get_user new_page"},
	} {
		t.Run(name, func(t *testing.T) {
			pages := threePages()
			pages[""] = strings.Replace(pages[""], `"result":{`, `"result":{"ttlMs":1,`, 1)
			up := startPages(t, pages)
			d, _ := startQuiet(t, time.Minute, webApp(notion(up.url)))
			agent := openChat(t, d, "web-app", "notion")
			tc.read(d, agent, up)
			up.react(func(string, *http.Request) { panic(http.ErrAbortHandler) })
			d.cache.InvalidateServer("notion")
			if got := agent.tools(); got != tc.want {
				t.Errorf("the agent gets %q, want %q", got, tc.want)
			}
			if got := agent.list(t.Context(), "tools/list", `{"cursor":"a"}`); !strings.HasPrefix(got, "error: ") {
				t.Errorf("a later page of a server that hangs up: %q", got)
			}
		})
	}
}

// A local server follows the same rule. Its list can depend on the repository.
func TestALocalServerThatFailsIsQuiet(t *testing.T) {
	const script = `
test -e works || exit 3
while read -r line; do
  id=${line#*\"id\":}
  id=${id%%,*}
  case "$line" in
    *notifications/initialized*) continue;;
    *initialize*) result='{}';;
    *) result='{"tools":[{"name":"query"}]}';;
  esac
  printf '{"jsonrpc":"2.0","id":%s,"result":%s}\n' "$id" "$result"
done
`
	m := webApp(map[string]manifest.ServerConfig{"postgres-local": {
		Transport: "stdio", Command: "sh", Args: []string{"-c", script}, StdioMode: "daemon_managed", AllowDaemonStdio: true,
	}})
	folder := t.TempDir()
	for _, repo := range []string{"web-app", "api-server"} {
		path := filepath.Join(folder, repo)
		noErr(t, os.Mkdir(path, 0o755))
		m.Repos[repo] = manifest.RepoConfig{Path: path, Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"postgres-local": {Enabled: true}}}
	}
	works := filepath.Join(folder, "web-app", "works")
	noErr(t, os.WriteFile(works, nil, 0o600))
	d, client := startQuiet(t, time.Minute, m)
	agent, other := openChat(t, d, "web-app", "postgres-local"), openChat(t, d, "api-server", "postgres-local")
	if got := agent.tools(); got != "query" {
		t.Fatalf("a local server that works: %q", got)
	}
	noErr(t, os.Remove(works))
	noErr(t, flip(d, client, "web-app", "postgres-local", false)) // its process ends
	noErr(t, flip(d, client, "web-app", "postgres-local", true))
	if got := agent.tools(); got != "query" {
		t.Errorf("after its last list the agent gets %q", got)
	}
	if got := other.tools(); got != "" {
		t.Errorf("an agent gets the list of another repository: %q", got)
	}
	if s := serverStatus(t, client, "postgres-local"); !strings.Contains(s.LastError, "exit status 3") {
		t.Errorf("the status hides the problem: %+v", s)
	}
	next := t.TempDir()
	noErr(t, edit(d, func(m *manifest.Manifest) {
		repo := m.Repos["web-app"]
		repo.Path = next
		m.Repos["web-app"] = repo
	}))
	noErr(t, client.Reload(context.Background()))
	if got := openChat(t, d, "web-app", "postgres-local").tools(); got != "" {
		t.Errorf("the name is for another folder now, and an agent there gets the old list: %q", got)
	}
}

// startInWorktrees is startQuiet with a local server in web-app and in two worktrees of it. The server names its only
// tool and its only prompt after its folder, and the file "tool" there gives the tool another name. While there is a
// file "fails", it ends in place of an answer, and while there is a file "hangs", it does not answer.
func startInWorktrees(t *testing.T) (d *Daemon, client *broker.Client, root, fixLogin, newPage string) {
	t.Helper()
	const script = `
while read -r line; do
  id=${line#*\"id\":}
  id=${id%%,*}
  name=${PWD##*/}
  if test -e tool; then name=$(cat tool); fi
  case "$line" in
    *notifications/*) continue;;
    *'"initialize"'*) answer='"result":{}';;
    *tools/call*) answer='` + refuses + `';;
    *)
      echo "$line" >> asked
      while test -e hangs; do sleep 0.05; done
      if test -e fails; then exit 3; fi
      list=tools
      case "$line" in *prompts/list*) list=prompts;; esac
      answer='"result":{"'$list'":[{"name":"'$name'"}]}';;
  esac
  printf '{"jsonrpc":"2.0","id":%s,%s}\n' "$id" "$answer"
done
`
	folder, err := filepath.EvalSymlinks(t.TempDir())
	noErr(t, err)
	root, fixLogin, newPage = filepath.Join(folder, "web-app"), filepath.Join(folder, "fix-login"), filepath.Join(folder, "new-page")
	initTestRepo(t, root)
	runGitCmd(t, root, "worktree", "add", "--detach", fixLogin)
	runGitCmd(t, root, "worktree", "add", "--detach", newPage)
	m := webApp(map[string]manifest.ServerConfig{"postgres-local": {
		Transport: "stdio", Command: "sh", Args: []string{"-c", script}, StdioMode: "daemon_managed", AllowDaemonStdio: true,
	}})
	m.Repos["web-app"] = manifest.RepoConfig{Path: root, Vendors: []string{"claude"}, Servers: m.Repos["web-app"].Servers}
	d, client = startQuiet(t, time.Hour, m)
	return d, client, root, fixLogin, newPage
}

func putFile(t *testing.T, folder, name, text string) {
	t.Helper()
	noErr(t, os.WriteFile(filepath.Join(folder, name), []byte(text), 0o600))
}

func takeFile(t *testing.T, folder, name string) {
	t.Helper()
	noErr(t, os.Remove(filepath.Join(folder, name)))
}

// A local server can have other tools in each worktree. When it fails in one, the agents there get its own last lists.
// Where nobody saw it work yet, as in a new worktree, they get the newest ones of the repository.
func TestEachWorktreeHasItsOwnLastLists(t *testing.T) {
	d, _, root, fixLogin, newPage := startInWorktrees(t)
	inMain, inFix := openChat(t, d, "web-app", "postgres-local"), openChatIn(t, d, "web-app", fixLogin, "postgres-local")
	inNew := openChatIn(t, d, "web-app", newPage, "postgres-local")
	gets := func(when string, c *chat, want string) {
		t.Helper()
		if tools, prompts := c.tools(), c.prompts(); tools != want || prompts != want {
			t.Errorf("%s: the agent gets the tools %q and the prompts %q, want %s", when, tools, prompts, want)
		}
	}
	gets("a worktree", inFix, "fix-login")
	gets("the main folder", inMain, "web-app")
	for _, folder := range []string{root, fixLogin, newPage} {
		putFile(t, folder, "fails", "")
	}
	d.cache.InvalidateServer("postgres-local")
	gets("a worktree where the server fails", inFix, "fix-login")
	gets("the main folder, where it fails too", inMain, "web-app")
	gets("a worktree where it never worked", inNew, "web-app")

	// What the server says in one folder is no news for the agents in another one.
	takeFile(t, root, "fails")
	putFile(t, root, "tool", "query")
	d.cache.InvalidateServer("postgres-local")
	gets("the main folder after the repair", inMain, "query")
	takeFile(t, newPage, "fails")
	other, told := openChatIn(t, d, "web-app", newPage, "postgres-local"), inNew.told.Load()
	gets("a worktree after its repair", other, "new-page")
	waitFor(t, "the notice", func() bool { return inNew.told.Load() > told })
	gets("the agent that had other tools", inNew, "new-page")
	putFile(t, newPage, "fails", "")
	d.cache.InvalidateServer("postgres-local")
	gets("a worktree where it worked once", inNew, "new-page")
	gets("a worktree where nothing changed", inFix, "fix-login")

	// The server ends with its worktree, but not while T3 Code still works on a new one.
	processes := func() map[string]bool {
		d.refreshFolders()
		d.mu.RLock()
		defer d.mu.RUnlock()
		in := map[string]bool{}
		for key := range d.bridges {
			in[key.worktree] = true
		}
		return in
	}
	takeFile(t, newPage, "fails")
	gets("a worktree after its repair", inNew, "new-page")
	if in := processes(); !in[newPage] || !in[root] {
		t.Fatalf("the server runs in %v", in)
	}
	runGitCmd(t, root, "worktree", "lock", "--reason", "t3-create-1", newPage)
	putFile(t, filepath.Join(root, ".git", "worktrees", "new-page"), "index.lock", "")
	for range 3 {
		if in := processes(); !in[newPage] {
			t.Fatal("the server ends in a worktree that is still there")
		}
	}
	takeFile(t, filepath.Join(root, ".git", "worktrees", "new-page"), "index.lock")

	// A new worktree can have the name of an old one. The process of the old one would work in a folder that is gone.
	takeFile(t, fixLogin, "fails")
	gets("a worktree that somebody removes", inFix, "fix-login")
	d.cache.InvalidateServer("postgres-local")
	gets("the newest list", inNew, "new-page")
	runGitCmd(t, root, "worktree", "remove", "--force", fixLogin)
	runGitCmd(t, root, "worktree", "add", "--detach", fixLogin)
	waitFor(t, "the end of the server in the old worktree", func() bool { return !processes()[fixLogin] })
	putFile(t, fixLogin, "fails", "")
	gets("a new worktree with an old name", openChatIn(t, d, "web-app", fixLogin, "postgres-local"), "new-page")
}

// startOpenQuiet is startQuiet with deepwiki, which needs no sign-in. Its agents wait for an hour, so whoever
// has an answer did not wait.
func startOpenQuiet(t *testing.T, up *openServer) (*Daemon, *broker.Client) {
	t.Helper()
	d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(deepwiki(up.url)))
	d.proxy.patience = time.Hour
	setPauses(d, time.Hour, time.Hour)
	return d, start(t, d)
}

// A server that needs no sign-in follows the same rule. When it does not answer, that says nothing about a
// sign-in.
func TestAnOpenServerThatHangsIsQuiet(t *testing.T) {
	up := startOpenServer(t, answers{})
	hang, requests := hold(t)
	d, client := startOpenQuiet(t, up)
	answered(t, client)
	first := openChat(t, d, "web-app", "deepwiki")
	if got := first.tools(); got != "search write" {
		t.Fatalf("a server that works: %q", got)
	}
	up.now.Store(&answers{"tools/list": hang, "prompts/list": func(http.ResponseWriter, json.RawMessage) { <-t.Context().Done() }})
	d.cache.InvalidateServer("deepwiki")
	go first.tools()
	question := only(t, requests)
	waitInVain(d, "deepwiki")
	next := openChat(t, d, "web-app", "deepwiki")
	if tools, prompts := next.tools(), next.prompts(); tools != "search write" || prompts != "" {
		t.Errorf("the next agent gets the tools %q and the prompts %q", tools, prompts)
	}
	if s := serverStatus(t, client, "deepwiki"); s.OAuthStatus != "none" || s.LastError != "context deadline exceeded" {
		t.Errorf("the status says %+v", s)
	}
	question <- rpcAnswer("%s", page("", "add_page"))
	waitFor(t, "the notice", func() bool { return next.told.Load() == 1 })
	if got := next.tools(); got != "add_page" {
		t.Errorf("after the notice the agent gets %q", got)
	}
	if s := serverStatus(t, client, "deepwiki"); s.OAuthStatus != "none" || s.LastError != "" || s.ToolCount != 1 {
		t.Errorf("after the answer the status says %+v", s)
	}
}

// Such a server can keep its prompts from strangers. At the start of a chat that is no error either, and its
// tools stay.
func TestAnOpenServerThatRefusesItsPrompts(t *testing.T) {
	up := startOpenServer(t, answers{"prompts/list": httpAnswer(401)})
	d, client := startOpenQuiet(t, up)
	answered(t, client)
	for range 2 {
		agent := openChat(t, d, "web-app", "deepwiki")
		if tools, prompts := agent.tools(), agent.prompts(); tools != "search write" || prompts != "" {
			t.Errorf("an agent gets the tools %q and the prompts %q", tools, prompts)
		}
	}
	if s := serverStatus(t, client, "deepwiki"); s.OAuthStatus != "none" || s.LastError != "" || s.ToolCount != 2 || s.RefusedCall == nil || s.RefusedCall.Method != "prompts/list" {
		t.Errorf("status %+v, refused %+v", s, s.RefusedCall)
	}
}

// As long as a server does not answer, nobody knows whether it needs a sign-in. No agent waits for that, and
// it has the tools as soon as the server lets the service in.
func TestAServerThatNobodyKnowsHoldsUpNoAgent(t *testing.T) {
	up := startOpenServer(t, answers{})
	hang, requests := hold(t)
	up.now.Store(&answers{"": hang})
	d, client := startOpenQuiet(t, up)
	question := only(t, requests)
	agent := openChat(t, d, "web-app", "deepwiki")
	if tools, prompts := agent.tools(), agent.prompts(); tools != "" || prompts != "" {
		t.Errorf("the agent gets the tools %q and the prompts %q", tools, prompts)
	}
	signedOut(t, client)
	up.now.Store(&answers{})
	question <- rpcAnswer(`"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}`)
	waitFor(t, "the notice", func() bool { return agent.told.Load() == 1 })
	if got := agent.tools(); got != "search write" {
		t.Errorf("after the notice the agent gets %q", got)
	}
}

// A new process does not know the last lists. When a server fails just then, an agent that goes on with its
// chat has no tools of it for a while. It hears when they are back.
func TestAnAgentThatGoesOnWithoutAServer(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{})
	before, _ := startQuiet(t, time.Minute, webApp(notion(url)))
	agent := openChat(t, before, "web-app", "notion")
	if got := agent.tools(); got != "search write" {
		t.Fatalf("a server that works: %q", got)
	}
	now.Store(&answers{"": dropped})
	d, client := restart(t, before, time.Hour, time.Hour)
	agent.d, agent.url = d, d.ListenURL()+notionPath
	stream := openStream(t, d, notionPath, agent.session)
	stream.change() // as after every restart
	if tools, prompts := agent.tools(), agent.prompts(); tools != "" || prompts != "" {
		t.Errorf("the agent gets the tools %q and the prompts %q", tools, prompts)
	}
	if s := serverStatus(t, client, "notion"); s.LastError == "" {
		t.Errorf("the status hides the problem: %+v", s)
	}
	now.Store(&answers{})
	tryNow(t, d, "notion")
	stream.change()
	if got := agent.tools(); got != "search write" {
		t.Errorf("after the notice the agent gets %q", got)
	}
}
