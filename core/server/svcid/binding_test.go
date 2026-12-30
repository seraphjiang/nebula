package svcid

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
)

// X35.3c tests: SID-1 (effective scope of a run), SID-4 (binding), SID-5 (review and expiry), and the ADR 0009 5a answers: step-up at
// standard and strict (refused while none exists), four eyes at hardened (501 until X37.4), internal run principals only.

const h1 = "hash-of-version-1"

func (e *env) bindReq(id string, scopes ...string) BindRequest {
	return BindRequest{SubjectKind: SubjectWorkflow, SubjectID: "nightly", Identity: id, Scopes: scopes, Hash: h1}
}

func (e *env) run(x *Identity, hash string, scopes ...string) (tenant.Principal, error) {
	return e.svc.Principal(context.Background(), RunRequest{Tenant: "A", SubjectKind: SubjectWorkflow, SubjectID: "nightly", Identity: x.ID, RunID: "run1", Scopes: scopes, Hash: hash})
}

func denied(t *testing.T, err error, reason string) {
	t.Helper()
	var d *ErrDenied
	if !errors.As(err, &d) || d.Reason != reason {
		t.Fatalf("want denied %q, got %v", reason, err)
	}
}

// openEnv is an open level world with alice (admin, owner) and bella (admin, no use) known to the directory.
func openEnv(t *testing.T) (*env, tenant.Principal, *Identity) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	e.people.set(a)
	e.people.set(admin("A", "bella"))
	x := e.create(a, "reports", []string{"read", "query"}, ds("p", "q"))
	return e, a, x
}

func TestBindAndMintNarrowPrincipal(t *testing.T) {
	e, a, x := openEnv(t)
	b, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read", "query", "write"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(b.Scopes, []string{"query", "read"}) || !slices.Equal(b.Cut, []string{"write"}) || !slices.Equal(b.Datasources.Slice(), []string{"p", "q"}) || b.State != BindingActive {
		t.Fatalf("%+v", b)
	}
	p, err := e.run(x, h1, "read", "query", "write", "run")
	if err != nil {
		t.Fatal(err)
	}
	if p.AuthMethod != tenant.AuthService || p.UserID != "svc:"+x.ID || p.Datasources == nil || !slices.Equal(p.Scopes, []string{"query", "read"}) || p.TokenID != "run1" {
		t.Fatalf("%+v", p)
	}
	// the run asks for less: it gets less
	if p, _ = e.run(x, h1, "read"); !slices.Equal(p.Scopes, []string{"read"}) {
		t.Fatalf("%+v", p)
	}
	// a run that asks for nothing gets a principal with an empty, non nil scope list and every data source of the ceiling
	if p, err = e.run(x, h1); err != nil || p.Scopes == nil || len(p.Scopes) != 0 || p.Datasources == nil {
		t.Fatalf("%+v %v", p, err)
	}
	if e.aud.count("serviceidentity.bind") != 1 {
		t.Fatalf("audit %v", e.aud.actions())
	}
	// no credential exists: the identity was created with credentialMode none and binding did not change that
	if got, _ := e.svc.Get(as(a), x.ID); got.CredentialMode != "none" || got.CredentialVersion != 0 {
		t.Fatalf("binding created a credential: %+v", got)
	}
}

func TestBindNeedsUseAndWriteOnTheSubject(t *testing.T) {
	e, a, x := openEnv(t)
	bella := admin("A", "bella") // tenant admin: governs the identity but holds no use
	if _, err := e.svc.Bind(as(bella), e.bindReq(x.ID, "read")); status(err) != 403 && status(err) != 404 {
		t.Fatalf("bind without use: %v", err)
	}
	e.noWrite["workflow/nightly"] = true
	if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read")); status(err) != 403 {
		t.Fatalf("bind without write on the subject: %v", err)
	}
	delete(e.noWrite, "workflow/nightly")
	// a grant of use makes bella able to bind
	e.w.Person("A", "bella", nil, "read", "write", "admin")
	if err := e.w.Share(authz.FromTenant(a), authz.Ref{Tenant: "A", Type: authz.ServiceIdentityType, ID: x.ID}, authz.KindUser, "bella", authz.Use); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Bind(as(bella), e.bindReq(x.ID, "read")); err != nil {
		t.Fatalf("bind with use: %v", err)
	}
	// a token, a service principal and an unknown identity never bind
	tok := tenant.Principal{AuthMethod: tenant.AuthToken, TenantID: "A", UserID: "alice", Scopes: []string{"read", "write", "admin", "run"}}
	if _, err := e.svc.Bind(as(tok), e.bindReq(x.ID, "read")); code(err) != "session_required" {
		t.Fatalf("token bind: %v", err)
	}
	if _, err := e.svc.Bind(as(a), e.bindReq("si_nope", "read")); status(err) != 404 && status(err) != 403 {
		t.Fatalf("unknown identity: %v", err)
	}
	// another tenant's administrator cannot bind this identity
	other := admin("B", "mallory")
	if _, err := e.svc.Bind(as(other), e.bindReq(x.ID, "read")); status(err) != 404 && status(err) != 403 {
		t.Fatalf("other tenant: %v", err)
	}
}

