package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/version"
)

// topics says what a change touched. Several topics combine with |.
type topics uint8

const (
	topicAuth topics = 1 << iota
	topicBackups
	topicCache
	topicConfig
	topicServers
)

// The order of the bits is the alphabetical order of their names.
var topicNames = []string{"auth", "backups", "cache", "config", "servers"}

func (t topics) names() []string {
	var names []string
	for i, name := range topicNames {
		if t&(1<<i) != 0 {
			names = append(names, name)
		}
	}
	return names
}

const (
	eventPing = 15 * time.Second
	// maxPendingActivity limits the memory of a reader that fell behind.
	maxPendingActivity = 256
)

// eventHub numbers the changes of this daemon and hands them to every open stream. A
// writer only leaves a note for each reader. It never waits for one.
type eventHub struct {
	ping time.Duration

	mu        sync.Mutex // the last lock, see changes.go
	revision  uint64
	changedAt time.Time
	readers   map[*eventReader]struct{}
}

// eventReader is what one stream still has to send. Changes merge into one set of topics.
type eventReader struct {
	wake     chan struct{}
	topics   topics
	activity []ActivityEvent
}

func newEventHub() *eventHub {
	return &eventHub{ping: eventPing, revision: 1, readers: make(map[*eventReader]struct{})}
}

// publish counts one change. Nobody may be able to read the old state any more.
func (h *eventHub) publish(t topics) {
	if t == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.revision++
	h.changedAt = time.Now().UTC()
	for r := range h.readers {
		r.topics |= t
		r.notify()
	}
}

func (h *eventHub) publishActivity(ev ActivityEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for r := range h.readers {
		r.activity = append(r.activity, ev)
		if len(r.activity) > maxPendingActivity {
			r.activity = r.activity[1:]
		}
		r.notify()
	}
}

func (r *eventReader) notify() {
	select {
	case r.wake <- struct{}{}:
	default: // The reader is awake already and will see the note.
	}
}

func (h *eventHub) current() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.revision
}

// open adds a reader. It gets every change after the revision that open returns.
func (h *eventHub) open() (*eventReader, uint64) {
	r := &eventReader{wake: make(chan struct{}, 1)}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.readers[r] = struct{}{}
	return r, h.revision
}

func (h *eventHub) close(r *eventReader) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.readers, r)
}

// next takes one pending event of r. State goes before activity, because a reader that
// fell behind needs the state first.
func (h *eventHub) next(r *eventReader) (broker.Event, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.topics != 0 {
		ev := broker.Event{Type: "change", Time: h.changedAt, Revision: h.revision, Topics: r.topics.names()}
		r.topics = 0
		return ev, true
	}
	if len(r.activity) > 0 {
		act := r.activity[0]
		r.activity = r.activity[1:]
		return broker.Event{Type: "activity", Time: act.Timestamp, Activity: &act}, true
	}
	return broker.Event{}, false
}

// streams guards the routes that answer until the reader leaves or the daemon stops.
func (d *Daemon) streams(serve http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet { // HEAD matches a route of GET, but it would wait for the end.
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// The socket accepts connections until the end. A stream would say hello, as if the
		// service were back, and end at once.
		if d.root.Err() != nil {
			http.Error(w, "the service is stopping", http.StatusServiceUnavailable)
			return
		}
		serve(w, r)
	}
}

// handleEvents serves one stream until the reader leaves or the daemon stops.
func (d *Daemon) handleEvents(w http.ResponseWriter, r *http.Request) {
	reader, revision := d.events.open()
	defer d.events.close(reader)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	rc := http.NewResponseController(w)
	// A reader that stops reading blocks this goroutine in a write. That harms nobody while
	// the daemon runs, but it must not hold up a shutdown.
	stop := context.AfterFunc(d.root, func() { _ = rc.SetWriteDeadline(time.Now().Add(time.Second)) })
	defer stop()
	send := func(text string) bool {
		_, err := io.WriteString(w, text+"\n\n")
		return err == nil && rc.Flush() == nil
	}
	sendEvent := func(ev broker.Event) bool {
		data, err := json.Marshal(ev)
		return err == nil && send("data: "+string(data))
	}
	if !sendEvent(broker.Event{
		Type: "hello", Time: time.Now().UTC(), Revision: revision,
		InstanceID: d.instanceID, Version: version.Version, Commit: version.Commit(),
	}) {
		return
	}
	ping := time.NewTicker(d.events.ping)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-d.root.Done():
			return
		case <-ping.C:
			if !send(": ping") {
				return
			}
		case <-reader.wake:
			for d.root.Err() == nil {
				ev, ok := d.events.next(reader)
				if !ok {
					break
				}
				if !sendEvent(ev) {
					return
				}
			}
		}
	}
}
