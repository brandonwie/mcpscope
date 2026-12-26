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

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
	"github.com/brandonwie/mcpscope/internal/toml"
	"github.com/brandonwie/mcpscope/internal/words"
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
	Name              string   `json:"name"`       // in the settings of the agent
	FinalName         string   `json:"final_name"` // in MCPScope, the same as ID
	Reason            string   `json:"reason"`     // what an import does with it, or why it cannot, for people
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

	keyElsewhere bool // a header takes its key from the environment or from another key store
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
	manifestRaw   []byte
	configs       map[string]manifest.ServerConfig
	files         map[string][]byte
	targets       map[string]string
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
		return nil, "", 0, errors.New("it is not a normal file")
	}
	if fi.Size() > maxGlobalConfigBytes {
		return nil, "", 0, fmt.Errorf("it is larger than %d MB", maxGlobalConfigBytes>>20)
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
		targets: map[string]string{},
		groups:  map[string]int{}, existing: map[string]string{}, existingVault: map[string]string{}, taken: map[string]bool{},
	}
	h := sha256.New()
	fingerprint := func(path, target string, raw []byte) {
		if target == "" {
			target, _ = filepath.EvalSymlinks(path)
		}
		fmt.Fprintf(h, "%s\x00%s\x00%x\n", path, target, sha256.Sum256(raw))
	}
	i.manifestRaw, err = os.ReadFile(o.ManifestPath)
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
	// Of the settings file, only the servers that a candidate meets belong to the plan, and the
	// candidates below show them. A switch in between changes nothing that the user agreed to.
	fmt.Fprintln(h, o.ManifestPath)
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
		raw, target, _, err := readRegularFileLimited(loc.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			i.warn("MCPScope skipped %s, because it cannot read the file: %v.", words.Path(loc.path), err)
			continue
		}
		i.files[loc.path] = raw
		i.targets[loc.path] = target
		i.plan.SourcesScanned = append(i.plan.SourcesScanned, loc.path)
		servers, err := scanner.Entries(loc.vendor, raw)
		if err != nil {
			fingerprint(loc.path, target, raw)
			i.warn("MCPScope skipped %s, because the file has a mistake: %v.", words.Path(loc.path), err)
			continue
		}
		i.addProjects(loc, raw)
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
			i.add(o.HomeDir, Source{loc.vendor, loc.path, name}, obj)
		}
	}
	i.checkNames()
	data, err := json.Marshal(i.plan.Candidates)
	if err != nil {
		return nil, err
	}
	h.Write(data)
	i.plan.PlanSHA256 = fmt.Sprintf("%x", h.Sum(nil))
	for n := range i.plan.Candidates {
		c := &i.plan.Candidates[n]
		c.FinalName, c.Reason = c.ID, c.reason()
	}
	return i, nil
}

// checkNames keeps both originals when two different candidates have the
// same name in the agents. In particular neither may be pruned as a copy.
func (i *inventory) checkNames() {
	seen, first := audit.ServerNames{}, map[string]*Candidate{}
	for n := range i.plan.Candidates {
		c := &i.plan.Candidates[n]
		for _, src := range c.Sources {
			prev := first[src.ServerName]
			if prev == c {
				continue // identical entries grouped into a single candidate
			}
			srv := audit.AuditedServer{Name: src.ServerName, URL: c.URL, Transport: c.Transport,
				HasInlineSecrets: c.HasInlineSecrets, SuggestedAuthTier: c.SuggestedAuthTier, CommandID: c.ID}
			if why := seen.Conflict(src.ConfigPath, srv); why != "" {
				for _, both := range []*Candidate{prev, c} {
					both.Importable, both.VaultImportable, both.SkipReason = false, false, "name_conflict"
				}
				i.warn("%s", why)
			} else if prev == nil {
				first[src.ServerName] = c
			}
		}
	}
}

// addProjects lists the folders that an agent knows. Claude Code can keep servers for each of them,
// and Codex only remembers whether it trusts them.
func (i *inventory) addProjects(loc location, raw []byte) {
	var root map[string]any
	switch loc.vendor {
	case "claude":
		_ = json.Unmarshal(scanner.WithoutMark(raw), &root) // the servers in it could be read already
	case "codex":
		root, _ = toml.Parse(string(raw))
	}
	projects, _ := root["projects"].(map[string]any)
	for _, path := range slices.Sorted(maps.Keys(projects)) {
		project, _ := projects[path].(map[string]any)
		entries, _ := project["mcpServers"].(map[string]any)
		names := []string{}
		for _, s := range scanner.ExtractJSONServerMap(entries) {
			if s.Name == manifest.GatewayServerName && !s.AlreadyBrokered {
				i.warn("%s has its own server named mcpscope for %s. Rename it, because MCPScope needs that name.", words.Path(loc.path), words.Path(path))
			}
			if !s.Disabled && !s.AlreadyBrokered && manifest.CheckNoSecrets(s.Name) == nil {
				names = append(names, s.Name)
			}
		}
		if path != "" && manifest.CheckNoSecrets(path) == nil && (loc.vendor == "codex" || len(names) > 0) {
			i.plan.ProjectHints = append(i.plan.ProjectHints, ProjectHint{path, loc.vendor, names})
		}
	}
}

