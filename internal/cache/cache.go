package cache

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"
)

// Tier distinguishes discovery metadata caching (Tier 1) from opt-in read-only tools/call caching (Tier 2).
type Tier string

const (
	Tier1Discovery Tier = "tier1_discovery"
	Tier2ReadOnly  Tier = "tier2_readonly_call"
)

// Config controls bounded RAM-only cache behavior. A limit that is not set has its default.
type Config struct {
	MaxEntries    int
	Tier1TTL      time.Duration
	Tier2TTL      time.Duration
	Tier2ReadOnly bool // opt-in serving for readOnlyHint tools/call
}

func (cfg Config) withDefaults() Config {
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = 512
	}
	if cfg.Tier1TTL <= 0 {
		cfg.Tier1TTL = 5 * time.Minute
	}
	if cfg.Tier2TTL <= 0 {
		cfg.Tier2TTL = 60 * time.Second
	}
	return cfg
}

// Entry holds one cached JSON-RPC result payload in RAM (never persisted to disk).
type Entry struct {
	Key       string
	ServerID  string
	Tier      Tier
	Payload   []byte
	TTL       time.Duration // from the server, or zero for the limit of the settings
	CreatedAt time.Time
}

// Stats reports live RAM-only cache telemetry for CLI and macOS menu bar display.
type Stats struct {
	Entries       int   `json:"entries"`
	MaxEntries    int   `json:"max_entries"`
	Hits          int64 `json:"hits"`
	Misses        int64 `json:"misses"`
	Coalesced     int64 `json:"coalesced"`
	ShadowHits    int64 `json:"shadow_hits"`
	Invalidations int64 `json:"invalidations"`
	BytesSaved    int64 `json:"bytes_saved"`
	Tier2Enabled  bool  `json:"tier2_enabled"`
}

type epochs struct{ clear, server, tier2 uint64 }

func (c *Cache) epochsLocked(id string, tier Tier) epochs {
	e := epochs{clear: c.clearEpoch, server: c.serverEpochs[id]}
	if tier == Tier2ReadOnly {
		e.tier2 = c.tier2Epochs[id]
	}
	return e
}

// Epoch is another number whenever everything that the cache has of one server stopped being valid.
func (c *Cache) Epoch(serverID string) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.clearEpoch + c.serverEpochs[serverID]
}

type flightCall struct {
	epochs  epochs
	done    chan struct{}
	payload []byte
	err     error
}

// Cache is a thread-safe, strictly RAM-only bounded LRU with singleflight coalescing
// and per-server write-invalidation barriers.
type Cache struct {
	mu                        sync.Mutex
	serverEpochs, tier2Epochs map[string]uint64
	clearEpoch                uint64
	cfg                       Config
	lru                       *list.List
	items                     map[string]*list.Element
	flights                   map[string]*flightCall
	shadow                    map[string]time.Time // tracks recent read-only keys for shadow hit telemetry
	stats                     Stats
}

// New constructs a RAM-only Cache with safe defaults.
func New(cfg Config) *Cache {
	cfg = cfg.withDefaults()
	return &Cache{
		cfg: cfg, serverEpochs: make(map[string]uint64), tier2Epochs: make(map[string]uint64),
		lru:     list.New(),
		items:   map[string]*list.Element{},
		flights: map[string]*flightCall{},
		shadow:  map[string]time.Time{},
		stats:   Stats{MaxEntries: cfg.MaxEntries, Tier2Enabled: cfg.Tier2ReadOnly},
	}
}

// UpdateConfig replaces the runtime cache settings without losing existing valid entries.
func (c *Cache) UpdateConfig(cfg Config) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg.withDefaults()
	c.stats.MaxEntries, c.stats.Tier2Enabled = c.cfg.MaxEntries, c.cfg.Tier2ReadOnly
	c.evictOverflowLocked()
}

// BuildKey hashes the canonical isolation tuple so cross-server, cross-account, or
// cross-protocol cache poisoning is impossible.
func BuildKey(serverID, accountBinding, protocolVersion, method string, canonicalParams []byte) string {
	h := sha256.New()
	h.Write([]byte(serverID))
	h.Write([]byte{0})
	h.Write([]byte(accountBinding))
	h.Write([]byte{0})
	h.Write([]byte(protocolVersion))
	h.Write([]byte{0})
	h.Write([]byte(method))
	h.Write([]byte{0})
	h.Write(canonicalParams)
	return hex.EncodeToString(h.Sum(nil))
}

