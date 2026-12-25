package renderer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// link puts a link into the repository.
func (r *sharedRepo) link(target, rel string) {
	r.t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(r.dir, rel)), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(r.dir, rel)); err != nil {
		r.t.Fatal(err)
	}
}

// The settings of Claude Code can move into a folder with dotfiles after the repository was connected.
// Cleaning did nothing there, and called the repository clean.
func TestSettingsBehindALink(t *testing.T) {
	r := newSharedRepo(t)
	r.write(".mcp.json", `{"mcpServers": {}}`)
	runGit(t, r.dir, "add", ".mcp.json")
	repo := r.m.Repos["web-app"]
	repo.ClaudeLocalFallback = true
	r.m.Repos["web-app"] = repo
	r.write("../.claude.json", "{\"theme\": \"dark\"}\n")
	r.render(Options{})

	r.write("../dotfiles/claude.json", r.read("../.claude.json"))
	settings := filepath.Join(r.home, ".claude.json")
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	r.link("dotfiles/claude.json", "../.claude.json")
	r.m.Servers["linear"] = manifest.ServerConfig{Transport: "http", URL: "https://mcp.linear.app/mcp", BrokerID: "linear", AuthTier: "broker"}
	repo.Servers["linear"] = manifest.ServerToggle{Enabled: true}
	r.render(Options{})
	if text := r.read("../dotfiles/claude.json"); !strings.Contains(text, "/s/linear") {
		t.Errorf("the change did not reach the file behind the link: %s", text)
	}
	r.clean()
	if text := r.read("../dotfiles/claude.json"); strings.Contains(text, "/mcp/r/") || !strings.Contains(text, `"theme": "dark"`) {
		t.Errorf("the settings after a disconnect: %s", text)
	}
	if target, err := os.Readlink(settings); target != "dotfiles/claude.json" {
		t.Errorf("the link of the owner is gone: %v", err)
	}
}
