package migrate

import (
	"fmt"
	"path/filepath"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// Untraced names the servers that a restore left in MCPScope because nobody knows where they came from. A
// backup of version 0.3 does not say which servers its change added, and guess traces them by the config
// files of the agents. An entry that somebody deleted there since then leaves no trace.
func Untraced(stateDir, backupID string) (notes []string) {
	rec, err := readReceipt(stateDir, backupID)
	if err != nil || rec.Kind == "move" || rec.RepoSlug == startOver {
		return nil
	}
	item := rec.item("manifest")
	if item == nil || item.AfterRel != "" { // that one says what the change did
		return nil
	}
	r := &restoration{rec: rec, state: stateDir, bundle: filepath.Join(backupsRoot(stateDir), backupID)}
	if r.before, _, err = rec.manifests(r.bundle); err != nil {
		return nil
	}
	if r.now, err = manifest.Load(item.OriginalPath); err != nil {
		return nil
	}
	later, err := r.laterSettings()
	if err != nil {
		return nil
	}
	seen, change := r.origins(), "this import"
	ofRepo := map[string]manifest.ServerToggle{}
	if rec.RepoPath != "" {
		change, ofRepo = "this change", later.Repos[connectedAt(later, realPath(rec.RepoPath))].Servers
	}
	for _, name := range sortedKeys(r.now.Servers) {
		srv, then := later.Servers[name]
		_, before := r.before.Servers[name]
		_, listed := ofRepo[name]
		if then && !before && (listed || rec.RepoPath == "") && !seen.has(name, srv) {
			notes = append(notes, fmt.Sprintf("%s stays, because MCPScope cannot tell whether %s added it. Remove it with: mcpscope remove %s", name, change, name))
		}
	}
	return notes
}
