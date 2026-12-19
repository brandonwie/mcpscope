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
	ManifestPath    string
	StateDir        string
	RepoPath        string
	Slug            string
	Vendors         []string
	Servers         []string
	Mount           string // "" (inherit default_mount) | "local_stub" | "central"
	FromConfig      string
	PlanSHA256      string
	TakeoverForeign bool
	PruneGlobal     bool
	ShadowOnly      bool // registers repo with vendors=[] (Track Only — zero repo writes)
	DryRun          bool
	HomeDir         string
	ClaudeConfigDir string
	CodexHome       string
}

// AdoptReport summarizes a planned or executed adoption transaction.
type AdoptReport struct {
	Mode                 string           `json:"mode"` // "dry_run" | "track_only" | "adopted"
	Slug                 string           `json:"slug"`
	RepoPath             string           `json:"repo_path"`
	Mount                string           `json:"mount,omitempty"`
	PlanSHA256           string           `json:"plan_sha256"`
	BackupID             string           `json:"backup_id,omitempty"`
	AdoptedServers       []string         `json:"adopted_servers"`
	PreservedDirect      []string         `json:"preserved_direct,omitempty"`
	SkippedSecretServers []string         `json:"skipped_secret_servers,omitempty"`
	TrackedSkipped       []string         `json:"tracked_skipped,omitempty"`
	PrunedGlobal         []string         `json:"pruned_global,omitempty"`
	Render               *renderer.Report `json:"render,omitempty"`
	Audit                *audit.RepoAudit `json:"audit,omitempty"`
}

