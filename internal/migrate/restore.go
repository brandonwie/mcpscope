package migrate

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// A backup holds how things were before one change. A restore takes this one change back and
// leaves alone what happened after it. "Goes back" means the saved text or entry, word for word.
//
//	                      connect, read only,         import of global          move of the old
//	                      agents, disconnect          servers                   data folders
//	--------------------  --------------------------  ------------------------  -----------------------
//	manifest.json         The entry of this folder    Every entry stays.        Stays as it is, because
//	(never deleted)       goes away if it was new.                              the new folder is in
//	                      Else each field and switch                            use.
//	                      goes back that nobody set
//	                      again. All others stay.
//	servers in it         A server that the change added goes away, unless a    Stay.
//	                      repository uses it or it changed. A server that the
//	                      old entry needs comes back, unless somebody removed
//	                      it after the change. An agent that the change added
//	                      to a server goes away, unless another repository
//	                      needs it.
//	files of the          Go back, with their         Not touched.              Go back to the links,
//	repository            receipts, if the change                               with the files behind
//	                      touched them. One that                                them, in repositories
//	                      changed since then gets                               that are connected now.
//	                      back only what the change
//	                      took, and loses what it
//	                      added. One that was not
//	                      there goes away when
//	                      nothing else is in it. A
//	                      folder that is there again
//	                      stays. The old entry is
//	                      written again, so that new
//	                      worktrees get it too.
//	.git/info/exclude     Gets back the lines that    Not touched.              As in the first column.
//	                      the change took out, before
//	                      the files, and loses those
//	                      that it added, after them.
//	                      A line stays while a file
//	                      behind it needs it.
//	global agent configs  A server that the change took out comes back into     Not touched.
//	                      the file as it is now. A server with its name that
//	                      is there again stays. The entries of MCPScope come
//	                      and go with their repository.
//	key store             Not touched.                A key that the import     Stays.
//	                                                  stored goes away with
//	                                                  its server. Sign-ins and
//	                                                  other keys stay.
//	copied backups        -                           -                         Stay.
//
// Files that Git shares now are never changed, and neither are those of a worktree that has its own entry now or belongs
// to another repository. A file that its owner moved behind a link only loses the entries of MCPScope. Where a link goes
// back to its place, later work cannot stay: the report names it. It has a sentence for everything that did not go back.
// A worktree that loses its own entry gets the config of its main repository, when that one is connected. When it left
// since the change, its entries do not come back with the files.
//
// A restore makes a backup of its own first. That one follows the same table: it takes the
// restore back, so the entry, the files, the servers and the keys come again.
//
// A change notes its plan and each write in the backup, so a restore also takes back one that was stopped in the middle:
// see change. After such a stop, a file or an entry that is gone and that the change had not taken away stays away.
//
// Backups up to version 0.3 say only how things were before, and not what the change did. guess finds it out: a server
// came with the change if it was not in the old settings and is in one of the config files that the change read. A server
// left a config file if it was in the saved text, is missing now, and is one of those that MCPScope could answer for then.

// RestoreReport summarizes a `mcpscope restore <id>` invocation.
type RestoreReport struct {
	BackupID      string   `json:"backup_id"`
	UndoBackupID  string   `json:"undo_backup_id"` // a restore of this backup takes the restore back
	RestoredItems []string `json:"restored_items"`
	RemovedPaths  []string `json:"removed_paths"`
	Skipped       []string `json:"skipped"` // a sentence for everything that did not go back
}

// restoration is one run of Restore.
type restoration struct {
	rec           *BackupRecord
	state, bundle string
	rep           *RestoreReport

	keys *oauth.Writer // nil when the backup has no keys, or when the key store cannot be read
	live *oauth.Store  // the same store, to read from

	before, after *manifest.Manifest // around the change
	now, next     *manifest.Manifest // around the restore; next is nil when the settings stay
	gone, back    map[string]manifest.ServerConfig
	kept          bool // a server that the change added stays

	globals map[string]takenEntries // by path
	repos   []restoredRepo
	served  bool                // MCPScope keeps the files of the folder up to date now, or was about to do that when the change stopped
	leaves  bool                // this is a disconnect with removal, so no entry comes back
	keeps   map[string][]string // see writer
	folders []string            // of these repositories and their worktrees
	files   []*BackedUpItem     // of these folders: they go back
	asLeft  []string            // paths of files that are still as the change left them
	undo    *change             // the restore itself. Its backup tells what this restore did so far
	guessed bool                // the backup does not say what the change did
	inPlace []string            // paths that have what the backup has
	notes   map[string]string   // sentences for the report, by path
	tokens  []renderer.Action   // about files that the cleaning left with the access token in them
	covered []string            // later work in a place that is a link again: only the undo has it
	toMain  *handBack           // of a worktree whose entry goes away
	changed map[string]string   // what somebody had changed in the entries of MCPScope, by path
	newKeys bool                // the key store has others now, which no backup of a restore notes
	leftOut bool                // a file could not go back because Git tracks it or cannot be asked
	watches map[string]gitrepo.IndexWatch
}

