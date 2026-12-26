package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// asksAndLeaves is an agent whose person closes the chat before the server answers. It returns when that is
// in the activity.
func (c *chat) asksAndLeaves(t *testing.T, method string, requests <-chan held) held {
	t.Helper()
	rows := func() int {
		c.d.actMu.Lock()
		defer c.d.actMu.Unlock()
		return len(c.d.activity)
	}
	before := rows()
	ctx, leave := context.WithCancel(t.Context())
	defer leave()
	go c.list(ctx, method, "{}")
	question := only(t, requests)
	leave()
	waitFor(t, "the end of the request", func() bool { return rows() > before })
	return question
}

// timePasses is as if the question to server id was older by that time. It returns the question.
func timePasses(d *Daemon, id string, by time.Duration) (u upstream, q *toolQuestion) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.states[id]
	for at, asked := range d.proxy.questions[st] {
		if asked.now == nil || st.srv.Transport == "stdio" && at.worktree == "" { // that one is also at its own place
			continue
		}
		u, q = upstream{key: scope{at.repo, id}, worktree: at.worktree, srv: st.srv, st: st}, asked.now
		q.since = q.since.Add(-by)
		if list := d.proxy.last(u).tools; list != nil {
			list.at = list.at.Add(-by)
		}
	}
	return u, q
}

// waitInVain is as if an agent waited for server id until it gave up.
func waitInVain(d *Daemon, id string) { d.tooLate(timePasses(d, id, d.agentLimit())) }

// noQuestion waits until no question to server id is open.
func noQuestion(t *testing.T, d *Daemon, id string) {
	t.Helper()
	waitFor(t, "the end of the question", func() bool {
		d.mu.RLock()
		defer d.mu.RUnlock()
		for _, asked := range d.proxy.questions[d.states[id]] {
			if asked.now != nil {
				return false
			}
		}
		return true
	})
}

// One agent finds out that a server hangs. The next ones get the last tools at once, and the server gets
// one question at a time from all of them, until it answers.
func TestNobodyWaitsTwiceForAServerThatHangs(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{})
	hang, requests := hold(t)
	d, client := startQuiet(t, time.Hour, twoRepos(keyServer(url)))
	agent, other := openChat(t, d, "web-app", "notion"), openChat(t, d, "api-server", "notion")
	if got := agent.tools(); got != "search write" {
		t.Fatalf("a server that works: %q", got)
	}
	now.Store(&answers{"tools/list": hang})
	d.cache.InvalidateServer("notion")
	question := agent.asksAndLeaves(t, "tools/list", requests)
	d.tooLate(timePasses(d, "notion", moment)) // an agent has less time after it waited for the connection
	atOnce := func(when string) {
		t.Helper()
		for _, c := range []*chat{agent, other, openChat(t, d, "web-app", "notion")} {
			if got := c.tools(); got != "search write" {
				t.Errorf("%s the agent gets %q", when, got)
			}
			if ev := lastActivity(t, client); ev.Reason != "notion did not answer in time" {
				t.Errorf("%s the activity hides the problem: %+v", when, ev)
			}
		}
	}
	atOnce("while the server hangs,")
	if n := len(requests); n != 0 {
		t.Errorf("%d more requests to a server that hangs", n)
	}
	timePasses(d, "notion", d.agentLimit())
	question <- dropped
	noQuestion(t, d, "notion")
	atOnce("after the question ended without an answer,")
	question = only(t, requests)

	now.Store(&answers{"tools/list": rpcAnswer("%s", page("", "get_page"))})
	question <- rpcAnswer("%s", page("", "add_page"))
	for _, c := range []*chat{agent, other} {
		waitFor(t, "the notice", func() bool { return c.told.Load() == 1 })
	}
	noQuestion(t, d, "notion")
	d.cache.InvalidateServer("notion")
	if got := agent.tools(); got != "get_page" {
		t.Errorf("after the server answered, the next agent does not wait for the fresh list: %q", got)
	}
}

