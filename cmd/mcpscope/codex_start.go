package main

import (
	"fmt"
	"slices"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// codexStops says why Codex does not start with the settings in a folder of a repository, and how to change
// that. It is empty when Codex starts.
func codexStops(trust *audit.CodexTrust, m *manifest.Manifest, slug, dir string) string {
	clashes := trust.Servers().Clashes(m, slug, dir)
	if len(clashes) == 0 {
		return ""
	}
	why := fmt.Sprintf("Codex does not start with the settings of %s, because its own ones reach %s in another way.", slug, inWords(renderer.ClashingServers(clashes)))
	if audit.CodexFileStayed(m.Repos[slug]) {
		return why + " To take away what MCPScope left there: mcpscope adopt " + shellPath(dir)
	}
	return why + " " + outOfCodex(clashes...)
}

func outOfCodex(clashes ...renderer.CodexClash) string {
	return "To take " + renderer.OutOfCodex(clashes...) + ": " + renderer.RemoveFromCodex(clashes...)
}

// codexStopped is codexStops for a repository. Where Codex does not trust the folder, it ignores these
// settings and starts.
func codexStopped(trust *audit.CodexTrust, m *manifest.Manifest, slug string) string {
	dir, err := manifest.ExpandHome(m.Repos[slug].Path)
	if err != nil {
		return ""
	}
	why := codexStops(trust, m, slug, dir)
	if why == "" || trust.In(dir) != audit.Trusted { // The level takes longer.
		return ""
	}
	return why
}

// sayStopped prints that line below what a command changed in some repositories.
func sayStopped(m *manifest.Manifest, slugs ...string) {
	trust := audit.LoadCodexTrust()
	for _, slug := range slugs {
		if why := codexStopped(trust, m, slug); why != "" {
			say("%s\n", why)
		}
	}
}

// codexRefused says that Codex cannot use a server in a repository, because its own settings have another key
// for it. Where Codex ignores the folder, that does not matter yet.
func codexRefused(m *manifest.Manifest, slug, server string) string {
	trust, repo := audit.LoadCodexTrust(), m.Repos[slug]
	dir, err := manifest.ExpandHome(repo.Path)
	if err != nil || trust.Of(repo) != audit.Trusted || !slices.Contains(trust.Servers().WithOwnKey(m, slug, dir), server) {
		return ""
	}
	return fmt.Sprintf("Codex cannot use %s in %s, because its own settings have another key for it. %s", server, slug, outOfCodex(renderer.CodexClash{Server: server}))
}
