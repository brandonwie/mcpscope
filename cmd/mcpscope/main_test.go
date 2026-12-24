package main

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/daemon"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	_ "github.com/brandonwie/mcpscope/internal/testenv"
	"github.com/brandonwie/mcpscope/internal/version"
)

// TestMain keeps every test away from the settings and the service of this computer. With
// MCPSCOPE_TEST_MAIN set it is the command itself, for tests that need a real process.
func TestMain(m *testing.M) {
	refuse := func(args ...string) error { return fmt.Errorf("a test called a tool of this computer: %v", args) }
	launchctl, systemctl = refuse, refuse
	openApp = refuse
	appFolders = []string{"$HOME/Applications"} // HOME is a temporary folder
	useStream()
	if os.Getenv("MCPSCOPE_TEST_MAIN") != "" {
		main()
	}
	home, err := os.MkdirTemp("/tmp", "mcp-home-") // short, because a socket path has a limit
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	for _, name := range []string{"MCPSCOPE_HOME", "MCPSCOPE_STATE_DIR", "MCPSCOPE_MANIFEST", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "XDG_CONFIG_HOME"} {
		os.Unsetenv(name)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// commandProcess returns this test binary as the real command.
func commandProcess(args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "MCPSCOPE_TEST_MAIN=1")
	return cmd
}

func captureRun(t *testing.T, args ...string) (string, error) {
	t.Helper()
	origOut := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	read := make(chan string, 1)
	go func() { // while the command runs, because a full pipe would block it
		out, _ := io.ReadAll(r)
		read <- string(out)
	}()
	runErr := run(args)
	_ = w.Close()
	os.Stdout = origOut
	out := <-read
	_ = r.Close()
	return out, runErr
}

func TestCLIEndToEndWorkflow(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("MCPSCOPE_HOME", filepath.Join(tmp, "home"))
	manifestPath := filepath.Join(tmp, "manifest.json")

	// Admin traffic must reach the mock exclusively over its Unix socket.
	var killed atomic.Bool
	dir, err := os.MkdirTemp("/tmp", "mcp-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "cli.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	ts := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/v1/repos/sample/servers/notion/"):
			var body struct{ Exposure string }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || (body.Exposure != "gateway" && body.Exposure != "native") {
				t.Error("missing exposure", err)
			}
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/healthz":
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/api/v1/servers" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"servers": []map[string]any{
						{"id": "notion", "name": "notion", "enabled": !killed.Load(), "connected": !killed.Load(), "authenticated": true, "oauth_status": "authenticated", "tool_count": 4},
					},
				},
			})
		case r.URL.Path == "/api/v1/servers/notion/disable":
			killed.Store(true)
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/api/v1/servers/notion/enable":
			killed.Store(false)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	})}
	go ts.Serve(ln)
	defer ts.Close()

	// Create a temp git repo + nested worktree
	repoDir := filepath.Join(tmp, "sample-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repoDir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", "README.md"},
		{"commit", "-m", "init"},
		{"worktree", "add", "-b", "wt1", filepath.Join(repoDir, ".worktrees", "wt1")},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repoDir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}

	// Isolate CODEX_HOME and CLAUDE_CONFIG_DIR so doctor never touches real home profiles
	fakeCodexHome := filepath.Join(tmp, "codex-home")
	fakeClaudeDir := filepath.Join(tmp, "claude-dir")
	_ = os.MkdirAll(fakeCodexHome, 0o755)
	_ = os.MkdirAll(fakeClaudeDir, 0o755)
	_ = os.WriteFile(filepath.Join(fakeCodexHome, "config.toml"), []byte("# empty\n"), 0o600)
	_ = os.WriteFile(filepath.Join(fakeClaudeDir, "mcp-needs-auth-cache.json"), []byte(`{"notion":{"timestamp":123}}`), 0o600)
	t.Setenv("CODEX_HOME", fakeCodexHome)
	t.Setenv("CLAUDE_CONFIG_DIR", fakeClaudeDir)

	// 1. init
	if _, err := captureRun(t, "init", "--manifest", manifestPath); err != nil {
		t.Fatalf("init failed: %v", err)
	}
	// Point the manifest at the admin socket.
	raw, _ := os.ReadFile(manifestPath)
	rawStr := strings.ReplaceAll(string(raw), "$HOME/.mcpscope/run/mcpscope.sock", socket)
	_ = os.WriteFile(manifestPath, []byte(rawStr), 0o600)

	// 2. add-repo (trailing flags test!)
	addOut, err := captureRun(t, "add-repo", repoDir, "--slug", "sample", "--servers", "notion", "--manifest", manifestPath, "--json")
	if err != nil {
		t.Fatalf("add-repo failed: %v\n%s", err, addOut)
	}

	// 3. render --check must pass immediately
	if out, err := captureRun(t, "render", "--check", "--manifest", manifestPath, "--json"); err != nil {
		t.Fatalf("render --check failed: %v\n%s", err, out)
	}

	// A live toggle must leave the already rendered attachment untouched.
	before, err := os.Stat(filepath.Join(repoDir, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	togOut, err := captureRun(t, "toggle", "sample", "notion", "off", "--manifest", manifestPath, "--json")
	if err != nil {
		t.Fatalf("toggle failed: %v\n%s", err, togOut)
	}
	if !strings.Contains(togOut, `"applies_to": "live"`) {
		t.Errorf("expected applies_to=live, got:\n%s", togOut)
	}

	after, err := os.Stat(filepath.Join(repoDir, ".mcp.json"))
	if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("live toggle changed repo file")
	}
	for _, tc := range []struct{ state, flag, want, applies string }{
		{"on", "gateway", "gateway", "live"},
		{"off", "", "gateway", "live"},
		{"on", "native", "native", "new_sessions"},
	} {
		args := []string{"toggle", "sample", "notion", tc.state, "--manifest", manifestPath, "--json"}
		if tc.flag != "" {
			args = append(args, "--exposure", tc.flag)
		}
		out, err := captureRun(t, args...)
		var result struct {
			Exposure string
			Applies  string `json:"applies_to"`
		}
		if err != nil || json.Unmarshal([]byte(out), &result) != nil || result.Exposure != tc.want || result.Applies != tc.applies {
			t.Fatalf("%+v: %s %v", tc, out, err)
		}
	}
	if _, err := captureRun(t, "toggle", "sample", "notion", "on", "--manifest", manifestPath, "--exposure", "both"); err == nil {
		t.Fatal("accepted invalid exposure")
	}
	// 5. kill switch ON -> broker reports killed=true without modifying git repo
	killOut, err := captureRun(t, "kill", "notion", "on", "--manifest", manifestPath, "--json")
	if err != nil || !strings.Contains(killOut, `"killed": true`) {
		t.Fatalf("kill on failed: err=%v out=%s", err, killOut)
	}

	// 6. status --json reports broker_reachable=true, catalog, and repos
	statOut, err := captureRun(t, "status", "--manifest", manifestPath, "--json")
	if err != nil {
		t.Fatalf("status failed: %v", err)
	}
	var statDoc map[string]any
	if err := json.Unmarshal([]byte(statOut), &statDoc); err != nil {
		t.Fatalf("status JSON invalid: %v\n%s", err, statOut)
	}
	if !strings.Contains(statOut, `"gateway_enabled": true`) || !strings.Contains(statOut, `"exposure": "native"`) {
		t.Fatal(statOut)
	}
	if statDoc["broker_reachable"] != true {
		t.Fatalf("expected broker_reachable=true, got %v", statDoc["broker_reachable"])
	}

	// 7. doctor --json warns on missing Codex trust rows AND stale Claude needs-auth cache
	docOut, err := captureRun(t, "doctor", "--manifest", manifestPath, "--json")
	if err != nil {
		t.Fatalf("doctor failed unexpectedly: %v\n%s", err, docOut)
	}
	if !strings.Contains(docOut, "missing realpath trust_level") {
		t.Errorf("expected doctor to warn on missing Codex realpath trust rows, got:\n%s", docOut)
	}
	if !strings.Contains(docOut, "mcp-needs-auth-cache.json") {
		t.Errorf("expected doctor to warn on stale Claude needs-auth cache, got:\n%s", docOut)
	}

	// Toggle --no-render on a newly promoted native server must NOT falsely report applies_to=live.
	mDoc, err := manifest.Load(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	mDoc.Servers["extra"] = manifest.ServerConfig{Transport: "http", URL: "https://extra.example.com/mcp", BrokerID: "extra", AuthTier: "broker"}
	if err := manifest.Save(manifestPath, mDoc); err != nil {
		t.Fatal(err)
	}
	noRenderOut, err := captureRun(t, "toggle", "sample", "extra", "on", "--no-render", "--manifest", manifestPath, "--json")
	if err != nil {
		t.Fatalf("toggle --no-render failed: %v\n%s", err, noRenderOut)
	}
	if !strings.Contains(noRenderOut, `"applies_to": "new_sessions"`) {
		t.Errorf("expected applies_to=new_sessions for unrendered brand-new native server, got:\n%s", noRenderOut)
	}

	// 8. remove-repo --clean removes stubs cleanly
	remOut, err := captureRun(t, "remove-repo", "sample", "--clean", "--manifest", manifestPath, "--json")
	if err != nil || !strings.Contains(remOut, `"cleaned": true`) {
		t.Fatalf("remove-repo --clean failed: err=%v out=%s", err, remOut)
	}
	if _, err := os.Lstat(filepath.Join(repoDir, ".mcp.json")); !os.IsNotExist(err) {
		t.Error("expected .mcp.json cleaned up after remove-repo --clean")
	}
}

func TestCLIStatusAndMigrateHome(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("MCPSCOPE_HOME", filepath.Join(tmp, "home"))
	stateDir := filepath.Join(tmp, "state")
	t.Setenv("MCPSCOPE_STATE_DIR", stateDir)
	manifestPath := filepath.Join(tmp, "manifest.json")

	repoDir := filepath.Join(tmp, "app-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repoDir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", "README.md"},
		{"commit", "-m", "init"},
		{"worktree", "add", "-b", "wt1", filepath.Join(repoDir, ".worktrees", "wt1")},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repoDir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}

	if _, err := captureRun(t, "init", "--manifest", manifestPath); err != nil {
		t.Fatalf("init: %v", err)
	}
	// Add a managed repo
	if out, err := captureRun(t, "add-repo", repoDir, "--slug", "app", "--servers", "notion", "--manifest", manifestPath, "--json"); err != nil {
		t.Fatalf("add-repo: %v\n%s", err, out)
	}

	t.Setenv("HOME", tmp)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, []byte(strings.ReplaceAll(string(raw), "127.0.0.1:8787", "127.0.0.1:1")), 0600); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"status", "migrate-home"} {
		args := []string{cmd, "--manifest", manifestPath, "--json"}
		if cmd == "migrate-home" {
			args = append(args, "--dry-run")
		}
		out, err := captureRun(t, args...)
		if err != nil {
			t.Fatal(err)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatal(err)
		}
		if cmd == "status" {
			for _, key := range []string{"version", "home_dir", "manifest_path", "has_legacy_home", "broker_reachable", "broker_transport", "broker_url", "cache", "catalog", "repos"} {
				if _, ok := payload[key]; !ok {
					t.Fatalf("missing %s", key)
				}
			}
			if payload["version"] != version.Version || payload["has_legacy_home"] != false || strings.Contains(out, "mount") {
				t.Fatal(out)
			}
		} else {
			for _, key := range []string{"migrated_files", "cleaned_legacy_stubs", "skipped"} {
				if _, ok := payload[key].([]any); !ok {
					t.Fatal(out)
				}
			}
		}
	}
}
func TestServiceStatusAndPlist(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MCPSCOPE_HOME", home)
	t.Setenv("MCPSCOPE_STATE_DIR", home)
	out, err := captureRun(t, "service", "status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var status serviceStatus
	var keys map[string]any
	if json.Unmarshal([]byte(out), &status) != nil || json.Unmarshal([]byte(out), &keys) != nil || len(keys) != 7 || status.Label != serviceLabel || status.Platform != runtime.GOOS || status.BinaryPath == "" || status.PlistPath != servicePath(home) {
		t.Fatal(out)
	}
	for _, field := range []string{"installed", "loaded", "socket_alive"} {
		if _, ok := keys[field].(bool); !ok {
			t.Error(field)
		}
	}
	data := renderPlist("/Applications/A&B/mcpscope", "/state", "/config/manifest.json")
	var doc struct {
		Dict struct {
			Keys   []string   `xml:"key"`
			Values []string   `xml:"string"`
			Flags  []struct{} `xml:"true"`
			Args   []string   `xml:"array>string"`
		} `xml:"dict"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if strings.Join(doc.Dict.Keys, ",") != "Label,ProgramArguments,KeepAlive,RunAtLoad,StandardOutPath,StandardErrorPath" || len(doc.Dict.Flags) != 2 || strings.Join(doc.Dict.Values, ",") != serviceLabel+",/state/logs/daemon.log,/state/logs/daemon.log" || strings.Join(doc.Dict.Args, ",") != "/Applications/A&B/mcpscope,serve,--state-dir,/state,--manifest,/config/manifest.json" {
		t.Fatal(string(data))
	}
}

func TestOnboardAndVaultCLI(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	t.Setenv("CODEX_HOME", filepath.Join(dir, ".codex"))
	t.Setenv("TEST_KEY", "private-value")
	path := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(filepath.Join(dir, ".claude.json"), []byte(`{"mcpServers":{"docs":{"url":"https://docs.example"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	invoke := func(args ...string) string {
		t.Helper()
		out, err := captureRun(t, append(args, "--json", "--manifest", path, "--state-dir", dir)...)
		if err != nil || !json.Valid([]byte(out)) || strings.Contains(out, "private-value") {
			t.Fatalf("invalid output or error %v", err)
		}
		return out
	}
	var p struct {
		SHA string `json:"plan_sha256"`
	}
	if json.Unmarshal([]byte(invoke("onboard")), &p) != nil || p.SHA == "" {
		t.Fatal("missing plan SHA")
	}
	invoke("onboard", "--apply", "--plan-sha", p.SHA)
	invoke("vault", "set-header", "docs", "X-Api-Key", "--from-env", "TEST_KEY")
	m, err := manifest.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	srv := m.Servers["docs"]
	store, err := oauth.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := store.GetHeader(srv.Headers["X-Api-Key"], srv.URL); !ok || v != "private-value" || srv.AuthTier != "vaulted_header" {
		t.Fatal("missing header")
	}
	invoke("vault", "clear-headers", "docs")
	if store.HasAllVaultedHeaders(srv) {
		t.Fatal("credential survived clear")
	}
}

func TestToggleStdioApproval(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "mcp-approval-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Setenv("MCPSCOPE_STATE_DIR", dir)
	t.Setenv("MCPSCOPE_MANIFEST", filepath.Join(dir, "manifest.json"))
	t.Setenv("MCPSCOPE_HOME", dir)
	path := manifest.DefaultManifestPath()
	m := &manifest.Manifest{SchemaVersion: 1, Broker: manifest.DefaultBroker(), Servers: map[string]manifest.ServerConfig{
		"local":      {Transport: "stdio", Command: "echo", Args: []string{"hello"}},
		"direct-srv": {Transport: "stdio", Command: "echo", Args: []string{"direct"}, StdioMode: "direct"},
	}, Repos: map[string]manifest.RepoConfig{"repo": {Path: dir, Vendors: []string{"codex"}}}}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	args := []string{"toggle", "repo", "local", "on", "--exposure", "gateway", "--no-render", "--json"}
	if _, err := captureRun(t, args...); err == nil || !strings.Contains(err.Error(), "--approve-stdio") {
		t.Fatalf("expected approval error: %v", err)
	}
	d, err := daemon.New(daemon.Options{ManifestPath: path, StateDir: dir, ListenAddr: "127.0.0.1:0", WorktreeWatchInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	if err = d.Start(); err != nil {
		t.Fatal(err)
	}
	// Unattached native stdio --no-render MUST report new_sessions, NOT live.
	if out, err := captureRun(t, "toggle", "repo", "local", "on", "--no-render", "--json"); err != nil || !strings.Contains(out, `"applies_to": "new_sessions"`) {
		d.Shutdown(context.Background())
		t.Fatalf("expected applies_to=new_sessions for unrendered stdio, got out=%s err=%v", out, err)
	}
	// Kill on direct-only stdio server MUST be rejected.
	if _, err := captureRun(t, "kill", "direct-srv", "on", "--json"); err == nil || !strings.Contains(err.Error(), "stdio_mode=direct") {
		d.Shutdown(context.Background())
		t.Fatalf("expected rejection for killing direct stdio server, got err=%v", err)
	}
	if out, err := captureRun(t, append(args, "--approve-stdio")...); err != nil || !strings.Contains(out, `"applies_to": "live"`) {
		d.Shutdown(context.Background())
		t.Fatal(out, err)
	}
	if _, err := captureRun(t, "kill", "local", "on", "--json"); err != nil {
		d.Shutdown(context.Background())
		t.Fatal(err)
	}
	m, err = manifest.Load(path)
	if err != nil || !m.Servers["local"].AllowDaemonStdio || m.Repos["repo"].Servers["local"].Exposure != "gateway" {
		d.Shutdown(context.Background())
		t.Fatal(m, err)
	}
	out, err := captureRun(t, "status", "--json")
	if err != nil || strings.Count(out, `"killed": true`) != 2 || strings.Count(out, `"stdio_mode": "shim"`) != 2 || strings.Count(out, `"allow_daemon_stdio": true`) != 2 || !strings.Contains(out, `"command": "echo"`) {
		d.Shutdown(context.Background())
		t.Fatal(out, err)
	}
	// Offline status MUST still report killed:true from state/kills.json.
	_ = d.Shutdown(context.Background())
	offOut, err := captureRun(t, "status", "--json")
	if err != nil || strings.Count(offOut, `"killed": true`) != 2 {
		t.Fatalf("expected offline status to honor state/kills.json, got %s err=%v", offOut, err)
	}
}

func TestSystemdUnitQuotesPaths(t *testing.T) {
	unit := string(renderUnit("/opt/my tools/mcpscope", "/state%1", "/cfg/$x.json", "/usr/bin:/mnt/c/Program Files (x86)"))
	for _, want := range []string{
		`ExecStart="/opt/my tools/mcpscope" serve --state-dir "/state%%1" --manifest "/cfg/$$x.json"`,
		`Environment="PATH=/usr/bin:/mnt/c/Program Files (x86)"`,
		"StandardOutput=append:/state%%1/logs/daemon.log",
		"Restart=always",
		"WantedBy=default.target",
	} {
		if !strings.Contains(unit, want+"\n") {
			t.Errorf("missing %s in:\n%s", want, unit)
		}
	}
}

func TestLoginOverSSHForwardsTheCallback(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	dir := t.TempDir()
	signed, tunnel := filepath.Join(dir, "signed"), filepath.Join(dir, "tunnel")
	stub := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stub("ssh", fmt.Sprintf(`case "$*" in
-N*%[1]d:127.0.0.1:%[1]d*) touch %[3]q; exec sleep 20;;
*"broker login notion --no-browser --json") echo '{"auth_url":"https://login.example.com/x","redirect_uri":"http://127.0.0.1:%[1]d/oauth/callback"}';;
*"broker status --json") [ -e %[2]q ] && s=authenticated || s=sign_in_required
  echo "{\"reachable\":true,\"servers\":[{\"id\":\"notion\",\"oauth_status\":\"$s\"}]}";;
*) echo "unexpected: $*" >&2; exit 9;;
esac
`, port, signed, tunnel))
	for _, name := range []string{"open", "xdg-open"} {
		stub(name, fmt.Sprintf("[ \"$1\" = https://login.example.com/x ] && touch %q\n", signed))
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	go func() {
		for i := 0; i < 100; i++ {
			if _, err := os.Stat(tunnel); err == nil {
				if fwd, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
					time.Sleep(3 * time.Second)
					_ = fwd.Close()
				}
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	if err := loginOverSSH("box", "notion", 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := loginOverSSH("box", "notion", 50*time.Millisecond); err == nil || !strings.Contains(err.Error(), "already signed in") {
		t.Fatalf("second sign-in: %v", err)
	}
	for _, bad := range [][2]string{{"-oProxyCommand=x", "notion"}, {"box", "a;b"}, {"box", "stripe"}} {
		if err := loginOverSSH(bad[0], bad[1], time.Millisecond); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}
