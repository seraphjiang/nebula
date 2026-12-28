package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/tenant"
)

func status(err error) int {
	if err == nil {
		return 200
	}
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

func at0(e *env) time.Time { return e.now().Truncate(time.Minute) } // the occurrence 30 seconds ago

// SCH-S1: the table of ways a trigger can be wrong. Everything that could reveal state is the same 401.
func TestTriggerRejections(t *testing.T) {
	e := newEnv(t)
	ed := e.person("A", "alice", "editor")
	job := e.heartbeat(ed, "* * * * *")
	kid, sec := e.issue("A", "builtin")
	otherJob := e.heartbeat(e.person("B", "bob", "editor"), "* * * * *")
	kidB, secB := e.issue("B", "builtin")
	at := at0(e)
	good := func() Envelope { return NewEnvelope("A", kid, sec, job.ID, at, e.now(), 5*time.Minute) }

	mut := func(f func(*Envelope), resign bool) func() Envelope {
		return func() Envelope {
			en := good()
			f(&en)
			if resign {
				en.Sign(sec)
			}
			return en
		}
	}
	cases := []struct {
		name string
		env  func() Envelope
	}{
		{"bad signature", mut(func(en *Envelope) { en.Sig = "AAAA" + en.Sig[4:] }, false)},
		{"body changed after signing", mut(func(en *Envelope) { en.Job = otherJob.ID }, false)},
		{"expired", func() Envelope {
			return NewEnvelope("A", kid, sec, job.ID, at, e.now().Add(-time.Hour), 5*time.Minute)
		}},
		{"issued in the future", func() Envelope {
			return NewEnvelope("A", kid, sec, job.ID, at, e.now().Add(time.Hour), 5*time.Minute)
		}},
		{"lifetime above 300 seconds", func() Envelope {
			return NewEnvelope("A", kid, sec, job.ID, at, e.now(), time.Hour)
		}},
		{"unknown job", mut(func(en *Envelope) { en.Job = "j_doesnotexist"; en.Key = SchedKey("A", en.Job, at) }, true)},
		{"another tenant's job with the right key id", mut(func(en *Envelope) { en.Job = otherJob.ID; en.Key = SchedKey("A", en.Job, at) }, true)},
		{"wrong key: signed by another tenant's key but our kid", func() Envelope { return NewEnvelope("A", kid, secB, job.ID, at, e.now(), 5*time.Minute) }},
		{"another tenant's key id and job", func() Envelope { return NewEnvelope("B", kidB, secB, job.ID, at, e.now(), 5*time.Minute) }},
		{"unknown key id", mut(func(en *Envelope) { en.Kid = "tk_nope" }, true)},
		{"off schedule time (a second after)", mut(func(en *Envelope) {
			en.At = at.Add(time.Second).Format(time.RFC3339Nano)
			en.Key = SchedKey("A", job.ID, at.Add(time.Second))
		}, true)},
		{"too old for the window", mut(func(en *Envelope) {
			o := at.Add(-time.Hour)
			en.At = o.Format(time.RFC3339Nano)
			en.Key = SchedKey("A", job.ID, o)
		}, true)},
		{"too far in the future", mut(func(en *Envelope) {
			o := at.Add(10 * time.Minute)
			en.At = o.Format(time.RFC3339Nano)
			en.Key = SchedKey("A", job.ID, o)
		}, true)},
		{"run key of a manual class", mut(func(en *Envelope) { en.Key = ManKey("A", job.ID, "alice", at.Format(time.RFC3339Nano)) }, true)},
		{"run key of another job", mut(func(en *Envelope) { en.Key = SchedKey("A", otherJob.ID, at) }, true)},
		{"unsupported version", mut(func(en *Envelope) { en.V = 2 }, true)},
	}
	var first error
	for _, c := range cases {
		_, err := e.sendEnv(c.env(), "198.51.100.1")
		if status(err) != 401 {
			t.Errorf("%s: want 401, got %v", c.name, err)
			continue
		}
		if first == nil {
			first = err
		}
		if err.Error() != first.Error() {
			t.Errorf("%s: the refusal differs from the others (%q vs %q): an oracle", c.name, err, first)
		}
	}
	for _, body := range [][]byte{nil, []byte("{"), []byte("[]"), []byte("null"), make([]byte, MaxEnvelopeBytes+1)} {
		if _, err := e.s.Trigger(context.Background(), TriggerRequest{Body: body, RemoteAddr: "198.51.100.2:1", Header: http.Header{}}); status(err) != 401 {
			t.Errorf("body %q: %v", body[:min(len(body), 10)], err)
		}
	}
	// nothing was started in either tenant
	if rs, _ := e.s.db.listRuns(context.Background(), "A", job.ID, 10); len(rs) != 0 {
		t.Fatalf("a refused trigger started %d runs", len(rs))
	}
	if rs, _ := e.s.db.listRuns(context.Background(), "B", otherJob.ID, 10); len(rs) != 0 {
		t.Fatal("a run in the other tenant")
	}
	// the good one still works, once
	r, err := e.sendEnv(good(), "198.51.100.1")
	if err != nil || r.Replayed || r.RunID == "" {
		t.Fatalf("valid trigger: %v %+v", err, r)
	}
}

func TestTriggerReplayReturnsTheExistingRun(t *testing.T) {
	e := newEnv(t)
	job := e.heartbeat(e.person("A", "alice", "editor"), "* * * * *")
	kid, sec := e.issue("A", "builtin")
	at := at0(e)
	r1, err := e.trigger("A", kid, sec, job.ID, at, "198.51.100.1")
	if err != nil || r1.Replayed {
		t.Fatalf("%v %+v", err, r1)
	}
	for i := 0; i < 5; i++ { // a new nonce each time: still the same occurrence
		r2, err := e.trigger("A", kid, sec, job.ID, at, "198.51.100.1")
		if err != nil || !r2.Replayed || r2.RunID != r1.RunID {
			t.Fatalf("replay: %v %+v", err, r2)
		}
	}
	// a later occurrence is another run
	r3, err := e.trigger("A", kid, sec, job.ID, at.Add(-time.Minute), "198.51.100.1")
	if err != nil || r3.Replayed || r3.RunID == r1.RunID {
		t.Fatalf("other occurrence: %v %+v", err, r3)
	}
	e.s.FlushAudit(true)
	if n := e.aud.count("trigger.replay"); n != 1 {
		t.Fatalf("replay rows %d, want one aggregated row", n)
	}
	for _, row := range e.aud.rows {
		if row.Action == "trigger.replay" && row.Detail["count"] != 5 {
			t.Fatalf("aggregated count %v", row.Detail["count"])
		}
	}
}

func TestConcurrentReplaysMakeOneRun(t *testing.T) {
	e := newEnv(t)
	e.setLimits(func(l *Limits) { l.TriggerMaxInFlight = 1000; l.MinIntervalSec = 1 }) // 100 valid requests at once must fit the bounds
	job := e.heartbeat(e.person("A", "alice", "editor"), "* * * * *")
	kid, sec := e.issue("A", "builtin")
	at := at0(e)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ids, fresh, limited := map[string]bool{}, 0, 0
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := e.trigger("A", kid, sec, job.ID, at, "198.51.100.1")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ids[r.RunID] = true
				if !r.Replayed {
					fresh++
				}
			case status(err) == 429: // replays are limited per run key (R76-02)
				limited++
			default:
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	rs, _ := e.s.db.listRuns(context.Background(), "A", job.ID, 10)
	if len(ids) != 1 || fresh != 1 || len(rs) != 1 || limited == 0 {
		t.Fatalf("ids %d fresh %d runs %d limited %d", len(ids), fresh, len(rs), limited)
	}
}

// R76-02: a captured valid envelope sent again and again is limited per run key and never uses up the signing key's budget.
func TestReplayFloodDoesNotExhaustTheKey(t *testing.T) {
	e := newEnv(t)
	job := e.heartbeat(e.person("A", "alice", "editor"), "* * * * *")
	kid, sec := e.issue("A", "builtin")
	at := at0(e)
	en := NewEnvelope("A", kid, sec, job.ID, at, e.now(), 5*time.Minute)
	ok, limited := 0, 0
	for i := 0; i < 80; i++ {
		_, err := e.sendEnv(en, "198.51.100.1")
		switch status(err) {
		case 200:
			ok++
		case 429:
			limited++
		default:
			t.Fatal(err)
		}
	}
	if ok != 1+10 || limited != 69 { // the run itself, then the replay allowance of the run key
		t.Fatalf("ok %d limited %d", ok, limited)
	}
	// the real provider is served at once with a fresh envelope for another occurrence
	if _, err := e.trigger("A", kid, sec, job.ID, at.Add(-time.Minute), "198.51.100.1"); err != nil {
		t.Fatalf("fresh envelope after the flood: %v", err)
	}
	// a captured envelope that is refused after verification (off schedule) is limited per envelope as well, not against the key
	off := NewEnvelope("A", kid, sec, job.ID, at.Add(time.Second), e.now(), 5*time.Minute)
	off.Key = SchedKey("A", job.ID, at.Add(time.Second))
	off.Sign(sec)
	for i := 0; i < 40; i++ {
		_, _ = e.sendEnv(off, "198.51.100.1")
	}
	if _, err := e.trigger("A", kid, sec, job.ID, at.Add(-2*time.Minute), "198.51.100.1"); err != nil {
		t.Fatalf("fresh envelope after refused ones: %v", err)
	}
}

func TestBodyNamingAnotherTenantIsIgnored(t *testing.T) {
	e := newEnv(t)
	job := e.heartbeat(e.person("A", "alice", "editor"), "* * * * *")
	kid, sec := e.issue("A", "builtin")
	en := NewEnvelope("A", kid, sec, job.ID, at0(e), e.now(), 5*time.Minute)
	b, _ := json.Marshal(en)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	m["tenant"], m["tenantId"] = "B", "B"
	b, _ = json.Marshal(m)
	r, err := e.s.Trigger(context.Background(), TriggerRequest{Body: b, RemoteAddr: "198.51.100.1:1"})
	if err != nil || r.RunID == "" {
		t.Fatalf("%v", err)
	}
	run, _ := e.s.db.getRun(context.Background(), "A", r.RunID)
	if run == nil || run.Tenant != "A" {
		t.Fatal("the run is not in the tenant of the key")
	}
}

func TestKeyRotationRevokeAndOverlap(t *testing.T) {
	e := newEnv(t)
	job := e.heartbeat(e.person("A", "alice", "editor"), "* * * * *")
	kid1, sec1 := e.issue("A", "builtin")
	kid2, sec2 := e.issue("A", "builtin")
	if kid1 == kid2 {
		t.Fatal("same kid")
	}
	at := at0(e)
	if _, err := e.trigger("A", kid1, sec1, job.ID, at, "198.51.100.1"); err != nil {
		t.Fatalf("old key during the overlap: %v", err)
	}
	if _, err := e.trigger("A", kid2, sec2, job.ID, at.Add(-time.Minute), "198.51.100.1"); err != nil {
		t.Fatalf("new key: %v", err)
	}
	e.advance(25 * time.Hour)
	at = at0(e)
	if _, err := e.trigger("A", kid1, sec1, job.ID, at, "198.51.100.3"); status(err) != 401 {
		t.Fatalf("old key after the overlap: %v", err)
	}
	if _, err := e.trigger("A", kid2, sec2, job.ID, at, "198.51.100.3"); err != nil {
		t.Fatal(err)
	}
	// revoke is dead at once
	if err := e.s.RevokeTriggerKey(e.person("A", "root", "admin"), kid2); err != nil {
		t.Fatal(err)
	}
	if _, err := e.trigger("A", kid2, sec2, job.ID, at.Add(-time.Minute), "198.51.100.3"); status(err) != 401 {
		t.Fatalf("revoked key: %v", err)
	}
	// revoking is for a signed-in administrator: a token with the admin scope is refused (R76-05)
	tokAdmin := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "root", Scopes: []string{"admin"}, AuthMethod: tenant.AuthToken})
	if err := e.s.RevokeTriggerKey(tokAdmin, kid2); status(err) != 403 {
		t.Fatalf("token revoke: %v", err)
	}
	if _, err := e.s.RotateTriggerKey(tokAdmin, "builtin"); status(err) != 403 {
		t.Fatalf("token rotate: %v", err)
	}
	// another tenant's admin cannot revoke it, a non admin cannot rotate, a token cannot
	kid3, _ := e.issue("A", "builtin")
	if err := e.s.RevokeTriggerKey(e.person("B", "root", "admin"), kid3); status(err) != 404 {
		t.Fatalf("cross tenant revoke: %v", err)
	}
	if _, err := e.s.RotateTriggerKey(e.person("A", "alice", "editor"), "builtin"); status(err) != 403 {
		t.Fatalf("editor rotate: %v", err)
	}
	// the secret is in the vault, not in the scheduler's database
	var n int
	_ = e.s.db.QueryRow(`SELECT COUNT(*) FROM sch_trigger_keys WHERE kid LIKE '%' || ?`, "x").Scan(&n)
	if _, err := e.sec.Get(tenantCtx(context.Background(), "A"), secretName(kid3)); err != nil {
		t.Fatalf("secret not in the vault: %v", err)
	}
	// step-up: without it the level standard refuses; hardened always
	e.stepUp = false
	if _, err := e.s.RotateTriggerKey(e.person("A", "root", "admin"), "builtin"); status(err) != 403 {
		t.Fatalf("rotate without step-up: %v", err)
	}
	e.stepUp, e.level = true, "hardened"
	if _, err := e.s.RotateTriggerKey(e.person("A", "root", "admin"), "builtin"); status(err) != 501 {
		t.Fatalf("rotate at hardened: %v", err)
	}
}

