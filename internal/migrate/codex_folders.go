package migrate

import (
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// CodexFolders returns the folders of the connected repositories, and those in which MCPScope wrote for Codex before.
// Only a backup still knows the folders of a repository that is not connected any more.
func CodexFolders(m *manifest.Manifest, stateDir string) (dirs []string) {
	for slug := range m.Repos {
		dirs = append(dirs, renderer.Folders(m, slug)...)
	}
	backups, _ := ListBackups(stateDir) // `mcpscope backups` says when nobody can read them
	for _, rec := range backups {
		for _, item := range rec.Items {
			if item.Kind == "repo_stub" && item.Vendor == "codex" {
				dirs = append(dirs, realPath(item.folder()))
			}
		}
	}
	slices.Sort(dirs)
	return slices.Compact(dirs)
}
