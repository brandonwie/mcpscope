// Package reporef finds the managed repo that a person means: a slug, a path, or
// simply the folder they are in.
package reporef

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// ErrNotManaged reports a folder that belongs to no connected repo.
var ErrNotManaged = errors.New("not inside a connected repository")

// Resolve returns the slug of the repo that ref names. A ref is a slug or a path
// inside the repo or one of its linked worktrees. An empty ref means dir.
func Resolve(m *manifest.Manifest, ref, dir string) (string, error) {
	if _, ok := m.Repos[ref]; ok {
		return ref, nil
	}
	target := ref
	if target == "" {
		target = dir
	}
	abs, err := manifest.ExpandHome(target)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(dir, abs)
	}
	if _, err := os.Stat(abs); err != nil && ref != "" {
		return "", fmt.Errorf("no connected repository is named %q (connected: %s)", ref, strings.Join(slugs(m), ", "))
	}
	// The deepest root wins, because a worktree or a second repo may sit inside another repo.
	roots := knownRoots(m)
	for folder := real(abs); ; folder = filepath.Dir(folder) {
		if slug := ownerOf(roots, folder); slug != "" {
			return slug, nil
		}
		if folder == filepath.Dir(folder) {
			return "", fmt.Errorf("%s is %w", manifest.ContractHome(abs), ErrNotManaged)
		}
	}
}

// root is a folder of a repo: its own one, or that of a linked worktree.
type root struct {
	slug string
	info os.FileInfo
}

// knownRoots returns the folders that are there. The repos stand before the worktrees, so each
// repo keeps its own folder.
func knownRoots(m *manifest.Manifest) (roots []root) {
	add := func(slug, folder string) {
		if info, err := os.Stat(folder); err == nil {
			roots = append(roots, root{slug, info})
		}
	}
	folders := map[string]string{}
	for _, slug := range slugs(m) {
		if folder, err := manifest.ExpandHome(m.Repos[slug].Path); err == nil && folder != "" {
			folders[slug] = folder
			add(slug, folder)
		}
	}
	for _, slug := range slugs(m) {
		// In a folder that is not a Git root, git would list the outer repo's worktrees. And a
		// worktree with an entry of its own does not answer for the other worktrees.
		if common, linked := gitrepo.CommonDir(folders[slug]); folders[slug] == "" || common == "" || linked {
			continue
		}
		for _, wt := range renderer.LinkedWorktrees(folders[slug]) {
			add(slug, wt)
		}
	}
	return roots
}

// ownerOf compares the folders and not their names, because ~/Dev/web-app and ~/dev/web-app are
// the same folder on a Mac.
func ownerOf(roots []root, folder string) string {
	info, err := os.Stat(folder)
	if err != nil {
		return ""
	}
	for _, r := range roots {
		if os.SameFile(r.info, info) {
			return r.slug
		}
	}
	return ""
}

func slugs(m *manifest.Manifest) []string {
	out := make([]string, 0, len(m.Repos))
	for slug := range m.Repos {
		out = append(out, slug)
	}
	sort.Strings(out)
	return out
}

func real(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return filepath.Clean(p)
}
