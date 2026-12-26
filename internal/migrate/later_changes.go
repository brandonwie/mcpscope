package migrate

import (
	"path/filepath"
	"slices"

	"github.com/brandonwie/mcpscope/internal/renderer"
)

// A restore leaves alone what happened after its change. But a later change of the same folder can have taken something
// from the owner, because MCPScope answered for it. When a restore ends that, only the backup of the later one has it.

// laterChanges returns the changes of the folder after this one that nobody took back, the newest first. A restore is none
// of them: it gives the owner something back, and its report has named the rest.
func (r *restoration) laterChanges() (list []*restoration) {
	settings := r.rec.item("manifest")
	if r.rec.RepoPath == "" || settings == nil {
		return nil
	}
	// The undo of this restore puts the stopped ones behind it. `mcpscope backups` says when nobody can read the list.
	all, _ := ListBackups(r.state)
	all = slices.DeleteFunc(all, func(b BackupRecord) bool { return b.ID == r.rep.UndoBackupID })
	for i := range all {
		rec, about := &all[i], all[i].item("manifest")
		if rec.CreatedAt <= r.rec.CreatedAt || rec.RestoredAt != "" || rec.RestoreOf != "" || about == nil || about.OriginalPath != settings.OriginalPath ||
			rec.RepoPath == "" || !renderer.SameFolder(rec.RepoPath, r.rec.RepoPath) || rec.Later(all) != nil {
			continue
		}
		if later, err := newRestoration(r.state, rec.ID); err == nil {
			list = append(list, later)
		}
	}
	return list
}

// nameLater names what the later changes took from the owner, where this restore ended the work of MCPScope for it.
func (r *restoration) nameLater() {
	folder, ended := realPath(r.rec.RepoPath), map[string][]string{} // the servers that this restore took out of a file, by agent
	for i := range r.undo.Items {
		if item := &r.undo.Items[i]; item.touched() {
			ended[item.Vendor] = append(ended[item.Vendor], namesIn(item.Removed)...)
		}
	}
	for _, later := range r.laterChanges() {
		for i := range later.rec.Items {
			if item := &later.rec.Items[i]; slices.Contains(r.rep.RemovedPaths, item.OriginalPath) {
				item.AfterSHA256 = "absent" // the owner did not delete this file
			}
		}
		if !later.rec.Finished() {
			s := &stopped{restoration: later}
			if err := s.look(folder); err != nil {
				r.skip("%sand MCPScope cannot tell what it took: %v. After an undo of this change, `mcpscope restore %s` takes it back.", stoppedNote, err, later.rec.ID)
				continue
			}
			r.rep.Skipped = append(r.rep.Skipped, goneNotes([]*stopped{s})...)
			continue
		}
		var gone []string
		for i := range later.rec.Items {
			item := &later.rec.Items[i]
			dir := folder
			if item.Kind != "global_config" {
				dir = item.folder()
			}
			names, changed := ended[item.Vendor]
			if r.writer(dir, item.Vendor) != "" { // it goes on with the others
				item.Removed = slices.DeleteFunc(item.Removed, func(e EntryRef) bool { return !slices.Contains(names, e.Name) })
				changed = len(item.Removed) > 0
			}
			if !changed {
				continue
			}
			took, _, _ := later.lost(item)
			gone = append(gone, took.names()...)
			r.nameOlder(later, item)
		}
		if len(gone) > 0 {
			r.skip("A later change took this from you, and it did not come back: %s. Bring it back with: mcpscope restore %s", inWords(gone), later.rec.ID)
		}
	}
}

// nameOlder names the servers that are back as they were before this change, although the owner had other ones under their
// names since then, and a later change took those.
func (r *restoration) nameOlder(later *restoration, item *BackedUpItem) {
	f, saved, now, err := item.around(later.bundle)
	undo := r.undo.at(item.OriginalPath)
	if err != nil || undo == nil {
		return
	}
	newer, _, _ := f.compare(saved, now)
	for _, e := range newer {
		in := func(refs []EntryRef) bool {
			return slices.ContainsFunc(refs, func(ref EntryRef) bool { return ref.key() == e.key() })
		}
		if in(item.Removed) && in(undo.Added) && !e.server().AlreadyBrokered {
			r.skip("%s in %s is as it was before this change. You had another one since then, and a later change took it. The backup has a copy in %s.",
				e.Name, renderer.Tilde(f.path), renderer.Tilde(filepath.Join(later.bundle, item.file().SnapshotRel)))
		}
	}
}
