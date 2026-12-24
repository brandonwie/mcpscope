package daemon

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

const defaultWorktreeWatchInterval = 2 * time.Second

func (d *Daemon) startWorktreeWatcher() {
	interval := d.opts.WorktreeWatchInterval
	if interval < 0 {
		return
	}
	if interval == 0 {
		interval = defaultWorktreeWatchInterval
	}
	ctx, cancel := context.WithCancel(d.root)
	d.watchCancel = cancel
	d.watchWG.Add(1)
	go func() {
		defer d.watchWG.Done()
		seen, shown := map[string]string{}, map[string]string{}
		// Run an initial pass right away so worktrees created while the daemon was stopped are synced.
		d.scanWorktreesOnce(seen, shown, true)

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				d.scanWorktreesOnce(seen, shown, false)
			}
		}
	}()
}

func (d *Daemon) stopWorktreeWatcher() {
	if d.watchCancel != nil {
		d.watchCancel()
	}
	d.watchWG.Wait()
}

// scanWorktreesOnce compares each repository with the last pass. seen tells by slug which
// worktrees got their config files. shown tells by path what status says about the folder.
func (d *Daemon) scanWorktreesOnce(seen, shown map[string]string, initialPass bool) {
	d.maybeReloadManifest()
	d.refreshAuth("")
	d.mu.RLock()
	mSnap := cloneManifestShallow(d.manifest)
	d.mu.RUnlock()

	if mSnap == nil {
		return
	}

	activeSlugs, activePaths := map[string]bool{}, map[string]bool{}
	slugs := make([]string, 0, len(mSnap.Repos))
	for slug, repo := range mSnap.Repos {
		slugs = append(slugs, slug)
		activeSlugs[slug], activePaths[repo.Path] = true, true
	}
	sort.Strings(slugs)

	// Drop fingerprints for repos removed from the manifest.
	for slug := range seen {
		if !activeSlugs[slug] {
			delete(seen, slug)
		}
	}
	for path := range shown {
		if !activePaths[path] {
			delete(shown, path)
		}
	}

	for _, slug := range slugs {
		repo := mSnap.Repos[slug]
		repoAbs, err := manifest.ExpandHome(repo.Path)
		if err != nil || repoAbs == "" {
			continue
		}
		if realP, err := filepath.EvalSymlinks(repoAbs); err == nil {
			repoAbs = realP
		}
		fp, view := worktreesFingerprint(repoAbs)
		if old, known := shown[repo.Path]; known && old != view {
			d.events.publish(topicConfig)
		}
		shown[repo.Path] = view
		// Skip Track-Only repos (vendors == []) and repos opting out of worktree propagation.
		if len(repo.Vendors) == 0 || repo.Worktrees == "none" {
			continue
		}
		prev, known := seen[slug]
		if !known {
			seen[slug] = fp
			if fp == "" {
				continue
			}
			// On initial startup with existing worktrees, run one idempotent render pass
			// to catch any worktrees added while the daemon was offline.
			if !initialPass {
				// Repo was newly added to manifest while daemon was running; sync its worktrees too.
			}
		} else if fp == prev {
			continue
		} else {
			seen[slug] = fp
		}

		started := time.Now()
		rep, rerr := renderer.Render(mSnap, renderer.Options{StateDir: d.opts.StateDir,
			RepoFilter:    slug,
			EnsureExclude: true,
		})
		if rerr == nil && rep.Refused {
			rerr = fmt.Errorf("one or more worktree attachments refused for %s", slug)
		}
		if rerr != nil {
			d.recordActivity(ActivityEvent{
				Server:     slug, // older clients look for the repository here
				Repo:       slug,
				Method:     "worktree/sync",
				StatusCode: 500,
				LatencyMS:  time.Since(started).Milliseconds(),
				Error:      rerr.Error(),
			})
			continue
		}
		updated := 0
		for _, a := range rep.Actions {
			if a.Status == "updated" {
				updated++
			}
		}
		if updated > 0 {
			d.recordActivity(ActivityEvent{
				Server:      slug,
				Repo:        slug,
				Method:      "worktree/sync",
				Tool:        fmt.Sprintf("%d attachment(s) updated", updated),
				CacheStatus: "SKIP",
				StatusCode:  200,
				LatencyMS:   time.Since(started).Milliseconds(),
			})
		}
	}
}

// worktreesFingerprint looks at a repository with a few system calls, because an idle tick
// must not spawn a `git` subprocess. worktrees changes when a linked worktree comes or goes,
// and it is empty without one. shown changes when status shows something else about the
// folder: whether it exists, its other checkouts and their branches.
func worktreesFingerprint(repoAbs string) (worktrees, shown string) {
	fi, err := os.Stat(repoAbs)
	if err != nil && !errors.Is(err, fs.ErrPermission) || err == nil && !fi.IsDir() {
		return "", "missing"
	}
	gitDir, linked := commonGitDir(repoAbs)
	if gitDir == "" {
		return "", ""
	}
	var parts, checkouts []string
	if linked {
		checkouts = append(checkouts, "main@"+branchOf(gitDir))
	}
	wtMetaDir := filepath.Join(gitDir, "worktrees")
	entries, _ := os.ReadDir(wtMetaDir) // sorted by name
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		meta := filepath.Join(wtMetaDir, e.Name())
		dotGit := readGitPath(filepath.Join(meta, "gitdir"), "")
		if dotGit == "" {
			parts = append(parts, e.Name()+":pending")
			continue
		}
		wtRoot := filepath.Dir(dotGit)
		// Check whether the worktree directory is materialized on disk yet.
		exists := "0"
		if st, err := os.Stat(wtRoot); err == nil && st.IsDir() {
			exists = "1"
			if wtRoot != repoAbs {
				checkouts = append(checkouts, wtRoot+"@"+branchOf(meta))
			}
		}
		parts = append(parts, e.Name()+"="+wtRoot+":"+exists)
	}
	return strings.Join(parts, "|"), strings.Join(checkouts, "|")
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

func cloneManifestShallow(m *manifest.Manifest) *manifest.Manifest {
	if m == nil {
		return nil
	}
	cp := *m
	cp.Servers = make(map[string]manifest.ServerConfig, len(m.Servers))
	for k, v := range m.Servers {
		v.Args = append([]string(nil), v.Args...)
		v.Vendors = append([]string(nil), v.Vendors...)
		if len(v.Env) > 0 {
			envCopy := make(map[string]string, len(v.Env))
			for ek, ev := range v.Env {
				envCopy[ek] = ev
			}
			v.Env = envCopy
		}
		cp.Servers[k] = v
	}
	cp.Repos = make(map[string]manifest.RepoConfig, len(m.Repos))
	for k, v := range m.Repos {
		v.Vendors = append([]string(nil), v.Vendors...)
		if len(v.Servers) > 0 {
			srvCopy := make(map[string]manifest.ServerToggle, len(v.Servers))
			for sk, sv := range v.Servers {
				srvCopy[sk] = sv
			}
			v.Servers = srvCopy
		}
		cp.Repos[k] = v
	}
	return &cp
}
