package cache

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTier1Tier2SingleflightAndWriteInvalidation(t *testing.T) {
	c := New(Config{
		MaxEntries:    16,
		Tier1TTL:      time.Minute,
		Tier2TTL:      time.Minute,
		Tier2ReadOnly: false, // Shadow Mode first
	})

	keyT1 := BuildKey("notion", "acct1", "2025-11-25", "tools/list", []byte("{}"))
	var loads atomic.Int32
	loader := func(ctx context.Context) ([]byte, bool, time.Duration, error) {
		loads.Add(1)
		time.Sleep(30 * time.Millisecond)
		return []byte(`{"tools":[{"name":"search"}]}`), true, 0, nil
	}

	// 5 concurrent Tier 1 misses must coalesce via singleflight -> 1 upstream load!
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := c.GetOrLoad(context.Background(), "notion", Tier1Discovery, keyT1, true, false, loader)
			if err != nil {
				t.Errorf("GetOrLoad error: %v", err)
			}
		}()
	}
	wg.Wait()
	if loads.Load() != 1 {
		t.Fatalf("expected 1 singleflight upstream load, got %d", loads.Load())
	}

	// Subsequent call must HIT from RAM cache
	_, st, err := c.GetOrLoad(context.Background(), "notion", Tier1Discovery, keyT1, true, false, loader)
	if err != nil || st != "HIT" {
		t.Fatalf("expected HIT, got st=%q err=%v", st, err)
	}

	// Tier 2 Shadow Mode: repeat read-only call records ShadowHits without serving stale data
	keyT2 := BuildKey("notion", "acct1", "2025-11-25", "tools/call:search", []byte(`{"q":"hi"}`))
	var roCalls atomic.Int32
	roLoader := func(ctx context.Context) ([]byte, bool, time.Duration, error) {
		roCalls.Add(1)
		return []byte(`{"content":[{"type":"text","text":"ok"}]}`), true, 0, nil
	}
	_, _, _ = c.GetOrLoad(context.Background(), "notion", Tier2ReadOnly, keyT2, false, false, roLoader)
	_, _, _ = c.GetOrLoad(context.Background(), "notion", Tier2ReadOnly, keyT2, false, false, roLoader)
	if roCalls.Load() != 2 || c.Stats().ShadowHits != 1 {
		t.Fatalf("expected 2 shadow upstream calls & 1 shadow hit, got calls=%d stats=%+v", roCalls.Load(), c.Stats())
	}

	// Enable Tier 2 serving -> 1st misses, 2nd HITS -> write barrier invalidates ONLY Tier 2 (Tier 1 survives!)
	c.UpdateConfig(Config{Tier2ReadOnly: true})
	_, st1, _ := c.GetOrLoad(context.Background(), "notion", Tier2ReadOnly, keyT2, true, false, roLoader)
	_, st2, _ := c.GetOrLoad(context.Background(), "notion", Tier2ReadOnly, keyT2, true, false, roLoader)
	if st1 != "MISS" || st2 != "HIT" {
		t.Fatalf("expected Tier2 MISS then HIT, got %q then %q", st1, st2)
	}

	c.InvalidateServerTier2("notion")
	_, st3, _ := c.GetOrLoad(context.Background(), "notion", Tier2ReadOnly, keyT2, true, false, roLoader)
	if st3 != "MISS" {
		t.Fatalf("expected Tier2 MISS after write invalidation barrier, got %q", st3)
	}
	// Tier 1 tools/list should STILL HIT
	_, stT1, _ := c.GetOrLoad(context.Background(), "notion", Tier1Discovery, keyT1, true, false, loader)
	if stT1 != "HIT" {
		t.Fatalf("expected Tier1 to survive Tier2 write invalidation, got %q", stT1)
	}

	// Clear drops all entries
	c.Clear()
	if c.Stats().Entries != 0 {
		t.Fatalf("expected 0 entries after Clear, got %d", c.Stats().Entries)
	}
}
func TestInvalidateDuringLoad(t *testing.T) {
	for _, tc := range []struct {
		name       string
		invalidate func(*Cache)
	}{
		{"server", func(c *Cache) { c.InvalidateServer("s") }},
		{"tier2", func(c *Cache) { c.InvalidateServerTier2("s") }},
		{"clear", func(c *Cache) { c.Clear() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := New(Config{})
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			go func() {
				defer close(done)
				c.GetOrLoad(ctx, "s", Tier2ReadOnly, "k", true, false, func(context.Context) ([]byte, bool, time.Duration, error) {
					close(started)
					select {
					case <-release:
					case <-ctx.Done():
					}
					return []byte("stale"), true, 0, nil
				})
			}()
			<-started
			tc.invalidate(c)
			load := func() (string, string) {
				raw, status, err := c.GetOrLoad(ctx, "s", Tier2ReadOnly, "k", true, false, func(context.Context) ([]byte, bool, time.Duration, error) { return []byte("fresh"), true, 0, nil })
				if err != nil {
					t.Fatal(err)
				}
				return string(raw), status
			}
			value, status := load()
			close(release)
			<-done
			if value != "fresh" || status != "MISS" {
				t.Fatalf("joined stale load: %s %s", value, status)
			}
			if value, status = load(); value != "fresh" || status != "HIT" {
				t.Fatalf("stale refill: %s %s", value, status)
			}
		})
	}
}

func TestScopedKeyIsolation(t *testing.T) {
	keys := map[string]bool{}
	for _, repo := range []string{"a", "b"} {
		for p := range uint64(2) {
			for a := range uint64(2) {
				key := BuildScopedKey(repo, p, a, "s", "acct", "proto", "tools/list", nil)
				if keys[key] {
					t.Fatal("cache key collision")
				}
				keys[key] = true
			}
		}
	}
}

func TestSingleflightLeaderCancelDoesNotFailHealthyWaiter(t *testing.T) {
	c := New(Config{Tier1TTL: time.Minute})
	started := make(chan struct{})
	release := make(chan struct{})

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderDone := make(chan error, 1)
	go func() {
		_, _, err := c.GetOrLoad(leaderCtx, "s", Tier1Discovery, "k-leader", true, false, func(ctx context.Context) ([]byte, bool, time.Duration, error) {
			close(started)
			select {
			case <-release:
				return []byte("ok-payload"), true, 0, nil
			case <-ctx.Done():
				return nil, false, 0, ctx.Err()
			}
		})
		leaderDone <- err
	}()
	<-started

	waiterDone := make(chan string, 1)
	waiterErr := make(chan error, 1)
	go func() {
		raw, status, err := c.GetOrLoad(context.Background(), "s", Tier1Discovery, "k-leader", true, false, func(context.Context) ([]byte, bool, time.Duration, error) {
			t.Error("coalesced waiter should not invoke loader")
			return nil, false, 0, nil
		})
		if err != nil {
			waiterErr <- err
			return
		}
		waiterDone <- status + ":" + string(raw)
	}()
	time.Sleep(20 * time.Millisecond)

	// Abort the leader, then release the loader -> waiter MUST still succeed!
	cancelLeader()
	if err := <-leaderDone; err == nil {
		t.Fatal("expected leader to observe context.Canceled")
	}
	close(release)
	select {
	case err := <-waiterErr:
		t.Fatalf("healthy waiter failed after leader cancel: %v", err)
	case got := <-waiterDone:
		if got != "COALESCED:ok-payload" {
			t.Fatalf("unexpected waiter result: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for coalesced waiter")
	}
}
