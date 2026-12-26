package daemon

import (
	"context"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// This file decides what counts as a change. Code that can move a value of
// `mcpscope status --json` runs inside changeState or changeServer. Both compare what
// status shows before and after, so an action without a visible effect stays silent. Some
// things have their own comparison: handleCacheClear, refreshFolders for the folders of the
// repositories, tellUnwritten for their config files, and noteKey for the keys of their agents.
//
// Lock order: the lock of manifest.json, serverState.lockInit, Daemon.reloadMu or
// Daemon.folderMu, then Daemon.mu, then one of serverState.mu, sessionHub.mu, learned.mu,
// listEvents.mu, the cache and the vault, which comes before the lock of a pending sign-in.
// eventHub.mu is always the last one, also after actMu: its holder takes no other lock. A command
// can keep the lock of manifest.json for seconds, so nobody waits for it with a lock of the daemon
// in hand.

// statusView holds the values of `mcpscope status --json` that this daemon can move.
type statusView struct {
	manifest    *manifest.Manifest
	manifestErr string
	refused     os.FileInfo // the version of a manifest that cannot be used
	cache       cacheView
	servers     map[string]runtimeView
	auth        map[string]authView
}

type cacheView struct {
	tier2      bool
	maxEntries int
}

// runtimeView is what status shows about the connection of one server.
type runtimeView struct {
	paused, connected    bool
	lastError            string
	tools, readOnlyTools int
	refused              failure.RefusedCall
}

// authView is what status shows about the sign-in of one server. The stamp also moves
// when one valid credential replaces another.
type authView struct {
	ok      bool
	status  string
	expires int64
	stamp   int64
}

// changeState runs fn under d.mu and publishes what it changed. It publishes before it
// releases the lock: a reader that the event wakes has to wait for the lock to read the
// state, so nobody can combine the new revision with the old state.
func (d *Daemon) changeState(fn func() error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	before := d.viewLocked()
	err := fn()
	d.events.publish(before.changed(d.viewLocked()))
	d.askNewLocked()
	return err
}

// changeServer runs fn, which writes to the runtime state st of server id. A state that a
// reset replaced in the meantime is no longer in the status, so writing to it stays silent.
func (d *Daemon) changeServer(id string, st *serverState, fn func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.changeServerLocked(id, func() {
		st.mu.Lock()
		defer st.mu.Unlock()
		fn()
	})
}

func (d *Daemon) changeServerLocked(id string, fn func()) {
	before := d.runtimeLocked(id)
	fn()
	if d.runtimeLocked(id) != before {
		d.events.publish(topicServers)
	}
}

// changed returns the topics in which now differs. A server that came or went is a config
// change, so the other topics compare only the servers that both views have.
func (before statusView) changed(now statusView) topics {
	var t topics
	// Status can name another line of a damaged manifest while the error stays the same. So each
	// new version of such a file counts.
	if before.manifestErr != now.manifestErr || !sameVersion(before.refused, now.refused) || !sameConfig(before.manifest, now.manifest) {
		t |= topicConfig
	}
	if before.cache != now.cache {
		t |= topicCache
	}
	for id, v := range now.servers {
		if old, ok := before.servers[id]; ok && old != v {
			t |= topicServers
		}
	}
	for id, v := range now.auth {
		if old, ok := before.auth[id]; ok && old != v {
			t |= topicAuth
		}
	}
	return t
}

// sameConfig reports whether status says the same about both manifests. A loaded manifest is
// never written to, so the same pointer means the same content.
func sameConfig(a, b *manifest.Manifest) bool {
	return a == b || reflect.DeepEqual(shownConfig(a), shownConfig(b))
}

// shownConfig returns m as status shows it: with the defaults filled in, and without the
// fields that status leaves out. A new field of the manifest counts until somebody names it
// here. That is the safe side: one event too many costs a read, and a missing one leaves an
// old state on the screen. The cache section has its own topic.
func shownConfig(m *manifest.Manifest) manifest.Manifest {
	shown := manifest.Manifest{
		Broker:  m.Broker,
		Servers: make(map[string]manifest.ServerConfig, len(m.Servers)),
		Repos:   make(map[string]manifest.RepoConfig, len(m.Repos)),
	}
	shown.Broker.APIKeyEnv, shown.Broker.LocalTokenFile, shown.Broker.AllowLegacyGlobalRoute = "", "", false
	for name, srv := range m.Servers {
		srv.AuthTier, srv.StdioMode, srv.BrokerID = srv.EffectiveAuthTier(), srv.EffectiveStdioMode(), srv.EffectiveBrokerID(name)
		srv.Headers, srv.Env = withoutValues(srv.Headers), withoutValues(srv.Env)
		srv.OAuth, srv.CacheMode, srv.StartupTimeout, srv.AccessContract, srv.Notes = nil, "", 0, "", ""
		srv.BeforeKey = nil
		if !srv.SupportsDefault() {
			srv.DefaultEnabled = false // Status omits the default for servers managed by the agent.
		}
		shown.Servers[name] = srv
	}
	for slug, repo := range m.Repos {
		gateway := repo.GatewayEnabled()
		repo.Gateway, repo.ClaudeLocalFallback = &gateway, false
		if !getsFiles(repo) || repo.Worktrees == "" {
			repo.Worktrees = "auto" // Read-only repositories never own linked checkouts.
		}
		toggles := make(map[string]manifest.ServerToggle, len(repo.Servers))
		for name, t := range repo.Servers {
			t.Exposure = t.EffectiveExposure()
			toggles[name] = t
		}
		repo.Servers = toggles
		shown.Repos[slug] = repo
	}
	return shown
}

// withoutValues keeps the names, and whether a value comes from the vault or the environment.
// Status names the headers that need a value, but it never shows one.
func withoutValues(values map[string]string) map[string]string {
	kinds := make(map[string]string, len(values))
	for name, value := range values {
		for _, kind := range []string{"", "${", manifest.VaultedHeaderPrefix} {
			if strings.HasPrefix(value, kind) {
				kinds[name] = kind
			}
		}
	}
	return kinds
}

func (d *Daemon) viewLocked() statusView {
	stats := d.cache.Stats()
	v := statusView{
		manifest: d.manifest, manifestErr: d.manifestErr, auth: d.auth,
		cache:   cacheView{tier2: stats.Tier2Enabled, maxEntries: stats.MaxEntries},
		servers: make(map[string]runtimeView, len(d.states)),
	}
	if d.manifestErr != "" {
		v.refused = d.manifestFile
	}
	for id := range d.states {
		v.servers[id] = d.runtimeLocked(id)
	}
	return v
}

// runtimeLocked needs d.mu for reading. A stdio server can run once per worktree, and
// status shows all its processes as one server.
func (d *Daemon) runtimeLocked(id string) runtimeView {
	v := runtimeView{paused: d.kills[id]}
	st := d.states[id]
	if st == nil {
		return v
	}
	v.add(st)
	if st.srv.Transport == "stdio" {
		for key, b := range d.bridges {
			if key.server == id {
				v.add(b.state)
			}
		}
	}
	for _, asked := range d.proxy.questions[st] {
		// The request goes on, so it is no error yet.
		if asked.now != nil && asked.now.late && !failure.Matters(v.lastError, v.connected, v.tools) {
			v.lastError = context.DeadlineExceeded.Error()
		}
	}
	v.connected = v.connected && !v.paused
	return v
}

// add gives the same result in every order, because Go ranges over d.bridges in a random one.
func (v *runtimeView) add(st *serverState) {
	st.mu.Lock()
	defer st.mu.Unlock()
	v.connected = v.connected || st.connected
	if ro := len(st.readOnlyTools); st.toolCount > v.tools || st.toolCount == v.tools && ro > v.readOnlyTools {
		v.tools, v.readOnlyTools = st.toolCount, ro
	}
	if st.lastError != "" && (v.lastError == "" || st.lastError < v.lastError) {
		v.lastError = st.lastError
	}
	if st.refused != nil && !st.refused.old {
		v.refused = st.refused.RefusedCall
	}
}

// refresh looks for everything that changes without a request to this daemon.
func (d *Daemon) refresh() {
	d.keepToken()
	d.maybeReloadManifest()
	d.refreshAuth("")
	d.refreshFolders()
	d.ageRefusedCalls()
	d.ageOldKeys()
}

// keepToken puts the file of the local token back when it is gone, and takes over a token that
// somebody else put there. Without the file, the next command that writes config files makes another
// token, and then no agent reaches this daemon with the config files that are already there.
func (d *Daemon) keepToken() {
	if _, err := os.Stat(manifest.RunDir(d.opts.StateDir)); err != nil {
		return // Somebody removed the whole folder, and it must not come back by itself.
	}
	d.reloadMu.Lock()
	defer d.reloadMu.Unlock()
	own := d.ownToken()
	token, err := manifest.KeepLocalToken(d.opts.StateDir, d.currentManifest().Broker.LocalTokenFile, own)
	if err != nil || token == own {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.localToken = token
}

func (d *Daemon) ownToken() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.localToken
}

// refreshAuth looks for changes in the vault: a token that expired and has no refresh token,
// a refreshed token, or another process that wrote the vault. account names a server that
// just signed in.
func (d *Daemon) refreshAuth(account string) {
	d.reloadMu.Lock()
	defer d.reloadMu.Unlock()
	d.refreshAuthLocked(account)
}

// refreshAuthLocked needs d.reloadMu, so an older look at the vault never replaces a newer one.
func (d *Daemon) refreshAuthLocked(account string) {
	auth := d.readAuth(d.currentManifest())
	if account == "" && maps.Equal(auth, d.auth) {
		return
	}
	_ = d.changeState(func() error {
		d.setAuthLocked(auth, account)
		return nil
	})
}

// signOut deletes the credentials of server id. An open server without any goes on as before, and the
// others are asked again whether they need some.
func (d *Daemon) signOut(id string, srv manifest.ServerConfig) error {
	d.reloadMu.Lock()
	defer d.reloadMu.Unlock()
	defer d.holdQuestions(id)()
	before := d.authOf(id, srv)
	var err error
	if srv.EffectiveAuthTier() == "vaulted_header" {
		err = d.oauth.Store.ClearHeaders(srv)
	} else {
		err = d.oauth.Logout(id, srv.URL)
	}
	if err != nil {
		return fmt.Errorf("MCPScope could not sign out of %s: %w", d.describe(id).Name, err)
	}
	if before.status == "none" {
		return nil
	}
	d.forgetAnswer(id)
	// The last look can be older than a sign-in that status has already shown. Then compare
	// with the state right before the sign-out. When that was signed out already, the last look
	// is the older one, and what happened in between still has to be told.
	if before != d.authOf(id, srv) {
		d.mu.Lock()
		d.auth = maps.Clone(d.auth)
		d.auth[id] = before
		d.mu.Unlock()
	}
	d.refreshAuthLocked(id)
	return nil
}

// readAuth reads the vault file. Call it without d.mu.
func (d *Daemon) readAuth(m *manifest.Manifest) map[string]authView {
	auth := make(map[string]authView, len(m.Servers))
	for name, srv := range m.Servers {
		if srv.UsesDaemonProxy() {
			id := srv.EffectiveBrokerID(name)
			auth[id] = d.authOf(id, srv)
		}
	}
	return auth
}

func (d *Daemon) authOf(id string, srv manifest.ServerConfig) authView {
	ok, expires, status := d.serverAuthState(id, srv)
	v := authView{ok: ok, status: status, stamp: d.credentialStamp(id, srv)}
	if expires != nil {
		v.expires = expires.UnixNano()
	}
	return v
}

// account tells the accounts at srv apart, by the time of the sign-in or of the keys. A sign-in that gets
// new tokens stays the same account.
func (d *Daemon) account(id string, srv manifest.ServerConfig) int64 {
	if rec, ok := d.oauth.Store.Get(id, srv.URL); ok && srv.EffectiveAuthTier() != "vaulted_header" {
		return rec.Since().UnixNano()
	}
	return d.credentialStamp(id, srv)
}

// credentialStamp moves with every write of a credential that srv uses.
func (d *Daemon) credentialStamp(id string, srv manifest.ServerConfig) int64 {
	if srv.EffectiveAuthTier() != "vaulted_header" {
		rec, ok := d.oauth.Store.Get(id, srv.URL)
		if !ok {
			return 0
		}
		return rec.UpdatedAt.UnixNano()
	}
	var sum int64
	for _, ref := range srv.Headers {
		if rec, ok := d.oauth.Store.Get(oauth.HeaderServerID(ref), srv.URL); ok {
			sum += rec.UpdatedAt.UnixNano()
		}
	}
	return sum
}

// setAuthLocked stores a new look at the vault. The connection and the cached results of a
// server belong to one account, so they go when the account or a vaulted header changed. A
// rotated header can leave every manifest field unchanged. An open server that gets a sign-in has a
// connection without an account.
func (d *Daemon) setAuthLocked(auth map[string]authView, account string) {
	for id, st := range d.states {
		old, known := d.auth[id]
		changed := known && old.stamp != auth[id].stamp && (st.srv.EffectiveAuthTier() == "vaulted_header" || old.status == "none")
		if auth[id].stamp != 0 {
			d.forgetAnswer(id) // after the sign-out the server is asked again
		}
		if changed || id == account {
			d.resetServerLocked(id, st.srv)
		}
	}
	d.auth = auth
}

// folderWait is far more than a look at a folder takes, and little for a person who waits
// for the status.
const folderWait = 500 * time.Millisecond

// repoFolder is what the daemon knows about the folder of a repository. Whoever reads that
// folder can wait for good, for example for a network drive that is gone.
type repoFolder struct {
	folderView               // what the last look found
	look       chan struct{} // closed at the end of the look that runs now, nil without one
	since      time.Time     // the start of that look
	next       chan struct{} // closed at the end of the look that follows, nil when nobody needs one
	writing    bool          // the daemon writes config files there
	heard      bool          // an event came that no look has followed yet
	followed   bool          // follow runs

	git    map[string]gitLook // the last look at Git and at the config files in each folder with such files, see lookAgain
	wanted wantedFiles        // see configState
	// See worktree_begin.go.
	early     bool              // it was connected before the daemon started
	beginning map[string]bool   // new worktrees that get their first files now
	begun     []*renderer.Begun // what they got, until the receipts name it
	left      bool              // Git gave up the folder of a worktree, and it is still there

	stuck map[*renderer.Begun]*repoSync // those of begun that could not be taken back yet
}

// silent reports whether the folder has not answered for that long. It needs Daemon.folderMu.
func (f *repoFolder) silent(limit time.Duration) bool {
	return f.look != nil && time.Since(f.since) >= limit
}

// refreshFolders compares the folder of each repository with the last look. Status reads
// these folders itself, right after GET /api/v1/servers, and that request comes here first.
// So whatever happens to a folder after a client read it, the next look finds a difference.
//
// A folder that does not answer holds up neither the others nor this call for long. Its look
// goes on by itself, and a later call tells what it found.
func (d *Daemon) refreshFolders() {
	looks := d.lookAtFolders()
	limit, cancel := context.WithTimeout(d.root, folderWait)
	defer cancel()
	for _, look := range looks {
		select {
		case <-look:
		case <-limit.Done():
		}
	}
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	if d.folderNews {
		d.folderNews = false
		d.events.publish(topicConfig)
	}
}

// lookAtFolders starts a look at the folder of each repository in the manifest. It returns the
// ones that are worth a wait. It forgets the folders that left the manifest, so a repository
// that comes back starts with a first look.
func (d *Daemon) lookAtFolders() []chan struct{} {
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	wanted := map[string]bool{}
	for _, repo := range d.currentManifest().Repos {
		wanted[repo.Path] = true
	}
	for path, f := range d.folders {
		switch {
		case wanted[path]:
		case f.look == nil && !f.writing && len(f.beginning)+len(f.begun) == 0:
			delete(d.folders, path)
			d.lists.forget(path)
		default: // Somebody still waits for this folder.
			f.shown = ""
		}
	}
	var looks []chan struct{}
	for path := range wanted {
		if d.folders[path] == nil {
			d.folders[path] = &repoFolder{early: !d.looked, beginning: map[string]bool{}, stuck: map[*renderer.Begun]*repoSync{}}
		}
		f := d.folders[path]
		if look := d.lookLocked(path, f); !f.silent(folderWait) {
			looks = append(looks, look)
		}
	}
	d.looked = true
	return looks
}

// lookLocked starts a look at a folder. The result is closed at its end. When a look runs
// already, one more follows it, because the first one can be past what changed since. All
// callers share that one, so a lost folder keeps one thread and not one per call: Go ends a
// process that has too many. lookLocked needs d.folderMu.
func (d *Daemon) lookLocked(path string, f *repoFolder) chan struct{} {
	switch {
	case f.look == nil:
		f.look, f.since = make(chan struct{}), time.Now()
		go func() {
			for d.lookOnce(path, f) {
			}
		}()
		return f.look
	case f.next == nil:
		f.next = make(chan struct{})
	}
	return f.next
}

// Look at trust with the folders, outside the daemon locks. A terminal can
// grant or undo trust without changing the manifest. A comment is no news.
func (d *Daemon) lookAtTrust(path string, f *repoFolder, view *folderView) {
	if view.shown == missing {
		return
	}
	for _, repo := range d.currentManifest().Repos {
		if repo.Path != path || !slices.Contains(repo.Vendors, "codex") {
			continue
		}
		view.trustFile, _ = os.Stat(audit.CodexSettings())
		d.folderMu.Lock()
		last := f.folderView
		d.folderMu.Unlock()
		if last.trust != nil && sameVersion(last.trustFile, view.trustFile) && last.sameWorktrees(*view) {
			view.trust = last.trust
			return
		}
		trust := audit.LoadCodexTrust()
		view.trust = map[string]string{path: trust.Of(repo)}
		if repo.Worktrees != "none" {
			for dir := range view.worktrees {
				view.trust[dir] = trust.In(dir)
			}
		}
		return
	}
}

// lookOnce reports whether one more look has to follow.
func (d *Daemon) lookOnce(path string, f *repoFolder) bool {
	view := readFolder(path, func(folder string) bool { return d.lists.watch(path, folder) })
	d.lookAtTrust(path, f, &view)
	d.lookForRules(path, f)
	fresh, left := d.compare(path, f, view)
	d.folderMu.Lock()
	defer d.folderMu.Unlock()
	d.beginLocked(path, f, fresh)
	f.left = f.left || left
	// The first look is no news for a client that waited for it, because the client read the
	// folder after that. A client that did not wait can have read something older.
	// A checkout gets its owner when Git finishes making it. Its branch and path
	// can already be visible while the checkout is still locked.
	changedTrees := !view.sameWorktrees(f.folderView)
	if (view.shown != f.shown || changedTrees || !maps.Equal(view.trust, f.trust)) && (f.shown != "" || f.silent(folderWait)) {
		d.folderNews = true
	}
	if f.shown != "" && changedTrees { // After first looks the watcher starts anyway.
		tell(d.changed)
	}
	if f.folderView = view; len(view.making) > 0 {
		d.followLocked(path, f)
	}
	close(f.look)
	f.look, f.since, f.next = f.next, time.Now(), nil
	return f.look != nil
}
