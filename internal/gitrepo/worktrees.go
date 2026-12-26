package gitrepo

import (
	"errors"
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
// are gone or not complete yet. But it leaves out a folder that belongs to another repository by now,
// because somebody removed the worktree by hand. It reads Git's files: `git worktree list` fails for the
// whole repository at the moment in which somebody makes one more worktree.
func Worktrees(common string) (list []Worktree) {
	entries, _ := os.ReadDir(filepath.Join(common, "worktrees")) // sorted by name
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		w := Worktree{Meta: filepath.Join(common, "worktrees", e.Name())}
		if dotGit := ReadPath(filepath.Join(w.Meta, "gitdir"), ""); dotGit != "" {
			w.Folder = filepath.Dir(dotGit)
			if ReadPath(dotGit, "gitdir:") != w.Meta { // else it is quick
				if place, err := Locate(w.Folder); errors.As(err, new(*Borrowed)) || err == nil && !same(place.Common, common) {
					continue
				}
			}
		}
		list = append(list, w)
	}
	return list
}

const (
	// makingLimit ends the wait for a worktree that never gets an index, or whose maker ended too early.
	makingLimit = 30 * time.Second
	// lockedLimit ends the wait for T3 Code's lock when nothing changes any more. T3 Code takes it away some hundredths
	// of a second after the index. When Git refuses that, it starts the agent all the same, and the lock stays for good.
	lockedLimit = 100 * time.Millisecond
)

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
	index, err := os.Stat(filepath.Join(w.Meta, "index"))
	if err != nil {
		return true
	}
	if reason, _ := os.ReadFile(filepath.Join(w.Meta, "locked")); !strings.HasPrefix(string(reason), "t3-create-") {
		return false
	}
	_, err = os.Stat(filepath.Join(w.Meta, "index.lock"))
	return err == nil || time.Since(index.ModTime()) < lockedLimit
}
