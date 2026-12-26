package migrate

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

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
//	(never deleted)       goes back, or away if it                              the new folder is in
//	                      was new. All others stay.                             use.
//	servers in it         A server that the change added goes away, unless a    Stay.
//	                      repository uses it or it changed. A server that the
//	                      old entry needs comes back. An agent that the change
//	                      added to a server goes away, unless another
//	                      repository needs it.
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
//	                      it had, before the files,
//	                      and loses those that the
//	                      change added, after them.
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
// Files that Git shares now, and files of a worktree that has its own entry now, are never changed. A
// file that its owner moved behind a link only loses the entries of MCPScope. Where a link goes back to
// its place, later work cannot stay: the report names it. It has a sentence for everything that did not
// go back. A worktree that loses its own entry gets the config of its main repository, when that one is
// connected. When it left since the change, its entries do not come back with the files.
//
// A restore makes a backup of its own first. That one follows the same table: it takes the
// restore back, so the entry, the files, the servers and the keys come again.
//
// A change notes its plan in the backup before it starts, so a restore also takes back one that was
// stopped in the middle. Backups up to version 0.3 say only how things were before, and not what the
// change did. guess finds it out: a server came with the change if it was not in the old settings and
// is in one of the config files that the change read. A server left a global config if it was in the
// saved text, is missing now, and is one of those that MCPScope could answer for then.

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
	served  bool                // MCPScope keeps the files of the folder up to date now
	leaves  bool                // this is a disconnect with removal, so no entry comes back
	keeps   map[string][]string // see writer
	folders []string            // of these repositories and their worktrees
	files   []*BackedUpItem     // of these folders: they go back
	asLeft  []string            // paths of files that are still as the change left them
	rest    map[string][]byte   // the text of files that nobody changed since the change or since the backup, by path
	cleaned map[string][]string // keys of the entries that this restore took out of the config files at first, by path
	guessed bool                // the backup does not say what the change did
	inPlace []string            // paths that have what the backup has
	notes   map[string]string   // sentences for the report, by path
	covered []string            // later work in a place that is a link again: only the undo has it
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
func Restore(stateDir, backupID string) (*RestoreReport, error) {
	r, err := newRestoration(stateDir, backupID)
	if err != nil {
		return nil, err
	}
	run := r.run
	if vault := r.rec.item("vault"); vault != nil {
		run = func() error { return r.withKeyStore(vault) }
	}
	// The manifest lock comes first, as in an import, so that the two cannot wait for each other.
	if m := r.rec.item("manifest"); m != nil {
		inner := run
		run = func() error { return manifest.WithLock(m.OriginalPath, inner) }
	}
	if err := run(); err != nil {
		return nil, err
	}
	return r.rep, nil
}

// newRestoration returns a restore that has not begun. Its run needs the lock of the settings.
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
		notes: map[string]string{}, globals: map[string]takenEntries{}, rest: map[string][]byte{}, cleaned: map[string][]string{},
	}, nil
}

// withKeyStore holds the lock of the key store. A store that cannot be read stays as it is, and
// everything else can still go back.
func (r *restoration) withKeyStore(vault *BackedUpItem) error {
	store, err := oauth.NewStore(r.state)
	if err == nil {
		r.live, err = oauth.NewStore(r.state)
	}
	started := false
	if err == nil {
		err = store.WithWriteLock(func(w *oauth.Writer) error {
			started = true
			if w.Path() == vault.OriginalPath {
				r.keys = w
			}
			return r.run()
		})
	}
	if started || errors.Is(err, oauth.ErrBusy) { // the store of a command that is at work is not damaged
		return err
	}
	r.skip("MCPScope cannot read its key store, so all keys stay in it.")
	return oauth.WithVaultLock(filepath.Dir(vault.OriginalPath), r.run)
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
	r.planFiles()
	undo := BackupRecord{Kind: "restore", RestoreOf: r.rec.ID, RepoSlug: r.rec.RepoSlug, RepoPath: r.rec.RepoPath, ManifestPath: r.rec.ManifestPath}
	id, err := withBackup(r.state, undo, r.capture, r.apply)
	if err != nil {
		return fmt.Errorf("the restore failed: %w", err)
	}
	r.rep.UndoBackupID = id
	for _, where := range r.covered {
		r.skip("%s came later. That place is a link again, so only the backup of this restore has it now. To take the restore back, run: mcpscope restore %s", where, id)
	}
	if r.rec.RepoPath != "" && r.next != nil {
		keeper, blocked := handBack(r.next, realPath(r.rec.RepoPath), r.repos[0].slug, renderer.Options{StateDir: r.state})
		for _, f := range blocked {
			r.skip("%s", withRepair(fmt.Sprintf("%s does not have the servers of %s, because %s.", renderer.Tilde(f.Path), keeper, f.Reason), f.Repair))
		}
	}
	r.rep.RemovedPaths = slices.DeleteFunc(r.rep.RemovedPaths, func(path string) bool {
		_, err := os.Lstat(path)
		return err == nil // the saved file took its place
	})
	for _, path := range sortedKeys(r.notes) {
		r.skip("%s", r.notes[path])
	}
	r.nameLost()
	return nil
}

