package manifest

import (
	"os"
	"slices"
)

// SupportsDefault reports whether MCPScope can give this server to agents.
func (s ServerConfig) SupportsDefault() bool {
	return s.Transport == "stdio" || s.UsesDaemonProxy()
}

// DefaultFor reports whether any of the repository's agents can inherit this server.
func (s ServerConfig) DefaultFor(repo RepoConfig) bool {
	return s.DefaultEnabled && s.SupportsDefault() && slices.ContainsFunc(repo.Vendors, s.AllowsVendor)
}

// ApplyDefaults materializes computer defaults for a planned change. The caller
// must check the affected agent files before saving. Load and Save never grant
// access by themselves.
func (m *Manifest) ApplyDefaults() {
	for slug := range m.Repos {
		m.ApplyRepoDefaults(slug)
	}
}

// ApplyRepoDefaults limits the change to a repository being connected or edited.
func (m *Manifest) ApplyRepoDefaults(slug string) {
	repo, ok := m.Repos[slug]
	if !ok {
		return
	}
	for name, srv := range m.Servers {
		repo.applyDefault(name, srv)
	}
	m.Repos[slug] = repo
}

// ApplyServerDefault leaves unrelated servers and their files alone.
func (m *Manifest) ApplyServerDefault(name string) {
	srv, ok := m.Servers[name]
	if !ok {
		return
	}
	for slug, repo := range m.Repos {
		repo.applyDefault(name, srv)
		m.Repos[slug] = repo
	}
}

func (r *RepoConfig) applyDefault(name string, srv ServerConfig) {
	t, listed := r.Servers[name]
	if listed && !t.Inherited {
		return // every pre-default switch, including off, is an explicit choice
	}
	if !srv.DefaultFor(*r) {
		delete(r.Servers, name)
		return
	}
	if listed {
		return
	}
	path, err := ExpandHome(r.Path)
	if err != nil {
		return
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return
	}
	if r.Servers == nil {
		r.Servers = map[string]ServerToggle{}
	}
	r.Servers[name] = ServerToggle{Enabled: true, Inherited: true}
}
