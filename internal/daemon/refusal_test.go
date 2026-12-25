package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// post sends one request as an agent and returns the text that it shows to a person: the text of a
// tool result, or the message of an error.
func post(t *testing.T, d *Daemon, path, method, params string) string {
	t.Helper()
	resp, err := postMCP(d.ListenURL()+path, d.ownToken(), strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":%s}`, method, params)))
	noErr(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	noErr(t, err)
	var reply struct {
		Result struct {
			IsError bool
			Content []struct{ Text string }
		}
		Error struct{ Message string }
	}
	noErr(t, json.Unmarshal(raw, &reply))
	if reply.Result.IsError {
		return reply.Result.Content[0].Text
	}
	return reply.Error.Message
}

// Agents show these texts to people, so they name the place that helps, and the activity says that
// nothing is broken.
func TestBlockedRequests(t *testing.T) {
	const url = "https://notion.invalid/mcp"
	gateway := manifest.ServerToggle{Enabled: true, Exposure: "gateway"}
	m := &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{
			"notion": {Transport: "http", URL: url, BrokerID: "notion-id"},
			"linear": remoteServer("https://linear.invalid/mcp"),
			"figma":  remoteServer("https://figma.invalid/mcp"),
			"sentry": keyServer("https://sentry.invalid/mcp"),
			"github": {Transport: "http", URL: "https://github.invalid/mcp", AuthTier: "vaulted_header", Headers: map[string]string{"X-Api-Key": manifest.VaultedHeaderPrefix + "github/key", "X-Team": "${MCPSCOPE_TEST_NO_SUCH_VARIABLE}"}},
			// Each agent signs in to this one itself, so it never goes through the service.
			"playwright": {Transport: "http", URL: "https://playwright.invalid/mcp", AuthTier: "vendor_managed"},
		},
		Repos: map[string]manifest.RepoConfig{
			"web-app": {Path: "/tmp/web-app", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{
				"notion": {Enabled: true}, "linear": {Enabled: false}, "sentry": {Enabled: true}, "github": {Enabled: true}, "figma": gateway, "playwright": {Enabled: true},
			}},
			"docs-site": {Path: "/tmp/docs-site", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{
				"notion": gateway, "linear": {Enabled: false, Exposure: "gateway"}, "sentry": gateway,
			}},
		},
	}
	ctx := context.Background()
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	noErr(t, d.oauth.Store.PutHeader(manifest.VaultedHeaderPrefix+"github/key", "https://github.invalid/mcp", "fake"))
	pause := func() { noErr(t, client.DisableServer(ctx, "notion-id")) }
	resume := func() { noErr(t, client.EnableServer(ctx, "notion-id")) }
	words := func(server, why, repo, header string) failure.Words {
		return failure.Server{Name: server, Header: header}.Blocked(why, repo)
	}
	for _, tc := range []struct {
		name          string
		before, after func()
		repo, server  string // the ID in the address of the server, or its name behind the gateway
		live          bool
		id, blocked   string
		want          string
	}{
		{"signed out", nil, nil, "web-app", "notion-id", false, "notion-id", "signed_out", words("notion", failure.SignedOut, "", "").String()},
		{"paused", pause, resume, "web-app", "notion-id", false, "notion-id", "paused", words("notion", failure.Paused, "", "").String()},
		{"off", nil, nil, "web-app", "linear", false, "linear", "off", words("linear", failure.Off, "web-app", "").String()},
		{"without a key", nil, nil, "web-app", "sentry", false, "sentry", "key_missing", words("sentry", failure.KeyMissing, "", "X-Api-Key").String()},
		{"without a variable", nil, nil, "web-app", "github", false, "github", "key_missing", failure.Server{Name: "github"}.Explain("missing header environment variable").String()},
		{"live only", nil, nil, "web-app", "figma", false, "figma", "off", "figma is live in web-app, through the gateway. Use the tool mcpscope_call_tool of the server mcpscope"},
		{"live, signed out", nil, nil, "docs-site", "notion", true, "notion-id", "signed_out", words("notion", failure.SignedOut, "", "").String()},
		{"live, paused", pause, resume, "docs-site", "notion", true, "notion-id", "paused", words("notion", failure.Paused, "", "").String()},
		{"live, off", nil, nil, "docs-site", "linear", true, "linear", "off", words("linear", failure.Off, "docs-site", "").String()},
		{"live, without a key", nil, nil, "docs-site", "sentry", true, "sentry", "key_missing", words("sentry", failure.KeyMissing, "", "X-Api-Key").String()},
		{"live, not in this repository", nil, nil, "docs-site", "figma", true, "figma", "off", strings.Replace(words("figma", failure.Off, "docs-site", "").String(), "mcpscope on figma --repo docs-site", "mcpscope toggle docs-site figma on --exposure gateway", 1)},
		{"live, but its own tools are there", nil, nil, "web-app", "notion", true, "notion-id", "", "notion is not behind the gateway in web-app. Call its own tools instead"},
		{"live, with its own tools, paused", pause, resume, "web-app", "notion", true, "notion-id", "paused", words("notion", failure.Paused, "", "").String()},
		{"live, with its own tools, off", nil, nil, "web-app", "linear", true, "linear", "off", words("linear", failure.Off, "web-app", "").String()},
		{"live, with a sign-in of each agent", nil, nil, "web-app", "playwright", true, "playwright", "", "playwright is not behind the gateway in web-app. Call its own tools instead"},
		{"live, unknown", nil, nil, "web-app", "postgres-local", true, "postgres-local", "", `There is no server "postgres-local" in MCPScope. List the servers with the tool mcpscope_list`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.before != nil {
				tc.before()
				defer tc.after()
			}
			path, params, methods := "/mcp/r/"+tc.repo+"/s/"+tc.server, `{"name":"search"}`, []string{"tools/call", "resources/read"}
			if tc.live {
				path, methods = "/mcp/r/"+tc.repo+"/gateway", methods[:1]
				params = fmt.Sprintf(`{"name":"mcpscope_call_tool","arguments":{"server":%q,"tool":"search"}}`, tc.server)
			}
			for _, method := range methods {
				if got := post(t, d, path, method, params); got != "MCPScope: "+tc.want {
					t.Errorf("%s:\n got %s\nwant MCPScope: %s", method, got, tc.want)
				}
				act := lastActivity(t, client)
				if act.Blocked != tc.blocked || act.Server != tc.id || act.Repo != tc.repo || strings.TrimPrefix(act.Error, "MCPScope: ") != tc.want || !strings.HasPrefix(tc.want, act.Reason) || act.Reason == "" {
					t.Errorf("%s: activity %+v", method, act)
				}
			}
			if !tc.live { // a list is empty, so that the agent does not give up on the server
				if got := post(t, d, path, "tools/list", "{}"); got != "" || lastActivity(t, client).Blocked != tc.blocked {
					t.Errorf("tools/list: %q, activity %+v", got, lastActivity(t, client))
				}
			}
		})
	}
}