// capture saves everything that the restore can touch.
func (r *restoration) capture(c *change) error {
	if item := r.rec.item("manifest"); item != nil {
		if err := c.save("manifest", "", item.OriginalPath); err != nil {
			return err
		}
	}
	if r.next != nil {
		if err := c.plan(r.next); err != nil {
			return err
		}
	}
	if r.keys != nil {
		if err := c.save("vault", "", r.keys.Path()); err != nil {
			return err
		}
	}
	for i := range r.rec.Items {
		item := &r.rec.Items[i]
		if item.Kind == "exclude" || item.Kind == "receipt" || r.globals[item.OriginalPath].any() {
			if err := c.save(item.Kind, item.Vendor, item.OriginalPath); err != nil {
				return err
			}
		}
	}
	if err := r.planGlobals(c); err != nil {
		return err
	}
	for _, item := range r.files {
		kind := item.Kind
		if kind == "referent" {
			kind = "legacy"
		}
		if err := c.save(kind, item.Vendor, item.OriginalPath); err != nil {
			return err
		}
		if err := r.planFile(c, item); err != nil {
			return err
		}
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
	return nil
}

// planGlobals notes in the backup what the restore is going to do in the global configs. After a stop,
// nothing else would tell which servers came back into them.
func (r *restoration) planGlobals(c *change) error {
	for i := range r.rec.Items {
		item := &r.rec.Items[i]
		entries := r.globals[item.OriginalPath]
		if !entries.any() {
			continue
		}
		saved, err := item.content(r.bundle)
		if err != nil {
			return err
		}
		undo, f := c.at(item.OriginalPath), item.config()
		now, err := undo.content(c.bundle)
		if err != nil {
			return err
		}
		if text, _, err := f.takeBack(saved, now, entries); err == nil {
			undo.note(f, now, text) // else putGlobalsBack says why the file stays
		}
	}
	return nil
}

// apply makes the restore. The files can have the access token, so the lines that hide them from Git
// come before them and go after them. The records of what MCPScope wrote change while its entries are out of
// the files. So at each moment, all of its entries that are there are known.
func (r *restoration) apply() error {
	return inOrder(slices.Concat(
		[]func() error{r.cleanRepos, r.hideFiles, r.putReceiptsBack}, r.fileSteps(),
		[]func() error{r.putGlobalsBack, r.putKeysBack, r.saveSettings, r.writeEntries, r.cleanStray, r.showFiles, r.markRestored},
	)...)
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
	r.served = repo.slug != "" || renderer.KeptBy(r.now, dir) != ""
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

// cleanRepos takes out what MCPScope has in the files now.
func (r *restoration) cleanRepos() error {
	before := map[configFile][]byte{}
	for i := range r.rec.Items {
		item := &r.rec.Items[i]
		if _, global := r.globals[item.OriginalPath]; global || item.isConfig() && slices.Contains(r.files, item) {
			before[item.config()], _ = readFile(item.OriginalPath) // without it nothing can go out of it
		}
	}
	defer func() {
		for f, text := range before {
			r.noteCleaned(f, text)
		}
	}()
	for _, repo := range r.repos {
		if repo.keeper != "" {
			if err := renderer.TakeReceipts(repo.settings, repo.keeper, repo.slug, renderer.Options{StateDir: r.state}); err != nil {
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
		leave := func(dir, agent string) bool { return !r.cleans(dir, agent) }
		rep, err := renderer.CleanAgents(repo.settings, repo.slug, renderer.Agents, renderer.Options{StateDir: r.state, Leave: leave})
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
	note, said := r.notes[a.Path]
	if !said {
		note = renderer.Tilde(a.Path) + ": " + a.Detail + "."
	} else if hasEntries && !strings.Contains(note, still) {
		note += still
	}
	r.notes[a.Path] = withRepair(note, a.Repair)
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
		if err := renderer.PutReceiptsBack(repo.settings, repo.slug, name, saved, back, renderer.Options{StateDir: r.state}); err != nil {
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
// the entries that it is about come back.
func (r *restoration) recordGoesBack(key, folder string) bool {
	if strings.HasSuffix(key, "#"+folder) { // it is about Claude Code's own settings
		return len(r.globals) > 0 && r.cleans(folder, "claude")
	}
	if path := realPath(key); r.globals[path].any() || len(r.cleaned[path]) > 0 && path != key { // it is behind a link of the owner
		return true
	}
	return slices.ContainsFunc(r.files, func(item *BackedUpItem) bool {
		return key == item.OriginalPath || within([]string{item.OriginalPath}, key)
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
	saved := item.file()
	old := saved.EntryType == "file" && sameManifest(r.next, r.before)
	if old && saved.sameAs(now) || !old && now.EntryType == "file" && sameManifest(r.next, r.now) {
		return nil
	}
	r.rep.RestoredItems = append(r.rep.RestoredItems, item.OriginalPath)
	if old {
		return item.putTextBack(r.bundle, now, text)
	}
	return manifest.Save(item.OriginalPath, r.next)
}

// writeEntries writes the config of an entry that is back. Its worktrees can be others now.
func (r *restoration) writeEntries() error {
	for _, repo := range r.repos {
		if repo.entry == "" {
			continue
		}
		rep, err := renderer.Render(r.next, renderer.Options{RepoFilter: repo.entry, EnsureExclude: true, StateDir: r.state})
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
// date. A worktree had them from its main repository, and that one left since the change. Or an earlier disconnect left
// them, and this one is to remove them.
func (r *restoration) cleanStray() error {
	dir := realPath(r.rec.RepoPath)
	if r.rec.RepoPath == "" || r.next == nil || connectedAt(r.next, dir) != "" || renderer.KeptBy(r.next, dir) != "" {
		return nil
	}
	keeper := renderer.KeptBy(r.before, dir)
	if keeper == "" && !r.leaves {
		return nil
	}
	rep, err := renderer.CleanAgents(r.repos[0].settings, r.repos[0].slug, renderer.Agents, renderer.Options{StateDir: r.state})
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
		if !r.leaves && (a.Status == "removed" || a.Status == "updated") {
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

// hideFiles brings back the lines of .git/info/exclude that hid MCPScope's files from Git and that are
// gone since then. No file comes back with the access token before its line is there.
func (r *restoration) hideFiles() error {
	err := r.eachExclude(func(item *BackedUpItem, had, ours []string, _ string) error {
		lost := slices.DeleteFunc(ours, func(line string) bool { return !slices.Contains(had, line) })
		_, err := renderer.AddExcludeLines(item.OriginalPath, lost...)
		return err
	})
	for _, item := range r.files {
		if saved, _ := item.content(r.bundle); err == nil && item.isConfig() && renderer.HasToken(saved) {
			var path, line string
			if path, line, err = renderer.ExcludeFile(item.folder(), item.Vendor); err == nil {
				_, err = renderer.AddExcludeLines(path, line)
			}
		}
	}
	return err
}

// showFiles removes the lines that the change added, unless something still needs them.
func (r *restoration) showFiles() error {
	settings := r.next
	if settings == nil {
		settings = r.now
	}
	return r.eachExclude(func(item *BackedUpItem, had, ours []string, dir string) error {
		added := slices.DeleteFunc(ours, func(line string) bool { return slices.Contains(had, line) })
		if _, err := renderer.DropExcludeLines(settings, item.OriginalPath, dir, added, r.state); err != nil {
			return err
		}
		now, raw, err := describe(item.OriginalPath)
		if err != nil || item.EntryType == "symlink" || now.EntryType != "file" || item.sameAs(now) || !slices.Equal(lineSet(raw), had) {
			return err // a link of the user stays, before the change and after it
		}
		return item.putBack(r.bundle, now) // only the order or the layout differs
	})
}

// eachExclude goes through the files with the exclude lines of the repositories. had are the lines at
// the time of the backup, ours those that hide files of MCPScope, and dir is one of the folders.
func (r *restoration) eachExclude(do func(item *BackedUpItem, had, ours []string, dir string) error) error {
	for i := range r.rec.Items {
		item := &r.rec.Items[i]
		if _, err := os.Stat(filepath.Dir(filepath.Dir(item.OriginalPath))); item.Kind != "exclude" || err != nil {
			continue // the repository is gone
		}
		saved, err := item.content(r.bundle)
		if err != nil {
			return err
		}
		var ours []string
		root := ""
		for _, repo := range r.repos {
			for _, dir := range repo.folders {
				for _, agent := range renderer.Agents {
					if path, line, err := renderer.ExcludeFile(dir, agent); err == nil && path == item.OriginalPath {
						ours, root = append(ours, line, renderer.TempLine), dir
					}
				}
			}
		}
		if err := do(item, lineSet(saved), ours, root); err != nil {
			return err
		}
	}
	return nil
}

func lineSet(text []byte) []string {
	var lines []string
	for _, line := range strings.Split(string(text), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	slices.Sort(lines)
	return slices.Compact(lines)
}

func (r *restoration) markRestored() error {
	if r.rec.RestoreOf != "" { // that restore is taken back now
		if first, err := readReceipt(r.state, r.rec.RestoreOf); err == nil {
			first.RestoredAt = ""
			if err := saveReceipt(filepath.Join(backupsRoot(r.state), first.ID), first); err != nil {
				return err
			}
		}
	}
	r.rec.RestoredAt = time.Now().UTC().Format(time.RFC3339)
	return saveReceipt(r.bundle, r.rec)
}
