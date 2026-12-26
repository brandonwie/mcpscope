package gitrepo

import (
	"errors"
	"fmt"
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
}

// Shared returns what Git shares of some paths in a working tree: a file or a link itself, and
// each file below a folder. Paths are relative to dir, with slashes.
//
// A disk can take .MCP.json and .mcp.json for the same file, and then Shared does so too. The answer has the
// letters of the question. But Git still compares each letter of the folders above dir. So for a folder below the root
// of a working tree, Shared also asks at the root, and then these folders are a part of the question.
func Shared(dir string, paths ...string) ([]string, error) {
	place, err := Locate(dir)
	if errors.As(err, new(*Borrowed)) { // Git would tell what the other repository shares
		return nil, err
	}
	found, err := sharedFrom(dir, paths)
	if err != nil || !foldsCase(dir) {
		return found, err
	}
	way, err := place.Below(dir)
	if err != nil || way == "" {
		return found, err
	}
	asked := make([]string, len(paths))
	for i, p := range paths {
		asked[i] = way + "/" + p
	}
	more, err := sharedFrom(place.Top, asked)
	for _, name := range more {
		if name = strings.TrimPrefix(name, way+"/"); !slices.Contains(found, name) {
			found = append(found, name)
		}
	}
	return found, err
}

// sharedFrom asks once, from one folder.
//
// Git writes the index of a new working tree last. During a slow checkout, or after
// --no-checkout, there is none, and git ls-files says that nothing is shared. The commit
// then tells what belongs there. It also names a link in the place of a parent folder: the
// checkout has not made it yet.
func sharedFrom(dir string, paths []string) ([]string, error) {
	folds := foldsCase(dir)
	if hasIndex(dir) {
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
// of these can be a link.
func committed(dir string, folds bool, paths []string) ([]string, error) {
	var names []string
	for _, p := range paths {
		name, _, _ := strings.Cut(p, "/")
		names = append(names, name)
	}
	if folds { // git ls-tree cannot do that
		all, err := ask(dir, "ls-tree", "-z", "--name-only", "HEAD")
		names = slices.DeleteFunc(all, func(name string) bool { return len(asAsked([]string{name}, true, names)) == 0 })
		if err != nil || len(names) == 0 {
			return nil, err
		}
	}
	found, err := ask(dir, append([]string{"ls-tree", "-r", "-z", "--name-only", "HEAD", "--"}, names...)...)
	return asAsked(found, folds, paths), err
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
	name, err := os.Stat(filepath.Join(place.Top, ".git"))
	other, errOther := os.Stat(filepath.Join(place.Top, ".GIT"))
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
	_, err = os.Stat(IndexFile(place.Top))
	return !errors.Is(err, os.ErrNotExist)
}

// IndexFile returns the path of the index of the working tree at top. A new one can have none yet.
func IndexFile(top string) string { return filepath.Join(gitDir(top), "index") }

// IndexState changes when Git writes the index of the working tree that holds dir, so it tells whether an
// older answer of Shared still counts. It is "" without an index.
func IndexState(dir string) string {
	place, err := Locate(dir)
	if err != nil {
		return ""
	}
	fi, err := os.Stat(IndexFile(place.Top))
	if err != nil {
		return ""
	}
	return fileStamp(fi)
}

func fileStamp(fi os.FileInfo) string {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d:%d:%d", fi.ModTime().UnixNano(), fi.Size(), st.Ino)
	}
	return fmt.Sprintf("%d:%d", fi.ModTime().UnixNano(), fi.Size())
}

// IndexWatch remembers the index and lock state of one working tree from the moment Git was asked,
// so a caller can check right before a write with stat calls alone whether Git changed it or started
// a command in the meantime. Each linked worktree uses its own index and index.lock.
type IndexWatch struct {
	index, lock, head string
	state             string
	hasIndex, hadLock bool
}

// WatchIndex snapshots the index and lock state of the working tree that holds dir.
func WatchIndex(dir string) IndexWatch {
	place, err := Locate(dir)
	if err != nil {
		return IndexWatch{}
	}
	gd := gitDir(place.Top)
	if gd == "" {
		return IndexWatch{}
	}
	w := IndexWatch{
		index: filepath.Join(gd, "index"),
		lock:  filepath.Join(gd, "index.lock"),
		head:  filepath.Join(gd, "HEAD"),
	}
	w.state, w.hasIndex = w.current()
	w.hadLock = w.locked()
	return w
}

func (w IndexWatch) current() (state string, hasIndex bool) {
	fi, err := os.Stat(w.index)
	if err == nil {
		return "i:" + fileStamp(fi), true
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "err:" + err.Error(), false
	}
	if hfi, herr := os.Stat(w.head); herr == nil {
		return "no-index:" + fileStamp(hfi), false
	}
	return "no-index", false
}

func (w IndexWatch) locked() bool {
	if w.lock == "" {
		return false
	}
	_, err := os.Stat(w.lock)
	return err == nil
}

// Changed reports whether Git modified the working tree's index (or HEAD when there is no index)
// or created index.lock since WatchIndex ran. It performs only stat calls.
func (w IndexWatch) Changed() bool {
	if w.index == "" {
		return false
	}
	if w.locked() && (w.hasIndex || !w.hadLock) {
		return true
	}
	now, _ := w.current()
	return now != w.state
}

// Settled waits until Git has finished a change of the working tree that holds dir, for example
// a switch to another branch. It returns the lock file that is still there after the time, or "".
// A new working tree without an index counts as finished: Shared asks the commit there.
func Settled(dir string, wait time.Duration) (lock string) {
	place, err := Locate(dir)
	if err != nil || !hasIndex(dir) {
		return ""
	}
	return waitLock(filepath.Join(gitDir(place.Top), "index.lock"), wait)
}

// WaitLock waits up to wait for index.lock of the working tree that holds dir to disappear,
// even when the working tree has no index yet. It returns the lock path if it is still present.
func WaitLock(dir string, wait time.Duration) string {
	place, err := Locate(dir)
	if err != nil {
		return ""
	}
	gd := gitDir(place.Top)
	if gd == "" {
		return ""
	}
	return waitLock(filepath.Join(gd, "index.lock"), wait)
}

func waitLock(lock string, wait time.Duration) string {
	for end := time.Now().Add(wait); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(lock); err != nil {
			return ""
		}
		if time.Now().After(end) {
			return lock
		}
	}
}

// Untracked returns those of some files that Git sees in a working tree and does not share. Without a question it
// neither replaces nor deletes them.
func Untracked(dir string, paths ...string) ([]string, error) {
	return listed(dir, foldsCase(dir), paths, "--others", "--exclude-standard")
}
