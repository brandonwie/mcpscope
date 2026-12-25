package daemon

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

const (
	defaultWorktreeWatchInterval = 2 * time.Second

	// lockPause is the turn of the commands that wait for the lock of the manifest. They
	// look for it every few milliseconds, so the watcher must not take it again at once.
	lockPause = 100 * time.Millisecond

	// unfinished stands for worktrees whose config files have to be written again. No look
	// at a repository gives this text.
	unfinished = "?"

	// missing is what a look finds when the folder of the repository is gone.
	missing = "missing"
)

// startWatcher starts two loops that run until the daemon stops. The first one looks for
// changes and the second one writes config files. They are apart, because writing the files
// of many worktrees takes seconds, and an edit of manifest.json must not wait for that.
func (d *Daemon) startWatcher() {
	interval := d.opts.WorktreeWatchInterval
	if interval < 0 {
		return
	}
	if interval == 0 {
		interval = defaultWorktreeWatchInterval
	}
	looked := make(chan struct{}, 1)
	d.watchWG.Add(2)
	go func() {
		defer d.watchWG.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for d.root.Err() == nil {
			d.refresh()
			select {
			case looked <- struct{}{}:
			default: // The second loop is busy, and has one more pass waiting already.
			}
			select {
			case <-d.root.Done():
			case <-ticker.C:
			}
		}
	}()
	go func() {
		defer d.watchWG.Done()
		syncs, token := map[string]*repoSync{}, ""
		for {
			select {
			case <-d.root.Done():
				return
			case <-looked:
				if now := d.ownToken(); now != token { // It is in the config files of every repository.
					clear(syncs)
					token = now
				}
				d.syncWorktrees(syncs)
			}
		}
	}()
}

// repoSync is what the watcher knows about the config files of one repository.
type repoSync struct {
	worktrees string             // the worktrees at the last pass
	settings  *manifest.Manifest // the settings at the last pass
	right     map[string]bool    // the folders that have their files
	wrong     map[string]bool    // the folders that miss some, see syncPass
	tries     int                // how many passes in a row left such a folder
	next      time.Time          // when they get the next one
	lasting   broker.Unwritten   // what a person has to know, empty as long as it can go away by itself
}

// due reports whether the repository needs a pass now. New settings can repair a folder that
// misses files, so then it does not wait for its time.
func (s *repoSync) due(worktrees string, settings *manifest.Manifest) bool {
	return worktrees != s.worktrees || len(s.wrong) > 0 && (settings != s.settings || !time.Now().Before(s.next))
}

// syncWorktrees writes the config files of each repository whose worktrees changed since they
// got their files, and tries again where a file could not be written. syncs has an entry for
// each slug. It is empty when the daemon starts, so the first pass writes every repository:
// another version of MCPScope can have written the files in its own form, and worktrees can have
// come while the daemon was stopped.
func (d *Daemon) syncWorktrees(syncs map[string]*repoSync) {
	m := d.currentManifest()
	maps.DeleteFunc(syncs, func(slug string, _ *repoSync) bool { return !getsFiles(m.Repos[slug]) })
	defer d.tellUnwritten(syncs)
	for _, slug := range slices.Sorted(maps.Keys(m.Repos)) {
		if !getsFiles(m.Repos[slug]) {
			continue
		}
		if syncs[slug] == nil {
			syncs[slug] = &repoSync{worktrees: unfinished}
		}
		found, ok := d.worktreesOf(m.Repos[slug].Path)
		switch {
		case !ok:
		case found == missing: // When it is back, it can be a new one without any files.
			syncs[slug] = &repoSync{worktrees: missing}
		case syncs[slug].due(found, m):
			d.syncRepo(slug, syncs[slug], found, m)
			d.tellUnwritten(syncs)
		}
		if d.root.Err() != nil {
			return
		}
	}
}

// getsFiles leaves out a repository that is read only. One whose worktrees somebody left out
// still has files of its own.
func getsFiles(repo manifest.RepoConfig) bool { return len(repo.Vendors) > 0 }

