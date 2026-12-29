package scanner

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/words"
)

// Options controls safe, read-only recursive MCP config discovery.
type Options struct {
	MaxDepth  int
	AllowHome bool
}

// DiscoveredServer describes one server entry parsed read-only from disk.
// Commands are NEVER executed and URLs are NEVER dialed during scanning.
type DiscoveredServer struct {
	Name              string   `json:"name"`
	Transport         string   `json:"transport"` // "http" | "stdio"
	URL               string   `json:"url,omitempty"`
	Command           string   `json:"command,omitempty"`
	Args              []string `json:"args,omitempty"`
	Disabled          bool     `json:"disabled,omitempty"`
	AlreadyBrokered   bool     `json:"already_brokered,omitempty"`
	HasInlineSecrets  bool     `json:"has_inline_secrets"`
	HasSecretRefs     bool     `json:"has_secret_refs,omitempty"`
	EnvKeys           []string `json:"env_keys,omitempty"`
	HeaderKeys        []string `json:"header_keys,omitempty"`
	SuggestedAuthTier string   `json:"suggested_auth_tier"`
	OwnAccess         string   `json:"-"` // why MCPScope leaves a remote server to the agent, or ""
	Options           []string `json:"-"` // its settings that MCPScope does not have, such as a list of allowed tools
}

// DiscoveredConfig represents one MCP config file found inside a workspace.
type DiscoveredConfig struct {
	// The folder that holds the file. It can be a subfolder of a repository.
	RepoRoot string `json:"repo_root"`
	// The working tree that holds the folder, and the main one of its repository: that is the
	// folder to connect. Both are empty for a folder outside Git and for a global config.
	GitRoot         string             `json:"git_root"`
	MainWorktree    string             `json:"main_worktree"`
	ConfigPath      string             `json:"config_path"`
	Format          string             `json:"format"` // "claude" | "codex" | "cursor" | "vscode" | "agy" | "opencode"
	SHA256          string             `json:"sha256"`
	IsSymlink       bool               `json:"is_symlink"`
	SymlinkTarget   string             `json:"symlink_target,omitempty"`
	GitTracked      bool               `json:"git_tracked"`
	ForeignManager  string             `json:"foreign_manager,omitempty"` // e.g. "b3" | "mcpscope"
	ContainsSecrets bool               `json:"contains_secrets"`
	HasSecretRefs   bool               `json:"has_secret_refs,omitempty"`
	Servers         []DiscoveredServer `json:"servers"`
	ParseError      string             `json:"parse_error,omitempty"` // the line and the mistake, for people
}

// ScanReport is returned by ScanRoots.
type ScanReport struct {
	RootsScanned  []string           `json:"roots_scanned"`
	SkippedDirs   int                `json:"skipped_dirs"`
	Configs       []DiscoveredConfig `json:"configs"`
	GlobalConfigs []DiscoveredConfig `json:"global_configs,omitempty"`
	Warnings      []string           `json:"warnings,omitempty"`
}

var (
	tccProtectedNames = map[string]bool{
		"Desktop":   true,
		"Documents": true,
		"Downloads": true,
		"Pictures":  true,
		"Music":     true,
		"Movies":    true,
		"Library":   true,
	}
	heavySkipNames = map[string]bool{
		"node_modules": true,
		".git":         true,
		"target":       true,
		".venv":        true,
		"venv":         true,
		"dist":         true,
		"build":        true,
		".build":       true,
		".next":        true,
		".turbo":       true,
		"vendor":       true,
		"Pods":         true,
	}
)

type devIno struct {
	dev uint64
	ino uint64
}

