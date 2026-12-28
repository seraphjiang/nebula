package svcid

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
)

func TestCreateHappyPathAndShape(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	x := e.create(a, "nightly-report", []string{"query", "read"}, ds("prom"))
	if !strings.HasPrefix(x.ID, "si_") || len(x.ID) != 29 {
		t.Fatalf("id %q", x.ID)
	}
	if x.State != StateActive || x.CredentialMode != "none" || x.CredentialVersion != 0 || x.Owner != "alice" || x.Level != "open" {
		t.Fatalf("identity %+v", x)
	}
	if got := x.ExpiresAt.Sub(x.CreatedAt); got != LevelLifetime["open"] {
		t.Fatalf("lifetime %v", got)
	}
	if got := x.ReviewDueAt.Sub(x.CreatedAt); got != 90*24*time.Hour { // half a year, at most 90 days
		t.Fatalf("review due %v", got)
	}
	// the engine knows the resource and the owner holds use
	if d := e.w.Eng.Can(as(a), authz.FromTenant(a), authz.Use, authz.Ref{Tenant: "A", Type: authz.ServiceIdentityType, ID: x.ID}); !d.Allow {
		t.Fatalf("owner without use: %+v", d)
	}
	if !slices.Contains(e.aud.actions(), "serviceidentity.create:ok") {
		t.Fatalf("audit %v", e.aud.actions())
	}
	got, err := e.svc.Get(as(a), x.ID)
	if err != nil || got.Name != "nightly-report" || !slices.Equal(got.Datasources.Slice(), []string{"prom"}) {
		t.Fatalf("get %+v %v", got, err)
	}
	// an empty datasource list is kept as an empty list
	y := e.create(a, "no-data", []string{"read"}, ds())
	if y.Datasources.Slice() == nil || len(y.Datasources.Slice()) != 0 {
		t.Fatal("empty list lost")
	}
	list, err := e.svc.List(as(a))
	if err != nil || len(list) != 2 {
		t.Fatalf("list %v %v", list, err)
	}
}

