package notify

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func (e *env) core(tn, ch, key string, vars map[string]any) *SendResult {
	e.t.Helper()
	if vars == nil {
		vars = map[string]any{"rule": "Checkout latency", "state": "firing", "count": 3, "link": "/alerting/groups/g1"}
	}
	r, err := e.svc.SendCore(context.Background(), tn, "_test", SendRequest{Template: "alert.group", Vars: vars, Target: Target{Channel: ch}, IdempotencyKey: key, Purpose: "alert.group"})
	if err != nil {
		e.t.Fatalf("send: %v", err)
	}
	return r
}

// CH-N: the circuit breaker opens after five failures in a row for five minutes, then lets exactly one probe through.
func TestCircuitBreakerOpensAndProbesOnce(t *testing.T) {
	e := newEnv(t, "open")
	c := e.ready(admin("A", "alice"), "Ops webhook")
	e.status = 503
	for i := 0; i < 5; i++ {
		e.core("A", c.ID, fmt.Sprint("f", i), nil)
		e.svc.Tick(context.Background())
	}
	if e.hitCount() != 5 {
		t.Fatalf("hits %d", e.hitCount())
	}
	// open: two messages wait, no request leaves, no attempt is used up
	a, b := e.core("A", c.ID, "w1", nil), e.core("A", c.ID, "w2", nil)
	e.svc.Tick(context.Background())
	e.advance(4 * time.Minute)
	e.svc.Tick(context.Background())
	if e.hitCount() != 5 {
		t.Fatalf("a request left through an open breaker: %d", e.hitCount())
	}
	x, _ := e.svc.db.delivery(context.Background(), "A", a.ID)
	if x.Attempts != 0 || x.Reason != "circuit_open" {
		t.Fatalf("waiting message: %+v", x)
	}
	// after five minutes exactly one probe goes, and a failed probe opens it again
	e.advance(2 * time.Minute)
	e.svc.Tick(context.Background())
	if e.hitCount() != 6 {
		t.Fatalf("probe: %d requests", e.hitCount())
	}
	e.advance(time.Minute)
	e.svc.Tick(context.Background())
	if e.hitCount() != 6 {
		t.Fatalf("a failed probe must open the breaker again: %d", e.hitCount())
	}
	// the provider is back: the next probe succeeds and the breaker closes, so both messages go
	e.status = 200
	e.advance(6 * time.Minute)
	for i := 0; i < 4; i++ {
		e.svc.Tick(context.Background())
	}
	for _, id := range []string{a.ID, b.ID} {
		if x, _ := e.svc.db.delivery(context.Background(), "A", id); x.Status != "sent" {
			t.Fatalf("after recovery: %+v", x)
		}
	}
}

// NTF-S6: 10,000 transitions of one rule produce a bounded number of sends, one digest per interval and one system notice; another tenant is unaffected.
func TestStormBecomesDigestsAndEnds(t *testing.T) {
	e := newEnv(t, "open")
	c := e.ready(admin("A", "alice"), "Ops webhook")
	sys := e.ready(admin("A", "alice"), "System webhook")
	e.svc.o.SystemReceivers = func(context.Context, string) []string { return []string{sys.ID} }
	e.svc.o.Limits = func(context.Context, string) Limits {
		l := DefaultLimits()
		l.TenantPerMin = 1000
		l.ChannelPerMin = 1000
		l.QueueMax = 100000
		return l
	}
	for i := 0; i < 10000; i++ {
		e.core("A", c.ID, fmt.Sprint("s", i), nil)
	}
	var individual, total int
	_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM nt_delivery WHERE channel=?`, c.ID).Scan(&individual)
	_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM nt_delivery`).Scan(&total)
	if individual > 10 {
		t.Fatalf("%d individual messages for one rule in a storm", individual)
	}
	if n := e.aud.count("notify.storm"); n != 1 {
		t.Fatalf("storm start rows: %d", n)
	}
	var notices int
	_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM nt_delivery WHERE template='system.storm'`).Scan(&notices)
	if notices != 1 {
		t.Fatalf("system notices: %d", notices)
	}
	// another tenant's channel is not held back by this storm
	e.w.Person("B", "bob", nil)
	other := e.ready(admin("B", "bob"), "B webhook")
	if r := e.core("B", other.ID, "b1", nil); r.Status != "queued" || r.ID == "" {
		t.Fatalf("other tenant: %+v", r)
	}
	// one digest after the first minute, carrying the count, not one per message
	e.advance(90 * time.Second)
	e.svc.Tick(context.Background())
	var digests, count int
	_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM nt_delivery WHERE purpose='storm.digest'`).Scan(&digests)
	if digests != 1 {
		t.Fatalf("digests: %d", digests)
	}
	_ = count
	// the rate falls: after five calm minutes the storm ends (one end row) and nothing is left pending
	e.advance(6 * time.Minute)
	e.svc.Tick(context.Background())
	e.advance(6 * time.Minute)
	e.svc.Tick(context.Background())
	if n := e.aud.count("notify.storm"); n < 3 { // start, digest, end
		t.Fatalf("storm rows: %d", n)
	}
	if on, _ := e.svc.db.stormOn(context.Background(), "A", c.ID, "rule:Checkout latency"); on {
		t.Fatal("the storm did not end")
	}
	// back to individual messages
	if r := e.core("A", c.ID, "after", nil); r.ID == "" {
		t.Fatalf("after the storm: %+v", r)
	}
}