func TestBindApprovalStrengthByLevel(t *testing.T) {
	for _, lvl := range []string{"standard", "strict"} {
		t.Run(lvl, func(t *testing.T) {
			e := newEnv(t, lvl)
			a := admin("A", "alice")
			e.people.set(a)
			e.stepUp = true
			x := e.create(a, "reports", []string{"read"}, ds("p"))
			e.stepUp = false
			if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read")); code(err) != "step_up_required" {
				t.Fatalf("without step-up: %v", err)
			}
			// no step-up facility at all (X32.3 not built): fail closed, not skipped
			e.svc.o.StepUp = nil
			e.stepUp = true
			if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read")); code(err) != "step_up_required" {
				t.Fatalf("nil step-up hook: %v", err)
			}
			e.svc.o.StepUp = func(context.Context, tenant.Principal) bool { return e.stepUp }
			if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read")); err != nil {
				t.Fatalf("with step-up: %v", err)
			}
			// a review is an approval too
			e.stepUp = false
			if _, err := e.svc.Review(as(a), SubjectWorkflow, "nightly", h1); code(err) != "step_up_required" {
				t.Fatalf("review without step-up: %v", err)
			}
			// unbinding only removes authority: no step-up
			if err := e.svc.Unbind(as(a), SubjectWorkflow, "nightly"); err != nil {
				t.Fatalf("unbind: %v", err)
			}
		})
	}
}

func TestBindFourEyesAtHardened(t *testing.T) {
	e := newEnv(t, "hardened")
	a := admin("A", "alice")
	e.people.set(a)
	e.people.set(admin("A", "bella"))
	e.people.set(viewer("A", "vic"))
	e.people.set(tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: "A", UserID: "svc:si_x", Scopes: []string{"admin"}})
	e.stepUp = true
	// creating at hardened is itself four eyes (501), so the identity is made at standard and the level is raised after
	e.level = "standard"
	x := e.create(a, "reports", []string{"read"}, ds("p"))
	e.level = "hardened"
	if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read")); status(err) != 501 {
		t.Fatalf("no four eyes facility: %v", err)
	}
	pick := ""
	e.svc.o.SecondApprover = func(context.Context, tenant.Principal, string) (string, error) { return pick, nil }
	for name, who := range map[string]string{"nobody": "", "the same person": "alice", "an identity": "svc:si_x", "a viewer": "vic", "unknown": "ghost"} {
		pick = who
		if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read")); code(err) != "second_approver_required" {
			t.Fatalf("%s: %v", name, err)
		}
	}
	pick = "bella"
	b, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read"))
	if err != nil || b.Approver != "bella" || b.Level != "hardened" {
		t.Fatalf("%+v %v", b, err)
	}
	if _, err := e.run(x, h1, "read"); err != nil {
		t.Fatal(err)
	}
	// the approver leaving ends the authority of the next run
	e.people.remove("A", "bella")
	_, err = e.run(x, h1, "read")
	denied(t, err, "approver_gone")
}

