package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/term"
)

// fakeStream is a service with an event stream that the test writes.
type fakeStream struct {
	send chan string // an event, or "close" to end the stream

	mu     sync.Mutex
	recent []broker.ActivityEvent
}

func (f *fakeStream) remember(recent ...broker.ActivityEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recent = recent
}

const helloEvent = `{"type":"hello","time":"2026-01-02T03:04:05.000006Z","revision":7,"instance_id":"i-1","version":"0.4.0","commit":"0123456789ab"}`

func (f *fakeStream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/v1/events" {
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"activities": f.recent}})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	write := func(event string) {
		_, _ = fmt.Fprintf(w, "data: %s\n\n: ping\n\n", event)
		w.(http.Flusher).Flush()
	}
	write(helloEvent)
	for {
		select {
		case <-r.Context().Done():
			return
		case event := <-f.send:
			if event == "close" {
				return
			}
			write(event)
		}
	}
}

// lineReader reads the output of a running command, one line at a time.
type lineReader struct{ lines chan string }

func readLines(r io.Reader) *lineReader {
	l := &lineReader{lines: make(chan string, 100)}
	go func() {
		defer close(l.lines)
		for scan := bufio.NewScanner(r); scan.Scan(); {
			l.lines <- scan.Text()
		}
	}()
	return l
}

func (l *lineReader) next(t *testing.T) string {
	t.Helper()
	select {
	case line, ok := <-l.lines:
		if !ok {
			t.Fatal("the command ended")
		}
		return line
	case <-time.After(10 * time.Second):
		t.Fatal("no line came")
	}
	return ""
}

func (l *lineReader) nextEvent(t *testing.T) map[string]any {
	t.Helper()
	return decode[map[string]any](t, l.next(t))
}

func TestEventsPrintsTheStream(t *testing.T) {
	home := testHome(t)
	service := &fakeStream{send: make(chan string)}
	stop := fakeService(t, home, service.ServeHTTP)
	_, _, stdout := launchWithPipes(t, "events", "--json")
	out := readLines(stdout)

	// Each line comes while the stream stays open, so nothing waits in a buffer.
	change := `{"type":"change","time":"2026-01-02T03:04:06Z","revision":8,"topics":["auth","servers"]}`
	request := `{"type":"activity","time":"2026-01-02T03:04:07Z","activity":{"timestamp":"2026-01-02T03:04:07Z","server":"notion","method":"tools/call","tool":"search","cache_status":"HIT","status_code":200,"latency_ms":3}}`
	if got := out.nextEvent(t); !reflect.DeepEqual(got, decode[map[string]any](t, helloEvent)) {
		t.Errorf("hello: %v", got)
	}
	for _, event := range []string{change, request} {
		service.send <- event
		if got := out.nextEvent(t); !reflect.DeepEqual(got, decode[map[string]any](t, event)) {
			t.Errorf("sent %s, printed %v", event, got)
		}
	}

	// The service goes away for longer than one try, and comes back.
	stop()
	offline := out.nextEvent(t)
	at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(offline["time"]))
	if offline["type"] != "offline" || offline["error"] == "" || err != nil || time.Since(at) > time.Minute || len(offline) != 3 {
		t.Errorf("offline: %v", offline)
	}
	time.Sleep(400 * time.Millisecond)
	fakeService(t, home, service.ServeHTTP)
	if got := out.nextEvent(t); got["type"] != "hello" {
		t.Errorf("after the outage: %v", got)
	}
}

func TestEventsEndsNormally(t *testing.T) {
	home := testHome(t)
	service := &fakeStream{send: make(chan string)}
	fakeService(t, home, service.ServeHTTP)
	for _, tc := range []struct {
		name string
		args []string
		end  func(r *runningCommand, stdin, stdout *os.File)
	}{
		{"SIGINT", nil, func(r *runningCommand, _, _ *os.File) { _ = r.cmd.Process.Signal(syscall.SIGINT) }},
		{"SIGTERM", nil, func(r *runningCommand, _, _ *os.File) { _ = r.cmd.Process.Signal(syscall.SIGTERM) }},
		{"closed input", []string{"--exit-on-stdin-close"}, func(_ *runningCommand, stdin, _ *os.File) { stdin.Close() }},
		{"closed output", nil, func(_ *runningCommand, stdin, stdout *os.File) {
			stdin.Close()  // without the flag, this must not end it
			stdout.Close() // nothing comes that the command could write, so a failed write cannot end it
		}},
	} {
		r, stdin, stdout := launchWithPipes(t, append([]string{"events", "--json"}, tc.args...)...)
		if _, err := stdout.Read(make([]byte, 1000)); err != nil { // it runs, and it is connected
			t.Fatal(err)
		}
		tc.end(r, stdin, stdout)
		if code := r.exitCode(t); code != 0 || r.stderr.Len() > 0 {
			t.Errorf("%s: exit %d, stderr %q", tc.name, code, r.stderr.String())
		}
	}
}

