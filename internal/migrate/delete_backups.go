package migrate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// ErrKeepBackup lets an age-based cleanup leave the named backup in place.
var ErrKeepBackup = errors.New("keep this backup")

// DeleteBackups checks the whole selection before deleting the first backup.
// Even backups of different (or missing) settings share the store lock. Also
// hold the settings locks for the duration, so a restore cannot race a delete.
func DeleteBackups(stateDir string, ids []string, check ...func(id string, only []string) error) ([]string, error) {
	if stateDir == "" {
		stateDir = manifest.DefaultStateDir()
	}
	deleted := []string{}
	err := manifest.WithLock(backupsRoot(stateDir), func() error {
		records := make(map[string]*BackupRecord)
		lockFor := map[string]string{}
		var selected []string
		for _, id := range ids {
			if _, ok := records[id]; ok {
				continue
			}
			selected = append(selected, id)
			if IsLeftover(stateDir, id) {
				records[id] = nil
				continue
			}
			rec, err := readReceipt(stateDir, id)
			if err != nil {
				return err
			}
			if rec.ID != id {
				return fmt.Errorf("the backup in %s calls itself %q", id, rec.ID)
			}
			records[id] = rec
			dir, err := filepath.EvalSymlinks(filepath.Dir(rec.lock()))
			if errors.Is(err, os.ErrNotExist) {
				continue // taking the lock would recreate a missing settings folder
			}
			if err != nil {
				return err
			}
			lockFor[filepath.Join(dir, filepath.Base(rec.lock()))] = id
		}
		return withSettingsLocks(slices.Sorted(maps.Keys(lockFor)), lockFor, func() error {
			var err error
			deleted, err = deleteLocked(stateDir, selected, records, check)
			return err
		})
	})
	return deleted, err
}

// deleteLocked decides the entire batch before doing any work. An I/O error
// during removal still returns the IDs that are already gone.
func deleteLocked(stateDir string, selected []string, records map[string]*BackupRecord, check []func(string, []string) error) ([]string, error) {
	deleted := []string{}
	var only map[string][]string
	if len(check) != 0 {
		var err error
		only, err = OnlyCopies(stateDir)
		if err != nil {
			return deleted, err
		}
	}
	var remove []string
next:
	for _, id := range selected {
		if before := records[id]; before != nil {
			rec, err := readReceipt(stateDir, id)
			if err != nil {
				return deleted, err
			}
			if rec.ID != id || rec.lock() != before.lock() {
				return deleted, errors.New("the backup changed while MCPScope waited. Check it with: mcpscope backups")
			}
			records[id] = rec
		}
		for _, ask := range check {
			if err := ask(id, only[id]); errors.Is(err, ErrKeepBackup) {
				continue next
			} else if err != nil {
				return deleted, fmt.Errorf("cannot delete the backup %s: %w", id, err)
			}
		}
		remove = append(remove, id)
	}
	leftovers, stay := dropLeftovers(stateDir)
	for _, id := range remove {
		if rec := records[id]; rec != nil {
			if err := deleteRecord(stateDir, rec); err != nil {
				return deleted, errors.Join(fmt.Errorf("cannot delete the backup %s: %w", id, err), stay)
			}
		} else if !slices.Contains(leftovers, id) {
			continue
		}
		deleted = append(deleted, id)
	}
	return deleted, stay
}

func withSettingsLocks(paths []string, lockFor map[string]string, fn func() error) error {
	if len(paths) == 0 {
		return fn()
	}
	entered := false
	err := manifest.WithLock(paths[0], func() error {
		entered = true
		return withSettingsLocks(paths[1:], lockFor, fn)
	})
	if !entered {
		return fmt.Errorf("cannot delete the backup %s: %w", lockFor[paths[0]], err)
	}
	return err
}

func deleteRecord(stateDir string, rec *BackupRecord) error {
	bundle := filepath.Join(backupsRoot(stateDir), rec.ID)
	if openNote(filepath.Join(bundle, notesFile)) != nil {
		renderer.RemoveTemps(renderer.Options{StateDir: stateDir})
	}
	if err := rememberMove(stateDir, rec); err != nil {
		return err
	}
	return deleteBundle(bundle)
}

// Two entries of the same name in the same file can belong to different projects, or have different settings.
// Only an identical saved entry can stand in for another copy. Nothing stands in for an unreadable one.
type copyKey struct{ path, entry, digest string }

type loss struct {
	name string
	key  copyKey
}

func serverLoss(path string, e EntryRef) loss {
	what := loss{name: "the server " + e.Name + " in " + renderer.Tilde(path)}
	if folder := e.folder(); folder != "" {
		what.name += " for " + renderer.Tilde(folder)
	}
	what.key = copyKey{path, e.key(), e.SHA256}
	return what
}

func unchecked(path string) loss {
	return loss{name: "the saved entries in " + renderer.Tilde(path) + " (MCPScope cannot check this file now)"}
}

