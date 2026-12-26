package oauth

import (
	"context"
	"maps"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"
)

// This file has the life of a sign-in, from its first request to the last page in the browser. That can take minutes, and
// somebody can end it at any moment: with a sign-out, with a newer one, or because the server is another one now.

// Ended says why a sign-in is over before its person was done.
type Ended string

func (e Ended) Error() string { return "MCPScope ended this sign-in, because " + string(e) }

const (
	serverChanged Ended = "somebody paused, changed or removed the server. Sign in again if you still want to"
	signedOut     Ended = "somebody signed out of the server. Sign in again if you still want to"
	newerLogin    Ended = "a newer one to the same server began. Finish that one"
	tooLate       Ended = "it took more than five minutes. Sign in again"
	serviceEnded  Ended = "the service stopped. Sign in again when it runs"
)

// lastAnswer is how long the browser has to load the page that says what came of a sign-in.
const lastAnswer = 2 * time.Second

type pendingLogin struct {
	ctx    context.Context // ends with the sign-in, and its cause says why
	cancel context.CancelCauseFunc
	wanted func() bool // see LoginOptions
	pages  http.Server

	mu        sync.Mutex // comes after the lock of the key store, and the one of a newer sign-in before the one of an older
	listeners []net.Listener
}

// step runs whatever stays or can be seen: to take a port, to open the browser, to save the tokens. When the sign-in is over,
// it does nothing. Whoever ends the sign-in waits for the step that runs, so nothing comes afterwards.
func (l *pendingLogin) step(run func() error) error {
	if l.wanted != nil && !l.wanted() {
		l.end(serverChanged)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ctx.Err() != nil {
		return context.Cause(l.ctx)
	}
	return run()
}

// end ends the sign-in, whatever it is doing. The first reason counts.
func (l *pendingLogin) end(why error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, ln := range l.listeners {
		_ = ln.Close() // The next sign-in can need the same port at once.
	}
	l.cancel(why)
}

// begin makes a sign-in known before its first request, so that everybody can end it from then on. It also returns the
// older ones to the same server.
func (m *Manager) begin(serverID string, wanted func() bool) (login *pendingLogin, older []*pendingLogin, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, nil, serviceEnded
	}
	login = &pendingLogin{wanted: wanted}
	login.ctx, login.cancel = context.WithCancelCause(context.Background())
	older = m.activeLogins[serverID]
	m.activeLogins[serverID] = append(slices.Clip(older), login) // a copy, because others read the old list without the lock
	m.pages.Add(1)
	go func() {
		defer m.pages.Done()
		<-login.ctx.Done()
		m.forget(serverID, login)
		ctx, done := context.WithTimeout(context.Background(), lastAnswer)
		defer done()
		if login.pages.Shutdown(ctx) != nil {
			_ = login.pages.Close()
		}
	}()
	return login, older, nil
}

func (m *Manager) forget(serverID string, login *pendingLogin) {
	m.mu.Lock()
	defer m.mu.Unlock()
	left := slices.DeleteFunc(slices.Clone(m.activeLogins[serverID]), func(l *pendingLogin) bool { return l == login })
	if m.activeLogins[serverID] = left; len(left) == 0 {
		delete(m.activeLogins, serverID)
	}
}

// CancelLogin ends the sign-ins to a server that is not the one any more to which they began.
func (m *Manager) CancelLogin(serverID string) { m.endLogins(serverID, serverChanged) }

func (m *Manager) endLogins(serverID string, why error) {
	m.mu.Lock()
	logins := m.activeLogins[serverID]
	m.mu.Unlock()
	for _, login := range logins {
		login.end(why)
	}
}

// Close is for the end of the service. It ends all sign-ins, lets no other one begin, and waits until each browser has its
// last page.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	servers := slices.Collect(maps.Keys(m.activeLogins))
	m.mu.Unlock()
	for _, id := range servers {
		m.endLogins(id, serviceEnded)
	}
	m.pages.Wait()
}
