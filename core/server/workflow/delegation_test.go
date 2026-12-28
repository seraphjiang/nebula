package workflow

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
)

// people is a PrincipalResolver whose rights the test changes (role loss, promotion, removal).
type people struct {
	mu sync.Mutex
	m  map[string]tenant.Principal
}

func (p *people) set(user string, scopes ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.m == nil {
		p.m = map[string]tenant.Principal{}
	}
	p.m[user] = tenant.Principal{TenantID: "A", UserID: user, Scopes: scopes, Roles: []string{"editor"}}
}
func (p *people) remove(user string) { p.mu.Lock(); delete(p.m, user); p.mu.Unlock() }
func (p *people) Resolve(_ context.Context, tn, user string) (tenant.Principal, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	x, ok := p.m[user]
	return x, ok, nil
}

func delegEnv(t *testing.T, level string) (*env, *people) {
	pp := &people{}
	pp.set("alice", "read", "write", "query")
	e := newEnv(t, func(o *Options, _ *env) {
		o.Principals = pp
		o.Level = func(context.Context, string) string { return level }
		o.StepUp = func(context.Context, tenant.Principal) bool { return true }
	})
	return e, pp
}

const schedDef = `{"format":1,"id":"nightly","title":"Nightly","run":{"as":{"kind":"creator","delegation":"dlg-nightly"},"maxRuntimeMs":30000},
 "triggers":[{"type":"schedule","everyMs":3600000},{"type":"manual"}],
 "steps":[{"id":"q","type":"query","datasource":"d","language":"promql","query":"up"}]}`

