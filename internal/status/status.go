// Package status builds the one snapshot that the CLI, the menu bar panel and the
// desktop window show, so that they always agree.
package status

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/cache"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/version"
)

// Snapshot is the document of `mcpscope status --json`. Installed apps decode it, so
// fields are only ever added.
type Snapshot struct {
	Version         string       `json:"version"`
	CLIVersion      string       `json:"cli_version"`
	DaemonVersion   string       `json:"daemon_version"`
	DaemonCommit    string       `json:"daemon_commit"`
	DaemonOutdated  bool         `json:"daemon_outdated"` // a daemon answers, and it is another build
	InstanceID      string       `json:"instance_id"`
	Revision        uint64       `json:"revision"` // the snapshot is at least this new; 0 when offline
	ManifestPath    string       `json:"manifest_path"`
	HomeDir         string       `json:"home_dir"`
	HasLegacyHome   bool         `json:"has_legacy_home"`
	BrokerReachable bool         `json:"broker_reachable"`
	BrokerTransport string       `json:"broker_transport"`
	BrokerURL       string       `json:"broker_url"`
	SocketPath      string       `json:"socket_path"`
	Cache           *cache.Stats `json:"cache"`
	Attention       []Attention  `json:"attention"`
	Catalog         []Server     `json:"catalog"`
	Repos           []Repo       `json:"repos"`

	stuck bool // the daemon runs but does not answer
}

// ServerInfo is what a catalog row and a repo row both say about a server.
type ServerInfo struct {
	StdioMode        string   `json:"stdio_mode,omitempty"`
	AllowDaemonStdio *bool    `json:"allow_daemon_stdio,omitempty"`
	Command          string   `json:"command,omitempty"`
	Args             []string `json:"args,omitempty"`
	Name             string   `json:"name"`
	Transport        string   `json:"transport"`
	AuthTier         string   `json:"auth_tier"`
	Account          string   `json:"account,omitempty"`
	BrokerID         string   `json:"broker_id,omitempty"`
	BrokerAlive      bool     `json:"broker_alive"`
	Killed           bool     `json:"killed"`
	OAuthStatus      string   `json:"oauth_status,omitempty"`
}

// Server is one catalog row.
type Server struct {
	ServerInfo
	URL               string     `json:"url,omitempty"`
	ToolCount         int        `json:"tool_count"`
	ReadOnlyToolCount int        `json:"readonly_tool_count"`
	Connected         bool       `json:"connected"`
	LastError         string     `json:"last_error,omitempty"` // may be old or harmless; Attention says what matters
	TokenExpiresAt    *time.Time `json:"token_expires_at,omitempty"`
	UsedBy            []string   `json:"used_by"`

	vaulted []string // names of the headers whose values are in the vault
}

// RepoServer is one server of a repo.
type RepoServer struct {
	ServerInfo
	Exposure string `json:"exposure"`
	Enabled  bool   `json:"enabled"`
}

// Repo is one connected repo.
type Repo struct {
	GatewayEnabled bool         `json:"gateway_enabled"`
	Slug           string       `json:"slug"`
	Path           string       `json:"path"`
	AbsPath        string       `json:"abs_path"`
	PathExists     bool         `json:"path_exists"`
	Worktrees      []Worktree   `json:"worktrees"`
	TrackOnly      bool         `json:"track_only"`
	Vendors        []string     `json:"vendors"`
	Servers        []RepoServer `json:"servers"`
}

// Collect reads the manifest, the repo folders and the daemon. When no daemon answers
// before ctx ends, the snapshot says what the files alone tell.
func Collect(ctx context.Context, manifestPath string) (*Snapshot, error) {
	m, err := migrate.LoadForStatus(manifestPath)
	if err != nil {
		return nil, err
	}
	client, err := broker.NewClient(m.Broker)
	if err != nil {
		return nil, err
	}
	s := &Snapshot{
		Version:         version.Version,
		CLIVersion:      version.Version,
		ManifestPath:    manifestPath,
		HomeDir:         manifest.DefaultHomeDir(),
		BrokerTransport: client.Transport,
		SocketPath:      client.SocketPath,
	}
	live := s.askDaemon(ctx, client)
	// The first read only told where the daemon is. A client that gets revision N expects
	// every change up to N in the same snapshot, so the manifest is read after the revision.
	if m, err = migrate.LoadForStatus(manifestPath); err != nil {
		return nil, err
	}
	s.BrokerURL = m.Broker.BaseURL
	s.HasLegacyHome = migrate.HasLegacyHome(manifestPath, m)
	s.addServers(m, live)
	s.addRepos(m)
	s.Attention = attention(s)
	return s, nil
}

// askDaemon returns the live state of each server by broker ID.
func (s *Snapshot) askDaemon(ctx context.Context, client *broker.Client) map[string]broker.ServerStatus {
	info, err := client.Info(ctx)
	var list []broker.ServerStatus
	if err == nil {
		list, err = client.ListServers(ctx)
	}
	if err != nil {
		var dial *net.OpError
		s.stuck = !errors.As(err, &dial) || dial.Op != "dial"
		return nil
	}
	s.BrokerReachable = true
	s.DaemonVersion, s.DaemonCommit = info.Version, info.Commit
	s.DaemonOutdated = otherBuild(info.Version, info.Commit, version.Version, version.Commit())
	s.InstanceID, s.Revision = info.InstanceID, info.Revision
	if stats, err := client.CacheStats(ctx); err == nil {
		s.Cache = stats
	}
	live := make(map[string]broker.ServerStatus, len(list))
	for _, st := range list {
		live[st.Name] = st
	}
	return live
}

