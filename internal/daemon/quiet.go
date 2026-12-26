package daemon

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"
)

// This file is about the start of a chat. An agent then connects to all its servers and asks each one
// for its tools and its prompts. After an error it leaves the server out for the whole chat, some agents
// tell the person to remove the server, and one that hangs holds up the first message. So at this point
// a server that does not answer is quiet: the agent gets the last tools that the service knows, and it
// hears when there are others. After one agent waited in vain, the next ones do not wait. The status and
// the activity still say what is wrong, and a command that checks a server asks past the cache and gets
// the error.

// agentPatience is how long all of that takes at most. T3 Code holds back the first message for up to 10
// seconds.
const agentPatience = 6 * time.Second

func (d *Daemon) agentLimit() time.Duration { return d.proxy.agentLimit() }

func (p *proxyMemory) agentLimit() time.Duration { return cmp.Or(p.patience, agentPatience) }

// atStart reports whether req asks for the first page of a list that an agent needs at the start.
func atStart(req rpcRequest) bool {
	var params struct{ Cursor json.RawMessage }
	_ = json.Unmarshal(req.Params, &params)
	return (req.Method == "tools/list" || req.Method == "prompts/list") && cursorOf(params.Cursor) == ""
}

// reply is what came of a question to a server.
type reply struct {
	raw    json.RawMessage
	status string // of the cache
	err    error
}

// goOn asks a server for longer than an agent waits: until limit, or until somebody turns the server
// off. So the next agent gets the answer.
func (g grant) goOn(ctx context.Context, limit time.Duration, ask func(context.Context) reply) <-chan reply {
	answer := make(chan reply, 1)
	go func() {
		ctx, release := g.bind(context.WithoutCancel(ctx))
		defer release()
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		answer <- ask(ctx)
	}()
	return answer
}

// inTime asks a server and waits only that long for its answer.
func (g grant) inTime(ctx context.Context, wait, limit time.Duration, ask func(context.Context) reply) reply {
	select {
	case r := <-g.goOn(ctx, limit, ask):
		return r
	case <-time.After(wait):
		return reply{status: "MISS", err: context.DeadlineExceeded}
	case <-ctx.Done():
		return reply{status: "MISS", err: ctx.Err()}
	}
}

// connect connects to a server for the first request of an agent. It leaves some time for the lists.
func (d *Daemon) connect(ctx context.Context, u upstream) error {
	u.st.mu.Lock()
	connected := u.st.connected
	u.st.mu.Unlock()
	if connected {
		return nil
	}
	limit := d.agentLimit()
	return d.share(ctx, u, "", limit-limit/6, d.checkTime(), func(ctx context.Context) reply {
		_, _, err := d.ensureUpstreamSession(ctx, u)
		return reply{err: err}
	}).err
}

// answerList answers a list request at the start of a chat. A server that does not answer is no error for
// the agent then. After one, Claude Code asks for the prompts three times more, and it offers no tools of
// the server before that.
func (d *Daemon) answerList(ctx context.Context, w http.ResponseWriter, u upstream, session, worktree string, req rpcRequest, ev ActivityEvent, started time.Time) {
	ask := func(ctx context.Context) reply {
		u := u
		if u.srv.UsesDaemonStdio() {
			release, err := d.attachStdio(&u, worktree)
			if err != nil {
				return reply{status: "SKIP", err: err}
			}
			defer release()
		}
		raw, status, err := d.callUpstreamToolsList(ctx, u, req, false)
		return reply{raw, status, err}
	}
	var got reply
	wait, tools := d.hub.patience(session, d.agentLimit()), req.Method == "tools/list"
	key := u.cacheKey(req.Method, req.Params)
	switch cached := d.cache.Has(key); {
	case cached:
		got = u.g.inTime(ctx, wait, requestLimit, ask)
	case tools:
		got = d.share(ctx, u, string(canonicalJSON(req.Params)), wait, requestLimit, ask)
	default:
		got = d.prompts(ctx, u, session, wait, ask)
	}
	switch {
	case tools && (got.err != nil || got.raw == nil):
		got.raw = d.lastTools(u, session)
		// The first page can come in this moment, and then learnTools did not see that the agent waits. The process of a
		// local server is not in u.
		if d.cache.Has(key) && !u.srv.UsesDaemonStdio() {
			d.readOn(u)
		}
	case tools:
		d.hub.owe(session, place{}, nil)
	case got.err != nil && !isAnswer(got.err):
		got.raw = d.lastPrompts(u)
	}
	ev.CacheStatus = got.status
	d.finishRPC(w, u, req, ev, started, got.raw, got.err)
}

