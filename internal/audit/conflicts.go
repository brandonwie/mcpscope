package audit

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/words"
)

// The functions here compare the config files with what MCPScope knows. Each message names the
// server, the agent and the file, so that people find the entry and no two messages are the same.
// Each remediation works in this folder: it never names a command that fails or changes nothing.

type overrideKey struct{ root, name string }

func (f *folder) findConflicts() {
	overrides := f.localFallback()
	f.ours, f.proxied = len(overrides) > 0, len(overrides) > 0
	for _, s := range f.Sources {
		// A worktree can be connected by itself. That says nothing about the main folder.
		f.ours = f.ours || s.Owner == "mcpscope" && (s.Scope == "repo" || f.InManifest)
	}
	for _, s := range f.Sources {
		if f.InManifest {
			f.addWrongEndpoints(s)
		}
		if s.Scope == "claude_project" {
			f.addProjectEntries(s, overrides)
			continue
		}
		f.addOwner(s)
		f.addDirectEntries(s, overrides)
	}
	f.addGlobalEntries()
	f.findLost()
	for _, r := range f.roots {
		f.addCodexServers(r.dir)
		f.addUntrusted(r.dir)
	}
}

func (f *folder) conflict(severity, code, agent, server, message, remediation string) *ShadowConflict {
	f.Conflicts = append(f.Conflicts, ShadowConflict{
		Severity: severity, Code: code, Vendor: agent, Server: server, RepoPath: f.RepoPath, Message: message, Remediation: remediation,
	})
	return &f.Conflicts[len(f.Conflicts)-1]
}

// localFallback returns the entries of Claude Code's own settings that replace a server of a
// .mcp.json that MCPScope does not write, because Git shares the file or would see it. Other
// entries there still deserve a warning.
func (f *folder) localFallback() map[overrideKey]bool {
	overrides := map[overrideKey]bool{}
	if !f.repo.ClaudeLocalFallback {
		return overrides
	}
	for _, src := range f.Sources {
		if src.Scope != "claude_project" {
			continue
		}
		for _, srv := range src.Servers {
			sc, known := f.m.Servers[srv.Name]
			nativeHTTP := known && srv.Transport == "http" && (srv.URL == f.m.BrokerRepoEndpointURL(f.Slug, srv.Name, sc) || srv.URL == f.m.BrokerEndpointURL(srv.Name, sc))
			nativeShim := known && srv.Transport == "stdio" && srv.RoutesThroughSelf && srv.ShimRepo == f.Slug && srv.ShimServer == srv.Name
			gateway := srv.Name == manifest.GatewayServerName && srv.URL == f.m.BrokerGatewayEndpointURL(f.Slug)
			if !srv.Disabled && (nativeHTTP || nativeShim || gateway) {
				overrides[overrideKey{src.ProjectRoot, srv.Name}] = true
			}
		}
	}
	return overrides
}

// addWrongEndpoints finds entries that point to MCPScope, but to another repository or server.
func (f *folder) addWrongEndpoints(s ScopeSource) {
	for _, srv := range s.Servers {
		sc, known := f.m.Servers[srv.Name]
		gateway := srv.Name == manifest.GatewayServerName
		if srv.Disabled || !srv.RoutesThroughSelf || !known && (!gateway || srv.Transport == "stdio") {
			continue
		}
		expected := f.m.BrokerRepoEndpointURL(f.Slug, srv.Name, sc)
		if gateway {
			expected = f.m.BrokerGatewayEndpointURL(f.Slug)
		}
		if srv.Transport == "stdio" && srv.ShimRepo == f.Slug && srv.ShimServer == srv.Name || srv.Transport != "stdio" && srv.URL == expected {
			continue
		}
		entry := fmt.Sprintf("The entry %s of %s in %s", srv.Name, words.Agent(s.Vendor), words.Path(s.ConfigPath))
		if known && srv.Transport != "stdio" && srv.URL == f.m.BrokerEndpointURL(srv.Name, sc) {
			f.conflict("warning", "legacy_broker_endpoint", s.Vendor, srv.Name, entry+" has the address of an older version, so it does not follow the switches of this repository.",
				"Write the files again: mcpscope render --repo "+f.Slug).RepoConfigPath = s.ConfigPath
			continue
		}
		f.wrong[srv.Name+" ("+inFolder(f.RepoPath, s.ConfigPath)+")"] = true
		f.conflict("critical", "wrong_broker_endpoint", s.Vendor, srv.Name, entry+" belongs to another repository or server.",
			f.repair("Let MCPScope write it again after a backup: ")).RepoConfigPath = s.ConfigPath
	}
}

