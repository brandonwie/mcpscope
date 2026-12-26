package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// An agent can show a person the name that comes from the server, as in "Used linear (MCPScope)
// integration". So the address of one server says which one it is, and the gateway stays MCPScope.
func TestTheNameOfAServerForAnAgent(t *testing.T) {
	on := manifest.ServerToggle{Enabled: true}
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{
			"linear": {Transport: "http", URL: "https://linear.invalid/mcp", BrokerID: "linear-id"},
			"figma":  remoteServer("https://figma.invalid/mcp"),
		},
		Repos: map[string]manifest.RepoConfig{"web-app": {Path: "/tmp/web-app", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{
			"linear": on, "figma": {Enabled: true, Exposure: "gateway"},
		}}},
	})
	for _, tc := range []struct{ path, agent, protocol, name, title string }{
		{"s/linear-id", "codex-mcp-client", "2025-11-25", "linear (MCPScope)", "linear (MCPScope)"},
		{"s/linear-id", "claude-code", "2025-06-18", "linear (MCPScope)", "linear (MCPScope)"},
		{"s/linear-id", "claude-code", "2025-03-26", "linear (MCPScope)", ""},
		{"s/linear-id", "claude-code", "2024-11-05", "linear (MCPScope)", ""},
		{"gateway", "claude-code", "2025-11-25", "mcpscope", ""},
		// `mcpscope verify` of an older version knows only this name.
		{"s/linear-id", "mcpscope-verify", "2025-11-25", "mcpscope", ""},
	} {
		resp, err := postMCP(d.ListenURL()+"/mcp/r/web-app/"+tc.path, d.localToken, strings.NewReader(fmt.Sprintf(
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":%q,"capabilities":{},"clientInfo":{"name":%q,"version":"1"}}}`, tc.protocol, tc.agent)))
		noErr(t, err)
		var reply struct {
			Result struct {
				ProtocolVersion string
				ServerInfo      struct{ Name, Title string }
			}
		}
		noErr(t, json.NewDecoder(resp.Body).Decode(&reply))
		resp.Body.Close()
		if got := reply.Result; got.ProtocolVersion != tc.protocol || got.ServerInfo.Name != tc.name || got.ServerInfo.Title != tc.title {
			t.Errorf("%s for %s with %s: %+v, want the name %q and the title %q", tc.path, tc.agent, tc.protocol, got, tc.name, tc.title)
		}
	}
}
