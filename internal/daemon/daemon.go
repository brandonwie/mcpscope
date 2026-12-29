package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/cache"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/version"
)

type ActivityEvent = broker.ActivityEvent

// ServerRuntimeView is returned by GET /api/v1/servers.
type ServerRuntimeView struct {
	ID                string     `json:"id"`
	Name              string     `json:"name"`
	URL               string     `json:"url"`
	Protocol          string     `json:"protocol"`
	Enabled           bool       `json:"enabled"`
	Quarantined       bool       `json:"quarantined"`
	Connected         bool       `json:"connected"`
	Connecting        bool       `json:"connecting"`
	Status            string     `json:"status"`
	LastError         string     `json:"last_error,omitempty"`
	ToolCount         int        `json:"tool_count"`
	ReadOnlyToolCount int        `json:"readonly_tool_count"`
	Authenticated     bool       `json:"authenticated"`
	OAuthStatus       string     `json:"oauth_status"`
	AccountStatus     string     `json:"account_status"` // as oauth_status, but right also for a paused server
	TokenExpiresAt    *time.Time `json:"token_expires_at,omitempty"`
	CacheMode         string     `json:"cache_mode"`

	RefusedCall   *failure.RefusedCall `json:"refused_call,omitempty"` // for an hour, see refused_call.go
	SignInUnknown bool                 `json:"sign_in_unknown"`        // whether the server needs one, see withoutSignIn
}

// serverState is the connection to one upstream server. Write to it through
// Daemon.changeServer when status shows the field.
type serverState struct {
	mu              sync.Mutex
	initDone        chan struct{} // non-nil while a handshake holds the turn; guarded by mu
	ctx             context.Context
	cancel          context.CancelFunc
	stopStream      context.CancelFunc
	srv             manifest.ServerConfig // guarded by Daemon.mu
	accountGen      uint64
	connected       bool
	connecting      bool
	question        *question    // the last one whether the server needs a sign-in. Guarded by Daemon.mu
	leaving         bool         // a sign-out puts another state in its place. Guarded by Daemon.mu
	refused         *refusedCall // nil when the server is not open, or refused nothing
	worked          string       // the last tool that gave an agent an answer
	lastError       string
	upstreamSession string
	upstreamProto   string
	listChanged     bool // the server tells when one of its lists changes
	instructions    string
	hasResources    bool
	hasPrompts      bool
	toolCount       int
	readOnlyTools   map[string]bool
	lastConnectedAt time.Time
}

