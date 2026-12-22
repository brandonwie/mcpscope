package audit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// Options controls a read-only cross-scope audit across global profiles and repositories.
type Options struct {
	RepoPath        string
	HomeDir         string
	ClaudeConfigDir string
	CodexHome       string
	Manifest        *manifest.Manifest
}

// AuditedServer describes one discovered server entry with routing and secret classification.
type AuditedServer struct {
	Name              string `json:"name"`
	Transport         string `json:"transport"`
	URL               string `json:"url,omitempty"`
	CanonicalURL      string `json:"canonical_url,omitempty"`
	RoutesThroughSelf bool   `json:"routes_through_proxy"`
	Disabled          bool   `json:"disabled,omitempty"`
	HasInlineSecrets  bool   `json:"has_inline_secrets"`
	HasSecretRefs     bool   `json:"has_secret_refs,omitempty"`
	SuggestedAuthTier string `json:"suggested_auth_tier"`
	Overridden        bool   `json:"overridden,omitempty"` // a stronger OpenCode file replaces this entry
	ShimRepo          string `json:"-"`
	ShimServer        string `json:"-"`
}

// ScopeSource describes one global, repo, or worktree configuration file inspected read-only.
type ScopeSource struct {
	Scope         string          `json:"scope"` // "global" | "claude_project" | "repo" | "worktree"
	Vendor        string          `json:"vendor"`
	ConfigPath    string          `json:"config_path"`
	ProjectRoot   string          `json:"project_root,omitempty"`
	Owner         string          `json:"owner"` // "mcpscope" | "b3" | "user" | "team_tracked"
	GitTracked    bool            `json:"git_tracked"`
	IsSymlink     bool            `json:"is_symlink"`
	SymlinkTarget string          `json:"symlink_target,omitempty"`
	SHA256        string          `json:"sha256,omitempty"`
	HasSecretRefs bool            `json:"has_secret_refs,omitempty"`
	HasSecrets    bool            `json:"has_inline_secrets,omitempty"`
	ParseError    string          `json:"parse_error,omitempty"`
	Servers       []AuditedServer `json:"servers"`

	// planDigest replaces SHA256 in the plan hash for files that also hold
	// unrelated state. Claude and Codex rewrite their global files during normal
	// use, and that must not invalidate a reviewed plan.
	planDigest string
}

// ShadowConflict describes a cross-scope collision, shadowing risk, or ownership blocker.
type ShadowConflict struct {
	Severity         string `json:"severity"` // "critical" | "warning" | "info"
	Code             string `json:"code"`
	Vendor           string `json:"vendor"`
	Server           string `json:"server,omitempty"`
	MatchedServer    string `json:"matched_server,omitempty"`
	RepoPath         string `json:"repo_path,omitempty"`
	GlobalConfigPath string `json:"global_config_path,omitempty"`
	RepoConfigPath   string `json:"repo_config_path,omitempty"`
	Message          string `json:"message"`
	Remediation      string `json:"remediation,omitempty"`
}

// RepoAudit aggregates the full read-only migration posture of one repository.
type RepoAudit struct {
	RepoPath          string           `json:"repo_path"`
	Slug              string           `json:"slug"`
	InManifest        bool             `json:"in_manifest"`
	WorktreeOf        string           `json:"worktree_of,omitempty"` // managed repo that already covers this worktree
	MigrationState    string           `json:"migration_state"`       // "clean" | "proxied" | "shadowed" | "foreign_managed" | "tracked_only" | "unmanaged_direct"
	CanAdoptSafe      bool             `json:"can_adopt_safe"`
	RequiresTakeover  bool             `json:"requires_takeover"`
	RecommendedAction string           `json:"recommended_action"` // "adopt" | "adopt_with_backup" | "track_only" | "verify" | "none"
	Explanation       string           `json:"explanation"`
	PlanSHA256        string           `json:"plan_sha256"`
	Sources           []ScopeSource    `json:"sources"`
	Conflicts         []ShadowConflict `json:"conflicts"`
}

// Summary aggregates top-level counts for CLI and UI pills.
type Summary struct {
	GlobalSources    int `json:"global_sources"`
	ReposAudited     int `json:"repos_audited"`
	CriticalCount    int `json:"critical_count"`
	WarningCount     int `json:"warning_count"`
	DirectRemoteHits int `json:"direct_remote_hits"`
}

