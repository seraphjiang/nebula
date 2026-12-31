package extkv

import (
	"context"
	"fmt"
	"strings"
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
	s.sweepFolds() // the sweep, not the read, drops what has been quiet for a window
	read(as("A", "cy"), "nebula.dashboards", "nebula.search", "list:dashboards:")
	if n := len(s.folds); n != 1 {
		t.Fatalf("folds kept: %d", n)
	}
}

// R101-01: the fold bookkeeping is bounded and cheap; a full map writes at once (more audit, never less).
func TestAHostileCallerCannotBloatOrStallTheFoldMap(t *testing.T) {
	aud := &recAudit{}
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	s := &Service{audit: aud, now: func() time.Time { return now }}
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "ann"})
	const n = 40000
	pad := strings.Repeat("x", 200)
	start := time.Now()
	for i := 0; i < n; i++ { // 40,000 distinct 200 byte prefixes of one caller, all in one window
		s.auditCross(ctx, "nebula.dashboards", "acme.hostile", "user", fmt.Sprintf("list:%s%d", pad, i), "ok")
	}
	if d := time.Since(start); d > 10*time.Second { // the unbounded version took 13 s here; this is generous for a slow machine
		t.Fatalf("40,000 distinct reads took %v", d)
	}
	s.foldMu.Lock()
	size := len(s.folds)
	s.foldMu.Unlock()
	if size > foldCap {
		t.Fatalf("the map holds %d entries, cap %d", size, foldCap)
	}
	if len(aud.e) != n { // each first read of a distinct key is written at once, also when the map is full
		t.Fatalf("%d rows for %d distinct reads", len(aud.e), n)
	}
	for _, e := range aud.e {
		if w, _ := e.Detail["what"].(string); len(w) > foldWhatMax+len("…") {
			t.Fatalf("a row carries %d bytes of what", len(w))
		}
	}
	if aud.e[0].Detail["whatLen"] == nil {
		t.Fatal("a truncated what says how long it was")
	}
	// a repeat inside the window of a key that is stored still folds
	before := len(aud.e)
	s.auditCross(ctx, "nebula.dashboards", "acme.hostile", "user", fmt.Sprintf("list:%s%d", pad, 0), "ok")
	if len(aud.e) != before {
		t.Fatal("a repeat of a stored key was written again")
	}
	// and a denial is never folded, full map or not
	for i := 0; i < 3; i++ {
		s.auditCross(ctx, "nebula.dashboards", "acme.hostile", "user", "list:x", "denied")
	}
	if len(aud.e) != before+3 {
		t.Fatal("denials were folded")
	}
	// different keys that share a long prefix are different entries (the key is a hash of the whole text, not the cut)
	s2 := &Service{audit: &recAudit{}, now: func() time.Time { return now }}
	s2.auditCross(ctx, "t", "c", "user", "list:"+pad+"A", "ok")
	s2.auditCross(ctx, "t", "c", "user", "list:"+pad+"B", "ok")
	if len(s2.audit.(*recAudit).e) != 2 {
		t.Fatal("two keys with the same first 128 bytes were merged")
	}
}

// R101-02: an entry that is dropped writes one closing row with its count; so does Close.
func TestADroppedFoldEntryWritesAClosingRow(t *testing.T) {
	aud := &recAudit{}
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	s := &Service{audit: aud, now: func() time.Time { return now }}
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "ann"})
	for i := 0; i < 3; i++ {
		s.auditCross(ctx, "nebula.dashboards", "nebula.search", "user", "list:dashboards:", "ok")
		now = now.Add(time.Minute)
	}
	if len(aud.e) != 1 {
		t.Fatalf("rows before the sweep: %d", len(aud.e))
	}
	s.sweepFolds() // inside the window nothing is dropped
	if len(aud.e) != 1 {
		t.Fatal("the sweep wrote early")
	}
	now = now.Add(3 * time.Hour)
	s.sweepFolds()
	if len(aud.e) != 2 {
		t.Fatalf("rows after the sweep: %d", len(aud.e))
	}
	c := aud.e[1]
	if c.Detail["count"] != 2 || c.Detail["closing"] != true || c.Tenant != "A" || c.Actor != "ann" || c.Target != "nebula.dashboards" || c.Detail["caller"] != "nebula.search" || c.Outcome != "ok" {
		t.Fatalf("closing row: %+v", c)
	}
	s.foldMu.Lock()
	n := len(s.folds)
	s.foldMu.Unlock()
	if n != 0 {
		t.Fatalf("the dropped entry stays: %d", n)
	}
	s.sweepFolds()
	if len(aud.e) != 2 {
		t.Fatal("a closing row is written once")
	}
	// an entry with nothing pending is dropped without a row
	s.auditCross(ctx, "nebula.dashboards", "nebula.search", "user", "list:x", "ok")
	now = now.Add(2 * time.Hour)
	s.sweepFolds()
	if len(aud.e) != 3 {
		t.Fatalf("a quiet entry wrote a row: %d", len(aud.e))
	}
	// shutdown writes what is pending
	for i := 0; i < 4; i++ {
		s.auditCross(ctx, "nebula.dashboards", "nebula.search", "user", "list:y", "ok")
	}
	s.flushFolds()
	if last := aud.e[len(aud.e)-1]; len(aud.e) != 5 || last.Detail["count"] != 3 || last.Detail["closing"] != true {
		t.Fatalf("flush: %d %+v", len(aud.e), last)
	}
}

// R167-04: the closing row of reads made with an extension token says so (via with the extension and the token id); a legacy header read of the
// same key is a different entry and its closing row carries no via.
func TestTheClosingRowOfATokenReadSaysVia(t *testing.T) {
	aud := &recAudit{}
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	s := &Service{audit: aud, now: func() time.Time { return now }}
	tok := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "ann", ExtID: "acme.page", TokenID: "ext:jti1"})
	hdr := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "ann"})
	for i := 0; i < 3; i++ {
		s.auditCross(tok, "nebula.dashboards", "acme.page", "user", "list:x", "ok")
		s.auditCross(hdr, "nebula.dashboards", "acme.page", "user", "list:x", "ok")
		now = now.Add(time.Minute)
	}
	now = now.Add(3 * time.Hour)
	s.sweepFolds()
	var viaRows, plainRows int
	for _, e := range aud.e {
		if e.Detail["closing"] != true {
			continue
		}
		if v, _ := e.Detail["via"].(map[string]any); v != nil && v["extension"] == "acme.page" && v["token"] == "ext:jti1" {
			viaRows++
		} else if e.Detail["via"] == nil {
			plainRows++
		}
	}
	if viaRows != 1 || plainRows != 1 {
		t.Fatalf("closing rows: via %d, plain %d, all %+v", viaRows, plainRows, aud.e)
	}
}
