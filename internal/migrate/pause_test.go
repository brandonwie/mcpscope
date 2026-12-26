package migrate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// fakeService stands for the service with the server notion. While that is paused, a call of an
// agent waits, so that a test can stop the command just then.
type fakeService struct {
	*sandbox
	mu      sync.Mutex
	name    string // what it calls itself for an agent
	paused  bool
	stuck   bool          // it cannot end a pause, and calls do not wait
	waiting chan struct{} // gets a value for each call during the pause
}

// newFakeService also connects a repository to it.
func newFakeService(t *testing.T) *fakeService {
	t.Helper()
	f := &fakeService{sandbox: newSandbox(t), name: broker.NameForAgents("notion"), waiting: make(chan struct{}, 8)}
	dir, err := os.MkdirTemp("/tmp", "mcpscope-p-*") // the path of a socket has to be short
	f.must(err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "s.sock")
	listener, err := net.Listen("unix", socket)
	f.must(err)
	admin := &http.Server{Handler: http.HandlerFunc(f.admin)}
	go func() { _ = admin.Serve(listener) }()
	t.Cleanup(func() { _ = admin.Close() })
	agents := httptest.NewServer(http.HandlerFunc(f.agent))
	t.Cleanup(func() { agents.CloseClientConnections(); agents.Close() })

	m := catalog("notion")
	m.Broker = manifest.BrokerConfig{BaseURL: agents.URL, SocketPath: socket}
	f.save(m)
	f.connect(f.newRepo("web-app"), with("notion"), func(o *AdoptOptions) { o.Vendors = []string{"claude"} })
	return f
}

func (f *fakeService) isPaused() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.paused
}

func (f *fakeService) setStuck(stuck bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stuck = stuck
}

func (f *fakeService) admin(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v1/servers":
		_ = json.NewEncoder(w).Encode(map[string]any{"servers": []broker.ServerStatus{{ID: "notion", Name: "notion", Enabled: !f.paused, Authenticated: true}}})
	case "POST /api/v1/servers/notion/disable":
		f.paused = true
	case "POST /api/v1/servers/notion/enable":
		if f.stuck {
			http.Error(w, "no", http.StatusInternalServerError)
			return
		}
		f.paused = false
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeService) agent(w http.ResponseWriter, r *http.Request) {
	var call struct {
		ID     any    `json:"id"`
		Method string `json:"method"`
	}
	_ = json.NewDecoder(r.Body).Decode(&call)
	f.mu.Lock()
	name, paused, stuck := f.name, f.paused, f.stuck
	f.mu.Unlock()
	if paused {
		if !stuck {
			f.waiting <- struct{}{}
			<-r.Context().Done()
		}
		http.Error(w, "paused", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("X-MCPScope-Instance", "test")
	result := map[string]any{"tools": []map[string]any{{"name": "search"}}}
	if call.Method == "initialize" {
		result = map[string]any{"protocolVersion": "2025-11-25", "serverInfo": map[string]any{"name": name, "version": "1"}}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": call.ID, "result": result})
}

func pauseWebApp(ctx context.Context) (*VerifyReport, error) {
	return Verify(ctx, VerifyOptions{RepoRef: "web-app", Server: "notion", KillTest: true})
}

// The pause is for every agent and repository. When somebody stopped the command in the middle,
// the server stayed paused.
func TestAStoppedPauseTestTurnsTheServerOnAgain(t *testing.T) {
	const child = "MCPSCOPE_TEST_PAUSE"
	if os.Getenv(child) != "" { // the command
		rep, err := pauseWebApp(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("%+v\n%+v\n", rep.Failures, rep.KillTest)
		return
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			f := newFakeService(t)
			cmd := exec.Command(os.Args[0], "-test.run=^TestAStoppedPauseTestTurnsTheServerOnAgain$")
			cmd.Env = append(os.Environ(), child+"=1")
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			f.must(cmd.Start())
			ended := make(chan error, 1)
			go func() { ended <- cmd.Wait() }()
			select {
			case <-f.waiting:
			case err := <-ended:
				t.Fatalf("the test ended without a pause: %v\n%s", err, &out)
			}
			f.must(cmd.Process.Signal(sig))
			select {
			case err := <-ended:
				if f.isPaused() {
					t.Errorf("the server is still paused: %v", err)
				}
				if !strings.Contains(out.String(), "the test was stopped. The server is on again") {
					t.Errorf("%v\n%s", err, &out)
				}
			case <-time.After(20 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatalf("the command did not end: %s", &out)
			}
		})
	}
}

// The caller has a time limit, and the end of the pause must not depend on it.
func TestThePauseEndsAfterTheTimeLimit(t *testing.T) {
	f := newFakeService(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { <-f.waiting; cancel() }()
	rep, err := pauseWebApp(ctx)
	f.must(err)
	if f.isPaused() || rep.OK || rep.KillTest == nil || rep.KillTest.Passed || !rep.KillTest.RestoredEnabled || rep.KillTest.Detail != "the test was stopped. The server is on again" {
		t.Errorf("%+v %+v", rep, rep.KillTest)
	}
}

func TestThePauseTestSaysHowToResume(t *testing.T) {
	f := newFakeService(t)
	f.setStuck(true)
	rep, err := pauseWebApp(context.Background())
	f.must(err)
	if rep.OK || rep.KillTest == nil || rep.KillTest.RestoredEnabled || !strings.Contains(rep.KillTest.Detail, "failed to re-enable notion") || !strings.Contains(rep.KillTest.Detail, "still paused. Resume it with: mcpscope resume notion") {
		t.Errorf("%+v %+v", rep, rep.KillTest)
	}
}

// An older service has one name for all servers. A program with another name is not the service.
func TestVerifyKnowsBothNamesOfAServer(t *testing.T) {
	f := newFakeService(t)
	for name, ok := range map[string]bool{"mcpscope": true, "notion (MCPScope)": true, "other": false} {
		f.mu.Lock()
		f.name = name
		f.mu.Unlock()
		rep, err := Verify(context.Background(), VerifyOptions{RepoRef: "web-app", Server: "notion"})
		f.must(err)
		if rep.OK != ok || ok != (len(rep.Failures) == 0) {
			t.Errorf("a service with the name %q: %+v", name, rep)
		}
	}
}

// After the pause, the first page of a list can come while the next one still fails. The server is not back then.
func TestAPartOfTheToolsIsNotBackAfterThePause(t *testing.T) {
	probes := []*broker.MCPProbeResult{{UpstreamToolCount: 1, Error: "the session is gone"}, {UpstreamToolCount: 2}}
	kt := &KillTestResult{}
	back := pauseTest{}.toolsComeBack(t.Context(), kt, func(context.Context) *broker.MCPProbeResult {
		next := probes[0]
		probes = probes[1:]
		return next
	})
	if !back || kt.ToolsAfterRestore != 2 {
		t.Errorf("back %v with %d tools", back, kt.ToolsAfterRestore)
	}
}
