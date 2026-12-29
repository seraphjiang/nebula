package alerting

import (
	"context"
	"strings"
	"testing"
	"time"
)

// R93-01 (decision): routing looks at the rule's own labels, its severity and only those data label keys the rule lists in routeLabelKeys.

func TestRoutingLabelsTakeOnlyDeclaredDataKeys(t *testing.T) {
	r := Rule{Severity: "critical", Labels: map[string]string{"team": "core"}}
	data := map[string]string{"team": "evil", "env": "prod", "host": "h1", "series_severity": "info"}
	got := routingLabels(r, data)
	if got["team"] != "core" || len(got) != 1 {
		t.Fatalf("undeclared data labels reached routing: %v", got)
	}
	r.RouteLabelKeys = []string{"env", "team", "missing"}
	got = routingLabels(r, data)
	if got["env"] != "prod" || got["team"] != "core" || got["host"] != "" || got["missing"] != "" || len(got) != 2 {
		t.Fatalf("declared keys: %v", got)
	}
}

func TestRouteLabelKeysJoinTheBindingHashOnlyWhenSet(t *testing.T) {
	r := Rule{ID: "r1", Group: "g", Name: "n", Expr: Expr{Kind: "threshold", Datasource: "ds", Query: "up", Language: "promql", Params: map[string]any{"a": 1}}, Severity: "critical", Labels: map[string]string{"team": "core"}}
	const before = "55ce357d523b1159b102ef2a650f2624ff8df56e26861cbe0b4be2aae03f0dae" // computed before routeLabelKeys existed
	if r.BindingHash() != before {
		t.Fatalf("a rule approved before routeLabelKeys changed its hash: %s", r.BindingHash())
	}
	r.RouteLabelKeys = []string{}
	if r.BindingHash() != before {
		t.Fatal("an empty list changed the hash")
	}
	r.RouteLabelKeys = []string{"env", "host"}
	h := r.BindingHash()
	if h == before {
		t.Fatal("the keys are not in the hash")
	}
	r.RouteLabelKeys = []string{"host", "env"}
	if r.BindingHash() != h {
		t.Fatal("the order of the keys changes the hash")
	}
	r.RouteLabelKeys = []string{"env"}
	if r.BindingHash() == h {
		t.Fatal("a different list, the same hash")
	}
}

func TestRouteLabelKeysAreAClosedShortValidList(t *testing.T) {
	base := func() Rule {
		return Rule{ID: "r1", Group: "g", Name: "Latency", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 1, Reduce: "last"}}
	}
	if err := ValidateRule(base(), nil); err != nil {
		t.Fatalf("base: %v", err)
	}
	ok := base()
	ok.RouteLabelKeys = []string{"env", "host_name"}
	if err := ValidateRule(ok, nil); err != nil {
		t.Fatalf("valid keys: %v", err)
	}
	for name, keys := range map[string][]string{
		"nine keys":  {"a", "b", "c", "d", "e", "f", "g", "h", "i"},
		"duplicate":  {"env", "env"},
		"severity":   {"severity"},
		"upper case": {"Env"},
		"empty key":  {""},
		"punctuated": {"env=prod"},
		"too long":   {strings.Repeat("a", 33)},
		"leading _":  {"_env"},
	} {
		r := base()
		r.RouteLabelKeys = keys
		if ValidateRule(r, nil) == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func routeEnvPolicy(ee *evalEnv) {
	ad := adminP("A", "alice")
	ch := ee.channel(ad, "nc_bbbbbbbbbbbbbbbbbbbbbbbbbb", "ops@example.com")
	pol := Policy{Receivers: []Receiver{{ID: "banner"}, {ID: "prodteam", Channel: ch, Recipients: []string{"ops@example.com"}}},
		Routes: []Route{{Match: []Matcher{eq("env", "prod")}, Receiver: "prodteam"}}, Default: "banner"}
	if _, err := ee.svc.PutPolicy(as(ad), pol, false); err != nil {
		ee.t.Fatal(err)
	}
}

// A data label on an undeclared key cannot select a route; a declared one can; changing the list needs a new approval.
func TestADataLabelOnAnUndeclaredKeyNeverSelectsARoute(t *testing.T) {
	ee := newEvalEnv(t)
	routeEnvPolicy(ee)
	g := ee.group(ee.ed, "api")
	r := ee.ruleQ(g, "Latency", "q1")
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(9, map[string]string{"env": "prod"}), nil)
	if _, err := ee.eval(g); err != nil {
		t.Fatal(err)
	}
	if ee.nf.n() != 1 || ee.nf.sent[0].Target.Receiver != "banner" {
		t.Fatalf("a data label chose a route: %+v", ee.nf.sent)
	}
	// declare the key: the rule changes, so it waits for approval; once approved the same data selects the route
	keys := []string{"env"}
	if _, err := ee.svc.UpdateRule(as(ee.ed), r.ID, RuleUpdate{RouteLabelKeys: &keys}); err != nil {
		t.Fatal(err)
	}
	got, err := ee.svc.GetRule(as(ee.ed), r.ID)
	if err != nil || got.Hash == got.ApprovedHash {
		t.Fatalf("declaring a routing key must need a new approval: %+v %v", got, err)
	}
	ee.approve(ee.ed, g)
	ee.tick(2 * time.Minute)
	ee.answer("q1", vec(1, map[string]string{"env": "prod"}), nil) // resolve
	_, _ = ee.eval(g)
	ee.tick(2 * time.Minute)
	ee.answer("q1", vec(9, map[string]string{"env": "prod"}), nil)
	before := ee.nf.n()
	if _, err := ee.eval(g); err != nil {
		t.Fatal(err)
	}
	last := ee.nf.sent[len(ee.nf.sent)-1]
	if ee.nf.n() <= before || last.Target.Receiver != "prodteam" {
		t.Fatalf("a declared key did not route: %+v", ee.nf.sent)
	}
	_ = context.Background
}
