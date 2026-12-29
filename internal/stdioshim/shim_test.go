package stdioshim

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/stdio"
)

func TestLiveShim(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "mcp-shim-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Chdir(dir)
	t.Setenv("SHIM_TEST_ENV", "inherited")
	socket := filepath.Join(dir, "daemon.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan bool, 4)
	events <- false
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/events/stdio" || r.URL.Query().Get("repo") != "r" || r.URL.Query().Get("server") != "s" {
			http.NotFound(w, r)
			return
		}
		for {
			select {
			case <-r.Context().Done():
				return
			case on := <-events:
				fmt.Fprintf(w, "data: {\"enabled\":%t,\"exposure\":\"native\"}\n\n", on)
				w.(http.Flusher).Flush()
			}
		}
	})}
	go server.Serve(ln)
	defer server.Close()
	// Fail if initialization was not replayed, or the shim changes the shell environment.
	const script = `
 test "$SHIM_TEST_ENV" = inherited || exit 1
 (trap '' TERM; exec sleep 45) &
 pid=$!
 echo "$$ $pid" > started
 read -r init
 case "$init" in *2025-11-25*test-client*) ;; *) exit 2;; esac
 echo '{"jsonrpc":"2.0","id":1,"result":{}}'
 read -r initialized
 case "$initialized" in *notifications/initialized*) ;; *) exit 3;; esac
 read -r list
 printf '{"jsonrpc":"2.0","id":2,"result":{"tools":[],"cwd":"%s","pid":%s,"grandchild":%s}}\n' "$(pwd -P)" "$$" "$pid"
 read -r wait
 echo '{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}'
 wait "$pid"
 `
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	in, write := io.Pipe()
	out, send := io.Pipe()
	defer out.Close()
	defer write.Close()
	done := make(chan error, 1)
	go func() {
		err := Run(ctx, Options{Socket: socket, Repo: "r", Server: "s", Command: []string{"sh", "-c", script}}, in, send)
		send.Close()
		in.Close()
		done <- err
	}()
	messages := make(chan stdio.Message, 10)
	go func() {
		scan := bufio.NewScanner(out)
		for scan.Scan() {
			var msg stdio.Message
			_ = json.Unmarshal(scan.Bytes(), &msg)
			messages <- msg
		}
		close(messages)
	}()
	next := func() stdio.Message {
		t.Helper()
		select {
		case msg, ok := <-messages:
			if !ok {
				t.Fatal("shim exited")
			}
			return msg
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return stdio.Message{}
		}
	}
	request := func(line string) {
		t.Helper()
		if _, err := fmt.Fprintln(write, line); err != nil {
			t.Fatal(err)
		}
	}
	changed := func() {
		t.Helper()
		if msg := next(); msg.Method != "notifications/tools/list_changed" {
			t.Fatalf("missing list change: %+v", msg)
		}
	}
	request(`{"jsonrpc":"2.0","id":"init","method":"initialize","params":{"protocolVersion":"2025-11-25","clientInfo":{"name":"test-client"},"capabilities":{}}}`)
	if msg := next(); !strings.Contains(string(msg.Result), `"serverInfo":{"name":"s (MCPScope)","title":"s (MCPScope)",`) || !strings.Contains(string(msg.Result), `"codex/tool-catalog-cache":{"cacheable":false}`) {
		t.Fatal(string(msg.Result))
	}
	request(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	const list = `{"jsonrpc":"2.0","id":"client-id","method":"tools/list"}`
	const call = `{"jsonrpc":"2.0","id":9007199254740993,"method":"tools/call"}`
	request(list)
	if msg := next(); string(msg.Result) != `{"tools":[]}` {
		t.Fatal(string(msg.Result))
	}
	blocked := func() {
		t.Helper()
		msg := next()
		if string(msg.ID) != "9007199254740993" || !strings.Contains(string(msg.Result), `"isError":true`) {
			t.Fatalf("unexpected response %s %s", msg.ID, msg.Result)
		}
	}
	request(call)
	blocked()
	if _, err := os.Stat("started"); !os.IsNotExist(err) {
		t.Fatal("spawned while OFF")
	}
	for _, eof := range []bool{false, true} {
		events <- true
		changed()
		request(list)
		msg := next()
		var got struct {
			CWD             string
			PID, Grandchild int
		}
		cwd, _ := filepath.EvalSymlinks(dir)
		if json.Unmarshal(msg.Result, &got) != nil || got.CWD != cwd || got.PID <= 0 || got.Grandchild <= 0 || string(msg.ID) != `"client-id"` {
			t.Fatalf("%s %s %s", msg.ID, msg.Result, msg.Error)
		}
		if eof {
			write.Close()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		} else {
			request(call)
			changed()
			events <- false
			changed()
			blocked()
		}
		for _, pid := range []int{got.PID, got.Grandchild} {
			for i := 0; i < 250 && syscall.Kill(pid, 0) == nil; i++ {
				time.Sleep(10 * time.Millisecond)
			}
			if syscall.Kill(pid, 0) != syscall.ESRCH {
				t.Errorf("orphan pid %d", pid)
			}
		}
	}
}

