package migrate

import (
	"os"
	"path/filepath"
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// SetAgents makes these the agents that get the servers of a connected repository. One that comes
// gets each server that was open for all agents so far. One that leaves loses the entries that
// MCPScope wrote, and nothing else.
//
// The caller holds the lock of the settings. After an error everything is as it was. When the files
// of an agent that comes are in the way, the error is a renderer.ErrRefused and the report has them.
func SetAgents(m *manifest.Manifest, manifestPath, stateDir, slug string, agents []string) (*renderer.Report, error) {
	next := cloneManifest(m)
	repo := next.Repos[slug]
	had := repo.Vendors
	repo.Vendors = slices.Compact(slices.Sorted(slices.Values(agents)))
	next.Repos[slug] = repo
	openServersToVendors(next, repo, had, nil)

	// A server that opens for an agent does so in every repository that lists it.
	render := func(dry bool) (map[string]*renderer.Report, error) {
		reports := map[string]*renderer.Report{}
		for _, name := range sortedKeys(next.Repos) {
			rep, err := renderer.RenderChange(m, next, name, renderer.Options{StateDir: stateDir, EnsureExclude: true, DryRun: dry})
			if err != nil {
				return nil, err
			}
			reports[name] = rep
		}
		return reports, reports[slug].RefusedError()
	}
	plan, err := render(true)
	if err != nil {
		return plan[slug], err
	}
	done := plan
	rec := BackupRecord{Kind: "connect", RepoSlug: slug, RepoPath: repoFolder(repo), ManifestPath: manifestPath}
	id, err := withBackup(stateDir, rec, func(c *change) error {
		if err := c.save("manifest", "", manifestPath); err != nil {
			return err
		}
		for _, name := range sortedKeys(plan) {
			var changed []string
			for _, a := range plan[name].Actions {
				changed = append(changed, a.Vendor)
			}
			if len(changed) == 0 {
				continue
			}
			if err := c.savePlaces(next, name, changed, renderer.Options{StateDir: stateDir}); err != nil {
				return err
			}
		}
		return nil
	}, func() (err error) {
		if done, err = render(false); err != nil {
			return err
		}
		return manifest.Save(manifestPath, next)
	})
	if err != nil {
		return nil, err
	}
	// Nobody needs this backup any more: the command for the opposite takes the change back.
	_ = os.RemoveAll(filepath.Join(backupsRoot(stateDir), id))

	all := &renderer.Report{Actions: []renderer.Action{}}
	for _, name := range sortedKeys(done) {
		rep := done[name]
		all.Actions = append(all.Actions, rep.Actions...)
		all.Drifted, all.Refused = all.Drifted || rep.Drifted, all.Refused || rep.Refused
	}
	return all, nil
}
