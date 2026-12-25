package oauth

import (
	"fmt"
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
