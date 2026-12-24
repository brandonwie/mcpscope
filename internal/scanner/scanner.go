package scanner

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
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
	ParseError      string             `json:"parse_error,omitempty"`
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

	codexTableRe = regexp.MustCompile(`^\s*\[mcp_servers\.([^\]]+)\]\s*$`)
	tomlKVRe     = regexp.MustCompile(`^\s*([A-Za-z0-9_-]+)\s*=\s*(.+?)\s*$`)
	tomlStringRe = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"|'([^']*)'`)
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
	cleanHome := filepath.Clean(home)

	report := &ScanReport{
		RootsScanned: []string{},
		Configs:      []DiscoveredConfig{},
	}
	visitedDirs := map[devIno]bool{}
	seenFiles := map[string]bool{}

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
			return nil, errors.New("MCPScope does not scan the whole home folder, because macOS would ask for access to Documents, Downloads and more: choose a folder with code, such as ~/dev (--allow-home scans it anyway)")
		}
		info, err := os.Stat(realRoot)
		if err != nil || !info.IsDir() {
			return nil, fmt.Errorf("%s is not a folder that can be read", realRoot)
		}
		report.RootsScanned = append(report.RootsScanned, realRoot)
		walkRoot(realRoot, cleanHome, opts.MaxDepth, visitedDirs, seenFiles, report)
	}

	globalSeen := map[string]bool{}
	for _, path := range GlobalAGYPaths(home) {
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

	if repoRoot != "" {
		place, err := gitrepo.Locate(repoRoot)
		cfg.GitRoot, cfg.MainWorktree = place.Top, place.Main
		// Git also fails for a folder outside every repository, but nobody shares that file.
		if rel, rerr := filepath.Rel(repoRoot, cfgPath); rerr == nil && !strings.HasPrefix(rel, "..") && !errors.Is(err, gitrepo.ErrNotGit) {
			cfg.GitTracked = isPathGitTracked(repoRoot, rel)
		}
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		cfg.ParseError = fmt.Sprintf("the file cannot be read: %v", err)
		return &cfg, err
	}
	sum := sha256.Sum256(raw)
	cfg.SHA256 = hex.EncodeToString(sum[:])

	text := string(raw)
	cfg.ForeignManager = DetectForeignManager(cfgPath, cfg.SymlinkTarget, text)
	if manifest.HasSecretRefs(text) {
		cfg.HasSecretRefs = true
	}

	var servers []DiscoveredServer
	var parseErr error
	switch format {
	case "codex":
		servers, parseErr = parseCodexTOMLServers(text)
	case "opencode":
		servers, parseErr = parseOpenCodeJSONServers(raw)
	default:
		servers, parseErr = parseStandardJSONServers(raw)
	}
	if parseErr != nil {
		cfg.ParseError = fmt.Sprintf("the file is not valid JSON: %v", parseErr)
		if _, hasSec := manifest.RedactText(text); hasSec {
			cfg.ContainsSecrets = true
		}
	} else if servers != nil {
		cfg.Servers = servers
		// Scrub loopback MCPScope Bearer headers on AlreadyBrokered entries before
		// whole-file redaction so Phase 2 local tokens do not trigger false INLINE SECRET alarms.
		scrubbed := scrubBrokeredLoopbackBearers(text, format, servers)
		if _, hasSec := manifest.RedactText(scrubbed); hasSec {
			cfg.ContainsSecrets = true
		}
		for _, s := range servers {
			if s.HasInlineSecrets {
				cfg.ContainsSecrets = true
			}
			if s.HasSecretRefs {
				cfg.HasSecretRefs = true
			}
		}
	}
	return &cfg, nil
}

