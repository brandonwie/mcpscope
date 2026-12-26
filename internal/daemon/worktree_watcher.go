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

	// missing is what status shows when the folder of the repository is gone.
	missing = "missing"
)

// startWatcher starts two loops that run until the daemon stops. The first one looks for
// changes and the second one writes config files. They are apart, because writing the files
// of many worktrees takes seconds, and an edit of manifest.json must not wait for that.
func (d *Daemon) startWatcher() {
	if d.opts.WorktreeWatchInterval < 0 {
		return
	}
	d.startEvents()
	looked := make(chan struct{}, 1)
	d.watchWG.Add(2)
	go func() {
		defer d.watchWG.Done()
		ticker := time.NewTicker(d.opts.watchInterval())
		defer ticker.Stop()
		for d.root.Err() == nil {
			d.refresh()
			tell(looked)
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
				d.writeDownBegun()
				return
			case <-looked:
			case <-d.changed: // This does not wait for the looks at the other repositories.
			}
			if now := d.ownToken(); now != token { // It is in the config files of every repository.
				clear(syncs)
				token = now
			}
			d.syncWorktrees(syncs)
		}
	}()
}

// tell wakes up a loop. When that is busy, it has one more pass waiting already.
func tell(loop chan struct{}) {
	select {
	case loop <- struct{}{}:
	default:
	}
}

// repoSync is what the watcher knows about the config files of one repository.
type repoSync struct {
	worktrees map[string]int64   // those of the last look, nil when all files have to be written again
	settings  *manifest.Manifest // the settings at the last pass
	right     map[string]bool    // the folders that have their files
	wrong     map[string]bool    // the folders that miss some, see syncPass
	tries     int                // how many passes in a row left such a folder
	next      time.Time          // when they get the next one
	repair    time.Time          // when every folder gets one, zero when nothing changed since then
	git       map[string]gitLook // what the last pass found in each folder, see lookAgain
	again     time.Time          // when a change of that can start the next one
	lasting   broker.Unwritten   // what a person has to know, empty as long as it can go away by itself
	pass      *syncPass          // the one that is not finished, nil without one

	files map[string][]broker.ConfigFile // what is wrong in each folder, see checkFiles
	check time.Time                      // when the next check can come
}

// update starts a pass when the repository needs one now. New worktrees do not wait, because an
// agent can start there at any moment. The folders that have their files wait until nothing changed
// for some time: whoever removes one worktree often removes more of them, and a new file in a folder
// that somebody empties is in the way. New settings can repair a folder that misses files, so then it
// does not wait for its time. more asks for a pass that visits no folder, see worktreesOf.
func (s *repoSync) update(found map[string]int64, more bool, settings *manifest.Manifest, quiet time.Duration) {
	now, before := time.Now(), s.worktrees
	s.worktrees = found
	switch {
	case before == nil:
		s.begin(settings, nil)
	case !maps.Equal(before, found):
		s.repair, s.tries = now.Add(quiet), 0
		first := maps.Clone(found)
		maps.DeleteFunc(first, func(folder string, made int64) bool { was, ok := before[folder]; return ok && was == made })
		if s.pass == nil && (more || len(first)+len(s.wrong) > 0) {
			s.begin(settings, s.right)
		}
		if s.pass != nil {
			s.pass.goFirst(first, s.right)
		}
	case s.pass != nil:
	case !s.repair.IsZero() && !now.Before(s.repair):
		s.begin(settings, nil)
		s.pass.repair, s.repair = true, time.Time{}
	case more && len(s.wrong) == 0, len(s.wrong) > 0 && (settings != s.settings || !now.Before(s.next)):
		s.begin(settings, s.right)
	}
}

// begin starts a pass over the folders that are not right.
func (s *repoSync) begin(settings *manifest.Manifest, right map[string]bool) {
	if settings != s.settings {
		s.tries = 0
	}
	s.settings = settings
	s.pass = &syncPass{right: map[string]bool{}, wrong: map[string]bool{}, first: map[string]bool{}, known: s.wrong, git: map[string]gitLook{}, files: maps.Clone(s.files)}
	maps.Copy(s.pass.right, right)
	for folder := range right { // The pass looks at the others.
		s.pass.git[folder] = s.git[folder]
	}
}