// OnlyCopies says by the ID of a backup what the owner has nowhere else: what MCPScope replaced, and what Git took. When
// two backups have it, the newer one counts. Who deletes old backups does not know that, so it has to stay.
func OnlyCopies(stateDir string) (only map[string][]string, err error) {
	if stateDir == "" {
		stateDir = manifest.DefaultStateDir()
	}
	list, err := ListBackups(stateDir)
	only, seen := map[string][]string{}, map[copyKey]bool{}
	byID := map[string]*BackupRecord{}
	missingKey := map[string]bool{}
	current := renderer.CurrentWrites(stateDir)
	for i := range list {
		rec := &list[i]
		byID[rec.ID] = rec
		bundle := filepath.Join(backupsRoot(stateDir), rec.ID)
		if verifySnapshots(bundle, rec.restoreItems(false)) != nil {
			only[rec.ID] = []string{"saved files that MCPScope cannot check"}
			continue
		}
		losses := rec.savedLosses(bundle, current)
		canReplace := len(losses) > 0 && rec.Finished() && rec.AheadRestoreProblem() == ""
		if canReplace && rec.item("manifest") != nil {
			// The planned settings are separate from the original snapshots.
			if _, _, err := rec.manifests(bundle); err != nil {
				canReplace = false
				only[rec.ID] = append(only[rec.ID], "settings that MCPScope cannot check")
			}
		}
		for _, what := range losses {
			if what.key.digest == "" || !seen[what.key] {
				only[rec.ID] = append(only[rec.ID], what.name)
				if canReplace {
					seen[what.key] = true
				}
			}
		}
		// As in doctor, keep the record that tells the next command what
		// still needs finishing, even if no server entry is missing.
		if rec.canTell() && rec.isOpen(list, rec.ManifestPath) {
			s, err := lookAt(stateDir, rec, list)
			reason := "the record of the unfinished " + rec.words()
			switch {
			case err != nil:
				only[rec.ID] = append(only[rec.ID], reason+" (MCPScope cannot check what is left)")
			case s.vaultPending:
				only[rec.ID] = append(only[rec.ID], reason+" (a key or sign-in is still stored)")
			case len(only[rec.ID]) == 0 && (s.half && s.did || len(s.gone)+len(s.maybe) > 0):
				only[rec.ID] = append(only[rec.ID], reason)
			}
		}
		if rec.needsKey(stateDir) {
			missingKey[rec.ID] = true
			only[rec.ID] = append(only[rec.ID], "the saved key for "+rec.Server)
		}
	}
	// Keep the two sides of an interrupted restore. A completed undo can
	// still precede the last write to the key store.
	for _, undo := range list {
		first := byID[undo.RestoreOf]
		if first == nil || undo.RestoredAt != "" || first.RestoredAt != "" {
			continue
		}
		if !undo.Finished() {
			only[first.ID] = append(only[first.ID], "the original files (the restore did not finish)")
		} else if !missingKey[first.ID] {
			continue
		}
		only[undo.ID] = append(only[undo.ID], "the record of the unfinished restore of "+first.ID)
	}
	return only, err
}

// A removed server can be back in the settings without its key, even if
// somebody has discarded the undo receipt. An intentional removal needs no retry.
func (rec *BackupRecord) needsKey(stateDir string) bool {
	if rec.KeysRel == "" || rec.RestoredAt != "" || rec.Server == "" {
		return false
	}
	current, err := manifest.Load(rec.lock())
	if err != nil {
		return true
	}
	if _, back := current.Servers[rec.Server]; !back {
		return false
	}
	before, _, err := rec.manifests(filepath.Join(backupsRoot(stateDir), rec.ID))
	if err != nil || before == nil || !oauth.HasStore(stateDir) {
		return true
	}
	store, err := oauth.NewStore(stateDir)
	if err != nil {
		return true
	}
	server := before.Servers[rec.Server]
	for _, ref := range vaultedRefs(server) {
		if _, ok := store.GetHeader(ref, server.URL); !ok {
			return true
		}
	}
	return false
}

// onlyCopies checks the saved entries themselves. A receipt can omit what
// was removed, and a restore can skip a file.
func (rec *BackupRecord) onlyCopies(stateDir string) []loss {
	return rec.savedLosses(filepath.Join(backupsRoot(stateDir), rec.ID), renderer.CurrentWrites(stateDir))
}

