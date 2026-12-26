package migrate

import (
	"fmt"
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// LeftFolder is a folder with entries of MCPScope that the settings lost.
type LeftFolder struct{ Path, Note, Repair string }

// LeftFolders finds them, and tells how the entries go away. A disconnect that leaves the files says so itself, and
// that is what its owner wanted.
func LeftFolders(m *manifest.Manifest, stateDir string) (folders []LeftFolder) {
	left := renderer.FindLeftBehind(m, renderer.Options{StateDir: stateDir})
	if len(left) == 0 {
		return nil
	}
	backups, _ := ListBackups(stateDir) // `mcpscope backups` says when nobody can read them
	for _, l := range left {
		last := slices.IndexFunc(backups, func(b BackupRecord) bool { // a copy of servers that Git can take is no change of the settings
			return b.RestoredAt == "" && b.item("manifest") != nil && renderer.SameFolder(b.RepoPath, l.Folder)
		})
		if last >= 0 && backups[last].Kind == "disconnect" {
			continue
		}
		folder, name := renderer.ShellPath(l.Folder), freeName(m, stateDir, l.Slug, l.Folder)
		folders = append(folders, LeftFolder{l.Folder,
			fmt.Sprintf("%s is not connected any more, but its config files still have the servers and the access token of MCPScope.", renderer.Tilde(l.Folder)),
			fmt.Sprintf("Remove them with: mcpscope adopt %s --slug %s && mcpscope remove-repo %s --clean", folder, name, name)})
	}
	return folders
}
