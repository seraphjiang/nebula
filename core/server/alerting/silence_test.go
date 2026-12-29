package alerting

import (
	"context"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/tenant"
)

func hours(n int) time.Duration { return time.Duration(n) * time.Hour }

func (e *env) silence(p tenant.Principal, h int, reason string, m []Matcher, rules ...string) (*SilenceView, error) {
	return e.svc.CreateSilence(as(p), SilenceRequest{Matchers: m, RuleIDs: rules, EndsAt: e.now.Add(hours(h)), Reason: reason})
}

func eq(k, v string) Matcher { return Matcher{Key: k, Op: "=", Value: v} }

// A running rule of an editor with a firing instance, so a silence has something to mute.
func (e *env) firing(ed tenant.Principal, name string) (*RuleView, map[string]string) {
	_, r := e.running(ed, name)
	lb := map[string]string{"instance": name}
	if _, err := e.svc.Observe(context.Background(), ed.TenantID, r.ID, "e1", []Obs{{Kind: ObsBreach, Value: 9, Labels: lb}}, e.now); err != nil {
		e.t.Fatal(err)
	}
	return r, lb
}

func mustList(t *testing.T, e *env, p tenant.Principal) []*SilenceView {
	t.Helper()
	l, err := e.svc.ListSilences(as(p))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// ALR-S4: a reason, an end, the level's maximum, valid matchers.
func TestSilenceNeedsAReasonAnEndAndStaysWithinTheLevelMaximum(t *testing.T) {
	e := newEnv(t)
	ed := editor("A", "ed", "prom")
	e.know(ed)
	r, _ := e.firing(ed, "api")
	end := e.now.Add(hours(1))
	for name, req := range map[string]SilenceRequest{
		"no reason":             {RuleIDs: []string{r.ID}, EndsAt: end},
		"short reason":          {RuleIDs: []string{r.ID}, EndsAt: end, Reason: "x"},
		"markup reason":         {RuleIDs: []string{r.ID}, EndsAt: end, Reason: "<b>maintenance</b>"},
		"no end":                {RuleIDs: []string{r.ID}, Reason: "planned maintenance"},
		"ends before it starts": {RuleIDs: []string{r.ID}, StartsAt: e.now.Add(hours(2)), EndsAt: end, Reason: "planned maintenance"},
		"selects nothing":       {EndsAt: end, Reason: "planned maintenance"},
		"bad regex":             {Matchers: []Matcher{{Key: "env", Op: "=~", Value: "("}}, EndsAt: end, Reason: "planned maintenance"},
		"too long":              {RuleIDs: []string{r.ID}, EndsAt: e.now.Add(hours(169)), Reason: "planned maintenance"},
	} {
		if _, err := e.svc.CreateSilence(as(ed), req); code(err) != "validation_failed" {
			t.Errorf("%s: want validation_failed, got %v", name, err)
		}
	}
	if _, err := e.silence(ed, 168, "planned maintenance", nil, r.ID); err != nil {
		t.Fatalf("168 h at standard: %v", err)
	}
	for _, c := range []struct {
		level string
		h     int
		ok    bool
	}{{"strict", 24, true}, {"strict", 25, false}, {"hardened", 4, true}, {"hardened", 5, false}} {
		e.level = c.level
		_, err := e.silence(ed, c.h, "planned maintenance", nil, r.ID)
		if (err == nil) != c.ok {
			t.Errorf("%s %d h: ok=%v err=%v", c.level, c.h, c.ok, err)
		}
	}
}

// ALR-S4: the silencer needs write on every selected rule, and a label only silence selects what they may write.
func TestSilenceScopeStaysWithinTheSilencersRights(t *testing.T) {
	e := newEnv(t)
	ed, ann := editor("A", "ed", "prom"), editor("A", "ann", "prom")
	e.know(ed)
	e.know(ann)
	mine, _ := e.firing(ed, "mine")
	theirs, _ := e.firing(ann, "theirs")
	// naming a rule one may not write: it looks like a rule that does not exist
	if _, err := e.silence(ed, 1, "planned maintenance", nil, theirs.ID); code(err) != "not_found" {
		t.Fatalf("foreign rule: %v", err)
	}
	if _, err := e.silence(viewer("A", "vic"), 1, "planned maintenance", nil, mine.ID); err == nil {
		t.Fatal("a viewer silenced a rule")
	}
	// labels only: the scope is the rules the person may write, narrowed by the labels the rules carry
	v, err := e.silence(ed, 1, "planned maintenance", []Matcher{eq("team", "core")})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Scope) != 1 || v.Scope[0] != mine.ID || v.ScopeHash == "" {
		t.Fatalf("scope %v hash %q", v.Scope, v.ScopeHash)
	}
	if v2, err := e.silence(ed, 1, "planned maintenance", []Matcher{eq("team", "web")}); err != nil || len(v2.Scope) != 0 {
		t.Fatalf("a matcher that no rule of the person carries selects nothing: %+v %v", v2, err)
	}
	// the foreign rule is not muted by it, whatever its labels
	if ids := e.svc.Suppression(context.Background(), "A", theirs.ID, map[string]string{"instance": "theirs", "team": "core"}); len(ids) != 0 {
		t.Fatalf("foreign rule muted: %v", ids)
	}
	if ids := e.svc.Suppression(context.Background(), "A", mine.ID, map[string]string{"instance": "mine"}); len(ids) != 1 || ids[0] != v.ID {
		t.Fatalf("own rule not muted: %v", ids)
	}
	// dry run computes the scope and stores nothing
	n := len(mustList(t, e, ed))
	d, err := e.svc.CreateSilence(as(ed), SilenceRequest{Matchers: []Matcher{eq("team", "core")}, EndsAt: e.now.Add(hours(1)), Reason: "planned maintenance", DryRun: true})
	if err != nil || len(d.Scope) != 1 || len(mustList(t, e, ed)) != n {
		t.Fatalf("dry run %+v %v", d, err)
	}
}

