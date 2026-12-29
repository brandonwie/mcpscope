package manifest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// b3Manifest represents the read-only subset of B3's repo-capability-manifest.json
// imported into mcpscope without mutating B3.
type b3Manifest struct {
	Servers    map[string]b3Server    `json:"servers"`
	ServerSets map[string]b3ServerSet `json:"server_sets"`
	Repos      map[string]b3Repo      `json:"repos"`
}

type b3Server struct {
	Transport      string            `json:"transport"`
	URL            string            `json:"url"`
	Command        string            `json:"command"`
	Args           []string          `json:"args"`
	Env            map[string]string `json:"env"`
	StartupTimeout int               `json:"startup_timeout_sec"`
	AccessContract string            `json:"access_contract"`
	Vendors        []string          `json:"vendors"`
	OAuth          map[string]any    `json:"oauth"`

	// Launcher says how B3 turns command and args into the real command line.
	Launcher       string  `json:"launcher"`
	AdapterSource  string  `json:"adapter_source"`
	UVOverrides    string  `json:"uv_overrides"`
	SecretSource   string  `json:"secret_source"`
	SecretKey      string  `json:"secret_key"`
	AWSSecretID    string  `json:"aws_secret_id"`
	AWSSecretField string  `json:"aws_secret_field"`
	AWSProfile     string  `json:"aws_profile"`
	AWSRegion      string  `json:"aws_region"`
	Template       string  `json:"credential_template"`
	ConnectTimeout float64 `json:"connect_timeout_seconds"`
}

// commandArgs returns the full argument list of a stdio server. It returns false
// for a launcher that MCPScope does not know, because command and args alone
// would start the wrong program.
func (s b3Server) commandArgs() ([]string, bool) {
	switch s.Launcher {
	case "", "direct":
		return s.Args, true
	case "postgres_mcp_lazy":
	default:
		return nil, false
	}
	if s.AdapterSource == "" || strings.Count(s.Template, "{secret}") != 1 {
		return nil, false
	}
	args := append([]string(nil), s.Args...)
	if s.UVOverrides != "" {
		args = append(args, "--overrides", s.UVOverrides)
	}
	args = append(args, "python", s.AdapterSource)
	switch {
	case s.AWSSecretID != "" && s.AWSProfile != "" && s.AWSRegion != "":
		args = append(args, "--aws-secret-id", s.AWSSecretID, "--aws-profile", s.AWSProfile, "--aws-region", s.AWSRegion)
		if s.AWSSecretField != "" {
			args = append(args, "--aws-secret-field", s.AWSSecretField)
		}
	case s.SecretSource != "" && s.SecretKey != "":
		args = append(args, "--env-file", s.SecretSource, "--secret-key", s.SecretKey)
	default:
		return nil, false
	}
	timeout := s.ConnectTimeout
	if timeout <= 0 {
		timeout = 5
	}
	return append(args, "--uri-template", s.Template, "--connect-timeout-seconds", strconv.FormatFloat(timeout, 'f', -1, 64)), true
}

type b3ServerSet struct {
	Servers []string `json:"servers"`
}

type b3Repo struct {
	Path string `json:"path"`
	MCP  struct {
		ServerSets []string                `json:"server_sets"`
		Servers    map[string]ServerToggle `json:"servers"`
		Vendors    map[string]struct {
			Mode string `json:"mode"`
		} `json:"vendors"`
	} `json:"mcp"`
}

// B3's shared launchers live beside its config. Keep a stable link into the
// checkout when one was used, even if the checkout moves later.
func b3SharedDir(path string) string {
	dir := func(p string) string {
		config := filepath.Dir(p)
		parent := filepath.Dir(config)
		if filepath.Base(config) == "config" && filepath.Base(parent) == ".agent-ssot" {
			return parent
		}
		return ""
	}
	shared := dir(path)
	if shared == "" { // the manifest itself may be a link
		if real, err := filepath.EvalSymlinks(path); err == nil {
			shared = dir(real)
		}
	}
	if shared == "" {
		return ""
	}
	if portable := ContractHome(shared); portable != shared {
		return portable
	}
	// A resolved manifest may use the physical spelling of a linked home.
	home, err := os.UserHomeDir()
	if err == nil {
		if real, err := filepath.EvalSymlinks(home); err == nil {
			if rel, err := filepath.Rel(real, shared); err == nil && filepath.IsLocal(rel) {
				return filepath.Join("$HOME", rel)
			}
		}
	}
	return shared
}