// addOwner says who else manages a file of the folder.
func (f *folder) addOwner(s ScopeSource) {
	agent, file := words.Agent(s.Vendor), words.Path(s.ConfigPath)
	switch needed := needed(s); {
	case s.Owner == "b3":
		message := fmt.Sprintf("B3 manages %s of %s and can write it again at any time.", file, agent)
		remediation := "Turn this repository off in B3 if B3 should not write here any more."
		if !needed {
			f.b3Elsewhere = true
			message += " MCPScope does not need this file."
		} else if f.b3 = true; f.canConnect() {
			remediation = f.repair("Turn this repository off in B3 and let MCPScope take the file over after a backup: ")
			if !f.InManifest {
				remediation = "Connect it read only. Or: " + remediation
			}
		}
		f.conflict("warning", "foreign_managed_stub", s.Vendor, "", message, remediation).RepoConfigPath = s.ConfigPath
	case f.isShared(s) && needed && !(s.Vendor == "claude" && f.repo.ClaudeLocalFallback):
		severity, remediation := "warning", agent+" keeps the shared file. The other agents can use MCPScope."
		if !f.uses(s.Vendor) {
			severity = "info" // the repository is connected without this agent
		} else if s.Vendor == "claude" && f.canConnect() {
			remediation = f.chooseForClaude()
		}
		f.conflict(severity, "git_tracked_team_config", s.Vendor, "", file+" is shared in Git, so MCPScope does not change it.", remediation).RepoConfigPath = s.ConfigPath
	case needed && f.uses(s.Vendor) && !s.GitTracked && !(s.Vendor == "claude" && f.repo.ClaudeLocalFallback):
		f.own = f.own || s.Vendor == "claude" && s.Owner == "user" || slices.ContainsFunc(s.Servers, func(srv AuditedServer) bool {
			return !srv.RoutesThroughSelf && f.replaces(srv.Name, s.Vendor)
		})
	}
}

// isShared reports that Git shares a file. git_tracked is also true when Git gives no answer, but no
// text may say then that it does.
func (f *folder) isShared(s ScopeSource) bool {
	return s.GitTracked && !slices.ContainsFunc(f.roots, func(r root) bool { return r.git.Err != nil })
}

// addDirectEntries finds servers that agents reach around MCPScope.
func (f *folder) addDirectEntries(s ScopeSource, overrides map[overrideKey]bool) {
	file := inFolder(f.RepoPath, s.ConfigPath)
	for _, srv := range s.Servers {
		if srv.Disabled || srv.Overridden {
			continue
		}
		dir := filepath.Dir(s.ConfigPath)
		if s.Vendor == "claude" && (overrides[overrideKey{dir, srv.Name}] || overrides[overrideKey{f.RepoPath, srv.Name}]) {
			f.proxied = true
			continue
		}
		if srv.RoutesThroughSelf {
			f.proxied = f.proxied || s.Scope == "repo" || f.InManifest
			continue
		}
		served := f.served(srv.Name, s.Vendor)
		if srv.Transport != "http" || srv.SuggestedAuthTier != "broker" && !served {
			continue
		}
		f.direct = f.direct || s.Owner == "user"
		if !f.ours && !f.InManifest {
			continue
		}
		if slices.Contains(f.repo.Vendors, s.Vendor) {
			f.around[srv.Name+" ("+file+")"] = true
		}
		f.conflict("critical", "direct_url_bypassing_broker", s.Vendor, srv.Name,
			fmt.Sprintf("The entry %s of %s in %s goes directly to %s, not through MCPScope.", srv.Name, words.Agent(s.Vendor), words.Path(s.ConfigPath), srv.URL),
			f.directRepair(s, srv.Name, served)).RepoConfigPath = s.ConfigPath
	}
}

