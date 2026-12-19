package renderer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

const (
	codexOwnedMarkerPrefix = "# mcpscope-managed-mcp-ids-v1: "
	codexGeneratedNote     = "# mcpscope-generated: managed by mcpscope; unrelated tables are preserved."
	agyPluginName          = "mcpscope-repo"
)

// Options controls rendering behavior.
type Options struct {
	DryRun        bool
	CheckOnly     bool
	RepoFilter    string
	EnsureExclude bool // automatically add untracked .local/mcpscope and stubs to .git/info/exclude
}

// Action records one planned or executed file/symlink change.
type Action struct {
	Repo   string `json:"repo"`
	Vendor string `json:"vendor"`
	Path   string `json:"path"`
	Status string `json:"status"` // "unchanged" | "updated" | "would_update" | "drift" | "refused_foreign" | "refused_tracked" | "skipped_missing"
	Detail string `json:"detail,omitempty"`
}

// Report summarizes a Render invocation.
type Report struct {
	Actions []Action `json:"actions"`
	Drifted bool     `json:"drifted"`
	Refused bool     `json:"refused"`
}

// Render reconciles per-repo and linked-worktree configs for Claude Code, Codex CLI, and AGY.
func Render(m *manifest.Manifest, opts Options) (*Report, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	localToken := loadLocalToken(m.Broker.LocalTokenFile)
	report := &Report{Actions: []Action{}}

	slugs := make([]string, 0, len(m.Repos))
	for slug := range m.Repos {
		if opts.RepoFilter != "" && opts.RepoFilter != slug {
			continue
		}
		slugs = append(slugs, slug)
	}
	sort.Strings(slugs)

	for _, slug := range slugs {
		repo := m.Repos[slug]
		repoAbs, err := manifest.ExpandHome(repo.Path)
		if err != nil {
			return nil, err
		}
		if fi, err := os.Stat(repoAbs); err != nil || !fi.IsDir() {
			report.Actions = append(report.Actions, Action{
				Repo:   slug,
				Vendor: "all",
				Path:   repoAbs,
				Status: "skipped_missing",
				Detail: "repository directory not found on this host",
			})
			continue
		}
		if realPath, err := filepath.EvalSymlinks(repoAbs); err == nil {
			repoAbs = realPath
		}

		// Collect linked git worktrees so Codex (which stops at wt/.git) and AGY
		// receive stubs in every active worktree automatically.
		worktrees := []string{}
		if repo.Worktrees != "none" {
			worktrees = linkedWorktrees(repoAbs)
		}

		for _, vendor := range repo.Vendors {
			switch vendor {
			case "claude":
				renderClaude(m, slug, repo, repoAbs, worktrees, localToken, opts, report)
			case "codex":
				renderCodex(m, slug, repo, repoAbs, worktrees, localToken, opts, report)
			case "agy":
				renderAgy(m, slug, repo, repoAbs, worktrees, localToken, opts, report)
			}
		}
	}

	return report, nil
}

func enabledServersForVendor(m *manifest.Manifest, repo manifest.RepoConfig, vendor string) ([]string, map[string]manifest.ServerConfig) {
	out := map[string]manifest.ServerConfig{}
	var names []string
	for name, toggle := range repo.Servers {
		if !toggle.Enabled {
			continue
		}
		srv, ok := m.Servers[name]
		if !ok || !srv.AllowsVendor(vendor) {
			continue
		}
		// vendor_managed servers (e.g. Slack) are intentionally NOT proxied through mcpproxy-go;
		// they are skipped here unless declared directly by the user outside mcpscope.
		if srv.Transport == "http" && srv.EffectiveAuthTier() == "vendor_managed" {
			continue
		}
		out[name] = srv
		names = append(names, name)
	}
	sort.Strings(names)
	return names, out
}

// PayloadRoot returns the rendered payload directory for a repo and whether centralized mode is active.
func PayloadRoot(m *manifest.Manifest, slug string, repo manifest.RepoConfig, repoAbs string) (string, bool) {
	if m.EffectiveMount(repo) == "central" {
		return manifest.CentralRenderedDir(slug), true
	}
	return filepath.Join(repoAbs, ".local", "mcpscope"), false
}

