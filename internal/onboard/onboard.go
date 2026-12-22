// Package onboard inventories known global MCP configurations without visiting
// project paths, launching commands or contacting upstreams.
package onboard

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

type Options struct{ HomeDir, ClaudeConfigDir, CodexHome, AppSupportDir, ManifestPath, StateDir string }
type Plan struct {
	PlanSHA256     string        `json:"plan_sha256"`
	SourcesScanned []string      `json:"sources_scanned"`
	Candidates     []Candidate   `json:"candidates"`
	ProjectHints   []ProjectHint `json:"project_hints"`
	Warnings       []string      `json:"warnings"`
}
type Candidate struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Transport         string   `json:"transport"`
	URL               string   `json:"url,omitempty"`
	Command           string   `json:"command,omitempty"`
	Args              []string `json:"args,omitempty"`
	SuggestedAuthTier string   `json:"suggested_auth_tier"`
	HeaderKeys        []string `json:"header_keys,omitempty"`
	EnvKeys           []string `json:"env_keys,omitempty"`
	HasInlineSecrets  bool     `json:"has_inline_secrets"`
	VaultImportable   bool     `json:"vault_importable"`
	Importable        bool     `json:"importable"`
	AlreadyInCatalog  bool     `json:"already_in_catalog"`
	SkipReason        string   `json:"skip_reason,omitempty"`
	Sources           []Source `json:"sources"`
}
type Source struct {
	Vendor     string `json:"vendor"`
	ConfigPath string `json:"config_path"`
	ServerName string `json:"server_name"`
}
type ProjectHint struct {
	RepoPath string   `json:"repo_path"`
	Vendor   string   `json:"vendor"`
	Servers  []string `json:"servers"`
}

func (o *Options) defaults() error {
	if o.HomeDir != "" {
		if o.StateDir == "" {
			o.StateDir = filepath.Join(o.HomeDir, ".mcpscope")
		}
		if o.ManifestPath == "" {
			o.ManifestPath = filepath.Join(o.HomeDir, ".mcpscope", "manifest.json")
		}
	} else {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		o.HomeDir = home
		if o.ClaudeConfigDir == "" {
			o.ClaudeConfigDir = os.Getenv("CLAUDE_CONFIG_DIR")
		}
		if o.CodexHome == "" {
			o.CodexHome = os.Getenv("CODEX_HOME")
		}
	}
	if o.ClaudeConfigDir == "" {
		o.ClaudeConfigDir = o.HomeDir
	}
	if o.CodexHome == "" {
		o.CodexHome = filepath.Join(o.HomeDir, ".codex")
	}
	if o.AppSupportDir == "" {
		o.AppSupportDir = filepath.Join(o.HomeDir, ".config")
		if runtime.GOOS == "darwin" {
			o.AppSupportDir = filepath.Join(o.HomeDir, "Library", "Application Support")
		}
	}
	if o.ManifestPath == "" {
		o.ManifestPath = manifest.DefaultManifestPath()
	}
	if o.StateDir == "" {
		o.StateDir = manifest.DefaultStateDir()
	}
	return nil
}

type location struct{ vendor, path string }

func (o Options) locations() ([]location, error) {
	gemini := filepath.Join(o.HomeDir, ".gemini")
	paths := []location{
		{"claude", filepath.Join(o.ClaudeConfigDir, ".claude.json")},
		{"codex", filepath.Join(o.CodexHome, "config.toml")},
		{"agy", filepath.Join(gemini, "config", "mcp_config.json")},
		{"agy", filepath.Join(gemini, "antigravity", "mcp_config.json")},
	}
	plugins := filepath.Join(gemini, "config", "plugins")
	entries, err := os.ReadDir(plugins)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, e := range entries {
		p := filepath.Join(plugins, e.Name())
		if fi, serr := os.Stat(p); serr == nil && fi.IsDir() {
			paths = append(paths, location{"agy", filepath.Join(p, "mcp_config.json")})
		}
	}
	return append(paths,
		location{"cursor", filepath.Join(o.HomeDir, ".cursor", "mcp.json")},
		location{"vscode", filepath.Join(o.AppSupportDir, "Code", "User", "mcp.json")},
		location{"claude_desktop", filepath.Join(o.AppSupportDir, "Claude", "claude_desktop_config.json")},
	), nil
}