// A server can be slow once. The next agent does not wait for it, and that is no problem of the server. When it
// hangs again, the activity says so.
func TestAServerThatWasSlowOnce(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{})
	hang, requests := hold(t)
	d, client := startQuiet(t, time.Hour, webApp(notion(url)))
	agent := openChat(t, d, "web-app", "notion")
	agent.tools()
	now.Store(&answers{"tools/list": hang})
	d.cache.InvalidateServer("notion")
	question := agent.asksAndLeaves(t, "tools/list", requests)
	timePasses(d, "notion", d.agentLimit())
	question <- rpcAnswer(twoTools)
	noQuestion(t, d, "notion")
	d.cache.InvalidateServer("notion")
	for _, want := range []ActivityEvent{{CacheStatus: "COALESCED"}, {CacheStatus: "MISS", Reason: "notion did not answer in time"}} {
		if got := agent.tools(); got != "search write" {
			t.Errorf("the next agent gets %q", got)
		}
		if ev := lastActivity(t, client); ev.CacheStatus != want.CacheStatus || ev.Reason != want.Reason {
			t.Errorf("the activity says %s %q, want %s %q", ev.CacheStatus, ev.Reason, want.CacheStatus, want.Reason)
		}
		waitInVain(d, "notion")
	}
}

// Ten chats can start at the same time. Only the agent whose question goes out waits for long.
func TestTenChatsAskOnce(t *testing.T) {
	for _, mode := range []string{"", "off"} {
		t.Run("cache "+mode, func(t *testing.T) {
			url, now, _ := scriptedServer(t, answers{})
			hang, requests := hold(t)
			srv := keyServer(url)
			srv.CacheMode = mode
			d, client := startQuiet(t, time.Hour, twoRepos(srv))
			agents := make([]*chat, 10)
			for i := range agents {
				agents[i] = openChat(t, d, []string{"web-app", "api-server"}[i%2], "notion")
			}
			ask := func() (got chan string, question held) {
				now.Store(&answers{"tools/list": hang})
				d.cache.InvalidateServer("notion")
				got = make(chan string, len(agents))
				for _, agent := range agents {
					go func() { got <- agent.tools() }()
				}
				return got, only(t, requests)
			}

			// Nobody knows the tools yet, so all of them wait for the first list.
			got, question := ask()
			now.Store(&answers{})
			question <- rpcAnswer(twoTools)
			for range agents {
				if tools := <-got; tools != "search write" {
					t.Errorf("the first list is %q", tools)
				}
			}

			got, question = ask()
			for range agents[1:] {
				if tools := <-got; tools != "search write" {
					t.Errorf("while another agent waits for the answer, the tools are %q", tools)
				}
			}
			list, err := client.Activity(t.Context())
			noErr(t, err)
			for _, ev := range list {
				if ev.Error != "" {
					t.Errorf("nobody knows yet whether the server hangs, but the activity says %+v", ev)
				}
			}
			if n := len(requests); n != 0 {
				t.Errorf("%d more requests", n)
			}
			now.Store(&answers{"tools/list": rpcAnswer("%s", page("", "add_page"))})
			question <- rpcAnswer("%s", page("", "add_page"))
			if tools := <-got; tools != "add_page" {
				t.Errorf("the agent that asked gets %q", tools)
			}
			for _, agent := range agents { // a notice goes to all agents of a repository
				waitFor(t, "the notice", func() bool { return agent.told.Load() == 1 })
			}
		})
	}
}

// The service has nothing to give before the first list of a server. So each agent waits for it and for the
// prompts, also after another one waited in vain.
func TestEveryAgentWaitsForTheFirstList(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{})
	hang, requests := hold(t)
	d, _ := startQuiet(t, time.Hour, twoRepos(keyServer(url)))
	agent, other := openChat(t, d, "web-app", "notion"), openChat(t, d, "api-server", "notion")
	now.Store(&answers{"tools/list": hang, "prompts/list": rpcAnswer(onePrompt, "summary")})
	question := agent.asksAndLeaves(t, "tools/list", requests)
	waitInVain(d, "notion")
	if prompts := other.prompts(); prompts != "summary" {
		t.Errorf("the next agent does not wait for the prompts, and gets %q", prompts)
	}
	got := make(chan string, 1)
	go func() { got <- other.tools() }()
	select {
	case tools := <-got:
		t.Errorf("the next agent does not wait, and gets %q", tools)
	case <-time.After(100 * time.Millisecond):
		now.Store(&answers{})
		question <- rpcAnswer(twoTools)
		if tools := <-got; tools != "search write" {
			t.Errorf("the next agent gets %q", tools)
		}
	}
}

// waiting counts how often an agent begins to wait: it then looks whether its request is over.
type waiting struct {
	context.Context
	agents atomic.Int32
}

func (w *waiting) Done() <-chan struct{} {
	w.agents.Add(1)
	return w.Context.Done()
}

