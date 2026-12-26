package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/testenv"
	"github.com/brandonwie/mcpscope/internal/version"
)

func init() { Dial = testenv.Dial }

const sentryRef = manifest.VaultedHeaderPrefix + "sentry/key"

func noErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// newEventDaemon makes a daemon with its own state folder. The folder is in /tmp, because
// macOS allows only 104 bytes for the path of a socket.
func newEventDaemon(t *testing.T, opts Options, m *manifest.Manifest) *Daemon {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "mcpscope-ev-")
	noErr(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	opts.StateDir, opts.ManifestPath, opts.ListenAddr = dir, filepath.Join(dir, "manifest.json"), "127.0.0.1:0"
	// The status client must reach this daemon even when the caller uses a separate state folder.
	t.Setenv("MCPSCOPE_HOME", dir)
	t.Setenv("MCPSCOPE_STATE_DIR", opts.StateDir)
	t.Setenv("MCPSCOPE_MANIFEST", opts.ManifestPath)
	m.SchemaVersion, m.Broker = manifest.SchemaVersion, manifest.DefaultBroker()
	noErr(t, manifest.Save(opts.ManifestPath, m))
	d, err := New(opts)
	noErr(t, err)
	if opts.WorktreeWatchInterval < 0 {
		d.settled = time.Hour // A test that looks by itself also says when a look counts as a later one: see filesDaemon.
	}
	return d
}

func startEventDaemon(t *testing.T, opts Options, m *manifest.Manifest) (*Daemon, *broker.Client) {
	t.Helper()
	d := newEventDaemon(t, opts, m)
	return d, start(t, d)
}

// start runs d until the end of the test.
func start(t *testing.T, d *Daemon) *broker.Client {
	t.Helper()
	noErr(t, d.Start())
	t.Cleanup(func() {
		// A connection that no request used yet would hold up the end for 5 s.
		http.DefaultClient.CloseIdleConnections()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = d.Shutdown(ctx)
	})
	client, err := broker.NewClient(manifest.BrokerConfig{SocketPath: d.SocketPath()})
	noErr(t, err)
	return client
}

// edit changes the manifest on disk. The daemon hears of it later, or never.
func edit(d *Daemon, change func(*manifest.Manifest)) error {
	return tryEdit(d, func(m *manifest.Manifest) error { change(m); return nil })
}

func tryEdit(d *Daemon, change func(*manifest.Manifest) error) error {
	return manifest.WithLock(d.opts.ManifestPath, func() error {
		m, err := manifest.Load(d.opts.ManifestPath)
		if err != nil {
			return err
		}
		if err := change(m); err != nil {
			return err
		}
		return manifest.Save(d.opts.ManifestPath, m)
	})
}

// flip turns a server of a repository on or off, as `mcpscope on` and `mcpscope off` do.
func flip(d *Daemon, client *broker.Client, repo, server string, enabled bool) error {
	id := server
	if err := tryEdit(d, func(m *manifest.Manifest) error {
		toggle, ok := m.Repos[repo].Servers[server]
		if !ok {
			return fmt.Errorf("%s does not have %s", repo, server)
		}
		id = m.Servers[server].EffectiveBrokerID(server)
		toggle.Enabled = enabled
		m.Repos[repo].Servers[server] = toggle
		return nil
	}); err != nil {
		return err
	}
	return client.SetRepoServerEnabled(context.Background(), repo, id, enabled)
}

func remoteServer(url string) manifest.ServerConfig {
	return manifest.ServerConfig{Transport: "http", URL: url}
}

// eventLog keeps the events of one reader.
type eventLog struct {
	t      *testing.T
	events chan broker.Event
	ended  chan error
	last   uint64 // the newest revision that this reader saw
}

func readEvents(t *testing.T, d *Daemon) *eventLog {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	l := &eventLog{t: t, events: make(chan broker.Event, 1<<14), ended: make(chan error, 1)}
	go func() { l.ended <- broker.WatchEvents(ctx, d.SocketPath(), func(ev broker.Event) { l.events <- ev }) }()
	return l
}

func (l *eventLog) read() broker.Event {
	l.t.Helper()
	select {
	case ev := <-l.events:
		l.last = max(l.last, ev.Revision)
		return ev
	case err := <-l.ended:
		l.t.Fatalf("the stream ended: %v", err)
	case <-time.After(30 * time.Second):
		l.t.Fatal("no event")
	}
	return broker.Event{}
}

// next skips the events of another kind.
func (l *eventLog) next(kind string) broker.Event {
	l.t.Helper()
	for {
		if ev := l.read(); ev.Type == kind {
			return ev
		}
	}
}

// catchUp reads up to the current revision and returns the topics of these changes. The
// daemon may merge changes, so their number depends on the speed of the reader.
func (l *eventLog) catchUp(client *broker.Client) string {
	l.t.Helper()
	var all []string
	for now := revision(l.t, client); l.last < now; {
		all = append(all, l.next("change").Topics...)
	}
	slices.Sort(all)
	return strings.Join(slices.Compact(all), ",")
}

