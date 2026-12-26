package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const notionURL = "https://notion.invalid/mcp"

// signedIn returns a store with a sign-in at notion that needs new tokens.
func signedIn(t *testing.T, tokenEndpoint string) *Store {
	t.Helper()
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Put(TokenRecord{ServerID: "notion", UpstreamURL: notionURL, AccessToken: "access-0", RefreshToken: "refresh-0",
		ClientID: "client", TokenEndpoint: tokenEndpoint, ExpiresAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	return st
}

// tokenServer accepts each refresh token once, as many services do. It calls meanwhile before it
// answers.
func tokenServer(t *testing.T, expiresIn any, meanwhile func()) string {
	t.Helper()
	var used atomic.Int32
	tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := used.Load()
		if r.FormValue("refresh_token") != fmt.Sprint("refresh-", n) || !used.CompareAndSwap(n, n+1) {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		meanwhile()
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": fmt.Sprint("access-", n+1), "refresh_token": fmt.Sprint("refresh-", n+1), "expires_in": expiresIn})
	}))
	t.Cleanup(tokens.Close)
	return tokens.URL
}

func renew(t *testing.T, st *Store, force bool, want string) {
	t.Helper()
	refused := ""
	if force {
		rec, _ := st.Get("notion", notionURL)
		refused = rec.AccessToken
	}
	if token, err := NewManager(st).GetValidToken(context.Background(), "notion", notionURL, refused); err != nil || token != want {
		t.Fatalf("got %q %v, want %q", token, err, want)
	}
	expect(t, st, want)
}

// expect looks at what st has for notion. An empty token means no sign-in.
func expect(t *testing.T, st *Store, want string) {
	t.Helper()
	if rec, ok := st.Get("notion", notionURL); rec.AccessToken != want || ok != (want != "") {
		t.Fatalf("the store has %q, want %q", rec.AccessToken, want)
	}
}

// save calls SaveRenewed and expects the servers.
func save(t *testing.T, st *Store, servers ...string) error {
	t.Helper()
	got, err := st.SaveRenewed()
	if !slices.Equal(got, servers) || st.Unsaved() != (err != nil) {
		t.Fatalf("saved %q (%v), want %q, and unsaved is %v", got, err, servers, st.Unsaved())
	}
	return err
}

// another is what another process sees.
func another(t *testing.T, st *Store) *Store {
	t.Helper()
	other, err := NewStore(filepath.Dir(st.dir))
	if err != nil {
		t.Fatal(err)
	}
	return other
}

// The token server accepts the old refresh token no more, so the new one must not get lost while
// another process has the lock.
func TestRenewedSignInWaitsForTheLock(t *testing.T) {
	st := signedIn(t, tokenServer(t, 3600, func() {}))
	release := holdLock(t, st)
	renew(t, st, false, "access-1")
	renew(t, st, true, "access-2") // of one that is not saved yet
	expect(t, another(t, st), "access-0")
	if err := save(t, st, "notion"); !errors.Is(err, ErrBusy) {
		t.Fatalf("saved without the lock: %v", err)
	}
	unsaved, _ := st.Get("notion", notionURL)
	release()
	if err := save(t, st, "notion"); err != nil {
		t.Fatal(err)
	}
	saved, _ := another(t, st).Get("notion", notionURL)
	if saved.RefreshToken != "refresh-2" || !saved.UpdatedAt.Equal(unsaved.UpdatedAt) {
		t.Errorf("the file has %s of %s, want refresh-2 of %s", saved.RefreshToken, saved.UpdatedAt, unsaved.UpdatedAt)
	}
	if err := save(t, st); err != nil {
		t.Errorf("nothing waits any more: %v", err)
	}
}

// The time of a sign-in tells one account from the next. New tokens do not move it, whether they are in the file or not, and a new
// sign-in does.
func TestTimeOfASignIn(t *testing.T) {
	st := signedIn(t, tokenServer(t, 3600, func() {}))
	since := func(st *Store) time.Time {
		rec, _ := st.Get("notion", notionURL)
		return rec.Since()
	}
	first := since(st)
	renew(t, st, false, "access-1")
	release := holdLock(t, st)
	renew(t, st, true, "access-2")
	if now := since(st); !now.Equal(first) {
		t.Errorf("before the new tokens are in the file, the sign-in is of %s, want %s", now, first)
	}
	release()
	if err := save(t, st, "notion"); err != nil {
		t.Fatal(err)
	}
	if now := since(another(t, st)); !now.Equal(first) {
		t.Errorf("then it is of %s, want %s", now, first)
	}
	// MCPScope 0.3 only knew the time of the last change.
	var last time.Time
	if err := st.WithWriteLock(func(w *Writer) error {
		key := BindingKey("notion", notionURL)
		rec := st.records[key]
		rec.SignedInAt, last = time.Time{}, rec.UpdatedAt
		st.records[key] = rec
		return st.saveLocked()
	}); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"access-3", "access-4"} {
		renew(t, st, true, token)
		if now := since(st); !now.Equal(last) {
			t.Errorf("an older sign-in is of %s, want %s", now, last)
		}
	}
	rec, _ := st.Get("notion", notionURL)
	if err := st.Put(rec); err != nil {
		t.Fatal(err)
	}
	if now := since(st); !now.After(last) {
		t.Errorf("a new sign-in is of %s, like the one before", now)
	}
}