// tenAgents are ten agents of two repositories that use notion.
func tenAgents(d *Daemon) []upstream {
	agents := make([]upstream, 10)
	for i := range agents {
		key := scope{[]string{"web-app", "api-server"}[i%2], "notion"}
		srv, st, g, _ := d.lookup(key)
		agents[i] = upstream{key: key, srv: srv, st: st, g: g}
	}
	return agents
}

// All agents that wait get the answer to the one that asked, also when it is an error. Else a server that
// is broken gets one question after the other, and the last agent waits for all of them.
func TestOneAnswerIsForAllAgentsThatWait(t *testing.T) {
	list := reply{raw: json.RawMessage("{}"), status: "MISS"}
	for name, tc := range map[string]struct {
		answers []reply
		want    map[string]int
	}{
		"a list":   {[]reply{list}, map[string]int{"MISS {} <nil>": 1, "COALESCED {} <nil>": 9}},
		"an error": {[]reply{{status: "MISS", err: io.EOF}}, map[string]int{"MISS  EOF": 10}},
		"somebody turned the server off for the agent that asked": {
			[]reply{{status: "MISS", err: context.Canceled}, list},
			map[string]int{"MISS  context canceled": 1, "MISS {} <nil>": 1, "COALESCED {} <nil>": 8},
		},
	} {
		t.Run(name, func(t *testing.T) {
			url, _, _ := scriptedServer(t, answers{})
			d, _ := startQuiet(t, time.Hour, twoRepos(keyServer(url)))
			ctx, server, got := &waiting{Context: t.Context()}, make(chan reply), make(chan reply, 10)
			for _, u := range tenAgents(d) {
				go func() {
					got <- d.share(ctx, u, "{}", time.Hour, time.Hour, func(context.Context) reply { return <-server })
				}()
			}
			waits := 0
			for i, answer := range tc.answers {
				waits += cap(got) - i // the others wait again after an answer that is not for them
				waitFor(t, "the agents", func() bool { return int(ctx.agents.Load()) == waits })
				server <- answer
			}
			waitFor(t, "all answers", func() bool { return len(got) == cap(got) })
			all := map[string]int{}
			for range cap(got) {
				r := <-got
				all[fmt.Sprintf("%s %s %v", r.status, string(r.raw), r.err)]++
			}
			if !maps.Equal(all, tc.want) {
				t.Errorf("the agents got %v", all)
			}
		})
	}
}

// The same holds for the connection, which every agent needs first.
func TestOneAnswerIsForAllAgentsThatConnect(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{})
	hang, requests := hold(t)
	now.Store(&answers{"initialize": hang})
	d, _ := startQuiet(t, time.Hour, twoRepos(keyServer(url)))
	ctx, got := &waiting{Context: t.Context()}, make(chan error, 10)
	for _, u := range tenAgents(d) {
		go func() { got <- d.connect(ctx, u) }()
	}
	waitFor(t, "the agents", func() bool { return int(ctx.agents.Load()) == cap(got) })
	now.Store(&answers{"initialize": httpAnswer(http.StatusInternalServerError)}) // for a second question
	only(t, requests) <- httpAnswer(http.StatusBadGateway)
	for range cap(got) {
		if err := <-got; err == nil || err.Error() != "upstream notion HTTP 502" {
			t.Errorf("an agent gets %v", err)
		}
	}
}

// An agent that finds a question open gets the fresh list too, when the server answers soon.
func TestAnAgentGetsTheAnswerToAnotherOne(t *testing.T) {
	for want, answer := range map[string]string{
		"add_page":     page("", "add_page"),
		"add_page ...": page(`"a"`, "add_page"), // the first page of a longer list
	} {
		t.Run(want, func(t *testing.T) {
			url, now, _ := scriptedServer(t, answers{})
			hang, requests := hold(t)
			d, _ := startQuiet(t, time.Hour, twoRepos(keyServer(url)))
			agent, other := openChat(t, d, "web-app", "notion"), openChat(t, d, "api-server", "notion")
			agent.tools()
			now.Store(&answers{"tools/list": hang})
			d.cache.InvalidateServer("notion")
			question := agent.asksAndLeaves(t, "tools/list", requests)
			timePasses(d, "notion", -time.Hour) // so the moment is long enough for every computer
			got := make(chan string, 1)
			go func() { got <- other.tools() }()
			time.Sleep(50 * time.Millisecond)
			now.Store(&answers{"tools/list": rpcAnswer("%s", answer)})
			question <- rpcAnswer("%s", answer)
			if tools := <-got; tools != want {
				t.Errorf("the other agent gets %q", tools)
			}
		})
	}
}

