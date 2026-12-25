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
	BinaryPath      string
	DryRun          bool
	CheckOnly       bool
	RepoFilter      string
	EnsureExclude   bool
	StateDir        string
	ClaudeConfigDir string
	// EachFolder gets every folder of a repository, and write does the work there. So a caller can
	// leave a folder out, go on after an error, or stop before the last folder with fs.SkipAll.
	EachFolder func(dir string, write func() ([]Action, error)) error
	// Stopped is asked before each change of a config file, and an error of it ends the work. The
	// receipts name every file that is written by then, so a later Render can go on. Only after
	// ErrGivenUp they stay as they are too.
	Stopped func() error
	// Takeover is set only by adoption after a verified backup.
	Takeover bool
	clean    bool
}

// ErrGivenUp is the error of Options.Stopped when the caller has lost the lock of the manifest. A
// command can have changed everything since then, so what this Render knows is old.
var ErrGivenUp = errors.New("another command can work here now")

// Action records one planned or executed attachment change.
type Action struct {
	Repo   string `json:"repo"`
	Vendor string `json:"vendor"`
	Path   string `json:"path"`
	Status string `json:"status"` // "unchanged" | "updated" | "would_update" | "drift" | "refused_foreign" | "refused_tracked" | "skipped_missing"
	Detail string `json:"detail,omitempty"`
}

func (a Action) changed() bool { return a.Status == "updated" || a.Status == "removed" }

// Report summarizes a Render invocation.
type Report struct {
	Actions []Action `json:"actions"`
	Drifted bool     `json:"drifted"`
	Refused bool     `json:"refused"`
}

// Render reconciles per-repo and linked-worktree configs for Claude Code, Codex CLI, AGY, and OpenCode.
func Render(m *manifest.Manifest, opts Options) (*Report, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	if opts.StateDir == "" {
		opts.StateDir = manifest.DefaultStateDir()
	}
	if opts.BinaryPath == "" {
		opts.BinaryPath = "mcpscope"
		if exe, err := os.Executable(); err == nil && !strings.HasSuffix(exe, ".test") {
			if real, e := filepath.EvalSymlinks(exe); e == nil {
				exe = real
			}
			opts.BinaryPath = exe
		}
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
		if srv := m.Servers[name]; srv.UsesDaemonProxy() || srv.UsesDaemonStdio() {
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
		if !ok || !srv.AllowsVendor(vendor) || toggle.EffectiveExposure() == "gateway" {
			continue
		}
		if srv.Transport == "http" {
			if !srv.UsesDaemonProxy() {
				continue
			}
		} else if srv.EffectiveStdioMode() == "direct" && !toggle.Enabled {
			continue
		}
		out[name] = srv
		names = append(names, name)
	}
	sort.Strings(names)
	return names, out
}

func (r *reconciler) stdio(name string, srv manifest.ServerConfig) (string, []string, map[string]string) {
	cmd, args, env := srv.ExpandStdio()
	if srv.EffectiveStdioMode() == "shim" {
		args = append([]string{"stdio-shim", "--repo", r.slug, "--server", name, "--", cmd}, args...)
		cmd = r.BinaryPath
	}
	return cmd, args, env
}

func CleanRepo(m *manifest.Manifest, slug string) (*Report, error) {
	if _, ok := m.Repos[slug]; !ok {
		return nil, fmt.Errorf("unknown repo %q", slug)
	}
	return Render(m, Options{RepoFilter: slug, clean: true})
}

// atomicWriteFile replaces a file in one step. checks can still prevent that. They come last,
// because a drive that does not answer can hold up everything before that step.
func atomicWriteFile(path string, data []byte, mode os.FileMode, checks ...func() error) error {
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
	for _, check := range checks {
		if err := check(); err != nil {
			return err
		}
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

func (r *reconciler) ensureGitInfoExclude(repoAbs string, patterns []string) error {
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
	return atomicWriteFile(excludePath, []byte(b.String()), 0o644, r.stopped)
}

// LinkedWorktrees returns realpaths of all linked git worktrees OTHER than repoAbs.
func LinkedWorktrees(repoAbs string) []string {
	return scanner.LinkedWorktrees(repoAbs)
}

// ErrDrift signals that --check found out-of-date rendered files.
var ErrDrift = errors.New("rendered repository configs are out of sync with manifest")