// ScanRoots walks each explicit root directory read-only and returns all
// discovered MCP configs for Review-Before-Trust onboarding.
func ScanRoots(roots []string, opts Options) (*ScanReport, error) {
	if len(roots) == 0 {
		return nil, errors.New("name at least one folder to scan, such as ~/dev")
	}
	if opts.MaxDepth <= 0 {
		opts.MaxDepth = 4
	}
	home, _ := os.UserHomeDir()
	cleanHome := resolvedHome(home)

	report := &ScanReport{
		RootsScanned: []string{},
		Configs:      []DiscoveredConfig{},
	}
	visitedDirs := map[devIno]bool{}
	seenFolders := map[string]bool{}

	for _, rawRoot := range roots {
		expanded, err := manifest.ExpandHome(rawRoot)
		if err != nil {
			return nil, err
		}
		absRoot, err := filepath.Abs(expanded)
		if err != nil {
			return nil, err
		}
		realRoot, err := filepath.EvalSymlinks(absRoot)
		if err != nil {
			return nil, fmt.Errorf("find the folder %s: %w", rawRoot, err)
		}
		if !opts.AllowHome && cleanHome != "" && filepath.Clean(realRoot) == cleanHome {
			return nil, errors.New("MCPScope does not scan the whole home folder: choose a folder with code, such as ~/dev (--allow-home scans it anyway)")
		}
		info, err := os.Stat(realRoot)
		if err != nil || !info.IsDir() {
			return nil, fmt.Errorf("%s is not a folder that can be read", realRoot)
		}
		report.RootsScanned = append(report.RootsScanned, realRoot)
		walkRoot(realRoot, cleanHome, opts.MaxDepth, visitedDirs, seenFolders, report)
	}

	globalSeen := map[string]bool{}
	active, _ := ActiveAGYPaths(home)
	for _, path := range active {
		if _, err := os.Lstat(path); err == nil {
			if globalSeen[path] {
				continue
			}
			globalSeen[path] = true
			if cfg, err := InspectConfigFile("", path, "agy"); err == nil && cfg != nil {
				report.GlobalConfigs = append(report.GlobalConfigs, *cfg)
			}
		}
	}
	sort.Slice(report.Configs, func(i, j int) bool {
		return report.Configs[i].ConfigPath < report.Configs[j].ConfigPath
	})
	sort.Slice(report.GlobalConfigs, func(i, j int) bool {
		return report.GlobalConfigs[i].ConfigPath < report.GlobalConfigs[j].ConfigPath
	})
	return report, nil
}

// InspectConfigFile parses and classifies a single known MCP config file read-only.
func InspectConfigFile(repoRoot, cfgPath, format string) (*DiscoveredConfig, error) {
	cfg, err := readConfig(repoRoot, cfgPath, format)
	if rel, relErr := filepath.Rel(repoRoot, cfgPath); repoRoot != "" && relErr == nil && !strings.HasPrefix(rel, "..") {
		cfg.addGit(askGit(repoRoot, rel), rel)
	}
	return cfg, err
}

// readConfig describes a file without asking Git about it.
func readConfig(repoRoot, cfgPath, format string) (*DiscoveredConfig, error) {
	cfg := DiscoveredConfig{
		RepoRoot:   repoRoot,
		ConfigPath: cfgPath,
		Format:     format,
		Servers:    []DiscoveredServer{},
	}

	if fi, err := os.Lstat(cfgPath); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		cfg.IsSymlink = true
		if target, err := os.Readlink(cfgPath); err == nil {
			cfg.SymlinkTarget = target
		}
	}
	parentDir := filepath.Dir(cfgPath)
	if pfi, err := os.Lstat(parentDir); err == nil && pfi.Mode()&os.ModeSymlink != 0 {
		if target, err := os.Readlink(parentDir); err == nil && cfg.SymlinkTarget == "" {
			cfg.SymlinkTarget = target
		}
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		cfg.ParseError = words.FileError(err)
		return &cfg, err
	}
	sum := sha256.Sum256(raw)
	cfg.SHA256 = hex.EncodeToString(sum[:])

	text := string(raw)
	cfg.ForeignManager = DetectForeignManager(cfgPath, cfg.SymlinkTarget, text)
	if manifest.HasSecretRefs(text) {
		cfg.HasSecretRefs = true
	}

	entries, err := Entries(format, raw)
	if err != nil {
		cfg.ParseError = err.Error()
	}
	cfg.Servers = ExtractJSONServerMap(entries)
	for _, s := range cfg.Servers {
		cfg.ContainsSecrets = cfg.ContainsSecrets || s.HasInlineSecrets
		cfg.HasSecretRefs = cfg.HasSecretRefs || s.HasSecretRefs
		if s.AlreadyBrokered {
			text = withoutLocalToken(text, entries[s.Name])
		}
	}
	// A key can also stand in another part of the file, or in one that nobody can read.
	_, found := manifest.RedactText(text)
	cfg.ContainsSecrets = cfg.ContainsSecrets || found
	return &cfg, nil
}

