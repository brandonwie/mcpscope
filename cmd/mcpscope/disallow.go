package main

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// disallowTimeout is long, because the process of the server runs until the service has the change. It
// is a variable for the test.
var disallowTimeout = 15 * time.Second

// disallowReport is what `disallow --json` prints.
type disallowReport struct {
	Server       string             `json:"server"`
	Allowed      bool               `json:"allowed"`
	ChangedRepos []string           `json:"changed_repos"` // where it was live and is for new sessions now
	Left         []migrate.FileNote `json:"left"`          // config files that MCPScope could not give the server
	Notes        []string           `json:"notes"`         // what else it found out about the config files
	// The settings have the change in any case. These two say what does not have it yet, and the command ends with an error.
	StillRuns string `json:"still_runs,omitempty"` // why the command can still run: the service did not take the change
	Outdated  string `json:"outdated,omitempty"`   // why a config file is still as before

	had      bool  // the service had the permission
	outdated error // what Outdated says
}

func setupDisallow(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		m, err := loadServer(*path, args[0])
		if err != nil {
			return err
		}
		if m.Servers[args[0]].Transport != "stdio" {
			return fmt.Errorf("%s is a remote server, so the service runs no command for it", args[0])
		}
		r := &disallowReport{Server: args[0], ChangedRepos: []string{}, Left: []migrate.FileNote{}, Notes: []string{}}
		if err := r.change(*path); err != nil {
			return err
		}
		// Also without a change: the service can have missed the one before.
		late := reloadService(m.Broker, manifest.DefaultStateDir(), disallowTimeout)
		if late != nil {
			late = fmt.Errorf("the command of %s can still run, because %w", args[0], late)
			r.StillRuns = late.Error()
		}
		if *asJSON {
			if err := printJSON(r); err != nil {
				return err
			}
		} else {
			r.print()
			if len(r.ChangedRepos) > 0 {
				sayUnfinished(manifest.DefaultStateDir(), *path, foldersOf(m, r.ChangedRepos...)...)
			}
		}
		return errors.Join(late, r.outdated)
	}
}

// change takes the permission back. It saves the settings first, so that no config file can keep the
// service from ending the command.
func (r *disallowReport) change(path string) error {
	return manifest.WithLock(path, func() error {
		before, err := loadServer(path, r.Server)
		if err != nil {
			return err
		}
		after, err := loadServer(path, r.Server)
		if err != nil {
			return err
		}
		srv := after.Servers[r.Server]
		if r.had = srv.AllowDaemonStdio; !r.had {
			var failed error
			for _, slug := range slices.Sorted(maps.Keys(after.Repos)) {
				repo := after.Repos[slug]
				toggle, listed := repo.Servers[r.Server]
				if !listed || len(repo.Vendors) == 0 {
					continue
				}
				check, err := renderer.Render(after, renderer.Options{RepoFilter: slug, CheckOnly: true})
				if err != nil || !check.Drifted {
					continue
				}
				r.had = true
				if toggle.Enabled {
					r.ChangedRepos = append(r.ChangedRepos, slug)
				}
				rep, err := renderer.Render(after, renderer.Options{RepoFilter: slug, EnsureExclude: true})
				if err != nil {
					failed = errors.Join(failed, err)
					continue
				}
				r.Notes = append(r.Notes, rep.News()...)
				for _, a := range rep.Actions {
					if refused(a) {
						r.Left = append(r.Left, migrate.FileNote{Agent: a.Vendor, Path: a.Path, Reason: a.Detail, Repair: a.Repair})
					}
				}
			}
			if failed != nil {
				r.outdated = outdated(failed)
				r.Outdated = r.outdated.Error()
			}
			return nil
		}
		managed := srv.UsesDaemonStdio()
		if srv.AllowDaemonStdio = false; managed {
			srv.StdioMode = "" // from now on each agent starts it, and MCPScope still stands in front
		}
		after.Servers[r.Server] = srv
		var touched []string
		for _, slug := range slices.Sorted(maps.Keys(after.Repos)) {
			repo := after.Repos[slug]
			toggle, listed := repo.Servers[r.Server]
			live := toggle.EffectiveExposure() == "gateway"
			if !listed || !live && !managed {
				continue
			}
			if toggle.Exposure = ""; toggle.Enabled && len(repo.Vendors) > 0 {
				r.ChangedRepos = append(r.ChangedRepos, slug)
			}
			repo.Servers[r.Server] = toggle
			touched = append(touched, slug)
		}
		if err := manifest.Save(path, after); err != nil {
			return err
		}
		var failed error
		for _, slug := range touched {
			rep, err := renderer.RenderChange(before, after, slug, renderer.Options{EnsureExclude: true})
			if err != nil {
				failed = errors.Join(failed, err)
				continue
			}
			r.Notes = append(r.Notes, rep.News()...)
			for _, a := range rep.Actions {
				if refused(a) {
					r.Left = append(r.Left, migrate.FileNote{Agent: a.Vendor, Path: a.Path, Reason: a.Detail, Repair: a.Repair})
				}
			}
		}
		if failed != nil {
			r.outdated = outdated(failed)
			r.Outdated = r.outdated.Error()
		}
		return nil
	})
}

func (r *disallowReport) print() {
	if !r.had {
		say("The service had no permission to run the command of %s, so nothing changed.\n", r.Server)
		return
	}
	say("The service may not run the command of %s any more.\n", r.Server)
	if len(r.ChangedRepos) > 0 {
		say("  It was live in %s. The agents start it themselves there now, in new sessions.\n", inWords(r.ChangedRepos))
	}
	for _, file := range r.Left {
		say("  %s is out of date, so %s does not get it there: %s.", tilde(file.Path), agentName(file.Agent), file.Reason)
		if file.Repair != "" {
			say(" Repair it with: %s", file.Repair)
		}
		say("\n")
	}
	sayNotes(r.Notes)
}
