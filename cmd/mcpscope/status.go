package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"slices"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/status"
	"github.com/brandonwie/mcpscope/internal/term"
)

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	mPath := fs.String("manifest", manifest.DefaultManifestPath(), "manifest path")
	repo := fs.String("repo", "", "show only this repository: a slug or a path")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"manifest": true, "repo": true})); err != nil {
		return err
	}
	// Checked before the service is asked, which can take seconds: is anything set up, and
	// does the repo exist?
	m, err := migrate.LoadForStatus(*mPath)
	if errors.Is(err, os.ErrNotExist) {
		return noManifest(*mPath)
	}
	slug := ""
	if *repo != "" && err == nil {
		if slug, err = findRepo(m, *repo); err != nil {
			return err
		}
	}
	// A service that hangs must not hang this command.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	snap, err := status.Collect(ctx, *mPath)
	if err != nil {
		if snap != nil && *asJSON { // the settings are damaged, and the app shows what helps
			if err := printJSON(snap); err != nil {
				return err
			}
		}
		return err
	}
	if slug != "" {
		snap.Repos = slices.DeleteFunc(snap.Repos, func(r status.Repo) bool { return r.Slug != slug })
	}
	if *asJSON {
		return printJSON(snap)
	}
	status.WriteText(term.New(os.Stdout), snap, slug)
	if m != nil {
		sayUnfinished(manifest.DefaultStateDir(), *mPath, foldersOf(m, splitList(slug)...)...)
	}
	return nil
}
