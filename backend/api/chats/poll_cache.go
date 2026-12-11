package chats

import (
	"sync"
	"time"
)

// pollCache is a small, time-bounded and capacity-bounded map used to make the
// 5 s action-tasks poll cheap (ci#1270). The poll runs on every open client, so
// whatever it remembers has to expire on its own (a cached verdict may only be
// seconds old) and must never grow without a bound (a long-lived process must
// not accumulate one entry per chat ever seen).
//
// It is deliberately not an LRU: on overflow expired entries are dropped first
// and, if that is not enough, arbitrary entries are evicted. Every cached value
// here is a pure optimisation derived from the database, so losing one is
// always safe.
type pollCache[V any] struct {
	mu       sync.Mutex
	ttl      time.Duration
	capacity int
	now      func() time.Time
	entries  map[string]pollCacheEntry[V]
}

type pollCacheEntry[V any] struct {
	value   V
	expires time.Time
}

func newPollCache[V any](ttl time.Duration, capacity int) *pollCache[V] {
	if capacity < 1 {
		capacity = 1
	}
	return &pollCache[V]{
		ttl:      ttl,
		capacity: capacity,
		now:      time.Now,
		entries:  make(map[string]pollCacheEntry[V], capacity),
	}
}

// Get returns the unexpired value for key.
func (c *pollCache[V]) Get(key string) (V, bool) {
	var zero V
	if c == nil {
		return zero, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return zero, false
	}
	if !c.now().Before(entry.expires) {
		delete(c.entries, key)
		return zero, false
	}
	return entry.value, true
}

// Set stores value for key with the cache TTL, evicting when over capacity.
func (c *pollCache[V]) Set(key string, value V) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if len(c.entries) >= c.capacity {
		c.evictLocked(now)
	}
	c.entries[key] = pollCacheEntry[V]{value: value, expires: now.Add(c.ttl)}
}

// Delete drops a single entry; used when the cached value is known to be stale
// because the acting process just changed the underlying row.
func (c *pollCache[V]) Delete(key string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, key)
}

// Len reports the number of stored entries (including not-yet-swept expired
// ones) and exists for tests and bound assertions.
func (c *pollCache[V]) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

func (c *pollCache[V]) evictLocked(now time.Time) {
	for key, entry := range c.entries {
		if !now.Before(entry.expires) {
			delete(c.entries, key)
		}
	}
	for len(c.entries) >= c.capacity {
		evicted := false
		for key := range c.entries {
			delete(c.entries, key)
			evicted = true
			break
		}
		if !evicted {
			return
		}
	}
}
