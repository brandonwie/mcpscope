package daemon

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

// This file finds out which remote servers work without a sign-in, because the settings do not tell
// it. The service asks such a server once for its tools, without a sign-in, and remembers what came of
// it. Until a server let it in, that server is signed out for everybody who looks at it.

// openAnswer is what a server did with a request without a sign-in.
type openAnswer struct {
	Address string `json:"address"` // its oauth.BindingKey, because an address can hold a key
	Open    bool   `json:"open"`
}

func openPath(stateDir string) string { return filepath.Join(stateDir, "state", "open.json") }

// withoutSignIn tells whether server id works without a sign-in, or that nobody knows it yet. A
// stored sign-in always wins, so then the question does not come up.
func (d *Daemon) withoutSignIn(id string, srv manifest.ServerConfig) (open, unknown bool) {
	if srv.EffectiveAuthTier() != "broker" || d.credentialStamp(id, srv) != 0 {
		return false, false
	}
	answer := d.proxy.open.get(openPath(d.opts.StateDir), id)
	unknown = answer.Address != oauth.BindingKey(id, srv.URL)
	return answer.Open && !unknown, unknown
}

// forgetAnswer makes the service ask server id again, as soon as somebody can use it without a sign-in.
func (d *Daemon) forgetAnswer(id string) {
	d.proxy.open.set(openPath(d.opts.StateDir), id, openAnswer{})
}

// question asks a server whether it needs a sign-in. There is one at a time for each server, and whoever
// wants to know the answer waits for its end.
type question struct {
	asked  time.Time
	done   chan struct{} // closed at the end. The fields below are for whoever waited for that
	err    error         // of the last request
	signIn bool          // the server offers one, see staysOpen
}

func (q *question) over() bool {
	select {
	case <-q.done:
		return true
	default:
		return false
	}
}

// askNewLocked asks every server once that nobody knows. The ones that do not answer are asked again
// like every server that failed, see retry.go. It needs d.mu.
func (d *Daemon) askNewLocked() {
	for id, st := range d.states {
		if st.question == nil {
			d.askLocked(id)
		}
	}
}

// askLocked returns the question that runs for server id, or starts one. It returns nil when there is
// nothing to ask: the answer is known, or somebody paused or removed the server, or signs out there. It
// needs d.mu.
func (d *Daemon) askLocked(id string) *question {
	st := d.states[id]
	if st == nil || st.leaving || d.kills[id] {
		return nil
	}
	if _, unknown := d.withoutSignIn(id, st.srv); !unknown {
		return nil
	}
	if st.question != nil && !st.question.over() {
		return st.question
	}
	srv := st.srv
	return d.startLocked(st, func(ctx context.Context, q *question) { q.err = d.tryWithoutSignIn(ctx, id, srv, st) })
}

// holdQuestions lets nobody ask server id while a sign-out puts another state in the place of the old one.
// A question for the old state would end with it, and the new one would ask the server again at once.
func (d *Daemon) holdQuestions(id string) (release func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.states[id]
	if st == nil {
		return func() {}
	}
	st.leaving = true
	return func() { // for a state that stays, because nothing was deleted
		d.mu.Lock()
		defer d.mu.Unlock()
		st.leaving = false
	}
}

// startLocked puts a question to the server of st. ask finds the answer. It needs d.mu.
func (d *Daemon) startLocked(st *serverState, ask func(context.Context, *question)) *question {
	q := &question{asked: time.Now().Round(0), done: make(chan struct{})}
	st.question = q
	ctx, done := st.connects(d.root) // at once, so whoever changed the settings can wait for the answer
	go func() {
		ask(ctx, q)
		d.mu.Lock() // so whoever sees that the service does not wait any more can ask again
		defer d.mu.Unlock()
		done()
		close(q.done)
	}()
	return q
}

// wait returns the error of the question, or the one of ctx when that ends first.
func (q *question) wait(ctx context.Context) error {
	select {
	case <-q.done:
		return q.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ask finds out whether server id needs a sign-in, when nobody knows. It returns the error of the server.
func (d *Daemon) ask(ctx context.Context, id string) error {
	d.mu.Lock()
	q := d.askLocked(id)
	d.mu.Unlock()
	if q == nil {
		return nil
	}
	return q.wait(ctx)
}

// asStranger marks the context of requests that go out without a sign-in, also when the vault has one by
// then.
type asStranger struct{}

// tryWithoutSignIn connects to server id and reads its tools. The connection has a state of its own, so
// nobody sees the errors of a server that nobody could use so far. Only when the server is open, this
// state takes the place of old. While nobody can read the key store, the server gets no request: there
// can be a sign-in for it.
func (d *Daemon) tryWithoutSignIn(ctx context.Context, id string, srv manifest.ServerConfig, old *serverState) error {
	if err := d.oauth.Store.Check(); err != nil {
		d.proxy.retries.failed(id, 0)
		return err
	}
	d.mu.Lock()
	st := d.newStateLocked(srv)
	d.mu.Unlock()
	tools, err := d.readServer(context.WithValue(ctx, asStranger{}, true), id, srv, st)
	refused := errors.Is(err, oauth.ErrAuthRequired)
	var status *statusError
	switch {
	case tools != nil && !refused:
		if d.settle(id, srv, old, st) {
			unlock, _ := st.lockInit(context.Background())
			defer unlock()
			d.listen(id, srv, st)
			return err
		}
	case errors.As(err, &status) && status.passes(): // so it says nothing about a sign-in
	case refused || err == nil || isAnswer(err):
		d.settle(id, srv, old, nil)
	}
	st.cancel()
	return err
}

// needsNoSignIn reports whether server id works without a sign-in, for somebody who wants to sign in
// there. The server offers no sign-in, so an older answer that it wants one is worth another question.
func (d *Daemon) needsNoSignIn(ctx context.Context, id string, srv manifest.ServerConfig) bool {
	open, _ := d.withoutSignIn(id, srv)
	if open || d.credentialStamp(id, srv) != 0 || d.oauth.Store.Check() != nil {
		return open
	}
	d.forgetAnswer(id)
	_ = d.ask(ctx, id)
	open, _ = d.withoutSignIn(id, srv)
	return open
}

// settle remembers whether server id is open. st is the connection to an open server, and nil stands
// for one that wants a sign-in. When that is news, the server gets another state in the place of old.
// It reports whether st is in use now.
func (d *Daemon) settle(id string, srv manifest.ServerConfig, old, st *serverState) (used bool) {
	open := st != nil
	d.reloadMu.Lock()
	defer d.reloadMu.Unlock()
	_ = d.changeState(func() error {
		if old.ctx.Err() != nil || d.credentialStamp(id, srv) != 0 {
			return nil // somebody paused, changed or removed the server meanwhile, or signed in
		}
		d.proxy.open.set(openPath(d.opts.StateDir), id, openAnswer{Address: oauth.BindingKey(id, srv.URL), Open: open})
		now := authView{status: "sign_in_required"} // as serverAuthState says it from now on
		if open {
			now = authView{ok: true, status: "none"}
		}
		if now == d.auth[id] {
			return nil
		}
		d.auth = maps.Clone(d.auth)
		d.auth[id] = now
		if !open {
			st = d.newStateLocked(srv)
		}
		d.replaceLocked(id, st)
		used = open
		return nil
	})
	return used
}
