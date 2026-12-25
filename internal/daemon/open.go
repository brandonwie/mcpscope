package daemon

import (
	"context"
	"errors"
	"maps"
	"path/filepath"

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

// askNewLocked asks every server once that nobody knows. The ones that do not answer are asked again
// like every server that failed, see retry.go. It needs d.mu.
func (d *Daemon) askNewLocked() {
	for id, st := range d.states {
		if st.asked || d.kills[id] {
			continue
		}
		srv := st.srv
		if _, unknown := d.withoutSignIn(id, srv); !unknown {
			continue
		}
		st.asked = true
		ctx, done := st.connects(d.root) // at once, so whoever changed the settings can wait for the answer
		go func() {
			defer done()
			ctx, cancel := context.WithTimeout(ctx, d.checkTime())
			defer cancel()
			_ = d.ask(ctx, id, srv, st)
		}()
	}
}

// question marks the context of the requests of ask. They go out without a sign-in, also when the
// vault has one by then.
type question struct{}

// ask connects to server id without a sign-in and reads its tools. The connection has a state of its
// own, so nobody sees the errors of a server that nobody could use so far. Only when the server is
// open, this state takes the place of old.
func (d *Daemon) ask(ctx context.Context, id string, srv manifest.ServerConfig, old *serverState) error {
	d.mu.Lock()
	st := d.newStateLocked(srv)
	d.mu.Unlock()
	tools, err := d.readServer(context.WithValue(ctx, question{}, true), id, srv, st)
	refused := errors.Is(err, oauth.ErrAuthRequired)
	switch {
	case tools != nil && !refused:
		if d.settle(id, srv, old, st) {
			st.initMu.Lock()
			defer st.initMu.Unlock()
			d.listen(id, srv, st)
			return err
		}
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
	if open || d.credentialStamp(id, srv) != 0 {
		return open
	}
	d.forgetAnswer(id)
	_ = d.warmUpstreamTools(ctx, id)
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
