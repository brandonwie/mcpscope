package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// whileLocked starts the commands while another writer holds the manifest lock. That writer
// read the manifest before they started, and it saves its change after them.
func whileLocked(t *testing.T, path string, change func(), lines ...[]string) []*runningCommand {
	t.Helper()
	var running []*runningCommand
	if err := manifest.WithLock(path, func() error {
		for _, args := range lines {
			running = append(running, launch(t, commandProcess(args...)))
		}
		time.Sleep(500 * time.Millisecond)
		for _, r := range running {
			select {
			case <-r.ended:
				t.Errorf("%v did not wait for the other writer: %s", r.cmd.Args[1:], r.stderr.String())
			default:
			}
		}
		change()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return running
}

func TestWritersKeepEachOthersChanges(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	t.Setenv("TEST_KEY", "private-value")
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers":{"figma":{"url":"https://figma.example.com/mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	other := readManifest(t, path)
	running := whileLocked(t, path, func() {
		srv := other.Servers["github"]
		srv.Notes = "changed by the other writer"
		other.Servers["github"] = srv
		if err := manifest.Save(path, other); err != nil {
			t.Error(err)
		}
	},
		[]string{"add-repo", filepath.Join(home, "api-server"), "--no-render"},
		[]string{"adopt", filepath.Join(home, "mobile-app")},
		[]string{"remove-repo", "docs-site"},
		[]string{"toggle", "web-app", "notion", "on", "--no-render"},
		[]string{"vault", "set-header", "sentry", "X-Org-Key", "--from-env", "TEST_KEY"},
		[]string{"onboard", "--apply", "--servers", "figma"},
		[]string{"render"}, // it writes config files, which must fit the newest manifest
	)
	for _, r := range running {
		// No service runs in this test, and that is not a problem to report. On a slow computer the last ones say that they wait.
		code, said := r.exitCode(t), strings.ReplaceAll(r.stderr.String(), "Another mcpscope command changes the settings. Waiting for it.\n", "")
		if code != 0 || said != "" {
			t.Errorf("%v: exit %d, stderr %q", r.cmd.Args[1:], code, said)
		}
	}
	m := readManifest(t, path)
	_, added := m.Repos["api-server"]
	_, adopted := m.Repos["mobile-app"]
	_, kept := m.Repos["docs-site"]
	_, imported := m.Servers["figma"]
	for what, ok := range map[string]bool{
		"the other writer": m.Servers["github"].Notes != "",
		"add-repo":         added,
		"adopt":            adopted,
		"remove-repo":      !kept,
		"toggle":           m.Repos["web-app"].Servers["notion"].Enabled,
		"vault":            m.Servers["sentry"].Headers["X-Org-Key"] != "",
		"onboard":          imported,
	} {
		if !ok {
			t.Errorf("the change of %s is lost", what)
		}
	}
}

func TestOnlyOneCommandCreatesTheManifest(t *testing.T) {
	home := testHome(t)
	path := filepath.Join(home, "manifest.json")
	b3 := filepath.Join(home, "b3.json")
	if err := os.WriteFile(b3, []byte(`{"servers":{"linear":{"transport":"http","url":"https://linear.example.com/mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	running := whileLocked(t, path, func() {
		m := newManifest()
		m.Servers["github"] = manifest.ServerConfig{Transport: "http", URL: "https://github.example.com/mcp"}
		if err := manifest.Save(path, m); err != nil {
			t.Error(err)
		}
	}, []string{"init"}, []string{"import-b3", b3})
	for _, r := range running {
		if code := r.exitCode(t); code != 1 || !strings.Contains(r.stderr.String(), "with 0 repositories and 1 server") {
			t.Errorf("%v: exit %d, stderr %q", r.cmd.Args[1:], code, r.stderr.String())
		}
	}
	if m := readManifest(t, path); len(m.Servers) != 1 || m.Servers["github"].URL == "" {
		t.Errorf("a command replaced the manifest that was already there: %v", m.Servers)
	}
}

func TestWritersTellTheRunningService(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	t.Setenv("TEST_KEY", "private-value")
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers":{"figma":{"url":"https://figma.example.com/mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	b3 := filepath.Join(home, "b3.json")
	if err := os.WriteFile(b3, []byte(`{"servers":{"linear":{"transport":"http","url":"https://linear.example.com/mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var (
		mu    sync.Mutex
		saw   *manifest.Manifest // what the service reads when it is told
		calls []string
	)
	fakeService(t, home, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if r.Method == http.MethodPost {
			m, err := manifest.Load(path)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			saw, calls = m, append(calls, r.URL.Path)
			mu.Unlock()
		}
		_, _ = io.WriteString(w, `{"success":true,"data":{}}`)
	})
	const reload = "/api/v1/reload"
	for _, tc := range []struct {
		line string
		call string
		done func(m *manifest.Manifest) bool
	}{
		{"add-repo " + home + "/api-server --no-render", reload, func(m *manifest.Manifest) bool { return m.Repos["api-server"].Path != "" }},
		{"adopt " + home + "/mobile-app", reload, func(m *manifest.Manifest) bool { return m.Repos["mobile-app"].Path != "" }},
		{"restore BACKUP", reload, func(m *manifest.Manifest) bool { return m.Repos["mobile-app"].Path == "" }},
		{"remove-repo docs-site --clean", reload, func(m *manifest.Manifest) bool { return m.Repos["docs-site"].Path == "" }},
		{"add figma https://figma.example.com/mcp", reload, func(m *manifest.Manifest) bool { return m.Servers["figma"].URL != "" }},
		{"remove figma", reload, func(m *manifest.Manifest) bool { return m.Servers["figma"].URL == "" }},
		{"agents claude --repo web-app", reload, func(m *manifest.Manifest) bool { return len(m.Repos["web-app"].Vendors) == 1 }},
		{"render --repo web-app", reload, func(m *manifest.Manifest) bool { return len(m.Repos["web-app"].Vendors) == 1 }},
		{"toggle web-app playwright on --exposure gateway --approve-stdio", "/api/v1/repos/web-app/servers/playwright/enable", func(m *manifest.Manifest) bool { return m.Servers["playwright"].AllowDaemonStdio }},
		{"disallow playwright", reload, func(m *manifest.Manifest) bool { return !m.Servers["playwright"].AllowDaemonStdio }},
		{"off playwright --remove --repo web-app", reload, func(m *manifest.Manifest) bool { return len(m.Repos["web-app"].Servers) == 1 }},
		// This call makes the service read the manifest again, and it also applies the switch.
		{"toggle web-app notion on", "/api/v1/repos/web-app/servers/notion/enable", func(m *manifest.Manifest) bool { return m.Repos["web-app"].Servers["notion"].Enabled }},
		{"toggle web-app github on", reload, func(m *manifest.Manifest) bool { return m.Repos["web-app"].Servers["github"].Enabled }},
		{"vault set-header sentry X-Org-Key --from-env TEST_KEY", reload, func(m *manifest.Manifest) bool { return m.Servers["sentry"].Headers["X-Org-Key"] != "" }},
		{"vault clear-headers sentry", reload, func(m *manifest.Manifest) bool { return true }},
		{"onboard --apply --servers figma", reload, func(m *manifest.Manifest) bool { return m.Servers["figma"].URL != "" }},
		{"import-b3 " + b3 + " --force", reload, func(m *manifest.Manifest) bool { return len(m.Servers) == 1 }},
		{"init --empty --force", reload, func(m *manifest.Manifest) bool { return len(m.Servers) == 0 }},
	} {
		line := tc.line
		if strings.Contains(line, "BACKUP") {
			records, err := os.ReadDir(manifest.BackupsDir(home))
			if err != nil || len(records) != 3 { // the first one is .gitignore
				t.Fatal(records, err)
			}
			line = strings.Replace(line, "BACKUP", records[2].Name(), 1) // the newest
		}
		mu.Lock()
		saw, calls = nil, nil
		mu.Unlock()
		if out, err := captureRun(t, strings.Fields(line)...); err != nil {
			t.Errorf("%s: %v\n%s", tc.line, err, out)
		}
		mu.Lock()
		if len(calls) != 1 || calls[0] != tc.call || !tc.done(saw) {
			t.Errorf("%s: the service got %v, want one %s after the change", tc.line, calls, tc.call)
		}
		mu.Unlock()
	}
	mu.Lock()
	calls = nil
	mu.Unlock()
	if _, err := captureRun(t, "render", "--repo", "no-such-repo"); err == nil {
		t.Error("render --repo no-such-repo succeeded")
	}
	mu.Lock()
	if len(calls) != 0 {
		t.Errorf("failed render told the service: %v", calls)
	}
	mu.Unlock()
}
