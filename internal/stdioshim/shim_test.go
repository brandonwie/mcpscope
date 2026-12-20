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
	if msg := next(); !strings.Contains(string(msg.Result), "mcpscope-stdio-shim") {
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
}
