package migrate

import (
	"fmt"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// stopped is a change of a folder that somebody stopped in the middle. Nobody saw its report, so nobody knows
// what it replaced, and the next change begins with what it left.
type stopped struct {
	*restoration
	did  bool     // it came to something
	as   bool     // everything is still as MCPScope left it
	gone []string // what the owner had before it and has no more
}

const stoppedNote = "The last change of this folder was stopped in the middle, "

// stoppedChanges returns the changes of a folder that did not finish, the newest first, and none from before the
// last one that did. The caller works with these settings, and holds their lock unless it only looks.
func stoppedChanges(stateDir, manifestPath, folder string) (list []*stopped, err error) {
	all, err := ListBackups(stateDir)
	if err != nil {
		return nil, err
	}
	for i := range all {
		rec := &all[i]
		if rec.Finished() || rec.RestoredAt != "" || rec.RepoPath == "" || !renderer.SameFolder(rec.RepoPath, folder) ||
			rec.item("manifest") == nil || realPath(rec.ManifestPath) != realPath(manifestPath) || rec.Later(all) != nil {
			continue
		}
		s := &stopped{}
		if s.restoration, err = newRestoration(stateDir, rec.ID); err == nil {
			err = s.look(folder)
		}
		if err != nil {
			return nil, wayOn(rec.ID, err)
		}
		if s.did {
			list = append(list, s)
		}
	}
	return list, nil
}

// wayOn says how to go on when MCPScope cannot take back a change that was stopped.
func wayOn(id string, err error) error {
	return fmt.Errorf("%sand MCPScope cannot take it back: %w. To go on without that, delete its backup: mcpscope backups delete %s", stoppedNote, err, id)
}

// look compares the folder with the backup of the change.
func (s *stopped) look(folder string) error {
	if err := s.planSettings(); err != nil {
		return err
	}
	entry := func(m *manifest.Manifest) manifest.RepoConfig { return m.Repos[connectedAt(m, folder)] }
	s.did = !sameJSON(entry(s.now), entry(s.before))
	s.as = s.rec.item("manifest").AfterRel != "" && (!s.did || sameJSON(entry(s.now), entry(s.after)))
	var left, others []string // files and folders that are as the change left them, and those that are not
	for i := range s.rec.Items {
		item := &s.rec.Items[i]
		if item.Kind == "repo_stub" || item.Kind == "legacy" {
			now, _, err := describe(item.OriginalPath)
			if err == nil && item.sameAs(now) {
				continue
			}
			if s.did = true; now.EntryType == "absent" || s.isAsLeft(item, now) {
				left = append(left, item.OriginalPath)
			} else {
				others = append(others, item.OriginalPath)
			}
		} else if item.Kind != "global_config" { // a restore takes single servers out of these, and puts them in
			continue
		}
		gone, err := s.lost(item)
		if err != nil {
			return err
		}
		s.gone = append(s.gone, gone...)
	}
	s.did = s.did || len(s.gone) > 0
	s.as = s.as && !slices.ContainsFunc(others, func(path string) bool { return !within(left, path) }) // such as one behind a link
	return nil
}

// known returns the digests of what a file had from somebody else when the change came to it. Where no file was, or
// one behind a linked folder, MCPScope begins with an empty text.
func (r *restoration) known(file string) (sums []string) {
	text := digest(nil)
	for i := range r.rec.Items {
		switch item := &r.rec.Items[i]; {
		case item.Kind == "receipt": // MCPScope itself can have written the text in the backup
			receipts, _ := item.content(r.bundle) // what nobody can read knows none
			sums = append(sums, renderer.FromIn(receipts, file))
		case item.OriginalPath == file && item.Referent != nil:
			text = item.Referent.SHA256
		case item.OriginalPath == file && item.EntryType == "file":
			text = item.SHA256
		}
	}
	return append(sums, text)
}

// lost names what is gone at one place since the change.
func (s *stopped) lost(item *BackedUpItem) (names []string, err error) {
	path := renderer.Tilde(item.OriginalPath)
	now, _, err := describe(item.OriginalPath)
	switch {
	case err != nil || item.EntryType == "absent":
		return nil, err
	case item.Kind != "global_config" && item.EntryType == "symlink":
		if now.EntryType != "symlink" {
			names = []string{"the link " + path + " to " + renderer.Tilde(item.SymlinkTarget)}
		}
		return names, nil
	case item.EntryType == "dir":
		if now.EntryType == "absent" {
			names = []string{"the folder " + path}
		}
		return names, nil
	}
	saved, err := item.content(s.bundle)
	if err != nil {
		return nil, err
	}
	var text []byte
	if now.EntryType != "dir" {
		if text, err = readFile(item.OriginalPath); err != nil {
			return nil, err
		}
	}
	own, err := s.own(item.OriginalPath)
	if err != nil {
		return nil, err
	}
	removed, added, _ := configFile{path: item.OriginalPath}.compare(saved, text) // only the servers
	for _, e := range removed {
		has := func(ref EntryRef) bool { return ref.key() == e.key() }
		other := slices.ContainsFunc(added, func(a globalEntry) bool { return has(a.EntryRef) && !a.server().AlreadyBrokered })
		if e.server().AlreadyBrokered || slices.Contains(own, e.Name) || other || item.Kind == "global_config" && !slices.ContainsFunc(item.Removed, has) {
			continue // MCPScope's own, or the owner changed it
		}
		names = append(names, "the server "+e.Name+" in "+path)
	}
	return names, nil
}

// own returns the servers that MCPScope had written into a file before the change.
func (s *stopped) own(path string) (names []string, err error) {
	for i := range s.rec.Items {
		if item := &s.rec.Items[i]; item.Kind == "receipt" {
			text, err := item.content(s.bundle)
			if err != nil {
				return nil, err
			}
			names = append(names, renderer.ServersIn(text, path)...)
		}
	}
	return names, nil
}

// goneNotes names what is gone since these changes.
func goneNotes(list []*stopped) (notes []string) {
	for _, s := range list {
		if len(s.gone) > 0 {
			notes = append(notes, fmt.Sprintf("%sand since then this is gone: %s. After an undo of this change, `mcpscope restore %s` brings it back.", stoppedNote, inWords(s.gone), s.rec.ID))
		}
	}
	return notes
}

// takeBack brings back what was there before the change. note says so. A folder that leaves gets no entry of MCPScope
// back.
func (s *stopped) takeBack(leaves bool) (rep *RestoreReport, note string, err error) {
	r, err := newRestoration(s.state, s.rec.ID)
	if err == nil {
		r.leaves = leaves
		err = r.run()
	}
	if err != nil {
		return nil, "", wayOn(s.rec.ID, err)
	}
	return r.rep, strings.Join(append([]string{stoppedNote + "so MCPScope took it back first."}, r.rep.Skipped...), " "), nil
}

// GoneSinceStop has a sentence for each last change of a folder that was stopped in the middle, when something
// of the owner is gone since then.
func GoneSinceStop(stateDir, manifestPath, folder string) (notes []string, err error) {
	list, err := stoppedChanges(stateDir, manifestPath, folder)
	return goneNotes(list), err
}

// disconnect takes the change back at first. When that was the connect, nothing is left to do.
func (s *stopped) disconnect(opts DisconnectOptions, rep *DisconnectReport) error {
	back, note, err := s.takeBack(true)
	if err != nil {
		return err
	}
	rep.Notes = append(rep.Notes, note)
	m, err := manifest.Load(opts.ManifestPath)
	if err != nil {
		return err
	}
	if _, connected := m.Repos[opts.Slug]; connected {
		return disconnect(opts, rep)
	}
	rep.WorktreeOf = renderer.KeptBy(m, realPath(s.rec.RepoPath))
	rep.Clean, rep.Cleaned, rep.BackupID = &renderer.Report{Actions: []renderer.Action{}}, len(back.Skipped) == 0, back.UndoBackupID
	return nil
}
