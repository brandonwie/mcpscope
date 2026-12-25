package oauth

import (
	"os"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// A store that nobody can read now goes on with what it had. If it looked empty, the service would
// contact the servers without the sign-ins that it has for them.
func TestStoreThatCannotBeRead(t *testing.T) {
	const ref = manifest.VaultedHeaderPrefix + "notion/key"
	noRight := func(st *Store) error { return os.Chmod(st.dir, 0) }
	for name, breaks := range map[string]func(*Store) error{
		"half a file":     func(st *Store) error { return os.Truncate(st.encPath, 40) },
		"some other file": func(st *Store) error { return os.WriteFile(st.encPath, []byte(`{"notion":{}}`), 0o600) },
		"no right":        noRight,
		"no key": func(st *Store) error {
			if err := os.Remove(st.keyPath); err != nil {
				return err
			}
			return os.Chtimes(st.encPath, time.Time{}, time.Now().Add(time.Hour)) // so the file is read again
		},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "no right" && os.Geteuid() == 0 {
				t.Skip("root can read everything")
			}
			st := signedIn(t, tokenServer(t, 3600, func() {}))
			if err := st.PutHeader(ref, notionURL, "key-1"); err != nil {
				t.Fatal(err)
			}
			has := func(token, key string) {
				t.Helper()
				expect(t, st, token)
				if got, _ := st.GetHeader(ref, notionURL); got != key {
					t.Errorf("the store has the key %q, want %q", got, key)
				}
			}
			file, err := os.ReadFile(st.encPath)
			if err != nil {
				t.Fatal(err)
			}
			key, err := os.ReadFile(st.keyPath)
			if err != nil {
				t.Fatal(err)
			}
			repair := func() {
				t.Helper()
				if err := os.Chmod(st.dir, 0o700); err != nil {
					t.Fatal(err)
				}
				for path, raw := range map[string][]byte{st.keyPath: key, st.encPath: file} {
					if err := atomicWrite(path, raw, 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			t.Cleanup(func() { _ = os.Chmod(st.dir, 0o700) })

			if err := breaks(st); err != nil {
				t.Fatal(err)
			}
			has("access-0", "key-1")
			if st.Check() == nil {
				t.Error("the store does not say that nobody can read it")
			}
			if err := st.Delete("notion", notionURL); err == nil {
				t.Error("signed out, but the file cannot be written")
			}
			has("access-0", "key-1")
			renew(t, st, true, "access-1") // from now on the server does not accept access-0

			repair()
			has("access-1", "key-1")
			if err := st.Check(); err != nil {
				t.Errorf("after the repair: %v", err)
			}
			if err := os.Remove(st.encPath); err != nil { // that is no damage: somebody moved the store away
				t.Fatal(err)
			}
			has("", "")
			if err := st.Check(); err != nil {
				t.Errorf("without a store: %v", err)
			}
		})
	}
}
