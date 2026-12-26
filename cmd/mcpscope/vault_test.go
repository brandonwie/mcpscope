package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/onboard"
)

func keyStore(t *testing.T, home string) *oauth.Store {
	t.Helper()
	store, err := oauth.NewStore(home)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestVaultLooksBeforeItAsksForTheKey(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	refuses(t, "vault set-header notio X-Key --from-env NOPE", `Did you mean "notion"?`)
	refuses(t, "vault set-header playwright X-Key --from-env NOPE", "runs on this computer")
	refuses(t, "vault set-header sentry Host --from-env NOPE", "belongs to the protocol")
	refuses(t, "vault set-header sentry X-Key --from-env NOPE", "NOPE is not set")

	// A key does not belong into the command line. The error says so and does not repeat it.
	const key = "ghp" + "_1234567890abcdefghij1234567890" // made up, and in two parts for the scanners
	for line, want := range map[string]string{
		"vault set-header sentry X-Key " + key:                   "there is a word too much. The key does not belong into the command: --value-stdin asks for it",
		"vault set-header sentry X-Key --value-stdin=" + key:     "--value-stdin takes no value",
		"vault set-header sentry " + key + " --value-stdin":      "set-header takes only the name of the header, such as X-Api-Key",
		"vault set-header sentry X-Key=" + key + " --from-env X": "set-header takes only the name of the header, such as X-Api-Key",
	} {
		refuses(t, line, want)
		if _, err := captureRun(t, strings.Fields(line)...); err == nil || strings.Contains(err.Error(), key) {
			t.Errorf("%s repeats the key: %v", line, err)
		}
	}
}

// An unset variable leaves only blanks, or only the word in front of the key. That is no key, and it takes the place of
// no good one.
func TestAKeyThatIsNone(t *testing.T) {
	home := testHome(t)
	url, ref := readManifest(t, saveFixture(t, home)).Servers["sentry"].URL, onboard.HeaderRef("sentry", "Authorization")
	if err := keyStore(t, home).PutHeader(ref, url, "Bearer private-value"); err != nil {
		t.Fatal(err)
	}
	const blank = "the key must be one line that is not empty"
	for key, want := range map[string]string{
		"": blank, " ": blank, "\t \t": blank, "\u00a0": blank, "private\nvalue": blank,
		"Bearer ": "there is no key behind the word Bearer", "bearer": "behind the word bearer", "Basic ": "behind the word Basic", "token\t": "behind the word token",
	} {
		t.Setenv("KEY", key)
		refuses(t, "vault set-header sentry Authorization --from-env KEY", want)
		for _, end := range []string{"\n", "\r\n"} {
			input(t, key+end)
			refuses(t, "vault set-header sentry Authorization --value-stdin", want)
		}
		input(t, key+"\n")
		refuses(t, "add figma https://figma.example.com/mcp --key-header Authorization --value-stdin", want)
	}
	if key, _ := keyStore(t, home).GetHeader(ref, url); key != "Bearer private-value" {
		t.Errorf("the stored key is now %q", key)
	}
	input(t, " Bearer another-value \n") // blanks around a key do no harm, and they can belong to it
	succeeds(t, "vault set-header sentry Authorization --value-stdin")
	if key, _ := keyStore(t, home).GetHeader(ref, url); key != " Bearer another-value " {
		t.Errorf("the stored key is %q", key)
	}
}

// A key takes the place of a sign-in only when a person accepts that. Without the key, the server
// is as it was.
func TestAKeyInPlaceOfASignIn(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Setenv("KEY", "private-value")
	m := readManifest(t, path)
	before := m.Servers["linear"]
	before.OAuth = &manifest.OAuthConfig{ClientID: "client-of-the-team"}
	m.Servers["linear"] = before
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	if err := keyStore(t, home).Put(oauth.TokenRecord{ServerID: "linear-team", UpstreamURL: before.URL, AccessToken: "access"}); err != nil {
		t.Fatal(err)
	}
	refuses(t, "vault set-header linear X-Api-Key --from-env KEY", "linear uses a sign-in", "--confirm sign-in")
	succeeds(t, "vault set-header linear X-Api-Key --from-env KEY --confirm sign-in", "Agents use it from now on.")
	succeeds(t, "vault set-header linear X-Org-Key --from-env KEY") // it has a key already
	if srv := readManifest(t, path).Servers["linear"]; srv.AuthTier != "vaulted_header" || len(srv.Headers) != 2 {
		t.Errorf("with two keys: %+v", srv)
	}
	succeeds(t, "vault clear-headers linear", "It uses your sign-in again.")
	if after := readManifest(t, path).Servers["linear"]; !reflect.DeepEqual(after, before) {
		t.Errorf("without the keys: %+v, want %+v", after, before)
	}
	succeeds(t, "vault clear-headers linear", "linear has no stored key.")
}

// Version 0.3 does not know before_key, so each switch there drops it from the settings. After the return, nothing said any
// more how the server knew its user before the key, not even clear-headers --sign-in.
func TestAKeyInPlaceOfASignInAfterVersion03(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Setenv("KEY", "private-value")
	saved := func(srv manifest.ServerConfig) {
		t.Helper()
		m := readManifest(t, path)
		m.Servers["linear"] = srv
		if err := manifest.Save(path, m); err != nil {
			t.Fatal(err)
		}
	}
	asVersion03 := func() {
		t.Helper()
		srv := readManifest(t, path).Servers["linear"]
		if srv.BeforeKey == nil {
			t.Fatal("the settings do not say what was there before the key")
		}
		srv.BeforeKey = nil
		saved(srv)
	}
	before := readManifest(t, path).Servers["linear"]
	before.OAuth = &manifest.OAuthConfig{ClientID: "client-of-the-team", CallbackPort: 27771, Scopes: []string{"read"}}
	saved(before)
	succeeds(t, "vault set-header linear X-Api-Key --from-env KEY --confirm sign-in")
	asVersion03()
	succeeds(t, "vault set-header linear X-Api-Key --from-env KEY") // it still knows what the first key replaced
	asVersion03()
	succeeds(t, "vault clear-headers linear", "Removed the stored keys of linear. If it needs a sign-in: mcpscope login linear")
	if after := readManifest(t, path).Servers["linear"]; !reflect.DeepEqual(after, before) {
		t.Errorf("without the key: %+v, want %+v", after, before)
	}

	// A new server in its place came with its key, so it has nothing from before that.
	succeeds(t, "vault set-header linear X-Api-Key --from-env KEY --confirm sign-in")
	succeeds(t, "remove linear")
	input(t, "private-value\n")
	succeeds(t, "add linear "+before.URL+" --key-header X-Api-Key --value-stdin")
	succeeds(t, "vault clear-headers linear", "It needs a new one: ")
	if after := readManifest(t, path).Servers["linear"]; after.EffectiveAuthTier() != "vaulted_header" || after.OAuth != nil {
		t.Errorf("the new server without its key: %+v", after)
	}
}

// Agents use a new key only where the server is on, and not during a pause.
func TestWhoUsesANewKey(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Setenv("KEY", "private-value")
	const line, stored = "vault set-header sentry X-Api-Key --from-env KEY", "Stored the X-Api-Key header of sentry in the encrypted vault. "
	turnOn := func(repo manifest.RepoConfig) {
		t.Helper()
		m := readManifest(t, path)
		repo.Path, repo.Servers = "$HOME/web-app", map[string]manifest.ServerToggle{"sentry": {Enabled: true}}
		m.Repos = map[string]manifest.RepoConfig{"web-app": repo}
		if err := manifest.Save(path, m); err != nil {
			t.Fatal(err)
		}
	}
	says := func(words string) {
		t.Helper()
		if out := succeeds(t, line); out != stored+words+"\n" {
			t.Errorf("printed %q, want %q", out, words)
		}
	}
	says("Turn it on in a repository with: mcpscope on sentry")
	turnOn(manifest.RepoConfig{}) // read-only, so its agents do not use MCPScope
	says("Turn it on in a repository with: mcpscope on sentry")
	turnOn(manifest.RepoConfig{Vendors: []string{"claude"}})
	says("Agents use it from now on.")
	kills := filepath.Join(home, "state", "kills.json")
	if err := errors.Join(os.MkdirAll(filepath.Dir(kills), 0o700), os.WriteFile(kills, []byte(`{"sentry":true}`), 0o600)); err != nil {
		t.Fatal(err)
	}
	says("It is paused everywhere. Allow it again with: mcpscope resume sentry")
}

func TestClearTheKeysOfAKeyServer(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Setenv("KEY", "private-value")
	before := readManifest(t, path).Servers["sentry"]
	succeeds(t, "vault set-header sentry X-Api-Key --from-env KEY", "mcpscope on sentry") // it is off everywhere
	succeeds(t, "vault set-header sentry X-Org-Key --from-env KEY")
	succeeds(t, "vault clear-headers sentry", "It needs a new one: mcpscope vault set-header sentry X-Api-Key --value-stdin\n",
		"\nIf it has a sign-in page, use that instead: mcpscope vault clear-headers sentry --sign-in\n")
	// The server still says which key it needs, and it does not ask for one that only a command added.
	if after := readManifest(t, path).Servers["sentry"]; !reflect.DeepEqual(after, before) {
		t.Errorf("without the keys: %+v, want %+v", after, before)
	}
	if _, stored := keyStore(t, home).GetHeader(onboard.HeaderRef("sentry", "X-Api-Key"), before.URL); stored {
		t.Error("the key is still there")
	}
	succeeds(t, "vault clear-headers sentry", "sentry has no stored key.")
	succeeds(t, "vault clear-headers sentry --sign-in", "sentry had no stored key. If it needs a sign-in: mcpscope login sentry")
	if after := readManifest(t, path).Servers["sentry"]; after.EffectiveAuthTier() != "broker" || len(after.Headers) != 0 {
		t.Errorf("with a sign-in: %+v", after)
	}
}

// A server that came with a key has nothing from before it. After a second key its settings still say
// that it needs both.
func TestClearTheKeysOfAServerThatCameWithOne(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Setenv("KEY", "private-value")
	url := readManifest(t, path).Servers["sentry"].URL
	if err := keyStore(t, home).PutHeader(onboard.HeaderRef("sentry", "X-Api-Key"), url, "private-value"); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "vault set-header sentry X-Org-Key --from-env KEY")
	succeeds(t, "vault clear-headers sentry", "It needs new ones:\n  mcpscope vault set-header sentry X-Api-Key --value-stdin\n  mcpscope vault set-header sentry X-Org-Key --value-stdin\nIf it has")
	if srv := readManifest(t, path).Servers["sentry"]; len(srv.Headers) != 2 || srv.BeforeKey != nil || hasKey(keyStore(t, home), srv) {
		t.Errorf("without the keys: %+v", srv)
	}
}

