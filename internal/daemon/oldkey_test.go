package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

const (
	notionInWebApp = "/mcp/r/web-app/s/notion"
	oldKey         = "Bearer an-old-key"
)

// come sends one request as an agent that has this key, and returns the code of the answer. header has
// names and values.
func come(d *Daemon, path, key string, header ...string) (int, error) {
	req, err := http.NewRequest(http.MethodPost, d.ListenURL()+path, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	if err != nil {
		return 0, err
	}
	if key != "" {
		req.Header.Set("Authorization", key)
	}
	for pair := range slices.Chunk(header, 2) {
		req.Header.Set(pair[0], pair[1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	return resp.StatusCode, resp.Body.Close()
}

// oldKeys starts a daemon with two repositories. news returns the repositories whose agents have an old
// key, as the status hears of them, and the topics of the changes since the last call.
func oldKeys(t *testing.T) (d *Daemon, client *broker.Client, news func() (repos, topics string)) {
	t.Helper()
	repo := manifest.RepoConfig{Path: t.TempDir(), Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}}}
	d, client = startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{
		Servers: map[string]manifest.ServerConfig{"notion": remoteServer("https://notion.invalid/mcp")},
		Repos:   map[string]manifest.RepoConfig{"web-app": repo, "api-server": repo},
	})
	log := readEvents(t, d)
	log.next("hello")
	return d, client, func() (string, string) {
		t.Helper()
		info, err := client.Info(context.Background())
		noErr(t, err)
		var repos []string
		for _, key := range info.OldKeys {
			if age := time.Since(key.Last); age < 0 || age > time.Minute {
				t.Errorf("the last request of %s came %s ago", key.Repo, age)
			}
			repos = append(repos, key.Repo)
		}
		return strings.Join(repos, " "), log.catchUp(client)
	}
}

// An agent reads its key when it starts. When MCPScope has another one since then, the agent only sees
// that its servers fail. The status can say why.
func TestAnAgentWithAnOldKey(t *testing.T) {
	d, _, news := oldKeys(t)
	right := "Bearer " + d.ownToken()
	news()
	for _, path := range []string{notionInWebApp, "/mcp/r/web-app/gateway"} {
		for _, step := range []struct {
			what, path, key string
			code            int
			repos, topics   string
		}{
			{"an old key", path, oldKey, 401, "web-app", "config"},
			{"the same once more", path, oldKey, 401, "web-app", ""},
			{"an agent of another repository", "/mcp/r/api-server/s/notion", right, 200, "web-app", ""},
			{"the right key", path, right, 200, "", "config"},
			{"the right key once more", path, right, 200, "", ""},
		} {
			code, err := come(d, step.path, step.key)
			noErr(t, err)
			if repos, topics := news(); code != step.code || repos != step.repos || topics != step.topics {
				t.Fatalf("%s at %s: HTTP %d, old keys in %q, changes in %q; want HTTP %d, %q and %q",
					step.what, path, code, repos, topics, step.code, step.repos, step.topics)
			}
		}
	}
}

// A check of MCPScope has the right key, and the agent still has the old one.
func TestAnOldKeyAfterACheck(t *testing.T) {
	d, _, news := oldKeys(t)
	_, err := come(d, notionInWebApp, oldKey)
	noErr(t, err)
	news()
	for _, check := range []*broker.MCPProbeResult{
		broker.ProbeEndpointMCP(t.Context(), d.ListenURL()+notionInWebApp, d.ownToken()),
		broker.ProbeGatewayMCP(t.Context(), d.ListenURL()+"/mcp/r/web-app/gateway", d.ownToken(), "notion"),
	} {
		if check.HTTPStatus != http.StatusOK {
			t.Errorf("the check got %+v", check)
		}
	}
	if repos, topics := news(); repos != "web-app" || topics != "" {
		t.Errorf("old keys in %q, changes in %q", repos, topics)
	}
}

// Everybody on this computer can send a request to the port.
func TestRequestsThatAreNoAgentWithAnOldKey(t *testing.T) {
	d, _, news := oldKeys(t)
	news()
	for name, tc := range map[string]struct {
		path, key string
		code      int
		header    []string
	}{
		"no key":                               {notionInWebApp, "", 401, nil},
		"another way to sign in":               {notionInWebApp, "Basic dXNlcjpwYXNz", 401, nil},
		"a web page":                           {notionInWebApp, oldKey, 403, []string{"Origin", "https://example.com"}},
		"a repository that nobody knows":       {"/mcp/r/docs-site/s/notion", oldKey, 401, nil},
		"the gateway of such a repository":     {"/mcp/r/docs-site/gateway", oldKey, 401, nil},
		"an address without a repository":      {"/mcp/s/notion", oldKey, 401, nil},
		"no address of a server":               {"/mcp/r/web-app", oldKey, 401, nil},
		"a check of MCPScope with another key": {notionInWebApp, oldKey, 401, []string{"X-MCPScope-Cache", "bypass"}},
	} {
		code, err := come(d, tc.path, tc.key, tc.header...)
		noErr(t, err)
		if repos, topics := news(); code != tc.code || repos != "" || topics != "" {
			t.Errorf("%s: HTTP %d, want %d; old keys in %q, changes in %q", name, code, tc.code, repos, topics)
		}
	}
	if d.oldKeys != nil {
		t.Errorf("the service remembers %v", d.oldKeys)
	}
}

func TestAnOldKeyDoesNotCountForEver(t *testing.T) {
	d, client, news := oldKeys(t)
	refused := func() {
		t.Helper()
		if code, err := come(d, notionInWebApp, oldKey); code != 401 || err != nil {
			t.Fatal(code, err)
		}
		if repos, _ := news(); repos != "web-app" {
			t.Fatalf("old keys in %q", repos)
		}
	}
	refused()
	// Somebody closed the agent, and no other one came to this repository since.
	d.mu.Lock()
	d.oldKeys["web-app"] = time.Now().Add(-oldKeyTime)
	d.mu.Unlock()
	d.refresh()
	if repos, topics := news(); repos != "" || topics != "config" {
		t.Errorf("a day later: old keys in %q, changes in %q", repos, topics)
	}
	refused()
	// The repository goes, and another one gets its name.
	var gone manifest.RepoConfig
	noErr(t, edit(d, func(m *manifest.Manifest) { gone = m.Repos["web-app"]; delete(m.Repos, "web-app") }))
	noErr(t, client.Reload(context.Background()))
	if repos, _ := news(); repos != "" {
		t.Errorf("without the repository: old keys in %q", repos)
	}
	noErr(t, edit(d, func(m *manifest.Manifest) { m.Repos["web-app"] = gone }))
	noErr(t, client.Reload(context.Background()))
	if repos, _ := news(); repos != "" {
		t.Errorf("with a new repository: old keys in %q", repos)
	}
}

// Only the private socket tells it, and nobody gets the key to see.
func TestWhoHearsOfAnOldKey(t *testing.T) {
	d, _, news := oldKeys(t)
	health := func(admin bool) string {
		raw, err := json.Marshal(d.health(admin))
		noErr(t, err)
		return string(raw)
	}
	if text := health(true); !strings.Contains(text, `"old_keys":[]`) {
		t.Errorf("a list is never null: %s", text)
	}
	_, err := come(d, notionInWebApp, oldKey)
	noErr(t, err)
	news()
	if text := health(true); !strings.Contains(text, `"old_keys":[{"repo":"web-app","last":"`) || strings.Contains(text, "an-old-key") {
		t.Errorf("the private socket tells %s", text)
	}
	if text := health(false); strings.Contains(text, "old_keys") || strings.Contains(text, "web-app") {
		t.Errorf("the port tells everybody %s", text)
	}
}