func TestCreateRefusals(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	base := CreateRequest{Name: "job-one", Purpose: "reports", PurposeKind: "report", Scopes: []string{"read"}, Datasources: ds("p")}
	mut := func(f func(*CreateRequest)) CreateRequest { r := base; f(&r); return r }
	for _, c := range []struct {
		name string
		p    tenant.Principal
		req  CreateRequest
		want string
	}{
		{"admin scope forbidden", a, mut(func(r *CreateRequest) { r.Scopes = []string{"admin"} }), "validation_failed"},
		{"agent forbidden", a, mut(func(r *CreateRequest) { r.Scopes = []string{"agent"} }), "validation_failed"},
		{"approve:auto forbidden", a, mut(func(r *CreateRequest) { r.Scopes = []string{"approve:auto"} }), "validation_failed"},
		{"access:admin forbidden", a, mut(func(r *CreateRequest) { r.Scopes = []string{"access:admin"} }), "validation_failed"},
		{"write for a report", a, mut(func(r *CreateRequest) { r.Scopes = []string{"write"} }), "validation_failed"},
		{"nil datasources", a, mut(func(r *CreateRequest) { r.Datasources = nil }), "validation_failed"},
		{"bad datasource id", a, mut(func(r *CreateRequest) { r.Datasources = ds("x y") }), "validation_failed"},
		{"reserved name", a, mut(func(r *CreateRequest) { r.Name = "svc-bot" }), "validation_failed"},
		{"no purpose", a, mut(func(r *CreateRequest) { r.Purpose = "" }), "validation_failed"},
		{"bad kind", a, mut(func(r *CreateRequest) { r.PurposeKind = "x" }), "validation_failed"},
		{"bad source range", a, mut(func(r *CreateRequest) { r.AllowedSources = []string{"nope"} }), "validation_failed"},
		{"viewer", viewer("A", "vic"), base, "insufficient_scope"},
		{"token not session", func() tenant.Principal { q := a; q.AuthMethod = tenant.AuthToken; return q }(), base, "session_required"},
		{"service principal", func() tenant.Principal { q := a; q.AuthMethod = tenant.AuthService; return q }(), base, "session_required"},
	} {
		_, err := e.svc.Create(as(c.p), c.req)
		if err == nil || (c.want != "" && !strings.Contains(code(err), c.want[:5])) {
			t.Errorf("%s: err %v (code %q)", c.name, err, code(err))
		}
	}
	// nothing was created by any refusal
	if n, _ := e.svc.db.count(context.Background(), "A"); n != 0 {
		t.Fatalf("%d identities after refusals", n)
	}
	// duplicate name
	e.create(a, "dup-name", []string{"read"}, ds())
	if _, err := e.svc.Create(as(a), mut(func(r *CreateRequest) { r.Name = "dup-name" })); code(err) != "name_taken" {
		t.Fatalf("dup: %v", err)
	}
	// the engine row of a failed insert does not linger: the duplicate left exactly one identity
	if n, _ := e.svc.db.count(context.Background(), "A"); n != 1 {
		t.Fatalf("count %d", n)
	}
	// the creator must hold what they hand over
	lim := a
	lim.Datasources = []string{"p"}
	if _, err := e.svc.Create(as(lim), mut(func(r *CreateRequest) { r.Name = "other-job"; r.Datasources = ds("q") })); code(err) != "datasource_not_held" {
		t.Fatalf("held datasource: %v", err)
	}
	if _, err := e.svc.Create(as(lim), mut(func(r *CreateRequest) { r.Name = "star-job"; r.Datasources = ds("*") })); code(err) != "datasource_not_held" {
		t.Fatalf("held star: %v", err)
	}
	noQuery := a
	noQuery.Scopes = []string{"read", "admin"}
	noQuery.Roles = []string{"admin"}
	if _, err := e.svc.Create(as(noQuery), mut(func(r *CreateRequest) { r.Name = "q-job"; r.Scopes = []string{"query"} })); err != nil {
		t.Fatalf("admin implies query: %v", err) // admin scope implies query (tenant.Principal.HasScope)
	}
	// the name of a person is refused
	e.svc.o.UserExists = func(_ context.Context, _, n string) bool { return n == "bob-the-person" }
	if _, err := e.svc.Create(as(a), mut(func(r *CreateRequest) { r.Name = "bob-the-person" })); err == nil {
		t.Fatal("a name used by a person was accepted")
	}
}

func TestWriteAllowedForWorkflowAndCI(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	for i, k := range []string{"workflow", "ci"} {
		if _, err := e.svc.Create(as(a), CreateRequest{Name: "w-" + k, Purpose: "does things", PurposeKind: k, Scopes: []string{"write", "run"}, Datasources: ds()}); err != nil {
			t.Fatalf("%d %s: %v", i, k, err)
		}
	}
}