// withoutLocalToken takes the token of MCPScope itself out of a text. It is worth nothing to
// anybody else, so it is no reason for a warning.
func withoutLocalToken(text string, entry any) string {
	obj, _ := entry.(map[string]any)
	headers, _ := obj["headers"].(map[string]any)
	for name, value := range headers {
		if token, ok := value.(string); ok && strings.EqualFold(name, "Authorization") && isBearerHeaderValue(token) {
			text = strings.ReplaceAll(text, token, "")
		}
	}
	return text
}

// ParseStdioShimArgs parses a rendered `mcpscope stdio-shim ... -- <cmd>` command line.
func ParseStdioShimArgs(cmd string, args []string) (repo, server string, ok bool) {
	base := strings.TrimSuffix(filepath.Base(cmd), ".exe")
	if base != "mcpscope" || len(args) < 6 || args[0] != "stdio-shim" {
		return "", "", false
	}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return repo, server, repo != "" && server != "" && i+1 < len(args)
		}
		if !strings.HasPrefix(arg, "-") {
			return "", "", false
		}
		flagName := strings.TrimLeft(arg, "-")
		val := ""
		hasEq := false
		if k, v, found := strings.Cut(flagName, "="); found {
			flagName, val, hasEq = k, v, true
		}
		switch flagName {
		case "global":
			if hasEq || repo != "" {
				return "", "", false
			}
			repo = manifest.GlobalScope
		case "repo", "server", "manifest", "state-dir", "socket":
			if !hasEq {
				if i+1 >= len(args) {
					return "", "", false
				}
				i++
				val = args[i]
			}
			if flagName == "repo" {
				if repo == manifest.GlobalScope {
					return "", "", false
				}
				repo = val
			} else if flagName == "server" {
				server = val
			}
		default:
			return "", "", false
		}
	}
	return "", "", false
}

func isStdioShimCommand(s DiscoveredServer) bool {
	if s.Transport != "stdio" {
		return false
	}
	_, srv, ok := ParseStdioShimArgs(s.Command, s.Args)
	return ok && srv == s.Name
}

func markStdioShim(ds *DiscoveredServer) {
	if isStdioShimCommand(*ds) {
		ds.AlreadyBrokered = true
		ds.SuggestedAuthTier = "already_brokered"
	}
}

func walkRoot(root, cleanHome string, maxDepth int, visited map[devIno]bool, seenFolders map[string]bool, report *ScanReport) {
	var visit func(dir string, depth int)
	visit = func(dir string, depth int) {
		if depth > maxDepth {
			return
		}
		var st syscall.Stat_t
		if err := syscall.Stat(dir, &st); err == nil {
			key := devIno{dev: uint64(st.Dev), ino: uint64(st.Ino)}
			if visited[key] {
				return
			}
			visited[key] = true
		}

		checkKnownConfigs(dir, seenFolders, report)
		// Linked worktrees can be outside the scanned tree. Inspect only
		// known config paths in them, without walking any external subtree.
		if _, e := os.Lstat(filepath.Join(dir, ".git")); e == nil {
			for _, wt := range LinkedWorktrees(dir) {
				checkKnownConfigs(wt, seenFolders, report)
			}
			var borrowed *gitrepo.Borrowed
			if _, err := gitrepo.Locate(dir); errors.As(err, &borrowed) {
				report.Warnings = append(report.Warnings, fmt.Sprintf("%s is not a repository of its own: its .git leads into the Git folder of %s.", words.Path(dir), words.Path(borrowed.Folder)))
			}
		}

		entries, err := os.ReadDir(dir)
		if err != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("Skipped the folder %s: %s.", words.Path(dir), words.FileError(err)))
			return
		}
		for _, e := range entries {
			name := e.Name()
			if heavySkipNames[name] {
				report.SkippedDirs++
				continue
			}
			if cleanHome != "" && filepath.Clean(dir) == cleanHome && tccProtectedNames[name] {
				report.SkippedDirs++
				continue
			}
			if strings.HasPrefix(name, ".") && name != ".worktrees" {
				continue
			}
			full := filepath.Join(dir, name)
			if e.Type()&fs.ModeSymlink != 0 {
				continue
			}
			if e.IsDir() {
				visit(full, depth+1)
			}
		}
	}
	visit(root, 0)
}

