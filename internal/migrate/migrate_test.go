package migrate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/daemon"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	_ = os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0o644)
	for _, args := range [][]string{{"add", "README.md"}, {"commit", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
}

func TestAdoptPreservesUnadoptedEntriesBackupRestoreAndPlanSHA(t *testing.T) {
	base := t.TempDir()
	fakeHome := filepath.Join(base, "home")
	stateDir := filepath.Join(base, "state")
	repo := filepath.Join(base, "app")
	_ = os.MkdirAll(fakeHome, 0o755)
	_ = os.MkdirAll(repo, 0o755)
	initGitRepo(t, repo)

	// Hand-authored untracked .mcp.json containing Notion (remote), Slack (vendor_managed),
	// a stdio server with a safe secret:/ ref + env, AND an inline-secret server!
	origClaude := `{
  "mcpServers": {
    "notion": { "type": "http", "url": "https://mcp.notion.com/mcp" },
    "slack": { "type": "http", "url": "https://mcp.slack.com/mcp" },
    "pg": {
      "command": "uvx",
      "args": ["postgres-mcp", "--dsn", "secret:/acme-prod/readonly"],
      "env": { "PG_MODE": "ro" }
    },
    "legacy-key": {
      "command": "node",
      "args": ["srv.js"],
      "env": { "API_KEY": "opaque1234567890" }
    }
  }
}
`
	claudePath := filepath.Join(repo, ".mcp.json")
	if err := os.WriteFile(claudePath, []byte(origClaude), 0o644); err != nil {
		t.Fatal(err)
	}

	// Global ~/.claude.json also has a duplicate direct Notion entry under a different name ("notion-global")!
	globalClaudePath := filepath.Join(fakeHome, ".claude.json")
	origGlobal := `{"mcpServers":{"notion-global":{"type":"http","url":"https://mcp.notion.com/mcp/"},"other":{"command":"echo"}}}`
	_ = os.WriteFile(globalClaudePath, []byte(origGlobal), 0o600)

	mPath := filepath.Join(base, "manifest.json")

	// 1. Audit detects unmanaged_direct + global_direct_shadows_or_duplicates by canonical URL!
	aud, err := audit.Run(audit.Options{RepoPath: repo, HomeDir: fakeHome})
	if err != nil {
		t.Fatalf("audit.Run failed: %v", err)
	}
	if len(aud.Repos) != 1 || aud.Repos[0].PlanSHA256 == "" {
		t.Fatalf("unexpected audit: %+v", aud)
	}
	foundGlobalShadow := false
	for _, c := range aud.Repos[0].Conflicts {
		if c.Code == "global_direct_shadows_or_duplicates" && c.Server == "notion-global" {
			foundGlobalShadow = true
		}
	}
	if !foundGlobalShadow {
		t.Fatalf("expected canonical-URL global shadow detection on notion-global, got %+v", aud.Repos[0].Conflicts)
	}

	// 2. Mismatched --plan-sha MUST be refused!
	if _, err := Adopt(AdoptOptions{
		ManifestPath: mPath, StateDir: stateDir, RepoPath: repo, HomeDir: fakeHome,
		PlanSHA256: "deadbeef00000000", TakeoverForeign: true,
	}); err == nil {
		t.Fatal("expected Adopt to reject mismatched --plan-sha")
	}

	// 3. Adopt with matching --plan-sha, --takeover-foreign, and --prune-global!
	adoptRep, err := Adopt(AdoptOptions{
		ManifestPath: mPath, StateDir: stateDir, RepoPath: repo, HomeDir: fakeHome,
		Vendors: []string{"claude"}, PlanSHA256: aud.Repos[0].PlanSHA256,
		TakeoverForeign: true, PruneGlobal: true,
	})
	if err != nil {
		t.Fatalf("Adopt failed: %v", err)
	}
	if adoptRep.BackupID == "" || len(adoptRep.AdoptedServers) != 1 || adoptRep.AdoptedServers[0] != "notion" {
		t.Fatalf("unexpected adopt report: %+v", adoptRep)
	}

	// Verify rendered .mcp.json routes Notion to MCPScope AND preserves Slack, pg (with env!), and legacy-key verbatim!
	renderedRaw, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(renderedRaw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.MCPServers["notion"]["url"] != "http://127.0.0.1:8787/mcp/s/notion" {
		t.Fatalf("notion not routed to proxy: %+v", doc.MCPServers["notion"])
	}
	if doc.MCPServers["slack"]["url"] != "https://mcp.slack.com/mcp" {
		t.Fatalf("slack was not preserved verbatim: %+v", doc.MCPServers["slack"])
	}
	if doc.MCPServers["pg"]["env"].(map[string]any)["PG_MODE"] != "ro" {
		t.Fatalf("pg env was not preserved: %+v", doc.MCPServers["pg"])
	}
	if doc.MCPServers["legacy-key"] == nil {
		t.Fatal("legacy-key inline-secret server was lost instead of preserved!")
	}

	// Verify global ~/.claude.json pruned notion-global while keeping `other`
	globAfter, _ := os.ReadFile(globalClaudePath)
	if strings.Contains(string(globAfter), "notion-global") || !strings.Contains(string(globAfter), `"other"`) {
		t.Fatalf("unexpected pruned global claude.json: %s", string(globAfter))
	}

	// 4. Restore MUST bring back byte-identical original .mcp.json AND original global ~/.claude.json!
	if _, err := Restore(stateDir, adoptRep.BackupID); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	restoredClaude, err := os.ReadFile(claudePath)
	if err != nil || string(restoredClaude) != origClaude {
		t.Fatalf("restored .mcp.json mismatch:\ngot:\n%s\nwant:\n%s", string(restoredClaude), origClaude)
	}
	restoredGlobal, _ := os.ReadFile(globalClaudePath)
	if string(restoredGlobal) != origGlobal {
		t.Fatalf("restored global .claude.json mismatch:\ngot:\n%s\nwant:\n%s", string(restoredGlobal), origGlobal)
	}
}

func TestVerifyEndToEndWithKillSwitchFalsification(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "up-1")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "up", "version": "1"}},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"tools": []map[string]any{{"name": "search", "annotations": map[string]any{"readOnlyHint": true}}}},
			})
		}
	}))
	defer upstream.Close()

	stateDir, err := os.MkdirTemp("/tmp", "mcpscope-v-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(stateDir)
	fakeHome := filepath.Join(stateDir, "home")
	repo := filepath.Join(stateDir, "repo")
	_ = os.MkdirAll(fakeHome, 0o755)
	_ = os.MkdirAll(repo, 0o755)
	initGitRepo(t, repo)

	mPath := filepath.Join(stateDir, "manifest.json")
	sockPath := filepath.Join(stateDir, "v.sock")
	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		Broker:        manifest.BrokerConfig{BaseURL: "http://127.0.0.1:0", SocketPath: sockPath},
		Servers: map[string]manifest.ServerConfig{
			"notion": {Transport: "http", URL: upstream.URL, BrokerID: "notion", AuthTier: "broker"},
		},
		Repos: map[string]manifest.RepoConfig{},
	}
	_ = manifest.Save(mPath, m)

	d, err := daemon.New(daemon.Options{ManifestPath: mPath, StateDir: stateDir, ListenAddr: "127.0.0.1:0", SocketPath: sockPath})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Shutdown(context.Background()) }()

	// Seed encrypted token in same stateDir so daemon authenticates notion immediately
	st, err := oauth.NewStore(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: upstream.URL, AccessToken: "tok", ExpiresAt: time.Now().Add(time.Hour)})
	// Re-open daemon against updated vault or set live BaseURL
	_ = d.Shutdown(context.Background())
	m.Broker.BaseURL = "http://127.0.0.1:0"
	_ = manifest.Save(mPath, m)
	d, err = daemon.New(daemon.Options{ManifestPath: mPath, StateDir: stateDir, ListenAddr: "127.0.0.1:0", SocketPath: sockPath})
	if err != nil || d.Start() != nil {
		t.Fatalf("restart daemon: %v", err)
	}
	defer func() { _ = d.Shutdown(context.Background()) }()

	// Update manifest broker.base_url to actual ephemeral TCP listen address and adopt repo
	m.Broker.BaseURL = d.ListenURL()
	_ = manifest.Save(mPath, m)
	if _, err := Adopt(AdoptOptions{
		ManifestPath: mPath, StateDir: stateDir, RepoPath: repo, HomeDir: fakeHome,
		Vendors: []string{"claude"}, Servers: []string{"notion"},
	}); err != nil {
		t.Fatalf("Adopt clean repo: %v", err)
	}

	vrep, err := Verify(context.Background(), VerifyOptions{
		ManifestPath: mPath, RepoRef: repo, Server: "notion", KillTest: true, HomeDir: fakeHome,
	})
	if err != nil {
		t.Fatalf("Verify error: %v", err)
	}
	if !vrep.OK || vrep.Verdict != "VERIFIED" || vrep.KillTest == nil || !vrep.KillTest.Passed || !vrep.KillTest.RestoredEnabled {
		t.Fatalf("expected VERIFIED with passing self-restoring kill test, got %+v", vrep)
	}
}
