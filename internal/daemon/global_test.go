package daemon

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
)

// Exercise the renderer, the personal file and the real service handler
// together. No sign-in, agent executable or network access is required.
func TestGlobalGrantLifecycle(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	path := filepath.Join(state, "manifest.json")
	for k, v := range map[string]string{"HOME": home, "CLAUDE_CONFIG_DIR": "", "CODEX_HOME": "", "MCPSCOPE_STATE_DIR": state, "MCPSCOPE_HOME": state, "MCPSCOPE_MANIFEST": path} {
		t.Setenv(k, v)
	}
	m := emptyManifest()
	m.Servers["notes"] = manifest.ServerConfig{Transport: "http", URL: "https://notes.example.invalid/mcp", BrokerID: "account-alias", AuthTier: "broker"}
	m.Servers["other"] = manifest.ServerConfig{Transport: "http", URL: "https://other.example.invalid/mcp", AuthTier: "broker"}
	m.Servers["clock"] = manifest.ServerConfig{Transport: "stdio", Command: "fixture-clock"}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	d, err := New(Options{ManifestPath: path, StateDir: state})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	change := func(name string, on bool) {
		t.Helper()
		o := migrate.GlobalOptions{Server: name, Enabled: on}
		if on {
			o.Agents = []string{"claude"}
		}
		if _, err := migrate.SwitchGlobal(o); err != nil {
			t.Fatal(err)
		}
	}
	get := func(id string) string {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(home, ".claude.json"))
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			MCPServers map[string]struct {
				Headers map[string]string
				URL     string
			}
		}
		if err := json.Unmarshal(body, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.MCPServers[id].URL != m.GlobalEndpoint(id) {
			t.Fatal("wrong personal endpoint")
		}
		header := doc.MCPServers[id].Headers["Authorization"]
		if header == "" || strings.Contains(header, d.ownToken()) {
			t.Fatal("personal file must only have the grant for this server")
		}
		return header
	}
	probe := func(route, header string, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", "http://127.0.0.1"+route, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", header)
		w := httptest.NewRecorder()
		d.routes(false).ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s: status %d, want %d", route, w.Code, want)
		}
	}
	const route = "/mcp/g/account-alias"
	change("notes", true)
	first := get("notes")
	probe(route, first, 200)
	probe("/mcp/s/account-alias", first, 401)
	session := d.grants[scope{manifest.GlobalScope, "account-alias"}].ctx
	if _, err := migrate.SwitchGlobal(migrate.GlobalOptions{Server: "notes", Enabled: true, Agents: []string{"claude", "codex"}}); err != nil {
		t.Fatal(err)
	}
	probe(route, first, 401)
	if session.Err() == nil {
		t.Fatal("previous grant still active after changing agents")
	}
	first = get("notes")
	probe(route, first, 200)
	change("other", true)
	probe("/mcp/g/other", first, 401)
	probe("/mcp/g/other", get("other"), 200)
	change("clock", true)
	d.maybeReloadManifest()
	if grant := d.stdioGrants[scope{manifest.GlobalScope, "clock"}]; !grant.Enabled || grant.Mode != "shim" {
		t.Fatal("missing personal stdio grant")
	}
	change("notes", false)
	probe(route, first, 401)
	probe(route, "Bearer "+d.ownToken(), 404)
	probe("/mcp/g/other", get("other"), 200)
	change("notes", true)
	probe(route, first, 401)
	probe(route, get("notes"), 200)
	change("clock", false)
	d.maybeReloadManifest()
	if _, ok := d.stdioGrants[scope{manifest.GlobalScope, "clock"}]; ok {
		t.Fatal("the global shim grant survived a switch off")
	}
}

func TestGlobalTemporarilyRetiresGatewayAndNativeGrants(t *testing.T) {
	dir := t.TempDir()
	for k, v := range map[string]string{"HOME": dir, "MCPSCOPE_HOME": dir, "MCPSCOPE_STATE_DIR": dir, "MCPSCOPE_MANIFEST": filepath.Join(dir, "manifest.json"), "CODEX_HOME": filepath.Join(dir, ".codex"), "CLAUDE_CONFIG_DIR": ""} {
		t.Setenv(k, v)
	}
	m := emptyManifest()
	m.Servers["notes"] = manifest.ServerConfig{Transport: "http", URL: "https://notes.example.invalid/mcp", AuthTier: "broker"}
	for _, name := range []string{"native", "gateway"} {
		m.Repos[name] = manifest.RepoConfig{Path: "$HOME/" + name, Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notes": {Enabled: true, Exposure: name}}}
	}
	if err := manifest.Save(manifest.DefaultManifestPath(), m); err != nil {
		t.Fatal(err)
	}
	d, err := New(Options{ManifestPath: manifest.DefaultManifestPath(), StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	if _, err := d.gatewayTarget("gateway", "notes"); err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{true, false} {
		m, err = m.WithGlobal("notes", on, []string{"claude"})
		if err != nil {
			t.Fatal(err)
		}
		if err = manifest.Save(manifest.DefaultManifestPath(), m); err != nil {
			t.Fatal(err)
		}
		if err = d.reloadManifest(); err != nil {
			t.Fatal(err)
		}
		if _, err = d.gatewayTarget("gateway", "notes"); (err == nil) == on {
			t.Fatalf("gateway while Global=%t: %v", on, err)
		}
		if _, _, _, ok := d.lookup(scope{"native", "notes"}); ok == on {
			t.Fatalf("native grant while Global=%t", on)
		}
		if _, _, _, ok := d.lookup(scope{manifest.GlobalScope, "notes"}); ok != on {
			t.Fatalf("missing global grant while Global=%t", on)
		}
	}
}
