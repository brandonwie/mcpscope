package migrate

import (
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// SaveRepo makes a backup and saves the settings m, in which the repository slug is new or changed. Then
// write brings the config files of these agents up to date, with the options of this change; without agents only the
// settings change. An error puts everything back, as in Adopt. The caller holds the lock of the settings. notes name the
// servers that an earlier connect had replaced for an agent that leaves.
func SaveRepo(stateDir, path string, m *manifest.Manifest, slug string, agents []string, write func(opts renderer.Options) error) (backupID string, notes []string, err error) {
	theirs := inFolders(renderer.Folders(m, slug), slices.DeleteFunc(slices.Clone(agents), func(agent string) bool { return slices.Contains(m.Repos[slug].Vendors, agent) }))
	var back []replaced
	rec := BackupRecord{Kind: "connect", RepoSlug: slug, RepoPath: repoFolder(m.Repos[slug]), ManifestPath: path}
	backupID, err = withBackup(stateDir, rec, func(c *change) error {
		if err := c.save("manifest", "", path); err != nil {
			return err
		}
		if len(agents) > 0 {
			if err := c.savePlaces(m, slug, agents, renderer.Options{StateDir: stateDir}); err != nil {
				return err
			}
		}
		return c.plan(m)
	}, func(c *change) error {
		// The settings come first, because an entry in a config file that MCPScope does not know is dead.
		if err := manifest.Save(path, m); err != nil || len(agents) == 0 {
			return err
		}
		if err := write(c.options()); err != nil {
			return err
		}
		var err error
		back, err = c.giveBack(theirs)
		return err
	})
	if err != nil || len(agents) == 0 {
		return backupID, nil, err
	}
	return backupID, append(backNotes(back), awayNotes(m, replacedServers(stateDir, theirs))...), nil
}

// ServersOf returns the servers of MCPScope that the config files of a folder have, although it is not
// connected: somebody moved it, copied it, or disconnected it and left its files alone. Adopt keeps them.
func ServersOf(manifestPath, folder string) ([]string, error) {
	c := &connection{AdoptOptions: AdoptOptions{ManifestPath: manifestPath, RepoPath: folder}, rep: &AdoptReport{}}
	if err := c.review(); err != nil {
		return nil, err
	}
	return sortedKeys(c.startServers()), nil
}
