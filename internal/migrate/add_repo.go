package migrate

import (
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// SaveRepo makes a backup and saves the settings m, in which the repository slug is new or changed. Then
// write brings the config files of these agents up to date, with the options of this change; without agents only the
// settings change. An error puts everything back, as in Adopt. The caller holds the lock of the settings.
func SaveRepo(stateDir, path string, m *manifest.Manifest, slug string, agents []string, write func(opts renderer.Options) error) (backupID string, err error) {
	rec := BackupRecord{Kind: "connect", RepoSlug: slug, RepoPath: repoFolder(m.Repos[slug]), ManifestPath: path}
	return withBackup(stateDir, rec, func(c *change) error {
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
		return write(c.options())
	})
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
