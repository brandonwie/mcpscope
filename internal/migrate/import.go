package migrate

import (
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// OnboardTransaction makes the backup of an import from the global agent configs and then runs it. after are
// the settings that it is going to save, and globals the paths of the global configs. The
// backup holds the settings, the key store and these configs, also those that do not exist yet. check is the
// last look before the first write, and its error leaves no backup behind. write gets the options for each write into
// one of these configs: see WriteGlobalConfigVerified. The caller holds the locks of the manifest and of the key
// store.
func OnboardTransaction(stateDir, manifestPath, vaultPath, planSHA string, after *manifest.Manifest, globals []string, check func() error, write func(opts renderer.Options) error) (string, error) {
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
		for _, path := range globals {
			if err := c.save("global_config", "", path); err != nil {
				return err
			}
		}
		return check()
	}, func(c *change) error { return write(c.options()) })
}
