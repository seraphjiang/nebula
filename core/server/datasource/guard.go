package datasource

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
)

// GuardLimits are the query budgets. A zero field disables that limit. Limits are read on every query for the
// calling context, so a hot-reloaded configuration and a tenant's own (lower) overrides take effect immediately.
type GuardLimits struct {
	TenantPerMinute     int // queries per tenant per minute (token bucket, burst = one minute)
	TokenPerMinute      int // queries per bearer token per minute
	MaxConcurrent       int // queries running at once per tenant
	TenantCostPerMinute int // estimated cost units per tenant per minute
	MaxQueryCost        int // a single query estimated above this is refused (422, not retryable as is)
}

// Guard enforces GuardLimits. It is safe for concurrent use.
type Guard struct {
	limits func(ctx context.Context) GuardLimits
	now    func() time.Time

	mu      sync.Mutex
	tenants map[string]*tenantState
	tokens  map[string]*bucket
	lastGC  time.Time
}

type tenantState struct {
	queries, cost bucket
	running       int
}

// bucket is a token bucket refilled continuously; capacity equals the per-minute rate.
type bucket struct {
	level float64
	at    time.Time
}

// take tries to remove n units. On failure it reports how long until n units are available.
func (b *bucket) take(now time.Time, perMinute int, n float64) (bool, time.Duration) {
	capacity := float64(perMinute)
	if b.at.IsZero() {
		b.level, b.at = capacity, now
	}
	b.level = math.Min(capacity, b.level+now.Sub(b.at).Seconds()*capacity/60)
	b.at = now
	if n > capacity {
		n = capacity // a query bigger than the whole budget is handled by MaxQueryCost; never wait forever
	}
	if b.level >= n {
		b.level -= n
		return true, 0
	}
	need := n - b.level
	return false, time.Duration(need / capacity * 60 * float64(time.Second))
}

// refund puts units back (a query that was admitted by one budget and refused by another).
func (b *bucket) refund(perMinute int, n float64) { b.level = math.Min(float64(perMinute), b.level+n) }

func NewGuard(limits func(ctx context.Context) GuardLimits) *Guard {
	return &Guard{limits: limits, now: time.Now, tenants: map[string]*tenantState{}, tokens: map[string]*bucket{}}
}

// EstimateCost is a deliberately simple, monotonic estimate in cost units: every query costs 1, plus 1 per 500
// rows it may return, plus 1 per day of the requested time range (rounded up). It exists to make wide, large
// queries count more against the budget than narrow ones, not to predict datasource load precisely.
func EstimateCost(maxRows int, from, to time.Time) int {
	c := 1 + maxRows/500
	if !from.IsZero() && to.After(from) {
		c += int(math.Ceil(to.Sub(from).Hours() / 24))
	}
	return c
}

// Admit reserves budget for one query. The returned release must be called when the query finishes. A refusal is
// a 429 rate_limited error with a Retry-After, except an over-sized single query which is a 422.
func (g *Guard) Admit(ctx context.Context, tenantID, tokenID string, cost int) (release func(), err error) {
	l := g.limits(ctx)
	if l == (GuardLimits{}) {
		return func() {}, nil
	}
	if l.MaxQueryCost > 0 && cost > l.MaxQueryCost {
		return nil, apierr.New(http.StatusUnprocessableEntity, "query_too_expensive",
			"this query is estimated at "+strconv.Itoa(cost)+" cost units, above the limit of "+strconv.Itoa(l.MaxQueryCost),
			"Reduce maxRows or narrow the time range.")
	}
	now := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.gc(now)
	ts := g.tenants[tenantID]
	if ts == nil {
		ts = &tenantState{}
		g.tenants[tenantID] = ts
	}
	deny := func(what string, wait time.Duration) (func(), error) {
		if wait < time.Second {
			wait = time.Second
		}
		return nil, apierr.RateLimited(what, "Retry after the time in the Retry-After header.", wait)
	}
	if l.MaxConcurrent > 0 && ts.running >= l.MaxConcurrent {
		return deny("this tenant already has "+strconv.Itoa(ts.running)+" queries running", time.Second)
	}
	if l.TokenPerMinute > 0 && tokenID != "" {
		b := g.tokens[tokenID]
		if b == nil {
			b = &bucket{}
			g.tokens[tokenID] = b
		}
		if ok, wait := b.take(now, l.TokenPerMinute, 1); !ok {
			return deny("this token exceeded its query rate of "+strconv.Itoa(l.TokenPerMinute)+" per minute", wait)
		}
	}
	if l.TenantPerMinute > 0 {
		if ok, wait := ts.queries.take(now, l.TenantPerMinute, 1); !ok {
			g.refundToken(l, tokenID)
			return deny("this tenant exceeded its query rate of "+strconv.Itoa(l.TenantPerMinute)+" per minute", wait)
		}
	}
	if l.TenantCostPerMinute > 0 {
		if ok, wait := ts.cost.take(now, l.TenantCostPerMinute, float64(cost)); !ok {
			g.refundToken(l, tokenID)
			if l.TenantPerMinute > 0 {
				ts.queries.refund(l.TenantPerMinute, 1)
			}
			return deny("this tenant exceeded its query cost budget of "+strconv.Itoa(l.TenantCostPerMinute)+" units per minute", wait)
		}
	}
	ts.running++
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			ts.running--
			g.mu.Unlock()
		})
	}, nil
}

func (g *Guard) refundToken(l GuardLimits, tokenID string) {
	if l.TokenPerMinute > 0 && tokenID != "" {
		if b := g.tokens[tokenID]; b != nil {
			b.refund(l.TokenPerMinute, 1)
		}
	}
}

// gc drops idle state so a long-running server does not grow with every token or tenant it ever saw.
func (g *Guard) gc(now time.Time) {
	if now.Sub(g.lastGC) < 5*time.Minute {
		return
	}
	g.lastGC = now
	for k, b := range g.tokens {
		if now.Sub(b.at) > 10*time.Minute {
			delete(g.tokens, k)
		}
	}
	for k, t := range g.tenants {
		if t.running == 0 && now.Sub(t.queries.at) > 10*time.Minute && now.Sub(t.cost.at) > 10*time.Minute {
			delete(g.tenants, k)
		}
	}
}