// restoredRepo is a repository whose config files go back.
type restoredRepo struct {
	settings *manifest.Manifest // to clean it with: these have an entry for it
	slug     string             // its name there
	keeper   string             // the repository that keeps this worktree up to date now, or ""
	clean    bool               // the entries of MCPScope go out of its files first: see cleans
	entry    string             // its name after the restore when its entry is written again
	folders  []string           // with the files that go back
}

// Restore takes back the change behind a backup, as the table above says. Everything goes back or
// nothing: after an error, all is as it was before the restore.
func Restore(stateDir, backupID string, look ...func(all []BackupRecord) error) (*RestoreReport, error) {
	r, err := newRestoration(stateDir, backupID)
	if err != nil {
		return nil, err
	}
	// The manifest lock comes first, as in an import, so that the two cannot wait for each other.
	err = r.locked(func() (err error) {
		if r.rec.GlobalServer != "" {
			return r.restoreGlobal()
		} else if vault := r.rec.item("vault"); vault != nil {
			err = r.withKeyStore(vault)
		} else {
			err = r.run()
		}
		if err == nil {
			r.nameSame() // this can finish the receipt of a previous attempt
		}
		return err
	}, look...)
	if err != nil {
		return nil, err
	}
	return r.rep, nil
}

// locked does the work of a restore with the lock of the settings. Until now the change behind the backup can have been
// at work, or another restore. So what somebody read before that only tells which lock it is: the backup is read again,
// and look gets all of them as they are now. Its error stops the restore.
func (r *restoration) locked(work func() error, look ...func(all []BackupRecord) error) error {
	return manifest.WithLock(r.rec.lock(), func() error {
		all, err := ListBackups(r.state)
		for _, ask := range look {
			if err == nil {
				err = ask(all)
			}
		}
		if err == nil {
			r.rec, err = readReceipt(r.state, r.rec.ID)
		}
		if err != nil {
			return err
		}
		return work()
	})
}

// lock returns the settings whose lock everybody holds who works with a backup.
func (rec *BackupRecord) lock() string {
	if m := rec.item("manifest"); m != nil {
		return m.OriginalPath
	}
	return cmp.Or(rec.ManifestPath, manifest.DefaultManifestPath())
}

// newRestoration returns a restore that has not begun. Its run needs the lock of the settings, and what the backup says
// counts only with that lock: see locked.
func newRestoration(stateDir, backupID string) (*restoration, error) {
	if stateDir == "" {
		stateDir = manifest.DefaultStateDir()
	}
	rec, err := readReceipt(stateDir, backupID)
	if err != nil {
		return nil, err
	}
	settings := rec.item("manifest")
	if old := manifest.LegacyManifestPath(); settings != nil && settings.OriginalPath == old && old != manifest.DefaultManifestPath() {
		return nil, fmt.Errorf("nothing was restored, because version 0.2 made this backup, and MCPScope keeps its settings in another place now. The saved files are in %s, and receipt.json there says where each one was", renderer.Tilde(filepath.Join(backupsRoot(stateDir), backupID)))
	}
	return &restoration{
		rec: rec, state: stateDir, bundle: filepath.Join(backupsRoot(stateDir), backupID),
		rep:   &RestoreReport{BackupID: backupID, RestoredItems: []string{}, RemovedPaths: []string{}, Skipped: []string{}},
		gone:  map[string]manifest.ServerConfig{},
		back:  map[string]manifest.ServerConfig{},
		notes: map[string]string{}, changed: map[string]string{}, globals: map[string]takenEntries{},
	}, nil
}

// withKeyStore holds the lock of the key store. A store that cannot be read stays as it is, and
// everything else can still go back.
func (r *restoration) withKeyStore(vault *BackedUpItem) error {
	store, err := oauth.NewStore(r.state)
	if err == nil {
		r.live, err = oauth.NewStore(r.state)
	}
	if err != nil {
		r.skip("MCPScope cannot read its key store, so all keys stay in it: %v", err)
		return oauth.WithVaultLock(filepath.Dir(vault.OriginalPath), r.run)
	}
	return store.WithWriteLock(func(w *oauth.Writer) error {
		if w.Path() == vault.OriginalPath {
			r.keys = w
		}
		return r.run()
	})
}

func (r *restoration) skip(format string, args ...any) {
	r.rep.Skipped = append(r.rep.Skipped, fmt.Sprintf(format, args...))
}

