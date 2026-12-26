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
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// stopped is a change of a folder that somebody stopped in the middle. Nobody saw its report, so nobody knows
// what it replaced, and the next change begins with what it left.
type stopped struct {
	*restoration
	redo         string   // of a restore: the backup that it restored, when that is still there
	half         bool     // the settings are the old ones, so it did not come to its end
	did          bool     // it came to something
	vaultPending bool     // a key or sign-in still needs cleanup
	as           bool     // nobody but MCPScope worked there since then
	gone         []string // what it took from the owner
	maybe        []string // global servers that are gone since then. Version 0.3 did not note whether it took them
	away         []string // what somebody else took since then, such as Git: it ignores a file until the end of a change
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
		if rec.RepoPath == "" || !renderer.SameFolder(rec.RepoPath, folder) || !rec.isOpen(all, manifestPath) {
			continue
		}
		s, err := lookAt(stateDir, rec, all)
		if err != nil {
			// Until the backup can be read, nobody can tell what would go away with it.
			return nil, fmt.Errorf("%sand MCPScope cannot take it back: %w. Keep the backup. It may have the only copy of your files. After fixing the problem, run: mcpscope restore %s", stoppedNote, err, rec.ID)
		}
		if s.did {
			list = append(list, s)
		}
	}
	return list, nil
}

// isOpen reports whether a change was stopped, and nothing since then settles it.
func (rec *BackupRecord) isOpen(all []BackupRecord, manifestPath string) bool {
	return !rec.Finished() && rec.RestoredAt == "" && rec.item("manifest") != nil && realPath(rec.ManifestPath) == realPath(manifestPath) &&
		rec.Later(all) == nil && !rec.madeAgain(all)
}

// madeAgain reports whether a restore that was stopped ran again later, to its end.
func (rec *BackupRecord) madeAgain(all []BackupRecord) bool {
	return slices.ContainsFunc(all, func(first BackupRecord) bool { return first.ID == rec.RestoreOf && first.RestoredAt > rec.CreatedAt })
}

// lookAt finds out what a change left. Next to an error it has what it knows so far.
func lookAt(stateDir string, rec *BackupRecord, all []BackupRecord) (s *stopped, err error) {
	s = &stopped{restoration: &restoration{state: stateDir, rec: rec}}
	if slices.ContainsFunc(all, func(first BackupRecord) bool { return first.ID == rec.RestoreOf }) {
		s.redo = rec.RestoreOf
	}
	r, err := newRestoration(stateDir, rec.ID)
	if err != nil {
		return s, err
	}
	s.restoration = r
	err = s.look(rec.RepoPath)
	s.as = s.as && (rec.RestoreOf == "" || s.redo != "") // else nobody can finish it: see takeBack
	return s, err
}

// wayOn says how to go on when MCPScope cannot take back a change that was stopped. It names what only the backup of
// that change has, because nobody else tells its owner.
func (s *stopped) wayOn(err error) error {
	how, why, last, id := "take it back", err.Error(), "", s.rec.ID
	if s.redo != "" {
		how = "finish it"
	}
	if errors.Is(err, syscall.ENOSPC) {
		why = "the disk is full"
	} else if _, cause, found := strings.Cut(why, rolledBack); found { // that nothing was changed is no help
		why = cause
	}
	if only, _ := OnlyCopies(s.state); len(only[id]) > 0 {
		last, id = " Only its backup still has "+inWords(only[id])+".", id+" --confirm lost"
	} else {
		id += " --confirm delete"
	}
	return fmt.Errorf("%sand MCPScope cannot %s yet: %s. Repair that, and run the same command again.%s To go on without that: mcpscope backups delete %s", stoppedNote, how, why, last, id)
}

// look compares the folder with the backup of the change. Without a folder, it takes all settings.
func (s *stopped) look(folder string) error {
	if err := s.planSettings(); err != nil {
		return err
	}
	entry := func(m *manifest.Manifest) any {
		if folder == "" {
			return []any{m.Servers, m.Repos}
		}
		return m.Repos[connectedAt(m, folder)]
	}
	s.did = !sameJSON(entry(s.now), entry(s.before))
	s.half = !s.did && s.rec.item("manifest").AfterRel != "" && !sameJSON(entry(s.before), entry(s.after))
	if s.vaultPending = s.leftInVault(); s.vaultPending {
		s.half = true
		s.did = true
	}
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
	// One of the others can be behind a link. And a restore leaves alone what somebody else did, also when it runs again.
	s.as = s.as && (s.rec.RestoreOf != "" || !slices.ContainsFunc(others, func(path string) bool { return !within(left, path) }))
	return nil
}