// lockInit takes the handshake turn of st, or returns ctx.Err() if ctx ends first.
func (st *serverState) lockInit(ctx context.Context) (func(), error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		st.mu.Lock()
		if st.initDone == nil {
			ch := make(chan struct{})
			st.initDone = ch
			st.mu.Unlock()
			return func() {
				st.mu.Lock()
				st.initDone = nil
				st.mu.Unlock()
				close(ch)
			}, nil
		}
		wait := st.initDone
		st.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Options configures the standalone MCPScope daemon.
type Options struct {
	StdioIdleTimeout      time.Duration // defaults to 10 minutes
	ManifestPath          string
	StateDir              string
	ListenAddr            string        // overrides manifest.Broker.BaseURL host:port if set
	SocketPath            string        // overrides manifest.Broker.SocketPath if set
	WorktreeWatchInterval time.Duration // 0 => 2s default, <0 disables the loops of startWatcher
}

// watchInterval returns the time between two looks, also when the loops are off.
func (o Options) watchInterval() time.Duration {
	if o.WorktreeWatchInterval > 0 {
		return o.WorktreeWatchInterval
	}
	return defaultWorktreeWatchInterval
}

// Daemon is MCPScope's standalone local loopback HTTP + Unix Domain Socket MCP proxy,
// OAuth 2.1 token coordinator, and two-tier RAM-only cache engine.
type Daemon struct {
	root          context.Context
	stop          context.CancelFunc
	hub           *sessionHub
	events        *eventHub
	rpcSeq        atomic.Int64
	localToken    string
	kills         map[string]bool
	grants        map[scope]grant
	stdioGrants   map[scope]stdioGrant
	stdioStreams  map[scope]map[chan stdioGrant]bool
	bridges       map[stdioBridgeKey]*stdioBridge
	stdioStarting map[stdioBridgeKey]chan struct{}
	bridgeWG      sync.WaitGroup
	logMu         sync.Mutex
	stdioLogs     map[string]*stdioLogWriter
	gateways      map[string]bool
	generation    uint64
	reloadMu      sync.Mutex
	opts          Options
	instanceID    string

	mu            sync.RWMutex // see changes.go for the lock order
	manifest      *manifest.Manifest
	manifestErr   string      // why manifest.json on disk cannot be used, or empty
	manifestFile  os.FileInfo // the version of manifest.json that was read last, nil without a file
	manifestAgain bool        // something outside that file was in the way, so read it again
	unwritten     []broker.Unwritten
	configFiles   []broker.ConfigFile
	oldKeys       map[string]time.Time // the last request with an old key, by repository, see oldkey.go
	states        map[string]*serverState
	auth          map[string]authView // written under reloadMu and mu

	folderMu   sync.Mutex
	folders    map[string]*repoFolder // by the path in the manifest
	folderNews bool                   // a look found a change that no event told yet
	follows    bool                   // the watcher runs, see startEvents
	looked     bool                   // the first look at all folders began
	lists      listEvents             // see worktree_events.go
	begins     chan struct{}          // has a place for each new worktree that gets its first files now
	changed    chan struct{}          // a look found other worktrees than the one before
	turnEnded  time.Time              // of the watcher, see syncWorktrees
	claude     claudeLook

	// The patience of this daemon. Tests have less of it.
	lostAfter time.Duration   // after that a folder that does not answer is lost
	quiet     time.Duration   // how long the worktrees of a repository stay the same before all of them get a look
	settled   time.Duration   // how long a config file stays the same before it gets a check
	lockTurn  time.Duration   // how long the watcher keeps the lock of the manifest at a time
	lockWait  time.Duration   // how long a request waits for that lock
	retries   []time.Duration // the pauses before the watcher tries a folder again, the last one for good

	oauth      *oauth.Manager
	cache      *cache.Cache
	httpClient *http.Client

	proxy proxyMemory // see proxy.go

	actMu    sync.Mutex
	activity []ActivityEvent

	tcpServer  *http.Server
	udsServer  *http.Server
	tcpLn      net.Listener
	udsLn      net.Listener
	socketPath string
	listenURL  string
	watchWG    sync.WaitGroup
}

// New constructs a standalone Daemon ready to Start.
func New(opts Options) (*Daemon, error) {
	if opts.ManifestPath == "" {
		opts.ManifestPath = manifest.DefaultManifestPath()
	}
	if opts.StateDir == "" {
		opts.StateDir = manifest.DefaultStateDir()
	}
	m, fi, err := firstManifest(opts.ManifestPath)
	if err != nil {
		return nil, err
	}

	store, err := oauth.NewStore(opts.StateDir)
	if err != nil {
		return nil, err
	}

	var idBytes [8]byte
	_, _ = rand.Read(idBytes[:])

	token, err := manifest.EnsureLocalToken(opts.StateDir, m.Broker.LocalTokenFile)
	if err != nil {
		return nil, err
	}
	kills := make(map[string]bool)
	if data, e := os.ReadFile(killsPath(opts.StateDir)); e == nil {
		if json.Unmarshal(data, &kills) != nil || kills == nil {
			return nil, errors.New("invalid kills.json")
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	root, stop := context.WithCancel(context.Background())
	if opts.StdioIdleTimeout <= 0 {
		opts.StdioIdleTimeout = 10 * time.Minute
	}
	d := &Daemon{
		stdioStreams:  make(map[scope]map[chan stdioGrant]bool),
		bridges:       make(map[stdioBridgeKey]*stdioBridge),
		stdioStarting: make(map[stdioBridgeKey]chan struct{}),
		stdioLogs:     make(map[string]*stdioLogWriter),
		root:          root, stop: stop, hub: newSessionHub(), events: newEventHub(), localToken: token, kills: kills, grants: make(map[scope]grant),
		opts:         opts,
		instanceID:   "mcpscope-" + hex.EncodeToString(idBytes[:]),
		manifest:     m,
		manifestFile: fi,
		states:       map[string]*serverState{},
		folders:      map[string]*repoFolder{},
		lists:        listEvents{folders: map[string]eventFolder{}},
		begins:       make(chan struct{}, beginsAtOnce),
		changed:      make(chan struct{}, 1),
		lostAfter:    2 * time.Second,
		quiet:        5 * opts.watchInterval(),
		settled:      3 * opts.watchInterval() / 2, // so that the third look at a change tells it
		lockTurn:     time.Second,
		lockWait:     5 * time.Second,
		// The watcher looks every 2 s, so its first new try comes with the next look.
		retries: []time.Duration{time.Second, 10 * time.Second, time.Minute},
		oauth:   oauth.NewManager(store),
		cache:   cache.New(cacheConfig(m)),
		httpClient: &http.Client{
			// Custom API-key headers must never follow redirects to another URL.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{
				DialContext:         Dial,
				TLSHandshakeTimeout: 10 * time.Second,
				IdleConnTimeout:     90 * time.Second,
			},
		},
	}
	d.syncStatesLocked(m)
	d.auth = d.readAuth(m)

	d.oauth.OnAuthReady = func(serverID string) {
		d.refreshAuth(serverID)
		d.warm(serverID)
	}

	return d, nil
}

// Dial opens the connections to remote servers. It is a variable for the tests, see testenv.Dial.
var Dial = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext

// firstManifest loads the manifest of a daemon that starts, and writes an empty one where
// there is none. The version of a new file stays unknown, so the first look reads it again.
func firstManifest(path string) (*manifest.Manifest, os.FileInfo, error) {
	// The version of the file comes before its content. So an edit in between counts as new.
	fi, _ := os.Stat(path)
	m, err := manifest.Load(path)
	if !errors.Is(err, os.ErrNotExist) {
		return m, fi, err
	}
	if manifest.LegacyHomePending(path) {
		return nil, nil, errors.New("legacy MCPScope home detected, run mcpscope migrate-home before starting the daemon")
	}
	// A command can write the first manifest at this moment, so look again with the lock.
	err = manifest.WithLock(path, func() error {
		if m, err = manifest.Load(path); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		m = emptyManifest()
		if err := manifest.Save(path, m); err != nil {
			return fmt.Errorf("initialize manifest: %w", err)
		}
		return nil
	})
	return m, nil, err
}

func emptyManifest() *manifest.Manifest {
	return &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion,
		Broker:        manifest.DefaultBroker(),
		Servers:       map[string]manifest.ServerConfig{},
		Repos:         map[string]manifest.RepoConfig{},
	}
}

func cacheConfig(m *manifest.Manifest) cache.Config {
	seconds := func(n int) time.Duration {
		const year = 365 * 24 * 60 * 60 // many more seconds do not fit into a time.Duration
		return time.Duration(max(0, min(n, year))) * time.Second
	}
	return cache.Config{
		MaxEntries:    m.Cache.MaxEntries,
		Tier1TTL:      seconds(m.Cache.Tier1TTLSec),
		Tier2TTL:      seconds(m.Cache.Tier2TTLSec),
		Tier2ReadOnly: m.Cache.Tier2ReadOnly,
	}
}

// InstanceID returns this daemon's unique runtime fingerprint (returned in X-MCPScope-Instance).
func (d *Daemon) InstanceID() string { return d.instanceID }

// ListenURL returns the bound loopback HTTP base URL (e.g. http://127.0.0.1:8787).
func (d *Daemon) ListenURL() string { return d.listenURL }

// SocketPath returns the bound Unix Domain Socket path.
func (d *Daemon) SocketPath() string { return d.socketPath }

// Start binds both loopback TCP and the 0600 Unix Domain Socket and starts serving.
func (d *Daemon) Start() error {
	listenAddr := d.opts.ListenAddr
	if listenAddr == "" {
		u, err := url.Parse(d.manifest.Broker.BaseURL)
		if err != nil {
			return fmt.Errorf("parse broker.base_url: %w", err)
		}
		listenAddr = u.Host
	}
	host, _, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", listenAddr, err)
	}
	lowerHost := strings.ToLower(host)
	if lowerHost != "127.0.0.1" && lowerHost != "localhost" && lowerHost != "::1" {
		return fmt.Errorf("refusing non-loopback listen host %q", host)
	}

	tcpLn, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("listen tcp %s: %w", listenAddr, err)
	}
	d.tcpLn = tcpLn
	d.listenURL = "http://" + tcpLn.Addr().String()

	sockPath := d.opts.SocketPath
	if sockPath == "" {
		if d.manifest.Broker.SocketPath != "" && d.manifest.Broker.SocketPath != manifest.DefaultBroker().SocketPath {
			if exp, err := manifest.ExpandHome(d.manifest.Broker.SocketPath); err == nil {
				sockPath = exp
			}
		}
		if sockPath == "" {
			sockPath = manifest.SocketPath(d.opts.StateDir)
		}
	}
	d.socketPath = sockPath // known also when the start fails: the path can be the reason
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		_ = tcpLn.Close()
		return err
	}
	manifest.KeepPrivate(d.opts.StateDir)
	manifest.HidePrivate(d.opts.StateDir)
	if fi, e := os.Lstat(sockPath); e == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			tcpLn.Close()
			return fmt.Errorf("refusing to replace non-socket %s", sockPath)
		}
		if conn, err := net.DialTimeout("unix", sockPath, time.Second); err == nil {
			conn.Close()
			tcpLn.Close()
			return fmt.Errorf("daemon already listening on %s", sockPath)
		} else if !errors.Is(err, syscall.ECONNREFUSED) {
			tcpLn.Close()
			return err
		}
		if err := os.Remove(sockPath); err != nil {
			tcpLn.Close()
			return err
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		tcpLn.Close()
		return e
	}
	udsLn, err := listenPrivate(sockPath)
	if err != nil {
		_ = tcpLn.Close()
		return fmt.Errorf("listen unix %s: %w", sockPath, err)
	}
	if err := os.Chmod(sockPath, 0600); err != nil {
		udsLn.Close()
		tcpLn.Close()
		return err
	}
	d.udsLn = udsLn

	d.tcpServer = &http.Server{Handler: d.routes(false), ReadHeaderTimeout: 10 * time.Second}
	d.udsServer = &http.Server{Handler: d.routes(true), ReadHeaderTimeout: 10 * time.Second}

	go func() { _ = d.tcpServer.Serve(tcpLn) }()
	go func() { _ = d.udsServer.Serve(udsLn) }()

	d.warmAll()
	d.startWatcher()
	return nil
}