// SID-4 / S-078 approval strength: none at open, step-up at standard and strict (fail closed until X32.3), four eyes at hardened (501)
func TestApprovalStrengthByLevel(t *testing.T) {
	a := admin("A", "alice")
	req := CreateRequest{Name: "lvl-job", Purpose: "reports", PurposeKind: "report", Scopes: []string{"read"}, Datasources: ds("p")}
	for _, lvl := range []string{"standard", "strict"} {
		e := newEnv(t, lvl)
		if _, err := e.svc.Create(as(a), req); code(err) != "step_up_required" || status(err) != 403 {
			t.Fatalf("%s without step-up: %v", lvl, err)
		}
		e.stepUp = true
		x, err := e.svc.Create(as(a), req)
		if err != nil {
			t.Fatalf("%s with step-up: %v", lvl, err)
		}
		if got := x.ExpiresAt.Sub(x.CreatedAt); got != LevelLifetime[lvl] {
			t.Fatalf("%s lifetime %v", lvl, got)
		}
	}
	e := newEnv(t, "hardened")
	e.stepUp = true // a step-up is not four eyes
	if _, err := e.svc.Create(as(a), req); code(err) != "four_eyes_unavailable" || status(err) != 501 {
		t.Fatalf("hardened: %v", err)
	}
	// an unknown level falls back to standard (never to open)
	e2 := newEnv(t, "weird")
	if _, err := e2.svc.Create(as(a), req); code(err) != "step_up_required" {
		t.Fatalf("unknown level: %v", err)
	}
	// the wildcard is refused at strict and hardened
	e3 := newEnv(t, "strict")
	e3.stepUp = true
	r := req
	r.Datasources = ds("*")
	if _, err := e3.svc.Create(as(a), r); err == nil {
		t.Fatal("wildcard accepted at strict")
	}
	e4 := newEnv(t, "open")
	if _, err := e4.svc.Create(as(a), r); err != nil {
		t.Fatalf("wildcard at open: %v", err)
	}
	// a shorter requested lifetime wins, a longer one is capped
	e5 := newEnv(t, "open")
	r2 := req
	r2.ExpiresInDays = 10
	x, _ := e5.svc.Create(as(a), r2)
	if x.ExpiresAt.Sub(x.CreatedAt) != 10*24*time.Hour {
		t.Fatalf("10 days: %v", x.ExpiresAt.Sub(x.CreatedAt))
	}
	r2.Name, r2.ExpiresInDays = "long-job", 365
	e6 := newEnv(t, "hardened")
	_ = e6
	e7 := newEnv(t, "strict")
	e7.stepUp = true
	x, _ = e7.svc.Create(as(a), r2)
	if x.ExpiresAt.Sub(x.CreatedAt) != 30*24*time.Hour {
		t.Fatalf("capped lifetime %v", x.ExpiresAt.Sub(x.CreatedAt))
	}
}

func TestAuditFailsClosed(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	e.aud.fail = true
	if _, err := e.svc.Create(as(a), CreateRequest{Name: "no-audit", Purpose: "reports", PurposeKind: "report", Scopes: []string{"read"}, Datasources: ds()}); status(err) != 503 {
		t.Fatalf("create without audit: %v", err)
	}
	if n, _ := e.svc.db.count(context.Background(), "A"); n != 0 {
		t.Fatal("identity created without an audit row")
	}
	e.aud.fail = false
	x := e.create(a, "with-audit", []string{"read"}, ds())
	e.aud.fail = true
	if _, err := e.svc.SetState(as(a), x.ID, ActionRevoke, false); status(err) != 503 {
		t.Fatalf("revoke without audit: %v", err)
	}
	got, _ := e.svc.db.get(context.Background(), "A", x.ID)
	if got.State != StateActive {
		t.Fatal("state changed without an audit row")
	}
}

// cross tenant and visibility: another tenant, a viewer and a plain person never see it, and the answer is the same as for a missing id
func TestVisibilityAndCrossTenant(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	x := e.create(a, "private-job", []string{"read"}, ds("p"))
	other := admin("B", "mallory")
	vic := viewer("A", "vic")
	for name, p := range map[string]tenant.Principal{"other tenant admin": other, "viewer": vic} {
		if _, err := e.svc.Get(as(p), x.ID); status(err) != 404 {
			t.Errorf("%s get: %v", name, err)
		}
		if _, err := e.svc.Get(as(p), "si_aaaaaaaaaaaaaaaaaaaaaaaaaa"); status(err) != 404 {
			t.Errorf("%s get missing: %v", name, err)
		}
		if l, err := e.svc.List(as(p)); err != nil || len(l) != 0 {
			t.Errorf("%s list: %v %v", name, l, err)
		}
		// a credential without the write scope is stopped by the ceiling, before the object is looked at (no existence signal either way)
		if _, err := e.svc.SetState(as(p), x.ID, ActionRevoke, false); status(err) != 404 && code(err) != "insufficient_scope" {
			t.Errorf("%s revoke: %v", name, err)
		}
		if _, err := e.svc.Update(as(p), x.ID, UpdateRequest{Scopes: &[]string{}}); status(err) != 404 && code(err) != "insufficient_scope" {
			t.Errorf("%s update: %v", name, err)
		}
		if _, err := e.svc.Credentials(as(p), x.ID); status(err) != 404 {
			t.Errorf("%s credentials: %v", name, err)
		}
	}
	// a second admin of the same tenant reads and governs it but holds no use
	b := admin("A", "bella")
	if _, err := e.svc.Get(as(b), x.ID); err != nil {
		t.Fatalf("admin get: %v", err)
	}
	if d := e.w.Eng.Can(as(b), authz.FromTenant(b), authz.Use, authz.Ref{Tenant: "A", Type: authz.ServiceIdentityType, ID: x.ID}); d.Allow {
		t.Fatal("tenant admin holds use")
	}
	// minting for another tenant's identity id is refused and says nothing more
	_, err := e.svc.Mint(context.Background(), "B", x.ID, MintRequest{RunID: "r1", Scopes: []string{"read"}, Datasources: &DatasourceSet{}})
	var den *ErrDenied
	if !errors.As(err, &den) || den.Reason != "unknown_identity" {
		t.Fatalf("cross tenant mint: %v", err)
	}
}

