package daemon

import (
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// Codex must not keep the tools of a server for the next chat: the server can be off by then.
func TestCodexKeepsNoToolList(t *testing.T) {
	url, _, _ := scriptedServer(t, answers{})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url)}))
	signInto(t, d, client, "notion", url)
	const first = `{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"codex-mcp-client","version":"0"}}`
	if answer := asAgent(t, d, "notion", "initialize", first); !strings.Contains(answer, `"codex/tool-catalog-cache":{"cacheable":false}`) {
		t.Errorf("the answer lets Codex keep the tools: %s", answer)
	}
}
