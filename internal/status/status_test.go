package status

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/daemon"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/migrate"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/version"
)

// fixture writes a manifest into an isolated home. The home is in /tmp because the path of
// a Unix socket has at most 104 characters.
func fixture(t *testing.T, m *manifest.Manifest) (home, path string) {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "mcps-status-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", home)
	t.Setenv("MCPSCOPE_HOME", home)
	t.Setenv("MCPSCOPE_STATE_DIR", home)
	for _, name := range []string{"XDG_CONFIG_HOME", "CODEX_HOME", "T3CODE_HOME"} {
		t.Setenv(name, "")
	}
	withoutSystemd(t)
	m.SchemaVersion = manifest.SchemaVersion
	m.Broker = manifest.BrokerConfig{BaseURL: "http://127.0.0.1:0", SocketPath: manifest.DefaultBroker().SocketPath}
	path = filepath.Join(home, "manifest.json")
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	return home, path
}

// stub plays the daemon on the socket of an isolated home, and counts its open connections.
func stub(t *testing.T, home string, routes map[string]http.HandlerFunc) *atomic.Int32 {
	t.Helper()
	if err := os.MkdirAll(manifest.RunDir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", manifest.SocketPath(home))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	for route, handle := range routes {
		mux.HandleFunc(route, handle)
	}
	var open atomic.Int32
	srv := &http.Server{Handler: mux, ConnState: func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			open.Add(1)
		case http.StateClosed:
			open.Add(-1)
		}
	}}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return &open
}

func reply(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) }
}

func startDaemon(t *testing.T, home, path string) *daemon.Daemon {
	t.Helper()
	d, err := daemon.New(daemon.Options{ManifestPath: path, StateDir: home, ListenAddr: "127.0.0.1:0", WorktreeWatchInterval: -1})
	if err == nil {
		err = d.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Shutdown(context.Background()) })
	return d
}

func collect(t *testing.T, path string) *Snapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Collect(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *Snapshot) server(name string) Server {
	i := slices.IndexFunc(s.Catalog, func(row Server) bool { return row.Name == name })
	return s.Catalog[i]
}

func codes(items []Attention) string {
	var out []string
	for _, a := range items {
		out = append(out, a.Code+" "+a.Server+a.Repo)
	}
	return strings.Join(out, ", ")
}

const health = `{"status":"ok","version":"0.3.2","commit":"abc","instance_id":"mcpscope-1","revision":7}`

var upToDate = fmt.Sprintf(`{"status":"ok","version":%q}`, version.Version)