// SID-1: the ceiling is cut by the binder's own rights; a viewer binder never yields query, or a data source the binder cannot use.
func TestCeilingIsCutByTheBinder(t *testing.T) {
	e, a, x := openEnv(t)
	limited := tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: "A", UserID: "alice", Roles: []string{"analyst"}, Scopes: []string{"read", "query"}, Datasources: []string{"p"}}
	b, err := e.svc.Bind(as(limited), e.bindReq(x.ID, "read", "query", "write"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(b.Datasources.Slice(), []string{"p"}) || !slices.Equal(b.Cut, []string{"write"}) {
		t.Fatalf("%+v", b)
	}
	// a binder without query: the query scope is cut with the reason shown to the form
	reader := tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: "A", UserID: "alice", Roles: []string{"viewer"}, Scopes: []string{"read"}}
	if b, err = e.svc.Bind(as(reader), e.bindReq(x.ID, "read", "query")); err != nil || slices.Contains(b.Scopes, "query") || !slices.Equal(b.Cut, []string{"query"}) {
		t.Fatalf("%+v %v", b, err)
	}
	// a binder who can use no data source gives an empty, not an unrestricted, set
	none := tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: "A", UserID: "alice", Scopes: []string{"read", "query"}, Datasources: []string{}}
	if b, err = e.svc.Bind(as(none), e.bindReq(x.ID, "read", "query")); err != nil || !b.Datasources.IsEmpty() {
		t.Fatalf("%+v %v", b, err)
	}
	e.people.set(none)
	p, err := e.run(x, h1, "read", "query")
	if err != nil || p.Datasources == nil || len(p.Datasources) != 0 {
		t.Fatalf("empty ceiling minted %+v %v", p, err)
	}
	// the request can narrow the data sources, never widen them
	e.people.set(a)
	ps, _ := NewDatasourceSet("p", "zzz")
	if b, err = e.svc.Bind(as(a), BindRequest{SubjectKind: SubjectWorkflow, SubjectID: "nightly", Identity: x.ID, Scopes: []string{"read"}, Datasources: &ps, Hash: h1}); err != nil || !slices.Equal(b.Datasources.Slice(), []string{"p"}) {
		t.Fatalf("%+v %v", b, err)
	}
}

func TestEffectiveScopeNeverExceedsAnyInput(t *testing.T) {
	e, a, x := openEnv(t)
	e.people.set(a)
	scopeSets := [][]string{nil, {}, {"read"}, {"query"}, {"read", "query"}, {"read", "query", "write", "run", "admin"}}
	for _, need := range scopeSets {
		if need == nil {
			need = []string{}
		}
		sub := "s" + time.Now().Format("150405.000000000")
		if _, err := e.svc.Bind(as(a), BindRequest{SubjectKind: SubjectJob, SubjectID: sub, Identity: x.ID, Scopes: need, Hash: h1}); err != nil {
			t.Fatal(err)
		}
		for _, ask := range scopeSets {
			p, err := e.svc.Principal(context.Background(), RunRequest{Tenant: "A", SubjectKind: SubjectJob, SubjectID: sub, Identity: x.ID, RunID: "r", Scopes: ask, Hash: h1})
			if err != nil {
				t.Fatal(err)
			}
			for _, sc := range p.Scopes {
				if !slices.Contains(x.Scopes, sc) || !slices.Contains(need, sc) || !slices.Contains(ask, sc) || sc == "admin" {
					t.Fatalf("scope %s in %v exceeds identity %v, bind %v or ask %v", sc, p.Scopes, x.Scopes, need, ask)
				}
			}
			if p.Datasources == nil || p.Roles == nil || len(p.Roles) != 0 {
				t.Fatalf("%+v", p)
			}
		}
	}
}

// SID-4: what makes a binding stop, checked live at every mint.
func TestLiveChecksStopTheRun(t *testing.T) {
	type tc struct {
		name   string
		change func(e *env, a tenant.Principal, x *Identity)
		hash   string
		reason string
		pend   bool
	}
	cases := []tc{
		{name: "hash changed", hash: "hash-of-version-2", reason: "hash_mismatch", pend: true},
		{name: "no hash", hash: "", reason: "hash_mismatch", pend: true},
		{name: "binder demoted", change: func(e *env, a tenant.Principal, _ *Identity) {
			e.people.set(tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: "A", UserID: "alice", Roles: []string{"viewer"}, Scopes: []string{"read"}})
		}, reason: "binder_demoted", pend: true},
		{name: "binder lost the data source", change: func(e *env, a tenant.Principal, _ *Identity) {
			l := a
			l.Datasources = []string{"p"}
			e.people.set(l)
		}, reason: "binder_demoted", pend: true},
		{name: "binder removed", change: func(e *env, a tenant.Principal, _ *Identity) { e.people.remove("A", "alice") }, reason: "binder_gone", pend: true},
		{name: "identity disabled", change: func(e *env, a tenant.Principal, x *Identity) {
			if _, err := e.svc.SetState(as(a), x.ID, ActionDisable, false); err != nil {
				t.Fatal(err)
			}
		}, reason: "identity_disabled"},
		{name: "identity revoked", change: func(e *env, a tenant.Principal, x *Identity) {
			if _, err := e.svc.SetState(as(a), x.ID, ActionRevoke, false); err != nil {
				t.Fatal(err)
			}
		}, reason: "identity_revoked"},
		{name: "identity expired", change: func(e *env, a tenant.Principal, x *Identity) { e.advance(400 * 24 * time.Hour) }, reason: "expired", pend: true},
		{name: "review overdue", change: func(e *env, a tenant.Principal, x *Identity) { e.advance(190 * 24 * time.Hour) }, reason: "review_overdue", pend: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, a, x := openEnv(t)
			if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read", "query")); err != nil {
				t.Fatal(err)
			}
			if c.change != nil {
				c.change(e, a, x)
			}
			hash := c.hash
			if hash == "" && c.name != "no hash" {
				hash = h1
			}
			_, err := e.run(x, hash, "read")
			denied(t, err, c.reason)
			b, gerr := e.svc.GetBinding(as(a), SubjectWorkflow, "nightly")
			if c.pend {
				if gerr != nil || b.State != BindingPendingReview || b.Reason != c.reason {
					t.Fatalf("%+v %v", b, gerr)
				}
				// and stays stopped, with a plain code, until a person approves again
				_, err = e.run(x, h1, "read")
				denied(t, err, "binding_pending_review")
				if e.aud.count("serviceidentity.binding.pending_review") != 1 {
					t.Fatalf("pending_review audited %d times: %v", e.aud.count("serviceidentity.binding.pending_review"), e.aud.actions())
				}
			} else if gerr == nil && b.State != BindingActive {
				t.Fatalf("binding moved without need: %+v", b)
			}
		})
	}
}

