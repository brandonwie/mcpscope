package migrate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// Folder is a folder that MCPScope is asked to connect.
type Folder struct {
	Path  string // absolute and without links
	Name  string // the name in MCPScope: its own one, or the one that it would get
	Known bool   // it is connected
	Risk  *Risk  // what the user has to accept first, for a linked worktree
	Use   string // the folder to connect instead, for a linked worktree and for a part of a repository
}

// ErrWrongFolder reports a folder that is only a part of a repository, or not in Git at all.
var ErrWrongFolder = errors.New("cannot connect this folder")

// CheckFolder tells whether a folder can be connected and under which name. MCPScope writes its
// files into the main folder of a repository and into all of its worktrees, so it takes only
// whole repositories. A linked worktree can be connected on its own after a question. Read
// only, MCPScope writes nothing, so the folder does not have to be in Git.
func CheckFolder(m *manifest.Manifest, path, name string, readOnly bool) (Folder, error) {
	f := Folder{Path: realPath(path)}
	if fi, err := os.Stat(f.Path); err != nil || !fi.IsDir() {
		return f, fmt.Errorf("repo path %s is not a readable directory", f.Path)
	}
	f.Name = connectedAt(m, f.Path)
	f.Known = f.Name != ""
	place, err := gitrepo.Locate(f.Path)
	switch {
	case errors.Is(err, gitrepo.ErrNotGit) && !readOnly:
		return f, fmt.Errorf("%w: %s is not a Git repository. MCPScope needs Git to keep its access token out of your commits. Run `git init` there first, or connect it read only with --shadow", ErrWrongFolder, renderer.Tilde(f.Path))
	case err != nil && !errors.Is(err, gitrepo.ErrNotGit):
		return f, err
	case err == nil && place.Top != f.Path:
		f.Use = place.Main
		text := fmt.Sprintf("%s is only a part of the repository %s. Connect the whole repository with: mcpscope adopt %s", renderer.Tilde(f.Path), renderer.Tilde(place.Main), renderer.ShellPath(place.Main))
		if f.Known {
			text += fmt.Sprintf(". It is connected as %s, so disconnect it first with: mcpscope remove-repo %s --clean", f.Name, f.Name)
		}
		return f, fmt.Errorf("%w: %s", ErrWrongFolder, text)
	case err == nil && place.Linked() && !f.Known:
		f.Use = place.Main
		f.Risk = worktreeRisk(m, f.Path, place.Main)
	}
	if f.Name, err = chooseName(m, f, name); err != nil {
		return f, err
	}
	return f, nil
}

func worktreeRisk(m *manifest.Manifest, path, main string) *Risk {
	text := fmt.Sprintf("%s is a linked worktree. If you connect %s instead, MCPScope keeps all its worktrees up to date.", filepath.Base(path), renderer.Tilde(main))
	if keeper := keeperOf(m, path, main); keeper != "" {
		text = fmt.Sprintf("%s is a worktree of %s, and MCPScope already keeps its config files up to date.", filepath.Base(path), keeper)
	}
	return &Risk{"worktree", text + " This connects the worktree on its own, with its own switches. The files in the other folders stay as they are."}
}

// keeperOf returns the connected repository that keeps the config files of a linked worktree up to
// date together with its own, or "".
func keeperOf(m *manifest.Manifest, worktree, main string) string {
	slug := connectedAt(m, main)
	if len(m.Repos[slug].Vendors) == 0 || !slices.Contains(renderer.Folders(m, slug), worktree) {
		return ""
	}
	return slug
}

// chooseName keeps the name of a connected folder. A new one gets the name of the folder, or the
// next free one like it, because two folders can have the same name.
func chooseName(m *manifest.Manifest, f Folder, wanted string) (string, error) {
	wanted = strings.TrimSpace(wanted)
	if f.Known {
		if wanted != "" && wanted != f.Name && sanitizeSlug(wanted) != f.Name {
			return f.Name, fmt.Errorf("%s is already connected as %s. To give it another name, disconnect it first with: mcpscope remove-repo %s", renderer.Tilde(f.Path), f.Name, f.Name)
		}
		return f.Name, nil
	}
	if wanted == "" {
		return freeName(m, sanitizeSlug(filepath.Base(f.Path))), nil
	}
	name := sanitizeSlug(wanted)
	if other, taken := m.Repos[name]; taken {
		return name, fmt.Errorf("the name %s belongs to %s. Choose another one with --slug", name, renderer.Tilde(repoFolder(other)))
	}
	return name, nil
}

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
