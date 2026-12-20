package renderer

import (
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
	DryRun          bool
	CheckOnly       bool
	RepoFilter      string
	EnsureExclude   bool
	StateDir        string
	ClaudeConfigDir string
	// Takeover is set only by adoption after a verified backup.
	Takeover bool
	clean    bool
}

// Action records one planned or executed attachment change.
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
	if opts.StateDir == "" {
		opts.StateDir = manifest.DefaultStateDir()
	}
	var localToken string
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

		if len(repo.Vendors) == 0 && !opts.clean {
			continue
		}
		if !opts.clean && localToken == "" && needsLocalToken(m, repo) {
			if opts.DryRun || opts.CheckOnly {
				localToken, err = manifest.ReadLocalToken(opts.StateDir, m.Broker.LocalTokenFile)
				if errors.Is(err, os.ErrNotExist) {
					localToken = "pending-local-token"
					err = nil
				}
			} else {
				localToken, err = manifest.EnsureLocalToken(opts.StateDir, m.Broker.LocalTokenFile)
			}
			if err != nil {
				return nil, err
			}
		}
		r := &reconciler{Options: opts, m: m, slug: slug, repo: repo, root: repoAbs, token: localToken, report: report}
		if err := r.run(); err != nil {
			return report, fmt.Errorf("%s: %w", slug, err)
		}
	}

	return report, nil
}

func needsLocalToken(m *manifest.Manifest, repo manifest.RepoConfig) bool {
	if repo.GatewayEnabled() {
		return true
	}
	for name := range repo.Servers {
		if srv := m.Servers[name]; srv.Transport == "http" && srv.EffectiveAuthTier() == "broker" {
			return true
		}
	}
	return false
}

func enabledServersForVendor(m *manifest.Manifest, repo manifest.RepoConfig, vendor string) ([]string, map[string]manifest.ServerConfig) {
	out := map[string]manifest.ServerConfig{}
	var names []string
	for name, toggle := range repo.Servers {
		srv, ok := m.Servers[name]
		if !ok || !srv.AllowsVendor(vendor) {
			continue
		}
		if srv.Transport == "http" {
			if srv.EffectiveAuthTier() != "broker" || toggle.EffectiveExposure() == "gateway" {
				continue
			}
		} else if !toggle.Enabled {
			continue
		}
		out[name] = srv
		names = append(names, name)
	}
	sort.Strings(names)
	return names, out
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

func CleanRepo(m *manifest.Manifest, slug string) (*Report, error) {
	if _, ok := m.Repos[slug]; !ok {
		return nil, fmt.Errorf("unknown repo %q", slug)
	}
	return Render(m, Options{RepoFilter: slug, clean: true})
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
	tracked, err := gitTracked(repoAbs, rel)
	return err != nil || tracked
}
func gitTracked(repoAbs, rel string) (bool, error) {
	cmd := exec.Command("git", "-C", repoAbs, "--literal-pathspecs", "ls-files", "-z", "--", rel)
	out, err := cmd.Output()
	return len(out) > 0, err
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
	existingBytes, err := os.ReadFile(excludePath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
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
	return atomicWriteFile(excludePath, []byte(b.String()), 0o644)
}

// LinkedWorktrees returns realpaths of all linked git worktrees OTHER than repoAbs.
func LinkedWorktrees(repoAbs string) []string {
	return scanner.LinkedWorktrees(repoAbs)
}

func isPathInside(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ErrDrift signals that --check found out-of-date rendered files.
var ErrDrift = errors.New("rendered repository configs are out of sync with manifest")
