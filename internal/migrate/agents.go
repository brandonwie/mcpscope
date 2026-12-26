package migrate

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// SetAgents makes these the agents that get the servers of a connected repository. One that comes
// gets each server that was open for all agents so far. One that leaves loses the entries that
// MCPScope wrote, and nothing else.
//
// The command for the opposite takes that back, with two exceptions: it writes plain entries where
// somebody had changed them, and it does not close a server that opened for an agent. It is refused when a server of
// the owner came back for an agent that left. Only then SetAgents keeps its backup and returns the ID.
//
// The caller holds the lock of the settings. After an error everything is as it was. When the files
// of an agent that comes are in the way, the error is a renderer.ErrRefused and the report has them.
func SetAgents(m *manifest.Manifest, manifestPath, stateDir, slug string, agents []string) (rep *renderer.Report, backupID string, err error) {
	next := cloneManifest(m)
	repo := next.Repos[slug]
	had := repo.Vendors
	repo.Vendors = slices.Compact(slices.Sorted(slices.Values(agents)))
	next.Repos[slug] = repo
	openServersToVendors(next, repo, had, nil)

	// A server that opens for an agent does so in every repository that lists it.
	render := func(opts renderer.Options) (map[string]*renderer.Report, error) {
		reports := map[string]*renderer.Report{}
		for _, name := range sortedKeys(next.Repos) {
			opts.EnsureExclude = true
			rep, err := renderer.RenderChange(m, next, name, opts)
			if err != nil {
				return nil, err
			}
			reports[name] = rep
		}
		return reports, reports[slug].RefusedError()
	}
	plan, err := render(renderer.Options{StateDir: stateDir, DryRun: true})
	if err != nil {
		return plan[slug], "", err
	}
	changed, err := renderer.ChangedEntries(m, slug, had, renderer.Options{StateDir: stateDir})
	if err != nil {
		return nil, "", err
	}
	gone, err := GoneSinceStop(stateDir, manifestPath, repoFolder(repo))
	if err != nil {
		return nil, "", err
	}
	done, back := plan, []replaced{}
	left := slices.DeleteFunc(slices.Clone(had), func(agent string) bool { return slices.Contains(repo.Vendors, agent) })
	theirs := inFolders(renderer.Folders(m, slug), left)
	rec := BackupRecord{Kind: "agents", RepoSlug: slug, RepoPath: repoFolder(repo), ManifestPath: manifestPath}
	id, err := withBackup(stateDir, rec, func(c *change) error {
		if err := c.save("manifest", "", manifestPath); err != nil {
			return err
		}
		if err := c.plan(next); err != nil {
			return err
		}
		for _, name := range sortedKeys(plan) {
			agents := changedAgents(plan[name])
			if name == slug {
				agents = append(agents, left...) // the lines for Git go away also when somebody deleted the file
			}
			if len(agents) == 0 {
				continue
			}
			if err := c.savePlaces(next, name, agents, renderer.Options{StateDir: stateDir}); err != nil {
				return err
			}
		}
		return nil
	}, func(c *change) error {
		return inOrder(
			func() (err error) {
				if done, err = render(c.options()); err == nil {
					back, err = c.giveBack(theirs)
				}
				return err
			},
			func() error { return manifest.Save(manifestPath, next) },
		)
	})
	if err != nil {
		return nil, "", err
	}
	if lost := nameLostChanges(done[slug], changed); lost || len(back) > 0 || !sameJSON(next.Servers, m.Servers) {
		backupID = id
	} else {
		_ = deleteBundle(filepath.Join(backupsRoot(stateDir), id)) // one that stays does no harm
	}

	rep = &renderer.Report{Actions: []renderer.Action{}}
	for _, name := range sortedKeys(done) {
		rep.Actions = append(rep.Actions, done[name].Actions...)
		rep.Drifted, rep.Refused = rep.Drifted || done[name].Drifted, rep.Refused || done[name].Refused
	}
	say := func(status string, notes []string) {
		for _, note := range notes {
			rep.Actions = append(rep.Actions, renderer.Action{Repo: slug, Vendor: "all", Path: repoFolder(repo), Status: status, Detail: strings.TrimSuffix(note, ".")})
		}
	}
	if backupID != "" { // else the next change can still say it
		say("kept", gone)
	}
	say("kept", backNotes(back))
	say("lost", awayNotes(next, replacedServers(stateDir, theirs)))
	return rep, backupID, nil
}

// nameLostChanges says in the report of a change which entries went away although somebody had changed
// them. changed has the reason for each file, from before the change.
func nameLostChanges(rep *renderer.Report, changed map[string]string) (lost bool) {
	for i := range rep.Actions {
		a := &rep.Actions[i]
		reason := changed[a.Path]
		if reason == "" || a.Status != "removed" && a.Status != "updated" {
			continue
		}
		if a.Detail != "" {
			reason = a.Detail + ". Also, " + reason
		}
		a.Detail, lost = reason+". Only the backup has that now", true
	}
	return lost
}
