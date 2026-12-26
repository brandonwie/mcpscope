package migrate

import (
	"cmp"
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

// guess fills in what a backup of version 0.3 does not say: which servers the change added, and which
// ones it took out of a global config. It leaves out what it cannot trace to the change, because that
// can be later work.
func (r *restoration) guess() error {
	later, err := r.laterSettings()
	if err != nil {
		return err
	}
	seen := r.origins()
	r.after = cloneManifest(r.before)
	dir, folder, agents := "", "", []string{}
	if r.rec.RepoPath != "" {
		dir = realPath(r.rec.RepoPath)
		folder = connectedAt(later, dir)
		agents = r.connectedAgents(later.Repos[folder].ClaudeLocalFallback)
		if connectedAt(r.before, dir) != r.rec.RepoSlug { // connecting a folder replaced another one with the same name
			delete(r.after.Repos, r.rec.RepoSlug)
		}
		if folder != "" { // else somebody disconnected it after the change, because that one always made a connection
			was := connectedAt(r.before, dir)
			delete(r.after.Repos, was)
			r.after.Repos[r.rec.RepoSlug] = later.Repos[folder]
			if was != "" { // else its entry only goes away
				r.after.Repos[r.rec.RepoSlug] = r.connected(r.before.Repos[was], later.Repos[folder], agents)
			}
		}
	}
	added := map[string]manifest.ServerConfig{}
	for name, srv := range later.Servers {
		old, known := r.before.Servers[name]
		_, listed := later.Repos[folder].Servers[name]
		if known {
			for _, agent := range agents { // a connect opened the servers of its folder, and only for its own agents
				if (listed || folder == "") && !old.AllowsVendor(agent) && srv.AllowsVendor(agent) {
					old.Vendors = slices.Sorted(slices.Values(append([]string{agent}, old.Vendors...)))
				}
			}
			r.after.Servers[name] = old
			continue
		}
		if came := asAdded(srv); seen.has(name, srv) && (dir == "" || listed && adopted(name, came)) {
			r.after.Servers[name], added[name] = came, srv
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

// connected returns the entry of the folder as the connect left it. What is there later tells that only where version 0.3
// can have written it: a connect chose the agents and turned servers on for new sessions. It never turned one off, made
// one live or took one away, and it left the worktrees and the gateway as they were. All that is later work.
func (r *restoration) connected(before, later manifest.RepoConfig, agents []string) manifest.RepoConfig {
	entry := before
	entry.Path, entry.ClaudeLocalFallback, entry.Worktrees = later.Path, later.ClaudeLocalFallback, cmp.Or(before.Worktrees, "auto")
	entry.Vendors, entry.Servers = agents, map[string]manifest.ServerToggle{}
	maps.Copy(entry.Servers, before.Servers)
	for _, name := range sortedKeys(later.Servers) {
		old, listed := before.Servers[name]
		switch now := later.Servers[name]; {
		case now == manifest.ServerToggle{Enabled: true}, !listed && !now.Enabled:
			entry.Servers[name] = now
		case now.Enabled && !old.Enabled:
			r.skip("%s stays live in %s, because nothing says whether this change turned it on.", name, renderer.Tilde(repoFolder(later)))
		}
	}
	return entry
}

// connectedAgents returns the agents that a connect of version 0.3 gave its folder: it saved the files of just these. With
// fallback, that can be Claude Code's own settings.
func (r *restoration) connectedAgents(fallback bool) (agents []string) {
	for _, item := range r.rec.Items {
		if (item.Kind == "repo_stub" || fallback && item.Kind == "global_config" && item.Vendor == "claude") && !slices.Contains(agents, item.Vendor) {
			agents = append(agents, item.Vendor)
		}
	}
	return slices.Sorted(slices.Values(agents))
}

// asAdded returns a server without the settings that no connect and no import of version 0.3 wrote. Somebody made
// those later.
func asAdded(srv manifest.ServerConfig) manifest.ServerConfig {
	return manifest.ServerConfig{Transport: srv.Transport, URL: srv.URL, BrokerID: srv.BrokerID, AuthTier: srv.AuthTier, Command: srv.Command, Args: srv.Args, Headers: srv.Headers, Env: srv.Env}
}

// adopted reports whether a server looks as a connect of version 0.3 wrote it.
func adopted(name string, srv manifest.ServerConfig) bool {
	return sameJSON(srv, manifest.ServerConfig{Transport: "http", URL: srv.URL, BrokerID: name, AuthTier: "broker"})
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
		removed, _, _ := item.config().compare(saved, now)
		var refs []EntryRef
		for _, e := range removed {
			_, changed := there[e.key()]
			ownFolder := len(e.Object) == 1 || e.Object[1] == dir
			switch {
			case changed || !ownFolder:
			case e.leadsToMCPScope() || servedAs(served, e):
				refs = append(refs, e.EntryRef)
			default:
				r.skip("%s", item.notTraced(e))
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

// linksBefore returns the links of the owner that connects of version 0.3 replaced in a folder, by their places. It told
// nobody, and only its backups know. Links to files that still older versions made do not count.
func linksBefore(stateDir, folder string) map[string]string {
	links := map[string]string{}
	list, _ := ListBackups(stateDir) // the newest first
	for _, rec := range list {
		switch settings := rec.item("manifest"); {
		case !renderer.SameFolder(rec.RepoPath, folder) || !rec.Finished() || rec.RestoredAt != "":
			continue
		case rec.Kind == "disconnect":
			return links // it told what was before that
		case rec.Kind != "connect" || settings == nil || settings.AfterRel != "":
			continue
		}
		for _, item := range rec.Items {
			place, target := item.OriginalPath, item.SymlinkTarget
			if item.Referent != nil {
				target = item.Referent.OriginalPath
			}
			_, gone := os.Readlink(place)
			old := strings.Contains(target, oldFolder+"/") || strings.Contains(target, "mcpscope/rendered/")
			if item.Kind == "repo_stub" && item.EntryType == "symlink" && gone != nil && !old && links[place] == "" {
				links[place] = item.SymlinkTarget
			}
		}
	}
	return links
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
		if list[i].CreatedAt > r.rec.CreatedAt && item != nil && item.file().EntryType == "file" && item.OriginalPath == r.rec.item("manifest").OriginalPath {
			return manifest.Load(filepath.Join(backupsRoot(r.state), list[i].ID, item.file().SnapshotRel))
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
