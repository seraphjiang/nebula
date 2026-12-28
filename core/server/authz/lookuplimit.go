package authz

import (
	"sync"
	"time"
)

// lookupLimit is a sliding window counter per key (R50-05).
type lookupLimit struct {
	mu     sync.Mutex
	hits   map[string][]time.Time
	max    int
	window time.Duration
}

func newLookupLimit(max int, window time.Duration) *lookupLimit {
	return &lookupLimit{hits: map[string][]time.Time{}, max: max, window: window}
}

func (l *lookupLimit) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	keep := l.hits[key][:0]
	for _, h := range l.hits[key] {
		if now.Sub(h) < l.window {
			keep = append(keep, h)
		}
	}
	if len(keep) >= l.max {
		l.hits[key] = keep
		return false
	}
	l.hits[key] = append(keep, now)
	if len(l.hits) > 10000 {
		for k, v := range l.hits {
			if len(v) == 0 || now.Sub(v[len(v)-1]) >= l.window {
				delete(l.hits, k)
			}
		}
	}
	return true
}
