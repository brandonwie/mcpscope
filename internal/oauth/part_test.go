package oauth

import (
	"os"
	"path/filepath"
	"testing"
)

// A backup has the keys of one server, and nothing else of the key store. Everything else stays in the
// store also while keys go and come back.
func TestAPartOfTheKeyStore(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const url, old, ref = "https://mcp.sentry.dev/mcp", "https://old.sentry.dev/mcp", "secret:/mcpscope/headers/sentry/authorization"
	for _, rec := range []TokenRecord{
		{ServerID: "sentry", UpstreamURL: url, AccessToken: "a"},
		{ServerID: "sentry", UpstreamURL: old, AccessToken: "b"},
		{ServerID: "sentry-eu", UpstreamURL: url, AccessToken: "c"},
		{ServerID: HeaderServerID(ref), UpstreamURL: url, AccessToken: "key-1"},
	} {
		if err := store.Put(rec); err != nil {
			t.Fatal(err)
		}
	}
	signIn := func(rec TokenRecord) bool { return rec.ServerID == "sentry" }
	key := func(rec TokenRecord) bool { return rec.ServerID == HeaderServerID(ref) }
	nothing := func(TokenRecord) bool { return false }
	if !store.Has(signIn) || !store.Has(key) || store.Has(nothing) {
		t.Error("the store does not find its records")
	}
	path := filepath.Join(t.TempDir(), "keys.enc")
	change := func(do func(*Writer) error) {
		t.Helper()
		if err := store.WithWriteLock(do); err != nil {
			t.Fatal(err)
		}
	}

	change(func(w *Writer) error {
		if found, err := w.Extract(path, nothing); found || err != nil {
			t.Errorf("a part without records: %v, %v", found, err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("there is a file for nothing: %v", err)
		}
		if found, err := w.Extract(path, key); !found || err != nil {
			t.Errorf("the part with the key: %v, %v", found, err)
		}
		return w.Swap(func(rec TokenRecord) bool { return signIn(rec) || key(rec) }, nil)
	})
	if store.Has(signIn) || store.Has(key) {
		t.Error("something stayed")
	}
	if _, there := store.Get("sentry-eu", url); !there {
		t.Error("the sign-in of another server is gone")
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the part: %v, %v", fi, err)
	}

	change(func(w *Writer) error {
		part, err := w.Extracted(path)
		if err != nil || len(part) != 1 || part[0].AccessToken != "key-1" {
			t.Errorf("the part has %d records (%v)", len(part), err)
		}
		return w.Swap(nothing, part)
	})
	if value, _ := store.GetHeader(ref, url); value != "key-1" || store.Has(signIn) {
		t.Error("the key did not come back, or a sign-in came with it")
	}
	if err := store.PutHeader(ref, url, "key-2"); err != nil { // somebody has a newer one by now
		t.Fatal(err)
	}
	change(func(w *Writer) error {
		part, _ := w.Extracted(path)
		return w.Swap(nothing, part)
	})
	if value, _ := store.GetHeader(ref, url); value != "key-2" {
		t.Error("an old key took the place of a new one")
	}
}
