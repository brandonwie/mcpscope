package migrate

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// RemoveOptions says which server leaves MCPScope.
type RemoveOptions struct {
	ManifestPath    string
	StateDir        string
	ClaudeConfigDir string
	Server          string
	DryRun          bool
}

// RemoveReport says what a removal did, or would do.
type RemoveReport struct {
	Server    string     `json:"server"`
	DryRun    bool       `json:"dry_run"`
	Repos     []string   `json:"repos"`      // the repositories that had it in their list, on or off
	SignedOut bool       `json:"signed_out"` // its sign-in or its keys are gone
	BackupID  string     `json:"backup_id"`
	Left      []FileNote `json:"left"`    // config files that still have an entry for it, and why
	Skipped   []string   `json:"skipped"` // what else stays, in a sentence each

	On         []string `json:"-"` // of Repos: where it was on
	Key        bool     `json:"-"` // it had a key, which the backup holds
	SignIn     bool     `json:"-"` // it had a sign-in, which nothing brings back
	SharedWith []string `json:"-"` // other servers with the same key, so that one stays
}

// ErrNoServer means that the settings do not have the server.
var ErrNoServer = errors.New("MCPScope has no such server")

// removal is one run of RemoveServer.
type removal struct {
	RemoveOptions
	rep           *RemoveReport
	before, after *manifest.Manifest
	unlisted      *manifest.Manifest           // after, but the catalog still has the server
	agents        map[string][]string          // whose config files change, by repository
	store         *oauth.Store                 // nil when it cannot have anything of the server
	ownKey        func(oauth.TokenRecord) bool // finds the keys that go away
	ownSignIn     func(oauth.TokenRecord) bool // and the sign-ins
	finishRec     *BackupRecord                // non-nil when finishing a stopped removal's vault cleanup
}

// RemoveServer takes a server out of the catalog and out of every repository, and forgets its
// sign-in and its keys, unless another server uses them. A backup can take all of that back but the
// sign-in. After an error everything is as it was.
//
// A config file that MCPScope may not change does not keep the server, because MCPScope does not
// answer for that entry any more. The report names the file.
func RemoveServer(opts RemoveOptions) (*RemoveReport, error) {
	if opts.ManifestPath == "" {
		opts.ManifestPath = manifest.DefaultManifestPath()
	}
	if opts.StateDir == "" {
		opts.StateDir = manifest.DefaultStateDir()
	}
	r := &removal{RemoveOptions: opts, agents: map[string][]string{}, rep: &RemoveReport{
		Server: opts.Server, DryRun: opts.DryRun, Repos: []string{}, Left: []FileNote{}, Skipped: []string{},
	}}
	run := func() error {
		if err := r.plan(); err != nil {
			return err
		}
		if r.store == nil {
			return r.save(nil)
		}
		locked := false
		err := r.store.WithWriteLock(func(keys *oauth.Writer) error { // the manifest lock comes first, as everywhere
			locked = true
			return r.save(keys)
		})
		if !locked && errors.Is(err, os.ErrPermission) && !r.store.Has(r.own) {
			return r.save(nil) // nobody can save an account there either, so there is nothing to forget
		}
		return err
	}
	var err error
	if opts.DryRun { // the lock would create a file
		err = r.plan()
	} else {
		err = manifest.WithLock(opts.ManifestPath, run)
	}
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(r.rep.Left, func(a, b FileNote) int { return strings.Compare(a.Path, b.Path) })
	return r.rep, nil
}

