package renderer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// SameFolder reports whether two paths lead to the same folder, or to the same file. Git, the settings and the receipts
// all write down paths, each in its own way, so a comparison of their texts is not enough. One can go through a link.
// Most Mac disks also take upper and lower case, and the two forms of a letter with an accent, for the same name. And a
// folder can be away, such as one on another disk: then the last folder on the way that is there tells it, and its disk,
// with the names after that.
func SameFolder(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	return lastThere(a).same(lastThere(b))
}

// finder returns a function that finds a path among these folders: see SameFolder. It returns "" for one that leads to
// none of them. The receipts can know hundreds of worktrees that are gone, so it looks at each path only once.
func finder(folders []string) func(path string) string { return findWith(folders, spot.same) }

// comesBack does it for worktrees that are away. Upper and lower case do not count here, because only their own disk could
// tell: a folder that counts as away for too long does no harm, but when one counts as gone, Git sees the access token
// as soon as it is back.
func comesBack(away []string) func(path string) string { return findWith(away, spot.canBe) }

func findWith(folders []string, same func(spot, spot) bool) func(path string) string {
	found := map[string]string{"": ""}
	for _, dir := range folders {
		found[dir] = dir
	}
	spots := sync.OnceValue(func() (all []spot) {
		for _, dir := range folders {
			all = append(all, lastThere(dir))
		}
		return all
	})
	return func(path string) string {
		dir, known := found[path]
		if !known {
			at := lastThere(path)
			if i := slices.IndexFunc(spots(), func(s spot) bool { return same(at, s) }); i >= 0 {
				dir = folders[i]
			}
			found[path] = dir
		}
		return dir
	}
}

// spot is where a path leads: the last folder on the way that is there, and the names after that.
type spot struct {
	path string
	dir  os.FileInfo
	rest string
}

func (s spot) same(o spot) bool {
	return s.canBe(o) && (sameNames(s.rest, o.rest) || foldsCase(s.path))
}

// canBe reports whether two paths lead to the same place on a disk that does not tell upper from lower case.
func (s spot) canBe(o spot) bool {
	return s.dir != nil && o.dir != nil && os.SameFile(s.dir, o.dir) && sameNames(strings.ToLower(s.rest), strings.ToLower(o.rest))
}

// foldsCase reports whether a folder has the same name in upper and lower case. This tells it for its disk.
func foldsCase(dir string) bool {
	parent, name := filepath.Split(dir)
	other := strings.ToUpper(name)
	if other == name {
		other = strings.ToLower(name)
	}
	if name == "" || other == name { // there is no letter in it
		return name != "" && foldsCase(filepath.Clean(parent))
	}
	here, err := os.Stat(dir)
	there, e := os.Stat(filepath.Join(parent, other))
	return err == nil && e == nil && os.SameFile(here, there)
}

// lastThere finds the spot of a path. It also follows a link that leads nowhere at the moment.
func lastThere(path string) spot {
	rest := ""
	for range 1000 { // links can go round in a circle
		if fi, err := os.Stat(path); err == nil {
			return spot{path, fi, rest}
		}
		up := filepath.Dir(path)
		target, err := os.Readlink(path)
		switch {
		case err != nil:
			path, rest = up, filepath.Join(filepath.Base(path), rest)
		case filepath.IsAbs(target):
			path = target
		default:
			path = filepath.Join(realFile(up), target)
		}
	}
	return spot{}
}

// sameNames compares two paths of which nothing is there. The two forms of a letter with an accent are one name on the
// disks of a Mac only, so the temporary folder tells about them.
func sameNames(a, b string) bool {
	plain := !strings.ContainsFunc(a+b, func(r rune) bool { return r > unicode.MaxASCII })
	if a == b || a == "" || b == "" || plain || strings.Count(a, "/") != strings.Count(b, "/") {
		return a == b
	}
	dir, err := os.MkdirTemp("", "mcpscope-*")
	if err != nil {
		return false
	}
	defer os.RemoveAll(dir)
	_ = os.MkdirAll(filepath.Join(dir, a), 0o700)
	_, err = os.Stat(filepath.Join(dir, b))
	return err == nil
}
