package scanner

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
)

// Antigravity turns a global plugin off by the name of its folder, not by the names of its servers.
// The setting does not reach a plugin of a project, also when its folder has the same name.
func TestScanSkipsDisabledGlobalPluginsOfAntigravity(t *testing.T) {
	home, repo := t.TempDir(), realTempDir(t)
	t.Setenv("HOME", home)
	config := filepath.Join(home, ".gemini", "config")
	global := filepath.Join(config, "mcp_config.json")
	disabled := filepath.Join(config, "plugins", "sample-off", "mcp_config.json")
	enabled := filepath.Join(config, "plugins", "sample-on", "mcp_config.json")
	project := filepath.Join(repo, ".agents", "plugins", "sample-off", "mcp_config.json")
	for i, path := range []string{global, disabled, enabled, project} {
		mustMkdir(t, filepath.Dir(path))
		mustWrite(t, path, fmt.Sprintf(`{"mcpServers":{"example-server-%d":{"command":"echo"}}}`, i))
	}
	mustWrite(t, filepath.Join(config, "config.json"), `{"plugins":{"sample-off":{"enabled":false},"sample-on":{"enabled":true}}}`)

	report, err := ScanRoots([]string{repo}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	paths := func(configs []DiscoveredConfig) (found []string) {
		for _, c := range configs {
			found = append(found, c.ConfigPath)
		}
		return found
	}
	if got, want := paths(report.GlobalConfigs), []string{global, enabled}; !slices.Equal(got, want) {
		t.Errorf("global configs: got %q, want %q", got, want)
	}
	if got, want := paths(report.Configs), []string{project}; !slices.Equal(got, want) {
		t.Errorf("project configs: got %q, want %q", got, want)
	}
}
