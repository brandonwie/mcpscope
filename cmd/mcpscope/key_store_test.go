package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/doctor"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/onboard"
	"github.com/brandonwie/mcpscope/internal/status"
)

// Why nobody can open or change the key store of a test home, and what helps.
const (
	damagedStore = "The key store in ~/vault is damaged, or the key beside it is another one. Put back a copy of it if you have one. " +
		"If not, move it away, restart the service, and sign in to your servers again: mv ~/vault ~/vault-damaged"
	noRightToWrite = "MCPScope may not write into its key store in ~/vault. Give your user the right to do that: chmod -R u+rwX ~/vault/"
	diskAway       = "MCPScope cannot find its key store: ~/vault is a link to ~/disk, and nothing is there now. " +
		"Connect the disk that it is on, or put it back. Then look again: mcpscope status"
	keptAway = "The system keeps this program away from the key store in ~/vault, as it does in a sandbox or for a locked folder. " +
		"The key store itself can be fine. Unlock the folder if it is locked, or look in a normal terminal: mcpscope doctor"

	cannotStart = "MCPScope cannot open its key store, so a new service could not start. "
	goesOn      = "The one that runs now still works with the sign-ins and keys in its memory, so it stays. "
	wouldMiss   = "the service that runs now can have sign-ins that a new one would miss, so it stays. "
)

// takeDiskAway puts the key store on a disk that is not connected, and leaves a link in its place.
func takeDiskAway(vault string) error {
	disk := filepath.Join(filepath.Dir(vault), "disk")
	return errors.Join(os.Rename(vault, disk+"-away"), os.Symlink(disk, vault))
}

func connectDisk(vault string) error {
	disk := filepath.Join(filepath.Dir(vault), "disk")
	return os.Rename(disk+"-away", disk)
}

// hideKeyStore does what some sandboxes do: the file is there, and it reads as empty.
func hideKeyStore(vault string) error {
	file := filepath.Join(vault, "tokens.enc")
	return errors.Join(os.Rename(file, file+"-hidden"), os.Symlink(os.DevNull, file))
}

func showKeyStore(vault string) error {
	file := filepath.Join(vault, "tokens.enc")
	return os.Rename(file+"-hidden", file)
}

// Every command that has to change the key store says why it cannot, and what helps. Nothing changes: the damaged
// store can be the only copy, and a service that runs goes on with the sign-ins that it has in memory.
func TestCommandsWithoutTheirKeyStore(t *testing.T) {
	const (
		login  = "MCPScope did not start this sign-in, because it could not save it: "
		logout = "MCPScope could not sign out of notion: "
		closed = "MCPScope cannot open its encrypted key store, so nothing changed: "
	)
	without := func(why, restart string) map[string]string {
		return map[string]string{
			"login linear":                      login + why,
			"login linear --json":               login + why,
			"login linear --ssh box":            "box says: " + login + why,
			"logout notion":                     logout + why,
			"vault clear-headers sentry":        closed + why,
			"onboard --apply":                   "nothing was imported: " + why,
			"onboard --apply --vault-headers":   "nothing was imported: " + why,
			"onboard --dry-run":                 "nothing was imported: " + why,
			"service restart":                   restart + why,
			"vault set-header sentry X-Api-Key": closed + why,
			"add figma https://figma.example.com/mcp --key-header X-Api-Key": closed + why,
		}
	}
	for name, tc := range map[string]struct {
		hurt   func(vault string) error
		repair func(vault string) error // so that the test can look into the store
		wants  map[string]string
	}{
		"damaged":          {func(vault string) error { return os.Remove(filepath.Join(vault, "vault.key")) }, nil, without(damagedStore, cannotStart+goesOn)},
		"its disk is away": {takeDiskAway, connectDisk, without(diskAway, cannotStart+goesOn)},
		"hidden by a sandbox": {hideKeyStore, showKeyStore,
			without(keptAway, "MCPScope cannot tell whether a new service could start, so nothing was changed. ")},
		"no right to write": {func(vault string) error { return os.Chmod(vault, 0o500) }, nil, map[string]string{
			"service restart":                   wouldMiss + noRightToWrite,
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
			if tc.repair != nil {
				if err := tc.repair(vault); err != nil {
					t.Fatal(err)
				}
			}
			if readFile(t, filepath.Join(vault, "tokens.enc")) != before {
				t.Error("somebody wrote into the store")
			}
		})
	}
}