// ParseStdioShimArgs parses a rendered `mcpscope stdio-shim ... -- <cmd>` command line.
func ParseStdioShimArgs(cmd string, args []string) (repo, server string, ok bool) {
	base := strings.TrimSuffix(filepath.Base(cmd), ".exe")
	if base != "mcpscope" || len(args) < 7 || args[0] != "stdio-shim" {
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
		case "repo", "server", "manifest", "state-dir", "socket":
			if !hasEq {
				if i+1 >= len(args) {
					return "", "", false
				}
				i++
				val = args[i]
			}
			if flagName == "repo" {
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

func walkRoot(root, cleanHome string, maxDepth int, visited map[devIno]bool, seenFiles map[string]bool, report *ScanReport) {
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

		checkKnownConfigs(dir, seenFiles, report)
		// Linked worktrees can be outside the scanned tree. Inspect only
		// known config paths in them, without walking any external subtree.
		if _, e := os.Lstat(filepath.Join(dir, ".git")); e == nil {
			for _, wt := range LinkedWorktrees(dir) {
				checkKnownConfigs(wt, seenFiles, report)
			}
		}

		entries, err := os.ReadDir(dir)
		if err != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("Skipped the folder %s, because it cannot be read: %v", dir, err))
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

// GlobalAGYPaths inspects only known settings and one level of plugins.
func GlobalAGYPaths(home string) []string {
	dir := filepath.Join(home, ".gemini", "config")
	paths := []string{filepath.Join(dir, "mcp_config.json"), filepath.Join(home, ".gemini", "antigravity", "mcp_config.json")}
	entries, _ := os.ReadDir(filepath.Join(dir, "plugins"))
	for _, e := range entries {
		paths = append(paths, filepath.Join(dir, "plugins", e.Name(), "mcp_config.json"))
	}
	return paths
}

func checkKnownConfigs(dir string, seenFiles map[string]bool, report *ScanReport) {
	candidates := []struct{ rel, format string }{
		{".mcp.json", "claude"}, {".agents/mcp_config.json", "agy"},
		{filepath.Join(".codex", "config.toml"), "codex"},
		{filepath.Join(".cursor", "mcp.json"), "cursor"},
		{filepath.Join(".vscode", "mcp.json"), "vscode"},
	}
	for _, rel := range OpenCodeConfigFiles {
		candidates = append(candidates, struct{ rel, format string }{rel, "opencode"})
	}

	for _, c := range candidates {
		p := filepath.Join(dir, c.rel)
		if _, err := os.Lstat(p); err == nil {
			recordConfig(dir, p, c.format, seenFiles, report)
		}
	}

	pluginsDir := filepath.Join(dir, ".agents", "plugins")
	if entries, err := os.ReadDir(pluginsDir); err == nil {
		for _, e := range entries {
			p := filepath.Join(pluginsDir, e.Name(), "mcp_config.json")
			if _, err := os.Lstat(p); err == nil {
				recordConfig(dir, p, "agy", seenFiles, report)
			}
		}
	}
}

func recordConfig(repoRoot, cfgPath, format string, seenFiles map[string]bool, report *ScanReport) {
	if seenFiles[cfgPath] {
		return
	}
	seenFiles[cfgPath] = true
	cfg, _ := InspectConfigFile(repoRoot, cfgPath, format)
	if cfg != nil {
		report.Configs = append(report.Configs, *cfg)
	}
}

func isPathGitTracked(repoRoot, rel string) bool {
	// Git would start the file monitor that the repository names, and a scan starts nothing.
	cmd := exec.Command("git", "-c", "core.fsmonitor=false", "-C", repoRoot, "--literal-pathspecs", "ls-files", "-z", "--", rel)
	out, err := cmd.Output()
	return err != nil || len(out) > 0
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

func parseStandardJSONServers(raw []byte) ([]DiscoveredServer, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	serversRaw, ok := doc["mcpServers"].(map[string]any)
	if !ok {
		serversRaw, ok = doc["servers"].(map[string]any)
	}
	if !ok {
		return nil, nil
	}
	return extractJSONServerMap(serversRaw), nil
}

// OpenCodeConfigFiles lists the project files OpenCode 2 merges, weakest first.
// A later file replaces the whole entry of a server with the same name.
var OpenCodeConfigFiles = []string{
	"opencode.json",
	"opencode.jsonc",
	filepath.Join(".opencode", "opencode.json"),
	filepath.Join(".opencode", "opencode.jsonc"),
}

func parseOpenCodeJSONServers(raw []byte) ([]DiscoveredServer, error) {
	var doc map[string]any
	if err := json.Unmarshal(stripJSONC(raw), &doc); err != nil {
		return nil, err
	}
	mcpMap, ok := doc["mcp"].(map[string]any)
	if !ok {
		return nil, nil
	}
	// OpenCode 2 keeps servers under mcp.servers. It still reads the version 1
	// form, with the server names directly under mcp.
	all := map[string]any{}
	for name, v := range mcpMap {
		if name != "servers" && name != "timeout" {
			all[name] = v
		}
	}
	if nested, ok := mcpMap["servers"].(map[string]any); ok {
		for name, v := range nested {
			all[name] = v
		}
	}
	return extractJSONServerMap(all), nil
}

// stripJSONC turns JSON with comments and trailing commas into plain JSON.
// Strings stay untouched, so a URL such as "https://x" survives.
func stripJSONC(raw []byte) []byte {
	out := make([]byte, 0, len(raw))
	inString := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case inString:
			out = append(out, c)
			if c == '\\' && i+1 < len(raw) {
				i++
				out = append(out, raw[i])
			} else if c == '"' {
				inString = false
			}
		case c == '"':
			inString = true
			out = append(out, c)
		case c == '/' && i+1 < len(raw) && raw[i+1] == '/':
			for i+1 < len(raw) && raw[i+1] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(raw) && raw[i+1] == '*':
			i += 2
			for i < len(raw) && !(raw[i] == '*' && i+1 < len(raw) && raw[i+1] == '/') {
				i++
			}
			i++
		case c == '}' || c == ']':
			end := len(out)
			for end > 0 && strings.IndexByte(" \t\r\n", out[end-1]) >= 0 {
				end--
			}
			if end > 0 && out[end-1] == ',' {
				out = append(out[:end-1], out[end:]...)
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return out
}

// ExtractJSONServerMap parses a JSON mcpServers/servers object into DiscoveredServer records.
func ExtractJSONServerMap(m map[string]any) []DiscoveredServer {
	return extractJSONServerMap(m)
}

func extractJSONServerMap(m map[string]any) []DiscoveredServer {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)

	out := make([]DiscoveredServer, 0, len(names))
	for _, name := range names {
		obj, ok := m[name].(map[string]any)
		if !ok {
			continue
		}
		ds := DiscoveredServer{Name: name}
		if dis, ok := obj["disabled"].(bool); ok && dis {
			ds.Disabled = true
		}
		if en, ok := obj["enabled"].(bool); ok && !en {
			ds.Disabled = true
		}
		if u, ok := obj["url"].(string); ok && u != "" {
			populateHTTPServer(&ds, u, obj["oauth"] != nil)
		} else if su, ok := obj["serverUrl"].(string); ok && su != "" {
			populateHTTPServer(&ds, su, obj["oauth"] != nil)
		} else {
			ds.Transport = "stdio"
			ds.SuggestedAuthTier = "none"
			command, _ := obj["command"].(string)
			args := stringItems(obj["args"])
			// OpenCode keeps the command and its arguments in one list.
			if words := stringItems(obj["command"]); len(words) > 0 {
				command, args = words[0], append(words[1:], args...)
			}
			ds.setCommand(command, args)
			markStdioShim(&ds)
		}

		envMap, ok := obj["env"].(map[string]any)
		if !ok {
			envMap, ok = obj["environment"].(map[string]any) // OpenCode
		}
		if ok {
			for k, v := range envMap {
				ds.EnvKeys = append(ds.EnvKeys, k)
				if s, ok := v.(string); ok {
					if manifest.HasSecretRefs(s) {
						ds.HasSecretRefs = true
					}
					if err := manifest.CheckNoSecretsKeyValue(k, s); err != nil {
						ds.HasInlineSecrets = true
					}
				}
			}
			sort.Strings(ds.EnvKeys)
		}
		if hdrMap, ok := obj["headers"].(map[string]any); ok {
			for k, v := range hdrMap {
				ds.HeaderKeys = append(ds.HeaderKeys, k)
				if s, ok := v.(string); ok {
					if manifest.HasSecretRefs(s) {
						ds.HasSecretRefs = true
					}
					if ds.AlreadyBrokered && strings.EqualFold(k, "Authorization") && isBearerHeaderValue(s) {
						continue
					}
					if err := manifest.CheckNoSecretsKeyValue(k, s); err != nil {
						ds.HasInlineSecrets = true
					}
				}
			}
			sort.Strings(ds.HeaderKeys)
		}
		out = append(out, ds)
	}
	return out
}

func stringItems(list any) []string {
	items, _ := list.([]any)
	var out []string
	for _, item := range items {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// setCommand masks keys and passwords: people read the command before they trust it, and they
// share what they see.
func (ds *DiscoveredServer) setCommand(command string, args []string) {
	var found bool
	ds.Command, ds.Args, found = manifest.RedactCommand(command, args)
	// The settings file also refuses a few harmless words, such as "Authorization: Bearer ${KEY}".
	refused := func(word string) bool { return manifest.CheckNoSecrets(word) != nil }
	ds.HasInlineSecrets = ds.HasInlineSecrets || found || refused(command) || slices.ContainsFunc(args, refused)
	ds.HasSecretRefs = ds.HasSecretRefs || manifest.HasSecretRefs(command) || slices.ContainsFunc(args, manifest.HasSecretRefs)
}

func populateHTTPServer(ds *DiscoveredServer, rawURL string, hasStaticOAuth bool) {
	ds.Transport = "http"
	redacted, hasSec := manifest.RedactText(rawURL)
	ds.URL = redacted
	ds.HasInlineSecrets = ds.HasInlineSecrets || hasSec
	if isLoopbackProxyPath(rawURL) {
		ds.AlreadyBrokered = true
		ds.SuggestedAuthTier = "already_brokered"
		return
	}
	ds.SuggestedAuthTier = suggestTier(rawURL, hasStaticOAuth)
}

func isLoopbackProxyPath(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	if h != "127.0.0.1" && h != "localhost" && h != "::1" {
		return false
	}
	if _, ok := manifest.ParseGatewayPath(u.Path); ok {
		return true
	}
	_, _, ok := manifest.ParseBrokerPath(u.Path)
	return ok
}

// ParseCodexTOMLServers parses `[mcp_servers.<id>]` tables from a Codex config.toml read-only.
func ParseCodexTOMLServers(content string) ([]DiscoveredServer, error) {
	return parseCodexTOMLServers(content)
}

func parseCodexTOMLServers(content string) ([]DiscoveredServer, error) {
	var out []DiscoveredServer
	var current *DiscoveredServer
	var pendingHTTPHeaders, args []string
	var command string
	flush := func() {
		if current != nil {
			if command != "" || args != nil {
				current.setCommand(command, args)
			}
			if current.Transport == "" {
				if current.URL != "" {
					current.Transport = "http"
				} else {
					current.Transport = "stdio"
				}
			}
			if current.SuggestedAuthTier == "" {
				if current.Transport == "http" {
					if isLoopbackProxyPath(current.URL) {
						current.AlreadyBrokered = true
						current.SuggestedAuthTier = "already_brokered"
					} else {
						current.SuggestedAuthTier = suggestTier(current.URL, false)
					}
				} else {
					current.SuggestedAuthTier = "none"
				}
			}
			markStdioShim(current)
			for _, hdrVal := range pendingHTTPHeaders {
				checkVal := hdrVal
				if current.AlreadyBrokered {
					checkVal = stripLoopbackBearerFromTOMLHeaders(hdrVal)
				}
				if err := manifest.CheckNoSecrets(checkVal); err != nil {
					current.HasInlineSecrets = true
				}
			}
			sort.Strings(current.EnvKeys)
			out = append(out, *current)
			current = nil
			pendingHTTPHeaders, args, command = nil, nil, ""
		}
	}

	inEnvSubtable := false
	lines := strings.Split(content, "\n")
	for n := 0; n < len(lines); n++ {
		trimmed := strings.TrimSpace(lines[n])
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			if m := codexTableRe.FindStringSubmatch(trimmed); m != nil {
				rawName := strings.TrimSpace(m[1])
				// Handle [mcp_servers.<id>.env] nested env tables cleanly.
				if strings.HasSuffix(rawName, ".env") && current != nil {
					base := strings.Trim(strings.TrimSuffix(rawName, ".env"), `"' `)
					if base == current.Name {
						inEnvSubtable = true
						continue
					}
				}
				// Ignore other nested subtables like [mcp_servers.foo.tools.*]
				if !strings.HasPrefix(rawName, `"`) && strings.Contains(rawName, ".") {
					inEnvSubtable = false
					continue
				}
				name := strings.Trim(rawName, `"' `)
				flush()
				inEnvSubtable = false
				current = &DiscoveredServer{Name: name}
			} else {
				flush()
				inEnvSubtable = false
			}
			continue
		}
		if current == nil {
			continue
		}
		if m := tomlKVRe.FindStringSubmatch(trimmed); m != nil {
			key := m[1]
			val := strings.TrimSpace(m[2])
			unquoted := strings.Trim(val, `"'`)
			if inEnvSubtable {
				current.EnvKeys = append(current.EnvKeys, key)
				if manifest.HasSecretRefs(unquoted) {
					current.HasSecretRefs = true
				}
				if err := manifest.CheckNoSecretsKeyValue(key, unquoted); err != nil {
					current.HasInlineSecrets = true
				}
				continue
			}
			switch key {
			case "enabled":
				if strings.EqualFold(val, "false") {
					current.Disabled = true
				}
			case "url":
				populateHTTPServer(current, unquoted, false)
			case "command":
				current.Transport = "stdio"
				command = unquoted
			case "args":
				// A list can span several lines. A bracket inside a string does not end it.
				val = cutTOMLComment(val)
				for !strings.Contains(tomlStringRe.ReplaceAllString(val, ""), "]") && n+1 < len(lines) {
					n++
					val += " " + cutTOMLComment(lines[n])
				}
				for _, sm := range tomlStringRe.FindAllStringSubmatch(val, -1) {
					arg := sm[2]
					if sm[1] != "" {
						arg = unescapeTOML(sm[1])
					}
					args = append(args, arg)
				}
			case "env":
				if manifest.HasSecretRefs(val) {
					current.HasSecretRefs = true
				}
				if err := manifest.CheckNoSecrets(val); err != nil {
					current.HasInlineSecrets = true
				}
			case "http_headers":
				if manifest.HasSecretRefs(val) {
					current.HasSecretRefs = true
				}
				pendingHTTPHeaders = append(pendingHTTPHeaders, val)
			}
		}
	}
	flush()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// cutTOMLComment drops the comment of a line. A # inside a string starts none.
func cutTOMLComment(line string) string {
	quoted := tomlStringRe.FindAllStringIndex(line, -1)
	for i := range line {
		if line[i] == '#' && !slices.ContainsFunc(quoted, func(s []int) bool { return s[0] < i && i < s[1] }) {
			return line[:i]
		}
	}
	return line
}

// unescapeTOML reads the escapes of a string in double quotes, which are the ones of JSON.
func unescapeTOML(s string) string {
	var out string
	if json.Unmarshal([]byte(`"`+s+`"`), &out) != nil {
		return s
	}
	return out
}

var (
	loopbackBearerJSONRe = regexp.MustCompile(`(?i)"authorization"\s*:\s*"bearer\s+[A-Za-z0-9._~+/=-]{12,}"`)
	loopbackBearerTOMLRe = regexp.MustCompile(`(?i)(?:"authorization"|'authorization'|authorization)\s*=\s*(?:"bearer\s+[A-Za-z0-9._~+/=-]{12,}"|'bearer\s+[A-Za-z0-9._~+/=-]{12,}')`)
)

func isBearerHeaderValue(v string) bool {
	parts := strings.Fields(strings.TrimSpace(v))
	return len(parts) == 2 && strings.EqualFold(parts[0], "bearer") && len(parts[1]) >= 12
}

func stripLoopbackBearerFromTOMLHeaders(val string) string {
	return loopbackBearerTOMLRe.ReplaceAllString(val, "")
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

func scrubBrokeredLoopbackBearers(text, format string, servers []DiscoveredServer) string {
	hasBrokered := false
	brokeredSet := map[string]bool{}
	for _, s := range servers {
		if s.AlreadyBrokered {
			hasBrokered = true
			brokeredSet[s.Name] = true
		}
	}
	if !hasBrokered {
		return text
	}
	if format == "codex" {
		var out strings.Builder
		curBrokered := false
		for _, line := range strings.Split(text, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
				sec := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
				id, ok := ParseCodexMCPTableServerID(sec)
				curBrokered = ok && brokeredSet[id]
			} else if curBrokered {
				line = loopbackBearerTOMLRe.ReplaceAllString(line, "")
			}
			out.WriteString(line)
			out.WriteByte('\n')
		}
		return out.String()
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		return text
	}
	scrubMap := func(m map[string]any) {
		for name, rawSrv := range m {
			if !brokeredSet[name] {
				continue
			}
			if obj, ok := rawSrv.(map[string]any); ok {
				if hdrs, ok := obj["headers"].(map[string]any); ok {
					for hk, hv := range hdrs {
						if strings.EqualFold(hk, "Authorization") {
							if s, ok := hv.(string); ok && isBearerHeaderValue(s) {
								delete(hdrs, hk)
							}
						}
					}
				}
			}
		}
	}
	for _, topKey := range []string{"mcpServers", "servers", "mcp"} {
		if m, ok := doc[topKey].(map[string]any); ok {
			scrubMap(m)
			if topKey == "mcp" {
				if nested, ok := m["servers"].(map[string]any); ok {
					scrubMap(nested)
				}
			}
		}
	}
	if b, err := json.Marshal(doc); err == nil {
		return string(b)
	}
	return loopbackBearerJSONRe.ReplaceAllString(text, "")
}

func suggestTier(rawURL string, hasStaticOAuth bool) string {
	lower := strings.ToLower(rawURL)
	if hasStaticOAuth || strings.Contains(lower, "mcp.slack.com") ||
		strings.Contains(lower, "api.githubcopilot.com") ||
		strings.Contains(lower, "googleapis.com") {
		return "vendor_managed"
	}
	return "broker"
}

// LinkedWorktrees returns realpaths of all linked git worktrees OTHER than repoAbs.
func LinkedWorktrees(repoAbs string) []string {
	cmd := exec.Command("git", "-C", repoAbs, "worktree", "list", "--porcelain", "-z")
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	realMain, _ := filepath.EvalSymlinks(repoAbs)
	if realMain == "" {
		realMain = repoAbs
	}
	var wts []string
	for _, line := range strings.Split(string(out), "\x00") {
		if !strings.HasPrefix(line, "worktree ") {
			continue
		}
		wt := strings.TrimPrefix(line, "worktree ")
		if realWT, err := filepath.EvalSymlinks(wt); err == nil {
			wt = realWT
		} else {
			continue
		}
		if wt != "" && wt != realMain {
			wts = append(wts, wt)
		}
	}
	sort.Strings(wts)
	return wts
}
