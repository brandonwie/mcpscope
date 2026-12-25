package gitrepo

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Worktree is what Git notes about a linked worktree.
type Worktree struct {
	Meta   string // the folder with Git's own files about it
	Folder string // the root of the worktree, "" when Git has not written it down yet
}

// Worktrees lists the linked worktrees of the repository whose Git folder is common, also those that
// are gone or not complete yet. It reads Git's files: `git worktree list` fails for the whole
// repository at the moment in which somebody makes one more worktree.
func Worktrees(common string) (list []Worktree) {
	entries, _ := os.ReadDir(filepath.Join(common, "worktrees")) // sorted by name
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		w := Worktree{Meta: filepath.Join(common, "worktrees", e.Name())}
		if dotGit := ReadPath(filepath.Join(w.Meta, "gitdir"), ""); dotGit != "" {
			w.Folder = filepath.Dir(dotGit)
		}
		list = append(list, w)
	}
	return list
}

// makingLimit ends the wait for a worktree that never gets an index, or whose maker ended too early.
const makingLimit = 30 * time.Second

// BeingMade reports whether somebody still makes the worktree. A file that comes too early is in the way
// of T3 Code, which puts a complete folder in the place of the empty one. And as long as files are missing,
// Git cannot say which ones it shares, or which rules in .gitignore count.
//
// Git writes the index last. T3 Code can still change files after that, and it keeps its lock until the end.
func (w Worktree) BeingMade() bool {
	noted, err := os.Stat(filepath.Join(w.Meta, "gitdir")) // Git writes this file once
	if err != nil {
		noted, err = os.Stat(w.Meta)
	}
	if err != nil || time.Since(noted.ModTime()).Abs() >= makingLimit {
		return false
	}
	if _, err := os.Stat(filepath.Join(w.Meta, "index")); err != nil {
		return true
	}
	reason, _ := os.ReadFile(filepath.Join(w.Meta, "locked"))
	return strings.HasPrefix(string(reason), "t3-create-")
}
