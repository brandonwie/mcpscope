package migrate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// ErrTakeoverRequired signals that untracked foreign/existing stubs exist and explicit opt-in is required.
var ErrTakeoverRequired = errors.New("existing untracked or foreign-managed stubs require --takeover-foreign (or use --shadow for read-only tracking)")

// ErrPlanChanged signals that a config file changed between review and adoption.
var ErrPlanChanged = errors.New("repository configs changed since plan review (--plan-sha mismatch); re-audit before adopting")

// AdoptOptions controls transactional repo adoption into MCPScope.
type AdoptOptions struct {
	ManifestPath        string
	StateDir            string
	RepoPath            string
	Slug                string
	Vendors             []string
	Servers             []string
	ClaudeLocalFallback bool
	FromConfig          string
	PlanSHA256          string
	TakeoverForeign     bool
	PruneGlobal         bool
	ShadowOnly          bool     // registers repo with vendors=[] (Track Only — zero repo writes)
	Confirm             []string // risk codes that the user accepted
	DryRun              bool
	HomeDir             string
	ClaudeConfigDir     string
	CodexHome           string
}

// AdoptReport summarizes a planned or executed adoption transaction.
type AdoptReport struct {
	Mode                 string           `json:"mode"` // "dry_run" | "track_only" | "adopted"
	Slug                 string           `json:"slug"`
	RepoPath             string           `json:"repo_path"`
	PlanSHA256           string           `json:"plan_sha256"`
	BackupID             string           `json:"backup_id"`
	AdoptedServers       []string         `json:"adopted_servers"`
	PreservedDirect      []string         `json:"preserved_direct"`
	SkippedSecretServers []string         `json:"skipped_secret_servers"`
	TrackedSkipped       []string         `json:"-"`
	PrunedGlobal         []string         `json:"pruned_global"`
	Risks                []Risk           `json:"risks,omitempty"`
	Render               *renderer.Report `json:"-"`
	Audit                *audit.RepoAudit `json:"-"`
}

// Risk is an effect beyond the adopted repo that the user must accept by name.
type Risk struct {
	Code    string `json:"code"` // "worktree" | "untrack" | "prune"
	Message string `json:"message"`
}

// ErrNeedsConfirmation reports risks that --confirm did not name.
var ErrNeedsConfirmation = errors.New("needs confirmation")

func adoptRisks(ra audit.RepoAudit, m *manifest.Manifest, slug string, opts AdoptOptions) []Risk {
	var risks []Risk
	if ra.WorktreeOf != "" {
		risks = append(risks, Risk{"worktree", fmt.Sprintf("%s is a worktree of %q, and MCPScope already keeps its configs up to date. This registers it as a second, separate repo.", filepath.Base(ra.RepoPath), ra.WorktreeOf)})
	}
	if opts.ShadowOnly && len(m.Repos[slug].Vendors) > 0 {
		risks = append(risks, Risk{"untrack", fmt.Sprintf("MCPScope stops updating the config files of %q. The current files stay and can go stale.", slug)})
	}
	if opts.PruneGlobal && !opts.ShadowOnly {
		var entries []string
		for _, c := range ra.Conflicts {
			if c.Code == "global_direct_shadows_or_duplicates" {
				entries = append(entries, fmt.Sprintf("%s from %s", c.Server, manifest.ContractHome(c.GlobalConfigPath)))
			}
		}
		if len(entries) > 0 {
			risks = append(risks, Risk{"prune", "This removes " + strings.Join(entries, ", ") + ". Every repo that MCPScope does not manage loses it too."})
		}
	}
	return risks
}

func unconfirmed(risks []Risk, confirm []string) error {
	var codes, lines []string
	for _, r := range risks {
		if !containsStr(confirm, r.Code) {
			codes = append(codes, r.Code)
			lines = append(lines, r.Message)
		}
	}
	if len(codes) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s To proceed, add --confirm %s", ErrNeedsConfirmation, strings.Join(lines, " "), strings.Join(codes, ","))
}

// Adopt executes a safe, backed-up migration from existing direct MCP configs to MCPScope.
// Git-tracked files are NEVER mutated; unadopted servers (Slack, stdio with env, inline secrets)
// are preserved intact via Claude passthrough JSON and Codex TOML table preservation; any render
// refusal or error triggers automatic rollback from the backup bundle.
func Adopt(opts AdoptOptions) (*AdoptReport, error) {
	if opts.ManifestPath == "" {
		opts.ManifestPath = manifest.DefaultManifestPath()
	}
	if opts.StateDir == "" {
		opts.StateDir = manifest.DefaultStateDir()
	}
	if opts.DryRun { // taking the lock would create a file
		return adopt(opts)
	}
	var rep *AdoptReport
	err := manifest.WithLock(opts.ManifestPath, func() (err error) {
		rep, err = adopt(opts)
		return err
	})
	return rep, err
}