func renderClaude(m *manifest.Manifest, slug string, repo manifest.RepoConfig, repoAbs string, worktrees []string, localToken string, opts Options, report *Report) {
	names, srvs := enabledServersForVendor(m, repo, "claude")
	payloadDir, isCentral := PayloadRoot(m, slug, repo, repoAbs)
	mcpServers := map[string]any{}
	// Merge unadopted passthrough entries (e.g., Slack, local stdio with env, or inline-secret servers)
	// saved during `mcpscope adopt` so adoption NEVER drops existing non-brokered servers!
	passthroughPath := filepath.Join(payloadDir, "claude.passthrough.json")
	if rawPT, err := os.ReadFile(passthroughPath); err == nil {
		var pt map[string]any
		if json.Unmarshal(rawPT, &pt) == nil {
			for k, v := range pt {
				mcpServers[k] = v
			}
		}
	}
	for _, name := range names {
		srv := srvs[name]
		if srv.Transport == "http" {
			entry := map[string]any{
				"type": "http",
				"url":  m.BrokerEndpointURL(name, srv),
			}
			if localToken != "" {
				entry["headers"] = map[string]string{"Authorization": "Bearer " + localToken}
			}
			mcpServers[name] = entry
		} else {
			cmd, args, env := expandStdio(srv)
			entry := map[string]any{
				"command": cmd,
				"args":    args,
			}
			if len(env) > 0 {
				entry["env"] = env
			}
			mcpServers[name] = entry
		}
	}
	doc := map[string]any{
		"_comment":   "mcpscope-generated: do not hand-edit; edit manifest.json and run `mcpscope render`.",
		"mcpServers": mcpServers,
	}
	desired, _ := json.MarshalIndent(doc, "", "  ")
	desired = append(desired, '\n')

	payloadAbs := filepath.Join(payloadDir, "claude.mcp.json")
	payloadExclude := filepath.Join(".local", "mcpscope")
	stubTarget := filepath.Join(".local", "mcpscope", "claude.mcp.json")
	if isCentral {
		payloadExclude = ""
		stubTarget = payloadAbs
	}
	stubRel := ".mcp.json"
	stubAbs := filepath.Join(repoAbs, stubRel)

	if !checkStubSafety(repoAbs, slug, "claude", stubRel, payloadExclude, opts, report) {
		return
	}
	reconcileFile(slug, "claude", payloadAbs, desired, opts, report)
	reconcileSymlink(slug, "claude", stubAbs, stubTarget, opts, report)

	// Phase 0 live proof: Claude Code walks UP across nested <repo>/.worktrees/*
	// and merges parent .mcp.json. Only materialize stubs in EXTERNAL worktrees
	// outside repoAbs to avoid duplicate server definitions.
	for _, wt := range worktrees {
		if isPathInside(wt, repoAbs) {
			continue
		}
		wtStub := filepath.Join(wt, stubRel)
		if !checkStubSafety(wt, slug, "claude", stubRel, "", opts, report) {
			continue
		}
		reconcileSymlink(slug, "claude", wtStub, payloadAbs, opts, report)
	}
}

func renderCodex(m *manifest.Manifest, slug string, repo manifest.RepoConfig, repoAbs string, worktrees []string, localToken string, opts Options, report *Report) {
	names, srvs := enabledServersForVendor(m, repo, "codex")
	payloadDir, isCentral := PayloadRoot(m, slug, repo, repoAbs)
	codexDirAbs := filepath.Join(payloadDir, "codex")
	payloadAbs := filepath.Join(codexDirAbs, "config.toml")
	payloadExclude := filepath.Join(".local", "mcpscope")
	stubTarget := filepath.Join(".local", "mcpscope", "codex")
	if isCentral {
		payloadExclude = ""
		stubTarget = codexDirAbs
	}
	stubRel := ".codex"
	stubAbs := filepath.Join(repoAbs, stubRel)

	if !checkStubSafety(repoAbs, slug, "codex", stubRel, payloadExclude, opts, report) {
		return
	}

	existingText := ""
	if raw, err := os.ReadFile(payloadAbs); err == nil {
		existingText = string(raw)
		if fm := scanner.DetectForeignManager(payloadAbs, "", existingText); fm != "" && fm != "mcpscope" {
			report.Refused = true
			report.Actions = append(report.Actions, Action{
				Repo:   slug,
				Vendor: "codex",
				Path:   payloadAbs,
				Status: "refused_foreign",
				Detail: fmt.Sprintf("managed by %s; refusing to overwrite", fm),
			})
			return
		}
	}

	desired := mergeCodexTOML(existingText, m, names, srvs, localToken)
	reconcileFile(slug, "codex", payloadAbs, []byte(desired), opts, report)
	reconcileSymlink(slug, "codex", stubAbs, stubTarget, opts, report)

	// Phase 0 live proof: Codex STOPS at every worktree's .git boundary and
	// sees ZERO parent .codex/config.toml servers even when trusted.
	// Always materialize a .codex stub in every linked worktree.
	for _, wt := range worktrees {
		wtStub := filepath.Join(wt, stubRel)
		if !checkStubSafety(wt, slug, "codex", stubRel, "", opts, report) {
			continue
		}
		linkTarget := codexDirAbs
		if !isCentral {
			if rel, err := filepath.Rel(wt, codexDirAbs); err == nil {
				linkTarget = rel
			}
		}
		reconcileSymlink(slug, "codex", wtStub, linkTarget, opts, report)
	}
}

