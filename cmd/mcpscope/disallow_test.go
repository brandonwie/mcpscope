package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/daemon"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// serverScript is a small MCP server. It writes its process number into a file, and it ends with its
// input.
const serverScript = `echo $$ >> "$HOME/runs"
while read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([^,}]*\).*/\1/p')
  case $line in
  *'"initialize"'*) result='"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"local","version":"1"}' ;;
  *'"tools/list"'*) result='"tools":[{"name":"query","inputSchema":{"type":"object"}}]' ;;
  *) continue ;;
  esac
  printf '{"jsonrpc":"2.0","id":%s,"result":{%s}}\n' "$id" "$result"
done
`

// realService runs the service in this process, on a free port.
func realService(t *testing.T, home string) {
	t.Helper()
	path := filepath.Join(home, "manifest.json")
	d, err := daemon.New(daemon.Options{ManifestPath: path, StateDir: home, ListenAddr: "127.0.0.1:0", WorktreeWatchInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Shutdown(context.Background()) })
	m := readManifest(t, path)
	m.Broker.BaseURL = d.ListenURL()
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
}

func TestDisallowEndsTheCommand(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	realService(t, home)
	writeFile(t, filepath.Join(home, "server.sh"), serverScript)
	succeeds(t, "remove playwright")
	succeeds(t, "add playwright -- sh "+home+"/server.sh")
	attached := filepath.Join(home, "web-app", ".mcp.json")
	started := func() (pid int) {
		t.Helper()
		succeeds(t, "verify web-app playwright")
		runs := strings.Fields(readFile(t, filepath.Join(home, "runs")))
		pid, err := strconv.Atoi(runs[len(runs)-1])
		if err != nil || syscall.Kill(pid, 0) != nil {
			t.Fatalf("the service does not run the command: %v", runs)
		}
		return pid
	}
	ended := func(pid int) {
		t.Helper()
		for end := time.Now().Add(time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the command still runs")
			}
		}
	}
	for _, mode := range []string{"live", "daemon_managed"} {
		succeeds(t, "toggle web-app playwright on --exposure gateway --approve-stdio", "Agents reach it through the gateway at once")
		if mode == "daemon_managed" {
			m := readManifest(t, path)
			srv := m.Servers["playwright"]
			srv.StdioMode = mode
			m.Servers["playwright"] = srv
			m.Repos["web-app"].Servers["playwright"] = manifest.ServerToggle{Enabled: true}
			if err := manifest.Save(path, m); err != nil {
				t.Fatal(err)
			}
		}
		succeeds(t, "render")
		pid := started()
		succeeds(t, "disallow playwright", "The service may not run the command of playwright any more.\n",
			"  It was live in web-app. The agents start it themselves there now, in new sessions.\n")
		ended(pid)
		m := readManifest(t, path)
		if srv := m.Servers["playwright"]; srv.AllowDaemonStdio || srv.EffectiveStdioMode() != "shim" || m.Repos["web-app"].Servers["playwright"] != (manifest.ServerToggle{Enabled: true}) {
			t.Errorf("%s: the settings are %+v and %+v", mode, srv, m.Repos["web-app"])
		}
		if text := readFile(t, attached); !strings.Contains(text, "stdio-shim") {
			t.Errorf("%s: the agents do not start it themselves:\n%s", mode, text)
		}
	}
	res := decode[disallowReport](t, succeeds(t, "disallow playwright --json"))
	if res.Server != "playwright" || res.Allowed || res.ChangedRepos == nil || len(res.ChangedRepos) > 0 {
		t.Errorf("without a change it printed %+v", res)
	}
	succeeds(t, "disallow playwright", "The service had no permission to run the command of playwright, so nothing changed.")
	refuses(t, "disallow notion", "notion is a remote server, so the service runs no command for it")
	refuses(t, "disallow playwrigh", `Did you mean "playwright"?`)

	// No command stays behind when its server leaves MCPScope.
	succeeds(t, "toggle web-app playwright on --exposure gateway --approve-stdio")
	pid := started()
	succeeds(t, "remove playwright", "Removed playwright.")
	ended(pid)
}