func serverStatus(t *testing.T, client *broker.Client, id string) broker.ServerStatus {
	t.Helper()
	list, err := client.ListServers(context.Background())
	noErr(t, err)
	for _, s := range list {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("no server %q in %+v", id, list)
	return broker.ServerStatus{}
}

func revision(t *testing.T, client *broker.Client) uint64 {
	t.Helper()
	info, err := client.Info(context.Background())
	noErr(t, err)
	return info.Revision
}

func TestEventStreamReportsEachChangeOnce(t *testing.T) {
	ctx := context.Background()
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{
			"notion": remoteServer("https://notion.invalid/mcp"),
			"sentry": {Transport: "http", URL: "https://sentry.invalid/mcp", AuthTier: "vaulted_header", Headers: map[string]string{"X-Api-Key": sentryRef}},
		},
		Repos: map[string]manifest.RepoConfig{
			"web-app": {Path: "/tmp/web-app", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}},
		},
	})
	path := d.opts.ManifestPath
	toggle := func(enabled bool) error { return flip(d, client, "web-app", "notion", enabled) }
	otherProcess, err := oauth.NewStore(d.opts.StateDir)
	noErr(t, err)
	signInElsewhere := func() error {
		return otherProcess.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: "https://notion.invalid/mcp", AccessToken: "token", ExpiresAt: time.Now().Add(time.Hour)})
	}
	readStatus := func() error { _, err := client.ListServers(ctx); return err }
	setHeader := func() error {
		if err := otherProcess.PutHeader(sentryRef, "https://sentry.invalid/mcp", "value"); err != nil {
			return err
		}
		return client.Reload(ctx)
	}
	cacheMode := func(on bool) func() error {
		return func() error { _, err := client.SetCacheMode(ctx, on); return err }
	}
	clearCache := func() error { _, err := client.ClearCache(ctx, ""); return err }
	notion := func() broker.ServerStatus { return serverStatus(t, client, "notion") }
	sentry := func() broker.ServerStatus { return serverStatus(t, client, "sentry") }
	var good []byte
	var goodTime time.Time

	logs := []*eventLog{readEvents(t, d), readEvents(t, d)}
	for _, l := range logs {
		hello := l.read()
		info, err := client.Info(ctx)
		noErr(t, err)
		if hello.Type != "hello" || hello.Revision != 1 || hello.Time.IsZero() || hello.InstanceID != d.InstanceID() || hello.Version != version.Version || hello.Commit != version.Commit() ||
			info.Version != hello.Version || info.Commit != hello.Commit || info.InstanceID != hello.InstanceID || info.Revision != 1 {
			t.Fatalf("hello %+v does not match healthz %+v", hello, info)
		}
	}
	last := uint64(1)
	for _, step := range []struct {
		name   string
		act    func() error
		topics []string    // nil when nothing may be published
		shown  func() bool // what a reader must see as soon as it has the event
	}{
		{"delete a backup", func() error { return client.BackupsChanged(ctx) }, []string{"backups"}, nil},
		{"connect again", func() error { return client.ReloadAfterBackup(ctx) }, []string{"backups"}, nil},
		{"turn a server off", func() error { return toggle(false) }, []string{"config"}, nil},
		{"turn it off again", func() error { return toggle(false) }, nil, nil},
		{"turn it on", func() error { return toggle(true) }, []string{"config"}, nil},
		{"pause", func() error { return client.DisableServer(ctx, "notion") }, []string{"servers"}, func() bool { return !notion().Enabled }},
		{"pause again", func() error { return client.DisableServer(ctx, "notion") }, nil, nil},
		{"resume", func() error { return client.EnableServer(ctx, "notion") }, []string{"servers"}, func() bool { return notion().Enabled }},
		{"sign out without an account", func() error { return client.LogoutServer(ctx, "notion") }, nil, nil},
		{"sign in from another process", func() error { return errors.Join(signInElsewhere(), client.Reload(ctx)) }, []string{"auth"}, func() bool { return notion().Authenticated }},
		{"sign out", func() error { return client.LogoutServer(ctx, "notion") }, []string{"auth"}, func() bool { return !notion().Authenticated }},
		{"sign in that a status request notices first", func() error { return errors.Join(signInElsewhere(), readStatus()) }, []string{"auth"}, func() bool { return notion().Authenticated }},
		{"sign out again", func() error { return client.LogoutServer(ctx, "notion") }, []string{"auth"}, func() bool { return !notion().Authenticated }},
		{"sign out of an account that the daemon did not notice", func() error { return errors.Join(signInElsewhere(), client.LogoutServer(ctx, "notion")) }, []string{"auth"}, func() bool { return !notion().Authenticated }},
		{"sign in once more", func() error { return errors.Join(signInElsewhere(), readStatus()) }, []string{"auth"}, nil},
		{"sign out when another process was faster", func() error {
			return errors.Join(otherProcess.Delete("notion", "https://notion.invalid/mcp"), client.LogoutServer(ctx, "notion"))
		}, []string{"auth"}, func() bool { return !notion().Authenticated }},
		{"set a vaulted header", setHeader, []string{"auth"}, func() bool { return sentry().Authenticated }},
		{"replace the vaulted header", setHeader, []string{"auth"}, nil},
		{"clear the vaulted header", func() error { return client.LogoutServer(ctx, "sentry") }, []string{"auth"}, func() bool { return sentry().OAuthStatus == "header_missing" }},
		{"cache mode", cacheMode(true), []string{"cache"}, func() bool { return d.cache.Stats().Tier2Enabled }},
		{"same cache mode", cacheMode(true), nil, nil},
		{"cache size", func() error {
			return errors.Join(edit(d, func(m *manifest.Manifest) { m.Cache.MaxEntries = 100 }), client.Reload(ctx))
		}, []string{"cache"}, func() bool { return d.cache.Stats().MaxEntries == 100 }},
		{"clear an empty cache", clearCache, nil, nil},
		{"clear the cache", func() error {
			_, _, err := d.cache.GetOrLoad(ctx, "notion", "", "key", true, false, func(context.Context) ([]byte, bool, time.Duration, error) { return []byte("{}"), true, 0, nil })
			return errors.Join(err, clearCache())
		}, []string{"cache"}, func() bool { return d.cache.Stats().Entries == 0 }},
		{"edit the manifest", func() error {
			return errors.Join(edit(d, func(m *manifest.Manifest) {
				m.Repos["docs-site"] = manifest.RepoConfig{Path: "/tmp/docs-site"}
				m.Cache.Tier2ReadOnly = false
			}), client.Reload(ctx))
		}, []string{"cache", "config"}, func() bool { return !d.cache.Stats().Tier2Enabled }},
		{"write the same manifest again", func() error { return errors.Join(edit(d, func(*manifest.Manifest) {}), client.Reload(ctx)) }, nil, nil},
		{"break the manifest", func() error {
			good, _ = os.ReadFile(path)
			fi, err := os.Stat(path)
			if err != nil {
				return err
			}
			goodTime = fi.ModTime()
			if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
				return err
			}
			if client.Reload(ctx) == nil {
				return errors.New("a broken manifest was accepted")
			}
			return nil
		}, []string{"config"}, nil},
		{"read the broken manifest again", readStatus, nil, nil},
		// The error is the same, but status can name the line of the damage.
		{"break it in another line", func() error { return errors.Join(os.WriteFile(path, []byte("\n{"), 0o600), readStatus()) }, []string{"config"}, nil},
		{"break it in another way", func() error {
			shared := bytes.ReplaceAll(good, []byte(`"transport": "http"`), []byte(`"transport": "http", "broker_id": "shared"`))
			return errors.Join(os.WriteFile(path, shared, 0o600), readStatus())
		}, []string{"config"}, nil},
		{"read it again and again", func() error {
			var err error
			for range 20 { // The text of the error must not depend on the order of a map.
				err = errors.Join(err, readStatus())
			}
			return err
		}, nil, nil},
		{"put the last good manifest back with its old time", func() error {
			return errors.Join(os.WriteFile(path, good, 0o600), os.Chtimes(path, goodTime, goodTime), readStatus())
		}, []string{"config"}, nil},
		{"break it without a change of its size", func() error {
			damaged := append(good[:len(good)-1:len(good)-1], 'x')
			return errors.Join(os.WriteFile(path, damaged, 0o600), readStatus())
		}, []string{"config"}, nil},
		{"give it the time of the good one", func() error { return errors.Join(os.Chtimes(path, goodTime, goodTime), readStatus()) }, []string{"config"}, nil},
		// Nobody can see that repair without reading the file, and a look does not read a file
		// that it refused before.
		{"repair it with the same size and time", func() error {
			return errors.Join(os.WriteFile(path, good, 0o600), os.Chtimes(path, goodTime, goodTime), readStatus())
		}, nil, nil},
		{"ask for a reload", func() error { return client.Reload(ctx) }, []string{"config"}, nil},
		// The size of the cache was only in the manifest, so it goes and comes back with it.
		{"delete the manifest", func() error { return errors.Join(os.Remove(path), readStatus()) }, []string{"cache", "config"}, nil},
		{"look again without a manifest", readStatus, nil, nil},
		// Status fails without a manifest, so each of these is a change for whoever shows it.
		{"write an empty manifest", func() error { return errors.Join(manifest.Save(path, emptyManifest()), readStatus()) }, []string{"config"}, nil},
		{"delete the empty manifest", func() error { return errors.Join(os.Remove(path), readStatus()) }, []string{"config"}, nil},
		{"bring the good one back", func() error { return errors.Join(os.WriteFile(path, good, 0o600), readStatus()) }, []string{"cache", "config"}, nil},
		{"save another one of the same size at the same moment", func() error {
			fi, err := os.Stat(path)
			if err != nil {
				return err
			}
			other := bytes.ReplaceAll(good, []byte("docs-site"), []byte("docs-next"))
			return errors.Join(os.WriteFile(path+".new", other, 0o600), os.Chtimes(path+".new", fi.ModTime(), fi.ModTime()), os.Rename(path+".new", path), readStatus())
		}, []string{"config"}, nil},
	} {
		if err := step.act(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.topics != nil {
			last++
			for _, l := range logs {
				ev := l.next("change")
				if ev.Revision != last || !slices.Equal(ev.Topics, step.topics) || ev.Time.IsZero() {
					t.Fatalf("%s: got revision %d %v, want %d %v", step.name, ev.Revision, ev.Topics, last, step.topics)
				}
				if step.shown != nil && !step.shown() {
					t.Fatalf("%s: the event came before the new state", step.name)
				}
			}
		}
		if got := revision(t, client); got != last {
			t.Fatalf("%s: revision is %d, want %d", step.name, got, last)
		}
	}
}

// The content of the file is the same all the time, and so are its time and size.
func TestManifestThatNobodyMayRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may read everything")
	}
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{})
	for _, step := range []struct {
		mode    os.FileMode
		changes uint64
	}{{0, 1}, {0, 0}, {0o600, 1}, {0o600, 0}} {
		before := revision(t, client)
		noErr(t, os.Chmod(d.opts.ManifestPath, step.mode))
		_, err := client.ListServers(context.Background())
		noErr(t, err)
		if got := revision(t, client) - before; got != step.changes {
			t.Fatalf("mode %o: %d changes, want %d", step.mode, got, step.changes)
		}
	}
}