func TestCreatorDelegationLifecycle(t *testing.T) {
	e, pp := delegEnv(t, "standard")
	alice := sess("A", "alice")
	e.create(alice, []byte(schedDef))
	// without an approved delegation the workflow cannot run, not even by the creator
	if _, _, err := e.s.Start(alice, StartRequest{Workflow: "nightly"}); status(err) != 403 {
		t.Fatalf("no delegation: %v", err)
	}
	x, err := e.s.CreateDelegation(alice, "nightly", e.req(alice, "nightly", 0))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"query", "read"}; strings.Join(x.Ceiling, ",") != strings.Join(want, ",") {
		t.Fatalf("ceiling %v (the steps need query and read, never write)", x.Ceiling)
	}
	if got := x.ExpiresAt.Sub(x.ApprovedAt); got != LevelLifetime["standard"] {
		t.Fatalf("lifetime %v", got)
	}
	r := e.runWait(alice, "nightly", nil)
	if r.State != StateSucceeded || r.Identity.Kind != "creator" || r.Identity.ID != "dlg-nightly" {
		t.Fatalf("%s %+v %+v", r.State, r.Error, r.Identity)
	}
	// promotion after approval does not widen: the run credential is capped by the ceiling
	pp.set("alice", "read", "write", "query", "admin")
	e.runWait(alice, "nightly", nil)
	last := e.be.principal[len(e.be.principal)-1]
	if last.HasScope("write") || last.HasScope("admin") || !last.HasScope("query") {
		t.Fatalf("promotion widened the run: %v", last.Scopes)
	}
	// demotion narrows at once: a run that needs a right it no longer has is denied, not retried
	pp.set("alice", "read")
	r = e.runWait(alice, "nightly", nil)
	if r.State != StateFailed || r.Error.Class != ClassDenied {
		t.Fatalf("demotion: %s %+v", r.State, r.Error)
	}
	pp.set("alice", "read", "write", "query")
	// editing the steps invalidates the delegation until it is approved again
	edited := strings.Replace(schedDef, `"query":"up"`, `"query":"up2"`, 1)
	if _, err := e.s.Update(alice, "nightly", []byte(edited), 0, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.Start(alice, StartRequest{Workflow: "nightly"}); status(err) != 403 {
		t.Fatalf("stale binding must refuse: %v", err)
	}
	ds, _ := e.s.ListDelegations(alice, "nightly")
	if len(ds) != 1 || ds[0].Status != "stale" {
		t.Fatalf("status %+v", ds)
	}
	if _, err := e.s.CreateDelegation(alice, "nightly", e.req(alice, "nightly", 0)); err != nil {
		t.Fatal(err)
	}
	if r := e.runWait(alice, "nightly", nil); r.State != StateSucceeded {
		t.Fatalf("re-approved: %s %+v", r.State, r.Error)
	}
	// a title edit does not invalidate (the binding covers steps, run, triggers and parameters)
	if _, err := e.s.Update(alice, "nightly", []byte(strings.Replace(edited, `"title":"Nightly"`, `"title":"Nightly report"`, 1)), 0, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.Start(alice, StartRequest{Workflow: "nightly"}); err != nil {
		t.Fatalf("title edit: %v", err)
	}
	// a delegation cannot be started by a token, whatever its scopes (R54-03), and is never a credential at any endpoint
	tok := token("A", "alice", "read", "run", "query")
	if _, _, err := e.s.Start(tok, StartRequest{Workflow: "nightly"}); status(err) != 403 {
		t.Fatalf("token start of a delegated workflow: %v", err)
	}
	if err := e.s.RevokeDelegation(alice, "nightly", "dlg-nightly"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.Start(alice, StartRequest{Workflow: "nightly"}); status(err) != 403 {
		t.Fatalf("revoked: %v", err)
	}
}

func TestDelegationExpiryReviewAndLevels(t *testing.T) {
	for lvl, want := range map[string]time.Duration{"open": 365 * 24 * time.Hour, "standard": 90 * 24 * time.Hour, "strict": 30 * 24 * time.Hour} {
		e, _ := delegEnv(t, lvl)
		alice := sess("A", "alice")
		e.create(alice, []byte(schedDef))
		x, err := e.s.CreateDelegation(alice, "nightly", e.req(alice, "nightly", 4000))
		if err != nil {
			t.Fatalf("%s: %v", lvl, err)
		}
		if got := x.ExpiresAt.Sub(x.ApprovedAt); got != want {
			t.Fatalf("%s: lifetime %v, want the ceiling %v (a longer request is cut)", lvl, got, want)
		}
		// expiry pauses the schedule
		now := time.Now()
		e.now = func() time.Time { return now.Add(want + time.Hour) }
		if _, _, err := e.s.Start(alice, StartRequest{Workflow: "nightly"}); status(err) != 403 {
			t.Fatalf("%s expired: %v", lvl, err)
		}
	}
	// hardened needs four eyes, which are not built: refused, never silently accepted
	e, _ := delegEnv(t, "hardened")
	alice := sess("A", "alice")
	e.create(alice, []byte(schedDef))
	if _, err := e.s.CreateDelegation(alice, "nightly", e.req(alice, "nightly", 0)); status(err) != 501 {
		t.Fatalf("hardened: %v", err)
	}
	// step-up is required at standard and strict
	pp := &people{}
	pp.set("alice", "read", "write", "query")
	e2 := newEnv(t, func(o *Options, _ *env) { o.Principals = pp })
	e2.create(alice, []byte(schedDef))
	if _, err := e2.s.CreateDelegation(alice, "nightly", e2.req(alice, "nightly", 0)); status(err) != 403 {
		t.Fatalf("no step-up: %v", err)
	}
	// only a session approves
	if _, err := e.s.CreateDelegation(token("A", "alice", "read", "write", "run"), "nightly", e.req(alice, "nightly", 0)); status(err) != 403 {
		t.Fatalf("token approves: %v", err)
	}
}

// the lifetime ceilings follow SECURITY-LEVELS C14 exactly (R55-01)
func TestLifetimeCeilingsFollowTheC14Row(t *testing.T) {
	b, err := os.ReadFile("../../../docs/SECURITY-LEVELS.md")
	if err != nil {
		t.Fatal(err)
	}
	var row string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "| C14 |") {
			row = l
		}
	}
	cells := strings.Split(row, "|")
	if len(cells) < 7 {
		t.Fatalf("C14 row: %q", row)
	}
	re := regexp.MustCompile(`up to (\d+) (year|days)`)
	for i, lvl := range []string{"open", "standard", "strict", "hardened"} {
		m := re.FindStringSubmatch(cells[3+i])
		if m == nil {
			t.Fatalf("level %s: no lifetime in %q", lvl, cells[3+i])
		}
		days := map[string]int{"year": 365, "days": 1}[m[2]]
		n := 0
		for _, c := range m[1] {
			n = n*10 + int(c-'0')
		}
		if got := LevelLifetime[lvl]; got != time.Duration(n*days)*24*time.Hour {
			t.Errorf("%s: code %v, C14 %q", lvl, got, cells[3+i])
		}
	}
}

