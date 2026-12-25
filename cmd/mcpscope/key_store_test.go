package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

// Why nobody can open or change the key store of a test home, and what helps.
const (
	damagedStore = "The key store in ~/vault is damaged, or the key beside it is another one. Put back a copy of it if you have one. " +
		"If not, move it away, restart the service, and sign in to your servers again: mv ~/vault ~/vault-damaged"
	noRightToWrite = "MCPScope may not write into its key store in ~/vault. Give your user the right to do that: chmod -R u+rwX ~/vault"
)

// Every command that has to change the key store says why it cannot, and what helps. Nothing changes: the damaged
// store can be the only copy, and a service that runs goes on with the sign-ins that it has in memory.
func TestCommandsWithoutTheirKeyStore(t *testing.T) {
	const (
		login  = "MCPScope did not start this sign-in, because it could not save it: "
		logout = "MCPScope could not sign out of notion: "
		closed = "MCPScope cannot open its encrypted key store, so nothing changed: "
	)
	for name, tc := range map[string]struct {
		hurt  func(vault string) error
		wants map[string]string
	}{
		"damaged": {func(vault string) error { return os.Remove(filepath.Join(vault, "vault.key")) }, map[string]string{
			"login linear":                      login + damagedStore,
			"login linear --json":               login + damagedStore,
			"login linear --ssh box":            "box says: " + login + damagedStore,
			"logout notion":                     logout + damagedStore,
			"vault clear-headers sentry":        closed + damagedStore,
			"onboard --apply":                   "nothing was imported: " + damagedStore,
			"onboard --apply --vault-headers":   "nothing was imported: " + damagedStore,
			"onboard --dry-run":                 "nothing was imported: " + damagedStore,
			"service restart":                   "MCPScope cannot open its key store, so a new service could not start. The one that runs now still works with the sign-ins and keys in its memory, so it stays. " + damagedStore,
			"vault set-header sentry X-Api-Key": closed + damagedStore,
			"add figma https://figma.example.com/mcp --key-header X-Api-Key": closed + damagedStore,
		}},
		"no right to write": {func(vault string) error { return os.Chmod(vault, 0o500) }, map[string]string{
			"login linear":                      login + noRightToWrite,
			"login linear --json":               login + noRightToWrite,
			"login linear --ssh box":            "box says: " + login + noRightToWrite,
			"logout notion":                     logout + noRightToWrite,
			"vault clear-headers sentry":        noRightToWrite,
			"onboard --apply --vault-headers":   "nothing was changed, because the change failed and was rolled back: " + noRightToWrite,
			"vault set-header sentry X-Api-Key": noRightToWrite,
			"add figma https://figma.example.com/mcp --key-header X-Api-Key": noRightToWrite,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "no right to write" && os.Geteuid() == 0 {
				t.Skip("root may write everywhere")
			}
			home := testHome(t)
			path := saveFixture(t, home)
			t.Setenv("CLAUDE_CONFIG_DIR", home)
			writeFile(t, filepath.Join(home, ".claude.json"), `{"mcpServers":{"figma":{"url":"https://figma.example.com/mcp","headers":{"X-Api-Key":"private-value"}},"github":{"url":"https://github.example.com/mcp"}}}`)
			bin, opened := filepath.Join(home, "bin"), filepath.Join(home, "opened")
			for name, text := range map[string]string{ // the other computer is this one
				"ssh":      `shift; eval "$*"`,
				"mcpscope": fmt.Sprintf(`MCPSCOPE_TEST_MAIN=1 exec %q "$@"`, os.Args[0]),
				"open":     "touch " + opened,
				"xdg-open": "touch " + opened,
			} {
				writeFile(t, filepath.Join(bin, name), "#!/bin/sh\n"+text+"\n")
				if err := os.Chmod(filepath.Join(bin, name), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", bin+":/usr/bin:/bin")

			var clients atomic.Int32
			var page *httptest.Server
			page = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/.well-known/oauth-authorization-server":
					fmt.Fprintf(w, `{"issuer":%[1]q,"authorization_endpoint":"%[2]s/authorize","token_endpoint":"%[2]s/token","registration_endpoint":"%[2]s/register"}`, page.URL, page.URL)
				case "/register":
					clients.Add(1)
					fmt.Fprint(w, `{"client_id":"client-1"}`)
				default:
					w.WriteHeader(http.StatusUnauthorized)
				}
			}))
			defer page.Close()
			m := readManifest(t, path)
			linear, notion, sentry := m.Servers["linear"], m.Servers["notion"], m.Servers["sentry"]
			linear.URL = page.URL + "/mcp"
			m.Servers["linear"] = linear
			delete(m.Servers, "github") // only an agent has it, so there is something to import
			if err := manifest.Save(path, m); err != nil {
				t.Fatal(err)
			}
			store := keyStore(t, home)
			if err := errors.Join(store.Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: notion.URL, AccessToken: "access"}),
				store.PutHeader(sentry.Headers["X-Api-Key"], sentry.URL, "private-value")); err != nil {
				t.Fatal(err)
			}
			realService(t, home)
			installServiceFile(t)
			manageWith(t, func(args ...string) error { // the service runs, and nobody may change that
				if args[0] != "print" {
					t.Errorf("the service manager got %v", args)
				}
				return nil
			})
			vault := manifest.VaultDir(home)
			t.Cleanup(func() { _ = os.Chmod(vault, 0o700) })
			before := readFile(t, filepath.Join(vault, "tokens.enc"))
			if err := tc.hurt(vault); err != nil {
				t.Fatal(err)
			}

			input(t, "") // nobody types a key that MCPScope could not save
			for line, want := range tc.wants {
				if strings.Contains(line, "-header ") {
					line += " --value-stdin"
				}
				settings := readFile(t, path)
				out, err := captureRun(t, strings.Fields(line)...)
				if err == nil || err.Error() != want || exitCode(err) != 1 {
					t.Errorf("%s\ngot  %v\nwant %s", line, err, want)
				}
				if line == "login linear --json" {
					if raw := decode[map[string]string](t, out); raw["server"] != "linear-team" || raw["error"] != want {
						t.Errorf("%s prints %s", line, out)
					}
				} else if out != "" {
					t.Errorf("%s prints %s", line, out)
				}
				if readFile(t, path) != settings {
					t.Errorf("%s failed, but it changed the settings", line)
				}
			}
			if _, err := os.Stat(opened); err == nil || clients.Load() != 0 {
				t.Errorf("a sign-in began that nobody could save: %d new clients, and the browser opened: %v", clients.Load(), err == nil)
			}
			states := map[string]string{}
			for _, s := range decode[struct{ Servers []broker.ServerStatus }](t, succeeds(t, "broker status --json")).Servers {
				states[s.ID] = s.OAuthStatus
			}
			if states["notion"] != "authenticated" || states["sentry"] != "vaulted_header" {
				t.Errorf("the service does not work any more: %v", states)
			}
			if readFile(t, filepath.Join(vault, "tokens.enc")) != before {
				t.Error("somebody wrote into the store")
			}
		})
	}
}

// Without its key store the service does not start, so the advice to start it leads nowhere.
func TestNoServiceForWantOfAKeyStore(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	breakKeyStore(t, home)
	const why = "the MCPScope service is not running. It cannot start now. " + damagedStore
	for _, line := range []string{"login linear", "logout linear", "pause linear", "verify web-app linear", "broker sync", "broker activity"} {
		if _, err := captureRun(t, strings.Fields(line)...); err == nil || err.Error() != why {
			t.Errorf("%s\ngot  %v\nwant %s", line, err, why)
		}
	}
	succeeds(t, "broker status", "The"+strings.TrimPrefix(why, "the"))
	succeeds(t, "on notion --repo web-app", "Agents do not see it yet, because "+why)
}