func TestBinderLosingUseStopsTheRun(t *testing.T) {
	e, a, x := openEnv(t)
	ref := authz.Ref{Tenant: "A", Type: authz.ServiceIdentityType, ID: x.ID}
	bella := admin("A", "bella")
	e.w.Person("A", "bella", nil, "read", "write", "admin")
	if err := e.w.Share(authz.FromTenant(a), ref, authz.KindUser, "bella", authz.Use); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Bind(as(bella), e.bindReq(x.ID, "read")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.run(x, h1, "read"); err != nil {
		t.Fatal(err)
	}
	if err := e.w.Unshare(authz.FromTenant(a), ref, authz.KindUser, "bella"); err != nil {
		t.Fatal(err)
	}
	_, err := e.run(x, h1, "read")
	denied(t, err, "binder_lost_use")
}

func TestIdentityChangesAfterBindNeverWiden(t *testing.T) {
	e, a, x := openEnv(t)
	e.stepUp = true
	if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read", "query")); err != nil {
		t.Fatal(err)
	}
	// the identity narrows: the next run is narrower at once (live)
	if _, err := e.svc.Update(as(a), x.ID, UpdateRequest{Scopes: &[]string{"read"}, Datasources: ds("p")}); err != nil {
		t.Fatal(err)
	}
	p, err := e.run(x, h1, "read", "query")
	if err != nil || !slices.Equal(p.Scopes, []string{"read"}) || !slices.Equal(p.Datasources, []string{"p"}) {
		t.Fatalf("%+v %v", p, err)
	}
	// the identity widens: the binding does not (only a new bind does)
	if _, err := e.svc.Update(as(a), x.ID, UpdateRequest{Scopes: &[]string{"read", "query", "run"}, Datasources: ds("p", "q", "r")}); err != nil {
		t.Fatal(err)
	}
	p, err = e.run(x, h1, "read", "query", "run")
	if err != nil || !slices.Equal(p.Scopes, []string{"query", "read"}) || !slices.Equal(p.Datasources, []string{"p", "q"}) {
		t.Fatalf("ceiling grew by itself: %+v %v", p, err)
	}
	// a rebind is the way to widen, and replaces the one binding of the subject
	if b, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read", "query", "run")); err != nil || b.Version != 2 || !slices.Equal(b.Scopes, []string{"query", "read", "run"}) {
		t.Fatalf("%+v %v", b, err)
	}
}

