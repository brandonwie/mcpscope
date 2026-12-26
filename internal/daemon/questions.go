package daemon

import (
	"context"
	"errors"
	"time"
)

// This file is about the question for the tools of a server, which every agent has at the start of a chat.
// A server gets it once at a time, and the answer is for all agents that wait. When there was no answer in
// time, the next agents get the last tools at once, and one question goes on without them. So the service
// still learns when the server works again. The requests that the service makes for itself count too.

// moment is how long an agent still waits for a server that may hang. Most servers need less.
const moment = 750 * time.Millisecond

// toolQuestion is a question for the tools of a server that has no answer yet.
type toolQuestion struct {
	since time.Time
	list  string        // the params when its answer is a list for the agents, or empty for only a connection or a check
	late  bool          // an agent did not get it in time, so the status says that there is no answer
	over  chan struct{} // closed at its end
	got   *reply        // for the agents that waited until then, or nil when it does not help them
}

// toolQuestions is what the service knows about these questions to a server.
type toolQuestions struct {
	now  *toolQuestion // or nil
	slow bool          // the last one took longer than an agent waits
	lost bool          // and it brought no list
}

// inVain reports whether an agent that has limit waits in vain.
func (q *toolQuestions) inVain(limit time.Duration) bool { return q.slow || q.hangs(limit) }

// hangs reports whether the server did not answer the last question while an agent with that limit waits.
func (q *toolQuestions) hangs(limit time.Duration) bool {
	return q.lost || q.now != nil && (q.now.late || time.Since(q.now.since) >= limit)
}

// begin makes the caller ask the server, unless somebody does it already. An agent that needs the list
// goes on with a question that does not bring it.
func (q *toolQuestions) begin(list string) (now *toolQuestion, mine bool) {
	if q.now == nil {
		q.now = &toolQuestion{since: time.Now(), over: make(chan struct{})}
	} else if q.now.list != "" || list == "" {
		return q.now, false
	}
	q.now.list = list
	return q.now, true
}

// end lets the agents go on that wait for the answer.
func (q *toolQuestions) end(got *reply, slow bool) {
	q.now.got = got
	close(q.now.over)
	*q = toolQuestions{slow: slow, lost: slow && got != nil && got.err != nil}
}

// forOthers is the reply to one agent as the ones get it that waited with it, or nil.
func (r reply) forOthers() *reply {
	if errors.Is(r.err, context.Canceled) { // somebody turned the server off for that agent
		return nil
	}
	if r.err == nil {
		r.status = "COALESCED"
	}
	return &r
}

// questionsTo returns the questions to server u. In a new worktree, the first agent does not wait for a server that was
// too slow for the last one in the repository. It needs Daemon.mu.
func (p *proxyMemory) questionsTo(u upstream) *toolQuestions {
	st, home := u.home()
	asked := p.questions[st][home]
	if asked == nil {
		last := p.questions[st][place{repo: home.repo}]
		asked = &toolQuestions{slow: last != nil && last.inVain(p.agentLimit())}
	}
	p.questions = put(p.questions, u, func(*toolQuestions) *toolQuestions { return asked })
	return asked
}

// askedLocked returns the last list of server u and the questions to it. One from before that list does
// not count any more: the server has answered somebody else since then.
func (d *Daemon) askedLocked(u upstream) (*wholeList, *toolQuestions) {
	last, asked := d.proxy.last(u).tools, d.proxy.questionsTo(u)
	if asked.now != nil && last.after(asked.now.since) {
		d.changeServerLocked(u.key.server, func() { asked.end(nil, false) })
		d.cache.InvalidateServer(u.key.server) // else the next request waits there for the old answer
	}
	return last, asked
}

// asks tells the agents about a request to server u that is not for one of them, until done. So they do
// not have to find out themselves that the server hangs.
func (d *Daemon) asks(u upstream) (done func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	q, mine := d.proxy.questionsTo(u).begin("")
	return func() {
		if mine { // else it is a part of another one
			d.endQuestion(u, q, "", nil)
		}
	}
}

// endQuestion ends q, unless an agent went on with it.
func (d *Daemon) endQuestion(u upstream, q *toolQuestion, list string, got *reply) {
	d.mu.Lock()
	defer d.mu.Unlock()
	asked := d.proxy.questionsTo(u)
	if asked.now != q || q.list != list {
		return
	}
	d.changeServerLocked(u.key.server, func() { asked.end(got, time.Since(q.since) >= d.agentLimit()) })
}

