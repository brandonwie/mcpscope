package renderer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A Codex that runs already reads its file in a new worktree at once. So the first file has to turn a server on too
// that the own settings of Codex turn off.
func TestTheFirstFileOfCodexTurnsAServerOn(t *testing.T) {
	w := withNewWorktree(t)
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	var name string
	for name = range w.m.Repos["web-app"].Servers {
		break
	}
	w.owner(filepath.Join(home, "config.toml"), "[mcp_servers."+name+"]\nenabled = false\n")
	b := w.begin(nil)
	text, err := os.ReadFile(filepath.Join(w.folder, ".codex", "config.toml"))
	if b == nil || err != nil || !strings.Contains(string(text), "[mcp_servers."+name+"]\nenabled = true\n") {
		t.Fatalf("%v %v\n%s", b, err, text)
	}
	w.render(Options{Begun: []*Begun{b}})
	if again, _ := os.ReadFile(filepath.Join(w.folder, ".codex", "config.toml")); string(again) != string(text) {
		t.Errorf("the next pass writes the file again:\n%s", again)
	}
}