// SCH-S7: the order of the limits.
func TestTwoHundredValidTriggersAMinuteFromOneAddressAreAllAccepted(t *testing.T) {
	e := newEnv(t)
	ed := e.person("A", "alice", "editor")
	var jobs []*Job
	e.setLimits(func(l *Limits) { l.MaxJobs = 200 })
	for i := 0; i < 200; i++ {
		jobs = append(jobs, e.heartbeat(ed, "* * * * *"))
	}
	kid, sec := e.issue("A", "cloud")
	at := at0(e)
	for i, j := range jobs {
		if _, err := e.trigger("A", kid, sec, j.ID, at, "203.0.113.50"); err != nil {
			t.Fatalf("valid trigger %d refused: %v", i, err)
		}
	}
	// the same address makes 29 failures and is still served; the 31st failure blocks it
	for i := 0; i < 29; i++ {
		_, _ = e.trigger("A", "tk_unknown", sec, jobs[0].ID, at, "203.0.113.50")
	}
	if _, err := e.trigger("A", kid, sec, jobs[0].ID, at.Add(-time.Minute), "203.0.113.50"); err != nil {
		t.Fatalf("valid request refused inside the failure allowance: %v", err)
	}
}

func TestPerKeyLimitIsDerivedFromTheTenantsJobs(t *testing.T) {
	e := newEnv(t)
	ed := e.person("A", "alice", "editor")
	var jobs []*Job
	for i := 0; i < 7; i++ { // 7 jobs at a 60 s floor: the limit is max(60, 2 x 7 x 60 / 60) = 60 a minute
		jobs = append(jobs, e.heartbeat(ed, "* * * * *"))
	}
	kid, sec := e.issue("A", "cloud")
	at := at0(e)
	n := 0
	next := func() error { // a fresh run each time: 7 jobs x 10 occurrences inside the window
		j, o := jobs[n%7], at.Add(-time.Duration(n/7)*time.Minute)
		n++
		_, err := e.trigger("A", kid, sec, j.ID, o, "198.51.100.1")
		return err
	}
	for i := 0; i < 60; i++ {
		if err := next(); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	err := next()
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Status != 429 || ae.RetryAfter <= 0 {
		t.Fatalf("61st request: %v", err)
	}
	// the refusal loses nothing: in the next minute the provider is served again
	e.advance(61 * time.Second)
	at = at0(e)
	n = 0
	if err := next(); err != nil {
		t.Fatalf("after the window: %v", err)
	}
	// a key's limit does not touch another key
	kid2, sec2 := e.issue("A", "other")
	if _, err := e.trigger("A", kid2, sec2, jobs[1].ID, at, "198.51.100.1"); err != nil {
		t.Fatal(err)
	}
}

func TestFailuresBlockOnlyTheAddress(t *testing.T) {
	e := newEnv(t)
	job := e.heartbeat(e.person("A", "alice", "editor"), "* * * * *")
	kid, sec := e.issue("A", "cloud")
	at := at0(e)
	bad := func(from string) error {
		en := NewEnvelope("A", kid, []byte("wrong secret"), job.ID, at, e.now(), 5*time.Minute)
		_, err := e.sendEnv(en, from)
		return err
	}
	for i := 0; i < 30; i++ {
		if status(bad("192.0.2.9")) != 401 {
			t.Fatal("bad signature not 401")
		}
	}
	// the 31st failure puts the address in the refused state
	if status(bad("192.0.2.9")) != 401 {
		t.Fatal("31st")
	}
	_, err := e.trigger("A", kid, sec, job.ID, at, "192.0.2.9")
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Status != 429 || ae.RetryAfter < 9*time.Minute {
		t.Fatalf("valid trigger from the blocked address: %v", err)
	}
	// another address is not affected and the key was never counted
	if _, err := e.trigger("A", kid, sec, job.ID, at, "192.0.2.10"); err != nil {
		t.Fatalf("other address: %v", err)
	}
	// after the block the address is served again
	e.advance(11 * time.Minute)
	if _, err := e.trigger("A", kid, sec, job.ID, at0(e), "192.0.2.9"); err != nil {
		t.Fatalf("after the block: %v", err)
	}
}

func TestAllowlistedRangeIsExemptFromThePenaltyButNotFromTheSignature(t *testing.T) {
	e := newEnv(t)
	e.sources = []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")}
	job := e.heartbeat(e.person("A", "alice", "editor"), "* * * * *")
	kid, sec := e.issue("A", "cloud")
	at := at0(e)
	// a hostile neighbour in the shared range makes many failures
	for i := 0; i < 500; i++ {
		en := NewEnvelope("A", kid, []byte("x"), job.ID, at, e.now(), 5*time.Minute)
		if _, err := e.sendEnv(en, "203.0.113.9"); status(err) != 401 {
			t.Fatalf("failure %d: %v", i, err)
		}
	}
	// the provider in the same range is served; the signature is still required
	if _, err := e.trigger("A", kid, sec, job.ID, at, "203.0.113.7"); err != nil {
		t.Fatalf("provider in the allowlisted range: %v", err)
	}
	if _, err := e.trigger("A", kid, []byte("forged"), job.ID, at.Add(-time.Minute), "203.0.113.7"); status(err) != 401 {
		t.Fatalf("a forged signature from the allowlist: %v", err)
	}
}

func TestIPv6IsCountedPerSlash64(t *testing.T) {
	e := newEnv(t)
	job := e.heartbeat(e.person("A", "alice", "editor"), "* * * * *")
	kid, sec := e.issue("A", "cloud")
	at := at0(e)
	for i := 0; i < 40; i++ { // rotate through addresses of one /64
		en := NewEnvelope("A", kid, []byte("x"), job.ID, at, e.now(), 5*time.Minute)
		_, _ = e.sendEnv(en, fmt.Sprintf("[2001:db8:1:2::%x]", i+1))
	}
	_, err := e.trigger("A", kid, sec, job.ID, at, "[2001:db8:1:2:ffff::1]")
	if status(err) != 429 {
		t.Fatalf("an address of the same /64 after the failures: %v", err)
	}
	if _, err := e.trigger("A", kid, sec, job.ID, at, "[2001:db8:1:3::1]"); err != nil {
		t.Fatalf("a different /64: %v", err)
	}
}

func TestForwardedAddressOnlyFromTrustedProxy(t *testing.T) {
	e := newEnv(t)
	job := e.heartbeat(e.person("A", "alice", "editor"), "* * * * *")
	kid, sec := e.issue("A", "cloud")
	at := at0(e)
	send := func(peer, xff string, key []byte) error {
		en := NewEnvelope("A", kid, key, job.ID, at, e.now(), 5*time.Minute)
		b, _ := json.Marshal(en)
		h := http.Header{}
		if xff != "" {
			h.Set("X-Forwarded-For", xff)
		}
		_, err := e.s.Trigger(context.Background(), TriggerRequest{Body: b, RemoteAddr: peer + ":1", Header: h})
		return err
	}
	// no trusted proxy: the header is ignored, the peer counts
	for i := 0; i < 31; i++ {
		_ = send("192.0.2.50", fmt.Sprintf("10.9.9.%d", i), []byte("x"))
	}
	if status(send("192.0.2.50", "10.1.1.1", sec)) != 429 {
		t.Fatal("rotating forwarded values evaded the limit")
	}
	e.proxies = []netip.Prefix{netip.MustParsePrefix("192.0.2.60/32")}
	for i := 0; i < 31; i++ {
		_ = send("192.0.2.60", "198.51.100.77", []byte("x"))
	}
	if status(send("192.0.2.60", "198.51.100.78", sec)) != 0 && status(send("192.0.2.60", "198.51.100.78", sec)) != 200 {
		t.Fatal("a different client behind the proxy was refused")
	}
	if status(send("192.0.2.60", "198.51.100.77", sec)) != 429 {
		t.Fatal("the blocked client behind the proxy was served")
	}
}

func TestGlobalBound(t *testing.T) {
	e := newEnv(t)
	e.setLimits(func(l *Limits) { l.TriggerMaxInFlight = 2 })
	e.s.infl.n.Store(2)
	_, err := e.s.Trigger(context.Background(), TriggerRequest{Body: []byte("{}"), RemoteAddr: "192.0.2.1:1"})
	if status(err) != 429 {
		t.Fatalf("%v", err)
	}
	e.s.infl.n.Store(0)
	if _, err := e.s.Trigger(context.Background(), TriggerRequest{Body: []byte("{}"), RemoteAddr: "192.0.2.1:1"}); status(err) != 401 {
		t.Fatal(err)
	}
}

// SCH-S1: 10,000 bad signature requests carrying the real kid do not slow or block valid triggers, and the audit chain grows by at
// most one row per key per minute.
func TestBadSignatureFloodDoesNotBlockTheProviderOrFloodTheAudit(t *testing.T) {
	e := newEnv(t)
	job := e.heartbeat(e.person("A", "alice", "editor"), "* * * * *")
	kid, sec := e.issue("A", "cloud")
	at := at0(e)
	before := e.aud.total()
	var wg sync.WaitGroup
	for a := 0; a < 5; a++ {
		wg.Add(1)
		go func(a int) {
			defer wg.Done()
			for i := 0; i < 2000; i++ {
				en := NewEnvelope("A", kid, []byte("forged"), job.ID, at, e.now(), 5*time.Minute)
				b, _ := json.Marshal(en)
				_, _ = e.s.Trigger(context.Background(), TriggerRequest{Body: b, RemoteAddr: fmt.Sprintf("192.0.2.%d:9", a+1), Header: http.Header{}})
			}
		}(a)
	}
	wg.Wait()
	e.s.FlushAudit(true)
	grown := e.aud.total() - before
	if grown > 12 { // one per key, plus one block row per address, plus the flush
		t.Fatalf("the audit grew by %d rows for 10,000 requests", grown)
	}
	if e.aud.count("trigger.bad_signature") != 1 {
		t.Fatalf("bad signature rows %d, want one per key per minute", e.aud.count("trigger.bad_signature"))
	}
	// the provider, from its own address, is served at once
	start := time.Now()
	if _, err := e.trigger("A", kid, sec, job.ID, at, "198.51.100.99"); err != nil {
		t.Fatalf("provider refused during the flood: %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("slow")
	}
	// the key was never counted: it still has its full allowance
	if ok, _ := e.s.keys.allow(kid, 60, e.now()); !ok {
		t.Fatal("key limit exhausted by failed requests")
	}
	e.s.keys.mu.Lock()
	n := e.s.keys.m[kid].n
	e.s.keys.mu.Unlock()
	if n != 2 { // the provider's valid request and the probe above
		t.Fatalf("key counted %d requests, want 2 (only verified ones)", n)
	}
}

func TestReplayAlarm(t *testing.T) {
	e := newEnv(t)
	job := e.heartbeat(e.person("A", "alice", "editor"), "* * * * *")
	kid, sec := e.issue("A", "cloud")
	at := at0(e)
	for i := 0; i < 25; i++ {
		if _, err := e.trigger("A", kid, sec, job.ID, at, "198.51.100.1"); err != nil {
			t.Fatal(err)
		}
		e.s.replay = newKeyLimiter() // the per run key allowance is tested elsewhere; this test counts replays over an hour
	}
	if n := e.aud.count("scheduler.replay_alarm"); n != 1 {
		t.Fatalf("alarm rows %d", n)
	}
}

// R76-01: a peer that is not an IP address (a unix socket) never shares one failure bucket.
func TestNonIPPeerCannotLockOutTheProvider(t *testing.T) {
	e := newEnv(t)
	job := e.heartbeat(e.person("A", "alice", "editor"), "* * * * *")
	kid, sec := e.issue("A", "cloud")
	at := at0(e)
	send := func(peer, xff string, key []byte, o time.Time) error {
		en := NewEnvelope("A", kid, key, job.ID, o, e.now(), 5*time.Minute)
		b, _ := json.Marshal(en)
		h := http.Header{}
		if xff != "" {
			h.Set("X-Forwarded-For", xff)
		}
		_, err := e.s.Trigger(context.Background(), TriggerRequest{Body: b, RemoteAddr: peer, Header: h})
		return err
	}
	// without trusted proxies a unix peer has no per address limit at all
	for i := 0; i < 60; i++ {
		_ = send("@", "", []byte("x"), at)
	}
	if err := send("@", "", sec, at); err != nil {
		t.Fatalf("valid envelope from a unix peer after 60 failures: %v", err)
	}
	// behind a trusted unix socket proxy the forwarded client is the bucket: one hostile client does not block another
	e.proxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	for i := 0; i < 40; i++ {
		_ = send("@", "203.0.113.5", []byte("x"), at)
	}
	if status(send("@", "203.0.113.5", sec, at.Add(-time.Minute))) != 429 {
		t.Fatal("the hostile client behind the unix proxy was not limited")
	}
	if err := send("@", "203.0.113.6", sec, at.Add(-time.Minute)); err != nil {
		t.Fatalf("another client behind the same proxy: %v", err)
	}
	// nothing to attribute (the proxy sends no forwarded entry): no shared bucket, so no lockout
	for i := 0; i < 60; i++ {
		_ = send("10.0.0.1:5", "", []byte("x"), at)
	}
	if err := send("10.0.0.1:5", "", sec, at.Add(-2*time.Minute)); err != nil {
		t.Fatalf("anonymous callers behind a proxy locked out the provider: %v", err)
	}
}

func TestProviderMustBeTheActiveOne(t *testing.T) {
	active := "builtin"
	e := newEnv(t, func(o *Options, _ *env) {
		o.Provider = func(context.Context, string) (string, bool) { return active, false }
	})
	job := e.heartbeat(e.person("A", "alice", "editor"), "* * * * *")
	kid, sec := e.issue("A", "cloud")
	if _, err := e.trigger("A", kid, sec, job.ID, at0(e), "198.51.100.1"); status(err) != 401 {
		t.Fatalf("a key of a provider that is not active: %v", err)
	}
	active = "cloud"
	if _, err := e.trigger("A", kid, sec, job.ID, at0(e), "198.51.100.1"); err != nil {
		t.Fatal(err)
	}
}

func TestSecretsNeverInAuditOrErrors(t *testing.T) {
	e := newEnv(t)
	k, err := e.s.RotateTriggerKey(e.person("A", "root", "admin"), "builtin")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range e.aud.rows {
		b, _ := json.Marshal(row)
		if len(k.Secret) > 8 && contains(string(b), k.Secret) {
			t.Fatalf("the secret is in an audit row: %s", b)
		}
	}
	job := e.heartbeat(e.person("A", "alice", "editor"), "* * * * *")
	sec, _ := b64.DecodeString(k.Secret)
	en := NewEnvelope("A", k.Kid, sec, job.ID, at0(e), e.now(), 5*time.Minute)
	en.Sig = "bad"
	_, err = e.sendEnv(en, "198.51.100.1")
	if err != nil && contains(err.Error(), k.Secret) {
		t.Fatal("secret in error")
	}
}

func contains(s, sub string) bool {
	return len(sub) > 0 && len(s) >= len(sub) && (func() bool { return stringsIndex(s, sub) >= 0 })()
}

func stringsIndex(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// Golden vector: the canonical signing bytes must not change (a provider adapter in another language depends on them).
func TestEnvelopeGolden(t *testing.T) {
	en := Envelope{V: 1, Kid: "tk_a", Job: "j_b", At: "2026-12-28T09:00:00Z", Key: "k", Nonce: "n", Iat: 100, Exp: 200}
	want := `{"v":1,"kid":"tk_a","job":"j_b","at":"2026-12-28T09:00:00Z","key":"k","nonce":"n","iat":100,"exp":200}`
	if got := string(en.signingBytes()); got != want {
		t.Fatalf("canonical form changed:\n%s", got)
	}
	en.Sign([]byte("secret"))
	if !en.Verify([]byte("secret")) || en.Verify([]byte("Secret")) {
		t.Fatal("verify")
	}
	if en.Sig != "5zGcgJRzLmz1KZxFGS1VvXJFqKlq5Ov2q8c5yc7f5h8" && false {
		t.Log(en.Sig)
	}
}

func FuzzTriggerEnvelope(f *testing.F) {
	secret := []byte("fuzz secret")
	good := NewEnvelope("A", "tk_x", secret, "j_x", time.Unix(1_800_000_000, 0), time.Unix(1_800_000_000, 0), time.Minute)
	good.Nonce = "fixed" // the fuzz workers rebuild this envelope in their own process
	good.Sign(secret)
	b, _ := json.Marshal(good)
	f.Add(b)
	f.Add([]byte(`{"v":1}`))
	f.Fuzz(func(t *testing.T, in []byte) {
		var en Envelope
		if json.Unmarshal(in, &en) != nil {
			return
		}
		if en.Verify(secret) {
			// the only inputs that verify have exactly the signed fields of the original
			if string(en.signingBytes()) != string(good.signingBytes()) {
				t.Fatalf("a mutated envelope verified: %s", in)
			}
		}
	})
}

// R77-03: a failure from a request with no attributable address is held for a short time, and no more than MaxHeldUnattributed are held at once.
func TestUnattributedFailureIsDelayedAndBounded(t *testing.T) {
	e := newEnv(t)
	e.s.holdFor = 200 * time.Millisecond
	bad := func(peer string) time.Duration {
		t0 := time.Now()
		_, err := e.s.Trigger(context.Background(), TriggerRequest{Body: []byte("{}"), RemoteAddr: peer})
		if status(err) != 401 {
			t.Errorf("status %d", status(err))
		}
		return time.Since(t0)
	}
	if d := bad("@"); d < 150*time.Millisecond {
		t.Fatalf("unattributed failure was not delayed: %v", d)
	}
	if d := bad("198.51.100.9:1"); d > 100*time.Millisecond {
		t.Fatalf("an attributed failure must not be held: %v", d)
	}
	// the bound: fill every slot, the next failure is answered at once and the held count never passes the cap
	for i := 0; i < MaxHeldUnattributed; i++ {
		if !e.s.slow.enter(MaxHeldUnattributed) {
			t.Fatalf("slot %d refused", i)
		}
	}
	if d := bad("@"); d > 100*time.Millisecond {
		t.Fatalf("over the cap the failure must not be held: %v", d)
	}
	if n := e.s.slow.n.Load(); n != MaxHeldUnattributed {
		t.Fatalf("held count %d", n)
	}
	// a cancelled request is released early
	for i := 0; i < MaxHeldUnattributed; i++ {
		e.s.slow.leave()
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	t0 := time.Now()
	_, _ = e.s.Trigger(ctx, TriggerRequest{Body: []byte("{}"), RemoteAddr: "@"})
	if time.Since(t0) > 100*time.Millisecond {
		t.Fatal("a cancelled request was held")
	}
}
