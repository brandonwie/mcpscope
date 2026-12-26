package renderer

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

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
func tempsIn(dirs ...string) []string {
	return temporaryPaths(false, dirs...)
}

// NeedsTempLine counts the folders that RemoveFolder kept for their owner too.
// No later command may delete them, but Git must not see their contents either.
func NeedsTempLine(dir string) bool {
	return len(temporaryPaths(true, writtenIn(dir)...)) > 0
}

func temporaryPaths(includeKept bool, dirs ...string) (paths []string) {
	for _, dir := range dirs {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			name := e.Name()
			if stem, kept := strings.CutSuffix(name, "-kept.tmp"); includeKept && kept {
				name = stem + ".tmp"
			}
			if tempName.MatchString(name) {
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

// StoppedIn returns the folders in which a change with a backup was writing when it stopped. A restore also writes to
// places that nobody finds later, such as the one behind a link of the owner. The package with the backups sets it,
// because that one needs this one.
var StoppedIn = func(stateDir string) (folders []string) { return nil }

// writtenOutside returns the other folders: those of MCPScope itself, the ones with the lines that hide the files of
// some repositories, those with the settings of an agent for all work, and those of StoppedIn. A connect or an import
// can take servers out of the settings.
func (o Options) writtenOutside(repos ...string) []string {
	home, _ := os.UserHomeDir()
	files := append(scanner.GlobalAGYPaths(home), ClaudeConfigPath(o.ClaudeConfigDir), o.forAllWork("codex"))
	for _, dir := range repos {
		if common := commonDir(dir); common != "" {
			files = append(files, filepath.Join(common, "info", "exclude"))
		}
	}
	state := cmp.Or(o.StateDir, manifest.DefaultStateDir())
	places := append(StoppedIn(state), state, manifest.ReceiptsDir(state))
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
		_ = removeAll(path)
	}
}

// RemoveFolder takes a folder away in one step, so that nobody ever finds a part of it. ready gets its turn when nobody
// finds the folder any more, and its error brings it back.
func RemoveFolder(path string, ready func(folder string) error) error {
	tmp, err := os.MkdirTemp(filepath.Dir(path), ".mcpscope-bk-*.tmp")
	if err != nil {
		return FileError(path, err)
	}
	folder := filepath.Join(tmp, filepath.Base(path))
	if err := os.Rename(path, folder); err != nil {
		return errors.Join(FileError(path, err), os.Remove(tmp))
	}
	if err := ready(folder); err != nil {
		if os.Rename(folder, path) == nil {
			return errors.Join(err, os.Remove(tmp))
		}
		kept := strings.TrimSuffix(tmp, ".tmp") + "-kept.tmp" // Git does not see it, and tempName does not fit
		return errors.Join(fmt.Errorf("somebody made a new one at the same time, so the old one is in %s now", Tilde(kept)), os.Rename(tmp, kept))
	}
	_ = removeAll(tmp)
	return nil
}

// TreeDigest is the sum of a whole folder. The paths in it that are left out do not count.
func TreeDigest(root string, without ...string) (string, error) {
	h := sha256.New()
	err := filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil || slices.Contains(without, rel) {
			return err
		}
		var data []byte
		switch {
		case fi.Mode().IsRegular():
			data, err = os.ReadFile(p)
		case fi.Mode()&os.ModeSymlink != 0:
			var t string
			t, err = os.Readlink(p)
			data = []byte(t)
		case !fi.IsDir():
			return fmt.Errorf("unsupported file %s", p)
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%q %d %x\n", rel, fi.Mode().Type(), sha256.Sum256(data))
		return nil
	})
	return hex.EncodeToString(h.Sum(nil)), err
}

// removeAll removes what has a name of tempName. A second time helps when a program that has the folder open writes into it
// at the same moment, or when the owner has a read-only folder in it.
func removeAll(path string) error {
	if os.RemoveAll(path) == nil {
		return nil
	}
	_ = filepath.WalkDir(path, func(inside string, entry fs.DirEntry, _ error) error {
		if entry != nil && entry.IsDir() {
			_ = os.Chmod(inside, 0o700)
		}
		return nil
	})
	return os.RemoveAll(path)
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
		if err := removeAll(path); err != nil {
			_ = r.action("all", path, "kept", why+", and MCPScope cannot remove it ("+err.Error()+")")
			continue
		}
		_ = r.action("all", path, "removed", why)
	}
	return nil
}
