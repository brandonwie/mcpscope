package migrate

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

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
//	(never deleted)       goes back, or away if it                              the new folder is in
//	                      was new. All others stay.                             use.
//	servers in it         A server that the change added goes away, unless a    Stay.
//	                      repository uses it or it changed. A server that the
//	                      old entry needs comes back. An agent that the change
//	                      added to a server goes away, unless another
//	                      repository needs it.
//	files of the          Go back, with their         Not touched.              Go back to the links,
//	repository            receipts, if the change                               with the files behind
//	                      touched them. Servers that                            them, in repositories
//	                      came later stay in them.                              that are connected now.
//	                      A file that was not there
//	                      loses the entries of
//	                      MCPScope. It stays if its
//	                      owner uses it now, and so
//	                      does a folder that is
//	                      there again. The old entry
//	                      is written again, so that
//	                      new worktrees get it too.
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
// Files that Git shares now, files behind a link, and files of a worktree that has its own entry
// now are never changed. Where a link goes back to its place, later servers cannot stay: the report
// names them. It has a sentence for everything that did not go back. A worktree that loses its own
// entry gets the config of its main repository, when that one is connected.
//
// A restore makes a backup of its own first. That one follows the same table: it takes the
// restore back, so the entry, the files, the servers and the keys come again.
//
// A change notes its plan in the backup before it starts, so a restore also takes back one that was
// stopped in the middle. Backups up to version 0.3 say only how things were before, not what the
// change did, and so does one of an import that was stopped. guess finds it out: a server came with
// the change if it was not in the old settings and is in one of the config files that the change
// read. A server left a global config if it was in the saved text, is missing now, and is one of
// those that MCPScope could answer for then.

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
	cleaned map[string][]string     // keys of the entries that this restore took out of them at first
	repos   []restoredRepo
	folders []string          // of these repositories and their worktrees
	files   []*BackedUpItem   // of these folders: they go back
	asLeft  []string          // paths of files that are still as the change left them
	inPlace []string          // paths that are as the backup has them
	notes   map[string]string // sentences for the report, by path
	covered []string          // later servers in a place that is a link again: only the undo has them
}

// takenEntries are the servers that the change took out of a global config, or put into it.
type takenEntries struct{ removed, added []EntryRef }

func (t takenEntries) any() bool { return len(t.removed)+len(t.added) > 0 }

// restoredRepo is a repository whose config files go back.
type restoredRepo struct {
	settings *manifest.Manifest // to clean it with: these have an entry for it
	slug     string             // its name there
	keeper   string             // the repository that keeps this worktree up to date now, or ""
	clean    []string           // agents that lose the entries of MCPScope first
	entry    string             // its name after the restore when its entry is written again
}

// Restore takes back the change behind a backup, as the table above says. Everything goes back or
// nothing: after an error, all is as it was before the restore.
func Restore(stateDir, backupID string) (*RestoreReport, error) {
	if stateDir == "" {
		stateDir = manifest.DefaultStateDir()
	}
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
	rec, err := readReceipt(stateDir, backupID)
	if err != nil {
		return nil, err
	}
	return &restoration{
		rec: rec, state: stateDir, bundle: filepath.Join(backupsRoot(stateDir), backupID),
		rep:   &RestoreReport{BackupID: backupID, RestoredItems: []string{}, RemovedPaths: []string{}, Skipped: []string{}},
		gone:  map[string]manifest.ServerConfig{},
		back:  map[string]manifest.ServerConfig{},
		notes: map[string]string{}, globals: map[string]takenEntries{}, cleaned: map[string][]string{},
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
		handBack(r.next, realPath(r.rec.RepoPath), r.repos[0].slug, renderer.Options{StateDir: r.state})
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
		c.at(item.OriginalPath).AfterSHA256 = item.sum() // the plan, for a restore that fails or stops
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
		undo := c.at(item.OriginalPath)
		now, err := undo.content(c.bundle)
		if err != nil {
			return err
		}
		if text, _, err := takeBack(item.OriginalPath, saved, now, entries.removed, entries.added); err == nil {
			undo.noteGlobal(now, text) // else putGlobalsBack says why the file stays
		}
	}
	return nil
}

