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

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/scanner"
	"github.com/brandonwie/mcpscope/internal/words"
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
	GitRoot           string           `json:"git_root"`      // working tree that holds the folder, "" outside Git
	MainWorktree      string           `json:"main_worktree"` // main one of its repository: the folder to connect
	Slug              string           `json:"slug"`
	InManifest        bool             `json:"in_manifest"`
	WorktreeOf        string           `json:"worktree_of,omitempty"` // connected repo that already covers this worktree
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
		if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
			return nil, fmt.Errorf("%s is not a folder that can be read", words.Path(abs))
		}
		if slug, _ := connectedAt(opts.Manifest, abs); slug != "" {
			targets = append(targets, targetRepo{slug: slug, path: abs, inManifest: true})
		} else {
			targets = append(targets, targetRepo{slug: filepath.Base(abs), path: abs})
		}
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
	place, _ := gitrepo.Locate(repoAbs) // empty outside Git
	ra := RepoAudit{
		RepoPath:     repoAbs,
		GitRoot:      place.Top,
		MainWorktree: place.Main,
		Slug:         slug,
		InManifest:   inManifest,
		Sources:      []ScopeSource{},
		Conflicts:    []ShadowConflict{},
	}
	var repo manifest.RepoConfig
	if inManifest {
		repo = m.Repos[slug]
	} else {
		ra.WorktreeOf = WorktreeOwner(m, repoAbs)
	}

	// Connecting the main folder also writes into its linked worktrees. Any other folder is on its own.
	roots := []auditRoot{{"repo", repoAbs}}
	for _, wt := range CoveredWorktrees(m, repoAbs, repo) {
		roots = append(roots, auditRoot{"worktree", wt})
	}
	for _, rt := range roots {
		ra.Sources = append(ra.Sources, fileSources(rt, m)...)
	}
	// Claude Code also keeps entries for each folder in ~/.claude.json (projects[<folder>].mcpServers).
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

	f := newFindings()
	overrides := localFallback(ra, repo, m)
	if len(overrides) > 0 {
		f.ours, f.proxied = true, true
	}
	for _, s := range ra.Sources {
		// A worktree can be connected by itself. That says nothing about the main folder.
		f.ours = f.ours || s.Owner == "mcpscope" && (s.Scope == "repo" || inManifest)
	}
	for _, s := range ra.Sources {
		if inManifest {
			ra.Conflicts = append(ra.Conflicts, f.addWrongEndpoints(s, ra, m)...)
		}
		if s.Scope == "claude_project" {
			ra.Conflicts = append(ra.Conflicts, f.addProjectEntries(s, ra, overrides)...)
			continue
		}
		ra.Conflicts = append(ra.Conflicts, f.addFile(s, ra, repo, overrides, m)...)
	}
	for _, rt := range roots {
		f.block(blockedFolder(rt.dir, ra, repo))
	}
	ra.Conflicts = append(ra.Conflicts, f.addGlobalEntries(globalSources, ra, m)...)

	if codexGlobalText != "" {
		for _, rt := range roots {
			ra.Conflicts = append(ra.Conflicts, untrustedByCodex(codexGlobalText, rt.dir, codexHome, ra)...)
		}
	}
	advise(&ra, f, m)
	// The names in these texts come from files that anybody can have written.
	ra.Explanation = words.Printable(ra.Explanation)
	for i := range ra.Conflicts {
		c := &ra.Conflicts[i]
		c.Message, c.Remediation = words.Printable(c.Message), words.Printable(c.Remediation)
	}
	ra.PlanSHA256 = computePlanSHA(repoAbs, append(append([]ScopeSource{}, ra.Sources...), globalSources...))
	return ra
}

// auditRoot is a folder whose config files count: the reviewed one or one of its worktrees.
type auditRoot struct{ scope, dir string }

// fileSources reads every MCP config file that an agent looks for in a folder.
func fileSources(root auditRoot, m *manifest.Manifest) []ScopeSource {
	type file struct{ rel, vendor string }
	files := []file{
		{".mcp.json", "claude"}, {".agents/mcp_config.json", "agy"}, {".codex/config.toml", "codex"},
		{".cursor/mcp.json", "cursor"}, {".vscode/mcp.json", "vscode"},
	}
	for _, rel := range scanner.OpenCodeConfigFiles {
		files = append(files, file{rel, "opencode"})
	}
	plugins, _ := os.ReadDir(filepath.Join(root.dir, ".agents", "plugins"))
	for _, e := range plugins {
		files = append(files, file{filepath.Join(".agents", "plugins", e.Name(), "mcp_config.json"), "agy"})
	}
	var out []ScopeSource
	for _, f := range files {
		path := filepath.Join(root.dir, f.rel)
		if _, err := os.Lstat(path); err != nil {
			continue
		}
		if cfg, _ := scanner.InspectConfigFile(root.dir, path, f.vendor); cfg != nil {
			out = append(out, toScopeSource(root.scope, f.vendor, cfg, m))
		}
	}
	return out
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