// A server can need more time for its tools than an agent has, each time. Only the first agent waits for
// it, the fresh list still reaches the cache, and the status says nothing while the answers come.
func TestAServerThatIsSlowEachTime(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{})
	hang, requests := hold(t)
	d, client := startQuiet(t, time.Hour, twoRepos(keyServer(url)))
	agent, other := openChat(t, d, "web-app", "notion"), openChat(t, d, "api-server", "notion")
	agent.tools()
	now.Store(&answers{"tools/list": hang})
	d.cache.InvalidateServer("notion")
	answer := func(question held, tool string) {
		t.Helper()
		waitInVain(d, "notion")
		if s := serverStatus(t, client, "notion"); s.LastError != "context deadline exceeded" {
			t.Errorf("the status hides that an agent waited: %+v", s)
		}
		question <- rpcAnswer("%s", page("", tool))
		noQuestion(t, d, "notion")
		if s := serverStatus(t, client, "notion"); s.LastError != "" || s.ToolCount != 1 {
			t.Errorf("the answer leaves a trace in the status: %+v", s)
		}
	}
	answer(agent.asksAndLeaves(t, "tools/list", requests), "add_page")
	if got := agent.tools(); got != "add_page" {
		t.Errorf("the fresh list is not in the cache: %q", got)
	}
	if got := other.tools(); got != "add_page" {
		t.Errorf("the next agent gets %q", got)
	}
	if s := serverStatus(t, client, "notion"); s.LastError != "" {
		t.Errorf("no agent waits yet, but the status says %+v", s)
	}
	answer(only(t, requests), "get_page")
	waitFor(t, "the notice", func() bool { return other.told.Load() == 1 })
	if got := other.tools(); got != "get_page" {
		t.Errorf("after the notice the agent gets %q", got)
	}
	if ev := lastActivity(t, client); ev.CacheStatus != "HIT" || ev.Error != "" {
		t.Errorf("the list is in the cache, but the activity says %+v", ev)
	}
}

// An agent also gets the last prompts at once when a server may hang, and the activity says so when it does.
// The question for them still goes out, because a server can need that long only for its tools.
func TestThePromptsOfAServerThatMayHang(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{"prompts/list": rpcAnswer(onePrompt, "summary")})
	hang, requests := hold(t)
	hangsToo, promptRequests := hold(t)
	d, client := startQuiet(t, time.Hour, webApp(notion(url)))
	agent := openChat(t, d, "web-app", "notion")
	agent.tools()
	agent.prompts()
	now.Store(&answers{"prompts/list": rpcAnswer(onePrompt, "another page")})
	agent.list(t.Context(), "prompts/list", `{"cursor":"a"}`)
	d.cache.InvalidateServer("notion")
	now.Store(&answers{"tools/list": hang, "prompts/list": hangsToo})
	agent.asksAndLeaves(t, "tools/list", requests)
	timePasses(d, "notion", moment)
	atOnce := func(when, status, problem string) {
		t.Helper()
		if got := agent.prompts(); got != "summary" {
			t.Errorf("%s the agent gets %q", when, got)
		}
		if ev := lastActivity(t, client); ev.CacheStatus != status || ev.Reason != problem {
			t.Errorf("%s the activity says %+v", when, ev)
		}
	}
	atOnce("while nobody knows whether the server hangs,", "COALESCED", "")
	waitInVain(d, "notion")
	atOnce("while the server hangs,", "MISS", "notion did not answer in time")
	only(t, promptRequests) <- rpcAnswer(onePrompt, "review")
	waitFor(t, "the answer", func() bool { return agent.prompts() == "review" })
}