// Here the process has too many open files for a moment. Nothing in the file tells when such a
// problem is over, so each look has to try again.
func TestManifestThatCannotBeOpenedNow(t *testing.T) {
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{})
	before := d.events.current()
	var normal syscall.Rlimit
	noErr(t, syscall.Getrlimit(syscall.RLIMIT_NOFILE, &normal))
	few := normal
	few.Cur = 1
	noErr(t, syscall.Setrlimit(syscall.RLIMIT_NOFILE, &few))
	err := d.reloadManifest()
	noErr(t, syscall.Setrlimit(syscall.RLIMIT_NOFILE, &normal))
	if err == nil || d.events.current() != before+1 {
		t.Fatalf("the problem: %v, %d changes", err, d.events.current()-before)
	}
	d.maybeReloadManifest()
	if got := d.events.current(); got != before+2 {
		t.Fatalf("after the problem: %d changes, want 2", got-before)
	}
}

// Whoever reads the status holds d.mu. An event that comes out before this reader is done
// could reach a client that then takes the old state for the new one.
func TestEventsWaitForReadersOfTheOldState(t *testing.T) {
	ctx := context.Background()
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"notion": remoteServer("https://notion.invalid/mcp")},
		Repos: map[string]manifest.RepoConfig{
			"web-app": {Path: "/tmp/web-app", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}},
		},
	})
	// whileReading returns the revision at the moment when act has to wait for a reader.
	whileReading := func(name string, act func() error, done chan<- error) uint64 {
		d.mu.RLock()
		defer d.mu.RUnlock()
		go func() { done <- act() }()
		waitFor(t, name, func() bool {
			if d.mu.TryRLock() { // fails as soon as a writer waits
				d.mu.RUnlock()
				return false
			}
			return true
		})
		return d.events.current()
	}
	for _, step := range []struct {
		name string
		act  func() error
	}{
		{"pause", func() error { return client.DisableServer(ctx, "notion") }},
		{"toggle", func() error { return flip(d, client, "web-app", "notion", false) }},
		{"connection", func() error {
			st := d.states["notion"]
			d.changeServer("notion", st, func() { st.lastError = "down" })
			return nil
		}},
		{"manifest", func() error {
			return errors.Join(manifest.Save(d.opts.ManifestPath, emptyManifest()), client.Reload(ctx))
		}},
	} {
		before, done := revision(t, client), make(chan error, 1)
		if early := whileReading(step.name, step.act, done); early != before {
			t.Fatalf("%s: revision %d was out before the state changed", step.name, early)
		}
		noErr(t, <-done)
		if now := revision(t, client); now != before+1 {
			t.Fatalf("%s: revision went from %d to %d", step.name, before, now)
		}
	}
}

func TestEventStreamIsAdminOnly(t *testing.T) {
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"playwright": {Transport: "stdio", Command: "playwright-mcp"}},
		Repos:   map[string]manifest.RepoConfig{"web-app": {Path: "/tmp/web-app", Servers: map[string]manifest.ServerToggle{"playwright": {Enabled: true}}}},
	})
	req, err := http.NewRequest(http.MethodGet, d.ListenURL()+"/api/v1/events", nil)
	noErr(t, err)
	req.Header.Set("Authorization", "Bearer "+d.ownToken())
	resp, err := http.DefaultClient.Do(req)
	noErr(t, err)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("TCP answered HTTP %d", resp.StatusCode)
	}
	for _, path := range []string{"/api/v1/events", "/api/v1/events/stdio?repo=web-app&server=playwright"} {
		// A stream has no end, so the answer to HEAD would hold up the next request.
		for _, method := range []string{http.MethodPost, http.MethodHead} {
			req, err := http.NewRequest(method, "http://localhost"+path, nil)
			noErr(t, err)
			resp, err := client.HTTPClient.Do(req)
			noErr(t, err)
			resp.Body.Close()
			if resp.StatusCode != http.StatusMethodNotAllowed {
				t.Fatalf("%s %s answered HTTP %d", method, path, resp.StatusCode)
			}
		}
	}
}

// A daemon that stops still accepts connections until its last request is done. A stream
// that says hello then tells the app that the service is back.
func TestStoppingDaemonOpensNoStream(t *testing.T) {
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"playwright": {Transport: "stdio", Command: "playwright-mcp"}},
		Repos:   map[string]manifest.RepoConfig{"web-app": {Path: "/tmp/web-app", Servers: map[string]manifest.ServerToggle{"playwright": {Enabled: true}}}},
	})
	d.mu.Lock()
	d.stop()
	d.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := broker.WatchEvents(ctx, d.SocketPath(), func(ev broker.Event) { t.Errorf("event %+v", ev) })
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Errorf("events: %v", err)
	}
	err = broker.WatchStdio(ctx, d.SocketPath(), "web-app", "playwright", func(g broker.StdioGrant) { t.Errorf("grant %+v", g) })
	if err == nil || errors.Is(err, broker.ErrStdioGrantRemoved) || !strings.Contains(err.Error(), "503") {
		t.Errorf("stdio events: %v", err)
	}
}

// The end can come right after the start, before the service answers anybody. Nothing listens then any more
// either, so the next service on the same files can start.
func TestNextServiceStartsAtOnce(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1)) // so that the end often comes first
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{}))
	for range 50 {
		d, _ = restart(t, d, time.Hour, time.Hour)
	}
}

// `on` and `off` run at the same time. Each saves the manifest and tells the daemon after
// that. When the call of the older one comes last, the newer switch must stay.
func TestLateSwitchDoesNotWin(t *testing.T) {
	ctx := context.Background()
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"notion": remoteServer("https://notion.invalid/mcp"), "linear": remoteServer("https://linear.invalid/mcp")},
		Repos: map[string]manifest.RepoConfig{
			"web-app": {Path: "/tmp/web-app", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}},
		},
	})
	noErr(t, flip(d, client, "web-app", "notion", false))
	before := revision(t, client)
	noErr(t, client.SetRepoServerState(ctx, "web-app", "notion", true, "gateway"))
	if _, _, g, ok := d.lookup(scope{"web-app", "notion"}); !ok || g.enabled || g.exposure != "native" {
		t.Fatalf("an old call replaced what the manifest says: %+v", g)
	}
	if now := revision(t, client); now != before {
		t.Fatalf("revision went from %d to %d", before, now)
	}
	resp, err := client.HTTPClient.Post("http://localhost/api/v1/repos/web-app/servers/notion/enable", "application/json", nil)
	noErr(t, err)
	defer resp.Body.Close()
	var reply struct {
		Data struct {
			Enabled  bool   `json:"enabled"`
			Exposure string `json:"exposure"`
		} `json:"data"`
	}
	noErr(t, json.NewDecoder(resp.Body).Decode(&reply))
	if reply.Data.Enabled || reply.Data.Exposure != "native" {
		t.Fatalf("the reply does not say what counts: %+v", reply)
	}
	for _, step := range []struct {
		repo, server, exposure, want string
	}{
		{"web-app", "linear", "", "404"},
		{"docs-site", "notion", "", "404"},
		{"web-app", "notion", "both", "400"},
	} {
		if err := client.SetRepoServerState(ctx, step.repo, step.server, true, step.exposure); err == nil || !strings.Contains(err.Error(), step.want) {
			t.Fatalf("%+v: %v", step, err)
		}
	}
}

// The cache mode is in the manifest, and somebody else can keep its lock for long. Whoever hears
// that it did not work, or stopped to wait, must not find the change later.
func TestCacheModeGivesUp(t *testing.T) {
	d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{})
	if d.lockWait >= 10*time.Second {
		t.Fatalf("`mcpscope cache` gives up before the daemon, which waits for %s", d.lockWait)
	}
	d.lockWait = 300 * time.Millisecond
	client := start(t, d)
	unchanged := func(name string) {
		t.Helper()
		time.Sleep(100 * time.Millisecond) // enough for a change that comes late
		m, err := manifest.Load(d.opts.ManifestPath)
		noErr(t, err)
		if m.Cache.Tier2ReadOnly || d.cache.Stats().Tier2Enabled {
			t.Fatalf("%s: the change came after the error", name)
		}
	}
	lock := func() func() {
		t.Helper()
		unlock, ok := tryLock(t, d)
		if !ok {
			t.Fatal("the lock is not free")
		}
		return unlock
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	unlock := lock()
	if _, err := client.SetCacheMode(ctx, true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a client that did not wait: %v", err)
	}
	time.Sleep(50 * time.Millisecond) // The daemon hears of it when the connection is gone.
	unlock()
	unchanged("a client that did not wait")

	unlock = lock()
	if _, err := client.SetCacheMode(context.Background(), true); err == nil || !strings.Contains(err.Error(), errBusy.Error()) {
		t.Fatalf("a client that waited: %v", err)
	}
	unlock()
	unchanged("a client that waited")

	if _, err := client.SetCacheMode(context.Background(), true); err != nil || !d.cache.Stats().Tier2Enabled {
		t.Fatalf("nobody has the lock: %v", err)
	}
}

