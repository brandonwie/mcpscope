package migrate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// stopped is a change of a folder that somebody stopped in the middle. Nobody saw its report, so nobody knows
// what it replaced, and the next change begins with what it left.
type stopped struct {
	*restoration
	did   bool     // it came to something
	as    bool     // nobody but MCPScope worked there since then
	gone  []string // what it took from the owner
	maybe []string // global servers that are gone since then. Version 0.3 did not note whether it took them
	away  []string // what somebody else took since then, such as Git: it ignores a file until the end of a change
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
	return fmt.Errorf("%sand MCPScope cannot take it back: %w. Keep the backup. It may have the only copy of your files. After fixing the problem, run: mcpscope restore %s", stoppedNote, err, id)
}

// look compares the folder with the backup of the change.
func (s *stopped) look(folder string) error {
	if err := s.planSettings(); err != nil {
		return err
	}
	entry := func(m *manifest.Manifest) manifest.RepoConfig { return m.Repos[connectedAt(m, folder)] }
	s.did = !sameJSON(entry(s.now), entry(s.before))
	s.as = s.rec.item("manifest").AfterRel != "" && (!s.did || sameJSON(entry(s.now), entry(s.after)))
	var left, others []string // files and folders in which only MCPScope worked since the backup, and those of others
	for i := range s.rec.Items {
		item := &s.rec.Items[i]
		if item.Kind == "repo_stub" || item.Kind == "legacy" { // of the others, a restore changes single entries
			now, _, err := describe(item.OriginalPath)
			if err == nil && item.sameAs(now) {
				continue
			}
			s.did = s.did || item.touched()
			ours, err := s.byMCPScope(item, now)
			if err != nil {
				return err
			}
			if ours {
				left = append(left, item.OriginalPath)
			} else {
				others = append(others, item.OriginalPath)
			}
		}
		took, others, err := s.lost(item)
		if err != nil {
			return err
		}
		s.gone, s.away = append(s.gone, took...), append(s.away, others...)
		if item.Kind == "global_config" && s.rec.item("manifest").AfterRel == "" {
			s.maybe = append(s.maybe, others...)
		}
	}
	s.did = s.did || len(s.gone)+len(s.maybe) > 0
	s.as = s.as && !slices.ContainsFunc(others, func(path string) bool { return !within(left, path) }) // such as one behind a link
	return nil
}

// byMCPScope reports whether nobody but MCPScope worked at a place since the backup. It is as the change left it, or it
// differs from the backup only in what the change took and in what MCPScope wrote: the service starts again after a stop,
// and then it writes the files that the change did not come to.
func (s *stopped) byMCPScope(item *BackedUpItem, now BackedUpItem) (bool, error) {
	if now.EntryType == "absent" || isLeft(item.AfterSHA256, now) {
		return true, nil
	}
	if now.EntryType == "symlink" || now.EntryType == "dir" && (item.EntryType != "symlink" || item.crowded() != "") {
		return false, nil
	}
	f, saved, text, err := item.around(s.bundle)
	if err != nil || f.path == "" { // such as the file that names the plugin of Antigravity
		_, whole := renderer.Written(s.state, item.OriginalPath)
		return whole, err
	}
	wrote, _ := renderer.Written(s.state, f.path)
	had, err := s.own(f.path, "")
	removed, added, ok := f.compare(saved, text)
	if err != nil || !ok {
		return false, err
	}
	ours := func(e globalEntry, names []string) bool {
		if len(e.Object) == 0 { // how a file of MCPScope begins
			return e.Name == "$schema" || strings.Contains(e.text, "mcpscope-generated")
		}
		return slices.Contains(names, e.Name)
	}
	if slices.ContainsFunc(added, func(e globalEntry) bool { return !ours(e, wrote) }) || slices.ContainsFunc(removed, func(e globalEntry) bool {
		return !ours(e, had) && !e.server().AlreadyBrokered && !slices.ContainsFunc(item.Removed, e.is)
	}) {
		return false, nil
	}
	is, _ := f.parse(text)
	taken := takenEntries{refsOf(removed), refsOf(added)}
	return f.replayed(saved, taken, is.byKey()).same(is, taken), nil
}

// lost names what the owner had at one place before the change and has no more: what the change took, and what
// somebody else did.
func (r *restoration) lost(item *BackedUpItem) (took, others []string, err error) {
	now, _, err := describe(item.OriginalPath)
	if err != nil || !slices.Contains([]string{"repo_stub", "legacy", "global_config"}, item.Kind) {
		return nil, nil, err
	}
	path, noted := renderer.Tilde(item.OriginalPath), item.AfterSHA256 != ""
	add := func(ours bool, name string) {
		if ours {
			took = append(took, name)
		} else {
			others = append(others, name)
		}
	}
	servers, notOurs, err := r.goneServers(item)
	switch what := item.target(); {
	case what.EntryType == "symlink" && now.EntryType != "symlink":
		add(item.touched(), "the link "+path+" to "+renderer.Tilde(item.SymlinkTarget))
	case what.EntryType == "dir" && now.EntryType == "absent":
		add(item.touched(), "the folder "+path)
	case what.EntryType == "file" && now.EntryType == "absent" && noted && item.AfterSHA256 != "absent":
		var names []string // of the servers that went with it
		for _, e := range slices.Concat(servers, notOurs) {
			names = append(names, e.Name)
		}
		with := ""
		if len(names) > 0 {
			with = " with " + oneOrMore(len(names), "the server ", "the servers ") + inWords(names)
		}
		add(false, "the file "+path+with)
	}
	for _, e := range servers {
		add(true, "the server "+e.Name+" in "+path)
	}
	if len(others) > 0 {
		return took, others, nil
	}
	for _, e := range notOurs {
		add(false, "the server "+e.Name+" in "+path)
	}
	return took, others, err
}

