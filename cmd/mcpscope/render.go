package main

import (
	"errors"
	"flag"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/term"
)

func setupRender(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	repo := fs.String("repo", "", "rewrite only this `repo`, by name or path")
	dryRun := fs.Bool("dry-run", false, "show what would change, and change nothing")
	check := fs.Bool("check", false, "change nothing, and exit with 1 when a file is out of date")
	noExclude := fs.Bool("no-exclude", false, "do not hide the files from Git in .git/info/exclude")
	asJSON := jsonFlag(fs)
	return func([]string) error {
		var rep *renderer.Report
		var m *manifest.Manifest
		work := func() (err error) {
			if m, err = loadManifest(*path); err != nil {
				return err
			}
			if *repo != "" {
				if *repo, err = findRepo(m, *repo); err != nil {
					rep = &renderer.Report{Actions: []renderer.Action{}} // version 0.3 printed that, without an error
					return err
				}
			}
			rep, err = renderer.Render(m, renderer.Options{DryRun: *dryRun, CheckOnly: *check, RepoFilter: *repo, EnsureExclude: !*noExclude})
			return err
		}
		var err error
		if *dryRun || *check {
			err = work()
		} else { // so that the files never go back to a manifest that is no longer the newest
			err = manifest.WithLock(*path, work)
		}
		if *asJSON && rep != nil { // also next to an error: some files can be written by then
			err = errors.Join(err, printJSON(rep))
		}
		if err != nil {
			return err
		}
		if !*asJSON {
			printRender(term.New(os.Stdout), rep)
			for _, a := range rep.Actions {
				if a.Exposed && !refused(a) { // the error names the others
					say("%s: %s. Repair it with: %s\n", tilde(a.Path), a.Detail, a.Repair)
				}
			}
			for _, slug := range slices.Sorted(maps.Keys(m.Repos)) {
				if why := codexStopped(m, slug); why != "" && (*repo == "" || *repo == slug) {
					say("%s\n", why) // although the files are as they should be
				}
			}
		}
		if err := rep.RefusedError(); err != nil {
			return err
		}
		if *check && rep.Drifted {
			return errors.New("some config files are out of date. Rewrite them with: mcpscope render")
		}
		return nil
	}
}

func refused(a renderer.Action) bool { return strings.HasPrefix(a.Status, "refused") }

var renderWords = map[string]string{
	"updated": "updated", "would_update": "would change", "drift": "out of date", "removed": "removed",
	"skipped_missing": "folder is missing",
}

func printRender(p *term.Printer, rep *renderer.Report) {
	var rows [][]string
	same := 0
	for _, a := range rep.Actions {
		if a.Status == "unchanged" {
			if !a.Exposed { // MCPScope does not need that file
				same++
			}
			continue
		}
		if refused(a) { // the error names it, with the reason
			continue
		}
		rows = append(rows, []string{renderWords[a.Status], a.Repo, agentName(a.Vendor), tilde(a.Path), a.Detail})
	}
	p.Table("", rows)
	switch {
	case len(rep.Actions) == 0:
		p.Printf("No connected repository has config files to write. Connect one with: mcpscope adopt <folder>\n")
	case same > 0:
		p.Printf("%s up to date.\n", count(same, "config file is", "config files are"))
	}
}
