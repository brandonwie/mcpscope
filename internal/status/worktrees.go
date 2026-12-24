package status

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Worktree is another folder with a checkout of the same Git repo.
type Worktree struct {
	Path   string `json:"path"`
	Branch string `json:"branch"` // "detached" without a branch, empty when Git hides it
}

// worktrees lists the other checkouts of the repo at root, the same folders as
// scanner.LinkedWorktrees. It reads Git's files instead of running git, because the app
// asks for the status after every change.
func worktrees(root string) []Worktree {
	list := []Worktree{}
	self := realPath(root)
	common, linked := commonGitDir(self)
	if common == "" {
		return list
	}
	add := func(folder, head string) {
		folder, err := filepath.EvalSymlinks(folder)
		if err != nil || folder == self {
			return // deleted without `git worktree prune`, or the repo itself
		}
		list = append(list, Worktree{Path: folder, Branch: branch(head)})
	}
	if linked && filepath.Base(common) == ".git" {
		// The index is missing when the main repo is bare: then it has no checkout.
		if _, err := os.Stat(filepath.Join(common, "index")); err == nil {
			add(filepath.Dir(common), filepath.Join(common, "HEAD"))
		}
	}
	entries, _ := os.ReadDir(filepath.Join(common, "worktrees"))
	for _, e := range entries {
		meta := filepath.Join(common, "worktrees", e.Name())
		if dotGit := readPath(filepath.Join(meta, "gitdir"), ""); dotGit != "" {
			add(filepath.Dir(dotGit), filepath.Join(meta, "HEAD"))
		}
	}
	slices.SortFunc(list, func(a, b Worktree) int { return strings.Compare(a.Path, b.Path) })
	return list
}

// commonGitDir returns the Git folder that all checkouts of the repo at root share, and
// whether root is a linked worktree. It returns "" when root is not a Git root.
func commonGitDir(root string) (dir string, linked bool) {
	dotGit := filepath.Join(root, ".git")
	if fi, err := os.Stat(dotGit); err == nil && fi.IsDir() {
		return dotGit, false
	}
	gitDir := readPath(dotGit, "gitdir:")
	if gitDir == "" {
		return "", false
	}
	if common := readPath(filepath.Join(gitDir, "commondir"), ""); common != "" {
		return common, true
	}
	return gitDir, false // a submodule
}

// readPath reads a one-line file that holds a path, relative to the folder of the file or
// absolute. It returns "" when the file does not start with prefix.
func readPath(file, prefix string) string {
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

func branch(headFile string) string {
	raw, _ := os.ReadFile(headFile)
	ref, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "ref: ")
	if !ok {
		return "detached"
	}
	name := strings.TrimPrefix(ref, "refs/heads/")
	if name == ".invalid" {
		return "" // a repo with the reftable format keeps its branch in a binary file
	}
	return name
}

func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}
