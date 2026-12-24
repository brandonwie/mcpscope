package daemon

import (
	"maps"
	"reflect"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

// This file decides what counts as a change. Code that can move a value of
// `mcpscope status --json` runs inside changeState or changeServer. Both compare what
// status shows before and after, so an action without a visible effect stays silent. Two
// things have their own comparison: handleCacheClear, and refreshFolders for the folders of
// the repositories.
//
// Lock order: the lock of manifest.json, serverState.initMu, Daemon.reloadMu or
// Daemon.folderTurn, then Daemon.mu, then one of serverState.mu, sessionHub.mu, the cache and
// the vault. eventHub.mu is always the last one, also after actMu: its holder takes no other
// lock. A command can keep the lock of manifest.json for seconds, so nobody waits for it with
// a lock of the daemon in hand.

// statusView holds the values of `mcpscope status --json` that this daemon can move.
type statusView struct {
	manifest    *manifest.Manifest
	manifestErr string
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
	if before.manifestErr != now.manifestErr || !sameConfig(before.manifest, now.manifest) {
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
		srv.OAuth, srv.CacheMode, srv.StartupTimeout, srv.AccessContract, srv.Vendors, srv.Notes = nil, "", 0, "", nil, ""
		shown.Servers[name] = srv
	}
	for slug, repo := range m.Repos {
		gateway := repo.GatewayEnabled()
		repo.Gateway, repo.ClaudeLocalFallback, repo.Worktrees = &gateway, false, ""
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
}

// refresh looks for everything that changes without a request to this daemon.
func (d *Daemon) refresh() {
	d.maybeReloadManifest()
	d.refreshAuth("")
	d.refreshFolders()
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

// signOut deletes the credentials of server id.
func (d *Daemon) signOut(id string, srv manifest.ServerConfig) error {
	d.reloadMu.Lock()
	defer d.reloadMu.Unlock()
	before := d.authOf(id, srv)
	var err error
	if srv.EffectiveAuthTier() == "vaulted_header" {
		err = d.oauth.Store.ClearHeaders(srv)
	} else {
		err = d.oauth.Logout(id, srv.URL)
	}
	if err != nil {
		return err
	}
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
// rotated header can leave every manifest field unchanged.
func (d *Daemon) setAuthLocked(auth map[string]authView, account string) {
	for id, st := range d.states {
		old, known := d.auth[id]
		rotated := known && st.srv.EffectiveAuthTier() == "vaulted_header" && old.stamp != auth[id].stamp
		if rotated || id == account {
			d.resetServerLocked(id, st.srv)
		}
	}
	d.auth = auth
}

// folderWait is far more than a look at the folders takes, and little for a person who waits
// for the status.
const folderWait = 500 * time.Millisecond

// refreshFolders compares the folder of each repository with the last look. Status reads
// these folders itself, right after GET /api/v1/servers, and that request comes here first.
// So whatever happens to a folder after a client read it, the next look finds a difference.
// For the same reason the first look at a folder can stay silent.
//
// A folder can block for good, for example on a network drive that is gone. Then this
// returns without a result, and the look goes on by itself. No other look starts until it ends.
func (d *Daemon) refreshFolders() {
	limit := time.After(folderWait)
	select {
	case d.folderTurn <- struct{}{}:
	case <-limit: // the look before this one is stuck
		return
	}
	done := make(chan struct{})
	go func() {
		d.compareFolders()
		<-d.folderTurn
		close(done)
	}()
	select {
	case <-done:
	case <-limit:
	}
}

// compareFolders needs d.folderTurn.
func (d *Daemon) compareFolders() {
	views, changed := map[string]string{}, false
	for _, repo := range d.currentManifest().Repos {
		view := folderView(repoFolder(repo))
		old, known := d.folders[repo.Path]
		changed = changed || known && old != view
		views[repo.Path] = view
	}
	d.folders = views
	if changed {
		d.events.publish(topicConfig)
	}
}