// What a person does in another process counts more than a renewed sign-in that waits.
func TestChangesBeforeARenewedSignInIsSaved(t *testing.T) {
	for name, tc := range map[string]struct {
		act  func(*Store) error
		want string // the access token at the end
	}{
		"sign-out": {func(st *Store) error { return st.Delete("notion", notionURL) }, ""},
		"new sign-in": {func(st *Store) error {
			return st.Put(TokenRecord{ServerID: "notion", UpstreamURL: notionURL, AccessToken: "another", RefreshToken: "another-refresh"})
		}, "another"},
		"key of another server": {func(st *Store) error {
			return st.PutHeader("secret:/mcpscope/headers/sentry/key", notionURL, "key-1")
		}, "access-1"},
	} {
		t.Run(name, func(t *testing.T) {
			st := signedIn(t, tokenServer(t, 3600, func() {}))
			release := holdLock(t, st)
			renew(t, st, false, "access-1")
			release()
			if err := tc.act(another(t, st)); err != nil {
				t.Fatal(err)
			}
			expect(t, st, tc.want)
			if _, err := st.SaveRenewed(); err != nil || st.Unsaved() {
				t.Fatalf("still unsaved: %v", err)
			}
			expect(t, another(t, st), tc.want)
			if key, ok := another(t, st).GetHeader("secret:/mcpscope/headers/sentry/key", notionURL); ok != (tc.want == "access-1") {
				t.Errorf("the key of the other server is %q", key)
			}
		})
	}
}

// A store that cannot be read or written for a while is no reason to lose the new tokens either.
func TestRenewedSignInSurvivesABrokenStore(t *testing.T) {
	var st *Store
	st = signedIn(t, tokenServer(t, 3600, func() {
		if err := os.Rename(st.keyPath, st.keyPath+".away"); err != nil {
			t.Error(err)
		}
	}))
	renew(t, st, false, "access-1")
	if err := save(t, st, "notion"); err == nil || errors.Is(err, ErrBusy) {
		t.Fatalf("saved without the key: %v", err)
	}
	if err := os.Rename(st.keyPath+".away", st.keyPath); err != nil {
		t.Fatal(err)
	}
	if err := save(t, st, "notion"); err != nil {
		t.Fatal(err)
	}
	expect(t, another(t, st), "access-1")
}

// A caller whose older access token was refused must reuse the newer one in the store instead
// of starting another renewal.
func TestRefusedOldTokenDoesNotRenewAgain(t *testing.T) {
	var calls atomic.Int32
	st := signedIn(t, tokenServer(t, 3600, func() { calls.Add(1) }))
	mgr := NewManager(st)
	tok, err := mgr.GetValidToken(context.Background(), "notion", notionURL, "")
	if err != nil || tok != "access-1" || calls.Load() != 1 {
		t.Fatalf("initial refresh: tok=%q err=%v calls=%d", tok, err, calls.Load())
	}
	// Stale 401 for access-0 must return access-1 without hitting the token endpoint again.
	tok, err = mgr.GetValidToken(context.Background(), "notion", notionURL, "access-0")
	if err != nil || tok != "access-1" || calls.Load() != 1 {
		t.Fatalf("stale refused token: tok=%q err=%v calls=%d", tok, err, calls.Load())
	}
	// A 401 for the current access-1 triggers one refresh to access-2.
	tok, err = mgr.GetValidToken(context.Background(), "notion", notionURL, "access-1")
	if err != nil || tok != "access-2" || calls.Load() != 2 {
		t.Fatalf("current refused token: tok=%q err=%v calls=%d", tok, err, calls.Load())
	}
	// Another stale 401 for access-1 reuses access-2 without refreshing again.
	tok, err = mgr.GetValidToken(context.Background(), "notion", notionURL, "access-1")
	if err != nil || tok != "access-2" || calls.Load() != 2 {
		t.Fatalf("second stale refused token: tok=%q err=%v calls=%d", tok, err, calls.Load())
	}
}

// The old access token is over. When its time counted for the new one too, each request of an agent
// would ask for tokens again.
func TestRenewedSignInHasItsOwnEnd(t *testing.T) {
	for name, expiresIn := range map[string]any{
		"no time": nil, "a word": "soon", "text": "3600", "a fraction": json.RawMessage("3600.0"), "more than a time.Duration can hold": int64(1) << 40,
	} {
		t.Run(name, func(t *testing.T) {
			st := signedIn(t, tokenServer(t, expiresIn, func() {}))
			for range 2 {
				renew(t, st, false, "access-1")
			}
		})
	}
}

// Token expiry must use wall-clock time so sleep expires tokens on macOS where monotonic time pauses.
func TestTokenExpiryUsesWallClock(t *testing.T) {
	exp := (&tokenResponse{ExpiresIn: 3600}).expiry()
	if strings.Contains(exp.String(), "m=") {
		t.Errorf("expiry() retains monotonic clock (%s), so macOS sleep will not expire it", exp.String())
	}
}
