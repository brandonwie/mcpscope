package oauth

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

func TestHeaderBindingAndConcurrentVaultWriters(t *testing.T) {
	setPatience(t, time.Minute) // the last of the writers waits for all others
	dir := t.TempDir()
	const ref = manifest.VaultedHeaderPrefix + "docs/key"
	const endpoint = "https://example.com/mcp"
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][2]string{{"secret:/other", "value"}, {ref, ""}, {ref, "a\rb"}, {ref + "/..", "value"}} {
		if s.PutHeader(tc[0], endpoint, tc[1]) == nil {
			t.Error("accepted invalid binding")
		}
	}
	var wg sync.WaitGroup
	for n := range 16 {
		other, err := NewStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := fmt.Sprint(n)
			var err error
			if n%2 == 0 {
				err = other.PutHeader(ref+id, endpoint, "private")
			} else {
				err = other.Put(TokenRecord{ServerID: id, UpstreamURL: endpoint, AccessToken: "oauth"})
			}
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	for n := range 16 {
		id := fmt.Sprint(n)
		if n%2 == 0 {
			if v, ok := s.GetHeader(ref+id, "https://EXAMPLE.com:443/mcp/"); !ok || v != "private" {
				t.Fatal("lost header", id)
			}
		} else if _, ok := s.Get(id, endpoint); !ok {
			t.Fatal("lost OAuth record", id)
		}
	}
	srv := manifest.ServerConfig{AuthTier: "vaulted_header", URL: endpoint, Headers: map[string]string{"X-Key": ref + "0", "Authorization": ref + "2"}}
	if !s.HasAllVaultedHeaders(srv) {
		t.Fatal("missing bindings")
	}
	if _, ok := s.GetHeader(ref+"0", "https://other.example/mcp"); ok {
		t.Fatal("URL swap disclosed header")
	}
	if err := s.DeleteHeader(ref+"0", "https://other.example/mcp"); err != nil || !s.HasAllVaultedHeaders(srv) {
		t.Fatal("wrong URL removed original")
	}
	if err := s.DeleteHeader(ref+"0", endpoint); err != nil || s.HasAllVaultedHeaders(srv) {
		t.Fatal("delete failed")
	}
}

// When the settings cannot change, the old key comes back. When that fails as well, the error says that the new one stays.
func TestAKeyWithoutItsSettings(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the administrator may write into every folder")
	}
	dir := t.TempDir()
	const ref, endpoint = manifest.VaultedHeaderPrefix + "docs/key", "https://example.com/mcp"
	s, err := NewStore(dir)
	if err == nil {
		err = s.PutHeader(ref, endpoint, "old")
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(manifest.VaultDir(dir), 0o700) })
	full := errors.New("the disk is full")
	for _, tc := range []struct {
		stuck bool
		key   string
	}{{false, "old"}, {true, "new"}} {
		err := s.WithWriteLock(func(w *Writer) error {
			return w.SetHeaderAndSave(ref, endpoint, "new", func() error {
				if tc.stuck {
					return errors.Join(full, os.Chmod(manifest.VaultDir(dir), 0o500))
				}
				return full
			})
		})
		if key, _ := s.GetHeader(ref, endpoint); key != tc.key || !errors.Is(err, full) || strings.Contains(err.Error(), "The new key is in the key store already") != tc.stuck {
			t.Errorf("the key store has the %s key, and the error is: %v", key, err)
		}
	}
}