// tellUnwritten gives status what lasts of the problems with config files.
func (d *Daemon) tellUnwritten(syncs map[string]*repoSync) {
	var now []broker.Unwritten
	for _, slug := range slices.Sorted(maps.Keys(syncs)) {
		if u := syncs[slug].lasting; u.Problem != "" {
			now = append(now, u)
		}
	}
	d.mu.Lock()
	changed := !slices.Equal(d.unwritten, now)
	d.unwritten = now
	d.mu.Unlock()
	if changed {
		d.events.publish(topicConfig)
	}
}

// syncPass is one pass over the folders of a repository. With many folders it takes several
// turns with the lock of the manifest.
type syncPass struct {
	right   map[string]bool  // the folders that have their files
	wrong   map[string]bool  // the folders that miss some, and "" for an error of no folder
	known   map[string]bool  // the wrong ones of the last pass, which the activity has told
	first   broker.Unwritten // the first problem of this pass
	news    broker.Unwritten // the first one that the activity does not know
	updated int              // files
	took    time.Duration
}

var (
	errTurnOver = errors.New("the next folder has to wait for its turn")
	errNotNow   = errors.New("the config files cannot be written now")
)

// syncRepo goes over all folders of a repository when its worktrees changed, and else over
// those that miss files. A command that changes the same repository holds the lock of the
// manifest until it is done, and so does each turn here, so neither can undo the work of the
// other. After each turn the commands that wait for the lock get it.
func (d *Daemon) syncRepo(slug string, s *repoSync, worktrees string, settings *manifest.Manifest) {
	p := &syncPass{right: map[string]bool{}, wrong: map[string]bool{}, known: s.wrong}
	if worktrees == s.worktrees {
		maps.Copy(p.right, s.right)
	}
	if worktrees != s.worktrees || settings != s.settings {
		s.tries = 0
	}
	s.worktrees, s.settings = unfinished, settings
	err := errTurnOver
	for errors.Is(err, errTurnOver) {
		err = d.withLock(d.root, func() error { return d.takeTurn(slug, p) })
		select {
		case <-d.root.Done():
			return
		case <-time.After(lockPause):
		}
	}
	if errors.Is(err, errNotNow) {
		return // A render can still wait in a lost folder, and p belongs to it.
	}
	if err != nil { // The receipts may miss what this turn wrote, so the next pass looks at every folder.
		p.right = nil
		p.fail("", err, "")
	}
	d.recordSync(slug, p)
	s.worktrees, s.right, s.wrong = worktrees, p.right, p.wrong
	if len(s.wrong) == 0 {
		s.lasting = broker.Unwritten{}
		return
	}
	last := len(d.retries) - 1
	pause := d.retries[min(s.tries, last)]
	if s.tries >= last { // Many folders can stay wrong for good. They must not keep the computer busy.
		pause = max(pause, 100*p.took)
	}
	if s.tries >= last || s.lasting.Problem != "" { // Before that a Git command can still be at work there.
		s.lasting = p.first
		s.lasting.Repo, s.lasting.Folders = slug, p.folders()
	}
	s.next = time.Now().Add(pause)
	s.tries++
}

// takeTurn needs the lock of the manifest. It writes the files from the manifest that is on
// disk now, because the daemon can still have the one before the last command. A folder can
// get lost in the middle. Then takeTurn gives up, so that no command waits for that folder.
// render writes nothing more when the folder is back, and the next pass does all of it.
func (d *Daemon) takeTurn(slug string, p *syncPass) error {
	m, err := manifest.Load(d.opts.ManifestPath)
	if err != nil || !getsFiles(m.Repos[slug]) {
		return errNotNow // The next look at the manifest finds the same.
	}
	path := m.Repos[slug].Path
	if !d.startWriting(path) {
		return errNotNow
	}
	lock, release := context.WithCancel(context.Background())
	defer release()
	ended := make(chan error, 1)
	go func() {
		err := d.render(lock, m, slug, p)
		d.endWriting(path)
		ended <- err
	}()
	for d.answers(path) {
		select {
		case err := <-ended:
			return err
		case <-time.After(d.lostAfter): // As long as the folder answers, this is only much work.
		}
	}
	return errNotNow
}

