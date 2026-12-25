package migrate

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// guess fills in what a backup of version 0.3 does not say, and one of an import that was stopped in
// the middle: which servers the change added, and which ones it took out of a global config.
// It leaves out what it cannot trace to the change, because that can be later work.
func (r *restoration) guess() error {
	later, err := r.laterSettings()
	if err != nil {
		return err
	}
	seen := r.origins()
	r.after = cloneManifest(r.before)
	dir, folder := "", ""
	if r.rec.RepoPath != "" {
		dir = realPath(r.rec.RepoPath)
		folder = connectedAt(later, dir)
		if connectedAt(r.before, dir) != r.rec.RepoSlug { // connecting a folder replaced another one with the same name
			delete(r.after.Repos, r.rec.RepoSlug)
		}
	}
	added := map[string]manifest.ServerConfig{}
	for name, srv := range later.Servers {
		old, known := r.before.Servers[name]
		if known {
			// No agents in the list means all of them, so a connect cannot add any there.
			if r.rec.Kind == "connect" && len(old.Vendors) > 0 && len(srv.Vendors) > len(old.Vendors) {
				old.Vendors = srv.Vendors
				r.after.Servers[name] = old
			}
			continue
		}
		_, listed := later.Repos[folder].Servers[name]
		if seen.has(name, srv) && (dir == "" || listed && adopted(name, srv)) {
			r.after.Servers[name], added[name] = srv, srv
		}
	}
	served := added
	switch { // the prune of a connect also took servers that MCPScope knew before
	case folder != "":
		served = map[string]manifest.ServerConfig{}
		for name := range later.Repos[folder].Servers {
			served[name] = later.Servers[name]
		}
	case dir != "": // it is disconnected by then, so any server can have been on there
		served = maps.Clone(r.before.Servers)
		maps.Copy(served, later.Servers)
	}
	return r.guessGlobals(dir, served)
}

// adopted reports whether a server looks as a connect of version 0.3 wrote it.
func adopted(name string, srv manifest.ServerConfig) bool {
	return sameJSON(srv, manifest.ServerConfig{Transport: "http", URL: srv.URL, BrokerID: name, AuthTier: "broker", Vendors: srv.Vendors})
}

// guessGlobals finds the servers that the change took out of the global agent configs: they were
// there before, they are missing now, and MCPScope serves them. The report names all other ones that
// are missing, because the text that the backup has of them can be the last one.
func (r *restoration) guessGlobals(dir string, served map[string]manifest.ServerConfig) error {
	for i := range r.rec.Items {
		item := &r.rec.Items[i]
		if item.Kind != "global_config" {
			continue
		}
		saved, err := item.content(r.bundle)
		if err != nil {
			return err
		}
		now, err := os.ReadFile(item.OriginalPath)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		there := map[string]globalEntry{}
		if g, err := parseGlobal(item.OriginalPath, now); err == nil {
			there = g.byKey()
		}
		removed, _ := compareGlobals(item.OriginalPath, saved, now)
		var refs []EntryRef
		for _, e := range removed {
			_, changed := there[e.key()]
			ownFolder := len(e.Object) == 1 || e.Object[1] == dir
			switch {
			case changed || !ownFolder || e.leadsToMCPScope():
			case servedAs(served, e):
				refs = append(refs, e.EntryRef)
			default:
				r.skip("%s was in %s before this change and is not there now. It did not come back, because nothing says that the change removed it.", e.Name, renderer.Tilde(item.OriginalPath))
			}
		}
		r.globals[item.OriginalPath] = takenEntries{removed: refs}
	}
	return nil
}

// servedAs reports whether MCPScope has a server with the name or the address of a global entry. The
// prune of version 0.3 went by the name, also for a local server.
func servedAs(served map[string]manifest.ServerConfig, e globalEntry) bool {
	address := e.server().URL
	for name, srv := range served {
		if name == e.Name || address != "" && srv.Transport == "http" && urlsEquivalent(srv.URL, address) {
			return true
		}
	}
	return false
}

// laterSettings returns the settings that are the closest to the end of the change: those that the
// next backup saved, else those of today.
func (r *restoration) laterSettings() (*manifest.Manifest, error) {
	list, err := ListBackups(r.state) // the newest first
	if err != nil {
		return nil, err
	}
	for i := len(list) - 1; i >= 0; i-- {
		item := list[i].item("manifest")
		if list[i].CreatedAt > r.rec.CreatedAt && item != nil && item.EntryType == "file" && item.OriginalPath == r.rec.item("manifest").OriginalPath {
			return manifest.Load(filepath.Join(backupsRoot(r.state), list[i].ID, item.SnapshotRel))
		}
	}
	return r.now, nil
}

// origins lists the servers in the config files that a change could read, as they were saved and
// as they are now.
type origins []scanner.DiscoveredServer

func (list origins) has(name string, srv manifest.ServerConfig) bool {
	return slices.ContainsFunc(list, func(s scanner.DiscoveredServer) bool {
		if srv.Transport == "http" {
			return s.Transport == "http" && urlsEquivalent(s.URL, srv.URL)
		}
		// An import adds a number to a name that is taken.
		return s.Transport == "stdio" && manifest.ContractHome(s.Command) == srv.Command && strings.HasPrefix(name, sanitizeSlug(s.Name))
	})
}

func (r *restoration) origins() (list origins) {
	add := func(path, format string) {
		if cfg, _ := scanner.InspectConfigFile("", path, format); cfg != nil {
			list = append(list, cfg.Servers...)
		}
	}
	for i := range r.rec.Items {
		item := &r.rec.Items[i]
		if item.Kind != "repo_stub" && item.Kind != "global_config" {
			continue
		}
		format := formatOf(item.OriginalPath, item.Vendor)
		if item.Referent != nil {
			item = item.Referent
		}
		switch path := filepath.Join(r.bundle, item.SnapshotRel); item.EntryType {
		case "file":
			add(path, format)
		case "dir":
			for _, name := range []string{"config.toml", "mcp_config.json"} {
				add(filepath.Join(path, name), format)
			}
		}
	}
	if r.rec.RepoPath == "" {
		if home, err := os.UserHomeDir(); err == nil { // the only source of an import that no review reads
			add(filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json"), "claude")
		}
	}
	if report, err := audit.Run(audit.Options{Manifest: emptyManifest(r.now.Broker), RepoPath: r.rec.RepoPath}); err == nil {
		sources := report.GlobalSources
		if r.rec.RepoPath != "" && len(report.Repos) > 0 {
			sources = report.Repos[0].Sources
		}
		for _, src := range sources {
			if src.Scope != "claude_project" {
				add(src.ConfigPath, src.Vendor)
			}
		}
	}
	return list
}

// formatOf tells the scanner how to read the file of an agent.
func formatOf(path, agent string) string {
	switch {
	case agent != "":
		return agent
	case filepath.Ext(path) == ".toml":
		return "codex"
	case filepath.Base(path) == "mcp_config.json":
		return "agy"
	}
	return "claude"
}
