// Package gitrepo tells where a folder lies in Git and what Git shares there. Looking at a
// folder never starts something that the folder's Git configuration names: Locate and
// CommonDir only read Git's own files, and Command switches such programs off.
package gitrepo

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// ErrNotGit reports a folder outside every Git working tree. See Borrowed for one that has only the .git of another one.
var ErrNotGit = errors.New("not inside a Git repository")

// Place is the position of a folder in Git. Paths are absolute and without symlinks.
type Place struct {
	Top    string // root of the working tree that holds the folder
	Main   string // root of the main working tree, the same as Top outside a linked worktree
	Common string // the Git folder that all working trees of the repository share
}

// Linked reports whether the folder is in a linked worktree.
func (p Place) Linked() bool { return p.Top != p.Main }

// Locate finds the working tree that holds dir.
func Locate(dir string) (Place, error) {
	top, err := filepath.Abs(dir)
	if err != nil {
		return Place{}, err
	}
	if top, err = filepath.EvalSymlinks(top); err != nil {
		return Place{}, err
	}
	return locateFrom(top)
}

func locateFrom(top string) (Place, error) {
	for {
		common, linked, other := look(top)
		if other != "" {
			return Place{}, &Borrowed{other}
		}
		if common != "" {
			place := Place{Top: top, Main: top, Common: common}
			// A bare main repository has no working tree of its own.
			if main := filepath.Dir(common); linked && filepath.Join(main, ".git") == common && !isBare(common) {
				place.Main = main
			}
			return place, nil
		}
		parent := filepath.Dir(top)
		if parent == top {
			return Place{}, ErrNotGit
		}
		top = parent
	}
}

// locateAll returns the working tree that holds dir followed by every enclosing Git working tree
// strictly above it up to the filesystem root that could track files under dir. Walking upward
// performs only stat/read calls and returns an error naming the enclosing folder if an enclosing
// .git cannot be read.
func locateAll(dir string) ([]Place, error) {
	first, err := Locate(dir)
	if err != nil {
		return nil, err
	}
	targetDir := first.Top
	if abs, err := filepath.Abs(dir); err == nil {
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			targetDir = real
		} else {
			targetDir = abs
		}
	}
	places := []Place{first}
	for cur := filepath.Dir(first.Top); ; {
		if cur == first.Top {
			return places, nil
		}
		outer, ok, err := lookEnclosing(cur, targetDir)
		if err != nil {
			return nil, err
		}
		if ok {
			places = append(places, outer)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return places, nil
		}
		cur = parent
	}
}

// lookEnclosing checks whether cur has a Git folder that could track paths inside targetDir.
// An unreadable .git fails closed and names cur. A Borrowed .git whose explicit core.worktree
// does not enclose targetDir, or a bare repository without a worktree, cannot track targetDir
// and is skipped; otherwise cur is returned so Git can be asked once whether it tracks the path.
func lookEnclosing(cur, targetDir string) (Place, bool, error) {
	dotGit := filepath.Join(cur, ".git")
	fi, err := os.Stat(dotGit)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return Place{}, false, nil
	}
	if err != nil {
		return Place{}, false, fmt.Errorf("cannot read Git folder in %s: %w", cur, err)
	}
	var own string
	if fi.IsDir() {
		own = dotGit
	} else {
		raw, readErr := os.ReadFile(dotGit)
		if readErr != nil {
			return Place{}, false, fmt.Errorf("cannot read Git folder in %s: %w", cur, readErr)
		}
		path, ok := strings.CutPrefix(string(raw), "gitdir:")
		if path = strings.TrimSpace(path); !ok || path == "" {
			return Place{}, false, nil
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(cur, path)
		}
		own = filepath.Clean(path)
	}
	if _, err := os.Stat(filepath.Join(own, "HEAD")); errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return Place{}, false, nil
	} else if err != nil {
		return Place{}, false, fmt.Errorf("cannot read Git folder in %s: %w", cur, err)
	}
	common, linked := own, false
	way := filepath.Join(own, "commondir")
	if _, err := os.Lstat(way); !errors.Is(err, os.ErrNotExist) {
		linked = true
		common = ReadPath(way, "")
		if _, err := os.Stat(common); err != nil {
			common = filepath.Dir(filepath.Dir(own))
		}
		if real, err := filepath.EvalSymlinks(common); err == nil {
			common = real
		}
	}
	if wt := workTree(own); wt != "" {
		if realWT, err := filepath.EvalSymlinks(wt); err == nil {
			wt = realWT
		}
		rel, relErr := filepath.Rel(wt, targetDir)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			return Place{}, false, nil
		}
	} else if isBare(common) {
		return Place{}, false, nil
	}
	outer := Place{Top: cur, Main: cur, Common: common}
	if main := filepath.Dir(common); linked && filepath.Join(main, ".git") == common && !isBare(common) {
		outer.Main = main
	}
	return outer, true, nil
}

// Enclosing returns every Git working tree strictly enclosing the one that holds dir.
func Enclosing(dir string) []Place {
	places, err := locateAll(dir)
	if err != nil || len(places) <= 1 {
		return nil
	}
	return places[1:]
}