// leftInVault reports whether an unfinished server removal still left that server's own key or
// sign-in in the live key store, or an unfinished import wrote a key before saving manifest.json.
func (s *stopped) leftInVault() bool {
	if s.rec.Finished() || s.before == nil || s.now == nil || !oauth.HasStore(s.state) {
		return false
	}
	if s.rec.Kind == "remove" && s.rec.Server != "" {
		srv, had := s.before.Servers[s.rec.Server]
		if !had || srv.Transport != "http" {
			return false
		}
		store, err := oauth.NewStore(s.state)
		if err != nil {
			return false
		}
		id := srv.EffectiveBrokerID(s.rec.Server)
		shared := slices.ContainsFunc(sortedKeys(s.now.Servers), func(name string) bool {
			other := s.now.Servers[name]
			return other.UsesDaemonProxy() && other.EffectiveBrokerID(name) == id
		})
		ownKey := keysOf(s.rec.Server, srv, s.now)
		ownSignIn := func(rec oauth.TokenRecord) bool {
			return !shared && rec.ServerID == id && urlsEquivalent(rec.UpstreamURL, srv.URL)
		}
		return store.Has(func(rec oauth.TokenRecord) bool { return ownKey(rec) || ownSignIn(rec) })
	}
	if s.rec.isImport() && s.after != nil {
		vault := s.rec.item("vault")
		if vault == nil {
			return false
		}
		nowVault, _, err := describe(vault.OriginalPath)
		if err != nil || vault.sameAs(nowVault) {
			return false
		}
		store, err := oauth.NewStore(s.state)
		if err != nil {
			return false
		}
		for name, srv := range s.after.Servers {
			if _, had := s.before.Servers[name]; had {
				continue
			}
			if _, there := s.now.Servers[name]; there {
				continue
			}
			for _, ref := range vaultedRefs(srv) {
				if len(keyUsers(s.now, ref, srv.URL)) == 0 {
					if _, ok := store.GetHeader(ref, srv.URL); ok {
						return true
					}
				}
			}
		}
	}
	return false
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
		// The preview saved the whole-file hash but did not record the entries that it replaced.
		unknown := item.AfterSHA256 == "" || !item.ByEntry && item.touched()
		if slices.ContainsFunc(item.Removed, has) || unknown && item.Kind != "global_config" {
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
		switch {
		case len(s.gone) > 0:
			notes = append(notes, fmt.Sprintf("%sand since then this is gone: %s. After an undo of this change, `mcpscope restore %s` brings it back.", stoppedNote, inWords(s.gone), s.rec.ID))
		case s.redo != "" && !slices.ContainsFunc(list, func(first *stopped) bool { return first.rec.ID == s.redo && len(first.gone) > 0 }):
			notes = append(notes, fmt.Sprintf("%sso a part of it can be missing. After an undo of this change, `mcpscope restore %s` finishes it.", stoppedNote, s.redo))
		}
		if len(s.maybe) > 0 {
			notes = append(notes, fmt.Sprintf("%sand it can have taken this away: %s. After an undo of this change, `mcpscope restore %s` brings it back.", stoppedNote, inWords(s.maybe), s.rec.ID))
		}
	}
	return notes
}

// endSame ends the same restore that was stopped before, when it had left nothing to do for this one. The backup of that
// one, and not of this one, takes the restore back.
func (r *restoration) endSame() (id string) {
	if r.rep.UndoBackupID != "" {
		return ""
	}
	all, _ := ListBackups(r.state)
	// A second try can itself stop before its first write. Its backup would give nothing back.
	i := slices.IndexFunc(all, func(b BackupRecord) bool {
		// Older versions completed the undo before restoring a saved key.
		retryKey := r.newKeys && r.rec.KeysRel != "" && r.rec.RestoredAt == ""
		return b.RestoreOf == r.rec.ID && (!b.Finished() || retryKey) && b.RestoredAt == "" && b.changedAnything()
	})
	if i < 0 {
		return ""
	}
	if all[i].Finished() {
		return all[i].ID
	}
	all[i].CompletedAt = nextBackupTime(r.state)
	if err := saveReceipt(filepath.Join(backupsRoot(r.state), all[i].ID), &all[i]); err != nil {
		r.skip("The list of backups cannot say that %s is complete (%s).", all[i].ID, err)
	}
	return all[i].ID
}

func (r *restoration) nameSame() {
	if id := r.endSame(); id != "" {
		r.skip("A restore of it was stopped in the middle, and it had done that already. Take that one back with: mcpscope restore %s", id)
	}
}

// takeBack brings back what was there before the change. A restore ends instead: its owner asked for what was there
// before that, and has a part of it already, which would go away again. note says so. A folder that leaves gets no
// entry of MCPScope back.
func (s *stopped) takeBack(leaves bool) (rep *RestoreReport, note string, err error) {
	id, how := s.rec.ID, "so MCPScope took it back first."
	if s.redo != "" {
		id, how = s.redo, "so MCPScope finished it first."
	}
	r, err := newRestoration(s.state, id)
	if err == nil {
		r.leaves = leaves
		err = r.run()
	}
	if err == nil && s.redo != "" {
		if same := r.endSame(); same != "" {
			r.rep.UndoBackupID = same
		}
		rec, e := readReceipt(s.state, s.rec.ID)
		if all, _ := ListBackups(s.state); e != nil || rec.isOpen(all, rec.ManifestPath) { // the next look would find it again, and so on
			err = errors.New("it cannot write into the backup " + s.redo)
		}
	}
	if err != nil {
		return nil, "", s.wayOn(err)
	}
	return r.rep, strings.Join(append([]string{stoppedNote + how}, r.rep.Skipped...), " "), nil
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
			// UnfinishedChanges already names what the command took, including possible 0.3 prunes.
			// Here the owner needs to hear about files that somebody else took after the stop.
			gone := slices.DeleteFunc(slices.Clone(s.away), func(name string) bool { return slices.Contains(s.maybe, name) })
			if len(gone) > 0 {
				note := fmt.Sprintf("%s: %sand since then this is gone: %s.", renderer.Tilde(rec.RepoPath), stoppedNote, inWords(gone))
				repair := fmt.Sprintf("`mcpscope restore %s` takes that change back, and brings it back or says where a copy is. To go on without it: `mcpscope backups delete %s --confirm lost`.", s.rec.ID, s.rec.ID)
				list = append(list, LostServers{rec.RepoPath, note, repair})
			}
		}
	}
	return list
}

// disconnect takes the change back at first, or finishes it. When nothing is connected then, nothing is left to do.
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
