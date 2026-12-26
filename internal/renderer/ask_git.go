package renderer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
)

// gitAnswers is what Git says about the config files of all agents in one folder.
type gitAnswers struct {
	watch        gitrepo.IndexWatch   // from before the questions
	extraWatches []gitrepo.IndexWatch // watches from batched enclosing-repo queries
	asked        map[string]string    // what Git was asked about for each agent
	shared       []string             // see gitrepo.Shared
	sharedErr    error
	seen         map[string]string // see seenByGit
	unhidden     map[string]bool   // the same
	seenErr      error
	open         sync.WaitGroup // the questions without an answer
}

// outerGit caches one batched SharedAt query for an enclosing repository across all folders in a
// single Render pass, paired with the index watch captured immediately before that query.
type outerGit struct {
	watch   gitrepo.IndexWatch
	shared  []string
	err     error
	covered map[string]string // wt -> slash-separated relative prefix inside outer.Top
}

func agentAskPaths(wt string) (map[string]string, []string) {
	asked := make(map[string]string, len(Agents))
	paths := make([]string, 0, len(Agents))
	for _, v := range Agents {
		path := hiddenFiles[v]
		if fi, err := os.Lstat(filepath.Join(wt, ".codex")); v == "codex" && err == nil && fi.Mode()&os.ModeSymlink != 0 {
			path = ".codex" // Without a link the owner may share other files in it.
		}
		asked[v] = path
		paths = append(paths, path)
	}
	return asked, paths
}

// prefetchEnclosing asks each distinct enclosing Git repository once for all folders in this Render
// pass, reducing N outer git processes across N worktrees to 1. Any outer index change invalidates
// the cache via outerGit.watch before any write proceeds.
func (r *reconciler) prefetchEnclosing(folders []string) {
	if len(folders) <= 1 {
		return
	}
	type pending struct {
		covered map[string]string
		asked   []string
	}
	byOuter := map[string]*pending{}
	r.outerErr = map[string]error{}
	for _, dir := range folders {
		outers, err := gitrepo.EnclosingPlaces(dir)
		if err != nil {
			r.outerErr[dir] = err
			continue
		}
		if len(outers) == 0 {
			continue
		}
		absDir, err := filepath.Abs(dir)
		if err != nil {
			continue
		}
		realDir, err := filepath.EvalSymlinks(absDir)
		if err != nil {
			continue
		}
		_, paths := agentAskPaths(dir)
		for _, outer := range outers {
			relDir, err := filepath.Rel(outer.Top, realDir)
			if err != nil {
				continue
			}
			prefix := filepath.ToSlash(relDir)
			if prefix == "." || prefix == "" || strings.HasPrefix(prefix, "../") {
				continue
			}
			p := byOuter[outer.Top]
			if p == nil {
				p = &pending{covered: map[string]string{}}
				byOuter[outer.Top] = p
			}
			p.covered[dir] = prefix
			for _, rel := range paths {
				p.asked = append(p.asked, prefix+"/"+rel)
			}
		}
	}
	if len(byOuter) == 0 {
		return
	}
	r.outerCache = map[string]*outerGit{}
	for top, p := range byOuter {
		watch := gitrepo.WatchTree(top, false)
		shared, err := gitrepo.SharedAt(top, p.asked...)
		r.outerCache[top] = &outerGit{watch: watch, shared: shared, err: err, covered: p.covered}
	}
}

// askGit asks once for all agents in a folder, and both questions at the same time. Each one is a program that
// has to start, and in a new worktree the first agent can read its file a few hundredths of a second after Git
// is done. It does not wait for the answers. Once captured for an attempt, the cached answers and their watch
// stay pinned until settleRetry drops them so later calls (such as hide) cannot silently replace the watch.
func (r *reconciler) askGit(wt string) *gitAnswers {
	if g := r.git[wt]; g != nil {
		return g
	}
	asked, paths := agentAskPaths(wt)
	g := &gitAnswers{watch: gitrepo.WatchIndex(wt), asked: asked}

	// Resolve batched enclosing-repo cache on the main goroutine so goroutines never touch r.outerCache.
	var cachedShared []string
	var cachedErr error
	useBatch := false
	if r.outerCache != nil || r.outerErr[wt] != nil {
		if err := r.outerErr[wt]; err != nil {
			useBatch, cachedErr = true, err
		} else if outers, err := gitrepo.EnclosingPlaces(wt); err != nil {
			useBatch, cachedErr = true, err
		} else {
			allHit := true
			for _, outer := range outers {
				og := r.outerCache[outer.Top]
				prefix, ok := "", false
				if og != nil {
					prefix, ok = og.covered[wt]
				}
				if !ok || og.watch.Changed() {
					allHit = false
					break
				}
				g.extraWatches = append(g.extraWatches, og.watch)
				if og.err != nil {
					cachedErr = og.err
					break
				}
				for _, name := range og.shared {
					if rel, match := strings.CutPrefix(name, prefix+"/"); match && !slices.Contains(cachedShared, rel) {
						cachedShared = append(cachedShared, rel)
					}
				}
			}
			useBatch = allHit
		}
	}

	g.open.Add(1)
	go func() {
		defer g.open.Done()
		if !useBatch {
			g.shared, g.sharedErr = gitrepo.Shared(wt, paths...)
			return
		}
		if cachedErr != nil {
			g.sharedErr = cachedErr
			return
		}
		own, err := gitrepo.SharedOwn(wt, paths...)
		if err != nil {
			g.shared, g.sharedErr = own, err
			return
		}
		for _, rel := range cachedShared {
			if !slices.Contains(own, rel) {
				own = append(own, rel)
			}
		}
		g.shared = own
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

// gitChanged reports whether Git's index (or owning index.lock) for wt changed since askGit ran.
func (r *reconciler) gitChanged(wt string) bool {
	if wt == "" {
		return false
	}
	g := r.git[wt]
	if g == nil {
		return false
	}
	if g.watch.Changed() {
		return true
	}
	for _, w := range g.extraWatches {
		if w.Changed() {
			return true
		}
	}
	return false
}

// settleRetry drops cached Git answers (including batched enclosing answers) and waits a bounded
// time for the owning repository's index.lock before the next attempt asks Git again.
func (r *reconciler) settleRetry(wt string) {
	delete(r.git, wt)
	r.outerCache = nil
	r.outerErr = nil
	r.seenNow = nil
	r.lock = r.waitOwnLock(wt, true)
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