func renderAgy(m *manifest.Manifest, slug string, repo manifest.RepoConfig, repoAbs string, worktrees []string, localToken string, opts Options, report *Report) {
	names, srvs := enabledServersForVendor(m, repo, "agy")
	payloadDir, isCentral := PayloadRoot(m, slug, repo, repoAbs)
	payloadDirAbs := filepath.Join(payloadDir, "agy", agyPluginName)
	payloadExclude := filepath.Join(".local", "mcpscope")
	stubTarget := filepath.Join("..", "..", ".local", "mcpscope", "agy", agyPluginName)
	if isCentral {
		payloadExclude = ""
		stubTarget = payloadDirAbs
	}
	stubRel := filepath.Join(".agents", "plugins", agyPluginName)
	stubAbs := filepath.Join(repoAbs, stubRel)

	// Refuse creating a duplicate AGY plugin when B3 already owns .agents/plugins/b3-repo-mcp.
	b3AgyPlugin := filepath.Join(repoAbs, ".agents", "plugins", "b3-repo-mcp")
	if _, err := os.Lstat(b3AgyPlugin); err == nil {
		report.Refused = true
		report.Actions = append(report.Actions, Action{
			Repo:   slug,
			Vendor: "agy",
			Path:   stubAbs,
			Status: "refused_foreign",
			Detail: "repo AGY MCP is managed by b3 (.agents/plugins/b3-repo-mcp); refusing to create duplicate plugin",
		})
		return
	}

	if !checkStubSafety(repoAbs, slug, "agy", stubRel, payloadExclude, opts, report) {
		return
	}

	pluginJSON := "{\n  \"name\": \"" + agyPluginName + "\",\n  \"version\": \"0.2.0\",\n  \"description\": \"MCPScope managed per-repo MCP plugin\"\n}\n"
	mcpServers := map[string]any{}
	passthroughPath := filepath.Join(payloadDir, "claude.passthrough.json")
	if rawPT, err := os.ReadFile(passthroughPath); err == nil {
		var pt map[string]any
		if json.Unmarshal(rawPT, &pt) == nil {
			for k, v := range pt {
				mcpServers[k] = v
			}
		}
	}
	for _, name := range names {
		srv := srvs[name]
		if srv.Transport == "http" {
			entry := map[string]any{"url": m.BrokerEndpointURL(name, srv)}
			if localToken != "" {
				entry["headers"] = map[string]string{"Authorization": "Bearer " + localToken}
			}
			mcpServers[name] = entry
		} else {
			cmd, args, env := expandStdio(srv)
			entry := map[string]any{"command": cmd, "args": args}
			if len(env) > 0 {
				entry["env"] = env
			}
			mcpServers[name] = entry
		}
	}
	mcpBytes, _ := json.MarshalIndent(map[string]any{"mcpServers": mcpServers}, "", "  ")
	mcpBytes = append(mcpBytes, '\n')

	reconcileFile(slug, "agy", filepath.Join(payloadDirAbs, "plugin.json"), []byte(pluginJSON), opts, report)
	reconcileFile(slug, "agy", filepath.Join(payloadDirAbs, "mcp_config.json"), mcpBytes, opts, report)
	reconcileSymlink(slug, "agy", stubAbs, stubTarget, opts, report)

	for _, wt := range worktrees {
		wtB3 := filepath.Join(wt, ".agents", "plugins", "b3-repo-mcp")
		if _, err := os.Lstat(wtB3); err == nil {
			report.Refused = true
			report.Actions = append(report.Actions, Action{
				Repo:   slug,
				Vendor: "agy",
				Path:   filepath.Join(wt, stubRel),
				Status: "refused_foreign",
				Detail: "worktree AGY MCP is managed by b3 (.agents/plugins/b3-repo-mcp); refusing to create duplicate plugin",
			})
			continue
		}
		wtStub := filepath.Join(wt, stubRel)
		if !checkStubSafety(wt, slug, "agy", stubRel, "", opts, report) {
			continue
		}
		linkTarget := payloadDirAbs
		if !isCentral {
			if rel, err := filepath.Rel(filepath.Dir(wtStub), payloadDirAbs); err == nil {
				linkTarget = rel
			}
		}
		reconcileSymlink(slug, "agy", wtStub, linkTarget, opts, report)
	}
}

