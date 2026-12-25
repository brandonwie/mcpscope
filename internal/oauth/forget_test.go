package oauth

import "testing"

// A server can have a sign-in for an address of the past too. Its keys and other servers stay.
func TestForgetDeletesOnlyTheSignInsOfOneServer(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range []TokenRecord{
		{ServerID: "sentry", UpstreamURL: "https://mcp.sentry.dev/mcp", AccessToken: "a"},
		{ServerID: "sentry", UpstreamURL: "https://old.sentry.dev/mcp", AccessToken: "b"},
		{ServerID: "sentry-eu", UpstreamURL: "https://mcp.sentry.dev/mcp", AccessToken: "c"},
	} {
		if err := store.Put(rec); err != nil {
			t.Fatal(err)
		}
	}
	const ref = "secret:/mcpscope/headers/sentry/authorization"
	if err := store.PutHeader(ref, "https://mcp.sentry.dev/mcp", "key-1"); err != nil {
		t.Fatal(err)
	}
	if err := store.WithWriteLock(func(w *Writer) error { return w.Forget("sentry") }); err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{"https://mcp.sentry.dev/mcp", "https://old.sentry.dev/mcp"} {
		if _, there := store.Get("sentry", url); there {
			t.Errorf("the sign-in for %s is still there", url)
		}
	}
	if _, there := store.Get("sentry-eu", "https://mcp.sentry.dev/mcp"); !there {
		t.Error("the sign-in of another server is gone")
	}
	if key, _ := store.GetHeader(ref, "https://mcp.sentry.dev/mcp"); key != "key-1" {
		t.Error("the key is gone")
	}
}
