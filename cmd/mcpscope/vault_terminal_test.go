//go:build darwin || linux

package main

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/onboard"
)

// terminal is a terminal window with a command in it.
type terminal struct {
	keyboard, inside *os.File
	command          *runningCommand

	mu    sync.Mutex
	shown strings.Builder
}

func runInTerminal(t *testing.T, args ...string) *terminal {
	t.Helper()
	window, inside := openPTY(t)
	w := &terminal{keyboard: window, inside: inside}
	cmd := commandProcess(args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inside, inside, inside
	w.command = launch(t, cmd)
	go func() {
		buf := make([]byte, 1024)
		for {
			n, err := window.Read(buf)
			if err != nil {
				return
			}
			w.mu.Lock()
			w.shown.Write(buf[:n])
			w.mu.Unlock()
		}
	}()
	return w
}

func (w *terminal) screen() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.shown.String()
}

func (w *terminal) waitFor(t *testing.T, text string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !strings.Contains(w.screen(), text); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the terminal does not show %q:\n%s", text, w.screen())
		}
	}
}

func TestVaultAsksInATerminal(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	url, ref := readManifest(t, path).Servers["sentry"].URL, onboard.HeaderRef("sentry", "X-Org-Key")
	for _, tc := range []struct {
		about, typed string
		stopped      bool
		code         int
	}{
		{"Ctrl-C", "private", true, 1},
		{"a key", "private-value\n", false, 0},
	} {
		w := runInTerminal(t, "vault", "set-header", "sentry", "X-Org-Key", "--value-stdin")
		w.waitFor(t, "Key for the header X-Org-Key of sentry")
		if _, err := w.keyboard.WriteString(tc.typed); err != nil {
			t.Fatal(err)
		}
		if tc.stopped {
			_ = w.command.cmd.Process.Signal(os.Interrupt)
		}
		if code := w.command.exitCode(t); code != tc.code {
			t.Errorf("%s: exit %d, want %d:\n%s", tc.about, code, tc.code, w.screen())
		}
		if strings.Contains(w.screen(), "private") {
			t.Errorf("%s: the terminal shows the key:\n%s", tc.about, w.screen())
		}
		if key, stored := keyStore(t, home).GetHeader(ref, url); stored != (tc.code == 0) || stored && key != "private-value" {
			t.Errorf("%s: stored %v %q", tc.about, stored, key)
		}
		settings := exec.Command("stty", "-a")
		settings.Stdin = w.inside
		if out, err := settings.Output(); err != nil || !slices.Contains(strings.Fields(string(out)), "echo") {
			t.Errorf("%s: the terminal does not show the typing any more: %v\n%s", tc.about, err, out)
		}
	}
	w := runInTerminal(t, "vault", "set-header", "sentr", "X-Org-Key", "--value-stdin")
	if code := w.command.exitCode(t); code != 1 {
		t.Errorf("a server that is not there: exit %d", code)
	}
	w.waitFor(t, `Did you mean "sentry"?`)
}

// add takes no key from its arguments, so in a terminal it asks for one.
func TestAddAsksInATerminal(t *testing.T) {
	home := testHome(t)
	w := runInTerminal(t, "add", "notion", "https://notion.example.com/mcp", "--key-header", "X-Api-Key")
	w.waitFor(t, "Key for the header X-Api-Key of notion (it stays hidden): ")
	if _, err := w.keyboard.WriteString("private-value\n"); err != nil {
		t.Fatal(err)
	}
	if code := w.command.exitCode(t); code != 0 {
		t.Errorf("exit %d", code)
	}
	w.waitFor(t, "Added notion. Its key is in the encrypted vault.")
	if strings.Contains(w.screen(), "private") {
		t.Errorf("the terminal shows the key:\n%s", w.screen())
	}
	if key, _ := keyStore(t, home).GetHeader(onboard.HeaderRef("notion", "X-Api-Key"), "https://notion.example.com/mcp"); key != "private-value" {
		t.Errorf("the stored key is %q", key)
	}
}

// A no changes nothing, and neither does another word or the Enter key alone.
func TestTrustAsksInATerminal(t *testing.T) {
	_, config := codexHome(t, trustEntry("WEB", "untrusted"))
	before := readFile(t, config)
	for _, tc := range []struct {
		typed   string
		stopped bool
		code    int
		says    string
	}{
		{"", true, 1, "stopped, and nothing changed"},
		{"\n", false, 0, "Nothing changed."},
		{"n\n", false, 0, "Nothing changed."},
		{"Y\n", false, 0, "Codex trusts ~/web-app now"},
	} {
		w := runInTerminal(t, "trust", "web-app")
		w.waitFor(t, "Go on? (y/N) ")
		if _, err := w.keyboard.WriteString(tc.typed); err != nil {
			t.Fatal(err)
		}
		if tc.stopped {
			_ = w.command.cmd.Process.Signal(os.Interrupt)
		}
		if code := w.command.exitCode(t); code != tc.code {
			t.Errorf("%q: exit %d, want %d:\n%s", tc.typed, code, tc.code, w.screen())
		}
		w.waitFor(t, tc.says)
		for _, want := range []string{"~/web-app", codexMeans, "You told Codex before not to trust it."} {
			if !strings.Contains(w.screen(), want) {
				t.Errorf("%q: the terminal does not show %q:\n%s", tc.typed, want, w.screen())
			}
		}
		if changed := readFile(t, config) != before; changed != (tc.typed == "Y\n") {
			t.Errorf("%q: %s", tc.typed, readFile(t, config))
		}
	}
	hasBackups(t, 1)
}