// GlobalAGYPaths includes disabled plugins, for cleanup of interrupted writes.
func GlobalAGYPaths(home string) []string {
	paths, _ := globalAGYPaths(home, nil)
	return paths
}

// ActiveAGYPaths excludes only plugins explicitly switched off in Antigravity.
// Their files stay on disk. Missing or unreadable settings must not hide a conflict.
func ActiveAGYPaths(home string) ([]string, error) {
	var settings struct {
		Plugins map[string]struct {
			Enabled *bool `json:"enabled"`
		} `json:"plugins"`
	}
	path := filepath.Join(home, ".gemini", "config", "config.json")
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return globalAGYPaths(home, nil)
	}
	disabled := map[string]bool{}
	raw, err := os.ReadFile(path)
	if err == nil && json.Unmarshal(WithoutMark(raw), &settings) == nil {
		for name, plugin := range settings.Plugins {
			disabled[name] = plugin.Enabled != nil && !*plugin.Enabled
		}
	}
	return globalAGYPaths(home, disabled)
}

func globalAGYPaths(home string, disabled map[string]bool) ([]string, error) {
	dir := filepath.Join(home, ".gemini", "config")
	paths := []string{filepath.Join(dir, "mcp_config.json"), filepath.Join(home, ".gemini", "antigravity", "mcp_config.json")}
	plugins := filepath.Join(dir, "plugins")
	entries, err := os.ReadDir(plugins)
	if errors.Is(err, os.ErrNotExist) {
		return paths, nil
	}
	if errors.Is(err, os.ErrPermission) { // nobody can tell which files are in it, so it stands for them
		paths = append(paths, plugins)
	}
	for _, e := range entries {
		if disabled[e.Name()] {
			continue
		}
		p := filepath.Join(plugins, e.Name())
		// A plugin can be a link to a folder. Ignore loose files in plugins.
		if !e.IsDir() {
			info, statErr := os.Stat(p)
			if !errors.Is(statErr, os.ErrPermission) && (statErr != nil || !info.IsDir()) {
				continue
			}
		}
		paths = append(paths, filepath.Join(p, "mcp_config.json"))
	}
	return paths, err
}

type configFile struct{ rel, format string }

// Antigravity reads a folder with each of these names, also when a repository has several of them.
var agyFolders = []string{".agents", ".agent", "_agents", "_agent"}

// configFiles lists the MCP config files that agents look for in a folder and that are there.
func configFiles(dir string) (found []configFile) {
	var folders []string
	seen := map[string]bool{}
	for _, name := range agyFolders {
		if real, err := filepath.EvalSymlinks(filepath.Join(dir, name)); err == nil && !seen[real] { // one can be a link to another
			seen[real] = true
			folders = append(folders, name)
		}
	}
	files := []configFile{{".mcp.json", "claude"}}
	for _, folder := range folders {
		files = append(files, configFile{filepath.Join(folder, "mcp_config.json"), "agy"})
	}
	files = append(files, configFile{".codex/config.toml", "codex"}, configFile{".cursor/mcp.json", "cursor"}, configFile{".vscode/mcp.json", "vscode"})
	for _, rel := range OpenCodeConfigFiles {
		files = append(files, configFile{rel, "opencode"})
	}
	for _, folder := range folders {
		plugins, _ := os.ReadDir(filepath.Join(dir, folder, "plugins"))
		for _, e := range plugins {
			files = append(files, configFile{filepath.Join(folder, "plugins", e.Name(), "mcp_config.json"), "agy"})
		}
	}
	for _, f := range files {
		if _, err := os.Lstat(filepath.Join(dir, f.rel)); err == nil {
			found = append(found, f)
		}
	}
	return found
}

