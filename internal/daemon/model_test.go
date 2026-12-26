package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/cache"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/status"
)

// This file compares the event stream with the real `mcpscope status --json`: a client that
// reads the status after each change event always ends with the true state.

var (
	modelTime = flag.Duration("model", 3*time.Second, "how long TestClientEndsWithTheTrueState runs")
	modelSeed = flag.Uint64("model.seed", 0, "repeat one run of TestClientEndsWithTheTrueState")
)

// shownStatus returns what a client shows after it read the status. The revision and the
// counters of the cache are missing, because they may move without an event.
func shownStatus(d *Daemon) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := status.Collect(ctx, d.opts.ManifestPath)
	if err != nil {
		return "error: " + err.Error()
	}
	s.Revision = 0
	if s.Cache != nil {
		s.Cache = &cache.Stats{Tier2Enabled: s.Cache.Tier2Enabled, MaxEntries: s.Cache.MaxEntries}
	}
	text, _ := json.MarshalIndent(s, "", " ")
	return string(text)
}

// difference names the lines that only one of two texts has.
func difference(client, truth string) string {
	var out []string
	add := func(sign, a, b string) {
		for _, line := range strings.Split(a, "\n") {
			if !strings.Contains(b, line) && len(out) < 12 {
				out = append(out, sign+strings.TrimSpace(line))
			}
		}
	}
	add("the client shows ", client, truth)
	add("it should show   ", truth, client)
	return strings.Join(out, "\n")
}

// writeManifest replaces the file at once, as Save does, but it does not wait for the disk.
func writeManifest(path string, m *manifest.Manifest) error {
	if err := m.Validate(); err != nil {
		return err
	}
	text, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return errors.Join(os.WriteFile(path+".new", text, 0o600), os.Rename(path+".new", path))
}

func modelManifest(upstream, dir string) *manifest.Manifest {
	on := manifest.ServerToggle{Enabled: true}
	agents := []string{"claude", "codex"}
	return &manifest.Manifest{
		SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{
			"notion":         remoteServer(upstream),
			"sentry":         {Transport: "http", URL: upstream, AuthTier: "vaulted_header", Headers: map[string]string{"X-Api-Key": sentryRef, "X-Region": "eu"}},
			"github":         {Transport: "http", URL: "https://github.invalid/mcp", AuthTier: "vendor_managed"},
			"postgres-local": localServer,
			"playwright":     {Transport: "stdio", Command: "playwright-mcp", Env: map[string]string{"BROWSER": "firefox"}},
		},
		// The daemon writes no files here, so the test decides alone what happens in the folders.
		Repos: map[string]manifest.RepoConfig{
			"web-app":    {Path: filepath.Join(dir, "web-app"), Vendors: agents, Worktrees: "none", Servers: map[string]manifest.ServerToggle{"notion": on, "sentry": on, "playwright": on}},
			"api-server": {Path: filepath.Join(dir, "api-server"), Vendors: agents, Worktrees: "none", Servers: map[string]manifest.ServerToggle{"notion": on, "postgres-local": on, "github": on}},
			"docs-site":  {Path: filepath.Join(dir, "docs-site"), Vendors: []string{}, Servers: map[string]manifest.ServerToggle{}},
		},
	}
}

// A manifestEdit changes one field. The name has the form of "RepoConfig.Path".
type manifestEdit struct {
	field  string
	change func(*manifest.Manifest)
}