// goneServers returns the servers of the owner that a saved config file has and that are not there now: those that the change
// took, and those that somebody else did.
func (r *restoration) goneServers(item *BackedUpItem) (took, others []globalEntry, err error) {
	if item.target().EntryType != "file" {
		return nil, nil, nil
	}
	saved, err := item.content(r.bundle)
	if err != nil {
		return nil, nil, err
	}
	text, err := readFile(item.OriginalPath)
	if err != nil && !errors.Is(err, syscall.EISDIR) {
		return nil, nil, err
	}
	removed, added, _ := configFile{path: item.OriginalPath}.compare(saved, text) // only the servers
	for _, e := range removed {
		own, err := r.own(item.OriginalPath, e.folder())
		if err != nil {
			return nil, nil, err
		}
		has := func(ref EntryRef) bool { return ref.key() == e.key() }
		other := slices.ContainsFunc(added, func(a globalEntry) bool {
			return has(a.EntryRef) && !a.server().AlreadyBrokered && !slices.ContainsFunc(item.Added, a.is) // the change wrote that one
		})
		if e.server().AlreadyBrokered || slices.Contains(own, e.Name) || other {
			continue // MCPScope's own, or the owner changed it
		}
		if slices.ContainsFunc(item.Removed, has) || item.AfterSHA256 == "" && item.Kind != "global_config" {
			took = append(took, e)
		} else {
			others = append(others, e)
		}
	}
	return took, others, nil
}

// own returns the servers that MCPScope had written into a file before the change: see EntryRef.folder.
func (r *restoration) own(path, folder string) (names []string, err error) {
	for i := range r.rec.Items {
		if item := &r.rec.Items[i]; item.Kind == "receipt" {
			text, err := item.content(r.bundle)
			if err != nil {
				return nil, err
			}
			names = append(names, renderer.ServersIn(text, path, folder)...)
		}
	}
	return names, nil
}

// nameGone names what is gone since a change that was stopped, although the change did not take it away. Somebody
// else did that after the stop, so it does not come back.
func (r *restoration) nameGone() {
	if r.rec.Finished() {
		return
	}
	for i := range r.rec.Items {
		item := &r.rec.Items[i]
		_, others, err := r.lost(item)
		if err != nil || len(others) == 0 {
			continue
		}
		if _, err := os.Lstat(item.OriginalPath); err != nil && slices.Contains(r.inPlace, item.OriginalPath) {
			continue // it was back, and cleanStray took it away again
		}
		r.skip("This is gone since then, and that change did not take it away, so it stays away: %s.%s", inWords(others), r.copyOf(item))
	}
}

// copyOf is a sentence that says where the backup has a file or a folder.
func (r *restoration) copyOf(item *BackedUpItem) string {
	rel := item.target().SnapshotRel
	if rel == "" {
		return ""
	}
	return " The backup has a copy in " + renderer.Tilde(filepath.Join(r.bundle, rel)) + "."
}

// goneNotes names what is gone since these changes.
func goneNotes(list []*stopped) (notes []string) {
	for _, s := range list {
		if len(s.gone) > 0 {
			notes = append(notes, fmt.Sprintf("%sand since then this is gone: %s. After an undo of this change, `mcpscope restore %s` brings it back.", stoppedNote, inWords(s.gone), s.rec.ID))
		}
		if len(s.maybe) > 0 {
			notes = append(notes, fmt.Sprintf("%sand it can have taken this away: %s. After an undo of this change, `mcpscope restore %s` brings it back.", stoppedNote, inWords(s.maybe), s.rec.ID))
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

// LostSinceStop finds what is gone since a change that somebody stopped in the middle, in every folder. Until the next
// change of that folder only its backup knows it.
func LostSinceStop(stateDir string) (list []LostServers) {
	backups, _ := ListBackups(stateDir) // `mcpscope backups` says when nobody can read them
	var folders []string
	for _, rec := range backups {
		_, err := os.Stat(rec.RepoPath)                                                                                  // with the whole repository, all its files are gone
		if err != nil || rec.Finished() || slices.Contains(folders, rec.RepoPath) || manifest.Locked(rec.ManifestPath) { // that one still runs
			continue
		}
		folders = append(folders, rec.RepoPath)
		stops, _ := stoppedChanges(stateDir, rec.ManifestPath, rec.RepoPath) // the next change says when nobody can take them back
		for _, s := range stops {
			if gone := slices.Concat(s.gone, s.away); len(gone) > 0 {
				note := fmt.Sprintf("%s: %sand since then this is gone: %s.", renderer.Tilde(rec.RepoPath), stoppedNote, inWords(gone))
				repair := fmt.Sprintf("`mcpscope restore %s` takes that change back, and brings it back or says where a copy is. To go on without it: `mcpscope backups delete %s`.", s.rec.ID, s.rec.ID)
				list = append(list, LostServers{rec.RepoPath, note, repair})
			}
		}
	}
	return list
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
