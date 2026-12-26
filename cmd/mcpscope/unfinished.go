package main

import (
	"fmt"
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// sayUnfinished names what a change left that somebody stopped in the middle. It comes below what a command says about
// some folders, because nobody else tells their owner. "" stands for the global settings of the agents, and no folder at
// all for everything.
func sayUnfinished(stateDir, path string, folders ...string) {
	for _, u := range migrate.UnfinishedChanges(stateDir, path) {
		if len(folders) == 0 || slices.ContainsFunc(folders, func(dir string) bool { return renderer.SameFolder(dir, u.RepoPath) }) {
			say("  note: %s %s\n", u.Note, u.Repair)
		}
	}
}

// foldersOf returns the folders of some repositories.
func foldersOf(m *manifest.Manifest, slugs ...string) (folders []string) {
	for _, slug := range slugs {
		if dir, err := manifest.ExpandHome(m.Repos[slug].Path); err == nil {
			folders = append(folders, dir)
		}
	}
	return folders
}

// leftBehind is about a repository that is not connected. A change that was stopped can have left something of MCPScope
// there, and then the error names the way out of that. Else it is nil.
func leftBehind(path, ref string) error {
	dir, _ := repoFolder(ref)
	for _, u := range migrate.UnfinishedChanges(manifest.DefaultStateDir(), path) {
		if u.Out != "" && (u.RepoSlug == ref || renderer.SameFolder(u.RepoPath, dir)) {
			return fmt.Errorf("%s is not connected. %s Take MCPScope out of it with: %s", ref, u.Note, u.Out)
		}
	}
	return nil
}
