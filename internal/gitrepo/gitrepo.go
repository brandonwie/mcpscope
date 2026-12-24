// Package gitrepo tells where a folder lies in Git. It reads Git's own files and runs no
// program: that is fast, and looking at a folder can never start something that the
// folder's Git configuration names.
package gitrepo

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// ErrNotGit reports a folder outside every Git working tree.
var ErrNotGit = errors.New("not inside a Git repository")

// Place is the position of a folder in Git. Paths are absolute and without symlinks.
type Place struct {
	Top  string // root of the working tree that holds the folder
	Main string // root of the main working tree, the same as Top outside a linked worktree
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
	for {
		if common, linked := CommonDir(top); common != "" {
			place := Place{Top: top, Main: top}
			// A bare main repository has no working tree of its own.
			if main := filepath.Dir(common); linked && filepath.Join(main, ".git") == common && hasCheckout(common) {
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

// CommonDir returns the Git folder that all working trees of the repository at root share,
// and whether root is a linked worktree. It returns "" when root is not the root of a
// working tree.
func CommonDir(root string) (dir string, linked bool) {
	dotGit := filepath.Join(root, ".git")
	gitDir := dotGit
	if fi, err := os.Stat(dotGit); err != nil {
		return "", false
	} else if !fi.IsDir() {
		if gitDir = ReadPath(dotGit, "gitdir:"); gitDir == "" {
			return "", false
		}
	}
	if _, err := os.Stat(filepath.Join(gitDir, "HEAD")); err != nil {
		return "", false
	}
	if common := ReadPath(filepath.Join(gitDir, "commondir"), ""); common != "" {
		if real, err := filepath.EvalSymlinks(common); err == nil {
			common = real
		}
		return common, true
	}
	return gitDir, false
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

// hasCheckout reports whether the main repository has files checked out. A bare one has no index.
func hasCheckout(common string) bool {
	_, err := os.Stat(filepath.Join(common, "index"))
	return err == nil
}