// directRepair says how to route an entry through MCPScope, or why only the user can do it.
func (f *folder) directRepair(s ScopeSource, server string, served bool) string {
	switch {
	case s.Vendor == "cursor" || s.Vendor == "vscode":
		return "MCPScope writes no settings for " + words.Agent(s.Vendor) + ". Remove the entry there if you do not need it."
	case s.Vendor == "agy" && !needed(s):
		return "Remove the entry by hand. Antigravity reads this file next to the one that MCPScope writes."
	case strings.HasSuffix(s.ConfigPath, filepath.Join(".opencode", "opencode.jsonc")):
		return "Remove the entry by hand. OpenCode prefers this file over the .opencode/opencode.json that MCPScope writes."
	case f.isShared(s) && s.Vendor == "claude" && served && f.canConnect():
		return "The file is shared in Git. Give Claude Code its servers through your own settings instead: " + f.command()
	case f.isShared(s) && needed(s):
		return "The file is shared in Git, so MCPScope does not change it. Remove the entry there if your team agrees."
	case served:
		return f.repair("Let MCPScope take it over after a backup: ")
	case f.kept[server] != "":
		return "MCPScope leaves this entry alone (" + f.kept[server] + "). Remove it by hand if you do not need it."
	}
	return "Remove the entry by hand if you do not need it."
}

// addProjectEntries looks at the servers that Claude Code keeps for this folder in its own settings.
func (f *folder) addProjectEntries(s ScopeSource, overrides map[overrideKey]bool) {
	for _, srv := range s.Servers {
		name := f.known(srv)
		if name == "" {
			name = srv.Name
		}
		inFile, served := f.has(name, "claude"), f.served(name, "claude")
		if srv.Disabled || srv.RoutesThroughSelf || overrides[overrideKey{s.ProjectRoot, srv.Name}] || srv.Transport != "http" && !inFile && !served {
			continue
		}
		message := fmt.Sprintf("Claude Code has its own entry %s for %s in %s.", srv.Name, words.Path(s.ProjectRoot), words.Path(s.ConfigPath))
		if inFile || served {
			f.project[srv.Name] = true
			message += " It wins over the one in .mcp.json."
		} else {
			f.aside[srv.Name+" (Claude Code, only for this folder)"] = true
			message += " So Claude Code gets this server around MCPScope."
		}
		remediation := "Remove that entry by hand if you do not need it."
		if served && srv.Transport == "http" && f.canConnect() {
			remediation = f.repair("Remove that entry, or let MCPScope do it after a backup: ", "--prune-global")
		}
		f.conflict("warning", "claude_project_entry_shadows", "claude", srv.Name, message, remediation).GlobalConfigPath = s.ConfigPath
	}
}

// addGlobalEntries finds servers that agents also get from their global settings, by address or by name.
func (f *folder) addGlobalEntries() {
	for _, s := range f.globals {
		for _, srv := range s.Servers {
			name := f.known(srv)
			if srv.Disabled || srv.RoutesThroughSelf || srv.Transport != "http" || name == "" {
				continue
			}
			agent, served := words.Agent(s.Vendor), f.served(name, s.Vendor)
			message := fmt.Sprintf("%s is also in the global settings of %s (%s).", name, agent, words.Path(s.ConfigPath))
			if srv.Name != name {
				message = fmt.Sprintf("%s in the global settings of %s (%s) is the same server as %s.", srv.Name, agent, words.Path(s.ConfigPath), name)
			}
			severity := "critical"
			if served || f.has(name, s.Vendor) {
				f.twice[name] = true
				message += fmt.Sprintf(" %s can load it twice or go around MCPScope.", agent)
			} else {
				severity = "warning"
				f.aside[name+" ("+agent+")"] = true
				message += fmt.Sprintf(" %s gets it there, around MCPScope.", agent)
			}
			remediation := fmt.Sprintf("Remove %s there by hand if no other repository needs it.", srv.Name)
			if served && f.canConnect() {
				remediation = f.repair(fmt.Sprintf("Remove %s there if no other repository needs it. MCPScope can do that after a backup: ", srv.Name), "--prune-global")
			}
			c := f.conflict(severity, "global_direct_shadows_or_duplicates", s.Vendor, srv.Name, message, remediation)
			c.MatchedServer, c.GlobalConfigPath = name, s.ConfigPath
		}
	}
}