// render writes the config files of the folders that p has not seen yet, until its turn is
// over. When the daemon stops, it changes no config file any more, but it still saves the
// receipts of those that it wrote. So the daemon must not end before render does: a file
// without a receipt looks like the file of another tool, and then every command refuses the
// repository. After the end of lock it writes nothing at all, because a command can have the
// lock of the manifest by then.
func (d *Daemon) render(lock context.Context, m *manifest.Manifest, slug string, p *syncPass) error {
	stopped := func() error {
		if lock.Err() != nil {
			return renderer.ErrGivenUp
		}
		return d.root.Err()
	}
	started, worked, turnOver := time.Now(), false, false
	_, err := renderer.Render(m, renderer.Options{StateDir: d.opts.StateDir,
		RepoFilter:    slug,
		EnsureExclude: true,
		Stopped:       stopped,
		EachFolder: func(dir string, write func() ([]renderer.Action, error)) error {
			switch {
			case p.right[dir] || p.wrong[dir]:
				return nil
			case worked && time.Since(started) >= d.lockTurn:
				turnOver = true
				return fs.SkipAll
			}
			worked = true
			p.write(dir, write)
			return nil
		},
	})
	p.took += time.Since(started)
	switch {
	case stopped() != nil:
		return errNotNow
	case err == nil && turnOver:
		return errTurnOver
	}
	return err
}

// write does the work in one folder and notes how it ended. A folder that somebody removed in
// the meantime misses nothing.
func (p *syncPass) write(dir string, write func() ([]renderer.Action, error)) {
	actions, err := write()
	if err != nil {
		err = fmt.Errorf("MCPScope cannot write all config files in %s: %w", renderer.Tilde(dir), err)
	}
	repair := ""
	for _, a := range actions {
		switch {
		case a.Status == "updated":
			p.updated++
		case err == nil && strings.HasPrefix(a.Status, "refused"):
			err = fmt.Errorf("%w %s: %s", renderer.ErrRefused, renderer.Tilde(a.Path), a.Detail)
			repair = a.Repair
		}
	}
	if _, gone := os.Stat(dir); err == nil || errors.Is(gone, fs.ErrNotExist) {
		p.right[dir] = true
		return
	}
	p.fail(dir, err, repair)
}

// fail notes a folder that misses files. The activity tells it once, and not at each try.
func (p *syncPass) fail(dir string, err error, repair string) {
	p.wrong[dir] = true
	u := broker.Unwritten{Problem: err.Error(), Repair: repair}
	if p.first.Problem == "" {
		p.first = u
	}
	if p.news.Problem == "" && !p.known[dir] {
		p.news = u
	}
}

// folders counts the folders that miss files.
func (p *syncPass) folders() int {
	if p.wrong[""] {
		return len(p.wrong) - 1
	}
	return len(p.wrong)
}

// recordSync tells the activity about a new problem, about new files, and when all is right
// again. Everything else is no news.
func (d *Daemon) recordSync(slug string, p *syncPass) {
	// Older clients look for the repository in Server.
	ev := ActivityEvent{Server: slug, Repo: slug, Method: "worktree/sync", LatencyMS: p.took.Milliseconds()}
	switch {
	case p.news.Problem != "":
		ev.StatusCode, ev.Error = 500, p.news.Problem
		if n := p.folders(); n > 1 {
			ev.Error += fmt.Sprintf(" (%d folders miss files)", n)
		}
		if p.news.Repair != "" {
			ev.Error += ". Repair it with: " + p.news.Repair
		}
	case p.updated > 0:
		ev.StatusCode, ev.CacheStatus = 200, "SKIP"
		ev.Tool = fmt.Sprintf("%d attachment(s) updated", p.updated)
	case len(p.known) > 0 && len(p.wrong) == 0:
		ev.StatusCode, ev.CacheStatus = 200, "SKIP"
		ev.Tool = "the config files are right again"
	default:
		return
	}
	d.recordActivity(ev)
}

