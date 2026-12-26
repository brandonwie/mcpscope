package migrate

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// verify said that a repository reaches a server when Codex did not start there because of another server, or left
// this one out. It looked only at the file in the folder, and never at what the settings of the person do to it.
func TestVerifyReadsTheOwnSettingsOfCodex(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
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
	webApp, noGateway, on := filepath.Join(home, "web-app"), false, manifest.ServerToggle{Enabled: true}
	address := func(name string) string {
		return "[mcp_servers." + name + "]\nurl = \"http://127.0.0.1:18787/mcp/r/web-app/s/" + name + "\"\n"
	}
	write(filepath.Join(webApp, ".codex", "config.toml"), address("figma")+address("notion"))
	initGitRepo(t, webApp)
	verify := func(own, server string, agents ...string) (failed, warned []string) {
		t.Helper()
		write(filepath.Join(home, ".codex", "config.toml"), "[projects.\""+webApp+"\"]\ntrust_level = \"trusted\"\n"+own)
		m := &manifest.Manifest{
			SchemaVersion: manifest.SchemaVersion,
			Broker:        manifest.BrokerConfig{BaseURL: "http://127.0.0.1:18787", SocketPath: filepath.Join(home, "no.sock")},
			Servers:       map[string]manifest.ServerConfig{},
			Repos: map[string]manifest.RepoConfig{"web-app": {
				Path: webApp, Vendors: agents, Gateway: &noGateway, Servers: map[string]manifest.ServerToggle{"figma": on, "notion": on}}},
		}
		for _, name := range []string{"figma", "notion"} {
			m.Servers[name] = manifest.ServerConfig{Transport: "http", URL: "https://mcp." + name + ".example/mcp", BrokerID: name, AuthTier: "broker"}
		}
		path := filepath.Join(home, "manifest.json")
		if err := manifest.Save(path, m); err != nil {
			t.Fatal(err)
		}
		rep, err := Verify(context.Background(), VerifyOptions{
			StateDir: home, ManifestPath: path, RepoRef: "web-app", Server: server, HomeDir: home, CodexHome: filepath.Join(home, ".codex"),
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range rep.Conflicts { // the app finds its words with the message
			if slices.Contains(rep.Failures, c.Message) {
				failed = append(failed, c.Server+" "+c.Code)
			} else if slices.Contains(rep.Warnings, c.Message) {
				warned = append(warned, c.Server+" "+c.Code)
			}
		}
		return failed, warned
	}
	const command, off, key = "[mcp_servers.figma]\ncommand = \"figma-mcp\"\n", "[mcp_servers.figma]\nenabled = false\n", "[mcp_servers.figma]\nurl = \"https://mcp.figma.example/mcp\"\nbearer_token_env_var = \"FIGMA_KEY\"\nenabled = false\n"
	for _, tc := range []struct {
		name, own, server string
		want              []string
	}{
		{"Codex has every server", "", "figma", nil},
		{"Codex does not start because of this one", command, "figma", []string{"figma codex_does_not_start"}},
		{"Codex does not start because of another one", command, "notion", []string{"figma codex_does_not_start"}},
		{"Codex leaves this one out", off, "figma", []string{"figma off_in_codex"}},
		{"Codex leaves another one out", off, "notion", nil},
		{"Codex has another key for this one", key, "figma", []string{"figma own_key_in_codex"}},
		{"Codex has another key for another one", key, "notion", nil},
	} {
		if failed, warned := verify(tc.own, tc.server, "codex"); !slices.Equal(failed, tc.want) || len(warned) != 0 {
			t.Errorf("%s: failed %q, want %q; warned %q", tc.name, failed, tc.want, warned)
		}
	}
	// Codex is no agent there any more, so nobody expects the server in it.
	if failed, warned := verify(command, "notion", "claude"); len(failed) != 0 || !slices.Equal(warned, []string{"figma codex_does_not_start"}) {
		t.Errorf("a file of Codex that stayed: failed %q, warned %q", failed, warned)
	}
}