// InspectFolder reads the MCP config files that agents look for in a folder.
func InspectFolder(dir string) ([]DiscoveredConfig, GitAnswer) {
	git := askGit(dir, append([]string{".mcp.json", ".codex", ".cursor", ".opencode", ".vscode", "opencode.json", "opencode.jsonc"}, agyFolders...)...)
	var configs []DiscoveredConfig
	for _, f := range configFiles(dir) {
		cfg, _ := readConfig(dir, filepath.Join(dir, f.rel), f.format)
		cfg.addGit(git, f.rel)
		configs = append(configs, *cfg)
	}
	return configs, git
}

func checkKnownConfigs(dir string, seenFolders map[string]bool, report *ScanReport) {
	if seenFolders[dir] || len(configFiles(dir)) == 0 { // so that Git runs only where there is a file
		return
	}
	seenFolders[dir] = true
	configs, _ := InspectFolder(dir)
	report.Configs = append(report.Configs, configs...)
}

// GitAnswer says where a folder is in Git and what Git shares there.
type GitAnswer struct {
	Place  gitrepo.Place // empty outside every repository
	Err    error         // why Git does not say what it shares
	shared map[string]bool
}

// Shares reports whether Git shares a file, also when somebody deleted it in the folder. Without
// an answer it is true, because MCPScope never changes a shared file.
func (g GitAnswer) Shares(rel string) bool {
	for rel = filepath.Clean(rel); rel != "."; rel = filepath.Dir(rel) { // Git can share a link to the folder
		if g.shared[rel] {
			return true
		}
	}
	return g.Err != nil
}

func (cfg *DiscoveredConfig) addGit(git GitAnswer, rel string) {
	cfg.GitRoot, cfg.MainWorktree, cfg.GitTracked = git.Place.Top, git.Place.Main, git.Shares(rel)
}

// ErrNoGit reports a computer without Git.
var ErrNoGit = errors.New("Git is not installed")

// askGit asks Git once about several files or folders in dir.
func askGit(dir string, rels ...string) GitAnswer {
	place, err := Locate(dir)
	git := GitAnswer{Place: place, shared: map[string]bool{}}
	if errors.Is(err, gitrepo.ErrNotGit) {
		return git // Git also fails there, but nobody shares the files
	}
	shared, err := gitrepo.Shared(dir, rels...)
	switch {
	case errors.Is(err, exec.ErrNotFound):
		git.Err = ErrNoGit
	case err != nil:
		git.Err = errors.New(strings.TrimPrefix(err.Error(), "fatal: "))
	}
	for _, rel := range shared {
		git.shared[rel] = true
	}
	return git
}

// Locate is gitrepo.Locate, but a repository in the home folder or above it does not count. People
// keep their settings in one, and MCPScope must never take it for a project.
func Locate(dir string) (gitrepo.Place, error) {
	place, err := gitrepo.Locate(dir)
	if err == nil && (HoldsHome(place.Top) || HoldsHome(place.Main)) {
		return gitrepo.Place{}, gitrepo.ErrNotGit
	}
	return place, err
}

// Compare the home folder with scan roots and Git paths in their physical form.
func resolvedHome(home string) string {
	if real, err := filepath.EvalSymlinks(home); err == nil {
		return real
	}
	return filepath.Clean(home)
}