// Report is emitted by `mcpscope audit --json`.
type Report struct {
	Timestamp     string           `json:"timestamp"`
	GlobalSources []ScopeSource    `json:"global_sources"`
	Repos         []RepoAudit      `json:"repos"`
	Conflicts     []ShadowConflict `json:"conflicts"`
	Summary       Summary          `json:"summary"`
}

// Run performs a strictly read-only global + per-repo MCP collision and ownership audit.
func Run(opts Options) (*Report, error) {
	home := opts.HomeDir
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	codexHome := opts.CodexHome
	if codexHome == "" {
		if env := os.Getenv("CODEX_HOME"); env != "" {
			codexHome = env
		} else {
			codexHome = filepath.Join(home, ".codex")
		}
	}
	claudeDir := opts.ClaudeConfigDir
	if claudeDir == "" {
		if env := os.Getenv("CLAUDE_CONFIG_DIR"); env != "" {
			claudeDir = env
		} else {
			claudeDir = filepath.Join(home, ".claude")
		}
	}

	rep := &Report{
		Timestamp:     time.Now().UTC().Format(time.RFC3339),
		GlobalSources: []ScopeSource{},
		Repos:         []RepoAudit{},
		Conflicts:     []ShadowConflict{},
	}

	// 1. Inspect fixed global vendor config files read-only (never walks $HOME recursively).
	globalFiles := []struct {
		vendor string
		path   string
		format string
	}{
		{"claude", filepath.Join(home, ".claude.json"), "claude"},
		{"codex", filepath.Join(codexHome, "config.toml"), "codex"},

		{"cursor", filepath.Join(home, ".cursor", "mcp.json"), "cursor"},
		{"vscode", filepath.Join(home, "Library", "Application Support", "Code", "User", "mcp.json"), "vscode"},
	}
	if claudeDir != filepath.Join(home, ".claude") || opts.ClaudeConfigDir != "" || os.Getenv("CLAUDE_CONFIG_DIR") != "" {
		alt := filepath.Join(claudeDir, ".claude.json")
		if alt != filepath.Join(home, ".claude.json") {
			globalFiles = append(globalFiles, struct {
				vendor string
				path   string
				format string
			}{"claude", alt, "claude"})
		}
	}

	for _, p := range scanner.GlobalAGYPaths(home) {
		globalFiles = append(globalFiles, struct{ vendor, path, format string }{"agy", p, "agy"})
	}
	for _, gf := range globalFiles {
		if _, err := os.Lstat(gf.path); err != nil {
			continue
		}
		cfg, _ := scanner.InspectConfigFile("", gf.path, gf.format)
		if cfg == nil {
			continue
		}
		src := toScopeSource("global", gf.vendor, cfg, opts.Manifest)
		src.planDigest = mcpEntriesDigest(gf.path, gf.format)
		rep.GlobalSources = append(rep.GlobalSources, src)
	}

	// 2. Collect target repositories to audit.
	type targetRepo struct {
		slug       string
		path       string
		inManifest bool
	}
	var targets []targetRepo
	if strings.TrimSpace(opts.RepoPath) != "" {
		exp, err := manifest.ExpandHome(opts.RepoPath)
		if err != nil {
			return nil, err
		}
		abs, err := filepath.Abs(exp)
		if err != nil {
			return nil, err
		}
		if realP, err := filepath.EvalSymlinks(abs); err == nil {
			abs = realP
		}
		slug := filepath.Base(abs)
		inMan := false
		if opts.Manifest != nil {
			for k, r := range opts.Manifest.Repos {
				rp, _ := manifest.ExpandHome(r.Path)
				if realR, err := filepath.EvalSymlinks(rp); err == nil {
					rp = realR
				}
				if filepath.Clean(rp) == filepath.Clean(abs) {
					slug = k
					inMan = true
					break
				}
			}
		}
		targets = append(targets, targetRepo{slug: slug, path: abs, inManifest: inMan})
	} else if opts.Manifest != nil {
		slugs := make([]string, 0, len(opts.Manifest.Repos))
		for k := range opts.Manifest.Repos {
			slugs = append(slugs, k)
		}
		sort.Strings(slugs)
		for _, slug := range slugs {
			r := opts.Manifest.Repos[slug]
			exp, err := manifest.ExpandHome(r.Path)
			if err != nil {
				continue
			}
			if _, err := os.Stat(exp); err != nil {
				continue
			}
			if realP, err := filepath.EvalSymlinks(exp); err == nil {
				exp = realP
			}
			targets = append(targets, targetRepo{slug: slug, path: exp, inManifest: true})
		}
	}

	// Read global Codex config once for trust-row audit.
	codexGlobalText := ""
	if raw, err := os.ReadFile(filepath.Join(codexHome, "config.toml")); err == nil {
		codexGlobalText = string(raw)
	}

	// 3. Audit each repository + linked worktrees + Claude per-project overrides.
	for _, t := range targets {
		ra := auditOneRepo(t.slug, t.path, t.inManifest, home, claudeDir, codexHome, codexGlobalText, rep.GlobalSources, opts.Manifest)
		rep.Repos = append(rep.Repos, ra)
		rep.Conflicts = append(rep.Conflicts, ra.Conflicts...)
	}

	// 4. Compute summary counts.
	rep.Summary.GlobalSources = len(rep.GlobalSources)
	rep.Summary.ReposAudited = len(rep.Repos)
	for _, c := range rep.Conflicts {
		switch c.Severity {
		case "critical":
			rep.Summary.CriticalCount++
		case "warning":
			rep.Summary.WarningCount++
		}
		if c.Code == "direct_url_bypassing_broker" || c.Code == "global_direct_shadows_or_duplicates" {
			rep.Summary.DirectRemoteHits++
		}
	}
	return rep, nil
}

