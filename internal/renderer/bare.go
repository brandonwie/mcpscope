package renderer

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/words"
)

// BareRepository says what to do with a folder in a bare Git repository, and which folder to connect instead when there is
// one. The text is "" for every other folder. `git init` would make a second repository in the first one.
func BareRepository(m *manifest.Manifest, dir string) (text, use string) {
	bare := gitrepo.Bare(dir)
	if bare == "" {
		return "", ""
	}
	text = "a bare Git repository, so no agent works in it. "
	for _, w := range gitrepo.Worktrees(bare) {
		if fi, err := os.Stat(w.Folder); err != nil || !fi.IsDir() {
			continue
		}
		if keeper := Keeper(m, w.Folder); keeper != "" {
			return text + "Use one of its worktrees, which are connected as " + keeper, ""
		}
		return text + "Connect one of its worktrees with: `mcpscope adopt " + ShellPath(w.Folder) + "`", w.Folder
	}
	return text + "Make a worktree of it with `git worktree add`, and connect that one", ""
}

// LostRepository says how to bring a folder back whose repository somebody moved, or "". `git init` refuses to work there.
func LostRepository(dir string) string {
	gitDir := gitrepo.ReadPath(filepath.Join(dir, ".git"), "gitdir:")
	if gitDir == "" {
		return ""
	}
	back := fmt.Sprintf("Run this in the folder where the repository is now: `git worktree repair %s`.", words.ShellPath(dir))
	if filepath.Base(filepath.Dir(gitDir)) != "worktrees" { // it is a submodule, or it keeps its repository elsewhere
		back = "Put it back there, or write its new place into " + words.Path(filepath.Join(dir, ".git")) + "."
	}
	return fmt.Sprintf("Git looks for it at %s. %s", words.Path(gitDir), back)
}