var umaskMu sync.Mutex

// listenPrivate makes a socket that nobody else can open, not even before its rights are set. The rights that the
// process gives to new files are one setting for all of them, so for this moment other new files are private too.
func listenPrivate(path string) (net.Listener, error) {
	umaskMu.Lock()
	defer umaskMu.Unlock()
	defer syscall.Umask(syscall.Umask(0o077))
	return net.Listen("unix", path)
}

// Shutdown gracefully stops both listeners, the worktree watcher, and zeroes RAM-only cache entries.
func (d *Daemon) Shutdown(ctx context.Context) error {
	d.mu.Lock()
	d.stop()
	d.mu.Unlock()
	// A local command can hang, so the daemon waits for it only as long as its caller allows.
	working := make(chan struct{})
	go func() {
		d.oauth.Close()
		d.bridgeWG.Wait()
		d.closeStdioLogs()
		close(working)
	}()
	select {
	case <-working:
	case <-ctx.Done():
	}
	// The watcher ends by itself: it finishes the file that it writes, and gives up when the folder
	// is lost. The limit of the caller does not count here, see render.
	d.watchWG.Wait()
	d.httpClient.CloseIdleConnections()
	d.cache.Clear()
	var errs []error
	if d.tcpServer != nil {
		if err := d.tcpServer.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if d.udsServer != nil {
		if err := d.udsServer.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	for _, ln := range []net.Listener{d.tcpLn, d.udsLn} {
		if ln != nil {
			_ = ln.Close() // Its server does not know it yet when the end comes right after the start.
		}
	}
	return errors.Join(errs...)
}

// warmAll contacts every server once that has an account or a key, or needs none. The servers that do
// not answer are tried again, see retry.go.
func (d *Daemon) warmAll() {
	d.mu.Lock()
	d.askNewLocked()
	var ids []string
	for name, srv := range d.manifest.Servers {
		if srv.UsesDaemonProxy() {
			bid := srv.EffectiveBrokerID(name)
			if authOK, _, _ := d.serverAuthState(bid, srv); authOK {
				ids = append(ids, bid)
			}
		}
	}
	d.mu.Unlock()

	for _, id := range ids { // side by side, because one can take its whole limit
		go d.warm(id)
	}
	go d.keepTrying()
}

// currentManifest returns the manifest in use. Nobody ever writes to it: a reload replaces it.
func (d *Daemon) currentManifest() *manifest.Manifest {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.manifest
}

func (d *Daemon) maybeReloadManifest() {
	fi, _ := os.Stat(d.opts.ManifestPath)
	d.mu.RLock()
	changed := d.manifestAgain || !sameVersion(fi, d.manifestFile)
	d.mu.RUnlock()
	if changed {
		_ = d.reloadManifest()
	}
}

// sameVersion compares two looks at one file. A look is nil when there was no file. Each save
// makes a new file, which tells two saves of the same moment apart. The mode says whether
// the daemon may read it.
func sameVersion(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a == b
	}
	return os.SameFile(a, b) && a.ModTime().Equal(b.ModTime()) && a.Size() == b.Size() && a.Mode() == b.Mode()
}

// noManifest is the problem of a daemon whose manifest is gone. It then serves nothing, as
// with an empty manifest, but status shows an error and not an empty list.
const noManifest = "there is no manifest"

func (d *Daemon) reloadManifest() error {
	d.reloadMu.Lock()
	defer d.reloadMu.Unlock()
	fi, _ := os.Stat(d.opts.ManifestPath)
	m, err := manifest.Load(d.opts.ManifestPath)
	problem := ""
	if errors.Is(err, os.ErrNotExist) {
		m, fi, err, problem = emptyManifest(), nil, nil, noManifest
	}
	if err != nil {
		// A file that could not be read can be fine the next time, and its version is the same.
		var unreadable *fs.PathError
		again := errors.As(err, &unreadable)
		return d.changeState(func() error {
			// Removing execution approval before changing the mode can leave an
			// invalid manifest. Never retain a previous stdio grant in that case.
			for key, g := range d.grants {
				if st := d.states[key.server]; st != nil && st.srv.Transport == "stdio" {
					g.cancel()
					delete(d.grants, key)
				}
			}
			d.publishStdioLocked()
			d.manifestErr, d.manifestFile, d.manifestAgain = err.Error(), fi, again
			return err
		})
	}
	token, tokenErr := d.ownToken(), error(nil)
	if problem == "" { // Without a manifest the whole folder can be gone, and it must not come back by itself.
		token, tokenErr = manifest.KeepLocalToken(d.opts.StateDir, m.Broker.LocalTokenFile, token)
	}
	auth := d.readAuth(m)
	return d.changeState(func() error {
		// Without its token file the rest of the manifest counts all the same, above all a
		// server that was turned off. The old token then stays valid, and each look tries again.
		d.manifestFile, d.manifestAgain = fi, tokenErr != nil
		if tokenErr == nil {
			d.localToken = token
		}
		// Changing the set of global agents rotates the bearer. End any
		// open sessions on the previous grant, even if the server is still on.
		for name, row := range d.manifest.Global.Servers {
			if row.Enabled && !reflect.DeepEqual(row, m.Global.Servers[name]) {
				key := scope{manifest.GlobalScope, d.manifest.Servers[name].EffectiveBrokerID(name)}
				if g, exists := d.grants[key]; exists {
					g.cancel()
					delete(d.grants, key)
					d.hub.closeScope(key)
				}
			}
		}
		for key, g := range d.grants {
			if st := d.states[key.server]; st != nil && st.srv.Transport == "stdio" && d.manifest.Repos[key.repo].Path != m.Repos[key.repo].Path {
				g.cancel()
				delete(d.grants, key)
			}
		}
		d.proxy.forget(func(at place) bool { return d.manifest.Repos[at.repo].Path != m.Repos[at.repo].Path })
		d.manifest, d.manifestErr = m, problem
		maps.DeleteFunc(d.oldKeys, func(slug string, _ time.Time) bool { _, known := m.Repos[slug]; return !known })
		d.syncStatesLocked(m)
		d.setAuthLocked(auth, "")
		d.cache.UpdateConfig(cacheConfig(m))
		return tokenErr
	})
}

// errBusy is the answer when somebody keeps the lock of the manifest for too long.
var errBusy = errors.New("MCPScope is writing config files at the moment, so nothing was changed. Try again shortly")

// withLock runs fn with the lock of the manifest. A command can keep that lock for long, so
// withLock gives up when ctx ends, and then fn never runs. It waits for a fn that has started.
// So whoever hears of a failure can be sure that no change comes later.
func (d *Daemon) withLock(ctx context.Context, fn func() error) error {
	var taken atomic.Bool // by fn or by the end of ctx, whichever comes first
	ended := make(chan error, 1)
	go func() {
		ended <- manifest.WithLock(d.opts.ManifestPath, func() error {
			if !taken.CompareAndSwap(false, true) {
				return nil
			}
			return fn()
		})
	}()
	select {
	case err := <-ended:
		return err
	case <-ctx.Done():
		if taken.CompareAndSwap(false, true) {
			return errBusy
		}
		return <-ended
	}
}

// A grant is immutable once published. Replacing it cancels work authorized
// under the old policy and gives subsequent calls a separate cache namespace.
type grant struct {
	exposure  string
	enabled   bool
	policyGen uint64
	ctx       context.Context
	cancel    context.CancelFunc
}

func (d *Daemon) newGrantLocked(enabled bool, exposure string) grant {
	d.generation++
	ctx, cancel := context.WithCancel(d.root)
	return grant{exposure: exposure, enabled: enabled, policyGen: d.generation, ctx: ctx, cancel: cancel}
}

// resetServerLocked begins again with server id, and ends the requests that run.
func (d *Daemon) resetServerLocked(id string, srv manifest.ServerConfig) {
	for key, g := range d.grants {
		if key.server == id {
			g.cancel()
			d.grants[key] = d.newGrantLocked(g.enabled, g.exposure)
		}
	}
	d.replaceLocked(id, d.newStateLocked(srv))
}

func (d *Daemon) newStateLocked(srv manifest.ServerConfig) *serverState {
	d.generation++
	ctx, cancel := context.WithCancel(d.root)
	return &serverState{ctx: ctx, cancel: cancel, srv: srv, accountGen: d.generation, readOnlyTools: map[string]bool{}}
}

// replaceLocked gives server id another state. A request that runs still gets its answer.
func (d *Daemon) replaceLocked(id string, st *serverState) {
	if old := d.states[id]; old != nil {
		old.cancel()
	}
	d.states[id] = st
	d.cache.InvalidateServer(id)
	d.hub.broadcast(scope{server: id})
}

func (d *Daemon) syncStatesLocked(m *manifest.Manifest) {
	desired := map[scope]manifest.ServerToggle{}
	gateways := make(map[string]bool, len(m.Repos))
	liveServers := map[string]bool{}
	hasNativeRepo := map[string]bool{}
	hasGatewayRepo := map[string]bool{}
	allowGlobal := m.Broker.AllowLegacyGlobalRoute || len(m.Repos) == 0
	for slug, repo := range m.Repos {
		gateways[slug] = repo.GatewayEnabled()
		for name, t := range repo.Servers {
			srv := m.Servers[name]
			if m.CoveredBy(repo, name) != "" {
				continue // suspend even an existing gateway or a still-running project session
			}
			if srv.UsesDaemonProxy() || srv.Transport == "stdio" {
				id := srv.EffectiveBrokerID(name)
				desired[scope{slug, id}] = t
				if t.EffectiveExposure() == "gateway" {
					hasGatewayRepo[id] = true
				} else {
					hasNativeRepo[id] = true
				}
			}
		}
	}
	for name, srv := range m.Servers {
		if !srv.UsesDaemonProxy() && srv.Transport != "stdio" {
			continue
		}
		id := srv.EffectiveBrokerID(name)
		liveServers[id] = true
		if m.Global.Servers[name].Enabled {
			desired[scope{repo: manifest.GlobalScope, server: id}] = manifest.ServerToggle{Enabled: true}
		}
		if srv.UsesDaemonProxy() && allowGlobal && (len(m.Repos) == 0 || hasNativeRepo[id] || !hasGatewayRepo[id]) {
			desired[scope{server: id}] = manifest.ServerToggle{Enabled: true}
		}
		st := d.states[id]
		if st != nil && !sameAccount(st.srv, srv) {
			d.oauth.CancelLogin(id) // it is for the old one
		}
		if st == nil || (srv.Transport == "stdio" && !reflect.DeepEqual(st.srv, srv)) || st.srv.URL != srv.URL || st.srv.EffectiveAuthTier() != srv.EffectiveAuthTier() || !maps.Equal(st.srv.Headers, srv.Headers) {
			d.resetServerLocked(id, srv)
		} else {
			st.srv = srv
		}
	}
	for id, st := range d.states {
		if !liveServers[id] {
			if st.cancel != nil {
				st.cancel()
			}
			delete(d.states, id)
			d.forgetAnswer(id)
			d.oauth.CancelLogin(id) // else its end leaves a sign-in that no server needs
			d.cache.InvalidateServer(id)
			d.hub.closeScope(scope{server: id})
		}
	}
	for slug, active := range d.gateways {
		if active && !gateways[slug] {
			d.hub.closeScope(scope{repo: slug, server: gatewayScopeID})
		}
	}
	for key, g := range d.grants {
		if t, ok := desired[key]; !ok {
			g.cancel()
			delete(d.grants, key)
			d.hub.closeScope(key)
		} else if t.Enabled != g.enabled || t.EffectiveExposure() != g.exposure ||
			(g.exposure == "gateway" && d.gateways[key.repo] && !gateways[key.repo]) {
			g.cancel()
			delete(d.grants, key)
			d.hub.broadcast(key)
		}
	}
	d.gateways = gateways
	for key, t := range desired {
		if _, ok := d.grants[key]; !ok {
			d.grants[key] = d.newGrantLocked(t.Enabled, t.EffectiveExposure())
		}
	}
	d.publishStdioLocked()
}

func (d *Daemon) lookupServer(id string) (manifest.ServerConfig, *serverState, bool, bool) {
	d.maybeReloadManifest()
	d.mu.RLock()
	defer d.mu.RUnlock()
	st := d.states[id]
	if st == nil {
		return manifest.ServerConfig{}, nil, !d.kills[id], false
	}
	return st.srv, st, !d.kills[id], true
}

func (d *Daemon) lookup(key scope) (manifest.ServerConfig, *serverState, grant, bool) {
	d.maybeReloadManifest()
	d.mu.RLock()
	defer d.mu.RUnlock()
	g, ok := d.grants[key]
	st := d.states[key.server]
	if !ok || st == nil {
		return manifest.ServerConfig{}, nil, grant{}, false
	}
	g.enabled = g.enabled && !d.kills[key.server]
	return st.srv, st, g, true
}

func validHost(host string) bool {
	if host == "::1" || host == "[::1]" {
		return true
	}
	if strings.Contains(host, ":") {
		h, p, err := net.SplitHostPort(host)
		if err != nil {
			return false
		}
		if _, err = strconv.ParseUint(p, 10, 16); err != nil {
			return false
		}
		if strings.HasPrefix(host, "[") {
			return h == "::1"
		}
		host = h
	}
	return host == "127.0.0.1" || strings.EqualFold(host, "localhost")
}

// refuseWebPage answers a request that a page in a browser can have sent: such a page has an
// origin, or it reaches this port by a name of its own.
func refuseWebPage(w http.ResponseWriter, r *http.Request) bool {
	if !validHost(r.Host) {
		http.Error(w, "forbidden host", 403)
		return true
	}
	for _, origin := range r.Header.Values("Origin") {
		if origin != "" {
			http.Error(w, "forbidden origin", 403)
			return true
		}
	}
	return false
}

func (d *Daemon) secureProxy(w http.ResponseWriter, r *http.Request) {
	if refuseWebPage(w, r) {
		return
	}
	if strings.HasPrefix(r.URL.Path, "/mcp/g/") {
		d.maybeReloadManifest()
	}
	d.mu.RLock()
	token := d.localToken
	global := d.manifest != nil && d.manifest.AcceptsGlobal(r.URL.Path, r.Header.Get("Authorization"))
	d.mu.RUnlock()
	right := len(r.Header.Values("Authorization")) == 1 && (global || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) == 1)
	d.noteKey(r, right)
	if !right {
		http.Error(w, "unauthorized", 401)
		return
	}
	if slug, ok := manifest.ParseGatewayPath(r.URL.Path); ok {
		d.handleGatewayMCP(w, r, slug)
		return
	}
	d.handleMCPProxy(w, r)
}

