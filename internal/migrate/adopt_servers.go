package migrate

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// keptServer is a server in a config file that connecting does not take over.
type keptServer struct {
	name, agent string
	secret      bool
	note        string // for people, when the name alone would look like a mistake
}

// pickServers decides which servers go through MCPScope. A switch that the repository has already
// stays as it is, also when its server is in a config file again.
func (c *connection) pickServers() error {
	adopted, foundIn := map[string]bool{}, map[string][]string{}
	for _, name := range c.Servers {
		if name = strings.TrimSpace(name); name == "" {
			continue
		}
		if _, ok := c.m.Servers[name]; !ok {
			return fmt.Errorf("unknown server %q in manifest catalog", name)
		}
		toggle := c.repo.Servers[name] // it keeps its mode
		toggle.Enabled = true
		c.repo.Servers[name], adopted[name] = toggle, true
	}
	sources, err := c.sources()
	if err != nil {
		return err
	}
	var kept []keptServer
	for _, src := range sources {
		for _, s := range src.Servers {
			if s.Disabled || s.Overridden || s.RoutesThroughSelf {
				continue
			}
			if s.Name == manifest.GatewayServerName && !c.ShadowOnly {
				return fmt.Errorf("repository already defines a non-brokered server named %q (reserved for MCPScope Plane B gateway); rename it before adopting or use --shadow", manifest.GatewayServerName)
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
		}
	}
	if !c.ShadowOnly {
		openServersToVendors(c.m, c.repo, c.was.Vendors, foundIn)
	}
	c.reportServers(adopted, kept)
	return nil
}

// sources returns the config files of the folder, or the one that the user chose.
func (c *connection) sources() (sources []audit.ScopeSource, err error) {
	chosen := strings.TrimSpace(c.FromConfig)
	for _, src := range c.rep.Audit.Sources {
		if src.Scope == "repo" && (chosen == "" || realPath(src.ConfigPath) == realPath(chosen) || filepath.Clean(src.ConfigPath) == filepath.Clean(chosen)) {
			sources = append(sources, src)
		}
	}
	if chosen != "" && len(sources) == 0 {
		return nil, fmt.Errorf("config %s not found in audited repo %s", c.FromConfig, c.folder.Path)
	}
	return sources, nil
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
			return &keptServer{note: "MCPScope has another address for it"}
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

func (c *connection) reportServers(adopted map[string]bool, kept []keptServer) {
	for _, k := range kept {
		_, listed := c.repo.Servers[k.name]
		srv := c.m.Servers[k.name]
		if listed && srv.AllowsVendor(k.agent) && slices.Contains(c.repo.Vendors, k.agent) && (srv.Transport == "stdio" || srv.UsesDaemonProxy()) {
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
	for name := range repo.Servers {
		srv, ok := m.Servers[name]
		if !ok || len(srv.Vendors) == 0 {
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

func urlsEquivalent(a, b string) bool {
	ca, err1 := manifest.CanonicalUpstreamURL(a)
	cb, err2 := manifest.CanonicalUpstreamURL(b)
	if err1 != nil || err2 != nil {
		return strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
	}
	return ca == cb
}
