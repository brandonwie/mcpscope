package migrate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// The app chooses its words and its buttons by the code. So each finding of the audit that makes a
// failure or a warning has to be in the report, with the same text.
func TestVerifyNamesTheConflictsBehindItsTexts(t *testing.T) {
	home := t.TempDir()
	for name, value := range map[string]string{
		"HOME": home, "MCPSCOPE_HOME": home, "MCPSCOPE_STATE_DIR": home, "CODEX_HOME": filepath.Join(home, ".codex"), "CLAUDE_CONFIG_DIR": home,
	} {
		t.Setenv(name, value)
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	remote := func(name string) manifest.ServerConfig {
		return manifest.ServerConfig{Transport: "http", URL: "https://mcp." + name + ".example/mcp", BrokerID: name, AuthTier: "broker"}
	}
	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		Broker:        manifest.BrokerConfig{BaseURL: "http://127.0.0.1:18787", SocketPath: filepath.Join(home, "no.sock")},
		Servers:       map[string]manifest.ServerConfig{"figma": remote("figma"), "notion": remote("notion")},
		Repos:         map[string]manifest.RepoConfig{},
	}
	for slug, vendors := range map[string][]string{"web-app": {"claude", "codex"}, "docs-site": {"claude"}} {
		dir := filepath.Join(home, slug)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		initGitRepo(t, dir)
		on := manifest.ServerToggle{Enabled: true}
		m.Repos[slug] = manifest.RepoConfig{Path: dir, Vendors: vendors, Servers: map[string]manifest.ServerToggle{"figma": on, "notion": on}}
	}
	manifestPath := filepath.Join(home, "manifest.json")
	if err := manifest.Save(manifestPath, m); err != nil {
		t.Fatal(err)
	}
	// Somebody has changed the entry of Claude Code by hand, Codex has the server in its global
	// settings too, and it does not trust the folder.
	write(filepath.Join(home, "web-app", ".mcp.json"), `{"mcpServers":{"figma":{"type":"http","url":"https://mcp.figma.example/mcp"}}}`)
	write(filepath.Join(home, "web-app", ".codex", "config.toml"), "")
	write(filepath.Join(home, ".codex", "config.toml"), "[mcp_servers.figma]\nurl = \"https://mcp.figma.example/mcp\"\n")

	verify := func(slug, server string) *VerifyReport {
		t.Helper()
		rep, err := Verify(context.Background(), VerifyOptions{
			StateDir: home, ManifestPath: manifestPath, RepoRef: slug, Server: server, HomeDir: home, CodexHome: filepath.Join(home, ".codex"),
		})
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	kinds := func(rep *VerifyReport) []string {
		found := []string{}
		for _, c := range rep.Conflicts {
			if !slices.Contains(rep.Failures, c.Message) && !slices.Contains(rep.Warnings, c.Message) {
				t.Errorf("no failure and no warning says %q", c.Message)
			}
			found = append(found, c.Vendor+" "+c.Code)
		}
		slices.Sort(found)
		return found
	}
	if got, want := kinds(verify("web-app", "figma")), []string{
		"claude direct_url_bypassing_broker", "codex codex_missing_trust_row", "codex global_direct_shadows_or_duplicates",
	}; !slices.Equal(got, want) {
		t.Errorf("figma: got %q, want %q", got, want)
	}
	if got, want := kinds(verify("web-app", "notion")), []string{"codex codex_missing_trust_row"}; !slices.Equal(got, want) {
		t.Errorf("notion: got %q, want %q", got, want)
	}

	// Codex may not use figma here, so render gives it no entry. A test that wants one would never pass.
	only := m.Servers["figma"]
	only.Vendors = []string{"claude"}
	m.Servers["figma"] = only
	if err := manifest.Save(manifestPath, m); err != nil {
		t.Fatal(err)
	}
	closed := verify("web-app", "figma")
	if len(closed.VendorChecks) != 1 || closed.VendorChecks[0].Vendor != "claude" {
		t.Errorf("only Claude Code can have an entry: %+v", closed.VendorChecks)
	}
	if said := strings.Join(closed.Failures, "\n"); strings.Contains(strings.ToLower(said), "codex") {
		t.Errorf("a failure about an agent that does not get the server: %s", said)
	}
	if got, want := kinds(closed), []string{"claude direct_url_bypassing_broker", "codex global_direct_shadows_or_duplicates"}; !slices.Equal(got, want) {
		t.Errorf("figma for Claude Code alone: got %q, want %q", got, want)
	}

	out, err := json.Marshal(verify("docs-site", "notion"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"conflicts":[]`) {
		t.Errorf("a list that is empty is still a list: %s", out)
	}

	// Codex gets notion from nobody when it does not start.
	real, err := filepath.EvalSymlinks(filepath.Join(home, "web-app"))
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(home, "web-app", ".codex", "config.toml"), "[mcp_servers.notion]\nurl = \"http://127.0.0.1:18787/mcp/r/web-app/s/notion\"\n")
	write(filepath.Join(home, ".codex", "config.toml"), "[projects.\""+real+"\"]\ntrust_level = \"trusted\"\n[mcp_servers.notion]\ncommand = \"notion-mcp\"\n")
	rep := verify("web-app", "notion")
	if got, want := kinds(rep), []string{"codex codex_does_not_start"}; !slices.Equal(got, want) || !slices.ContainsFunc(rep.Failures, func(text string) bool { return strings.HasPrefix(text, "Codex does not start in ") }) {
		t.Errorf("notion: got %q, want %q: %q", got, want, rep.Failures)
	}
}
