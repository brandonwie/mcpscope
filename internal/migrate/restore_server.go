package migrate

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// serverRestore takes back the removal of a server, or a restore of one. The table in restore.go
// is about one folder. This is about one server in every repository:
//
//	manifest.json   The server and its switches go back. Everything else stays, also in the same
//	                repository. A repository that is connected under another name now gets its switch.
//	config files    A file that nobody changed since then goes back word for word. Every other one
//	                only gets the entry again, or loses it.
//	key store       The keys of the server go back. A sign-in that went away does not.
//
// A server that another repository uses by now, or that somebody changed, stays.
type serverRestore struct {
	*restoration
	name string
}

// RestoreBackup takes back the change behind a backup of any kind.
func RestoreBackup(stateDir, backupID string) (*RestoreReport, error) {
	if stateDir == "" {
		stateDir = manifest.DefaultStateDir()
	}
	rec, err := readReceipt(stateDir, backupID)
	if err != nil {
		return nil, err
	}
	settings := rec.item("manifest")
	if rec.Server == "" || settings == nil {
		return Restore(stateDir, backupID)
	}
	r := serverRestore{name: rec.Server, restoration: &restoration{
		rec: rec, state: stateDir, bundle: filepath.Join(backupsRoot(stateDir), backupID),
		rep:   &RestoreReport{BackupID: backupID, RestoredItems: []string{}, RemovedPaths: []string{}, Skipped: []string{}},
		gone:  map[string]manifest.ServerConfig{},
		back:  map[string]manifest.ServerConfig{},
		notes: map[string]string{},
	}}
	if err := manifest.WithLock(settings.OriginalPath, r.withKeys); err != nil {
		return nil, err
	}
	return r.rep, nil
}

// withKeys opens the key store and holds its lock, because a key of the server can come or go. A store
// that cannot be read stays as it is, and everything else can still go back.
func (r serverRestore) withKeys() (err error) {
	if r.rec.KeysRel == "" && !hasKeyStore(r.state) {
		return r.run()
	}
	if r.live, err = oauth.NewStore(r.state); err != nil {
		r.live = nil
		r.skip("MCPScope cannot read its key store, so all keys stay in it.")
		return r.run()
	}
	store, err := oauth.NewStore(r.state)
	if err != nil {
		return err
	}
	return store.WithWriteLock(func(w *oauth.Writer) error {
		r.keys = w
		return r.run()
	})
}

