package alerting

import (
	"context"
	"testing"
	"time"
)

// R90-02: an error round or a series cap round leaves existing instances alone; only a successful round with no row counts as no data.
func TestAnErrorRoundDoesNotResolveOrBlindExistingAlerts(t *testing.T) {
	for _, noData := range []string{"ok", "nodata", "keep"} {
		for _, kind := range []string{"error", "cap"} {
			t.Run(noData+"/"+kind, func(t *testing.T) {
				e := newEnv(t)
				e.lim = &Limits{MaxRules: 500, MaxGroupRules: 50, MaxSeries: 3, NoDataRounds: 2, GroupTimeout: 20 * time.Second}
				ed := editor("A", "ed", "prom")
				g := e.group(ed, "api")
				r, err := e.svc.CreateRule(as(ed), RuleRequest{Group: g.ID, Name: "Latency", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}, Severity: "critical", NoData: noData})
				if err != nil {
					t.Fatal(err)
				}
				e.approve(ed, g)
				ctx := context.Background()
				lb := map[string]string{"team": "core"}
				if _, err := e.svc.Observe(ctx, "A", r.ID, "e0", []Obs{{Kind: ObsBreach, Value: 9, Labels: lb}}, e.now); err != nil {
					t.Fatal(err)
				}
				for i := 1; i <= 5; i++ {
					at := e.now.Add(time.Duration(i) * time.Minute)
					var obs []Obs
					if kind == "error" {
						obs = []Obs{{Kind: ObsError}}
					} else {
						for j := 0; j < 5; j++ {
							obs = append(obs, Obs{Kind: ObsBreach, Value: 9, Labels: map[string]string{"team": "core", "pod": string(rune('a' + j))}})
						}
					}
					ch, err := e.svc.Observe(ctx, "A", r.ID, "e", obs, at)
					if err != nil {
						t.Fatal(err)
					}
					for _, c := range ch {
						if c.Instance.Labels["team"] == "core" && len(c.Instance.Labels) == 1 {
							t.Fatalf("round %d changed the existing alert: %s -> %s notify=%v", i, c.Transition.From, c.Transition.To, c.Transition.Notify)
						}
					}
				}
				xs, _ := e.svc.Instances(as(ed), r.ID)
				for _, x := range xs {
					if len(x.Labels) == 1 && x.Labels["team"] == "core" && x.State != StateFiring {
						t.Fatalf("existing alert is %s after failing rounds", x.State)
					}
				}
			})
		}
	}
}

// R90-02: a round that succeeded and returned nothing still counts as no data, and a successful round ends the rule's error.
func TestASuccessfulEmptyRoundStillCountsAsNoDataAndEndsTheError(t *testing.T) {
	e := newEnv(t)
	e.lim = &Limits{MaxRules: 500, MaxGroupRules: 50, MaxSeries: 100, NoDataRounds: 2, GroupTimeout: 20 * time.Second}
	ed := editor("A", "ed", "prom")
	_, r := e.running(ed, "api")
	ctx := context.Background()
	lb := map[string]string{"team": "core"}
	e.svc.Observe(ctx, "A", r.ID, "e0", []Obs{{Kind: ObsBreach, Value: 9, Labels: lb}}, e.now)
	e.svc.Observe(ctx, "A", r.ID, "e1", []Obs{{Kind: ObsError}}, e.now.Add(time.Minute))
	var last []Change
	for i := 2; i <= 4; i++ {
		last, _ = e.svc.Observe(ctx, "A", r.ID, "e", nil, e.now.Add(time.Duration(i)*time.Minute))
	}
	seen := map[State]bool{}
	hist, _ := e.svc.History(as(ed), r.ID, 50)
	for _, h := range hist {
		seen[h.To] = true
	}
	if !seen[StateNoData] {
		t.Fatalf("empty successful rounds never counted as no data: %v", seen)
	}
	xs, _ := e.svc.Instances(as(ed), r.ID)
	for _, x := range xs {
		if len(x.Labels) == 0 && x.State == StateError {
			t.Fatalf("the rule's error did not end after successful rounds (%v)", last)
		}
	}
}

// R90-01: a saved query rule is refused until the evaluator can resolve it.
func TestSavedQueryRulesAreRefusedForNow(t *testing.T) {
	e := newEnv(t)
	ed := editor("A", "ed", "prom")
	g := e.group(ed, "api")
	_, err := e.svc.CreateRule(as(ed), RuleRequest{Group: g.ID, Name: "Saved", Expr: Expr{Kind: ExprSavedQuery, SavedQuery: "sq_anything"}, Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}})
	if code(err) != "validation_failed" {
		t.Fatalf("saved query: %v", err)
	}
	// an anomaly rule over a saved query too
	_, err = e.svc.CreateRule(as(ed), RuleRequest{Group: g.ID, Name: "Anomaly", Expr: Expr{Kind: ExprAnomaly, Detector: "d1", Source: &Expr{Kind: ExprSavedQuery, SavedQuery: "sq_x"}}, Condition: Condition{Op: "gt", Value: 1, Reduce: "last"}})
	if code(err) != "validation_failed" {
		t.Fatalf("anomaly over saved query: %v", err)
	}
}

// R90-03: an edit between the approver's review and the write is a hash mismatch, never approved unseen.
func TestApprovalRecomputesTheHashFromTheRulesItApproves(t *testing.T) {
	e := newEnv(t)
	ed := editor("A", "ed", "prom")
	g := e.group(ed, "api")
	r := e.rule(ed, g, "Latency", "prom")
	cur, _ := e.svc.GetGroup(as(ed), g.ID)
	e.svc.testBeforeApprove = func() {
		e.svc.testBeforeApprove = nil
		ex := query("prom")
		ex.Query = "sum(rate(other[5m]))"
		if _, err := e.svc.UpdateRule(as(ed), r.ID, RuleUpdate{Expr: &ex}); err != nil {
			t.Errorf("edit: %v", err)
		}
	}
	if _, err := e.svc.ApproveGroup(as(ed), g.ID, cur.Hash, false); code(err) != "hash_mismatch" {
		t.Fatalf("want hash_mismatch, got %v", err)
	}
	after, _ := e.svc.GetGroup(as(ed), g.ID)
	if after.Approved != nil {
		t.Fatal("the group was approved")
	}
	if _, _, err := e.svc.Approved(context.Background(), "A", r.ID); err != nil {
		t.Fatal(err)
	}
	if _, running, _ := e.svc.Approved(context.Background(), "A", r.ID); running {
		t.Fatal("the rule runs although nothing was approved")
	}
}

// R90-04: the store does not open without the authorization engine.
func TestOpenRefusesWithoutTheEngine(t *testing.T) {
	if _, err := Open(t.TempDir(), Options{}); err == nil {
		t.Fatal("Open accepted a nil engine")
	}
}
