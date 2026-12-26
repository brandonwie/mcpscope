package onboard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/words"
)

type ApplyOptions struct {
	Options
	PlanSHA                           string
	Servers                           []string
	VaultHeaders, PruneGlobal, DryRun bool
}
type ApplyResult struct {
	DryRun          bool                `json:"dry_run"`
	PlanSHA256      string              `json:"plan_sha256"`
	BackupID        string              `json:"backup_id,omitempty"`
	ImportedServers []string            `json:"imported_servers"`
	VaultedServers  []string            `json:"vaulted_servers"`
	SkippedServers  []string            `json:"skipped_servers"`
	PrunedGlobal    []string            `json:"pruned_global"`
	PrunedServers   map[string][]string `json:"pruned_servers,omitempty"`
	Warnings        []string            `json:"warnings"`
}

type header struct{ ref, url, value string }
type changeSet struct {
	secrets []header
	prune   map[string]map[string]bool
	updated map[string][]byte
}

// drop notes the entries of a server that go away. MCPScope changes the global settings of only three agents.
func (ch *changeSet) drop(c Candidate) {
	for _, src := range c.Sources {
		switch src.Vendor {
		case "codex", "claude", "agy":
			if ch.prune[src.ConfigPath] == nil {
				ch.prune[src.ConfigPath] = map[string]bool{}
			}
			ch.prune[src.ConfigPath][src.ServerName] = true
		}
	}
}

func Apply(o ApplyOptions) (*ApplyResult, error) {
	if err := o.defaults(); err != nil {
		return nil, err
	}
	r := &ApplyResult{DryRun: o.DryRun, ImportedServers: []string{}, VaultedServers: []string{}, SkippedServers: []string{}, PrunedGlobal: []string{}, Warnings: []string{}}
	var cfg manifest.BrokerConfig
	before := []string{} // what an import before this one left
	for _, u := range migrate.UnfinishedChanges(o.StateDir, o.ManifestPath) {
		if u.RepoPath == "" {
			before = append(before, u.Note+" "+u.Repair)
		}
	}
	apply := func() error {
		i, err := inspect(o.Options)
		if err != nil {
			return err
		}
		if o.PlanSHA != "" && o.PlanSHA != i.plan.PlanSHA256 {
			return errors.New("the list changed since you looked, so nothing was imported: check it and import again (onboarding plan SHA mismatch)")
		}
		r.PlanSHA256, r.Warnings = i.plan.PlanSHA256, append(before, i.plan.Warnings...)
		changes, err := i.prepare(o, r)
		if err != nil {
			return err
		}
		if keys := oauth.FindDamage(o.StateDir); keys.Err != nil { // a dry run shows this too
			return fmt.Errorf("nothing was imported: %w", keys)
		}
		if o.DryRun {
			return nil
		}
		cfg = i.catalog.Broker
		store, err := oauth.NewStore(o.StateDir)
		if err != nil {
			return err
		}
		return store.WithWriteLock(func(w *oauth.Writer) error {
			check := func() error {
				fresh, err := inspect(o.Options)
				if err != nil {
					return err
				}
				// An editor does not take the lock, and its change would get lost here.
				if fresh.plan.PlanSHA256 != r.PlanSHA256 || !bytes.Equal(fresh.manifestRaw, i.manifestRaw) {
					return errors.New("some settings changed just before the import: check the list and import again (onboarding sources changed before apply)")
				}
				return nil
			}
			r.BackupID, err = migrate.OnboardTransaction(o.StateDir, o.ManifestPath, w.Path(), r.PlanSHA256, i.catalog, r.PrunedGlobal, check, func(opts renderer.Options) error {
				for _, h := range changes.secrets {
					if err := w.PutHeader(h.ref, h.url, h.value); err != nil {
						return err
					}
				}
				if err := manifest.Save(o.ManifestPath, i.catalog); err != nil {
					return err
				}
				for _, path := range r.PrunedGlobal {
					err := i.writePruned(opts, path, changes)
					if errors.Is(err, renderer.ErrFileChanged) {
						return fmt.Errorf("an agent changed %s during the import: check the list and import again (global config changed during apply)", words.Path(path))
					}
					if err != nil {
						return err
					}
				}
				return nil
			})
			return err
		})
	}
	if o.DryRun {
		return r, apply()
	}
	if err := manifest.WithLock(o.ManifestPath, apply); err != nil {
		return nil, err
	}
	_ = reloadAfter(cfg, o.StateDir, r.BackupID)
	return r, nil
}

func (i *inventory) writePruned(opts renderer.Options, path string, changes *changeSet) error {
	return renderer.Again(func() error {
		current, target, mode, err := readRegularFileLimited(path)
		if err != nil {
			return err
		}
		if target != i.targets[path] {
			return fmt.Errorf("the link at %s changed during import. Check the list and try again", words.Path(path))
		}
		next := changes.updated[path]
		if !bytes.Equal(current, i.files[path]) {
			if !migrate.SameGlobalServers(path, i.files[path], current) {
				return fmt.Errorf("the servers in %s changed during import. Check the list and try again", words.Path(path))
			}
			next, _, err = pruneFile(path, current, changes.prune[path])
			if err != nil {
				return err
			}
		}
		return migrate.WriteGlobalConfigVerified(opts, path, target, mode, current, next)
	})
}