func auditOneRepo(slug, repoAbs string, inManifest bool, home, claudeDir, codexHome, codexGlobalText string, globalSources []ScopeSource, m *manifest.Manifest) RepoAudit {
	ra := RepoAudit{
		RepoPath:   repoAbs,
		Slug:       slug,
		InManifest: inManifest,
		Sources:    []ScopeSource{},
		Conflicts:  []ShadowConflict{},
	}

	// Inspect repo root + linked worktrees.
	roots := []struct {
		scope string
		dir   string
	}{{scope: "repo", dir: repoAbs}}
	for _, wt := range renderer.LinkedWorktrees(repoAbs) {
		roots = append(roots, struct {
			scope string
			dir   string
		}{scope: "worktree", dir: wt})
	}

	for _, rt := range roots {
		candidates := []struct {
			rel    string
			vendor string
			format string
		}{
			{".mcp.json", "claude", "claude"}, {".agents/mcp_config.json", "agy", "agy"},
			{filepath.Join(".codex", "config.toml"), "codex", "codex"},
			{filepath.Join(".cursor", "mcp.json"), "cursor", "cursor"},
			{filepath.Join(".vscode", "mcp.json"), "vscode", "vscode"},
		}
		for _, rel := range scanner.OpenCodeConfigFiles {
			candidates = append(candidates, struct {
				rel    string
				vendor string
				format string
			}{rel, "opencode", "opencode"})
		}
		for _, c := range candidates {
			p := filepath.Join(rt.dir, c.rel)
			if _, err := os.Lstat(p); err == nil {
				if cfg, _ := scanner.InspectConfigFile(rt.dir, p, c.format); cfg != nil {
					ra.Sources = append(ra.Sources, toScopeSource(rt.scope, c.vendor, cfg, m))
				}
			}
		}
		pluginsDir := filepath.Join(rt.dir, ".agents", "plugins")
		if entries, err := os.ReadDir(pluginsDir); err == nil {
			for _, e := range entries {
				p := filepath.Join(pluginsDir, e.Name(), "mcp_config.json")
				if _, err := os.Lstat(p); err == nil {
					if cfg, _ := scanner.InspectConfigFile(rt.dir, p, "agy"); cfg != nil {
						ra.Sources = append(ra.Sources, toScopeSource(rt.scope, "agy", cfg, m))
					}
				}
			}
		}
	}

	// Check Claude per-project entries inside ~/.claude.json (projects[<repoAbs|extWT>].mcpServers).
	claudePaths := []string{filepath.Join(home, ".claude.json")}
	if alt := filepath.Join(claudeDir, ".claude.json"); alt != claudePaths[0] {
		claudePaths = append(claudePaths, alt)
	}
	for _, cp := range claudePaths {
		for _, rt := range roots {
			if src := inspectClaudeProjectScope(cp, rt.dir, m); src != nil {
				ra.Sources = append(ra.Sources, *src)
			}
		}
	}

	markOverriddenOpenCode(ra.Sources)
	if !inManifest {
		ra.WorktreeOf = WorktreeOwner(m, repoAbs)
	}

	// Build catalog upstream URL lookup so we catch renamed duplicates (e.g. `notion-work` vs `notion`).
	upstreamByCanon := map[string]string{}
	if m != nil {
		for name, sc := range m.Servers {
			if sc.UsesDaemonProxy() {
				if canon, err := manifest.CanonicalUpstreamURL(sc.URL); err == nil {
					upstreamByCanon[canon] = name
				}
			}
		}
	}

	hasB3 := false
	hasTracked := false
	hasUserDirect := false
	hasProxied := false
	hasShadow := false
	hasAnyMCPScope := false

	// A verified project entry overrides the same server in a tracked
	// Claude file (for both repo root and linked worktrees). Other project
	// entries still warrant a shadow warning.
	type overrideKey struct{ root, name string }
	overrides := map[overrideKey]bool{}
	if m != nil && m.Repos[slug].ClaudeLocalFallback {
		for _, src := range ra.Sources {
			if src.Scope != "claude_project" {
				continue
			}
			for _, srv := range src.Servers {
				sc, known := m.Servers[srv.Name]
				nativeHTTP := known && srv.Transport == "http" && (srv.URL == m.BrokerRepoEndpointURL(slug, srv.Name, sc) || srv.URL == m.BrokerEndpointURL(srv.Name, sc))
				nativeShim := known && srv.Transport == "stdio" && srv.RoutesThroughSelf && srv.ShimRepo == slug && srv.ShimServer == srv.Name
				gateway := srv.Name == manifest.GatewayServerName && srv.URL == m.BrokerGatewayEndpointURL(slug)
				if !srv.Disabled && (nativeHTTP || nativeShim || gateway) {
					overrides[overrideKey{src.ProjectRoot, srv.Name}] = true
					hasAnyMCPScope = true
					hasProxied = true
				}
			}
		}
	}
	// Inspect repo sources for ownership & direct bypasses.
	repoDirectNames := map[string]string{} // name -> configPath
	repoDirectURLs := map[string]string{}  // canonURL -> serverName
	for _, s := range ra.Sources {
		if m != nil && inManifest {
			for _, srv := range s.Servers {
				sc, known := m.Servers[srv.Name]
				if srv.Disabled || !srv.RoutesThroughSelf {
					continue
				}
				if srv.Transport == "stdio" {
					if !known {
						continue
					}
					if srv.ShimRepo == slug && srv.ShimServer == srv.Name {
						continue
					}
					ra.Conflicts = append(ra.Conflicts, ShadowConflict{
						Severity:       "critical",
						Code:           "wrong_broker_endpoint",
						Vendor:         s.Vendor,
						Server:         srv.Name,
						RepoPath:       repoAbs,
						RepoConfigPath: s.ConfigPath,
						Message:        fmt.Sprintf("%s (%s) stdio-shim targets wrong repo or server", srv.Name, s.Vendor),
					})
					continue
				}
				expected := m.BrokerRepoEndpointURL(slug, srv.Name, sc)
				if srv.Name == manifest.GatewayServerName {
					expected = m.BrokerGatewayEndpointURL(slug)
				} else if !known {
					continue
				}
				if srv.URL == expected {
					continue
				}
				conflict := ShadowConflict{Severity: "critical", Code: "wrong_broker_endpoint", Vendor: s.Vendor, Server: srv.Name, RepoPath: repoAbs, RepoConfigPath: s.ConfigPath, Message: fmt.Sprintf("%s (%s) uses the wrong repo or broker ID", srv.Name, s.Vendor)}
				if known && srv.URL == m.BrokerEndpointURL(srv.Name, sc) {
					conflict.Severity = "warning"
					conflict.Code = "legacy_broker_endpoint"
					conflict.Message = fmt.Sprintf("%s (%s) uses a legacy unscoped endpoint. Re-render this repository.", srv.Name, s.Vendor)
				}
				ra.Conflicts = append(ra.Conflicts, conflict)
			}
		}
		if s.Scope == "claude_project" {
			for _, srv := range s.Servers {
				if srv.Disabled || overrides[overrideKey{s.ProjectRoot, srv.Name}] {
					continue
				}
				hasShadow = true
				ra.Conflicts = append(ra.Conflicts, ShadowConflict{
					Severity:         "warning",
					Code:             "claude_project_entry_shadows",
					Vendor:           "claude",
					Server:           srv.Name,
					RepoPath:         repoAbs,
					GlobalConfigPath: s.ConfigPath,
					Message:          fmt.Sprintf("Claude project override for %q in %s may shadow .mcp.json", srv.Name, s.ConfigPath),
					Remediation:      "Back up and remove the per-project mcpServers entry in ~/.claude.json (or adopt with --prune-global)",
				})
			}
			continue
		}
		if s.Owner == "mcpscope" {
			hasAnyMCPScope = true
		}
		// MCPScope overrides opencode.json from its own file and never edits it, so
		// its owner does not block adoption.
		readOnly := s.Vendor == "opencode" && !strings.HasSuffix(s.ConfigPath, renderer.OpenCodeConfigRel)
		if s.Owner == "b3" && !readOnly {
			hasB3 = true
			ra.Conflicts = append(ra.Conflicts, ShadowConflict{
				Severity:       "warning",
				Code:           "foreign_managed_stub",
				Vendor:         s.Vendor,
				RepoPath:       repoAbs,
				RepoConfigPath: s.ConfigPath,
				Message:        fmt.Sprintf("%s config is managed by B3 (%s)", s.Vendor, filepath.Base(s.ConfigPath)),
				Remediation:    "Track read-only, change the URL in B3, or adopt explicitly with backup (--takeover-foreign)",
			})
		}
		if s.GitTracked && !readOnly {
			hasTracked = true
			ra.Conflicts = append(ra.Conflicts, ShadowConflict{
				Severity:       "warning",
				Code:           "git_tracked_team_config",
				Vendor:         s.Vendor,
				RepoPath:       repoAbs,
				RepoConfigPath: s.ConfigPath,
				Message:        fmt.Sprintf("%s is tracked in git; MCPScope will never edit shared team files", s.ConfigPath),
			})
		}
		for _, srv := range s.Servers {
			if srv.Disabled || srv.Overridden {
				continue
			}
			if (s.Scope == "repo" || s.Scope == "worktree") && s.Vendor == "claude" && s.GitTracked {
				cfgDir := filepath.Dir(s.ConfigPath)
				if overrides[overrideKey{cfgDir, srv.Name}] || overrides[overrideKey{repoAbs, srv.Name}] {
					hasProxied = true
					continue
				}
			}
			if srv.RoutesThroughSelf {
				hasProxied = true
			} else if srv.Transport == "http" && srv.SuggestedAuthTier == "broker" {
				if s.Owner == "user" && !s.GitTracked {
					hasUserDirect = true
				}
				repoDirectNames[srv.Name] = s.ConfigPath
				if srv.CanonicalURL != "" {
					repoDirectURLs[srv.CanonicalURL] = srv.Name
				}
				if hasAnyMCPScope || (m != nil && inManifest) {
					remediation := "Run `mcpscope adopt` (with automatic backup) to route through MCPScope"
					if strings.HasSuffix(s.ConfigPath, filepath.Join(".opencode", "opencode.jsonc")) {
						remediation = "Remove this entry by hand. OpenCode prefers this file over the .opencode/opencode.json that MCPScope writes"
					}
					ra.Conflicts = append(ra.Conflicts, ShadowConflict{
						Severity:       "critical",
						Code:           "direct_url_bypassing_broker",
						Vendor:         s.Vendor,
						Server:         srv.Name,
						RepoPath:       repoAbs,
						RepoConfigPath: s.ConfigPath,
						Message:        fmt.Sprintf("%s (%s) still points directly to %s instead of MCPScope", srv.Name, s.Vendor, srv.URL),
						Remediation:    remediation,
					})
				}
			}
		}
	}

	// Cross-check global vendor configs for shadowing or duplicate upstream URLs!
	for _, gs := range globalSources {
		for _, gsrv := range gs.Servers {
			if gsrv.Disabled || gsrv.RoutesThroughSelf {
				continue
			}
			// Match by EITHER canonical upstream URL OR name in repo/manifest!
			matchedName := ""
			if gsrv.CanonicalURL != "" {
				if catName, ok := upstreamByCanon[gsrv.CanonicalURL]; ok {
					matchedName = catName
				} else if rName, ok := repoDirectURLs[gsrv.CanonicalURL]; ok {
					matchedName = rName
				}
			}
			if matchedName == "" {
				if _, ok := repoDirectNames[gsrv.Name]; ok {
					matchedName = gsrv.Name
				} else if m != nil && inManifest {
					if _, ok := m.Repos[slug].Servers[gsrv.Name]; ok {
						matchedName = gsrv.Name
					}
				}
			}
			if matchedName != "" && gsrv.Transport == "http" {
				hasShadow = true
				ra.Conflicts = append(ra.Conflicts, ShadowConflict{
					Severity:         "critical",
					Code:             "global_direct_shadows_or_duplicates",
					Vendor:           gs.Vendor,
					Server:           gsrv.Name,
					MatchedServer:    matchedName,
					RepoPath:         repoAbs,
					GlobalConfigPath: gs.ConfigPath,
					Message:          fmt.Sprintf("Global %s server %q (%s) shadows or duplicates %q across all repos", gs.Vendor, gsrv.Name, gsrv.URL, matchedName),
					Remediation:      fmt.Sprintf("Back up and remove %q from %s (or run `mcpscope adopt --prune-global`)", gsrv.Name, gs.ConfigPath),
				})
			}
		}
	}

	// Codex realpath trust check across repo + linked worktrees.
	if codexGlobalText != "" {
		for _, rt := range roots {
			codexCfg := filepath.Join(rt.dir, ".codex", "config.toml")
			if _, err := os.Lstat(codexCfg); err == nil {
				if !CodexTrusted(codexGlobalText, repoAbs, rt.dir) {
					ra.Conflicts = append(ra.Conflicts, ShadowConflict{
						Severity:         "warning",
						Code:             "codex_missing_trust_row",
						Vendor:           "codex",
						RepoPath:         rt.dir,
						GlobalConfigPath: filepath.Join(codexHome, "config.toml"),
						RepoConfigPath:   codexCfg,
						Message:          fmt.Sprintf("Codex global config lacks trust_level = \"trusted\" for %s", rt.dir),
						Remediation:      fmt.Sprintf("Add [projects.%q] trust_level = \"trusted\" to %s", rt.dir, filepath.Join(codexHome, "config.toml")),
					})
				}
			}
		}
	}

	// Classify overall RepoAudit posture & honest UX recommendation.
	switch {
	case hasShadow:
		ra.MigrationState = "shadowed"
		ra.CanAdoptSafe = !hasB3 && !hasTracked
		ra.RequiresTakeover = hasB3
		ra.RecommendedAction = "adopt_with_backup"
		ra.Explanation = "Global or project-level direct MCP entries overlap this repo and can bypass or double-load tokens. Adopt with backup. Prune the global entries only if no other repo needs them."
	case hasB3:
		ra.MigrationState = "foreign_managed"
		ra.CanAdoptSafe = false
		ra.RequiresTakeover = true
		ra.RecommendedAction = "track_only"
		ra.Explanation = "Managed by B3 (B3 regenerates these stubs). Track read-only to inspect safely, or choose Adopt with Backup if moving this repo off B3."
	case hasTracked && !hasUserDirect && !hasProxied:
		ra.MigrationState = "tracked_only"
		ra.CanAdoptSafe = false
		ra.RequiresTakeover = false
		ra.RecommendedAction = "track_only"
		ra.Explanation = "Existing MCP config is tracked in git. MCPScope will not modify shared team files; track read-only instead."
	case hasUserDirect:
		ra.MigrationState = "unmanaged_direct"
		ra.CanAdoptSafe = true
		ra.RequiresTakeover = true
		ra.RecommendedAction = "adopt_with_backup"
		ra.Explanation = "Untracked direct MCP config found. Adopt with Backup will snapshot your original files, keep local/vendor-managed entries intact, and route remote servers through MCPScope."
	case hasProxied && hasAnyMCPScope:
		ra.MigrationState = "proxied"
		ra.CanAdoptSafe = true
		ra.RequiresTakeover = false
		ra.RecommendedAction = "verify"
		ra.Explanation = "Managed by MCPScope and pointing at the local proxy. Click Verify to confirm live routing."
	default:
		ra.MigrationState = "clean"
		ra.CanAdoptSafe = true
		ra.RequiresTakeover = false
		ra.RecommendedAction = "adopt"
		ra.Explanation = "Clean repository with no conflicting stubs. Ready to add to MCPScope."
	}

	if ra.WorktreeOf != "" {
		ra.RecommendedAction = "none"
		ra.Explanation = fmt.Sprintf("Worktree of %q. MCPScope already keeps its configs up to date, so you do not need to add it.", ra.WorktreeOf)
	}

	ra.PlanSHA256 = computePlanSHA(repoAbs, append(append([]ScopeSource{}, ra.Sources...), globalSources...))
	return ra
}