// The settings and the keys are in two files. When one of them cannot change, the other one stays as it is.
func TestTheSettingsAndTheKeysChangeTogether(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Setenv("KEY", "another-value")
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	writeFile(t, filepath.Join(home, ".claude.json"), `{"mcpServers":{"figma":{"url":"https://figma.example.com/mcp","headers":{"X-Api-Key":"private-value"}}}}`)
	if err := keyStore(t, home).PutHeader(onboard.HeaderRef("sentry", "X-Api-Key"), "https://sentry.example.com/mcp", "private-value"); err != nil {
		t.Fatal(err)
	}
	keys := func() (found []string) {
		store := keyStore(t, home)
		for _, name := range []string{"figma", "notion", "sentry"} {
			key, _ := store.GetHeader(onboard.HeaderRef(name, "X-Api-Key"), "https://"+name+".example.com/mcp")
			found = append(found, key)
		}
		return found
	}
	before := keys()
	for _, folder := range []string{linkSettings(t, path), filepath.Join(home, "vault")} {
		restore := readOnly(t, folder)
		for _, line := range []string{
			"vault set-header sentry X-Api-Key --from-env KEY",
			"vault set-header notion X-Api-Key --from-env KEY",
			"vault clear-headers sentry --sign-in",
			"add figma https://figma.example.com/mcp --key-header X-Api-Key --value-stdin",
			"onboard --apply --vault-headers",
			"remove sentry",
		} {
			input(t, "another-value\n")
			refuses(t, line)
			if now := keys(); !slices.Equal(now, before) {
				t.Errorf("%s: without the right to write into %s, the keys changed from %q to %q", line, tilde(folder), before, now)
				before = now
			}
		}
		restore()
	}
}