func TestSnapshotJSON(t *testing.T) {
	home, path := fixture(t, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{
			"linear":         {Transport: "http", URL: "https://mcp.example.com/linear?token=FAKE&team=web", AuthTier: "broker", BrokerID: "linear-eu"},
			"notion":         {Transport: "http", URL: "https://mcp.example.com/notion", AuthTier: "vendor_managed"},
			"postgres-local": {Transport: "stdio", Command: "docker", Args: []string{"run", "-e", "PGPASSWORD=hunter2hunter2", "postgres-mcp", "--password", "hunter2hunter2"}, Env: map[string]string{"PGUSER": "app", "PGPASSWORD": "${PGPASSWORD}"}},
		},
		Repos: map[string]manifest.RepoConfig{
			"web-app":    {Path: "$HOME/web-app", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"linear": {Enabled: true}, "postgres-local": {}}},
			"api-server": {Path: "$HOME/api-server", Servers: map[string]manifest.ServerToggle{"linear": {Enabled: true}}},
		},
	})
	if err := os.Mkdir(filepath.Join(home, "web-app"), 0o755); err != nil {
		t.Fatal(err)
	}
	stub(t, home, map[string]http.HandlerFunc{
		"/healthz": reply(health),
		"/api/v1/servers": reply(`{"success":true,"data":{"servers":[{"id":"linear-eu","name":"linear-eu","enabled":true,"connected":true,
			"oauth_status":"authenticated","tool_count":23,"last_error":"Post \"https://mcp.example.com/linear?token=FAKE\": \u001b[2Jno answer","token_expires_at":"2030-01-02T03:04:05Z"}]}}`),
		"/api/v1/cache/stats": reply(`{"success":true,"data":{"hits":5}}`),
	})
	s := collect(t, path)

	if !s.BrokerReachable || s.DaemonVersion != "0.3.2" || s.DaemonCommit != "abc" || !s.DaemonOutdated || s.InstanceID != "mcpscope-1" ||
		s.Revision != 7 || s.SocketPath != manifest.SocketPath(home) || s.Cache == nil || s.Cache.Hits != 5 {
		t.Errorf("daemon fields: %+v", s)
	}
	linear := s.server("linear")
	// The agents of api-server, a read-only repository, do not get it from here.
	if !linear.Connected || linear.TokenExpiresAt == nil || linear.ToolCount != 23 || !slices.Equal(linear.UsedBy, []string{"web-app"}) {
		t.Errorf("catalog row: %+v", linear)
	}
	if linear.LastError != "no answer" || linear.URL != "https://mcp.example.com/linear?token=[REDACTED]&team=[REDACTED]" {
		t.Errorf("a row shows a key or can control a terminal: %q %q", linear.LastError, linear.URL)
	}
	if postgres := s.server("postgres-local"); !slices.Equal(postgres.Args, []string{"run", "-e", "PGPASSWORD=[REDACTED]", "postgres-mcp", "--password", "[REDACTED]"}) ||
		!slices.Equal(postgres.EnvNames, []string{"PGPASSWORD", "PGUSER"}) {
		t.Errorf("a local command: %q %q", postgres.Args, postgres.EnvNames)
	}
	if web := s.Repos[1]; !web.PathExists || web.AbsPath != filepath.Join(home, "web-app") || s.Repos[0].PathExists {
		t.Errorf("repo rows: %+v", s.Repos)
	}

	// Installed apps decode this document. A renamed, missing or null field breaks them.
	raw, err := json.Marshal(s)
	if err != nil || strings.Contains(string(raw), "null") || strings.Contains(string(raw), "FAKE") || strings.Contains(string(raw), "hunter2") {
		t.Errorf("a list or the cache is null, or a key is there (%v): %s", err, raw)
	}
	var doc struct {
		Catalog []map[string]any
		Repos   []struct{ Servers []map[string]any }
	}
	var top struct{ Repos []map[string]any }
	all := map[string]any{}
	for _, into := range []any{&doc, &top, &all} {
		if err := json.Unmarshal(raw, into); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		row  string
		got  map[string]any
		want string
	}{
		{"document", all, "attention broker_reachable broker_transport broker_url cache catalog cli_version daemon_commit daemon_outdated daemon_version has_legacy_home home_dir instance_id manifest_path repos revision socket_path version"},
		{"remote server", doc.Catalog[0], "account_status auth_tier broker_alive broker_id connected env_names global global_agents key_headers killed last_error name oauth_status project_on readonly_tool_count token_expires_at tool_count transport url used_by"},
		{"server without the daemon", doc.Catalog[1], "auth_tier broker_alive connected env_names global global_agents global_problem key_headers killed name project_on readonly_tool_count tool_count transport url used_by"},
		{"local server", doc.Catalog[2], "allow_daemon_stdio args auth_tier broker_alive broker_id command connected env_names global global_agents key_headers killed name project_on readonly_tool_count stdio_mode tool_count transport used_by"},
		{"repo", top.Repos[1], "abs_path gateway_enabled path path_exists servers slug track_only vendors worktrees"},
		{"remote server of a repo", doc.Repos[1].Servers[0], "auth_tier broker_alive broker_id enabled exposure killed name oauth_status transport"},
		{"local server of a repo", doc.Repos[1].Servers[1], "allow_daemon_stdio args auth_tier broker_alive broker_id command enabled exposure killed name stdio_mode transport"},
	} {
		if got := strings.Join(slices.Sorted(maps.Keys(tc.got)), " "); got != tc.want {
			t.Errorf("%s has the fields\n  %s\nwant\n  %s", tc.row, got, tc.want)
		}
	}
}

