package daemon

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brandonwie/mcpscope/internal/stdio"
)

type scope struct{ repo, server string }

const sessionIdle = 24 * time.Hour

// mostContinued is how many sessions of earlier processes go on here. All agents of a computer have far
// fewer, and without a limit made-up names could fill the memory.
const mostContinued = 10_000

// mostStreams is how many streams an agent has that serves the chats of all folders with one program, as OpenCode does
// in T3 Code. Its program waits for 256 answers at the same time at most, a stream is an answer that does not end, and
// each folder has one for each server. Without a free place no chat gets an answer any more, from any server. So an
// agent that is over the limit gets a short stream again and again, and hears there what changed.
const (
	mostStreams = 100
	streamPause = 5 * time.Second
)

func oneForAll(r *http.Request) bool { return strings.HasPrefix(r.UserAgent(), "opencode/") }

type session struct {
	scope
	protocolVersion       string
	lastChange            uint64
	untold                bool // tools changed, or can have changed before this process, and its agent did not hear that yet
	createdAt, lastActive time.Time
	asked                 time.Time // its last request, apart from streams
	done                  chan struct{}
	lists                 agentLists
	calls                 stdio.Calls
}

type subscription struct {
	scope
	session *session // or nil
	number  uint64   // a newer stream has a higher one
	counts  bool     // see mostStreams
	short   bool     // its agent has to come back later
	changed chan uint64
	done    chan struct{}
}

type sessionHub struct {
	mu        sync.Mutex
	sessions  map[string]*session
	streams   map[*subscription]struct{}
	most      int    // see mostStreams
	opened    uint64 // how many streams there were
	seq       atomic.Uint64
	nextSweep time.Time

	mark      string          // the start of each name that this process gives. One that it does not know has ended
	continued map[string]bool // the names from earlier processes that went on here, each one only once
	closed    map[scope]bool  // what closeScope got. It also ends the sessions there that come only later
}

func newSessionHub() *sessionHub {
	h := &sessionHub{
		sessions: make(map[string]*session), streams: make(map[*subscription]struct{}), most: mostStreams,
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
	h.sessions[id] = &session{scope: key, protocolVersion: proto, createdAt: now, lastActive: now, asked: now, done: make(chan struct{})}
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
			h.endLocked(sub)
		}
	}
}

func (h *sessionHub) endLocked(sub *subscription) {
	close(sub.done)
	delete(h.streams, sub)
}

// roomLocked reports whether session s gets a stream that lasts. The one that rested longest makes room for it.
func (h *sessionHub) roomLocked(s *session) bool {
	var rested *subscription
	count := 0
	for sub := range h.streams {
		if !sub.counts {
			continue
		}
		if count++; rested == nil || sub.session.asked.Before(rested.session.asked) {
			rested = sub
		}
	}
	if count < h.most {
		return true
	}
	if !rested.session.asked.Before(s.asked) {
		return false
	}
	rested.short = true
	h.endLocked(rested)
	return true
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

// use finds a session for a request with that HTTP method, or for its stream that goes on with "".
func (h *sessionHub) use(id string, key scope, method string) (*session, bool) {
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
	switch method {
	case http.MethodPost:
		s.asked = now
	case http.MethodDelete:
		h.removeLocked(id)
	}
	return s, true
}

// begin returns the context of request id. It ends with the connection, and also when the agent cancels the request:
// most agents keep the connection open then.
func (h *sessionHub) begin(r *http.Request, id json.RawMessage) (ctx context.Context, done func()) {
	h.mu.Lock()
	s := h.sessions[r.Header.Get("Mcp-Session-Id")]
	h.mu.Unlock()
	if s == nil { // nobody can tell whose request a notification means
		return r.Context(), func() {}
	}
	return s.calls.Begin(r.Context(), id)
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
			s.lastChange, s.untold = seq, true
		}
	}
	for sub := range h.streams {
		if !matches(sub.scope) {
			continue
		}
		if sub.session != nil {
			if sub != h.newestLocked(sub.session) {
				continue
			}
			sub.session.untold = false
		}
		// Only the most recent invalidation matters. All producers hold h.mu.
		sub.next()
		sub.changed <- seq
	}
}

// newestLocked returns the stream on which session s hears of a change, or nil. An agent gets each message on one
// stream only. When it has two, the older one is most often a connection that it left.
func (h *sessionHub) newestLocked(s *session) (newest *subscription) {
	for sub := range h.streams {
		if sub.session == s && (newest == nil || sub.number > newest.number) {
			newest = sub
		}
	}
	return newest
}

// next takes the change that the stream did not send yet, or 0.
func (sub *subscription) next() uint64 {
	select {
	case seq := <-sub.changed:
		return seq
	default:
		return 0
	}
}

// leave ends a stream. A change that its agent did not hear there comes on an older stream, or on the next one.
func (h *sessionHub) leave(sub *subscription, lost uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.streams, sub)
	lost = max(lost, sub.next())
	if lost == 0 || sub.session == nil {
		return
	}
	if other := h.newestLocked(sub.session); other != nil {
		other.changed <- max(lost, other.next())
	} else {
		sub.session.untold = true
	}
}

func (h *sessionHub) serve(root context.Context, w http.ResponseWriter, r *http.Request, key scope, s *session) {
	sub := &subscription{scope: key, session: s, counts: s != nil && oneForAll(r), changed: make(chan uint64, 1), done: make(chan struct{})}
	h.mu.Lock()
	h.opened++
	sub.number = h.opened
	short := sub.counts && !h.roomLocked(s)
	if !short {
		h.streams[sub] = struct{}{}
	}
	if last, err := strconv.ParseUint(r.Header.Get("Last-Event-ID"), 10, 64); s != nil && (s.untold || err == nil && s.lastChange > last) {
		s.untold = false
		sub.changed <- s.lastChange
	}
	h.mu.Unlock()
	var lost uint64
	defer func() { h.leave(sub, lost) }()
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
	news := func(seq uint64) bool {
		if !send(fmt.Sprintf("id: %d\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\n\n", seq)) {
			lost = seq
		}
		return lost == 0
	}
	comeBack := func() {
		if seq := sub.next(); seq != 0 {
			news(seq)
		}
		send(fmt.Sprintf("retry: %d\n\n", streamPause.Milliseconds()))
	}
	if !send(": connected\n\n") {
		return
	}
	if short {
		comeBack()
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
			if sub.short {
				comeBack()
			}
			return
		case <-tick.C:
			if s != nil {
				if _, ok := h.use(r.Header.Get("Mcp-Session-Id"), key, ""); !ok {
					return
				}
			}
			if !send(": ping\n\n") {
				return
			}
		case seq := <-sub.changed:
			if !news(seq) {
				return
			}
		}
	}
}
