package gitrepo

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Command prepares git for a folder. It never starts the file monitor that the repository
// names, because that can be any program.
func Command(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", append([]string{"-c", "core.fsmonitor=false", "-C", dir}, args...)...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")
		return slices.Contains(callersRepository, name)
	})
	return cmd
}

// callersRepository are the variables that Git sets for a hook. They name the repository of
// the hook, also for a command that asks about another folder. The list is the one of
// `git rev-parse --local-env-vars`, without settings that people make for all repositories.
var callersRepository = []string{
	"GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX",
	"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_SHALLOW_FILE", "GIT_GRAFT_FILE",
	"GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE", "GIT_NAMESPACE", "GIT_CONFIG_PARAMETERS",
	"GIT_CEILING_DIRECTORIES", "GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS",
}

// Shared returns what Git shares of some paths in a working tree: a file or a link itself, and
// each file below a folder. Paths are relative to dir, with slashes.
//
// A disk can take .MCP.json and .mcp.json for the same file, and then Shared does so too. The answer has the
// letters of the question. But Git still compares each letter of the folders above dir. So for a folder below the root
// of a working tree, Shared also asks at the root, and then these folders are a part of the question.
// It also asks every enclosing Git repository above the owning root (skipping submodule gitlinks).
func Shared(dir string, paths ...string) ([]string, error) {
	places, err := locateAll(dir)
	if err != nil {
		return nil, err
	}
	found, err := sharedOwnPlace(places[0], dir, paths)
	if err != nil {
		return found, err
	}
	if len(places) <= 1 || len(paths) == 0 {
		return found, nil
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	realDir, err := filepath.EvalSymlinks(absDir)
	if err != nil {
		return nil, err
	}
	for _, outer := range places[1:] {
		relDir, err := filepath.Rel(outer.Top, realDir)
		if err != nil {
			return nil, err
		}
		prefix := filepath.ToSlash(relDir)
		if prefix == "." || prefix == "" || strings.HasPrefix(prefix, "../") {
			continue
		}
		asked := make([]string, len(paths))
		for i, p := range paths {
			asked[i] = prefix + "/" + p
		}
		more, err := SharedAt(outer.Top, asked...)
		if err != nil {
			return nil, err
		}
		for _, name := range more {
			if rel, ok := strings.CutPrefix(name, prefix+"/"); ok && !slices.Contains(found, rel) {
				found = append(found, rel)
			}
		}
	}
	return found, nil
}

// SharedOwn returns what the owning working tree of dir shares of paths, without querying
// enclosing repositories above it.
func SharedOwn(dir string, paths ...string) ([]string, error) {
	place, err := Locate(dir)
	if err != nil {
		return nil, err
	}
	return sharedOwnPlace(place, dir, paths)
}

func sharedOwnPlace(place Place, dir string, paths []string) ([]string, error) {
	found, err := sharedFromAt(place.Top, dir, paths)
	if err != nil {
		return found, err
	}
	if foldsCaseAt(place.Top) {
		way, err := place.Below(dir)
		if err != nil {
			return found, err
		}
		if way != "" {
			asked := make([]string, len(paths))
			for i, p := range paths {
				asked[i] = way + "/" + p
			}
			more, err := sharedFromAt(place.Top, place.Top, asked)
			if err != nil {
				return found, err
			}
			for _, name := range more {
				if name = strings.TrimPrefix(name, way+"/"); !slices.Contains(found, name) {
					found = append(found, name)
				}
			}
		}
	}
	return found, nil
}

// SharedAt asks the Git working tree at top whether it shares any of paths (relative to top).
// Errors name top so callers can report which enclosing folder could not be read.
func SharedAt(top string, paths ...string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	found, err := sharedFromAt(top, top, paths)
	if err != nil {
		return nil, fmt.Errorf("enclosing Git repository %s: %w", top, err)
	}
	return found, nil
}

// sharedFromAt asks once, from one folder whose working tree root is top.
//
// Git writes the index of a new working tree last. During a slow checkout, or after
// --no-checkout, there is none, and git ls-files says that nothing is shared. The commit
// then tells what belongs there. It also names a link in the place of a parent folder: the
// checkout has not made it yet.
func sharedFromAt(top, dir string, paths []string) ([]string, error) {
	folds := foldsCaseAt(top)
	if hasIndexAt(top) {
		return listed(dir, folds, paths)
	}
	found, err := committed(dir, folds, paths)
	if err != nil {
		// A branch without a commit shares nothing. But Git makes a new working tree with a
		// HEAD that names nothing at first, so ask again after HEAD names a branch.
		if _, e := ask(dir, "symbolic-ref", "-q", "HEAD"); e != nil {
			return nil, err
		}
		if _, e := ask(dir, "rev-parse", "-q", "--verify", "HEAD^{commit}"); e != nil {
			return nil, nil
		}
		return committed(dir, folds, paths)
	}
	return found, nil
}

// listed asks what the index has of some paths, or with other options, what is there besides that.
func listed(dir string, folds bool, paths []string, options ...string) ([]string, error) {
	magic := ":(literal)"
	if folds {
		magic = ":(icase,literal)"
	}
	args := append(append([]string{"ls-files", "-z"}, options...), "--")
	for _, p := range paths {
		args = append(args, magic+p)
	}
	found, err := ask(dir, args...)
	return asAsked(found, folds, paths), err
}

// committed asks what the commit has of some paths. It looks at everything below their first names, because one
// of these can be a link. Submodule gitlinks (mode 160000) strictly above an asked path are ignored so a normal
// submodule works inside its parent repository.
func committed(dir string, folds bool, paths []string) ([]string, error) {
	var names []string
	for _, p := range paths {
		name, _, _ := strings.Cut(p, "/")
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if folds { // git ls-tree cannot do that
		all, err := ask(dir, "ls-tree", "-z", "--name-only", "HEAD")
		names = slices.DeleteFunc(all, func(name string) bool { return len(asAsked([]string{name}, true, names)) == 0 })
		if err != nil || len(names) == 0 {
			return nil, err
		}
	}
	raw, err := ask(dir, append([]string{"ls-tree", "-r", "-z", "HEAD", "--"}, names...)...)
	if err != nil {
		return nil, err
	}
	var entries []string
	for _, line := range raw {
		meta, name, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		if strings.HasPrefix(meta, "160000 ") && isStrictAncestor(name, folds, paths) {
			continue
		}
		entries = append(entries, name)
	}
	return asAsked(entries, folds, paths), nil
}

// isStrictAncestor reports whether name is a strict path prefix of any path in paths
// (and not equal to or below any path in paths).
func isStrictAncestor(name string, folds bool, paths []string) bool {
	strict := false
	for _, p := range paths {
		n := min(len(name), len(p))
		same := name[:n] == p[:n] || folds && strings.EqualFold(name[:n], p[:n])
		if !same || (name + "/")[n] != '/' || (p + "/")[n] != '/' {
			continue
		}
		if len(name) >= len(p) {
			return false
		}
		strict = true
	}
	return strict
}

// asAsked returns those of some names that are one of the paths, a file below one, or a link above one, in the
// letters of that path.
func asAsked(names []string, folds bool, paths []string) (found []string) {
	for _, name := range names {
		for _, p := range paths {
			n := min(len(name), len(p))
			same := name[:n] == p[:n] || folds && strings.EqualFold(name[:n], p[:n])
			if same && (name + "/")[n] == '/' && (p + "/")[n] == '/' {
				found = append(found, p[:n]+name[n:])
				break
			}
		}
	}
	return found
}

// foldsCase reports whether the disk with the working tree that holds dir takes upper and lower case for the same,
// as most Mac disks do. Git has a setting about this, but people change it.
func foldsCase(dir string) bool {
	place, err := Locate(dir)
	if err != nil {
		return false
	}
	return foldsCaseAt(place.Top)
}

func foldsCaseAt(top string) bool {
	name, err := os.Stat(filepath.Join(top, ".git"))
	other, errOther := os.Stat(filepath.Join(top, ".GIT"))
	return err == nil && errOther == nil && os.SameFile(name, other)
}

// OnDisk returns some paths below a folder with the names that the disk has. They can have other letters: see foldsCase.
func OnDisk(dir string, paths ...string) (found []string) {
	if !foldsCase(dir) {
		return paths
	}
	for _, path := range paths {
		names := strings.Split(path, "/")
		for i, name := range names {
			entries, _ := os.ReadDir(filepath.Join(dir, filepath.Join(names[:i]...)))
			for _, e := range entries {
				if strings.EqualFold(e.Name(), name) {
					names[i] = e.Name()
				}
			}
		}
		found = append(found, strings.Join(names, "/"))
	}
	return found
}

// ask runs git and splits its answer at each zero byte. An error has what git says, in one line.
func ask(dir string, args ...string) ([]string, error) {
	out, err := Command(dir, append([]string{"--no-literal-pathspecs"}, args...)...).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		err = errors.New(strings.Join(strings.Fields(string(exit.Stderr)), " "))
	}
	if err != nil {
		return nil, err
	}
	return strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 }), nil
}

