// Package status builds the one snapshot that the CLI, the menu bar panel and the
// desktop window show, so that they always agree.
package status

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/cache"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/stdio"
	"github.com/brandonwie/mcpscope/internal/t3code"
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

	damaged   string // why the manifest cannot be used, or empty
	newer     bool   // a newer MCPScope wrote the manifest, so nothing in it is wrong
	oldData   bool   // the folders of an older version wait for migrate-home
	keys      oauth.Damage
	opens     bool   // the key store opens, and keys says why nobody can save into it
	stuck     bool   // the daemon runs but does not answer
	lastWords string // the error with which it ended
	noSocket  string // why nobody can listen on the control socket
	blocked   bool   // the system does not let this process connect to the daemon
	installed bool   // launchd or systemd runs the daemon
	byHand    bool   // nothing on this computer can keep the daemon running
	unwritten []broker.Unwritten
	oldKeys   []broker.OldKey
	t3        *t3code.Settings // nil when T3 Code has nothing to say
	hasT3     bool             // T3 Code is on this computer

	configFiles []broker.ConfigFile // those that are not as the settings want them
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
	BrokerID         string   `json:"broker_id,omitempty"` // the ID that the service has for it, also in each request
	BrokerAlive      bool     `json:"broker_alive"`
	Killed           bool     `json:"killed"`
	OAuthStatus      string   `json:"oauth_status,omitempty"`
	Vendors          []string `json:"vendors,omitempty"` // only these agents may get it. Without any, all may
}

// Server is one catalog row.
type Server struct {
	ServerInfo
	Global            bool       `json:"global"`
	GlobalBy          string     `json:"global_by,omitempty"`
	GlobalAgents      []string   `json:"global_agents"`
	GlobalProblem     string     `json:"global_problem,omitempty"`
	ProjectOn         []string   `json:"project_on"`
	URL               string     `json:"url,omitempty"` // to show, without the values that can be a key
	ToolCount         int        `json:"tool_count"`
	ReadOnlyToolCount int        `json:"readonly_tool_count"`
	Connected         bool       `json:"connected"`
	LastError         string     `json:"last_error,omitempty"` // may be old or harmless; Attention says what matters
	TokenExpiresAt    *time.Time `json:"token_expires_at,omitempty"`
	UsedBy            []string   `json:"used_by"`                  // the repos whose agents get it from MCPScope
	KeyHeaders        []string   `json:"key_headers"`              // the headers whose values are saved or needed
	EnvNames          []string   `json:"env_names"`                // never the values
	AccountStatus     string     `json:"account_status,omitempty"` // as oauth_status, but right also for a paused server

	// The call of an agent that the server refused in the last hour, although it needs no sign-in.
	RefusedCall *failure.RefusedCall `json:"refused_call,omitempty"`

	direct []string // repositories where agents run a command without the service
	toSave []string // the headers whose values a person has to save
	log    string   // the file with the messages of a local command, if there are any
}

// RepoServer is one server of a repo.
type RepoServer struct {
	ServerInfo
	GlobalBy        string   `json:"global_by,omitempty"`
	PartialGlobalBy string   `json:"partial_global_by,omitempty"`
	GlobalAgents    []string `json:"global_agents,omitempty"`
	SavedEnabled    *bool    `json:"saved_enabled,omitempty"`
	Exposure        string   `json:"exposure"`
	Enabled         bool     `json:"enabled"`

	agents []string // that get it from MCPScope here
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

	unwritten broker.Unwritten // the config files that the daemon cannot write
	oldKey    bool             // an agent there has an old key
	repair    string           // for its config files, which have an old key too. A new start alone does not help then
	trust     string           // whether Codex uses its config files, in the words of audit.CodexTrust.Of
	codexRow

	files []broker.ConfigFile // see addConfigFiles
}

// Collect reads the manifest, the repo folders and the daemon. When no daemon answers
// before ctx ends, the snapshot says what the files alone tell. A manifest that cannot be used
// gives an error and also a snapshot, which has empty lists and says what is wrong.
func Collect(ctx context.Context, manifestPath string) (*Snapshot, error) {
	notLoaded := func(row Server) bool { return row.OAuthStatus == "unregistered" }
	s, err := snapshot(ctx, manifestPath)
	// A server that was added after the daemon answered is missing in that answer, but it is no
	// problem. One that the daemon really did not load is missing every time.
	for try := 1; try < 3 && err == nil && slices.ContainsFunc(s.Catalog, notLoaded); try++ {
		s, err = snapshot(ctx, manifestPath)
	}
	return s, err
}

