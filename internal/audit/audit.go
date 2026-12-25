package audit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
	"github.com/brandonwie/mcpscope/internal/toml"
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
	Name              string   `json:"name"`
	Transport         string   `json:"transport"`
	URL               string   `json:"url,omitempty"`
	CanonicalURL      string   `json:"canonical_url,omitempty"`
	RoutesThroughSelf bool     `json:"routes_through_proxy"`
	Disabled          bool     `json:"disabled,omitempty"`
	HasInlineSecrets  bool     `json:"has_inline_secrets"`
	HasSecretRefs     bool     `json:"has_secret_refs,omitempty"`
	SuggestedAuthTier string   `json:"suggested_auth_tier"`
	Overridden        bool     `json:"overridden,omitempty"` // a stronger OpenCode file replaces this entry
	OwnAccess         string   `json:"-"`                    // see scanner.DiscoveredServer
	Options           []string `json:"-"`
	ShimRepo          string   `json:"-"`
	ShimServer        string   `json:"-"`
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

	// The health check needs these two by themselves. The texts above have them already.
	InTheWay string `json:"-"` // what the user has to do before MCPScope can write its files, or ""
	Again    string `json:"-"` // the command that connects the folder, or connects it again to repair it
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

	// 2. Look at the folder that the caller names, or at every connected one.
	c := &computer{m: opts.Manifest, globals: rep.GlobalSources, codexHome: codexHome}
	if c.m == nil {
		c.m = &manifest.Manifest{SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker()}
	}
	c.claude = append(c.claude, readClaudeSettings(filepath.Join(home, ".claude.json")))
	if alt := filepath.Join(claudeDir, ".claude.json"); alt != c.claude[0].path {
		c.claude = append(c.claude, readClaudeSettings(alt))
	}
	if raw, err := os.ReadFile(filepath.Join(codexHome, "config.toml")); err == nil {
		if trust, err := ReadCodexTrust(string(raw)); err == nil {
			c.trust = trust
		}
	}
	if strings.TrimSpace(opts.RepoPath) != "" {
		path, err := manifest.ExpandHome(opts.RepoPath)
		if err != nil {
			return nil, err
		}
		if path, err = filepath.Abs(path); err != nil {
			return nil, err
		}
		path = realPath(path)
		if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
			return nil, fmt.Errorf("%s is not a folder that can be read", words.Path(path))
		}
		if slug, repo := connectedAt(c.m, path); slug != "" {
			rep.Repos = append(rep.Repos, c.review(slug, realPath(repo.Path), true))
		} else {
			rep.Repos = append(rep.Repos, c.review(filepath.Base(path), path, false))
		}
	} else {
		for _, slug := range slices.Sorted(maps.Keys(c.m.Repos)) {
			path := realPath(c.m.Repos[slug].Path)
			if _, err := os.Stat(path); err == nil {
				rep.Repos = append(rep.Repos, c.review(slug, path, true))
			}
		}
	}

	// 3. Compute summary counts.
	for _, repo := range rep.Repos {
		rep.Conflicts = append(rep.Conflicts, repo.Conflicts...)
	}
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
			OwnAccess:         s.OwnAccess,
			Options:           s.Options,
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

// mcpEntriesDigest fingerprints only the MCP server entries of a global config.
// It returns "" when they cannot be read, and the plan then uses the file hash.
func mcpEntriesDigest(path, format string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	entries, err := scanner.Entries(format, raw)
	if err != nil {
		return ""
	}
	return jsonDigest(entries)
}

func jsonDigest(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// CodexTrust holds how much Codex trusts each folder that it knows. It ignores the settings in a
// folder that it does not trust.
type CodexTrust map[string]string

// ReadCodexTrust reads the levels from the global settings of Codex.
func ReadCodexTrust(settings string) (CodexTrust, error) {
	doc, err := toml.Parse(settings)
	trust := CodexTrust{}
	projects, _ := doc["projects"].(map[string]any)
	for dir, entry := range projects {
		project, _ := entry.(map[string]any)
		trust[dir], _ = project["trust_level"].(string)
	}
	return trust, err
}

// Trusts reports whether Codex uses the settings in dir. A linked worktree follows its main folder
// unless it has a level of its own.
func (t CodexTrust) Trusts(main, dir string) bool {
	level := t[dir]
	if level == "" {
		level = t[main]
	}
	return level == "trusted"
}