// adopt does the work of Adopt. Unless it is a dry run, the caller holds the manifest lock.
func adopt(opts AdoptOptions) (*AdoptReport, error) {
	expRepo, err := manifest.ExpandHome(opts.RepoPath)
	if err != nil {
		return nil, err
	}
	absRepo, err := filepath.Abs(expRepo)
	if err != nil {
		return nil, err
	}
	if realP, err := filepath.EvalSymlinks(absRepo); err == nil {
		absRepo = realP
	}
	if fi, err := os.Stat(absRepo); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("repo path %s is not a readable directory", absRepo)
	}

	m, err := manifest.Load(opts.ManifestPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			m = &manifest.Manifest{
				SchemaVersion: manifest.SchemaVersion,
				Broker:        manifest.DefaultBroker(),
				Servers:       map[string]manifest.ServerConfig{},
				Repos:         map[string]manifest.RepoConfig{},
			}
		} else {
			return nil, err
		}
	}

	auditRep, err := audit.Run(audit.Options{
		RepoPath:        absRepo,
		HomeDir:         opts.HomeDir,
		ClaudeConfigDir: opts.ClaudeConfigDir,
		CodexHome:       opts.CodexHome,
		Manifest:        m,
	})
	if err != nil {
		return nil, err
	}
	if len(auditRep.Repos) == 0 {
		return nil, errors.New("audit returned no repository record")
	}
	ra := auditRep.Repos[0]

	// Enforce Review-Before-Trust plan hash if supplied.
	if opts.PlanSHA256 != "" && opts.PlanSHA256 != ra.PlanSHA256 {
		return nil, fmt.Errorf("%w (expected %s, current %s)", ErrPlanChanged, opts.PlanSHA256, ra.PlanSHA256)
	}

	slug := strings.TrimSpace(opts.Slug)
	if slug == "" {
		slug = ra.Slug
	}
	slug = sanitizeSlug(slug)

	rep := &AdoptReport{
		Slug:                 slug,
		RepoPath:             absRepo,
		PlanSHA256:           ra.PlanSHA256,
		AdoptedServers:       []string{},
		PreservedDirect:      []string{},
		SkippedSecretServers: []string{},
		TrackedSkipped:       []string{},
		PrunedGlobal:         []string{},
		Audit:                &ra,
	}

	rep.Risks = adoptRisks(ra, m, slug, opts)
	if !opts.DryRun {
		if err := unconfirmed(rep.Risks, opts.Confirm); err != nil {
			return rep, err
		}
	}

	// Collect candidate servers from --from-config (or all discovered repo sources) + --servers.
	selectedSources := []audit.ScopeSource{}
	fromAbs := ""
	if strings.TrimSpace(opts.FromConfig) != "" {
		fe, err := manifest.ExpandHome(opts.FromConfig)
		if err != nil {
			return nil, err
		}
		fromAbs, _ = filepath.Abs(fe)
		if realF, err := filepath.EvalSymlinks(fromAbs); err == nil {
			fromAbs = realF
		}
	}

	for _, src := range ra.Sources {
		if src.Scope != "repo" {
			continue
		}
		if fromAbs != "" {
			srcReal := src.ConfigPath
			if r, err := filepath.EvalSymlinks(srcReal); err == nil {
				srcReal = r
			}
			if filepath.Clean(srcReal) != filepath.Clean(fromAbs) && filepath.Clean(src.ConfigPath) != filepath.Clean(opts.FromConfig) {
				continue
			}
		}
		selectedSources = append(selectedSources, src)
	}
	if fromAbs != "" && len(selectedSources) == 0 {
		return nil, fmt.Errorf("config %s not found in audited repo %s", opts.FromConfig, absRepo)
	}

	// Track-Only (--shadow) mode: register repo with empty vendors -> zero repo file mutations!
	if opts.ShadowOnly {
		repoCfg := m.Repos[slug]
		repoCfg.Path = manifest.ContractHome(absRepo)
		if repoCfg.Worktrees == "" {
			repoCfg.Worktrees = "auto"
		}
		repoCfg.Vendors = []string{} // empty => renderer writes nothing!
		if repoCfg.Servers == nil {
			repoCfg.Servers = map[string]manifest.ServerToggle{}
		}
		for _, src := range selectedSources {
			for _, s := range src.Servers {
				if s.Disabled || s.Overridden || s.HasInlineSecrets || s.RoutesThroughSelf {
					if s.HasInlineSecrets {
						rep.SkippedSecretServers = append(rep.SkippedSecretServers, s.Name)
					}
					continue
				}
				if s.Transport == "http" && s.SuggestedAuthTier == "broker" {
					if existing, ok := m.Servers[s.Name]; ok {
						if !urlsEquivalent(existing.URL, s.URL) {
							rep.PreservedDirect = append(rep.PreservedDirect, s.Name+" (catalog URL mismatch)")
							continue
						}
					} else {
						m.Servers[s.Name] = manifest.ServerConfig{
							Transport: "http",
							URL:       s.URL,
							BrokerID:  s.Name,
							AuthTier:  "broker",
						}
					}
					repoCfg.Servers[s.Name] = manifest.ServerToggle{Enabled: true}
					rep.AdoptedServers = append(rep.AdoptedServers, s.Name)
				}
			}
		}
		m.Repos[slug] = repoCfg
		rep.Mode = "track_only"
		if !opts.DryRun {
			if err := manifest.Save(opts.ManifestPath, m); err != nil {
				return nil, err
			}
		} else {
			rep.Mode = "dry_run"
		}
		return rep, nil
	}

	// Active adoption preflight: check takeover requirement on existing untracked/foreign stubs.
	if ra.RequiresTakeover && !opts.TakeoverForeign {
		return rep, ErrTakeoverRequired
	}

	vendors := opts.Vendors
	if len(vendors) == 0 {
		vendors = []string{"claude", "codex", "agy", "opencode"}
	}
	// Filter out any vendor whose target stub is git-tracked (NEVER mutate shared team files!).
	writableVendors := make([]string, 0, len(vendors))
	for _, v := range vendors {
		stubRel := stubRelForVendor(v)
		if stubRel != "" && renderer.IsGitTracked(absRepo, stubRel) && !(v == "claude" && opts.ClaudeLocalFallback) {
			if v == "claude" {
				return rep, errors.New("refused_tracked: .mcp.json is tracked, use --claude-local-fallback to opt in")
			}
			rep.TrackedSkipped = append(rep.TrackedSkipped, filepath.Join(absRepo, stubRel))
			continue
		}
		writableVendors = append(writableVendors, v)
	}
	sort.Strings(writableVendors)

	// Decide which brokered remote servers to adopt into manifest (all other servers stay preserved verbatim!).
	adoptedSet := map[string]bool{}
	foundIn := map[string][]string{} // vendors whose own config had the server
	for _, sn := range opts.Servers {
		sn = strings.TrimSpace(sn)
		if sn == "" {
			continue
		}
		if _, ok := m.Servers[sn]; !ok {
			return nil, fmt.Errorf("unknown server %q in manifest catalog", sn)
		}
		adoptedSet[sn] = true
	}
	for _, src := range selectedSources {
		for _, s := range src.Servers {
			if s.Disabled || s.Overridden || s.RoutesThroughSelf {
				continue
			}
			if s.Name == manifest.GatewayServerName && !opts.ShadowOnly {
				return nil, fmt.Errorf("repository already defines a non-brokered server named %q (reserved for MCPScope Plane B gateway); rename it before adopting or use --shadow", manifest.GatewayServerName)
			}
			if s.HasInlineSecrets {
				rep.SkippedSecretServers = append(rep.SkippedSecretServers, s.Name)
				rep.PreservedDirect = append(rep.PreservedDirect, s.Name)
				continue
			}
			if s.Transport == "http" && s.SuggestedAuthTier == "broker" {
				if existing, ok := m.Servers[s.Name]; ok {
					if !urlsEquivalent(existing.URL, s.URL) {
						rep.PreservedDirect = append(rep.PreservedDirect, s.Name+" (catalog URL mismatch)")
						continue
					}
				} else {
					m.Servers[s.Name] = manifest.ServerConfig{
						Transport: "http",
						URL:       s.URL,
						BrokerID:  s.Name,
						AuthTier:  "broker",
					}
				}
				adoptedSet[s.Name] = true
				foundIn[s.Name] = append(foundIn[s.Name], src.Vendor)
			} else {
				// Local stdio and vendor_managed (e.g. Slack) stay direct/preserved untouched!
				rep.PreservedDirect = append(rep.PreservedDirect, s.Name)
			}
		}
	}
	for name := range adoptedSet {
		rep.AdoptedServers = append(rep.AdoptedServers, name)
	}
	sort.Strings(rep.AdoptedServers)
	sort.Strings(rep.PreservedDirect)
	sort.Strings(rep.SkippedSecretServers)

	if opts.DryRun {
		rep.Mode = "dry_run"
		return rep, nil
	}

	// 1. Create verified backup bundle BEFORE touching a single file!
	backupID := newBackupID(slug)
	bundleDir := filepath.Join(backupsRoot(opts.StateDir), backupID)
	if err := os.MkdirAll(bundleDir, 0o700); err != nil {
		return nil, fmt.Errorf("create backup bundle: %w", err)
	}
	rec := &BackupRecord{
		SchemaVersion: 1,
		ID:            backupID,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
		RepoSlug:      slug,
		RepoPath:      absRepo,
		ManifestPath:  opts.ManifestPath,
		PlanSHA256:    ra.PlanSHA256,
		Items:         []BackedUpItem{},
		CreatedPaths:  []string{},
	}

	// Snapshot manifest first.
	if err := rec.capture(bundleDir, "manifest", "", opts.ManifestPath); err != nil {
		return nil, err
	}

	claudeDir := opts.ClaudeConfigDir
	if claudeDir == "" && os.Getenv("CLAUDE_CONFIG_DIR") == "" {
		claudeDir = opts.HomeDir
	}
	if err := snapshotRepo(bundleDir, rec, opts.StateDir, slug, absRepo, writableVendors, opts.ClaudeLocalFallback, claudeDir); err != nil {
		return nil, err
	}

	// Snapshot global configs if --prune-global is requested.
	var globalPrunePaths []string
	if opts.PruneGlobal && len(adoptedSet) > 0 {
		for _, c := range ra.Conflicts {
			if (c.Code == "global_direct_shadows_or_duplicates" || c.Code == "claude_project_entry_shadows") && c.GlobalConfigPath != "" {
				if !containsStr(globalPrunePaths, c.GlobalConfigPath) {
					globalPrunePaths = append(globalPrunePaths, c.GlobalConfigPath)
					if err := rec.capture(bundleDir, "global_config", c.Vendor, c.GlobalConfigPath); err != nil {
						return nil, err
					}
				}
			}
		}
	}

	if err := rec.prepare(bundleDir); err != nil {
		return nil, err
	}

	rollback := func(cause error) (*AdoptReport, error) {
		return rep, rollbackError(opts.StateDir, backupID, cause)
	}

	// 4. Prune global conflicting entries if explicitly requested (--prune-global).
	if opts.PruneGlobal && len(adoptedSet) > 0 {
		for _, gp := range globalPrunePaths {
			pruned, err := pruneGlobalFile(gp, absRepo, adoptedSet, m)
			if err != nil {
				return rollback(err)
			}
			rep.PrunedGlobal = append(rep.PrunedGlobal, pruned...)
		}
	}

	// 5. Update manifest & render repo + linked worktrees.
	repoCfg := m.Repos[slug]
	repoCfg.Path = manifest.ContractHome(absRepo)
	repoCfg.ClaudeLocalFallback = opts.ClaudeLocalFallback
	if repoCfg.Worktrees == "" {
		repoCfg.Worktrees = "auto"
	}
	hadVendors := repoCfg.Vendors
	repoCfg.Vendors = writableVendors
	if repoCfg.Servers == nil {
		repoCfg.Servers = map[string]manifest.ServerToggle{}
	}
	for name := range adoptedSet {
		repoCfg.Servers[name] = manifest.ServerToggle{Enabled: true}
	}
	openServersToVendors(m, repoCfg, hadVendors, foundIn)
	m.Repos[slug] = repoCfg

	if err := manifest.Save(opts.ManifestPath, m); err != nil {
		return rollback(err)
	}
	renderRep, err := renderer.Render(m, renderer.Options{RepoFilter: slug, EnsureExclude: true, StateDir: opts.StateDir, ClaudeConfigDir: claudeDir, Takeover: opts.TakeoverForeign})
	if err != nil {
		return rollback(err)
	}
	if renderRep.Refused {
		rep.Render = renderRep
		return rollback(errors.New("renderer refused one or more target paths"))
	}

	if err := rec.complete(bundleDir); err != nil {
		return rollback(err)
	}
	rep.Mode = "adopted"
	rep.BackupID = backupID
	rep.Render = renderRep
	return rep, nil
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
		list := append([]string(nil), srv.Vendors...)
		for _, v := range repo.Vendors {
			if !srv.AllowsVendor(v) && (containsStr(foundIn[name], v) || (openToAll && !containsStr(had, v))) {
				list = append(list, v)
			}
		}
		if len(list) != len(srv.Vendors) {
			sort.Strings(list)
			srv.Vendors = list
			m.Servers[name] = srv
		}
	}
}