// The limit can end in the moment in which the change starts. Then the answer has to wait.
func TestLockKeepsItsWord(t *testing.T) {
	d := newEventDaemon(t, Options{}, &manifest.Manifest{})
	ctx, cancel := context.WithCancel(context.Background())
	failure := errors.New("the disk is full")
	ran := false
	if err := d.withLock(ctx, func() error {
		cancel()
		time.Sleep(50 * time.Millisecond)
		ran = true
		return failure
	}); !errors.Is(err, failure) || !ran {
		t.Fatalf("ran: %v, error: %v", ran, err)
	}
}

// `mcpscope service restart` names the process when it cannot restart it. Agents and web
// pages can reach the TCP port, and they have no use for the number.
func TestOnlyTheSocketTellsTheProcess(t *testing.T) {
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{})
	for url, get := range map[string]*http.Client{"http://localhost": client.HTTPClient, d.ListenURL(): http.DefaultClient} {
		resp, err := get.Get(url + "/healthz")
		noErr(t, err)
		defer resp.Body.Close()
		var reply map[string]any
		noErr(t, json.NewDecoder(resp.Body).Decode(&reply))
		want := any(nil)
		if get == client.HTTPClient {
			want = float64(os.Getpid())
		}
		if reply["pid"] != want || reply["instance_id"] != d.InstanceID() {
			t.Errorf("%s: %v", url, reply)
		}
	}
}

// fakeUpstream is a remote MCP server whose behaviour a test can change.
type fakeUpstream struct {
	url     string
	tools   atomic.Int32
	down    atomic.Bool
	open    atomic.Bool   // it needs no sign-in
	expired atomic.Bool   // the session is gone
	renew   chan struct{} // an agent gets a new session when the test closes this
}

func startUpstream(t *testing.T) *fakeUpstream {
	u := &fakeUpstream{renew: make(chan struct{})}
	closed := wantsSignIn(u)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u.open.Load() {
			u.ServeHTTP(w, r)
			return
		}
		closed.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	u.url = srv.URL
	return u
}

func (u *fakeUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req rpcRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	reply := func(kind, value string) { fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,%q:%s}`, req.ID, kind, value) }
	switch {
	case u.down.Load():
		http.Error(w, "down", http.StatusBadGateway)
	case len(req.ID) == 0:
		w.WriteHeader(http.StatusAccepted)
	case req.Method == "initialize":
		if u.expired.Load() {
			select {
			case <-u.renew:
				u.expired.Store(false)
			case <-r.Context().Done():
			}
		}
		w.Header().Set("Mcp-Session-Id", "session")
		reply("result", `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}`)
	case u.expired.Load():
		http.NotFound(w, r)
	case strings.Contains(string(req.Params), "refuse"):
		reply("error", fmt.Sprintf(`{"code":-32000,"message":"no such page %s"}`, strings.Repeat("x", 5000)))
	default:
		list := make([]string, u.tools.Load())
		for i := range list {
			list[i] = fmt.Sprintf(`{"name":"tool-%d"}`, i)
		}
		reply("result", fmt.Sprintf(`{"tools":[%s]}`, strings.Join(list, ",")))
	}
}

// send makes one request as an agent does. The answer never comes from the cache.
func send(d *Daemon, path, worktree, rpc, params string) (string, error) {
	token, err := manifest.ReadLocalToken(d.opts.StateDir, "")
	if err != nil {
		return "", err
	}
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":%s}`, rpc, params)
	req, err := http.NewRequest(http.MethodPost, d.ListenURL()+path, strings.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-MCPScope-Cache", "bypass")
	if worktree != "" {
		req.Header.Set(worktreeHeader, worktree)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	reply, err := io.ReadAll(resp.Body)
	if err == nil && resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return string(reply), err
}

func call(t *testing.T, d *Daemon, path, worktree, rpc, params string) string {
	t.Helper()
	reply, err := send(d, path, worktree, rpc, params)
	if err != nil {
		t.Fatalf("%s: %v %s", rpc, err, reply)
	}
	return reply
}

func signIn(t *testing.T, d *Daemon, id, url string) {
	t.Helper()
	noErr(t, d.oauth.Store.Put(oauth.TokenRecord{ServerID: id, UpstreamURL: url, AccessToken: "token", ExpiresAt: time.Now().Add(time.Hour)}))
}

func TestEventStreamFollowsTheConnection(t *testing.T) {
	up := startUpstream(t)
	up.tools.Store(2)
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"notion": remoteServer(up.url)},
		Repos: map[string]manifest.RepoConfig{
			"web-app": {Path: "/tmp/web-app", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}},
		},
	})
	log := readEvents(t, d)
	log.next("hello")
	notion := func() broker.ServerStatus { return serverStatus(t, client, "notion") }
	const path = "/mcp/r/web-app/s/notion"
	list := func() { t.Helper(); call(t, d, path, "", "tools/list", "{}") }

	// The OAuth callback stores the token and then calls OnAuthReady.
	signIn(t, d, "notion", up.url)
	d.oauth.OnAuthReady("notion")
	if got, s := log.catchUp(client), notion(); got != "auth,servers" || !s.Authenticated || !s.Connected || s.ToolCount != 2 {
		t.Fatalf("sign in: %q %+v", got, s)
	}
	list()
	if act := log.next("activity"); act.Revision != 0 || act.Activity == nil || act.Time != act.Activity.Timestamp {
		t.Fatalf("activity %+v", act)
	}
	if got := log.catchUp(client); got != "" {
		t.Fatalf("the same tool count published %q", got)
	}
	up.tools.Store(3)
	list()
	if got, s := log.catchUp(client), notion(); got != "servers" || s.ToolCount != 3 {
		t.Fatalf("new tool: %q %+v", got, s)
	}
	up.down.Store(true)
	list()
	if got, s := log.catchUp(client), notion(); got != "servers" || !strings.Contains(s.LastError, "502") {
		t.Fatalf("failure: %q %+v", got, s)
	}
	list()
	if got := log.catchUp(client); got != "" {
		t.Fatalf("the same error published %q", got)
	}
	up.down.Store(false)
	list()
	if got, s := log.catchUp(client), notion(); got != "servers" || s.LastError != "" {
		t.Fatalf("recovery: %q %+v", got, s)
	}
	call(t, d, path, "", "tools/call", `{"name":"refuse"}`)
	if got, s := log.catchUp(client), notion(); got != "servers" || !strings.Contains(s.LastError, "no such page") || len(s.LastError) > 2<<10 {
		t.Fatalf("a long error: %q, %d bytes: %.100s", got, len(s.LastError), s.LastError)
	}
}

// The remote server forgot the session and takes its time for a new one. Until then the
// server is not connected, and status says so.
func TestEventStreamShowsALostSession(t *testing.T) {
	up := startUpstream(t)
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"notion": remoteServer(up.url)},
		Repos: map[string]manifest.RepoConfig{
			"web-app": {Path: "/tmp/web-app", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}},
		},
	})
	signIn(t, d, "notion", up.url)
	const path = "/mcp/r/web-app/s/notion"
	call(t, d, path, "", "tools/list", "{}")
	if !serverStatus(t, client, "notion").Connected {
		t.Fatal("not connected")
	}
	log := readEvents(t, d)
	log.next("hello")
	up.expired.Store(true)
	done := make(chan error, 1)
	go func() { _, err := send(d, path, "", "tools/list", "{}"); done <- err }()
	if ev := log.next("change"); !slices.Equal(ev.Topics, []string{"servers"}) || serverStatus(t, client, "notion").Connected {
		t.Fatalf("lost session: %v, still connected", ev.Topics)
	}
	close(up.renew)
	noErr(t, <-done)
	if got := log.catchUp(client); got != "servers" || !serverStatus(t, client, "notion").Connected {
		t.Fatalf("new session: %q", got)
	}
}