func TestDelegationRefusesOtherWorkflowsAndPeople(t *testing.T) {
	e, pp := delegEnv(t, "open")
	pp.set("bob", "read", "write", "query")
	alice, bob := sess("A", "alice"), sess("A", "bob")
	e.create(alice, []byte(schedDef))
	other := strings.Replace(strings.Replace(schedDef, `"id":"nightly"`, `"id":"other"`, 1), `"title":"Nightly"`, `"title":"Other"`, 1)
	e.create(bob, []byte(other)) // bob's workflow names the same delegation id
	if _, err := e.s.CreateDelegation(alice, "nightly", e.req(alice, "nightly", 0)); err != nil {
		t.Fatal(err)
	}
	// bob's workflow names alice's delegation: workflow id and approver must match
	if _, _, err := e.s.Start(bob, StartRequest{Workflow: "other"}); status(err) != 403 {
		t.Fatalf("a definition naming another workflow's delegation must be refused: %v", err)
	}
	// bob approves his own workflow's delegation of the same name: it is a separate record, alice's is untouched (R64-02)
	if _, err := e.s.CreateDelegation(bob, "other", e.req(bob, "other", 0)); err != nil {
		t.Fatalf("bob approves his own: %v", err)
	}
	if r, _, err := e.s.Start(alice, StartRequest{Workflow: "nightly"}); err != nil || r == nil {
		t.Fatalf("alice's delegation must survive bob's: %v", err)
	}
	if r, _, err := e.s.Start(bob, StartRequest{Workflow: "other"}); err != nil || r == nil {
		t.Fatalf("bob's own delegation: %v", err)
	}
	if xs, _ := e.s.ListDelegations(alice, "nightly"); len(xs) != 1 || xs[0].Creator != "alice" || xs[0].Status != "active" {
		t.Fatalf("alice's record changed: %+v", xs)
	}
	// bob cannot review or revoke alice's
	if err := e.s.RevokeDelegation(bob, "nightly", "dlg-nightly"); status(err) != 404 {
		t.Fatalf("bob revokes: %v", err)
	}
	if _, err := e.s.ReviewDelegation(bob, "nightly", "dlg-nightly"); status(err) != 404 {
		t.Fatalf("bob reviews: %v", err)
	}
}

