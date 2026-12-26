package daemon

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// cancels says that the agent of a chat waits no longer for request id.
func (c *chat) cancels(t *testing.T, id string) {
	t.Helper()
	resp, err := c.send(t.Context(), http.MethodPost, fmt.Sprintf(
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":%s,"reason":"the person stopped it"}}`, id))
	noErr(t, err)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Errorf("a cancel gets HTTP %d", resp.StatusCode)
	}
}

// calls calls a tool as request id. The connection stays open until the answer comes, as with most agents.
func (c *chat) calls(t *testing.T, id, params string) <-chan string {
	answer := make(chan string, 1)
	go func() {
		resp, err := c.send(t.Context(), http.MethodPost, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":"tools/call","params":%s}`, id, params))
		if err != nil {
			answer <- err.Error()
			return
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		answer <- string(raw)
	}()
	return answer
}

// ends waits for the end of a call that the agent cancelled.
func ends(t *testing.T, answer <-chan string) {
	t.Helper()
	waitFor(t, "the end of the call", func() bool { return len(answer) == 1 })
	if got := <-answer; !strings.Contains(got, "The agent stopped the request") {
		t.Errorf("a cancelled call gets %s", got)
	}
}

// Most agents keep the connection of a call open when their person stops it, and say so in a request of its own. A
// tool that has not started yet must not run then, and one that runs hears of it.
func TestAnAgentCancelsACallOfALocalServer(t *testing.T) {
	const script = `
while read -r line; do
  echo "$line" >> got
  id=${line#*\"id\":}
  id=${id%%,*}
  case "$line" in
    *notifications/*|*tools/call*) continue;;
    *'"initialize"'*) while test -e wait; do sleep 0.02; done;;
  esac
  printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"query"}]}}\n' "$id"
done
`
	for exposure, params := range map[string]string{
		"native":  `{"name":"query"}`,
		"gateway": `{"name":"mcpscope_call_tool","arguments":{"server":"postgres-local","tool":"query"}}`,
	} {
		t.Run(exposure, func(t *testing.T) {
			folder := t.TempDir()
			m := webApp(map[string]manifest.ServerConfig{"postgres-local": {
				Transport: "stdio", Command: "sh", Args: []string{"-c", script}, StdioMode: "daemon_managed", AllowDaemonStdio: true,
			}})
			m.Repos["web-app"] = manifest.RepoConfig{Path: folder, Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{
				"postgres-local": {Enabled: true, Exposure: exposure},
			}}
			wait := filepath.Join(folder, "wait")
			noErr(t, os.WriteFile(wait, nil, 0o600))
			d, _ := startQuiet(t, 0, m)
			address := map[string]string{"native": "/mcp/r/web-app/s/postgres-local", "gateway": "/mcp/r/web-app/gateway"}[exposure]
			agent, other := openChatAt(t, d, address, ""), openChatAt(t, d, address, "")
			got := func(text string) (lines []string) {
				all, _ := os.ReadFile(filepath.Join(folder, "got"))
				for line := range strings.Lines(string(all)) {
					if strings.Contains(line, text) {
						lines = append(lines, line)
					}
				}
				return lines
			}

			first, second := agent.calls(t, "5", params), other.calls(t, "5", params)
			waitFor(t, "both calls at a server that starts", func() bool {
				d.mu.RLock()
				defer d.mu.RUnlock()
				for _, b := range d.bridges {
					return b.active == 2 && len(got("initialize")) == 1
				}
				return false
			})
			agent.cancels(t, "5")
			ends(t, first)
			noErr(t, os.Remove(wait))
			waitFor(t, "the call of the other agent", func() bool { return len(got("tools/call")) > 0 })
			if calls := got("tools/call"); len(calls) != 1 || len(second) != 0 {
				t.Errorf("one agent cancelled its call, and the server gets %q", calls)
			}
			if told := got("cancelled"); len(told) != 0 {
				t.Errorf("the server hears of a call that it never got: %q", told)
			}

			other.cancels(t, "5")
			ends(t, second)
			waitFor(t, "the news of the end", func() bool { return len(got("cancelled")) == 1 })
			var call, end struct {
				ID     int
				Params struct {
					RequestID int
					Reason    string
				}
			}
			noErr(t, json.Unmarshal([]byte(got("tools/call")[0]), &call))
			noErr(t, json.Unmarshal([]byte(got("cancelled")[0]), &end))
			if end.Params.RequestID != call.ID || end.Params.Reason != "the person stopped it" {
				t.Errorf("the server knows the call as %d and hears %+v", call.ID, end.Params)
			}
		})
	}
}

// A remote server gets no call either that ended while the service still connected to it.
func TestAnAgentCancelsACallOfARemoteServer(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{})
	slowStart, starts := hold(t)
	slowCall, calls := hold(t)
	d, client := startQuiet(t, time.Minute, webApp(notion(url)))
	agent := openChat(t, d, "web-app", "notion")
	d.mu.RLock()
	st := d.states["notion"]
	d.mu.RUnlock()
	d.changeServer("notion", st, func() { st.connected = false })

	now.Store(&answers{"initialize": slowStart, "tools/call": slowCall})
	call := agent.calls(t, "5", `{"name":"write"}`)
	only(t, starts)
	agent.cancels(t, "5")
	ends(t, call)

	now.Store(&answers{"tools/call": slowCall})
	call = agent.calls(t, "6", `{"name":"write"}`)
	running := only(t, calls) // and not the one from before
	agent.cancels(t, "6")
	ends(t, call)
	running <- rpcAnswer(twoTools)
	if s := serverStatus(t, client, "notion"); s.LastError != "" {
		t.Errorf("a call that a person stopped looks like a problem of the server: %+v", s)
	}
	if got := agent.tools(); got != "search write" {
		t.Errorf("after an answer that comes too late, the agent gets the tools %q", got)
	}
}
