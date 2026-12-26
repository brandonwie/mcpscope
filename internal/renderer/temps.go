package renderer

import (
	"cmp"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// TempLine hides the files and folders that MCPScope completes before they get their own name. The access token
// can be in them, and a command that ends in the middle leaves them there. Nobody else has such a line.
const TempLine = ".mcpscope-*.tmp"

// tempName matches the names that they get from os.CreateTemp and os.MkdirTemp. Others are not ours.
var tempName = regexp.MustCompile(`^\.mcpscope-(bk-)?[0-9]+\.tmp$`)

// tempsIn returns what stopped commands left in some folders. Nobody needs it any more, whatever its age is,
// because the caller has the lock of the manifest. Only Begin writes without it, and where its file does not come
// the caller writes one.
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
		for file := agentFiles[v][0]; filepath.Dir(file) != "."; file = filepath.Dir(file) {
			if link, _ := above(dir, file); !link {
				places = append(places, filepath.Join(dir, filepath.Dir(file)))
			}
		}
	}
	return places
}

// writtenOutside returns the other folders: those of MCPScope itself, the ones with the lines that hide the files of
// some repositories, and those with the settings of an agent for all work. A connect or an import can take servers
// out of these.
func (o Options) writtenOutside(repos ...string) []string {
	home, _ := os.UserHomeDir()
	files := append(scanner.GlobalAGYPaths(home), ClaudeConfigPath(o.ClaudeConfigDir), o.forAllWork("codex"))
	for _, dir := range repos {
		if common := commonDir(dir); common != "" {
			files = append(files, filepath.Join(common, "info", "exclude"))
		}
	}
	state := cmp.Or(o.StateDir, manifest.DefaultStateDir())
	places := []string{state, manifest.ReceiptsDir(state)}
	for _, file := range files {
		places = append(places, filepath.Dir(realFile(file)))
	}
	slices.Sort(places)
	return slices.Compact(places)
}

// RemoveTemps removes what stopped commands left in some repositories or worktrees, and outside of them. The caller
// has the lock of the manifest.
func RemoveTemps(opts Options, dirs ...string) {
	places := opts.writtenOutside(dirs...)
	for _, dir := range dirs {
		places = append(places, writtenIn(dir)...)
	}
	for _, path := range tempsIn(places...) {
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