// EnclosingPlaces returns every Git working tree strictly enclosing the one that holds dir,
// or an error naming the enclosing folder if an enclosing .git cannot be read.
func EnclosingPlaces(dir string) ([]Place, error) {
	places, err := locateAll(dir)
	if err != nil || len(places) <= 1 {
		return nil, err
	}
	return places[1:], nil
}

// Bare returns the bare repository that dir is or is in, or "". Locate finds no working tree there, unless the repository is
// a part of one.
func Bare(dir string) string {
	top, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return ""
	}
	for {
		if _, err := os.Stat(filepath.Join(top, "HEAD")); err == nil && isBare(top) {
			return top
		}
		parent := filepath.Dir(top)
		if parent == top {
			return ""
		}
		top = parent
	}
}

// Below returns the way from the root of the working tree to a folder in it, as Git writes it, and "" for the root. The
// disk can also take other letters for this folder, or another form of a letter with an accent.
func (p Place) Below(dir string) (string, error) {
	if real, err := filepath.EvalSymlinks(dir); err != nil || real == p.Top {
		return "", err
	}
	way, err := ask(dir, "rev-parse", "--show-prefix")
	return strings.TrimSuffix(strings.Join(way, ""), "/\n"), err
}

// CommonDir returns the Git folder that all working trees of the repository at root share,
// and whether root is a linked worktree. It returns "" when root is not the root of a
// working tree, and when it is Borrowed.
func CommonDir(root string) (dir string, linked bool) {
	dir, linked, other := look(root)
	if other != "" {
		return "", false
	}
	return dir, linked
}

// look finds the Git folder of the working tree at root, and the other working tree to which that belongs: see owner.
func look(root string) (common string, linked bool, other string) {
	own := gitDir(root)
	if own == "" {
		return "", false, ""
	}
	if _, err := os.Stat(filepath.Join(own, "HEAD")); err != nil {
		return "", false, ""
	}
	way := filepath.Join(own, "commondir") // only a linked worktree has it
	if _, err := os.Lstat(way); errors.Is(err, os.ErrNotExist) {
		return own, false, owner(root, own, own)
	}
	common = ReadPath(way, "")
	if _, err := os.Stat(common); err != nil { // the computer went down while Git wrote it, or nobody may read it
		common = filepath.Dir(filepath.Dir(own)) // of .git/worktrees/<name>
	}
	if real, err := filepath.EvalSymlinks(common); err == nil {
		common = real
	}
	return common, true, owner(root, own, common)
}

// gitDir returns the Git folder of the working tree at root alone, or "".
func gitDir(root string) string {
	dotGit := filepath.Join(root, ".git")
	fi, err := os.Stat(dotGit)
	if err != nil {
		return ""
	}
	if fi.IsDir() {
		return dotGit
	}
	return ReadPath(dotGit, "gitdir:")
}

// ReadPath reads a one-line Git file that holds a path after prefix, absolute or relative
// to the folder of the file. It returns "" when the file does not look like that.
func ReadPath(file, prefix string) string {
	raw, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	path, ok := strings.CutPrefix(string(raw), prefix)
	if path = strings.TrimSpace(path); !ok || path == "" {
		return ""
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(file), path)
	}
	return filepath.Clean(path)
}

// isBare reports whether Git says that a repository has no main working tree. A missing index does not tell it,
// because a clone without a checkout has none either.
func isBare(common string) bool { return isOn(settings(common)["core.bare"]) }

func isOn(value string) bool {
	return !slices.Contains([]string{"", "false", "no", "off", "0"}, strings.ToLower(value))
}

// settings returns the settings of a Git folder by their names in small letters. A name alone is on.
func settings(common string) map[string]string {
	found := map[string]string{}
	for _, file := range []string{"config", "config.worktree"} {
		if file != "config" && !isOn(found["extensions.worktreeconfig"]) {
			break // Git reads the settings of the main working tree alone only after this one
		}
		text, _ := os.ReadFile(filepath.Join(common, file))
		section := ""
		for _, line := range strings.Split(string(text), "\n") {
			if line = strings.TrimSpace(line); strings.HasPrefix(line, "[") {
				section, line, _ = strings.Cut(line[1:], "]")
				section = strings.TrimSpace(section)
			}
			name, value, given := strings.Cut(line, "=")
			if value = strings.TrimSpace(value); !given || strings.ContainsAny(name, "#;") {
				name, value = beforeNote(name), "true"
			} else if strings.HasPrefix(value, `"`) { // Git writes a path with a # like this
				quoted, _ := strconv.QuotedPrefix(value)
				value, _ = strconv.Unquote(quoted)
			} else {
				value = beforeNote(value)
			}
			if name = strings.TrimSpace(name); name != "" {
				found[strings.ToLower(section+"."+name)] = value
			}
		}
	}
	return found
}

// beforeNote returns a line without the comment behind it.
func beforeNote(line string) string {
	if i := strings.IndexAny(line, "#;"); i >= 0 {
		line = line[:i]
	}
	return strings.TrimSpace(line)
}