// A client that got the event of revision 7 reads the status and expects that change in it.
func TestSnapshotIsAsNewAsItsRevision(t *testing.T) {
	m := &manifest.Manifest{Repos: map[string]manifest.RepoConfig{}}
	home, path := fixture(t, m)
	stub(t, home, map[string]http.HandlerFunc{
		"/healthz": func(w http.ResponseWriter, r *http.Request) {
			m.Repos["web-app"] = manifest.RepoConfig{Path: "$HOME/web-app"}
			if err := manifest.Save(path, m); err != nil {
				t.Error(err)
			}
			reply(health)(w, r)
		},
		"/api/v1/servers": reply(`{"success":true,"data":{"servers":[]}}`),
	})
	if s := collect(t, path); s.Revision != 7 || len(s.Repos) != 1 {
		t.Errorf("revision %d without the change that made it: %+v", s.Revision, s.Repos)
	}
}

// The service names a server by its ID in every request, and also the ID of a local server can be another word than its
// name. The apps match by the ID, so each row has it, and each row says which agents may use the server.
func TestRowsHaveTheIDOfTheRequests(t *testing.T) {
	local := manifest.ServerConfig{Transport: "stdio", Command: "false", BrokerID: "browser-live", StdioMode: "daemon_managed", AllowDaemonStdio: true, Vendors: []string{"claude"}}
	m := &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"playwright": local, "postgres-local": {Transport: "stdio", Command: "false", StdioMode: "direct"}},
		Repos: map[string]manifest.RepoConfig{"web-app": {
			Path: "$HOME", Vendors: []string{"claude", "codex"}, Servers: map[string]manifest.ServerToggle{"playwright": {Enabled: true}},
		}},
	}
	home, path := fixture(t, m)
	d := startDaemon(t, home, path)
	m.Broker.BaseURL = d.ListenURL()
	token, err := manifest.ReadLocalToken(home, "")
	if err != nil {
		t.Fatal(err)
	}
	broker.ProbeEndpointMCPWithWorktree(context.Background(), m.BrokerRepoEndpointURL("web-app", "playwright", local), token, home)
	client, err := broker.NewClient(m.Broker)
	if err != nil {
		t.Fatal(err)
	}
	requests, err := client.Activity(context.Background())
	requests = slices.DeleteFunc(requests, func(a broker.ActivityEvent) bool { return a.Method != "initialize" })
	if err != nil || len(requests) == 0 {
		t.Fatalf("no request: %v", err)
	}
	s := collect(t, path)
	for about, row := range map[string]ServerInfo{"catalog": s.server("playwright").ServerInfo, "repo": s.Repos[0].Servers[0].ServerInfo} {
		if row.BrokerID != requests[0].Server || !slices.Equal(row.Vendors, []string{"claude"}) {
			t.Errorf("%s: the ID is %q and the agents are %v, but the request went to %q", about, row.BrokerID, row.Vendors, requests[0].Server)
		}
	}
	if other := s.server("postgres-local"); other.BrokerID != "postgres-local" || other.Vendors != nil {
		t.Errorf("a server without an ID of its own, for all agents: %+v", other.ServerInfo)
	}
}

