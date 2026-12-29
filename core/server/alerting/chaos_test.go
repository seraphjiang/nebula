//go:build schedulerfault

package alerting

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/notify"
)

// Chaos cases of the job kind alert.evaluate (X34.2e-4, ALERTING 15 CH-A; run with go test -tags schedulerfault). The scheduler's own cases
// (CH-S1 to CH-S12) decide when a run starts again; these decide what a run that starts again does to alerts: no second notification for one
// state change, no lost one, no state change from a repeated or reordered round.

// dedupeNotify behaves like the notification service on an idempotency key: the same key is queued once.
type dedupeNotify struct {
	mu   sync.Mutex
	seen map[string]bool
	n    int // messages queued (distinct keys)
	all  int // calls
}

func (d *dedupeNotify) SendCore(_ context.Context, _, _ string, req notify.SendRequest) (*notify.SendResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.all++
	if d.seen == nil {
		d.seen = map[string]bool{}
	}
	if !d.seen[req.IdempotencyKey] {
		d.seen[req.IdempotencyKey] = true
		d.n++
	}
	return &notify.SendResult{Status: "queued"}, nil
}
func (d *dedupeNotify) Signal(context.Context, string, string, string, map[string]any, string) int {
	return 0
}

func chaosEnv(t *testing.T) (*evalEnv, *dedupeNotify) {
	ee := newEvalEnv(t)
	dn := &dedupeNotify{}
	ee.svc.o.Notify = dn
	ee.policy()
	return ee, dn
}

// CH-A1: the process dies after the message was queued and before the outbox row was closed: the next drain sends the same key again, which
// the notification service refuses to queue twice.
func TestCHA1DiedBetweenSendAndClose(t *testing.T) {
	ee, dn := chaosEnv(t)
	g := ee.group(ee.ed, "api")
	ee.ruleQ(g, "Latency", "q1")
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(9, nil), nil)
	ee.eval(g)
	if dn.n != 1 {
		t.Fatalf("%d", dn.n)
	}
	if _, err := ee.svc.db.Exec(`UPDATE al_outbox SET done_at=0, result=''`); err != nil { // the close never happened
		t.Fatal(err)
	}
	ee.eval(g)
	if dn.n != 1 || dn.all < 2 || ee.svc.PendingNotices(context.Background(), "A") != 0 {
		t.Fatalf("queued=%d calls=%d", dn.n, dn.all)
	}
}

// CH-A2: the scheduler delivers the same trigger twice, and a retry of a run that ended after its effects (CH-S2): the state does not move
// again and nothing more is sent.
func TestCHA2DuplicateAndRepeatedRounds(t *testing.T) {
	ee, dn := chaosEnv(t)
	g := ee.group(ee.ed, "api")
	r := ee.ruleQ(g, "Latency", "q1")
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(9, nil), nil)
	for i := 0; i < 5; i++ {
		if _, err := ee.eval(g); err != nil {
			t.Fatal(err)
		}
	}
	evs, _ := ee.svc.db.events(context.Background(), "A", r.ID, 50, false)
	if dn.n != 1 || len(evs) != 1 {
		t.Fatalf("queued=%d events=%d", dn.n, len(evs))
	}
}

// CH-A3: the process dies in the middle of a group (the second query never returns): the first rule is committed, the retry finishes the second
// and repeats nothing.
func TestCHA3DiedInTheMiddleOfAGroup(t *testing.T) {
	ee, dn := chaosEnv(t)
	g := ee.group(ee.ed, "api")
	ee.ruleQ(g, "Rule A", "q1")
	ee.ruleQ(g, "Rule B", "q2")
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(9, nil), nil)
	ee.answer("q2", vec(9, nil), nil)
	var died bool
	base := ee.svc.o.Query
	ee.svc.o.Query = func(ctx context.Context, q QueryRequest) ([]connector.Frame, error) {
		if q.Text == "q2" && !died {
			died = true
			panic("killed")
		}
		return base(ctx, q)
	}
	func() {
		defer func() { _ = recover() }()
		ee.eval(g)
	}()
	if !died {
		t.Fatal("the fault did not fire")
	}
	ee.tick(time.Minute)
	if _, err := ee.eval(g); err != nil {
		t.Fatal(err)
	}
	if _, err := ee.eval(g); err != nil {
		t.Fatal(err)
	}
	if dn.n != 2 {
		t.Fatalf("one notice per rule, got %d", dn.n)
	}
}