func TestEventsEndsWhileItsReaderHangs(t *testing.T) {
	home := testHome(t)
	service := &fakeStream{send: make(chan string)}
	fakeService(t, home, service.ServeHTTP)
	r, _, _ := launchWithPipes(t, "events", "--json")
	big := fmt.Sprintf(`{"type":"offline","error":%q}`, strings.Repeat("x", 10_000))
	for full := false; !full; {
		select {
		case service.send <- big:
		case <-time.After(500 * time.Millisecond):
			full = true // nobody reads, so every buffer is full and the command waits in a write
		}
	}
	_ = r.cmd.Process.Signal(syscall.SIGTERM)
	if code := r.exitCode(t); code != 0 {
		t.Errorf("exit %d", code)
	}
}

func TestFollowEventsWaitsLongerEachTime(t *testing.T) {
	testHome(t)
	oldWatch, oldWait := watchEvents, wait
	defer func() { watchEvents, wait = oldWatch, oldWait }()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	refused := &net.OpError{Op: "dial", Net: "unix", Err: syscall.ECONNREFUSED}
	try := 0
	watchEvents = func(_ context.Context, _ string, emit func(broker.Event)) error {
		switch try++; {
		case try <= 7 || try == 9:
			return refused
		case try == 8:
			emit(broker.Event{Type: "hello"})
			emit(broker.Event{Type: "change"})
			return fmt.Errorf("event stream ended: %w", io.EOF)
		}
		stop()
		return ctx.Err()
	}
	var pauses []time.Duration
	wait = func(_ context.Context, d time.Duration) { pauses = append(pauses, d) }
	var got []string
	followEvents(ctx, "", func(ev broker.Event) { got = append(got, ev.Type) }, func(reason, fix string) { got = append(got, reason+fix) })

	want := []string{"the MCPScope service is not running. Start it with: mcpscope service install", "hello", "change", "the service closed the connection"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	const ms = time.Millisecond
	if want := []time.Duration{250 * ms, 500 * ms, 1000 * ms, 2000 * ms, 4000 * ms, 5000 * ms, 5000 * ms, 250 * ms, 500 * ms}; !slices.Equal(pauses, want) {
		t.Errorf("waited %v, want %v", pauses, want)
	}
}

func TestStreamEnd(t *testing.T) {
	testHome(t)
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&net.OpError{Op: "dial", Err: syscall.ENOENT}, "the MCPScope service is not running. Start it with: mcpscope service install"},
		{fmt.Errorf("read event stream: %w", io.ErrUnexpectedEOF), "the service closed the connection"}, // it was killed
		{fmt.Errorf("dial: %w", context.DeadlineExceeded), "the MCPScope service does not answer. Quit the MCPScope app or the terminal that runs it, then start it again"},
		{errors.New("the service is too old"), "the service is too old. Quit the MCPScope app or the terminal that runs it, then start it again"},
	} {
		if reason, fix := streamEnd(tc.err); reason+fix != tc.want {
			t.Errorf("%v: got %q, want %q", tc.err, reason+fix, tc.want)
		}
	}
	installServiceFile(t)
	if reason, fix := streamEnd(context.DeadlineExceeded); reason+fix != "the MCPScope service does not answer. Restart it with: mcpscope service restart" {
		t.Errorf("an installed service: got %q", reason+fix)
	}
}

func TestEventsForPeople(t *testing.T) {
	m := readManifest(t, saveFixture(t, testHome(t)))
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	for _, tc := range []struct {
		ev   broker.Event
		want string
	}{
		{broker.Event{Type: "hello", Version: "0.4.0", Commit: "0123456789ab"}, "03:04:05  connected  service 0.4.0 (0123456789ab)\n"},
		{broker.Event{Type: "change", Topics: []string{"auth", "config", "servers"}}, "03:04:05  changed    sign-in, settings, servers\n"},
		{broker.Event{Type: "activity", Activity: &broker.ActivityEvent{Timestamp: at, Repo: "web-app", Server: "linear-team", Method: "tools/call", Tool: "search", CacheStatus: "HIT", LatencyMS: 3}}, "03:04:05  request    web-app  linear  tools/call search  cached  3 ms\n"},
	} {
		var out strings.Builder
		tc.ev.Time = at
		printEvent(&term.Printer{W: &out}, m, tc.ev)
		if out.String() != tc.want {
			t.Errorf("got %q, want %q", out.String(), tc.want)
		}
	}
}