// markOverriddenOpenCode flags entries that a stronger OpenCode file in the same
// project replaces. Sources keep the order of scanner.OpenCodeConfigFiles.
func markOverriddenOpenCode(sources []ScopeSource) {
	root := func(p string) string {
		dir := filepath.Dir(p)
		if filepath.Base(dir) == ".opencode" {
			dir = filepath.Dir(dir)
		}
		return dir
	}
	last := map[[2]string]int{}
	for i, s := range sources {
		if s.Vendor == "opencode" {
			for _, srv := range s.Servers {
				last[[2]string{root(s.ConfigPath), srv.Name}] = i
			}
		}
	}
	for i, s := range sources {
		if s.Vendor == "opencode" {
			for j, srv := range s.Servers {
				sources[i].Servers[j].Overridden = last[[2]string{root(s.ConfigPath), srv.Name}] != i
			}
		}
	}
}

// WorktreeOwner returns the managed repo that already attaches configs to the
// given linked worktree, or "" when there is none.
func WorktreeOwner(m *manifest.Manifest, repoAbs string) string {
	if m == nil {
		return ""
	}
	for slug, repo := range m.Repos {
		root, err := manifest.ExpandHome(repo.Path)
		if err != nil || len(repo.Vendors) == 0 || repo.Worktrees == "none" {
			continue
		}
		if real, err := filepath.EvalSymlinks(root); err == nil {
			root = real
		}
		if filepath.Clean(root) == filepath.Clean(repoAbs) {
			continue
		}
		for _, wt := range renderer.LinkedWorktrees(root) {
			if filepath.Clean(wt) == filepath.Clean(repoAbs) {
				return slug
			}
		}
	}
	return ""
}