// otherBuild compares two builds. Commits count only when both builds recorded one.
func otherBuild(daemonVersion, daemonCommit, ownVersion, ownCommit string) bool {
	return daemonVersion != ownVersion ||
		daemonCommit != "" && ownCommit != "" && daemonCommit != ownCommit
}

func (s *Snapshot) addServers(m *manifest.Manifest, live map[string]broker.ServerStatus) {
	paused := map[string]bool{}
	if !s.BrokerReachable {
		// The daemon keeps this file, so a pause is known without it.
		if raw, err := os.ReadFile(filepath.Join(manifest.DefaultStateDir(), "state", "kills.json")); err == nil {
			_ = json.Unmarshal(raw, &paused)
		}
	}
	slugs := slices.Sorted(maps.Keys(m.Repos))
	s.Catalog = make([]Server, 0, len(m.Servers))
	for _, name := range slices.Sorted(maps.Keys(m.Servers)) {
		srv := m.Servers[name]
		row := describe(name, srv)
		for _, slug := range slugs {
			if m.Repos[slug].Servers[name].Enabled {
				row.UsedBy = append(row.UsedBy, slug)
			}
		}
		// Agents reach every other kind of server without the daemon.
		if srv.UsesDaemonProxy() || srv.Transport == "stdio" {
			id := srv.EffectiveBrokerID(name)
			signIn := "daemon_offline"
			if st, ok := live[id]; ok {
				row.addLive(st)
				signIn = signInState(st)
			} else if s.BrokerReachable {
				signIn = "unregistered"
			} else {
				row.Killed = paused[id]
			}
			if srv.UsesDaemonProxy() {
				row.BrokerID, row.OAuthStatus = id, signIn
			}
		}
		s.Catalog = append(s.Catalog, row)
	}
}

// describe returns what the manifest says about a server.
func describe(name string, srv manifest.ServerConfig) Server {
	row := Server{URL: srv.URL, UsedBy: []string{}, ServerInfo: ServerInfo{
		Name:      name,
		Transport: srv.Transport,
		AuthTier:  srv.EffectiveAuthTier(),
		Account:   srv.Account,
	}}
	if srv.Transport == "stdio" {
		row.StdioMode = srv.EffectiveStdioMode()
		row.AllowDaemonStdio = &srv.AllowDaemonStdio
		row.Command, _ = manifest.RedactText(srv.Command)
		for _, arg := range srv.Args {
			arg, _ = manifest.RedactText(arg)
			row.Args = append(row.Args, arg)
		}
	}
	for _, header := range slices.Sorted(maps.Keys(srv.Headers)) {
		if strings.HasPrefix(srv.Headers[header], manifest.VaultedHeaderPrefix) {
			row.vaulted = append(row.vaulted, header)
		}
	}
	return row
}

func (row *Server) addLive(st broker.ServerStatus) {
	row.BrokerAlive, row.Connected = st.Connected, st.Connected
	row.Killed = !st.Enabled
	row.ToolCount, row.ReadOnlyToolCount = st.ToolCount, st.ReadOnlyToolCount
	row.LastError, _ = manifest.RedactText(st.LastError)
	row.TokenExpiresAt = st.TokenExpiresAt
}

// signInRefused matches the daemon's errors after which only a new sign-in helps. A token
// server that cannot be reached is not one of them.
var signInRefused = regexp.MustCompile(`^oauth sign-in required$|token endpoint (HTTP 40[013]|error)|rejected OAuth token|HTTP 401$`)

// signInState corrects the daemon in one case: it keeps the old tokens after the account
// refused them, and still calls the server signed in.
func signInState(st broker.ServerStatus) string {
	state := st.EffectiveOAuthStatus()
	if state == "authenticated" && signInRefused.MatchString(st.LastError) {
		return "sign_in_required"
	}
	return state
}

func (s *Snapshot) addRepos(m *manifest.Manifest) {
	servers := map[string]ServerInfo{}
	for _, row := range s.Catalog {
		servers[row.Name] = row.ServerInfo
	}
	s.Repos = make([]Repo, 0, len(m.Repos))
	for _, slug := range slices.Sorted(maps.Keys(m.Repos)) {
		r := m.Repos[slug]
		row := Repo{
			GatewayEnabled: r.GatewayEnabled(),
			Slug:           slug,
			Path:           r.Path,
			AbsPath:        absPath(r.Path),
			TrackOnly:      len(r.Vendors) == 0,
			Vendors:        append([]string{}, r.Vendors...),
			Servers:        make([]RepoServer, 0, len(r.Servers)),
		}
		row.PathExists = folderExists(row.AbsPath)
		row.Worktrees = worktrees(row.AbsPath)
		for _, name := range slices.Sorted(maps.Keys(r.Servers)) {
			row.Servers = append(row.Servers, RepoServer{
				ServerInfo: servers[name],
				Exposure:   r.Servers[name].EffectiveExposure(),
				Enabled:    r.Servers[name].Enabled,
			})
		}
		s.Repos = append(s.Repos, row)
	}
}

func absPath(path string) string {
	if expanded, err := manifest.ExpandHome(path); err == nil {
		path = expanded
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return path
}

func folderExists(path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		// A folder that this process may not look at is not a missing one.
		return errors.Is(err, fs.ErrPermission)
	}
	return fi.IsDir()
}

// ShortPath writes the home folder as ~.
func ShortPath(path string) string {
	if rest, ok := strings.CutPrefix(manifest.ContractHome(path), "$HOME"); ok {
		return "~" + rest
	}
	return path
}
