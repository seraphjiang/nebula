package alerting

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDurationJSON(t *testing.T) {
	for in, want := range map[string]time.Duration{`"30s"`: 30 * time.Second, `"5m"`: 5 * time.Minute, `"4h"`: 4 * time.Hour, `"7d"`: 7 * 24 * time.Hour, `"0s"`: 0} {
		var d Duration
		if err := json.Unmarshal([]byte(in), &d); err != nil || time.Duration(d) != want {
			t.Errorf("%s: %v %v", in, d, err)
		}
	}
	for _, in := range []string{`"1w"`, `"-5m"`, `"abc"`, `5`, `""`, `"99999d"`} {
		var d Duration
		if err := json.Unmarshal([]byte(in), &d); err == nil {
			t.Errorf("%s accepted", in)
		}
	}
	b, _ := json.Marshal(Duration(90 * time.Second))
	if string(b) != `"90s"` {
		t.Errorf("marshal %s", b)
	}
}

var reg = LabelRegistry{
	{Key: "team", Enum: []string{"web", "data"}},
	{Key: "env", Enum: []string{"prod", "dev"}, External: true},
	{Key: "host", Pattern: `^[a-z0-9-]{1,40}$`},
}

func TestValidateLabelsAgainstTheRegistry(t *testing.T) {
	if err := reg.Check(map[string]string{"team": "web", "env": "prod", "host": "web-1"}); err != nil {
		t.Fatalf("good labels refused: %v", err)
	}
	for name, l := range map[string]map[string]string{
		"key not in registry": {"recipient": "evil@example.com"},
		"value not in enum":   {"team": "page-everyone"},
		"pattern":             {"host": "Web 1"},
		"control":             {"host": "a\nb"},
		"too many":            manyLabels(),
		"long value":          {"host": strings.Repeat("a", 65)},
	} {
		if err := reg.Check(l); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if !reg.External("env") || reg.External("team") || reg.External("nope") {
		t.Error("external flags wrong")
	}
	if err := (LabelRegistry{{Key: "Bad Key"}}).Valid(); err == nil {
		t.Error("bad registry key accepted")
	}
	if err := (LabelRegistry{{Key: "a1", Pattern: "("}}).Valid(); err == nil {
		t.Error("bad pattern accepted")
	}
	if err := (LabelRegistry{{Key: "a1"}, {Key: "a1"}}).Valid(); err == nil {
		t.Error("duplicate key accepted")
	}
}

func manyLabels() map[string]string {
	m := map[string]string{}
	for i := 0; i < MaxLabels+1; i++ {
		m["team"+strconv.Itoa(i)] = "x"
	}
	return m
}

func goodRule() Rule {
	return Rule{ID: "r1", Group: "g1", Name: "Checkout latency",
		Expr:      Expr{Kind: ExprQuery, Datasource: "prom", Query: "up"},
		Condition: Condition{Op: "gt", Value: 1, Reduce: "last"}, For: Duration(time.Minute), NoData: "nodata", OnError: "error", Severity: "warning",
		Labels: map[string]string{"team": "web"}}
}

func TestValidateRule(t *testing.T) {
	if err := ValidateRule(goodRule(), reg); err != nil {
		t.Fatalf("good rule refused: %v", err)
	}
	mut := func(f func(*Rule)) Rule { r := goodRule(); f(&r); return r }
	for name, r := range map[string]Rule{
		"short name":         mut(func(r *Rule) { r.Name = "ab" }),
		"markup name":        mut(func(r *Rule) { r.Name = "<img src=x>" }),
		"link name":          mut(func(r *Rule) { r.Name = "go to https://evil.example" }),
		"no datasource":      mut(func(r *Rule) { r.Expr.Datasource = "" }),
		"empty query":        mut(func(r *Rule) { r.Expr.Query = "" }),
		"unknown kind":       mut(func(r *Rule) { r.Expr.Kind = "shell" }),
		"bad op":             mut(func(r *Rule) { r.Condition.Op = "exec" }),
		"bad reduce":         mut(func(r *Rule) { r.Condition.Reduce = "median" }),
		"outside band query": mut(func(r *Rule) { r.Condition = Condition{Op: "outside_band"} }),
		"bad severity":       mut(func(r *Rule) { r.Severity = "page" }),
		"bad nodata":         mut(func(r *Rule) { r.NoData = "ignore" }),
		"for too long":       mut(func(r *Rule) { r.For = Duration(25 * time.Hour) }),
		"label outside":      mut(func(r *Rule) { r.Labels = map[string]string{"webhook": "https://x"} }),
		"no group":           mut(func(r *Rule) { r.Group = "" }),
		"anomaly gt": mut(func(r *Rule) {
			r.Expr = Expr{Kind: ExprAnomaly, Source: &Expr{Kind: ExprQuery, Datasource: "p", Query: "q"}, Detector: "nebula.anomaly.seasonal", Sensitivity: "medium"}
		}),
	} {
		if err := ValidateRule(r, reg); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	an := mut(func(r *Rule) {
		r.Expr = Expr{Kind: ExprAnomaly, Source: &Expr{Kind: ExprQuery, Datasource: "p", Query: "q"}, Detector: "nebula.anomaly.seasonal", Sensitivity: "medium"}
		r.Condition = Condition{Op: "outside_band"}
	})
	if err := ValidateRule(an, reg); err != nil {
		t.Errorf("good anomaly rule refused: %v", err)
	}
	nested := an
	nested.Expr.Source = &Expr{Kind: ExprAnomaly, Source: &Expr{Kind: ExprQuery, Datasource: "p", Query: "q"}, Detector: "x.y.z", Sensitivity: "low"}
	if err := ValidateRule(nested, reg); err == nil {
		t.Error("an anomaly over an anomaly accepted")
	}
}

func TestRuleHashCoversAuthorityNotTuning(t *testing.T) {
	a := goodRule()
	h := a.BindingHash()
	tune := a
	tune.Condition.Value = 99
	tune.For = Duration(10 * time.Minute)
	tune.Severity = "critical"
	tune.Labels = map[string]string{"team": "data"}
	tune.Name = "Renamed rule"
	if tune.BindingHash() != h {
		t.Error("tuning a threshold, duration, severity, label or name changed the binding hash")
	}
	for name, f := range map[string]func(*Rule){
		"query": func(r *Rule) { r.Expr.Query = "up or vector(1)" }, "datasource": func(r *Rule) { r.Expr.Datasource = "other" },
		"saved query": func(r *Rule) { r.Expr = Expr{Kind: ExprSavedQuery, SavedQuery: "q1", SavedHash: "abc"} },
	} {
		x := a
		f(&x)
		if x.BindingHash() == h {
			t.Errorf("changing the %s did not change the binding hash", name)
		}
	}
	g := Group{ID: "g1", Interval: Duration(time.Minute), Identity: "si_1", Rules: []Rule{a}}
	g2 := g
	g2.Interval = Duration(30 * time.Second)
	g3 := g
	g3.Identity = "si_2"
	if g.BindingHash() == g2.BindingHash() || g.BindingHash() == g3.BindingHash() {
		t.Error("interval and identity are part of the group hash")
	}
	g4 := g
	g4.Rules = []Rule{tune}
	if g.BindingHash() != g4.BindingHash() {
		t.Error("tuning changed the group hash")
	}
}

func TestValidateGroup(t *testing.T) {
	g := Group{ID: "g1", Name: "Checkout", Interval: Duration(time.Minute), Identity: "si_1", Rules: []Rule{goodRule()}}
	if err := ValidateGroup(g, reg, 30*time.Second); err != nil {
		t.Fatalf("good group refused: %v", err)
	}
	g.Interval = Duration(10 * time.Second)
	if err := ValidateGroup(g, reg, 30*time.Second); err == nil {
		t.Error("interval under the floor accepted")
	}
	g.Interval = Duration(time.Minute)
	g.Rules = nil
	for i := 0; i <= MaxGroupRules; i++ {
		r := goodRule()
		r.ID = "r" + strconv.Itoa(i)
		g.Rules = append(g.Rules, r)
	}
	if err := ValidateGroup(g, reg, 30*time.Second); err == nil {
		t.Error("51 rules accepted")
	}
	g.Rules = []Rule{goodRule(), goodRule()}
	if err := ValidateGroup(g, reg, 30*time.Second); err == nil {
		t.Error("duplicate rule id accepted")
	}
	g.Rules = []Rule{goodRule()}
	g.Identity = ""
	if err := ValidateGroup(g, reg, 30*time.Second); err == nil {
		t.Error("group without identity accepted")
	}
}

func TestSilenceRules(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	s := Silence{Matchers: []Matcher{{Key: "team", Op: "=", Value: "web"}}, StartsAt: now, EndsAt: now.Add(2 * time.Hour), Reason: "planned maintenance"}
	if err := ValidateSilence(s, now, "standard"); err != nil {
		t.Fatalf("good silence refused: %v", err)
	}
	mut := func(f func(*Silence)) Silence {
		x := s
		x.Matchers = append([]Matcher(nil), s.Matchers...)
		f(&x)
		return x
	}
	for name, x := range map[string]Silence{
		"no reason":          mut(func(x *Silence) { x.Reason = "" }),
		"short reason":       mut(func(x *Silence) { x.Reason = "ok" }),
		"markup reason":      mut(func(x *Silence) { x.Reason = "<b>x</b> maintenance" }),
		"no matchers":        mut(func(x *Silence) { x.Matchers = nil }),
		"no end":             mut(func(x *Silence) { x.EndsAt = time.Time{} }),
		"ends before start":  mut(func(x *Silence) { x.EndsAt = x.StartsAt.Add(-time.Minute) }),
		"indefinite":         mut(func(x *Silence) { x.EndsAt = now.Add(10 * 365 * 24 * time.Hour) }),
		"over standard max":  mut(func(x *Silence) { x.EndsAt = now.Add(169 * time.Hour) }),
		"bad op":             mut(func(x *Silence) { x.Matchers[0].Op = "~~" }),
		"bad regex":          mut(func(x *Silence) { x.Matchers[0] = Matcher{Key: "team", Op: "=~", Value: "("} }),
		"huge regex":         mut(func(x *Silence) { x.Matchers[0] = Matcher{Key: "team", Op: "=~", Value: strings.Repeat("a", 201)} }),
		"empty key":          mut(func(x *Silence) { x.Matchers[0].Key = "" }),
		"starts in the past": mut(func(x *Silence) { x.StartsAt = now.Add(-48 * time.Hour) }),
	} {
		if err := ValidateSilence(x, now, "standard"); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	long := mut(func(x *Silence) { x.EndsAt = now.Add(100 * time.Hour) })
	if err := ValidateSilence(long, now, "open"); err != nil {
		t.Errorf("100 h at open refused: %v", err)
	}
	for _, lvl := range []string{"strict", "hardened"} {
		if err := ValidateSilence(long, now, lvl); err == nil {
			t.Errorf("100 h accepted at %s", lvl)
		}
	}
	if err := ValidateSilence(mut(func(x *Silence) { x.EndsAt = now.Add(5 * time.Hour) }), now, "hardened"); err == nil {
		t.Error("5 h accepted at hardened")
	}
	if s.Broad(3) || !s.Broad(11) {
		t.Error("a silence with one equality matcher is broad only above 10 matched rules")
	}
	re := Silence{Matchers: []Matcher{{Key: "team", Op: "=~", Value: ".*"}}}
	if !re.Broad(0) {
		t.Error("a match all regex is not broad")
	}
}

func TestSilenceMatching(t *testing.T) {
	m := func(op, v string) Matcher { return Matcher{Key: "team", Op: op, Value: v} }
	l := map[string]string{"team": "web", "env": "prod"}
	for _, c := range []struct {
		m  Matcher
		ok bool
	}{{m("=", "web"), true}, {m("=", "data"), false}, {m("!=", "data"), true}, {m("!=", "web"), false}, {m("=~", "we.*"), true}, {m("=~", "web|data"), true},
		{m("=~", "eb"), false}, {m("!~", "da.*"), true}, {Matcher{Key: "gone", Op: "=", Value: ""}, true}, {Matcher{Key: "gone", Op: "!=", Value: ""}, false}} {
		got, err := c.m.Match(l)
		if err != nil || got != c.ok {
			t.Errorf("%+v = %v %v, want %v", c.m, got, err, c.ok)
		}
	}
}

func TestPolicyValidation(t *testing.T) {
	p := Policy{Default: "ui", Receivers: []Receiver{{ID: "ui", Channel: ""}, {ID: "mail", Channel: "ch1", Recipients: []string{"a@example.com"}, LabelsIncluded: []string{"env"}}},
		Routes: []Route{{Match: []Matcher{{Key: "team", Op: "=", Value: "web"}}, Receiver: "mail", GroupBy: []string{"team"}, GroupWait: Duration(30 * time.Second), GroupInterval: Duration(5 * time.Minute), RepeatInterval: Duration(4 * time.Hour)}}}
	if err := ValidatePolicy(p, reg); err != nil {
		t.Fatalf("good policy refused: %v", err)
	}
	mut := func(f func(*Policy)) Policy {
		x := p
		x.Receivers = append([]Receiver(nil), p.Receivers...)
		x.Routes = append([]Route(nil), p.Routes...)
		f(&x)
		return x
	}
	for name, x := range map[string]Policy{
		"no default":          mut(func(x *Policy) { x.Default = "" }),
		"default unknown":     mut(func(x *Policy) { x.Default = "nope" }),
		"route unknown":       mut(func(x *Policy) { x.Routes[0].Receiver = "nope" }),
		"duplicate receiver":  mut(func(x *Policy) { x.Receivers = append(x.Receivers, x.Receivers[0]) }),
		"repeat too short":    mut(func(x *Policy) { x.Routes[0].RepeatInterval = Duration(time.Minute) }),
		"too many recipients": mut(func(x *Policy) { x.Receivers[1].Recipients = manyAddrs(26) }),
		"label not in reg":    mut(func(x *Policy) { x.Receivers[1].LabelsIncluded = []string{"password"} }),
		"bad recipient":       mut(func(x *Policy) { x.Receivers[1].Recipients = []string{"a@example.com\nbcc: x@y.z"} }),
		"banner with channel": mut(func(x *Policy) { x.Receivers[0].Recipients = []string{"a@example.com"} }),
	} {
		if err := ValidatePolicy(x, reg); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func manyAddrs(n int) []string {
	var out []string
	for i := 0; i < n; i++ {
		out = append(out, "u"+strconv.Itoa(i)+"@example.com")
	}
	return out
}

// C23 and C25 of SECURITY-LEVELS are the silence maximum and the history retention; code and table cannot drift.
func TestLevelLimitsFollowC23AndC25(t *testing.T) {
	b, err := os.ReadFile("../../../docs/SECURITY-LEVELS.md")
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string][]string{}
	for _, l := range strings.Split(string(b), "\n") {
		for _, id := range []string{"C23", "C25"} {
			if strings.HasPrefix(l, "| "+id+" ") {
				rows[id] = strings.Split(l, "|")
			}
		}
	}
	for i, lvl := range []string{"open", "standard", "strict", "hardened"} {
		lim := LevelLimitsFor(lvl)
		if c := rows["C23"]; len(c) < 7 || !strings.Contains(c[3+i], strconv.Itoa(lim.SilenceMaxHours)+" h") {
			t.Errorf("%s: C23 does not say %d h", lvl, lim.SilenceMaxHours)
		}
		if c := rows["C25"]; len(c) < 7 || !strings.Contains(c[3+i], strconv.Itoa(lim.HistoryDays)+" d") {
			t.Errorf("%s: C25 does not say %d d", lvl, lim.HistoryDays)
		}
	}
	if LevelLimitsFor("nonsense") != LevelLimitsFor("hardened") {
		t.Error("unknown level is not the strictest")
	}
}

func TestDefaultLimitsMatchTheDesign(t *testing.T) {
	d := DefaultLimits()
	if d.MaxRules != 500 || d.MaxGroupRules != 50 || d.MaxSeries != 1000 || d.GroupTimeout != 20*time.Second || d.EvalBudgetPerMin != 600 || d.ErrorPauseAfter != 20 || d.NoDataRounds != 3 {
		t.Errorf("defaults drifted from ALERTING 3.3: %+v", d)
	}
}

func TestStateNames(t *testing.T) {
	for _, s := range []State{StateNormal, StateNoData, StateError} {
		if !s.Valid() {
			t.Errorf("%s invalid", s)
		}
	}
	if State("exploding").Valid() {
		t.Error("unknown state valid")
	}
	// only these transitions notify (ALERTING 4): to firing, resolved, nodata, error
	for to, want := range map[State]bool{StateFiring: true, StateResolved: true, StateNoData: true, StateError: true, StatePending: false, StateResolving: false, StateNormal: false} {
		if Notifies(StateNormal, to) != want && to != StateNormal {
			t.Errorf("Notifies(normal, %s) != %v", to, want)
		}
	}
	if Notifies(StateFiring, StateFiring) {
		t.Error("a repeat of the same state notifies")
	}
}
