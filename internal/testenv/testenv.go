// Package testenv keeps a developer's Git settings out of tests. Import it for its
// side effect from each test package that runs git.
package testenv

import "os"

// Commit signing in the global config would otherwise fail every fixture commit on
// a computer that has no signing key.
func init() {
	if err := os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull); err != nil {
		panic(err)
	}
}
