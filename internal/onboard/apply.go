package onboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

type ApplyOptions struct {
	Options
	PlanSHA                           string
	Servers                           []string
	VaultHeaders, PruneGlobal, DryRun bool
}
type ApplyResult struct {
	DryRun          bool     `json:"dry_run"`
	PlanSHA256      string   `json:"plan_sha256"`
	BackupID        string   `json:"backup_id,omitempty"`
	ImportedServers []string `json:"imported_servers"`
	VaultedServers  []string `json:"vaulted_servers"`
	SkippedServers  []string `json:"skipped_servers"`
	PrunedGlobal    []string `json:"pruned_global"`
	Warnings        []string `json:"warnings"`
}

type header struct{ ref, url, value string }
type changeSet struct {
	secrets []header
	prune   map[string]map[string]bool
	updated map[string][]byte
}

func Apply(o ApplyOptions) (*ApplyResult, error) {
	if err := o.defaults(); err != nil {
		return nil, err
	}
	r := &ApplyResult{DryRun: o.DryRun, ImportedServers: []string{}, VaultedServers: []string{}, SkippedServers: []string{}, PrunedGlobal: []string{}}
	var cfg manifest.BrokerConfig
	apply := func() error {
		i, err := inspect(o.Options)
		if err != nil {
			return err
		}
		if o.PlanSHA != "" && o.PlanSHA != i.plan.PlanSHA256 {
			return errors.New("onboarding plan SHA mismatch; rescan before applying")
		}
		r.PlanSHA256, r.Warnings = i.plan.PlanSHA256, i.plan.Warnings
		changes, err := i.prepare(o, r)
		if err != nil || o.DryRun {
			return err
		}
		cfg = i.catalog.Broker
		store, err := oauth.NewStore(o.StateDir)
		if err != nil {
			return err
		}
		return store.WithWriteLock(func(w *oauth.Writer) error {
			check := func() error {
				fresh, err := Scan(o.Options)
				if err != nil {
					return err
				}
				if fresh.PlanSHA256 != r.PlanSHA256 {
					return errors.New("onboarding sources changed before apply")
				}
				return nil
			}
			r.BackupID, err = migrate.OnboardTransaction(o.StateDir, o.ManifestPath, w.Path(), r.PlanSHA256, r.PrunedGlobal, check, func() error {
				for _, h := range changes.secrets {
					if err := w.PutHeader(h.ref, h.url, h.value); err != nil {
						return err
					}
				}
				if err := manifest.Save(o.ManifestPath, i.catalog); err != nil {
					return err
				}
				for _, path := range r.PrunedGlobal {
					current, err := os.ReadFile(path)
					if err != nil {
						return err
					}
					if !bytes.Equal(current, i.files[path]) {
						return errors.New("global config changed during apply")
					}
					if err := migrate.WriteGlobalConfigVerified(path, i.targets[path], i.modes[path], changes.updated[path]); err != nil {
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
	Reload(cfg, o.StateDir)
	return r, nil
}

// Reload is best effort. Offline daemons read the new state on startup.
func Reload(cfg manifest.BrokerConfig, stateDir string) {
	if cfg.SocketPath == "" || cfg.SocketPath == manifest.DefaultBroker().SocketPath {
		cfg.SocketPath = manifest.SocketPath(stateDir)
	}
	if bc, err := broker.NewClient(cfg); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = bc.Reload(ctx)
	}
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
			r.SkippedServers = append(r.SkippedServers, c.ID)
			continue
		}
		s := i.configs[c.ID]
		if s.UsesDaemonProxy() {
			s.BrokerID = c.ID
		}
		if c.VaultImportable {
			refs := map[string]bool{}
			for _, k := range c.HeaderKeys {
				v := s.Headers[k]
				if isNonSecretStaticHeader(k, v) || (strings.HasPrefix(v, "${") && strings.HasSuffix(v, "}") && manifest.IsSafeSecretRef(v)) {
					continue
				}
				ref := HeaderRef(c.ID, k)
				if refs[ref] || strings.ContainsAny(v, "\r\n") {
					return nil, errors.New("invalid or conflicting header values")
				}
				refs[ref] = true
				ch.secrets = append(ch.secrets, header{ref, s.URL, v})
				s.Headers[k] = ref
			}
			r.VaultedServers = append(r.VaultedServers, c.ID)
		}
		i.catalog.Servers[c.ID] = s
		r.ImportedServers = append(r.ImportedServers, c.ID)
		if o.PruneGlobal && s.UsesDaemonProxy() {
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
	}
	if len(selected) > 0 {
		return nil, errors.New("unknown onboarding candidate")
	}
	if err := i.catalog.Validate(); err != nil {
		return nil, err
	}
	r.PrunedGlobal = slices.Sorted(maps.Keys(ch.prune))
	for _, path := range r.PrunedGlobal {
		raw := i.files[path]
		ids := ch.prune[path]
		if strings.HasSuffix(path, ".toml") {
			updated, err := renderer.RemoveCodexServers(string(raw), ids)
			if err != nil {
				return nil, err
			}
			ch.updated[path] = []byte(updated)
		} else {
			updated, err := pruneJSON(raw, ids)
			if err != nil {
				return nil, err
			}
			ch.updated[path] = updated
		}
	}
	return ch, nil
}

func marshalNoEscape(v any, indent bool) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if indent {
		enc.SetIndent("", "  ")
	}
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if !indent {
		out = bytes.TrimSuffix(out, []byte("\n"))
	}
	return out, nil
}

func pruneJSON(raw []byte, ids map[string]bool) ([]byte, error) {
	var root, servers map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	key := "mcpServers"
	if trimmed := bytes.TrimSpace(root[key]); len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		key = "servers"
	}
	if err := json.Unmarshal(root[key], &servers); err != nil {
		return nil, err
	}
	for name := range ids {
		if _, ok := servers[name]; !ok {
			return nil, fmt.Errorf("missing global server %q", name)
		}
		delete(servers, name)
	}
	data, err := marshalNoEscape(servers, false)
	if err != nil {
		return nil, err
	}
	root[key] = data
	return marshalNoEscape(root, true)
}
