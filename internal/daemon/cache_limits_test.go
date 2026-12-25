package daemon

import (
	"context"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// The limits of the cache are optional. Without them the defaults count again, and not only after a
// restart. The status says so.
func TestCacheLimitsCanLeaveTheSettings(t *testing.T) {
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, &manifest.Manifest{})
	normal := d.cache.Stats().MaxEntries
	log := readEvents(t, d)
	log.next("hello")
	for _, step := range []struct {
		limits manifest.CacheConfig
		want   int
	}{
		{manifest.CacheConfig{MaxEntries: 7, Tier1TTLSec: 86400, Tier2TTLSec: 86400}, 7},
		{manifest.CacheConfig{}, normal},
	} {
		noErr(t, edit(d, func(m *manifest.Manifest) { m.Cache = step.limits }))
		noErr(t, client.Reload(context.Background()))
		if got, n := log.catchUp(client), d.cache.Stats().MaxEntries; got != "cache" || n != step.want {
			t.Fatalf("%+v: %d answers, want %d, topics %q", step.limits, n, step.want, got)
		}
	}
}

// A server can say how long its list is good. The service keeps no list longer than half an hour.
func TestLifetimeOfAList(t *testing.T) {
	for raw, want := range map[string]time.Duration{
		`{"tools":[]}`:                       0,
		`{"ttlMs":-5}`:                       0,
		`{"ttlMs":"soon"}`:                   0,
		`{"ttlMs":1500}`:                     1500 * time.Millisecond,
		`{"ttlMs":1800001}`:                  30 * time.Minute,
		`{"ttlMs":18446744073710}`:           30 * time.Minute,
		`{"ttlMs":9223372036854775807}`:      30 * time.Minute,
		`{"tools":[{"name":"x","ttlMs":5}]}`: 0,
	} {
		if got := extractTTL([]byte(raw)); got != want {
			t.Errorf("%s: %s, want %s", raw, got, want)
		}
	}
}