// An agent that gets the last tools while another one waits for the answer gets the last prompts with them.
// The other one waits for its prompts as long as for its tools, and after the answer everybody does.
func TestThePromptsComeWithTheTools(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{"prompts/list": rpcAnswer(onePrompt, "summary")})
	hang, requests := hold(t)
	hangsToo, promptRequests := hold(t)
	d, _ := startQuiet(t, time.Hour, twoRepos(keyServer(url)))
	agent, other := openChat(t, d, "web-app", "notion"), openChat(t, d, "api-server", "notion")
	agent.tools()
	agent.prompts()
	now.Store(&answers{"tools/list": hang, "prompts/list": hangsToo})
	d.cache.InvalidateServer("notion")
	go agent.tools()
	question := only(t, requests)
	timePasses(d, "notion", -time.Hour) // so both ask for the prompts before the moment is over
	ask := func(c *chat) (prompts chan string, request held) {
		prompts = make(chan string, 1)
		go func() { prompts <- c.prompts() }()
		return prompts, only(t, promptRequests)
	}
	waits := func(who string, prompts chan string, request held) {
		t.Helper()
		select {
		case got := <-prompts:
			t.Errorf("%s does not wait for the prompts, and gets %q", who, got)
		case <-time.After(200 * time.Millisecond):
			request <- rpcAnswer(onePrompt, "review")
			if got := <-prompts; got != "review" {
				t.Errorf("%s gets the prompts %q", who, got)
			}
		}
	}
	first, itsRequest := ask(agent)
	second, _ := ask(other)
	timePasses(d, "notion", time.Hour+moment)
	other.tools()
	if got := <-second; got != "summary" {
		t.Errorf("the agent with the last tools gets the prompts %q", got)
	}
	waits("the agent that waits for its tools", first, itsRequest)

	question <- rpcAnswer("%s", page("", "add_page"))
	noQuestion(t, d, "notion")
	d.cache.InvalidateServer("notion")
	second, itsRequest = ask(other)
	waits("after the answer, an agent", second, itsRequest)
}

// A server can also hang only for its prompts. One agent waits for them, and the next ones do not until the
// server answers in time.
func TestAServerThatHangsOnlyForItsPrompts(t *testing.T) {
	for name, tc := range map[string]struct {
		answer   string
		patience time.Duration // when the answer comes
		next     string        // for the next agent, while the server can answer "plan"
	}{
		"a list in time": {onePrompt, time.Hour, "plan"},
		"a late list":    {onePrompt, time.Nanosecond, "review"},
		"a late page":    {`"result":{"prompts":[{"name":%q}],"nextCursor":"a"}`, time.Nanosecond, "summary"},
	} {
		t.Run(name, func(t *testing.T) {
			url, now, _ := scriptedServer(t, answers{"prompts/list": rpcAnswer(onePrompt, "summary")})
			hang, requests := hold(t)
			d, client := startQuiet(t, time.Hour, webApp(notion(url)))
			agent := openChat(t, d, "web-app", "notion")
			agent.tools()
			agent.prompts()
			now.Store(&answers{"prompts/list": hang})
			d.cache.InvalidateServer("notion")
			d.proxy.patience = 20 * time.Millisecond
			agent.prompts()
			d.proxy.patience = time.Hour
			if got := agent.prompts(); got != "summary" {
				t.Errorf("the next agent gets %q", got)
			}
			if ev := lastActivity(t, client); ev.Reason != "notion did not answer in time" {
				t.Errorf("the activity hides the problem: %+v", ev)
			}
			d.proxy.patience = tc.patience
			only(t, requests) <- rpcAnswer(tc.answer, "review")
			waitFor(t, "the answer", func() bool { return d.cache.Stats().Entries == 1 })
			d.proxy.patience = time.Hour
			d.cache.InvalidateServer("notion")
			got := make(chan string, 1)
			go func() { got <- agent.prompts() }()
			question := only(t, requests)
			if tc.next == "plan" {
				question <- rpcAnswer(onePrompt, "plan")
			}
			if prompts := <-got; prompts != tc.next {
				t.Errorf("after the answer the next agent gets %q", prompts)
			}
			if ev := lastActivity(t, client); ev.Error != "" {
				t.Errorf("the server answered, and the activity says %+v", ev)
			}
		})
	}
}

// Another request can have failed before. The status then tells that problem, but a refusal that does no harm
// must not hide that the server hangs.
func TestAServerThatHangsAndAnOlderProblem(t *testing.T) {
	for want, answer := range map[string]func(http.ResponseWriter, json.RawMessage){
		"context deadline exceeded": rpcAnswer(refuses),
		"HTTP 401":                  httpAnswer(http.StatusUnauthorized),
	} {
		t.Run(want, func(t *testing.T) {
			url, now, _ := scriptedServer(t, answers{"tools/call": answer})
			hang, requests := hold(t)
			d, client := startQuiet(t, time.Hour, webApp(notion(url)))
			agent := openChat(t, d, "web-app", "notion")
			agent.tools()
			asAgent(t, d, "notion", "tools/call", `{"name":"search"}`)
			if s := serverStatus(t, client, "notion"); s.LastError == "" {
				t.Fatalf("the status after the call: %+v", s)
			}
			now.Store(&answers{"tools/list": hang})
			d.cache.InvalidateServer("notion")
			agent.asksAndLeaves(t, "tools/list", requests)
			waitInVain(d, "notion")
			if s := serverStatus(t, client, "notion"); !strings.Contains(s.LastError, want) {
				t.Errorf("the status says %+v", s)
			}
		})
	}
}

