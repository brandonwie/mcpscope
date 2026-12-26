package renderer

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// RenderChange writes the config files that a repository needs for the step from one manifest
// to the next, and takes MCPScope's entries out of the files of agents that it no longer has.
//
// An agent whose config stays the same is not looked at. So a file that MCPScope may not
// write blocks only a change that needs this file, and most switches need none: the service
// does them. The report has no actions when there is nothing to write.
//
// Nothing is written either when the change would stop Codex in the repository: see CodexClashes.
func RenderChange(before, after *manifest.Manifest, slug string, opts Options) (*Report, error) {
	repo, ok := after.Repos[slug]
	if !ok {
		return nil, fmt.Errorf("unknown repo %q", slug)
	}
	rep := &Report{Actions: []Action{}}
	var changed, left []string
	codex, _ := codexServers(opts.forAllWork("codex"))
	for _, v := range repo.Vendors {
		if wanted(before, slug, v) != wanted(after, slug, v) || v == "codex" && codex.comesOn(before, after, slug) {
			changed = append(changed, v)
		}
	}
	for _, v := range before.Repos[slug].Vendors {
		if len(repo.Vendors) > 0 && !slices.Contains(repo.Vendors, v) {
			left = append(left, v)
		}
	}
	if slices.Contains(changed, "codex") {
		rep.Actions = append(rep.Actions, CodexClashes(before, after, slug, opts)...)
		rep.Refused = len(rep.Actions) > 0
		opts.DryRun = opts.DryRun || rep.Refused // the rest only shows what else is in the way
	}
	if len(left) > 0 {
		cleaned, err := CleanAgents(after, slug, left, opts)
		if err != nil {
			return cleaned, err
		}
		for _, a := range cleaned.Actions {
			if a.refused() { // nothing that keeps an agent from leaving
				a.Status = "kept"
			}
			rep.Actions = append(rep.Actions, a)
		}
	}
	if len(changed) == 0 {
		return rep, nil
	}
	opts.RepoFilter, opts.agents = slug, changed
	rendered, err := Render(after, opts)
	if rendered != nil {
		rendered.Actions = append(rep.Actions, rendered.Actions...)
		rendered.Refused = rendered.Refused || rep.Refused
	}
	return rendered, err
}

// wanted describes what MCPScope wants in the config of an agent, whatever the files look
// like now. The folder of a worktree and the access token do not depend on the manifest.
func wanted(m *manifest.Manifest, slug, v string) string {
	repo, ok := m.Repos[slug]
	if !ok || !slices.Contains(repo.Vendors, v) {
		return ""
	}
	r := &reconciler{Options: Options{BinaryPath: "mcpscope"}, m: m, slug: slug, repo: repo}
	servers := r.servers("", v)
	want := []any{repo.Path, repo.Worktrees, repo.ClaudeLocalFallback, servers}
	if v == "codex" {
		for _, name := range sortedKeys(repo.Servers) {
			if servers[name] != nil { // the table has more than the entry
				want = append(want, name, m.Servers[name].StartupTimeout)
			} else if offInCodex(m, repo, name) { // it keeps its table
				want = append(want, "off", name, m.Servers[name].StartupTimeout, r.entry("", v, name, m.Servers[name]))
			}
		}
	}
	return digest(encode(want))
}

// RenderAgents renders only the named agents of slug, leaving other agents' config files untouched.
func RenderAgents(m *manifest.Manifest, slug string, agents []string, opts Options) (*Report, error) {
	if len(agents) == 0 {
		return &Report{Actions: []Action{}}, nil
	}
	opts.RepoFilter = slug
	opts.agents = agents
	return Render(m, opts)
}

type configTarget struct {
	key, path, folder string
}

func (r *reconciler) configTargets(dir, v string) []configTarget {
	p := ConfigFile(dir, v)
	out := []configTarget{{key: p, path: p}}
	if v == "claude" {
		for _, fp := range r.fallbackPaths(dir, r.repo.ClaudeLocalFallback) {
			out = append(out, configTarget{key: settingsKey(fp, dir), path: fp, folder: dir})
		}
	}
	return out
}