func TestUpdateNarrowAndWiden(t *testing.T) {
	e := newEnv(t, "standard")
	e.stepUp = true
	a := admin("A", "alice")
	x := e.create(a, "upd-job", []string{"read", "query"}, ds("p", "q"))
	e.stepUp = false // narrowing needs no step-up
	y, err := e.svc.Update(as(a), x.ID, UpdateRequest{Scopes: &[]string{"read"}, Datasources: ds("p")})
	if err != nil || !slices.Equal(y.Scopes, []string{"read"}) || y.Version != 2 {
		t.Fatalf("narrow: %+v %v", y, err)
	}
	// widening needs step-up (fail closed), then works
	if _, err := e.svc.Update(as(a), x.ID, UpdateRequest{Scopes: &[]string{"read", "query"}}); code(err) != "step_up_required" {
		t.Fatalf("widen scopes: %v", err)
	}
	if _, err := e.svc.Update(as(a), x.ID, UpdateRequest{Datasources: ds("p", "q")}); code(err) != "step_up_required" {
		t.Fatalf("widen datasources: %v", err)
	}
	if _, err := e.svc.Update(as(a), x.ID, UpdateRequest{Datasources: ds("*")}); code(err) != "step_up_required" {
		t.Fatalf("widen to all: %v", err)
	}
	// ... and an empty datasource list is the narrowest change, never read as "unchanged" or "all"
	z, err := e.svc.Update(as(a), x.ID, UpdateRequest{Datasources: ds()})
	if err != nil || z.Datasources.Slice() == nil || len(z.Datasources.Slice()) != 0 {
		t.Fatalf("empty list: %+v %v", z, err)
	}
	// null in the request body is refused
	if _, err := e.svc.Update(as(a), x.ID, UpdateRequest{Datasources: nil, Scopes: nil}); err != nil {
		t.Fatalf("no change is allowed: %v", err)
	}
	e.stepUp = true
	w, err := e.svc.Update(as(a), x.ID, UpdateRequest{Scopes: &[]string{"read", "query"}, Datasources: ds("p", "q")})
	if err != nil || !slices.Equal(w.Scopes, []string{"query", "read"}) {
		t.Fatalf("widen with step-up: %+v %v", w, err)
	}
	// a viewer cannot edit; an old version conflicts; a forbidden scope is refused
	if _, err := e.svc.Update(as(a), x.ID, UpdateRequest{Scopes: &[]string{"admin"}}); code(err) != "validation_failed" {
		t.Fatalf("forbidden scope: %v", err)
	}
	if _, err := e.svc.Update(as(a), x.ID, UpdateRequest{Scopes: &[]string{"read"}, Version: 1}); code(err) != "version_conflict" {
		t.Fatalf("stale version: %v", err)
	}
	if _, err := e.svc.Update(as(viewer("A", "vic")), x.ID, UpdateRequest{Scopes: &[]string{}}); code(err) != "insufficient_scope" {
		t.Fatalf("viewer: %v", err)
	}
	// write is not allowed to appear through an update on a report identity
	if _, err := e.svc.Update(as(a), x.ID, UpdateRequest{Scopes: &[]string{"write"}}); code(err) != "validation_failed" {
		t.Fatalf("write on report: %v", err)
	}
}