// tooLate shows in the status that a server did not answer an agent in time.
func (d *Daemon) tooLate(u upstream, q *toolQuestion) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, asked := d.askedLocked(u); asked.now == q {
		d.changeServerLocked(u.key.server, func() { q.late = true })
	}
}

// newerList reports whether a whole list of server u came after that time.
func (d *Daemon) newerList(u upstream, than time.Time) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.proxy.last(u).tools.after(than)
}

// mayHang reports whether an agent waits in vain for the prompts of server u, which gave its tools before.
func (d *Daemon) mayHang(u upstream) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	last, asked := d.askedLocked(u)
	return last != nil && (asked.inVain(moment) || d.proxy.last(u).latePrompts)
}

// hangs reports whether server u did not answer the last question for its tools or its prompts.
func (d *Daemon) hangs(u upstream) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, asked := d.askedLocked(u)
	return asked.hangs(d.agentLimit()) || d.proxy.last(u).lostPrompts
}

// prompts asks server u for its prompts and waits only that long for them. An agent that does not wait for
// the tools gets the last prompts with the last tools.
func (d *Daemon) prompts(ctx context.Context, u upstream, session string, wait time.Duration, ask func(context.Context) reply) reply {
	answer, late := u.g.goOn(ctx, requestLimit, ask), time.After(wait)
	for quiet := d.mayHang(u); !quiet; quiet = d.hub.owes(session) && d.mayHang(u) {
		select {
		case got := <-answer:
			return got
		case <-late:
			d.keepPrompts(u, nil, true) // so the next agent does not wait for them
			return reply{status: "MISS", err: context.DeadlineExceeded}
		case <-ctx.Done():
			return reply{status: "MISS", err: ctx.Err()}
		case <-time.After(moment / 10): // the agent can have the last tools by now
		}
	}
	if d.hangs(u) {
		return reply{status: "MISS", err: context.DeadlineExceeded}
	}
	return reply{raw: d.lastPrompts(u), status: "COALESCED"}
}

// share is inTime for the question that every agent has at the start of a chat. The server gets it only
// once at a time, and its answer is for all agents that wait. list has the params of a question for the tools.
func (d *Daemon) share(ctx context.Context, u upstream, list string, wait, limit time.Duration, ask func(context.Context) reply) reply {
	late := time.Now().Add(wait)
	for {
		q, mine, until, quiet := d.nextTurn(u, list, late)
		over := q.over
		var answer <-chan reply
		if mine {
			over, answer = nil, u.g.goOn(ctx, limit, func(ctx context.Context) reply {
				got := ask(ctx)
				d.endQuestion(u, q, list, got.forOthers())
				return got
			})
			time.AfterFunc(time.Until(late), func() { d.tooLate(u, q) })
		}
		select {
		case got := <-answer:
			return got
		case <-over:
			if q.got != nil {
				return *q.got
			}
		case <-time.After(time.Until(until)):
			return quiet
		case <-ctx.Done():
			return reply{status: "MISS", err: ctx.Err()}
		}
	}
}

// nextTurn says what an agent does next that waits until late at most. When mine is true, it asks the
// server, and else it waits for the answer to q. From until on it gets the last tools, and quiet is for the
// activity. When the service knows them, nobody waits long for the answer to another agent, and nobody
// waits at all for a server that hangs.
func (d *Daemon) nextTurn(u upstream, list string, late time.Time) (q *toolQuestion, mine bool, until time.Time, quiet reply) {
	d.mu.Lock()
	defer d.mu.Unlock()
	last, asked := d.askedLocked(u)
	before, vain := asked.now, last != nil && asked.inVain(d.agentLimit())
	q, mine = asked.begin(list)
	until, quiet = late, reply{status: "MISS", err: context.DeadlineExceeded}
	switch {
	case vain:
		if until = time.Now(); !asked.hangs(d.agentLimit()) { // The last answer was only slow.
			quiet = reply{status: "COALESCED"}
		}
	case list != "" && !mine && q.list != list: // the answer is for an agent that asks for something else
		q, mine = new(toolQuestion), true
	case last != nil && before != nil: // nobody knows yet whether the server hangs
		until, quiet = before.since.Add(moment), reply{status: "COALESCED"}
	}
	return q, mine, until, quiet
}