func snapshot(ctx context.Context, manifestPath string) (*Snapshot, error) {
	m, err := migrate.LoadForStatus(manifestPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	daemon := manifest.DefaultBroker() // where it usually is, if the manifest does not tell
	if err == nil {
		daemon = m.Broker
	}
	s := &Snapshot{
		Version:      version.Version,
		CLIVersion:   version.Version,
		ManifestPath: manifestPath,
		HomeDir:      manifest.DefaultHomeDir(),
		oldData:      manifest.LegacyHomePending(manifestPath),
		installed:    ServiceInstalled(),
		keys:         oauth.FindDamage(""),
	}
	var live map[string]broker.ServerStatus
	// Without an address there is no daemon to ask, but the files still tell their part.
	if client, err := broker.NewClient(daemon); err == nil {
		defer client.HTTPClient.CloseIdleConnections()
		s.BrokerTransport, s.SocketPath = client.Transport, client.SocketPath
		live = s.askDaemon(ctx, client)
	}
	// The first read only told where the daemon is. A client that gets revision N expects
	// every change up to N in the same snapshot, so the manifest is read after the revision.
	if m, err = migrate.LoadForStatus(manifestPath); errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err != nil {
		m = &manifest.Manifest{Broker: daemon}
		s.damaged, s.newer = damage(manifestPath, err), errors.Is(err, manifest.ErrNewer)
		err = errors.New(s.damaged + ". Find out more with: mcpscope doctor")
		if s.newer {
			err = errors.New(s.damaged + ". Open the newer one again, or update this one")
		}
	}
	s.BrokerURL = m.Broker.BaseURL
	s.HasLegacyHome = migrate.HasLegacyHome(manifestPath, m)
	if !s.BrokerReachable || !s.installed { // else nobody has to know it
		// A daemon that hangs has used up the time of ctx.
		s.byHand = !CanInstallService(context.WithoutCancel(ctx))
	}
	if !s.BrokerReachable {
		s.lastWords = WhyItEnded(context.WithoutCancel(ctx))
	} else if s.keys.Err == nil {
		s.keys, s.opens = oauth.CannotSave(""), true
	}
	if s.keys.Hidden { // from this program, and not from the service
		s.keys = oauth.Damage{}
	}
	s.addServers(m, live)
	s.addRepos(m)
	s.Attention = attention(s)
	return s, err
}

// askDaemon returns the live state of each server by broker ID.
func (s *Snapshot) askDaemon(ctx context.Context, client *broker.Client) map[string]broker.ServerStatus {
	info, err := client.Info(ctx)
	var list []broker.ServerStatus
	if err == nil {
		list, err = client.ListServers(ctx)
	}
	if err != nil {
		// Without a connection nobody listens, unless the system forbids it or the daemon is
		// too busy to accept one.
		var dial *net.OpError
		connected := !errors.As(err, &dial) || dial.Op != "dial"
		s.blocked = errors.Is(err, fs.ErrPermission)
		s.stuck = !s.blocked && (connected || dial.Timeout())
		if long := (*manifest.LongSocketError)(nil); errors.As(err, &long) {
			s.noSocket = long.Error()
		}
		return nil
	}
	s.BrokerReachable = true
	s.DaemonVersion, s.DaemonCommit = info.Version, info.Commit
	s.DaemonOutdated = OtherBuild(info, version.Commit())
	s.InstanceID, s.Revision, s.unwritten, s.oldKeys = info.InstanceID, info.Revision, info.Unwritten, info.OldKeys
	s.configFiles = info.ConfigFiles
	if stats, err := client.CacheStats(ctx); err == nil {
		s.Cache = stats
	}
	live := make(map[string]broker.ServerStatus, len(list))
	for _, st := range list {
		live[st.Name] = st
	}
	return live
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
	refused := RefusedSignIns()
	inUse := renderer.AgentsInUse(m)
	s.Catalog = make([]Server, 0, len(m.Servers))
	for _, name := range slices.Sorted(maps.Keys(m.Servers)) {
		srv := m.Servers[name]
		row := describe(name, srv)
		row.Global = m.Global.Servers[name].Enabled
		row.GlobalAgents = renderer.SuggestedGlobalAgents(m, name, inUse)
		row.GlobalProblem = srv.GlobalProblem()
		row.ProjectOn = []string{}
		for _, agent := range renderer.Agents {
			if by := m.GlobalFor(name, agent); by != "" {
				row.GlobalBy = by
				if name != by {
					row.GlobalProblem = "Already available through " + by + " in Global."
				}
				break
			}
		}
		row.direct = DirectRepos(m, name)
		for _, slug := range slugs {
			// In a read-only repo agents keep their own configs.
			r := m.Repos[slug]
			on := r.Servers[name].Enabled
			if row.Global {
				on, _ = m.SavedProjectChoice(r, name)
			}
			if on && len(r.Vendors) > 0 {
				row.ProjectOn = append(row.ProjectOn, slug)
			}
			if by := m.CoveredBy(r, name); len(r.Vendors) > 0 && (by == name || by == "" && (r.Servers[name].Enabled || row.Global && len(m.GlobalAgentsIn(r, name)) > 0)) {
				row.UsedBy = append(row.UsedBy, slug)
			}
		}
		// Agents reach every other kind of server without the daemon.
		if srv.UsesDaemonProxy() || srv.Transport == "stdio" {
			id := srv.EffectiveBrokerID(name)
			row.BrokerID = id
			account := "daemon_offline"
			if st, ok := live[id]; ok {
				row.addLive(st)
				row.log = stdio.Messages(manifest.DefaultStateDir(), id)
				account = accountState(st, row.AuthTier, refused(id, srv.URL))
			} else if s.BrokerReachable {
				account = "unregistered"
			} else {
				row.Killed = paused[id]
			}
			if srv.UsesDaemonProxy() {
				row.OAuthStatus, row.AccountStatus = account, account
				if st, ok := live[id]; ok && row.Killed {
					row.OAuthStatus = st.EffectiveOAuthStatus()
				}
				row.addKeys(srv)
			}
		}
		s.Catalog = append(s.Catalog, row)
	}
}

// accountState says whether the account of a server works, also while the server is paused. A daemon
// of version 0.3 does not say that directly, and every one calls an account signed in as long as it has
// tokens.
func accountState(st broker.ServerStatus, tier string, refused bool) string {
	state := cmp.Or(st.AccountStatus, st.EffectiveOAuthStatus())
	switch {
	case st.Enabled || st.AccountStatus != "":
	case tier == "vaulted_header" && st.Authenticated:
		state = "vaulted_header"
	case tier == "vaulted_header":
		state = "header_missing"
	case st.Authenticated:
		state = "authenticated"
	default:
		state = "sign_in_required"
	}
	if state == "authenticated" && (refused || failure.SignInRefused(st.LastError)) {
		return "sign_in_required"
	}
	return state
}

// RefusedSignIns tells which sign-ins in the vault their server does not accept any more. The
// daemon keeps them in a file, each with the time at which that sign-in got into the vault.
func RefusedSignIns() func(id, url string) bool {
	var times map[string]int64
	if raw, err := os.ReadFile(filepath.Join(manifest.DefaultStateDir(), "state", "refused.json")); err == nil {
		_ = json.Unmarshal(raw, &times)
	}
	return func(id, url string) bool {
		if times[id] == 0 {
			return false
		}
		vault, err := oauth.NewStore(manifest.DefaultStateDir())
		if err != nil {
			return true // nobody can save another sign-in now, so it is still this one
		}
		saved, ok := vault.Get(id, url)
		return ok && saved.UpdatedAt.UnixNano() == times[id]
	}
}

// ReachesService reports if MCPScope sits between the agents and this server anywhere.
func ReachesService(m *manifest.Manifest, name string, srv manifest.ServerConfig) bool {
	if srv.EffectiveStdioMode() != "direct" {
		return true
	}
	for _, repo := range m.Repos {
		if t := repo.Servers[name]; t.Enabled && t.EffectiveExposure() == "gateway" && repo.GatewayEnabled() && slices.ContainsFunc(repo.Vendors, srv.AllowsVendor) {
			return true
		}
	}
	return false
}

// DirectRepos lists the repositories where a service pause cannot stop this command.
func DirectRepos(m *manifest.Manifest, name string) (repos []string) {
	srv := m.Servers[name]
	if srv.Transport == "stdio" && srv.EffectiveStdioMode() == "direct" {
		for slug, repo := range m.Repos {
			if t := repo.Servers[name]; t.Enabled && t.EffectiveExposure() != "gateway" && slices.ContainsFunc(repo.Vendors, srv.AllowsVendor) {
				repos = append(repos, slug)
			}
		}
		slices.Sort(repos)
	}
	return repos
}

// DirectNotice explains how to stop the uses outside the service.
func DirectNotice(repos []string) string {
	if len(repos) == 0 {
		return ""
	}
	return "It still works in " + list(repos) + ", where agents run it directly. Turn it off there and end running chats."
}

// describe returns what the manifest says about a server.
func describe(name string, srv manifest.ServerConfig) Server {
	row := Server{URL: failure.Address(srv.URL), UsedBy: []string{}, KeyHeaders: []string{}, ServerInfo: ServerInfo{
		Name:      name,
		Transport: srv.Transport,
		AuthTier:  srv.EffectiveAuthTier(),
		Account:   srv.Account,
		Vendors:   srv.Vendors,
	}}
	row.EnvNames = slices.AppendSeq([]string{}, maps.Keys(srv.Env))
	slices.Sort(row.EnvNames)
	if srv.Transport == "stdio" {
		row.StdioMode = srv.EffectiveStdioMode()
		row.AllowDaemonStdio = &srv.AllowDaemonStdio
		row.Command, row.Args, _ = manifest.RedactCommand(srv.Command, srv.Args)
	}
	return row
}

// addKeys names the headers of srv whose values are keys.
func (row *Server) addKeys(srv manifest.ServerConfig) {
	row.toSave = headersFrom(srv, manifest.VaultedHeaderPrefix)
	row.KeyHeaders = append(row.KeyHeaders, row.toSave...)
	if row.AccountStatus == "header_missing" {
		row.toSave = headersWithoutValue(srv)
		row.KeyHeaders = append(row.KeyHeaders, row.toSave...) // also the one of an unset variable
	}
	slices.Sort(row.KeyHeaders)
	row.KeyHeaders = slices.Compact(row.KeyHeaders)
}

// headersFrom names the headers whose values start with prefix, in order.
func headersFrom(srv manifest.ServerConfig, prefix string) []string {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(srv.Headers)) {
		if strings.HasPrefix(srv.Headers[name], prefix) {
			names = append(names, name)
		}
	}
	return names
}

