package gitrepo

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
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
// Git writes the index of a new working tree last. During a slow checkout, or after
// --no-checkout, there is none, and git ls-files says that nothing is shared. The commit
// then tells what belongs there. It also names a link in the place of a parent folder: the
// checkout has not made it yet.
func Shared(dir string, paths ...string) ([]string, error) {
	if hasIndex(dir) {
		return ask(dir, append([]string{"ls-files", "-z", "--"}, paths...)...)
	}
	parents := paths
	for _, p := range paths {
		for up := filepath.ToSlash(filepath.Dir(p)); up != "."; up = filepath.ToSlash(filepath.Dir(up)) {
			parents = append(slices.Clip(parents), up)
		}
	}
	list := append([]string{"ls-tree", "-r", "-z", "--name-only", "HEAD", "--"}, parents...)
	found, err := ask(dir, list...)
	if err != nil {
		// A branch without a commit shares nothing. But Git makes a new working tree with a
		// HEAD that names nothing at first, so ask again after HEAD names a branch.
		if _, e := ask(dir, "symbolic-ref", "-q", "HEAD"); e != nil {
			return nil, err
		}
		if _, e := ask(dir, "rev-parse", "-q", "--verify", "HEAD^{commit}"); e != nil {
			return nil, nil
		}
		if found, err = ask(dir, list...); err != nil {
			return nil, err
		}
	}
	return slices.DeleteFunc(found, func(f string) bool {
		return !slices.ContainsFunc(paths, func(p string) bool { return f == p || below(f, p) || below(p, f) })
	}), nil
}

func below(path, folder string) bool { return strings.HasPrefix(path, folder+"/") }

// ask runs git and splits its answer at each zero byte. An error has what git says, in one line.
func ask(dir string, args ...string) ([]string, error) {
	out, err := Command(dir, append([]string{"--literal-pathspecs"}, args...)...).Output()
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
	return fmt.Sprint(fi.ModTime().UnixNano(), fi.Size())
}

// Settled waits until Git has finished a change of the working tree that holds dir, for example
// a switch to another branch. It returns the lock file that is still there after the time, or "".
// A new working tree without an index counts as finished: Shared asks the commit there.
func Settled(dir string, wait time.Duration) (lock string) {
	place, err := Locate(dir)
	if err != nil || !hasIndex(dir) {
		return ""
	}
	lock = filepath.Join(gitDir(place.Top), "index.lock")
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
	return ask(dir, append([]string{"ls-files", "-z", "--others", "--exclude-standard", "--"}, paths...)...)
}