// The app shows the requests of one repository, so every way to record one must name it.
// The sync of worktrees has its own test.
func TestActivityNamesItsRepository(t *testing.T) {
	up := startUpstream(t)
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"notion": remoteServer(up.url), "linear": remoteServer("https://linear.invalid/mcp"), "figma": remoteServer(up.url)},
		Repos: map[string]manifest.RepoConfig{
			"web-app": {Path: t.TempDir(), Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{
				"notion": {Enabled: true}, "linear": {Enabled: true}, "figma": {Enabled: true, Exposure: "gateway"},
			}},
		},
	})
	signIn(t, d, "notion", up.url)
	signIn(t, d, "figma", up.url)
	log := readEvents(t, d)
	log.next("hello")
	const native, gateway = "/mcp/r/web-app/s/", "/mcp/r/web-app/gateway"
	for _, step := range []struct{ name, path, rpc, params, server, method string }{
		{"new session", native + "notion", "initialize", `{}`, "notion", "initialize"},
		{"tool list", native + "notion", "tools/list", `{}`, "notion", "tools/list"},
		{"tool call", native + "notion", "tools/call", `{"name":"tool-0"}`, "notion", "tools/call"},
		{"server without a sign-in", native + "linear", "tools/list", `{}`, "linear", "tools/list"},
		{"question to the gateway", gateway, "tools/call", `{"name":"mcpscope_list"}`, "gateway:web-app", "gateway/mcpscope_list"},
		{"tool call through the gateway", gateway, "tools/call", `{"name":"mcpscope_call_tool","arguments":{"server":"figma","tool":"tool-0"}}`, "figma", "gateway/tools/call"},
	} {
		call(t, d, step.path, "", step.rpc, step.params)
		if act := log.next("activity").Activity; act.Repo != "web-app" || act.Server != step.server || act.Method != step.method {
			t.Fatalf("%s: %+v", step.name, act)
		}
	}
}

// Every command that writes the manifest asks for a reload, so a reload must not cut the
// connections of servers that nobody touched.
func TestReloadKeepsConnectionsUntilTheVaultedHeaderChanges(t *testing.T) {
	up := startUpstream(t)
	up.tools.Store(1)
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"sentry": {Transport: "http", URL: up.url, AuthTier: "vaulted_header", Headers: map[string]string{"X-Api-Key": sentryRef}}},
		Repos: map[string]manifest.RepoConfig{
			"web-app": {Path: "/tmp/web-app", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"sentry": {Enabled: true}}},
		},
	})
	ctx := context.Background()
	sentry := func() broker.ServerStatus { return serverStatus(t, client, "sentry") }
	noErr(t, d.oauth.Store.PutHeader(sentryRef, up.url, "old"))
	noErr(t, client.Reload(ctx))
	call(t, d, "/mcp/r/web-app/s/sentry", "", "tools/list", "{}")
	before := revision(t, client)
	noErr(t, client.Reload(ctx))
	if s := sentry(); !s.Connected || s.ToolCount != 1 || revision(t, client) != before {
		t.Fatalf("a reload without a change touched the connection: %+v", s)
	}
	log := readEvents(t, d)
	log.next("hello")
	noErr(t, d.oauth.Store.PutHeader(sentryRef, up.url, "new"))
	noErr(t, client.Reload(ctx))
	if ev := log.next("change"); !slices.Equal(ev.Topics, []string{"auth", "servers"}) || sentry().Connected {
		t.Fatalf("rotated header: %v, connected=%v", ev.Topics, sentry().Connected)
	}
}

// localServer is a server that the daemon runs itself. The name of a tool says what a call does.
var localServer = manifest.ServerConfig{Transport: "stdio", Command: "sh", StdioMode: "daemon_managed", AllowDaemonStdio: true, Args: []string{"-c", `
echo $$ > pid
i=0
while [ "$i" -lt 20 ] && read -r line; do
  i=$((i+1))
  id=${line#*\"id\":}
  id=${id%%,*}
  reply='"result":{"content":[]}'
  case "$line" in
    *notifications/initialized*) continue;;
    *tools/list*) reply='"result":{"tools":[{"name":"query","annotations":{"readOnlyHint":true}}]}';;
    *refuse*) reply='"error":{"code":-32000,"message":"no such table"}';;
    *migrate*) echo '{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}';;
  esac
  printf '{"jsonrpc":"2.0","id":%s,%s}\n' "$id" "$reply"
done
`}}

func TestEventStreamFollowsAServerThatTheDaemonRuns(t *testing.T) {
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"postgres-local": localServer},
		Repos: map[string]manifest.RepoConfig{
			"api-server": {Path: t.TempDir(), Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"postgres-local": {Enabled: true}}},
		},
	})
	log := readEvents(t, d)
	log.next("hello")
	postgres := func() broker.ServerStatus { return serverStatus(t, client, "postgres-local") }
	const path = "/mcp/r/api-server/s/postgres-local"
	for _, step := range []struct {
		rpc, tool string
		shown     func(broker.ServerStatus) bool
	}{
		{"tools/list", "", func(s broker.ServerStatus) bool { return s.Connected && s.ToolCount == 1 && s.ReadOnlyToolCount == 1 }},
		{"tools/call", "refuse", func(s broker.ServerStatus) bool { return strings.Contains(s.LastError, "no such table") }},
		{"tools/call", "query", func(s broker.ServerStatus) bool { return s.LastError == "" }},
		{"tools/call", "migrate", func(s broker.ServerStatus) bool { return s.ReadOnlyToolCount == 0 }}, // until the next list
	} {
		call(t, d, path, "", step.rpc, fmt.Sprintf(`{"name":%q}`, step.tool))
		if got, s := log.catchUp(client), postgres(); got != "servers" || !step.shown(s) {
			t.Fatalf("%s %s: %q %+v", step.rpc, step.tool, got, s)
		}
	}
	d.mu.Lock()
	d.opts.StdioIdleTimeout = time.Millisecond
	d.mu.Unlock()
	call(t, d, path, "", "tools/call", `{"name":"query"}`)
	if ev, s := log.next("change"), postgres(); !slices.Equal(ev.Topics, []string{"servers"}) || s.Connected || s.ToolCount != 0 {
		t.Fatalf("idle process: %v %+v", ev.Topics, s)
	}
}

// Two worktrees run one process each of a stdio server, and status shows one server.
func TestEventStreamShowsStdioProcessesAsOneServer(t *testing.T) {
	root := filepath.Join(t.TempDir(), "main")
	initTestRepo(t, root)
	root, err := filepath.EvalSymlinks(root)
	noErr(t, err)
	linked := filepath.Join(filepath.Dir(root), "linked")
	runGitCmd(t, root, "worktree", "add", "--detach", linked)
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"postgres-local": localServer},
		Repos: map[string]manifest.RepoConfig{
			"api-server": {Path: root, Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"postgres-local": {Enabled: true}}},
		},
	})
	log := readEvents(t, d)
	log.next("hello")
	list := func(worktree string) {
		t.Helper()
		if reply := call(t, d, "/mcp/r/api-server/s/postgres-local", worktree, "tools/list", "{}"); !strings.Contains(reply, "query") {
			t.Fatal(reply)
		}
	}
	end := func(worktree string, left int) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(worktree, "pid"))
		noErr(t, err)
		pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		noErr(t, err)
		noErr(t, syscall.Kill(pid, syscall.SIGKILL))
		waitFor(t, "the end of the process", func() bool {
			d.mu.RLock()
			defer d.mu.RUnlock()
			return len(d.bridges) == left
		})
	}
	postgres := func() broker.ServerStatus { return serverStatus(t, client, "postgres-local") }
	list(root)
	if got, s := log.catchUp(client), postgres(); got != "servers" || !s.Connected || s.ToolCount != 1 {
		t.Fatalf("first process: %q %+v", got, s)
	}
	list(linked)
	if got := log.catchUp(client); got != "" {
		t.Fatalf("a second process of the same server published %q", got)
	}
	end(root, 1)
	if got, s := log.catchUp(client), postgres(); got != "" || !s.Connected || s.ToolCount != 1 {
		t.Fatalf("the end of one of two processes: %q %+v", got, s)
	}
	end(linked, 0)
	if got, s := log.catchUp(client), postgres(); got != "servers" || s.Connected || s.ToolCount != 0 {
		t.Fatalf("the end of the last process: %q %+v", got, s)
	}
}

