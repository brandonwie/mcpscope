package audit

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAGYSourcesAndGlobalPlanHash(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	global := filepath.Join(home, ".gemini/config/mcp_config.json")
	for _, p := range []string{global, filepath.Join(home, ".gemini/config/plugins/demo/mcp_config.json"), filepath.Join(repo, ".agents/mcp_config.json")} {
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(`{"mcpServers":{"example":{"command":"echo"}}}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	opts := Options{RepoPath: repo, HomeDir: home}
	a, err := Run(opts)
	if err != nil || len(a.GlobalSources) != 2 || len(a.Repos) != 1 || len(a.Repos[0].Sources) != 1 {
		t.Fatalf("%+v %v", a, err)
	}
	if err := os.WriteFile(global, []byte(`{"mcpServers":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := Run(opts)
	if err != nil || a.Repos[0].PlanSHA256 == b.Repos[0].PlanSHA256 {
		t.Fatal("stale plan after global edit", err)
	}
}
