package daemon

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

// signInPage is a server with a sign-in. It calls meanwhile with the path of each request before it answers.
func signInPage(t *testing.T, meanwhile func(path string)) string {
	t.Helper()
	var provider *httptest.Server
	provider = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		meanwhile(r.URL.Path)
		switch r.URL.Path {
		case "/.well-known/oauth-authorization-server":
			fmt.Fprintf(w, `{"issuer":%[1]q,"authorization_endpoint":"%[2]s/authorize","token_endpoint":"%[2]s/token","registration_endpoint":"%[2]s/register"}`, provider.URL, provider.URL)
		case "/register":
			fmt.Fprint(w, `{"client_id":"client-1"}`)
		case "/token":
			fmt.Fprint(w, `{"access_token":"made-up","token_type":"Bearer"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)
	return provider.URL + "/mcp"
}

// waitAt returns what signInPage calls to stop at a path until the test lets it go on.
func waitAt(t *testing.T, path string) (meanwhile func(string), there <-chan struct{}, goOn func()) {
	stop, let, once := make(chan struct{}), make(chan struct{}), sync.Once{}
	goOn = sync.OnceFunc(func() { close(let) })
	t.Cleanup(goOn)
	return func(p string) {
		if p == path {
			once.Do(func() { close(stop) })
			<-let
		}
	}, stop, goOn
}

// reached waits until a request is at the place where the test holds it. That request cannot be over by then.
func reached[T any](t *testing.T, there <-chan struct{}, over <-chan T) {
	t.Helper()
	select {
	case <-there:
	case early := <-over:
		t.Fatalf("it is over before the test wanted that: %v", early)
	}
}

// comeBack is the end of a sign-in in the browser. It returns the page.
func comeBack(started map[string]any) string {
	page, _ := url.Parse(fmt.Sprint(started["auth_url"]))
	resp, err := http.Get(fmt.Sprint(started["redirect_uri"], "?", url.Values{"code": {"code-1"}, "state": {page.Query().Get("state")}}.Encode()))
	if err != nil {
		return err.Error()
	}
	defer resp.Body.Close()
	text, err := io.ReadAll(resp.Body)
	return fmt.Sprintf("HTTP %d: %s, %v", resp.StatusCode, text, err)
}

// A sign-in waits for its person for minutes. When its server is gone by then, or is another one, its end would leave a key in
// the vault that nobody knows of or that belongs to somebody else.
func TestPendingSignInEndsWithItsServer(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		change func(m *manifest.Manifest, url string)
		press  func(*broker.Client) error
		waits  bool
	}{
		"nothing changed": {waits: true},
		"another server": {change: func(m *manifest.Manifest, _ string) {
			m.Servers["linear"] = remoteServer("https://linear.invalid/mcp")
		}, waits: true},
		"it is off in a repository": {change: func(m *manifest.Manifest, _ string) {
			m.Repos["web-app"].Servers["notion"] = manifest.ServerToggle{}
		}, waits: true},
		"it is removed": {change: func(m *manifest.Manifest, _ string) {
			delete(m.Servers, "notion")
			delete(m.Repos["web-app"].Servers, "notion")
		}},
		"another address": {change: func(m *manifest.Manifest, _ string) { m.Servers["notion"] = remoteServer("https://notion.invalid/mcp") }},
		"another account": {change: func(m *manifest.Manifest, url string) {
			srv := remoteServer(url)
			srv.Account = "work"
			m.Servers["notion"] = srv
		}},
		"a key":       {change: func(m *manifest.Manifest, url string) { m.Servers["notion"] = keyServer(url) }},
		"a pause":     {press: func(c *broker.Client) error { return c.DisableServer(ctx, "notion") }},
		"no pause":    {press: func(c *broker.Client) error { return c.EnableServer(ctx, "notion") }, waits: true},
		"a sign-out":  {press: func(c *broker.Client) error { return c.LogoutServer(ctx, "notion") }},
		"only a look": {press: func(c *broker.Client) error { return c.Reload(ctx) }, waits: true},
	} {
		t.Run(name, func(t *testing.T) {
			address := signInPage(t, func(string) {})
			d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(address)}))
			start, err := d.oauth.StartLoginWithOptions(ctx, "notion", address, oauth.LoginOptions{ClientID: "mcpscope", NoBrowser: true})
			noErr(t, err)
			defer d.oauth.CancelLogin("notion")
			if tc.change != nil {
				noErr(t, edit(d, func(m *manifest.Manifest) { tc.change(m, address) }))
				noErr(t, d.reloadManifest())
			}
			if tc.press != nil {
				noErr(t, tc.press(client))
			}
			resp, err := http.Head(start.RedirectURI)
			if err == nil {
				resp.Body.Close()
			}
			if waits := err == nil; waits != tc.waits {
				t.Errorf("the page after the sign-in answers: %v, want %v (%v)", waits, tc.waits, err)
			}
		})
	}
}

// The service still asks the server where to sign in when somebody removes that server. The sign-in goes no further then, and
// whoever began it reads why.
func TestServerGoesWhileItsSignInStarts(t *testing.T) {
	for _, path := range []string{"/.well-known/oauth-authorization-server", "/register"} {
		t.Run(path, func(t *testing.T) {
			meanwhile, there, goOn := waitAt(t, path)
			address := signInPage(t, meanwhile)
			d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(address)}))
			ended := make(chan error, 1)
			go func() {
				_, err := client.LoginServer(context.Background(), "notion", true)
				ended <- err
			}()
			reached(t, there, ended)
			noErr(t, edit(d, func(m *manifest.Manifest) { m.Servers, m.Repos = nil, nil }))
			noErr(t, d.reloadManifest())
			goOn()
			if err := <-ended; err == nil || !strings.Contains(err.Error(), "HTTP 409") || !strings.Contains(err.Error(), "MCPScope ended this sign-in, because somebody paused, changed or removed the server.") {
				t.Errorf("the sign-in started without its server: %v", err)
			}
		})
	}
}

// A command removes a server while the browser loads the last page of its sign-in. The service hears of that later, so it looks
// at the settings itself before it saves the account.
func TestServerGoesAtTheEndOfItsSignIn(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(m *manifest.Manifest)
		saved  bool
	}{
		"another server": {func(m *manifest.Manifest) { m.Servers["linear"] = remoteServer("https://linear.invalid/mcp") }, true},
		"it is removed":  {func(m *manifest.Manifest) { m.Servers, m.Repos = nil, nil }, false},
		"another account": {func(m *manifest.Manifest) {
			srv := m.Servers["notion"]
			srv.Account = "work"
			m.Servers["notion"] = srv
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			var d *Daemon
			address := signInPage(t, func(path string) {
				if path == "/token" {
					if err := edit(d, tc.change); err != nil {
						t.Error(err)
					}
				}
			})
			d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(address)}))
			started, err := client.LoginServer(context.Background(), "notion", true)
			noErr(t, err)
			page := comeBack(started)
			if saved := d.oauth.Store.Has(func(oauth.TokenRecord) bool { return true }); saved != tc.saved {
				t.Errorf("saved: %v, and the page is %s", saved, page)
			}
		})
	}
}

// The service stops while the browser loads the last page of a sign-in. The person still reads that, and nothing is saved.
func TestServiceStopsDuringASignIn(t *testing.T) {
	meanwhile, there, goOn := waitAt(t, "/token")
	address := signInPage(t, meanwhile)
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{"notion": remoteServer(address)}))
	started, err := client.LoginServer(context.Background(), "notion", true)
	noErr(t, err)
	page := make(chan string, 1)
	go func() { page <- comeBack(started) }()
	reached(t, there, page)
	http.DefaultClient.CloseIdleConnections() // see start
	noErr(t, d.Shutdown(context.Background()))
	goOn()
	if text := <-page; !strings.Contains(text, "MCPScope ended this sign-in, because the service stopped.") {
		t.Errorf("the page is %s", text)
	}
	if d.oauth.Store.Has(func(oauth.TokenRecord) bool { return true }) {
		t.Error("the service saved the account after its end")
	}
}