// headersWithoutValue looks into the vault, because the daemon only says that a value is missing.
func headersWithoutValue(srv manifest.ServerConfig) []string {
	names := headersFrom(srv, manifest.VaultedHeaderPrefix)
	if vault, err := oauth.NewStore(manifest.DefaultStateDir()); err == nil {
		names = slices.DeleteFunc(names, func(name string) bool {
			_, saved := vault.GetHeader(srv.Headers[name], srv.URL)
			return saved
		})
	}
	if len(names) == 0 {
		return headersFrom(srv, "${") // the daemon does not have the variable of one of these
	}
	return names
}

func (row *Server) addLive(st broker.ServerStatus) {
	row.BrokerAlive, row.Connected = st.Connected, st.Connected
	row.Killed = !st.Enabled
	row.ToolCount, row.ReadOnlyToolCount = st.ToolCount, st.ReadOnlyToolCount
	row.LastError = failure.Clean(st.LastError)
	row.TokenExpiresAt = st.TokenExpiresAt
	row.RefusedCall = st.RefusedCall
}

func (s *Snapshot) addRepos(m *manifest.Manifest) {
	servers := map[string]ServerInfo{}
	for _, row := range s.Catalog {
		servers[row.Name] = row.ServerInfo
	}
	s.t3, s.hasT3 = t3code.Read(), t3code.Home() != ""
	trust := audit.LoadCodexTrust()
	s.Repos = make([]Repo, 0, len(m.Repos))
	for _, slug := range slices.Sorted(maps.Keys(m.Repos)) {
		r := m.Repos[slug]
		row := Repo{
			GatewayEnabled: r.GatewayEnabled(),
			Slug:           slug,
			Path:           r.Path,
			TrackOnly:      len(r.Vendors) == 0,
			Vendors:        append([]string{}, r.Vendors...),
			Servers:        make([]RepoServer, 0, len(r.Servers)),
		}
		row.AbsPath, row.PathExists = locate(r.Path)
		row.Worktrees = worktrees(row.AbsPath)
		if row.PathExists {
			row.askCodex(m, trust)
		}
		if i := slices.IndexFunc(s.unwritten, func(u broker.Unwritten) bool { return u.Repo == slug }); i >= 0 {
			row.unwritten = s.unwritten[i]
		}
		if slices.ContainsFunc(s.oldKeys, func(k broker.OldKey) bool { return k.Repo == slug }) {
			row.oldKey, row.repair = true, repairOfOldKeys(m, slug)
		}
		names := slices.Sorted(maps.Keys(r.Servers))
		for name, grant := range m.Global.Servers {
			if _, own := r.Servers[name]; !own && grant.Enabled && slices.ContainsFunc(r.Vendors, func(v string) bool { return m.GlobalFor(name, v) == name }) {
				names = append(names, name)
			}
		}
		slices.Sort(names)
		for _, name := range names {
			info := servers[name]
			if info.StdioMode == "direct" && r.Servers[name].EffectiveExposure() != "gateway" {
				info.Killed = false // the agent starts it without the service
			}
			choice, listed := r.Servers[name]
			by := m.CoveredBy(r, name)
			covered := m.GlobalAgentsIn(r, name)
			var saved *bool
			if len(covered) > 0 && listed {
				saved = &choice.Enabled
			}
			partial := ""
			if len(covered) > 0 && by == "" {
				partial = m.GlobalFor(name, covered[0])
			}
			exposure := choice.EffectiveExposure()
			if by != "" {
				exposure = "native"
			}
			row.Servers = append(row.Servers, RepoServer{
				ServerInfo: info,
				Exposure:   exposure,
				Enabled:    by == name || by == "" && choice.Enabled,
				GlobalBy:   by, PartialGlobalBy: partial, GlobalAgents: covered, SavedEnabled: saved,
				agents: agentsWith(r, m.Servers[name]),
			})
		}
		s.Repos = append(s.Repos, row)
	}
}