// wholeLists are the last lists of a server that somebody read to their ends.
type wholeLists struct {
	tools       *wholeList
	prompts     json.RawMessage
	latePrompts bool // the last question for them took longer than an agent waits
	lostPrompts bool // and it brought no list
}

// wholeList is the tool list of a server as one page, because nobody can ask for the next page of a
// server that does not answer.
type wholeList struct {
	page json.RawMessage
	text func() []byte // the same for two lists with the same tools
	at   time.Time     // when it came
}

func newWholeList(tools map[string]json.RawMessage) *wholeList {
	list := struct {
		Tools []json.RawMessage `json:"tools"`
	}{[]json.RawMessage{}}
	for _, name := range slices.Sorted(maps.Keys(tools)) {
		list.Tools = append(list.Tools, tools[name])
	}
	page, _ := json.Marshal(list)
	return &wholeList{page, sync.OnceValue(func() []byte { return canonicalJSON(page) }), time.Now()}
}

var noTools = newWholeList(nil)

func (l *wholeList) sameAs(other *wholeList) bool {
	return l == other || bytes.Equal(l.text(), other.text())
}

func (l *wholeList) after(t time.Time) bool { return l != nil && l.at.After(t) }

// place is where a local server runs. A remote server has only the empty one.
type place struct{ repo, worktree string }

// home is where the last list of a server is. A remote server does not learn which repository asks. A
// local one runs in the folder of the repository or of one of its worktrees, so it can have another list in each.
func (u upstream) home() (st *serverState, home place) {
	if u.srv.Transport == "stdio" {
		return cmp.Or(u.local, u.st), place{u.key.repo, u.worktree}
	}
	return u.st, place{}
}

// put changes the value at the home of server u, and also the newest one of the repository. That one is all that the
// service knows for a worktree where the server did not answer yet, and T3 Code makes one for each chat.
func put[V any](memory map[*serverState]map[place]V, u upstream, change func(V) V) map[*serverState]map[place]V {
	st, home := u.home()
	values := memory[st]
	if values == nil {
		values = map[place]V{}
	}
	for _, at := range []place{home, {repo: home.repo}} {
		values[at] = change(values[at])
	}
	return remember(memory, st, values)
}

// keepWhole remembers a whole list that just came from the server. It needs Daemon.mu.
func (p *proxyMemory) keepWhole(u upstream, tools map[string]json.RawMessage) *wholeList {
	list := newWholeList(tools)
	p.whole = put(p.whole, u, func(last wholeLists) wholeLists {
		last.tools = list
		return last
	})
	return list
}

// last returns the last lists of a server. In a worktree where it did not give one yet, that is the newest one of the
// repository. It needs Daemon.mu.
func (p *proxyMemory) last(u upstream) wholeLists {
	st, home := u.home()
	last, newest := p.whole[st][home], p.whole[st][place{repo: home.repo}]
	if last.tools == nil && newest.tools != nil { // its time says nothing about the process here
		last.tools = &wholeList{page: newest.tools.page, text: newest.tools.text}
	}
	if last.prompts == nil {
		last.prompts = newest.prompts
		last.latePrompts, last.lostPrompts = last.latePrompts || newest.latePrompts, last.lostPrompts || newest.lostPrompts
	}
	return last
}

// forget forgets what the local servers in some places answered. A name can be for another folder after that, and an
// agent there must not see these tools. It needs Daemon.mu.
func (p *proxyMemory) forget(gone func(place) bool) {
	for _, lists := range p.whole {
		maps.DeleteFunc(lists, func(at place, _ wholeLists) bool { return gone(at) })
	}
	for _, asked := range p.questions {
		maps.DeleteFunc(asked, func(at place, _ *toolQuestions) bool { return gone(at) })
	}
}

