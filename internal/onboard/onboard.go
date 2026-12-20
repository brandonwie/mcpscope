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
		if e.IsDir() {
			paths = append(paths, location{"agy", filepath.Join(plugins, e.Name(), "mcp_config.json")})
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
	plan     Plan
	catalog  *manifest.Manifest
	configs  map[string]manifest.ServerConfig
	files    map[string][]byte
	groups   map[string]int
	existing map[string]string
	taken    map[string]bool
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
		groups: map[string]int{}, existing: map[string]string{}, taken: map[string]bool{},
	}
	h := sha256.New()
	fingerprint := func(path string, raw []byte) {
		target, _ := filepath.EvalSymlinks(path)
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
	fingerprint(o.ManifestPath, raw)
	for _, name := range slices.Sorted(maps.Keys(i.catalog.Servers)) {
		s := i.catalog.Servers[name]
		i.existing[groupKey(s)] = name
		i.taken[name] = true
		i.taken[s.EffectiveBrokerID(name)] = true
	}
	for _, loc := range paths {
		raw, err := os.ReadFile(loc.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		fingerprint(loc.path, raw)
		i.files[loc.path] = raw
		i.plan.SourcesScanned = append(i.plan.SourcesScanned, loc.path)
		var servers map[string]any
		if loc.vendor == "codex" {
			servers, err = renderer.CodexServerTables(string(raw))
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
			i.plan.Warnings = append(i.plan.Warnings, "Cannot parse "+loc.path)
			continue
		}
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

func groupKey(s manifest.ServerConfig) string {
	if s.Transport == "http" {
		u, _ := manifest.CanonicalUpstreamURL(s.URL)
		return u + "\x00" + s.EffectiveAuthTier()
	}
	data, _ := json.Marshal([]any{s.Command, s.Args, slices.Sorted(maps.Keys(s.Env))})
	return string(data)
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
	if s == home || strings.HasPrefix(s, home+"/") {
		return "$HOME" + s[len(home):]
	}
	return s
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
		for k, v := range s.Headers {
			if manifest.CheckNoSecrets(k) != nil {
				return
			}
			if manifest.CheckNoSecretsKeyValue(k, v) != nil {
				c.HasInlineSecrets = true
			} else if manifest.IsSafeSecretRef(v) || strings.EqualFold(k, "Authorization") {
				s.AuthTier = "vendor_managed"
			}
		}
		if c.HasInlineSecrets && obj["oauth"] == nil {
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
		if c.HasInlineSecrets {
			c.SkipReason = "inline_secrets"
		} else if s.Command == "" {
			c.SkipReason = "missing_command"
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
	if name, ok := i.existing[key]; ok {
		c.ID = name
		c.AlreadyInCatalog = true
		c.Importable, c.VaultImportable, c.SkipReason = false, false, "already_in_catalog"
	}
	i.taken[c.ID] = true
	i.groups[key] = len(i.plan.Candidates)
	i.configs[c.ID] = s
	i.plan.Candidates = append(i.plan.Candidates, c)
}