// Keep raw credentials entirely outside the public plan, even during apply.
type inventory struct {
	plan          Plan
	catalog       *manifest.Manifest
	configs       map[string]manifest.ServerConfig
	files         map[string][]byte
	targets       map[string]string
	modes         map[string]os.FileMode
	groups        map[string]int
	existing      map[string]string
	existingVault map[string]string
	taken         map[string]bool
}

const maxGlobalConfigBytes = 4 << 20

func readRegularFileLimited(path string) ([]byte, string, os.FileMode, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, "", 0, err
	}
	if !fi.Mode().IsRegular() {
		return nil, "", 0, fmt.Errorf("not a regular file: %s", path)
	}
	if fi.Size() > maxGlobalConfigBytes {
		return nil, "", 0, fmt.Errorf("config exceeds %d bytes: %s", maxGlobalConfigBytes, path)
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, "", 0, err
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		return nil, "", 0, err
	}
	return raw, target, fi.Mode().Perm(), nil
}

func Scan(o Options) (*Plan, error) {
	i, err := inspect(o)
	if err != nil {
		return nil, err
	}
	return &i.plan, nil
}

func inspect(o Options) (*inventory, error) {
	if err := o.defaults(); err != nil {
		return nil, err
	}
	paths, err := o.locations()
	if err != nil {
		return nil, err
	}
	i := &inventory{
		plan:    Plan{SourcesScanned: []string{}, Candidates: []Candidate{}, ProjectHints: []ProjectHint{}, Warnings: []string{}},
		configs: map[string]manifest.ServerConfig{}, files: map[string][]byte{},
		targets: map[string]string{}, modes: map[string]os.FileMode{},
		groups: map[string]int{}, existing: map[string]string{}, existingVault: map[string]string{}, taken: map[string]bool{},
	}
	h := sha256.New()
	fingerprint := func(path, target string, raw []byte) {
		if target == "" {
			target, _ = filepath.EvalSymlinks(path)
		}
		fmt.Fprintf(h, "%s\x00%s\x00%x\n", path, target, sha256.Sum256(raw))
	}
	raw, err := os.ReadFile(o.ManifestPath)
	if errors.Is(err, os.ErrNotExist) {
		i.catalog = &manifest.Manifest{SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(), Servers: map[string]manifest.ServerConfig{}, Repos: map[string]manifest.RepoConfig{}}
	} else if err != nil {
		return nil, err
	} else {
		i.catalog, err = manifest.Load(o.ManifestPath)
		if err != nil {
			return nil, err
		}
	}
	fingerprint(o.ManifestPath, "", raw)
	for _, name := range slices.Sorted(maps.Keys(i.catalog.Servers)) {
		s := i.catalog.Servers[name]
		if s.Transport == "http" && s.EffectiveAuthTier() == "vaulted_header" {
			u, _ := manifest.CanonicalUpstreamURL(s.URL)
			i.existingVault[u+"\x00"+name] = name
			i.existingVault[u+"\x00"+slug(name)] = name
		} else {
			i.existing[groupKey(s)] = name
		}
		i.taken[name] = true
		i.taken[s.EffectiveBrokerID(name)] = true
	}
	for _, loc := range paths {
		raw, target, mode, err := readRegularFileLimited(loc.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			i.plan.Warnings = append(i.plan.Warnings, "Skipped unreadable config "+loc.path+": "+err.Error())
			continue
		}
		i.files[loc.path] = raw
		i.targets[loc.path] = target
		i.modes[loc.path] = mode
		i.plan.SourcesScanned = append(i.plan.SourcesScanned, loc.path)
		var servers map[string]any
		if loc.vendor == "codex" {
			servers, err = renderer.CodexServerTables(string(raw))
			if err == nil {
				if projPaths, perr := renderer.CodexProjectPaths(string(raw)); perr == nil {
					for _, pp := range projPaths {
						if manifest.CheckNoSecrets(pp) == nil {
							i.plan.ProjectHints = append(i.plan.ProjectHints, ProjectHint{RepoPath: pp, Vendor: "codex", Servers: []string{}})
						}
					}
				}
			}
		} else {
			var root map[string]any
			err = json.Unmarshal(raw, &root)
			servers, _ = root["mcpServers"].(map[string]any)
			if servers == nil {
				servers, _ = root["servers"].(map[string]any)
			}
			if loc.vendor == "claude" {
				projects, _ := root["projects"].(map[string]any)
				for _, path := range slices.Sorted(maps.Keys(projects)) {
					project, _ := projects[path].(map[string]any)
					srvs, _ := project["mcpServers"].(map[string]any)
					names := []string{}
					for _, s := range scanner.ExtractJSONServerMap(srvs) {
						if s.Name == manifest.GatewayServerName && !s.AlreadyBrokered {
							i.plan.Warnings = append(i.plan.Warnings, "Reserved mcpscope project server in "+loc.path)
						}
						if !s.Disabled && !s.AlreadyBrokered && manifest.CheckNoSecrets(s.Name) == nil {
							names = append(names, s.Name)
						}
					}
					if len(names) > 0 && manifest.CheckNoSecrets(path) == nil {
						i.plan.ProjectHints = append(i.plan.ProjectHints, ProjectHint{path, loc.vendor, names})
					}
				}
			}
		}
		if err != nil {
			fingerprint(loc.path, target, raw)
			i.plan.Warnings = append(i.plan.Warnings, "Cannot parse "+loc.path)
			continue
		}
		// Agents rewrite these files during normal use, so only the MCP entries may
		// invalidate a reviewed plan.
		entries, err := json.Marshal(servers)
		if err != nil {
			return nil, err
		}
		fingerprint(loc.path, target, entries)
		for _, name := range slices.Sorted(maps.Keys(servers)) {
			obj, ok := servers[name].(map[string]any)
			if !ok {
				continue
			}
			if hdr, ok := obj["http_headers"]; ok {
				obj["headers"] = hdr
			}
			i.add(o.HomeDir, Source{loc.vendor, loc.path, name}, obj)
		}
	}
	data, _ := json.Marshal(i.plan)
	h.Write(data)
	i.plan.PlanSHA256 = fmt.Sprintf("%x", h.Sum(nil))
	return i, nil
}