// syncWorktrees writes the config files of each repository whose worktrees changed since they
// got their files, and tries again where a file could not be written. syncs has an entry for
// each slug. It is empty when the daemon starts, so the first pass writes every repository:
// another version of MCPScope can have written the files in its own form, and worktrees can have
// come while the daemon was stopped. When a look finds other worktrees in the meantime, the rest of
// the work is for the next call.
func (d *Daemon) syncWorktrees(syncs map[string]*repoSync) {
	select {
	case <-d.changed:
	default:
	}
	m := d.currentManifest()
	d.takeBackBegun(m)
	maps.DeleteFunc(syncs, func(slug string, _ *repoSync) bool { return !getsFiles(m.Repos[slug]) })
	for slug, repo := range m.Repos {
		if !getsFiles(repo) {
			continue
		}
		if s := syncs[slug]; s == nil || s.settings != nil && s.settings.Repos[slug].Path != repo.Path {
			syncs[slug] = &repoSync{}
		}
		found, more, ok := d.worktreesOf(repo.Path)
		switch {
		case !ok:
		case found == nil: // When the repository is back, it can be a new one without any files.
			*syncs[slug] = repoSync{}
		default:
			s, looks := syncs[slug], d.gitLooks(repo.Path)
			// A disconnect and its undo between two ticks can leave a new folder view for the same repository.
			if s.pass == nil && len(looks) == 0 && len(s.git) > 0 {
				d.keepLooks(repo.Path, s.git)
			}
			s.update(found, more, m, d.quiet)
			s.lookAgain(looks, m, d.retries[len(d.retries)-1])
		}
	}
	d.tellUnwritten(syncs)
	for long := false; len(d.changed) == 0; {
		slug := nextSync(syncs)
		check := slug == ""
		if check {
			slug = d.nextCheck(m, syncs)
		}
		if slug == "" {
			return
		}
		if check || len(syncs[slug].pass.first) == 0 || long {
			select {
			case <-d.root.Done():
			case <-time.After(time.Until(d.turnEnded.Add(lockPause))):
			case <-d.changed:
				tell(d.changed)
				return
			}
		}
		if d.root.Err() != nil {
			return
		}
		started := time.Now()
		if check {
			d.checkFiles(slug, m.Repos[slug].Path, syncs[slug])
		} else {
			d.syncTurn(slug, syncs[slug])
		}
		d.turnEnded = time.Now()
		long = d.turnEnded.Sub(started) >= d.lockTurn
		d.tellUnwritten(syncs)
	}
}

// nextSync returns the repository that gets the next turn, or "". One with a new worktree goes first.
func nextSync(syncs map[string]*repoSync) (next string) {
	for _, slug := range slices.Sorted(maps.Keys(syncs)) {
		switch p := syncs[slug].pass; {
		case p == nil:
		case len(p.first) > 0:
			return slug
		case next == "":
			next = slug
		}
	}
	return next
}

// getsFiles leaves out a repository that is read only. One whose worktrees somebody left out
// still has files of its own.
func getsFiles(repo manifest.RepoConfig) bool { return len(repo.Vendors) > 0 }

// tellUnwritten gives status what lasts of the problems with config files.
func (d *Daemon) tellUnwritten(syncs map[string]*repoSync) {
	var now []broker.Unwritten
	var files []broker.ConfigFile
	for _, slug := range slices.Sorted(maps.Keys(syncs)) {
		s := syncs[slug]
		if s.lasting.Problem != "" {
			now = append(now, s.lasting)
		}
		for _, folder := range slices.Sorted(maps.Keys(s.files)) {
			if s.lasting.Problem == "" || !s.wrong[folder] { // else that is about the folder too
				files = append(files, s.files[folder]...)
			}
		}
	}
	d.folderMu.Lock()
	for _, path := range slices.Sorted(maps.Keys(d.folders)) {
		for _, b := range d.folders[path].begun {
			if s := d.folders[path].stuck[b]; s != nil && s.lasting.Problem != "" {
				now = append(now, s.lasting)
			}
		}
	}
	d.folderMu.Unlock()
	d.mu.Lock()
	changed := !slices.Equal(d.unwritten, now) || !slices.Equal(d.configFiles, files)
	d.unwritten, d.configFiles = now, files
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
	first   map[string]bool  // the new worktrees that still wait, as Git names them
	repair  bool             // it looks for files that somebody removed
	emptied bool             // it left a folder alone in which somebody does that right now
	codex   bool             // the file of Codex can be missing in a folder
	told    broker.Unwritten // the first problem of this pass, or the first file in which Git sees the access token
	news    broker.Unwritten // the first one that the activity does not know
	exposed int              // files in which Git sees the access token
	updated int              // files
	found   []string         // what else came out, see renderer.Report.News
	took    time.Duration

	git   map[string]gitLook             // see repoSync
	files map[string][]broker.ConfigFile // see repoSync
}