// plan works out the change and writes nothing.
func (r *removal) plan() (err error) {
	if r.before, err = manifest.Load(r.ManifestPath); err != nil {
		return err
	}
	srv, known := r.before.Servers[r.Server]
	if !known {
		return r.planStopped()
	}
	if r.before.Global.Servers[r.Server].Enabled {
		return fmt.Errorf("turn off Global for %s before removing it, so MCPScope can restore the settings of your agents", r.Server)
	}
	r.after = cloneManifest(r.before)
	delete(r.after.Global.Servers, r.Server)
	delete(r.after.Servers, r.Server)
	for _, slug := range usersOf(r.before, r.Server) {
		repo := r.after.Repos[slug]
		if err := r.before.CheckProjectSwitch(slug, r.Server, repo.Vendors); err != nil {
			return err
		}
		if r.rep.Repos = append(r.rep.Repos, slug); repo.Servers[r.Server].Enabled {
			r.rep.On = append(r.rep.On, slug)
		}
		repo.Servers = maps.Clone(repo.Servers)
		delete(repo.Servers, r.Server)
		r.after.Repos[slug] = repo
	}
	r.unlisted = cloneManifest(r.after)
	r.unlisted.Servers[r.Server] = srv
	for _, slug := range sortedKeys(r.before.Repos) {
		opts := r.renderOptions()
		opts.DryRun = true
		dry, left, err := renderer.RenderWithout(r.before, r.unlisted, slug, r.Server, opts)
		if err != nil {
			return err
		}
		agents := changedAgents(dry)
		if len(agents) > 0 {
			r.agents[slug] = agents
		}
		if r.DryRun || len(agents) == 0 { // else the change itself tells
			r.addLeft(left)
		}
	}
	r.planAccount(srv)
	return nil
}

// planStopped checks whether an earlier removal of r.Server stopped after saving the manifest and
// left the server's key or sign-in in the vault, so retrying remove can finish it cleanly.
func (r *removal) planStopped() error {
	all, err := ListBackups(r.StateDir)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrNoServer, r.Server)
	}
	for i := range all {
		rec := &all[i]
		if rec.Kind != "remove" || rec.Server != r.Server || !rec.isOpen(all, r.ManifestPath) {
			continue
		}
		bundle := filepath.Join(backupsRoot(r.StateDir), rec.ID)
		before, _, err := rec.manifests(bundle)
		if err != nil {
			continue
		}
		srv, had := before.Servers[r.Server]
		if !had {
			continue
		}
		r.after = cloneManifest(r.before)
		r.before = before
		for _, slug := range usersOf(before, r.Server) {
			r.rep.Repos = append(r.rep.Repos, slug)
			if before.Repos[slug].Servers[r.Server].Enabled {
				r.rep.On = append(r.rep.On, slug)
			}
		}
		r.planAccount(srv)
		if !r.rep.SignedOut {
			return fmt.Errorf("%w: %s", ErrNoServer, r.Server)
		}
		r.rep.BackupID = rec.ID
		r.finishRec = rec
		return nil
	}
	return fmt.Errorf("%w: %s", ErrNoServer, r.Server)
}

// changedAgents returns the agents whose config files a plan of the renderer is about.
func changedAgents(plan *renderer.Report) (agents []string) {
	for _, a := range plan.Actions {
		if a.Vendor != "all" && !slices.Contains(agents, a.Vendor) {
			agents = append(agents, a.Vendor)
		}
	}
	return agents
}

func (r *removal) renderOptions() renderer.Options {
	return renderer.Options{StateDir: r.StateDir, ClaudeConfigDir: r.ClaudeConfigDir, EnsureExclude: true}
}

// planAccount finds the sign-in and the keys that nobody needs without the server.
func (r *removal) planAccount(srv manifest.ServerConfig) {
	// The service makes the folder at its start, and the file with the first account, which can come at this moment.
	if _, err := os.Stat(manifest.VaultDir(r.StateDir)); srv.Transport != "http" || err != nil && !oauth.HasStore(r.StateDir) {
		return
	}
	store, err := oauth.NewStore(r.StateDir)
	if err != nil {
		r.rep.Skipped = append(r.rep.Skipped, fmt.Sprintf("MCPScope cannot read its key store, so a sign-in or a key of %s stays in it: %v", r.Server, err))
		return
	}
	id := srv.EffectiveBrokerID(r.Server)
	shared := slices.ContainsFunc(sortedKeys(r.after.Servers), func(name string) bool {
		other := r.after.Servers[name]
		return other.UsesDaemonProxy() && other.EffectiveBrokerID(name) == id
	})
	r.ownKey = keysOf(r.Server, srv, r.after)
	r.ownSignIn = func(rec oauth.TokenRecord) bool { return !shared && rec.ServerID == id }
	r.look(store.Has)
	r.store = store // also with nothing in it, because the service can save a sign-in at this moment
}

