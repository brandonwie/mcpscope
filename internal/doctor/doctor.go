package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
)

// CheckResult is one diagnostic item emitted by mcpscope doctor.
type CheckResult struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "ok" | "warn" | "fail"
	Detail string `json:"detail"`
}

// Report aggregates all doctor checks.
type Report struct {
	OK     bool          `json:"ok"`
	Checks []CheckResult `json:"checks"`
}

// Run executes manifest, broker OAuth, render-drift, Codex realpath trust,
// and Claude stale needs-auth cache diagnostics.
func Run(ctx context.Context, m *manifest.Manifest) *Report {
	rep := &Report{OK: true, Checks: []CheckResult{}}
	add := func(name, status, detail string) {
		if status == "fail" {
			rep.OK = false
		}
		rep.Checks = append(rep.Checks, CheckResult{Name: name, Status: status, Detail: detail})
	}

	// 1. Manifest invariants
	if err := m.Validate(); err != nil {
		add("manifest.validate", "fail", err.Error())
		return rep
	}
	add("manifest.validate", "ok", fmt.Sprintf("%d servers, %d repos", len(m.Servers), len(m.Repos)))

	// 2. Broker health & OAuth status per brokered remote server
	bc, err := broker.NewClient(m.Broker)
	if err != nil {
		add("broker.config", "fail", err.Error())
	} else if err := bc.Health(ctx); err != nil {
		add("broker.health", "warn", fmt.Sprintf("mcpscope daemon not reachable (%s): %v", bc.Transport, err))
	} else {
		add("broker.health", "ok", fmt.Sprintf("connected via %s", bc.Transport))
		servers, lerr := bc.ListServers(ctx)
		if lerr != nil {
			add("broker.servers", "warn", lerr.Error())
		} else {
			byName := map[string]broker.ServerStatus{}
			for _, s := range servers {
				byName[s.Name] = s
			}
			names := make([]string, 0, len(m.Servers))
			for k := range m.Servers {
				names = append(names, k)
			}
			sort.Strings(names)
			for _, name := range names {
				srv := m.Servers[name]
				if !srv.UsesDaemonProxy() && srv.Transport != "stdio" {
					continue
				}
				bid := srv.EffectiveBrokerID(name)
				st, exists := byName[bid]
				if !exists {
					if srv.Transport == "stdio" && !srv.UsesDaemonStdio() {
						continue
					}
					add("broker.server."+name, "warn", "not registered in mcpscope daemon; run `mcpscope broker sync`")
					continue
				}
				if !st.Enabled {
					add("broker.server."+name, "warn", "kill-switched (disabled in mcpscope daemon)")
					continue
				}
				if srv.Transport == "stdio" {
					add("broker.server."+name, "ok", fmt.Sprintf("enabled=%v connected=%v tools=%d stdio_mode=%s", st.Enabled, st.Connected, st.ToolCount, srv.EffectiveStdioMode()))
					continue
				}
				oauthSt := st.EffectiveOAuthStatus()
				if oauthSt == "header_missing" {
					add("broker.server."+name, "warn", "missing vaulted header secret; run mcpscope vault set-header")
					continue
				}
				if oauthSt == "vaulted_header" && strings.Contains(st.LastError, "HTTP 401") {
					add("broker.server."+name, "warn", fmt.Sprintf("upstream rejected vaulted header (HTTP 401); rotate via `mcpscope vault set-header %s <HeaderName> --value-stdin`", name))
					continue
				}
				if oauthSt == "sign_in_required" || oauthSt == "expired" || oauthSt == "error" || (!st.Authenticated && strings.Contains(strings.ToLower(st.LastError), "auth")) {
					add("broker.server."+name, "warn", fmt.Sprintf("needs login (oauth=%s); run `mcpscope broker login %s`", oauthSt, bid))
					continue
				}
				add("broker.server."+name, "ok", fmt.Sprintf("enabled=%v connected=%v tools=%d oauth=%s", st.Enabled, st.Connected, st.ToolCount, oauthSt))
			}
		}
	}

	// 3. Rendered file drift check
	rrep, rerr := renderer.Render(m, renderer.Options{CheckOnly: true})
	if rerr != nil {
		add("render.drift", "fail", rerr.Error())
	} else if rrep.Refused && rrep.Drifted {
		add("render.drift", "fail", "managed attachment changed outside MCPScope, inspect before rendering")
	} else if rrep.Refused {
		add("render.drift", "warn", "one or more target paths are foreign-managed or git-tracked")
	} else if rrep.Drifted {
		add("render.drift", "fail", "rendered per-repo configs drifted from manifest; run `mcpscope render`")
	} else {
		add("render.drift", "ok", "all managed repo/worktree attachments match manifest")
	}

	// 4. Codex realpath trust rows (including linked worktrees!)
	checkCodexTrustRows(m, add)

	// 5. Stale Claude needs-auth cache check
	checkClaudeNeedsAuthCache(add)

	return rep
}

