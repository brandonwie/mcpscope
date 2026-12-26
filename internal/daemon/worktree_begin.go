package daemon

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// An agent can start in a new worktree a tenth of a second after Git has made it. So each new worktree gets its first
// files at once and by itself: it waits neither for the lock of the manifest, which a command can keep for many
// seconds, nor for the work in another folder. The pass of the watcher comes after that. It has the lock, writes the
// receipts, and puts right what a command changed in the meantime. See renderer.Begin.

// beginsAtOnce limits how many new worktrees this happens in at the same time. Each one costs two Git commands.
const beginsAtOnce = 8

// compare finds the new worktrees that can get their files at once, and whether the folder of an old one stayed after
// Git forgot it. The local servers in a worktree end with it. After its start the daemon does not know which ones are
// new. In a repository that somebody connects after that, this command writes all files.
func (d *Daemon) compare(path string, f *repoFolder, now folderView) (fresh []string, left bool) {
	d.folderMu.Lock()
	before, begins := f.folderView, d.follows && (f.shown != "" || f.early)
	d.folderMu.Unlock()
	for folder, was := range before.worktrees {
		made, known := now.worktrees[folder]
		if now.worktrees == nil || known && made == was {
			continue
		}
		if madeAt(folder) != was { // else somebody only works there at the moment
			d.leave(folder)
		}
		if !known {
			_, err := os.Stat(folder)
			left = left || err == nil
		}
	}
	m := d.currentManifest()
	for slug, repo := range m.Repos {
		if !begins || repo.Path != path {
			continue
		}
		for folder, made := range now.worktrees {
			if was, known := before.worktrees[folder]; (!known || was != made) && renderer.CanBegin(m, slug, folder) {
				fresh = append(fresh, folder)
			}
		}
	}
	return fresh, left
}

// beginLocked needs d.folderMu. A folder that gets lost does not hold up the next ones.
func (d *Daemon) beginLocked(path string, f *repoFolder, folders []string) {
	if d.root.Err() != nil {
		return
	}
	for _, folder := range folders {
		f.beginning[folder] = true
		go func() {
			d.begins <- struct{}{}
			defer func() { <-d.begins }()
			ended := make(chan struct{})
			go func() {
				defer close(ended)
				d.begin(path, f, folder)
			}()
			select {
			case <-ended:
			case <-time.After(d.lostAfter):
			}
		}()
	}
}

func (d *Daemon) begin(path string, f *repoFolder, folder string) {
	var begun *renderer.Begun
	if m, err := manifest.Load(d.opts.ManifestPath); err == nil {
		for slug, repo := range m.Repos {
			if repo.Path == path && begun == nil {
				begun = renderer.Begin(m, slug, folder, renderer.Options{StateDir: d.opts.StateDir, Stopped: d.root.Err})
			}
		}
	}
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	if delete(f.beginning, folder); begun != nil {
		f.begun = append(f.begun, begun)
	}
	tell(d.changed)
}

// begunIn returns what new worktrees got since the last pass. A pass asks for it, so it also takes care of the folders
// that Git gave up.
func (d *Daemon) begunIn(path string) []*renderer.Begun {
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	d.folders[path].left = false
	return slices.Clone(d.folders[path].begun)
}

func (d *Daemon) forgetBegun(path string, done []*renderer.Begun) {
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	f := d.folders[path]
	f.begun = slices.DeleteFunc(f.begun, func(b *renderer.Begun) bool { return slices.Contains(done, b) })
	maps.DeleteFunc(f.stuck, func(b *renderer.Begun, _ *repoSync) bool { return slices.Contains(done, b) })
}

// takeBackBegun removes the first files of new worktrees whose repository gets none any more. The command that
// disconnected it did not know them. Where that does not work, they get another try after a pause.
func (d *Daemon) takeBackBegun(m *manifest.Manifest) {
	connected := func(m *manifest.Manifest, path string) bool {
		for _, repo := range m.Repos {
			if repo.Path == path && getsFiles(repo) {
				return true
			}
		}
		return false
	}
	waiting := map[string][]*renderer.Begun{}
	d.folderMu.Lock()
	for path, f := range d.folders {
		for _, b := range f.begun {
			if s := f.stuck[b]; !connected(m, path) && (s == nil || !time.Now().Before(s.next)) {
				waiting[path] = append(waiting[path], b)
			}
		}
	}
	d.folderMu.Unlock()
	for path, begun := range waiting {
		errs, took := make([]error, len(begun)), time.Duration(0)
		err := d.withLock(d.root, func() error {
			now, err := manifest.Load(d.opts.ManifestPath)
			if err != nil || connected(now, path) {
				return cmp.Or(err, errNotNow)
			}
			return d.writeIn(path, func(stopped func() error) error {
				started := time.Now()
				for i, b := range begun {
					if b.Ours(now) {
						errs[i] = b.TakeBack(stopped)
					}
				}
				took = time.Since(started)
				return stopped()
			})
		})
		if err != nil {
			continue // The next look at the manifest finds the same, and errs can still change in a lost folder.
		}
		for i, b := range begun {
			d.tookBack(path, b, errs[i], took)
		}
	}
}

// tookBack notes how that ended in one worktree. The log gets the first error too: the service knows these files only
// until its end, and then a person has to remove them.
func (d *Daemon) tookBack(path string, b *renderer.Begun, err error, took time.Duration) {
	d.folderMu.Lock()
	f := d.folders[path]
	s := cmp.Or(f.stuck[b], &repoSync{})
	f.stuck[b] = s
	d.folderMu.Unlock()
	p := &syncPass{wrong: map[string]bool{}, known: s.wrong, took: took}
	if err != nil {
		p.fail(b.Folder, err, "")
	}
	if p.news.Problem != "" {
		fmt.Fprintln(os.Stderr, "mcpscope:", p.news.Problem)
	}
	if d.passEnded(b.Repo, s, p); err == nil {
		d.forgetBegun(path, []*renderer.Begun{b})
	}
}

// writeDownBegun saves the receipts of what new worktrees got right before the end. A command that has the lock can
// be in the way, and then the next daemon has to find out whose these files are.
func (d *Daemon) writeDownBegun() {
	limit, cancel := context.WithTimeout(context.Background(), d.lostAfter)
	defer cancel()
	for d.beginsNow() {
		select {
		case <-d.changed:
		case <-limit.Done():
			return
		}
	}
	m := d.currentManifest()
	for slug, repo := range m.Repos {
		if _, more, ok := d.worktreesOf(repo.Path); ok && more && getsFiles(repo) {
			s := &repoSync{}
			s.begin(m, nil)
			_ = d.withLock(limit, func() error { return d.takeTurn(slug, s.pass) })
		}
	}
}

func (d *Daemon) beginsNow() bool {
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	for _, f := range d.folders {
		if len(f.beginning) > 0 {
			return true
		}
	}
	return false
}