// The manifest is read after the daemon answered, so it can have a server that the answer lacks.
func TestServerThatTheServiceDidNotName(t *testing.T) {
	const none, linear = `{"success":true,"data":{"servers":[]}}`, `{"success":true,"data":{"servers":[{"id":"linear","name":"linear","enabled":true,"connected":true,"oauth_status":"authenticated"}]}}`
	for name, tc := range map[string]struct{ later, want string }{
		"it was added in between":   {linear, ""},
		"the service never read it": {none, "server_error linear"},
	} {
		t.Run(name, func(t *testing.T) {
			m := &manifest.Manifest{Repos: map[string]manifest.RepoConfig{}}
			home, path := fixture(t, m)
			answer := none
			stub(t, home, map[string]http.HandlerFunc{
				"/healthz": reply(upToDate),
				"/api/v1/servers": func(w http.ResponseWriter, r *http.Request) {
					reply(answer)(w, r)
					m.Servers = map[string]manifest.ServerConfig{"linear": {Transport: "http", URL: "https://mcp.example.com/linear"}}
					m.Repos["web-app"] = manifest.RepoConfig{Path: "$HOME", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"linear": {Enabled: true}}}
					if err := manifest.Save(path, m); err != nil {
						t.Error(err)
					}
					answer = tc.later
				},
			})
			if got := codes(collect(t, path).Attention); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// The daemon only says that some value is missing. The advice must name one that is.
func TestHeaderToSave(t *testing.T) {
	const ref = manifest.VaultedHeaderPrefix
	two := map[string]string{"X-Api-Key": ref + "api", "X-App-Key": ref + "app"}
	for name, tc := range map[string]struct {
		headers              map[string]string
		saved, detail, first string
		all                  []string // the ones that a person can save a value for
	}{
		"no value is saved":        {two, "", "save a value for X-Api-Key and X-App-Key.", "X-Api-Key", []string{"X-Api-Key", "X-App-Key"}},
		"one is saved":             {two, ref + "api", "save a value for X-App-Key.", "X-App-Key", []string{"X-Api-Key", "X-App-Key"}},
		"only a variable is unset": {map[string]string{"X-Team-Key": ref + "api", "X-Team": "${FIGMA_TEAM}", "X-Version": "2"}, ref + "api", "save a value for X-Team.", "X-Team", []string{"X-Team", "X-Team-Key"}},
	} {
		t.Run(name, func(t *testing.T) {
			figma := manifest.ServerConfig{Transport: "http", URL: "https://mcp.example.com/figma", AuthTier: "vaulted_header", Headers: tc.headers}
			home, path := fixture(t, &manifest.Manifest{
				Servers: map[string]manifest.ServerConfig{"figma": figma},
				Repos: map[string]manifest.RepoConfig{"web-app": {
					Path: "$HOME", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"figma": {Enabled: true}},
				}},
			})
			if tc.saved != "" {
				store, err := oauth.NewStore(home)
				if err == nil {
					err = store.PutHeader(tc.saved, figma.URL, "good")
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			stub(t, home, map[string]http.HandlerFunc{
				"/healthz":        reply(upToDate),
				"/api/v1/servers": reply(`{"success":true,"data":{"servers":[{"id":"figma","name":"figma","enabled":true,"oauth_status":"header_missing"}]}}`),
			})
			command := "mcpscope vault set-header figma " + tc.first + " --value-stdin"
			s := collect(t, path)
			if got := s.Attention; len(got) != 1 || !strings.HasSuffix(got[0].Detail, tc.detail) || got[0].Command != command {
				t.Errorf("got %+v, want %q and %q", got, tc.detail, command)
			}
			if got := s.server("figma").KeyHeaders; !slices.Equal(got, tc.all) {
				t.Errorf("key_headers %q, want %q", got, tc.all)
			}
		})
	}
}

func TestCollectClosesItsConnections(t *testing.T) {
	home, path := fixture(t, &manifest.Manifest{})
	open := stub(t, home, map[string]http.HandlerFunc{"/healthz": reply(upToDate), "/api/v1/servers": reply(`{"success":true,"data":{"servers":[]}}`)})
	if s := collect(t, path); !s.BrokerReachable {
		t.Fatal("the stub was not asked")
	}
	for deadline := time.Now().Add(5 * time.Second); open.Load() > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d connections are still open", open.Load())
		}
	}
}

// Only the service knows that a folder misses its files, because it writes them.
func TestFilesThatTheServiceCannotWrite(t *testing.T) {
	folder := func() manifest.RepoConfig { return manifest.RepoConfig{Path: t.TempDir(), Vendors: []string{"claude"}} }
	home, path := fixture(t, &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"api-server": folder(), "docs-site": folder(), "web-app": folder()}})
	stub(t, home, map[string]http.HandlerFunc{
		"/healthz": reply(strings.TrimSuffix(upToDate, "}") + `,"unwritten":[
			{"repo":"docs-site","folders":1,"problem":"MCPScope may not change ~/docs-site/.mcp.json: it is a link","repair":"mcpscope adopt ~/docs-site --takeover-foreign"},
			{"repo":"gone","folders":1,"problem":"nobody knows this one"},
			{"repo":"web-app","folders":3,"problem":"MCPScope cannot write all config files in ~/web-app: permission denied"}]}`),
		"/api/v1/servers": reply(`{"success":true,"data":{"servers":[]}}`),
	})
	want := []Attention{{
		Code: "files_not_written", Severity: Warning, Repo: "docs-site", Command: "mcpscope adopt ~/docs-site --takeover-foreign",
		Title:  "MCPScope could not write all config files of docs-site",
		Detail: "MCPScope may not change ~/docs-site/.mcp.json: it is a link. Agents in that folder may miss servers.",
	}, {
		Code: "files_not_written", Severity: Warning, Repo: "web-app", Command: "mcpscope doctor",
		Title:  "MCPScope could not write all config files of web-app",
		Detail: "MCPScope cannot write all config files in ~/web-app: permission denied. Agents in 3 folders may miss servers.",
	}}
	if got := collect(t, path).Attention; !slices.Equal(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

// Only the service hears of an agent with an old key. The files of its repository can have that key too,
// and then it does not help to start the agent again.
func TestAnAgentWithAnOldKey(t *testing.T) {
	folder := func() manifest.RepoConfig {
		dir := t.TempDir()
		gitRepo(t, dir)
		return manifest.RepoConfig{Path: dir, Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}}
	}
	home, path := fixture(t, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"notion": {Transport: "http", URL: "https://notion.invalid/mcp"}},
		Repos:   map[string]manifest.RepoConfig{"api-server": folder(), "web-app": folder()},
	})
	stub(t, home, map[string]http.HandlerFunc{
		"/healthz": reply(strings.TrimSuffix(upToDate, "}") + `,"old_keys":[
			{"repo":"gone","last":"2026-12-25T10:00:00Z"},{"repo":"web-app","last":"2026-12-25T10:00:00Z"}]}`),
		"/api/v1/servers": reply(`{"success":true,"data":{"servers":[{"id":"notion","name":"notion","enabled":true,"authenticated":true,"connected":true}]}}`),
	})
	m, err := manifest.Load(path)
	if err == nil {
		_, err = renderer.Render(m, renderer.Options{})
	}
	if err != nil {
		t.Fatal(err)
	}
	want := Attention{
		Code: "old_local_key", Severity: Warning, Repo: "web-app",
		Title: "An agent in web-app uses an old key", Detail: "It gets no servers. Close and start it again.",
	}
	if got := collect(t, path).Attention; !slices.Equal(got, []Attention{want}) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if err := os.WriteFile(manifest.LocalTokenPath(home), []byte("another-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	want.Detail, want.Command = "It gets no servers. Write its config files again, then close and start it.", "mcpscope render --repo web-app"
	if got := collect(t, path).Attention; !slices.Equal(got, []Attention{want}) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	// Somebody set something for the server in a file from a backup or a stash, and render refuses that.
	dir, err := filepath.EvalSymlinks(m.Repos["web-app"].Path)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, ".mcp.json")
	text, err := os.ReadFile(file)
	if err == nil {
		text = bytes.ReplaceAll(text, []byte("Bearer "), []byte("Bearer older-"))
		err = os.WriteFile(file, bytes.Replace(text, []byte(`"type"`), []byte(`"timeout": 5, "type"`), 1), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	want.Command = "mcpscope adopt " + renderer.Tilde(dir) + " --takeover-foreign"
	if got := collect(t, path).Attention; !slices.Equal(got, []Attention{want}) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

// The status comes often, and an old key can count for a day. Only files with another key are worth a question to Git.
func TestAnOldKeyCostsNoQuestionToGit(t *testing.T) {
	folder := t.TempDir()
	gitRepo(t, folder)
	home, path := fixture(t, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"notion": {Transport: "http", URL: "https://notion.invalid/mcp"}},
		Repos: map[string]manifest.RepoConfig{"web-app": {
			Path: folder, Vendors: []string{"agy", "claude", "codex", "opencode"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}},
		}},
	})
	stub(t, home, map[string]http.HandlerFunc{
		"/healthz":        reply(strings.TrimSuffix(upToDate, "}") + `,"old_keys":[{"repo":"web-app","last":"2026-12-25T10:00:00Z"}]}`),
		"/api/v1/servers": reply(`{"success":true,"data":{"servers":[]}}`),
	})
	m, err := manifest.Load(path)
	if err == nil {
		_, err = renderer.Render(m, renderer.Options{})
	}
	calls, bin := filepath.Join(home, "calls"), t.TempDir()
	if err := errors.Join(err, os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"$@\" >> '"+calls+"'\nexit 1\n"), 0o755)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if got := codes(collect(t, path).Attention); !strings.Contains(got, "old_local_key") {
		t.Errorf("the status says %q", got)
	}
	if asked, _ := os.ReadFile(calls); len(asked) > 0 {
		t.Errorf("every file has the key of now, and the status asked Git:\n%s", asked)
	}
}

