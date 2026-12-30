package keikey

import (
	"sync"
	"sync/atomic"
	"time"

	"9router/proxy/internal/models"
)

// Auth cache tuning (F-6). Argon2id at 64 MiB is far too expensive to run on
// every single request, so verified keys are cached for a short window.
const (
	// CacheCapacity bounds the number of cached verifications.
	CacheCapacity = 256
	// CacheTTL is how long a verification stays valid. Mutations (delete,
	// toggle, rotate, update) clear the cache immediately via Clear(), and
	// expiry is still checked on every request.
	CacheTTL = 60 * time.Second
)

type entry struct {
	key     any
	expires time.Time
}

// Cache is a bounded, TTL'd verification cache keyed by LookupHash.
// It is safe for concurrent use; reads take a shared RLock on the fast path.
type Cache struct {
	mu      sync.RWMutex
	gen     atomic.Uint64
	entries map[string]entry
	ttl     time.Duration
	max     int
	// order preserves insertion order so eviction drops the oldest entry.
	order []string
}

// Gen returns the monotonic invalidation generation of this cache. Callers
// that run an expensive KDF (Argon2id) before populating the cache capture
// Gen() beforehand and use SetIfGen so a concurrent revoke/delete/update can
// never be overwritten by an in-flight verification.
func (c *Cache) Gen() uint64 {
	if c == nil {
		return 0
	}
	return c.gen.Load()
}

// NewCache returns a cache with the given TTL and capacity. Non-positive
// arguments fall back to the package defaults.
func NewCache(ttl time.Duration, capacity int) *Cache {
	if ttl <= 0 {
		ttl = CacheTTL
	}
	if capacity <= 0 {
		capacity = CacheCapacity
	}
	return &Cache{
		entries: make(map[string]entry, capacity),
		ttl:     ttl,
		max:     capacity,
		order:   make([]string, 0, capacity),
	}
}

func (c *Cache) Get(lookupHash string) (any, bool) {
	if c == nil || lookupHash == "" {
		return nil, false
	}
	now := time.Now()
	c.mu.RLock()
	e, ok := c.entries[lookupHash]
	c.mu.RUnlock()
	if !ok {
		return nil, false
	}
	if now.After(e.expires) {
		c.mu.Lock()
		if cur, still := c.entries[lookupHash]; still && time.Now().After(cur.expires) {
			c.removeLocked(lookupHash)
		}
		c.mu.Unlock()
		return nil, false
	}
	return e.key, true
}

func (c *Cache) Set(lookupHash string, key any) {
	if c == nil || lookupHash == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[lookupHash]; !exists {
		c.order = append(c.order, lookupHash)
	}
	c.entries[lookupHash] = entry{key: key, expires: time.Now().Add(c.ttl)}
	c.evictLocked()
}

// SetIfGen stores key only when no Clear or InvalidateByID occurred since
// expectedGen was sampled.
func (c *Cache) SetIfGen(lookupHash string, key any, expectedGen uint64) bool {
	if c == nil || lookupHash == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen.Load() != expectedGen {
		return false
	}
	if _, exists := c.entries[lookupHash]; !exists {
		c.order = append(c.order, lookupHash)
	}
	c.entries[lookupHash] = entry{key: key, expires: time.Now().Add(c.ttl)}
	c.evictLocked()
	return true
}

func (c *Cache) Len() int {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.entries)
}

// Clear drops all cached API key verifications immediately (used on key
// rotation, deactivation, deletion, or policy edits).
func (c *Cache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen.Add(1)
	clear(c.entries)
	c.order = c.order[:0]
}

func (c *Cache) evictLocked() {
	now := time.Now()
	live := c.order[:0]
	for _, k := range c.order {
		e, ok := c.entries[k]
		if !ok {
			continue
		}
		if now.After(e.expires) {
			delete(c.entries, k)
			continue
		}
		live = append(live, k)
	}
	c.order = live
	for len(c.entries) > c.max && len(c.order) > 0 {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, oldest)
	}
}

func (c *Cache) removeLocked(lookupHash string) {
	delete(c.entries, lookupHash)
	for i, k := range c.order {
		if k == lookupHash {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
}

var defaultAuthCache = NewCache(CacheTTL, CacheCapacity)

// DefaultAuthCache returns the process-wide verification cache.
func DefaultAuthCache() *Cache { return defaultAuthCache }

func (c *Cache) InvalidateByID(apiKeyID string) {
	if c == nil || apiKeyID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen.Add(1)
	for lookup, e := range c.entries {
		row, ok := e.key.(*models.APIKey)
		if ok && row.ID == apiKeyID {
			c.removeLocked(lookup)
		}
	}
}
