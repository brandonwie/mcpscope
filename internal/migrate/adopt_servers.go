package migrate

import (
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/words"
)

// keptServer is a server in a config file that connecting does not take over.
type keptServer struct {
	name, agent string
	secret      bool
	note        string // stands behind the name in the report, and the app looks for it
}

// entryBehind returns the name of the entry that a new folder has belonged to so far, or "". The
// config files of a linked worktree belong to its main repository, and those of a folder that
// somebody moved or copied still lead to the old entry. The folder starts with the agents and
// switches of that entry, because connecting would take the servers away from its agents otherwise.
func (c *connection) entryBehind() string {
	names := []string{c.folder.Keeper}
	for _, s := range c.routed() {
		names = append(names, repoBehind(s))
	}
	for _, name := range names {
		if _, ok := c.m.Repos[name]; ok {
			return name
		}
	}
	return ""
}

// routed returns the servers that the agents of a new folder have through MCPScope already. A file
// that Git shares does not count: it can come from other people, and connecting does not change it.
func (c *connection) routed() (list []audit.AuditedServer) {
	if c.folder.Known {
		return nil
	}
	for _, src := range c.rep.Audit.Sources {
		if own := src.Scope == "repo" || src.Scope == "claude_project" && src.ProjectRoot == c.folder.Path; !own || src.GitTracked || !c.chosen(src) {
			continue
		}
		for _, s := range src.Servers {
			if s.RoutesThroughSelf && !s.Disabled && !s.Overridden {
				list = append(list, s)
			}
		}
	}
	return list
}

// repoBehind returns the name of the repository in an entry that leads to MCPScope. Entries of very
// old versions have none.
func repoBehind(s audit.AuditedServer) string {
	if s.Transport != "http" {
		return s.ShimRepo
	}
	u, err := url.Parse(s.URL)
	if err != nil {
		return ""
	}
	if slug, gateway := manifest.ParseGatewayPath(u.Path); gateway {
		return slug
	}
	slug, _, _ := manifest.ParseBrokerPath(u.Path)
	return slug
}

// startServers returns the servers that a new folder brings along, because its agents have them
// through MCPScope already. Their switches come with the old entry. After a disconnect there is
// none any more, and then the servers are on.
func (c *connection) startServers() map[string]bool {
	if c.behind == "" {
		for _, s := range c.routed() {
			if c.serves(s.Name) {
				c.repo.Servers[s.Name] = manifest.ServerToggle{Enabled: true}
			}
		}
	}
	brought := map[string]bool{}
	for name, toggle := range c.repo.Servers {
		if !c.folder.Known && toggle.Enabled && c.serves(name) {
			brought[name] = true
		}
	}
	return brought
}

// serves reports whether MCPScope has a server that agents get through it.
func (c *connection) serves(name string) bool {
	srv, ok := c.m.Servers[name]
	return ok && (srv.Transport == "stdio" || srv.UsesDaemonProxy())
}