// hasIndex reports whether the working tree that holds dir has an index. It says yes when it
// cannot tell, and then git says what is wrong.
func hasIndex(dir string) bool {
	place, err := Locate(dir)
	if err != nil {
		return true
	}
	return hasIndexAt(place.Top)
}

func hasIndexAt(top string) bool {
	gd := gitDir(top)
	if gd == "" {
		return true
	}
	_, err := os.Stat(filepath.Join(gd, "index"))
	return !errors.Is(err, os.ErrNotExist)
}

// IndexFile returns the path of the index of the working tree at top. A new one can have none yet.
func IndexFile(top string) string { return filepath.Join(gitDir(top), "index") }

// IndexFiles returns the index file paths of the working tree that holds dir and every enclosing
// Git working tree above it.
func IndexFiles(dir string) []string {
	places, err := locateAll(dir)
	if err != nil {
		return nil
	}
	files := make([]string, 0, len(places))
	for _, p := range places {
		if idx := IndexFile(p.Top); idx != "" {
			files = append(files, idx)
		}
	}
	return files
}

// IndexState changes when Git writes the index of the working tree that holds dir, so it tells whether an
// older answer of Shared still counts. It is "" without an index.
func IndexState(dir string) string {
	place, err := Locate(dir)
	if err != nil {
		return ""
	}
	path := IndexFile(place.Top)
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fileStamp(fi) + ":" + fileTail(path, fi.Size())
}