// apply makes the restore. The files can have the access token, so the lines that hide them from Git
// come before them and go after them.
func (r *restoration) apply() error {
	return inOrder(
		r.cleanRepos, r.hideFiles, r.putFilesBack, r.putReceiptsBack, r.putGlobalsBack, r.putKeysBack,
		r.saveSettings, r.writeEntries, r.showFiles, r.markRestored,
	)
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
			agents := r.agents(func(item *BackedUpItem) bool { return slices.Contains(folders, item.folder()) })
			if len(agents) > 0 {
				r.repos = append(r.repos, restoredRepo{settings: r.now, slug: slug, clean: agents})
				r.folders = append(r.folders, folders...)
			}
		}
		return
	}
	dir := realPath(r.rec.RepoPath)
	repo := restoredRepo{settings: r.now, slug: connectedAt(r.now, dir), entry: connectedAt(r.next, dir)}
	if repo.slug == "" { // MCPScope can still have entries there
		repo.keeper = renderer.KeptBy(r.now, dir)
		repo.settings, repo.slug = cloneManifest(r.now), freeName(r.now, r.state, r.rec.RepoSlug, dir)
		old := r.after.Repos[connectedAt(r.after, dir)]
		repo.settings.Repos[repo.slug] = manifest.RepoConfig{Path: manifest.ContractHome(dir), Worktrees: old.Worktrees, Vendors: renderer.Agents}
	}
	saved := r.agents(func(*BackedUpItem) bool { return true })
	for _, agent := range renderer.Agents {
		if slices.Contains(saved, agent) || !slices.Contains(r.next.Repos[repo.entry].Vendors, agent) {
			repo.clean = append(repo.clean, agent)
		}
	}
	r.repos = append(r.repos, repo)
	r.folders = append(r.folders, dir)
	r.folders = append(r.folders, renderer.Folders(repo.settings, repo.slug)...)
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
			r.repos = append(r.repos, restoredRepo{settings: r.next, slug: slug, entry: slug})
		}
	}
}

// agents returns the agents that have such config files in the backup.
func (r *restoration) agents(wanted func(*BackedUpItem) bool) (agents []string) {
	for i := range r.rec.Items {
		item := &r.rec.Items[i]
		if item.Kind == "repo_stub" && !slices.Contains(agents, item.Vendor) && wanted(item) {
			agents = append(agents, item.Vendor)
		}
	}
	return agents
}

// folder returns the folder of the repository or worktree that a config file belongs to.
func (item *BackedUpItem) folder() string {
	depth := map[string]int{"claude": 1, "codex": 1, "opencode": 2, "agy": 3}[item.Vendor]
	switch base := filepath.Base(item.OriginalPath); {
	case item.Vendor == "codex" && base == "config.toml", item.Vendor == "agy" && filepath.Ext(base) == ".json":
		depth++
	}
	dir := item.OriginalPath
	for range depth {
		dir = filepath.Dir(dir)
	}
	return dir
}

// goesBack reports whether the restore puts a file of a repository back. A file that stays gets
// a sentence in the report.
func (r *restoration) goesBack(item *BackedUpItem) bool {
	switch item.Kind {
	case "legacy":
		if r.rec.RepoPath == "" && !within(r.folders, item.OriginalPath) {
			return false
		}
	case "repo_stub", "foreign_plugin":
	default:
		return false
	}
	now, _, err := describe(item.OriginalPath)
	if err == nil && r.isAsLeft(item, now) {
		r.asLeft = append(r.asLeft, item.OriginalPath)
	}
	if item.Kind == "legacy" || r.now == nil { // without settings, a backup is only about its files
		return true
	}
	if err == nil && item.sameAs(now) {
		_, gone := os.Stat(item.folder()) // then MCPScope still has to know what it wrote there
		return gone == nil
	}
	if item.AfterSHA256 != "" && item.AfterSHA256 == item.sum() {
		return false // the change did not touch it, so that is later work
	}
	if err == nil && r.madeAgain(item, now) {
		return false
	}
	about, reason := r.obstacle(item)
	if reason != "" {
		r.notes[about] = reason
	}
	return about == ""
}

// isAsLeft reports whether a file is still as the change left it. One that was stopped could not note that.
func (r *restoration) isAsLeft(item *BackedUpItem, now BackedUpItem) bool {
	return now.sum() != "" && (now.sum() == item.AfterSHA256 || !r.rec.Finished() && renderer.Wrote(r.state, item.OriginalPath, r.known))
}