// own finds everything in the key store that goes away with the server.
func (r *removal) own(rec oauth.TokenRecord) bool { return r.ownKey(rec) || r.ownSignIn(rec) }

// look brings what the key store has of the server into the report. has asks the store.
func (r *removal) look(has func(like func(oauth.TokenRecord) bool) bool) {
	srv := r.before.Servers[r.Server]
	current := func(rec oauth.TokenRecord) bool { return urlsEquivalent(rec.UpstreamURL, srv.URL) }
	r.rep.SharedWith = nil
	for _, ref := range vaultedRefs(srv) {
		if has(func(rec oauth.TokenRecord) bool { return rec.ServerID == oauth.HeaderServerID(ref) && current(rec) }) {
			r.rep.SharedWith = append(r.rep.SharedWith, keyUsers(r.after, ref, srv.URL)...)
		}
	}
	r.rep.SharedWith = slices.Compact(slices.Sorted(slices.Values(r.rep.SharedWith)))
	r.rep.Key = has(r.ownKey)
	r.rep.SignIn = has(func(rec oauth.TokenRecord) bool { return r.ownSignIn(rec) && current(rec) })
	r.rep.SignedOut = r.rep.Key || r.rep.SignIn
}

// keysOf finds the keys of a server that no other server in these settings uses, also those for an
// address that it had before.
func keysOf(name string, srv manifest.ServerConfig, others *manifest.Manifest) func(oauth.TokenRecord) bool {
	refs := append(vaultedRefs(srv), manifest.BeforeKeyRef(name))
	return func(rec oauth.TokenRecord) bool {
		return slices.ContainsFunc(refs, func(ref string) bool {
			return rec.ServerID == oauth.HeaderServerID(ref) && len(keyUsers(others, ref, rec.UpstreamURL)) == 0
		})
	}
}

// keyUsers returns the servers that send a stored key to an address.
func keyUsers(m *manifest.Manifest, ref, address string) (names []string) {
	for _, name := range sortedKeys(m.Servers) {
		if srv := m.Servers[name]; slices.Contains(vaultedRefs(srv), ref) && urlsEquivalent(srv.URL, address) {
			names = append(names, name)
		}
	}
	return names
}

