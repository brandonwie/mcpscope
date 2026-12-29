package migrate

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/daemon"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/testenv"
)

func init() { daemon.Dial = testenv.Dial }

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
		TakeoverForeign: true, PruneGlobal: true, Confirm: []string{"prune"},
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
	if doc.MCPServers["notion"]["url"] != "http://127.0.0.1:8787/mcp/r/"+adoptRep.Slug+"/s/notion" {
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
		Vendors: []string{"agy", "claude"}, Servers: []string{"notion"},
	}); err != nil {
		t.Fatalf("Adopt clean repo: %v", err)
	}

	if err := os.WriteFile(filepath.Join(repo, "opencode.json"), []byte(`{"mcp":{"notion":{"type":"remote","url":"https://mcp.notion.com/mcp"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	vrep, err := Verify(context.Background(), VerifyOptions{
		ManifestPath: mPath, StateDir: stateDir, RepoRef: repo, Server: "notion", KillTest: true, HomeDir: fakeHome,
	})
	if err != nil {
		t.Fatalf("Verify error: %v", err)
	}
	if !strings.Contains(strings.Join(vrep.Warnings, " "), "opencode") {
		t.Errorf("missing unmanaged vendor warning: %+v", vrep)
	}
	if !vrep.OK || vrep.Verdict != "VERIFIED" || vrep.KillTest == nil || !vrep.KillTest.Passed || !vrep.KillTest.RestoredEnabled {
		t.Fatalf("expected VERIFIED with passing self-restoring kill test, got %+v", vrep)
	}
	t.Run("only an active global plugin blocks a healthy connection", func(t *testing.T) {
		home := t.TempDir()
		dir := filepath.Join(home, ".gemini", "config")
		plugin := filepath.Join(dir, "plugins", "notes-pack", "mcp_config.json")
		if err := os.MkdirAll(filepath.Dir(plugin), 0o700); err != nil {
			t.Fatal(err)
		}
		raw := `{"mcpServers":{"notion":{"serverUrl":"` + upstream.URL + `"}}}`
		if err := os.WriteFile(plugin, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		config := filepath.Join(dir, "config.json")
		for _, enabled := range []bool{true, false, true} {
			settings, err := json.Marshal(map[string]any{"plugins": map[string]any{"notes-pack": map[string]bool{"enabled": enabled}}})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(config, settings, 0o600); err != nil {
				t.Fatal(err)
			}
			report, err := Verify(t.Context(), VerifyOptions{ManifestPath: mPath, StateDir: stateDir, RepoRef: repo, Server: "notion", HomeDir: home})
			if err != nil || report.LiveProbe == nil || report.LiveProbe.UpstreamToolCount != 1 {
				t.Fatalf("expected one upstream tool regardless of the local settings: %+v, %v", report, err)
			}
			clash := slices.ContainsFunc(report.Conflicts, func(c audit.ShadowConflict) bool {
				return c.Vendor == "agy" && c.Code == "global_direct_shadows_or_duplicates" && slices.Contains(report.Failures, c.Message)
			})
			if report.OK == enabled || clash != enabled || !strings.Contains(strings.Join(report.Warnings, " "), "opencode") {
				t.Fatalf("plugin enabled=%t: %+v", enabled, report)
			}
			for path, want := range map[string]string{config: string(settings), plugin: raw} {
				if got, err := os.ReadFile(path); err != nil || string(got) != want {
					t.Fatalf("plugin enabled=%t: verification changed %s: %v", enabled, path, err)
				}
			}
		}
	})
	path := filepath.Join(repo, ".mcp.json")
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	// Missing/stale Authorization Bearer header MUST fail Verify Stage 1!
	noAuth := strings.ReplaceAll(string(raw), `"Authorization"`, `"X-Removed"`)
	if err := os.WriteFile(path, []byte(noAuth), 0600); err != nil {
		t.Fatal(err)
	}
	missingAuthRep, err := Verify(context.Background(), VerifyOptions{ManifestPath: mPath, StateDir: stateDir, RepoRef: repo, Server: "notion", HomeDir: fakeHome})
	if err != nil || missingAuthRep.OK || !strings.Contains(strings.Join(missingAuthRep.Failures, " "), "the entry is out of date") {
		t.Fatalf("expected failure on missing Bearer header, got %+v err=%v", missingAuthRep, err)
	}

	// Legacy unscoped /mcp/s/<id> MUST be rejected (404) by default when repos exist,
	// and succeed with a legacy warning only when AllowLegacyGlobalRoute is explicitly opted in.
	legacy := strings.Replace(string(raw), vrep.ExpectedEndpoint, m.BrokerEndpointURL("notion", m.Servers["notion"]), 1)
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	deniedLegacy, err := Verify(context.Background(), VerifyOptions{ManifestPath: mPath, StateDir: stateDir, RepoRef: repo, Server: "notion", HomeDir: fakeHome})
	if err != nil || deniedLegacy.OK {
		t.Fatalf("expected legacy unscoped endpoint rejected by default, got %+v err=%v", deniedLegacy, err)
	}
	m2, err := manifest.Load(mPath)
	if err != nil {
		t.Fatal(err)
	}
	m2.Broker.AllowLegacyGlobalRoute = true
	if err := manifest.Save(mPath, m2); err != nil {
		t.Fatal(err)
	}
	old, err := Verify(context.Background(), VerifyOptions{ManifestPath: mPath, StateDir: stateDir, RepoRef: repo, Server: "notion", HomeDir: fakeHome})
	if err != nil || !old.OK || !strings.Contains(strings.Join(old.Warnings, " "), "legacy") {
		t.Fatalf("legacy verification with explicit opt-in: %+v %v", old, err)
	}

	// Switch the same live daemon to the gateway and verify disjointness on all vendors.
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	cfg := m2.Repos[vrep.RepoSlug]
	cfg.Vendors = []string{"claude", "codex", "agy"}
	cfg.Servers["notion"] = manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
	m2.Repos[vrep.RepoSlug] = cfg
	if err := manifest.Save(mPath, m2); err != nil {
		t.Fatal(err)
	}
	if rep, err := renderer.Render(m2, renderer.Options{StateDir: stateDir}); err != nil || rep.Refused {
		t.Fatalf("%+v %v", rep, err)
	}
	opts := VerifyOptions{ManifestPath: mPath, StateDir: stateDir, RepoRef: repo, Server: "notion", HomeDir: fakeHome, KillTest: true}
	gw, err := Verify(context.Background(), opts)
	if err != nil || !gw.OK || gw.ExpectedEndpoint != m2.BrokerGatewayEndpointURL(vrep.RepoSlug) || len(gw.VendorChecks) != 3 || gw.LiveProbe == nil || gw.LiveProbe.UpstreamToolCount != 1 || gw.KillTest == nil || !gw.KillTest.Passed || gw.KillTest.ToolsWhileKilled != 0 || gw.KillTest.ToolsAfterRestore != 1 || !gw.KillTest.RestoredEnabled {
		t.Fatalf("gateway verification: %+v %v", gw, err)
	}
	// This server lets everybody in, so it is as good without the account.
	opts.KillTest = false
	bc, err := broker.NewClient(m2.Broker)
	if err != nil {
		t.Fatal(err)
	}
	if err := bc.LogoutServer(context.Background(), "notion"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); err != nil || !gw.OK || gw.BrokerStatus.OAuthStatus != "none"; gw, err = Verify(context.Background(), opts) {
		if time.Now().After(deadline) {
			t.Fatalf("a server that needs no sign-in: %+v %v", gw, err)
		}
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	gw, err = Verify(context.Background(), opts)
	if err != nil || gw.OK || !strings.Contains(strings.Join(gw.Failures, " "), "next to the one for all servers") {
		t.Fatalf("missed duplicate: %+v %v", gw, err)
	}
}

func TestMigrateHomeLegacyAndRestore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, v := range []string{"MCPSCOPE_HOME", "MCPSCOPE_STATE_DIR", "MCPSCOPE_MANIFEST", "CLAUDE_CONFIG_DIR"} {
		t.Setenv(v, "")
	}
	repo := filepath.Join(home, "app")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)
	write := func(p, s string) {
		t.Helper()
		if err := writePrivateFile(p, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	old := manifest.LegacyStateDir()
	write(manifest.LegacyManifestPath(), `{"schema_version":1,"default_mount":"local_stub","repos":{"app":{"path":"$HOME/app","mount":"local_stub","vendors":["claude","codex","agy"]}}}`)
	store, err := oauth.NewStore(filepath.Join(home, "store"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(oauth.TokenRecord{ServerID: "notion", AccessToken: "signed-in"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"vault.key", "tokens.enc"} { // the old version had them beside everything else
		raw, err := os.ReadFile(filepath.Join(home, "store", "vault", name))
		if err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(old, name), string(raw))
	}
	write(filepath.Join(old, "backups/prior/receipt.json"), "{}")
	base := filepath.Join(repo, ".local/mcpscope")
	write(filepath.Join(base, "claude.mcp.json"), `{"_comment":"mcpscope-generated: old","mcpServers":{"private":{"command":"only-in-claude"}}}`)
	write(filepath.Join(base, "claude.passthrough.json"), `{"private":{"command":"only-in-claude"}}`)
	write(filepath.Join(base, "codex/config.toml"), "# mcpscope-managed-mcp-ids-v1: old\n[mcp_servers.old]\nenabled = false\n")
	write(filepath.Join(base, "agy/mcpscope-repo/plugin.json"), `{"name":"mcpscope-repo","description":"MCPScope managed per-repo MCP plugin"}`)
	write(filepath.Join(base, "agy/mcpscope-repo/mcp_config.json"), `{"mcpServers":{}}`)
	path := manifest.DefaultManifestPath()
	for rel, target := range map[string]string{".mcp.json": "claude.mcp.json", ".codex": "codex", ".agents/plugins/mcpscope-repo": "agy/mcpscope-repo"} {
		p := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(base, target), p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := daemon.New(daemon.Options{}); err == nil {
		t.Fatal("daemon must wait for migration")
	}
	m, err := LoadForStatus(path)
	if err != nil || !HasLegacyHome(path, m) {
		t.Fatal(err)
	}
	if r, err := MigrateHome(path, true); err != nil || r.AlreadyMigrated || r.BackupID != "" {
		t.Fatal(r, err)
	}
	if _, err := os.Stat(manifest.DefaultHomeDir()); !os.IsNotExist(err) {
		t.Fatal("dry-run wrote files")
	}
	r, err := MigrateHome(path, false)
	if err != nil || r.BackupID == "" {
		t.Fatal(r, err)
	}
	for _, p := range []string{path, filepath.Join(repo, ".mcp.json"), filepath.Join(repo, ".codex/config.toml"), filepath.Join(repo, ".agents/plugins/mcpscope-repo/mcp_config.json"), filepath.Join(manifest.DefaultStateDir(), "vault/tokens.enc"), filepath.Join(manifest.DefaultStateDir(), "backups/prior/receipt.json")} {
		if fi, e := os.Lstat(p); e != nil || !fi.Mode().IsRegular() {
			t.Fatal(p, e)
		}
	}
	for _, name := range []string{".mcp.json", ".agents/plugins/mcpscope-repo/mcp_config.json"} {
		raw, err := os.ReadFile(filepath.Join(repo, name))
		if err != nil || strings.Contains(string(raw), "only-in-claude") != (name == ".mcp.json") {
			t.Fatal("passthrough crossed vendor boundaries", err)
		}
	}
	if _, e := os.Stat(base); !os.IsNotExist(e) {
		t.Fatal("legacy files left behind", e)
	}
	if again, e := MigrateHome(path, false); e != nil || !again.AlreadyMigrated {
		t.Fatal(again, e)
	}
	if _, e := Restore(manifest.DefaultStateDir(), r.BackupID); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Readlink(filepath.Join(repo, ".codex")); e != nil {
		t.Fatal(e)
	}
	if raw, e := os.ReadFile(filepath.Join(repo, ".mcp.json")); e != nil || !strings.Contains(string(raw), "old") {
		t.Fatal(e)
	}
	unknown := filepath.Join(base, "keep.txt")
	write(unknown, "mine")
	if _, err := MigrateHome(path, false); err != nil {
		t.Fatal(err)
	}
	if raw, e := os.ReadFile(unknown); e != nil || string(raw) != "mine" {
		t.Fatal("unknown file lost", e)
	}
}

// The move copies the key store of the older version. A damaged one, or one for which another key is there
// already, would only stop the service after the move, so nothing moves before somebody has looked at it.
func TestMoveWithoutAGoodKeyStore(t *testing.T) {
	const (
		damaged = "nothing was moved: The key store in ~/.local/state/mcpscope is damaged, or the key beside it is another one. Put back a copy of it if you have one. " +
			"If not, move it away, run `mcpscope migrate-home` again, and sign in to your servers again: mv ~/.local/state/mcpscope/tokens.enc ~/.local/state/mcpscope/tokens.enc-damaged"
		noRight = "nothing was moved: MCPScope may not read its key store in ~/.local/state/mcpscope. " +
			"Give your user the right to do that, and then run `mcpscope migrate-home` again: chmod -R u+rwX ~/.local/state/mcpscope/"
		otherKey = "nothing was moved, because ~/.mcpscope/vault has the key of another key store. Move it away first: mv ~/.mcpscope/vault ~/.mcpscope/vault-before"
	)
	for name, tc := range map[string]struct {
		hurt func(old, now string) error // the folders of the old and of the new key store
		want string
	}{
		"no key": {func(old, _ string) error { return os.Remove(filepath.Join(old, "vault.key")) }, damaged},
		"a key that is none": {func(old, _ string) error {
			return os.WriteFile(filepath.Join(old, "vault.key"), []byte("made up"), 0o600)
		}, damaged},
		"another key": {func(old, _ string) error {
			return os.WriteFile(filepath.Join(old, "vault.key"), []byte(strings.Repeat("ab", 32)), 0o600)
		}, damaged},
		"no right": {func(old, _ string) error { return os.Chmod(filepath.Join(old, "tokens.enc"), 0) }, noRight},
		"a key there": {func(_, now string) error {
			return errors.Join(os.MkdirAll(now, 0o700), os.WriteFile(filepath.Join(now, "vault.key"), []byte(strings.Repeat("ab", 32)), 0o600))
		}, otherKey},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "no right" && os.Geteuid() == 0 {
				t.Skip("root can read everything")
			}
			s := newSandbox(t)
			old, now := manifest.LegacyStateDir(), manifest.VaultDir(s.state)
			s.must(s.keys().Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: "https://mcp.notion.com/mcp", AccessToken: "signed-in"}))
			s.must(os.MkdirAll(filepath.Dir(old), 0o700))
			s.must(os.Rename(now, old))
			s.must(manifest.Save(manifest.LegacyManifestPath(), catalog("notion")))
			s.must(tc.hurt(old, now))
			list := func() (files []string) {
				s.must(filepath.WalkDir(s.home, func(path string, d os.DirEntry, err error) error {
					if !strings.HasSuffix(path, ".lock") {
						files = append(files, path)
					}
					return err
				}))
				return files
			}
			before := list()
			for _, dry := range []bool{true, false} {
				if _, err := MigrateHome(s.path, dry); err == nil || err.Error() != tc.want {
					t.Errorf("dry run %v\ngot  %v\nwant %s", dry, err, tc.want)
				}
			}
			if after := list(); !slices.Equal(after, before) {
				t.Errorf("the refused move changed files: %q", after)
			}
			command := tc.want[strings.LastIndex(tc.want, ": ")+2:]
			if out, err := exec.Command("sh", "-c", command).CombinedOutput(); err != nil {
				t.Fatalf("%s: %v %s", command, err, out)
			}
			rep, err := MigrateHome(s.path, false)
			if err != nil {
				t.Fatalf("after %s: %v", command, err)
			}
			if _, there := s.keys().Get("notion", "https://mcp.notion.com/mcp"); there != (tc.want != damaged) {
				t.Errorf("after the move, the sign-in is there: %v", there)
			}
			if left := slices.Contains(rep.Skipped, filepath.Join(old, "vault.key")); left != (name == "a key that is none") {
				t.Errorf("the key stays where it was: %v", left)
			}
			s.must(s.keys().CanSave()) // a bad key would stop the next sign-in
		})
	}
}

func TestRollbackIncludesRestoreFailure(t *testing.T) {
	cause := os.ErrPermission
	c := &change{BackupRecord: &BackupRecord{ID: "missing", Items: []BackedUpItem{{EntryType: "file"}}}, state: t.TempDir()}
	err := c.rollbackError(cause)
	if !errors.Is(err, cause) || !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "rollback failed") {
		t.Fatal(err)
	}
}
func TestAdoptTrackedClaudeProjectBackup(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	initGitRepo(t, repo)
	path := filepath.Join(repo, ".mcp.json")
	direct := `{"mcpServers":{"notion":{"url":"https://mcp.notion.com/mcp"}}}`
	if err := writePrivateFile(path, []byte(direct), 0600); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "-C", repo, "add", ".mcp.json").Run(); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(home, ".claude.json")
	before := `{"projects":{},"theme":"dark"}`
	if err := writePrivateFile(global, []byte(before), 0600); err != nil {
		t.Fatal(err)
	}
	opts := AdoptOptions{StateDir: filepath.Join(home, "state"), ManifestPath: filepath.Join(home, "manifest.json"), RepoPath: repo, Vendors: []string{"claude"}, ClaudeLocalFallback: true}
	rep, err := Adopt(opts)
	if err != nil {
		t.Fatal(err)
	}
	if raw, e := os.ReadFile(path); e != nil || string(raw) != direct {
		t.Fatal("tracked config changed", e)
	}
	if raw, e := os.ReadFile(global); e != nil || !strings.Contains(string(raw), "/mcp/r/"+rep.Slug+"/s/notion") {
		t.Fatal("missing project", e)
	}
	if _, e := Restore(opts.StateDir, rep.BackupID); e != nil {
		t.Fatal(e)
	}
	if raw, e := os.ReadFile(global); e != nil || string(raw) != before {
		t.Fatal("global file was not restored", e)
	}
}

func TestHasLegacyHomeFalseWhenOnlyUnknownUserFileRemains(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, v := range []string{"MCPSCOPE_HOME", "MCPSCOPE_STATE_DIR", "MCPSCOPE_MANIFEST"} {
		t.Setenv(v, "")
	}
	repo := filepath.Join(home, "app")
	if err := os.MkdirAll(filepath.Join(repo, ".local", "mcpscope"), 0o700); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)
	if err := writePrivateFile(filepath.Join(repo, ".local", "mcpscope", "my-notes.txt"), []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := &manifest.Manifest{
		SchemaVersion: 1,
		Broker:        manifest.DefaultBroker(),
		Servers:       map[string]manifest.ServerConfig{},
		Repos: map[string]manifest.RepoConfig{
			"app": {Path: "$HOME/app", Vendors: []string{"claude"}},
		},
	}
	manPath := manifest.DefaultManifestPath()
	if err := manifest.Save(manPath, m); err != nil {
		t.Fatal(err)
	}
	if HasLegacyHome(manPath, m) {
		t.Fatal("expected HasLegacyHome=false when .local/mcpscope only holds unknown user files")
	}
}

func TestRestoreModifiedSymlinkReferentDirWithSymlinks(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "home") // behind a link, as every temporary folder of macOS is
	if err := os.Symlink(t.TempDir(), dir); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "state")
	refDir := filepath.Join(dir, "web-app", ".local", "mcpscope", "agy", "mcpscope-repo") // as an old version made it
	if err := os.MkdirAll(refDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writePrivateFile(filepath.Join(refDir, "a.txt"), []byte("orig"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.txt", filepath.Join(refDir, "link-a")); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(dir, "web-app", ".agents", "plugins", "mcpscope-repo")
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(refDir, linkPath); err != nil {
		t.Fatal(err)
	}
	bundleID := newBackupID("referent-test")
	bundleDir := filepath.Join(backupsRoot(state), bundleID)
	if err := os.MkdirAll(bundleDir, 0o700); err != nil {
		t.Fatal(err)
	}
	rec := BackupRecord{SchemaVersion: 1, ID: bundleID, CreatedAt: "2026-12-20T00:00:00Z", RepoSlug: "referent-test"}
	item, err := snapshotPath(bundleDir, "repo_stub", "agy", linkPath)
	if err != nil {
		t.Fatal(err)
	}
	rec.Items = []BackedUpItem{item}
	if err := saveReceipt(bundleDir, &rec); err != nil {
		t.Fatal(err)
	}
	// Mutate referent dir: change a.txt and add an extra stale file while link-a stays present.
	if err := writePrivateFile(filepath.Join(refDir, "a.txt"), []byte("mutated"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writePrivateFile(filepath.Join(refDir, "stale.txt"), []byte("extra"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(state, bundleID); err != nil {
		t.Fatalf("Restore failed on modified referent dir with symlink: %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(refDir, "a.txt")); err != nil || string(raw) != "orig" {
		t.Fatalf("expected a.txt restored to orig, got %q err=%v", string(raw), err)
	}
	if _, err := os.Lstat(filepath.Join(refDir, "stale.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected stale.txt removed on restore, err=%v", err)
	}
}

func TestAdoptRejectsReservedMCPScopeServerCollision(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "collide-repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)
	if err := writePrivateFile(filepath.Join(repo, ".mcp.json"), []byte(`{"mcpServers":{"mcpscope":{"command":"echo","args":["custom"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	mPath := filepath.Join(tmp, "manifest.json")
	stateDir := filepath.Join(tmp, "state")
	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		Broker:        manifest.DefaultBroker(),
		Servers:       map[string]manifest.ServerConfig{},
		Repos:         map[string]manifest.RepoConfig{},
	}
	if err := manifest.Save(mPath, m); err != nil {
		t.Fatal(err)
	}
	rep, err := Adopt(AdoptOptions{
		ManifestPath:    mPath,
		StateDir:        stateDir,
		RepoPath:        repo,
		TakeoverForeign: true,
		HomeDir:         tmp,
	})
	if err == nil || !strings.Contains(err.Error(), "collide-repo/.mcp.json: it has a server with the name mcpscope already") || !strings.Contains(err.Error(), "another name") {
		t.Fatalf("expected Adopt to reject non-brokered 'mcpscope' collision, got err=%v", err)
	}
	if len(rep.BlockedFiles) != 1 || filepath.Base(rep.BlockedFiles[0].Path) != ".mcp.json" || rep.BlockedFiles[0].Agent != "claude" {
		t.Errorf("the file in the way: %+v", rep.BlockedFiles)
	}
}

func TestVerifyGatewayStdioWithWorktreeAndKillTest(t *testing.T) {
	t.Run("repository files", func(t *testing.T) { verifyGatewayStdio(t, false) })
	t.Run("Claude Code project settings", func(t *testing.T) { verifyGatewayStdio(t, true) })
}

func verifyGatewayStdio(t *testing.T, claudeSettings bool) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "mcp-verify-stdio-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Setenv("HOME", dir)
	t.Setenv("MCPSCOPE_HOME", dir)
	t.Setenv("MCPSCOPE_STATE_DIR", dir)
	t.Setenv("CODEX_HOME", filepath.Join(dir, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", dir)

	repo := filepath.Join(dir, "저장소") // as it is, Node and Bun cannot send this name
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)
	repoReal, _ := filepath.EvalSymlinks(repo)

	if claudeSettings {
		// The shared file belongs to Git. The gateway belongs in the local settings.
		if err := os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("git", "-C", repo, "add", ".mcp.json").CombinedOutput(); err != nil {
			t.Fatalf("track the shared file: %v\n%s", err, out)
		}
		t.Setenv("CLAUDE_CONFIG_DIR", "")
	}

	// The shared script belongs to the imported checkout. It must run in the
	// target repository, where the marker is, even when the catalog has spaces.
	const script = `
test -f project-marker || exit 1
read -r init
echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}}'
read -r initialized
for turn in 1 2 3 4 5 6 7 8; do
  read -r line || break
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *tools/list*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"gw_ping","description":"ping"}]}}\n' "$id"
      ;;
  esac
done
`
	shared := filepath.Join(dir, "shared tools", ".agent-ssot")
	source := filepath.Join(shared, "config", "repo-capability-manifest.json")
	for path, data := range map[string]string{
		filepath.Join(repo, "project-marker"): "",
		filepath.Join(shared, "bin", "tools"): script,
		source:                                `{"servers":{"gw-stdio":{"transport":"stdio","command":"sh","args":[".agent-ssot/bin/tools"]}}}`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m, err := manifest.ImportB3(source)
	if err != nil {
		t.Fatal(err)
	}
	server := m.Servers["gw-stdio"]
	if server.AllowDaemonStdio {
		t.Fatal("an import must not approve a local command")
	}
	mPath := filepath.Join(dir, "manifest.json")
	sockPath := filepath.Join(dir, "d.sock")
	m.Broker = manifest.BrokerConfig{BaseURL: "http://127.0.0.1:0", SocketPath: sockPath}
	m.Repos["repo"] = manifest.RepoConfig{
		Path:                repoReal,
		Vendors:             []string{"claude", "codex", "agy"},
		ClaudeLocalFallback: claudeSettings,
		Servers:             map[string]manifest.ServerToggle{"gw-stdio": {Enabled: true, Exposure: "gateway"}},
	}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "gateway exposure for stdio server requires allow_daemon_stdio") {
		t.Fatalf("expected the gateway to require explicit permission, got %v", err)
	}
	server.AllowDaemonStdio = true
	m.Servers["gw-stdio"] = server
	if err := manifest.Save(mPath, m); err != nil {
		t.Fatal(err)
	}
	d, err := daemon.New(daemon.Options{ManifestPath: mPath, StateDir: dir, ListenAddr: "127.0.0.1:0", SocketPath: sockPath, WorktreeWatchInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())

	m.Broker.BaseURL = d.ListenURL()
	if err := manifest.Save(mPath, m); err != nil {
		t.Fatal(err)
	}
	if rep, err := renderer.Render(m, renderer.Options{StateDir: dir, EnsureExclude: true}); err != nil || rep.Refused {
		t.Fatalf("render failed: %+v err=%v", rep, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	vrep, err := Verify(ctx, VerifyOptions{
		ManifestPath: mPath,
		StateDir:     dir,
		HomeDir:      dir,
		RepoRef:      "repo",
		Server:       "gw-stdio",
		KillTest:     true,
	})
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if !vrep.OK || vrep.Verdict != "VERIFIED" || vrep.KillTest == nil || !vrep.KillTest.Passed ||
		vrep.LiveProbe == nil || !vrep.LiveProbe.GatewayServerPresent || vrep.LiveProbe.UpstreamToolCount != 1 {
		t.Fatalf("expected VERIFIED gateway stdio report, got %+v", vrep)
	}
	if k := vrep.KillTest; !k.RestoredEnabled || k.ToolsBeforeKill != 1 || k.ToolsWhileKilled != 0 || k.ToolsAfterRestore != 1 {
		t.Fatalf("expected the gateway to lose and regain its one tool, got %+v", k)
	}
	if !claudeSettings {
		return
	}
	if data, err := os.ReadFile(filepath.Join(repo, ".mcp.json")); err != nil || string(data) != "{}\n" {
		t.Fatalf("the shared file changed: %v", err)
	}
	path := renderer.ClaudeConfigPath(dir)
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Binding to the wrong checkout is a real failure even if the test of
	// the server itself succeeds. Make each bad setting independently.
	for _, tc := range []struct{ key, replacement, reason string }{
		{`"X-MCPScope-Worktree"`, `"Missing-Worktree"`, staleEntry},
		{`"Authorization"`, `"Missing-Authorization"`, staleEntry},
		{`"mcpscope":`, `"gw-stdio":{"command":"old"},"mcpscope":`, "is still there"},
	} {
		edited := strings.Replace(string(saved), tc.key, tc.replacement, 1)
		if edited == string(saved) {
			t.Fatalf("missing %s in the project settings", tc.key)
		}
		if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
			t.Fatal(err)
		}
		report, err := Verify(t.Context(), VerifyOptions{
			ManifestPath: mPath, StateDir: dir, HomeDir: dir, RepoRef: "repo", Server: "gw-stdio",
		})
		if err != nil || report.OK || !slices.ContainsFunc(report.VendorChecks, func(c VendorConfigCheck) bool {
			return c.Vendor == "claude" && c.ConfigPath == path && !c.OK && strings.Contains(c.Detail, tc.reason)
		}) {
			t.Fatalf("expected Claude Code to report %q, got %v, %v", tc.reason, report, err)
		}
	}
}

func TestAdoptAddsOpenCodeToManagedRepo(t *testing.T) {
	base := t.TempDir()
	repo, state, mPath := filepath.Join(base, "app"), filepath.Join(base, "state"), filepath.Join(base, "manifest.json")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)
	old := []string{"claude", "codex"}
	remote := func(name string, vendors []string) manifest.ServerConfig {
		return manifest.ServerConfig{Transport: "http", URL: "https://" + name + ".example.com/mcp", BrokerID: name, AuthTier: "broker", Vendors: vendors}
	}
	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{"shared": remote("shared", old), "narrow": remote("narrow", []string{"claude"}), "found": remote("found", []string{"claude"})},
		Repos: map[string]manifest.RepoConfig{"app": {Path: repo, Vendors: old, Worktrees: "auto", Servers: map[string]manifest.ServerToggle{
			"shared": {Enabled: true}, "narrow": {Enabled: true}, "found": {Enabled: true},
		}}},
	}
	if err := manifest.Save(mPath, m); err != nil {
		t.Fatal(err)
	}
	userFile := `{"mcp":{"found":{"type":"remote","url":"https://found.example.com/mcp"}}}`
	if err := os.WriteFile(filepath.Join(repo, "opencode.json"), []byte(userFile), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := Adopt(AdoptOptions{ManifestPath: mPath, StateDir: state, RepoPath: repo, HomeDir: base, Vendors: renderer.Agents, TakeoverForeign: true})
	if err != nil {
		t.Fatal(err)
	}
	after, err := manifest.Load(mPath)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"shared": true, "found": true, "narrow": false} {
		if got := after.Servers[name].AllowsVendor("opencode"); got != want {
			t.Errorf("%s open to OpenCode = %v, want %v", name, got, want)
		}
	}
	if after.Servers["shared"].AllowsVendor("cursor") || !containsStr(after.Repos["app"].Vendors, "opencode") {
		t.Fatalf("unexpected manifest: %+v", after)
	}
	path := filepath.Join(repo, renderer.OpenCodeConfigRel)
	endpoint := after.BrokerRepoEndpointURL("app", "found", after.Servers["found"])
	if chk := checkRenderedVendorURL(repo, "opencode", "found", endpoint, "", "", "", ""); !chk.OK {
		t.Fatalf("rendered OpenCode entry not verified: %+v", chk)
	}
	if got, _ := os.ReadFile(filepath.Join(repo, "opencode.json")); string(got) != userFile {
		t.Fatalf("user file changed: %s", got)
	}
	if _, err := Restore(state, rep.BackupID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("restore left %s: %v", path, err)
	}
}

func TestAdoptAsksBeforeRiskyEffects(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	repo, wt, mPath := filepath.Join(base, "app"), filepath.Join(base, "wt"), filepath.Join(base, "manifest.json")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)
	if out, err := exec.Command("git", "-C", repo, "worktree", "add", "-b", "wt", wt).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	global := `{"mcpServers":{"notion":{"type":"http","url":"https://mcp.notion.com/mcp"}}}`
	if err := os.WriteFile(filepath.Join(base, ".claude.json"), []byte(global), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := AdoptOptions{ManifestPath: mPath, StateDir: filepath.Join(base, "state"), RepoPath: repo, HomeDir: base, TakeoverForeign: true}
	if err := manifest.Save(mPath, &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{"notion": {Transport: "http", URL: "https://mcp.notion.com/mcp", BrokerID: "notion", AuthTier: "broker"}},
		Repos:   map[string]manifest.RepoConfig{"app": {Path: repo, Vendors: []string{"claude"}, Worktrees: "auto", Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}}},
	}); err != nil {
		t.Fatal(err)
	}
	for code, change := range map[string]func(*AdoptOptions){
		"worktree": func(o *AdoptOptions) { o.RepoPath = wt },
		"untrack":  func(o *AdoptOptions) { o.ShadowOnly = true },
		"prune":    func(o *AdoptOptions) { o.PruneGlobal = true },
	} {
		t.Run(code, func(t *testing.T) {
			o := opts
			change(&o)
			before, _ := os.ReadFile(mPath)
			if _, err := Adopt(o); !errors.Is(err, ErrNeedsConfirmation) || !strings.Contains(err.Error(), "--confirm "+code) {
				t.Fatalf("not refused: %v", err)
			}
			if after, _ := os.ReadFile(mPath); string(after) != string(before) {
				t.Fatal("a refused adoption changed the manifest")
			}
			o.DryRun = true
			rep, err := Adopt(o)
			if err != nil || len(rep.Risks) != 1 || rep.Risks[0].Code != code || rep.Risks[0].Message == "" {
				t.Fatalf("dry run did not list the risk: %+v %v", rep, err)
			}
		})
	}
	opts.ShadowOnly, opts.Confirm = true, []string{"untrack"}
	if rep, err := Adopt(opts); err != nil || rep.Mode != "track_only" {
		t.Fatalf("confirmed adoption failed: %+v %v", rep, err)
	}
}

// duringAnotherWrite runs write while another writer holds the manifest lock and adds a
// server. Only a writer that waits, and reads the manifest after that, keeps the server.
func duringAnotherWrite(t *testing.T, path string, write func() error) *manifest.Manifest {
	t.Helper()
	done := make(chan error, 1)
	err := manifest.WithLock(path, func() error {
		m, err := manifest.Load(path)
		if err != nil {
			return err
		}
		go func() { done <- write() }()
		select {
		case err := <-done:
			t.Error("did not wait for the manifest lock")
			done <- err
		case <-time.After(150 * time.Millisecond):
		}
		m.Servers["github"] = manifest.ServerConfig{Transport: "http", URL: "https://github.example.com/mcp", BrokerID: "github", AuthTier: "broker"}
		return manifest.Save(path, m)
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("still waiting for the manifest lock")
	}
	m, err := manifest.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestManifestWritersWaitForEachOther(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)
	for _, v := range []string{"MCPSCOPE_HOME", "MCPSCOPE_STATE_DIR", "MCPSCOPE_MANIFEST", "CLAUDE_CONFIG_DIR"} {
		t.Setenv(v, "")
	}
	repo := filepath.Join(home, "web-app")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)
	path, state := manifest.DefaultManifestPath(), manifest.DefaultStateDir()
	old := manifest.BrokerConfig{BaseURL: manifest.DefaultBroker().BaseURL, SocketPath: "$HOME/.local/state/mcpscope/mcpscope.sock"}
	if err := manifest.Save(path, &manifest.Manifest{SchemaVersion: manifest.SchemaVersion, Broker: old}); err != nil {
		t.Fatal(err)
	}

	m := duringAnotherWrite(t, path, func() error {
		_, err := MigrateHome(path, false)
		return err
	})
	if _, kept := m.Servers["github"]; !kept || m.Broker.SocketPath != manifest.DefaultBroker().SocketPath {
		t.Fatalf("migrate-home lost a change: %+v", m)
	}

	delete(m.Servers, "github")
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	var backup string
	m = duringAnotherWrite(t, path, func() error {
		rep, err := Adopt(AdoptOptions{ManifestPath: path, StateDir: state, RepoPath: repo, HomeDir: home})
		if err == nil {
			backup = rep.BackupID
		}
		return err
	})
	if _, kept := m.Servers["github"]; !kept || m.Repos["web-app"].Path == "" {
		t.Fatalf("adopt lost a change: %+v", m)
	}

	m = duringAnotherWrite(t, path, func() error {
		_, err := Restore(state, backup)
		return err
	})
	if len(m.Repos) != 0 {
		t.Fatalf("restore did not put the manifest back: %+v", m)
	}
}

func TestAdoptRollsBackWhileItHoldsTheLock(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write everywhere")
	}
	base, _ := filepath.EvalSymlinks(t.TempDir())
	repo, path := filepath.Join(base, "web-app"), filepath.Join(base, "manifest.json")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, repo)
	// MCPScope finds out only while it writes that it cannot write here, after other files.
	if err := os.Mkdir(filepath.Join(repo, ".codex"), 0o500); err != nil {
		t.Fatal(err)
	}
	if err := manifest.Save(path, &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{"notion": {Transport: "http", URL: "https://mcp.notion.com/mcp", BrokerID: "notion", AuthTier: "broker"}},
	}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := Adopt(AdoptOptions{ManifestPath: path, StateDir: filepath.Join(base, "state"), RepoPath: repo, HomeDir: base, Servers: []string{"notion"}})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "rolled back") {
			t.Fatalf("adoption was not rolled back: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the rollback waits for a lock that its own transaction holds")
	}
	if m, err := manifest.Load(path); err != nil || len(m.Repos) != 0 {
		t.Fatalf("the rollback left the repo in the manifest: %+v %v", m, err)
	}
	if _, err := os.Lstat(filepath.Join(repo, ".mcp.json")); !os.IsNotExist(err) {
		t.Fatalf("the rollback left a config file: %v", err)
	}
}

func TestMoveKeepsTheTeamsTrackedFile(t *testing.T) {
	s := newSandbox(t)
	web := s.newRepo("web-app")
	file := filepath.Join(web, ".mcp.json")
	s.write(file, "{}")
	s.git(web, "add", ".mcp.json")
	m := catalog("notion")
	repo := manifest.RepoConfig{Path: web, Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}}
	m.Repos["web-app"] = repo
	s.must(manifest.Save(manifest.LegacyManifestPath(), m))
	_, err := MigrateHome(s.path, true)
	s.mentions(err, "web-app", "claude_local_fallback", "true", "mcpscope migrate-home")
	repo.ClaudeLocalFallback = true
	m.Repos["web-app"] = repo
	s.must(manifest.Save(manifest.LegacyManifestPath(), m))
	_, err = MigrateHome(s.path, false)
	s.must(err)
	if s.read(file) != "{}" || !s.settings().Repos["web-app"].ClaudeLocalFallback {
		t.Error("the fallback should leave the shared file alone")
	}
}