// keepPrompts remembers how a question for the prompts of a server ended: with raw or an error, and late
// when no agent waits that long. A list of several pages does not count as the last one.
func (d *Daemon) keepPrompts(u upstream, raw json.RawMessage, late bool) {
	var page struct{ NextCursor json.RawMessage }
	whole := json.Unmarshal(raw, &page) == nil && cursorOf(page.NextCursor) == ""
	d.mu.Lock()
	defer d.mu.Unlock()
	d.proxy.whole = put(d.proxy.whole, u, func(last wholeLists) wholeLists {
		last.latePrompts, last.lostPrompts = late, late && raw == nil
		if whole {
			last.prompts = raw
		}
		return last
	})
}

// lastPrompts returns the last prompts of a server, or an empty list.
func (d *Daemon) lastPrompts(u upstream) json.RawMessage {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if last := d.proxy.last(u).prompts; last != nil {
		return last
	}
	return json.RawMessage(emptyLists["prompts/list"])
}

// lastTools returns the last whole list of a server, or an empty one.
func (d *Daemon) lastTools(u upstream, session string) json.RawMessage {
	d.mu.RLock()
	defer d.mu.RUnlock()
	list := cmp.Or(d.proxy.last(u).tools, noTools)
	_, home := u.home()
	d.hub.owe(session, home, list) // under the lock, so that no list comes unseen in between
	return list.page
}

// agentLists is what a session knows about the start of its chat and the tools of its agent.
type agentLists struct {
	waited time.Duration // for the answer to the first request
	owed   *wholeList    // what the agent got because its server did not answer, or nil
	home   place         // where that server runs
	told   bool          // the agent knows that there are others
}

// waited remembers how long the agent of session id waited for its first answer.
func (h *sessionHub) waited(id string, wait time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.sessions[id]; s != nil {
		s.lists.waited = wait
	}
}

// patience returns how much of limit the agent of session id has left for a list. There is always a
// little, because the list can be in the cache.
func (h *sessionHub) patience(id string, limit time.Duration) time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.sessions[id]; s != nil {
		return max(limit-s.lists.waited, limit/6)
	}
	return limit
}

// owe remembers that the agent of session id got list in place of a fresh one, or with nil that it got
// a fresh one.
func (h *sessionHub) owe(id string, home place, list *wholeList) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.sessions[id]; s != nil {
		s.lists.owed, s.lists.home, s.lists.told = list, home, s.lists.told && list != nil
	}
}

// owes reports whether the agent of session id still has another list than a fresh one.
func (h *sessionHub) owes(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[id]
	return s != nil && s.lists.owed != nil
}

// renew tells each agent that got something else than list, which just came from its server at that home. An
// agent that asks again can be too early for the server once more, and the next list can be another one
// again. So it hears of it once until it got a fresh list, or else the notices would never end.
func (h *sessionHub) renew(server string, home place, list *wholeList) {
	h.mu.Lock()
	behind := map[scope]bool{}
	for _, s := range h.sessions {
		switch lists := &s.lists; {
		case lists.owed == nil, s.server != server, lists.home != home:
		case lists.owed.sameAs(list):
			lists.owed, lists.told = nil, false
		case !lists.told:
			lists.told, behind[s.scope] = true, true
		}
	}
	h.mu.Unlock()
	for scope := range behind {
		h.broadcast(scope)
	}
}

// waits reports whether an agent has another list of this server than a fresh one, and does not know that yet.
func (h *sessionHub) waits(server string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.sessions {
		if s.server == server && s.lists.owed != nil && !s.lists.told {
			return true
		}
	}
	return false
}

// readOn reads a tool list to its end, because its first page came too late for an agent. That one did not get the cursor of
// the next page, and it hears only of a whole list.
func (d *Daemon) readOn(u upstream) {
	u.g.goOn(d.root, requestLimit, func(ctx context.Context) reply {
		_, err := d.allTools(ctx, u, false)
		if err != nil && u.child == nil {
			d.proxy.retries.gaveUp(u.key.server, requestLimit) // the good first page dropped the plan for a try
		}
		return reply{err: err}
	})
}
