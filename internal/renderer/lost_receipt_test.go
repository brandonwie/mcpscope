package renderer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// When MCPScope is killed in the middle of a render, the config files are written, but nothing says that
// MCPScope wrote them. The next render has to go on, and to know its entries again.
func TestRenderAfterItsReceiptWasLost(t *testing.T) {
	r := newSharedRepo(t)
	r.ownFiles()
	repo := r.m.Repos["web-app"]
	r.m.Servers["playwright"] = manifest.ServerConfig{Transport: "stdio", Command: "npx", Args: []string{"-y", "@playwright/mcp"}}
	r.m.Servers["figma"] = manifest.ServerConfig{Transport: "stdio", Command: "figma-mcp", StdioMode: "direct"}
	repo.Servers["playwright"] = manifest.ServerToggle{Enabled: true}
	repo.Servers["figma"] = manifest.ServerToggle{Enabled: true}
	r.render(Options{})
	before := map[string]string{}
	for _, rel := range r.configs {
		before[rel] = r.read(rel)
	}

	receipt := filepath.Join(manifest.ReceiptsDir(manifest.DefaultStateDir()), "web-app.json")
	if err := os.Remove(receipt); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(r.dir, ".opencode/opencode.json")); err != nil { // its turn did not come
		t.Fatal(err)
	}
	r.render(Options{})
	for _, rel := range r.configs[:3] {
		if got := r.read(rel); got != before[rel] {
			t.Errorf("%s changed:\n%s", rel, got)
		}
	}
	if _, err := os.Stat(receipt); err != nil {
		t.Error(err)
	}

	delete(repo.Servers, "notion")
	delete(repo.Servers, "playwright")
	r.render(Options{})
	for _, rel := range r.configs {
		if got := r.read(rel); strings.Contains(got, "notion") || strings.Contains(got, "playwright") {
			t.Errorf("MCPScope does not know its entries in %s any more:\n%s", rel, got)
		}
	}
	if got := r.read(".mcp.json"); !strings.Contains(got, r.postgres) {
		t.Errorf("the server of the owner is gone:\n%s", got)
	}
}