// Adopt executes a safe, backed-up migration from existing direct MCP configs to MCPScope.
// Git-tracked files are NEVER mutated; unadopted servers (Slack, stdio with env, inline secrets)
// are preserved intact via Claude passthrough JSON and Codex TOML table preservation; any render
// refusal or error triggers automatic rollback from the backup bundle.
func Adopt(opts AdoptOptions) (*AdoptReport, error) {
	if opts.Mount != "" && opts.Mount != "local_stub" && opts.Mount != "central" {
		return nil, fmt.Errorf("invalid mount mode %q (expected local_stub or central)", opts.Mount)
	}
	if opts.ManifestPath == "" {
		opts.ManifestPath = manifest.DefaultManifestPath()
	}
	if opts.StateDir == "" {
		opts.StateDir = manifest.DefaultStateDir()
	}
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
		if opts.Mount != "" {
			repoCfg.Mount = opts.Mount
		}
		if repoCfg.Worktrees == "" {
			repoCfg.Worktrees = "auto"
		}
		repoCfg.Vendors = []string{} // empty => renderer writes nothing!
		if repoCfg.Servers == nil {
			repoCfg.Servers = map[string]manifest.ServerToggle{}
		}
		for _, src := range selectedSources {
			for _, s := range src.Servers {
				if s.Disabled || s.HasInlineSecrets || s.RoutesThroughSelf {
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
		rep.Mount = m.EffectiveMount(repoCfg)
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
		vendors = []string{"claude", "codex", "agy"}
	}
	// Filter out any vendor whose target stub is git-tracked (NEVER mutate shared team files!).
	writableVendors := make([]string, 0, len(vendors))
	for _, v := range vendors {
		stubRel := stubRelForVendor(v)
		if stubRel != "" && renderer.IsGitTracked(absRepo, stubRel) {
			rep.TrackedSkipped = append(rep.TrackedSkipped, filepath.Join(absRepo, stubRel))
			continue
		}
		writableVendors = append(writableVendors, v)
	}
	sort.Strings(writableVendors)

	// Decide which brokered remote servers to adopt into manifest (all other servers stay preserved verbatim!).
	adoptedSet := map[string]bool{}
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
			if s.Disabled || s.RoutesThroughSelf {
				continue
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

	backupTarget := func(kind, vendor, p string) error {
		item, err := snapshotPath(bundleDir, kind, vendor, p)
		if err != nil {
			return err
		}
		rec.Items = append(rec.Items, item)
		return nil
	}

	// Snapshot manifest first.
	if err := backupTarget("manifest", "", opts.ManifestPath); err != nil {
		return nil, err
	}

	// Capture existing Claude & Codex raw configs so unadopted entries are preserved verbatim!
	claudeOrigRaw, _ := os.ReadFile(filepath.Join(absRepo, ".mcp.json"))
	codexOrigRaw, _ := os.ReadFile(filepath.Join(absRepo, ".codex", "config.toml"))

	// Snapshot every repo + linked-worktree stub that we may replace.
	roots := append([]string{absRepo}, renderer.LinkedWorktrees(absRepo)...)
	for _, r := range roots {
		for _, v := range writableVendors {
			stubRel := stubRelForVendor(v)
			stubAbs := filepath.Join(r, stubRel)
			if err := backupTarget("repo_stub", v, stubAbs); err != nil {
				return nil, err
			}
			// For AGY takeover, also back up B3 sibling plugin if present so renderAgy won't refuse.
			if v == "agy" && opts.TakeoverForeign {
				b3Agy := filepath.Join(r, ".agents", "plugins", "b3-repo-mcp")
				if _, err := os.Lstat(b3Agy); err == nil {
					if err := backupTarget("foreign_plugin", "agy", b3Agy); err != nil {
						return nil, err
					}
				}
			}
		}
	}

	// Snapshot global configs if --prune-global is requested.
	var globalPrunePaths []string
	if opts.PruneGlobal && len(adoptedSet) > 0 {
		for _, c := range ra.Conflicts {
			if (c.Code == "global_direct_shadows_or_duplicates" || c.Code == "claude_project_entry_shadows") && c.GlobalConfigPath != "" {
				if !containsStr(globalPrunePaths, c.GlobalConfigPath) {
					globalPrunePaths = append(globalPrunePaths, c.GlobalConfigPath)
					if err := backupTarget("global_config", c.Vendor, c.GlobalConfigPath); err != nil {
						return nil, err
					}
				}
			}
		}
	}

	candidateRepo := m.Repos[slug]
	if opts.Mount != "" {
		candidateRepo.Mount = opts.Mount
	}
	payloadDir, _ := renderer.PayloadRoot(m, slug, candidateRepo, absRepo)
	if _, err := os.Stat(payloadDir); errors.Is(err, os.ErrNotExist) {
		rec.CreatedPaths = append(rec.CreatedPaths, payloadDir)
	}
	if err := saveReceipt(bundleDir, rec); err != nil {
		return nil, err
	}

	rollback := func(cause error) (*AdoptReport, error) {
		_, _ = Restore(opts.StateDir, backupID)
		return rep, fmt.Errorf("adopt rolled back (backup %s): %w", backupID, cause)
	}

	// 2. Seed unadopted passthrough preservation for Claude & Codex before replacing stubs.
	if len(claudeOrigRaw) > 0 {
		if err := writeClaudePassthrough(payloadDir, claudeOrigRaw, adoptedSet); err != nil {
			return rollback(err)
		}
	}
	if len(codexOrigRaw) > 0 {
		codexPayload := filepath.Join(payloadDir, "codex", "config.toml")
		// Strip B3 header markers from seeded copy so mergeCodexTOML preserves all non-adopted tables cleanly.
		cleaned := stripForeignHeaderComments(string(codexOrigRaw))
		if err := writePrivateFile(codexPayload, []byte(cleaned), 0o600); err != nil {
			return rollback(err)
		}
	}

	// 3. Remove backed-up untracked foreign/user stubs so renderer can materialize clean mcpscope stubs.
	if opts.TakeoverForeign {
		for _, item := range rec.Items {
			if (item.Kind == "repo_stub" || item.Kind == "foreign_plugin") && item.EntryType != "absent" {
				if err := os.RemoveAll(item.OriginalPath); err != nil {
					return rollback(err)
				}
			}
		}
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
	if opts.Mount != "" {
		repoCfg.Mount = opts.Mount
	}
	if repoCfg.Worktrees == "" {
		repoCfg.Worktrees = "auto"
	}
	repoCfg.Vendors = writableVendors
	if repoCfg.Servers == nil {
		repoCfg.Servers = map[string]manifest.ServerToggle{}
	}
	for name := range adoptedSet {
		repoCfg.Servers[name] = manifest.ServerToggle{Enabled: true}
	}
	m.Repos[slug] = repoCfg
	rep.Mount = m.EffectiveMount(repoCfg)

	if err := manifest.Save(opts.ManifestPath, m); err != nil {
		return rollback(err)
	}
	renderRep, err := renderer.Render(m, renderer.Options{RepoFilter: slug, EnsureExclude: true})
	if err != nil {
		return rollback(err)
	}
	if renderRep.Refused {
		rep.Render = renderRep
		return rollback(errors.New("renderer refused one or more target paths"))
	}

	rep.Mode = "adopted"
	rep.BackupID = backupID
	rep.Render = renderRep
	return rep, nil
}

func writeClaudePassthrough(payloadDir string, origRaw []byte, adoptedSet map[string]bool) error {
	var doc map[string]any
	if err := json.Unmarshal(origRaw, &doc); err != nil {
		return nil
	}
	ms, ok := doc["mcpServers"].(map[string]any)
	if !ok {
		return nil
	}
	keep := map[string]any{}
	for k, v := range ms {
		if !adoptedSet[k] {
			keep[k] = v
		}
	}
	if len(keep) == 0 {
		return nil
	}
	encoded, err := json.MarshalIndent(keep, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	return writePrivateFile(filepath.Join(payloadDir, "claude.passthrough.json"), encoded, 0o600)
}

func stripForeignHeaderComments(tomlText string) string {
	var lines []string
	for _, line := range strings.Split(tomlText, "\n") {
		tr := strings.TrimSpace(line)
		if strings.HasPrefix(tr, "# b3-managed-mcp-ids-v1:") || strings.HasPrefix(tr, "# b3-generated") {
			continue
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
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
		var outLines []string
		skipping := false
		for _, line := range strings.Split(string(raw), "\n") {
			tr := strings.TrimSpace(line)
			if strings.HasPrefix(tr, "[") && strings.HasSuffix(tr, "]") {
				hdr := strings.TrimSpace(tr[1 : len(tr)-1])
				skipping = false
				if strings.HasPrefix(hdr, "mcp_servers.") {
					rootID := strings.Trim(strings.SplitN(strings.TrimPrefix(hdr, "mcp_servers."), ".", 2)[0], `"' `)
					if dropNames[rootID] {
						skipping = true
						continue
					}
				}
			}
			if !skipping {
				outLines = append(outLines, line)
			}
		}
		if err := writePrivateFile(path, []byte(strings.Join(outLines, "\n")), 0o600); err != nil {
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
	if err := json.Unmarshal(raw, &doc); err != nil {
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
		out, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return nil, err
		}
		out = append(out, '\n')
		if err := writePrivateFile(path, out, 0o600); err != nil {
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
		return ".codex"
	case "agy":
		return filepath.Join(".agents", "plugins", "mcpscope-repo")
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