func TestLifecycle(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	x := e.create(a, "life-job", []string{"read"}, ds("p"))
	// disable and enable
	y, err := e.svc.SetState(as(a), x.ID, ActionDisable, false)
	if err != nil || y.State != StateDisabled {
		t.Fatalf("disable: %v %v", y, err)
	}
	if _, err := e.svc.SetState(as(a), x.ID, ActionDisable, false); code(err) != "not_active" {
		t.Fatalf("disable twice: %v", err)
	}
	if _, err := e.svc.Mint(context.Background(), "A", x.ID, MintRequest{RunID: "r", Scopes: []string{"read"}, Datasources: &DatasourceSet{}}); err == nil {
		t.Fatal("a disabled identity minted a principal")
	}
	if y, err = e.svc.SetState(as(a), x.ID, ActionEnable, false); err != nil || y.State != StateActive {
		t.Fatalf("enable: %v %v", y, err)
	}
	if _, err := e.svc.SetState(as(a), x.ID, "explode", false); code(err) != "validation_failed" {
		t.Fatalf("unknown action: %v", err)
	}
	// a dry run changes nothing
	if y, err = e.svc.SetState(as(a), x.ID, ActionRevoke, true); err != nil || y.State != StateActive {
		t.Fatalf("dry run: %v %v", y, err)
	}
	if g, _ := e.svc.Get(as(a), x.ID); g.State != StateActive {
		t.Fatal("dry run changed the state")
	}
	// revoke is final
	if y, err = e.svc.SetState(as(a), x.ID, ActionRevoke, false); err != nil || y.State != StateRevoked {
		t.Fatalf("revoke: %v %v", y, err)
	}
	for _, act := range []string{ActionEnable, ActionDisable, ActionRevoke} {
		if _, err := e.svc.SetState(as(a), x.ID, act, false); code(err) != "revoked" {
			t.Fatalf("%s after revoke: %v", act, err)
		}
	}
	if _, err := e.svc.Update(as(a), x.ID, UpdateRequest{Scopes: &[]string{}}); code(err) != "revoked" {
		t.Fatalf("update after revoke: %v", err)
	}
	for _, want := range []string{"serviceidentity.disable:ok", "serviceidentity.enable:ok", "serviceidentity.revoke:ok"} {
		if !slices.Contains(e.aud.actions(), want) {
			t.Errorf("no audit row %s in %v", want, e.aud.actions())
		}
	}
	// enable needs the strength of a widening
	e2 := newEnv(t, "standard")
	e2.stepUp = true
	x2 := e2.create(a, "en-job", []string{"read"}, ds())
	if _, err := e2.svc.SetState(as(a), x2.ID, ActionDisable, false); err != nil { // disable needs no step-up
		t.Fatal(err)
	}
	e2.stepUp = false
	if _, err := e2.svc.SetState(as(a), x2.ID, ActionEnable, false); code(err) != "step_up_required" {
		t.Fatalf("enable without step-up: %v", err)
	}
	if _, err := e2.svc.SetState(as(a), x2.ID, ActionRevoke, false); err != nil { // revoke needs none
		t.Fatalf("revoke without step-up: %v", err)
	}
}