func manifestEdits() []manifestEdit {
	server := func(name string, change func(*manifest.ServerConfig)) func(*manifest.Manifest) {
		return func(m *manifest.Manifest) {
			srv := m.Servers[name]
			change(&srv)
			m.Servers[name] = srv
		}
	}
	repo := func(change func(*manifest.RepoConfig)) func(*manifest.Manifest) {
		return func(m *manifest.Manifest) {
			r := m.Repos["web-app"]
			change(&r)
			m.Repos["web-app"] = r
		}
	}
	toggle := func(change func(*manifest.ServerToggle)) func(*manifest.Manifest) {
		return repo(func(r *manifest.RepoConfig) {
			t := r.Servers["notion"]
			change(&t)
			r.Servers["notion"] = t
		})
	}
	yes, no := true, false
	return []manifestEdit{
		{"BrokerConfig.BaseURL", func(m *manifest.Manifest) { m.Broker.BaseURL = "http://127.0.0.1:18787" }},
		{"BrokerConfig.SocketPath", func(m *manifest.Manifest) { m.Broker.SocketPath = "$HOME/other.sock" }},
		{"BrokerConfig.APIKeyEnv", func(m *manifest.Manifest) { m.Broker.APIKeyEnv = "MCPSCOPE_TEST_KEY" }},
		{"BrokerConfig.LocalTokenFile", func(m *manifest.Manifest) { m.Broker.LocalTokenFile = "$HOME/agents" }},
		{"BrokerConfig.AllowLegacyGlobalRoute", func(m *manifest.Manifest) { m.Broker.AllowLegacyGlobalRoute = true }},
		{"CacheConfig.Tier1TTLSec", func(m *manifest.Manifest) { m.Cache.Tier1TTLSec = 100 }},
		{"CacheConfig.Tier2ReadOnly", func(m *manifest.Manifest) { m.Cache.Tier2ReadOnly = true }},
		{"CacheConfig.Tier2TTLSec", func(m *manifest.Manifest) { m.Cache.Tier2TTLSec = 100 }},
		{"CacheConfig.MaxEntries", func(m *manifest.Manifest) { m.Cache.MaxEntries = 100 }},
		{"ServerConfig.DefaultEnabled", server("notion", func(s *manifest.ServerConfig) { s.DefaultEnabled = true })},
		{"ServerConfig.DefaultEnabled", server("github", func(s *manifest.ServerConfig) { s.DefaultEnabled = true })}, // agent-managed
		{"ServerConfig.BeforeKey", server("sentry", func(s *manifest.ServerConfig) { s.BeforeKey = &manifest.AuthSettings{AuthTier: "broker"} })},
		{"ServerConfig.StdioMode", server("playwright", func(s *manifest.ServerConfig) { s.StdioMode = "direct" })},
		{"ServerConfig.StdioMode", server("playwright", func(s *manifest.ServerConfig) { s.StdioMode = "shim" })}, // the default
		{"ServerConfig.AllowDaemonStdio", server("playwright", func(s *manifest.ServerConfig) { s.AllowDaemonStdio = true })},
		{"ServerConfig.Transport", server("playwright", func(s *manifest.ServerConfig) { *s = remoteServer("https://playwright.invalid/mcp") })},
		{"ServerConfig.URL", server("github", func(s *manifest.ServerConfig) { s.URL = "https://github.invalid/v2" })},
		{"ServerConfig.URL", server("notion", func(s *manifest.ServerConfig) { s.URL += "/v2" })},
		{"ServerConfig.BrokerID", server("notion", func(s *manifest.ServerConfig) { s.BrokerID = "notion-work" })},
		{"ServerConfig.BrokerID", server("notion", func(s *manifest.ServerConfig) { s.BrokerID = "notion" })}, // the default
		{"ServerConfig.AuthTier", server("github", func(s *manifest.ServerConfig) { s.AuthTier = "byo" })},
		{"ServerConfig.AuthTier", server("notion", func(s *manifest.ServerConfig) { s.AuthTier = "broker" })}, // the default
		{"ServerConfig.Account", server("notion", func(s *manifest.ServerConfig) { s.Account = "work" })},
		{"ServerConfig.OAuth", server("notion", func(s *manifest.ServerConfig) { s.OAuth = &manifest.OAuthConfig{ClientID: "client"} })},
		{"ServerConfig.CacheMode", server("notion", func(s *manifest.ServerConfig) { s.CacheMode = "off" })},
		{"ServerConfig.Command", server("playwright", func(s *manifest.ServerConfig) { s.Command = "playwright" })},
		{"ServerConfig.Args", server("playwright", func(s *manifest.ServerConfig) { s.Args = []string{"--headless"} })},
		{"ServerConfig.Headers", server("sentry", func(s *manifest.ServerConfig) {
			s.Headers = map[string]string{"X-Api-Key": sentryRef, "X-Region": "us"}
		})},
		{"ServerConfig.Env", server("playwright", func(s *manifest.ServerConfig) { s.Env = map[string]string{"BROWSER": "webkit"} })},
		{"ServerConfig.StartupTimeout", server("playwright", func(s *manifest.ServerConfig) { s.StartupTimeout = 60 })},
		{"ServerConfig.AccessContract", server("notion", func(s *manifest.ServerConfig) { s.AccessContract = "read_only" })},
		{"ServerConfig.Vendors", server("notion", func(s *manifest.ServerConfig) { s.Vendors = []string{"claude", "codex", "agy"} })},
		{"ServerConfig.Notes", server("notion", func(s *manifest.ServerConfig) { s.Notes = "the wiki" })},
		{"RepoConfig.Gateway", repo(func(r *manifest.RepoConfig) { r.Gateway = &no })},
		{"RepoConfig.Gateway", repo(func(r *manifest.RepoConfig) { r.Gateway = &yes })}, // the default
		{"RepoConfig.Path", repo(func(r *manifest.RepoConfig) { r.Path += "-2" })},
		{"RepoConfig.ClaudeLocalFallback", repo(func(r *manifest.RepoConfig) { r.ClaudeLocalFallback = true })},
		{"RepoConfig.Worktrees", func(m *manifest.Manifest) { // a repository into which the daemon writes nothing
			r := m.Repos["docs-site"]
			r.Worktrees = "none"
			m.Repos["docs-site"] = r
		}},
		{"RepoConfig.Vendors", repo(func(r *manifest.RepoConfig) { r.Vendors = []string{"claude"} })},
		{"RepoConfig.Servers", repo(func(r *manifest.RepoConfig) { delete(r.Servers, "playwright") })},
		{"ServerToggle.Exposure", toggle(func(t *manifest.ServerToggle) { t.Exposure = "gateway" })},
		{"ServerToggle.Exposure", toggle(func(t *manifest.ServerToggle) { t.Exposure = "native" })}, // the default
		{"ServerToggle.Enabled", toggle(func(t *manifest.ServerToggle) { t.Enabled = false })},
		{"ServerToggle.Inherited", toggle(func(t *manifest.ServerToggle) { t.Inherited = true })},
	}
}

