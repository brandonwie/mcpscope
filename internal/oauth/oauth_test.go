package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/failure"
)

func TestEncryptedStoreRoundTripAndURLBindingIsolation(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	err = st.Put(TokenRecord{
		ServerID:     "notion",
		UpstreamURL:  "https://mcp.notion.com/mcp",
		AccessToken:  "secret-access-token-123",
		RefreshToken: "secret-refresh-token-456",
		ExpiresAt:    time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Verify tokens.enc on disk is encrypted (never contains plaintext token!)
	raw, err := os.ReadFile(filepath.Join(dir, "vault", "tokens.enc"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret-access-token-123") {
		t.Fatal("tokens.enc must not store plaintext tokens")
	}

	// Also support existing state-dir overrides with a flat vault.
	for _, name := range []string{"tokens.enc", "vault.key"} {
		if err := os.Rename(filepath.Join(dir, "vault", name), filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	// Reload store from disk and verify exact URL binding isolation
	st2, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	rec, ok := st2.Get("notion", "https://mcp.notion.com/mcp/")
	if !ok || rec.AccessToken != "secret-access-token-123" {
		t.Fatalf("expected canonical URL match, got ok=%v rec=%+v", ok, rec)
	}
	if _, leaked := st2.Get("notion", "https://evil.example/mcp"); leaked {
		t.Fatal("token leaked across different upstream URL!")
	}
}

func TestSingleflightRefreshAndPKCEFlow(t *testing.T) {
	var refreshCalls atomic.Int32
	var srvURL string
	as := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource/mcp":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"resource":              srvURL + "/mcp",
				"authorization_servers": []string{srvURL},
			})
		case "/.well-known/oauth-authorization-server":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 srvURL,
				"authorization_endpoint": srvURL + "/authorize",
				"token_endpoint":         srvURL + "/token",
				"registration_endpoint":  srvURL + "/register",
			})
		case "/register":
			_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "dyn-client-1"})
		case "/token":
			_ = r.ParseForm()
			if r.Form.Get("grant_type") == "refresh_token" {
				refreshCalls.Add(1)
				time.Sleep(50 * time.Millisecond) // allow concurrent callers to coalesce
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "rotated-access-2",
					"refresh_token": "rotated-refresh-2",
					"expires_in":    3600,
				})
				return
			}
			if r.Form.Get("code") == "good-code" && r.Form.Get("code_verifier") != "" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "initial-access-1",
					"refresh_token": "initial-refresh-1",
					"expires_in":    3600,
				})
				return
			}
			http.Error(w, "bad grant", http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer as.Close()
	srvURL = as.URL

	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(st)
	doneAuth := make(chan string, 1)
	mgr.OnAuthReady = func(id string) { doneAuth <- id }

	// 1. Full PKCE + DCR login round-trip (noBrowser=true)
	res, err := mgr.StartLogin(context.Background(), "demo", srvURL+"/mcp", true)
	if err != nil {
		t.Fatalf("StartLogin failed: %v", err)
	}
	if res.BrowserOpened {
		t.Fatal("expected BrowserOpened=false when noBrowser=true")
	}
	au, _ := url.Parse(res.AuthURL)
	state := au.Query().Get("state")
	if au.Query().Get("code_challenge_method") != "S256" || state == "" {
		t.Fatalf("missing PKCE/state in auth_url: %s", res.AuthURL)
	}

	// Simulate browser redirect back to ephemeral loopback callback
	cbResp, err := http.Get(res.RedirectURI + "?code=good-code&state=" + url.QueryEscape(state))
	if err != nil || cbResp.StatusCode != 200 {
		t.Fatalf("callback failed: err=%v resp=%v", err, cbResp)
	}
	_ = cbResp.Body.Close()

	select {
	case id := <-doneAuth:
		if id != "demo" {
			t.Fatalf("unexpected OnAuthReady id %q", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for OnAuthReady")
	}

	// 2. Singleflight refresh: force expiration and spawn 8 concurrent token requests -> MUST make ONLY 1 refresh call!
	rec, _ := st.Get("demo", srvURL+"/mcp")
	rec.ExpiresAt = time.Now().Add(-time.Minute)
	_ = st.Put(rec)

	var wg sync.WaitGroup
	tokens := make([]string, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			tok, err := mgr.GetValidToken(context.Background(), "demo", srvURL+"/mcp", false)
			if err != nil {
				t.Errorf("goroutine %d error: %v", idx, err)
				return
			}
			tokens[idx] = tok
		}(i)
	}
	wg.Wait()

	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 singleflight refresh call across 8 goroutines, got %d", got)
	}
	for i, tok := range tokens {
		if tok != "rotated-access-2" {
			t.Errorf("goroutine %d got token %q, want rotated-access-2", i, tok)
		}
	}
}

