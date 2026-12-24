package daemon

import (
	"context"
	"fmt"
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
		seen := map[string]string{}
		// Run an initial pass right away so worktrees created while the daemon was stopped are synced.
		d.scanWorktreesOnce(seen, true)

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				d.scanWorktreesOnce(seen, false)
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

func (d *Daemon) scanWorktreesOnce(seen map[string]string, initialPass bool) {
	d.maybeReloadManifest()
	d.refreshAuth("")
	d.mu.RLock()
	mSnap := cloneManifestShallow(d.manifest)
	d.mu.RUnlock()

	if mSnap == nil || len(mSnap.Repos) == 0 {
		return
	}

	activeSlugs := map[string]bool{}
	slugs := make([]string, 0, len(mSnap.Repos))
	for slug := range mSnap.Repos {
		slugs = append(slugs, slug)
		activeSlugs[slug] = true
	}
	sort.Strings(slugs)

	// Drop fingerprints for repos removed from the manifest.
	for slug := range seen {
		if !activeSlugs[slug] {
			delete(seen, slug)
		}
	}

	for _, slug := range slugs {
		repo := mSnap.Repos[slug]
		// Skip Track-Only repos (vendors == []) and repos opting out of worktree propagation.
		if len(repo.Vendors) == 0 || repo.Worktrees == "none" {
			continue
		}
		repoAbs, err := manifest.ExpandHome(repo.Path)
		if err != nil || repoAbs == "" {
			continue
		}
		if realP, err := filepath.EvalSymlinks(repoAbs); err == nil {
			repoAbs = realP
		}
		fp, hasWorktrees := worktreesFingerprint(repoAbs)
		prev, known := seen[slug]
		if !known {
			seen[slug] = fp
			if !hasWorktrees {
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

// worktreesFingerprint computes a fast, syscall-only fingerprint of <gitDir>/worktrees
// without spawning a `git` subprocess on idle ticks.
func worktreesFingerprint(repoAbs string) (string, bool) {
	gitPath := filepath.Join(repoAbs, ".git")
	fi, err := os.Stat(gitPath)
	if err != nil {
		return "", false
	}
	gitDir := gitPath
	if !fi.IsDir() {
		raw, err := os.ReadFile(gitPath)
		if err != nil {
			return "", false
		}
		line := strings.TrimSpace(string(raw))
		if !strings.HasPrefix(line, "gitdir:") {
			return "", false
		}
		target := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
		if !filepath.IsAbs(target) {
			target = filepath.Join(repoAbs, target)
		}
		// If repoAbs itself is a linked worktree, walk up to common git dir via commondir.
		if cdRaw, err := os.ReadFile(filepath.Join(target, "commondir")); err == nil {
			cd := strings.TrimSpace(string(cdRaw))
			if !filepath.IsAbs(cd) {
				cd = filepath.Join(target, cd)
			}
			gitDir = filepath.Clean(cd)
		} else {
			gitDir = filepath.Clean(target)
		}
	}

	wtMetaDir := filepath.Join(gitDir, "worktrees")
	entries, err := os.ReadDir(wtMetaDir)
	if err != nil || len(entries) == 0 {
		return "", false
	}

	var parts []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		gdPath := filepath.Join(wtMetaDir, e.Name(), "gitdir")
		gdBytes, err := os.ReadFile(gdPath)
		if err != nil {
			parts = append(parts, e.Name()+":pending")
			continue
		}
		gdTarget := strings.TrimSpace(string(gdBytes))
		wtRoot := filepath.Dir(gdTarget)
		// Check whether the worktree directory is materialized on disk yet.
		exists := "0"
		if st, err := os.Stat(wtRoot); err == nil && st.IsDir() {
			exists = "1"
		}
		parts = append(parts, e.Name()+"="+wtRoot+":"+exists)
	}
	sort.Strings(parts)
	if len(parts) == 0 {
		return "", false
	}
	return strings.Join(parts, "|"), true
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