// save makes the change. The caller holds the locks. keys is nil when the key store stays as it is.
func (r *removal) save(keys *oauth.Writer) (err error) {
	if r.finishRec != nil {
		return r.finishStopped(keys)
	}
	if keys != nil {
		r.look(keys.Has) // the service can have saved an account while this waited for the lock
	}
	var given []replaced
	r.rep.BackupID, err = withBackup(r.StateDir, BackupRecord{
		Kind: "remove", Server: r.Server, SignedOut: r.rep.SignIn, ManifestPath: r.ManifestPath,
		RepoSlug: "remove-" + r.Server, // only for the id of the backup, which people read
	}, func(c *change) error {
		c.RepoSlug = ""
		return r.capture(c, keys)
	}, func(c *change) error {
		opts := r.renderOptions()
		opts.Writing = c.writing
		var steps []func() error
		for _, slug := range sortedKeys(r.agents) {
			steps = append(steps, func() error {
				rep, left, err := renderer.RenderWithout(r.before, r.unlisted, slug, r.Server, opts)
				if r.addLeft(left); err == nil {
					r.rep.Skipped = append(r.rep.Skipped, rep.News()...)
				}
				if err != nil {
					return err
				}
				its := inFolders(renderer.Folders(r.before, slug), r.agents[slug])
				back, err := c.giveBack(func(by *BackupRecord, item *BackedUpItem, e globalEntry) bool {
					return e.Name == r.Server && its(by, item, e)
				})
				given = append(given, back...)
				return err
			})
		}
		steps = append(steps, func() error { return manifest.Save(r.ManifestPath, r.after) })
		if keys != nil {
			steps = append(steps, func() error { // No backup holds the sign-in.
				if err := keys.Swap(r.own, nil); err != nil {
					return fmt.Errorf("cannot delete what the key store has of %s: %w", r.Server, err)
				}
				return nil
			})
		}
		return inOrder(steps...)
	})
	if err != nil {
		return err
	}
	r.rep.Skipped = append(r.rep.Skipped, backNotes(given)...)
	r.rep.Skipped = append(r.rep.Skipped, awayNotes(r.after, replacedServers(r.StateDir, func(_ *BackupRecord, _ *BackedUpItem, e globalEntry) bool {
		srv := r.before.Servers[r.Server]
		return e.Name == r.Server || srv.URL != "" && urlsEquivalent(e.server().URL, srv.URL)
	}))...)
	return nil
}

// finishStopped deletes leftover vault entries from an interrupted removal and marks its backup complete.
func (r *removal) finishStopped(keys *oauth.Writer) error {
	if keys != nil {
		r.look(keys.Has)
		if err := keys.Swap(r.own, nil); err != nil {
			return fmt.Errorf("cannot delete what the key store has of %s: %w", r.Server, err)
		}
	}
	r.finishRec.SignedOut = r.finishRec.SignedOut || r.rep.SignIn
	r.finishRec.CompletedAt = time.Now().UTC().Format(time.RFC3339)
	return saveReceipt(filepath.Join(backupsRoot(r.StateDir), r.finishRec.ID), r.finishRec)
}

// capture saves everything that the removal changes. Of the key store it saves only the keys of the
// server: somebody typed them, and many services show a key only once. A sign-in is made again in a
// moment, and one that somebody ends must not stay in a copy.
func (r *removal) capture(c *change, keys *oauth.Writer) error {
	if err := c.save("manifest", "", r.ManifestPath); err != nil {
		return err
	}
	if err := c.plan(r.after); err != nil {
		return err
	}
	if keys != nil {
		if err := c.saveKeys(keys, r.ownKey); err != nil {
			return err
		}
	}
	for _, slug := range sortedKeys(r.agents) {
		if err := c.savePlaces(r.before, slug, r.agents[slug], r.renderOptions()); err != nil {
			return err
		}
	}
	return nil
}

// saveKeys puts some keys into the backup, encrypted as in the key store.
func (c *change) saveKeys(keys *oauth.Writer, which func(oauth.TokenRecord) bool) error {
	const file = "keys.enc"
	found, err := keys.Extract(filepath.Join(c.bundle, file), which)
	if found {
		c.KeysRel = file
	}
	return err
}

// addLeft puts the entries that stay into the report. Of the repairs that the renderer names, only
// taking over a file helps, because the others give up the agent instead. That finds an entry by its
// name: without the server, the settings do not tell the ID in its address.
func (r *removal) addLeft(left []renderer.Action) {
	srv := r.before.Servers[r.Server]
	for _, a := range left {
		note := fileNote(a)
		switch {
		case strings.HasPrefix(note.Reason, "Git is changing this folder"): // the next change takes it out
			note.Repair = "mcpscope render"
		case !strings.HasSuffix(note.Repair, "--takeover-foreign") || srv.Transport == "http" && srv.EffectiveBrokerID(r.Server) != r.Server:
			note.Repair = ""
		}
		r.rep.Left = append(r.rep.Left, note)
	}
}