func TestEventStreamSeesWhatNoRequestTells(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "docs-site")
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: 20 * time.Millisecond}, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"notion": remoteServer("https://notion.invalid/mcp")},
		Repos:   map[string]manifest.RepoConfig{"docs-site": {Path: folder}},
	})
	log := readEvents(t, d)
	log.next("hello")
	otherProcess, err := oauth.NewStore(d.opts.StateDir)
	noErr(t, err)
	// No refresh token, so the sign-in ends with the access token.
	expires := time.Now().Add(time.Second)
	noErr(t, otherProcess.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: "https://notion.invalid/mcp", AccessToken: "token", ExpiresAt: expires}))
	ev, s := log.next("change"), serverStatus(t, client, "notion")
	if time.Now().Before(expires) && !s.Authenticated { // else this machine was too slow to see the sign-in
		t.Fatalf("sign-in by another process: %v %+v", ev.Topics, s)
	}
	for s.Authenticated { // when the daemon looks during the write, it sees the sign-in in two steps
		if !slices.Equal(ev.Topics, []string{"auth"}) {
			t.Fatalf("sign-in by another process: %v %+v", ev.Topics, s)
		}
		ev, s = log.next("change"), serverStatus(t, client, "notion")
	}
	if !slices.Equal(ev.Topics, []string{"auth"}) || s.OAuthStatus != "sign_in_required" {
		t.Fatalf("expired token: %v %+v", ev.Topics, s)
	}
	noErr(t, os.Mkdir(folder, 0o755))
	if ev := log.next("change"); !slices.Equal(ev.Topics, []string{"config"}) {
		t.Fatalf("new folder: %v", ev.Topics)
	}
}

// The daemon here has no repository and gets no request, and its watcher has the interval
// of a real one.
func TestManifestEditIsSeenWithoutARequest(t *testing.T) {
	if defaultWorktreeWatchInterval > 2*time.Second {
		t.Fatalf("an edit may take %s", defaultWorktreeWatchInterval)
	}
	d, _ := startEventDaemon(t, Options{}, &manifest.Manifest{})
	log := readEvents(t, d)
	log.next("hello")
	m := emptyManifest()
	m.Servers["linear"] = remoteServer("https://linear.invalid/mcp")
	noErr(t, manifest.Save(d.opts.ManifestPath, m))
	if ev := log.next("change"); !slices.Equal(ev.Topics, []string{"config"}) {
		t.Fatalf("topics %v", ev.Topics)
	}
}

func TestWorktreeCoverageIsPartOfStatus(t *testing.T) {
	config := func(mode string) *manifest.Manifest {
		return &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"app": {Vendors: []string{"claude"}, Worktrees: mode}}}
	}
	if !sameConfig(config(""), config("auto")) || sameConfig(config("auto"), config("none")) {
		t.Fatal("changing worktree ownership needs a config event")
	}
}

// Status reads the folder of each repository, so a change there is a change of the status. A
// client asks the daemon for the servers first. After that, it must hear of every change to
// the folder that it read, also when the daemon knew the folder only since that moment.
func TestEventStreamFollowsTheRepositoryFolders(t *testing.T) {
	ctx := context.Background()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	noErr(t, err)
	folder := func(name string) string { return filepath.Join(dir, name) }
	root, linked, extra := folder("web-app"), folder("docs-site"), folder("extra")
	initTestRepo(t, root)
	runGitCmd(t, root, "worktree", "add", "-b", "docs", linked)
	initTestRepo(t, folder("api-server"))
	// Without vendors the daemon writes nothing into a repository.
	m := &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"web-app": {Path: root}, "docs-site": {Path: linked}, "mobile-app": {Path: folder("mobile-app")}}}
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	log := readEvents(t, d)
	log.next("hello")
	git := func(dir string, args ...string) func() {
		return func() { t.Helper(); runGitCmd(t, dir, args...) }
	}
	for _, step := range []struct {
		name    string
		act     func()
		changes uint64
	}{
		{"first look", func() {}, 0},
		{"nothing", func() {}, 0},
		{"new branch in the linked checkout", git(linked, "switch", "-c", "docs-2"), 1},
		{"new branch in the main checkout", git(root, "switch", "-c", "next"), 1},
		{"commit", git(root, "commit", "--allow-empty", "-m", "work"), 0},
		{"start of a rebase", git(linked, "checkout", "--detach"), 1},
		{"end of the rebase", git(linked, "switch", "docs-2"), 1},
		{"new worktree with a relative path", git(root, "-c", "worktree.useRelativePaths=true", "worktree", "add", "--detach", extra), 1},
		{"other commit without a branch", git(extra, "checkout", "--detach", "HEAD~1"), 0},
		{"deleted worktree", func() { noErr(t, os.RemoveAll(extra)) }, 1},
		{"pruned worktree", git(root, "worktree", "prune"), 0},
		{"checkout has a path but no index", git(root, "worktree", "add", "--detach", "--no-checkout", extra), 1},
		{"checkout becomes eligible at the same path", git(extra, "read-tree", "HEAD"), 1},
		{"new folder", func() { noErr(t, os.Mkdir(folder("mobile-app"), 0o755)) }, 1},
		{"deleted folder", func() { noErr(t, os.Remove(folder("mobile-app"))) }, 1},
		{"new repository and at once its first worktree", func() {
			m.Repos["api-server"] = manifest.RepoConfig{Path: folder("api-server")}
			noErr(t, errors.Join(manifest.Save(d.opts.ManifestPath, m), client.Reload(ctx)))
			runGitCmd(t, folder("api-server"), "worktree", "add", folder("api-server-2"))
		}, 2},
		{"only the linked checkout stays", func() {
			m.Repos = map[string]manifest.RepoConfig{"docs-site": {Path: linked}}
			noErr(t, errors.Join(manifest.Save(d.opts.ManifestPath, m), client.Reload(ctx)))
		}, 1},
		{"new branch in its own folder", git(linked, "switch", "-c", "docs-3"), 0},
		{"the main checkout comes back", func() {
			m.Repos["web-app"] = manifest.RepoConfig{Path: root}
			noErr(t, errors.Join(manifest.Save(d.opts.ManifestPath, m), client.Reload(ctx)))
		}, 1},
	} {
		before := revision(t, client)
		step.act()
		_, err := client.ListServers(ctx)
		noErr(t, err)
		if got := revision(t, client) - before; got != step.changes {
			t.Fatalf("%s: %d changes, want %d", step.name, got, step.changes)
		}
		if got := log.catchUp(client); step.changes > 0 && got != "config" {
			t.Fatalf("%s: topics %q", step.name, got)
		}
	}
}

// A look that runs already can be past the place of a change. A client that asks after the
// change needs one more look. Else the daemon keeps the state before it in mind, and has
// nothing to tell when the folder changes back.
func TestCallGetsALookThatStartsAfterIt(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "web-app")
	head := filepath.Join(filepath.Dir(addWorktree(t, root, root+"-1")), "HEAD")
	gitdir := addWorktree(t, root, root+"-2")
	content, err := os.ReadFile(gitdir)
	noErr(t, err)
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"web-app": {Path: root}}})
	_, err = client.ListServers(ctx)
	noErr(t, err)
	before := revision(t, client)

	makePipe(t, gitdir)
	started := time.Now()
	go d.refreshFolders()
	held := holdReader(t, gitdir) // This look knows the branch of the first worktree already.
	noErr(t, errors.Join(os.Remove(gitdir), os.WriteFile(gitdir, content, 0o644), os.WriteFile(head, []byte("ref: refs/heads/docs\n"), 0o644)))
	answered := make(chan error, 1)
	go func() { _, err := client.ListServers(ctx); answered <- err }()
	time.Sleep(50 * time.Millisecond) // The call now waits.
	release(t, held, string(content))
	noErr(t, <-answered)
	if time.Since(started) >= folderWait {
		t.Skip("this machine is too slow: the call did not wait for its look")
	}
	if got := revision(t, client) - before; got != 1 {
		t.Fatalf("%d changes, want 1", got)
	}
}