// repairOfOldKeys returns the command that gives the config files of a repository the key of now, or "" when they have
// it. The status comes often, so only a folder with an old key gets a whole check.
func repairOfOldKeys(m *manifest.Manifest, slug string) (command string) {
	_, _ = renderer.Render(m, renderer.Options{RepoFilter: slug, CheckOnly: true, EachFolder: func(dir string, check func() ([]renderer.Action, error)) error {
		if !renderer.HasOldKey(m, slug, dir) {
			return nil
		}
		actions, err := check()
		for _, a := range actions {
			if a.Repair != "" { // render refuses this file
				command = a.Repair
				return fs.SkipAll
			}
			if a.Status != "unchanged" {
				command = "mcpscope render --repo " + slug
			}
		}
		return err
	}})
	return command
}

// locate returns the absolute path of a repo and whether its folder is there. Status tells
// people to remove a missing one, so a folder that this process cannot look at counts as there.
func locate(path string) (abs string, exists bool) {
	abs, err := manifest.ExpandHome(path)
	if err != nil {
		return path, true // $HOME is not set
	}
	if full, err := filepath.Abs(abs); err == nil {
		abs = full
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return abs, errors.Is(err, fs.ErrPermission)
	}
	return abs, fi.IsDir()
}

// ShortPath writes a path for people, with the home folder as ~.
func ShortPath(path string) string {
	path = failure.Printable(path)
	if rest, ok := strings.CutPrefix(manifest.ContractHome(path), "$HOME"); ok {
		return "~" + rest
	}
	return path
}