// The settings change first. So a service that answers late has the change in the end, and the
// person hears about one that does not answer at all.
func TestDisallowWaitsForTheService(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	succeeds(t, "toggle web-app playwright on --exposure gateway --approve-stdio --no-render")
	defer func(short, long time.Duration) { switchTimeout, disallowTimeout = short, long }(switchTimeout, disallowTimeout)
	switchTimeout = 10 * time.Millisecond
	answer := make(chan struct{})
	var told atomic.Bool
	stop := fakeService(t, home, func(w http.ResponseWriter, r *http.Request) {
		told.Store(!readManifest(t, path).Servers["playwright"].AllowDaemonStdio)
		select {
		case <-answer:
			_, _ = io.WriteString(w, `{"success":true,"data":{}}`)
		case <-r.Context().Done():
		}
	})
	time.AfterFunc(20*switchTimeout, func() { close(answer) })
	res := decode[disallowReport](t, succeeds(t, "disallow playwright --json"))
	if !told.Load() || !slices.Equal(res.ChangedRepos, []string{"web-app"}) {
		t.Errorf("the service heard about the change: %v, and the report is %+v", told.Load(), res)
	}

	stop()
	succeeds(t, "toggle web-app playwright on --exposure gateway --approve-stdio --no-render")
	disallowTimeout = 50 * time.Millisecond
	fakeService(t, home, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	out, err := captureRun(t, "disallow", "playwright")
	if err == nil || !strings.Contains(err.Error(), "the command of playwright can still run, because the MCPScope service does not answer") {
		t.Errorf("a service that hangs: %v\n%s", err, out)
	}
	if readManifest(t, path).Servers["playwright"].AllowDaemonStdio {
		t.Error("the service would still have the permission after it starts again")
	}
}

// The permission is gone as soon as the settings have the change. So a program gets the report also with an
// error, and it says what can still run and which files are as before.
func TestDisallowWithAFolderThatCannotChange(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	succeeds(t, "toggle web-app playwright on --exposure gateway --approve-stdio")
	defer func(limit time.Duration) { disallowTimeout = limit }(disallowTimeout)
	disallowTimeout = 50 * time.Millisecond
	fakeService(t, home, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	readOnly(t, filepath.Join(home, "web-app"))
	out, err := captureRun(t, "disallow", "playwright", "--json")
	res := decode[disallowReport](t, out)
	if !strings.HasPrefix(res.StillRuns, "the command of playwright can still run, because the MCPScope service does not answer") {
		t.Errorf("about the service it says %q", res.StillRuns)
	}
	if !strings.HasPrefix(res.Outdated, "the settings changed, but not every config file did: web-app: ") {
		t.Errorf("about the files it says %q", res.Outdated)
	}
	if err == nil || err.Error() != res.StillRuns+"\n"+res.Outdated {
		t.Errorf("the error does not say both: %v", err)
	}
	if !slices.Equal(res.ChangedRepos, []string{"web-app"}) || readManifest(t, path).Servers["playwright"].AllowDaemonStdio {
		t.Errorf("the permission is still there: %+v", res)
	}
}

// Retrying `disallow <server>` after a stop between saving the manifest and rendering must
// finish updating drifted config files and remove leftover temporary files instead of reporting
// that nothing changed.
func TestDisallowRetryFinishesDriftedConfigAndTemp(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	m := readManifest(t, path)
	srv := m.Servers["playwright"]
	srv.AllowDaemonStdio = true
	srv.StdioMode = "daemon_managed"
	m.Servers["playwright"] = srv
	m.Repos["web-app"].Servers["playwright"] = manifest.ServerToggle{Enabled: true}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "render --repo web-app")

	// Simulate a stop right after manifest.Save cleared AllowDaemonStdio/StdioMode, while
	// .mcp.json and .codex/config.toml still point to the HTTP daemon URL and a temp file remains.
	m = readManifest(t, path)
	srv = m.Servers["playwright"]
	srv.AllowDaemonStdio = false
	srv.StdioMode = ""
	m.Servers["playwright"] = srv
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(home, "web-app", ".codex", ".mcpscope-12345.tmp")
	writeFile(t, tmp, "partial")

	out := succeeds(t, "disallow playwright", "The service may not run the command of playwright any more.")
	if strings.Contains(out, "nothing changed") {
		t.Fatalf("retry reported nothing changed: %s", out)
	}
	for _, rel := range []string{".mcp.json", ".codex/config.toml"} {
		text := readFile(t, filepath.Join(home, "web-app", rel))
		if strings.Contains(text, "/mcp/r/web-app/s/playwright") || !strings.Contains(text, "stdio-shim") {
			t.Errorf("stale daemon config remained in %s:\n%s", rel, text)
		}
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Errorf("leftover temp file still exists: %v", err)
	}
	// A subsequent retry with clean files reports nothing changed.
	succeeds(t, "disallow playwright", "The service had no permission to run the command of playwright, so nothing changed.")
}

// `disallow <server>` when the server never had daemon permission must not repair unrelated
// repository drift (such as a deleted .mcp.json) or falsely report changed_repos.
func TestDisallowNeverAllowedDoesNotRepairUnrelatedDrift(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	m := readManifest(t, path)
	m.Repos["web-app"].Servers["playwright"] = manifest.ServerToggle{Enabled: true}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "render --repo web-app")

	// Delete .mcp.json to create unrelated drift while playwright never had daemon permission.
	mcpPath := filepath.Join(home, "web-app", ".mcp.json")
	if err := os.Remove(mcpPath); err != nil {
		t.Fatal(err)
	}
	out := succeeds(t, "disallow playwright", "The service had no permission to run the command of playwright, so nothing changed.")
	if strings.Contains(out, "It was live in") {
		t.Fatalf("falsely reported live repo change: %s", out)
	}
	if _, err := os.Stat(mcpPath); !os.IsNotExist(err) {
		t.Fatalf("disallow recreated unrelated deleted .mcp.json (err=%v)", err)
	}
}