func (d *Daemon) routes(admin bool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if admin || !refuseWebPage(w, r) {
			writeAPIJSON(w, http.StatusOK, d.health(admin))
		}
	})
	if admin {
		mux.HandleFunc("GET /api/v1/events", d.streams(d.handleEvents))
		mux.HandleFunc("GET /api/v1/events/stdio", d.streams(d.handleStdioEvents))
		mux.HandleFunc("/api/v1/repos/", d.handleRepoAction)
		mux.HandleFunc("/api/v1/servers", d.handleServersCollection)
		mux.HandleFunc("/api/v1/servers/", d.handleServerAction)
		mux.HandleFunc("/api/v1/cache/stats", d.handleCacheStats)
		mux.HandleFunc("/api/v1/cache/clear", d.handleCacheClear)
		mux.HandleFunc("/api/v1/cache/mode", d.handleCacheMode)
		mux.HandleFunc("/api/v1/activity", d.handleActivity)
		mux.HandleFunc("POST /api/v1/backups/changed", func(w http.ResponseWriter, _ *http.Request) {
			d.events.publish(topicBackups)
			writeAPIJSON(w, http.StatusOK, map[string]any{"success": true})
		})
		mux.HandleFunc("/api/v1/reload", d.handleReload)
	} else {
		mux.HandleFunc("/mcp/", d.secureProxy)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-MCPScope-Instance", d.instanceID)
		mux.ServeHTTP(w, r)
	})
}