// findLost finds the files of a connected repository that have no entry of MCPScope any more,
// because somebody deleted or emptied them.
func (f *folder) findLost() {
	for _, own := range ownFiles {
		expected := f.repo.GatewayEnabled() || slices.ContainsFunc(sortedNames(f.repo.Servers), func(name string) bool {
			return f.served(name, own.agent) && f.repo.Servers[name].EffectiveExposure() == "native"
		})
		if !f.InManifest || !expected || !slices.Contains(f.agents(), own.agent) {
			continue
		}
		for _, r := range f.roots {
			path := filepath.Join(r.dir, own.rel)
			fine := slices.ContainsFunc(f.Sources, func(s ScopeSource) bool {
				return s.ConfigPath == path && (s.ParseError != "" || slices.ContainsFunc(s.Servers, func(srv AuditedServer) bool { return srv.RoutesThroughSelf }))
			})
			// Claude Code can have them in its own settings, because Git would see this file.
			elsewhere := own.agent == "claude" && renderer.UsesClaudeSettings(f.repo, r.dir)
			if !fine && !elsewhere && !r.git.Shares(own.rel) {
				f.lost = append(f.lost, inFolder(f.RepoPath, path))
			}
		}
	}
}

// addUntrusted reports a folder whose Codex settings are ignored. A worktree follows the trust of
// its main folder.
func (f *folder) addUntrusted(dir string) {
	config, global := filepath.Join(dir, ".codex", "config.toml"), filepath.Join(f.codexHome, "config.toml")
	if _, err := os.Lstat(config); err != nil || f.trust == nil || f.trust.In(dir) == Trusted {
		return
	}
	first, orElse := "", fmt.Sprintf("add [projects.%q] trust_level = \"trusted\" to %s.", dir, words.Path(global))
	if f.InManifest {
		first = BeforeTrust(f.trust.Servers().Clashes(f.m, f.Slug, dir))
	}
	if f.InManifest && dir == f.RepoPath && slices.Contains(f.repo.Vendors, "codex") {
		orElse = "run: mcpscope trust " + f.Slug
	}
	c := f.conflict("warning", "codex_missing_trust_row", "codex", "",
		fmt.Sprintf("Codex does not trust %s yet, so it ignores the settings in its .codex/config.toml.", words.Path(dir)),
		first+"Open Codex once in that folder and accept its question, or "+orElse)
	c.RepoPath, c.GlobalConfigPath, c.RepoConfigPath = dir, global, config
}

// needed reports that MCPScope writes this file when it connects the folder. Others are not in
// the way: the files of Cursor and VS Code, a plugin of somebody else, or an opencode.json, which
// MCPScope overrides from its own file.
func needed(s ScopeSource) bool {
	return slices.ContainsFunc(ownFiles, func(own struct{ agent, rel, link string }) bool {
		return s.Vendor == own.agent && strings.HasSuffix(s.ConfigPath, "/"+own.rel)
	}) || s.Vendor == "agy" && strings.HasSuffix(s.ConfigPath, "/.agents/plugins/b3-repo-mcp/mcp_config.json") // MCPScope replaces it
}

// inFolder shortens a path below the reviewed folder.
func inFolder(folder, path string) string {
	if rel, err := filepath.Rel(folder, path); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return words.Path(path)
}

func sortedNames[V any](set map[string]V) []string { return slices.Sorted(maps.Keys(set)) }