// The service says hello and then never sends its list. New requests have to come anyway.
func TestActivityFollowWithoutTheList(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	service := &fakeStream{send: make(chan string)}
	fakeService(t, home, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/events" {
			<-r.Context().Done()
			return
		}
		service.ServeHTTP(w, r)
	})
	t.Setenv("MCPSCOPE_TEST_SERVICE_TIMEOUT", "100ms")
	_, _, stdout := launchWithPipes(t, "activity", "--follow")
	out := readLines(stdout)
	service.send <- `{"type":"activity","time":"2026-01-02T03:04:05Z","activity":{"timestamp":"2026-01-02T03:04:05Z","server":"notion","method":"tools/call","tool":"one","status_code":200}}`
	if line := out.next(t); !strings.Contains(line, "tools/call one") {
		t.Error(line)
	}
}

func TestActivityFollow(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	service := &fakeStream{send: make(chan string)}
	fakeService(t, home, service.ServeHTTP)
	request := func(second int, server, tool string) broker.ActivityEvent {
		return broker.ActivityEvent{Timestamp: time.Date(2026, 1, 2, 3, 4, second, 0, time.UTC), Server: server, Method: "tools/call", Tool: tool, StatusCode: 200, LatencyMS: 12}
	}
	happen := func(a broker.ActivityEvent) {
		data, err := json.Marshal(broker.Event{Type: "activity", Time: a.Timestamp, Activity: &a})
		if err != nil {
			t.Fatal(err)
		}
		service.send <- string(data)
	}
	first, second, third, fourth := request(1, "notion", "one"), request(2, "linear-team", "two"), request(3, "notion", "three"), request(4, "notion", "four")
	service.remember(first, second)

	r, _, stdout := launchWithPipes(t, "activity", "--follow")
	out := readLines(stdout)
	expect := func(server, tool string) {
		t.Helper()
		if line := out.next(t); !strings.Contains(line, "  "+server+" ") || !strings.Contains(line, "tools/call "+tool) {
			t.Fatalf("got %q, want %s on %s", line, tool, server)
		}
	}
	expect("notion", "one")
	expect("linear", "two") // the name from the manifest, not the ID of the service
	happen(second)          // it came while the command read the list, so it is in both
	happen(third)
	expect("notion", "three")

	// A new connection to the same service brings the whole list again.
	service.remember(first, second, third)
	service.send <- "close"
	happen(fourth)
	expect("notion", "four")
	_ = r.cmd.Process.Signal(syscall.SIGINT)
	if code := r.exitCode(t); code != 0 || !strings.Contains(r.stderr.String(), "the service is back") {
		t.Errorf("exit %d, stderr %q", code, r.stderr.String())
	}

	_, _, stdout = launchWithPipes(t, "activity", "--follow", "--json")
	if got := decode[broker.ActivityEvent](t, readLines(stdout).next(t)); got != first {
		t.Errorf("--json printed %+v, want %+v", got, first)
	}
}

func TestActivityNamesTheRepositoryAndTheDay(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	now := time.Now()
	old := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	service := &fakeStream{}
	service.remember(
		broker.ActivityEvent{Timestamp: old, Repo: "web-app", Server: "linear-team", Method: "tools/call", Tool: "one", LatencyMS: 3},
		broker.ActivityEvent{Timestamp: now, Server: "notion", Method: "tools/call", Tool: "two\x1b[2J\nthree", Error: "bad\x1b]0;x\x07", LatencyMS: 4},
	)
	fakeService(t, home, service.ServeHTTP)
	out, err := captureRun(t, "activity")
	want := "2026-01-02 03:04:05  web-app  linear  tools/call one            -  3 ms\n" +
		now.Format(time.TimeOnly) + "             -        notion  tools/call two␛[2J␊three  -  4 ms  bad\n"
	if err != nil || out != want {
		t.Errorf("%v\ngot:\n%q\nwant:\n%q", err, out, want)
	}
}

// Red is for what failed. What MCPScope refuses because somebody chose it is yellow.
func TestActivityNamesTheCause(t *testing.T) {
	p := &term.Printer{Colour: true}
	for _, tc := range []struct {
		event broker.ActivityEvent
		want  string
	}{
		{broker.ActivityEvent{StatusCode: 200}, ""},
		{broker.ActivityEvent{StatusCode: 503, Blocked: "paused", Reason: "Linear is paused.", Error: "server is paused"}, p.Yellow("Linear is paused.")},
		{broker.ActivityEvent{StatusCode: 502, Reason: "Linear cannot be reached.", Error: "dial tcp: no such host"}, p.Red("Linear cannot be reached.")},
		{broker.ActivityEvent{StatusCode: 502, Error: `Post "https://mcp.linear.example/mcp?key=k-1234": EOF`}, p.Red("EOF")},
		{broker.ActivityEvent{StatusCode: 404}, p.Red("HTTP 404")},
	} {
		if got := problem(p, tc.event); got != tc.want {
			t.Errorf("%+v: got %q, want %q", tc.event, got, tc.want)
		}
	}
}
