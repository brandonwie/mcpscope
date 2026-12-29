package migrate

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// planSettings works out the settings after the restore. It changes no file.
func (r *restoration) planSettings() error {
	item := r.rec.item("manifest")
	if item == nil {
		return nil
	}
	var err error
	if r.before, r.after, err = r.rec.manifests(r.bundle); err != nil {
		return err
	}
	r.now, err = manifest.Load(item.OriginalPath)
	if errors.Is(err, os.ErrNotExist) {
		r.now, err = emptyManifest(r.before.Broker), nil
	}
	if err != nil {
		return fmt.Errorf("nothing was restored, because MCPScope cannot read its settings now. `mcpscope doctor` says how to repair them: %w", err)
	}
	if r.rec.Kind == "move" { // the settings and the global configs stay
		return nil
	}
	for i := range r.rec.Items {
		if item := &r.rec.Items[i]; item.Kind == "global_config" {
			r.globals[item.OriginalPath] = takenEntries{item.Removed, item.Added}
		}
	}
	if r.guessed = r.after == nil; r.guessed {
		if err := r.guess(); err != nil {
			return err
		}
	}
	r.next = cloneManifest(r.now)
	if err := r.entryBack(); err != nil {
		return err
	}
	r.serversBack()
	if err := r.next.Validate(); err != nil {
		return fmt.Errorf("nothing was restored, because the old entry does not fit into the settings of today: %w", err)
	}
	return nil
}

// entryBack gives the folder of the backup its old entry again, or takes away its new one. When it had one before the
// change and after it, only what the change did to that one goes back.
func (r *restoration) entryBack() error {
	if r.rec.RepoPath == "" {
		return nil
	}
	dir := realPath(r.rec.RepoPath)
	was, is, now := connectedAt(r.before, dir), connectedAt(r.after, dir), connectedAt(r.next, dir)
	entry := r.before.Repos[was]
	switch moved := r.moved(dir); {
	case was == "" && is == "" && !r.guessed: // such as the restore of a connect after a disconnect
	case was == "":
		delete(r.next.Repos, now)
	case is != "" && now == "":
		r.skip("Somebody disconnected %s after this change, so it stays disconnected.", renderer.Tilde(dir))
	case is != "":
		entry = r.entryWithout(entry, r.after.Repos[is], r.now.Repos[now])
		if err := r.now.CheckSavedSwitches(now, entry); err != nil {
			return err
		}
		delete(r.next.Repos, now)
		if was == is || now != is {
			was = now // else the change gave it another name
		}
		r.connect(was, entry)
	case now != "" && !sameJSON(r.next.Repos[now], entry):
		r.skip("%s is connected again already, so it keeps the servers of today.", renderer.Tilde(dir))
	case now == "" && moved != "":
		r.skip("%s, so MCPScope does not connect it again.", moved)
	case now == "":
		r.connect(was, entry)
	}
	// Up to version 0.3, a change could take away the entry of another folder too: see guess. After a later change of
	// that folder it stays as it is.
	other, ok := r.before.Repos[r.rec.RepoSlug]
	if dir = repoFolder(other); !ok || !r.guessed || connectedAt(r.after, dir) != "" || connectedAt(r.next, dir) != "" {
		return nil
	}
	list, err := ListBackups(r.state)
	later := func(b BackupRecord) bool {
		return b.CreatedAt > r.rec.CreatedAt && b.RepoPath != "" && realPath(b.RepoPath) == dir
	}
	if slices.ContainsFunc(list, later) {
		r.skip("%s is not connected again, because it had another change since then.", renderer.Tilde(dir))
	} else {
		r.connect(r.rec.RepoSlug, other)
	}
	return err
}

// entryWithout returns the entry of a folder without the change. Each field and each switch that somebody set again
// since then stays as it is.
func (r *restoration) entryWithout(before, after, now manifest.RepoConfig) manifest.RepoConfig {
	entry, ok := undone(before, after, now), false
	if entry.Vendors, ok = agentsWithout(before.Vendors, after.Vendors, now.Vendors); !ok {
		r.skip("The agents of %s stay as they are, because somebody chose others since then.", renderer.Tilde(repoFolder(now)))
		entry.Vendors = now.Vendors
	}
	entry.Servers = map[string]manifest.ServerToggle{}
	maps.Copy(entry.Servers, now.Servers)
	for name, came := range after.Servers {
		old, had := before.Servers[name]
		if today, there := now.Servers[name]; there && had {
			entry.Servers[name] = undone(old, came, today)
		} else if !had {
			delete(entry.Servers, name)
		}
	}
	for name, old := range before.Servers {
		_, stayed := after.Servers[name]
		if _, there := now.Servers[name]; !stayed && !there {
			entry.Servers[name] = old
		}
	}
	return entry
}