func (i *inventory) warn(format string, args ...any) {
	i.plan.Warnings = append(i.plan.Warnings, words.Printable(fmt.Sprintf(format, args...)))
}

// reason explains every candidate, also one that can be imported: a line without a word looks broken.
func (c Candidate) reason() string {
	called := ""
	if c.ID != c.Name {
		called = " In MCPScope it is called " + c.ID + "."
	}
	switch {
	case c.SkipReason == "already_in_catalog" && called != "":
		return "Already in MCPScope, as " + c.ID + "."
	case c.SkipReason == "already_in_catalog":
		return "Already in MCPScope."
	case c.SkipReason == "vendor_managed" && c.keyElsewhere:
		return "The agent takes the key for this server from somewhere else, so MCPScope leaves it alone."
	case c.SkipReason == "vendor_managed":
		return "Each agent signs in to this server itself. MCPScope leaves it alone."
	case c.SkipReason == "inline_secrets":
		return "The entry contains a key or password. MCPScope does not copy it."
	case c.SkipReason == "invalid_header_key":
		return "A header needs a key. Enter it on one line in the agent settings and try again."
	case c.SkipReason == "missing_command":
		return "The entry has no command."
	case c.SkipReason == "invalid_or_nonportable_paths":
		return "The entry has a name, a path or a value that MCPScope cannot store."
	case c.SkipReason == "name_conflict":
		return "Your agents use this name for different servers or accounts. Give them different names before importing."
	case c.SkipReason == "conflicting_credentials":
		return "Your agents use different keys or settings for this server. Make them the same first."
	case c.VaultImportable:
		return "This server needs its key. To import it, also store the keys (--vault-headers)." + called
	}
	return "Ready to import." + called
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

// isNonSecretStaticHeader reports that the settings file may hold a header as it is. All others can
// hold a key, also under a name that nobody knows, so they go into the encrypted store.
func isNonSecretStaticHeader(k, v string) bool {
	return safeLiteralHeaders[strings.ToLower(strings.TrimSpace(k))] && !manifest.HoldsSecret(k, v) && manifest.CheckNoSecretsKeyValue(k, v) == nil
}

// agentFills finds what only one agent understands, such as ${input:token} of VS Code. MCPScope would
// write it to the others as it is.
var agentFills = regexp.MustCompile(`\{(?:env|file|input|command):[^{}]+\}`)

var nonSlug = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

func slug(s string) string {
	s = strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(s), "-"), "-_")
	if s == "" {
		return "server"
	}
	return s[:min(len(s), 54)]
}
func HeaderRef(id, key string) string { return manifest.VaultedHeaderPrefix + id + "/" + slug(key) }

// keyWords stand in front of a key in many headers. Alone, none of them is a key.
var keyWords = []string{"Bearer", "Basic", "Token"}

// CheckHeaderKey checks a key the same way on import and when a person supplies it.
func CheckHeaderKey(value string) error {
	words := strings.Fields(value)
	switch {
	case len(words) == 0, strings.ContainsAny(value, "\r\n"):
		return errors.New("the key must be one line that is not empty")
	case len(words) == 1 && slices.ContainsFunc(keyWords, func(word string) bool { return strings.EqualFold(word, words[0]) }):
		return fmt.Errorf("there is no key behind the word %s. If the key comes from a variable, that variable is empty", words[0])
	}
	return nil
}

var errHeaderKey = errors.New("the header needs a key on one line")

// keysOut returns a server as the settings hold it, and its keys, which belong in the key store. It
// fails when the settings cannot hold the server.
func keysOut(id string, s manifest.ServerConfig) (manifest.ServerConfig, []header, error) {
	s.Headers = maps.Clone(s.Headers)
	var keys []header
	for _, k := range slices.Sorted(maps.Keys(s.Headers)) {
		v := s.Headers[k]
		if s.AuthTier != "vaulted_header" || isNonSecretStaticHeader(k, v) {
			continue
		}
		ref := HeaderRef(id, k)
		if CheckHeaderKey(v) != nil {
			return s, nil, errHeaderKey
		}
		if slices.ContainsFunc(keys, func(h header) bool { return h.ref == ref }) {
			return s, nil, errors.New("two of them get the same name")
		}
		keys, s.Headers[k] = append(keys, header{ref, s.URL, v}), ref
	}
	m := manifest.Manifest{SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(), Servers: map[string]manifest.ServerConfig{id: s}, Repos: map[string]manifest.RepoConfig{}}
	return s, keys, m.Validate()
}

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

// hasKey reports that an address holds a credential. It is stricter than the display, which only
// hides what looks like one, because the settings file must never get a key.
func hasKey(address string) bool {
	if _, found := manifest.RedactText(address); found || manifest.CheckNoSecrets(address) != nil {
		return true
	}
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	for k, values := range u.Query() {
		if strings.EqualFold(k, "key") || strings.EqualFold(k, "sig") || strings.EqualFold(k, "signature") ||
			manifest.CheckNoSecretsKeyValue(k, "value") != nil || manifest.CheckNoSecrets(strings.Join(values, " ")) != nil {
			return true
		}
	}
	return u.User != nil
}