// A request that fails has a reason in words, and one that works has nothing of all this.
func TestActivityExplainsFailures(t *testing.T) {
	url, now, _ := scriptedServer(t, answers{})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": {Transport: "http", URL: url, BrokerID: "notion-id"}}))
	signInto(t, d, client, "notion-id", url)
	const path = "/mcp/r/web-app/s/notion-id"
	if text, act := post(t, d, path, "tools/call", `{"name":"search"}`), lastActivity(t, client); text != "" || act.Error != "" || act.Reason != "" || act.Blocked != "" {
		t.Fatalf("a good request: %q %+v", text, act)
	}
	now.Store(&answers{"tools/call": httpAnswer(http.StatusTooManyRequests)})
	text, act := post(t, d, path, "tools/call", `{"name":"search"}`), lastActivity(t, client)
	if text != "MCPScope: notion got too many requests (HTTP 429). Wait a few minutes" ||
		act.Error != "upstream notion-id HTTP 429" || act.Reason != "notion got too many requests (HTTP 429)" || act.Blocked != "" {
		t.Fatalf("a failed request: %q %+v", text, act)
	}
	// The agent gets the refusal of a server as it is.
	now.Store(&answers{"tools/call": rpcAnswer(refuses)})
	if text, act = post(t, d, path, "tools/call", `{"name":"search"}`), lastActivity(t, client); text != "not ready" || act.Reason != `notion answered "not ready"` {
		t.Fatalf("a refusal: %q %+v", text, act)
	}
}