// Status, the health check and `service status` name a key store that cannot be used, with the words that are true
// while a service runs or while none does. They do not blame a store that only this program may not see.
func TestWhoNamesTheKeyStore(t *testing.T) {
	const help = "{way}: {command}"
	type words struct{ attention, check, health, service string }
	type both struct{ off, on words } // without a service, and while one runs
	const inMemory = "{why}. The service goes on with the sign-ins and keys that it has in memory, but it cannot save new ones or start again."
	closed := both{words{
		"critical: MCPScope cannot open its key store: {why}. The service does not start without it. {way}.: {command}",
		"vault.open: fail: {why}, so the service does not start.: " + help,
		"fail: The service cannot start without its key store.: Repair the key store first.",
		"The service is not running. " + cannotStart + "{why}. " + help,
	}, words{
		"warning: MCPScope cannot open its key store: " + inMemory + " {way}.: {command}",
		"vault.open: fail: " + inMemory + ": " + help,
		"ok: The service is running.: ",
		cannotStart + goesOn + "{why}. " + help,
	}}
	unsaved := both{off: words{check: "vault.save: warn: {why}, so nobody can sign in or save a key.: " + help}}
	unsaved.on = words{
		"warning: MCPScope cannot save into its key store: {why}. The service works, but it saves no new sign-in and no key, and a sign-in that it renews is lost when it ends. {way}.: {command}",
		unsaved.off.check, "", sentence(wouldMiss) + "{why}. " + help,
	}
	hidden := words{check: "vault.open: warn: {why}.: " + help}
	for name, tc := range map[string]struct {
		hurt func(vault string) error
		text string
		says both
	}{
		"damaged":           {func(vault string) error { return os.Remove(filepath.Join(vault, "vault.key")) }, damagedStore, closed},
		"its disk is away":  {takeDiskAway, diskAway, closed},
		"no right to write": {func(vault string) error { return os.Chmod(vault, 0o500) }, noRightToWrite, unsaved},
		"only a key that is none": {func(vault string) error {
			return errors.Join(os.Remove(filepath.Join(vault, "tokens.enc")), os.WriteFile(filepath.Join(vault, "vault.key"), []byte("made up"), 0o600))
		}, damagedStore, unsaved},
		"hidden by a sandbox": {hideKeyStore, keptAway, both{hidden, hidden}},
	} {
		why, rest, _ := strings.Cut(tc.text, ". ")
		way, command := rest[:strings.LastIndex(rest, ": ")], rest[strings.LastIndex(rest, ": ")+2:]
		fill := strings.NewReplacer("{why}", why, "{way}", way, "{command}", command).Replace
		for state, want := range map[string]words{"without a service": tc.says.off, "while one runs": tc.says.on} {
			t.Run(name+" "+state, func(t *testing.T) {
				if name == "no right to write" && os.Geteuid() == 0 {
					t.Skip("root may write everywhere")
				}
				home := testHome(t)
				saveFixture(t, home)
				if err := keyStore(t, home).Put(oauth.TokenRecord{ServerID: "notion", UpstreamURL: "https://notion.example.com/mcp", AccessToken: "access"}); err != nil {
					t.Fatal(err)
				}
				if state == "while one runs" {
					realService(t, home)
				}
				vault := manifest.VaultDir(home)
				t.Cleanup(func() { _ = os.Chmod(vault, 0o700) })
				if err := tc.hurt(vault); err != nil {
					t.Fatal(err)
				}

				var got words
				for _, a := range decode[status.Snapshot](t, succeeds(t, "status --json")).Attention {
					if a.Code == "key_store_damaged" {
						got.attention = strings.Join([]string{a.Severity, a.Title, a.Detail, a.Command}, ": ")
					}
				}
				out, _ := captureRun(t, "doctor", "--json")
				for _, c := range decode[doctor.Report](t, out).Checks {
					switch line := strings.Join([]string{c.Status, c.Message, c.Remediation}, ": "); {
					case c.Name == "broker.health" && want.health != "":
						got.health = line
					case strings.HasPrefix(c.Name, "vault.") && c.Status != "ok":
						got.check += c.Name + ": " + line
					}
				}
				for _, line := range strings.Split(succeeds(t, "service status"), "\n") {
					if strings.Contains(line, "key store") {
						got.service = line
					}
				}
				if want := (words{fill(want.attention), fill(want.check), fill(want.health), fill(want.service)}); got != want {
					t.Errorf("\ngot  %+q\nwant %+q", got, want)
				}
			})
		}
	}
}