// BuildScopedKey partitions entries by repository and authorization lifetime.
func BuildScopedKey(repoSlug string, policyGen, accountGen uint64, serverID, accountBinding, protocolVersion, method string, canonicalParams []byte) string {
	scope, _ := json.Marshal([]any{repoSlug, policyGen, accountGen, serverID})
	return BuildKey(string(scope), accountBinding, protocolVersion, method, canonicalParams)
}

// GetOrLoad returns a cached payload if fresh, coalesces concurrent identical misses via
// singleflight, or invokes loader and caches the result when cacheable.
// Returns (payload, status ["HIT"|"COALESCED"|"MISS"|"BYPASS"], err).
func (c *Cache) GetOrLoad(
	ctx context.Context,
	serverID string,
	tier Tier,
	key string,
	serveFromCache bool,
	bypass bool,
	loader func(ctx context.Context) (payload []byte, cacheable bool, customTTL time.Duration, err error),
) ([]byte, string, error) {
	now := time.Now().Round(0)

	if bypass {
		payload, _, _, err := loader(ctx)
		return payload, "BYPASS", err
	}

	c.mu.Lock()
	if serveFromCache {
		if elem, ok := c.items[key]; ok {
			ent := elem.Value.(*Entry)
			if c.freshLocked(ent) {
				c.lru.MoveToFront(elem)
				c.stats.Hits++
				c.stats.BytesSaved += int64(len(ent.Payload))
				cp := append([]byte(nil), ent.Payload...)
				c.mu.Unlock()
				return cp, "HIT", nil
			}
			c.removeElemLocked(elem)
		}
	} else if tier == Tier2ReadOnly {
		// Shadow Mode telemetry: record hypothetical hit rate before user enables Tier 2 serving.
		if exp, ok := c.shadow[key]; ok {
			if left := exp.Sub(now); left > 0 && left <= c.cfg.Tier2TTL {
				c.stats.ShadowHits++
			}
		}
		c.shadow[key] = now.Add(c.cfg.Tier2TTL)
		if len(c.shadow) > c.cfg.MaxEntries*2 {
			c.pruneShadowLocked(now)
		}
	}

	// Singleflight coalescing for concurrent identical reads.
	if serveFromCache {
		epoch := c.epochsLocked(serverID, tier)
		if fl, ok := c.flights[key]; ok && fl.epochs == epoch {
			c.mu.Unlock()
			select {
			case <-fl.done:
				if fl.err != nil {
					return nil, "MISS", fl.err
				}
				c.mu.Lock()
				c.stats.Coalesced++
				c.stats.BytesSaved += int64(len(fl.payload))
				c.mu.Unlock()
				return append([]byte(nil), fl.payload...), "COALESCED", nil
			case <-ctx.Done():
				return nil, "MISS", ctx.Err()
			}
		}
		fl := &flightCall{epochs: epoch, done: make(chan struct{})}
		c.flights[key] = fl
		c.stats.Misses++
		c.mu.Unlock()

		// Decouple loader lifecycle from the first caller's cancellation so one
		// client aborting does not fail healthy coalesced waiters.
		loadCtx := context.WithoutCancel(ctx)
		var cancelLoad context.CancelFunc
		if dl, ok := ctx.Deadline(); ok {
			loadCtx, cancelLoad = context.WithDeadline(loadCtx, dl)
		} else {
			loadCtx, cancelLoad = context.WithTimeout(loadCtx, 60*time.Second)
		}
		go func() {
			defer cancelLoad()
			payload, cacheable, customTTL, err := loader(loadCtx)
			c.mu.Lock()
			fl.payload = append([]byte(nil), payload...)
			fl.err = err
			// A newer flight may already own this key after an invalidation.
			if c.flights[key] == fl {
				delete(c.flights, key)
			}
			if c.epochsLocked(serverID, tier) == epoch && err == nil && cacheable && len(payload) > 0 {
				c.putLocked(&Entry{
					Key:       key,
					ServerID:  serverID,
					Tier:      tier,
					Payload:   append([]byte(nil), payload...),
					TTL:       customTTL,
					CreatedAt: time.Now().Round(0),
				})
			}
			c.mu.Unlock()
			close(fl.done)
		}()

		select {
		case <-fl.done:
			return append([]byte(nil), fl.payload...), "MISS", fl.err
		case <-ctx.Done():
			return nil, "MISS", ctx.Err()
		}
	}

	c.stats.Misses++
	c.mu.Unlock()
	payload, _, _, err := loader(ctx)
	return payload, "MISS", err
}