// madeAgain reports whether somebody made a saved folder again after the change, such as B3 its plugin.
// That is later work. A folder of MCPScope gets its files back one by one, so it needs no sentence.
func (r *restoration) madeAgain(item *BackedUpItem, now BackedUpItem) bool {
	path := item.OriginalPath
	if item.EntryType != "dir" || now.EntryType == "absent" || slices.Contains(r.asLeft, path) {
		return false
	}
	if slices.ContainsFunc(r.rec.Items, func(file BackedUpItem) bool { return within([]string{path}, file.OriginalPath) }) {
		return now.EntryType == "dir"
	}
	r.notes[path] = renderer.Tilde(path) + " is there again, so it stays as it is now."
	return true
}

// behindLink reports whether what a saved link leads to goes back with it: when it is gone, or when it
// is in a folder where old versions of MCPScope kept their files. Anything else belongs to the owner,
// who can use it in other places too, and no change touched it.
func (r *restoration) behindLink(item *BackedUpItem) bool {
	if item.Referent == nil {
		return false
	}
	path := item.Referent.OriginalPath
	if _, err := os.Lstat(path); err != nil {
		return true
	}
	ours := []string{realPath("~/.local/state/mcpscope/rendered"), realPath(filepath.Join(r.state, "rendered"))}
	for _, dir := range append(slices.Clone(r.folders), realPath(item.folder())) {
		ours = append(ours, filepath.Join(dir, ".local", "mcpscope"))
	}
	return within(ours, path)
}

// within reports whether a path is below one of the folders.
func within(folders []string, path string) bool {
	return slices.ContainsFunc(folders, func(dir string) bool { return strings.HasPrefix(path, dir+"/") })
}

// obstacle says what is in the way of a config file and why it cannot go back. about is empty when
// nothing is, and reason when nobody has to know.
func (r *restoration) obstacle(item *BackedUpItem) (about, reason string) {
	path, dir := item.OriginalPath, item.folder()
	if r.otherOwner(dir) != "" {
		return dir, "" // the renderer writes the files there, when it is still connected: see planRepos
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return dir, renderer.Tilde(dir) + " is gone, so its files did not come back."
	}
	if owner := connectedAt(r.now, dir); owner != "" && r.rec.RepoPath != "" && dir != realPath(r.rec.RepoPath) {
		return dir, fmt.Sprintf("%s has an entry of its own now, so its files stay as they are.", renderer.Tilde(dir))
	}
	if r.rec.RepoPath == "" && !slices.Contains(r.folders, dir) {
		return dir, renderer.Tilde(dir) + " is not connected now, so its files stay as they are."
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return path, err.Error()
	}
	for parent := filepath.Dir(rel); parent != "."; parent = filepath.Dir(parent) {
		at := filepath.Join(dir, parent)
		fi, err := os.Lstat(at)
		if err != nil || fi.IsDir() || r.linkGoesAway(at) {
			continue
		}
		if item.EntryType == "absent" {
			return path, "" // nothing has to come back, and a file behind a link is not ours
		}
		kind := "link"
		if fi.Mode().IsRegular() {
			kind = "file"
		}
		return path, fmt.Sprintf("%s did not come back, because %s is a %s now.", renderer.Tilde(path), renderer.Tilde(at), kind)
	}
	if _, err := os.Lstat(path); err == nil { // else there is nothing that Git could see change
		if tracked, _ := renderer.GitTracked(dir, rel); tracked {
			return path, fmt.Sprintf("%s stays as it is, because Git shares it now.", renderer.Tilde(path))
		}
	}
	if item.EntryType == "file" {
		saved, _ := item.content(r.bundle)
		if why := renderer.Exposes(dir, item.Vendor, saved); why != "" {
			return path, fmt.Sprintf("%s did not come back, because it has the access token of MCPScope in it, and Git would see that: %s.", renderer.Tilde(path), why)
		}
	}
	if item.EntryType == "symlink" {
		entries, _ := os.ReadDir(path)
		for _, e := range entries {
			if !slices.Contains(ownFiles[item.Vendor], e.Name()) {
				return path, fmt.Sprintf("%s did not become a link to %s again, because there are other files in it now.", renderer.Tilde(path), renderer.Tilde(item.SymlinkTarget))
			}
		}
	}
	return "", ""
}

