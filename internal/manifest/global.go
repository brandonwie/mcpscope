package manifest

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
)

// GlobalScope cannot be a repository slug. Keep it distinct from the empty
// scope of the legacy /mcp/s/ route, even on a machine with no repositories.
const GlobalScope = "@global"

// GlobalConfig is an overlay. The stored repository switches, including
// explicit off, absence, and gateway exposure, never change on a scope change.
type GlobalConfig struct {
	Servers map[string]GlobalToggle `json:"servers"`
}

func (g GlobalConfig) IsZero() bool { return len(g.Servers) == 0 }

// Agents are the destinations reviewed at the time of the change. Never
// silently grant a new agent access because a repository was connected later.
type GlobalToggle struct {
	Enabled bool     `json:"enabled"`
	Agents  []string `json:"agents"`
	// A personal HTTP entry only gets a random bearer for this activation of
	// this server. The manifest only holds its digest, never the bearer.
	AccessDigest string `json:"access_digest,omitempty"`
}

func GlobalDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func (m *Manifest) AcceptsGlobal(path, header string) bool {
	scope, id, ok := ParseBrokerPath(path)
	value, present := strings.CutPrefix(header, "Bearer ")
	if !ok || scope != GlobalScope || !present || value == "" {
		return false
	}
	for name, row := range m.Global.Servers {
		if srv := m.Servers[name]; row.Enabled && srv.UsesDaemonProxy() && srv.EffectiveBrokerID(name) == id {
			return subtle.ConstantTimeCompare([]byte(row.AccessDigest), []byte(GlobalDigest(value))) == 1
		}
	}
	return false
}

func (m *Manifest) GlobalEndpoint(name string) string {
	return strings.TrimRight(m.Broker.BaseURL, "/") + "/mcp/g/" + url.PathEscape(m.Servers[name].EffectiveBrokerID(name))
}

// GlobalProblem is empty when the service can revoke the grant in every folder.
func (s ServerConfig) GlobalProblem() string {
	switch {
	case s.UsesDaemonProxy(), s.EffectiveStdioMode() == "shim":
		return ""
	case s.EffectiveStdioMode() == "direct":
		return "Each agent starts this command directly. Use the MCPScope shim to control it globally."
	case s.EffectiveStdioMode() == "daemon_managed":
		return "This command runs in a specific repository. Use the MCPScope shim to run it in every folder."
	default:
		return "Each agent signs in to this server itself. Manage it in the agent’s settings."
	}
}

// sameGlobal requires positive evidence of a shared identity. Two sign-ins at
// the same address may be different accounts. Never infer one from a URL alone.
func (m *Manifest) sameGlobal(a, b string) bool {
	if a == b {
		return true
	}
	x, y := m.Servers[a], m.Servers[b]
	if x.Transport != y.Transport || x.Account != y.Account || x.GlobalProblem() != "" || y.GlobalProblem() != "" {
		return false
	}
	if x.Transport == "stdio" {
		cmd, args, env := x.ExpandStdio()
		other, words, vars := y.ExpandStdio()
		return cmd == other && slices.Equal(args, words) && maps.Equal(env, vars)
	}
	if x.Account == "" || x.EffectiveAuthTier() != y.EffectiveAuthTier() || !maps.Equal(x.Headers, y.Headers) {
		return false
	}
	left, err := CanonicalUpstreamURL(x.URL)
	right, otherErr := CanonicalUpstreamURL(y.URL)
	if err != nil || otherErr != nil || left != right {
		return false
	}
	// Escaped slashes can identify a different endpoint.
	u, _ := url.Parse(x.URL)
	v, _ := url.Parse(y.URL)
	return u != nil && v != nil && strings.TrimRight(u.EscapedPath(), "/") == strings.TrimRight(v.EscapedPath(), "/")
}

// SavedProjectChoice counts aliases that will return to their own entries
// when Global ends. Never synthesize a disabled switch for an unlisted server.
func (m *Manifest) SavedProjectChoice(repo RepoConfig, name string) (on, listed bool) {
	for id, t := range repo.Servers {
		if !m.sameGlobal(name, id) {
			continue
		}
		listed = true
		if t.Enabled {
			return true, true
		}
	}
	return false, listed
}

// GlobalFor returns the name that supplies this server in one agent's personal file.
func (m *Manifest) GlobalFor(name, agent string) string {
	if len(m.Global.Servers) == 0 || !m.Servers[name].AllowsVendor(agent) {
		return ""
	}
	for id, row := range m.Global.Servers {
		if row.Enabled && slices.Contains(row.Agents, agent) && m.sameGlobal(id, name) {
			return id
		}
	}
	return ""
}