// agentsWithout returns the agents of a repository without a change. It is not ok when none would be left: a repository
// without agents is read only, and nobody wanted that. One that is read only since then stays that way.
func agentsWithout(before, after, now []string) (agents []string, ok bool) {
	sorted := func(agents []string) []string { return slices.Compact(slices.Sorted(slices.Values(agents))) }
	if slices.Equal(sorted(now), sorted(after)) {
		return before, true
	}
	if len(now) == 0 {
		return now, true
	}
	for _, agent := range renderer.Agents {
		had, has, there := slices.Contains(before, agent), slices.Contains(after, agent), slices.Contains(now, agent)
		if had == has && there || had && !has {
			agents = append(agents, agent)
		}
	}
	return sorted(agents), len(agents) > 0 || len(before) == 0
}

// undone returns settings without a change: each field has the value from before it again, unless somebody set another
// one since then.
func undone[T any](before, after, now T) (without T) {
	fields := func(settings T) (values map[string]any) {
		raw, _ := json.Marshal(settings)
		_ = json.Unmarshal(raw, &values)
		return values
	}
	old, came, today := fields(before), fields(after), fields(now)
	for _, names := range []map[string]any{old, came} {
		for name := range names {
			if value, had := old[name]; !reflect.DeepEqual(today[name], came[name]) {
				continue
			} else if had {
				today[name] = value
			} else {
				delete(today, name)
			}
		}
	}
	raw, _ := json.Marshal(today)
	_ = json.Unmarshal(raw, &without)
	return without
}

// connect puts a saved entry into the settings, together with the servers that it needs. One that somebody removed
// after the change stays away.
func (r *restoration) connect(name string, entry manifest.RepoConfig) {
	entry.Servers = maps.Clone(entry.Servers)
	for _, server := range sortedKeys(entry.Servers) {
		srv, there := r.next.Servers[server]
		if !there {
			if _, stayed := r.after.Servers[server]; stayed {
				delete(entry.Servers, server)
				r.skip("%s did not come back, because somebody removed it from MCPScope after this change.", server)
				continue
			}
			srv = r.before.Servers[server]
			if other := sameBrokerID(r.next, server, srv); other != "" {
				delete(entry.Servers, server)
				r.skip("%s did not come back, because %s has its address in MCPScope now.", server, other)
				continue
			}
			r.next.Servers[server], r.back[server] = srv, srv
		}
		if toggle := entry.Servers[server]; toggle.EffectiveExposure() == "gateway" && !worksLive(srv, entry.Vendors) {
			toggle.Exposure = ""
			entry.Servers[server] = toggle
			r.skip("%s goes to new sessions now and not live, because its settings changed.", server)
		}
	}
	dir := repoFolder(entry)
	free := freeName(r.next, r.state, name, dir)
	if free != name {
		r.skip("%s is called %s now, because %s has the name %s.", renderer.Tilde(dir), free, renderer.Tilde(nameHolder(r.next, r.state, name, dir)), name)
	}
	r.next.Repos[free] = entry
}

// sameBrokerID returns the server that answers under the address of another one, or "".
func sameBrokerID(m *manifest.Manifest, name string, srv manifest.ServerConfig) string {
	for _, other := range sortedKeys(m.Servers) {
		if m.Servers[other].EffectiveBrokerID(other) == srv.EffectiveBrokerID(name) {
			return other
		}
	}
	return ""
}

// worksLive reports whether the gateway can offer a server to all agents of a repository.
func worksLive(srv manifest.ServerConfig, agents []string) bool {
	if !srv.UsesDaemonProxy() && !(srv.Transport == "stdio" && srv.AllowDaemonStdio) {
		return false
	}
	return !slices.ContainsFunc(agents, func(agent string) bool { return !srv.AllowsVendor(agent) })
}

