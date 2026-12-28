package authz_test

import (
	"errors"
	"testing"

	"nebula.dev/nebula/core/server/authz"
	T "nebula.dev/nebula/core/server/authz/authztest"
	"nebula.dev/nebula/core/server/tenant"
)

// The use action of core.serviceidentity (ADR 0009, SERVICE-IDENTITIES 4, S-078): same shape as execute, with its own ceiling.

type siWorld struct {
	w                                 *T.World
	alice, bob, carol, erin, tok, mal authz.Principal
	ref                               authz.Ref
}

func newSI(t *testing.T) *siWorld {
	var st authz.TypeDef
	for _, d := range authz.CoreTypes() {
		if d.Name == authz.ServiceIdentityType {
			st = d
		}
	}
	w := T.NewWorld(t, st)
	x := &siWorld{w: w}
	sess := func(p authz.Principal) authz.Principal { p.Session = true; return p }
	x.alice = sess(w.Person("A", "alice", nil, "admin"))
	x.bob = sess(w.Person("A", "bob", nil))
	x.carol = sess(w.Person("A", "carol", nil))
	x.erin = sess(w.Person("A", "erin", nil, "admin"))
	x.mal = sess(w.Person("B", "mallory", nil, "admin"))
	x.tok = w.Person("A", "bob", nil, "read", "write", "admin") // a token of an admin: no session
	x.ref = authz.Ref{Tenant: "A", Type: authz.ServiceIdentityType, ID: "si_1"}
	if err := w.Eng.Create(ctx, x.alice, x.ref, authz.CreateOpts{}); err != nil {
		t.Fatal(err)
	}
	return x
}

func TestUseIsSeparateFromWriteAndAdmin(t *testing.T) {
	x := newSI(t)
	T.RunMatrix(t, x.w.Eng, []T.Case{
		T.C("owner holds use", x.alice, authz.Use, x.ref, T.Allow),
		T.C("tenant admin reads", x.erin, authz.Read, x.ref, T.Allow),
		T.C("tenant admin writes", x.erin, authz.Write, x.ref, T.Allow),
		T.C("tenant admin does not hold use", x.erin, authz.Use, x.ref, T.Forbidden),
		T.C("other person hidden", x.carol, authz.Use, x.ref, T.Hidden),
		T.C("other tenant admin hidden", x.mal, authz.Use, x.ref, T.Hidden),
	})
	for _, lvl := range []string{authz.Write, "manage"} { // no ordinary level carries use
		if _, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: lvl}); err != nil {
			t.Fatal(err)
		}
		if d := x.w.Eng.Can(ctx, x.bob, authz.Use, x.ref); d.Allow {
			t.Fatalf("level %s must not carry use: %s", lvl, T.Describe(d))
		}
	}
}

func TestUseGrantShapeAndCeiling(t *testing.T) {
	x := newSI(t)
	if _, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Use}); err != nil {
		t.Fatal(err)
	}
	T.RunMatrix(t, x.w.Eng, []T.Case{
		T.C("bob visible", x.bob, authz.Visible, x.ref, T.Allow),
		T.C("bob use", x.bob, authz.Use, x.ref, T.Allow),
		T.C("bob cannot read the metadata", x.bob, authz.Read, x.ref, T.Forbidden),
		T.C("bob cannot write", x.bob, authz.Write, x.ref, T.Forbidden),
		T.C("carol still hidden", x.carol, authz.Use, x.ref, T.Hidden),
	})
	// a token (no session) needs the admin scope; with it, the grant still decides
	tok := x.tok
	tok.Scopes = []string{"read", "write"}
	if d := x.w.Eng.Can(ctx, tok, authz.Use, x.ref); d.Allow || d.Reason != "ceiling" {
		t.Fatalf("a token without admin must not use: %s", T.Describe(d))
	}
	// bob (grant holder) cannot hand it on without share; an admin who does not hold use cannot grant it either
	if _, err := x.w.Eng.Grant(ctx, x.erin, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "carol", Level: authz.Use}); !errors.Is(err, authz.ErrAboveOwnLevel) {
		t.Fatalf("an admin without use granted use: %v", err)
	}
	if _, err := x.w.Eng.Grant(ctx, x.bob, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "carol", Level: authz.Use}); err == nil {
		t.Fatal("a use holder without share granted use")
	}
	if err := x.w.Eng.Revoke(ctx, x.alice, x.ref, authz.KindUser, "bob"); err != nil {
		t.Fatal(err)
	}
	if x.w.Eng.Can(ctx, x.bob, authz.Use, x.ref).Allow {
		t.Fatal("revoked use still held")
	}
}

func TestUseNeverForEveryoneNorServicePrincipals(t *testing.T) {
	x := newSI(t)
	if _, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindEveryone, Level: authz.Use}); !errors.Is(err, authz.ErrEveryoneLimit) {
		t.Fatalf("everyone use grant: %v", err)
	}
	if err := x.w.Eng.Create(ctx, x.alice, authz.Ref{Tenant: "A", Type: authz.ServiceIdentityType, ID: "si_9"}, authz.CreateOpts{Grants: []authz.GrantSpec{{Kind: authz.KindEveryone, Level: authz.Use}}}); err == nil {
		t.Fatal("create with an everyone use grant must be refused")
	}
	if err := x.w.Eng.Create(ctx, x.erin, authz.Ref{Tenant: "A", Type: authz.ServiceIdentityType, ID: "si_8"}, authz.CreateOpts{Workspace: true, Grants: []authz.GrantSpec{{Kind: authz.KindUser, ID: "bob", Level: authz.Use}}}); err == nil {
		t.Fatal("use on a workspace object must be refused")
	}
	// a service principal (what FromTenant builds for AuthService) is denied every action, even with every scope
	sp := authz.FromTenant(tenant.Principal{AuthMethod: tenant.AuthService, TenantID: "A", UserID: "svc:si_1", Scopes: []string{"read", "query", "run", "write", "admin"}})
	if sp.Kind != authz.KindService || sp.Session {
		t.Fatalf("service principal shape: %+v", sp)
	}
	for _, a := range []string{authz.Visible, authz.Read, authz.Write, authz.Delete, authz.Share, authz.Admin, authz.Use, authz.Create} {
		if d := x.w.Eng.Can(ctx, sp, a, x.ref); d.Allow {
			t.Fatalf("service principal allowed %s", a)
		}
	}
}

func TestUseOnlyOnTypesThatHaveIt(t *testing.T) {
	x := newWF(t)
	if d := x.w.Eng.Can(ctx, x.alice, authz.Use, x.ref); d.Allow {
		t.Fatal("a workflow has no use action")
	}
	if _, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Use}); err == nil {
		t.Fatal("a use grant on a workflow was accepted")
	}
}
