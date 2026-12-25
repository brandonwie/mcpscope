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
// hears when there are others. The status and the activity still say what is wrong, and a command that
// checks a server asks past the cache and gets the error.

// agentPatience is how long all of that takes at most. T3 Code holds back the first message for up to 10
// seconds.
const agentPatience = 6 * time.Second

func (d *Daemon) agentLimit() time.Duration { return cmp.Or(d.proxy.patience, agentPatience) }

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

// inTime asks a server and waits only that long for its answer. The question goes on without the agent,
// until limit or until somebody turns the server off, so the next agent gets the answer.
func (g grant) inTime(ctx context.Context, wait, limit time.Duration, ask func(context.Context) reply) reply {
	answer := make(chan reply, 1)
	go func() {
		ctx, release := g.bind(context.WithoutCancel(ctx))
		defer release()
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		answer <- ask(ctx)
	}()
	late := time.NewTimer(wait)
	defer late.Stop()
	select {
	case r := <-answer:
		return r
	case <-late.C:
		return reply{status: "MISS", err: context.DeadlineExceeded}
	case <-ctx.Done():
		return reply{status: "MISS", err: ctx.Err()}
	}
}

// connect connects to a server for the first request of an agent. It leaves some time for the lists.
func (d *Daemon) connect(ctx context.Context, u upstream) error {
	limit := d.agentLimit()
	return u.g.inTime(ctx, limit-limit/6, d.checkTime(), func(ctx context.Context) reply {
		return reply{err: d.ensureUpstreamSession(ctx, u)}
	}).err
}

// answerList answers a list request at the start of a chat. The tools are never an error.
func (d *Daemon) answerList(ctx context.Context, w http.ResponseWriter, u upstream, session, worktree string, req rpcRequest, ev ActivityEvent, started time.Time) {
	got := u.g.inTime(ctx, d.hub.patience(session, d.agentLimit()), requestLimit, func(ctx context.Context) reply {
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
	})
	if req.Method == "tools/list" {
		if got.err != nil {
			got.raw = d.lastTools(u, session)
		} else {
			d.hub.owe(session, nil)
		}
	}
	ev.CacheStatus = got.status
	d.finishRPC(w, u, req, ev, started, got.raw, got.err)
}

// wholeList is the tool list of a server as one page, because nobody can ask for the next page of a
// server that does not answer.
type wholeList struct {
	page json.RawMessage
	text func() []byte // the same for two lists with the same tools
}

func newWholeList(tools map[string]json.RawMessage) *wholeList {
	list := struct {
		Tools []json.RawMessage `json:"tools"`
	}{[]json.RawMessage{}}
	for _, name := range slices.Sorted(maps.Keys(tools)) {
		list.Tools = append(list.Tools, tools[name])
	}
	page, _ := json.Marshal(list)
	return &wholeList{page, sync.OnceValue(func() []byte { return canonicalJSON(page) })}
}

var noTools = newWholeList(nil)

func (l *wholeList) sameAs(other *wholeList) bool {
	return l == other || bytes.Equal(l.text(), other.text())
}

// home is where the last list of a server is. A remote server does not learn which repository asks. A
// local one runs in the folder of the repository, so it can have another list in each.
func (u upstream) home() (st *serverState, repo string) {
	if u.srv.Transport == "stdio" {
		return cmp.Or(u.local, u.st), u.key.repo
	}
	return u.st, ""
}

// keepWhole remembers a whole list that just came from the server. It needs Daemon.mu.
func (p *proxyMemory) keepWhole(u upstream, tools map[string]json.RawMessage) *wholeList {
	st, repo := u.home()
	lists := p.whole[st]
	if lists == nil {
		lists = map[string]*wholeList{}
	}
	lists[repo] = newWholeList(tools)
	p.whole = remember(p.whole, st, lists)
	return lists[repo]
}

// lastTools returns the last whole list of a server, or an empty one.
func (d *Daemon) lastTools(u upstream, session string) json.RawMessage {
	d.mu.RLock()
	defer d.mu.RUnlock()
	st, repo := u.home()
	list := cmp.Or(d.proxy.whole[st][repo], noTools)
	d.hub.owe(session, list) // under the lock, so that no list comes unseen in between
	return list.page
}

// agentLists is what a session knows about the start of its chat and the tools of its agent.
type agentLists struct {
	waited time.Duration // for the answer to the first request
	owed   *wholeList    // what the agent got because its server did not answer, or nil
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
func (h *sessionHub) owe(id string, list *wholeList) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.sessions[id]; s != nil {
		s.lists.owed, s.lists.told = list, s.lists.told && list != nil
	}
}

// renew tells each agent that got something else than list, which just came from its server. key has no
// repository when the list is for all of them. An agent that asks again can be too early for the server
// once more, and the next list can be another one again. So it hears of it once until it got a fresh
// list, or else the notices would never end.
func (h *sessionHub) renew(key scope, list *wholeList) {
	h.mu.Lock()
	behind := map[scope]bool{}
	for _, s := range h.sessions {
		switch lists := &s.lists; {
		case lists.owed == nil, s.server != key.server, key.repo != "" && s.repo != key.repo:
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
