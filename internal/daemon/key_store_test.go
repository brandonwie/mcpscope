package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// While nobody can read the key store, each server stays what it was. The service cannot know who
// signed in, so it asks no server whether it works without a sign-in.
func TestKeyStoreThatCannotBeRead(t *testing.T) {
	ctx := context.Background()
	for name, breaks := range map[string]func(vault string) error{
		"no right":    func(vault string) error { return os.Chmod(vault, 0) },
		"half a file": func(vault string) error { return os.Truncate(filepath.Join(vault, "tokens.enc"), 40) },
	} {
		t.Run(name, func(t *testing.T) {
			if name == "no right" && os.Geteuid() == 0 {
				t.Skip("root can read everything")
			}
			github := startOpenServer(t, answers{}) // lets everybody in, but somebody is signed in
			deepwiki := startOpenServer(t, answers{"tools/call private": httpAnswer(401)})
			linear := startOpenServer(t, answers{"": httpAnswer(401)})
			sentry := startOpenServer(t, answers{"": httpAnswer(503)}) // nobody knows it yet
			figma := startOpenServer(t, answers{})                     // comes later
			d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{
				"github": remoteServer(github.url), "deepwiki": remoteServer(deepwiki.url), "linear": remoteServer(linear.url), "sentry": remoteServer(sentry.url),
			}))
			setPauses(d, 10*time.Millisecond, 40*time.Millisecond)
			client := start(t, d)
			state := func(id string) string {
				if s := serverStatus(t, client, id); !s.SignInUnknown {
					return s.OAuthStatus
				}
				return "unknown"
			}
			// The first question about github has no sign-in, so it must be over before the sign-in.
			waitFor(t, "the first answer of github", func() bool { return state("github") == "none" })
			signInto(t, d, client, "github", github.url)
			states := func() string {
				return strings.Join([]string{state("github"), state("deepwiki"), state("linear"), state("sentry")}, ", ")
			}
			const before = "authenticated, none, sign_in_required, unknown"
			waitFor(t, "the answers", func() bool { return states() == before })

			vault := manifest.VaultDir(d.opts.StateDir)
			store := filepath.Join(vault, "tokens.enc")
			signIns, err := os.ReadFile(store)
			noErr(t, err)
			t.Cleanup(func() { _ = os.Chmod(vault, 0o700) })
			noErr(t, breaks(vault))
			d.warm("sentry") // so a question that runs already is over
			sentry.now.Store(&answers{})
			for _, up := range []*openServer{github, deepwiki, linear, sentry} {
				up.requests()
				up.signedIn.Store(0)
			}
			d.refresh()
			d.warm("sentry")
			noErr(t, edit(d, func(m *manifest.Manifest) {
				m.Servers["figma"] = remoteServer(figma.url)
				m.Repos["web-app"].Servers["figma"] = manifest.ServerToggle{Enabled: true}
			}))
			noErr(t, client.Reload(ctx))
			d.warm("figma")

			if got := asAgent(t, d, "github", "tools/call", `{"name":"write"}`); strings.Contains(got, "MCPScope") {
				t.Errorf("signed in, and an agent got %s", got)
			}
			if got := asAgent(t, d, "deepwiki", "tools/call", `{"name":"write"}`); strings.Contains(got, "MCPScope") {
				t.Errorf("open, and an agent got %s", got)
			}
			if got := asAgent(t, d, "deepwiki", "tools/call", `{"name":"private"}`); !strings.Contains(got, "deepwiki refused the tool `private` (HTTP 401)") {
				t.Errorf("open, and an agent got %s", got)
			}
			if got := linear.requests() + sentry.requests() + figma.requests(); got != "" {
				t.Errorf("servers without a sign-in got %q", got)
			}
			if _, err := client.LoginServer(ctx, "linear", true); err == nil {
				t.Error("linear offers no sign-in, and nobody can know whether it needs one")
			}
			if got := linear.requests(); got != "POST initialize, GET, GET, GET" { // for a page where somebody can sign in
				t.Errorf("the login sent %q", got)
			}
			if got := states() + ", " + state("figma"); got != before+", unknown" {
				t.Errorf("the servers are %s", got)
			}
			if got := deepwiki.count("POST initialize"); got != 0 {
				t.Errorf("deepwiki was asked %d times whether it needs a sign-in", got)
			}

			noErr(t, os.Chmod(vault, 0o700))
			noErr(t, os.WriteFile(store, signIns, 0o600))
			waitFor(t, "the answers after the repair", func() bool { return state("sentry") == "none" && state("figma") == "none" })
			if got := states(); got != "authenticated, none, sign_in_required, none" {
				t.Errorf("after the repair the servers are %s", got)
			}
			if all, signed := github.count("POST "), int(github.signedIn.Load()); all == 0 || all != signed {
				t.Errorf("github got %d requests, and %d of them with its sign-in", all, signed)
			}
		})
	}
}
