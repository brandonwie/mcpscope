package renderer

import (
	"encoding/json"
	"fmt"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// PersonalEntry builds one native agent entry without project ownership marks.
// remoteKey is specific to this Global grant. It is never the daemon's key.
func PersonalEntry(m *manifest.Manifest, name, agent, remoteKey, manifestPath string, opts Options) (string, error) {
	srv, ok := m.Servers[name]
	if !ok || !srv.AllowsVendor(agent) || srv.GlobalProblem() != "" || srv.UsesDaemonProxy() && remoteKey == "" {
		return "", fmt.Errorf("cannot make %s global for %s", name, agent)
	}
	r := &reconciler{Options: opts.complete(), m: m, slug: manifest.GlobalScope, token: remoteKey, personalManifest: manifestPath}
	if agent == "codex" {
		d := tomlDoc{owned: map[string]bool{}, on: map[string]bool{name: true}}
		text := d.render(r, "", []string{name}, map[string]manifest.ServerConfig{name: srv})
		tables, err := CodexServerEntries(text)
		if err != nil {
			return "", err
		}
		if tables[name] == "" {
			return "", fmt.Errorf("cannot write a table for %s in Codex", name)
		}
		return tables[name], nil
	}
	data, err := json.Marshal(r.entry("", agent, name, srv))
	return string(data), err
}
