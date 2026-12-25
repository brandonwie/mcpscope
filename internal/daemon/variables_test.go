package daemon

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// The settings have only the name of a variable in the place of a key. The service puts its value there,
// and it does not start a server that would get the name as its key.
func TestALocalServerGetsTheValueOfAVariable(t *testing.T) {
	const script = `
read -r init
echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}}'
read -r initialized
while read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"with-%s"}]}}\n' "$id" "$API_KEY"
done
`
	dir, err := os.MkdirTemp("/tmp", "mcp-var-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	figma := manifest.ServerConfig{Transport: "stdio", Command: "sh", Args: []string{"-c", script}, Env: map[string]string{"API_KEY": "${MCPSCOPE_TEST_KEY}"}, StdioMode: "daemon_managed", AllowDaemonStdio: true}
	missing, path := figma, figma
	missing.Env = map[string]string{"API_KEY": "${MCPSCOPE_TEST_NO_SUCH_VARIABLE}"}
	path.Env = map[string]string{"API_KEY": "${PATH}"}
	shell := filepath.Join(dir, "shell") // that adds a folder at its start
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nPATH=$PATH:/from/the/shell\nexport PATH\nshift 2\nexec /bin/sh \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	t.Setenv("PATH", "/usr/bin:/bin")
	m := &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion, Broker: manifest.BrokerConfig{BaseURL: "http://127.0.0.1:8787", SocketPath: filepath.Join(dir, "d.sock")},
		Servers: map[string]manifest.ServerConfig{"figma": figma, "sentry": missing, "playwright": path},
		Repos: map[string]manifest.RepoConfig{"web-app": {Path: dir, Vendors: []string{"codex"},
			Servers: map[string]manifest.ServerToggle{"figma": {Enabled: true}, "sentry": {Enabled: true}, "playwright": {Enabled: true}}}},
	}
	settings := filepath.Join(dir, "manifest.json")
	if err := manifest.Save(settings, m); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MCPSCOPE_TEST_KEY", "the-value")
	d, err := New(Options{ManifestPath: settings, StateDir: dir, ListenAddr: "127.0.0.1:0", SocketPath: m.Broker.SocketPath, WorktreeWatchInterval: -1})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	token, err := manifest.ReadLocalToken(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for server, wants := range map[string][]string{
		"figma":      {`"with-the-value"`},
		"playwright": {`"with-/usr/bin:/bin:/from/the/shell"`},
		"sentry":     {"The service does not have the environment variable MCPSCOPE_TEST_NO_SUCH_VARIABLE, and sentry needs it", "mcpscope service restart"},
	} {
		req, _ := http.NewRequestWithContext(ctx, "POST", d.ListenURL()+"/mcp/r/web-app/s/"+server, strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-MCPScope-Cache", "bypass") // without it a problem is quiet
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		answer, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		for _, want := range wants {
			if !strings.Contains(string(answer), want) {
				t.Errorf("%s: no %q in %s", server, want, answer)
			}
		}
	}
}
