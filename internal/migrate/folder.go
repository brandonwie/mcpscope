package migrate

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// freeName returns name, or the first of name-2, name-3 and so on that no repository has.
func freeName(m *manifest.Manifest, name string) string {
	free := name
	for n := 2; ; n++ {
		if _, taken := m.Repos[free]; !taken {
			return free
		}
		suffix := fmt.Sprintf("-%d", n)
		free = name[:min(len(name), maxSlug-len(suffix))] + suffix
	}
}

const maxSlug = 64

func sanitizeSlug(s string) string {
	out := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			return r
		}
		return '-'
	}, strings.ToLower(strings.TrimSpace(s)))
	out = strings.Trim(out, "-._")
	if out == "" {
		return "repo"
	}
	return out[:min(len(out), maxSlug)]
}

// connectedAt returns the name under which a folder is connected, or "".
func connectedAt(m *manifest.Manifest, folder string) string {
	for _, slug := range sortedKeys(m.Repos) {
		if repoFolder(m.Repos[slug]) == folder {
			return slug
		}
	}
	return ""
}

// repoFolder returns the folder of a connected repository without links.
func repoFolder(repo manifest.RepoConfig) string { return realPath(repo.Path) }

// realPath returns a path without links, as far as it exists.
func realPath(path string) string {
	if expanded, err := manifest.ExpandHome(path); err == nil {
		path = expanded
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(realPath(parent), filepath.Base(path))
}