// serversBack takes back what the change did to the list of servers, as far as nobody needs it.
func (r *restoration) serversBack() {
	for _, name := range sortedKeys(r.after.Servers) {
		srv, there := r.next.Servers[name]
		if _, old := r.before.Servers[name]; old {
			continue
		}
		if !there {
			if !r.rec.Finished() && r.hasOrphanedKey(r.after.Servers[name]) {
				r.gone[name] = r.after.Servers[name]
			}
			continue
		}
		reason := ""
		if r.next.Global.Servers[name].Enabled {
			reason = "it is on in Global"
		} else if users := usersOf(r.next, name); len(users) > 0 {
			reason = strings.Join(users, ", ") + map[bool]string{true: " uses it", false: " use it"}[len(users) == 1]
		} else if !sameJSON(srv, r.after.Servers[name]) {
			reason = "its settings changed since then"
		} else if r.keyChanged(name, srv) {
			reason = "its key changed since then"
		}
		if reason != "" {
			r.kept = true
			r.skip("MCPScope still has the server %s, because %s.", name, reason)
			continue
		}
		delete(r.next.Servers, name)
		delete(r.next.Global.Servers, name)
		r.gone[name] = srv
	}
	for _, name := range sortedKeys(r.before.Servers) {
		old, srv := r.before.Servers[name], r.next.Servers[name]
		after, stayed := r.after.Servers[name]
		if _, there := r.next.Servers[name]; !there {
			if !stayed && sameBrokerID(r.next, name, old) == "" { // only an undo brings a server back
				r.next.Servers[name], r.back[name] = old, old
			}
			continue
		}
		if stayed && slices.Equal(srv.Vendors, after.Vendors) && !slices.Equal(old.Vendors, after.Vendors) {
			srv.Vendors = r.agentsBack(name, old, after)
			r.next.Servers[name] = srv
		}
	}
}

// agentsBack returns the agents that a server had before the change, together with those that another
// repository came to need since then.
func (r *restoration) agentsBack(name string, old, after manifest.ServerConfig) []string {
	agents := slices.Clone(old.Vendors)
	for _, agent := range renderer.Agents {
		if old.AllowsVendor(agent) || !after.AllowsVendor(agent) {
			continue
		}
		if row := r.next.Global.Servers[name]; row.Enabled && slices.Contains(row.Agents, agent) {
			agents = append(agents, agent)
			r.skip("%s stays open to %s because it is on in Global.", name, agentNames[agent])
		} else if users := r.agentUsers(name, agent); len(users) > 0 {
			agents = append(agents, agent)
			r.skip("%s stays open to %s, because %s began to use it there after this change.", name, agentNames[agent], inWords(users))
		}
	}
	return agents
}

// agentUsers returns the other repositories that need a server for an agent. One that had both before
// the change does not need it: the server was closed to the agent then, and the change opened it there
// by the way.
func (r *restoration) agentUsers(name, agent string) (users []string) {
	for _, slug := range usersOf(r.next, name) {
		repo := r.next.Repos[slug]
		if !slices.Contains(repo.Vendors, agent) || repoFolder(repo) == realPath(r.rec.RepoPath) {
			continue
		}
		was := r.before.Repos[connectedAt(r.before, repoFolder(repo))]
		if _, listed := was.Servers[name]; !listed || !slices.Contains(was.Vendors, agent) {
			users = append(users, slug)
		}
	}
	return users
}

// agentsDiffer reports whether the restore opens or closes a server of a repository for an agent.
func (r *restoration) agentsDiffer(slug string) bool {
	return slices.ContainsFunc(sortedKeys(r.next.Repos[slug].Servers), func(name string) bool {
		now, there := r.now.Servers[name]
		return there && !slices.Equal(now.Vendors, r.next.Servers[name].Vendors)
	})
}

// usersOf returns the repositories that have a server in their list, on or off.
func usersOf(m *manifest.Manifest, server string) (slugs []string) {
	for _, slug := range sortedKeys(m.Repos) {
		if _, listed := m.Repos[slug].Servers[server]; listed {
			slugs = append(slugs, slug)
		}
	}
	return slugs
}

func vaultedRefs(srv manifest.ServerConfig) (refs []string) {
	for _, name := range sortedKeys(srv.Headers) {
		if ref := srv.Headers[name]; strings.HasPrefix(ref, manifest.VaultedHeaderPrefix) {
			refs = append(refs, ref)
		}
	}
	return refs
}

// keyChanged reports whether somebody stored another key for a server after the import.
func (r *restoration) keyChanged(name string, srv manifest.ServerConfig) bool {
	item := r.rec.item("vault")
	if item == nil && r.rec.Server != "" { // the backup of one server notes no keys, so the time has to tell
		item = &BackedUpItem{}
	}
	if item == nil || r.live == nil {
		return false
	}
	done, err := time.Parse(time.RFC3339, r.rec.CompletedAt)
	for _, ref := range vaultedRefs(srv) {
		key, ok := r.live.Get(oauth.HeaderServerID(ref), srv.URL)
		if !ok {
			continue
		}
		stored := slices.IndexFunc(item.StoredKeys, func(k KeyRef) bool { return k.Ref == ref && k.URL == srv.URL })
		if stored >= 0 && !item.StoredKeys[stored].UpdatedAt.Equal(key.UpdatedAt) ||
			stored < 0 && err == nil && key.UpdatedAt.After(done.Add(time.Second)) { // the time has no fractions
			return true
		}
	}
	return false
}

