package status

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// Worktree is another folder with a checkout of the same Git repo.
type Worktree struct {
	Path   string `json:"path"`
	Branch string `json:"branch"`          // "detached" without a branch, empty when Git hides it
	Owner  string `json:"owner,omitempty"` // slug that manages this folder, absent if unmanaged
}

// A checkout can be listed under several repositories, including one that sorts
// before its owner. Resolve the rows only after all repositories have been seen.
func (s *Snapshot) setWorktreeOwners(owners map[string]string) {
	for _, repo := range s.Repos {
		for i, tree := range repo.Worktrees {
			owner, known := owners[tree.Path]
			if !known {
				// Git and the manifest can spell the same folder differently.
				for dir, slug := range owners {
					if slug != "" && renderer.SameFolder(dir, tree.Path) {
						owner = slug
						break
					}
				}
				owners[tree.Path] = owner
			}
			repo.Worktrees[i].Owner = owner
		}
	}
}

// worktrees lists the other checkouts of the repo at root, the same folders as
// scanner.LinkedWorktrees. It reads Git's files instead of running git, because the app
// asks for the status after every change.
func worktrees(root string) []Worktree {
	list := []Worktree{}
	self := realPath(root)
	common, _ := gitrepo.CommonDir(self)
	if common == "" {
		return list
	}
	add := func(folder, head string) {
		folder, err := filepath.EvalSymlinks(folder)
		if err != nil || renderer.SameFolder(folder, self) {
			return // deleted without `git worktree prune`, or the repo itself
		}
		list = append(list, Worktree{Path: folder, Branch: branch(head)})
	}
	if place, err := gitrepo.Locate(self); err == nil && place.Linked() {
		add(place.Main, filepath.Join(common, "HEAD"))
	}
	for _, w := range gitrepo.Worktrees(common) {
		if w.Folder != "" {
			add(w.Folder, filepath.Join(w.Meta, "HEAD"))
		}
	}
	slices.SortFunc(list, func(a, b Worktree) int { return strings.Compare(a.Path, b.Path) })
	return list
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