func mapFingerprint(m map[string]string, foldKeys bool) string {
	if len(m) == 0 {
		return ""
	}
	h := sha256.New()
	keys := slices.Sorted(maps.Keys(m))
	if foldKeys {
		type kv struct{ k, v string }
		pairs := make([]kv, 0, len(m))
		for k, v := range m {
			pairs = append(pairs, kv{strings.ToLower(strings.TrimSpace(k)), v})
		}
		slices.SortFunc(pairs, func(a, b kv) int {
			if a.k != b.k {
				return strings.Compare(a.k, b.k)
			}
			return strings.Compare(a.v, b.v)
		})
		for _, p := range pairs {
			fmt.Fprintf(h, "%s\x00%s\x00", p.k, p.v)
		}
	} else {
		for _, k := range keys {
			fmt.Fprintf(h, "%s\x00%s\x00", k, m[k])
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func groupKey(s manifest.ServerConfig) string {
	if s.Transport == "http" {
		u, _ := manifest.CanonicalUpstreamURL(s.URL)
		tier := s.EffectiveAuthTier()
		if tier == "vaulted_header" {
			return u + "\x00" + tier + "\x00" + mapFingerprint(s.Headers, true)
		}
		return u + "\x00" + tier
	}
	data, _ := json.Marshal([]any{s.Command, s.Args, mapFingerprint(s.Env, false)})
	return string(data)
}

var safeLiteralHeaders = map[string]bool{
	"accept-language":  true,
	"user-agent":       true,
	"x-client-name":    true,
	"x-client-version": true,
	"x-workspace":      true,
	"x-region":         true,
	"x-env":            true,
	"x-environment":    true,
}

func isNonSecretStaticHeader(k, v string) bool {
	if !safeLiteralHeaders[strings.ToLower(strings.TrimSpace(k))] {
		return false
	}
	return manifest.CheckNoSecretsKeyValue(k, v) == nil && !manifest.IsSafeSecretRef(v)
}

var nonSlug = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

func slug(s string) string {
	s = strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(s), "-"), "-_")
	if s == "" {
		return "server"
	}
	return s[:min(len(s), 54)]
}
func HeaderRef(id, key string) string { return manifest.VaultedHeaderPrefix + id + "/" + slug(key) }

func contract(home, s string) string {
	if home == "" {
		return s
	}
	clean := filepath.Clean(home)
	if s == clean {
		return "$HOME"
	}
	return strings.ReplaceAll(s, clean+"/", "$HOME/")
}

var credentialFlag = regexp.MustCompile(`(?i)(?:^|[[:space:]])(?:--?(?:[a-z0-9_-]+[-_])?(?:token|api[-_]?key|secret|password|authorization|header|bearer)(?:[=[:space:]]|$)|(?:token|secret|password|api[-_]?key)=|bearer[[:space:]])`)

func (i *inventory) add(home string, src Source, obj map[string]any) {
	ds := scanner.ExtractJSONServerMap(map[string]any{src.ServerName: obj})[0]
	if ds.AlreadyBrokered {
		return
	}
	if src.ServerName == manifest.GatewayServerName {
		i.plan.Warnings = append(i.plan.Warnings, "Reserved mcpscope server in "+src.ConfigPath)
		return
	}
	if ds.Disabled || manifest.CheckNoSecrets(src.ServerName) != nil {
		return
	}
	var raw struct {
		URL, ServerURL, Command string
		Args                    []string
		Headers, Env            map[string]string
	}
	data, _ := json.Marshal(obj)
	if json.Unmarshal(data, &raw) != nil {
		i.plan.Warnings = append(i.plan.Warnings, "Unsupported server in "+src.ConfigPath)
		return
	}
	c := Candidate{
		Name: src.ServerName, Transport: ds.Transport, SuggestedAuthTier: ds.SuggestedAuthTier,
		HeaderKeys: ds.HeaderKeys, EnvKeys: ds.EnvKeys, Sources: []Source{src},
	}
	s := manifest.ServerConfig{Transport: ds.Transport, AuthTier: ds.SuggestedAuthTier}
	for k := range raw.Env {
		if manifest.CheckNoSecrets(k) != nil {
			return
		}
	}
	if ds.Transport == "http" {
		s.URL = raw.URL
		if s.URL == "" {
			s.URL = raw.ServerURL
		}
		u, err := url.Parse(s.URL)
		if err != nil || manifest.ValidateURL(s.URL, false) != nil || manifest.CheckNoSecrets(s.URL) != nil || u.Fragment != "" {
			i.plan.Warnings = append(i.plan.Warnings, "Skipped unsafe URL in "+src.ConfigPath)
			return
		}
		for k, values := range u.Query() {
			if strings.EqualFold(k, "key") || strings.EqualFold(k, "sig") || strings.EqualFold(k, "signature") || manifest.CheckNoSecretsKeyValue(k, "value") != nil || manifest.CheckNoSecrets(strings.Join(values, " ")) != nil {
				i.plan.Warnings = append(i.plan.Warnings, "Skipped credential URL in "+src.ConfigPath)
				return
			}
		}
		c.URL = s.URL
		s.Headers = raw.Headers
		hasUnsupportedRef := false
		for k, v := range s.Headers {
			if manifest.CheckNoSecrets(k) != nil || manifest.IsForbiddenUpstreamHeader(k) {
				i.plan.Warnings = append(i.plan.Warnings, "Skipped server with forbidden/unsafe header in "+src.ConfigPath)
				return
			}
			if manifest.IsSafeSecretRef(v) {
				if !(strings.HasPrefix(v, "${") && strings.HasSuffix(v, "}")) {
					hasUnsupportedRef = true
					s.AuthTier = "vendor_managed"
				} else if strings.EqualFold(k, "Authorization") {
					s.AuthTier = "vendor_managed"
				}
				continue
			}
			// Fail closed: any non-allowlisted literal HTTP header value (including custom
			// API-key headers such as X-Auth-Key or Ocp-Apim-Subscription-Key) must be vaulted
			// rather than written in plaintext into manifest.json.
			if manifest.CheckNoSecretsKeyValue(k, v) != nil || !isNonSecretStaticHeader(k, v) {
				c.HasInlineSecrets = true
			}
		}
		if hasUnsupportedRef {
			s.AuthTier = "vendor_managed"
		} else if c.HasInlineSecrets && obj["oauth"] == nil {
			s.AuthTier = "vaulted_header"
		}
		c.SuggestedAuthTier = s.AuthTier
		c.VaultImportable = s.AuthTier == "vaulted_header"
		c.Importable = s.AuthTier == "broker"
		if s.AuthTier == "vendor_managed" {
			c.SkipReason = "vendor_managed"
		}
	} else {
		s.Command = contract(home, raw.Command)
		ds.HasInlineSecrets = ds.HasInlineSecrets || credentialFlag.MatchString(raw.Command) || manifest.CheckNoSecrets(raw.Command) != nil
		for _, arg := range raw.Args {
			if credentialFlag.MatchString(arg) || manifest.CheckNoSecrets(arg) != nil {
				ds.HasInlineSecrets = true
			}
			s.Args = append(s.Args, contract(home, arg))
		}
		s.Env = raw.Env
		for k, v := range s.Env {
			s.Env[k] = contract(home, v)
		}
		c.HasInlineSecrets = ds.HasInlineSecrets
		// Pre-validate stdio config against manifest invariants (e.g. uncontractable foreign home path).
		probe := manifest.Manifest{SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(), Servers: map[string]manifest.ServerConfig{slug(src.ServerName): s}, Repos: map[string]manifest.RepoConfig{}}
		if c.HasInlineSecrets {
			c.SkipReason = "inline_secrets"
		} else if s.Command == "" {
			c.SkipReason = "missing_command"
		} else if probe.Validate() != nil {
			c.SkipReason = "invalid_or_nonportable_paths"
		} else {
			c.Command, c.Args, c.Importable = s.Command, s.Args, true
		}
	}
	key := groupKey(s)
	if idx, ok := i.groups[key]; ok {
		prev := &i.plan.Candidates[idx]
		prev.Sources = append(prev.Sources, src)
		prev.HasInlineSecrets = prev.HasInlineSecrets || c.HasInlineSecrets
		other := i.configs[prev.ID]
		if !maps.Equal(s.Headers, other.Headers) || !maps.Equal(s.Env, other.Env) {
			prev.Importable, prev.VaultImportable, prev.SkipReason = false, false, "conflicting_credentials"
		}
		return
	}
	base := slug(src.ServerName)
	c.ID = base
	for n := 2; i.taken[c.ID] || c.ID == manifest.GatewayServerName; n++ {
		c.ID = fmt.Sprintf("%s-%d", base, n)
	}
	existingName, exists := i.existing[key]
	if !exists && s.Transport == "http" && s.EffectiveAuthTier() == "vaulted_header" {
		u, _ := manifest.CanonicalUpstreamURL(s.URL)
		if name, ok := i.existingVault[u+"\x00"+src.ServerName]; ok {
			existingName, exists = name, true
		} else if name, ok := i.existingVault[u+"\x00"+base]; ok {
			existingName, exists = name, true
		}
	}
	if exists {
		c.ID = existingName
		c.AlreadyInCatalog = true
		c.Importable, c.VaultImportable, c.SkipReason = false, false, "already_in_catalog"
	}
	i.taken[c.ID] = true
	i.groups[key] = len(i.plan.Candidates)
	i.configs[c.ID] = s
	i.plan.Candidates = append(i.plan.Candidates, c)
}
