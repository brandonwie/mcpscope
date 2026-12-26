package migrate

import "github.com/brandonwie/mcpscope/internal/manifest"

// OnboardTransaction makes the backup of an import from the global agent configs and then runs it. after are
// the settings that it is going to save, and globals the new texts of the global configs, by path. The
// backup holds the settings, the key store and these configs, also those that do not exist yet. check is the
// last look before the first write, and its error leaves no backup behind. The caller holds the locks of the
// manifest and of the key store.
func OnboardTransaction(stateDir, manifestPath, vaultPath, planSHA string, after *manifest.Manifest, globals map[string][]byte, check, write func() error) (string, error) {
	return withBackup(stateDir, BackupRecord{Kind: "import", ManifestPath: manifestPath, PlanSHA256: planSHA}, func(c *change) error {
		if err := c.save("manifest", "", manifestPath); err != nil {
			return err
		}
		if err := c.plan(after); err != nil {
			return err
		}
		if err := c.save("vault", "", vaultPath); err != nil {
			return err
		}
		for _, path := range sortedKeys(globals) {
			if err := c.save("global_config", "", path); err != nil {
				return err
			}
			item := c.at(path)
			saved, err := item.content(c.bundle)
			if err != nil {
				return err
			}
			item.note(item.config(), saved, globals[path])
		}
		return check()
	}, write)
}