// mergeCodexTOML preserves unrelated hand-authored tables while updating owned
// [mcp_servers.<id>] blocks and retiring previously owned IDs with enabled = false.
func mergeCodexTOML(existing string, m *manifest.Manifest, activeNames []string, srvs map[string]manifest.ServerConfig, localToken string) string {
	prevOwned := map[string]bool{}
	var preservedLines []string
	activeSet := map[string]bool{}
	for _, n := range activeNames {
		activeSet[n] = true
	}

	// Parse previous ownership marker first.
	for _, line := range strings.Split(existing, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, codexOwnedMarkerPrefix) {
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, codexOwnedMarkerPrefix))
			for _, id := range strings.Split(rest, ",") {
				id = strings.TrimSpace(id)
				if id != "" {
					prevOwned[id] = true
				}
			}
		}
	}

	// Union of previously owned + currently active IDs (retired stay recorded).
	allOwned := map[string]bool{}
	for id := range prevOwned {
		allOwned[id] = true
	}
	for _, id := range activeNames {
		allOwned[id] = true
	}
	ownedList := make([]string, 0, len(allOwned))
	for id := range allOwned {
		ownedList = append(ownedList, id)
	}
	sort.Strings(ownedList)

	// Strip old header + owned [mcp_servers.<id>] blocks, keep unrelated content verbatim.
	skippingOwned := false
	for _, line := range strings.Split(existing, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, codexOwnedMarkerPrefix) || trimmed == codexGeneratedNote {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			header := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			if strings.HasPrefix(header, "mcp_servers.") {
				rest := strings.TrimPrefix(header, "mcp_servers.")
				rootID := strings.Trim(strings.SplitN(rest, ".", 2)[0], `"' `)
				if allOwned[rootID] {
					skippingOwned = true
					continue
				}
			}
			skippingOwned = false
		}
		if !skippingOwned {
			preservedLines = append(preservedLines, line)
		}
	}

	var b strings.Builder
	b.WriteString(codexOwnedMarkerPrefix + strings.Join(ownedList, ", ") + "\n")
	b.WriteString(codexGeneratedNote + "\n")

	for _, id := range ownedList {
		b.WriteString("\n")
		b.WriteString(fmt.Sprintf("[mcp_servers.%s]\n", formatTomlKey(id)))
		if !activeSet[id] {
			b.WriteString("enabled = false\n")
			continue
		}
		srv := srvs[id]
		if srv.Transport == "http" {
			b.WriteString(fmt.Sprintf("url = %q\n", m.BrokerEndpointURL(id, srv)))
			if localToken != "" {
				b.WriteString(fmt.Sprintf("http_headers = { \"Authorization\" = %q }\n", "Bearer "+localToken))
			}
		} else {
			cmd, args, env := expandStdio(srv)
			b.WriteString(fmt.Sprintf("command = %q\n", cmd))
			b.WriteString("args = [")
			for i, a := range args {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString(fmt.Sprintf("%q", a))
			}
			b.WriteString("]\n")
			if len(env) > 0 {
				keys := make([]string, 0, len(env))
				for k := range env {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				b.WriteString("env = { ")
				for i, k := range keys {
					if i > 0 {
						b.WriteString(", ")
					}
					b.WriteString(fmt.Sprintf("%q = %q", k, env[k]))
				}
				b.WriteString(" }\n")
			}
			if srv.StartupTimeout > 0 {
				b.WriteString(fmt.Sprintf("startup_timeout_sec = %d\n", srv.StartupTimeout))
			}
		}
	}

	preserved := strings.TrimSpace(strings.Join(preservedLines, "\n"))
	if preserved != "" {
		b.WriteString("\n")
		b.WriteString(preserved)
		b.WriteString("\n")
	}
	return b.String()
}

