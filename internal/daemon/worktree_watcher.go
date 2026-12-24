package daemon

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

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
)

// startWatcher starts two loops that run until the daemon stops. They are apart, because
// writing the config files of many worktrees takes seconds, and an edit of manifest.json
// must not wait for that.
func (d *Daemon) startWatcher() {
	interval := d.opts.WorktreeWatchInterval
	if interval < 0 {
		return
	}
	if interval == 0 {
		interval = defaultWorktreeWatchInterval
	}
	loop := func(pass func()) {
		d.watchWG.Add(1)
		go func() {
			defer d.watchWG.Done()
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for d.root.Err() == nil {
				pass()
				select {
				case <-d.root.Done():
				case <-ticker.C:
				}
			}
		}()
	}
	loop(d.refresh)
	synced := map[string]string{}
	loop(func() { d.syncWorktrees(synced) })
}

// syncWorktrees writes the config files of each repository whose worktrees changed since
// they got their files. synced holds these worktrees by slug. It is empty when the daemon
// starts, so the first pass covers the worktrees that came while the daemon was stopped.
func (d *Daemon) syncWorktrees(synced map[string]string) {
	repos := d.currentManifest().Repos
	maps.DeleteFunc(synced, func(slug, _ string) bool { _, ok := repos[slug]; return !ok })
	for _, slug := range slices.Sorted(maps.Keys(repos)) {
		if !getsWorktreeFiles(repos[slug]) {
			continue
		}
		var folders []string
		for _, c := range otherCheckouts(repoFolder(repos[slug])) {
			folders = append(folders, c.folder)
		}
		found := strings.Join(folders, "|")
		if found == synced[slug] {
			continue
		}
		done, err := d.syncRepo(slug)
		if err != nil && synced[slug] != unfinished { // Once is enough: each pass tries again.
			d.recordSync(slug, 0, 0, err)
		}
		synced[slug] = unfinished
		if done {
			synced[slug] = found
		}
		select {
		case <-d.root.Done():
			return
		case <-time.After(lockPause):
		}
	}
}

// getsWorktreeFiles leaves out a repository that is read only, and one whose worktrees
// somebody left out.
func getsWorktreeFiles(repo manifest.RepoConfig) bool {
	return len(repo.Vendors) > 0 && repo.Worktrees != "none"
}

// syncRepo writes the config files of one repository. A command that changes the same
// repository holds the lock of the manifest until it is done, and so does this, so neither
// can undo the work of the other. It holds no lock of the daemon while it waits. done is
// false when the files still have to be written, and err says why the lock is out of reach.
func (d *Daemon) syncRepo(slug string) (done bool, err error) {
	var written bool
	var lockErr error
	started, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		lockErr = manifest.WithLock(d.opts.ManifestPath, func() error {
			d.mu.RLock() // Shutdown holds d.mu when it stops the daemon, so nothing starts after that.
			stopped := d.root.Err() != nil
			if !stopped {
				close(started)
			}
			d.mu.RUnlock()
			written = !stopped && d.writeRepo(slug)
			return nil
		})
	}()
	select {
	case <-ended:
	case <-d.root.Done():
		select {
		case <-started: // A repository whose files are only half written can refuse the next sync.
			<-ended
		default: // Only the lock holds this up, and a command can keep it for long.
			return false, nil
		}
	}
	return written, lockErr
}

// writeRepo needs the lock of the manifest. It writes the files from the manifest that is on
// disk now, because the daemon can still have the one before the last command.
func (d *Daemon) writeRepo(slug string) bool {
	m, err := manifest.Load(d.opts.ManifestPath)
	if err != nil || !getsWorktreeFiles(m.Repos[slug]) {
		return false // The next look at the manifest finds the same.
	}
	d.render(m, slug)
	return true
}

// render writes the config files of one repository and records what it did.
func (d *Daemon) render(m *manifest.Manifest, slug string) {
	started := time.Now()
	rep, err := renderer.Render(m, renderer.Options{StateDir: d.opts.StateDir,
		RepoFilter:    slug,
		EnsureExclude: true,
	})
	if err == nil && rep.Refused {
		err = fmt.Errorf("one or more worktree attachments refused for %s", slug)
	}
	updated := 0
	if err == nil {
		for _, a := range rep.Actions {
			if a.Status == "updated" {
				updated++
			}
		}
	}
	d.recordSync(slug, time.Since(started), updated, err)
}

// recordSync stays silent when nothing had to be written.
func (d *Daemon) recordSync(slug string, took time.Duration, updated int, err error) {
	// Older clients look for the repository in Server.
	ev := ActivityEvent{Server: slug, Repo: slug, Method: "worktree/sync", LatencyMS: took.Milliseconds()}
	switch {
	case err != nil:
		ev.StatusCode, ev.Error = 500, err.Error()
	case updated > 0:
		ev.StatusCode, ev.CacheStatus = 200, "SKIP"
		ev.Tool = fmt.Sprintf("%d attachment(s) updated", updated)
	default:
		return
	}
	d.recordActivity(ev)
}

// repoFolder returns the folder of a repository without symlinks, as Git names it.
func repoFolder(repo manifest.RepoConfig) string {
	folder, err := manifest.ExpandHome(repo.Path)
	if err != nil {
		return repo.Path
	}
	if real, err := filepath.EvalSymlinks(folder); err == nil {
		return real
	}
	return folder
}

// folderView is what status shows about the folder of a repository: whether it exists, its
// other checkouts and their branches.
func folderView(folder string) string {
	// Status does not call a folder missing that nobody may look at.
	if fi, err := os.Stat(folder); err != nil && !errors.Is(err, fs.ErrPermission) || err == nil && !fi.IsDir() {
		return "missing"
	}
	return fmt.Sprint(otherCheckouts(folder))
}

// checkout is one more folder with files of the same Git repository.
type checkout struct{ folder, branch string }

// otherCheckouts lists the checkouts of the repository at repoAbs that exist, without
// repoAbs. It reads Git's files, because an idle tick must not spawn a `git` subprocess.
func otherCheckouts(repoAbs string) []checkout {
	gitDir, linked := gitrepo.CommonDir(repoAbs)
	if gitDir == "" {
		return nil
	}
	var list []checkout
	if linked {
		list = append(list, checkout{"main", branchOf(gitDir)})
	}
	worktrees := filepath.Join(gitDir, "worktrees")
	entries, _ := os.ReadDir(worktrees) // sorted by name
	for _, e := range entries {
		meta := filepath.Join(worktrees, e.Name())
		dotGit := gitrepo.ReadPath(filepath.Join(meta, "gitdir"), "")
		if dotGit == "" {
			continue
		}
		folder := filepath.Dir(dotGit)
		if fi, err := os.Stat(folder); err == nil && fi.IsDir() && folder != repoAbs {
			list = append(list, checkout{folder, branchOf(meta)})
		}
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
