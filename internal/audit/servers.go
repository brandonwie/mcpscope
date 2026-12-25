package audit

import (
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// KeepReason says why connecting a folder leaves a server as it is, or "" when MCPScope takes it
// over. catalog holds the servers that MCPScope has, and those that the connect took over so far.
func KeepReason(srv AuditedServer, catalog *manifest.Manifest) string {
	switch {
	case srv.HasInlineSecrets:
		return "its key is in the file"
	case srv.Transport != "http":
		return "local server"
	case srv.OwnAccess == scanner.OwnReference:
		return "the agent fills in its key or address"
	case srv.OwnAccess == scanner.OwnHeaders:
		return "it sends its own headers"
	case srv.SuggestedAuthTier != "broker":
		return "own sign-in"
	}
	if known, ok := catalog.Servers[srv.Name]; ok {
		if !sameAddress(known.URL, srv.URL) {
			return "MCPScope has another address for it"
		} else if !known.UsesDaemonProxy() {
			return "MCPScope leaves its sign-in to the agents"
		}
		return ""
	}
	trial := withServers(catalog)
	addServer(trial, srv)
	if trial.Validate() != nil {
		return "MCPScope cannot use its name or address"
	}
	return ""
}

func addServer(m *manifest.Manifest, srv AuditedServer) {
	m.Servers[srv.Name] = manifest.ServerConfig{Transport: "http", URL: srv.URL, BrokerID: srv.Name, AuthTier: "broker"}
}

func sameAddress(a, b string) bool {
	canonA, errA := manifest.CanonicalUpstreamURL(a)
	canonB, errB := manifest.CanonicalUpstreamURL(b)
	if errA != nil || errB != nil {
		return strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
	}
	return canonA == canonB
}

// sortServers finds out what a connect does with every server in the files of the folder.
func (f *folder) sortServers() {
	for _, s := range f.Sources {
		for _, srv := range s.Servers {
			if s.Scope == "claude_project" || srv.Disabled || srv.Overridden || srv.RoutesThroughSelf {
				continue
			}
			reason := KeepReason(srv, f.catalog)
			if reason == "" && s.Scope != "repo" {
				reason = "only in a worktree"
			}
			if reason == "" {
				f.handled[srv.Name] = true
				delete(f.kept, srv.Name)
				if _, known := f.catalog.Servers[srv.Name]; !known {
					addServer(f.catalog, srv)
				}
			} else if !f.handled[srv.Name] && f.kept[srv.Name] == "" {
				f.kept[srv.Name] = reason
			}
		}
	}
}

// served reports whether an agent gets a server through MCPScope here, now or after a connect.
func (f *folder) served(name, agent string) bool {
	srv := f.catalog.Servers[name]
	_, listed := f.repo.Servers[name]
	return (listed || f.handled[name]) && srv.UsesDaemonProxy() && srv.AllowsVendor(agent) && slices.Contains(f.agents(), agent)
}

// has reports whether a config file in the folder gives an agent this server.
func (f *folder) has(name, agent string) bool {
	return slices.ContainsFunc(f.Sources, func(s ScopeSource) bool {
		return s.Vendor == agent && s.Scope != "claude_project" && slices.ContainsFunc(s.Servers, func(srv AuditedServer) bool {
			return srv.Name == name && !srv.Disabled && !srv.Overridden
		})
	})
}

// known returns the name of the same server in MCPScope or in the files of the folder, or "". A
// copy in the settings of an agent can have another name, so the address counts first.
func (f *folder) known(srv AuditedServer) string {
	if srv.CanonicalURL != "" {
		for _, name := range sortedNames(f.catalog.Servers) {
			if s := f.catalog.Servers[name]; s.UsesDaemonProxy() && sameAddress(s.URL, srv.CanonicalURL) {
				return name
			}
		}
	}
	sameName := false
	for _, s := range f.Sources {
		for _, here := range s.Servers {
			if s.Scope == "claude_project" || here.Disabled || here.Overridden || here.RoutesThroughSelf || here.SuggestedAuthTier != "broker" {
				continue
			}
			if srv.CanonicalURL != "" && here.CanonicalURL == srv.CanonicalURL {
				return here.Name
			}
			sameName = sameName || here.Name == srv.Name
		}
	}
	if _, listed := f.repo.Servers[srv.Name]; listed || sameName {
		return srv.Name
	}
	return ""
}