// worktreesOf returns the worktrees that the last look at a folder found. It returns false
// when the watcher must not write there now.
func (d *Daemon) worktreesOf(path string) (string, bool) {
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	f := d.folders[path]
	if f == nil || f.shown == "" || f.writing || f.silent(d.lostAfter) {
		return "", false
	}
	return f.worktrees, true
}

// startWriting returns false when the folder is lost, or when an older pass still waits there.
func (d *Daemon) startWriting(path string) bool {
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	f := d.folders[path]
	if f == nil || f.writing || f.silent(d.lostAfter) {
		return false
	}
	f.writing = true
	return true
}

// answers returns false when a folder that the daemon writes to is lost. Else it starts one
// more look there.
func (d *Daemon) answers(path string) bool {
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	f := d.folders[path]
	if f.silent(d.lostAfter) {
		return false
	}
	d.lookLocked(path, f)
	return true
}

func (d *Daemon) endWriting(path string) {
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	d.folders[path].writing = false
}

// readFolder returns what status shows about the folder of a repository: whether it exists,
// its other checkouts and their branches. worktrees changes when one of these folders gets
// lost, is new, or is another one at the same path.
func readFolder(path string) (shown, worktrees string) {
	folder, err := manifest.ExpandHome(path)
	if err != nil {
		folder = path
	}
	if real, err := filepath.EvalSymlinks(folder); err == nil { // Git names folders without symlinks.
		folder = real
	}
	// Status does not call a folder missing that nobody may look at.
	if fi, err := os.Stat(folder); err != nil && !errors.Is(err, fs.ErrPermission) || err == nil && !fi.IsDir() {
		return missing, missing
	}
	var branches, times []string
	for _, c := range otherCheckouts(folder) {
		branches = append(branches, c.folder+" "+c.branch)
		times = append(times, fmt.Sprint(c.folder, " ", c.made))
	}
	return fmt.Sprint(branches), strings.Join(times, "|")
}

// checkout is one more folder with files of the same Git repository.
type checkout struct {
	folder, branch string
	made           int64 // the time at which Git made it, 0 when the folder does not tell
}

// otherCheckouts lists the checkouts of the repository at repoAbs that exist, without
// repoAbs. It reads Git's files, because an idle tick must not spawn a `git` subprocess.
func otherCheckouts(repoAbs string) []checkout {
	gitDir, linked := gitrepo.CommonDir(repoAbs)
	if gitDir == "" {
		return nil
	}
	var list []checkout
	if linked {
		list = append(list, checkout{folder: "main", branch: branchOf(gitDir)})
	}
	worktrees := filepath.Join(gitDir, "worktrees")
	entries, _ := os.ReadDir(worktrees) // sorted by name
	for _, e := range entries {
		meta := filepath.Join(worktrees, e.Name())
		dotGit := gitrepo.ReadPath(filepath.Join(meta, "gitdir"), "")
		if dotGit == "" {
			continue
		}
		c := checkout{folder: filepath.Dir(dotGit)}
		if fi, err := os.Stat(c.folder); err != nil || !fi.IsDir() || c.folder == repoAbs {
			continue
		}
		c.branch = branchOf(meta)
		if fi, err := os.Stat(dotGit); err == nil { // Git writes this file once.
			c.made = fi.ModTime().UnixNano()
		}
		list = append(list, c)
	}
	return list
}

// branchOf reads the branch of one checkout. Status shows every commit without a branch as
// "detached", so moving from one such commit to another is no change.
func branchOf(gitDir string) string {
	head, _ := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if ref, ok := strings.CutPrefix(string(head), "ref: "); ok {
		return strings.TrimSpace(ref)
	}
	return "detached"
}
