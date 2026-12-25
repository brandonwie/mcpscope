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

// clear-headers changes the settings first. A run that ends there leaves a key that only the key store knows, and the
// next run takes it away.
func TestClearAKeyThatNoSettingsName(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	url := func(name string) string { return "https://" + name + ".example.com/mcp" }
	type stored struct{ server, header, url string }
	others := []stored{{"notion-eu", "X-Api-Key", url("notion")}, {"notion", "X-Api-Key", "https://notion.example.org/mcp"}}
	for _, key := range append(others, stored{"notion", "X-Api-Key", url("notion")}, stored{"sentry", "X-Api-Key", url("sentry")}, stored{"sentry", "X-Org-Key", url("sentry")}) {
		if err := keyStore(t, home).PutHeader(onboard.HeaderRef(key.server, key.header), key.url, "private-value"); err != nil {
			t.Fatal(err)
		}
	}
	succeeds(t, "vault clear-headers notion", "Removed the stored keys of notion. If it needs a sign-in: mcpscope login notion")
	succeeds(t, "vault clear-headers notion", "notion has no stored key.")
	succeeds(t, "vault clear-headers sentry", "Removed the stored keys of sentry. It needs a new one: mcpscope vault set-header sentry X-Api-Key")
	keys := 0
	keyStore(t, home).Has(func(oauth.TokenRecord) bool { keys++; return false })
	for _, key := range others {
		if _, there := keyStore(t, home).GetHeader(onboard.HeaderRef(key.server, key.header), key.url); !there {
			t.Errorf("the key of %s for %s is gone", key.server, key.url)
		}
	}
	if keys != len(others) {
		t.Errorf("the key store still has %d keys, want %d", keys, len(others))
	}
}

// When the key cannot go and the settings cannot go back, the command says so. The next run does the rest.
func TestClearTheKeysHalfway(t *testing.T) {
	home := testHome(t)
	path, vault, ref := saveFixture(t, home), filepath.Join(home, "vault"), onboard.HeaderRef("sentry", "X-Api-Key")
	if err := keyStore(t, home).PutHeader(ref, "https://sentry.example.com/mcp", "private-value"); err != nil {
		t.Fatal(err)
	}
	folder, before := linkSettings(t, path), readFile(t, path)
	keyFile := filepath.Join(vault, "vault.key")
	key := readFile(t, keyFile)
	// The command reads this file before each look into the key store and before each change of it. At a pipe, it waits
	// there for the test.
	pipe := func() {
		if err := errors.Join(syscall.Mkfifo(keyFile+".next", 0o600), os.Rename(keyFile+".next", keyFile)); err != nil {
			t.Fatal(err)
		}
	}
	pipe()
	const line = "vault clear-headers sentry --sign-in"
	command := launch(t, commandProcess(strings.Fields(line)...))
	for changed := false; !changed; {
		in, err := os.OpenFile(keyFile, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if errors.Is(err, syscall.ENXIO) { // it does not read now
			select {
			case <-command.ended:
				t.Fatalf("it did not change the settings:\n%s", command.stderr.String())
			case <-time.After(time.Millisecond):
			}
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		if changed = readFile(t, path) != before; changed { // so the key comes next, and from here on nothing can change
			defer readOnly(t, folder)()
			defer readOnly(t, vault)()
		} else {
			pipe() // for the next look
		}
		if _, err := in.WriteString(key); errors.Join(err, in.Close()) != nil {
			t.Fatal(err)
		}
	}
	code, said := command.exitCode(t), command.stderr.String()
	for _, want := range []string{"the settings of sentry changed, but its key is still in the key store", "run the command again"} {
		if code != 1 || !strings.Contains(said, want) {
			t.Errorf("exit %d, and it does not say %q:\n%s", code, want, said)
		}
	}
	if srv := readManifest(t, path).Servers["sentry"]; srv.EffectiveAuthTier() != "broker" {
		t.Fatalf("the settings did not change: %+v", srv)
	}
	if err := errors.Join(os.Chmod(folder, 0o700), os.Chmod(vault, 0o700), os.Remove(keyFile), os.WriteFile(keyFile, []byte(key), 0o600)); err != nil {
		t.Fatal(err)
	}
	succeeds(t, line, "Removed the stored keys of sentry.")
	if _, stored := keyStore(t, home).GetHeader(ref, "https://sentry.example.com/mcp"); stored {
		t.Error("the key is still there")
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