// R64-01: the approval is of one exact definition; an older stored version never runs under it.
func TestOlderVersionNeverRunsUnderTheDelegation(t *testing.T) {
	e, _ := delegEnv(t, "open")
	alice := sess("A", "alice")
	e.create(alice, []byte(schedDef))
	v2 := strings.Replace(schedDef, `"query":"up"`, `"query":"up2"`, 1)
	if _, err := e.s.Update(alice, "nightly", []byte(v2), 0, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.CreateDelegation(alice, "nightly", e.req(alice, "nightly", 0)); err != nil { // approves version 2
		t.Fatal(err)
	}
	if _, _, err := e.s.Start(alice, StartRequest{Workflow: "nightly", Version: 1}); status(err) != 403 {
		t.Fatalf("version 1 was never approved: %v", err)
	}
	if _, err := e.s.StartDryRun(alice, StartRequest{Workflow: "nightly", Version: 1}); status(err) != 403 {
		t.Fatalf("dry run of version 1: %v", err)
	}
	if _, err := e.s.StartDryRun(alice, StartRequest{Workflow: "nightly", Version: 2}); err != nil {
		t.Fatalf("dry run of version 2: %v", err)
	}
	for _, v := range []int{0, 2} {
		if r, _, err := e.s.Start(alice, StartRequest{Workflow: "nightly", Version: v}); err != nil || r == nil {
			t.Fatalf("version %d: %v", v, err)
		}
	}
}

func TestChildWorkflowEditInvalidatesTheParentDelegation(t *testing.T) {
	e, _ := delegEnv(t, "open")
	alice := sess("A", "alice")
	child := `{"format":1,"id":"child","title":"Child","run":{"as":{"kind":"user"},"maxRuntimeMs":30000},"steps":[{"id":"w","type":"wait","durationMs":100}]}`
	e.create(alice, []byte(child))
	parent := `{"format":1,"id":"parent","title":"P","run":{"as":{"kind":"creator","delegation":"dlg-p"},"maxRuntimeMs":30000},"steps":[{"id":"c","type":"workflow.call","workflow":"child"}]}`
	e.create(alice, []byte(parent))
	if _, err := e.s.CreateDelegation(alice, "parent", e.req(alice, "parent", 0)); err != nil {
		t.Fatal(err)
	}
	if r := e.runWait(alice, "parent", nil); r.State != StateSucceeded {
		t.Fatalf("%s %+v", r.State, r.Error)
	}
	if _, err := e.s.Update(alice, "child", []byte(strings.Replace(child, `"durationMs":100`, `"durationMs":200`, 1)), 0, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.Start(alice, StartRequest{Workflow: "parent"}); status(err) != 403 {
		t.Fatalf("the child was edited after approval: %v", err)
	}
}

func TestRevocationCancelsRunningRunsAndPauses(t *testing.T) {
	e, pp := delegEnv(t, "open")
	alice := sess("A", "alice")
	gate := make(chan struct{})
	e.be.queryFn = blockOn(gate)
	e.create(alice, []byte(schedDef))
	if _, err := e.s.CreateDelegation(alice, "nightly", e.req(alice, "nightly", 0)); err != nil {
		t.Fatal(err)
	}
	r, _, err := e.s.Start(alice, StartRequest{Workflow: "nightly"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitState(alice, r.ID, StateRunning)
	waitFor(t, "query reached", func() bool { e.be.mu.Lock(); defer e.be.mu.Unlock(); return len(e.be.queries) > 0 })
	// the creator is removed: delegations are revoked and the run is cancelled
	pp.remove("alice")
	if err := e.s.RevokeCreatorAuthority(context.Background(), "A", "alice", "the creator was removed", false); err != nil {
		t.Fatal(err)
	}
	got := e.waitTerminal(alice, r.ID)
	if got.State != StateCancelled {
		t.Fatalf("%s %+v", got.State, got.Error)
	}
	ds, _ := e.s.ListDelegations(alice, "nightly")
	if len(ds) != 1 || ds[0].Status != "revoked" {
		t.Fatalf("%+v", ds)
	}
	close(gate)
}

func TestServiceIdentitiesAreAStubUntilX35(t *testing.T) {
	e := newEnv(t)
	alice := sess("A", "alice")
	svc := strings.Replace(schedDef, `{"kind":"creator","delegation":"dlg-nightly"}`, `{"kind":"service","identity":"svc-reports"}`, 1)
	e.create(alice, []byte(svc)) // valid and stored
	if _, _, err := e.s.Start(alice, StartRequest{Workflow: "nightly"}); status(err) != 501 {
		t.Fatalf("no service identities yet: %v", err)
	}
	// a token cannot bind or start it
	if _, err := e.s.Create(token("A", "alice", "read", "write", "run"), []byte(strings.Replace(svc, `"id":"nightly"`, `"id":"nightly2"`, 1)), false); status(err) != 403 {
		t.Fatalf("a token binds a stored identity: %v", err)
	}
	var _ = authz.WorkflowType
}

// S-063, R64-03: a person who loses a right, or is removed, mid run is denied at the next step (run as user).
func TestRunAsUserIsDeniedAtTheNextStepAfterRoleLoss(t *testing.T) {
	for name, change := range map[string]func(pp *people){
		"demoted": func(pp *people) { pp.set("alice", "read") },
		"removed": func(pp *people) { pp.remove("alice") },
	} {
		t.Run(name, func(t *testing.T) {
			e, pp := delegEnv(t, "open")
			alice := sess("A", "alice")
			gate := make(chan struct{})
			e.be.queryFn = blockOn(gate)
			e.create(alice, def("two", `[{"id":"a","type":"query","datasource":"d","language":"promql","query":"up"},{"id":"b","type":"query","datasource":"d","language":"promql","query":"up"}]`, ""))
			r, _, err := e.s.Start(alice, StartRequest{Workflow: "two"})
			if err != nil {
				t.Fatal(err)
			}
			e.waitState(alice, r.ID, StateRunning)
			change(pp)
			close(gate)
			got := e.waitTerminal(alice, r.ID)
			if got.State == StateSucceeded || got.Error == nil || got.Error.Class != ClassDenied {
				t.Fatalf("%s %+v", got.State, got.Error)
			}
			if n := len(e.be.queries); n > 1 {
				t.Fatalf("the second step reached the data source after the right was lost: %d queries", n)
			}
		})
	}
}

// R70-01: the approval is bound to the version the approver was shown; a version saved meanwhile is refused with 409 and nothing is recorded.
func TestDelegationApprovalIsBoundToTheShownVersion(t *testing.T) {
	e, _ := delegEnv(t, "open")
	alice := sess("A", "alice")
	e.create(alice, []byte(schedDef))
	w, err := e.s.Get(alice, "nightly", 0)
	if err != nil {
		t.Fatal(err)
	}
	// a collaborator saves new steps while the approver is deciding
	edited := strings.Replace(schedDef, `"query":"up"`, `"query":"up2"`, 1)
	if _, err := e.s.Update(alice, "nightly", []byte(edited), 0, false); err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{true, false} {
		if _, err := e.s.CreateDelegation(alice, "nightly", DelegationRequest{Version: w.Version, BindingHash: "x", DryRun: dry}); status(err) != 409 {
			t.Fatalf("dry=%v: an older shown version must answer 409, got %v", dry, err)
		}
	}
	if ds, _ := e.s.ListDelegations(alice, "nightly"); len(ds) != 0 {
		t.Fatalf("nothing is recorded after a refusal: %+v", ds)
	}
	// the current version previews the server's ceiling without recording, then approves exactly that version
	cur := w.Version + 1
	pv, err := e.s.CreateDelegation(alice, "nightly", DelegationRequest{Version: cur, DryRun: true})
	if err != nil || pv.Status != "preview" || pv.Version != cur || len(pv.Ceiling) == 0 {
		t.Fatalf("preview %+v %v", pv, err)
	}
	if ds, _ := e.s.ListDelegations(alice, "nightly"); len(ds) != 0 {
		t.Fatalf("a preview records nothing: %+v", ds)
	}
	x, err := e.s.CreateDelegation(alice, "nightly", DelegationRequest{Version: cur, BindingHash: pv.BindingHash})
	if err != nil || x.Version != cur || x.BindingHash != pv.BindingHash {
		t.Fatalf("approve %+v %v", x, err)
	}
}

// req builds the approval request a client sends: the version it was shown and the hash the preview returned (R70-01, R71-01, R71-02).
func (e *env) req(ctx context.Context, id string, days int) DelegationRequest {
	w, err := e.s.Get(ctx, id, 0)
	if err != nil {
		e.t.Fatal(err)
	}
	r := DelegationRequest{Version: w.Version, ExpiresInDays: days}
	if pv, err := e.s.CreateDelegation(ctx, id, DelegationRequest{Version: w.Version, ExpiresInDays: days, DryRun: true}); err == nil {
		r.BindingHash, r.Children = pv.BindingHash, pv.Children
	} else {
		r.BindingHash = "unchecked" // the preview itself is refused (level, session): the same refusal must come back from the real call
	}
	return r
}

const r71Child = `{"format":1,"id":"child","title":"Child","run":{"as":{"kind":"user"},"maxRuntimeMs":30000},"steps":[{"id":"w","type":"wait","durationMs":100}]}`
const r71Parent = `{"format":1,"id":"parent","title":"P","run":{"as":{"kind":"creator","delegation":"dlg-p"},"maxRuntimeMs":30000},"steps":[{"id":"c","type":"workflow.call","workflow":"child"}]}`

// R71-01: the approval pins the called workflows as previewed; an edit of a child after the preview is refused, names the child and records nothing.
func TestR71ChildEditedBetweenPreviewAndApprove(t *testing.T) {
	e, _ := delegEnv(t, "open")
	alice := sess("A", "alice")
	e.create(alice, []byte(r71Child))
	e.create(alice, []byte(r71Parent))
	req := e.req(alice, "parent", 0)
	if req.BindingHash == "" || req.BindingHash == "unchecked" || len(req.Children) != 1 {
		t.Fatalf("preview %+v", req)
	}
	// a collaborator edits the CHILD while the approver reads the dialog
	if _, err := e.s.Update(alice, "child", []byte(strings.Replace(r71Child, `"durationMs":100`, `"durationMs":999`, 1)), 0, false); err != nil {
		t.Fatal(err)
	}
	_, err := e.s.CreateDelegation(alice, "parent", req)
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Status != 409 || ae.Code != "child_changed" || !strings.Contains(ae.Message, "child") {
		t.Fatalf("a child edited after the preview must answer 409 child_changed naming it, got %v", err)
	}
	if ds, _ := e.s.ListDelegations(alice, "parent"); len(ds) != 0 {
		t.Fatalf("nothing is recorded: %+v", ds)
	}
	// previewing again and approving that works, and the recorded hash is the previewed one
	req = e.req(alice, "parent", 0)
	x, err := e.s.CreateDelegation(alice, "parent", req)
	if err != nil || x.BindingHash != req.BindingHash {
		t.Fatalf("approve %+v %v", x, err)
	}
	// a wrong hash for the unchanged workflow is refused too
	bad := e.req(alice, "parent", 0)
	bad.BindingHash = strings.Repeat("0", 64)
	if _, err := e.s.CreateDelegation(alice, "parent", bad); status(err) != 409 {
		t.Fatalf("a hash that is not the preview's: %v", err)
	}
}

// R71-02: a missing, zero or negative version, and an approval without the preview's hash, answer 400 version_required and record nothing.
func TestR71VersionAndHashAreRequired(t *testing.T) {
	e, _ := delegEnv(t, "open")
	alice := sess("A", "alice")
	e.create(alice, []byte(schedDef))
	w, _ := e.s.Get(alice, "nightly", 0)
	for _, r := range []DelegationRequest{{}, {DryRun: true}, {Version: -1, DryRun: true}, {Version: w.Version}, {Version: w.Version, BindingHash: ""}} {
		_, err := e.s.CreateDelegation(alice, "nightly", r)
		var ae *apierr.Error
		if !errors.As(err, &ae) || ae.Status != 400 || ae.Code != "version_required" {
			t.Fatalf("%+v: want 400 version_required, got %v", r, err)
		}
	}
	if ds, _ := e.s.ListDelegations(alice, "nightly"); len(ds) != 0 {
		t.Fatalf("nothing is recorded: %+v", ds)
	}
}

// R71-03: someone who cannot read a called workflow cannot approve lending to it, and gets no hash of it.
func TestR71CalledWorkflowMustBeReadable(t *testing.T) {
	e, pp := delegEnv(t, "open")
	pp.set("bob", "read", "write", "query")
	alice, bob := sess("A", "alice"), sess("A", "bob")
	e.create(bob, []byte(r71Child)) // bob's private workflow, not shared with alice
	e.create(alice, []byte(r71Parent))
	w, _ := e.s.Get(alice, "parent", 0)
	for _, dry := range []bool{true, false} {
		x, err := e.s.CreateDelegation(alice, "parent", DelegationRequest{Version: w.Version, BindingHash: "x", DryRun: dry})
		var ae *apierr.Error
		if !errors.As(err, &ae) || ae.Status != 403 || ae.Code != "child_not_readable" || x != nil {
			t.Fatalf("dry=%v: %v %+v", dry, err, x)
		}
	}
}

// R72-01: the binding hash covers grandchildren, so the approver must be able to read those too.
func TestR72GrandchildMustBeReadable(t *testing.T) {
	e, pp := delegEnv(t, "open")
	pp.set("bob", "read", "write", "query")
	alice, bob := sess("A", "alice"), sess("A", "bob")
	e.create(bob, []byte(`{"format":1,"id":"grand","title":"Grand","run":{"as":{"kind":"user"},"maxRuntimeMs":30000},"steps":[{"id":"w","type":"wait","durationMs":100}]}`))
	e.create(alice, []byte(`{"format":1,"id":"mid","title":"Mid","run":{"as":{"kind":"user"},"maxRuntimeMs":30000},"steps":[{"id":"c","type":"workflow.call","workflow":"grand"}]}`))
	e.create(alice, []byte(strings.Replace(r71Parent, `"workflow":"child"`, `"workflow":"mid"`, 1)))
	w, _ := e.s.Get(alice, "parent", 0)
	for _, dry := range []bool{true, false} {
		x, err := e.s.CreateDelegation(alice, "parent", DelegationRequest{Version: w.Version, BindingHash: "x", DryRun: dry})
		var ae *apierr.Error
		if !errors.As(err, &ae) || ae.Status != 403 || ae.Code != "child_not_readable" || !strings.Contains(ae.Message, "mid") || strings.Contains(ae.Message, "grand") || x != nil { // names the readable direct child, never the grandchild (R74-01)
			t.Fatalf("dry=%v: a workflow two calls down that the approver cannot read must refuse: %v %+v", dry, err, x)
		}
	}
	if ds, _ := e.s.ListDelegations(alice, "parent"); len(ds) != 0 {
		t.Fatalf("recorded %+v", ds)
	}
}

// R72-02: a wrong hash with no children map says the preview is out of date and names no workflow.
func TestR72WrongHashWithoutChildrenNamesNoChild(t *testing.T) {
	e, _ := delegEnv(t, "open")
	alice := sess("A", "alice")
	e.create(alice, []byte(r71Child))
	e.create(alice, []byte(r71Parent))
	w, _ := e.s.Get(alice, "parent", 0)
	_, err := e.s.CreateDelegation(alice, "parent", DelegationRequest{Version: w.Version, BindingHash: "deadbeef"})
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Status != 409 || ae.Code != "preview_outdated" || strings.Contains(ae.Message, "child") {
		t.Fatalf("got %v", err)
	}
}

// R74-01: a direct child that cannot be read is named even when a deeper workflow sorts first.
func TestR74DirectUnreadableChildIsNamedFirst(t *testing.T) {
	e, pp := delegEnv(t, "open")
	pp.set("bob", "read", "write", "query")
	alice, bob := sess("A", "alice"), sess("A", "bob")
	wfj := func(id string, calls ...string) []byte {
		st := ""
		for i, c := range calls {
			if i > 0 {
				st += ","
			}
			st += `{"id":"c` + string(rune('a'+i)) + `","type":"workflow.call","workflow":"` + c + `"}`
		}
		if st == "" {
			st = `{"id":"w","type":"wait","durationMs":100}`
		}
		return []byte(`{"format":1,"id":"` + id + `","title":"T","run":{"as":{"kind":"user"},"maxRuntimeMs":30000},"steps":[` + st + `]}`)
	}
	e.create(bob, wfj("aaa-grand"))
	e.create(alice, wfj("mid", "aaa-grand"))
	e.create(bob, wfj("zzz-direct"))
	e.create(alice, []byte(strings.Replace(strings.Replace(r71Parent, `"workflow":"child"`, `"workflow":"mid"},{"id":"d","type":"workflow.call","workflow":"zzz-direct"`, 1), `"id":"parent"`, `"id":"parent"`, 1)))
	w, _ := e.s.Get(alice, "parent", 0)
	_, err := e.s.CreateDelegation(alice, "parent", DelegationRequest{Version: w.Version, BindingHash: "x", DryRun: true})
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Code != "child_not_readable" || !strings.Contains(ae.Message, "zzz-direct") || strings.Contains(ae.Message, "aaa-grand") {
		t.Fatalf("got %v", err)
	}
}

// fakeIdentities stands for the service identity module: it records what the workflow service asked for and can refuse.
type fakeIdentities struct {
	mu   sync.Mutex
	reqs []IdentityRequest
	deny func(n int) error
}

func (f *fakeIdentities) Principal(_ context.Context, r IdentityRequest) (tenant.Principal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, r)
	if f.deny != nil {
		if err := f.deny(len(f.reqs)); err != nil {
			return tenant.Principal{}, err
		}
	}
	return tenant.Principal{AuthMethod: tenant.AuthService, TenantID: r.Tenant, UserID: "svc:" + r.Identity, Scopes: []string{"query"}, Datasources: []string{"d"}, Roles: []string{}, Groups: []string{}, TokenID: r.RunID}, nil
}
func (f *fakeIdentities) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.reqs) }

const svcDef = `{"format":1,"id":"nightly","title":"Nightly","run":{"as":{"kind":"service","identity":"si_reports","scopes":["query"]},"maxRuntimeMs":30000},
 "triggers":[{"type":"manual"}],
 "steps":[{"id":"a","type":"query","datasource":"d","language":"promql","query":"up"},{"id":"b","type":"query","datasource":"d","language":"promql","query":"up"}]}`

// X35.3c: a workflow that runs as a service identity asks the identity module for a principal at the start and again before each step, with
// the binding hash of the exact version that runs and the run id; nothing else is passed (no credential).
func TestServiceIdentityRunMintsPerStepWithTheBindingHash(t *testing.T) {
	fi := &fakeIdentities{}
	e := newEnv(t, func(o *Options, _ *env) { o.Identities = fi })
	alice := sess("A", "alice")
	w := e.create(alice, []byte(svcDef))
	r, _, err := e.s.Start(alice, StartRequest{Workflow: "nightly"})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.waitTerminal(alice, r.ID); got.State != StateSucceeded {
		t.Fatalf("%s %+v", got.State, got.Error)
	}
	want, _, err := e.s.bindingHashOfVersion(context.Background(), "A", "nightly", w.Version, 0)
	if err != nil || fi.count() < 3 { // the start and each of the two steps
		t.Fatalf("mints %d %v", fi.count(), err)
	}
	for _, q := range fi.reqs {
		if q.Tenant != "A" || q.Workflow != "nightly" || q.Identity != "si_reports" || q.RunID != r.ID || q.Hash != want || len(q.Scopes) != 1 || q.Scopes[0] != "query" {
			t.Fatalf("%+v want hash %s", q, want)
		}
	}
	// an edit changes the hash the module is told about
	w2, err := e.s.Update(alice, "nightly", []byte(strings.Replace(svcDef, `"query":"up"}]`, `"query":"down"}]`, 1)), w.Version, false)
	if err != nil {
		t.Fatal(err)
	}
	n := fi.count()
	r2, _, err := e.s.Start(alice, StartRequest{Workflow: "nightly"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitTerminal(alice, r2.ID)
	if h2, _, _ := e.s.bindingHashOfVersion(context.Background(), "A", "nightly", w2.Version, 0); h2 == want || fi.reqs[n].Hash != h2 {
		t.Fatalf("edit did not change the hash: %s %s %s", want, h2, fi.reqs[n].Hash)
	}
}

// A refusal of the identity module at the start refuses the start; at a later step it denies the run at that step (the data source is
// not reached), and a token still cannot start a stored identity.
func TestServiceIdentityDenialStopsTheRun(t *testing.T) {
	fi := &fakeIdentities{deny: func(n int) error {
		if n == 1 {
			return errors.New("denied")
		}
		return nil
	}}
	e := newEnv(t, func(o *Options, _ *env) { o.Identities = fi })
	alice := sess("A", "alice")
	e.create(alice, []byte(svcDef))
	if _, _, err := e.s.Start(alice, StartRequest{Workflow: "nightly"}); status(err) != 403 {
		t.Fatalf("start with a refused identity: %v", err)
	}
	fi.deny = func(n int) error {
		if n >= 3 { // the start and the first step pass, the second step is refused
			return errors.New("binder demoted")
		}
		return nil
	}
	fi.mu.Lock()
	fi.reqs = nil
	fi.mu.Unlock()
	r, _, err := e.s.Start(alice, StartRequest{Workflow: "nightly"})
	if err != nil {
		t.Fatal(err)
	}
	got := e.waitTerminal(alice, r.ID)
	if got.State == StateSucceeded || got.Error == nil || got.Error.Class != ClassDenied {
		t.Fatalf("%s %+v", got.State, got.Error)
	}
	if n := len(e.be.queries); n > 1 {
		t.Fatalf("the second step reached the data source: %d", n)
	}
	if _, _, err := e.s.Start(token("A", "alice", "read", "write", "run", "query"), StartRequest{Workflow: "nightly"}); status(err) != 403 {
		t.Fatalf("token start: %v", err)
	}
}
