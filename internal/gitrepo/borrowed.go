package gitrepo

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// IsOutside reports whether err means the folder is outside every Git working tree.
// A Borrowed folder is not outside Git: Git still works there, so callers that must not
// touch tracked files treat Borrowed as "cannot be asked" rather than "not in Git".
func IsOutside(err error) bool {
	return errors.Is(err, ErrNotGit) && !errors.As(err, new(*Borrowed))
}

// Borrowed is the error for a folder whose .git leads into the Git folder of another working tree, such as a file with
// one line in a folder that came with a download. Git works there. But MCPScope would write into the other repository
// and into all its worktrees, and nobody chose that one.
type Borrowed struct {
	Folder string // the other working tree
}

func (b *Borrowed) Error() string {
	return fmt.Sprintf("its .git leads into the Git folder of %s, so it is not a repository of its own", b.Folder)
}

// Unwrap makes it one of the folders that have no repository.
func (b *Borrowed) Unwrap() error { return ErrNotGit }

// owner returns the other working tree to which the Git folder of root belongs, or "". own is the Git folder of root
// alone, and common the one that it shares. Git notes the folder of a linked worktree and of a submodule, and the note
// can be old, because somebody moved the folder by hand. For `git init --separate-git-dir` and for a bare repository
// Git notes nothing.
func owner(root, own, common string) string {
	if fi, err := os.Lstat(filepath.Join(root, ".git")); err == nil && fi.IsDir() && own == common {
		return "" // most repositories
	}
	if own != common {
		if !same(filepath.Dir(own), filepath.Join(common, "worktrees")) { // Git makes no such worktree
			if above := filepath.Dir(common); same(filepath.Join(above, ".git"), common) {
				return above
			}
			return common
		}
		noted := ReadPath(filepath.Join(own, "gitdir"), "")
		if dir := filepath.Dir(noted); noted != "" && dir != root && !same(dir, root) && same(gitDir(dir), own) {
			return dir
		}
		return ""
	}
	if real, err := filepath.EvalSymlinks(own); err == nil {
		own = real
	}
	noted := workTree(own)
	if _, err := os.Stat(noted); noted != "" && err == nil {
		if same(noted, root) {
			return ""
		}
		return noted // Git changes the files there, whatever the folder in which it starts
	}
	for dir := own; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		above := filepath.Dir(dir)
		if same(above, root) || !same(filepath.Join(above, ".git"), dir) {
			continue
		}
		if dir == own && inUse(above, own) || dir != own {
			return above
		}
	}
	return ""
}

// inUse tells whether a folder is the working tree of the Git folder in it. Some people keep only the Git folder in
// another place, and then the index of Git, which begins with a count, has files that are somewhere else.
func inUse(folder, own string) bool {
	files, _ := os.ReadDir(folder)
	linked, _ := os.ReadDir(filepath.Join(own, "worktrees"))
	index, _ := os.ReadFile(filepath.Join(own, "index"))
	elsewhere := len(index) > 12 && binary.BigEndian.Uint32(index[8:]) > 0
	return len(files) > 1 || len(linked) > 0 && (!elsewhere || isBare(own))
}

// workTree returns the working tree that the settings of a Git folder name, or "". Git notes the one of a submodule.
func workTree(own string) string {
	dir := settings(own)["core.worktree"]
	if dir != "" && !filepath.IsAbs(dir) {
		dir = filepath.Join(own, dir)
	}
	return dir
}

// same reports whether two paths lead to one folder, whatever its names.
func same(a, b string) bool {
	if a == b {
		return true
	}
	one, errA := os.Stat(a)
	other, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(one, other)
}

// Belongs reports whether root is a working tree of the repository with this Git folder. Git still lists a worktree
// that somebody removed by hand, and another repository can be in its place by now.
func Belongs(root, common string) bool {
	its, _ := CommonDir(root)
	return its != "" && same(its, common)
}