func checkCodexTrustRows(m *manifest.Manifest, add func(string, string, string)) {
	codexHome := os.Getenv("CODEX_HOME")
	if codexHome == "" {
		home, _ := os.UserHomeDir()
		codexHome = filepath.Join(home, ".codex")
	}
	cfgPath := filepath.Join(codexHome, "config.toml")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		add("codex.trust", "warn", fmt.Sprintf("could not read %s (skipping Codex trust audit)", cfgPath))
		return
	}
	text := string(raw)
	missing := []string{}

	slugs := make([]string, 0, len(m.Repos))
	for k := range m.Repos {
		slugs = append(slugs, k)
	}
	sort.Strings(slugs)
	for _, slug := range slugs {
		repo := m.Repos[slug]
		hasCodex := false
		for _, v := range repo.Vendors {
			if v == "codex" {
				hasCodex = true
				break
			}
		}
		if !hasCodex {
			continue
		}
		repoAbs, err := manifest.ExpandHome(repo.Path)
		if err != nil {
			continue
		}
		if _, err := os.Stat(repoAbs); err != nil {
			continue
		}
		if realP, err := filepath.EvalSymlinks(repoAbs); err == nil {
			repoAbs = realP
		}
		paths := []string{repoAbs}
		if repo.Worktrees != "none" {
			paths = append(paths, listLinkedWorktrees(repoAbs)...)
		}
		for _, p := range paths {
			if !hasCodexTrustRow(text, p) {
				missing = append(missing, p)
			}
		}
	}

	if len(missing) > 0 {
		add("codex.trust", "warn", fmt.Sprintf("missing realpath trust_level = \"trusted\" in %s for: %s", cfgPath, strings.Join(missing, ", ")))
	} else {
		add("codex.trust", "ok", "all Codex repos and linked worktrees have realpath trust rows")
	}
}

func hasCodexTrustRow(tomlText, realPath string) bool {
	wantHeader := fmt.Sprintf("[projects.%q]", realPath)
	inSection := false
	for _, line := range strings.Split(tomlText, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			inSection = (trimmed == wantHeader)
			continue
		}
		if inSection && strings.HasPrefix(trimmed, "trust_level") {
			parts := strings.SplitN(trimmed, "=", 2)
			if len(parts) == 2 && strings.Trim(strings.TrimSpace(parts[1]), `"'`) == "trusted" {
				return true
			}
		}
	}
	return false
}

func listLinkedWorktrees(repoAbs string) []string {
	out, err := exec.Command("git", "-C", repoAbs, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return nil
	}
	var res []string
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.HasPrefix(line, "worktree ") {
			continue
		}
		wt := strings.TrimSpace(strings.TrimPrefix(line, "worktree "))
		if realWT, err := filepath.EvalSymlinks(wt); err == nil {
			wt = realWT
		}
		if wt != "" && wt != repoAbs {
			res = append(res, wt)
		}
	}
	return res
}

func checkClaudeNeedsAuthCache(add func(string, string, string)) {
	claudeDir := os.Getenv("CLAUDE_CONFIG_DIR")
	if claudeDir == "" {
		home, _ := os.UserHomeDir()
		claudeDir = filepath.Join(home, ".claude")
	}
	cachePath := filepath.Join(claudeDir, "mcp-needs-auth-cache.json")
	raw, err := os.ReadFile(cachePath)
	if err != nil {
		add("claude.needs_auth_cache", "ok", "no stale mcp-needs-auth-cache.json")
		return
	}
	var entries map[string]any
	if err := json.Unmarshal(raw, &entries); err == nil && len(entries) > 0 {
		add("claude.needs_auth_cache", "warn", fmt.Sprintf("%d entries in %s may block headless runs even after broker login", len(entries), cachePath))
		return
	}
	add("claude.needs_auth_cache", "ok", "clean")
}
