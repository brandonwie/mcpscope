package migrate

// OnboardTransaction makes the backup of an import from the global agent configs and then runs
// it. The backup holds the settings, the key store and the given global configs, also those that
// do not exist yet. check is the last look before the first write, and its error leaves no backup
// behind. The caller holds the locks of the manifest and of the key store.
func OnboardTransaction(stateDir, manifestPath, vaultPath, planSHA string, globals []string, check, write func() error) (string, error) {
	return withBackup(stateDir, BackupRecord{Kind: "import", ManifestPath: manifestPath, PlanSHA256: planSHA}, func(c *change) error {
		if err := c.save("manifest", "", manifestPath); err != nil {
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
	}, write)
}