// otherOwner returns the folder of another repository that a folder belonged to before the change,
// itself or as a worktree, or "". The backup of the change has files of it only when a server opened
// there for an agent.
func (r *restoration) otherOwner(dir string) string {
	own := realPath(r.rec.RepoPath)
	if r.rec.RepoPath == "" || dir == own {
		return ""
	}
	owner := connectedAt(r.before, dir)
	if place, err := gitrepo.Locate(dir); owner == "" && err == nil {
		owner = connectedAt(r.before, place.Main)
	}
	if folder := repoFolder(r.before.Repos[owner]); owner != "" && folder != own {
		return folder
	}
	return ""
}

// linkGoesAway reports whether the backup has a real folder where a link is now.
func (r *restoration) linkGoesAway(path string) bool {
	return slices.ContainsFunc(r.rec.Items, func(item BackedUpItem) bool { return item.OriginalPath == path && item.EntryType == "dir" })
}

// cleanRepos takes out what MCPScope has in the files now.
func (r *restoration) cleanRepos() error {
	before := map[string][]byte{}
	for path := range r.globals {
		before[path], _ = os.ReadFile(path) // without it nothing can go out of it
	}
	defer func() {
		for path, text := range before {
			now, _ := os.ReadFile(path)
			gone, _ := compareGlobals(path, text, now)
			for _, e := range gone {
				r.cleaned[path] = append(r.cleaned[path], e.key())
			}
		}
	}()
	for _, repo := range r.repos {
		if repo.keeper != "" {
			if err := renderer.TakeReceipts(repo.settings, repo.keeper, repo.slug, renderer.Options{StateDir: r.state}); err != nil {
				return err
			}
		}
		if len(repo.clean) == 0 {
			continue
		}
		rep, err := renderer.CleanAgents(repo.settings, repo.slug, repo.clean, renderer.Options{StateDir: r.state})
		if err != nil {
			return err
		}
		for _, a := range rep.Actions {
			switch {
			case a.Status == "replaced_link": // this restore puts the link back itself, if it was there before the change
			case a.Status == "removed":
				r.rep.RemovedPaths = append(r.rep.RemovedPaths, a.Path)
			case a.Status == "skipped_missing":
				r.notes[a.Path] = renderer.Tilde(a.Path) + " is gone, so its files did not come back. If somebody moved it, the entries of MCPScope are still in them."
			case a.Status == "kept", strings.HasPrefix(a.Status, "refused"):
				r.notes[a.Path] = fmt.Sprintf("%s: %s.", renderer.Tilde(a.Path), a.Detail)
			}
		}
	}
	return nil
}

// planFiles lists the files that go back. Folders and links come first, because files can belong
// into them.
func (r *restoration) planFiles() {
	for i := range r.rec.Items {
		if item := &r.rec.Items[i]; r.goesBack(item) {
			r.files = append(r.files, item)
			if r.behindLink(item) {
				r.files = append(r.files, item.Referent)
			}
		}
	}
	rank := map[string]int{"dir": -2, "symlink": -1}
	slices.SortStableFunc(r.files, func(a, b *BackedUpItem) int { return rank[a.EntryType] - rank[b.EntryType] })
}

func (r *restoration) putFilesBack() error {
	for _, item := range r.files {
		if err := r.putFileBack(item); err != nil {
			return renderer.FileError(item.OriginalPath, err)
		}
	}
	return nil
}