func (i *inventory) add(home string, src Source, obj map[string]any) {
	ds := scanner.ExtractJSONServerMap(map[string]any{src.ServerName: obj})[0]
	if ds.AlreadyBrokered {
		return
	}
	file := words.Path(src.ConfigPath)
	if src.ServerName == manifest.GatewayServerName {
		i.warn("%s has its own server named mcpscope. Rename it, because MCPScope needs that name.", file)
		return
	}
	if ds.Disabled {
		return
	}
	if manifest.CheckNoSecrets(src.ServerName) != nil {
		i.warn("MCPScope skipped a server in %s, because its name looks like a key.", file)
		return
	}
	skip := func(why string) { i.warn("MCPScope skipped %s in %s, because %s.", src.ServerName, file, why) }
	var raw struct {
		URL, ServerURL, Command string
		Args                    []string
		Headers, Env            map[string]string
	}
	data, _ := json.Marshal(obj)
	if json.Unmarshal(data, &raw) != nil {
		skip("it does not understand the entry")
		return
	}
	c := Candidate{
		Name: src.ServerName, Transport: ds.Transport, SuggestedAuthTier: ds.SuggestedAuthTier,
		HeaderKeys: ds.HeaderKeys, EnvKeys: ds.EnvKeys, Sources: []Source{src},
	}
	s := manifest.ServerConfig{Transport: ds.Transport, AuthTier: ds.SuggestedAuthTier}
	for k := range raw.Env {
		if manifest.CheckNoSecrets(k) != nil {
			skip("the name of a variable looks like a key")
			return
		}
	}
	if ds.Transport == "http" {
		s.URL = raw.URL
		if s.URL == "" {
			s.URL = raw.ServerURL
		}
		if manifest.IsReference(s.URL) {
			skip("the agent fills in a part of its address")
			return
		}
		if hasKey(s.URL) {
			skip("its address contains a key")
			return
		}
		if u, err := url.Parse(s.URL); err != nil || manifest.ValidateURL(s.URL, false) != nil || u.Fragment != "" {
			skip("MCPScope cannot use its address")
			return
		}
		c.URL = s.URL
		s.Headers = raw.Headers
		for k, v := range s.Headers {
			if manifest.CheckNoSecrets(k) != nil || manifest.IsForbiddenUpstreamHeader(k) {
				skip("it has a header that MCPScope may not send")
				return
			}
			c.HasInlineSecrets = c.HasInlineSecrets || !manifest.IsReference(v) && !isNonSecretStaticHeader(k, v)
		}
		c.keyElsewhere = ds.OwnAccess == scanner.OwnReference
		switch {
		case c.keyElsewhere || obj["oauth"] != nil || obj["bearer_token"] != nil:
			s.AuthTier, c.SkipReason = "vendor_managed", "vendor_managed"
		case c.HasInlineSecrets:
			s.AuthTier, c.VaultImportable = "vaulted_header", true
		case ds.OwnAccess == scanner.OwnSignIn:
			s.AuthTier, c.SkipReason = "vendor_managed", "vendor_managed"
		default:
			s.AuthTier, c.Importable = "broker", true
		}
		c.SuggestedAuthTier = s.AuthTier
		if c.Importable || c.VaultImportable {
			if _, _, err := keysOut(slug(src.ServerName), s); err != nil { // it would stop the whole import
				c.Importable, c.VaultImportable, c.SkipReason = false, false, "invalid_or_nonportable_paths"
				if errors.Is(err, errHeaderKey) {
					c.SkipReason = "invalid_header_key"
				}
			}
		}
	} else {
		s.Command, s.Env = contract(home, raw.Command), raw.Env
		for _, arg := range raw.Args {
			s.Args = append(s.Args, contract(home, arg))
		}
		for k, v := range s.Env {
			s.Env[k] = contract(home, v)
		}
		c.HasInlineSecrets = ds.HasInlineSecrets
		c.keyElsewhere = slices.ContainsFunc(append(slices.Collect(maps.Values(s.Env)), s.Args...), agentFills.MatchString)
		if c.HasInlineSecrets {
			c.SkipReason = "inline_secrets"
		} else if c.keyElsewhere {
			c.SkipReason = "vendor_managed"
		} else if s.Command == "" {
			c.SkipReason = "missing_command"
		} else if _, _, err := keysOut(slug(src.ServerName), s); err != nil { // such as the home folder of someone else
			c.SkipReason = "invalid_or_nonportable_paths"
		} else {
			c.Command, c.Args, c.Importable = s.Command, s.Args, true
		}
	}
	if len(ds.Options) > 0 && (c.Importable || c.VaultImportable) {
		i.warn("%s", words.LostSettings(src.ServerName, src.ConfigPath, ds.Options))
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
