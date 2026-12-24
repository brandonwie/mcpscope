package audit

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/words"
)

// The functions here compare the config files with what MCPScope knows. Each message names the
// server, the agent and the file, so that people find the entry and no two messages are the same.

type overrideKey struct{ root, name string }

func newFindings() findings {
	return findings{
		shared: map[string]string{}, handled: map[string]bool{}, kept: map[string]string{}, around: map[string]bool{}, wrong: map[string]bool{},
		global: map[string]bool{}, project: map[string]bool{}, directNames: map[string]bool{}, directURLs: map[string]string{},
	}
}

// localFallback returns the entries of Claude Code's own settings that replace a server of a
// .mcp.json that is shared in Git. Other entries there still deserve a warning.
func localFallback(ra RepoAudit, repo manifest.RepoConfig, m *manifest.Manifest) map[overrideKey]bool {
	overrides := map[overrideKey]bool{}
	if !repo.ClaudeLocalFallback {
		return overrides
	}
	for _, src := range ra.Sources {
		if src.Scope != "claude_project" {
			continue
		}
		for _, srv := range src.Servers {
			sc, known := m.Servers[srv.Name]
			nativeHTTP := known && srv.Transport == "http" && (srv.URL == m.BrokerRepoEndpointURL(ra.Slug, srv.Name, sc) || srv.URL == m.BrokerEndpointURL(srv.Name, sc))
			nativeShim := known && srv.Transport == "stdio" && srv.RoutesThroughSelf && srv.ShimRepo == ra.Slug && srv.ShimServer == srv.Name
			gateway := srv.Name == manifest.GatewayServerName && srv.URL == m.BrokerGatewayEndpointURL(ra.Slug)
			if !srv.Disabled && (nativeHTTP || nativeShim || gateway) {
				overrides[overrideKey{src.ProjectRoot, srv.Name}] = true
			}
		}
	}
	return overrides
}

// addWrongEndpoints finds entries that point to MCPScope, but to another repository or server.
func (f *findings) addWrongEndpoints(s ScopeSource, ra RepoAudit, m *manifest.Manifest) []ShadowConflict {
	var out []ShadowConflict
	for _, srv := range s.Servers {
		sc, known := m.Servers[srv.Name]
		gateway := srv.Name == manifest.GatewayServerName
		if srv.Disabled || !srv.RoutesThroughSelf || !known && (!gateway || srv.Transport == "stdio") {
			continue
		}
		expected := m.BrokerRepoEndpointURL(ra.Slug, srv.Name, sc)
		if gateway {
			expected = m.BrokerGatewayEndpointURL(ra.Slug)
		}
		if srv.Transport == "stdio" && srv.ShimRepo == ra.Slug && srv.ShimServer == srv.Name || srv.Transport != "stdio" && srv.URL == expected {
			continue
		}
		c := ShadowConflict{
			Severity: "critical", Code: "wrong_broker_endpoint", Vendor: s.Vendor, Server: srv.Name, RepoPath: ra.RepoPath, RepoConfigPath: s.ConfigPath,
			Message:     fmt.Sprintf("The entry %s of %s in %s belongs to another repository or server.", srv.Name, words.Agent(s.Vendor), words.Path(s.ConfigPath)),
			Remediation: "Let MCPScope write it again after a backup: " + adoptCommand(ra),
		}
		if known && srv.Transport != "stdio" && srv.URL == m.BrokerEndpointURL(srv.Name, sc) {
			c.Severity, c.Code = "warning", "legacy_broker_endpoint"
			c.Message = fmt.Sprintf("The entry %s of %s in %s has the address of an older version, so it does not follow the switches of this repository.", srv.Name, words.Agent(s.Vendor), words.Path(s.ConfigPath))
			c.Remediation = "Write the files again: mcpscope render --repo " + ra.Slug
		} else {
			f.wrong[srv.Name+" ("+inFolder(ra.RepoPath, s.ConfigPath)+")"] = true
		}
		out = append(out, c)
	}
	return out
}

// addProjectEntries looks at the servers that Claude Code keeps for this folder in its own settings.
func (f *findings) addProjectEntries(s ScopeSource, ra RepoAudit, overrides map[overrideKey]bool) []ShadowConflict {
	var out []ShadowConflict
	for _, srv := range s.Servers {
		if srv.Disabled || overrides[overrideKey{s.ProjectRoot, srv.Name}] {
			continue
		}
		f.project[srv.Name] = true
		out = append(out, ShadowConflict{
			Severity: "warning", Code: "claude_project_entry_shadows", Vendor: "claude", Server: srv.Name, RepoPath: ra.RepoPath, GlobalConfigPath: s.ConfigPath,
			Message:     fmt.Sprintf("Claude Code has its own entry %s for %s in %s. It wins over the one in .mcp.json.", srv.Name, words.Path(s.ProjectRoot), words.Path(s.ConfigPath)),
			Remediation: "Remove that entry, or let MCPScope do it after a backup: " + adoptCommand(ra, "--prune-global"),
		})
	}
	return out
}