func (r *restoration) run() error {
	if err := verifySnapshots(r.bundle, r.rec.restoreItems(false)); err != nil {
		return err
	}
	if err := r.planSettings(); err != nil {
		return err
	}
	r.planRepos()
	renderer.RemoveTemps(renderer.Options{StateDir: r.state}, r.folders...) // else they look like files of the owner
	var seen []func() string
	for _, repo := range r.repos {
		m, slug := r.goal(repo)
		seen = append(seen, renderer.WatchOwn(m, slug, renderer.Options{StateDir: r.state}))
	}
	r.planFiles()
	if r.toMain = (&handBack{}); r.rec.RepoPath != "" && r.next != nil {
		r.toMain = newHandBack(r.next, r.repos[0].slug, realPath(r.rec.RepoPath), r.repos[0].folders, renderer.Options{StateDir: r.state})
	}
	undo := BackupRecord{Kind: "restore", RestoreOf: r.rec.ID, RepoSlug: r.rec.RepoSlug, RepoPath: r.rec.RepoPath, ManifestPath: r.rec.ManifestPath}
	id, err := withBackup(r.state, undo, r.capture, r.apply)
	if err != nil {
		return fmt.Errorf("the restore failed: %w", err)
	}
	r.finish(id, !r.leftOut)
	for _, where := range r.covered {
		r.skip("%s came later. That place is a link again, so only the backup of this restore has it now. To take the restore back, run: mcpscope restore %s", where, id)
	}
	for _, f := range r.toMain.blocked {
		r.skip("%s", withRepair(fmt.Sprintf("%s does not have the servers of %s, because %s.", renderer.Tilde(f.Path), r.toMain.keeper, f.Reason), f.Repair))
	}
	r.rep.RemovedPaths = slices.DeleteFunc(r.rep.RemovedPaths, func(path string) bool {
		_, err := os.Lstat(path)
		return err == nil // the saved file took its place
	})
	r.nameTokens()
	for _, path := range sortedKeys(r.notes) {
		r.skip("%s", r.notes[path])
	}
	r.nameChanged(id)
	r.nameGone()
	r.nameLater()
	r.nameLost()
	for n, repo := range r.repos {
		if note := seen[n](); note != "" && r.rec.Finished() { // else his files are as he knows them
			r.skip("%s: %s.", renderer.Tilde(repoFolder(repo.settings.Repos[repo.slug])), note)
		}
	}
	return nil
}

// nameChanged names the entries of MCPScope that somebody had changed and that went away with the change behind the
// backup. In a file that came back they can be as he left them.
func (r *restoration) nameChanged(undo string) {
	if len(r.changed) == 0 {
		return
	}
	still := map[string]string{}
	for _, repo := range r.repos {
		if repo.entry != "" {
			now, _ := renderer.ChangedEntries(r.next, repo.entry, renderer.Agents, renderer.Options{StateDir: r.state})
			maps.Copy(still, now)
		}
	}
	for _, path := range sortedKeys(r.changed) {
		if item := r.undo.at(path); item != nil && item.touched() && still[path] != r.changed[path] {
			r.skip("%s: %s. Only the backup %s has that now.", renderer.Tilde(path), r.changed[path], undo)
		}
	}
}

// captureSettings saves the settings, and notes those that the restore is going to leave behind.
func (r *restoration) captureSettings(c *change) error {
	r.undo = c
	item := r.rec.item("manifest")
	if item == nil {
		return nil
	}
	if err := c.save("manifest", "", item.OriginalPath); err != nil {
		return err
	}
	switch {
	case r.next == nil:
		return c.plan(r.now)
	case r.oldSettings(item):
		return c.noteSettings(filepath.Join(r.bundle, item.file().SnapshotRel))
	}
	return c.plan(r.next)
}

// oldSettings reports whether the settings go back word for word.
func (r *restoration) oldSettings(item *BackedUpItem) bool {
	return item.file().EntryType == "file" && sameManifest(r.next, r.before)
}

// capture saves everything that the restore can touch.
func (r *restoration) capture(c *change) error {
	if err := r.captureSettings(c); err != nil {
		return err
	}
	if r.keys != nil {
		if err := c.save("vault", "", r.keys.Path()); err != nil {
			return err
		}
	}
	for i := range r.rec.Items {
		item := &r.rec.Items[i]
		if _, global := r.globals[item.OriginalPath]; global || item.Kind == "exclude" || item.Kind == "receipt" {
			if err := c.save(item.Kind, item.Vendor, item.OriginalPath); err != nil {
				return err
			}
			c.at(item.OriginalPath).Moved = item.Moved // else a restore of this restore takes it for the settings of all work
		}
	}
	if err := r.captureFiles(c); err != nil {
		return err
	}
	for _, repo := range r.repos {
		if err := c.savePlaces(repo.settings, repo.slug, renderer.Agents, renderer.Options{StateDir: r.state}); err != nil {
			return err
		}
		if repo.entry != "" {
			if err := c.savePlaces(r.next, repo.entry, renderer.Agents, renderer.Options{StateDir: r.state}); err != nil {
				return err
			}
		}
	}
	r.toMain.save(c)
	return nil
}

// captureFiles saves the files that go back. A repository can have fewer agents by now, so its places are not enough.
func (r *restoration) captureFiles(c *change) error {
	for _, item := range r.files {
		kind := item.Kind
		if kind == "referent" {
			kind = "legacy"
		}
		if err := c.save(kind, item.Vendor, item.OriginalPath); err != nil {
			return err
		}
	}
	return nil
}

