package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/reporef"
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
		hint := ""
		if *mPath == manifest.DefaultManifestPath() { // init would not create any other one
			hint = ". Create one with: mcpscope init"
		}
		return fmt.Errorf("there is no manifest at %s%s", status.ShortPath(*mPath), hint)
	}
	slug := ""
	if *repo != "" && err == nil {
		dir, err := os.Getwd()
		if err != nil {
			return err
		}
		if slug, err = reporef.Resolve(m, *repo, dir); err != nil {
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
	return nil
}