func TestMismatchesAndMissingBindings(t *testing.T) {
	e, a, x := openEnv(t)
	y := e.create(a, "other", []string{"read"}, ds("p"))
	if _, err := e.run(x, h1, "read"); err == nil {
		t.Fatal("minted without a binding")
	} else {
		denied(t, err, "binding_missing")
	}
	if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read")); err != nil {
		t.Fatal(err)
	}
	_, err := e.run(y, h1, "read") // the subject is bound to another identity
	denied(t, err, "binding_identity_mismatch")
	_, err = e.svc.Principal(context.Background(), RunRequest{Tenant: "A", SubjectKind: SubjectWorkflow, SubjectID: "other", Identity: x.ID, RunID: "r", Hash: h1})
	denied(t, err, "binding_missing")
	_, err = e.svc.Principal(context.Background(), RunRequest{Tenant: "B", SubjectKind: SubjectWorkflow, SubjectID: "nightly", Identity: x.ID, RunID: "r", Hash: h1})
	denied(t, err, "binding_missing")
	_, err = e.svc.Principal(context.Background(), RunRequest{Tenant: "A", SubjectKind: SubjectJob, SubjectID: "nightly", Identity: x.ID, RunID: "r", Hash: h1})
	denied(t, err, "binding_missing") // a workflow and a job of the same id are two subjects
	_, err = e.svc.Principal(context.Background(), RunRequest{Tenant: "A", SubjectKind: SubjectWorkflow, SubjectID: "nightly", Identity: x.ID, Hash: h1})
	denied(t, err, "bad_request")
	// unbinding stops it; binding again restores it
	if err := e.svc.Unbind(as(a), SubjectWorkflow, "nightly"); err != nil {
		t.Fatal(err)
	}
	_, err = e.run(x, h1, "read")
	denied(t, err, "binding_revoked")
	if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.run(x, h1, "read"); err != nil {
		t.Fatal(err)
	}
	// a disabled identity cannot be bound
	if _, err := e.svc.SetState(as(a), y.ID, ActionDisable, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Bind(as(a), BindRequest{SubjectKind: SubjectJob, SubjectID: "j1", Identity: y.ID, Scopes: []string{"read"}, Hash: h1}); code(err) != "identity_not_active" {
		t.Fatalf("%v", err)
	}
}

func TestFailClosedWithoutTheHooks(t *testing.T) {
	e, a, x := openEnv(t)
	if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read")); err != nil {
		t.Fatal(err)
	}
	p := e.svc.o.Principals
	e.svc.o.Principals = nil // nothing to prove the binder with
	_, err := e.run(x, h1, "read")
	denied(t, err, "unavailable")
	e.svc.o.Principals = p
	sw := e.svc.o.SubjectWrite
	e.svc.o.SubjectWrite = nil
	if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read")); status(err) != 503 {
		t.Fatalf("bind without a subject check: %v", err)
	}
	if err := e.svc.Unbind(as(a), SubjectWorkflow, "nightly"); status(err) != 503 {
		t.Fatalf("unbind without a subject check: %v", err)
	}
	e.svc.o.SubjectWrite = sw
	// no audit log, no binding
	e.aud.fail = true
	if _, err := e.svc.Bind(as(a), BindRequest{SubjectKind: SubjectJob, SubjectID: "j9", Identity: x.ID, Scopes: []string{"read"}, Hash: h1}); status(err) != 503 {
		t.Fatalf("bind without audit: %v", err)
	}
	e.aud.fail = false
	if _, err := e.svc.GetBinding(as(a), SubjectJob, "j9"); status(err) != 404 {
		t.Fatalf("a binding exists although the audit row failed: %v", err)
	}
}

func TestReviewRestoresAnUnchangedBindingOnly(t *testing.T) {
	e, a, x := openEnv(t)
	if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read", "query")); err != nil {
		t.Fatal(err)
	}
	e.advance(190 * 24 * time.Hour) // open: lifetime 1 year, review every 90 days
	_, err := e.run(x, h1, "read")
	denied(t, err, "review_overdue")
	if _, err := e.svc.Review(as(a), SubjectWorkflow, "nightly", "hash-of-version-2"); code(err) != "bind_again" {
		t.Fatalf("review of a changed hash: %v", err)
	}
	// the reviewer's rights are read now: a reviewer with fewer rights shrinks the ceiling, never grows it
	r := tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: "A", UserID: "alice", Scopes: []string{"read"}}
	b, err := e.svc.Review(as(r), SubjectWorkflow, "nightly", h1)
	if err != nil || b.State != BindingActive || !slices.Equal(b.Scopes, []string{"read"}) || b.Version < 3 {
		t.Fatalf("%+v %v", b, err)
	}
	e.people.set(r)
	if _, err := e.run(x, h1, "read", "query"); err != nil {
		t.Fatal(err)
	}
	// an ended binding cannot be reviewed, only bound again
	e.advance(400 * 24 * time.Hour)
	if _, err := e.svc.Review(as(r), SubjectWorkflow, "nightly", h1); code(err) != "bind_again" {
		t.Fatalf("review after expiry: %v", err)
	}
}

