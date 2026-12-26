package migrate

import (
	"maps"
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
// The command for the opposite takes that back, with two exceptions: it writes everything as MCPScope does, also where
// somebody had changed it or Codex had saved an answer, and it does not close a server that opened for an agent. It
// is refused when a server of the owner came back for an agent that left. Only then SetAgents keeps its backup and returns
// the ID.
//
// The caller holds the lock of the settings. After an error everything is as it was. When the files
// of an agent that comes are in the way, the error is a renderer.ErrRefused and the report has them. There is no
// report when one of them came into the way only after the change had begun.
func SetAgents(m *manifest.Manifest, manifestPath, stateDir, slug string, agents []string) (rep *renderer.Report, backupID string, err error) {
	next := cloneManifest(m)
	repo := next.Repos[slug]
	had := repo.Vendors
	repo.Vendors = slices.Compact(slices.Sorted(slices.Values(agents)))
	next.Repos[slug] = repo
	next.ApplyRepoDefaults(slug)
	repo = next.Repos[slug]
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
	gone, err := GoneSinceStop(stateDir, manifestPath, repoFolder(repo))
	if err != nil {
		return nil, "", err
	}
	leave := slices.DeleteFunc(slices.Clone(had), func(agent string) bool { return slices.Contains(repo.Vendors, agent) })
	changed := map[string]map[string]string{} // by the name of the repository and the path
	look := func() (map[string]string, error) {
		return renderer.ChangedEntries(m, slug, leave, renderer.Options{StateDir: stateDir})
	}
	done, back := plan, []replaced{}
	theirs := inFolders(renderer.Folders(m, slug), leave)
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
			if name == slug { // a leaving agent whose file is already gone or empty still drops its exclude line
				for _, v := range leave {
					if !slices.Contains(agents, v) {
						agents = append(agents, v)
					}
				}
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
			func() (err error) { // the last look comes right before the files change
				c.met = func() error { // until the turn of a file, somebody can still save it
					late, err := look()
					maps.Copy(changed[slug], late)
					return err
				}
				if changed[slug], err = look(); err == nil {
					done, err = render(c.options())
				}
				if err == nil {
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
	lost := len(back) > 0 || !sameJSON(next.Servers, m.Servers)
	for name, rep := range done {
		lost = nameLostChanges(rep, changed[name]) || lost
	}
	if lost {
		backupID = id
	} else {
		_ = deleteBundle(filepath.Join(backupsRoot(stateDir), id)) // one that stays does no harm
	}

	rep = &renderer.Report{Actions: []renderer.Action{}}
	for _, name := range sortedKeys(done) {
		rep.Actions = append(rep.Actions, done[name].Actions...)
		rep.Drifted, rep.Refused = rep.Drifted || done[name].Drifted, rep.Refused || done[name].Refused
	}
	if backupID == "" { // nothing puts that change behind it, so it can go back at once
		gone = nil
		for _, u := range openChanges(stateDir, manifestPath) {
			if renderer.SameFolder(u.RepoPath, repoFolder(repo)) {
				gone = append(gone, u.Note+" "+u.Repair)
			}
		}
	}
	say := func(status string, notes []string) {
		for _, note := range notes {
			rep.Actions = append(rep.Actions, renderer.Action{Repo: slug, Vendor: "all", Path: repoFolder(repo), Status: status, Detail: strings.TrimSuffix(note, ".")})
		}
	}
	say("kept", gone)
	say("kept", backNotes(back))
	say("lost", awayNotes(next, replacedServers(stateDir, theirs)))
	return rep, backupID, nil
}

// nameLostChanges says in the report of a change what went away although MCPScope had not written it like that.
// changed has the reason for each file, from before the change.
func nameLostChanges(rep *renderer.Report, changed map[string]string) (lost bool) {
	for i := range rep.Actions {
		a := &rep.Actions[i]
		reason := changed[a.Path]
		if reason == "" && !a.Loses() || a.Status != "removed" && a.Status != "updated" {
			continue
		}
		if reason != "" && a.Detail != "" {
			reason = ". Also, " + reason
		}
		a.Detail, lost = a.Detail+reason+". Only the backup has that now", true
	}
	return lost
}