func (r *restoration) putFileBack(item *BackedUpItem) error {
	path := item.OriginalPath
	now, text, err := describe(path)
	if err != nil {
		return err
	}
	var later []globalEntry
	if !item.sameAs(now) {
		// A folder was as the change left it when the restore began. Since then cleanRepos can have taken files out.
		mine := item.Kind != "repo_stub" && now.EntryType != "dir" || slices.Contains(r.asLeft, path)
		if item.EntryType == "absent" && !mine {
			if _, said := r.notes[path]; !said {
				r.notes[path] = renderer.Tilde(path) + " stays, because it has other content now."
				if now.EntryType != "dir" && (r.next == nil || r.writer(item.folder(), item.Vendor) == "") {
					r.notes[path] += " The entries of MCPScope are out of it."
				}
			}
			return nil
		}
		if later, err = r.laterServers(item, now, text); err != nil {
			return err
		}
		if err := item.putBack(r.bundle, now); err != nil {
			return err
		}
		if item.EntryType == "absent" {
			r.rep.RemovedPaths = append(r.rep.RemovedPaths, path)
		} else {
			r.rep.RestoredItems = append(r.rep.RestoredItems, path)
		}
	}
	delete(r.notes, path)
	r.inPlace = append(r.inPlace, path)
	if item.EntryType == "symlink" { // the file behind it is not ours to change
		for _, e := range later {
			r.covered = append(r.covered, e.Name+" in "+renderer.Tilde(path))
		}
		return nil
	}
	return r.keep(path, later)
}

// laterServers returns the servers that somebody put into a file of a repository after the change.
// text is the file now, without the entries of MCPScope. A link can also lead to the folder of the file.
func (r *restoration) laterServers(item *BackedUpItem, now BackedUpItem, text []byte) ([]globalEntry, error) {
	linked := item.EntryType == "symlink" && now.EntryType != "symlink"
	if item.Kind != "repo_stub" || item.EntryType != "file" && !linked || slices.Contains(r.asLeft, item.OriginalPath) {
		return nil, nil
	}
	path := item.OriginalPath
	saved, err := item.content(r.bundle)
	if name := serverFile[item.Vendor]; now.EntryType == "dir" && name != "" {
		path = filepath.Join(path, name)
		if text, err = readFile(path); err == nil && item.Referent != nil {
			saved, err = readFile(filepath.Join(r.bundle, item.Referent.SnapshotRel, name))
		}
	}
	if err != nil {
		return nil, err
	}
	old, err := parseGlobal(path, saved)
	if err != nil {
		return nil, nil // nothing can be added to such a file
	}
	was := old.byKey()
	_, others := compareGlobals(path, saved, text)
	return slices.DeleteFunc(others, func(e globalEntry) bool {
		_, known := was[e.key()]
		return known || slices.ContainsFunc(item.Added, func(a EntryRef) bool { return a.key() == e.key() && a.SHA256 == e.SHA256 })
	}), nil
}

// keep adds servers to a file that is back.
func (r *restoration) keep(path string, later []globalEntry) error {
	if len(later) == 0 {
		return nil
	}
	var notes []string
	err := editGlobal(path, func(text []byte) ([]byte, error) {
		g, err := parseGlobal(path, text)
		if err != nil {
			return nil, err
		}
		notes = nil
		for _, e := range later {
			if err := g.put(e, nil); err != nil {
				return nil, err
			}
			notes = append(notes, fmt.Sprintf("%s in %s came later, so it stays.", e.Name, renderer.Tilde(path)))
		}
		return g.bytes(), nil
	})
	r.notes[path] = strings.Join(notes, " ")
	return err
}

// putReceiptsBack tells the renderer again what is MCPScope's own in the files that are back.
func (r *restoration) putReceiptsBack() error {
	var saved [][]byte
	for i := range r.rec.Items {
		if item := &r.rec.Items[i]; item.Kind == "receipt" && item.EntryType == "file" {
			raw, err := item.content(r.bundle)
			if err != nil {
				return err
			}
			saved = append(saved, raw)
		}
	}
	back := func(path, folder string) bool {
		if folder != "" { // Claude Code's own settings for a folder
			return r.next != nil && !r.usesClaudeSettings(folder)
		}
		return slices.ContainsFunc(r.inPlace, func(p string) bool { return path == p || strings.HasPrefix(path, p+"/") })
	}
	for _, repo := range r.repos {
		name := repo.slug
		if repo.entry != "" {
			name = repo.entry
		}
		if err := renderer.PutReceiptsBack(repo.settings, repo.slug, name, saved, back, renderer.Options{StateDir: r.state}); err != nil {
			return err
		}
	}
	return nil
}

// writer returns the repository that writes the config of an agent in a folder after the restore,
// or "".
func (r *restoration) writer(dir, agent string) string {
	for slug, repo := range r.next.Repos {
		if slices.Contains(repo.Vendors, agent) && slices.Contains(renderer.Folders(r.next, slug), dir) {
			return slug
		}
	}
	return ""
}