// Agents start in the target worktree. Only rebase paths in B3's shared
// directory, leaving flags and project-relative arguments as they are.
func b3LaunchPath(shared, word string) string {
	rel, ok := strings.CutPrefix(strings.TrimPrefix(word, "./"), ".agent-ssot/")
	if shared == "" || !ok || !filepath.IsLocal(rel) {
		return word
	}
	return filepath.Join(shared, rel)
}

// ImportB3 reads a B3 repo-capability-manifest.json read-only and converts it
// into a portable mcpscope Manifest. Remote servers become "broker" servers;
// servers declaring a static public PKCE OAuth client (clientId + callbackPort,
// e.g. Slack) preserve their public OAuth config so MCPScope can coordinate one
// shared login across all vendors.
func ImportB3(path string) (*Manifest, error) {
	m, _, err := ImportB3WithSkipped(path)
	return m, err
}

// ImportB3WithSkipped also returns the servers whose launcher is unknown.
func ImportB3WithSkipped(path string) (*Manifest, []string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read B3 manifest %s: %w", path, err)
	}
	var src b3Manifest
	if err := json.Unmarshal(raw, &src); err != nil {
		return nil, nil, fmt.Errorf("parse B3 manifest %s: %w", path, err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, nil, err
	}
	shared := b3SharedDir(abs)
	var skipped []string

	out := &Manifest{
		SchemaVersion: SchemaVersion,
		Broker:        DefaultBroker(),
		Servers:       map[string]ServerConfig{},
		Repos:         map[string]RepoConfig{},
	}

	for name, s := range src.Servers {
		if s.Transport != "http" && s.Transport != "stdio" {
			continue
		}
		args, ok := s.commandArgs()
		if !ok {
			skipped = append(skipped, name)
			continue
		}
		if s.Transport == "stdio" {
			s.Command = b3LaunchPath(shared, s.Command)
			for i, arg := range args {
				args[i] = b3LaunchPath(shared, arg)
			}
		}
		var vendors []string
		for _, v := range s.Vendors {
			if validVendors[v] {
				vendors = append(vendors, v)
			}
		}
		sort.Strings(vendors)

		cfg := ServerConfig{
			Transport:      s.Transport,
			URL:            s.URL,
			Command:        s.Command,
			Args:           args,
			Env:            s.Env,
			StartupTimeout: s.StartupTimeout,
			AccessContract: s.AccessContract,
			Vendors:        vendors,
		}
		if s.Transport == "http" {
			if len(s.OAuth) > 0 {
				cid, _ := s.OAuth["clientId"].(string)
				if cid == "" {
					cid, _ = s.OAuth["client_id"].(string)
				}
				var port int
				if p, ok := s.OAuth["callbackPort"].(float64); ok {
					port = int(p)
				} else if p, ok := s.OAuth["callback_port"].(float64); ok {
					port = int(p)
				}
				if cid != "" {
					cfg.AuthTier = "broker"
					cfg.BrokerID = name
					cfg.OAuth = &OAuthConfig{
						ClientID:     cid,
						CallbackPort: port,
					}
				} else {
					cfg.AuthTier = "vendor_managed"
				}
			} else {
				cfg.AuthTier = "broker"
				cfg.BrokerID = name
			}
		} else {
			cfg.AuthTier = "none"
		}
		out.Servers[name] = cfg
	}

	for slug, r := range src.Repos {
		if r.Path == "" {
			continue
		}
		var vendors []string
		for v, cell := range r.MCP.Vendors {
			if validVendors[v] && cell.Mode == "per_repo" {
				vendors = append(vendors, v)
			}
		}
		sort.Strings(vendors)
		if len(vendors) == 0 {
			continue
		}

		toggles := map[string]ServerToggle{}
		for _, setName := range r.MCP.ServerSets {
			if ss, ok := src.ServerSets[setName]; ok {
				for _, srvName := range ss.Servers {
					if _, exists := out.Servers[srvName]; exists {
						toggles[srvName] = ServerToggle{Enabled: true}
					}
				}
			}
		}
		for srvName, t := range r.MCP.Servers {
			if _, exists := out.Servers[srvName]; exists {
				toggles[srvName] = t
			}
		}

		out.Repos[slug] = RepoConfig{
			Path:      r.Path,
			Worktrees: "auto",
			Vendors:   vendors,
			Servers:   toggles,
		}
	}

	if err := out.Validate(); err != nil {
		return nil, nil, fmt.Errorf("imported B3 manifest failed validation: %w", err)
	}
	sort.Strings(skipped)
	return out, skipped, nil
}
