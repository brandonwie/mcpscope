package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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

// hurtVault damages the key store of d, and returns what every error about that says.
func hurtVault(t *testing.T, d *Daemon) string {
	t.Helper()
	vault := manifest.VaultDir(d.opts.StateDir)
	noErr(t, os.WriteFile(filepath.Join(vault, "vault.key"), []byte("made up"), 0o600))
	return fmt.Sprintf("The key store in %[1]s is damaged, or the key beside it is another one. Put back a copy of it if you have one. "+
		"If not, move it away, restart the service, and sign in to your servers again: mv %[1]s %[1]s-damaged", vault)
}

// Nobody can save or forget a sign-in in a damaged key store. The app reads why in the answer of the service. The
// server never hears of a sign-in that would be lost, and the sign-ins that the service has in memory still work.
func TestSignInAndSignOutWithADamagedKeyStore(t *testing.T) {
	ctx := context.Background()
	linear, notion := startOpenServer(t, answers{"": httpAnswer(401)}), startOpenServer(t, answers{})
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, webApp(map[string]manifest.ServerConfig{
		"linear": remoteServer(linear.url), "notion": remoteServer(notion.url),
	}))
	signInto(t, d, client, "notion", notion.url)
	waitFor(t, "the answer of linear", func() bool { return !serverStatus(t, client, "linear").SignInUnknown }) // else its first question can come later
	linear.now.Store(&answers{"": httpAnswer(401), "/.well-known/oauth-authorization-server": func(w http.ResponseWriter, _ json.RawMessage) {
		fmt.Fprintf(w, `{"issuer":%[1]q,"authorization_endpoint":"%[1]s/authorize","token_endpoint":"%[1]s/token","registration_endpoint":"%[1]s/register"}`, linear.url)
	}})
	linear.requests()
	words := hurtVault(t, d)

	_, err := client.LoginServer(ctx, "linear", true)
	if want := "MCPScope did not start this sign-in, because it could not save it: " + words; !refusedWith(err, want) {
		t.Errorf("the sign-in says %v\nwant %s", err, want)
	}
	if got := linear.requests(); got != "POST initialize, GET, GET" { // for its page, and no POST for a registration
		t.Errorf("linear got %q", got)
	}
	err = client.LogoutServer(ctx, "notion")
	if want := "MCPScope could not sign out of notion: " + words; !refusedWith(err, want) {
		t.Errorf("the sign-out says %v\nwant %s", err, want)
	}
	if s := serverStatus(t, client, "notion"); !s.Authenticated {
		t.Errorf("notion is signed out: %+v", s)
	}
	if got := asAgent(t, d, "notion", "tools/list", "{}"); !strings.Contains(got, `"search"`) {
		t.Errorf("an agent got %s", got)
	}
}

// refusedWith reports whether the service refused something for a reason of its own, and said just this.
func refusedWith(err error, words string) bool {
	return err != nil && strings.HasSuffix(err.Error(), ` returned HTTP 500: {"error":"`+words+`","success":false}`)
}

// The home folder of MCPScope can be in a repository. The folders of an earlier version have nothing that hides them there.
func TestTheServiceHidesItsPrivateFolders(t *testing.T) {
	d := newEventDaemon(t, Options{WorktreeWatchInterval: -1}, watched(realRepo(t)[0]))
	backups := manifest.BackupsDir(d.opts.StateDir)
	noErr(t, os.MkdirAll(backups, 0o700))
	start(t, d)
	for _, dir := range []string{backups, manifest.VaultDir(d.opts.StateDir), manifest.RunDir(d.opts.StateDir)} {
		if text, err := os.ReadFile(filepath.Join(dir, ".gitignore")); string(text) != "*\n" {
			t.Errorf("%s: %q %v", dir, text, err)
		}
	}
}