// apply makes the restore. The files can have the access token, so the lines that hide them from Git
// come before them and go after them. The records of what MCPScope wrote change while its entries are out of
// the files. So at each moment, all of its entries that are there are known.
func (r *restoration) apply(c *change) error {
	return inOrder(slices.Concat(
		[]func() error{r.cleanRepos, r.hideFiles, r.putReceiptsBack}, r.fileSteps(),
		[]func() error{r.putGlobalsBack, r.putKeysBack, r.saveSettings, r.writeEntries, r.cleanStray, r.showFiles},
		[]func() error{func() error { r.toMain.write(c); return nil }},
	)...)
}

// options are those of a renderer that works for this restore on one repository.
func (r *restoration) options(slug string) renderer.Options {
	opts := r.undo.options()
	opts.RepoFilter, opts.EnsureExclude = slug, true
	return opts
}

// took returns what this restore has taken out of a config file so far.
func (r *restoration) took(path string) []EntryRef {
	if item := r.undo.at(path); item != nil {
		return item.Removed
	}
	return nil
}

// goal returns the settings with which the files of a repository come back, and its name there. The entry of now can have
// fewer agents.
func (r *restoration) goal(repo restoredRepo) (m *manifest.Manifest, slug string) {
	if repo.entry != "" {
		return r.next, repo.entry
	}
	return repo.settings, repo.slug
}

// planRepos finds the repositories whose files go back. A connect, a disconnect and their undo
// are about one folder. The move of the old data was about all that were connected.
func (r *restoration) planRepos() {
	if r.now == nil {
		return
	}
	if r.rec.RepoPath == "" {
		for _, slug := range sortedKeys(r.now.Repos) {
			folders := renderer.Folders(r.now, slug)
			if slices.ContainsFunc(r.rec.Items, func(item BackedUpItem) bool {
				return item.Kind == "repo_stub" && slices.Contains(folders, item.folder())
			}) {
				r.repos = append(r.repos, restoredRepo{settings: r.now, slug: slug, clean: true, folders: folders})
				r.folders = append(r.folders, folders...)
			}
		}
		return
	}
	dir := realPath(r.rec.RepoPath)
	repo := restoredRepo{settings: r.now, slug: connectedAt(r.now, dir), entry: connectedAt(r.next, dir), clean: true}
	r.served = repo.slug != "" || renderer.KeptBy(r.now, dir) != "" || !r.rec.Finished() && connectedAt(r.after, dir) != ""
	if repo.slug == "" { // MCPScope can still have entries there
		repo.keeper = renderer.KeptBy(r.now, dir)
		repo.settings, repo.slug = cloneManifest(r.now), freeName(r.now, r.state, r.rec.RepoSlug, dir)
		old := r.after.Repos[connectedAt(r.after, dir)]
		repo.settings.Repos[repo.slug] = manifest.RepoConfig{Path: manifest.ContractHome(dir), Worktrees: old.Worktrees, Vendors: renderer.Agents}
	}
	repo.folders = renderer.Folders(repo.settings, repo.slug)
	r.repos = append(r.repos, repo)
	r.folders = append(append(r.folders, dir), repo.folders...)
	var others []string // the change wrote into these too, because a server opened there for an agent
	for i := range r.rec.Items {
		if item := &r.rec.Items[i]; item.Kind == "repo_stub" {
			others = append(others, connectedAt(r.next, r.otherOwner(item.folder())))
		}
	}
	// A repository that lost its entry to this folder comes back too: see entryBack.
	for _, slug := range sortedKeys(r.next.Repos) {
		lost := connectedAt(r.now, repoFolder(r.next.Repos[slug])) == ""
		if slug != repo.entry && (lost || slices.Contains(others, slug) || r.agentsDiffer(slug)) {
			r.repos = append(r.repos, restoredRepo{settings: r.next, slug: slug, entry: slug, folders: renderer.Folders(r.next, slug)})
		}
	}
}

// cleans reports whether the entries of MCPScope for an agent go out of a folder before its files go back.
// They do when the change touched them. Else they do only when MCPScope wrote them later, for an entry that
// goes away now, because nobody would keep them up to date. The files of a repository that is read only
// again stay, and so does what was there before the change. Behind a link of the owner nobody could write
// them again, so there they stay as long as the folder is connected.
func (r *restoration) cleans(dir, agent string) bool {
	if connectedAt(r.now, dir) == "" && r.moved(dir) != "" { // nothing there is of this change
		return false
	}
	if slices.ContainsFunc(r.rec.Items, func(item BackedUpItem) bool { return item.holds(dir, agent) && item.touched() }) {
		return r.next == nil || realPath(renderer.ConfigFile(dir, agent)) == renderer.ConfigFile(dir, agent) || r.writer(dir, agent) == ""
	}
	if !r.served || r.writer(dir, agent) != "" {
		return false
	}
	if entry := r.repos[0].entry; entry != "" && len(r.next.Repos[entry].Vendors) == 0 {
		return false
	}
	return !slices.ContainsFunc(r.rec.Items, func(item BackedUpItem) bool {
		saved, _ := item.content(r.bundle)
		return item.Kind == "receipt" && !r.isOld(item.repo(), dir) && renderer.Knows(saved, dir, agent)
	})
}