// holdReader waits until the daemon reads the named pipe at path. It then keeps the daemon
// waiting there until the test closes the result.
func holdReader(t *testing.T, path string) *os.File {
	t.Helper()
	var pipe *os.File
	waitFor(t, "a reader of "+filepath.Base(path), func() bool {
		var err error
		pipe, err = os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0) // fails without a reader
		return err == nil
	})
	t.Cleanup(func() { _ = pipe.Close() })
	return pipe
}

// addWorktree makes a complete linked worktree without a branch: its folder and what Git notes
// about it. It returns the file that names the folder.
func addWorktree(t *testing.T, root, folder string) string {
	t.Helper()
	meta := filepath.Join(root, ".git", "worktrees", filepath.Base(folder))
	gitdir, head := filepath.Join(meta, "gitdir"), filepath.Join(root, ".git", "HEAD")
	noErr(t, errors.Join(os.MkdirAll(meta, 0o755), os.Mkdir(folder, 0o755), os.WriteFile(filepath.Join(meta, "index"), nil, 0o644), os.WriteFile(gitdir, []byte(folder+"/.git\n"), 0o644)))
	if _, err := os.Stat(head); err != nil {
		noErr(t, os.WriteFile(head, []byte("ref: refs/heads/main\n"), 0o644))
	}
	return gitdir
}

// makePipe puts a named pipe in the place of a file. Whoever opens it to read waits there, at
// the latest until the end of the test.
func makePipe(t *testing.T, path string) string {
	t.Helper()
	noErr(t, errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), syscall.Mkfifo(path+".pipe", 0o600), os.Rename(path+".pipe", path)))
	t.Cleanup(func() {
		if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeNamedPipe == 0 {
			return
		}
		if pipe, err := os.OpenFile(path, os.O_RDWR, 0); err == nil { // This never waits.
			noErr(t, os.Remove(path))
			release(t, pipe, "\n")
		}
	})
	return path
}

// release ends the wait at a named pipe. The reader gets this text. There has to be one: a Mac
// sometimes does not tell the reader about the end of a pipe that nobody wrote to.
func release(t *testing.T, pipe *os.File, text string) {
	t.Helper()
	_, err := pipe.WriteString(text)
	noErr(t, errors.Join(err, pipe.Close()))
}

// The service can start while the first command writes the manifest. An empty manifest from
// the service would take the place of everything that the command imported.
func TestStartKeepsTheFirstManifest(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir) // An old MCPScope home of this computer must not count.
	t.Setenv("MCPSCOPE_HOME", dir)
	path := filepath.Join(dir, "manifest.json")
	started := make(chan *Daemon, 1)
	noErr(t, manifest.WithLock(path, func() error { // as `mcpscope init` does
		go func() {
			d, err := New(Options{StateDir: dir, ManifestPath: path})
			if err != nil {
				t.Error(err)
			}
			started <- d
		}()
		select {
		case <-started:
			return errors.New("the service did not wait for the command")
		case <-time.After(100 * time.Millisecond):
		}
		m := emptyManifest()
		m.Servers["linear"] = remoteServer("https://linear.invalid/mcp")
		return manifest.Save(path, m)
	}))
	d := <-started
	m, err := manifest.Load(path)
	noErr(t, err)
	if _, _, _, served := d.lookupServer("linear"); !served || len(m.Servers) != 1 {
		t.Fatalf("the first manifest got lost: served=%v, on disk: %v", served, m.Servers)
	}
}

// An edit during the start can come right after the daemon read the file.
func TestEditDuringTheStartIsSeen(t *testing.T) {
	dir := t.TempDir()
	path, pauses := filepath.Join(dir, "manifest.json"), killsPath(dir)
	noErr(t, manifest.Save(path, emptyManifest()))
	noErr(t, errors.Join(os.MkdirAll(filepath.Dir(pauses), 0o700), syscall.Mkfifo(pauses, 0o600)))
	var d *Daemon
	started := make(chan error, 1)
	go func() {
		var err error
		d, err = New(Options{StateDir: dir, ManifestPath: path})
		started <- err
	}()
	start := holdReader(t, pauses) // New reads this file after the manifest.
	m := emptyManifest()
	m.Servers["linear"] = remoteServer("https://linear.invalid/mcp")
	noErr(t, manifest.Save(path, m))
	_, err := start.WriteString("{}")
	noErr(t, errors.Join(err, start.Close()))
	noErr(t, <-started)
	if _, _, _, ok := d.lookupServer("linear"); !ok {
		t.Fatal("the edit got lost")
	}
}

// The token file is one setting of many. An edit that turns a server off must count, whatever
// is wrong with that file.
func TestEditCountsWithoutItsTokenFile(t *testing.T) {
	ctx := context.Background()
	m := &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"notion": remoteServer("https://notion.invalid/mcp")},
		Repos: map[string]manifest.RepoConfig{
			"web-app": {Path: "/tmp/web-app", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}},
		},
	}
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	old := d.ownToken()
	accepts := func(token string) bool {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, d.ListenURL()+"/mcp/r/web-app/s/notion", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		noErr(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		noErr(t, err)
		defer resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}
	log := readEvents(t, d)
	log.next("hello")

	m.Broker.LocalTokenFile = filepath.Join(d.opts.StateDir, "agents.token")
	noErr(t, os.Mkdir(m.Broker.LocalTokenFile, 0o700))
	m.Repos["web-app"].Servers["notion"] = manifest.ServerToggle{Enabled: false}
	noErr(t, manifest.Save(d.opts.ManifestPath, m))
	if err := client.Reload(ctx); err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatalf("the reload must name the problem: %v", err)
	}
	if got := log.catchUp(client); got != "config" {
		t.Fatalf("edit: %q", got)
	}
	if _, _, g, _ := d.lookup(scope{"web-app", "notion"}); g.enabled {
		t.Fatal("a server that was turned off still answers")
	}
	m.Servers["figma"] = remoteServer("https://figma.invalid/mcp")
	noErr(t, manifest.Save(d.opts.ManifestPath, m))
	serverStatus(t, client, "figma")
	if got := log.catchUp(client); got != "config" {
		t.Fatalf("next edit: %q", got)
	}
	if !accepts(old) {
		t.Fatal("agents lost their access")
	}
	noErr(t, os.Remove(m.Broker.LocalTokenFile))
	serverStatus(t, client, "figma") // This look finds no file and writes one.
	token, err := manifest.ReadLocalToken(d.opts.StateDir, m.Broker.LocalTokenFile)
	noErr(t, err)
	if token != old || !accepts(token) { // Its own token, because it is in all config files.
		t.Fatal("the repaired token file does not count")
	}
	if got := log.catchUp(client); got != "" {
		t.Fatalf("the repair changed nothing that status shows, but published %q", got)
	}
}

