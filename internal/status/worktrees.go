package status

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// Worktree is another folder with a checkout of the same Git repo.
type Worktree struct {
	Path   string `json:"path"`
	Branch string `json:"branch"` // "detached" without a branch, empty when Git hides it
	Scope  string `json:"scope"`  // the connected slug whose settings apply here, or "" if unmanaged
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

// Git lists siblings even when they have independent switches. Ask the renderer once per
// connected repository with worktrees, never once per checkout. A read-only entry also
// has its own page, but it cannot supply settings to any other folder.
func (s *Snapshot) setWorktreeScopes(m *manifest.Manifest) {
	owners := map[string]string{}
	for i := range s.Repos {
		repo := &s.Repos[i]
		if len(repo.Worktrees) == 0 || repo.TrackOnly {
			continue
		}
		if main := renderer.Keeper(m, repo.AbsPath); main != repo.Slug {
			repo.WorktreeOf = main
		}
		for _, dir := range renderer.Folders(m, repo.Slug) {
			owners[dir] = repo.Slug
		}
	}
	for _, repo := range s.Repos {
		for i, wt := range repo.Worktrees {
			slug, found := owners[wt.Path]
			if !found {
				// The manifest can use a symlink or spell the folder with different case.
				for _, other := range s.Repos {
					if renderer.SameFolder(other.AbsPath, wt.Path) {
						slug = other.Slug
						break
					}
				}
				owners[wt.Path] = slug
			}
			repo.Worktrees[i].Scope = slug
		}
	}
}
