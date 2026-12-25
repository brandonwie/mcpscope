package failure

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLastWords(t *testing.T) {
	log := filepath.Join(t.TempDir(), "daemon.log")
	if got := LastWords(log); got != "" {
		t.Errorf("without a log: %q", got)
	}
	const ran, failed = "mcpscope service 0.4.0 listens on http://127.0.0.1:8787\n", "mcpscope: another program has the address\n"
	for text, want := range map[string]string{
		"":              "",
		ran:             "",
		ran + failed:    "another program has the address",
		failed + ran:    "",
		failed + failed: "another program has the address",
		ran + "2026/12/25 12:00:00 sync web-app: no such file\n": "",
		strings.Repeat(ran, 1000) + failed:                       "another program has the address",
		"mcpscope: \x1b[2Jbad\n":                                 Clean("\x1b[2Jbad"),
	} {
		if err := os.WriteFile(log, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := LastWords(log); got != want {
			t.Errorf("%.60q: %q, want %q", text, got, want)
		}
	}
}