func fileStamp(fi os.FileInfo) string {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d:%d:%d", fi.ModTime().UnixNano(), fi.Size(), st.Ino)
	}
	return fmt.Sprintf("%d:%d", fi.ModTime().UnixNano(), fi.Size())
}

// fileTail returns the trailing 32 bytes (hex) of path, which covers the Git index checksum
// (20 bytes for SHA-1 or 32 bytes for SHA-256) so two index writes in the same timestamp tick
// with identical size and reused inode still produce distinct fingerprints.
func fileTail(path string, size int64) string {
	if size <= 0 {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return "err"
	}
	defer f.Close()
	n := min(size, int64(32))
	if _, err := f.Seek(size-n, io.SeekStart); err != nil {
		return "err"
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(f, buf); err != nil {
		return "err"
	}
	return hex.EncodeToString(buf)
}

type treeWatch struct {
	index, lock, head string
	state             string
	hasIndex, hadLock bool
	watchLock         bool
}

func newTreeWatch(top string, watchLock bool) treeWatch {
	gd := gitDir(top)
	if gd == "" {
		return treeWatch{}
	}
	w := treeWatch{
		index:     filepath.Join(gd, "index"),
		lock:      filepath.Join(gd, "index.lock"),
		head:      filepath.Join(gd, "HEAD"),
		watchLock: watchLock,
	}
	w.state, w.hasIndex = w.current()
	w.hadLock = watchLock && w.locked()
	return w
}

func (w treeWatch) current() (state string, hasIndex bool) {
	fi, err := os.Stat(w.index)
	if err == nil {
		return "i:" + fileStamp(fi) + ":" + fileTail(w.index, fi.Size()), true
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "err:" + err.Error(), false
	}
	if hfi, herr := os.Stat(w.head); herr == nil {
		headText, _ := os.ReadFile(w.head)
		return "no-index:" + fileStamp(hfi) + ":" + strings.TrimSpace(string(headText)), false
	}
	return "no-index", false
}

func (w treeWatch) locked() bool {
	if w.lock == "" {
		return false
	}
	_, err := os.Stat(w.lock)
	return err == nil
}

func (w treeWatch) changed() bool {
	if w.index == "" {
		return false
	}
	if w.watchLock && w.locked() && (w.hasIndex || !w.hadLock) {
		return true
	}
	now, _ := w.current()
	return now != w.state
}

// IndexWatch remembers the index state of one working tree (with its index.lock) and every
// enclosing Git repository (by index stat only, never waiting on an enclosing repo's index.lock),
// so a caller can check right before a write without spawning Git whether any relevant index
// changed or a Git command started in the owning working tree.
type IndexWatch struct {
	trees  []treeWatch
	failed bool
}

// WatchTree snapshots one working tree root directly. watchLock controls whether index.lock counts.
func WatchTree(top string, watchLock bool) IndexWatch {
	if tw := newTreeWatch(top, watchLock); tw.index != "" {
		return IndexWatch{trees: []treeWatch{tw}}
	}
	return IndexWatch{}
}

// WatchIndex snapshots the index and lock state of the working tree that holds dir and the index
// state (without index.lock) of any enclosing Git repositories above it.
func WatchIndex(dir string) IndexWatch {
	places, err := locateAll(dir)
	if err != nil {
		if IsOutside(err) || errors.Is(err, os.ErrNotExist) {
			return IndexWatch{}
		}
		return IndexWatch{failed: true}
	}
	trees := make([]treeWatch, 0, len(places))
	for i, p := range places {
		if tw := newTreeWatch(p.Top, i == 0); tw.index != "" {
			trees = append(trees, tw)
		}
	}
	return IndexWatch{trees: trees}
}

// Changed reports whether Git modified any watched working tree's index (or HEAD when there is no
// index) or created index.lock in the owning working tree since WatchIndex ran. No Git subprocesses.
func (w IndexWatch) Changed() bool {
	if w.failed {
		return true
	}
	for _, t := range w.trees {
		if t.changed() {
			return true
		}
	}
	return false
}

// OwnLockPath returns the path to the owning repository's index.lock if it currently exists on disk,
// or "". Enclosing repositories' locks are never reported. When requireIndex is true, a new working
// tree without an index yet returns "".
func OwnLockPath(dir string, requireIndex bool) string {
	place, err := Locate(dir)
	if err != nil {
		return ""
	}
	if requireIndex && !hasIndexAt(place.Top) {
		return ""
	}
	gd := gitDir(place.Top)
	if gd == "" {
		return ""
	}
	lock := filepath.Join(gd, "index.lock")
	if _, err := os.Stat(lock); err == nil {
		return lock
	}
	return ""
}

// Settled waits until Git has finished a change of the working tree that owns dir, for example a
// switch to another branch. Enclosing repositories' locks are never waited on. It returns the lock
// file that is still there after the time, or "". A new working tree without an index counts as
// finished: Shared asks the commit there.
func Settled(dir string, wait time.Duration) (lock string) {
	place, err := Locate(dir)
	if err != nil || !hasIndexAt(place.Top) {
		return ""
	}
	gd := gitDir(place.Top)
	if gd == "" {
		return ""
	}
	return waitLocks([]string{filepath.Join(gd, "index.lock")}, wait)
}

// WaitLock waits up to wait for index.lock of the working tree that owns dir to disappear, even
// when that working tree has no index yet. Enclosing repositories' locks are never waited on.
func WaitLock(dir string, wait time.Duration) string {
	place, err := Locate(dir)
	if err != nil {
		return ""
	}
	gd := gitDir(place.Top)
	if gd == "" {
		return ""
	}
	return waitLocks([]string{filepath.Join(gd, "index.lock")}, wait)
}

func waitLocks(locks []string, wait time.Duration) string {
	if len(locks) == 0 {
		return ""
	}
	for end := time.Now().Add(wait); ; time.Sleep(5 * time.Millisecond) {
		held := ""
		for _, lock := range locks {
			if _, err := os.Stat(lock); err == nil {
				held = lock
				break
			}
		}
		if held == "" {
			return ""
		}
		if time.Now().After(end) {
			return held
		}
	}
}

// Untracked returns those of some files that Git sees in a working tree and does not share. Without a question it
// neither replaces nor deletes them.
func Untracked(dir string, paths ...string) ([]string, error) {
	return listed(dir, foldsCase(dir), paths, "--others", "--exclude-standard")
}
