package vault

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

// Defaults for the unwrapped data key cache. The cache exists because every datasource query reads its
// credentials, and with a KMS provider each unwrap is a network call (latency, cost, throttling, and an outage
// would fail every query). Entries are short lived and bounded; a data key that is cached is only ever used to
// open the exact ciphertext it was wrapped for (the key includes a hash of the wrapped bytes).
const (
	DefaultDEKTTL       = 30 * time.Second
	DefaultDEKCacheSize = 1024
)

type dekEntry struct {
	key     []byte
	expires time.Time
}

type dekCache struct {
	ttl  time.Duration
	max  int
	mu   sync.Mutex
	m    map[string]dekEntry
	now  func() time.Time
	hits int
}

func newDEKCache(ttl time.Duration, max int) *dekCache {
	if max <= 0 {
		max = DefaultDEKCacheSize
	}
	return &dekCache{ttl: ttl, max: max, m: map[string]dekEntry{}, now: time.Now}
}

// cacheKey identifies one wrapped data key for one tenant, secret and master key id.
func cacheKey(tn, name, keyID string, wrapped []byte) string {
	h := sha256.Sum256(wrapped)
	return tn + "\x00" + name + "\x00" + keyID + "\x00" + hex.EncodeToString(h[:])
}

func (c *dekCache) get(k string) ([]byte, bool) {
	if c == nil || c.ttl <= 0 {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[k]
	if !ok {
		return nil, false
	}
	if !c.now().Before(e.expires) {
		clear(e.key)
		delete(c.m, k)
		return nil, false
	}
	c.hits++
	return append([]byte(nil), e.key...), true // a copy: a concurrent clear() must not zero a key a reader holds
}

func (c *dekCache) put(k string, key []byte) {
	if c == nil || c.ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= c.max {
		now := c.now()
		for kk, e := range c.m {
			if !now.Before(e.expires) {
				clear(e.key)
				delete(c.m, kk)
			}
		}
		for kk, e := range c.m { // still full: drop an arbitrary entry
			if len(c.m) < c.max {
				break
			}
			clear(e.key)
			delete(c.m, kk)
		}
	}
	c.m[k] = dekEntry{key: append([]byte(nil), key...), expires: c.now().Add(c.ttl)}
}

// clear forgets (and zeroes) every cached key. Called on every write, delete and rotation.
func (c *dekCache) clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.m {
		clear(e.key)
		delete(c.m, k)
	}
}