// An agent can start the command without HOME. The files still tell their part.
func TestWithoutHome(t *testing.T) {
	_, path := fixture(t, &manifest.Manifest{Repos: map[string]manifest.RepoConfig{"web-app": {Path: "$HOME/web-app"}}})
	t.Setenv("HOME", "")
	s := collect(t, path)
	if got := codes(s.Attention); got != "service_offline " {
		t.Errorf("a repo that cannot be found without HOME is not missing: %q", got)
	}
}

func TestServiceThatDoesNotAnswer(t *testing.T) {
	hang := func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	for name, tc := range map[string]struct {
		routes          map[string]http.HandlerFunc
		locked          bool // this process may not use the socket
		action, command string
	}{
		"not running":           {nil, false, "start_service", "mcpscope service install"},
		"hangs at once":         {map[string]http.HandlerFunc{"/": hang}, false, "restart_service", "mcpscope service install"},
		"hangs after the hello": {map[string]http.HandlerFunc{"/": hang, "/healthz": reply(health)}, false, "restart_service", "mcpscope service install"},
		"runs out of reach":     {map[string]http.HandlerFunc{"/healthz": reply(health)}, true, "", "mcpscope status"},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.locked && os.Getuid() == 0 {
				t.Skip("root may use every socket")
			}
			home, path := fixture(t, &manifest.Manifest{
				Servers: map[string]manifest.ServerConfig{
					"linear": {Transport: "http", URL: "https://mcp.example.com/linear"},
					"sentry": {Transport: "http", URL: "https://mcp.example.com/sentry"},
				},
				Repos: map[string]manifest.RepoConfig{"web-app": {
					Path: "$HOME", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"linear": {Enabled: true}, "sentry": {Enabled: true}},
				}},
			})
			// The advice needs an answer of systemd, also when the service used up all the time.
			on(t, "linux")
			fakeSystemd(t, "0")
			if err := os.Mkdir(filepath.Join(home, "state"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, "state", "kills.json"), []byte(`{"sentry":true}`), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.routes != nil {
				stub(t, home, tc.routes)
			}
			if tc.locked {
				if err := os.Chmod(manifest.SocketPath(home), 0); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			started := time.Now()
			s, err := Collect(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			if took := time.Since(started); took > 3*time.Second {
				t.Errorf("the status took %s", took)
			}
			if s.BrokerReachable || s.Revision != 0 || s.server("linear").OAuthStatus != "daemon_offline" || !s.server("sentry").Killed {
				t.Errorf("not the offline view: %+v", s)
			}
			if got := codes(s.Attention); got != "service_offline , server_paused sentry" || s.Attention[0].Action != tc.action || s.Attention[0].Command != tc.command {
				t.Errorf("attention %q with %+v, want the action %q and the command %q", got, s.Attention[0], tc.action, tc.command)
			}
		})
	}
}

