package oauth

import (
	"context"
	"encoding/json"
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
	raw, err := os.ReadFile(filepath.Join(dir, "tokens.enc"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret-access-token-123") {
		t.Fatal("tokens.enc must not store plaintext tokens")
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