// goFirst puts new worktrees before all others. A pass that repairs ends with them, and its folders wait
// again. right are the folders that had their files before it.
func (p *syncPass) goFirst(worktrees map[string]int64, right map[string]bool) {
	for folder := range worktrees {
		p.first[folder] = true
	}
	for folder := range right {
		if p.repair && !p.wrong[folder] {
			p.right[folder] = true
		}
	}
	p.repair = false
}

var (
	errTurnOver = errors.New("the next folder has to wait for its turn")
	errNotNow   = errors.New("the config files cannot be written now")
	errEmptied  = errors.New("somebody removes files here")
)

// syncTurn takes one turn of the pass over a repository. A command that changes the same repository
// holds the lock of the manifest until it is done, and so does each turn here, so neither can undo
// the work of the other. After each turn the commands that wait for the lock get it.
func (d *Daemon) syncTurn(slug string, s *repoSync) {
	p := s.pass
	err := d.withLock(d.root, func() error { return d.takeTurn(slug, p) })
	if errors.Is(err, errTurnOver) || d.root.Err() != nil {
		return
	}
	s.pass = nil
	if errors.Is(err, errNotNow) {
		s.worktrees = nil // A render can still wait in a lost folder, and p belongs to it.
		return
	}
	if err != nil { // The receipts may miss what this turn wrote, so the next pass looks at every folder.
		p.right, p.codex = nil, true
		p.fail("", err, "")
	}
	d.passEnded(slug, s, p)
}

