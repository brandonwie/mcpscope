package renderer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
)

// gitAnswers is what Git says about the config files of all agents in one folder.
type gitAnswers struct {
	folder    string
	asked     map[string]string // what Git was asked about for each agent
	shared    []string          // see gitrepo.Shared
	sharedErr error
	seen      map[string]string // see seenByGit
	seenErr   error
}

// askGit asks once for all agents, and both questions at the same time. Each one is a program that has to
// start, and in a new worktree the first agent can read its file a few hundredths of a second after Git is done.
func (r *reconciler) askGit(wt string) {
	if r.git.folder == wt {
		return
	}
	r.git = gitAnswers{folder: wt, asked: map[string]string{}}
	var paths []string
	for _, v := range Agents {
		path := hiddenFiles[v]
		if fi, err := os.Lstat(filepath.Join(wt, ".codex")); v == "codex" && err == nil && fi.Mode()&os.ModeSymlink != 0 {
			path = ".codex" // Without a link the owner may share other files in it.
		}
		r.git.asked[v], paths = path, append(paths, path)
	}
	seen := make(chan struct{})
	go func() {
		defer close(seen)
		if !r.clean { // Cleaning adds nothing that Git could see.
			r.git.seen, r.git.seenErr = seenByGit(wt)
		}
	}()
	r.git.shared, r.git.sharedErr = gitrepo.Shared(wt, paths...)
	<-seen
}

// shares reports whether Git shares the config of an agent, a file in its folder, or a link in the place of a
// folder above it.
func (g gitAnswers) shares(v string) bool {
	path := g.asked[v] + "/"
	return slices.ContainsFunc(g.shared, func(file string) bool {
		return strings.HasPrefix(file+"/", path) || strings.HasPrefix(path, file+"/")
	})
}
