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
	best, slug := "", ""
	consider := func(root, owner string) {
		if inside(root, real(abs)) && len(root) > len(best) {
			best, slug = root, owner
		}
	}
	roots := map[string]string{}
	for _, name := range slugs(m) {
		if root, err := manifest.ExpandHome(m.Repos[name].Path); err == nil && root != "" {
			roots[name] = real(root)
			consider(roots[name], name)
		}
	}
	for _, name := range slugs(m) {
		// In a folder that is not a Git root, git would list the outer repo's worktrees.
		if _, err := os.Stat(filepath.Join(roots[name], ".git")); roots[name] == "" || err != nil {
			continue
		}
		for _, wt := range renderer.LinkedWorktrees(roots[name]) {
			consider(real(wt), name)
		}
	}
	if slug == "" {
		return "", fmt.Errorf("%s is %w", manifest.ContractHome(abs), ErrNotManaged)
	}
	return slug, nil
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

func inside(root, p string) bool {
	return p == root || strings.HasPrefix(p, strings.TrimSuffix(root, string(filepath.Separator))+string(filepath.Separator))
}
