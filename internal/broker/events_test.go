package broker

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// serveEvents answers GET /api/v1/events on a fresh Unix socket. The path is in /tmp,
// because macOS allows only 104 bytes for it.
func serveEvents(t *testing.T, events http.HandlerFunc) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "mcpscope-ev-")
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "e.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/events", events)
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = os.RemoveAll(dir)
	})
	return socket
}

const helloLine = `data: {"type":"hello","time":"2026-01-02T03:04:05Z","revision":7,"instance_id":"mcpscope-1","version":"0.4.0","commit":"abc"}` + "\n\n"

func TestWatchEventsReadsOneStreamToItsEnd(t *testing.T) {
	socket := serveEvents(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, ": ping\n\n"+helloLine+": ping\n\n"+
			"event: ignored\nid: 1\ndata:{\"type\":\"change\",\"revision\":8,\"topics\":[\"auth\",\"servers\"]}\r\n\r\n"+
			`data: {"type":"activity","activity":{"server":"notion","repo":"web-app","method":"tools/list"}}`+"\n\n")
	})
	var got []Event
	err := WatchEvents(context.Background(), socket, func(ev Event) { got = append(got, ev) })
	if !errors.Is(err, io.EOF) {
		t.Fatalf("a stream that ended must say so, got %v", err)
	}
	want := []Event{
		{Type: "hello", Time: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Revision: 7, InstanceID: "mcpscope-1", Version: "0.4.0", Commit: "abc"},
		{Type: "change", Revision: 8, Topics: []string{"auth", "servers"}},
		{Type: "activity", Activity: &ActivityEvent{Server: "notion", Repo: "web-app", Method: "tools/list"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestWatchEventsGivesUpOnAnEndlessLine(t *testing.T) {
	left := make(chan struct{})
	socket := serveEvents(t, func(w http.ResponseWriter, r *http.Request) {
		defer close(left)
		_, _ = io.WriteString(w, "data: ")
		chunk := strings.Repeat("x", 64<<10)
		for range 256 { // 16 MiB, so that a client without a limit fails too
			if _, err := io.WriteString(w, chunk); err != nil {
				return
			}
		}
	})
	err := WatchEvents(context.Background(), socket, func(Event) { t.Error("event from an endless line") })
	if !errors.Is(err, bufio.ErrTooLong) {
		t.Fatalf("expected a line limit, got %v", err)
	}
	select {
	case <-left:
	case <-time.After(5 * time.Second):
		t.Fatal("the connection stayed open")
	}
}

func TestWatchEventsSaysThatTheServiceIsTooOld(t *testing.T) {
	socket := serveEvents(t, http.NotFound)
	err := WatchEvents(context.Background(), socket, func(Event) {})
	if err == nil || !strings.Contains(err.Error(), "older") {
		t.Fatalf("expected a hint about an old service, got %v", err)
	}
}

// `mcpscope events` reconnects for as long as the app runs, so one lost descriptor or
// goroutine per stream would add up.
func TestWatchEventsLeavesNothingBehind(t *testing.T) {
	socket := serveEvents(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, helloLine)
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	})
	ended := serveEvents(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, helloLine) })
	broken := serveEvents(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "data: {\n\n") })
	openFiles := func() int {
		entries, err := os.ReadDir("/dev/fd")
		if err != nil {
			t.Skip(err)
		}
		return len(entries)
	}
	files, goroutines := openFiles(), runtime.NumGoroutine()
	for range 20 {
		ctx, cancel := context.WithCancel(context.Background())
		if err := WatchEvents(ctx, socket, func(Event) { cancel() }); err != context.Canceled {
			t.Fatalf("cancel: %v", err)
		}
		if err := WatchEvents(context.Background(), ended, func(Event) {}); !errors.Is(err, io.EOF) {
			t.Fatalf("end: %v", err)
		}
		if err := WatchEvents(context.Background(), broken, func(Event) {}); err == nil || errors.Is(err, io.EOF) {
			t.Fatalf("broken event: %v", err)
		}
		if err := WatchEvents(context.Background(), socket+".missing", func(Event) {}); err == nil {
			t.Fatal("connected to a missing socket")
		}
	}
	var report string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		f, g := openFiles(), runtime.NumGoroutine()
		if f <= files && g <= goroutines {
			return
		}
		report = fmt.Sprintf("files %d -> %d, goroutines %d -> %d", files, f, goroutines, g)
	}
	t.Fatal(report)
}
