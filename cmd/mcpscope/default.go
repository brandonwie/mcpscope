package main

import (
	"errors"
	"flag"
	"maps"
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

func setupDefault(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		enabled, err := parseSwitch(args[1])
		if err != nil {
			return err
		}
		s := serverSwitch{manifestPath: *path, server: args[0], enabled: enabled}
		res, err := s.applyDefault()
		if *asJSON && res != nil {
			return errors.Join(err, printJSON(res))
		}
		if err != nil {
			return err
		}
		state := "off"
		if enabled {
			state = "on"
		}
		say("%s is %s by default on this computer. Repository choices stay in effect.\n", s.server, state)
		if res.Problem != "" {
			warn("%s\n", res.Problem)
		} else if enabled {
			if why := blocker(*path, s.server, res.Exposure); why != "" {
				say("%s\n", why)
			}
		}
		if res.Outdated != "" {
			warn("%s\n", res.Outdated)
		}
		sayNotes(res.Render.News())
		return nil
	}
}

// A default is one change. Check every affected repository before committing
// any of them, then try all the writes even if one file has changed meanwhile.
func (s serverSwitch) applyDefault() (*switchResult, error) {
	res := &switchResult{
		Server: s.server, Enabled: s.enabled, Exposure: "native", Applies: "new_sessions",
		Render: &renderer.Report{Actions: []renderer.Action{}},
	}
	var after *manifest.Manifest
	var late error
	err := manifest.WithLock(s.manifestPath, func() error {
		before, err := loadServer(s.manifestPath, s.server)
		if err != nil {
			return err
		}
		srv := before.Servers[s.server]
		if !srv.SupportsDefault() {
			return usagef("each agent connects to %s by itself. Set the default in the agent settings", s.server)
		}
		if after, err = loadManifest(s.manifestPath); err != nil {
			return err
		}
		srv.DefaultEnabled = s.enabled
		after.Servers[s.server] = srv
		after.ApplyServerDefault(s.server)

		var changed []string
		for _, slug := range slices.Sorted(maps.Keys(before.Repos)) {
			repo := before.Repos[slug]
			was, had := repo.Servers[s.server]
			if had && !was.Inherited {
				continue
			}
			now, listed := after.Repos[slug].Servers[s.server]
			if had == listed && was == now {
				continue
			}
			sw := s
			sw.repo = slug
			if rep, err := sw.stopsCodex(before, after); err != nil {
				res.Render = rep
				return err
			}
			pre, err := renderer.RenderChange(before, after, slug, renderer.Options{DryRun: true})
			if err != nil {
				return err
			}
			// ApplyServerDefault skips missing folders. A folder can also
			// disappear between that check and the dry run.
			if !had && slices.ContainsFunc(pre.Actions, func(a renderer.Action) bool {
				return a.Status == "skipped_missing" && a.Vendor == "all"
			}) {
				delete(after.Repos[slug].Servers, s.server)
				continue
			}
			if pre.Refused && (s.enabled || startedByAgent(srv)) {
				res.Render = pre
				return pre.RefusedError()
			}
			if len(pre.Actions) > 0 {
				changed = append(changed, slug)
			}
		}
		if err := manifest.Save(s.manifestPath, after); err != nil {
			return err
		}
		for _, slug := range changed {
			rep, err := renderer.RenderChange(before, after, slug, renderer.Options{EnsureExclude: true})
			late = errors.Join(late, err)
			if rep != nil {
				res.Render.Actions = append(res.Render.Actions, rep.Actions...)
				res.Render.Refused = res.Render.Refused || rep.Refused
				res.Render.Drifted = res.Render.Drifted || rep.Drifted
			}
		}
		return nil
	})
	if err != nil {
		if res.Render.Refused {
			return res, err
		}
		return nil, err
	}
	if _, err := s.tell(after, res.Exposure); err != nil && (needsService(after.Servers[s.server], res.Exposure) || !notRunning(err)) {
		res.Problem = serviceError(err).Error()
	}
	if failed := errors.Join(late, res.Render.RefusedError()); failed != nil {
		res.Outdated = outdated(failed).Error()
		if late != nil || s.enabled || startedByAgent(after.Servers[s.server]) {
			return res, errors.New(res.Outdated)
		}
	}
	return res, nil
}