// The service finds out by itself that a server works again, while older requests to it are still open. They
// end without an answer some time later, and nobody may notice.
func TestAnOldQuestionLeavesNoTrace(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{})
	hang, requests := hold(t)
	d, client := startQuiet(t, time.Hour, webApp(notion(url)))
	agent := openChat(t, d, "web-app", "notion")
	agent.tools()
	now.Store(&answers{"tools/list": hang, "prompts/list": hang, "resources/list": hang})
	d.cache.InvalidateServer("notion")
	var old []held
	for _, method := range []string{"tools/list", "prompts/list", "resources/list"} {
		old = append(old, agent.asksAndLeaves(t, method, requests))
	}
	waitInVain(d, "notion")
	log := readEvents(t, d)
	log.next("hello")

	now.Store(&answers{"tools/list": rpcAnswer("%s", page("", "add_page"))})
	d.warm("notion")
	works := func(when string, tools int) {
		t.Helper()
		if s := serverStatus(t, client, "notion"); s.LastError != "" || s.ToolCount != tools {
			t.Errorf("%s: %+v", when, s)
		}
	}
	works("after a good check", 1)
	if got := log.catchUp(client); got != "servers" {
		t.Errorf("topics %q", got)
	}
	waitInVain(d, "notion") // the patience of an agent can end right after that
	works("the server has answered in the meantime", 1)
	waitFor(t, "the notice", func() bool { return agent.told.Load() == 1 })

	now.Store(&answers{"tools/list": rpcAnswer("%s", page("", "add_page", "get_page"))})
	if got := agent.tools(); got != "add_page get_page" {
		t.Errorf("the next request does not wait for the fresh list: %q", got)
	}
	log.catchUp(client)
	old[0] <- dropped
	old[1] <- dropped
	time.Sleep(100 * time.Millisecond)
	works("after the end of the old requests", 2)
	if got := log.catchUp(client); got != "" {
		t.Errorf("topics %q", got)
	}
	old[2] <- httpAnswer(http.StatusInternalServerError) // an answer is news, also a late one
	waitFor(t, "the new problem", func() bool {
		return serverStatus(t, client, "notion").LastError == "upstream notion HTTP 500"
	})
}

// A check that no agent waits for says nothing about the patience of one. But the agents that come
// meanwhile, and after it, need not find out themselves that the server hangs.
func TestAgentsLearnFromACheck(t *testing.T) {
	for _, method := range []string{"initialize", "tools/list"} {
		t.Run(method, func(t *testing.T) {
			url, now, _ := scriptedServer(t, answers{})
			hang, requests := hold(t)
			d, client := startQuiet(t, time.Hour, webApp(notion(url)))
			openChat(t, d, "web-app", "notion").tools()
			now.Store(&answers{method: hang})
			d.cache.InvalidateServer("notion")
			if method == "initialize" {
				loseConnection(d, "notion")
			}
			go d.warm("notion")
			question := only(t, requests)
			timePasses(d, "notion", d.agentLimit())
			atOnce := func(when string) {
				t.Helper()
				if got := openChat(t, d, "web-app", "notion").tools(); got != "search write" {
					t.Errorf("%s the agent gets %q", when, got)
				}
			}
			if s := serverStatus(t, client, "notion"); s.LastError != "" {
				t.Errorf("no agent waited, but the status says %+v", s)
			}
			atOnce("while the check waits,")
			question <- dropped
			waitFor(t, "the end of the check", func() bool { return strings.Contains(serverStatus(t, client, "notion").LastError, "EOF") })
			atOnce("after the check,")
		})
	}
}

// An agent only waits for the first page of a list. So a check that reads a long one for minutes does not
// mean that the server hangs.
func TestALongCheckIsNoServerThatHangs(t *testing.T) {
	up := startPages(t, threePages())
	d, _ := startQuiet(t, time.Hour, webApp(notion(up.url)))
	d.warm("notion")
	last, end := make(chan struct{}), make(chan struct{})
	defer close(end)
	up.react(func(cursor string, _ *http.Request) {
		if cursor == "b" {
			close(last)
			<-end
		}
	})
	go d.warm("notion")
	<-last
	timePasses(d, "notion", d.agentLimit())
	if got := openChat(t, d, "web-app", "notion").tools(); got != "get_page add_page ..." {
		t.Errorf("the agent gets %q", got)
	}
}