// Somebody pauses the server, turns it off or restarts the service while it works on a request. The
// server has the request by then, so an agent that repeats a tool that writes can write twice.
func TestBlockedDuringARequest(t *testing.T) {
	ctx := context.Background()
	notion := failure.Server{Name: "notion"}
	pause := func(_ *Daemon, c *broker.Client) error { return c.DisableServer(ctx, "notion") }
	anotherAccount := func(d *Daemon, _ *broker.Client) error { d.refreshAuth("notion"); return nil }
	stop := func(d *Daemon, _ *broker.Client) error { return d.Shutdown(ctx) }
	const (
		changed = "The key, the sign-in or the settings of notion changed during the request"
		stopped = "The service stopped or restarted during the request"
		twice   = ". The request may have worked, so check before you repeat it"
	)
	for name, tc := range map[string]struct {
		act     func(*Daemon, *broker.Client) error
		tool    string
		blocked string
		cause   string
		want    string
	}{
		"paused": {pause, "write", "paused", "notion is paused everywhere",
			strings.Replace(notion.Blocked(failure.Paused, "").String(), "everywhere", "everywhere"+twice, 1)},
		"paused, and it only reads": {pause, "search", "paused", "notion is paused everywhere", notion.Blocked(failure.Paused, "").String()},
		"off": {turnOffNotion, "write", "off", "notion is off in web-app",
			strings.Replace(notion.Blocked(failure.Off, "web-app").String(), "web-app", "web-app"+twice, 1)},
		"another account":                    {anotherAccount, "write", "", changed, changed + twice},
		"another account, and it only reads": {anotherAccount, "search", "", changed, changed + ". Try again"},
		"restart":                            {stop, "write", "", stopped, stopped + twice},
		"restart, and it only reads":         {stop, "search", "", stopped, stopped + ". Try again"},
	} {
		t.Run(name, func(t *testing.T) {
			working, end := make(chan struct{}), make(chan struct{})
			var once sync.Once
			url, _, _ := scriptedServer(t, answers{"tools/call": func(http.ResponseWriter, json.RawMessage) { once.Do(func() { close(working) }); <-end }})
			defer close(end)
			d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(url)}))
			signInto(t, d, client, "notion", url)
			asAgent(t, d, "notion", "tools/list", "{}") // the service learns which tools only read
			done := make(chan error, 1)
			go func() { <-working; done <- tc.act(d, client) }()
			got := post(t, d, "/mcp/r/web-app/s/notion", "tools/call", fmt.Sprintf(`{"name":%q}`, tc.tool))
			noErr(t, <-done)
			d.actMu.Lock() // after a restart nobody can ask for them
			act := d.activity[len(d.activity)-1]
			d.actMu.Unlock()
			if got != "MCPScope: "+tc.want || act.Blocked != tc.blocked || act.Reason != tc.cause {
				t.Fatalf("got  %s\nwant MCPScope: %s\n%+v", got, tc.want, act)
			}
			d.mu.RLock()
			defer d.mu.RUnlock()
			if last := d.runtimeLocked("notion").lastError; last != "" {
				t.Fatalf("a request that MCPScope ended counts as a failure of the server: %q", last)
			}
		})
	}
}

// Two servers of the catalog can have the same ID when only one of them goes through the service.
func TestWordsNameTheServerOfTheRequest(t *testing.T) {
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{
		"notion":      {Transport: "http", URL: "https://notion.invalid/mcp", AuthTier: "vendor_managed"},
		"notion-work": {Transport: "http", URL: "https://notion.invalid/work", BrokerID: "notion"},
	}))
	for range 20 { // the order in a map is random
		if got := d.describe("notion").Name; got != "notion-work" {
			t.Fatalf("the words name %s", got)
		}
	}
}
