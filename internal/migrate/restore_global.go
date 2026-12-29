package migrate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// A Global backup is about a single grant. Reconcile against today's
// repositories so newer worktrees participate and unrelated choices survive.
// Never copy a stale manifest or a complete personal configuration over it.
func (r *restoration) restoreGlobal() error {
	if err := verifySnapshots(r.bundle, r.rec.restoreItems(false)); err != nil {
		return err
	}
	before, after, err := r.rec.manifests(r.bundle)
	if err != nil {
		return err
	}
	if before == nil || after == nil {
		return errors.New("missing Global change plan")
	}
	now, err := manifest.Load(r.rec.ManifestPath)
	if err != nil {
		return err
	}
	name := r.rec.GlobalServer
	had, wrote, have := before.Global.Servers[name], after.Global.Servers[name], now.Global.Servers[name]
	if !r.rec.Finished() {
		// The locked receipts still belong to this write only while the
		// settings are exactly on one side of its journal.
		if !sameManifest(now, after) && !sameManifest(now, before) {
			return errors.New("settings changed after this interrupted Global change. Its private backup has been kept")
		}
		b := &change{BackupRecord: r.rec, state: r.state, bundle: r.bundle, wrote: map[string]string{}, first: map[string]BackedUpItem{}, failed: true}
		// The last open note is the only record of some partially written
		// files. Sweep them while that note is still last in the journal.
		renderer.RemoveTemps(renderer.Options{StateDir: r.state})
		if err := b.rollback(); err != nil {
			return err
		}
		r.rep.RestoredItems = append(r.rep.RestoredItems, r.rec.ManifestPath)
		r.markRestored(true)
		_ = os.Remove(filepath.Join(r.bundle, notesFile))
		return nil
	}
	if !reflect.DeepEqual(wrote, have) || !sameJSON(now.Servers[name], after.Servers[name]) {
		return fmt.Errorf("the Global setting or account of %s changed again. Review it in Global instead", name)
	}
	opts := GlobalOptions{Server: name, Enabled: had.Enabled, ManifestPath: r.rec.ManifestPath, StateDir: r.state}
	if had.Enabled {
		opts.Agents = had.Agents
	}
	g := globalChange{GlobalOptions: opts, restoreOf: r.rec.ID}
	if err := g.plan(); err != nil {
		return err
	}
	// Only a matching, backed-up original may be replaced again by Undo.
	if had.Enabled && len(g.report.Blocked) > 0 {
		for _, p := range g.report.Blocked {
			if !p.Replace {
				return errors.New(p.Reason)
			}
		}
		g.Replace = true
		g.personal = personalRecord{}
		g.repos = nil
		if err := g.plan(); err != nil {
			return err
		}
		for _, e := range g.personal.Entries {
			if e.Previous == "" || e.Sum != "" {
				continue
			}
			item := r.rec.at(e.Path)
			if item == nil {
				return errors.New("the agent settings moved since this backup")
			}
			found := false
			for _, a := range item.Added {
				if a.Name == name && len(a.Object) <= 2 {
					raw, err := os.ReadFile(e.Path)
					if err != nil {
						return err
					}
					cfg, err := parseGlobal(e.Path, raw)
					if err != nil {
						return err
					}
					found = cfg.byKey()[personalRef(e.Agent, name).key()].is(a)
				}
			}
			if !found {
				return fmt.Errorf("the personal entry for %s changed since this backup", name)
			}
		}
	}
	if err := g.apply(); err != nil {
		return err
	}
	r.rep.RestoredItems = append(r.rep.RestoredItems, r.rec.ManifestPath)
	for _, e := range g.personal.Entries {
		r.rep.RestoredItems = append(r.rep.RestoredItems, e.Path)
	}
	r.finish(g.report.BackupID, true)
	return nil
}