// stalledReader opens a stream and does not read it until the test asks for the events.
func stalledReader(t *testing.T, d *Daemon) *bufio.Reader {
	t.Helper()
	conn, err := net.Dial("unix", d.SocketPath())
	noErr(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = io.WriteString(conn, "GET /api/v1/events HTTP/1.1\r\nHost: localhost\r\n\r\n")
	noErr(t, err)
	var reader *eventReader
	waitFor(t, "the stalled reader", func() bool {
		d.events.mu.Lock()
		defer d.events.mu.Unlock()
		for r := range d.events.readers {
			reader = r
		}
		return reader != nil
	})
	recorded := make(chan struct{})
	go func() {
		defer close(recorded)
		// More than every socket buffer on the way can take.
		big := strings.Repeat("x", 4<<10)
		for i := range 3000 {
			d.recordActivity(ActivityEvent{Server: big, Method: big, Tool: big, Error: big, LatencyMS: int64(i)})
		}
	}()
	select {
	case <-recorded:
	case <-time.After(30 * time.Second): // a slow computer needs some seconds for these texts
		t.Fatal("the daemon waits for a reader that does not read")
	}
	pending := func() int {
		d.events.mu.Lock()
		defer d.events.mu.Unlock()
		return len(reader.activity)
	}
	waitFor(t, "a full socket buffer", func() bool {
		n := pending()
		time.Sleep(50 * time.Millisecond)
		return n > 0 && n == pending()
	})
	noErr(t, conn.SetReadDeadline(time.Now().Add(10*time.Second))) // a lost event must not hang the test
	return bufio.NewReader(conn)
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func TestSlowReaderGetsMergedEvents(t *testing.T) {
	ctx := context.Background()
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"notion": remoteServer("https://notion.invalid/mcp")},
		Repos: map[string]manifest.RepoConfig{
			"web-app": {Path: "/tmp/web-app", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}},
		},
	})
	conn := stalledReader(t, d)
	healthy := readEvents(t, d)
	healthy.next("hello")
	for i, act := range []func() error{
		func() error { return client.DisableServer(ctx, "notion") },
		func() error { _, err := client.SetCacheMode(ctx, true); return err },
		func() error { return flip(d, client, "web-app", "notion", false) },
	} {
		noErr(t, act())
		if ev := healthy.next("change"); ev.Revision != uint64(i+2) {
			t.Fatalf("the healthy reader got revision %d, want %d", ev.Revision, i+2)
		}
	}

	resp, err := http.ReadResponse(conn, nil)
	noErr(t, err)
	scan := bufio.NewScanner(resp.Body)
	scan.Buffer(nil, 1<<20)
	var changes []broker.Event
	var seen []int64
	for (len(seen) == 0 || seen[len(seen)-1] != 2999) && scan.Scan() {
		var ev broker.Event
		if data, ok := strings.CutPrefix(scan.Text(), "data: "); !ok {
			continue
		} else if err := json.Unmarshal([]byte(data), &ev); err != nil {
			t.Fatal(err)
		}
		switch ev.Type {
		case "change":
			changes = append(changes, ev)
		case "activity":
			if len(ev.Activity.Error) > 2<<10 {
				t.Fatalf("an upstream text of %d bytes is on the stream", len(ev.Activity.Error))
			}
			seen = append(seen, ev.Activity.LatencyMS)
		}
	}
	if len(changes) != 1 || changes[0].Revision != 4 || !slices.Equal(changes[0].Topics, []string{"cache", "config", "servers"}) {
		t.Fatalf("three changes must merge into one: %+v", changes)
	}
	if len(seen) >= 3000 || len(seen) < maxPendingActivity || !slices.IsSorted(seen) {
		t.Fatalf("got %d of 3000 activities, sorted=%v (%v)", len(seen), slices.IsSorted(seen), scan.Err())
	}
	for i, n := range seen[len(seen)-maxPendingActivity:] {
		if want := int64(3000 - maxPendingActivity + i); n != want {
			t.Fatalf("the newest activities have a gap: %d instead of %d", n, want)
		}
	}
}

// Something that the daemon started can hang, such as a local command.
func TestShutdownKeepsToItsLimit(t *testing.T) {
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{})
	d.bridgeWG.Add(1)
	t.Cleanup(d.bridgeWG.Done)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	ended := make(chan error, 1)
	go func() { ended <- d.Shutdown(ctx) }()
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Error("the daemon does not end")
	}
}

func TestShutdownEndsEventStreams(t *testing.T) {
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{})
	stalledReader(t, d)
	healthy := readEvents(t, d)
	healthy.next("hello")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if err := d.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown with open streams: %v", err)
	}
	select {
	case err := <-healthy.ended:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("the stream broke instead of ending: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the stream is still open after the shutdown")
	}
	if n := len(d.events.readers); n != 0 {
		t.Fatalf("%d readers are left", n)
	}
}

func TestEventStreamPings(t *testing.T) {
	dir := t.TempDir()
	d, err := New(Options{StateDir: dir, ManifestPath: filepath.Join(dir, "manifest.json")})
	noErr(t, err)
	d.events.ping = 10 * time.Millisecond
	srv := httptest.NewServer(d.routes(true))
	defer srv.Close()
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(srv.URL + "/api/v1/events")
	noErr(t, err)
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	scan := bufio.NewScanner(resp.Body)
	for scan.Scan() {
		if scan.Text() == ": ping" {
			return
		}
	}
	t.Fatalf("no ping: %v", scan.Err())
}

// Each pause adds one paused server and one revision. So a reader that has revision r must
// find at least r-1 paused servers, whatever else runs at the same time.
func TestEventStreamUnderLoad(t *testing.T) {
	const servers, writers, readers = 48, 4, 4
	m := &manifest.Manifest{Servers: map[string]manifest.ServerConfig{}, Repos: map[string]manifest.RepoConfig{
		"web-app": {Path: "/tmp/web-app", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{}},
	}}
	for i := range servers {
		name := fmt.Sprintf("server-%d", i)
		m.Servers[name] = remoteServer("https://" + name + ".invalid/mcp")
		m.Repos["web-app"].Servers[name] = manifest.ServerToggle{Enabled: true}
	}
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: 5 * time.Millisecond}, m)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var reading, writing sync.WaitGroup
	failed := make(chan string, readers+writers+1)
	fail := func(format string, args ...any) {
		select {
		case failed <- fmt.Sprintf(format, args...):
		default:
		}
		cancel()
	}
	for range readers {
		log := readEvents(t, d)
		log.next("hello")
		reading.Add(1)
		go func() {
			defer reading.Done()
			for last := uint64(1); last < 1+servers; {
				select {
				case <-ctx.Done():
					fail("a reader stopped at revision %d", last)
					return
				case ev := <-log.events:
					if ev.Type != "change" {
						continue
					}
					if ev.Revision <= last {
						fail("revision %d came after %d", ev.Revision, last)
						return
					}
					last = ev.Revision
					list, err := client.ListServers(ctx)
					if err != nil {
						fail("list servers: %v", err)
						return
					}
					paused := 0
					for _, s := range list {
						if !s.Enabled {
							paused++
						}
					}
					if uint64(paused) < last-1 {
						fail("revision %d shows only %d paused servers", last, paused)
						return
					}
				}
			}
		}()
	}
	for w := range writers {
		writing.Add(1)
		go func() {
			defer writing.Done()
			for i := w; i < servers; i += writers {
				if err := client.DisableServer(ctx, fmt.Sprintf("server-%d", i)); err != nil {
					fail("pause: %v", err)
				}
				d.recordActivity(ActivityEvent{Server: "server-0", Method: "tools/list"})
			}
		}()
	}
	// A reload without a change must stay silent, also between two real changes.
	writing.Add(1)
	go func() {
		defer writing.Done()
		for range 20 {
			if err := client.Reload(ctx); err != nil {
				fail("reload: %v", err)
			}
		}
	}()
	writing.Wait()
	reading.Wait()
	select {
	case msg := <-failed:
		t.Fatal(msg)
	default:
	}
	if got := revision(t, client); got != 1+servers {
		t.Fatalf("%d changes gave revision %d", servers, got)
	}
}

func TestReloadReportsCodexTrustAndItsUndo(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	dir := filepath.Join(home, "web-app")
	noErr(t, os.Mkdir(dir, 0o700))
	dir, err := filepath.EvalSymlinks(dir)
	noErr(t, err)
	config := filepath.Join(home, "config.toml")
	noErr(t, os.WriteFile(config, nil, 0o600))
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{
		Repos: map[string]manifest.RepoConfig{"web-app": {Path: dir, Vendors: []string{"codex"}}},
	})
	d.refreshFolders()
	log := readEvents(t, d)
	log.next("hello")
	trusted := fmt.Sprintf("[projects.%q]\ntrust_level = \"trusted\"\n", dir)
	for _, tc := range []struct{ text, topics string }{{trusted, "config"}, {trusted + "# a comment\n", ""}, {"", "config"}} {
		noErr(t, os.WriteFile(config, []byte(tc.text), 0o600))
		noErr(t, client.Reload(context.Background()))
		if got := log.catchUp(client); got != tc.topics {
			t.Errorf("topics %q, want %q", got, tc.topics)
		}
	}
}
