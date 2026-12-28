package scheduler

import (
	"context"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/audit"
)

// aggregator turns many similar events (bad signatures, replays, off schedule times, refused requests) into one audit row per key per
// minute with a count and the first and last time (R72-03, S-093): an attacker's request rate cannot become the audit store's write
// rate. A bucket is written when its minute has passed (on the next event for it or on flush) and at close. The table is bounded:
// beyond maxBuckets new keys share one "other" bucket.
type aggregator struct {
	mu sync.Mutex
	m  map[string]*bucket
}

type bucket struct {
	tenant, action, target, outcome string
	minute                          int64
	n                               int
	first, last                     time.Time
}

const maxBuckets = 5000

func newAggregator() *aggregator { return &aggregator{m: map[string]*bucket{}} }

func (b *bucket) entry() audit.Entry {
	return audit.Entry{Action: b.action, Target: b.target, Outcome: b.outcome, Tenant: b.tenant, Actor: "scheduler",
		Detail: map[string]any{"count": b.n, "first": b.first.UTC().Format(time.RFC3339), "last": b.last.UTC().Format(time.RFC3339)}}
}

// add counts one event and returns the rows that are complete now.
func (a *aggregator) add(tenantID, action, target, outcome string, now time.Time) []audit.Entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	k := tenantID + "\x00" + action + "\x00" + target
	b := a.m[k]
	if b == nil && len(a.m) >= maxBuckets {
		target = "other"
		k = tenantID + "\x00" + action + "\x00other"
		b = a.m[k]
	}
	var out []audit.Entry
	min := now.Unix() / 60
	if b != nil && b.minute != min {
		out = append(out, b.entry())
		b = nil
	}
	if b == nil {
		b = &bucket{tenant: tenantID, action: action, target: target, outcome: outcome, minute: min, first: now}
		a.m[k] = b
	}
	b.n++
	b.last = now
	return out
}

// flush returns the rows of every bucket whose minute is over (all of them when all is true).
func (a *aggregator) flush(now time.Time, all bool) []audit.Entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []audit.Entry
	min := now.Unix() / 60
	for k, b := range a.m {
		if all || b.minute != min {
			out = append(out, b.entry())
			delete(a.m, k)
		}
	}
	return out
}

func (s *Service) emit(ctx context.Context, rows []audit.Entry) {
	if s.o.Audit == nil {
		return
	}
	for _, e := range rows {
		if err := s.o.Audit.Record(ctx, e); err != nil {
			s.log.Warn("scheduler: aggregated audit row not written", "action", e.Action, "err", err)
		}
	}
}

// note records one aggregated event.
func (s *Service) note(tenantID, action, target, outcome string) {
	s.emit(context.Background(), s.agg.add(tenantID, action, target, outcome, s.o.Now()))
}

// FlushAudit writes the aggregated rows whose minute is over (all of them with all true). The service calls it every 20 seconds.
func (s *Service) FlushAudit(all bool) { s.emit(context.Background(), s.agg.flush(s.o.Now(), all)) }
