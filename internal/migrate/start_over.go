package migrate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// startOver stands where other backups have the name of a repository: a start over replaces the
// settings of all of them. The backup of its restore has it too, so that Undo knows both.
const startOver = "start-over"

// StartOver replaces the whole settings of MCPScope with new ones, after a backup of the old ones.
// The config files, the keys and the sign-ins stay as they are. The caller holds the lock of the
// settings.
func StartOver(stateDir, path string, m *manifest.Manifest) (backupID string, err error) {
	return withBackup(stateDir, BackupRecord{Kind: "start_over", RepoSlug: startOver, ManifestPath: path},
		func(c *change) error { return c.save("manifest", "", path) },
		func() error { return manifest.Save(path, m) })
}

// Undo takes back the change behind a backup, whatever it was. RestoreBackup does that for changes of
// repositories and servers. After a start over it would bring back only the servers, so here all of the
// old settings come back, and work with the new ones stays beside them. undoTrust takes back what
// TrustCodex did.
func Undo(stateDir, backupID string) (*RestoreReport, error) {
	if stateDir == "" {
		stateDir = manifest.DefaultStateDir()
	}
	rec, err := readReceipt(stateDir, backupID)
	if err != nil {
		return nil, err
	}
	item, trust := rec.item("manifest"), rec.item("codex_trust")
	if trust == nil && (rec.RepoSlug != startOver || rec.RepoPath != "" || item == nil) {
		return RestoreBackup(stateDir, backupID)
	}
	r := &restoration{
		rec: rec, state: stateDir, bundle: filepath.Join(backupsRoot(stateDir), backupID),
		rep:  &RestoreReport{BackupID: backupID, RestoredItems: []string{}, RemovedPaths: []string{}, Skipped: []string{}},
		gone: map[string]manifest.ServerConfig{}, back: map[string]manifest.ServerConfig{},
	}
	undo := func() error { return r.undoStartOver(item) }
	if trust != nil {
		undo = func() error { return r.undoTrust(trust) }
	}
	if err := manifest.WithLock(rec.ManifestPath, undo); err != nil {
		return nil, err
	}
	return r.rep, nil
}

func (r *restoration) undoStartOver(item *BackedUpItem) error {
	if err := verifySnapshots(r.bundle, r.rec.Items); err != nil {
		return err
	}
	if err := r.readAround(item); err != nil {
		return err
	}
	now, text, err := describe(realPath(item.OriginalPath)) // a link of the user to the settings stays
	if err != nil {
		return err
	}
	write := func() error { return item.putTextBack(r.bundle, now, text) } // word for word
	if item.AfterRel != filepath.Join("objects", now.SHA256) {             // somebody worked with the new settings
		if err := r.mergeSettings(); err != nil {
			return err
		}
		write = func() error { return manifest.Save(item.OriginalPath, r.next) }
		if now.EntryType == "file" && sameManifest(r.next, r.now) {
			write = func() error { return nil }
		}
	}
	undo := BackupRecord{Kind: "restore", RestoreOf: r.rec.ID, RepoSlug: startOver, ManifestPath: r.rec.ManifestPath}
	r.rep.UndoBackupID, err = withBackup(r.state, undo, func(c *change) error {
		return c.save("manifest", "", item.OriginalPath)
	}, func() error { return errors.Join(write(), r.markRestored()) })
	if err != nil {
		return fmt.Errorf("the restore failed: %w", err)
	}
	if after, _, err := describe(realPath(item.OriginalPath)); err == nil && !after.sameAs(now) {
		r.rep.RestoredItems = append(r.rep.RestoredItems, item.OriginalPath)
		r.noteOldFiles(item.OriginalPath)
	}
	return nil
}

// noteOldFiles names the repositories that are back while their config files are not: somebody can have
// disconnected one with --clean in the meantime.
func (r *restoration) noteOldFiles(path string) {
	m, err := manifest.Load(path)
	if err != nil {
		return
	}
	for _, slug := range sortedKeys(m.Repos) {
		if _, stayed := r.now.Repos[slug]; stayed {
			continue
		}
		plan, err := renderer.Render(m, renderer.Options{RepoFilter: slug, DryRun: true, StateDir: r.state})
		if err != nil || plan.Refused || slices.ContainsFunc(plan.Actions, func(a renderer.Action) bool { return a.Status == "would_update" }) {
			r.skip("%s has no up-to-date config files. Write them with: mcpscope render --repo %s", slug, slug)
		}
	}
}

// readAround reads the settings before and after the start over, and those of today.
func (r *restoration) readAround(item *BackedUpItem) (err error) {
	if r.before, r.after, err = r.rec.manifests(r.bundle); err != nil {
		return err
	}
	if r.after == nil { // it was stopped in the middle, so all of today can be later work
		r.after = emptyManifest(r.before.Broker)
	}
	r.now, err = manifest.Load(item.OriginalPath)
	if errors.Is(err, os.ErrNotExist) {
		r.now, err = cloneManifest(r.after), nil
	}
	if err != nil {
		return fmt.Errorf("nothing was restored, because MCPScope cannot read its settings now. `mcpscope doctor` says how to repair them: %w", err)
	}
	return nil
}

// mergeSettings puts the old settings back into those of today. What came with the start over and
// is still as it came goes away, unless a repository uses it.
func (r *restoration) mergeSettings() error {
	r.next = cloneManifest(r.now)
	if sameJSON(r.now.Broker, r.after.Broker) {
		r.next.Broker = r.before.Broker
	}
	if sameJSON(r.now.Cache, r.after.Cache) {
		r.next.Cache = r.before.Cache
	}
	for slug, came := range r.after.Repos {
		if sameJSON(r.now.Repos[slug], came) {
			delete(r.next.Repos, slug)
		}
	}
	for _, name := range sortedKeys(r.before.Servers) {
		old, came := r.before.Servers[name], r.after.Servers[name]
		if today, there := r.now.Servers[name]; !there || sameJSON(today, old) {
			continue
		} else if sameJSON(today, came) {
			r.next.Servers[name] = old
		} else {
			r.skip("The server %s stays as it is, because its settings changed since then.", name)
		}
	}
	for _, slug := range sortedKeys(r.before.Repos) {
		r.repoBack(slug, r.before.Repos[slug])
	}
	r.serversBack()
	if err := r.next.Validate(); err != nil {
		return fmt.Errorf("nothing was restored, because the old settings do not fit to those of today: %w", err)
	}
	return nil
}

// repoBack gives a repository its old entry again. The start over did not touch its config files, so it
// needs its old name too: they have it in the addresses of the servers. noteOldFiles looks whether they
// are still there.
func (r *restoration) repoBack(slug string, entry manifest.RepoConfig) {
	folder := renderer.Tilde(repoFolder(entry))
	if today := connectedAt(r.next, repoFolder(entry)); today != "" {
		if !sameJSON(r.next.Repos[today], entry) {
			r.skip("%s is connected again already, so it keeps the servers of today.", folder)
		}
		return
	}
	if other, taken := r.next.Repos[slug]; taken {
		r.skip("%s did not come back, because the name %s belongs to %s now. Connect it again with: mcpscope adopt %s", folder, slug, renderer.Tilde(repoFolder(other)), renderer.ShellPath(repoFolder(entry)))
		return
	}
	r.connect(slug, entry)
}