// loseConnection is as if server id had ended the session of the service.
func loseConnection(d *Daemon, id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.states[id]
	st.mu.Lock()
	defer st.mu.Unlock()
	st.connected = false
}

// The first request of an agent only needs a connection. It follows the same rule, and the list comes
// after the connection stands, although nobody waits for it any more.
func TestNobodyWaitsTwiceForAConnection(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{})
	hang, requests := hold(t)
	d, _ := startQuiet(t, time.Hour, twoRepos(keyServer(url)))
	agent := openChat(t, d, "web-app", "notion")
	agent.tools()
	now.Store(&answers{"initialize": hang, "tools/list": hang})
	d.cache.InvalidateServer("notion")
	loseConnection(d, "notion")
	ctx, leave := context.WithCancel(t.Context())
	defer leave()
	go func() { // the first agent waits
		_, _ = agent.send(ctx, http.MethodPost, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	}()
	question := only(t, requests)
	for _, repo := range []string{"web-app", "api-server"} {
		agent = openChat(t, d, repo, "notion")
		if got := agent.tools(); got != "search write" {
			t.Errorf("an agent of %s gets %q", repo, got)
		}
	}
	question <- rpcAnswer(`"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}`)
	question = only(t, requests)
	if got := agent.tools(); got != "search write" {
		t.Errorf("while the server has the question for the list, an agent gets %q", got)
	}
	question <- rpcAnswer("%s", page("", "add_page"))
	waitFor(t, "the notice", func() bool { return agent.told.Load() == 1 })
}

// A new sign-in, another key and another address begin from the start. Nobody knows whether that server
// hangs, and the question to the old one does not count.
func TestAnotherAccountIsAskedAnew(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{})
	hang, requests := hold(t)
	d, client := startQuiet(t, time.Hour, webApp(notion(url)))
	openChat(t, d, "web-app", "notion").tools()
	now.Store(&answers{"tools/list": hang})
	d.cache.InvalidateServer("notion")
	agent := openChat(t, d, "web-app", "notion")
	agent.asksAndLeaves(t, "tools/list", requests)
	waitInVain(d, "notion")
	noErr(t, d.oauth.Store.PutHeader(sentryRef, url, "another"))
	noErr(t, client.Reload(t.Context()))
	if s := serverStatus(t, client, "notion"); s.LastError != "" {
		t.Errorf("the status has the problem of the old key: %+v", s)
	}
	got := make(chan string, 1)
	go func() { got <- agent.tools() }()
	only(t, requests) <- rpcAnswer("%s", page("", "add_page"))
	if tools := <-got; tools != "add_page" {
		t.Errorf("with another key the agent gets %q", tools)
	}
}

// What an agent can have from the cache is no question to the server. And a command that checks a server
// always asks it.
func TestAServerThatHangsAndTheCache(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{"prompts/list": rpcAnswer(onePrompt, "summary")})
	hang, requests := hold(t)
	d, client := startQuiet(t, time.Hour, twoRepos(keyServer(url)))
	agent, other := openChat(t, d, "web-app", "notion"), openChat(t, d, "api-server", "notion")
	agent.tools()
	agent.prompts()
	now.Store(&answers{"tools/list": hang})
	question := other.asksAndLeaves(t, "tools/list", requests)
	waitInVain(d, "notion")
	for method, want := range map[string]string{"tools/list": "search write", "prompts/list": "summary"} {
		if got := agent.list(t.Context(), method, "{}"); got != want {
			t.Errorf("%s from the cache: %q", method, got)
		}
		if ev := lastActivity(t, client); ev.Method != method || ev.CacheStatus != "HIT" || ev.Error != "" {
			t.Errorf("the activity says %+v", ev)
		}
	}
	question <- dropped
	noQuestion(t, d, "notion")
	now.Store(&answers{"tools/list": httpAnswer(http.StatusServiceUnavailable)})
	if got := asAgent(t, d, "notion", "tools/list", "{}"); !strings.Contains(got, "HTTP 503") {
		t.Errorf("a command that checks the server gets %s", got)
	}
}