// The rules read the error texts of the daemon, so this test uses the real one.
func TestAttentionWithTheRealDaemon(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch {
		case r.URL.Path == "/no-token":
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
		case r.URL.Path == "/new-token":
			fmt.Fprint(w, `{"access_token":"new"}`)
		case r.URL.Path == "/broken":
			http.Error(w, "down", http.StatusServiceUnavailable)
		case r.Header.Get("Authorization") != "Bearer good" && r.Header.Get("X-Figma-Token") != "good":
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		case req.Method == "initialize":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}}`, req.ID)
		case req.Method == "tools/list" && r.URL.Path == "/locked":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"not in this plan"}}`, req.ID)
		case req.Method == "tools/list" && r.URL.Path == "/toolless":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"Method not found"}}`, req.ID)
		case req.Method == "tools/list":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"search"}]}}`, req.ID)
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	defer upstream.Close()

	const figmaKey = manifest.VaultedHeaderPrefix + "figma"
	m := &manifest.Manifest{Servers: map[string]manifest.ServerConfig{
		"figma": {Transport: "http", URL: upstream.URL + "/figma", AuthTier: "vaulted_header", Headers: map[string]string{"X-Figma-Token": figmaKey}},
	}}
	on := map[string]manifest.ServerToggle{"figma": {Enabled: true}}
	for _, name := range []string{"broken", "expired", "github", "linear", "locked", "refused", "revoked", "sentry", "toolless"} {
		m.Servers[name] = manifest.ServerConfig{Transport: "http", URL: upstream.URL + "/" + name}
		on[name] = manifest.ServerToggle{Enabled: true}
	}
	home, path := fixture(t, m)
	m.Repos = map[string]manifest.RepoConfig{"web-app": {Path: "$HOME", Vendors: []string{"claude"}, Servers: on}}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	store, err := oauth.NewStore(home)
	if err != nil {
		t.Fatal(err)
	}
	for name, token := range map[string]oauth.TokenRecord{
		"broken":   {AccessToken: "good"},
		"github":   {AccessToken: "good"},
		"locked":   {AccessToken: "good"},
		"sentry":   {AccessToken: "good"},
		"toolless": {AccessToken: "good"},
		// The account ended the session, but the vault still holds its tokens.
		"refused": {AccessToken: "old"},
		"expired": {AccessToken: "old", RefreshToken: "old", ClientID: "id", TokenEndpoint: upstream.URL + "/no-token", ExpiresAt: time.Now().Add(-time.Hour)},
		"revoked": {AccessToken: "old", RefreshToken: "old", ClientID: "id", TokenEndpoint: upstream.URL + "/new-token"},
	} {
		token.ServerID, token.UpstreamURL = name, m.Servers[name].URL
		if err := store.Put(token); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.PutHeader(figmaKey, m.Servers["figma"].URL, "revoked"); err != nil {
		t.Fatal(err)
	}
	startDaemon(t, home, path)
	client, err := broker.NewClient(m.Broker)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.DisableServer(context.Background(), "sentry"); err != nil {
		t.Fatal(err)
	}

	// The daemon connects to its servers one by one after the start.
	const want = "server_error broken, sign_in_required expired, server_error figma, sign_in_required linear, server_error locked, " +
		"sign_in_required refused, sign_in_required revoked, server_paused sentry"
	var s *Snapshot
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if s = collect(t, path); codes(s.Attention) == want && s.server("github").ToolCount == 1 && s.server("toolless").LastError != "" {
			break
		}
	}
	if got := codes(s.Attention); got != want {
		t.Fatalf("got  %s\nwant %s\n%+v", got, want, s.Catalog)
	}
	for _, a := range s.Attention {
		if a.Server == "figma" && (a.Action != "set_header" || a.Command != "mcpscope vault set-header figma X-Figma-Token --value-stdin") {
			t.Errorf("a refused key needs a new key: %+v", a)
		}
	}
	if github := s.server("github"); !github.Connected || github.OAuthStatus != "authenticated" || github.ToolCount != 1 {
		t.Errorf("a healthy server: %+v", github)
	}
}

