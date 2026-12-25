//go:build darwin || linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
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

// whileItAsks starts a command that asks for something, makes a change while the question is open, and then
// types the answer.
func whileItAsks(t *testing.T, line, question string, change func(), answer string) *terminal {
	t.Helper()
	w := runInTerminal(t, strings.Fields(line)...)
	w.waitFor(t, question)
	change()
	if _, err := w.keyboard.WriteString(answer); err != nil {
		t.Fatal(err)
	}
	return w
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
		{"a blank", " \n", false, 1},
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

// Another program can change the settings while the question is open. A person types the key for the address
// that the server had before, so no other one gets it.
func TestAKeyIsForTheServerOfTheQuestion(t *testing.T) {
	const sentry, setHeader = "https://sentry.example.com/mcp", "vault set-header sentry X-Api-Key --value-stdin"
	at := func(url string) manifest.ServerConfig {
		return manifest.ServerConfig{Transport: "http", URL: url, AuthTier: "vaulted_header", Headers: map[string]string{"X-Api-Key": onboard.HeaderRef("sentry", "X-Api-Key")}}
	}
	for _, tc := range []struct {
		about, line, name string
		now               manifest.ServerConfig // what the settings have under this name when the key comes
		code              int
		says              string
	}{
		{"another address", setHeader, "sentry", at("https://sentry.example.org/mcp"), 1,
			"sentry got another address in the meantime, https://sentry.example.org/mcp in place of " + sentry + ", so nothing changed. If the key is for the new one, run the command again"},
		{"no server", setHeader, "sentry", manifest.ServerConfig{}, 1, `MCPScope has no server named "sentry"`},
		{"a local server", setHeader, "sentry", manifest.ServerConfig{Transport: "stdio", Command: "npx"}, 1, "sentry runs on this computer"},
		{"a sign-in", setHeader, "sentry", manifest.ServerConfig{Transport: "http", URL: sentry, OAuth: &manifest.OAuthConfig{ClientID: "x"}}, 1, "add --confirm sign-in"},
		{"the same address", setHeader, "sentry", at("https://SENTRY.example.com:443/mcp"), 0, "Stored the X-Api-Key header of sentry"},
		{"a name that is taken", "add figma https://figma.example.com/mcp --key-header X-Api-Key", "figma", at("https://figma.example.org/mcp"), 1,
			"figma is already in MCPScope (https://figma.example.org/mcp)"},
	} {
		t.Run(tc.about, func(t *testing.T) {
			home := testHome(t)
			path := saveFixture(t, home)
			w := whileItAsks(t, tc.line, "Key for the header X-Api-Key of "+tc.name, func() {
				m := readManifest(t, path)
				if m.Servers[tc.name] = tc.now; tc.now.Transport == "" {
					delete(m.Servers, tc.name)
				}
				if err := manifest.Save(path, m); err != nil {
					t.Fatal(err)
				}
			}, "private-value\n")
			if code := w.command.exitCode(t); code != tc.code {
				t.Errorf("exit %d, want %d:\n%s", code, tc.code, w.screen())
			}
			for _, url := range []string{sentry, "https://figma.example.com/mcp", tc.now.URL} {
				key, _ := keyStore(t, home).GetHeader(onboard.HeaderRef(tc.name, "X-Api-Key"), url)
				if stored := tc.code == 0 && !strings.Contains(url, "figma"); (key != "") != stored {
					t.Errorf("the key store has %q for %q", key, url)
				}
			}
			if now := readManifest(t, path).Servers[tc.name]; tc.code != 0 && !reflect.DeepEqual(now, tc.now) {
				t.Errorf("the settings changed: %+v", now)
			}
			w.waitFor(t, tc.says)
		})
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

// Codex can get another answer while the question is open, also for the folder of a worktree. The yes was not
// for that.
func TestTrustIsForTheQuestion(t *testing.T) {
	const changed = "the settings of Codex changed while the question was open, so nothing changed here. Run the command again"
	for _, tc := range []struct {
		about, before, now string // the settings of Codex, before the question and with the answer
		code               int
		says               string
	}{
		{"a no", codexModel, trustEntry("WEB", "untrusted"), 1, changed},
		{"a no in the worktree", trustEntry("WEB", "untrusted"), trustEntry("WEB", "untrusted") + trustEntry("WEB-fix", "untrusted"), 1, changed},
		{"no settings", codexModel, "", 1, changed},
		{"a yes", codexModel, trustEntry("WEB", "trusted"), 0, "Codex uses the settings of web-app already, so nothing changed."},
	} {
		t.Run(tc.about, func(t *testing.T) {
			home, config := codexHome(t, tc.before)
			web := filepath.Join(home, "web-app")
			addWorktree(t, web, web+"-fix")
			now := strings.ReplaceAll(tc.now, "WEB", web)
			w := whileItAsks(t, "trust "+web+"-fix", "Go on? (y/N) ", func() {
				if err := os.Remove(config); err != nil {
					t.Fatal(err)
				}
				if now != "" {
					writeFile(t, config, now)
				}
			}, "y\n")
			if code := w.command.exitCode(t); code != tc.code {
				t.Errorf("exit %d, want %d:\n%s", code, tc.code, w.screen())
			}
			if got, _ := os.ReadFile(config); string(got) != now {
				t.Errorf("the settings of Codex changed:\n%s", got)
			}
			hasBackups(t, 0)
			w.waitFor(t, tc.says)
		})
	}
}
