package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

type scope struct{ repo, server string }

const sessionIdle = 24 * time.Hour

type session struct {
	scope
	protocolVersion       string
	lastChange            uint64
	createdAt, lastActive time.Time
	done                  chan struct{}
	lists                 agentLists
}

type subscription struct {
	scope
	changed chan uint64
	done    chan struct{}
}

type sessionHub struct {
	mu        sync.Mutex
	sessions  map[string]*session
	streams   map[*subscription]struct{}
	seq       atomic.Uint64
	nextSweep time.Time
}

func newSessionHub() *sessionHub {
	return &sessionHub{sessions: make(map[string]*session), streams: make(map[*subscription]struct{})}
}

func (h *sessionHub) create(key scope, proto string) string {
	var b [16]byte
	rand.Read(b[:])
	id := hex.EncodeToString(b[:])
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	if !now.Before(h.nextSweep) {
		for sid, s := range h.sessions {
			if now.Sub(s.lastActive) > sessionIdle {
				h.removeLocked(sid)
			}
		}
		h.nextSweep = now.Add(time.Hour)
	}
	h.sessions[id] = &session{scope: key, protocolVersion: proto, createdAt: now, lastActive: now, done: make(chan struct{})}
	return id
}

func (h *sessionHub) removeLocked(id string) {
	close(h.sessions[id].done)
	delete(h.sessions, id)
}

func (h *sessionHub) closeScope(key scope) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sid, s := range h.sessions {
		if s.scope.server == key.server && (key.repo == "" || s.scope.repo == key.repo) {
			h.removeLocked(sid)
		}
	}
	for sub := range h.streams {
		if sub.scope.server == key.server && (key.repo == "" || sub.scope.repo == key.repo) {
			close(sub.done)
			delete(h.streams, sub)
		}
	}
}

func (h *sessionHub) use(id string, key scope, remove bool) (*session, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[id]
	if s == nil || s.scope != key {
		return nil, false
	}
	now := time.Now()
	if now.Sub(s.lastActive) > sessionIdle {
		h.removeLocked(id)
		return nil, false
	}
	s.lastActive = now
	if remove {
		h.removeLocked(id)
	}
	return s, true
}

// Empty repo targets all downstream connections for a server, including stateless GETs.
func (h *sessionHub) broadcast(key scope) {
	h.mu.Lock()
	defer h.mu.Unlock()
	seq := h.seq.Add(1)
	matches := func(target scope) bool {
		return target.server == key.server && (key.repo == "" || target.repo == key.repo)
	}
	for _, s := range h.sessions {
		if matches(s.scope) {
			s.lastChange = seq
		}
	}
	for sub := range h.streams {
		if !matches(sub.scope) {
			continue
		}
		// Only the most recent invalidation matters. All producers hold h.mu.
		select {
		case <-sub.changed:
		default:
		}
		sub.changed <- seq
	}
}

func (h *sessionHub) serve(root context.Context, w http.ResponseWriter, r *http.Request, key scope, s *session) {
	sub := &subscription{scope: key, changed: make(chan uint64, 1), done: make(chan struct{})}
	h.mu.Lock()
	h.streams[sub] = struct{}{}
	if last, err := strconv.ParseUint(r.Header.Get("Last-Event-ID"), 10, 64); err == nil && s != nil && s.lastChange > last {
		sub.changed <- s.lastChange
	}
	h.mu.Unlock()
	defer func() { h.mu.Lock(); delete(h.streams, sub); h.mu.Unlock() }()
	var done <-chan struct{}
	if s != nil {
		done = s.done
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	rc := http.NewResponseController(w)
	send := func(msg string) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_, err := fmt.Fprint(w, msg)
		return err == nil && rc.Flush() == nil
	}
	if !send(": connected\n\n") {
		return
	}
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-root.Done():
			return
		case <-done:
			return
		case <-sub.done:
			return
		case <-tick.C:
			if s != nil {
				if _, ok := h.use(r.Header.Get("Mcp-Session-Id"), key, false); !ok {
					return
				}
			}
			if !send(": ping\n\n") {
				return
			}
		case seq := <-sub.changed:
			if !send(fmt.Sprintf("id: %d\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\n\n", seq)) {
				return
			}
		}
	}
}
