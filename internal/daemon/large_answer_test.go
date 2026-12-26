package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// A remote answer larger than 16 MB gets one clear message for JSON and SSE, tells the user to
// ask for less, and does not mark a working server as broken.
func TestLargeRemoteAnswerGetsClearReason(t *testing.T) {
	huge := strings.Repeat("x", broker.MaxAnswer+1024)
	for name, mode := range map[string]string{
		"json":           "json",
		"sse singleline": "sse-one",
		"sse multiline":  "sse-multi",
	} {
		t.Run(name, func(t *testing.T) {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				var req rpcRequest
				_ = json.NewDecoder(r.Body).Decode(&req)
				if len(req.ID) == 0 {
					w.WriteHeader(http.StatusAccepted)
					return
				}
				result := `{"tools":[{"name":"export"},{"name":"ping"}]}`
				switch req.Method {
				case "initialize":
					result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}`
				case "tools/call":
					if strings.Contains(string(req.Params), `"export"`) {
						result = `{"content":[{"type":"text","text":"` + huge + `"}]}`
					} else {
						result = `{"content":[{"type":"text","text":"ok"}]}`
					}
				}
				switch mode {
				case "sse-one":
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":%s}\n\n", req.ID, result)
				case "sse-multi":
					w.Header().Set("Content-Type", "text/event-stream")
					if strings.Contains(string(req.Params), `"export"`) {
						half := strings.Repeat("x", broker.MaxAnswer/2+1024)
						fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"%s\n", req.ID, half)
						fmt.Fprintf(w, "data: %s\"}]}}\n\n", half)
					} else {
						fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":%s}\n\n", req.ID, result)
					}
				default:
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
				}
			}))
			defer up.Close()

			d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(up.URL)}))
			signIn(t, d, "notion", up.URL)
			client := start(t, d)
			c := openChat(t, d, "web-app", "notion")
			if got := c.tools(); got != "export ping" {
				t.Fatalf("tools: %q", got)
			}

			answer, err := agentAsks(context.Background(), d, "notion", "tools/call", `{"name":"export"}`)
			noErr(t, err)
			const want = "MCPScope: The answer of notion has more than 16 MB. Ask for less"
			if !strings.Contains(answer, want) || strings.Contains(answer, "may have worked") {
				t.Errorf("oversized answer got %s, want %q", answer, want)
			}
			if s := serverStatus(t, client, "notion"); s.LastError != "" || !s.Connected {
				t.Errorf("oversized answer polluted server status: %+v", s)
			}
			okReply, err := agentAsks(context.Background(), d, "notion", "tools/call", `{"name":"ping"}`)
			noErr(t, err)
			if !strings.Contains(okReply, `"ok"`) {
				t.Errorf("follow-up call failed: %s", okReply)
			}
		})
	}
}

// One oversized answer from a local server must fail only that call, keep the child process
// alive for concurrent and subsequent calls, and explain the 16 MB limit.
func TestLargeLocalAnswerKeepsProcessAlive(t *testing.T) {
	folder := t.TempDir()
	hugeFile := filepath.Join(folder, "huge.txt")
	noErr(t, os.WriteFile(hugeFile, []byte(strings.Repeat("x", broker.MaxAnswer+1024)), 0o600))
	waitFile := filepath.Join(folder, "wait")
	noErr(t, os.WriteFile(waitFile, nil, 0o600))
	slowStarted := filepath.Join(folder, "slow-started")
	startsFile := filepath.Join(folder, "starts")

	script := `
echo started >> "` + startsFile + `"
n=0
while read -r line; do
  id=${line#*\"id\":}
  id=${id%%,*}
  case "$line" in
    *notifications/*) continue;;
    *initialize*) result='{}';;
    *slow*)
      (touch "` + slowStarted + `"; while test -e "` + waitFile + `"; do sleep 0.01; done; printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"slow ok"}]}}\n' "$id") &
      continue;;
    *export*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"' "$id"
      cat "` + hugeFile + `"
      printf '"}]}}\n'
      continue;;
    *count*)
      n=$((n+1))
      result='{"content":[{"type":"text","text":"count-'"$n"'"}]}';;
    *)
      result='{"tools":[{"name":"export"},{"name":"count"},{"name":"slow"}]}';;
  esac
  printf '{"jsonrpc":"2.0","id":%s,"result":%s}\n' "$id" "$result"
done
`
	d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{
			"playwright": {Transport: "stdio", Command: "sh", Args: []string{"-c", script}, StdioMode: "daemon_managed", AllowDaemonStdio: true},
		},
		Repos: map[string]manifest.RepoConfig{
			"web-app": {Path: folder, Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"playwright": {Enabled: true}}},
		},
	})
	client := start(t, d)
	c := openChat(t, d, "web-app", "playwright")
	if got := c.tools(); got != "export count slow" {
		t.Fatalf("tools: %q", got)
	}
	ask := func(id int, tool string) string {
		resp, err := c.send(context.Background(), http.MethodPost, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q}}`, id, tool))
		noErr(t, err)
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return string(raw)
	}
	if got := ask(1, "count"); !strings.Contains(got, `"count-1"`) {
		t.Fatalf("first count: %s", got)
	}
	if got := ask(2, "count"); !strings.Contains(got, `"count-2"`) {
		t.Fatalf("second count: %s", got)
	}

	slowDone := make(chan string, 1)
	go func() { slowDone <- ask(3, "slow") }()
	waitFor(t, "slow call started", func() bool {
		_, err := os.Stat(slowStarted)
		return err == nil
	})

	const want = "MCPScope: The answer of playwright has more than 16 MB. Ask for less"
	if got := ask(4, "export"); !strings.Contains(got, want) {
		t.Errorf("oversized local answer: %s, want %q", got, want)
	}
	noErr(t, os.Remove(waitFile))
	if got := <-slowDone; !strings.Contains(got, `"slow ok"`) {
		t.Errorf("concurrent slow call failed after oversized answer: %s", got)
	}
	if got := ask(5, "count"); !strings.Contains(got, `"count-3"`) {
		t.Errorf("process state was lost after oversized answer: %s", got)
	}
	starts, _ := os.ReadFile(startsFile)
	if n := strings.Count(string(starts), "\n"); n != 1 {
		t.Errorf("local server restarted %d times, want 1", n)
	}
	if s := serverStatus(t, client, "playwright"); s.LastError != "" {
		t.Errorf("oversized local answer polluted server status: %+v", s)
	}
}
