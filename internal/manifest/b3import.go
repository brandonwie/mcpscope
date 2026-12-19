package manifest

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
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
}

type b3ServerSet struct {
	Servers []string `json:"servers"`
}

type b3Repo struct {
	Path  string `json:"path"`
	Mount string `json:"mount"`
	MCP   struct {
		ServerSets []string                `json:"server_sets"`
		Servers    map[string]ServerToggle `json:"servers"`
		Vendors    map[string]struct {
			Mode string `json:"mode"`
		} `json:"vendors"`
	} `json:"mcp"`
}

// ImportB3 reads a B3 repo-capability-manifest.json read-only and converts it
// into a portable mcpscope Manifest. Remote servers become "broker" servers;
// servers declaring a static public PKCE OAuth client (clientId + callbackPort,
// e.g. Slack) preserve their public OAuth config so MCPScope can coordinate one
// shared login across all vendors.
func ImportB3(path string) (*Manifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read B3 manifest %s: %w", path, err)
	}
	var src b3Manifest
	if err := json.Unmarshal(raw, &src); err != nil {
		return nil, fmt.Errorf("parse B3 manifest %s: %w", path, err)
	}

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
			Args:           s.Args,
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

		mount := "local_stub"
		if r.Mount == "root" {
			mount = "direct"
		}
		out.Repos[slug] = RepoConfig{
			Path:      r.Path,
			Mount:     mount,
			Worktrees: "auto",
			Vendors:   vendors,
			Servers:   toggles,
		}
	}

	if err := out.Validate(); err != nil {
		return nil, fmt.Errorf("imported B3 manifest failed validation: %w", err)
	}
	return out, nil
}