func TestOfflineGrant(t *testing.T) {
	dir := t.TempDir()
	o := Options{ManifestPath: filepath.Join(dir, "manifest.json"), StateDir: dir, Repo: "r", Server: "s"}
	m := &manifest.Manifest{SchemaVersion: 1, Broker: manifest.DefaultBroker(), Servers: map[string]manifest.ServerConfig{"s": {Transport: "stdio", BrokerID: "alias", Command: "echo"}}, Repos: map[string]manifest.RepoConfig{"r": {Path: dir, Servers: map[string]manifest.ServerToggle{"s": {Enabled: true}}}}}
	if err := manifest.Save(o.ManifestPath, m); err != nil || !o.offline() {
		t.Fatal("expected enabled", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "state"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state", "kills.json"), []byte(`{"alias":true}`), 0600); err != nil || o.offline() {
		t.Fatal("kill ignored", err)
	}

	// The answer to a call says which command helps.
	says := func(want string) {
		t.Helper()
		if got := string(o.disabled(stdio.Message{Method: "tools/call"}).Result); !strings.Contains(got, want) {
			t.Errorf("a call gets %s, want %q", got, want)
		}
	}
	says("mcpscope resume s")
	if err := os.WriteFile(filepath.Join(dir, "state", "kills.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	says("mcpscope on s --repo r")
}

func TestShimPreInitDiscoverImmediateEOFAndDaemonRestart(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "mcp-shim-reg-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	mPath := filepath.Join(dir, "manifest.json")
	m := &manifest.Manifest{
		SchemaVersion: 1,
		Broker:        manifest.DefaultBroker(),
		Servers:       map[string]manifest.ServerConfig{"s": {Transport: "stdio", Command: "sh"}},
		Repos:         map[string]manifest.RepoConfig{"r": {Path: dir, Servers: map[string]manifest.ServerToggle{"s": {Enabled: true}}}},
	}
	if err := manifest.Save(mPath, m); err != nil {
		t.Fatal(err)
	}

	// 1. Immediate stdin EOF while WatchStdio is still pending must not stall.
	slowSock := filepath.Join(dir, "slow.sock")
	slowLn, err := net.Listen("unix", slowSock)
	if err != nil {
		t.Fatal(err)
	}
	slowSrv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})}
	go slowSrv.Serve(slowLn)
	defer slowSrv.Close()

	eofCtx, eofCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer eofCancel()
	if err := Run(eofCtx, Options{Socket: slowSock, ManifestPath: mPath, StateDir: dir, Repo: "r", Server: "s", Command: []string{"true"}}, strings.NewReader(""), io.Discard); err != nil {
		t.Fatalf("immediate EOF returned error: %v", err)
	}

	// 2. Pre-init server/discover, resources/prompts caps, daemon restart preservation,
	//    notifications/cancelled ID translation, and explicit removal revocation.
	socket := filepath.Join(dir, "daemon.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	eofTrigger := make(chan struct{})
	removeTrigger := make(chan struct{})
	connCount := 0
	var connMu sync.Mutex
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connMu.Lock()
		connCount++
		n := connCount
		connMu.Unlock()
		if n > 2 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"enabled\":true,\"exposure\":\"native\"}\n\n")
		w.(http.Flusher).Flush()
		if n == 1 {
			select {
			case <-eofTrigger:
			case <-r.Context().Done():
			}
			return
		}
		select {
		case <-removeTrigger:
			fmt.Fprintf(w, "data: {\"removed\":true}\n\n")
			w.(http.Flusher).Flush()
		case <-r.Context().Done():
		}
	})}
	go srv.Serve(ln)
	defer srv.Close()

	startedFile := filepath.Join(dir, "started")
	cancelFile := filepath.Join(dir, "cancelled")
	script := fmt.Sprintf(`
echo "$$" > %q
read -r init
echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}}'
read -r initialized
while read -r line; do
  case "$line" in
    *notifications/cancelled*)
      echo "$line" > %q
      ;;
    *tools/list*)
      id=$(printf '%%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"tools":[],"pid":%%s}}\n' "$id" "$$"
      ;;
    *tools/call*)
      # Hold in-flight call briefly until cancelled notification arrives
      read -r cancel_line
      echo "$cancel_line" > %q
      id=$(printf '%%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"content":[]}}\n' "$id"
      ;;
  esac
done
`, startedFile, cancelFile, cancelFile)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	in, write := io.Pipe()
	out, send := io.Pipe()
	defer out.Close()
	defer write.Close()
	go func() {
		_ = Run(ctx, Options{Socket: socket, ManifestPath: mPath, StateDir: dir, Repo: "r", Server: "s", Command: []string{"sh", "-c", script}}, in, send)
		send.Close()
		in.Close()
	}()
	messages := make(chan stdio.Message, 16)
	go func() {
		scan := bufio.NewScanner(out)
		for scan.Scan() {
			var msg stdio.Message
			_ = json.Unmarshal(scan.Bytes(), &msg)
			messages <- msg
		}
		close(messages)
	}()
	next := func() stdio.Message {
		t.Helper()
		select {
		case msg, ok := <-messages:
			if !ok {
				t.Fatal("shim exited early")
			}
			return msg
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return stdio.Message{}
		}
	}
	req := func(s string) {
		if _, err := fmt.Fprintln(write, s); err != nil {
			t.Fatal(err)
		}
	}

	// Pre-initialize server/discover MUST return -32601 without spawning child.
	req(`{"jsonrpc":"2.0","id":1,"method":"server/discover"}`)
	if msg := next(); !strings.Contains(string(msg.Error), "-32601") {
		t.Fatalf("expected -32601 for pre-init server/discover, got %+v", msg)
	}
	// Pre-initialize tools/list MUST return -32002 without spawning child.
	req(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if msg := next(); !strings.Contains(string(msg.Error), "-32002") {
		t.Fatalf("expected -32002 for pre-init tools/list, got %+v", msg)
	}
	if _, err := os.Stat(startedFile); !os.IsNotExist(err) {
		t.Fatal("child spawned before initialize")
	}

	// initialize MUST advertise resources and prompts capabilities.
	req(`{"jsonrpc":"2.0","id":3,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{}}}`)
	initMsg := next()
	if !strings.Contains(string(initMsg.Result), `"resources":{}`) || !strings.Contains(string(initMsg.Result), `"prompts":{}`) {
		t.Fatalf("missing resources/prompts capabilities: %s", initMsg.Result)
	}
	req(`{"jsonrpc":"2.0","id":null,"method":"notifications/initialized"}`)

	// First tools/list spawns child.
	req(`{"jsonrpc":"2.0","id":"list-1","method":"tools/list"}`)
	var r1 struct{ PID int }
	if err := json.Unmarshal(next().Result, &r1); err != nil || r1.PID <= 0 {
		t.Fatalf("unexpected list-1: %v", err)
	}

	// Simulate daemon restart EOF: child MUST NOT die and NO list_changed should fire.
	close(eofTrigger)
	time.Sleep(250 * time.Millisecond)
	req(`{"jsonrpc":"2.0","id":"list-2","method":"tools/list"}`)
	m2 := next()
	var r2 struct{ PID int }
	if m2.Method != "" || json.Unmarshal(m2.Result, &r2) != nil || r2.PID != r1.PID {
		t.Fatalf("daemon restart killed child or flapped: msg=%+v pid1=%d pid2=%d", m2, r1.PID, r2.PID)
	}

	// notifications/cancelled translates client string ID "req-42" -> numeric child sequence ID.
	req(`{"jsonrpc":"2.0","id":"req-42","method":"tools/call","params":{"name":"slow"}}`)
	time.Sleep(80 * time.Millisecond)
	req(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"req-42","reason":"user"}}`)
	// The agent waits for no answer any more, so the next message below is the one about the tools.
	var cancelBytes []byte
	for ctx.Err() == nil && len(cancelBytes) == 0 {
		time.Sleep(10 * time.Millisecond)
		cancelBytes, err = os.ReadFile(cancelFile)
	}
	if err != nil || !strings.Contains(string(cancelBytes), `"requestId":4`) {
		t.Fatalf("expected translated numeric requestId:4, got %q err=%v", string(cancelBytes), err)
	}

	// Explicit removed event MUST revoke child and emit list_changed.
	close(removeTrigger)
	if msg := next(); msg.Method != "notifications/tools/list_changed" {
		t.Fatalf("expected list_changed on removed event, got %+v", msg)
	}
	for i := 0; i < 200 && syscall.Kill(r1.PID, 0) == nil; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if syscall.Kill(r1.PID, 0) != syscall.ESRCH {
		t.Fatalf("child pid %d survived explicit removal", r1.PID)
	}
}

// The settings have the name of a key and never the key. Codex and OpenCode pass that text on, and
// Claude Code puts the value there itself.
func TestTheServerGetsTheValueOfAVariable(t *testing.T) {
	const other, itself, list = "${MY_KEY}", "${API_KEY}", "/opt/tools:${LIST}"
	for name, tc := range map[string]struct {
		key   string // API_KEY and LIST in the settings, which also have MODE=plain
		agent map[string]string
		want  string
	}{
		"an agent that passes the text on":   {other, map[string]string{"API_KEY": other, "MY_KEY": "real-key", "LIST": "/usr/bin"}, "real-key plain /opt/tools:/usr/bin real-key"},
		"an agent that knows the value":      {other, map[string]string{"API_KEY": "from-the-agent", "MY_KEY": "real-key", "LIST": "/opt/tools:/usr/bin"}, "from-the-agent plain /opt/tools:/usr/bin real-key"},
		"a variable that nobody has set yet": {other, map[string]string{"API_KEY": other, "LIST": "/usr/bin"}, "MCPScope cannot start s: the environment variable MY_KEY is not set. Set it where your agents start"},
		"a variable with its own name":       {itself, map[string]string{"API_KEY": "real-key", "MY_KEY": "word", "LIST": "/usr/bin"}, "real-key plain /opt/tools:/usr/bin word"},
		"such a variable that is not set":    {itself, map[string]string{"MY_KEY": "word", "LIST": "/usr/bin"}, "the environment variable API_KEY is not set"},
	} {
		t.Run(name, func(t *testing.T) {
			settings := map[string]string{"API_KEY": tc.key, "MODE": "plain", "LIST": list}
			if reply := askServer(t, settings, tc.agent); !strings.Contains(reply, tc.want) {
				t.Errorf("got %s, want %s", reply, tc.want)
			}
		})
	}
}

// askServer starts a server in the environment of an agent, and returns its answer with the variables that it got.
func askServer(t *testing.T, settings, agent map[string]string) (reply string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "mcp-shim-") // the path of a socket has a limit
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "manifest.json")
	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{"s": {Transport: "stdio", Command: "sh", Env: settings}},
		Repos:   map[string]manifest.RepoConfig{"r": {Path: dir, Vendors: []string{"codex"}, Servers: map[string]manifest.ServerToggle{"s": {Enabled: true}}}},
	}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	const script = `
 read -r init
 echo '{"jsonrpc":"2.0","id":1,"result":{}}'
 read -r initialized
 read -r list
 printf '{"jsonrpc":"2.0","id":2,"result":"%s %s %s %s"}\n' "$API_KEY" "$MODE" "$LIST" "$1"
 read -r wait`
	t.Setenv("MODE", "plain")
	for _, name := range []string{"API_KEY", "MY_KEY", "LIST"} {
		t.Setenv(name, "x") // so that the test puts the environment back at the end
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	for name, value := range agent {
		t.Setenv(name, value)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	in, write := io.Pipe()
	out, send := io.Pipe()
	ended := make(chan error, 1)
	go func() {
		ended <- Run(ctx, Options{Repo: "r", Server: "s", ManifestPath: path, StateDir: dir, Command: []string{"sh", "-c", script, "script", "${MY_KEY}"}}, in, send)
		send.Close()
	}()
	lines := bufio.NewScanner(out)
	for _, msg := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	} {
		if _, err := fmt.Fprintln(write, msg); err != nil {
			t.Fatal(err)
		}
		for lines.Scan() && strings.Contains(lines.Text(), "list_changed") {
		}
		reply = lines.Text()
	}
	write.Close()
	cancel()
	go io.Copy(io.Discard, out)
	<-ended
	return reply
}

// A person can stop a call before the server has started for it. The tool must not run after that.
func TestACallThatIsCancelledBeforeTheServerIsThere(t *testing.T) {
	dir := t.TempDir()
	got, ready, path := filepath.Join(dir, "got"), filepath.Join(dir, "ready"), filepath.Join(dir, "manifest.json")
	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{"s": {Transport: "stdio", Command: "sh"}},
		Repos:   map[string]manifest.RepoConfig{"r": {Path: dir, Vendors: []string{"codex"}, Servers: map[string]manifest.ServerToggle{"s": {Enabled: true}}}},
	}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	const script = `