func formatTomlKey(id string) string {
	for _, r := range id {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
			return fmt.Sprintf("%q", id)
		}
	}
	return id
}

func checkStubSafety(repoAbs, slug, vendor, stubRel, payloadRel string, opts Options, report *Report) bool {
	stubAbs := filepath.Join(repoAbs, stubRel)

	// 1. Refuse immediately if stub is tracked in git.
	if isGitTracked(repoAbs, stubRel) {
		report.Refused = true
		report.Actions = append(report.Actions, Action{
			Repo:   slug,
			Vendor: vendor,
			Path:   stubAbs,
			Status: "refused_tracked",
			Detail: "stub path is tracked in git; mcpscope never mutates tracked team files",
		})
		return false
	}

	// 2. Check for foreign-manager or unknown ownership on existing stub.
	if fi, err := os.Lstat(stubAbs); err == nil {
		isSymlink := fi.Mode()&os.ModeSymlink != 0
		target := ""
		if isSymlink {
			target, _ = os.Readlink(stubAbs)
		}
		content := readOwnershipProbe(stubAbs)
		fm := scanner.DetectForeignManager(stubAbs, target, content)
		if fm != "" && fm != "mcpscope" {
			report.Refused = true
			report.Actions = append(report.Actions, Action{
				Repo:   slug,
				Vendor: vendor,
				Path:   stubAbs,
				Status: "refused_foreign",
				Detail: fmt.Sprintf("path is owned by %s (%s); refusing to overwrite", fm, target),
			})
			return false
		}
		// Refuse to overwrite ANY existing file, directory, or symlink not owned by mcpscope.
		if fm != "mcpscope" {
			detail := "existing path is not owned by mcpscope; refusing to overwrite"
			if isSymlink {
				detail = fmt.Sprintf("existing symlink (-> %s) is not owned by mcpscope; refusing to overwrite", target)
			}
			report.Refused = true
			report.Actions = append(report.Actions, Action{
				Repo:   slug,
				Vendor: vendor,
				Path:   stubAbs,
				Status: "refused_foreign",
				Detail: detail,
			})
			return false
		}
	}

	// 3. Ensure local stub + payload are git-ignored (via .git/info/exclude when requested).
	toIgnore := []string{stubRel}
	if payloadRel != "" {
		toIgnore = append(toIgnore, ".local/mcpscope/")
	}
	if opts.EnsureExclude && !opts.DryRun && !opts.CheckOnly {
		if err := ensureGitInfoExclude(repoAbs, toIgnore); err != nil {
			// Only fail if this directory actually IS a git repo.
			if _, gerr := os.Stat(filepath.Join(repoAbs, ".git")); gerr == nil {
				report.Refused = true
				report.Actions = append(report.Actions, Action{
					Repo:   slug,
					Vendor: vendor,
					Path:   filepath.Join(repoAbs, ".git", "info", "exclude"),
					Status: "refused_foreign",
					Detail: fmt.Sprintf("failed to update .git/info/exclude: %v", err),
				})
				return false
			}
		}
	}
	return true
}

func readOwnershipProbe(stubAbs string) string {
	if raw, err := os.ReadFile(stubAbs); err == nil {
		return string(raw)
	}
	// Directory or symlink-to-directory: probe known vendor files inside.
	for _, rel := range []string{"config.toml", "mcp_config.json", "plugin.json"} {
		if raw, err := os.ReadFile(filepath.Join(stubAbs, rel)); err == nil {
			return string(raw)
		}
	}
	return ""
}

func expandStdio(srv manifest.ServerConfig) (string, []string, map[string]string) {
	cmd, err := manifest.ExpandHome(srv.Command)
	if err != nil {
		cmd = srv.Command
	}
	args := make([]string, 0, len(srv.Args))
	for _, a := range srv.Args {
		if exp, err := manifest.ExpandHome(a); err == nil {
			args = append(args, exp)
		} else {
			args = append(args, a)
		}
	}
	var env map[string]string
	if len(srv.Env) > 0 {
		env = make(map[string]string, len(srv.Env))
		for k, v := range srv.Env {
			if exp, err := manifest.ExpandHome(v); err == nil {
				env[k] = exp
			} else {
				env[k] = v
			}
		}
	}
	return cmd, args, env
}