// One key store can serve two settings files. Where a server has no key, clear-headers leaves the one of the other file
// alone.
func TestClearLeavesTheKeyOfOtherSettingsAlone(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	const url = "https://figma.example.com/mcp"
	second := " --manifest " + filepath.Join(home, "second", "manifest.json")
	input(t, "private-value\n")
	succeeds(t, "add figma "+url+" --key-header X-Api-Key --value-stdin")
	succeeds(t, "add figma "+url+second)
	succeeds(t, "vault clear-headers figma"+second, "figma has no stored key.")
	if key, _ := keyStore(t, home).GetHeader(onboard.HeaderRef("figma", "X-Api-Key"), url); key != "private-value" {
		t.Errorf("the key is now %q", key)
	}
	succeeds(t, "vault clear-headers figma", "Removed the stored keys of figma.")
}

// A run of clear-headers can end between the two files. The next one does the rest, so no key stays behind that the
// settings do not name.
func TestClearTheKeysHalfway(t *testing.T) {
	const line, url = "vault clear-headers sentry --sign-in", "https://sentry.example.com/mcp"
	for _, stuck := range []bool{false, true} {
		home := testHome(t)
		path, ref := saveFixture(t, home), onboard.HeaderRef("sentry", "X-Api-Key")
		if err := keyStore(t, home).PutHeader(ref, url, "private-value"); err != nil {
			t.Fatal(err)
		}
		folder, vault := linkSettings(t, path), filepath.Join(home, "vault")
		if stuck { // the settings cannot change, so the key has to come back
			readOnly(t, folder)
		}
		records, keyFile := filepath.Join(vault, "tokens.enc"), filepath.Join(vault, "vault.key")
		settings, full, key := readFile(t, path), readFile(t, records), readFile(t, keyFile)
		// The command reads the key file before each look into the key store and before each change of it. At a pipe, it
		// waits there for the test.
		pipe := func() {
			if err := errors.Join(syscall.Mkfifo(keyFile+".next", 0o600), os.Rename(keyFile+".next", keyFile)); err != nil {
				t.Fatal(err)
			}
		}
		pipe()
		command := launch(t, commandProcess(strings.Fields(line)...))
		for running, halfway := true, false; running && !halfway; {
			in, err := os.OpenFile(keyFile, os.O_WRONLY|syscall.O_NONBLOCK, 0)
			if errors.Is(err, syscall.ENXIO) { // it does not read now
				select {
				case <-command.ended:
					running = false
				case <-time.After(time.Millisecond):
				}
				continue
			} else if err != nil {
				t.Fatal(err)
			}
			if halfway = (readFile(t, records) == full) != (readFile(t, path) == settings); !halfway {
				pipe() // for the next look
			} else if stuck {
				readOnly(t, vault) // and the key cannot come back
			} else {
				_ = command.cmd.Process.Kill()
				<-command.ended
			}
			_, _ = in.WriteString(key)
			_ = in.Close()
		}
		code, said := command.exitCode(t), command.stderr.String()
		for _, want := range []string{"The stored keys of sentry are gone already, and they could not come back: ", "Run the command again"} {
			if stuck && (code != 1 || !strings.Contains(said, want)) {
				t.Errorf("exit %d, and it does not say %q:\n%s", code, want, said)
			}
		}
		if err := errors.Join(os.Chmod(folder, 0o700), os.Chmod(vault, 0o700), os.Remove(keyFile), os.WriteFile(keyFile, []byte(key), 0o600)); err != nil {
			t.Fatal(err)
		}
		out := succeeds(t, line)
		_, stored := keyStore(t, home).GetHeader(ref, url)
		if srv := readManifest(t, path).Servers["sentry"]; stored || srv.EffectiveAuthTier() != "broker" {
			t.Errorf("the next run said %q. The key is there: %v, and the settings have %+v", out, stored, srv)
		}
	}
}