func toScopeSource(scope, vendor string, cfg *scanner.DiscoveredConfig, m *manifest.Manifest) ScopeSource {
	owner := "user"
	if cfg.GitTracked {
		owner = "team_tracked"
	} else if cfg.ForeignManager != "" {
		owner = cfg.ForeignManager
	}
	srvs := make([]AuditedServer, 0, len(cfg.Servers))
	for _, s := range cfg.Servers {
		as := AuditedServer{
			Name:              s.Name,
			Transport:         s.Transport,
			URL:               s.URL,
			RoutesThroughSelf: s.AlreadyBrokered,
			Disabled:          s.Disabled,
			HasInlineSecrets:  s.HasInlineSecrets,
			HasSecretRefs:     s.HasSecretRefs,
			SuggestedAuthTier: s.SuggestedAuthTier,
		}
		if s.Transport == "stdio" {
			if shimRepo, shimSrv, ok := scanner.ParseStdioShimArgs(s.Command, s.Args); ok && shimSrv == s.Name {
				as.RoutesThroughSelf = true
				as.ShimRepo = shimRepo
				as.ShimServer = shimSrv
			}
		} else if s.Transport == "http" && s.URL != "" {
			if m != nil {
				if _, ok := m.IsBrokerEndpoint(s.URL); ok {
					as.RoutesThroughSelf = true
				}
			}
			if canon, err := manifest.CanonicalUpstreamURL(s.URL); err == nil {
				as.CanonicalURL = canon
			}
		}
		srvs = append(srvs, as)
	}
	return ScopeSource{
		Scope:         scope,
		Vendor:        vendor,
		ConfigPath:    cfg.ConfigPath,
		Owner:         owner,
		GitTracked:    cfg.GitTracked,
		IsSymlink:     cfg.IsSymlink,
		SymlinkTarget: cfg.SymlinkTarget,
		SHA256:        cfg.SHA256,
		HasSecretRefs: cfg.HasSecretRefs,
		HasSecrets:    cfg.ContainsSecrets,
		ParseError:    cfg.ParseError,
		Servers:       srvs,
	}
}

