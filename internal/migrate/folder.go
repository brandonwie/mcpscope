package migrate

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// Folder is a folder that MCPScope is asked to connect.
type Folder struct {
	Path   string // absolute and without links
	Name   string // the name in MCPScope: its own one, or the one that it would get
	Known  bool   // it is connected
	Risk   *Risk  // what the user has to accept first, for a linked worktree
	Alone  bool   // it keeps only its own files: it is a linked worktree, or another one keeps all worktrees
	Use    string // the folder to connect instead, for a linked worktree, a part of a repository and a bare one
	Note   string // why it does not get the name that it has, or ""
	Keeper string // the connected repository that has kept this worktree up to date so far, or ""
}

// ErrWrongFolder reports a folder that is only a part of a repository, or not in Git at all.
var ErrWrongFolder = errors.New("cannot connect this folder")

// CheckFolder tells whether a folder can be connected and under which name. MCPScope writes its
// files into the main folder of a repository and into all of its worktrees, so it takes only
// whole repositories. A linked worktree can be connected on its own after a question. Read
// only, MCPScope writes nothing, so the folder does not have to be in Git.
func CheckFolder(m *manifest.Manifest, stateDir, path, name string, readOnly bool) (Folder, error) {
	f := Folder{Path: realPath(path)}
	if fi, err := os.Stat(f.Path); err != nil || !fi.IsDir() {
		return f, fmt.Errorf("repo path %s is not a readable directory", f.Path)
	}
	if !utf8.ValidString(f.Path) {
		return f, fmt.Errorf("%w: the path %q has bytes that are not UTF-8, so MCPScope cannot save it. Give the folder another name", ErrWrongFolder, renderer.Tilde(f.Path))
	}
	if f.Name = connectedAt(m, f.Path); f.Name != "" {
		f.Known, f.Path = true, repoFolder(m.Repos[f.Name]) // as MCPScope spells it
	}
	place, err := gitrepo.Locate(f.Path)
	if err == nil && isHome(place.Top) && !isHome(f.Path) { // somebody keeps the settings of the home folder in Git
		err = gitrepo.ErrNotGit
	}
	var borrowed *gitrepo.Borrowed
	bare, lost := "", ""
	if errors.Is(err, gitrepo.ErrNotGit) && !errors.As(err, &borrowed) && !readOnly {
		bare, f.Use = renderer.BareRepository(m, f.Path)
		lost = renderer.LostRepository(f.Path)
	}
	switch {
	case bare != "":
		return f, fmt.Errorf("%w: %s is %s", ErrWrongFolder, renderer.Tilde(f.Path), bare)
	case lost != "":
		return f, fmt.Errorf("%w: %s belongs to a repository that is not in its old place any more. %s", ErrWrongFolder, renderer.Tilde(f.Path), lost)
	case isHome(f.Path) && !f.Known && !readOnly:
		return f, fmt.Errorf("%w: %s is your home folder. Agents use the files there for all your work, so connect the repositories in it one by one", ErrWrongFolder, renderer.Tilde(f.Path))
	case borrowed != nil && !readOnly:
		return f, fmt.Errorf("%w: the .git of %s leads into the Git folder of %s, so it is not a repository of its own. MCPScope would write into that other repository. To connect the folder itself, remove its .git and run `git init` there", ErrWrongFolder, renderer.Tilde(f.Path), renderer.Tilde(borrowed.Folder))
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
	}
	if err == nil {
		f.lookAtWorktrees(m, place)
	}
	err = f.chooseName(m, stateDir, name)
	return f, err
}

// lookAtWorktrees tells who keeps the files of the folder and of the worktrees beside it.
func (f *Folder) lookAtWorktrees(m *manifest.Manifest, place gitrepo.Place) {
	keeper := renderer.Keeper(m, f.Path)
	f.Alone = place.Linked() || keeper != "" && keeper != f.Name
	if f.Known {
		return
	}
	if f.Keeper = renderer.KeptBy(m, f.Path); f.Keeper != "" {
		f.Use = repoFolder(m.Repos[f.Keeper])
	} else if place.Linked() {
		f.Use = place.Main
	}
	if f.Use != "" {
		f.Risk = f.worktreeRisk()
	}
}

