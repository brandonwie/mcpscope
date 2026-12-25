package renderer

import (
	"os"
	"path/filepath"
	"regexp"
)

// TempLine hides the files and folders that MCPScope completes before they get their own name. The access token
// can be in them, and a command that ends in the middle leaves them there. Nobody else has such a line.
const TempLine = ".mcpscope-*.tmp"

// tempName matches the names that they get from os.CreateTemp and os.MkdirTemp. Others are not ours.
var tempName = regexp.MustCompile(`^\.mcpscope-(bk-)?[0-9]+\.tmp$`)

// tempsIn returns what stopped commands left in some folders. Nobody needs it any more, whatever its age is,
// because only the one that has the lock of the manifest writes there.
func tempsIn(dirs ...string) (paths []string) {
	for _, dir := range dirs {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if tempName.MatchString(e.Name()) {
				paths = append(paths, filepath.Join(dir, e.Name()))
			}
		}
	}
	return paths
}

// writtenIn returns the folders in which MCPScope writes for the agents of a repository or worktree. What is
// behind a link is none of them.
func writtenIn(dir string) []string {
	places := []string{dir}
	for _, v := range Agents {
		if link, _ := above(dir, agentFiles[v][0]); link {
			continue
		}
		for up := filepath.Dir(agentFiles[v][0]); up != "."; up = filepath.Dir(up) {
			places = append(places, filepath.Join(dir, up))
		}
	}
	return places
}

// RemoveTemps removes what stopped commands left in a repository or worktree. The caller has the lock of the
// manifest.
func RemoveTemps(dir string) {
	for _, path := range tempsIn(writtenIn(dir)...) {
		_ = os.RemoveAll(path)
	}
}

// removeTemps does this for some folders, and tells it.
func (r *reconciler) removeTemps(dirs ...string) error {
	if r.DryRun {
		return nil
	}
	const why = "a command that was stopped left this"
	for _, path := range tempsIn(dirs...) {
		if r.CheckOnly {
			_ = r.action("all", path, "drift", why)
			continue
		}
		if err := r.stopped(); err != nil {
			return err
		}
		if err := os.RemoveAll(path); err != nil {
			_ = r.action("all", path, "kept", why+", and MCPScope cannot remove it ("+err.Error()+")")
			continue
		}
		_ = r.action("all", path, "removed", why)
	}
	return nil
}