// CleanRepo safely removes ONLY mcpscope-owned stubs and .local/mcpscope for one repo
// (including linked worktrees). Foreign or git-tracked files are never touched.
func CleanRepo(m *manifest.Manifest, slug string) (*Report, error) {
	repo, ok := m.Repos[slug]
	if !ok {
		return nil, fmt.Errorf("unknown repo %q", slug)
	}
	repoAbs, err := manifest.ExpandHome(repo.Path)
	if err != nil {
		return nil, err
	}
	if realP, err := filepath.EvalSymlinks(repoAbs); err == nil {
		repoAbs = realP
	}
	rep := &Report{Actions: []Action{}}
	roots := []string{repoAbs}
	if repo.Worktrees != "none" {
		roots = append(roots, linkedWorktrees(repoAbs)...)
	}
	stubRels := []struct {
		vendor string
		rel    string
	}{
		{"claude", ".mcp.json"},
		{"codex", ".codex"},
		{"agy", filepath.Join(".agents", "plugins", agyPluginName)},
	}
	for _, r := range roots {
		for _, s := range stubRels {
			stubAbs := filepath.Join(r, s.rel)
			fi, err := os.Lstat(stubAbs)
			if err != nil {
				continue
			}
			if isGitTracked(r, s.rel) {
				rep.Actions = append(rep.Actions, Action{Repo: slug, Vendor: s.vendor, Path: stubAbs, Status: "refused_tracked"})
				continue
			}
			target := ""
			if fi.Mode()&os.ModeSymlink != 0 {
				target, _ = os.Readlink(stubAbs)
			}
			content := readOwnershipProbe(stubAbs)
			if scanner.DetectForeignManager(stubAbs, target, content) != "mcpscope" {
				rep.Actions = append(rep.Actions, Action{Repo: slug, Vendor: s.vendor, Path: stubAbs, Status: "refused_foreign"})
				continue
			}
			if err := os.Remove(stubAbs); err == nil {
				rep.Actions = append(rep.Actions, Action{Repo: slug, Vendor: s.vendor, Path: stubAbs, Status: "removed"})
			}
		}
	}
	for _, payloadDir := range []string{
		filepath.Join(repoAbs, ".local", "mcpscope"),
		manifest.CentralRenderedDir(slug),
	} {
		if _, err := os.Stat(payloadDir); err == nil {
			if err := os.RemoveAll(payloadDir); err == nil {
				rep.Actions = append(rep.Actions, Action{Repo: slug, Vendor: "all", Path: payloadDir, Status: "removed"})
			}
		}
	}
	return rep, nil
}

// MigratePayloadDir copies preserved passthrough/Codex files when switching a repo between
// local_stub (<repo>/.local/mcpscope) and central (~/.local/state/mcpscope/rendered/<slug>).
func MigratePayloadDir(oldDir, newDir string) {
	if oldDir == newDir {
		return
	}
	for _, rel := range []string{"claude.passthrough.json", filepath.Join("codex", "config.toml")} {
		src := filepath.Join(oldDir, rel)
		dst := filepath.Join(newDir, rel)
		if raw, err := os.ReadFile(src); err == nil {
			_ = atomicWriteFile(dst, raw, 0o600)
		}
	}
}

func reconcileFile(slug, vendor, path string, desired []byte, opts Options, report *Report) {
	existing, err := os.ReadFile(path)
	if err == nil && bytes.Equal(existing, desired) {
		report.Actions = append(report.Actions, Action{Repo: slug, Vendor: vendor, Path: path, Status: "unchanged"})
		return
	}
	if opts.CheckOnly {
		report.Drifted = true
		report.Actions = append(report.Actions, Action{Repo: slug, Vendor: vendor, Path: path, Status: "drift"})
		return
	}
	if opts.DryRun {
		report.Actions = append(report.Actions, Action{Repo: slug, Vendor: vendor, Path: path, Status: "would_update"})
		return
	}
	if err := atomicWriteFile(path, desired, 0o600); err != nil {
		report.Refused = true
		report.Actions = append(report.Actions, Action{Repo: slug, Vendor: vendor, Path: path, Status: "refused_foreign", Detail: err.Error()})
		return
	}
	report.Actions = append(report.Actions, Action{Repo: slug, Vendor: vendor, Path: path, Status: "updated"})
}