// StaleRemovedAgents returns the connected agents of slug whose existing config file still holds
// an MCPScope-managed entry for server (as left behind by an interrupted `off <server> --remove`).
// Missing config files and unrelated drift are ignored.
func StaleRemovedAgents(m *manifest.Manifest, slug, server string, opts Options) []string {
	repo, ok := m.Repos[slug]
	if !ok || len(repo.Vendors) == 0 {
		return nil
	}
	r := lookAt(m, slug, opts)
	_, _, _ = r.loadReceipts()
	folders := r.folders()
	var stale []string
	for _, v := range repo.Vendors {
		found := false
		for _, dir := range folders {
			for _, ct := range r.configTargets(dir, v) {
				text, err := os.ReadFile(ct.path)
				if err != nil {
					continue
				}
				if rec := r.files[ct.key].settled(ct.key); rec.fit(ct.key)[server] != "" {
					found = true
					break
				}
				if v == "codex" {
					if doc, err := parseCodex(string(text)); err == nil {
						if table := doc.table(server); len(table) > 0 && (leadsHere(table) || pointsHere(m, server, table)) {
							found = true
							break
						}
					}
				} else if doc, err := ParseJSON(text); err == nil {
					_, entries, _ := doc.Entries(receipt{Vendor: v, Folder: ct.folder}.object(ct.folder)...)
					if raw, exists := entries[server]; exists && ownText.Match(raw) {
						found = true
						break
					}
				}
			}
			if found {
				break
			}
		}
		if found {
			stale = append(stale, v)
		}
	}
	return stale
}

// StaleDaemonAgents returns the connected agents of slug whose existing config file still routes
// server through the daemon HTTP URL (or holds a leftover gateway entry after disallow turned off
// gateway exposure), as left behind by an interrupted `disallow <server>`.
func StaleDaemonAgents(m *manifest.Manifest, slug, server string, opts Options) []string {
	repo, ok := m.Repos[slug]
	if !ok || len(repo.Vendors) == 0 {
		return nil
	}
	toggle, listed := repo.Servers[server]
	if !listed {
		return nil
	}
	srv := m.Servers[server]
	daemonNeedle := "/mcp/r/" + slug + "/s/" + srv.EffectiveBrokerID(server)
	gatewayNeedle := "/mcp/r/" + slug + "/gateway"
	r := lookAt(m, slug, opts)
	_, _, _ = r.loadReceipts()
	folders := r.folders()
	var stale []string
	for _, v := range repo.Vendors {
		if !srv.AllowsVendor(v) {
			continue
		}
		found := false
		for _, dir := range folders {
			for _, ct := range r.configTargets(dir, v) {
				text, err := os.ReadFile(ct.path)
				if err != nil {
					continue
				}
				if v == "codex" {
					doc, err := parseCodex(string(text))
					if err != nil {
						continue
					}
					if table := doc.table(server); len(table) > 0 && strings.Contains(fmt.Sprint(table["url"]), daemonNeedle) {
						found = true
						break
					}
					if toggle.Enabled && !repo.GatewayEnabled() && len(doc.table(server)) == 0 {
						if gw := doc.table(manifest.GatewayServerName); len(gw) > 0 && strings.Contains(fmt.Sprint(gw["url"]), gatewayNeedle) {
							found = true
							break
						}
					}
				} else {
					doc, err := ParseJSON(text)
					if err != nil {
						continue
					}
					_, entries, _ := doc.Entries(receipt{Vendor: v, Folder: ct.folder}.object(ct.folder)...)
					if raw, exists := entries[server]; exists && strings.Contains(string(raw), daemonNeedle) {
						found = true
						break
					}
					if toggle.Enabled && !repo.GatewayEnabled() {
						if _, hasSrv := entries[server]; !hasSrv {
							if gw, hasGW := entries[manifest.GatewayServerName]; hasGW && strings.Contains(string(gw), gatewayNeedle) {
								found = true
								break
							}
						}
					}
				}
			}
			if found {
				break
			}
		}
		if found {
			stale = append(stale, v)
		}
	}
	return stale
}
