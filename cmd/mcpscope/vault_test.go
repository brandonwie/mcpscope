package main

import (
	"reflect"
	"strings"
	"testing"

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

// Agents reach a server through the gateway only when MCPScope has its key. So the key stays as long as
// the settings need it.
func TestAKeyThatTheGatewayNeeds(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	t.Setenv("KEY", "private-value")
	succeeds(t, "vault set-header github X-Api-Key --from-env KEY")
	succeeds(t, "toggle web-app github on --exposure gateway")
	succeeds(t, "toggle docs-site github off --exposure gateway")
	const first, second = "mcpscope toggle docs-site github off --exposure native", "mcpscope toggle web-app github on --exposure native"
	refuses(t, "vault clear-headers github", "agents reach github through the gateway", "\n  "+first+"\n  "+second)
	if !hasKey(keyStore(t, home), readManifest(t, path).Servers["github"]) {
		t.Fatal("the key is gone, and the server still needs it")
	}
	for _, line := range []string{first, second, "mcpscope vault clear-headers github"} {
		succeeds(t, strings.TrimPrefix(line, "mcpscope "))
	}
	if srv := readManifest(t, path).Servers["github"]; srv.AuthTier != "vendor_managed" || len(srv.Headers) != 0 {
		t.Errorf("without the key: %+v", srv)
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
	succeeds(t, "vault clear-headers github", "Each agent connects to it by itself again", "mcpscope render")
	if after := readManifest(t, path).Servers["github"]; !reflect.DeepEqual(after, before) {
		t.Errorf("without the key: %+v, want %+v", after, before)
	}
}
