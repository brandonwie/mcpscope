package daemon

import (
	"os"
	"slices"
	"sync"
	"time"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
)

// An agent can start in a new worktree a few hundredths of a second after Git has made it, and the next look
// of the watcher can be two seconds away. So the system tells here when Git begins with a worktree, and the
// watcher then follows that one closely until it is complete. Where the system has no such events, for example
// on some network drives, the looks still find everything.

const (
	// followPause is the time between two looks at worktrees that somebody still makes.
	followPause = 2 * time.Millisecond

	// eventPause limits what many events in a row cost. Some come from every commit in the main folder.
	eventPause = 10 * time.Millisecond
)

// listEvents has the folder in which Git lists the worktrees of a repository, for each path in the manifest.
type listEvents struct {
	mu      sync.Mutex
	source  *eventSource // nil until the watcher starts, and when the system has no events
	folders map[string]eventFolder
}

type eventFolder struct {
	id int // for the eventSource
	at os.FileInfo
}

// watch asks for the events of a folder, in the place of those that the repository had before. It returns false
// when there are none.
func (e *listEvents) watch(repo, folder string) bool {
	at, err := os.Stat(folder)
	e.mu.Lock()
	source, had := e.source, e.folders[repo]
	e.mu.Unlock()
	if err != nil || source == nil {
		return false
	}
	if had.at != nil && os.SameFile(had.at, at) {
		return true
	}
	id, err := source.add(folder) // This can wait for a lost drive, so nobody else may have to wait for it.
	if err != nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.source == nil { // The daemon stopped in the meantime.
		source.remove(id)
		return false
	}
	e.dropLocked(repo)
	e.folders[repo] = eventFolder{id, at}
	return true
}

func (e *listEvents) forget(repo string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.dropLocked(repo)
}

func (e *listEvents) dropLocked(repo string) {
	had, ok := e.folders[repo]
	delete(e.folders, repo)
	for _, f := range e.folders { // Two repositories can share their Git folder.
		ok = ok && f.id != had.id
	}
	if ok {
		e.source.remove(had.id)
	}
}

func (e *listEvents) close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for repo := range e.folders {
		e.dropLocked(repo)
	}
	e.source.close()
	e.source = nil
}

// next waits for events and returns the repositories that they are about. A folder that is gone gets no more of
// them, so the next look asks for those of the folder in its place.
func (e *listEvents) next(limit time.Duration) (repos []string) {
	for id, gone := range e.source.wait(limit) {
		e.mu.Lock()
		for repo, f := range e.folders {
			if f.id != id {
				continue
			}
			repos = append(repos, repo)
			if gone {
				e.dropLocked(repo)
			}
		}
		e.mu.Unlock()
	}
	return repos
}

// startEvents makes the watcher follow new worktrees closely.
func (d *Daemon) startEvents() {
	d.folderMu.Lock()
	d.follows = true
	d.folderMu.Unlock()
	source, err := newEventSource()
	if err != nil {
		return // The looks have to do, and nobody can change that.
	}
	d.lists.mu.Lock()
	d.lists.source = source
	d.lists.mu.Unlock()
	go func() {
		defer d.lists.close()
		for ; d.root.Err() == nil; time.Sleep(eventPause) {
			for _, repo := range d.lists.next(time.Second) {
				d.heard(repo)
			}
		}
	}()
}

func (d *Daemon) heard(path string) {
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	if f := d.folders[path]; f != nil {
		f.heard = true
		d.followLocked(path, f)
	}
}

// followLocked needs d.folderMu.
func (d *Daemon) followLocked(path string, f *repoFolder) {
	if d.follows && !f.followed {
		f.followed = true
		go d.follow(path, f)
	}
}

// follow looks at a repository after each event, and again as soon as one of the new worktrees is complete. It
// ends when nobody makes one there any more. Each repository has its own, so none of them waits for another one.
func (d *Daemon) follow(path string, f *repoFolder) {
	for ; ; time.Sleep(followPause) {
		d.folderMu.Lock()
		if !f.heard && len(f.making) == 0 || d.folders[path] != f || d.root.Err() != nil {
			f.followed = false
			d.folderMu.Unlock()
			return
		}
		heard, awaited, making := f.heard, f.awaited, f.making
		f.heard = false
		d.folderMu.Unlock()
		if heard && awaited != "" { // The event can be about anything in the Git folder, such as a commit.
			_, err := os.Stat(awaited)
			heard = err == nil
		}
		if heard || slices.ContainsFunc(making, func(w gitrepo.Worktree) bool { return !w.BeingMade() }) {
			d.lookAgain(path, f)
		}
	}
}

// lookAgain waits for one more look at a repository, unless it left the manifest.
func (d *Daemon) lookAgain(path string, f *repoFolder) {
	d.folderMu.Lock()
	if d.folders[path] != f {
		d.folderMu.Unlock()
		return
	}
	look := d.lookLocked(path, f)
	d.folderMu.Unlock()
	select {
	case <-look:
	case <-d.root.Done():
	}
}