// A person who writes the settings by hand can give two servers one key. The other server keeps it.
func TestAKeyOfTwoServers(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Setenv("KEY", "another-value")
	settings := readManifest(t, path)
	sentry, ref := settings.Servers["sentry"], onboard.HeaderRef("sentry", "X-Api-Key")
	settings.Servers["sentry-eu"] = sentry
	// has reports which of the two servers can use a key.
	has := func() (names []string) {
		for _, name := range []string{"sentry", "sentry-eu"} {
			if hasKey(keyStore(t, home), readManifest(t, path).Servers[name]) {
				names = append(names, name)
			}
		}
		return names
	}
	start := func() {
		t.Helper()
		if err := errors.Join(manifest.Save(path, settings), keyStore(t, home).PutHeader(ref, sentry.URL, "private-value")); err != nil {
			t.Fatal(err)
		}
	}
	both, other := []string{"sentry", "sentry-eu"}, []string{"sentry-eu"}

	start()
	refuses(t, "vault clear-headers sentry", "nothing changed, because sentry-eu uses the same stored key",
		"mcpscope vault set-header sentry-eu X-Api-Key --value-stdin", "mcpscope vault clear-headers sentry --sign-in")
	if now := has(); !slices.Equal(now, both) {
		t.Errorf("after a refusal, %v have a key", now)
	}
	succeeds(t, "vault clear-headers sentry --sign-in", "sentry does not use its stored key any more, but sentry-eu uses it. If it needs a sign-in: mcpscope login sentry")
	if now := has(); !slices.Equal(now, other) {
		t.Errorf("with a sign-in for sentry, %v have a key", now)
	}
	succeeds(t, "vault set-header sentry X-Api-Key --from-env KEY", "\nFrom now on, sentry-eu uses the new key too.\n")

	start()
	succeeds(t, "vault set-header sentry X-Org-Key --from-env KEY")
	succeeds(t, "vault clear-headers sentry --sign-in", "Removed the stored keys of sentry, but not the one that sentry-eu uses too. If it needs")
	if now := has(); !slices.Equal(now, other) || keyStore(t, home).Has(func(rec oauth.TokenRecord) bool { return rec.AccessToken == "another-value" }) {
		t.Errorf("after a key of its own, %v have a key, and that one is still there", now)
	}

	start()
	succeeds(t, "vault set-header sentry-eu X-Api-Key --from-env KEY", "Stored the X-Api-Key header of sentry-eu in the encrypted vault. ", "The old key stays, because sentry uses it too.")
	if now := has(); !slices.Equal(now, both) {
		t.Errorf("with a key of its own for sentry-eu, %v have a key", now)
	}
	succeeds(t, "vault clear-headers sentry", "Removed the stored keys of sentry. It needs a new one: ")
	if now := has(); !slices.Equal(now, other) {
		t.Errorf("after the end of the first key, %v have a key", now)
	}
}