func (rec *BackupRecord) savedLosses(bundle string, current renderer.SavedWrites) (only []loss) {
	var writes []renderer.SavedWrites
	for _, note := range rec.Items {
		if note.Kind != "receipt" || note.file().EntryType != "file" {
			continue
		}
		text, err := note.content(bundle)
		var files renderer.SavedWrites
		if err != nil || json.Unmarshal(text, &files) != nil || files == nil {
			return []loss{unchecked(note.OriginalPath)}
		}
		writes = append(writes, files)
	}
	for i := range rec.Items {
		item := &rec.Items[i]
		switch item.Kind {
		case "repo_stub", "foreign_plugin", "global_config", lostServers, "legacy":
		default:
			continue
		}
		path := item.OriginalPath
		switch saved := item.target(); saved.EntryType {
		case "absent":
		case "file":
			missing, err := item.missingEntries(bundle, writes, current)
			if err != nil {
				only = append(only, unchecked(path))
			} else {
				only = append(only, missing...)
			}
		case "symlink", "dir":
			now, _, err := describe(path)
			if err != nil {
				only = append(only, unchecked(path))
			} else if !saved.sameAs(now) {
				name := "the folder " + renderer.Tilde(path)
				if saved.EntryType == "symlink" {
					name = "the link " + renderer.Tilde(path) + " to " + renderer.Tilde(saved.SymlinkTarget)
				}
				only = append(only, loss{name: name})
			}
		default:
			only = append(only, unchecked(path))
		}
	}
	return only
}

// A person who edits a server in place has replaced the previous version.
// Keep a missing entry, or one replaced by MCPScope, unless we wrote it ourselves.
func (item *BackedUpItem) missingEntries(bundle string, writes []renderer.SavedWrites, receipts renderer.SavedWrites) ([]loss, error) {
	saved, err := item.content(bundle)
	if err != nil {
		return nil, err
	}
	path := item.OriginalPath
	text, err := readFile(path)
	if err != nil {
		return nil, err
	}
	f := item.config()
	before, err := f.parse(saved)
	if err != nil {
		return nil, err
	}
	current, err := f.parse(text)
	if err != nil {
		return nil, err
	}
	now := current.byKey()
	var missing []loss
	settings := before.doc == nil && before.atRoot && before.around() != "" && before.around() != current.around()
	for _, e := range before.entries() {
		live, present := now[e.key()]
		if len(e.Object) == 0 {
			if before.doc != nil && !live.is(e.EntryRef) && !renderer.GeneratedField(item.Vendor, path, e.Name, e.text, saved) {
				settings = true
			}
			continue
		}
		if present && !item.replacedEntry(receipts, e.EntryRef, live, text) {
			continue
		}
		ours := e.server().AlreadyBrokered
		for _, files := range writes {
			if found, same := files.SavedServer(path, e.folder(), e.Name, e.text, saved, false); found {
				ours = same
				break
			}
		}
		if !ours {
			missing = append(missing, serverLoss(path, e.EntryRef))
		}
	}
	if settings {
		missing = append(missing, loss{name: "the settings or comments in " + renderer.Tilde(path)})
	}
	return missing, nil
}

// A direct command can change on every render. Its current receipt tells
// who wrote it, even when the command differs from the one in the backup.
func (item *BackedUpItem) replacedEntry(receipts renderer.SavedWrites, saved EntryRef, live globalEntry, text []byte) bool {
	path := item.OriginalPath
	known, ours := receipts.SavedServer(path, live.folder(), live.Name, live.text, text, true)
	switch {
	case ours:
		return true
	case live.is(saved):
		return false // the original came back
	case live.server().AlreadyBrokered || slices.ContainsFunc(item.Added, live.is):
		return true
	case !known && item.Kind != lostServers:
		// Without a receipt, keep an entry we replaced. Older versions
		// recorded only the whole file or nothing about the replacement.
		if !item.ByEntry && item.touched() || slices.ContainsFunc(item.Added, func(e EntryRef) bool { return e.key() == live.key() }) {
			return true
		}
	}
	// A hand edit replaces the old version, but Git can also replace an
	// ignored personal file with a shared file containing the same name.
	dir := item.folder()
	return item.Kind != "global_config" && renderer.IsGitTracked(dir, strings.TrimPrefix(path, dir+"/"))
}

// deleteBundle deletes the folder of a backup. The receipt goes first: without it, a backup that
// is deleted only in part is not in the list any more.
func deleteBundle(dir string) error {
	if err := os.Remove(filepath.Join(dir, "receipt.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	err := os.RemoveAll(dir)
	if err == nil {
		return nil
	}
	var inside *fs.PathError // it names one of the files, and a person needs only the folder
	if errors.As(err, &inside) {
		err = inside.Err
	}
	return fmt.Errorf("some files of the backup are still in %s (%w). Delete them by hand", renderer.Tilde(dir), err)
}

// BackupSize returns how many bytes a backup takes. What it cannot read does not count.
func BackupSize(stateDir, id string) (bytes int64) {
	_ = filepath.WalkDir(filepath.Join(backupsRoot(stateDir), id), func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			bytes += info.Size()
		}
		return nil
	})
	return bytes
}

const rolledBack = "nothing was changed, because the change failed and was rolled back: "

// dropRolledBack ends a change that failed and that went back completely. Its backup would say for
// ever that a change did not finish, although there is nothing to restore.
func dropRolledBack(stateDir, id string, cause error) error {
	return errors.Join(fmt.Errorf(rolledBack+"%w", cause),
		deleteBundle(filepath.Join(backupsRoot(stateDir), id)))
}