// health tells which daemon answers. A person needs the process number to end a daemon that
// no service manager started. Only the private socket tells it.
func (d *Daemon) health(admin bool) map[string]any {
	reply := map[string]any{
		"status":      "ok",
		"version":     version.Version,
		"commit":      version.Commit(),
		"instance_id": d.instanceID,
		"revision":    d.events.current(),
	}
	if admin {
		reply["pid"] = os.Getpid()
		reply["supports_global"] = true
		d.mu.RLock()
		reply["unwritten"], reply["old_keys"] = append([]broker.Unwritten{}, d.unwritten...), d.oldKeysLocked()
		reply["config_files"] = append([]broker.ConfigFile{}, d.configFiles...)
		d.mu.RUnlock()
	}
	return reply
}

func (d *Daemon) handleServersCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		d.refresh() // The reply shows the state as it is now, so tell the other readers too.
		views := d.listServerViews()
		writeAPIJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"data": map[string]any{
				"servers":     views,
				"cache":       d.cache.Stats(),
				"instance_id": d.instanceID,
			},
		})
	case http.MethodPost:
		// Accept reload/idempotent registration for compatibility with `mcpscope broker sync`.
		_ = d.reloadManifest()
		writeAPIJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"data":    map[string]any{"reloaded": true},
		})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func connectionStatus(authenticated, connected, connecting bool) string {
	switch {
	case !authenticated:
		return "pending auth"
	case connected:
		return "ready"
	case connecting:
		return "connecting"
	default:
		return "authenticated"
	}
}

