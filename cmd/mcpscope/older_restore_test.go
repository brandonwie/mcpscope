package main

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Between two connects the owner writes a server into the file, and the second one takes it over. The restore of the first
// one leads to it, whether the second one reached its end or not.
func TestRestoreTheOlderOfTwoConnects(t *testing.T) {
	const own, file = `"linear": {"type": "http", "url": "https://linear.example.com/mcp", "headers": {"X-Own": "key-1"}}`, "api-server/.mcp.json"
	for name, stopped := range map[string]bool{"both are complete": false, "the second one was stopped": true} {
		t.Run(name, func(t *testing.T) {
			home := testHome(t)
			saveFixture(t, home)
			t.Chdir(home)
			first := restoreID(t, succeeds(t, "adopt api-server --servers notion"))
			writeFile(t, file, strings.Replace(readFile(t, file), `"mcpServers": {`, `"mcpServers": {`+own+`,`, 1))
			second := restoreID(t, succeeds(t, "adopt api-server --servers linear --takeover-foreign"))
			if text := readFile(t, file); strings.Contains(text, "key-1") {
				t.Fatalf("the takeover left the server of the owner: %s", text)
			}
			if stopped {
				receipt := filepath.Join(home, "backups", second, "receipt.json")
				writeFile(t, receipt, regexp.MustCompile(`"completed_at": "[^"]*"`).ReplaceAllString(readFile(t, receipt), `"completed_at": ""`))
				back := succeeds(t, "restore "+first, "Put api-server back", "the server linear in ~/"+file+". After an undo of this change, `mcpscope restore "+second+"` brings it back.\n")
				_, undo, _ := strings.Cut(back, "Undo with: ")
				succeeds(t, "restore "+restoreID(t, undo))
			} else {
				succeeds(t, "restore "+first, "Put api-server back", "the server linear in ~/"+file+". Bring it back with: mcpscope restore "+second+"\n")
			}
			succeeds(t, "restore "+second, "Put api-server back")
			if text := readFile(t, file); !strings.Contains(text, "key-1") || strings.Contains(text, "notion") != stopped {
				t.Errorf("got %s", text)
			}
		})
	}
}