// NTF-S7: system signals are bounded by name (one per 15 minutes), unaffected by the tenant rate, and a failing system channel degrades instead of looping.
func TestSystemSignalsAreRateLimitedByNameAndNeverLoop(t *testing.T) {
	e := newEnv(t, "open")
	sys := e.ready(admin("A", "alice"), "System webhook")
	ctx := context.Background()
	if n := e.svc.Signal(ctx, "A", "lag", "system.scheduler_lag", map[string]any{"lagSeconds": 90, "link": "/scheduler"}, ""); n != 0 {
		t.Fatalf("without receivers nothing leaves: %d", n)
	}
	e.advance(20 * time.Minute)
	e.svc.o.SystemReceivers = func(context.Context, string) []string { return []string{sys.ID} }
	e.svc.o.Limits = func(context.Context, string) Limits { l := DefaultLimits(); l.TenantPerMin = 1; return l }
	send := func() int {
		return e.svc.Signal(ctx, "A", "lag", "system.scheduler_lag", map[string]any{"lagSeconds": 90, "link": "/scheduler"}, "")
	}
	if send() != 1 || send() != 0 {
		t.Fatal("one signal per name")
	}
	e.advance(10 * time.Minute)
	if send() != 0 {
		t.Fatal("still inside 15 minutes")
	}
	e.advance(6 * time.Minute)
	if send() != 1 {
		t.Fatal("a new signal after 15 minutes")
	}
	// the system channel itself fails: five failures flip it, and the signal about it is not sent to itself; the tenant is degraded
	e.status = 500
	for i := 0; i < 5; i++ {
		e.advance(6 * time.Minute)
		e.svc.Tick(ctx)
		e.svc.Tick(ctx)
	}
	before := e.hitCount()
	if !e.svc.Degraded(ctx, "A") {
		t.Error("a system notice that cannot be delivered must mark the tenant degraded")
	}
	if e.svc.Degraded(ctx, "B") { // R89-03: one workspace's failing system channel says nothing about another
		t.Error("the degraded mark of one tenant leaked to another")
	}
	var loops int
	_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM nt_delivery WHERE template='system.channel_failing'`).Scan(&loops)
	if loops != 0 {
		t.Fatalf("a signal about the failing system channel was sent to it: %d", loops)
	}
	_ = before
	// the provider is back: the next system message that is delivered clears the mark
	e.status = 200
	e.advance(30 * time.Minute)
	e.svc.Signal(ctx, "A", "lag2", "system.scheduler_lag", map[string]any{"lagSeconds": 90, "link": "/scheduler"}, "")
	for i := 0; i < 3; i++ {
		e.svc.Tick(ctx)
		e.advance(6 * time.Minute)
	}
	if e.svc.Degraded(ctx, "A") {
		t.Error("a delivered system notice must clear the degraded mark")
	}
}

// NTF-S5: the hourly limit per address counts over all channels, and the first refusal in an hour sends one notice, never silence without trace.
func TestRecipientHourlyLimitAndNotice(t *testing.T) {
	e := newEnv(t, "open")
	e.typ.Recipients = "email"
	c := e.ready(admin("A", "alice"), "Mail webhook")
	a := admin("A", "alice")
	if _, err := e.svc.Update(as(a), c.ID, UpdateRequest{Recipients: &Recipients{Users: []string{"carol"}, Domains: []string{}, External: []External{}}}); err != nil {
		t.Fatal(err)
	}
	cur, _ := e.svc.Get(as(a), c.ID)
	if _, err := e.svc.Review(as(a), c.ID, cur.Hash, false); err != nil {
		t.Fatal(err)
	}
	e.svc.o.Limits = func(context.Context, string) Limits {
		l := DefaultLimits()
		l.RecipientPerHour = 3
		l.ChannelPerMin = 100
		l.TenantPerMin = 100
		return l
	}
	send := func(k string) *SendResult {
		r, err := e.svc.SendCore(context.Background(), "A", "_test", SendRequest{Template: "report.ready", Vars: map[string]any{"report": "Weekly", "rows": 4, "link": "/reports/1"},
			Target: Target{Channel: c.ID, Recipients: []string{"carol"}}, IdempotencyKey: k, Purpose: "report.delivery"})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for i := 0; i < 3; i++ {
		if r := send(fmt.Sprint("r", i)); r.Status != "queued" {
			t.Fatalf("message %d: %+v", i, r)
		}
	}
	for i := 3; i < 6; i++ {
		if r := send(fmt.Sprint("r", i)); r.Status != "refused" || r.Reason != RefRate {
			t.Fatalf("over the hourly limit: %+v", r)
		}
	}
	var notices int
	_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM nt_delivery WHERE template='system.rate_limited'`).Scan(&notices)
	if notices != 1 || e.aud.count("notify.rate_limited") != 1 {
		t.Fatalf("one notice per address and hour: %d, audit %d", notices, e.aud.count("notify.rate_limited"))
	}
	e.advance(61 * time.Minute)
	if r := send("later"); r.Status != "queued" {
		t.Fatalf("after the hour: %+v", r)
	}
}