// ALR-S4: a silence with no anchor or over ten rules is broad: an alert admin with step up, and it reaches rules of other owners.
func TestBroadSilenceNeedsAnAdminAndStepUp(t *testing.T) {
	e := newEnv(t)
	e.level, e.stepUp = "standard", true // step-up applies from standard; the setup below is confirmed
	ed, ad := editor("A", "ed", "prom"), adminP("A", "alice")
	e.know(ed)
	e.know(ad)
	r, _ := e.firing(ed, "api")
	e.stepUp = false
	any := []Matcher{{Key: "env", Op: "=~", Value: ".*"}}
	if _, err := e.silence(ed, 1, "planned maintenance", any); code(err) != "forbidden_resource" && code(err) != "insufficient_scope" {
		t.Fatalf("an editor made a broad silence: %v", err)
	}
	if _, err := e.silence(ad, 1, "planned maintenance", any); code(err) != "step_up_required" {
		t.Fatalf("no step up: %v", err)
	}
	e.stepUp = true
	v, err := e.silence(ad, 1, "planned maintenance", any)
	if err != nil || !v.Broad {
		t.Fatalf("admin with step up: %v %+v", err, v)
	}
	if len(v.Scope) != 1 || v.Scope[0] != r.ID {
		t.Fatalf("an admin's broad silence reaches every rule of the workspace: %v", v.Scope)
	}
	if e.aud.count("alerting.silence.create") == 0 {
		t.Fatal("not audited")
	}
	// more than ten selected rules is broad too
	for i := 0; i < BroadSilenceRules+1; i++ {
		e.firing(ed, "r"+strings.Repeat("x", i+2))
	}
	e.stepUp = false
	if _, err := e.silence(ed, 1, "planned maintenance", []Matcher{eq("team", "core")}); err == nil {
		t.Fatal("an editor silenced more than ten rules")
	}
}