// addFile looks at one config file in the folder or in a worktree.
func (f *findings) addFile(s ScopeSource, ra RepoAudit, repo manifest.RepoConfig, overrides map[overrideKey]bool, m *manifest.Manifest) []ShadowConflict {
	var out []ShadowConflict
	file := inFolder(ra.RepoPath, s.ConfigPath)
	conflict := func(code, message, remediation string) {
		out = append(out, ShadowConflict{
			Severity: "warning", Code: code, Vendor: s.Vendor, RepoPath: ra.RepoPath, RepoConfigPath: s.ConfigPath, Message: message, Remediation: remediation,
		})
	}
	// Files of an agent that a connected repository leaves out are none of MCPScope's business.
	uses := !ra.InManifest || slices.Contains(repo.Vendors, s.Vendor)
	switch agent := words.Agent(s.Vendor); {
	case !needed(s):
	case s.Owner == "b3":
		f.b3 = true
		remediation := "Turn this repository off in B3 and let MCPScope take the file over after a backup: " + adoptCommand(ra)
		if !ra.InManifest {
			remediation = "Connect it read only. Or: " + remediation
		}
		conflict("foreign_managed_stub", fmt.Sprintf("B3 manages %s of %s and can write it again at any time.", words.Path(s.ConfigPath), agent), remediation)
	case s.GitTracked:
		remediation := agent + " keeps the shared file. The other agents can use MCPScope."
		if s.Vendor == "claude" {
			remediation = "Give Claude Code its servers through your own settings instead: " + adoptCommand(ra, "--claude-local-fallback")
		}
		if uses && !(s.Vendor == "claude" && repo.ClaudeLocalFallback) {
			f.shared[s.Vendor] = file
		}
		conflict("git_tracked_team_config", words.Path(s.ConfigPath)+" is shared in Git, so MCPScope does not change it.", remediation)
	case uses:
		f.block(unusable(s, file))
		link := s.SymlinkTarget != "" && s.Vendor == "codex"
		f.own = f.own || s.Owner == "user" && (s.Vendor == "claude" || link)
	}
	f.addServers(s, file, m)

	for _, srv := range s.Servers {
		if srv.Disabled || srv.Overridden {
			continue
		}
		root := filepath.Dir(s.ConfigPath)
		if s.Vendor == "claude" && s.GitTracked && (overrides[overrideKey{root, srv.Name}] || overrides[overrideKey{ra.RepoPath, srv.Name}]) {
			f.proxied = true
			continue
		}
		if srv.RoutesThroughSelf {
			f.proxied = f.proxied || s.Scope == "repo" || ra.InManifest
			continue
		}
		if srv.Transport != "http" || srv.SuggestedAuthTier != "broker" {
			continue
		}
		f.direct = f.direct || s.Owner == "user"
		f.directNames[srv.Name] = true
		if srv.CanonicalURL != "" {
			f.directURLs[srv.CanonicalURL] = srv.Name
		}
		if !f.ours && !ra.InManifest {
			continue
		}
		if slices.Contains(repo.Vendors, s.Vendor) {
			f.around[srv.Name+" ("+file+")"] = true
		}
		out = append(out, ShadowConflict{
			Severity: "critical", Code: "direct_url_bypassing_broker", Vendor: s.Vendor, Server: srv.Name, RepoPath: ra.RepoPath, RepoConfigPath: s.ConfigPath,
			Message:     fmt.Sprintf("The entry %s of %s in %s goes directly to %s, not through MCPScope.", srv.Name, words.Agent(s.Vendor), words.Path(s.ConfigPath), srv.URL),
			Remediation: directRepair(s, ra),
		})
	}
	return out
}

// adoptCommand is the command that connects the folder, or connects it again to repair it. It always
// allows to replace files, because the reader has just seen the review, and there is a backup.
func adoptCommand(ra RepoAudit, flags ...string) string {
	return strings.Join(append([]string{"mcpscope adopt", words.ShellPath(ra.RepoPath), "--takeover-foreign"}, flags...), " ")
}

