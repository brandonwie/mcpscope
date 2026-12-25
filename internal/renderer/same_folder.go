package renderer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	x, restA := lastThere(a)
	y, restB := lastThere(b)
	return x != nil && y != nil && os.SameFile(x, y) && sameNames(restA, restB)
}

// isAmong reports whether a folder is one of these.
func isAmong(folders []string, dir string) bool {
	return slices.Contains(folders, dir) || slices.ContainsFunc(folders, func(f string) bool { return SameFolder(f, dir) })
}

// lastThere returns the last folder on the way to a path that is there, and the rest of the path. It also follows a
// link that leads nowhere at the moment.
func lastThere(path string) (dir os.FileInfo, rest string) {
	for range 1000 { // links can go round in a circle
		if fi, err := os.Stat(path); err == nil {
			return fi, rest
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
	return nil, ""
}

// sameNames asks a disk whether it takes two paths without a folder for the same one.
func sameNames(a, b string) bool {
	if a == b {
		return true
	}
	// Names of plain letters are the same one only when they differ in nothing but upper and lower case.
	plain := !strings.ContainsFunc(a+b, func(r rune) bool { return r > unicode.MaxASCII })
	if a == "" || b == "" || strings.Count(a, "/") != strings.Count(b, "/") || plain && !strings.EqualFold(a, b) {
		return false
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