// CheckProjectSwitch protects the stored project choice while any of its
// agents uses Global, including a second name for the same account.
func (m *Manifest) CheckProjectSwitch(slug, name string, agents []string) error {
	for _, a := range agents {
		if owner := m.GlobalFor(name, a); owner != "" {
			return fmt.Errorf("%s is Global. Turn Global off first to change the saved switch in %s", owner, slug)
		}
	}
	return nil
}

// CheckSavedSwitches also covers reconnecting an existing project or undoing
// an older connection. A new project may still choose its initial settings.
func (m *Manifest) CheckSavedSwitches(slug string, next RepoConfig) error {
	saved, known := m.Repos[slug]
	if !known || len(m.Global.Servers) == 0 {
		return nil
	}
	names := map[string]ServerToggle{}
	maps.Copy(names, saved.Servers)
	maps.Copy(names, next.Servers)
	agents := slices.Concat(saved.Vendors, next.Vendors)
	for _, name := range slices.Sorted(maps.Keys(names)) {
		before, wasListed := saved.Servers[name]
		after, isListed := next.Servers[name]
		if wasListed == isListed && before == after {
			continue
		}
		if err := m.CheckProjectSwitch(slug, name, agents); err != nil {
			return err
		}
	}
	return nil
}

// GlobalAgentsIn lists agents using personal settings for this server in a
// repository. Others may still use the saved project setting.
func (m *Manifest) GlobalAgentsIn(repo RepoConfig, name string) (agents []string) {
	if len(m.Global.Servers) == 0 {
		return nil
	}
	for _, a := range repo.Vendors {
		if m.GlobalFor(name, a) != "" {
			agents = append(agents, a)
		}
	}
	return agents
}

// CoveredBy reports full coverage of a repository. Keep the original route
// available for agents that still use a project entry.
func (m *Manifest) CoveredBy(repo RepoConfig, name string) string {
	if len(m.Global.Servers) == 0 {
		return ""
	}
	by := ""
	for _, agent := range repo.Vendors {
		if !m.Servers[name].AllowsVendor(agent) {
			continue
		}
		id := m.GlobalFor(name, agent)
		if id == "" {
			return ""
		}
		by = id
	}
	return by
}

// WithGlobal changes only this row. Keep off rows to distinguish the first
// use and retain the user's chosen agents for the next review.
func (m *Manifest) WithGlobal(name string, on bool, agents []string) (*Manifest, error) {
	if _, ok := m.Servers[name]; !ok {
		return nil, fmt.Errorf("unknown server %q", name)
	}
	next := *m
	next.SchemaVersion = SchemaVersion
	next.Global.Servers = maps.Clone(m.Global.Servers)
	if next.Global.Servers == nil {
		next.Global.Servers = map[string]GlobalToggle{}
	}
	row := next.Global.Servers[name]
	row.AccessDigest = ""
	if on {
		row.Agents = slices.Clone(agents)
		slices.Sort(row.Agents)
		row.Agents = slices.Compact(row.Agents)
	}
	row.Enabled = on
	next.Global.Servers[name] = row
	return &next, next.Validate()
}

func (m *Manifest) globalErrors() (errs []string) {
	if len(m.Global.Servers) == 0 {
		return nil
	}
	if m.SchemaVersion < 2 {
		errs = append(errs, "global settings require schema_version 2")
	}
	var enabled []string
	for _, name := range slices.Sorted(maps.Keys(m.Global.Servers)) {
		row := m.Global.Servers[name]
		s, known := m.Servers[name]
		if !known {
			errs = append(errs, fmt.Sprintf("global.servers.%s: unknown server", name))
			continue
		}
		for _, agent := range row.Agents {
			if !validVendors[agent] || row.Enabled && !s.AllowsVendor(agent) {
				errs = append(errs, fmt.Sprintf("global.servers.%s: unsupported agent %q", name, agent))
			}
		}
		if !row.Enabled {
			continue
		}
		if len(row.Agents) == 0 {
			errs = append(errs, fmt.Sprintf("global.servers.%s: choose at least one agent", name))
		}
		if why := s.GlobalProblem(); why != "" {
			errs = append(errs, name+": "+why)
		}
		for _, other := range enabled {
			if m.sameGlobal(name, other) {
				errs = append(errs, fmt.Sprintf("%s and %s use the same server and account. Make only one Global", name, other))
			}
		}
		enabled = append(enabled, name)
	}
	// All agents in a repository share the same live gateway tool list.
	// This check applies equally to later changes of the repository's agents.
	for _, slug := range slices.Sorted(maps.Keys(m.Repos)) {
		repo := m.Repos[slug]
		for _, id := range slices.Sorted(maps.Keys(repo.Servers)) {
			t := repo.Servers[id]
			if t.Enabled && t.EffectiveExposure() == "gateway" && len(m.GlobalAgentsIn(repo, id)) > 0 && m.CoveredBy(repo, id) == "" {
				errs = append(errs, fmt.Sprintf("select all agents in %s for %s because they share its live connection", slug, id))
			}
		}
	}
	return errs
}
