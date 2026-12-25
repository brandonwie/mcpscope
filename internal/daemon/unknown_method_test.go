package daemon

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// An agent can ask for something that a server does not know. The answer "method not found" is no
// failure of the server.
func TestUnknownMethodIsNoFailureOfTheServer(t *testing.T) {
	unknown := rpcAnswer(`"error":{"code":-32601,"message":"Method not found"}`)
	url, _, _ := scriptedServer(t, answers{"resources/list": unknown, "completion/complete": unknown})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url)}))
	signInto(t, d, client, "notion", url)
	asAgent(t, d, "notion", "tools/list", "{}")
	for _, method := range []string{"resources/list", "completion/complete"} {
		answer := asAgent(t, d, "notion", method, "{}")
		s := serverStatus(t, client, "notion")
		if !strings.Contains(answer, "-32601") || s.LastError != "" || !s.Connected || s.ToolCount != 2 {
			t.Errorf("after %s: %+v\nthe agent got %s", method, s, answer)
		}
	}
}

// The newest agents ask these first. They are about the endpoint, and that is the service: a server
// that knows them would bring the agent to listen there, and then no switch reaches it.
func TestQuestionsAboutTheEndpointStayHere(t *testing.T) {
	url, _, requests := scriptedServer(t, answers{})
	gateway := true
	m := webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url)})
	repo := m.Repos["web-app"]
	repo.Gateway = &gateway
	m.Repos["web-app"] = repo
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	signInto(t, d, client, "notion", url)
	asAgent(t, d, "notion", "tools/list", "{}")
	before := requests.Load()
	for _, path := range []string{"/mcp/r/web-app/s/notion", "/mcp/r/web-app/gateway"} {
		for _, method := range []string{"server/discover", "subscriptions/listen"} {
			req, err := http.NewRequest(http.MethodPost, d.ListenURL()+path, strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"`+method+`"}`))
			noErr(t, err)
			req.Header.Set("Authorization", "Bearer "+d.ownToken())
			resp, err := http.DefaultClient.Do(req)
			noErr(t, err)
			body, err := io.ReadAll(resp.Body)
			noErr(t, err)
			noErr(t, resp.Body.Close())
			if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "-32601") {
				t.Errorf("%s %s: %d %s", path, method, resp.StatusCode, body)
			}
		}
	}
	if n := requests.Load(); n != before {
		t.Errorf("the server got %d requests", n-before)
	}
	if s := serverStatus(t, client, "notion"); s.LastError != "" || !s.Connected {
		t.Errorf("%+v", s)
	}
}
