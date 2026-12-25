package daemon

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

// A sign-in waits for its person for minutes. When its server is gone by then, or has another
// address, its end would leave a key in the vault that nobody knows of.
func TestPendingSignInEndsWithItsServer(t *testing.T) {
	var provider *httptest.Server
	provider = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/oauth-authorization-server" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"issuer":%[1]q,"authorization_endpoint":"%[2]s/authorize","token_endpoint":"%[2]s/token"}`, provider.URL, provider.URL)
	}))
	defer provider.Close()
	for name, tc := range map[string]struct {
		change func(*manifest.Manifest)
		waits  bool
	}{
		"nothing changed": {func(*manifest.Manifest) {}, true},
		"another server":  {func(m *manifest.Manifest) { m.Servers["linear"] = remoteServer("https://linear.invalid/mcp") }, true},
		"it is removed":   {func(m *manifest.Manifest) { delete(m.Servers, "notion") }, false},
		"another address": {func(m *manifest.Manifest) { m.Servers["notion"] = remoteServer("https://notion.invalid/mcp") }, false},
	} {
		t.Run(name, func(t *testing.T) {
			d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{
				Servers: map[string]manifest.ServerConfig{"notion": remoteServer(provider.URL + "/mcp")},
			})
			start, err := d.oauth.StartLoginWithOptions(context.Background(), "notion", provider.URL+"/mcp", oauth.LoginOptions{ClientID: "mcpscope", NoBrowser: true})
			noErr(t, err)
			defer d.oauth.CancelLogin("notion")
			noErr(t, edit(d, tc.change))
			noErr(t, d.reloadManifest())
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