// isHome compares the folders and not their names, which can differ in the letter case on a Mac.
func isHome(path string) bool {
	home, _ := os.UserHomeDir()
	one, errOne := os.Stat(home)
	other, errOther := os.Stat(path)
	return errOne == nil && errOther == nil && os.SameFile(one, other)
}

func (f Folder) worktreeRisk() *Risk {
	name, others := filepath.Base(f.Path), "The files in the other folders stay as they are. Git ignores a config file for an agent that you make there later."
	if f.Keeper != "" {
		return &Risk{"worktree", fmt.Sprintf("%s is a worktree of %s, and MCPScope already keeps its config files up to date. This connects the worktree on its own: it starts with the switches of %s and has its own from then on. %s", name, f.Keeper, f.Keeper, others)}
	}
	return &Risk{"worktree", fmt.Sprintf("%s is a linked worktree. If you connect %s instead, MCPScope keeps all its worktrees up to date. This connects the worktree on its own, with its own switches. %s", name, renderer.Tilde(f.Use), others)}
}

// chooseName keeps the name of a connected folder. A new one gets the name of the folder, or the
// next free one like it, because two folders can have the same name.
func (f *Folder) chooseName(m *manifest.Manifest, stateDir, wanted string) error {
	wanted = strings.TrimSpace(wanted)
	if f.Known {
		if wanted != "" && wanted != f.Name && sanitizeSlug(wanted) != f.Name {
			return fmt.Errorf("%s is already connected as %s. To give it another name, disconnect it first with: mcpscope remove-repo %s", renderer.Tilde(f.Path), f.Name, f.Name)
		}
		return nil
	}
	name := sanitizeSlug(cmp.Or(wanted, filepath.Base(f.Path)))
	dir := nameHolder(m, stateDir, name, f.Path)
	_, connected := m.Repos[name]
	if f.Name = freeName(m, stateDir, name, f.Path); wanted == "" {
		if dir != "" && !connected {
			f.Note = fmt.Sprintf("It is called %s, because %s still has files of MCPScope from the time when it was %s.", f.Name, renderer.Tilde(dir), name)
		}
		return nil
	}
	f.Name = name
	switch _, err := os.Stat(dir); {
	case dir == "":
		return nil
	case !connected:
		return fmt.Errorf("the name %s belongs to %s, which still has files of MCPScope. Choose another one with --slug", name, renderer.Tilde(dir))
	case os.IsNotExist(err):
		return fmt.Errorf("the name %s belongs to %s, which is gone. If you moved it here, disconnect the old place first with: mcpscope remove-repo %s", name, renderer.Tilde(dir), name)
	}
	return fmt.Errorf("the name %s belongs to %s. Choose another one with --slug", name, renderer.Tilde(dir))
}

// nameHolder returns the folder that has a name already, or "". It can also be one that is disconnected: its files
// can still have entries of MCPScope, and MCPScope remembers them under this name. folder is the one that
// asks for the name.
func nameHolder(m *manifest.Manifest, stateDir, name, folder string) string {
	if repo, connected := m.Repos[name]; connected {
		return repoFolder(repo)
	}
	return renderer.KnownAs(stateDir, name, folder)
}

// freeName returns name, or the first of name-2, name-3 and so on that no other folder has.
func freeName(m *manifest.Manifest, stateDir, name, folder string) string {
	free := name
	for n := 2; nameHolder(m, stateDir, free, folder) != ""; n++ {
		suffix := fmt.Sprintf("-%d", n)
		free = name[:min(len(name), maxSlug-len(suffix))] + suffix
	}
	return free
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
func connectedAt(m *manifest.Manifest, folder string) (found string) {
	for _, slug := range sortedKeys(m.Repos) {
		switch dir := repoFolder(m.Repos[slug]); {
		case dir == folder: // another one can have only other letters, and nobody can ask a disk that is away
			return slug
		case found == "" && renderer.SameFolder(dir, folder):
			found = slug
		}
	}
	return found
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
