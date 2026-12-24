package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/cache"
	"github.com/brandonwie/mcpscope/internal/manifest"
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