// A silence mutes notifications only: state and history continue, the change says which silence applied, and the rights are checked again
// when the silence is applied.
func TestSilenceMutesNotificationsOnlyAndIsRecheckedLive(t *testing.T) {
	e := newEnv(t)
	ed := editor("A", "ed", "prom")
	e.know(ed)
	r, lb := e.firing(ed, "api")
	v, err := e.silence(ed, 1, "planned maintenance", []Matcher{eq("instance", "api")}, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ch, err := e.svc.Observe(ctx, "A", r.ID, "e2", []Obs{{Kind: ObsOK, Value: 1, Labels: lb}}, e.now.Add(time.Minute))
	if err != nil || len(ch) == 0 {
		t.Fatalf("observe: %v %v", ch, err)
	}
	if len(ch[0].Silenced) != 1 || ch[0].Silenced[0] != v.ID {
		t.Fatalf("silenced = %v", ch[0].Silenced)
	}
	hist, _ := e.svc.History(as(ed), r.ID, 10)
	if len(hist) == 0 || len(hist[0].SilenceIDs) != 1 {
		t.Fatalf("history does not say which silence applied: %+v", hist)
	}
	// the matcher is checked against the instance's labels
	if ids := e.svc.Suppression(ctx, "A", r.ID, map[string]string{"instance": "other"}); len(ids) != 0 {
		t.Fatalf("matcher ignored: %v", ids)
	}
	// not after it ends
	e.now = e.now.Add(hours(2))
	if ids := e.svc.Suppression(ctx, "A", r.ID, lb); len(ids) != 0 {
		t.Fatalf("expired silence applies: %v", ids)
	}
	e.now = e.now.Add(-hours(2))
	// the silencer lost the right to write the rule: the silence no longer applies, and the rule is not touched
	if ids := e.svc.Suppression(ctx, "A", r.ID, lb); len(ids) != 1 {
		t.Fatalf("precondition: %v", ids)
	}
	delete(e.people, "A/ed")
	if ids := e.svc.Suppression(ctx, "A", r.ID, lb); len(ids) != 0 {
		t.Fatalf("a silence of a person who is gone applies: %v", ids)
	}
	e.know(viewer("A", "ed")) // demoted to a viewer
	if ids := e.svc.Suppression(ctx, "A", r.ID, lb); len(ids) != 0 {
		t.Fatalf("a silence of a demoted person applies: %v", ids)
	}
}

func TestSilenceListExpireAndIsolation(t *testing.T) {
	e := newEnv(t)
	ed, ann := editor("A", "ed", "prom"), editor("A", "ann", "prom")
	e.know(ed)
	e.know(ann)
	r, _ := e.firing(ed, "api")
	v, err := e.silence(ed, 2, "planned maintenance", nil, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if l := mustList(t, e, ann); len(l) != 0 {
		t.Fatalf("another editor lists %v", l)
	}
	if _, err := e.svc.GetSilence(as(ann), v.ID); code(err) != "not_found" {
		t.Fatalf("foreign get: %v", err)
	}
	if err := e.svc.ExpireSilence(as(ann), v.ID); code(err) != "not_found" {
		t.Fatalf("foreign expire: %v", err)
	}
	if _, err := e.svc.GetSilence(as(editor("B", "ed")), v.ID); code(err) != "not_found" {
		t.Fatalf("foreign tenant: %v", err)
	}
	if err := e.svc.ExpireSilence(as(ed), v.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := e.svc.GetSilence(as(ed), v.ID)
	if got.Active || got.ExpiredAt == nil {
		t.Fatalf("expired silence: %+v", got)
	}
	if ids := e.svc.Suppression(context.Background(), "A", r.ID, map[string]string{"instance": "api"}); len(ids) != 0 {
		t.Fatalf("an expired silence applies: %v", ids)
	}
	if e.aud.count("alerting.silence.delete") != 1 {
		t.Fatal("expiry not audited")
	}
	// expired silences stay listed for 30 days, then the sweep removes them
	if len(mustList(t, e, ed)) != 1 {
		t.Fatal("expired silence not listed")
	}
	e.now = e.now.Add(31 * 24 * hours(1))
	if err := e.svc.Sweep(context.Background(), "A"); err != nil {
		t.Fatal(err)
	}
	if len(mustList(t, e, ed)) != 0 {
		t.Fatal("old silence kept")
	}
}

// NOTIFICATIONS 12: the system class is not silenceable by a rule matcher; an admin may mute it for at most 4 hours with its own control.
func TestSystemSilenceIsSeparateAndShort(t *testing.T) {
	e := newEnv(t)
	e.level, e.stepUp = "standard", true // step-up applies from standard; the setup below is confirmed
	ed, ad := editor("A", "ed", "prom"), adminP("A", "alice")
	e.know(ed)
	e.know(ad)
	r, _ := e.firing(ed, "api")
	e.stepUp = false
	if _, err := e.silence(ed, 1, "planned maintenance", nil, r.ID); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if e.svc.SystemSilenced(ctx, "A") {
		t.Fatal("a rule silence muted the system class")
	}
	if _, err := e.svc.SystemSilence(as(ed), SystemSilenceRequest{Reason: "planned maintenance", Until: e.now.Add(hours(1))}); err == nil {
		t.Fatal("an editor silenced the system class")
	}
	if _, err := e.svc.SystemSilence(as(ad), SystemSilenceRequest{Reason: "planned maintenance", Until: e.now.Add(hours(5))}); code(err) != "validation_failed" {
		t.Fatalf("5 h: %v", err)
	}
	if _, err := e.svc.SystemSilence(as(ad), SystemSilenceRequest{Reason: "planned maintenance", Until: e.now.Add(hours(2))}); code(err) != "step_up_required" {
		t.Fatalf("no step up: %v", err)
	}
	e.stepUp = true
	if _, err := e.svc.SystemSilence(as(ad), SystemSilenceRequest{Reason: "planned maintenance", Until: e.now.Add(hours(2))}); err != nil {
		t.Fatal(err)
	}
	if !e.svc.SystemSilenced(ctx, "A") || e.svc.SystemSilenced(ctx, "B") {
		t.Fatal("system silence not in force, or in force for another tenant")
	}
	if e.aud.count("alerting.system.silence") != 1 {
		t.Fatal("not audited")
	}
	e.now = e.now.Add(hours(3))
	if e.svc.SystemSilenced(ctx, "A") {
		t.Fatal("system silence does not end")
	}
}

// Pausing a group: reason, until, the level maximum, the same rights as editing it; evaluation stops until it ends or someone resumes.
func TestPauseGroupNeedsAReasonAnEndAndStopsEvaluation(t *testing.T) {
	e := newEnv(t)
	ed, ann := editor("A", "ed", "prom"), editor("A", "ann", "prom")
	g, r := e.running(ed, "api")
	until := e.now.Add(hours(2))
	pause := func(p tenant.Principal, reason string, u time.Time) error {
		_, err := e.svc.PauseGroup(as(p), g.ID, reason, u)
		return err
	}
	for name, err := range map[string]error{
		"no reason":   pause(ed, "", until),
		"no end":      pause(ed, "planned maintenance", time.Time{}),
		"in the past": pause(ed, "planned maintenance", e.now.Add(-hours(1))),
		"too long":    pause(ed, "planned maintenance", e.now.Add(hours(169))),
	} {
		if code(err) != "validation_failed" {
			t.Errorf("%s: want validation_failed, got %v", name, err)
		}
	}
	if err := pause(ann, "planned maintenance", until); code(err) != "not_found" {
		t.Fatalf("foreign pause: %v", err)
	}
	pg, err := e.svc.PauseGroup(as(ed), g.ID, "planned maintenance", until)
	if err != nil || pg.State != "paused" || pg.PauseReason == "" || pg.PausedUntil == nil {
		t.Fatalf("pause: %v %+v", err, pg)
	}
	if _, running, _ := e.svc.Approved(context.Background(), "A", r.ID); running {
		t.Fatal("a paused group is evaluated")
	}
	if _, err := e.svc.Observe(context.Background(), "A", r.ID, "e", nil, e.now); err != ErrNotRunning {
		t.Fatalf("observe on a paused group: %v", err)
	}
	if e.aud.count("alerting.group.pause") != 1 {
		t.Fatal("pause not audited")
	}
	// it ends by itself
	e.now = e.now.Add(hours(3))
	if _, running, _ := e.svc.Approved(context.Background(), "A", r.ID); !running {
		t.Fatal("the pause does not end")
	}
	e.svc.SweepAll(context.Background())
	if g2, _ := e.svc.GetGroup(as(ed), g.ID); g2.State != "active" {
		t.Fatalf("the sweep does not resume a group whose pause ended: %s", g2.State)
	}
	// or is ended by a person
	e.now = e.now.Add(-hours(3))
	if err := pause(ed, "planned maintenance", until); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ResumeGroup(as(ann), g.ID); code(err) != "not_found" {
		t.Fatalf("foreign resume: %v", err)
	}
	if rg, err := e.svc.ResumeGroup(as(ed), g.ID); err != nil || rg.State != "active" {
		t.Fatalf("resume: %v %+v", err, rg)
	}
	if _, running, _ := e.svc.Approved(context.Background(), "A", r.ID); !running {
		t.Fatal("resumed group does not run")
	}
	// a group that was never approved cannot be paused
	g3 := e.group(ed, "new group")
	if _, err := e.svc.PauseGroup(as(ed), g3.ID, "planned maintenance", until); code(err) != "not_active" {
		t.Fatalf("pause of a group that is not active: %v", err)
	}
}
