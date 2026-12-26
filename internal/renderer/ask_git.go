package renderer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
)

// gitAnswers is what Git says about the config files of all agents in one folder.
type gitAnswers struct {
	watch     gitrepo.IndexWatch // from before the questions
	asked     map[string]string  // what Git was asked about for each agent
	shared    []string           // see gitrepo.Shared
	sharedErr error
	seen      map[string]string // see seenByGit
	unhidden  map[string]bool   // the same
	seenErr   error
	open      sync.WaitGroup // the questions without an answer
}

// askGit asks once for all agents in a folder, and both questions at the same time. Each one is a program that
// has to start, and in a new worktree the first agent can read its file a few hundredths of a second after Git
// is done. It does not wait for the answers. Once captured for an attempt, the cached answers and their watch
// stay pinned until settleRetry drops them so later calls (such as hide) cannot silently replace the watch.
func (r *reconciler) askGit(wt string) *gitAnswers {
	if g := r.git[wt]; g != nil {
		return g
	}
	g := &gitAnswers{watch: gitrepo.WatchIndex(wt), asked: map[string]string{}}
	var paths []string
	for _, v := range Agents {
		path := hiddenFiles[v]
		if fi, err := os.Lstat(filepath.Join(wt, ".codex")); v == "codex" && err == nil && fi.Mode()&os.ModeSymlink != 0 {
			path = ".codex" // Without a link the owner may share other files in it.
		}
		g.asked[v], paths = path, append(paths, path)
	}
	g.open.Add(1)
	go func() {
		defer g.open.Done()
		g.shared, g.sharedErr = gitrepo.Shared(wt, paths...)
	}()
	if !r.clean { // Cleaning adds nothing that Git could see.
		g.open.Add(1)
		go func() {
			defer g.open.Done()
			g.seen, g.unhidden, g.seenErr = seenByGit(wt)
		}()
	}
	r.knowGit(wt, g)
	return g
}

func (r *reconciler) knowGit(wt string, g *gitAnswers) {
	if r.git == nil {
		r.git = map[string]*gitAnswers{}
	}
	r.git[wt] = g
}

// gitChanged reports whether Git's index or index.lock for wt changed since askGit ran.
func (r *reconciler) gitChanged(wt string) bool {
	if wt == "" {
		return false
	}
	g := r.git[wt]
	return g != nil && g.watch.Changed()
}

// settleRetry drops cached Git answers for wt and waits a bounded time for any index.lock
// before the next attempt asks Git again.
func (r *reconciler) settleRetry(wt string) {
	delete(r.git, wt)
	r.seenNow = nil
	if !r.CheckOnly && !r.DryRun {
		r.lock = gitrepo.WaitLock(wt, time.Second)
	}
}

// GitFiles returns the files that decide which config files Git can see in a folder: the index, and each place for
// rules. As long as none of them comes, changes or goes, the last look at the folder counts.
func GitFiles(dir string) (files []string) {
	place, err := gitrepo.Locate(dir)
	if err != nil {
		return nil // MCPScope refuses to write there, so it tries again anyway.
	}
	files = append(files, gitrepo.IndexFiles(dir)...)
	files = append(files, filepath.Join(place.Common, "info", "exclude"))
	for _, v := range Agents {
		for up := filepath.Dir(agentFiles[v][0]); up != "."; up = filepath.Dir(up) {
			files = append(files, filepath.Join(dir, up, ".gitignore"))
		}
	}
	for up := dir; ; up = filepath.Dir(up) {
		if files = append(files, filepath.Join(up, ".gitignore")); len(up) <= len(place.Top) {
			return files
		}
	}
}

// AgentFiles returns the files that MCPScope keeps for some agents, below each folder of a repository.
func AgentFiles(agents []string) (files []string) {
	for _, v := range agents {
		files = append(files, agentFiles[v]...)
	}
	return files
}

// shares reports whether Git shares the config of an agent, a file in its folder, or a link in the place of a
// folder above it.
func (g *gitAnswers) shares(v string) bool {
	path := g.asked[v] + "/"
	return slices.ContainsFunc(g.shared, func(file string) bool {
		return strings.HasPrefix(file+"/", path) || strings.HasPrefix(path, file+"/")
	})
}