func (d *Daemon) listServerViews() []ServerRuntimeView {
	d.mu.RLock()
	defer d.mu.RUnlock()

	type pair struct {
		bid string
		srv manifest.ServerConfig
	}
	var list []pair
	seen := map[string]bool{}
	for name, srv := range d.manifest.Servers {
		if !srv.UsesDaemonProxy() && srv.Transport != "stdio" {
			continue
		}
		bid := srv.EffectiveBrokerID(name)
		if seen[bid] {
			continue
		}
		seen[bid] = true
		list = append(list, pair{bid: bid, srv: srv})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].bid < list[j].bid })

	views := make([]ServerRuntimeView, 0, len(list))
	for _, p := range list {
		rt := d.runtimeLocked(p.bid)
		connecting := false
		if st := d.states[p.bid]; st != nil {
			st.mu.Lock()
			connecting = st.connecting
			st.mu.Unlock()
		}
		authOK, exp, account := d.serverAuthState(p.bid, p.srv)
		oauthStatus, status := account, connectionStatus(authOK, rt.connected, connecting)
		if rt.paused {
			oauthStatus = "disabled"
			status = "disabled"
		}
		cm := p.srv.CacheMode
		if cm == "" {
			if d.cache.Stats().Tier2Enabled {
				cm = "read_only"
			} else {
				cm = "tier1_only"
			}
		}
		protocol := "streamable-http"
		if p.srv.Transport == "stdio" {
			protocol = "stdio"
		}
		view := ServerRuntimeView{
			ID:                p.bid,
			Name:              p.bid,
			URL:               p.srv.URL,
			Protocol:          protocol,
			Enabled:           !rt.paused,
			Quarantined:       false,
			Connected:         rt.connected,
			Connecting:        connecting,
			Status:            status,
			LastError:         rt.lastError,
			ToolCount:         rt.tools,
			ReadOnlyToolCount: rt.readOnlyTools,
			Authenticated:     authOK,
			OAuthStatus:       oauthStatus,
			AccountStatus:     account,
			TokenExpiresAt:    exp,
			CacheMode:         cm,
		}
		_, view.SignInUnknown = d.withoutSignIn(p.bid, p.srv)
		if rt.refused != (failure.RefusedCall{}) {
			view.RefusedCall = &rt.refused
		}
		views = append(views, view)
	}
	return views
}