// passEnded tells what is new after a pass, and says when the folders that are wrong get the next one.
func (d *Daemon) passEnded(slug string, s *repoSync, p *syncPass) {
	d.recordSync(slug, p)
	maps.DeleteFunc(p.files, func(folder string, _ []broker.ConfigFile) bool { return !p.right[folder] && !p.wrong[folder] }) // it is gone
	s.right, s.wrong, s.git, s.files = p.right, p.wrong, p.git, p.files
	if p.emptied {
		s.repair = time.Now().Add(max(d.quiet, 10*p.took))
	}
	if len(s.wrong) == 0 {
		s.lasting = broker.Unwritten{}
		return
	}
	last := len(d.retries) - 1
	pause := d.retries[min(s.tries, last)]
	if s.tries >= last { // Many folders can stay wrong for good. They must not keep the computer busy.
		pause = max(pause, 100*p.took)
	}
	// Before the last try a Git command can still be at work there. No try takes the access token out of Git.
	if s.tries >= last || s.lasting.Problem != "" || p.exposed > 0 {
		s.lasting = p.told
		s.lasting.Repo, s.lasting.Folders, s.lasting.Exposed, s.lasting.Codex = slug, p.folders(), p.exposed, p.codex
	} else {
		for folder := range s.wrong { // Until then a check says what is wrong there.
			if look, there := s.git[folder]; there {
				look.config = configLook{}
				s.git[folder] = look
			}
		}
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
	return d.writeIn(path, func(stopped func() error) error {
		err := d.render(m, slug, p, stopped)
		d.keepLooks(path, p.git)
		return err
	})
}

// writeIn does some work in the folder of a repository, and gives up when that folder gets lost. After that a
// command can have the lock of the manifest, so stopped tells the work then to write nothing any more.
func (d *Daemon) writeIn(path string, work func(stopped func() error) error) error {
	if !d.startWriting(path) {
		return errNotNow
	}
	lock, release := context.WithCancel(context.Background())
	defer release()
	ended := make(chan error, 1)
	go func() {
		err := work(func() error {
			if lock.Err() != nil {
				return renderer.ErrGivenUp
			}
			return d.root.Err()
		})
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
// repository.
func (d *Daemon) render(m *manifest.Manifest, slug string, p *syncPass, stopped func() error) error {
	first := map[string]string{} // the same folders as p.first, by the name that Render has for them
	for folder := range p.first {
		if real, err := filepath.EvalSymlinks(folder); err == nil {
			first[real] = folder
			delete(p.right, real)
			delete(p.wrong, real)
		}
	}
	started, worked, over := time.Now(), false, false
	here, asked := "", false // the folder at hand
	begun := d.begunIn(m.Repos[slug].Path)
	rep, err := renderer.Render(m, renderer.Options{StateDir: d.opts.StateDir,
		RepoFilter:    slug,
		EnsureExclude: true,
		New:           slices.Collect(maps.Values(first)),
		Begun:         begun,
		Stopped:       stopped,
		Missing: func() error {
			if !p.repair || p.known[here] || asked { // After the first question the new files change the folder too.
				return nil
			}
			asked = true
			if fi, err := os.Stat(here); err != nil || gitrepo.Recent(here, fi.ModTime(), d.quiet) {
				return errEmptied
			}
			return nil
		},
		EachFolder: func(dir string, write func() ([]renderer.Action, error)) error {
			name, isNew := first[dir]
			switch {
			case p.right[dir] || p.wrong[dir] || !isNew && len(first) > 0:
				return nil
			case worked && (time.Since(started) >= d.lockTurn || len(d.changed) > 0):
				over = true
				return fs.SkipAll
			}
			worked, here, asked = true, dir, false
			p.write(dir, d.configState(m.Repos[slug].Path, dir), write)
			delete(p.first, name)
			return nil
		},
	})
	p.took += time.Since(started)
	if rep != nil {
		p.found = append(p.found, rep.News()...)
		p.updated += len(slices.DeleteFunc(rep.Actions, func(a renderer.Action) bool { return a.Status != "updated" }))
	}
	switch {
	case stopped() != nil:
		return errNotNow
	case err != nil:
		return err
	case !over: // What still waits is no folder that gets files.
		clear(p.first)
	}
	for _, dir := range slices.Sorted(maps.Keys(rep.Stuck)) {
		p.fail(dir, rep.Stuck[dir], "")
	}
	d.forgetBegun(m.Repos[slug].Path, slices.DeleteFunc(begun, func(b *renderer.Begun) bool { return rep.Stuck[b.Folder] != nil }))
	if over || len(first) > 0 { // The other folders have the next turn.
		return errTurnOver
	}
	return nil
}

// write does the work in one folder and notes how it ended. A folder that somebody removed in
// the meantime misses nothing. config is how its config files were before that, so a check comes after a pass that
// wrote one, and after a change of somebody else in between.
func (p *syncPass) write(dir string, config configLook, write func() ([]renderer.Action, error)) {
	actions, err := write()
	look := lookAtGit(renderer.GitFiles(dir)) // now, because MCPScope can have written its lines for Git
	look.config, look.since = config, look.at
	if errors.Is(err, errEmptied) {
		look.config = configLook{} // the check has to say what is missing
		p.git[dir], p.right[dir], p.emptied = look, true, true
		return
	}
	if err != nil {
		p.codex = true
		err = fmt.Errorf("MCPScope cannot write all config files in %s: %w", renderer.Tilde(dir), err)
	}
	repair := ""
	for _, a := range actions {
		if err == nil && (a.Exposed || strings.HasPrefix(a.Status, "refused")) {
			err = fmt.Errorf("%w %s: %s", renderer.ErrRefused, renderer.Tilde(a.Path), a.Detail)
			repair = a.Repair
		}
		p.codex = p.codex || a.Vendor == "codex" && strings.HasPrefix(a.Status, "refused")
		if !a.Exposed {
			continue
		}
		if p.exposed++; p.exposed == 1 { // This counts more than a file that agents miss.
			p.told.Problem = renderer.Tilde(a.Path) + ": " + a.Detail
		}
		p.told.Repair, p.told.Effect = a.Repair, a.Effect // Those of the last file are for all folders.
	}
	if _, gone := os.Stat(dir); err == nil || errors.Is(gone, fs.ErrNotExist) {
		p.git[dir], p.right[dir] = look, true
		delete(p.files, dir)
		return
	}
	p.git[dir] = look
	p.fail(dir, err, repair)
}

// fail notes a folder that misses files. The activity tells it once, and not at each try.
func (p *syncPass) fail(dir string, err error, repair string) {
	p.wrong[dir] = true
	u := broker.Unwritten{Problem: err.Error(), Repair: repair}
	if p.told.Problem == "" {
		p.told = u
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
// again. With new files it also says what Git can do with those of the owner from then on, because no command
// ran that could say it. Everything else is no news.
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
		ev.Tool = strings.Join(append([]string{fmt.Sprintf("%d attachment(s) updated", p.updated)}, p.found...), ". ")
	case len(p.known) > 0 && len(p.wrong) == 0:
		ev.StatusCode, ev.CacheStatus = 200, "SKIP"
		ev.Tool = "the config files are right again"
	default:
		return
	}
	d.recordActivity(ev)
}

// worktreesOf returns the worktrees that the last look at a folder found, without those that get their first files
// now. more tells that there is work apart from them: see repoFolder. ok is false when the watcher must not write
// there now.
func (d *Daemon) worktreesOf(path string) (found map[string]int64, more, ok bool) {
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	f := d.folders[path]
	if f == nil || f.shown == "" || f.writing || f.silent(d.lostAfter) {
		return nil, false, false
	}
	found = maps.Clone(f.worktrees)
	maps.DeleteFunc(found, func(folder string, _ int64) bool { return f.beginning[folder] })
	return found, f.left || len(f.begun) > 0, true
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

// folderView is what a look at the folder of a repository finds.
type folderView struct {
	trustFile os.FileInfo
	trust     map[string]string  // effective Codex trust in each folder, shared read-only between looks
	shown     string             // what status shows, empty before the first look
	worktrees map[string]int64   // the complete ones and when Git made them, nil when the repository is gone
	making    []gitrepo.Worktree // those that somebody still makes
	awaited   string             // the folder that Git makes for the first worktree, "" when it is there
}

func (v folderView) sameWorktrees(o folderView) bool {
	return (v.worktrees == nil) == (o.worktrees == nil) && maps.Equal(v.worktrees, o.worktrees)
}

// readFolder looks whether the folder of a repository exists, and at its other checkouts and their
// branches. It reads Git's files, because an idle tick must not spawn a `git` subprocess. watch asks
// for the events of a folder, and it comes before the look, so that no change gets lost in between.
func readFolder(path string, watch func(folder string) bool) folderView {
	folder, err := manifest.ExpandHome(path)
	if err != nil {
		folder = path
	}
	if real, err := filepath.EvalSymlinks(folder); err == nil { // Git names folders without symlinks.
		folder = real
	}
	// Status does not call a folder missing that nobody may look at.
	if fi, err := os.Stat(folder); err != nil && !errors.Is(err, fs.ErrPermission) || err == nil && !fi.IsDir() {
		return folderView{shown: missing}
	}
	view, checkouts := folderView{worktrees: map[string]int64{}}, []string{}
	if common, linked := gitrepo.CommonDir(folder); common != "" {
		if linked {
			checkouts = append(checkouts, "main "+branchOf(common))
		}
		if list := filepath.Join(common, "worktrees"); !watch(list) {
			watch(common)
			if !watch(list) { // Git can have made it since the line before.
				view.awaited = list
			}
		}
		for _, w := range gitrepo.Worktrees(common) {
			checkouts = append(checkouts, view.add(w, folder)...)
		}
	}
	view.shown = fmt.Sprint(checkouts)
	return view
}

// add notes a worktree of the repository at root. It returns what status shows about it, or nothing when its
// folder is not there.
func (v *folderView) add(w gitrepo.Worktree, root string) []string {
	making := w.BeingMade()
	if making {
		v.making = append(v.making, w)
	}
	if fi, err := os.Stat(w.Folder); err != nil || !fi.IsDir() || w.Folder == root {
		return nil
	}
	if !making {
		v.worktrees[w.Folder] = madeAt(w.Folder)
	}
	return []string{w.Folder + " " + branchOf(w.Meta)}
}

// madeAt returns when Git made a worktree, or zero when nobody can tell.
func madeAt(folder string) int64 {
	fi, err := os.Stat(filepath.Join(folder, ".git")) // Git writes this file once
	if err != nil {
		return 0
	}
	return fi.ModTime().UnixNano()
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