// Two agents can want something else in the same list, and then the answer to one is not for the other.
func TestAgentsThatAskForDifferentLists(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{})
	hang, requests := hold(t)
	d, _ := startQuiet(t, time.Hour, twoRepos(keyServer(url)))
	now.Store(&answers{"tools/list": hang})
	ask := func(repo, params string) (answer chan string, request held) {
		c, answer := openChat(t, d, repo, "notion"), make(chan string, 1)
		go func() { answer <- c.list(t.Context(), "tools/list", params) }()
		return answer, only(t, requests)
	}
	first, question := ask("web-app", `{"_meta":{"workspace":"a"}}`)
	second, other := ask("api-server", `{"_meta":{"workspace":"b"}}`)
	other <- rpcAnswer("%s", page("", "of_b"))
	question <- rpcAnswer("%s", page("", "of_a"))
	if a, b := <-first, <-second; a != "of_a" || b != "of_b" {
		t.Errorf("the agents get %q and %q", a, b)
	}
}

// Each worktree has its own process of a local server. When one of them hangs, the next agents there get the last
// tools, and the ones in another worktree ask their own process. In a new worktree nobody knows better, and an agent
// does not wait as long as the last one did.
func TestALocalServerThatHangs(t *testing.T) {
	d, client, root, fixLogin, newPage := startInWorktrees(t)
	agent, other := openChat(t, d, "web-app", "postgres-local"), openChatIn(t, d, "web-app", fixLogin, "postgres-local")
	if a, b := agent.tools(), other.tools(); a != "web-app" || b != "fix-login" {
		t.Fatalf("a local server that works: %q and %q", a, b)
	}
	asAgent(t, d, "postgres-local", "tools/call", `{"name":"web-app"}`)
	if s := serverStatus(t, client, "postgres-local"); s.LastError == "" {
		t.Fatalf("the status after the call: %+v", s)
	}
	hasAsked := func(folder string) bool { _, err := os.Stat(filepath.Join(folder, "asked")); return err == nil }
	for name, ask := range map[string]func(context.Context){
		"an agent":  func(ctx context.Context) { agent.list(ctx, "tools/list", "{}") },
		"a command": func(ctx context.Context) { _, _ = agentAsks(ctx, d, "postgres-local", "tools/list", "{}") },
	} {
		putFile(t, root, "hangs", "")
		takeFile(t, root, "asked")
		takeFile(t, fixLogin, "asked")
		d.cache.InvalidateServer("postgres-local")
		done := make(chan struct{})
		go func() { defer close(done); ask(t.Context()) }()
		waitFor(t, "the question of "+name, func() bool { return hasAsked(root) })
		waitInVain(d, "postgres-local")
		if got := agent.tools(); got != "web-app" {
			t.Errorf("%s waits for a local server that hangs, and the next agent gets %q", name, got)
		}
		if s := serverStatus(t, client, "postgres-local"); s.LastError != "context deadline exceeded" {
			t.Errorf("the status hides the problem: %+v", s)
		}
		if got := other.tools(); got != "fix-login" {
			t.Errorf("the process in another worktree gives %q", got)
		}
		if !hasAsked(fixLogin) {
			t.Error("nobody asks the process in another worktree")
		}
		if s := serverStatus(t, client, "postgres-local"); s.LastError != "context deadline exceeded" {
			t.Errorf("the answer of another process hides the problem: %+v", s)
		}
		takeFile(t, root, "hangs")
		<-done
		noQuestion(t, d, "postgres-local")
		if s := serverStatus(t, client, "postgres-local"); s.LastError != "" {
			t.Errorf("the answer leaves a trace in the status: %+v", s)
		}
	}

	putFile(t, root, "hangs", "")
	putFile(t, newPage, "hangs", "")
	d.cache.InvalidateServer("postgres-local")
	takeFile(t, root, "asked")
	go agent.tools()
	waitFor(t, "the question", func() bool { return hasAsked(root) })
	waitInVain(d, "postgres-local")
	first := openChatIn(t, d, "web-app", newPage, "postgres-local")
	if got := first.tools(); got != "web-app" && got != "fix-login" {
		t.Errorf("the first agent in a new worktree gets %q", got)
	}
	takeFile(t, root, "hangs")
	waitFor(t, "the answer in the main folder", func() bool {
		d.mu.RLock()
		defer d.mu.RUnlock()
		return d.proxy.questions[d.states["postgres-local"]][place{"web-app", root}].now == nil
	})
	waitInVain(d, "postgres-local")
	if s := serverStatus(t, client, "postgres-local"); s.LastError != "context deadline exceeded" {
		t.Errorf("the answer in the main folder hides that the server hangs in the new worktree: %+v", s)
	}
	takeFile(t, newPage, "hangs")
	waitFor(t, "the notice", func() bool { return first.told.Load() > 0 })
	if got := first.tools(); got != "new-page" {
		t.Errorf("the answer in the new worktree gives %q", got)
	}
}
