package extkv

import (
	"context"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/tenant"
)

// X25.p14-8: routine permitted cross reads fold into one audit row an hour with a count; a denial, a first-time pair, another person, caller, target,
// key or tenant is never merged.
func TestPermittedCrossReadsFoldIntoOneRowAnHour(t *testing.T) {
	aud := &recAudit{}
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	s := &Service{audit: aud, now: func() time.Time { return now }}
	as := func(tn, user string) context.Context {
		return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: user})
	}
	rows := func(outcome string) (n int) {
		for _, e := range aud.e {
			if e.Outcome == outcome {
				n++
			}
		}
		return
	}
	read := func(ctx context.Context, target, caller, what string) {
		s.auditCross(ctx, target, caller, "user", what, "ok")
	}

	a := as("A", "ann")
	for i := 0; i < 5; i++ { // one visit lists dashboards twice, over a day of visits
		read(a, "nebula.dashboards", "nebula.search", "list:dashboards:")
		now = now.Add(5 * time.Minute)
	}
	if rows("ok") != 1 {
		t.Fatalf("five routine reads in 25 minutes wrote %d rows", rows("ok"))
	}
	if aud.e[0].Detail["count"] != 1 || aud.e[0].Detail["caller"] != "nebula.search" || aud.e[0].Detail["what"] != "list:dashboards:" {
		t.Fatalf("first row says what happened: %+v", aud.e[0].Detail)
	}
	// not merged: another target, caller, person, key or tenant is its own first-time row
	read(a, "nebula.explorer", "nebula.search", "list:queries:")
	read(a, "nebula.dashboards", "nebula.other", "list:dashboards:")
	read(as("A", "bob"), "nebula.dashboards", "nebula.search", "list:dashboards:")
	read(a, "nebula.dashboards", "nebula.search", "get:dashboards:x")
	read(as("B", "ann"), "nebula.dashboards", "nebula.search", "list:dashboards:")
	if rows("ok") != 6 {
		t.Fatalf("distinct pairs are written at once: %d", rows("ok"))
	}
	// a denial is never folded, however often it repeats
	for i := 0; i < 4; i++ {
		s.auditCross(a, "nebula.dashboards", "nebula.search", "user", "list:dashboards:", "denied")
	}
	if rows("denied") != 4 {
		t.Fatalf("denials: %d", rows("denied"))
	}
	// an hour after the last row the next read writes one more, which says how many reads it covers
	now = now.Add(time.Hour)
	read(a, "nebula.dashboards", "nebula.search", "list:dashboards:")
	last := aud.e[len(aud.e)-1]
	if rows("ok") != 7 || last.Detail["count"] != 5 { // 4 folded since the first row, plus this one
		t.Fatalf("hourly row: ok=%d %+v", rows("ok"), last.Detail)
	}
	// the bookkeeping forgets what has been quiet for two windows
	now = now.Add(3 * time.Hour)
	read(as("A", "cy"), "nebula.dashboards", "nebula.search", "list:dashboards:")
	if n := len(s.folds); n != 1 {
		t.Fatalf("folds kept: %d", n)
	}
}