// pickServers decides which servers go through MCPScope. A switch that the repository has already
// stays as it is, also when its server is in a config file again.
func (c *connection) pickServers() error {
	adopted, foundIn := c.startServers(), map[string][]string{}
	for _, name := range c.Servers {
		if name = strings.TrimSpace(name); name == "" {
			continue
		}
		if _, ok := c.m.Servers[name]; !ok {
			return fmt.Errorf("unknown server %q in manifest catalog", name)
		}
		toggle := c.repo.Servers[name] // it keeps its mode
		toggle.Enabled, toggle.Inherited = true, false
		c.repo.Servers[name], adopted[name] = toggle, true
	}
	sources, err := c.sources()
	if err != nil {
		return err
	}
	// An agent left out of the connect must not choose the server for an agent
	// that has its own entry with the same name.
	chosen, disabled := map[string]bool{}, map[string]bool{}
	for _, src := range sources {
		if !slices.Contains(c.repo.Vendors, src.Vendor) {
			continue
		}
		for _, s := range src.Servers {
			switch {
			case s.Overridden:
				continue
			case !s.Disabled:
				chosen[s.Name] = true
			case !s.RoutesThroughSelf && c.writes(src):
				srv := c.m.Servers[s.Name]
				if srv.DefaultEnabled && srv.SupportsDefault() && srv.AllowsVendor(src.Vendor) {
					disabled[s.Name] = true
				}
			}
		}
	}
	// A local off takes precedence over a computer default and entries in
	// unselected agents. Keep an existing switch, --servers or another selected
	// agent's active entry ahead of this fallback.
	for _, name := range sortedKeys(disabled) {
		if _, listed := c.repo.Servers[name]; !listed && !chosen[name] {
			c.repo.Servers[name] = manifest.ServerToggle{Enabled: false}
			chosen[name] = true
			c.rep.Notes = append(c.rep.Notes, fmt.Sprintf("%s stays off in this repository because its agent settings turn it off.", name))
		}
	}
	var kept []keptServer
	for _, src := range sources {
		if src.ParseError != "" && !c.writes(src) { // checkFiles refuses the others
			c.rep.Notes = append(c.rep.Notes, fmt.Sprintf("%s: MCPScope cannot read this file (%s), so the servers in it stay as they are.", renderer.Tilde(src.ConfigPath), src.ParseError))
		}
		for _, s := range src.Servers {
			if s.Disabled || s.Overridden || s.RoutesThroughSelf || chosen[s.Name] && !slices.Contains(c.repo.Vendors, src.Vendor) {
				continue
			}
			if s.Name == manifest.GatewayServerName && !c.ShadowOnly {
				note := FileNote{Agent: src.Vendor, Path: src.ConfigPath, Reason: "it has a server with the name mcpscope already, and MCPScope needs this name for its own entry. Give yours another name"}
				c.rep.BlockedFiles = append(c.rep.BlockedFiles, note)
				return fmt.Errorf("%w this file:\n  %s: %s. Or connect read only with --shadow", renderer.ErrRefused, renderer.Tilde(note.Path), note.Reason)
			}
			if why := c.keepServer(s); why != nil {
				why.name, why.agent = s.Name, src.Vendor
				kept = append(kept, *why)
				continue
			}
			if _, listed := c.repo.Servers[s.Name]; !listed {
				c.repo.Servers[s.Name] = manifest.ServerToggle{Enabled: true}
			}
			adopted[s.Name] = true
			foundIn[s.Name] = append(foundIn[s.Name], src.Vendor)
			lost := slices.DeleteFunc(slices.Clone(s.Options), func(name string) bool {
				return src.Vendor == "codex" && name == "tools" // the renderer keeps these answers of the user
			})
			if len(lost) > 0 && slices.Contains(c.repo.Vendors, src.Vendor) {
				c.rep.Notes = append(c.rep.Notes, words.LostSettings(s.Name, src.ConfigPath, lost))
			}
		}
	}
	c.m.Repos[c.folder.Name] = c.repo
	c.m.ApplyRepoDefaults(c.folder.Name)
	c.repo = c.m.Repos[c.folder.Name]
	for name, t := range c.was.Servers {
		if t.Inherited && !c.repo.Servers[name].Enabled {
			delete(adopted, name)
		}
	}
	for name, t := range c.repo.Servers {
		if t.Inherited && (!c.folder.Known || !c.was.Servers[name].Inherited) {
			adopted[name] = true
		}
	}
	if !c.ShadowOnly {
		var had []string
		if c.folder.Known { // a new folder does not change what other repositories get
			had = c.was.Vendors
		}
		openServersToVendors(c.m, c.repo, had, foundIn)
		// A source chosen with --from-config can belong to an agent left out of the write.
		included := func(name, agent string) bool {
			return c.replaces(name, agent) || c.FromConfig != "" && slices.Contains(foundIn[name], agent)
		}
		if src, why := c.rep.Audit.ServerConflict(c.repo.ClaudeLocalFallback, included, nil); why != "" {
			c.rep.BlockedFiles = append(c.rep.BlockedFiles, FileNote{Agent: src.Vendor, Path: src.ConfigPath, Reason: why})
			return fmt.Errorf("%w these files. %s", renderer.ErrRefused, why)
		}
		c.noteOpened()
	}
	c.noteTurnedOn(sources)
	c.reportServers(adopted, kept)
	return nil
}

// writes reports whether a config file is the one that MCPScope writes for its agent.
func (c *connection) writes(src audit.ScopeSource) bool {
	return slices.Contains(c.repo.Vendors, src.Vendor) && src.ConfigPath == renderer.ConfigFile(c.folder.Path, src.Vendor)
}

// noteTurnedOn names the servers that were turned off in the file of one agent. MCPScope writes its own entry there, and
// that one is on.
func (c *connection) noteTurnedOn(sources []audit.ScopeSource) {
	for _, src := range sources {
		for _, s := range src.Servers {
			if s.Disabled && !s.RoutesThroughSelf && c.writes(src) && c.repo.Servers[s.Name].Enabled && c.serves(s.Name) && c.m.Servers[s.Name].AllowsVendor(src.Vendor) {
				c.rep.Notes = append(c.rep.Notes, fmt.Sprintf("%s: %s is turned off in this file, but %s gets it through MCPScope. The backup keeps your own entry.", renderer.Tilde(src.ConfigPath), s.Name, agentNames[src.Vendor]))
			}
		}
	}
}

// sources returns the config files of the folder, or the one that the user chose.
func (c *connection) sources() (sources []audit.ScopeSource, err error) {
	for _, src := range c.rep.Audit.Sources {
		if src.Scope == "repo" && c.chosen(src) {
			sources = append(sources, src)
		}
	}
	if strings.TrimSpace(c.FromConfig) != "" && len(sources) == 0 {
		return nil, fmt.Errorf("config %s not found in audited repo %s", c.FromConfig, c.folder.Path)
	}
	return sources, nil
}

// chosen reports whether a config file counts. Without a choice all of them do.
func (c *connection) chosen(src audit.ScopeSource) bool {
	file := strings.TrimSpace(c.FromConfig)
	return file == "" || realPath(src.ConfigPath) == realPath(file) || filepath.Clean(src.ConfigPath) == filepath.Clean(file)
}

