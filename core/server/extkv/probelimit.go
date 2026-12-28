package extkv

import (
	"sync"
	"time"
)

// probeLimit bounds how often one person may run into somebody else's document id when creating (R50-01). The answer to such a
// create is the same hidden 404 as for any other id the person cannot reach; this bound, and the audit row for each hit, make the
// id space useless to enumerate or squat by guessing.
type probeLimit struct {
	mu     sync.Mutex
	hits   map[string][]time.Time
	max    int
	window time.Duration
	now    func() time.Time
}

func newProbeLimit(max int, window time.Duration) *probeLimit {
	return &probeLimit{hits: map[string][]time.Time{}, max: max, window: window, now: time.Now}
}

// allow records one hit for who and reports whether it is still within the budget.
func (l *probeLimit) allow(who string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.now()
	keep := l.hits[who][:0]
	for _, h := range l.hits[who] {
		if t.Sub(h) < l.window {
			keep = append(keep, h)
		}
	}
	if len(keep) >= l.max {
		l.hits[who] = keep
		return false
	}
	l.hits[who] = append(keep, t)
	if len(l.hits) > 10000 { // bound memory: forget idle people
		for k, v := range l.hits {
			if len(v) == 0 || t.Sub(v[len(v)-1]) >= l.window {
				delete(l.hits, k)
			}
		}
	}
	return true
}