// One request says little about a server that works, but a failure stays until a request works
// again. The command of the item must send one.
func TestLastRequestToTheRealDaemon(t *testing.T) {
	var giveUp context.CancelFunc
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch strings.TrimSpace(req.Method + " " + req.Params.Name) {
		case "initialize":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}}`, req.ID)
		case "tools/list":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"search"}]}}`, req.ID)
		case "tools/call unknown":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"Unknown tool"}}`, req.ID)
		case "tools/call slow":
			giveUp()
			<-r.Context().Done()
		case "tools/call broken":
			http.Error(w, "down", http.StatusBadGateway)
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	defer upstream.Close()

	m := &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"github": {Transport: "http", URL: upstream.URL}},
		Repos: map[string]manifest.RepoConfig{"web-app": {
			Path: "$HOME", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"github": {Enabled: true}},
		}},
	}
	home, path := fixture(t, m)
	store, err := oauth.NewStore(home)
	if err == nil {
		err = store.Put(oauth.TokenRecord{ServerID: "github", UpstreamURL: upstream.URL, AccessToken: "good"})
	}
	if err != nil {
		t.Fatal(err)
	}
	d := startDaemon(t, home, path)
	m.Broker.BaseURL = d.ListenURL() // verify looks up the address there
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	until := func(what string, done func(Server) bool) *Snapshot {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			s := collect(t, path)
			if done(s.server("github")) {
				return s
			}
			if time.Now().After(deadline) {
				t.Fatalf("no %s: %+v", what, s.server("github"))
			}
		}
	}
	until("tools", func(github Server) bool { return github.ToolCount == 1 })

	token, err := manifest.ReadLocalToken(home, "")
	if err != nil {
		t.Fatal(err)
	}
	agent := func(method, params string) {
		t.Helper()
		var ctx context.Context
		ctx, giveUp = context.WithTimeout(context.Background(), 10*time.Second)
		defer giveUp()
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":%s}`, method, params)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.BrokerRepoEndpointURL("web-app", "github", m.Servers["github"]), strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+token)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}
	agent("tools/list", "{}") // from now on the daemon has the answer in its cache
	for _, call := range []struct{ params, lastError, want string }{
		{`{"name":"unknown"}`, "", ""}, // the answer is about the request, so the server works
		{`{"name":"slow"}`, "", ""},    // the agent gave up, so nothing is new
		{`{"name":"broken"}`, "upstream github HTTP 502", "server_error github"},
		{`{"name":"slow"}`, "upstream github HTTP 502", "server_error github"},
	} {
		agent("tools/call", call.params)
		s := until(call.lastError, func(github Server) bool { return github.LastError == call.lastError })
		if got := codes(s.Attention); got != call.want {
			t.Errorf("after %q: got %q, want %q", call.lastError, got, call.want)
		}
	}

	report, err := migrate.Verify(context.Background(), migrate.VerifyOptions{
		StateDir: home, ManifestPath: path, RepoRef: "web-app", Server: "github", HomeDir: home, ClaudeConfigDir: home, CodexHome: home,
	})
	if err != nil || report.LiveProbe == nil || report.LiveProbe.UpstreamToolCount != 1 {
		t.Fatalf("verify: %+v, %v", report, err)
	}
	if s := collect(t, path); len(s.Attention) > 0 {
		t.Errorf("verify reached the server, but the item is still there: %+v", s.Attention)
	}
}

