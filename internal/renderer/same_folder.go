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
// folder can be away, such as one on another disk: then the last folder on the way that is there tells it, with the names
// after that.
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
func finder(folders []string) func(path string) string {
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
			if i := slices.IndexFunc(spots(), lastThere(path).same); i >= 0 {
				dir = folders[i]
			}
			found[path] = dir
		}
		return dir
	}
}

// spot is where a path leads: the last folder on the way that is there, and the names after that.
type spot struct {
	dir  os.FileInfo
	rest string
}

func (s spot) same(o spot) bool {
	return s.dir != nil && o.dir != nil && os.SameFile(s.dir, o.dir) && sameNames(s.rest, o.rest)
}

// lastThere finds the spot of a path. It also follows a link that leads nowhere at the moment.
func lastThere(path string) spot {
	rest := ""
	for range 1000 { // links can go round in a circle
		if fi, err := os.Stat(path); err == nil {
			return spot{fi, rest}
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

// sameNames compares two paths of which nothing is there. Upper and lower case do not count, because only the disk that is
// away could tell: a folder that counts as away for too long does no harm, but when one counts as gone, Git sees the
// access token as soon as it is back. The two forms of a letter with an accent are one name on the disks of a Mac only,
// so the temporary folder tells about them.
func sameNames(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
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