// In a sandbox, a sound key store looked damaged, and the command that should help moved all sign-ins away.
func TestKeyStoreBehindASandbox(t *testing.T) {
	const tool = "/usr/bin/sandbox-exec"
	if err := exec.Command(tool, "-p", "(version 1)(allow default)", "/usr/bin/true").Run(); err != nil {
		t.Skip("nothing can start a sandbox here:", err)
	}
	home := testHome(t)
	saveFixture(t, home)
	if err := keyStore(t, home).PutHeader(onboard.HeaderRef("sentry", "X-Api-Key"), "https://sentry.example.com/mcp", "private-value"); err != nil {
		t.Fatal(err)
	}
	realService(t, home)
	const (
		noLook  = `(deny file-read* (subpath "{vault}"))`
		noFile  = `(deny file-read-data (subpath "{vault}"))`
		noWrite = `(deny file-write* (subpath "{vault}"))`
		noNet   = `(deny network*)`
		cannot  = "MCPScope cannot tell whether a new service could start, so nothing was changed. "
		fine    = "\n  ! linear is signed out\n" // and nothing else
		runs    = "The service is running, but it is not installed."
	)
	for _, tc := range []struct{ rules, line, want string }{
		{noLook, "status", fine},
		{noLook, "service status", runs},
		{noLook, "service restart", cannot + keptAway},
		{noLook, "vault clear-headers sentry", "MCPScope cannot open its encrypted key store, so nothing changed: " + keptAway},
		{noLook, "onboard --dry-run", "nothing was imported: " + keptAway},
		{noLook, "doctor", " key store       " + strings.Split(keptAway, ". ")[0] + ".\n"},
		{noFile, "status", fine},
		{noFile, "service restart", cannot + keptAway},
		{noWrite, "status", fine},
		{noWrite, "doctor", " key store       " + strings.Split(keptAway, ". ")[0] + ".\n"}, // the service can still save
		{noWrite, "service status", runs},
		{noWrite, "service restart", wouldMiss + keptAway},
		{noWrite, "vault clear-headers sentry", keptAway},
		{noLook + noNet, "status", "The MCPScope service cannot be asked from here"},
	} {
		inside := commandProcess(strings.Fields(tc.line)...)
		cmd := exec.Command(tool, append([]string{"-p", "(version 1)(allow default)" + strings.ReplaceAll(tc.rules, "{vault}", manifest.VaultDir(home))}, inside.Args...)...)
		cmd.Env = inside.Env
		raw, _ := cmd.CombinedOutput()
		out := string(raw)
		if !strings.Contains(out, tc.want) || strings.Contains(out, "mv ") || strings.Contains(out, "chmod") || strings.Contains(out, "damaged") ||
			strings.Contains(out, "key store") && !strings.Contains(tc.want, "key store") {
			t.Errorf("%s: %s\ngot  %s\nwant %s", tc.rules, tc.line, out, tc.want)
		}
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