func inspectClaudeProjectScope(claudeJSONPath, repoAbs string, m *manifest.Manifest) *ScopeSource {
	raw, err := os.ReadFile(claudeJSONPath)
	if err != nil {
		return nil
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	projects, ok := doc["projects"].(map[string]any)
	if !ok {
		return nil
	}
	projRaw, ok := projects[repoAbs].(map[string]any)
	if !ok {
		return nil
	}
	msRaw, ok := projRaw["mcpServers"].(map[string]any)
	if !ok || len(msRaw) == 0 {
		return nil
	}
	sum := sha256.Sum256(raw)
	discovered := scanner.ExtractJSONServerMap(msRaw)
	cfg := &scanner.DiscoveredConfig{
		ConfigPath: claudeJSONPath,
		Format:     "claude",
		SHA256:     hex.EncodeToString(sum[:]),
		Servers:    discovered,
	}
	src := toScopeSource("claude_project", "claude", cfg, m)
	src.ProjectRoot = repoAbs
	src.planDigest = jsonDigest(msRaw)
	return &src
}

// mcpEntriesDigest fingerprints only the MCP server entries of a global config.
// It returns "" when they cannot be read, and the plan then uses the file hash.
func mcpEntriesDigest(path, format string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if format == "codex" {
		text, err := renderer.CodexServerText(string(raw))
		if err != nil {
			return ""
		}
		return jsonDigest(text)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ""
	}
	servers, ok := doc["mcpServers"].(map[string]any)
	if !ok {
		servers, _ = doc["servers"].(map[string]any)
	}
	return jsonDigest(servers)
}

func jsonDigest(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// CodexTrusted reports whether Codex loads the project config at path. A linked
// worktree follows the trust of its main folder unless it has a row of its own.
func CodexTrusted(tomlText, repoRoot, path string) bool {
	level := codexTrustLevel(tomlText, path)
	if level == "" {
		level = codexTrustLevel(tomlText, repoRoot)
	}
	return level == "trusted"
}

func codexTrustLevel(tomlText, realPath string) string {
	want := fmt.Sprintf("[projects.%q]", realPath)
	in := false
	for _, line := range strings.Split(tomlText, "\n") {
		tr := strings.TrimSpace(line)
		if strings.HasPrefix(tr, "[") && strings.HasSuffix(tr, "]") {
			in = tr == want
			continue
		}
		if in && strings.HasPrefix(tr, "trust_level") {
			if _, value, ok := strings.Cut(tr, "="); ok {
				return strings.Trim(strings.TrimSpace(value), "\"'")
			}
		}
	}
	return ""
}

func computePlanSHA(repoAbs string, sources []ScopeSource) string {
	h := sha256.New()
	h.Write([]byte(repoAbs))
	h.Write([]byte{0})
	sorted := append([]ScopeSource(nil), sources...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ConfigPath < sorted[j].ConfigPath })
	for _, s := range sorted {
		h.Write([]byte(s.ConfigPath))
		h.Write([]byte{0})
		if s.planDigest != "" {
			h.Write([]byte(s.planDigest))
		} else {
			h.Write([]byte(s.SHA256))
		}
		h.Write([]byte{0})
		h.Write([]byte(s.SymlinkTarget))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