// clean takes the entries of MCPScope out of the files of a repository: all of them, or those for which cleans says so.
func (r *restoration) clean(repo restoredRepo, all bool) (*renderer.Report, error) {
	opts := r.options(repo.slug)
	opts.Leave = func(dir, agent string) bool { return !all && !r.cleans(dir, agent) }
	return renderer.CleanAgents(repo.settings, repo.slug, renderer.Agents, opts)
}

// cleanRepos takes out what MCPScope has in the files now.
func (r *restoration) cleanRepos() error {
	for _, repo := range r.repos {
		if repo.keeper != "" {
			if err := renderer.TakeReceipts(repo.settings, repo.keeper, repo.slug, r.options(repo.slug)); err != nil {
				return err
			}
		}
		if !repo.clean {
			continue
		}
		moved := map[string]string{} // the config files that are behind a link of the owner now, by their new place
		for _, dir := range repo.folders {
			for _, agent := range renderer.Agents {
				path := renderer.ConfigFile(dir, agent)
				moved[realPath(path)] = path
			}
		}
		changed, err := renderer.ChangedEntries(repo.settings, repo.slug, renderer.Agents, r.options(repo.slug))
		if err != nil {
			return err
		}
		maps.Copy(r.changed, changed)
		rep, err := r.clean(repo, false)
		if err != nil {
			return err
		}
		for _, a := range rep.Actions {
			switch path := moved[a.Path]; {
			case a.Status == "replaced_link": // this restore puts the link back itself, if it was there before the change
			case a.Status == "removed":
				r.rep.RemovedPaths = append(r.rep.RemovedPaths, a.Path)
			case a.Status == "updated" && path != "" && path != a.Path:
				r.notes[path] = cmp.Or(r.notes[path], renderer.Tilde(path)+" stays, because it is behind a link now.") + " The entries of MCPScope are out of it."
			case a.Status == "skipped_missing":
				r.notes[a.Path] = renderer.Tilde(a.Path) + " is gone, so its files did not come back. If somebody moved it, the entries of MCPScope are still in them."
			case a.Status == "kept", strings.HasPrefix(a.Status, "refused"):
				r.refused(a, true)
			}
		}
	}
	return nil
}

// withRepair adds the command that helps to a sentence about a file, unless it is there already.
func withRepair(note, command string) string {
	if command != "" && !strings.Contains(note, command) {
		note += " Repair it with: " + command
	}
	return note
}

// refused notes a file that the renderer left alone. When the report already says why it did not come back,
// only the rest is missing: whether the entries of MCPScope are still in it, and the command that helps.
func (r *restoration) refused(a renderer.Action, hasEntries bool) {
	const still = " The entries of MCPScope are still in it."
	if a.TokenStays() {
		r.tokens = append(r.tokens, a)
		return
	}
	about := a.Path
	for path := range r.globals {
		if realPath(path) == a.Path { // the owner has a link there
			about = path
		}
	}
	note, said := r.notes[about]
	if !said || a.Exposed { // that Git shares the access token counts more
		note = renderer.Tilde(a.Path) + ": " + a.Detail + "."
	} else if hasEntries && !strings.Contains(note, still) && !strings.Contains(note, "the entries of MCPScope stay in it") {
		note += still
	}
	r.notes[about] = withRepair(note, a.Repair)
}

// nameTokens says which of these files still have the access token now, and in which line, when nobody writes them any
// more. Since the cleaning they can have got other lines back.
func (r *restoration) nameTokens() {
	for _, a := range r.tokens {
		token := r.accessToken()
		text, _ := os.ReadFile(a.Path)
		for _, dir := range r.folders {
			part, file, about := dir, renderer.ConfigFile(dir, a.Vendor), a.Path
			if a.Path == file || a.Path == realPath(file) { // else these are Claude Code's own settings
				part = ""
				if _, said := r.notes[file]; said {
					about = file
				}
			} else {
				for path := range r.globals {
					if realPath(path) == a.Path {
						about = path
					}
				}
			}
			left, note := renderer.TokenLeft(text, token, part), r.notes[about]
			switch {
			case left == "", strings.Contains(note, left), r.writer(dir, a.Vendor) != "":
			case note == "":
				r.notes[about] = renderer.Tilde(a.Path) + ": " + left + "."
			default:
				r.notes[about] = note + " But " + left + "."
			}
		}
	}
}

// accessToken is the one that MCPScope writes into the config files, or "".
func (r *restoration) accessToken() string {
	var file string
	if r.now != nil {
		file = r.now.Broker.LocalTokenFile
	}
	token, _ := manifest.ReadLocalToken(r.state, file)
	return token
}