// Only clear-headers takes keys away. A change without the name of a header is no other way to do that.
func TestAKeyWithoutAHeaderNameTakesNoKeyAway(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	sentry := readManifest(t, path).Servers["sentry"]
	if err := keyStore(t, home).PutHeader(onboard.HeaderRef("sentry", "X-Api-Key"), sentry.URL, "private-value"); err != nil {
		t.Fatal(err)
	}
	text, err := keyChange{path: path, state: home, server: "sentry"}.run("another-value")
	if err == nil || !hasKey(keyStore(t, home), sentry) {
		t.Errorf("it said %q (%v), and the key is there: %v", text, err, hasKey(keyStore(t, home), sentry))
	}
}

// An import from the agents stores a key too, but it has no settings to go back to.
func TestASignInInPlaceOfAnImportedKey(t *testing.T) {
	home := testHome(t)
	url, ref := readManifest(t, saveFixture(t, home)).Servers["sentry"].URL, onboard.HeaderRef("sentry", "X-Api-Key")
	if err := keyStore(t, home).PutHeader(ref, url, "private-value"); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "vault clear-headers sentry --sign-in", "Removed the stored keys of sentry. If it needs a sign-in: mcpscope login sentry")
	if _, stored := keyStore(t, home).GetHeader(ref, url); stored {
		t.Error("the key is still there")
	}
}

// With a key, a server that each agent used by itself goes through MCPScope, so the config files
// have to change.
func TestAKeyForAServerOfTheAgents(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Setenv("KEY", "private-value")
	m := readManifest(t, path)
	before := m.Servers["github"]
	m.Repos["web-app"].Servers["github"] = manifest.ServerToggle{Enabled: true}
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	succeeds(t, "vault set-header github X-Api-Key --from-env KEY", "Agents use it after: mcpscope render")
	succeeds(t, "toggle web-app github on --exposure gateway --no-render")
	succeeds(t, "vault clear-headers github", "Each agent connects to it by itself again", "mcpscope render")
	m = readManifest(t, path)
	if after := m.Servers["github"]; !reflect.DeepEqual(after, before) {
		t.Errorf("without the key: %+v, want %+v", after, before)
	}
	if toggle := m.Repos["web-app"].Servers["github"]; !toggle.Enabled || toggle.EffectiveExposure() != "native" {
		t.Errorf("without the key: %+v", toggle)
	}
}