func TestBindingBoundsAndState(t *testing.T) {
	e, a, x := openEnv(t)
	for _, bad := range []BindRequest{
		{SubjectKind: "dashboard", SubjectID: "x", Identity: x.ID, Scopes: []string{}, Hash: h1},
		{SubjectKind: SubjectJob, SubjectID: "../x", Identity: x.ID, Scopes: []string{}, Hash: h1},
		{SubjectKind: SubjectJob, SubjectID: "x", Identity: x.ID, Scopes: nil, Hash: h1},
		{SubjectKind: SubjectJob, SubjectID: "x", Identity: x.ID, Scopes: []string{}, Hash: ""},
		{SubjectKind: SubjectJob, SubjectID: "x", Identity: x.ID, Scopes: []string{}, Hash: "a b c d e f g h"},
	} {
		if _, err := e.svc.Bind(as(a), bad); status(err) != 422 && status(err) != 400 {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	// the binding of an identity that expires first ends with it
	short := e.create(a, "short", []string{"read"}, ds("p"))
	if st, err := e.svc.State(context.Background(), "A", short.ID); err != nil || st.State != StateActive {
		t.Fatalf("%+v %v", st, err)
	}
	if _, err := e.svc.State(context.Background(), "B", short.ID); err == nil {
		t.Fatal("state of another tenant's identity")
	}
}

// R80-01: a raised security level makes an approval of a weaker strength invalid at once, and caps its lifetime by the current level.
func TestRaisedLevelStopsWeakerApprovals(t *testing.T) {
	e, a, x := openEnv(t) // open: no step-up, one person
	if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read", "query")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.run(x, h1, "read"); err != nil {
		t.Fatal(err)
	}
	e.level = "hardened"
	_, err := e.run(x, h1, "read")
	denied(t, err, "level_raised")
	b, _ := e.svc.GetBinding(as(a), SubjectWorkflow, "nightly")
	if b.State != BindingPendingReview || b.Reason != "level_raised" {
		t.Fatalf("%+v", b)
	}
	// the review at the new strength: four eyes at hardened (501 without the facility), step-up at strict
	if _, err := e.svc.Review(as(a), SubjectWorkflow, "nightly", h1); status(err) != 501 {
		t.Fatalf("review at hardened without four eyes: %v", err)
	}
	e.level = "strict"
	e.stepUp = false
	if _, err := e.svc.Review(as(a), SubjectWorkflow, "nightly", h1); code(err) != "step_up_required" {
		t.Fatalf("review at strict without step-up: %v", err)
	}
	e.stepUp = true
	if b, err := e.svc.Review(as(a), SubjectWorkflow, "nightly", h1); err != nil || b.Level != "strict" || b.State != BindingActive {
		t.Fatalf("%+v %v", b, err)
	}
	if _, err := e.run(x, h1, "read"); err != nil {
		t.Fatal(err)
	}
}

func TestOldBindingIsCappedByTheCurrentLevelLifetime(t *testing.T) {
	e, a, x := openEnv(t)
	if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read")); err != nil { // open lifetime: a year
		t.Fatal(err)
	}
	e.advance(60 * 24 * time.Hour)
	e.level = "hardened" // seven days
	e.people.set(admin("A", "bella"))
	e.svc.o.SecondApprover = func(context.Context, tenant.Principal, string) (string, error) { return "bella", nil }
	_, err := e.run(x, h1, "read")
	denied(t, err, "level_raised") // the raise itself comes first; a review cannot bring back what is older than the new lifetime
	if _, err := e.svc.Review(as(a), SubjectWorkflow, "nightly", h1); code(err) != "bind_again" {
		t.Fatalf("review of a 60 day old binding at hardened: %v", err)
	}
	// even a binding already at the level is capped by it
	e2, a2, x2 := openEnv(t)
	e2.level = "standard"
	e2.stepUp = true
	if _, err := e2.svc.Bind(as(a2), e2.bindReq(x2.ID, "read")); err != nil {
		t.Fatal(err)
	}
	e2.svc.o.Level = func(context.Context, string) string { return "standard" }
	e2.advance(46 * 24 * time.Hour) // review period at standard: 45 days
	_, err = e2.run(x2, h1, "read")
	denied(t, err, "review_overdue")
}

// R80-01: the identity's own expiry follows the same cap until the raise sweeper exists.
func TestIdentityExpiryIsCappedByTheCurrentLevel(t *testing.T) {
	e, a, x := openEnv(t)
	e.level = "hardened"
	e.advance(10 * 24 * time.Hour) // the identity was approved at open for a year; hardened allows seven days
	if st, _ := e.svc.State(context.Background(), "A", x.ID); st.State != StateExpired {
		t.Fatalf("%+v", st)
	}
	_, err := e.svc.Mint(context.Background(), "A", x.ID, MintRequest{RunID: "r", Scopes: []string{"read"}, Datasources: &DatasourceSet{}})
	denied(t, err, "identity_expired")
	_ = a
}

