package migrate

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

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
	Left      []FileNote `json:"left"` // config files that still have an entry for it, and why

	On         []string `json:"-"` // of Repos: where it was on
	Key        bool     `json:"-"` // it had a key, which the backup holds
	SharedWith []string `json:"-"` // other servers with the same key, so that one stays
}

// removal is one run of RemoveServer.
type removal struct {
	RemoveOptions
	rep           *RemoveReport
	before, after *manifest.Manifest
	agents        map[string][]string // whose config files change, by repository
	store         *oauth.Store        // nil when it has nothing of the server
	keys          []string            // the references of the keys that go away
	signIn        bool                // no other server can use its sign-in, so that one goes away too
	signedIn      bool                // there is one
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
		Server: opts.Server, DryRun: opts.DryRun, Repos: []string{}, Left: []FileNote{},
	}}
	run := func() error {
		if err := r.plan(); err != nil {
			return err
		}
		if r.store == nil {
			return r.save(nil)
		}
		return r.store.WithWriteLock(r.save) // the manifest lock comes first, as everywhere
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
	return r.rep, nil
}

// plan works out the change and writes nothing.
func (r *removal) plan() (err error) {
	if r.before, err = manifest.Load(r.ManifestPath); err != nil {
		return err
	}
	if _, known := r.before.Servers[r.Server]; !known {
		return fmt.Errorf("unknown server %q in manifest catalog", r.Server)
	}
	r.after = cloneManifest(r.before)
	delete(r.after.Servers, r.Server)
	for _, slug := range usersOf(r.before, r.Server) {
		repo := r.after.Repos[slug]
		if r.rep.Repos = append(r.rep.Repos, slug); repo.Servers[r.Server].Enabled {
			r.rep.On = append(r.rep.On, slug)
		}
		repo.Servers = maps.Clone(repo.Servers)
		delete(repo.Servers, r.Server)
		r.after.Repos[slug] = repo
	}
	for _, slug := range r.rep.Repos {
		opts := r.renderOptions()
		opts.DryRun = true
		dry, err := renderer.RenderChange(r.before, r.after, slug, opts)
		if err != nil {
			return err
		}
		if agents := changedAgents(dry); len(agents) > 0 {
			r.agents[slug] = agents
		}
		if r.DryRun {
			r.addLeft(dry)
		}
	}
	return r.planAccount()
}

// changedAgents returns the agents whose config files a plan of the renderer is about.
func changedAgents(plan *renderer.Report) (agents []string) {
	for _, a := range plan.Actions {
		if a.Status != "skipped_missing" && !slices.Contains(agents, a.Vendor) {
			agents = append(agents, a.Vendor)
		}
	}
	return agents
}

func (r *removal) renderOptions() renderer.Options {
	return renderer.Options{StateDir: r.StateDir, ClaudeConfigDir: r.ClaudeConfigDir, EnsureExclude: true}
}