while read -r line; do
  echo "$line" >> "$1"
  id=${line#*\"id\":}
  id=${id%%,*}
  case "$line" in *notifications/*) continue;; esac
  n=0; while [ ! -e "$2" ] && [ $n -lt 2000 ]; do n=$((n+1)); sleep 0.01; done
  printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[]}}\n' "$id"
done`
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	in, write := io.Pipe()
	out, send := io.Pipe()
	ended := make(chan error, 1)
	go func() {
		ended <- Run(ctx, Options{Repo: "r", Server: "s", ManifestPath: path, StateDir: dir, Command: []string{"sh", "-c", script, "script", got, ready}}, in, send)
		send.Close()
	}()
	go func() {
		for _, msg := range []string{
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"write"}}`,
			`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":2}}`,
			`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		} {
			fmt.Fprintln(write, msg)
		}
		// The shim takes a message only after the one before it, so it knows of the cancellation now.
		os.WriteFile(ready, nil, 0o600)
	}()
	lines, answers := bufio.NewScanner(out), []string{}
	for len(answers) < 2 && lines.Scan() {
		if strings.Contains(lines.Text(), `"id":`) {
			answers = append(answers, lines.Text())
		}
	}
	// Requests run side by side, so the answers come in any order. The cancelled call gets none.
	if all := strings.Join(answers, "\n"); len(answers) != 2 || !strings.Contains(all, `"id":1,`) || !strings.Contains(all, `"id":3,`) {
		t.Errorf("the agent gets %q", answers)
	}
	calls, err := os.ReadFile(got)
	if err != nil || strings.Contains(string(calls), "tools/call") {
		t.Errorf("the server gets the call all the same: %s %v", calls, err)
	}
	cancel()
	go io.Copy(io.Discard, out)
	<-ended
}

// The shim agrees only on a revision that it speaks, as the service does. See stdio.NegotiateProtocol.
func TestTheRevisionOfTheShim(t *testing.T) {
	for asked, want := range map[string]string{"2025-06-18": "2025-06-18", "2025-03-26": "2024-11-05", "": "2025-11-25"} {
		answer := Options{Server: "postgres-local"}.initialize(stdio.Message{Params: json.RawMessage(fmt.Sprintf(`{"protocolVersion":%q}`, asked))}, nil)
		var got struct{ ProtocolVersion string }
		if err := json.Unmarshal(answer.Result, &got); err != nil || got.ProtocolVersion != want {
			t.Errorf("an agent that asks for %q gets %s, %v", asked, answer.Result, err)
		}
	}
}

// One oversized answer in direct mode must explain the 16 MB limit and keep the server running.
func TestShimOversizedAnswerKeepsServerAlive(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	huge := filepath.Join(dir, "huge.txt")
	if err := os.WriteFile(huge, []byte(strings.Repeat("x", (16<<20)+1024)), 0o600); err != nil {
		t.Fatal(err)
	}
	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{"playwright": {Transport: "stdio", Command: "sh"}},
		Repos:   map[string]manifest.RepoConfig{"r": {Path: dir, Vendors: []string{"codex"}, Servers: map[string]manifest.ServerToggle{"playwright": {Enabled: true}}}},
	}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	script := `
n=0
while read -r line; do
  id=${line#*\"id\":}
  id=${id%%,*}
  case "$line" in
    *notifications/*) continue;;
    *initialize*) printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id";;
    *export*) printf '{"jsonrpc":"2.0","id":%s,"result":{"text":"' "$id"; cat "` + huge + `"; printf '"}}\n';;
    *) n=$((n+1)); printf '{"jsonrpc":"2.0","id":%s,"result":{"n":%d}}\n' "$id" "$n";;
  esac
done`
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	in, write := io.Pipe()
	out, send := io.Pipe()
	ended := make(chan error, 1)
	go func() {
		ended <- Run(ctx, Options{Repo: "r", Server: "playwright", ManifestPath: path, StateDir: dir, Command: []string{"sh", "-c", script}}, in, send)
		send.Close()
	}()
	lines := bufio.NewScanner(out)
	ask := func(id, msg string) string {
		t.Helper()
		if _, err := fmt.Fprintln(write, msg); err != nil {
			t.Fatalf("write %s: %v", id, err)
		}
		for lines.Scan() {
			var got struct{ ID json.RawMessage }
			if json.Unmarshal(lines.Bytes(), &got) == nil && string(got.ID) == id {
				return lines.Text()
			}
		}
		t.Fatalf("no answer for %s: %v", id, lines.Err())
		return ""
	}
	ask("1", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`)
	if got := ask("2", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"count"}}`); !strings.Contains(got, `"n":1`) {
		t.Errorf("first count: %s", got)
	}
	const want = "MCPScope: The answer of playwright has more than 16 MB. Ask for less"
	if got := ask("3", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"export"}}`); !strings.Contains(got, want) {
		t.Errorf("oversized answer: %s, want %q", got, want)
	}
	if got := ask("4", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"count"}}`); !strings.Contains(got, `"n":2`) {
		t.Errorf("server restarted after oversized answer: %s", got)
	}
	_ = write.Close()
	cancel()
	go io.Copy(io.Discard, out)
	<-ended
}

func TestGlobalOfflineGrantFollowsScopeAndPause(t *testing.T) {
	dir := t.TempDir()
	project := Options{ManifestPath: filepath.Join(dir, "manifest.json"), StateDir: dir, Repo: "demo", Server: "clock"}
	global := project
	global.Repo = manifest.GlobalScope
	m := &manifest.Manifest{
		SchemaVersion: 1, Broker: manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{"clock": {Transport: "stdio", BrokerID: "clock-id", Command: "fixture-clock"}},
		Repos:   map[string]manifest.RepoConfig{"demo": {Path: dir, Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"clock": {Enabled: true}}}},
	}
	for _, on := range []bool{false, true, false} {
		next, err := m.WithGlobal("clock", on, []string{"claude"})
		if err != nil {
			t.Fatal(err)
		}
		m = next
		if err := manifest.Save(project.ManifestPath, m); err != nil {
			t.Fatal(err)
		}
		if global.offline() != on || project.offline() == on {
			t.Fatalf("expected only one active scope, global=%v", on)
		}
		if !on {
			result := global.disabled(stdio.Message{Method: "tools/call"})
			if !strings.Contains(string(result.Result), "mcpscope on clock --global") {
				t.Fatal("disabled Global command does not point to Global")
			}
			continue
		}
		if err := os.MkdirAll(filepath.Join(dir, "state"), 0700); err != nil {
			t.Fatal(err)
		}
		paused := filepath.Join(dir, "state", "kills.json")
		if err := os.WriteFile(paused, []byte(`{"clock-id":true}`), 0600); err != nil {
			t.Fatal(err)
		}
		if global.offline() || project.offline() {
			t.Fatal("pause bypassed by Global")
		}
		if err := os.Remove(paused); err != nil {
			t.Fatal(err)
		}
	}
}