// hasOrphanedKey reports whether the live vault contains a header key planned for srv that no
// server in r.next uses, such as from an import stopped between writing the vault and manifest.
func (r *restoration) hasOrphanedKey(srv manifest.ServerConfig) bool {
	if r.live == nil {
		return false
	}
	for _, ref := range vaultedRefs(srv) {
		if len(keyUsers(r.next, ref, srv.URL)) > 0 {
			continue
		}
		if _, ok := r.live.GetHeader(ref, srv.URL); ok {
			return true
		}
	}
	return false
}

// putKeysBack removes the keys of the servers that went away with their import, and brings back
// the keys of servers that came again. Sign-ins and all other keys stay.
func (r *restoration) putKeysBack() error {
	item := r.rec.item("vault")
	if item == nil || r.keys == nil || len(r.gone)+len(r.back) == 0 {
		return nil
	}
	if err := r.keys.CanSave(); err != nil {
		return err
	}
	now, _, err := describe(item.OriginalPath)
	if err != nil {
		return err
	}
	if !r.kept && item.EntryType == "file" && item.AfterSHA256 != "" && item.AfterSHA256 == now.SHA256 {
		if err := item.putBack(r.bundle, now); err != nil {
			return err
		}
		if !item.sameAs(now) {
			r.report(item.OriginalPath, false)
		}
		return nil
	}
	saved, err := r.savedKeys(item)
	if err != nil {
		return err
	}
	changed := false
	for _, name := range sortedKeys(r.gone) {
		srv := r.gone[name]
		for _, ref := range vaultedRefs(srv) {
			cur, there := r.live.GetHeader(ref, srv.URL)
			if value, had := saved[KeyRef{Ref: ref, URL: srv.URL}]; had {
				if there && cur == value {
					continue
				}
				err = r.keys.PutHeader(ref, srv.URL, value)
			} else {
				if !there || len(keyUsers(r.next, ref, srv.URL)) > 0 {
					continue
				}
				err = r.keys.DeleteHeader(ref, srv.URL)
			}
			if err != nil {
				return err
			}
			changed = true
		}
	}
	for _, name := range sortedKeys(r.back) {
		srv := r.back[name]
		for _, ref := range vaultedRefs(srv) {
			value, had := saved[KeyRef{Ref: ref, URL: srv.URL}]
			if _, there := r.live.GetHeader(ref, srv.URL); there || !had {
				continue
			}
			if err := r.keys.PutHeader(ref, srv.URL, value); err != nil {
				return err
			}
			changed = true
		}
	}
	if changed {
		r.report(item.OriginalPath, false)
	}
	return nil
}

// savedKeys reads the keys of the servers that go or come from the key store of the backup. The
// key that opens it is the one of today, and without a fit there are none.
func (r *restoration) savedKeys(item *BackedUpItem) (map[KeyRef]string, error) {
	values := map[KeyRef]string{}
	raw, err := item.content(r.bundle)
	if raw == nil || err != nil {
		return values, err
	}
	dir, err := os.MkdirTemp(r.bundle, "keys-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	vault := manifest.VaultDir(dir)
	if err := writePrivateFile(filepath.Join(vault, "tokens.enc"), raw, 0o600); err != nil {
		return nil, err
	}
	if err := os.Symlink(filepath.Join(filepath.Dir(item.OriginalPath), "vault.key"), filepath.Join(vault, "vault.key")); err != nil {
		return nil, err
	}
	store, err := oauth.NewStore(dir)
	if err != nil {
		return values, nil
	}
	for _, servers := range []map[string]manifest.ServerConfig{r.gone, r.back} {
		for _, srv := range servers {
			for _, ref := range vaultedRefs(srv) {
				if value, ok := store.GetHeader(ref, srv.URL); ok {
					values[KeyRef{Ref: ref, URL: srv.URL}] = value
				}
			}
		}
	}
	return values, nil
}

func cloneManifest(m *manifest.Manifest) *manifest.Manifest {
	c := *m
	c.Servers, c.Repos = maps.Clone(m.Servers), maps.Clone(m.Repos)
	c.Global.Servers = maps.Clone(m.Global.Servers)
	return &c
}

func sameManifest(a, b *manifest.Manifest) bool { return a != nil && b != nil && sameJSON(a, b) }

func sameJSON(a, b any) bool {
	rawA, errA := json.Marshal(a)
	rawB, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(rawA) == string(rawB)
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