// planAccount finds the sign-in and the keys that nobody needs without the server.
func (r *removal) planAccount() error {
	srv := r.before.Servers[r.Server]
	if srv.Transport != "http" || !hasKeyStore(r.StateDir) {
		return nil
	}
	store, err := oauth.NewStore(r.StateDir)
	if err != nil {
		return fmt.Errorf("nothing was removed, because MCPScope cannot read its sign-ins and keys: %w", err)
	}
	for _, ref := range vaultedRefs(srv) {
		if _, stored := store.GetHeader(ref, srv.URL); !stored {
			continue
		}
		if users := keyUsers(r.after, ref, srv.URL); len(users) > 0 {
			r.rep.SharedWith = users
			continue
		}
		r.keys = append(r.keys, ref)
	}
	id := srv.EffectiveBrokerID(r.Server)
	r.signIn = !slices.ContainsFunc(sortedKeys(r.after.Servers), func(name string) bool {
		other := r.after.Servers[name]
		return other.UsesDaemonProxy() && other.EffectiveBrokerID(name) == id
	})
	_, signedIn := store.Get(id, srv.URL)
	r.signedIn = r.signIn && signedIn
	r.rep.Key, r.rep.SignedOut = len(r.keys) > 0, len(r.keys) > 0 || r.signedIn
	if len(r.keys) > 0 || r.signIn {
		r.store = store
	}
	return nil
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

// hasKeyStore tells whether there is a key store. To open one that is not there creates it.
func hasKeyStore(stateDir string) bool {
	return slices.ContainsFunc([]string{manifest.VaultDir(stateDir), stateDir}, func(dir string) bool {
		_, err := os.Stat(filepath.Join(dir, "tokens.enc"))
		return err == nil
	})
}

// save makes the change. The caller holds the locks. keys is nil when nothing of the server is in
// the key store.
func (r *removal) save(keys *oauth.Writer) error {
	srv := r.before.Servers[r.Server]
	var backup *change
	id, err := withBackup(r.StateDir, BackupRecord{
		Kind: "remove", Server: r.Server, SignedOut: r.signedIn, ManifestPath: r.ManifestPath,
		RepoSlug: "remove-" + r.Server, // only for the id of the backup, which people read
	}, func(c *change) error {
		backup, c.RepoSlug = c, ""
		return r.capture(c, keys)
	}, func() error {
		for _, slug := range sortedKeys(r.agents) {
			rep, err := renderer.RenderChange(r.before, r.after, slug, r.renderOptions())
			if err != nil {
				return err
			}
			r.addLeft(rep)
		}
		if err := backup.noteFiles(); err != nil {
			return err
		}
		if err := manifest.Save(r.ManifestPath, r.after); err != nil {
			return err
		}
		for _, ref := range r.keys {
			if err := keys.DeleteHeader(ref, srv.URL); err != nil {
				return fmt.Errorf("cannot delete the key of %s: %w", r.Server, err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if r.signIn {
		// No backup holds the sign-in, so it goes away last, when nothing else can fail.
		if err := keys.Forget(srv.EffectiveBrokerID(r.Server)); err != nil {
			return rollbackError(r.StateDir, id, fmt.Errorf("cannot delete the sign-in of %s: %w", r.Server, err))
		}
	}
	r.rep.BackupID = id
	return nil
}

// capture saves everything that the removal changes, and the key store only for a key: somebody
// typed it, and many services show a key only once. A sign-in is made again in a moment, and one
// that somebody ends must not stay in a copy.
func (r *removal) capture(c *change, keys *oauth.Writer) error {
	if err := c.save("manifest", "", r.ManifestPath); err != nil {
		return err
	}
	if len(r.keys) > 0 {
		if err := c.save("vault", "", keys.Path()); err != nil {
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

// noteFiles remembers what the change made of the config files. A restore puts a file back word
// for word when nobody changed it since then.
func (c *change) noteFiles() error {
	for i := range c.Items {
		if item := &c.Items[i]; item.Kind == "repo_stub" && item.EntryType == "file" {
			now, _, err := describe(item.OriginalPath)
			if err != nil {
				return err
			}
			item.AfterSHA256 = now.SHA256
		}
	}
	return nil
}

// addLeft lists the config files that keep an entry for the server. Of the repairs that the
// renderer names, only taking over a file helps: the others give up the agent instead.
func (r *removal) addLeft(rep *renderer.Report) {
	name := regexp.QuoteMeta(r.Server)
	inText := regexp.MustCompile(`"` + name + `"\s*:|\[mcp_servers\.(?:` + name + `|"` + name + `")[.\]]`)
	inNote := regexp.MustCompile(`^kept the .* ` + name + `(?:,| and |$)`)
	for _, a := range rep.Actions {
		detail, _, _ := strings.Cut(a.Detail, ", because")
		if !strings.HasPrefix(a.Status, "refused") && !inNote.MatchString(detail) || !inText.Match(serversText(a.Path, a.Vendor)) {
			continue
		}
		note := fileNote(a)
		if !strings.HasSuffix(note.Repair, "--takeover-foreign") {
			note.Repair = ""
		}
		r.rep.Left = append(r.rep.Left, note)
	}
}

// serversText reads the config file of an agent that an action of the renderer is about. The action
// can name a folder or a link above it.
func serversText(path, agent string) []byte {
	below := map[string][]string{
		"codex": {"config.toml"}, "opencode": {"opencode.json"},
		"agy": {"mcp_config.json", "mcpscope-repo/mcp_config.json", "plugins/mcpscope-repo/mcp_config.json"},
	}
	for _, rel := range append([]string{""}, below[agent]...) {
		if text, err := os.ReadFile(filepath.Join(path, rel)); err == nil {
			return text
		}
	}
	return nil
}