// An edit that status shows needs an event, or an old state stays on the screen. An edit that
// status does not show needs none.
func TestEveryManifestFieldAgreesWithTheStatus(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	base := func() *manifest.Manifest { return modelManifest("https://notion.invalid/mcp", dir) }
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, base())
	use := func(m *manifest.Manifest) (shown string, revision uint64) {
		t.Helper()
		noErr(t, errors.Join(writeManifest(d.opts.ManifestPath, m), client.Reload(context.Background())))
		return shownStatus(d), d.events.current()
	}
	covered := map[string]bool{}
	for _, edit := range manifestEdits() {
		covered[edit.field] = true
		before, last := use(base())
		m := base()
		edit.change(m)
		after, now := use(m)
		if shows, event := before != after, now != last; shows != event {
			t.Errorf("%s: status shows the edit: %v, and an event came: %v", edit.field, shows, event)
		}
	}
	for _, section := range []reflect.Type{
		reflect.TypeFor[manifest.BrokerConfig](), reflect.TypeFor[manifest.CacheConfig](), reflect.TypeFor[manifest.ServerConfig](),
		reflect.TypeFor[manifest.RepoConfig](), reflect.TypeFor[manifest.ServerToggle](),
	} {
		for i := range section.NumField() {
			if field := section.Name() + "." + section.Field(i).Name; !covered[field] {
				t.Errorf("%s is new in the manifest. Add an edit of it to manifestEdits, and see shownConfig", field)
			}
		}
	}
}

// statusClient does what the app does: it reads the status again after each change event.
type statusClient struct {
	mu    sync.Mutex
	shown string
	seen  uint64 // it shows the state of this revision, or a newer one
}

func (c *statusClient) read(d *Daemon, revision uint64) {
	shown := shownStatus(d)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.shown, c.seen = shown, revision
}

func startClient(t *testing.T, d *Daemon) *statusClient {
	t.Helper()
	log, stop, stopped := readEvents(t, d), make(chan struct{}), make(chan struct{})
	c := &statusClient{}
	c.read(d, log.next("hello").Revision)
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			case ev := <-log.events:
				if ev.Type == "change" {
					c.read(d, ev.Revision)
				}
			}
		}
	}()
	t.Cleanup(func() { close(stop); <-stopped })
	return c
}

// waitFor returns what the client shows after it heard of a revision.
func (c *statusClient) waitFor(t *testing.T, revision uint64) string {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(200 * time.Microsecond) {
		c.mu.Lock()
		shown, seen := c.shown, c.seen
		c.mu.Unlock()
		if seen >= revision {
			return shown
		}
		if time.Now().After(deadline) {
			t.Fatalf("the client is at revision %d and never hears of %d", seen, revision)
		}
	}
}