// HoldsHome reports whether a folder is the home folder or one above it.
func HoldsHome(dir string) bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(dir, resolvedHome(home))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// DetectForeignManager identifies whether a config is owned by B3 or mcpscope.
// B3 markers are checked before path heuristics so conflicting markers never misclassify as mcpscope.
func DetectForeignManager(cfgPath, symlinkTarget, content string) string {
	isB3 := strings.Contains(content, "b3-managed-mcp-ids-v1") ||
		strings.Contains(content, "b3-generated") ||
		strings.Contains(symlinkTarget, ".agent-ssot") ||
		strings.Contains(symlinkTarget, "/.b3/") ||
		strings.Contains(symlinkTarget, "b3-repo-mcp") ||
		strings.Contains(cfgPath, "b3-repo-mcp")
	if isB3 {
		return "b3"
	}
	centralPrefix := filepath.Clean(filepath.Join(manifest.DefaultStateDir(), "rendered")) + string(filepath.Separator)
	cleanTarget := ""
	if symlinkTarget != "" {
		cleanTarget = filepath.Clean(symlinkTarget)
	}
	cleanCfg := ""
	if cfgPath != "" {
		cleanCfg = filepath.Clean(cfgPath)
	}
	isScope := strings.Contains(content, "mcpscope-managed-mcp-ids-v1") ||
		strings.Contains(content, "mcpscope-generated") ||
		strings.Contains(symlinkTarget, ".local/mcpscope") ||
		strings.Contains(cfgPath, ".local/mcpscope") ||
		(cleanTarget != "" && strings.HasPrefix(cleanTarget, centralPrefix)) ||
		(cleanCfg != "" && strings.HasPrefix(cleanCfg, centralPrefix)) ||
		(strings.Contains(symlinkTarget, "/rendered/") && strings.Contains(symlinkTarget, "mcpscope")) ||
		(strings.Contains(cfgPath, "/rendered/") && strings.Contains(cfgPath, "mcpscope")) ||
		strings.HasSuffix(symlinkTarget, "/agy/mcpscope-repo")
	if isScope {
		return "mcpscope"
	}
	return ""
}

// ParseCodexMCPTableServerID extracts the top-level server key from a TOML
// section header such as `mcp_servers.notion`, `mcp_servers."a.b"`, or `mcp_servers.'a.b'.env`.
func ParseCodexMCPTableServerID(section string) (string, bool) {
	if !strings.HasPrefix(section, "mcp_servers.") {
		return "", false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(section, "mcp_servers."))
	if rest == "" {
		return "", false
	}
	if rest[0] == '"' {
		var b strings.Builder
		escaped := false
		for i := 1; i < len(rest); i++ {
			c := rest[i]
			if escaped {
				b.WriteByte(c)
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				return b.String(), b.Len() > 0
			}
			b.WriteByte(c)
		}
		return "", false
	}
	if rest[0] == '\'' {
		end := strings.IndexByte(rest[1:], '\'')
		if end <= 0 {
			return "", false
		}
		return rest[1 : 1+end], true
	}
	id := strings.TrimSpace(strings.SplitN(rest, ".", 2)[0])
	return id, id != ""
}

// LinkedWorktrees returns realpaths of all linked git worktrees OTHER than repoAbs. repoAbs can also be the
// Git folder of the repository.
func LinkedWorktrees(repoAbs string) []string {
	main, _ := os.Stat(repoAbs)
	place, err := gitrepo.Locate(repoAbs)
	if errors.As(err, new(*gitrepo.Borrowed)) {
		return nil
	}
	if _, err := os.Stat(filepath.Join(repoAbs, "HEAD")); err == nil && place.Top != repoAbs {
		place.Common = repoAbs
	}
	if place.Common == "" {
		return nil
	}
	var wts []string
	for _, line := range worktreeList(repoAbs) {
		wt, ok := strings.CutPrefix(line, "worktree ")
		if !ok {
			continue
		}
		fi, err := os.Stat(wt)
		if realWT, e := filepath.EvalSymlinks(wt); err == nil && e == nil && !os.SameFile(fi, main) && gitrepo.Belongs(realWT, place.Common) {
			wts = append(wts, realWT)
		}
	}
	sort.Strings(wts)
	return wts
}

// worktreeList returns the lines in which Git tells the worktrees of a repository. Git before 2.36,
// as in Ubuntu 22.04, cannot end them with a zero byte. There it misses a path with a line break.
func worktreeList(repoAbs string) []string {
	list := []string{"worktree", "list", "--porcelain"}
	out, err := gitrepo.Command(repoAbs, append(list, "-z")...).Output()
	if err == nil {
		return strings.Split(string(out), "\x00")
	}
	const unknownOption = 129
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && exit.ExitCode() == unknownOption {
		out, err = gitrepo.Command(repoAbs, list...).Output()
	}
	if err != nil {
		return nil
	}
	return strings.Split(string(out), "\n")
}