// InvalidateServer removes ALL cached entries (Tier 1 + Tier 2) for one server
// (called on disable/kill-switch, logout, login, or notifications/tools/list_changed).
func (c *Cache) InvalidateServer(serverID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.serverEpochs[serverID]++
	removed := 0
	for elem := c.lru.Front(); elem != nil; {
		next := elem.Next()
		ent := elem.Value.(*Entry)
		if ent.ServerID == serverID {
			c.removeElemLocked(elem)
			removed++
		}
		elem = next
	}
	if removed > 0 {
		c.stats.Invalidations += int64(removed)
	}
	return removed
}

// InvalidateServerTier2 removes all Tier 2 tools/call entries for one server
// (write-invalidation barrier triggered whenever any non-read-only tool call executes).
func (c *Cache) InvalidateServerTier2(serverID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tier2Epochs[serverID]++
	removed := 0
	for elem := c.lru.Front(); elem != nil; {
		next := elem.Next()
		ent := elem.Value.(*Entry)
		if ent.ServerID == serverID && ent.Tier == Tier2ReadOnly {
			c.removeElemLocked(elem)
			removed++
		}
		elem = next
	}
	if removed > 0 {
		c.stats.Invalidations += int64(removed)
	}
	return removed
}

// Clear zeroes and drops every entry across all servers.
func (c *Cache) Clear() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clearEpoch++
	n := len(c.items)
	for _, elem := range c.items {
		ent := elem.Value.(*Entry)
		for i := range ent.Payload {
			ent.Payload[i] = 0
		}
	}
	c.lru.Init()
	c.items = map[string]*list.Element{}
	c.shadow = map[string]time.Time{}
	c.stats.Entries = 0
	if n > 0 {
		c.stats.Invalidations += int64(n)
	}
	return n
}

// Stats returns a snapshot of current cache metrics.
func (c *Cache) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.stats
	st.Entries = len(c.items)
	return st
}

// Has reports whether GetOrLoad has a payload for key without its loader.
func (c *Cache) Has(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.items[key]
	return ok && c.freshLocked(elem.Value.(*Entry))
}

func (c *Cache) freshLocked(ent *Entry) bool {
	age := time.Now().Round(0).Sub(ent.CreatedAt.Round(0))
	return age >= 0 && age < c.ttlLocked(ent)
}

// ttlLocked asks for the limit of now, so a shorter one also counts for entries from before it.
func (c *Cache) ttlLocked(ent *Entry) time.Duration {
	if ent.TTL > 0 {
		return ent.TTL
	}
	if ent.Tier == Tier2ReadOnly {
		return c.cfg.Tier2TTL
	}
	return c.cfg.Tier1TTL
}

func (c *Cache) putLocked(ent *Entry) {
	if existing, ok := c.items[ent.Key]; ok {
		c.removeElemLocked(existing)
	}
	elem := c.lru.PushFront(ent)
	c.items[ent.Key] = elem
	c.evictOverflowLocked()
	c.stats.Entries = len(c.items)
}

func (c *Cache) removeElemLocked(elem *list.Element) {
	ent := elem.Value.(*Entry)
	for i := range ent.Payload {
		ent.Payload[i] = 0
	}
	c.lru.Remove(elem)
	delete(c.items, ent.Key)
	c.stats.Entries = len(c.items)
}

func (c *Cache) evictOverflowLocked() {
	for c.lru.Len() > c.cfg.MaxEntries {
		back := c.lru.Back()
		if back == nil {
			break
		}
		c.removeElemLocked(back)
	}
}

func (c *Cache) pruneShadowLocked(now time.Time) {
	for k, exp := range c.shadow {
		if left := exp.Sub(now); left <= 0 || left > c.cfg.Tier2TTL {
			delete(c.shadow, k)
		}
	}
}