// usesClaudeSettings reports whether a repository writes its entries for a folder into Claude
// Code's own settings after the restore.
func (r *restoration) usesClaudeSettings(dir string) bool {
	return renderer.UsesClaudeSettings(r.next.Repos[r.writer(dir, "claude")], dir)
}

// missing returns the servers of a saved global config that have to come back: those that the
// change took out, and those that this restore cleaned away. A repository that writes its entries
// there does so by itself. But without one, such as after a disconnect that left the files alone,
// also the entries of MCPScope come back.
func (r *restoration) missing(path string, saved []byte) (refs []EntryRef) {
	g, err := parseGlobal(path, saved)
	if err != nil {
		return nil
	}
	for _, e := range g.entries() {
		cleaned := slices.Contains(r.cleaned[path], e.key())
		if own := cleaned || e.leadsToMCPScope(); own && len(e.Object) > 1 && r.usesClaudeSettings(e.Object[1]) {
			continue
		}
		if cleaned || slices.ContainsFunc(r.globals[path].removed, func(ref EntryRef) bool { return ref.key() == e.key() }) {
			refs = append(refs, e.EntryRef)
		}
	}
	return refs
}

func (r *restoration) putGlobalsBack() error {
	for i := range r.rec.Items {
		item := &r.rec.Items[i]
		if _, ok := r.globals[item.OriginalPath]; !ok {
			continue
		}
		saved, err := item.content(r.bundle)
		if err != nil {
			return err
		}
		path := item.OriginalPath
		changed := len(r.cleaned[path]) > 0 // the entries of MCPScope went out of it at first
		entries := takenEntries{r.missing(path, saved), r.globals[path].added}
		if !entries.any() {
			if changed {
				r.rep.RestoredItems = append(r.rep.RestoredItems, path)
			}
			continue
		}
		var notes []string
		err = editGlobal(path, func(now []byte) (text []byte, err error) {
			text, notes, err = takeBack(path, saved, now, entries.removed, entries.added)
			changed = changed || err == nil && !bytes.Equal(text, now)
			return text, err
		})
		if errors.Is(err, errNoGlobal) {
			r.notes[path] = fmt.Sprintf("The servers of %s did not come back: %v.", renderer.Tilde(path), err)
			continue
		}
		if err != nil {
			return renderer.FileError(path, err)
		}
		if changed {
			r.rep.RestoredItems = append(r.rep.RestoredItems, path)
		}
		if len(notes) > 0 {
			r.notes[path] = strings.Join(notes, " ")
		}
	}
	return nil
}

func (r *restoration) saveSettings() error {
	item := r.rec.item("manifest")
	if r.next == nil {
		return nil
	}
	if sameManifest(r.next, r.before) && item.EntryType == "file" {
		now, _, err := describe(item.OriginalPath)
		if err != nil || item.sameAs(now) {
			return err
		}
		r.rep.RestoredItems = append(r.rep.RestoredItems, item.OriginalPath)
		return item.putBack(r.bundle, now) // word for word
	}
	if _, err := os.Stat(item.OriginalPath); err == nil && sameManifest(r.next, r.now) {
		return nil
	}
	r.rep.RestoredItems = append(r.rep.RestoredItems, item.OriginalPath)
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
			if strings.HasPrefix(a.Status, "refused") && !slices.Contains(r.inPlace, a.Path) {
				r.notes[a.Path] = fmt.Sprintf("%s: %s.", renderer.Tilde(a.Path), a.Detail)
			}
		}
	}
	return nil
}

// hideFiles brings back the lines of .git/info/exclude that hid MCPScope's files from Git and that are
// gone since then.
func (r *restoration) hideFiles() error {
	return r.eachExclude(func(item *BackedUpItem, had, ours []string, _ string) error {
		lost := slices.DeleteFunc(ours, func(line string) bool { return !slices.Contains(had, line) })
		_, err := renderer.AddExcludeLines(item.OriginalPath, lost...)
		return err
	})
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
		if err != nil || item.sameAs(now) || !slices.Equal(lineSet(raw), had) {
			return err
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
			for _, dir := range renderer.Folders(repo.settings, repo.slug) {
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
