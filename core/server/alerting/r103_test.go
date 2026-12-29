package alerting

import (
	"context"
	"fmt"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/authz"
)

// R103-01: the row cap of the aggregate firing read applies after the caller's readable-rule filter.

// firingRows writes firing instances straight into the store: n rows on rule `rule` with the given first start time (one minute apart).
func (e *env) firingRows(rule string, n int, first time.Time) {
	e.t.Helper()
	tx, err := e.svc.db.Begin()
	if err != nil {
		e.t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		x := Instance{Rule: rule, Fingerprint: fmt.Sprintf("fp%05d", i), State: StateFiring, Since: first.Add(time.Duration(i) * time.Minute), Labels: map[string]string{}}
		if err := putInstance(context.Background(), tx, "A", x, e.now); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		e.t.Fatal(err)
	}
}

// own makes `id` a rule that alice owns (readable by her), without going through the service: only the authz record is needed.
func (e *env) own(id string) {
	e.t.Helper()
	alice := editor("A", "alice", "prom")
	if err := e.svc.o.Authz.Create(context.Background(), authz.FromTenant(alice), authz.Ref{Tenant: "A", Type: authz.AlertRuleType, ID: id}, authz.CreateOpts{}); err != nil {
		e.t.Fatal(err)
	}
}

func TestTheFiringCapAppliesAfterTheReadableRuleFilter(t *testing.T) {
	e := newEnv(t)
	base := e.now.Add(-48 * time.Hour)
	// 6,000 firing rows on rules alice cannot read, sorting BEFORE her rule by id, and 2 on a rule she can read
	for r := 0; r < 6; r++ {
		e.firingRows(fmt.Sprintf("ar_aaaaaaaaaaaaaaaaaaaaaaaa%02d", r), 1000, base)
	}
	e.own("ar_zzzzzzzzzzzzzzzzzzzzzzzzzz")
	e.firingRows("ar_zzzzzzzzzzzzzzzzzzzzzzzzzz", 2, base)
	got, err := e.svc.FiringInstances(as(editor("A", "alice", "prom")), 0)
	if err != nil || len(got.Items) != 2 || got.Truncated {
		t.Fatalf("her own two alerts are listed and nothing is cut: %+v %v", got, err)
	}
	for _, it := range got.Items {
		if it.Rule != "ar_zzzzzzzzzzzzzzzzzzzzzzzzzz" {
			t.Fatalf("a row of an unreadable rule: %+v", it)
		}
	}
	// someone who reads nothing gets an empty, complete answer (no scan of 6,000 rows is shown or counted)
	if got, err := e.svc.FiringInstances(as(viewer("A", "nobody")), 0); err != nil || len(got.Items) != 0 || got.Truncated {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestACutOfReadableRowsKeepsTheNewestAndSaysTruncated(t *testing.T) {
	e := newEnv(t)
	base := e.now.Add(-48 * time.Hour)
	e.own("ar_bbbbbbbbbbbbbbbbbbbbbbbbbb")
	e.firingRows("ar_bbbbbbbbbbbbbbbbbbbbbbbbbb", 30, base) // since: base+0 .. base+29 minutes
	got, err := e.svc.FiringInstances(as(editor("A", "alice", "prom")), 10)
	if err != nil || len(got.Items) != 10 || !got.Truncated {
		t.Fatalf("a cut of readable rows says so: %d %v %v", len(got.Items), got.Truncated, err)
	}
	for i, it := range got.Items { // the newest ten, newest first
		if want := base.Add(time.Duration(29-i) * time.Minute); !it.Since.Equal(want) {
			t.Fatalf("item %d since %v, want %v", i, it.Since, want)
		}
	}
	// exactly the limit is not a cut
	if got, _ := e.svc.FiringInstances(as(editor("A", "alice", "prom")), 30); len(got.Items) != 30 || got.Truncated {
		t.Fatalf("exactly the limit: %d %v", len(got.Items), got.Truncated)
	}
}

// A person who reads more rules than one query can take (the ids are bound parameters, in chunks) still gets the newest rows across the chunks.
func TestAReaderOfManyRulesIsServedInChunks(t *testing.T) {
	e := newEnv(t)
	base := e.now.Add(-48 * time.Hour)
	const rules = 1200
	for i := 0; i < rules; i++ {
		id := fmt.Sprintf("ar_%026d", i)
		e.own(id)
		e.firingRows(id, 1, base.Add(time.Duration(i)*time.Minute)) // rule i started i minutes after base
	}
	e.firingRows("ar_unreadable00000000000000", 3000, base.Add(time.Hour))
	got, err := e.svc.FiringInstances(as(editor("A", "alice", "prom")), 1000)
	if err != nil || len(got.Items) != 1000 || !got.Truncated {
		t.Fatalf("%d %v %v", len(got.Items), got.Truncated, err)
	}
	// the newest 1000 of the 1200 rules, newest first, from every chunk
	for i, it := range got.Items {
		if want := fmt.Sprintf("ar_%026d", rules-1-i); it.Rule != want {
			t.Fatalf("item %d is %s, want %s", i, it.Rule, want)
		}
	}
	if got, err = e.svc.FiringInstances(as(editor("A", "alice", "prom")), 0); err != nil || len(got.Items) != firingDefault || !got.Truncated {
		t.Fatalf("default limit: %d %v %v", len(got.Items), got.Truncated, err)
	}
}