func TestStaticPublicClientPKCEWithoutDCR(t *testing.T) {
	var srvURL string
	as := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"resource":              srvURL,
				"authorization_servers": []string{srvURL},
				"scopes_supported":      []string{"channels:read", "chat:write"},
			})
		case "/.well-known/oauth-authorization-server":
			// Intentionally NO registration_endpoint (Slack-style static public PKCE OAuth server).
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 srvURL,
				"authorization_endpoint": srvURL + "/oauth/v2_user/authorize",
				"token_endpoint":         srvURL + "/api/oauth.v2.user.access",
			})
		case "/api/oauth.v2.user.access":
			_ = r.ParseForm()
			if r.Form.Get("client_id") != "12345.67890" {
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_client_id"})
				return
			}
			if r.Form.Get("code") != "slack-code-ok" || r.Form.Get("code_verifier") == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_code"})
				return
			}
			// Slack user token response: ok=true, flat access_token, no expires_in.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":           true,
				"access_token": "xoxp-static-pkce-token",
				"token_type":   "Bearer",
				"scope":        "channels:read chat:write",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer as.Close()
	srvURL = as.URL

	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(st)

	// Without static client_id, server without registration_endpoint must fail cleanly.
	if _, err := mgr.StartLogin(context.Background(), "slack", srvURL+"/mcp", true); err == nil {
		t.Fatal("expected error when registration_endpoint is missing and no static client_id is set")
	}

	// With static client_id, PKCE login succeeds without calling DCR!
	doneAuth := make(chan string, 1)
	mgr.OnAuthReady = func(id string) { doneAuth <- id }

	res, err := mgr.StartLoginWithOptions(context.Background(), "slack", srvURL+"/mcp", LoginOptions{
		NoBrowser: true,
		ClientID:  "12345.67890",
	})
	if err != nil {
		t.Fatalf("static StartLoginWithOptions failed: %v", err)
	}
	if !strings.HasPrefix(res.RedirectURI, "http://localhost:") || !strings.HasSuffix(res.RedirectURI, "/callback") {
		t.Fatalf("unexpected static redirect URI: %s", res.RedirectURI)
	}
	au, _ := url.Parse(res.AuthURL)
	if au.Query().Get("client_id") != "12345.67890" {
		t.Fatalf("expected static client_id in auth_url, got %s", res.AuthURL)
	}
	state := au.Query().Get("state")

	// Deliver browser callback using 127.0.0.1 to the bound callback server.
	cbURL := strings.Replace(res.RedirectURI, "http://localhost:", "http://127.0.0.1:", 1)
	cbResp, err := http.Get(cbURL + "?code=slack-code-ok&state=" + url.QueryEscape(state))
	if err != nil || cbResp.StatusCode != 200 {
		t.Fatalf("static callback failed: err=%v resp=%v", err, cbResp)
	}
	_ = cbResp.Body.Close()

	select {
	case id := <-doneAuth:
		if id != "slack" {
			t.Fatalf("unexpected OnAuthReady id %q", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for static OnAuthReady")
	}

	tok, err := mgr.GetValidToken(context.Background(), "slack", srvURL+"/mcp", false)
	if err != nil || tok != "xoxp-static-pkce-token" {
		t.Fatalf("expected stored static PKCE token, got tok=%q err=%v", tok, err)
	}
}

func TestStoreReloadsExternallyMigratedTokensWithoutClobbering(t *testing.T) {
	dir := t.TempDir()
	// Live daemon opens empty store before migration.
	live, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	// External process (e.g. migrate-home) writes tokens into the same vault dir.
	ext, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := ext.Put(TokenRecord{ServerID: "notion", UpstreamURL: "https://mcp.notion.com/mcp", AccessToken: "migrated-tok"}); err != nil {
		t.Fatal(err)
	}
	// Live store MUST immediately observe the externally written token on Get!
	got, ok := live.Get("notion", "https://mcp.notion.com/mcp")
	if !ok || got.AccessToken != "migrated-tok" {
		t.Fatalf("expected live store to reload migrated token, got ok=%v rec=%+v", ok, got)
	}
	// Writing a different server from the live store MUST NOT clobber the migrated token!
	if err := live.Put(TokenRecord{ServerID: "slack", UpstreamURL: "https://mcp.slack.com/mcp", AccessToken: "slack-tok"}); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r1, ok := reloaded.Get("notion", "https://mcp.notion.com/mcp"); !ok || r1.AccessToken != "migrated-tok" {
		t.Fatalf("migrated token was clobbered: ok=%v rec=%+v", ok, r1)
	}
	if r2, ok := reloaded.Get("slack", "https://mcp.slack.com/mcp"); !ok || r2.AccessToken != "slack-tok" {
		t.Fatalf("new token missing: ok=%v rec=%+v", ok, r2)
	}
}

// Two requests see that the token has expired. The second one gets its turn when the first has
// already used the refresh token, which many servers accept only once.
func TestRefreshTokenIsSentOnce(t *testing.T) {
	var asked atomic.Int32
	tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "access-2", "refresh_token": "refresh-2", "expires_in": 3600})
	}))
	defer tokens.Close()
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	expired := TokenRecord{ServerID: "notion", UpstreamURL: "https://notion.invalid/mcp", AccessToken: "access-1", RefreshToken: "refresh-1",
		ClientID: "client", TokenEndpoint: tokens.URL, ExpiresAt: time.Now().Add(-time.Hour)}
	if err := st.Put(expired); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if token, err := NewManager(st).refresh(context.Background(), expired); err != nil || token != "access-2" {
			t.Errorf("got %q %v", token, err)
		}
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("the token server got the refresh token %d times", n)
	}
}