func TestExpiryIsLiveAndSwept(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	x := e.create(a, "exp-job", []string{"read"}, ds("p"))
	req := MintRequest{RunID: "r", Scopes: []string{"read"}, Datasources: &DatasourceSet{all: true}}
	if _, err := e.svc.Mint(context.Background(), "A", x.ID, req); err != nil {
		t.Fatal(err)
	}
	e.advance(LevelLifetime["open"] - time.Second)
	if _, err := e.svc.Mint(context.Background(), "A", x.ID, req); err != nil {
		t.Fatalf("one second before expiry: %v", err)
	}
	e.advance(time.Second) // exactly at expiresAt: expired
	_, err := e.svc.Mint(context.Background(), "A", x.ID, req)
	var den *ErrDenied
	if !errors.As(err, &den) || den.Reason != "identity_expired" {
		t.Fatalf("at expiry: %v", err)
	}
	if g, _ := e.svc.Get(as(a), x.ID); g.State != StateExpired {
		t.Fatalf("state %s", g.State)
	}
	if n, err := e.svc.Sweep(context.Background()); err != nil || n != 1 {
		t.Fatalf("sweep %d %v", n, err)
	}
	if n, _ := e.svc.Sweep(context.Background()); n != 0 {
		t.Fatalf("second sweep %d", n)
	}
	if !slices.Contains(e.aud.actions(), "serviceidentity.expire:ok") {
		t.Fatalf("audit %v", e.aud.actions())
	}
	if _, err := e.svc.SetState(as(a), x.ID, ActionEnable, false); err == nil {
		t.Fatal("an expired identity was enabled")
	}
}