// keepServer says why a server stays as it is, or nil when MCPScope takes it over. A new one
// comes into the list of servers.
func (c *connection) keepServer(s audit.AuditedServer) *keptServer {
	if s.HasInlineSecrets {
		return &keptServer{secret: true}
	}
	if s.Transport != "http" || s.SuggestedAuthTier != "broker" {
		return &keptServer{} // local, or the agent signs in by itself
	}
	if known, ok := c.m.Servers[s.Name]; ok {
		if !known.UsesDaemonProxy() || !urlsEquivalent(known.URL, s.URL) {
			return &keptServer{note: "catalog URL mismatch"}
		}
		return nil
	}
	c.m.Servers[s.Name] = manifest.ServerConfig{Transport: "http", URL: s.URL, BrokerID: s.Name, AuthTier: "broker"}
	if c.m.Validate() != nil {
		delete(c.m.Servers, s.Name)
		return &keptServer{note: "MCPScope cannot use its name or address"}
	}
	return nil
}

// replaces reports whether MCPScope takes the place of an entry in this agent's file.
func (c *connection) replaces(name, agent string) bool {
	_, listed := c.repo.Servers[name]
	return listed && c.serves(name) && c.m.Servers[name].AllowsVendor(agent) && slices.Contains(c.repo.Vendors, agent)
}

func (c *connection) reportServers(adopted map[string]bool, kept []keptServer) {
	for _, k := range kept {
		if c.replaces(k.name, k.agent) {
			adopted[k.name] = true // MCPScope answers under this name here, so it replaces the entry
			continue
		}
		if k.secret {
			c.rep.SkippedSecretServers = append(c.rep.SkippedSecretServers, k.name)
		}
		if k.note != "" {
			k.name += " (" + k.note + ")"
		}
		c.rep.PreservedDirect = append(c.rep.PreservedDirect, k.name)
	}
	c.rep.AdoptedServers = append(c.rep.AdoptedServers, sortedKeys(adopted)...)
	for _, name := range sortedKeys(c.repo.Servers) {
		if c.repo.Servers[name].Enabled && c.serves(name) {
			c.rep.ServersOn = append(c.rep.ServersOn, name)
		}
	}
	for _, list := range []*[]string{&c.rep.PreservedDirect, &c.rep.SkippedSecretServers} {
		slices.Sort(*list)
		*list = slices.Compact(*list)
	}
}

// openServersToVendors extends a server's vendor list when this adoption adds a
// vendor that clearly should get it: the vendor's own config already had the
// server, or the server was open to every vendor the repo had before. A server
// kept to fewer vendors on purpose stays that way.
func openServersToVendors(m *manifest.Manifest, repo manifest.RepoConfig, had []string, foundIn map[string][]string) {
	for name, toggle := range repo.Servers {
		srv, ok := m.Servers[name]
		if !ok || len(srv.Vendors) == 0 || toggle.Inherited {
			continue
		}
		openToAll := len(had) > 0
		for _, v := range had {
			openToAll = openToAll && srv.AllowsVendor(v)
		}
		list := slices.Clone(srv.Vendors)
		for _, v := range repo.Vendors {
			if !srv.AllowsVendor(v) && (slices.Contains(foundIn[name], v) || openToAll && !slices.Contains(had, v)) {
				list = append(list, v)
			}
		}
		if len(list) != len(srv.Vendors) {
			slices.Sort(list)
			srv.Vendors = list
			m.Servers[name] = srv
		}
	}
}

var agentNames = map[string]string{"claude": "Claude Code", "codex": "Codex", "agy": "Antigravity", "opencode": "OpenCode"}

// noteOpened says which servers get open to more agents. The list of agents belongs to the server, so
// it counts in every repository.
func (c *connection) noteOpened() {
	for _, name := range sortedKeys(c.repo.Servers) {
		old, now := c.before.Servers[name], c.m.Servers[name]
		var agents, also []string
		for _, agent := range renderer.Agents {
			if len(old.Vendors) == 0 || old.AllowsVendor(agent) || !now.AllowsVendor(agent) {
				continue
			}
			agents = append(agents, agentNames[agent])
			for _, slug := range usersOf(c.before, name) {
				if slug != c.folder.Name && slices.Contains(c.before.Repos[slug].Vendors, agent) && !slices.Contains(also, slug) {
					also = append(also, slug)
				}
			}
		}
		if len(agents) == 0 {
			continue
		}
		text := name + " was not open to " + inWords(agents) + ". Now it is"
		if len(also) > 0 {
			text += ", also in " + inWords(also)
		}
		c.rep.Notes = append(c.rep.Notes, text+".")
	}
}

func urlsEquivalent(a, b string) bool {
	ca, err1 := manifest.CanonicalUpstreamURL(a)
	cb, err2 := manifest.CanonicalUpstreamURL(b)
	if err1 != nil || err2 != nil {
		return strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
	}
	return ca == cb
}
