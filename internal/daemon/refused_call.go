package daemon

import (
	"context"
	"time"

	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

// This file is about an open server that refuses a call. Such a server can show its tools to everybody
// and want a key or a sign-in for some of them. One agent that tries such a tool must not take the server
// away from all the others, so the service asks the server again before it calls it signed out.

const (
	// askAgain keeps an agent that repeats a refused call from asking the server all the time.
	askAgain = time.Minute
	// refusedNews is how long the status shows a refused call.
	refusedNews = time.Hour
)

// refusedCall is the last request that an open server refused.
type refusedCall struct {
	failure.RefusedCall
	at  time.Time
	old bool // the status does not show it any more
}

// strangerRefused is the answer of a server that wants to know who asks.
type strangerRefused struct{ status int }

func (e *strangerRefused) Error() string { return oauth.ErrAuthRequired.Error() }
func (e *strangerRefused) Unwrap() error { return oauth.ErrAuthRequired }

// refusedCall explains to an agent that an open server refused its request. It returns nil when that
// server wants a sign-in for everything by now.
func (d *Daemon) refusedCall(ctx context.Context, u upstream, method string, status int) error {
	open, signIn := d.staysOpen(ctx, u)
	if !open {
		return nil
	}
	call := failure.RefusedCall{Method: method, Tool: failure.Printable(clip(u.tool)), HTTPStatus: status, OffersSignIn: signIn}
	words := d.describe(u.key.server).Refused(call)
	d.changeServer(u.key.server, u.st, func() {
		u.st.refused = &refusedCall{RefusedCall: call, at: time.Now().Round(0)}
		switch {
		case u.st.worked == "" || u.st.worked == u.tool: // nobody knows whether agents can use anything there
		case u.tool == "":
			words.Fix = "Its tools work. " + words.Fix
		default:
			words.Fix = "Its other tools work. " + words.Fix
		}
	})
	return &refused{words: words}
}

// staysOpen asks an open server again whether it needs a sign-in, but not more than once a minute: in
// between, the last answer counts. signIn tells whether it offers one.
func (d *Daemon) staysOpen(ctx context.Context, u upstream) (open, signIn bool) {
	id, st := u.key.server, u.st
	d.mu.Lock()
	q := st.question
	if d.states[id] == st && (q == nil || q.over() && elapsedSince(q.asked, askAgain)) {
		q = d.startLocked(st, func(ctx context.Context, q *question) {
			q.err = d.tryWithoutSignIn(ctx, id, u.srv, st)
			d.proxy.retries.failed(id, 0) // an answer ends the plan for a problem that st can still have, see mayTry
			if q.err != nil {
				return
			}
			ctx, cancel := context.WithTimeout(ctx, d.checkTime())
			defer cancel()
			_, err := d.oauth.Discover(ctx, u.srv.URL)
			q.signIn = err == nil
		})
	}
	d.mu.Unlock()
	if q != nil {
		signIn = q.wait(ctx) == nil && q.signIn
	}
	open, _ = d.withoutSignIn(id, u.srv)
	return open, signIn
}

// callWorks forgets the refusal of a call that works now. It needs st.mu.
func (st *serverState) callWorks(method, tool string) {
	if tool != "" {
		st.worked = tool
	}
	if c := st.refused; c != nil && c.Method == method && c.Tool == failure.Printable(clip(tool)) {
		st.refused = nil
	}
}

// lastRefused returns the last request that server id refused, also when that is old news.
func (d *Daemon) lastRefused(id string) *failure.RefusedCall {
	d.mu.RLock()
	defer d.mu.RUnlock()
	st := d.states[id]
	if st == nil {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.refused == nil {
		return nil
	}
	call := st.refused.RefusedCall
	return &call
}

// ageRefusedCalls ends the news of refused calls.
func (d *Daemon) ageRefusedCalls() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, st := range d.states {
		d.changeServerLocked(id, func() {
			st.mu.Lock()
			defer st.mu.Unlock()
			if c := st.refused; c != nil && elapsedSince(c.at, refusedNews) {
				c.old = true
			}
		})
	}
}

func elapsedSince(t time.Time, limit time.Duration) bool {
	age := time.Now().Round(0).Sub(t.Round(0))
	return age < 0 || age >= limit
}