// Many things happen at the same time and in a random order: requests, switches, sign-ins,
// edits by hand, damaged files, branches and folders that come and go. Whenever nothing more
// happens, the client must show the true state. Run it for longer with
//
//	go test ./internal/daemon -run TrueState -model=10m
func TestClientEndsWithTheTrueState(t *testing.T) {
	seed := *modelSeed
	if seed == 0 {
		seed = rand.Uint64()
	}
	t.Logf("repeat this run with -model.seed=%d", seed)
	rng := rand.New(rand.NewPCG(seed, seed))
	dir, err := filepath.EvalSymlinks(t.TempDir())
	noErr(t, err)
	t.Setenv("HOME", dir)
	folder := func(name string) string { return filepath.Join(dir, name) }
	initTestRepo(t, folder("web-app"))
	runGitCmd(t, folder("web-app"), "worktree", "add", "-b", "docs", folder("docs-site")) // one Git repository, two entries
	noErr(t, os.Mkdir(folder("api-server"), 0o755))
	up := startUpstream(t)
	up.tools.Store(2)

	base := func() *manifest.Manifest { return modelManifest(up.url, dir) }
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: 5 * time.Millisecond, StdioIdleTimeout: 50 * time.Millisecond}, base())
	otherProcess, err := oauth.NewStore(d.opts.StateDir)
	noErr(t, err)
	app := startClient(t, d)

	ctx, path := context.Background(), d.opts.ManifestPath
	pick := func(list ...string) string { return list[rng.IntN(len(list))] }
	n := 0
	unique := func(name string) string { n++; return fmt.Sprintf("%s-%d", name, n) }
	// A state that comes and goes between two looks of the daemon leaves no trace, but a client
	// can read it in that moment. So the daemon looks once before each step that it cannot see.
	outside := func(act func() error) error { d.refresh(); return act() }
	edits := manifestEdits()
	var calls sync.WaitGroup
	call := func(route, body string) {
		calls.Add(1)
		go func() { // The answer does not matter here.
			defer calls.Done()
			_, _ = send(d, route, "", "tools/call", body)
		}()
	}
	token := func(server string, life time.Duration) error {
		return otherProcess.Put(oauth.TokenRecord{ServerID: server, UpstreamURL: up.url, AccessToken: "token", ExpiresAt: time.Now().Add(life)})
	}
	setHead := func(file, text string) error { // as Git does it
		return errors.Join(os.WriteFile(file+".lock", []byte(text+"\n"), 0o644), os.Rename(file+".lock", file))
	}
	heads := []string{folder("web-app/.git/HEAD"), folder("web-app/.git/worktrees/docs-site/HEAD")}
	var extra []string // more worktrees of web-app

	steps := []struct {
		name string
		do   func() error
	}{
		{"pause", func() error { return client.DisableServer(ctx, pick("notion", "sentry", "postgres-local")) }},
		{"resume", func() error { return client.EnableServer(ctx, pick("notion", "sentry", "postgres-local")) }},
		{"switch", func() error { return flip(d, client, pick("web-app", "api-server"), "notion", rng.IntN(2) == 0) }},
		{"late switch", func() error {
			return client.SetRepoServerState(ctx, "web-app", "notion", rng.IntN(2) == 0, pick("", "native", "gateway"))
		}},
		{"cache mode", func() error { _, err := client.SetCacheMode(ctx, rng.IntN(2) == 0); return err }},
		{"clear cache", func() error { _, err := client.ClearCache(ctx, ""); return err }},
		{"reload", func() error { return client.Reload(ctx) }},
		{"request", func() error {
			call("/mcp/r/"+pick("web-app", "api-server")+"/s/notion", `{"name":"tool-0"}`)
			return nil
		}},
		{"refused request", func() error { call("/mcp/r/web-app/s/notion", `{"name":"refuse"}`); return nil }},
		{"request with a key", func() error { call("/mcp/r/web-app/s/sentry", `{"name":"tool-0"}`); return nil }},
		{"request to a local server", func() error {
			call("/mcp/r/api-server/s/postgres-local", fmt.Sprintf(`{"name":%q}`, pick("query", "refuse", "migrate")))
			return nil
		}},
		{"remote server fails or works", func() error { up.down.Store(!up.down.Load()); return nil }},
		{"remote server needs a sign-in or none", func() error { up.open.Store(!up.open.Load()); return nil }},
		{"remote server has other tools", func() error {
			up.tools.Store(int32(rng.IntN(4)))
			d.upstreamChanged("notion")
			return nil
		}},
		{"sign in", func() error {
			err := d.oauth.Store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: up.url, AccessToken: "token", ExpiresAt: time.Now().Add(time.Hour)})
			d.oauth.OnAuthReady("notion")
			return err
		}},
		{"sign out", func() error { return client.LogoutServer(ctx, pick("notion", "sentry")) }},
		{"sign in from another process", func() error { return outside(func() error { return token("notion", time.Hour) }) }},
		{"sign in for a moment", func() error { return outside(func() error { return token("notion", 10*time.Millisecond) }) }},
		{"sign out from another process", func() error { return outside(func() error { return otherProcess.Delete("notion", up.url) }) }},
		{"key from another process", func() error {
			return outside(func() error { return otherProcess.PutHeader(sentryRef, up.url, unique("value")) })
		}},
		{"edit", func() error {
			return outside(func() error {
				m, err := manifest.Load(path)
				if err != nil || m.Repos["web-app"].Servers == nil || rng.IntN(6) == 0 {
					m = base() // Most edits are of web-app, and a removed manifest has none.
				}
				edits[rng.IntN(len(edits))].change(m)
				return writeManifest(path, m)
			})
		}},
		{"new or removed repository", func() error {
			return outside(func() error {
				m, err := manifest.Load(path)
				if err != nil {
					return err
				}
				if _, ok := m.Repos["mobile-app"]; ok {
					delete(m.Repos, "mobile-app")
				} else {
					m.Repos["mobile-app"] = manifest.RepoConfig{Path: folder("mobile-app"), Vendors: []string{}}
				}
				return writeManifest(path, m)
			})
		}},
		{"damaged manifest", func() error {
			return outside(func() error { return os.WriteFile(path, []byte(pick("", "{", `{"schema_version":7}`)), 0o600) })
		}},
		{"missing manifest", func() error { return outside(func() error { return os.Remove(path) }) }},
		{"other branch", func() error {
			return outside(func() error { return setHead(pick(heads...), "ref: refs/heads/"+unique("branch")) })
		}},
		{"no branch", func() error {
			return outside(func() error { return setHead(pick(heads...), strings.Repeat("a", 40)) })
		}},
		{"new worktree", func() error {
			return outside(func() error {
				extra = append(extra, folder(unique("extra")))
				addWorktree(t, folder("web-app"), extra[len(extra)-1])
				return nil
			})
		}},
		{"deleted worktree", func() error {
			return outside(func() error {
				if len(extra) == 0 {
					return errors.New("there is none")
				}
				gone := extra[0]
				extra = extra[1:]
				if rng.IntN(2) == 0 {
					return os.Remove(gone)
				}
				return os.RemoveAll(filepath.Join(folder("web-app/.git/worktrees"), filepath.Base(gone)))
			})
		}},
		{"folder comes", func() error { return outside(func() error { return os.Mkdir(folder("mobile-app"), 0o755) }) }},
		{"folder goes", func() error { return outside(func() error { return os.Remove(folder("mobile-app")) }) }},
	}

	check := func(story string) {
		t.Helper()
		calls.Wait()
		for deadline := time.Now().Add(20 * time.Second); ; {
			d.refresh() // what the next tick does
			revision := d.events.current()
			shown, truth := app.waitFor(t, revision), shownStatus(d)
			if shown == truth {
				return
			}
			d.refresh() // A sign-in can end while the status is read. Then the next tick tells it.
			if d.events.current() == revision {
				t.Fatalf("seed %d: no event tells what changed after revision %d. This happened:\n%s\n%s", seed, revision, story, difference(shown, truth))
			}
			if time.Now().After(deadline) {
				t.Fatalf("seed %d: the state never settles. This happened:\n%s", seed, story)
			}
		}
	}
	rounds, done := 0, map[string]int{}
	for end := time.Now().Add(*modelTime); time.Now().Before(end); rounds++ {
		var story []string
		// Without a good manifest there is not much to see, so that does not last for long.
		if m, err := manifest.Load(path); (err != nil || len(m.Repos) == 0) && rng.IntN(2) == 0 {
			noErr(t, writeManifest(path, base()))
			story = append(story, "good manifest")
		}
		for range 1 + rng.IntN(5) {
			step := steps[rng.IntN(len(steps))]
			line := step.name
			if err := step.do(); err != nil { // Much of it is refused, as in real life.
				line += " (" + err.Error() + ")"
			} else {
				done[step.name]++
			}
			story = append(story, line)
			if rng.IntN(3) == 0 {
				time.Sleep(time.Duration(rng.IntN(3)) * time.Millisecond)
			}
		}
		check(strings.Join(story, "\n"))
	}
	t.Logf("%d rounds, %d changes, steps that worked: %v", rounds, d.events.current(), done)
}