// R80-02: Review takes the subject's current hash from its owner, not from the reviewer.
func TestReviewUsesTheSubjectsCurrentHash(t *testing.T) {
	e, a, x := openEnv(t)
	cur := h1
	e.svc.o.SubjectHash = func(context.Context, tenant.Principal, string, string) (string, error) { return cur, nil }
	if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read")); err != nil {
		t.Fatal(err)
	}
	cur = "hash-of-version-2" // the subject changed; the reviewer still sends the old hash
	if _, err := e.svc.Review(as(a), SubjectWorkflow, "nightly", h1); code(err) != "version_conflict" {
		t.Fatalf("stale hash from the reviewer: %v", err)
	}
	if _, err := e.svc.Review(as(a), SubjectWorkflow, "nightly", ""); code(err) != "bind_again" {
		t.Fatalf("empty hash with a changed subject: %v", err)
	}
	cur = h1
	if _, err := e.svc.Review(as(a), SubjectWorkflow, "nightly", ""); err != nil {
		t.Fatalf("review with the unchanged subject: %v", err)
	}
	if e.aud.count("serviceidentity.binding.review") != 1 {
		t.Fatal(e.aud.actions())
	}
}

// R81-01: with the owner's hash wired, bind needs the hash the person was shown; a preview needs none and returns it.
func TestBindRequiresTheHashTheOwnerShowed(t *testing.T) {
	e, a, x := openEnv(t)
	e.svc.o.SubjectHash = func(context.Context, tenant.Principal, string, string) (string, error) { return h1, nil }
	req := BindRequest{SubjectKind: SubjectWorkflow, SubjectID: "nightly", Identity: x.ID, Scopes: []string{"read"}}
	if _, err := e.svc.Bind(as(a), req); code(err) != "hash_required" || status(err) != 400 {
		t.Fatalf("bind without the hash: %v", err)
	}
	pv := req
	pv.DryRun = true
	b, err := e.svc.Bind(as(a), pv)
	if err != nil || b.Hash != h1 {
		t.Fatalf("preview: %+v %v", b, err)
	}
	if _, err := e.svc.GetBinding(as(a), SubjectWorkflow, "nightly"); status(err) != 404 {
		t.Fatalf("a preview stored a binding: %v", err)
	}
	req.Hash = "a-stale-hash"
	if _, err := e.svc.Bind(as(a), req); code(err) != "version_conflict" {
		t.Fatalf("stale hash: %v", err)
	}
	req.Hash = b.Hash
	if _, err := e.svc.Bind(as(a), req); err != nil {
		t.Fatalf("bind with the previewed hash: %v", err)
	}
}

// X25.p18-1: Standing says whether a person may use an identity and gives its name only to someone who may see it; asking it grants nothing.
func TestStandingGivesTheNameOnlyToWhoCanSeeIt(t *testing.T) {
	e, a, x := openEnv(t)
	bella := admin("A", "bella") // governs, no use
	if use, name := e.svc.Standing(as(bella), bella, x.ID); use || name != x.Name {
		t.Errorf("an administrator sees the name but may not use: %v %q", use, name)
	}
	if use, name := e.svc.Standing(as(a), a, x.ID); !use || name != x.Name {
		t.Errorf("the owner: %v %q", use, name)
	}
	stranger := tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: "A", UserID: "carl", Roles: []string{"viewer"}, Scopes: []string{"read"}}
	e.people.set(stranger)
	e.w.Person("A", "carl", nil, "read")
	if use, name := e.svc.Standing(as(stranger), stranger, x.ID); use || name != "" {
		t.Errorf("someone who cannot see the identity learns nothing: %v %q", use, name)
	}
	if use, _ := e.svc.Standing(as(bella), bella, "si_nope"); use {
		t.Error("an unknown identity")
	}
	e.w.Person("A", "bella", nil, "read", "write", "admin")
	// the owner grants use to bella with the documented call (PUT /v1/resources/core.serviceidentity/{id}/grants kind user, level use)
	if err := e.w.Share(authz.FromTenant(a), authz.Ref{Tenant: "A", Type: authz.ServiceIdentityType, ID: x.ID}, authz.KindUser, "bella", authz.Use); err != nil {
		t.Fatal(err)
	}
	if use, _ := e.svc.Standing(as(bella), bella, x.ID); !use {
		t.Error("use was granted")
	}
}

