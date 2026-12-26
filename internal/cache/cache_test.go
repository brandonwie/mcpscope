package cache

import (
	"context"
	"strings"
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

// Somebody takes the limits out of the settings again while the service runs. An answer that is
// older than the limit of now is then too old, also when it came under a longer one.
func TestRemovedLimitsGoBackToTheDefaults(t *testing.T) {
	const day = 24 * time.Hour
	c := New(Config{MaxEntries: 2, Tier1TTL: day, Tier2TTL: day})
	ask := func(key string, tier Tier, own time.Duration) string {
		t.Helper()
		_, status, err := c.GetOrLoad(context.Background(), "notion", tier, key, true, false, func(context.Context) ([]byte, bool, time.Duration, error) {
			return []byte("answer"), true, own, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return status
	}
	age := func(key string, by time.Duration) {
		c.mu.Lock()
		defer c.mu.Unlock()
		ent := c.items[key].Value.(*Entry)
		ent.CreatedAt = ent.CreatedAt.Add(-by)
	}
	ask("too many", Tier1Discovery, 0)
	c.UpdateConfig(Config{MaxEntries: 1, Tier1TTL: day, Tier2TTL: day})
	ask("the newest", Tier1Discovery, 0)
	if st := c.Stats(); st.Entries != 1 || st.MaxEntries != 1 {
		t.Fatalf("a lower limit: %+v", st)
	}
	c.UpdateConfig(Config{MaxEntries: 9, Tier1TTL: day, Tier2TTL: day})
	for _, kept := range []struct {
		key  string
		tier Tier
		own  time.Duration // the server can name the time itself
		age  time.Duration
		want string
	}{
		{"new list", Tier1Discovery, 0, 4 * time.Minute, "HIT"},
		{"old list", Tier1Discovery, 0, 6 * time.Minute, "MISS"},
		{"list of a server that said how long", Tier1Discovery, 20 * time.Minute, 6 * time.Minute, "HIT"},
		{"new answer", Tier2ReadOnly, 0, 30 * time.Second, "HIT"},
		{"old answer", Tier2ReadOnly, 0, 90 * time.Second, "MISS"},
	} {
		c.UpdateConfig(Config{MaxEntries: 9, Tier1TTL: day, Tier2TTL: day})
		if c.Has(kept.key) {
			t.Errorf("%s is there before anybody asked", kept.key)
		}
		ask(kept.key, kept.tier, kept.own)
		age(kept.key, kept.age)
		if got := ask(kept.key, kept.tier, kept.own); got != "HIT" {
			t.Errorf("%s under the long limit: %s", kept.key, got)
		}
		c.UpdateConfig(Config{})
		if got := c.Has(kept.key); got != (kept.want == "HIT") {
			t.Errorf("%s after the limits are gone: Has reports %t", kept.key, got)
		}
		if got := ask(kept.key, kept.tier, kept.own); got != kept.want {
			t.Errorf("%s after the limits are gone: %s, want %s", kept.key, got, kept.want)
		}
	}
	if got, want := c.cfg, New(Config{}).cfg; got != want || c.Stats().MaxEntries != want.MaxEntries {
		t.Errorf("the limits are %+v (%d answers), want %+v", got, c.Stats().MaxEntries, want)
	}
}

// Entries must use wall-clock time so sleep expires them on macOS (where monotonic time pauses),
// and a backward clock jump must not keep an entry fresh past its TTL.
func TestEntriesUseWallClockAndExpireOnBackwardJump(t *testing.T) {
	for _, tier := range []Tier{Tier1Discovery, Tier2ReadOnly} {
		c := New(Config{Tier1TTL: 5 * time.Minute, Tier2TTL: time.Minute, Tier2ReadOnly: true})
		load := func(text string) func(context.Context) ([]byte, bool, time.Duration, error) {
			return func(context.Context) ([]byte, bool, time.Duration, error) { return []byte(text), true, 0, nil }
		}
		_, _, err := c.GetOrLoad(t.Context(), "linear", tier, "k", true, false, load("old"))
		if err != nil {
			t.Fatal(err)
		}
		c.mu.Lock()
		ent := c.items["k"].Value.(*Entry)
		createdStr := ent.CreatedAt.String()
		c.mu.Unlock()
		if strings.Contains(createdStr, "m=") {
			t.Errorf("%s: CreatedAt retains monotonic clock (%s), so macOS sleep will not age it", tier, createdStr)
		}
		// Simulate the system clock jumping backward by 1 hour (entry appears created in the future).
		c.mu.Lock()
		ent.CreatedAt = time.Now().Round(0).Add(time.Hour)
		c.mu.Unlock()
		if c.Has("k") {
			t.Errorf("%s: entry from future clock stayed valid in Has()", tier)
		}
		got, status, err := c.GetOrLoad(t.Context(), "linear", tier, "k", true, false, load("fresh"))
		if err != nil || status != "MISS" || string(got) != "fresh" {
			t.Errorf("%s: after backward clock jump got %q (%s, %v), want fresh MISS", tier, got, status, err)
		}
	}
}
