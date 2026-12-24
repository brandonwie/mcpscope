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

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

const defaultWorktreeWatchInterval = 2 * time.Second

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

// syncWorktrees writes the config files of each repository whose worktrees changed since the
// last pass. synced holds these worktrees by slug. It is empty when the daemon starts, so the
// first pass covers the worktrees that came while the daemon was stopped.
func (d *Daemon) syncWorktrees(synced map[string]string) {
	repos := d.currentManifest().Repos
	maps.DeleteFunc(synced, func(slug, _ string) bool { _, ok := repos[slug]; return !ok })
	for _, slug := range slices.Sorted(maps.Keys(repos)) {
		if d.root.Err() != nil {
			return
		}
		m := d.currentManifest() // again, because the repositories before this one took time
		repo := m.Repos[slug]
		// Skip Track-Only repos (vendors == []) and repos opting out of worktree propagation.
		if len(repo.Vendors) == 0 || repo.Worktrees == "none" {
			continue
		}
		var folders []string
		for _, c := range otherCheckouts(repoFolder(repo)) {
			folders = append(folders, c.folder)
		}
		if found := strings.Join(folders, "|"); found != synced[slug] {
			synced[slug] = found
			d.syncRepo(m, slug)
		}
	}
}

// syncRepo writes the config files of one repository and records what it did.
func (d *Daemon) syncRepo(m *manifest.Manifest, slug string) {
	started := time.Now()
	rep, err := renderer.Render(m, renderer.Options{StateDir: d.opts.StateDir,
		RepoFilter:    slug,
		EnsureExclude: true,
	})
	if err == nil && rep.Refused {
		err = fmt.Errorf("one or more worktree attachments refused for %s", slug)
	}
	// Older clients look for the repository in Server.
	ev := ActivityEvent{Server: slug, Repo: slug, Method: "worktree/sync", LatencyMS: time.Since(started).Milliseconds()}
	if err != nil {
		ev.StatusCode, ev.Error = 500, err.Error()
		d.recordActivity(ev)
		return
	}
	updated := 0
	for _, a := range rep.Actions {
		if a.Status == "updated" {
			updated++
		}
	}
	if updated > 0 {
		ev.StatusCode, ev.CacheStatus = 200, "SKIP"
		ev.Tool = fmt.Sprintf("%d attachment(s) updated", updated)
		d.recordActivity(ev)
	}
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
	gitDir, linked := commonGitDir(repoAbs)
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
		dotGit := readGitPath(filepath.Join(meta, "gitdir"), "")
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

// commonGitDir returns the Git folder that all checkouts of a repository share, and whether
// repoAbs is a linked worktree. It returns "" when repoAbs is not a checkout.
func commonGitDir(repoAbs string) (dir string, linked bool) {
	dotGit := filepath.Join(repoAbs, ".git")
	if fi, err := os.Stat(dotGit); err == nil && fi.IsDir() {
		return dotGit, false
	}
	gitDir := readGitPath(dotGit, "gitdir:")
	if gitDir == "" {
		return "", false
	}
	if common := readGitPath(filepath.Join(gitDir, "commondir"), ""); common != "" {
		return common, true
	}
	return gitDir, false // a submodule
}

// readGitPath reads one of Git's files that hold a path, absolute or relative to the folder
// of the file. It returns "" when there is no path after prefix.
func readGitPath(file, prefix string) string {
	raw, _ := os.ReadFile(file)
	path, ok := strings.CutPrefix(string(raw), prefix)
	if path = strings.TrimSpace(path); !ok || path == "" {
		return ""
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(filepath.Dir(file), path)
	}
	return filepath.Clean(path)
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
