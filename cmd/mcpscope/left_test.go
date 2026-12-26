package main

import (
	"strings"
	"testing"
)

// A start over takes the repositories out of the settings, and their files kept the servers and the access token. No
// command named them.
func TestAStartOverNamesTheFilesThatStay(t *testing.T) {
	const (
		gone = "~/mobile-app is not connected any more, but its config files still have the servers and the access token of MCPScope."
		way  = "Remove them with: mcpscope adopt ~/mobile-app --slug mobile-app && mcpscope remove-repo mobile-app --clean"
	)
	home := testHome(t)
	saveFixture(t, home)
	t.Chdir(home)
	succeeds(t, "adopt mobile-app --servers notion")
	if out := succeeds(t, "audit mobile-app"); strings.Contains(out, gone) {
		t.Fatal(out)
	}
	succeeds(t, "init --empty --force", "  note: "+gone+" "+way+"\n")
	succeeds(t, "render", "  note: "+gone+" "+way+"\n")
	succeeds(t, "audit", gone, way, "1 warning")
	succeeds(t, "audit mobile-app", gone, way, "1 warning")
	if out, _ := captureRun(t, "doctor"); !strings.Contains(out, "config files  "+gone) || !strings.Contains(out, way) {
		t.Error(out)
	}
	for _, line := range strings.Split(strings.TrimPrefix(way, "Remove them with: "), " && ") {
		succeeds(t, strings.TrimPrefix(line, "mcpscope "))
	}
	if out := succeeds(t, "render"); strings.Contains(out, "note") {
		t.Error(out)
	}
	if text := readFile(t, "mobile-app/.git/info/exclude"); strings.Contains(text, "mcp") {
		t.Errorf("lines for Git stayed: %s", text)
	}
}
