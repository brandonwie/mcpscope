package migrate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// The settings of version 0.2 stay in their old place after the move. The backup of the move proves that
// they moved, and somebody can delete it. Then this file keeps the proof.
func movedPath(stateDir string) string { return filepath.Join(stateDir, "state", "moved.json") }

// oldSettings returns the settings of version 0.2 in the backup of their move, or nil.
func (rec *BackupRecord) oldSettings() *BackedUpItem {
	for i := range rec.Items {
		if item := &rec.Items[i]; item.Kind == "source" && item.OriginalPath == manifest.LegacyManifestPath() {
			return item
		}
	}
	return nil
}

// rememberMove keeps the proof of a move, before its backup goes. Old settings that changed since then are
// no longer the ones that moved.
func rememberMove(stateDir string, rec *BackupRecord) error {
	item := rec.oldSettings()
	if item == nil {
		return nil
	}
	if now, _, err := describe(item.OriginalPath); err != nil || !item.sameAs(now) {
		return nil
	}
	raw, err := json.Marshal(item)
	if err != nil {
		return err
	}
	return writePrivateFile(movedPath(stateDir), raw, 0o600)
}

// OldSettingsMoved reports whether the settings of version 0.2, as they are now, moved to the current place.
func OldSettingsMoved(stateDir string) bool {
	now, _, err := describe(manifest.LegacyManifestPath())
	if err != nil {
		return false
	}
	var moved BackedUpItem
	if raw, err := os.ReadFile(movedPath(stateDir)); err == nil && json.Unmarshal(raw, &moved) == nil && moved.sameAs(now) {
		return true
	}
	backups, _ := ListBackups(stateDir)
	return slices.ContainsFunc(backups, func(rec BackupRecord) bool {
		item := rec.oldSettings()
		return item != nil && item.sameAs(now)
	})
}