// directRepair says how to route an entry through MCPScope, or why only the user can do it.
func directRepair(s ScopeSource, ra RepoAudit) string {
	switch {
	case s.Vendor == "cursor" || s.Vendor == "vscode":
		return "MCPScope writes no settings for " + words.Agent(s.Vendor) + ". Remove the entry there if you do not need it."
	case s.Vendor == "agy" && !needed(s):
		return "Remove the entry by hand. Antigravity reads this file next to the one that MCPScope writes."
	case strings.HasSuffix(s.ConfigPath, filepath.Join(".opencode", "opencode.jsonc")):
		return "Remove the entry by hand. OpenCode prefers this file over the .opencode/opencode.json that MCPScope writes."
	case s.GitTracked && s.Vendor == "claude":
		return "The file is shared in Git. Give Claude Code its servers through your own settings instead: " + adoptCommand(ra, "--claude-local-fallback")
	case s.GitTracked && needed(s):
		return "The file is shared in Git, so MCPScope does not change it. Remove the entry there if your team agrees."
	}
	return "Let MCPScope take it over after a backup: " + adoptCommand(ra)
}

// addGlobalEntries finds servers that agents also get from their global settings, by address or by name.
func (f *findings) addGlobalEntries(globalSources []ScopeSource, ra RepoAudit, m *manifest.Manifest) []ShadowConflict {
	var out []ShadowConflict
	catalog := map[string]string{} // address -> name, so that a renamed copy is found too
	if m != nil {
		for _, name := range slices.Sorted(maps.Keys(m.Servers)) {
			canon, err := manifest.CanonicalUpstreamURL(m.Servers[name].URL)
			if err == nil && m.Servers[name].UsesDaemonProxy() && catalog[canon] == "" {
				catalog[canon] = name
			}
		}
	}
	for _, gs := range globalSources {
		for _, srv := range gs.Servers {
			if srv.Disabled || srv.RoutesThroughSelf || srv.Transport != "http" {
				continue
			}
			match := ""
			if srv.CanonicalURL != "" {
				if match = catalog[srv.CanonicalURL]; match == "" {
					match = f.directURLs[srv.CanonicalURL]
				}
			}
			if match == "" && f.directNames[srv.Name] {
				match = srv.Name
			} else if match == "" && ra.InManifest {
				if _, ok := m.Repos[ra.Slug].Servers[srv.Name]; ok {
					match = srv.Name
				}
			}
			if match == "" {
				continue
			}
			f.global[match] = true
			agent, path := words.Agent(gs.Vendor), words.Path(gs.ConfigPath)
			where := fmt.Sprintf("the global settings of %s (%s)", agent, path)
			message := fmt.Sprintf("%s is also in %s. %s can load it twice or go around MCPScope.", match, where, agent)
			if srv.Name != match {
				message = fmt.Sprintf("%s in %s is the same server as %s. %s can load it twice or go around MCPScope.", srv.Name, where, match, agent)
			}
			remediation := fmt.Sprintf("Remove %s there if no other repository needs it. MCPScope can do that after a backup: %s", srv.Name, adoptCommand(ra, "--prune-global"))
			if gs.Vendor == "vscode" {
				remediation = fmt.Sprintf("Remove %s there by hand if no other repository needs it.", srv.Name)
			}
			out = append(out, ShadowConflict{
				Severity: "critical", Code: "global_direct_shadows_or_duplicates", Vendor: gs.Vendor, Server: srv.Name, MatchedServer: match,
				RepoPath: ra.RepoPath, GlobalConfigPath: gs.ConfigPath, Message: message, Remediation: remediation,
			})
		}
	}
	return out
}

// untrustedByCodex reports a folder whose Codex settings are ignored. A worktree follows the
// trust of its main folder.
func untrustedByCodex(globalText, dir, codexHome string, ra RepoAudit) []ShadowConflict {
	config, global := filepath.Join(dir, ".codex", "config.toml"), filepath.Join(codexHome, "config.toml")
	main := ra.MainWorktree
	if main == "" {
		main = ra.RepoPath
	}
	if _, err := os.Lstat(config); err != nil || CodexTrusted(globalText, main, dir) {
		return nil
	}
	return []ShadowConflict{{
		Severity: "warning", Code: "codex_missing_trust_row", Vendor: "codex", RepoPath: dir, GlobalConfigPath: global, RepoConfigPath: config,
		Message:     fmt.Sprintf("Codex does not trust %s yet, so it ignores the settings in its .codex/config.toml.", words.Path(dir)),
		Remediation: fmt.Sprintf("Open Codex once in that folder and accept its question, or add [projects.%q] trust_level = \"trusted\" to %s.", dir, words.Path(global)),
	}}
}

// inFolder shortens a path below the reviewed folder.
func inFolder(folder, path string) string {
	if rel, err := filepath.Rel(folder, path); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return words.Path(path)
}
