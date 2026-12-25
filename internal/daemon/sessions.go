package daemon

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type scope struct{ repo, server string }

const sessionIdle = 24 * time.Hour

// mostContinued is how many sessions of earlier processes go on here. All agents of a computer have far
// fewer, and without a limit made-up names could fill the memory.
const mostContinued = 10_000

type session struct {
	scope
	protocolVersion       string
	lastChange            uint64
	untold                bool // it is from an earlier process, and its agent did not hear yet that tools can have changed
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

	mark      string          // the start of each name that this process gives. One that it does not know has ended
	continued map[string]bool // the names from earlier processes that went on here, each one only once
	closed    map[scope]bool  // what closeScope got. It also ends the sessions there that come only later
}

func newSessionHub() *sessionHub {
	h := &sessionHub{
		sessions: make(map[string]*session), streams: make(map[*subscription]struct{}),
		mark: randomHex(4), continued: make(map[string]bool), closed: make(map[scope]bool),
	}
	// An agent says which change it heard last, also when an earlier process told it. So each process
	// begins with a higher number than the one before.
	h.seq.Store(uint64(time.Now().UnixMicro()))
	return h
}

func randomHex(bytes int) string {
	b := make([]byte, bytes)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// sessionName makes the name of a session. Its end depends on the address, so the next process can tell
// whether the session is for that address.
func sessionName(start string, key scope) string {
	sum := sha256.Sum256([]byte(start + key.repo + "\x00" + key.server))
	return start + hex.EncodeToString(sum[:4])
}

func (h *sessionHub) create(key scope, proto string) string {
	id := sessionName(h.mark+randomHex(12), key)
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
	h.closed[key] = true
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

// goesOnLocked reports whether id is a session of an earlier process that nobody ended here. Agents keep
// their sessions over a restart. With a 404 for them, Antigravity has no tools until its turn ends, and
// OpenCode never hears of a switch again.
func (h *sessionHub) goesOnLocked(id string, key scope) bool {
	const start = 32 // digits. A name of 0.3 has no more, so nobody knows for which address it is.
	if len(id) < start || strings.Trim(id, "0123456789abcdef") != "" || strings.HasPrefix(id, h.mark) {
		return false
	}
	return (len(id) == start || id == sessionName(id[:start], key)) &&
		!h.continued[id] && len(h.continued) < mostContinued && !h.closed[key]
}

func (h *sessionHub) use(id string, key scope, remove bool) (*session, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	s := h.sessions[id]
	if s == nil && h.goesOnLocked(id, key) {
		s = &session{scope: key, lastChange: h.seq.Add(1), lastActive: now, done: make(chan struct{}), untold: true}
		h.sessions[id], h.continued[id] = s, true
	}
	if s == nil || s.scope != key {
		return nil, false
	}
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
	if last, err := strconv.ParseUint(r.Header.Get("Last-Event-ID"), 10, 64); s != nil && (s.untold || err == nil && s.lastChange > last) {
		s.untold = false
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