// Reload is best effort. Offline daemons read the new state on startup.
func Reload(cfg manifest.BrokerConfig, stateDir string) error {
	return reloadAfter(cfg, stateDir, "")
}

func reloadAfter(cfg manifest.BrokerConfig, stateDir, backupID string) error {
	if cfg.SocketPath == "" || cfg.SocketPath == manifest.DefaultBroker().SocketPath {
		cfg.SocketPath = manifest.SocketPath(stateDir)
	}
	bc, err := broker.NewClient(cfg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if backupID != "" {
		return bc.ReloadAfterBackup(ctx)
	}
	return bc.Reload(ctx)
}

func (i *inventory) prepare(o ApplyOptions, r *ApplyResult) (*changeSet, error) {
	ch := &changeSet{prune: map[string]map[string]bool{}, updated: map[string][]byte{}}
	selected := map[string]bool{}
	for _, id := range o.Servers {
		selected[strings.TrimSpace(id)] = true
	}
	for _, c := range i.plan.Candidates {
		if len(o.Servers) > 0 && !selected[c.ID] {
			continue
		}
		delete(selected, c.ID)
		if !c.Importable && !(o.VaultHeaders && c.VaultImportable) {
			if o.PruneGlobal && c.SkipReason == "already_in_catalog" && i.catalog.Servers[c.ID].UsesDaemonProxy() {
				if i.hasKeys(o.StateDir, c.ID) {
					ch.drop(c) // an earlier import left them there
				} else {
					r.Warnings = append(r.Warnings, fmt.Sprintf("%s stays in the global settings of your agents, because MCPScope does not have the key that is there.", c.ID))
				}
			}
			r.SkippedServers = append(r.SkippedServers, c.ID)
			continue
		}
		s := i.configs[c.ID]
		if s.UsesDaemonProxy() {
			s.BrokerID = c.ID
		}
		if c.VaultImportable {
			stored, keys, err := keysOut(c.ID, s)
			if err != nil {
				return nil, fmt.Errorf("the headers of %s cannot be stored: %w", c.ID, err)
			}
			s, ch.secrets = stored, append(ch.secrets, keys...)
			r.VaultedServers = append(r.VaultedServers, c.ID)
		}
		i.catalog.Servers[c.ID] = s
		r.ImportedServers = append(r.ImportedServers, c.ID)
		if o.PruneGlobal && s.UsesDaemonProxy() {
			ch.drop(c)
		}
	}
	if len(selected) > 0 {
		return nil, fmt.Errorf("your agents have no server that would be called %s (unknown onboarding candidate)", strings.Join(slices.Sorted(maps.Keys(selected)), " or "))
	}
	if err := i.catalog.Validate(); err != nil {
		return nil, err
	}
	for _, path := range slices.Sorted(maps.Keys(ch.prune)) {
		raw := i.files[path]
		updated, twice, err := pruneFile(path, raw, ch.prune[path])
		if err != nil {
			return nil, err
		}
		if len(twice) > 0 {
			r.Warnings = append(r.Warnings, fmt.Sprintf("%s: %s. Until then they stay.", words.Path(path), renderer.TwiceReason(twice)))
		}
		if !bytes.Equal(updated, raw) {
			if r.PrunedServers == nil {
				r.PrunedServers = map[string][]string{}
			}
			for _, id := range slices.Sorted(maps.Keys(ch.prune[path])) {
				if !slices.Contains(twice, id) {
					r.PrunedServers[path] = append(r.PrunedServers[path], id)
				}
			}
			ch.updated[path] = updated
			r.PrunedGlobal = append(r.PrunedGlobal, path)
		}
	}
	return ch, nil
}

// hasKeys tells whether the key store has each key that the agents have for a server of an earlier import.
func (i *inventory) hasKeys(stateDir, id string) bool {
	_, keys, err := keysOut(id, i.configs[id])
	if err != nil || len(keys) == 0 {
		return err == nil
	}
	store, err := oauth.NewStore(stateDir)
	return err == nil && !slices.ContainsFunc(keys, func(h header) bool {
		value, ok := store.GetHeader(h.ref, h.url)
		return !ok || value != h.value
	})
}

// pruneFile takes servers out of a file of the owner. Everything else in it stays as it is, and so do the servers that
// JSON has twice.
func pruneFile(path string, raw []byte, ids map[string]bool) (text []byte, twice []string, err error) {
	if strings.HasSuffix(path, ".toml") {
		updated, err := renderer.RemoveCodexServers(string(raw), ids)
		return []byte(updated), nil, err
	}
	doc, err := renderer.ParseJSON(raw)
	if err != nil {
		return nil, nil, err
	}
	key := "mcpServers"
	if names, _, err := doc.Entries(key); err != nil || len(names) == 0 {
		key = "servers"
	}
	twice = slices.DeleteFunc(doc.Twice(key), func(name string) bool { return !ids[name] })
	for name := range ids {
		if !slices.Contains(twice, name) && !doc.Drop([]string{key}, name) {
			return nil, nil, fmt.Errorf("the server %s is not in the file any more", name)
		}
	}
	return doc.Bytes(), twice, nil
}