// putReceiptsBack tells the renderer again what is MCPScope's own in the files that are back.
func (r *restoration) putReceiptsBack() error {
	saved := map[string][]byte{} // by the name of the repository
	for i := range r.rec.Items {
		if item := &r.rec.Items[i]; item.Kind == "receipt" && item.EntryType == "file" {
			raw, err := item.content(r.bundle)
			if err != nil {
				return err
			}
			saved[item.repo()] = raw
		}
	}
	for n, repo := range r.repos {
		name := cmp.Or(repo.entry, repo.slug)
		back := func(from, key, folder string) bool {
			if folder == "" { // the lines that hide the files
				return slices.ContainsFunc(repo.folders, func(dir string) bool { p, _, _ := renderer.ExcludeFile(dir, "claude"); return p == key })
			}
			if r.isOld(from, folder) { // it is right again when somebody takes that connect back, so only the main folder gets it
				return from == name && !slices.Contains(repo.folders, folder)
			}
			owner := slices.IndexFunc(r.repos, func(repo restoredRepo) bool { return slices.Contains(repo.folders, folder) })
			return n == max(owner, 0) && r.recordGoesBack(key, folder) // of a folder that is gone, the first one knows it
		}
		if err := renderer.PutReceiptsBack(repo.settings, repo.slug, name, saved, back, r.options(repo.slug)); err != nil {
			return err
		}
	}
	return nil
}

// isOld reports whether a saved record of a repository about a folder tells only of a time before the backup. The folder
// had an entry of its own by then, and this is what its main folder had written there before that.
func (r *restoration) isOld(repo, folder string) bool {
	own := connectedAt(r.before, folder)
	return own != "" && own != repo
}

// recordGoesBack reports whether a saved record about a folder is right again after the restore, because
// the entries that it is about come back. The record of a file that stays away would call its servers lost.
func (r *restoration) recordGoesBack(key, folder string) bool {
	if strings.HasSuffix(key, "#"+folder) { // it is about Claude Code's own settings
		return len(r.globals) > 0 && r.cleans(folder, "claude")
	}
	if path := realPath(key); r.globals[path].any() || len(r.took(path)) > 0 && path != key { // it is behind a link of the owner
		return true
	}
	return slices.ContainsFunc(r.files, func(item *BackedUpItem) bool {
		return key == item.OriginalPath && !r.wentAway(item) || within([]string{item.OriginalPath}, key)
	})
}

// writer returns the repository that writes the config of an agent in a folder after the restore,
// or "". Git has to tell the folders of each repository, so it asks only once.
func (r *restoration) writer(dir, agent string) string {
	if r.keeps == nil {
		r.keeps = map[string][]string{}
		for slug := range r.next.Repos {
			r.keeps[slug] = renderer.Folders(r.next, slug)
		}
	}
	for slug, repo := range r.next.Repos {
		if slices.Contains(repo.Vendors, agent) && slices.Contains(r.keeps[slug], dir) {
			return slug
		}
	}
	return ""
}