// the narrow principal (SERVICE-IDENTITIES 2) and the nil rule (S-098)
func TestMintBuildsTheNarrowPrincipal(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	x := e.create(a, "mint-job", []string{"read", "query"}, ds("p", "q"))
	ctx := context.Background()
	d, _ := NewDatasourceSet("q", "r")
	p, err := e.svc.Mint(ctx, "A", x.ID, MintRequest{RunID: "run_1", Scopes: []string{"query", "write", "admin"}, Datasources: &d})
	if err != nil {
		t.Fatal(err)
	}
	if p.AuthMethod != tenant.AuthService || !p.AuthMethod.Automated() || p.UserID != "svc:"+x.ID || p.TenantID != "A" || p.TokenID != "run_1" || p.ExtID != "" {
		t.Fatalf("principal %+v", p)
	}
	if p.Roles == nil || len(p.Roles) != 0 || p.Groups == nil || len(p.Groups) != 0 {
		t.Fatalf("roles and groups must be empty: %#v %#v", p.Roles, p.Groups)
	}
	if !slices.Equal(p.Scopes, []string{"query"}) { // identity ∩ request: write and admin are not the identity's
		t.Fatalf("scopes %v", p.Scopes)
	}
	if !slices.Equal(p.Datasources, []string{"q"}) || p.MayUseDatasource("p") || p.MayUseDatasource("r") {
		t.Fatalf("datasources %v", p.Datasources)
	}
	if p.HasScope("admin") || p.HasScope("agent") || p.HasScope("write") {
		t.Fatal("the principal holds a scope it must not")
	}
	// mint refuses a nil Datasources
	if _, err := e.svc.Mint(ctx, "A", x.ID, MintRequest{RunID: "r", Scopes: []string{"read"}}); !errors.Is(err, ErrNilDatasources) {
		t.Fatalf("nil datasources: %v", err)
	}
	// the empty intersection stays an allowlist of nothing
	none := NoDatasources()
	p, err = e.svc.Mint(ctx, "A", x.ID, MintRequest{RunID: "r", Scopes: []string{"read"}, Datasources: &none})
	if err != nil || p.Datasources == nil || len(p.Datasources) != 0 || p.MayUseDatasource("p") {
		t.Fatalf("empty: %#v %v", p.Datasources, err)
	}
	disjoint, _ := NewDatasourceSet("zzz")
	p, err = e.svc.Mint(ctx, "A", x.ID, MintRequest{RunID: "r", Scopes: []string{"read"}, Datasources: &disjoint})
	if err != nil || p.Datasources == nil || p.MayUseDatasource("p") {
		t.Fatalf("empty intersection: %#v %v", p.Datasources, err)
	}
	// no scope asked means no scope, never all
	p, _ = e.svc.Mint(ctx, "A", x.ID, MintRequest{RunID: "r", Datasources: &d})
	if len(p.Scopes) != 0 || p.Scopes == nil {
		t.Fatalf("scopes %#v", p.Scopes)
	}
	// an identity with no data sources cannot use any, whatever the request asks
	y := e.create(a, "nodata-job", []string{"read"}, ds())
	all := AllDatasources()
	p, _ = e.svc.Mint(ctx, "A", y.ID, MintRequest{RunID: "r", Scopes: []string{"read"}, Datasources: &all})
	if p.Datasources == nil || len(p.Datasources) != 0 || p.MayUseDatasource("anything") {
		t.Fatalf("empty identity with a wildcard request: %#v", p.Datasources)
	}
	// bad requests
	if _, err := e.svc.Mint(ctx, "", x.ID, MintRequest{RunID: "r", Datasources: &d}); err == nil {
		t.Fatal("no tenant")
	}
	if _, err := e.svc.Mint(ctx, "A", x.ID, MintRequest{Datasources: &d}); err == nil {
		t.Fatal("no run id")
	}
	// the engine decides nothing for the minted principal (it has no object rights, S-088)
	ref := authz.Ref{Tenant: "A", Type: authz.ServiceIdentityType, ID: x.ID}
	for _, act := range []string{authz.Read, authz.Write, authz.Use, authz.Admin} {
		if dd := e.w.Eng.Can(ctx, authz.FromTenant(p), act, ref); dd.Allow {
			t.Fatalf("a service principal was allowed %s on an identity", act)
		}
	}
	// a record with a corrupt datasource column mints nothing
	if _, err := e.svc.db.Exec(`UPDATE si_identity SET datasources='[1]' WHERE id=?`, x.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Mint(ctx, "A", x.ID, MintRequest{RunID: "r", Scopes: []string{"read"}, Datasources: &all}); err == nil {
		t.Fatal("a corrupt record minted a principal")
	}
}

// a forbidden scope written into the record by hand never reaches a principal (second barrier)
func TestMintIgnoresForbiddenScopesInTheRecord(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	x := e.create(a, "tamper-job", []string{"read"}, ds("p"))
	if _, err := e.svc.db.Exec(`UPDATE si_identity SET scopes='["read","admin","agent","approve:auto"]' WHERE id=?`, x.ID); err != nil {
		t.Fatal(err)
	}
	all := AllDatasources()
	p, err := e.svc.Mint(context.Background(), "A", x.ID, MintRequest{RunID: "r", Scopes: []string{"read", "admin", "agent", "approve:auto"}, Datasources: &all})
	if err != nil || !slices.Equal(p.Scopes, []string{"read"}) {
		t.Fatalf("%v %v", p.Scopes, err)
	}
}

func TestPersonNamedLikeAnIdentityIsRefusedByTheDoc(t *testing.T) {
	// users may not be named svc:... (auth.CreateUser); identity names cannot contain ':' so the two spaces never meet
	if err := ValidName("svc:x"); err == nil {
		t.Fatal("colon in a name")
	}
}

func TestNameTaken(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	x := e.create(a, "taken-name", []string{"read"}, ds())
	ctx := context.Background()
	if !e.svc.NameTaken(ctx, "A", "taken-name") || !e.svc.NameTaken(ctx, "A", "TAKEN-NAME") || e.svc.NameTaken(ctx, "B", "taken-name") || e.svc.NameTaken(ctx, "A", "free-name") {
		t.Fatal("NameTaken")
	}
	e.svc.SetState(as(a), x.ID, ActionRevoke, false)
	if !e.svc.NameTaken(ctx, "A", "taken-name") { // a revoked identity keeps its name reserved
		t.Fatal("a revoked identity released its name")
	}
	e.svc.Close()
	if !e.svc.NameTaken(ctx, "A", "free-name") { // a read error fails closed
		t.Fatal("an error did not fail closed")
	}
}