func (d *Daemon) handleServerAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/servers/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	id, err := url.PathUnescape(parts[0])
	if err != nil || id == "" {
		http.NotFound(w, r)
		return
	}
	action := parts[1]

	srv, _, allowed, ok := d.lookupServer(id)
	// The pause of a server that is gone can end too: `mcpscope add` gives its name to another one.
	if !ok && (allowed || action != "enable") {
		writeAPIError(w, http.StatusNotFound, fmt.Sprintf("unknown broker server %q", id))
		return
	}

	if srv.Transport == "stdio" && action != "disable" && action != "enable" {
		http.Error(w, "stdio does not support account actions", 400)
		return
	}
	switch action {
	case "disable", "enable":
		enabled := action == "enable"
		if err := d.setGlobal(id, enabled); err != nil {
			writeAPIError(w, 500, err.Error())
			return
		}
		writeAPIJSON(w, 200, map[string]any{"success": true, "data": map[string]any{"id": id, "enabled": enabled}})
	case "login":
		if srv.EffectiveAuthTier() == "vaulted_header" {
			writeAPIError(w, 400, "server uses vaulted static headers; configure via mcpscope vault set-header")
			return
		}
		var body struct {
			NoBrowser bool `json:"no_browser"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		loginOpts := oauth.LoginOptions{NoBrowser: body.NoBrowser, Wanted: func() bool { return d.stillHas(id, srv) }}
		if srv.OAuth != nil {
			loginOpts.ClientID = srv.OAuth.ClientID
			loginOpts.CallbackPort = srv.OAuth.CallbackPort
			loginOpts.CallbackPath = srv.OAuth.CallbackPath
			loginOpts.Scopes = srv.OAuth.Scopes
		}
		res, err := d.oauth.StartLoginWithOptions(r.Context(), id, srv.URL, loginOpts)
		if err != nil && failure.NoSignIn(err.Error()) && d.needsNoSignIn(r.Context(), id, srv) {
			data := map[string]any{"server": id, "sign_in": "not_needed"}
			if call := d.lastRefused(id); call != nil {
				call.OffersSignIn = false // it had a page to sign in then
				data["refused_call"] = call
			}
			writeAPIJSON(w, http.StatusOK, map[string]any{"success": true, "data": data})
			return
		}
		if err != nil {
			code := http.StatusBadGateway
			switch {
			case errors.As(err, new(oauth.Damage)): // the trouble is here and not at the server
				code = http.StatusInternalServerError
			case errors.As(err, new(oauth.Ended)):
				code = http.StatusConflict
			}
			writeAPIError(w, code, err.Error())
			return
		}
		writeAPIJSON(w, http.StatusOK, map[string]any{"success": true, "data": res})
	case "logout":
		if err := d.signOut(id, srv); err != nil {
			writeAPIError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeAPIJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"id": id, "logged_out": true}})
	default:
		http.NotFound(w, r)
	}
}

func killsPath(stateDir string) string { return filepath.Join(stateDir, "state", "kills.json") }

func (d *Daemon) setGlobal(id string, enabled bool) error {
	return d.changeState(func() error { return d.setGlobalLocked(id, enabled) })
}

func (d *Daemon) setGlobalLocked(id string, enabled bool) error {
	if d.kills[id] == !enabled {
		return nil
	}
	next := maps.Clone(d.kills)
	if enabled {
		delete(next, id)
	} else {
		next[id] = true
	}
	path := killsPath(d.opts.StateDir)
	if err := manifest.PrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".kills-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(next)
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	d.kills = next
	if !enabled {
		d.oauth.CancelLogin(id)
	}
	if st := d.states[id]; st != nil {
		lists := d.proxy.whole[st]
		d.resetServerLocked(id, st.srv)
		if lists != nil { // it is still the same server and the same account
			d.proxy.whole = remember(d.proxy.whole, d.states[id], lists)
		}
	}
	d.publishStdioLocked()
	return nil
}

func (d *Daemon) handleRepoAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	p := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/repos/"), "/")
	if len(p) != 4 || p[0] == "" || p[1] != "servers" || (p[3] != "enable" && p[3] != "disable") {
		http.NotFound(w, r)
		return
	}
	var body struct{ Exposure string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil && err != io.EOF {
		http.Error(w, "invalid JSON", 400)
		return
	}
	if body.Exposure != "" && body.Exposure != "native" && body.Exposure != "gateway" {
		http.Error(w, "invalid exposure", 400)
		return
	}
	// The caller saved its switch and gave back the lock of the manifest before this call, so a
	// later switch can be here first. The manifest knows which one was the last. The words of
	// the caller only say what to look at.
	if err := d.reloadManifest(); err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("reload manifest: %v", err))
		return
	}
	d.mu.RLock()
	g, ok := d.grants[scope{p[0], p[2]}]
	d.mu.RUnlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	writeAPIJSON(w, 200, map[string]any{"success": true, "data": map[string]any{"enabled": g.enabled, "exposure": g.exposure}})
}

func (d *Daemon) handleCacheStats(w http.ResponseWriter, r *http.Request) {
	writeAPIJSON(w, http.StatusOK, map[string]any{"success": true, "data": d.cache.Stats()})
}

func (d *Daemon) handleCacheClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	srvID := strings.TrimSpace(r.URL.Query().Get("server"))
	var cleared int
	if srvID != "" {
		cleared = d.cache.InvalidateServer(srvID)
	} else {
		cleared = d.cache.Clear()
	}
	if cleared > 0 {
		d.events.publish(topicCache)
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{"cleared": cleared, "stats": d.cache.Stats()},
	})
}

func (d *Daemon) handleCacheMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Tier2ReadOnly bool `json:"tier2_read_only"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	// The client gives up after 10 s, and it must not get its change after that.
	ctx, cancel := context.WithTimeout(r.Context(), d.lockWait)
	defer cancel()
	stop := context.AfterFunc(d.root, cancel)
	defer stop()
	err := d.withLock(ctx, func() error {
		m, err := manifest.Load(d.opts.ManifestPath)
		if errors.Is(err, os.ErrNotExist) {
			m, err = emptyManifest(), nil
		}
		if err != nil {
			return err // Saving now would replace a file that a person is still editing.
		}
		m.Cache.Tier2ReadOnly = body.Tier2ReadOnly
		return manifest.Save(d.opts.ManifestPath, m)
	})
	if errors.Is(err, errBusy) {
		writeAPIError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err == nil {
		err = d.reloadManifest()
	}
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"success": true, "data": d.cache.Stats()})
}