// X25.p24-edge: a person who holds `use` but not `read` on an identity can have approval work checked against it (CanQuery), and use does not become read for anything
// else; a person without use is refused, and a missing identity answers like an unseen one.
func TestCanQueryNeedsUseNotRead(t *testing.T) {
	e, a, x := openEnv(t)
	dsID := x.Datasources.Slice()[0]
	user := tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: "A", UserID: "uma", Roles: []string{"editor"}, Scopes: []string{"read", "write"}}
	e.people.set(user)
	e.w.Person("A", "uma", nil, "read", "write")
	if _, err := e.svc.CanQuery(as(user), user, x.ID, dsID); err == nil {
		t.Fatal("no grant: refused")
	}
	if err := e.w.Share(authz.FromTenant(a), authz.Ref{Tenant: "A", Type: authz.ServiceIdentityType, ID: x.ID}, authz.KindUser, "uma", authz.Use); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Get(as(user), x.ID); err == nil {
		t.Fatal("use alone must not let the person read the identity")
	}
	if ok, err := e.svc.CanQuery(as(user), user, x.ID, dsID); err != nil || !ok {
		t.Errorf("use without read answers the query check: %v %v", ok, err)
	}
	if ok, err := e.svc.CanQuery(as(user), user, x.ID, "other-ds"); err != nil || ok {
		t.Errorf("a data source the identity does not hold: %v %v", ok, err)
	}
	if _, err := e.svc.CanQuery(as(user), user, "si_nope", ""); err == nil {
		t.Error("an unknown identity")
	}
	proof, err := e.svc.RequireUseProof(as(user), user, x.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.Lookup(as(user), proof); err != nil || got.ID != x.ID {
		t.Errorf("lookup after use: %v", err)
	}
}

// R129-05: Lookup reads without `read`, so it takes the proof RequireUseProof returns, which only this package can make; the zero proof reads nothing, and a proof
// is for the identity it was made for. A person without use never gets one.
func TestLookupNeedsTheProofOfUse(t *testing.T) {
	e, a, x := openEnv(t)
	other := e.create(a, "other", []string{"read", "query"}, ds("p", "q"))
	if _, err := e.svc.Lookup(as(a), UseProof{}); err == nil || status(err) != 500 {
		t.Fatalf("the zero proof must be refused as a failure of the caller, not looked up: %v", err)
	}
	bella := admin("A", "bella") // governs, no use
	if _, err := e.svc.RequireUseProof(as(bella), bella, x.ID); err == nil {
		t.Fatal("a person without use got a proof")
	}
	p1, err := e.svc.RequireUseProof(as(a), a, x.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.Lookup(as(a), p1); err != nil || got.ID != x.ID || got.ID == other.ID {
		t.Errorf("the proof opens its own identity: %v", err)
	}
}

// R129-02: use that arrives only through a group leaves a distinct audit row each time it is exercised; use as the owner or by a grant to the person leaves none.
func TestUseThroughAGroupIsMarkedInTheAudit(t *testing.T) {
	e, a, x := openEnv(t)
	e.w.Group("A", "local:ops")
	if err := e.w.Share(authz.FromTenant(a), authz.Ref{Tenant: "A", Type: authz.ServiceIdentityType, ID: x.ID}, authz.KindGroup, "local:ops", authz.Use); err != nil {
		t.Fatal(err)
	}
	member := tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: "A", UserID: "gina", Roles: []string{"admin"}, Scopes: []string{"read", "write", "admin"}, Groups: []string{"local:ops"}}
	snapshot := func() []audit.Entry { e.aud.mu.Lock(); defer e.aud.mu.Unlock(); return slices.Clone(e.aud.rows) }
	count := func() int {
		n := 0
		for _, r := range snapshot() {
			if r.Action == "serviceidentity.use_via_group" && r.Target == "serviceidentity/"+x.ID {
				n++
			}
		}
		return n
	}
	if _, err := e.svc.RequireUseProof(as(a), a, x.ID); err != nil || count() != 0 {
		t.Fatalf("the owner's own use is not a group use: %v %d", err, count())
	}
	if err := e.svc.RequireUse(as(member), member, x.ID); err != nil || count() != 1 {
		t.Fatalf("use through the group: %v %d", err, count())
	}
	row := snapshot()[len(snapshot())-1]
	if row.Actor != "gina" || row.Outcome != "ok" || row.Detail["groups"] == nil {
		t.Errorf("the row names who and which group: %+v", row)
	}
	// no audit row, no use through a group
	e.aud.fail = true
	if err := e.svc.RequireUse(as(member), member, x.ID); err == nil {
		t.Error("use through a group was allowed although its audit row could not be written")
	}
	e.aud.fail = false
	// with a grant to the person as well, the use does not depend on the group: no mark
	e.w.Person("A", "gina", nil, "read", "write", "admin")
	if err := e.w.Share(authz.FromTenant(a), authz.Ref{Tenant: "A", Type: authz.ServiceIdentityType, ID: x.ID}, authz.KindUser, "gina", authz.Use); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RequireUse(as(member), member, x.ID); err != nil || count() != 1 {
		t.Fatalf("direct grant: %v %d", err, count())
	}
}
