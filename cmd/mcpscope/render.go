package main

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/term"
)

// renderAnswer is what `render --json` prints.
type renderAnswer struct {
	*renderer.Report
	Error string `json:"error,omitempty"` // it stopped there, so the actions are not all of them
}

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
			if err = manifest.WithLock(*path, work); err == nil {
				if slices.ContainsFunc(rep.Actions, func(a renderer.Action) bool { return a.Status == "lost" }) {
					tellServiceAfter(*path, manifest.DefaultStateDir(), "lost")
				} else {
					tellService(*path, manifest.DefaultStateDir())
				}
			}
		}
		if *asJSON && rep != nil { // also next to an error: some files can be written by then
			answer := renderAnswer{Report: rep}
			if err != nil {
				answer.Error = cleanLines(err.Error())
			}
			err = errors.Join(err, printJSON(answer))
		}
		if err != nil {
			return err
		}
		if !*asJSON {
			printRender(term.New(os.Stdout), rep)
			for _, a := range rep.Actions {
				if a.Exposed && !refused(a) { // the error names the others
					say("%s: %s. %s\n", tilde(a.Path), a.Detail, a.Advice())
				}
			}
			folders := foldersOf(m, splitList(*repo)...)
			sayUnfinished(manifest.DefaultStateDir(), *path, folders...)
			slugs := slices.DeleteFunc(slices.Sorted(maps.Keys(m.Repos)), func(slug string) bool { return *repo != "" && *repo != slug })
			sayStopped(m, slugs...) // although the files are as they should be
			for _, lost := range migrate.LostSinceStop("") {
				if *repo == "" || slices.ContainsFunc(folders, func(dir string) bool { return renderer.SameFolder(lost.RepoPath, dir) }) {
					sayNotes([]string{lost.Note + " " + lost.Repair})
				}
			}
			if *repo == "" {
				sayLeftFolders(m)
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

// outdated says what is true when the settings changed and a config file could not follow.
func outdated(err error) error {
	return fmt.Errorf("the settings changed, but not every config file did: %w. Try the rest again with: mcpscope render", err)
}

func refused(a renderer.Action) bool { return strings.HasPrefix(a.Status, "refused") }

var renderWords = map[string]string{
	"updated": "updated", "would_update": "would change", "drift": "out of date", "removed": "removed",
	"skipped_missing": "folder is missing", "kept": "stays", "replaced_link": "link is gone",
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
		if refused(a) || a.IsNews() { // the error names the one with the reason, and a note below has the other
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
	sayNotes(rep.News())
}

// sayLeftFolders names what MCPScope wrote into a folder that the settings do not have any more.
func sayLeftFolders(m *manifest.Manifest) {
	for _, left := range migrate.LeftFolders(m, "") {
		say("  note: %s %s\n", left.Note, left.Repair)
	}
}

func sayNotes(notes []string) {
	for _, note := range notes {
		say("  note: %s\n", note)
	}
}