func (d *Daemon) handleActivity(w http.ResponseWriter, r *http.Request) {
	d.actMu.Lock()
	out := make([]ActivityEvent, len(d.activity))
	copy(out, d.activity)
	d.actMu.Unlock()
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{"activities": out},
	})
}

func (d *Daemon) handleReload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := d.reloadManifest(); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	d.refreshFolders() // The first look at a new repository, so whatever happens there next is a change.
	if r.URL.Query().Get("backups") == "changed" {
		d.events.publish(topicBackups)
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"reloaded": true}})
}

func (d *Daemon) recordActivity(ev ActivityEvent) {
	ev.Error = failure.Clean(ev.Error)
	for _, text := range []*string{&ev.Server, &ev.Method, &ev.Tool, &ev.Error, &ev.Reason} {
		*text = failure.Printable(clip(*text))
	}
	d.actMu.Lock()
	defer d.actMu.Unlock()
	ev.Timestamp = time.Now().UTC()
	d.activity = append(d.activity, ev)
	if len(d.activity) > 100 {
		d.activity = d.activity[len(d.activity)-100:]
	}
	d.events.publishActivity(ev)
}

// clip shortens a text that came from an agent or an upstream server. Neither has a limit
// of its own, but a line of the event stream and the status reply have one.
func clip(s string) string {
	const limit = 1 << 10
	if len(s) <= limit {
		return s
	}
	return strings.ToValidUTF8(s[:limit], "") + "…"
}

func writeAPIJSON(w http.ResponseWriter, status int, payload any) {
	var buf bytes.Buffer
	_ = json.NewEncoder(&buf).Encode(payload)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func writeAPIError(w http.ResponseWriter, status int, msg string) {
	writeAPIJSON(w, status, map[string]any{"success": false, "error": msg})
}

func (d *Daemon) serverAuthState(serverID string, srv manifest.ServerConfig) (bool, *time.Time, string) {
	if srv.Transport == "stdio" {
		return true, nil, "none"
	}
	if srv.EffectiveAuthTier() == "vaulted_header" {
		if d.oauth.Store.HasAllVaultedHeaders(srv) {
			return true, nil, "vaulted_header"
		}
		return false, nil, "header_missing"
	}
	ok, exp := d.oauth.HasValidOrRefreshableToken(serverID, srv.URL)
	if ok {
		return true, exp, "authenticated"
	}
	if open, _ := d.withoutSignIn(serverID, srv); open {
		return true, nil, "none"
	}
	return false, exp, "sign_in_required"
}