func (r *restoration) putGlobalsBack() error {
	for i := range r.rec.Items {
		item := &r.rec.Items[i]
		if taken, ok := r.globals[item.OriginalPath]; ok {
			if err := r.putEntriesBack(item, taken); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *restoration) saveSettings() error {
	item := r.rec.item("manifest")
	if r.next == nil {
		return nil
	}
	now, text, err := describe(realPath(item.OriginalPath)) // a link of the user to the settings stays, also a new one
	if err != nil {
		return err
	}
	old := r.oldSettings(item)
	if old && item.file().sameAs(now) || !old && now.EntryType == "file" && sameManifest(r.next, r.now) {
		return nil
	}
	r.rep.RestoredItems = append(r.rep.RestoredItems, item.OriginalPath)
	if !old {
		return manifest.Save(item.OriginalPath, r.next)
	}
	saved, err := item.content(r.bundle)
	if err != nil {
		return err
	}
	return r.undo.replace(now, text, saved, os.FileMode(item.file().Mode))
}

// writeEntries writes the config of an entry that is back. Its worktrees can be others now.
func (r *restoration) writeEntries() error {
	for _, repo := range r.repos {
		if repo.entry == "" {
			continue
		}
		rep, err := renderer.Render(r.next, r.options(repo.entry))
		if err != nil {
			return err
		}
		for _, a := range rep.Actions {
			if strings.HasPrefix(a.Status, "refused") && !r.isInPlace(a.Path) {
				text, _ := os.ReadFile(a.Path)
				r.refused(a, renderer.HasToken(text) && !slices.Contains(r.rep.RestoredItems, a.Path))
			}
		}
	}
	return nil
}

// cleanStray takes the entries of MCPScope out again that came back with the files although nobody would keep them up to
// date: somebody disconnected the folder since the change, or the main repository that this worktree belonged to. Or an
// earlier disconnect left them, and this one is to remove them.
func (r *restoration) cleanStray() error {
	dir := realPath(r.rec.RepoPath)
	if r.rec.RepoPath == "" || r.next == nil || connectedAt(r.next, dir) != "" {
		return nil
	}
	keeper := renderer.KeptBy(r.before, dir)
	if connectedAt(r.before, dir) == "" && (keeper == "" && !r.leaves || renderer.KeptBy(r.next, dir) != "") {
		return nil
	}
	rep, err := r.clean(r.repos[0], r.leaves)
	if err != nil {
		return err
	}
	for _, a := range rep.Actions {
		switch {
		case a.Status == "removed":
			r.rep.RestoredItems = slices.DeleteFunc(r.rep.RestoredItems, func(path string) bool { return path == a.Path })
			r.report(a.Path, true)
		case a.Status == "kept", strings.HasPrefix(a.Status, "refused"):
			r.refused(a, true)
		}
		if keeper != "" && !r.leaves && (a.Status == "removed" || a.Status == "updated") {
			r.notes[dir] = fmt.Sprintf("%s belonged to %s, and %s is not connected any more, so its entries did not come back.", renderer.Tilde(dir), keeper, keeper)
		}
	}
	return nil
}

// isInPlace reports whether a path has what the backup has. It can also be a link of the owner to a file that
// got its entries back.
func (r *restoration) isInPlace(path string) bool {
	real := realPath(path)
	return slices.ContainsFunc(r.inPlace, func(p string) bool {
		return p == path || real != path && (p == real || within([]string{real}, p))
	})
}

// hideFiles brings back the lines of .git/info/exclude that the change took out, and keeps
// TempLine present while fileSteps writes restored repository files via temporary files.
// No file comes back with the access token before its line is there.
func (r *restoration) hideFiles() error {
	opts := r.undo.options()
	err := r.eachExclude(func(item *BackedUpItem, removed, _ []string, dir string) error {
		for _, repo := range r.repos {
			if slices.Contains(repo.folders, dir) {
				m, slug := r.goal(repo)
				removed = renderer.LinesFor(m, slug, dir, removed)
			}
		}
		if len(removed) == 0 && r.writesIn(item.OriginalPath) {
			removed = []string{renderer.TempLine}
		}
		return opts.AddExcludeLines(item.OriginalPath, removed...)
	})
	if err != nil {
		return err
	}
	for _, item := range r.files {
		saved, err := item.content(r.bundle)
		if err != nil {
			return err
		}
		if err := item.hide(opts, saved); err != nil {
			return err
		}
	}
	return nil
}

// writesIn reports whether fileSteps may write a file or copy a directory via a temporary path in
// a folder whose Git exclude file is excludePath.
func (r *restoration) writesIn(excludePath string) bool {
	return slices.ContainsFunc(r.files, func(f *BackedUpItem) bool {
		if f.EntryType != "file" && f.EntryType != "dir" && !f.isConfig() {
			return false
		}
		p, _, err := renderer.ExcludeFile(f.folder(), f.Vendor)
		if err != nil || !renderer.SameFolder(p, excludePath) {
			return false
		}
		now, _, derr := describe(f.OriginalPath)
		return derr != nil || !f.sameAs(now) || (f.EntryType == "file" && f.Mode != 0 && now.Mode != f.Mode)
	})
}

// hide runs before a restore or a rollback puts the access token back. If the disk is full,
// leave this file for the next restore, even when other files can go back.
func (item *BackedUpItem) hide(opts renderer.Options, text []byte) error {
	if !item.isConfig() || !renderer.HasToken(text) {
		return nil
	}
	path, line, err := renderer.ExcludeFile(item.folder(), item.Vendor)
	if err != nil {
		return err
	}
	return opts.AddExcludeLines(path, line)
}

// showFiles takes out the lines that the change added, and those that this restore added for a while, unless something
// still needs them. All others stay as they are, because in this file the order counts too. Only among the lines of
// MCPScope it does not.
func (r *restoration) showFiles() error {
	settings := r.next
	if settings == nil {
		settings = r.now
	}
	return r.eachExclude(func(item *BackedUpItem, removed, added []string, dir string) error {
		saved, err := item.content(r.bundle)
		if err != nil {
			return err
		}
		others := func(text []byte) string {
			return strings.TrimSpace(renderer.WithoutLines(string(text), removed))
		}
		// Somebody can have taken those of the change out since then. One that is there now is the owner's. A change that
		// stopped can have added lines before it noted them.
		noted, _ := renderer.NotedLines(r.state, item.OriginalPath)
		added = slices.DeleteFunc(added, func(line string) bool {
			return r.rec.Finished() && line != renderer.TempLine && !slices.Contains(noted, line)
		})
		was := lineSet(saved)
		for _, line := range namesIn(r.undo.at(item.OriginalPath).Added) {
			if !slices.Contains(was, line) {
				added = append(added, line)
			}
		}
		if _, err := r.undo.options().DropExcludeLines(settings, item.OriginalPath, dir, added); err != nil {
			return err
		}
		err = r.undo.editFile(item.OriginalPath, 0, func(now []byte) ([]byte, error) {
			if slices.Equal(lineSet(now), was) && (r.onlyOurs(item, now) || others(now) == others(saved)) {
				return saved, nil // word for word
			}
			return now, nil
		})
		item.removeFolders()
		return err
	})
}

// eachExclude goes through the files with the exclude lines of the repositories. removed and added are the lines
// that the change took out and put in, and dir is one of the folders. When nobody noted the lines, they are those that
// hide the files of its agents.
func (r *restoration) eachExclude(do func(item *BackedUpItem, removed, added []string, dir string) error) error {
	for i := range r.rec.Items {
		item := &r.rec.Items[i]
		if item.Kind != "exclude" || renderer.LeadsOut(item.OriginalPath) != "" {
			continue
		}
		saved, err := item.content(r.bundle)
		if err != nil {
			return err
		}
		root, lines := "", []string{}
		for _, repo := range r.repos {
			for _, dir := range repo.folders {
				for _, agent := range renderer.Agents {
					path, line, err := renderer.ExcludeFile(dir, agent)
					if err != nil || path != item.OriginalPath {
						continue
					}
					if root = dir; slices.ContainsFunc(r.rec.Items, func(i BackedUpItem) bool { return i.Vendor == agent }) {
						lines = append(lines, line, renderer.TempLine)
					}
				}
			}
		}
		if root == "" { // the repository is gone, or its folder
			continue
		}
		removed, added := namesIn(item.Removed), namesIn(item.Added)
		if item.AfterSHA256 == "" {
			removed = namesIn(linesOnlyIn(saved, nil)) // in their order
			added = slices.DeleteFunc(slices.Clone(lines), func(line string) bool { return slices.Contains(removed, line) })
			removed = slices.DeleteFunc(removed, func(line string) bool { return !slices.Contains(lines, line) })
		}
		if err := do(item, removed, added, root); err != nil {
			return err
		}
	}
	return nil
}

func lineSet(text []byte) []string {
	var lines []string
	for _, line := range strings.Split(string(text), "\n") {
		if line = renderer.ExcludeRule(line); line != "" {
			lines = append(lines, line)
		}
	}
	slices.Sort(lines)
	return slices.Compact(lines)
}

// finish discards an empty undo. A retry can complete an interrupted
// restore even when the first attempt already put every file back. A
// repeat of an already completed restore must leave its date alone.
func (r *restoration) finish(undo string, whole bool) {
	r.rep.UndoBackupID = undo
	if rec, err := readReceipt(r.state, undo); err == nil && !rec.changedAnything() {
		r.rep.UndoBackupID = ""
		if r.newKeys {
			// A retry that only wrote the missing key needs the original undo.
			r.rep.UndoBackupID = r.endSame()
			if r.rep.UndoBackupID == "" {
				r.rep.UndoBackupID = undo
			}
		}
		if r.rep.UndoBackupID != undo {
			_ = deleteBundle(filepath.Join(backupsRoot(r.state), undo))
			r.rep.RestoredItems, r.rep.RemovedPaths = []string{}, []string{}
			if !r.newKeys && r.rec.RestoredAt != "" {
				return
			}
		}
	}
	// Saving the settings can succeed while a tracked file or a new link keeps an original entry out.
	// Only the entries that are still missing matter here, not unrelated notes in the report.
	if whole && r.rec.Finished() && r.rec.Kind != "lost" {
		whole = len(r.rec.onlyCopies(r.state)) == 0
	}
	r.markRestored(whole)
}

// changedAnything reports whether something is not as it was before the change. The records about the entries of MCPScope
// do not count, because they say nothing to anybody else.
func (rec *BackupRecord) changedAnything() bool {
	return slices.ContainsFunc(rec.Items, func(item BackedUpItem) bool {
		switch item.Kind {
		case "receipt", "global_record":
			return false
		case "manifest", "vault": // nobody notes what a change writes there: see change
			now, _, err := describe(realPath(item.OriginalPath))
			return err != nil || !item.file().sameAs(now)
		}
		return item.touched()
	})
}

// markRestored notes for the list of backups that this one is restored, unless something of it is still to restore. That
// is true only when nothing can take the restore back any more, so it is no part of the change.
func (r *restoration) markRestored(whole bool) {
	if r.rec.RestoredAt = ""; whole {
		r.rec.RestoredAt = nextBackupTime(r.state) // after a restore that was stopped before this one: see madeAgain
	}
	err := saveReceipt(r.bundle, r.rec)
	if r.rec.RestoreOf != "" { // that restore is taken back now
		if first, e := readReceipt(r.state, r.rec.RestoreOf); e == nil {
			first.RestoredAt = ""
			err = errors.Join(err, saveReceipt(filepath.Join(backupsRoot(r.state), first.ID), first))
		}
	}
	if err != nil {
		r.skip("The list of backups does not show this restore, because MCPScope cannot write into the backup: %v.", err)
	}
}