func TestGlobalPartialCoveragePreservesProjectStatus(t *testing.T) {
	m := &manifest.Manifest{SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{"clock": {Transport: "stdio", Command: "fixture-clock", AllowDaemonStdio: true}},
		Global:  manifest.GlobalConfig{Servers: map[string]manifest.GlobalToggle{"clock": {Enabled: true, Agents: []string{"claude"}}}},
		Repos: map[string]manifest.RepoConfig{
			"both": {Path: "$HOME/both", Vendors: []string{"claude", "codex"}, Servers: map[string]manifest.ServerToggle{"clock": {Enabled: false, Exposure: "gateway"}}},
			"one":  {Path: "$HOME/one", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{}},
		},
	}
	fixture(t, m)
	var s Snapshot
	s.addServers(m, nil)
	s.addRepos(m)
	both, one := s.Repos[0].Servers[0], s.Repos[1].Servers[0]
	if both.GlobalBy != "" || both.PartialGlobalBy != "clock" || both.Enabled || both.Exposure != "gateway" || both.SavedEnabled == nil || *both.SavedEnabled || !slices.Equal(both.GlobalAgents, []string{"claude"}) {
		t.Errorf("incorrect partial coverage: %+v", both)
	}
	if one.GlobalBy != "clock" || !one.Enabled || one.SavedEnabled != nil {
		t.Errorf("incorrect full coverage: %+v", one)
	}
}