// CH-A4: a run that outlives the next occurrence: two rounds of one group at the same time never produce two notices for one change.
func TestCHA4OverlappingRounds(t *testing.T) {
	ee, dn := chaosEnv(t)
	g := ee.group(ee.ed, "api")
	r := ee.ruleQ(g, "Latency", "q1")
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(9, nil), nil)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); ee.eval(g) }()
	}
	wg.Wait()
	evs, _ := ee.svc.db.events(context.Background(), "A", r.ID, 50, false)
	if dn.n != 1 || len(evs) != 1 {
		t.Fatalf("queued=%d events=%d", dn.n, len(evs))
	}
}

// CH-A5: the clock steps back an hour and forward three days (CH-S3, CH-S4): `for` is not skipped by a step back and fires once after a step forward.
func TestCHA5ClockSteps(t *testing.T) {
	ee, dn := chaosEnv(t)
	g := ee.group(ee.ed, "api")
	req := RuleRequest{Group: g.ID, Name: "Held", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}, For: Duration(5 * time.Minute), Severity: "critical", Labels: map[string]string{"team": "core"}}
	req.Expr.Query = "q1"
	r, err := ee.svc.CreateRule(as(ee.ed), req)
	if err != nil {
		t.Fatal(err)
	}
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(9, nil), nil)
	ee.eval(g) // pending
	ee.now = ee.now.Add(-time.Hour)
	ee.eval(g)
	ee.eval(g)
	if dn.n != 0 {
		t.Fatalf("a step back fired a `for` rule: %d", dn.n)
	}
	ee.now = ee.now.Add(72 * time.Hour)
	ee.eval(g)
	ee.eval(g)
	if dn.n != 1 {
		t.Fatalf("queued=%d", dn.n)
	}
	evs, _ := ee.svc.db.events(context.Background(), "A", r.ID, 50, false)
	if len(evs) != 2 { // normal->pending, pending->firing
		t.Fatalf("events=%d", len(evs))
	}
}

// CH-A6: the data source answers with errors, then slowly, then returns: no spurious resolved or nodata notice for an alert that kept firing (R90-02).
func TestCHA6FlappingDataSource(t *testing.T) {
	ee, dn := chaosEnv(t)
	g := ee.group(ee.ed, "api")
	ee.ruleQ(g, "Latency", "q1")
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(9, map[string]string{"host": "a"}), nil)
	ee.eval(g)
	for i := 0; i < 4; i++ {
		ee.answer("q1", nil, errors.New("down"))
		ee.tick(time.Minute)
		ee.eval(g)
		ee.answer("q1", vec(9, map[string]string{"host": "a"}), nil)
		ee.tick(time.Minute)
		ee.eval(g)
	}
	// one firing notice, one error notice (the rule level instance), one resolved for that error instance at most per flap: never a resolved of the series
	xs, _ := ee.svc.db.instances(context.Background(), "A", ruleOfName(ee, g))
	for _, x := range xs {
		if len(x.Labels) > 0 && x.Labels["host"] == "a" && x.State != StateFiring {
			t.Fatalf("the series was disturbed by failed rounds: %+v", x)
		}
	}
	if dn.n < 1 {
		t.Fatal("no notice")
	}
}

func ruleOfName(ee *evalEnv, g *GroupView) string {
	gv, _ := ee.svc.GetGroup(as(ee.ed), g.ID)
	return gv.Rules[0]
}