func (r serverRestore) run() error {
	if err := verifySnapshots(r.bundle, r.rec.restoreItems(false)); err != nil {
		return err
	}
	if err := r.plan(); err != nil {
		return err
	}
	rec := BackupRecord{Kind: "restore", RestoreOf: r.rec.ID, Server: r.name, ManifestPath: r.rec.ManifestPath}
	id, err := withBackup(r.state, rec, r.capture, func() error {
		for _, step := range []func() error{r.putFilesBack, r.putReceiptsBack, r.saveSettings, r.writeEntries} {
			if err := step(); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		err = r.changeKeys(id)
	}
	if err != nil {
		return fmt.Errorf("the restore failed: %w", err)
	}
	r.rep.UndoBackupID = id
	if err := r.markRestored(); err != nil {
		r.skip("The list of backups does not show this restore, because MCPScope cannot write into the backup: %v.", err)
	}
	r.reportAccount()
	for _, path := range sortedKeys(r.notes) {
		r.skip("%s", r.notes[path])
	}
	return nil
}

// plan works out the settings after the restore, and which files go back. It changes nothing.
func (r serverRestore) plan() (err error) {
	if r.before, r.after, err = r.rec.manifests(r.bundle); err != nil {
		return err
	}
	if r.now, err = manifest.Load(r.rec.item("manifest").OriginalPath); err != nil {
		return fmt.Errorf("nothing was restored, because MCPScope cannot read its settings now. `mcpscope doctor` says how to repair them: %w", err)
	}
	if r.after == nil {
		if err := r.guessAfter(); err != nil {
			return err
		}
	}
	_, had := r.before.Servers[r.name]
	if _, came := r.after.Servers[r.name]; !had && (!came || r.rec.Kind == "remove") {
		return fmt.Errorf("nothing was restored, because the backup %s does not have %s", r.rec.ID, r.name)
	}
	r.next = cloneManifest(r.now)
	if err := r.planServer(); err != nil {
		return err
	}
	if err := r.next.Validate(); err != nil {
		return fmt.Errorf("nothing was restored, because %s does not fit into the settings of today: %w", r.name, err)
	}
	r.planFiles()
	return nil
}

// guessAfter finds out how far a change came that was stopped in the middle. Only what the later
// settings say about this server can be from it.
func (r serverRestore) guessAfter() error {
	later, err := r.laterSettings()
	if err != nil {
		return err
	}
	r.after = cloneManifest(r.before)
	if delete(r.after.Servers, r.name); later.Servers[r.name].Transport != "" {
		r.after.Servers[r.name] = later.Servers[r.name]
	}
	for _, slug := range sortedKeys(r.after.Repos) {
		toggle, listed := later.Repos[slug].Servers[r.name]
		setSwitch(r.after, slug, r.name, toggle, listed)
	}
	return nil
}

// setSwitch puts a server on the list of a repository or takes it off. It leaves alone the list
// that other settings share with these.
func setSwitch(m *manifest.Manifest, slug, server string, toggle manifest.ServerToggle, listed bool) {
	repo := m.Repos[slug]
	servers := map[string]manifest.ServerToggle{}
	maps.Copy(servers, repo.Servers)
	if delete(servers, server); listed {
		servers[server] = toggle
	}
	repo.Servers = servers
	m.Repos[slug] = repo
}

// planServer takes back what the change did to the server and its switches.
func (r serverRestore) planServer() error {
	old, had := r.before.Servers[r.name]
	if !had {
		old = r.after.Servers[r.name]
	}
	today, there := r.now.Servers[r.name]
	switch {
	case there && !sameServer(today, old) && !had:
		r.skip("%s stays as it is, because it is another server now.", r.name)
		return nil
	case there && !sameServer(today, old):
		return r.taken(r.name, "there is another server called "+r.name+" now")
	case !there && had:
		if other := sameBrokerID(r.now, r.name, old); other != "" && !r.fits(old) {
			return r.taken(other, other+" has the address of "+r.name+" in MCPScope now")
		}
		r.next.Servers[r.name] = old
	}
	for _, slug := range usersOf(r.after, r.name) {
		if _, kept := r.before.Repos[slug].Servers[r.name]; !kept {
			if now := r.nameNow(r.after.Repos[slug]); now != "" {
				setSwitch(r.next, now, r.name, manifest.ServerToggle{}, false)
				r.repos = append(r.repos, restoredRepo{settings: r.next, slug: now, entry: now})
			}
		}
	}
	r.serversBack()
	if srv, there := r.next.Servers[r.name]; there && had {
		r.back[r.name] = srv // its keys go back too, also when somebody added the server again
	}
	for _, slug := range usersOf(r.before, r.name) {
		if _, kept := r.after.Repos[slug].Servers[r.name]; !kept {
			r.switchBack(slug)
		}
	}
	return nil
}

// sameServer reports whether two settings lead to the same server.
func sameServer(a, b manifest.ServerConfig) bool {
	return a.Transport == b.Transport && urlsEquivalent(a.URL, b.URL) && a.Command == b.Command && slices.Equal(a.Args, b.Args)
}

func (r serverRestore) taken(name, reason string) error {
	return fmt.Errorf("nothing was restored, because %s. If you do not need that one, remove it first with: mcpscope remove %s", reason, name)
}

// fits reports whether the settings of today can take the server again.
func (r serverRestore) fits(srv manifest.ServerConfig) bool {
	m := cloneManifest(r.now)
	m.Servers[r.name] = srv
	return m.Validate() == nil
}

// nameNow returns the name of a repository today, or "" when it is not connected.
func (r serverRestore) nameNow(repo manifest.RepoConfig) string {
	return connectedAt(r.now, repoFolder(repo))
}

func (r serverRestore) switchBack(slug string) {
	toggle := r.before.Repos[slug].Servers[r.name]
	now := r.nameNow(r.before.Repos[slug])
	if now == "" {
		r.skip("%s is not connected any more, so it did not get %s back.", slug, r.name)
		return
	}
	repo := r.next.Repos[now]
	if _, listed := repo.Servers[r.name]; listed { // somebody turned it on again
		return
	}
	if toggle.EffectiveExposure() == "gateway" && !worksLive(r.next.Servers[r.name], repo.Vendors) {
		toggle.Exposure = ""
		r.skip("%s goes to new sessions in %s now and not live, because the settings changed.", r.name, now)
	}
	setSwitch(r.next, now, r.name, toggle, true)
	r.repos = append(r.repos, restoredRepo{settings: r.next, slug: now, entry: now})
}

// planFiles finds the repositories whose files have to change, and the files that can go back as
// they were.
func (r serverRestore) planFiles() {
	touched := func(folders []string) bool {
		return slices.ContainsFunc(r.rec.Items, func(item BackedUpItem) bool {
			return item.Kind == "repo_stub" && slices.Contains(folders, item.folder())
		})
	}
	for _, slug := range sortedKeys(r.next.Repos) {
		folders := renderer.Folders(r.next, slug)
		known := slices.ContainsFunc(r.repos, func(repo restoredRepo) bool { return repo.slug == slug })
		if !known && !touched(folders) {
			continue
		}
		if !known { // the change was stopped, or the switch is the same by now
			r.repos = append(r.repos, restoredRepo{settings: r.next, slug: slug, entry: slug})
		}
		r.folders = append(r.folders, folders...)
	}
	for i := range r.rec.Items {
		item := &r.rec.Items[i]
		if item.Kind != "repo_stub" || item.EntryType != "file" || !slices.Contains(r.folders, item.folder()) || !r.goesBack(item) {
			continue
		}
		if now, _, err := describe(item.OriginalPath); err == nil && now.SHA256 != "" && now.SHA256 == item.AfterSHA256 {
			r.files = append(r.files, item)
		}
	}
}

// capture saves everything that the restore can touch.
func (r serverRestore) capture(c *change) error {
	if err := c.save("manifest", "", r.rec.item("manifest").OriginalPath); err != nil {
		return err
	}
	if srv, goes := r.gone[r.name]; goes && r.keys != nil {
		if err := c.saveKeys(r.keys, keysOf(srv, r.next)); err != nil {
			return err
		}
	}
	for _, repo := range r.repos {
		if err := c.savePlaces(r.next, repo.slug, r.next.Repos[repo.slug].Vendors, renderer.Options{StateDir: r.state}); err != nil {
			return err
		}
	}
	return nil
}

// changeKeys brings the keys of the server back, or deletes them when the server goes away again. This is
// the last step and one write, so an error leaves the key store as it was, and everything else goes back.
func (r serverRestore) changeKeys(id string) error {
	if r.keys == nil {
		return nil
	}
	gone := func(oauth.TokenRecord) bool { return false }
	if srv, goes := r.gone[r.name]; goes {
		gone = keysOf(srv, r.next)
	}
	var back []oauth.TokenRecord
	if srv, comes := r.back[r.name]; comes && r.rec.KeysRel != "" {
		// When the key store has another key for itself by now, nothing comes back: see reportAccount.
		saved, _ := r.keys.Extracted(filepath.Join(r.bundle, r.rec.KeysRel))
		uses := keysOf(srv, emptyManifest(r.next.Broker))
		back = slices.DeleteFunc(saved, func(rec oauth.TokenRecord) bool { return !uses(rec) })
	}
	if err := r.keys.Swap(gone, back); err != nil {
		return rollbackError(r.state, id, fmt.Errorf("cannot write the key store: %w", err))
	}
	return nil
}

// writeEntries brings all other config files of these repositories in line with the settings.
func (r serverRestore) writeEntries() error {
	for _, repo := range r.repos {
		rep, err := renderer.Render(r.next, renderer.Options{RepoFilter: repo.slug, EnsureExclude: true, StateDir: r.state})
		if err != nil {
			return err
		}
		for _, a := range rep.Actions {
			switch {
			case a.Status == "updated":
				r.rep.RestoredItems = append(r.rep.RestoredItems, a.Path)
			case a.Status == "removed":
				r.rep.RemovedPaths = append(r.rep.RemovedPaths, a.Path)
			case strings.HasPrefix(a.Status, "refused") && !slices.Contains(r.inPlace, a.Path):
				r.notes[a.Path] = fmt.Sprintf("%s: %s.", renderer.Tilde(a.Path), a.Detail)
			}
		}
	}
	return nil
}

// reportAccount says what the server needs before it works again.
func (r serverRestore) reportAccount() {
	srv, back := r.back[r.name]
	if !back || r.live == nil && !r.rec.SignedOut {
		return
	}
	signedIn := false
	if r.live != nil {
		_, signedIn = r.live.Get(srv.EffectiveBrokerID(r.name), srv.URL)
		for _, header := range sortedKeys(srv.Headers) {
			ref := srv.Headers[header]
			if _, stored := r.live.GetHeader(ref, srv.URL); !stored && strings.HasPrefix(ref, manifest.VaultedHeaderPrefix) {
				r.skip("The key of %s did not come back. Store it again with: mcpscope vault set-header %s %s --value-stdin", r.name, r.name, header)
			}
		}
	}
	switch tier := srv.EffectiveAuthTier(); {
	case !r.rec.SignedOut || signedIn:
	case tier == "broker":
		r.skip("The sign-in of %s did not come back. Sign in again with: mcpscope login %s", r.name, r.name)
	case tier == "vaulted_header":
		r.skip("The sign-in that %s had before its key did not come back. To use one again: mcpscope vault clear-headers %s --sign-in, and then mcpscope login %s", r.name, r.name, r.name)
	}
}