func reconcileSymlink(slug, vendor, linkPath, target string, opts Options, report *Report) {
	if cur, err := os.Readlink(linkPath); err == nil && cur == target {
		report.Actions = append(report.Actions, Action{Repo: slug, Vendor: vendor, Path: linkPath, Status: "unchanged"})
		return
	}
	if opts.CheckOnly {
		report.Drifted = true
		report.Actions = append(report.Actions, Action{Repo: slug, Vendor: vendor, Path: linkPath, Status: "drift", Detail: "expected symlink -> " + target})
		return
	}
	if opts.DryRun {
		report.Actions = append(report.Actions, Action{Repo: slug, Vendor: vendor, Path: linkPath, Status: "would_update", Detail: "symlink -> " + target})
		return
	}
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
		report.Refused = true
		report.Actions = append(report.Actions, Action{Repo: slug, Vendor: vendor, Path: linkPath, Status: "refused_foreign", Detail: err.Error()})
		return
	}
	_ = os.Remove(linkPath)
	if err := os.Symlink(target, linkPath); err != nil {
		report.Refused = true
		report.Actions = append(report.Actions, Action{Repo: slug, Vendor: vendor, Path: linkPath, Status: "refused_foreign", Detail: err.Error()})
		return
	}
	report.Actions = append(report.Actions, Action{Repo: slug, Vendor: vendor, Path: linkPath, Status: "updated", Detail: "symlink -> " + target})
}

func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".mcpscope-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	tmpName = ""
	return nil
}

// IsGitTracked reports whether rel is tracked by git inside repoAbs.
func IsGitTracked(repoAbs, rel string) bool {
	return isGitTracked(repoAbs, rel)
}

func isGitTracked(repoAbs, rel string) bool {
	cmd := exec.Command("git", "-C", repoAbs, "--literal-pathspecs", "ls-files", "--error-unmatch", "--", rel)
	return cmd.Run() == nil
}

func ensureGitInfoExclude(repoAbs string, patterns []string) error {
	cmd := exec.Command("git", "-C", repoAbs, "rev-parse", "--git-common-dir")
	out, err := cmd.Output()
	if err != nil {
		return err
	}
	gitDir := strings.TrimSpace(string(out))
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(repoAbs, gitDir)
	}
	excludePath := filepath.Join(gitDir, "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return err
	}
	existingBytes, _ := os.ReadFile(excludePath)
	existing := string(existingBytes)
	lines := map[string]bool{}
	for _, l := range strings.Split(existing, "\n") {
		lines[strings.TrimSpace(l)] = true
	}
	var toAppend []string
	for _, p := range patterns {
		p = filepath.ToSlash(p)
		if !lines[p] {
			toAppend = append(toAppend, p)
			lines[p] = true
		}
	}
	if len(toAppend) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString(existing)
	if len(existing) > 0 && !strings.HasSuffix(existing, "\n") {
		b.WriteString("\n")
	}
	for _, p := range toAppend {
		b.WriteString(p + "\n")
	}
	return os.WriteFile(excludePath, []byte(b.String()), 0o644)
}

// LinkedWorktrees returns realpaths of all linked git worktrees OTHER than repoAbs.
func LinkedWorktrees(repoAbs string) []string {
	return linkedWorktrees(repoAbs)
}

// linkedWorktrees returns realpaths of all linked git worktrees OTHER than repoAbs.
func linkedWorktrees(repoAbs string) []string {
	cmd := exec.Command("git", "-C", repoAbs, "worktree", "list", "--porcelain")
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	realMain, _ := filepath.EvalSymlinks(repoAbs)
	if realMain == "" {
		realMain = repoAbs
	}
	var wts []string
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.HasPrefix(line, "worktree ") {
			continue
		}
		wt := strings.TrimSpace(strings.TrimPrefix(line, "worktree "))
		if realWT, err := filepath.EvalSymlinks(wt); err == nil {
			wt = realWT
		}
		if wt != "" && wt != realMain {
			wts = append(wts, wt)
		}
	}
	sort.Strings(wts)
	return wts
}

func isPathInside(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != "." && !strings.HasPrefix(rel, "..")
}

func loadLocalToken(tokenFile string) string {
	if strings.TrimSpace(tokenFile) == "" {
		return ""
	}
	expanded, err := manifest.ExpandHome(tokenFile)
	if err != nil {
		return ""
	}
	raw, err := os.ReadFile(expanded)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// ErrDrift signals that --check found out-of-date rendered files.
var ErrDrift = errors.New("rendered repository configs are out of sync with manifest")