// The token server can refuse the old tokens after somebody signed out or in again. That says
// nothing about the sign-in that the vault holds by then.
func TestRefusalOfOldTokens(t *testing.T) {
	old := TokenRecord{ServerID: "notion", UpstreamURL: "https://notion.invalid/mcp", AccessToken: "access-1", RefreshToken: "refresh-1", ClientID: "client"}
	another := old
	another.AccessToken, another.RefreshToken = "another", "another-refresh"
	for name, tc := range map[string]struct {
		act  func(*Store) error
		want error
	}{
		"the same sign-in": {func(*Store) error { return nil }, ErrAuthRequired},
		"sign-out":         {func(st *Store) error { return st.Delete(old.ServerID, old.UpstreamURL) }, ErrAccountChanged},
		"new sign-in":      {func(st *Store) error { return st.Put(another) }, ErrAccountChanged},
	} {
		t.Run(name, func(t *testing.T) {
			st, err := NewStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := tc.act(st); err != nil {
					t.Error(err)
				}
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			}))
			defer tokens.Close()
			rec := old
			rec.TokenEndpoint = tokens.URL
			if err := st.Put(rec); err != nil {
				t.Fatal(err)
			}
			if _, err := NewManager(st).refresh(context.Background(), rec); !errors.Is(err, tc.want) {
				t.Errorf("got %v, want %v", err, tc.want)
			}
		})
	}
}

// The tokens of an answer come only once. So nothing odd that stands next to them may cost them, and
// many token servers write the seconds in their own way.
func TestOddTokenAnswers(t *testing.T) {
	const hour, century = time.Hour, 100 * 365 * 24 * time.Hour
	var answer string
	tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(answer)) }))
	defer tokens.Close()
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for rest, want := range map[string]time.Duration{
		`"expires_in":3600`: hour, `"expires_in":3600.0`: hour, `"expires_in":3.6e3`: hour, `"expires_in":"3600"`: hour, `"expires_in":" 3600.0 "`: hour,
		`"expires_in":9223372036854775807`: century, `"expires_in":1e300`: century, `"expires_in":"99999999999999999999"`: century, `"expires_in":"Infinity"`: century,
		`"expires_in":0`: 0, `"expires_in":-5`: 0, `"expires_in":null`: 0, `"expires_in":""`: 0, `"expires_in":"soon"`: 0, `"expires_in":[]`: 0, `"expires_in":{}`: 0, `"expires_in":true`: 0, `"expires_in":"NaN"`: 0,
		`"scope":["read","write"],"expires_in":3600`: hour, `"token_type":5,"expires_in":"3600"`: hour, `"error":{}`: 0,
	} {
		for _, form := range []string{`{"access_token":"access-1","refresh_token":"refresh-1",%s}`, `{"ok":true,"authed_user":{"access_token":"access-1","refresh_token":"refresh-1",%s}}`} {
			answer = fmt.Sprintf(form, rest)
			started := time.Now()
			got, err := NewManager(st).postTokenForm(context.Background(), tokens.URL, url.Values{})
			if err != nil || got.AccessToken != "access-1" || got.RefreshToken != "refresh-1" {
				t.Errorf("%s: %v", answer, err)
				continue
			}
			end := got.expiry()
			if want == 0 && !end.IsZero() || want > 0 && (end.Before(started.Add(want)) || end.After(time.Now().Add(want))) {
				t.Errorf("%s ends %s, want after %s", answer, end, want)
			}
		}
	}
	for text, want := range map[string]string{
		`<html>`: "parse token response", `{"access_token":5}`: "missing access_token", `["access-1"]`: "missing access_token",
		`{"ok":false,"error":"invalid_grant","expires_in":"soon"}`: "invalid_grant",
	} {
		answer = text
		if _, err := NewManager(st).postTokenForm(context.Background(), tokens.URL, url.Values{}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", text, err, want)
		}
	}
}

// A connection that breaks says nothing about the sign-in. A whole answer counts all the same.
func TestTokenAnswerThatBreaksOff(t *testing.T) {
	for answer, works := range map[string]bool{`{"access_token":"acc`: false, `{"access_token":"access-1","refresh_token":"refresh-1"}`: true} {
		tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "1000")
			_, _ = w.Write([]byte(answer))
		}))
		st := signedIn(t, tokens.URL)
		token, err := NewManager(st).GetValidToken(context.Background(), "notion", notionURL, false)
		tokens.Close()
		if works && (err != nil || token != "access-1") {
			t.Errorf("all of the answer came, but %v", err)
		}
		if !works && (err == nil || failure.Server{Name: "notion"}.Explain(err.Error()).Cause != "notion closed the connection") {
			t.Errorf("half of the answer came, and the error is %v", err)
		}
	}
}
