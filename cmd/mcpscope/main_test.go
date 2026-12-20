package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func captureRun(t *testing.T, args ...string) (string, error) {
	t.Helper()
	origOut := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	runErr := run(args)
	_ = w.Close()
	os.Stdout = origOut
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	_ = r.Close()
	return buf.String(), runErr
}

func TestCLIEndToEndWorkflow(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("MCPSCOPE_HOME", filepath.Join(tmp, "home"))
	manifestPath := filepath.Join(tmp, "manifest.json")

	// Start a mock loopback mcpproxy-go server
	killed := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/healthz":
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/api/v1/servers" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"servers": []map[string]any{
						{"id": "notion", "name": "notion", "enabled": !killed, "connected": !killed, "authenticated": true, "oauth_status": "authenticated", "tool_count": 4},
					},
				},
			})
		case r.URL.Path == "/api/v1/servers/notion/disable":
			killed = true
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/api/v1/servers/notion/enable":
			killed = false
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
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
	// Point broker base_url to mock server & clear default socket_path
	raw, _ := os.ReadFile(manifestPath)
	rawStr := strings.ReplaceAll(string(raw), "http://127.0.0.1:8787", ts.URL)
	rawStr = strings.ReplaceAll(rawStr, "$HOME/.mcpscope/run/mcpscope.sock", filepath.Join(tmp, "none.sock"))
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

	// 4. toggle OFF -> applies_to=new_sessions & re-renders
	togOut, err := captureRun(t, "toggle", "sample", "notion", "off", "--manifest", manifestPath, "--json")
	if err != nil {
		t.Fatalf("toggle failed: %v\n%s", err, togOut)
	}
	if !strings.Contains(togOut, `"applies_to": "new_sessions"`) {
		t.Errorf("expected applies_to=new_sessions, got:\n%s", togOut)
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
			if len(payload) != 10 || payload["version"] != "0.3.0-dev" || payload["has_legacy_home"] != false || strings.Contains(out, "mount") {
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