// rollbackError undoes a transaction that failed with cause. Its caller holds the manifest
// lock, which Restore would wait for, so it restores directly.
func rollbackError(stateDir, id string, cause error) error {
	rec, err := readReceipt(stateDir, id)
	if err == nil {
		_, err = restoreLocked(stateDir, id, rec)
	}
	if err != nil {
		return errors.Join(cause, fmt.Errorf("rollback failed (backup %s): %w", id, err))
	}
	return fmt.Errorf("rolled back (backup %s): %w", id, cause)
}

func pruneGlobalFile(path, repoAbs string, adoptedSet map[string]bool, m *manifest.Manifest) ([]string, error) {
	adoptedURLs := map[string]bool{}
	for name := range adoptedSet {
		if sc, ok := m.Servers[name]; ok && sc.Transport == "http" {
			if canon, err := manifest.CanonicalUpstreamURL(sc.URL); err == nil {
				adoptedURLs[canon] = true
			}
		}
	}

	if strings.HasSuffix(path, ".toml") {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		servers, _ := scanner.ParseCodexTOMLServers(string(raw))
		dropNames := map[string]bool{}
		for _, s := range servers {
			if adoptedSet[s.Name] {
				dropNames[s.Name] = true
				continue
			}
			if s.Transport == "http" {
				if canon, err := manifest.CanonicalUpstreamURL(s.URL); err == nil && adoptedURLs[canon] {
					dropNames[s.Name] = true
				}
			}
		}
		if len(dropNames) == 0 {
			return nil, nil
		}
		updated, err := renderer.RemoveCodexServers(string(raw), dropNames)
		if err != nil {
			return nil, err
		}
		if err := writePrivateFile(path, []byte(updated), 0600); err != nil {
			return nil, err
		}
		var pruned []string
		for k := range dropNames {
			pruned = append(pruned, fmt.Sprintf("%s:%s", path, k))
		}
		sort.Strings(pruned)
		return pruned, nil
	}

	// JSON global config (~/.claude.json or ~/.gemini/antigravity/mcp_config.json)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	pruned := []string{}
	pruneMap := func(ms map[string]any, label string) {
		for k, v := range ms {
			if adoptedSet[k] {
				delete(ms, k)
				pruned = append(pruned, label+":"+k)
				continue
			}
			if obj, ok := v.(map[string]any); ok {
				for _, field := range []string{"url", "serverUrl"} {
					if u, ok := obj[field].(string); ok {
						if canon, err := manifest.CanonicalUpstreamURL(u); err == nil && adoptedURLs[canon] {
							delete(ms, k)
							pruned = append(pruned, label+":"+k)
							break
						}
					}
				}
			}
		}
	}
	if ms, ok := doc["mcpServers"].(map[string]any); ok {
		pruneMap(ms, path)
	}
	if projects, ok := doc["projects"].(map[string]any); ok {
		if proj, ok := projects[repoAbs].(map[string]any); ok {
			if pms, ok := proj["mcpServers"].(map[string]any); ok {
				pruneMap(pms, path+"#project")
			}
		}
	}
	if len(pruned) > 0 {
		var buf strings.Builder
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(doc); err != nil {
			return nil, err
		}
		if err := writePrivateFile(path, []byte(buf.String()), 0o600); err != nil {
			return nil, err
		}
	}
	sort.Strings(pruned)
	return pruned, nil
}

func stubRelForVendor(v string) string {
	switch v {
	case "claude":
		return ".mcp.json"
	case "codex":
		return ".codex/config.toml"
	case "agy":
		return filepath.Join(".agents", "plugins", "mcpscope-repo")
	case "opencode":
		return renderer.OpenCodeConfigRel
	default:
		return ""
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

func containsStr(slice []string, s string) bool {
	for _, x := range slice {
		if x == s {
			return true
		}
	}
	return false
}

func sanitizeSlug(s string) string {
	out := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			return r
		}
		return '-'
	}, strings.ToLower(strings.TrimSpace(s)))
	out = strings.Trim(out, "-._")
	if out == "" {
		return "repo"
	}
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}
