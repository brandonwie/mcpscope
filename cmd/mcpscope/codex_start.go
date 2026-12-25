package main

import (
	"fmt"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// codexStops says why Codex does not start with the settings in a folder of a repository, and how to change
// that. It is empty when Codex starts.
func codexStops(m *manifest.Manifest, slug, dir string) string {
	clashes := audit.LoadCodexTrust().Servers().Clashes(m, slug, dir)
	if len(clashes) == 0 {
		return ""
	}
	return fmt.Sprintf("Codex does not start with the settings of %s, because its own ones reach %s in another way. To change that: %s",
		slug, inWords(renderer.ClashingServers(clashes)), renderer.RemoveFromCodex(clashes...))
}

// codexStopped is codexStops for a repository. Where Codex does not trust the folder, it ignores these
// settings and starts.
func codexStopped(m *manifest.Manifest, slug string) string {
	dir, err := manifest.ExpandHome(m.Repos[slug].Path)
	if err != nil || audit.LoadCodexTrust().In(dir) != audit.Trusted {
		return ""
	}
	return codexStops(m, slug, dir)
}
