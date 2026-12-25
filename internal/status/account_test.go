package status

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

// T28: a pause hides the account in oauth_status. A pause and a restart also make the service
// forget the error that says that the server refused a sign-in, and the vault still has its token.
func TestAccountStatus(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ ID json.RawMessage }
		_ = json.NewDecoder(r.Body).Decode(&req)
		if r.Header.Get("Authorization") != "Bearer good" && r.Header.Get("X-Api-Key") != "good" && r.URL.Path != "/deepwiki" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[]}}`, req.ID)
	}))
	defer upstream.Close()

	const ref = manifest.VaultedHeaderPrefix
	key := func(name string) manifest.ServerConfig {
		return manifest.ServerConfig{Transport: "http", URL: upstream.URL + "/" + name, AuthTier: "vaulted_header", Headers: map[string]string{"X-Api-Key": ref + name}}
	}
	account := func(name string) manifest.ServerConfig {
		return manifest.ServerConfig{Transport: "http", URL: upstream.URL + "/" + name, BrokerID: name + "-id"}
	}
	m := &manifest.Manifest{Servers: map[string]manifest.ServerConfig{
		"github": account("github"), "linear": account("linear"), "notion": account("notion"), "sentry": key("sentry"), "figma": key("figma"),
		"deepwiki": account("deepwiki"),
	}}
	want := map[string]string{
		"github": "authenticated", "linear": "sign_in_required", "notion": "sign_in_required", "sentry": "vaulted_header", "figma": "header_missing",
		"deepwiki": "none", // it needs no sign-in
	}
	home, path := fixture(t, m)
	vault, err := oauth.NewStore(home)
	if err != nil {
		t.Fatal(err)
	}
	signIn := func(name, token string) {
		t.Helper()
		if err := vault.Put(oauth.TokenRecord{ServerID: name + "-id", UpstreamURL: m.Servers[name].URL, AccessToken: token, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	signIn("github", "good")
	signIn("notion", "old") // the vault cannot tell that notion does not accept it any more
	if err := vault.PutHeader(ref+"sentry", m.Servers["sentry"].URL, "good"); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	client, err := broker.NewClient(m.Broker)
	if err != nil {
		t.Fatal(err)
	}
	check := func(when string, paused bool) {
		t.Helper()
		s := collect(t, path)
		for name, state := range want {
			oauthStatus := state
			if paused {
				oauthStatus = "disabled"
			}
			if row := s.server(name); row.AccountStatus != state || row.OAuthStatus != oauthStatus || row.Killed != paused {
				t.Errorf("%s, %s: account_status %q, oauth_status %q, killed %v; want %q and %q", when, name, row.AccountStatus, row.OAuthStatus, row.Killed, state, oauthStatus)
			}
		}
	}
	d := startDaemon(t, home, path)
	asked := func() bool {
		s := collect(t, path)
		return s.server("notion").LastError != "" && s.server("deepwiki").OAuthStatus == "none"
	}
	for deadline := time.Now().Add(10 * time.Second); !asked(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the service did not ask notion and deepwiki")
		}
	}
	check("at work", false)
	for name := range want {
		if err := client.DisableServer(ctx, m.Servers[name].EffectiveBrokerID(name)); err != nil {
			t.Fatal(err)
		}
	}
	check("paused", true)
	if err := d.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if row := collect(t, path).server("notion"); row.AccountStatus != "daemon_offline" || !row.Killed {
		t.Errorf("without the service: %+v", row)
	}
	startDaemon(t, home, path)
	check("paused, after a restart", true)
	if err := client.EnableServer(ctx, "notion-id"); err != nil {
		t.Fatal(err)
	}
	if row := collect(t, path).server("notion"); row.AccountStatus != "sign_in_required" || row.OAuthStatus != "sign_in_required" {
		t.Errorf("after the pause, before a request: %+v", row)
	}
	if err := client.DisableServer(ctx, "notion-id"); err != nil {
		t.Fatal(err)
	}
	signIn("notion", "good")
	want["notion"] = "authenticated"
	check("signed in again during the pause", true)
}

// A service of version 0.3 says only whether a paused server has an account or a key.
func TestAccountOfAPausedServerInAnOldService(t *testing.T) {
	for _, tc := range []struct {
		tier     string
		signedIn bool
		want     string
	}{
		{"broker", true, "authenticated"},
		{"broker", false, "sign_in_required"},
		{"vaulted_header", true, "vaulted_header"},
		{"vaulted_header", false, "header_missing"},
	} {
		if got := accountState(broker.ServerStatus{OAuthStatus: "disabled", Authenticated: tc.signedIn}, tc.tier, false); got != tc.want {
			t.Errorf("%s, %v: got %q, want %q", tc.tier, tc.signedIn, got, tc.want)
		}
	}
}
