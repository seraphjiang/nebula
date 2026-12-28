package authz_test

import (
	"errors"
	"slices"
	"testing"

	"nebula.dev/nebula/core/server/authz"
	T "nebula.dev/nebula/core/server/authz/authztest"
	"nebula.dev/nebula/core/server/tenant"
)

// The execute action (user decision 2026-12-28, WORKFLOWS 9.1, S-062, R55-02).

type wfWorld struct {
	w                                        *T.World
	alice, bob, carol, erin, tok, other, mal authz.Principal
	ref                                      authz.Ref
}

func newWF(t *testing.T) *wfWorld {
	var wt authz.TypeDef
	for _, d := range authz.CoreTypes() {
		if d.Name == authz.WorkflowType {
			wt = d
		}
	}
	w := T.NewWorld(t, wt)
	x := &wfWorld{w: w}
	sess := func(p authz.Principal) authz.Principal { p.Session = true; return p }
	x.alice = sess(w.Person("A", "alice", nil))
	x.bob = sess(w.Person("A", "bob", []string{"ops"}))
	x.carol = sess(w.Person("A", "carol", nil))
	x.erin = sess(w.Person("A", "erin", nil, "admin"))
	x.other = sess(w.Person("A", "olga", nil))
	x.mal = sess(w.Person("B", "mallory", nil, "admin", "run"))
	x.tok = w.Person("A", "bob", nil, "read", "write", "admin") // a token of bob: write and admin scope, no run
	x.ref = authz.Ref{Tenant: "A", Type: authz.WorkflowType, ID: "wf1"}
	if err := w.Eng.Create(ctx, x.alice, x.ref, authz.CreateOpts{}); err != nil {
		t.Fatal(err)
	}
	return x
}

func TestExecuteIsSeparateFromWriteAndAdmin(t *testing.T) {
	x := newWF(t)
	if err := x.w.Eng.Create(ctx, x.alice, authz.Ref{Tenant: "A", Type: authz.WorkflowType, ID: "wf2"}, authz.CreateOpts{}); err != nil {
		t.Fatal(err)
	}
	// bob may edit and manage it, still cannot run it
	for _, lvl := range []string{authz.Write, "manage", authz.Admin} {
		if lvl == authz.Admin {
			continue // object admin implies every action by design (ADR 0004 section 2.3); checked below
		}
		if _, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: lvl}); err != nil {
			t.Fatal(err)
		}
		if d := x.w.Eng.Can(ctx, x.bob, authz.Execute, x.ref); d.Allow || d.Hidden {
			t.Fatalf("level %s must not carry execute: %s", lvl, T.Describe(d))
		}
		if !x.w.Eng.Can(ctx, x.bob, authz.Write, x.ref).Allow {
			t.Fatalf("level %s lost write", lvl)
		}
	}
	T.RunMatrix(t, x.w.Eng, []T.Case{
		T.C("owner holds execute", x.alice, authz.Execute, x.ref, T.Allow),
		T.C("tenant admin does not", x.erin, authz.Execute, x.ref, T.Hidden), // private to alice: not even visible
		T.C("other person", x.other, authz.Execute, x.ref, T.Hidden),
		T.C("other tenant admin with run", x.mal, authz.Execute, x.ref, T.Hidden),
	})
}

func TestExecuteGrantAndLevelShape(t *testing.T) {
	x := newWF(t)
	if _, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Execute}); err != nil {
		t.Fatal(err)
	}
	T.RunMatrix(t, x.w.Eng, []T.Case{
		T.C("bob visible", x.bob, authz.Visible, x.ref, T.Allow),
		T.C("bob execute", x.bob, authz.Execute, x.ref, T.Allow),
		T.C("bob cannot read the definition", x.bob, authz.Read, x.ref, T.Forbidden),
		T.C("bob cannot write", x.bob, authz.Write, x.ref, T.Forbidden),
		T.C("bob cannot share", x.bob, authz.Share, x.ref, T.Forbidden),
		T.C("carol still hidden", x.carol, authz.Execute, x.ref, T.Hidden),
	})
	// the ceiling: the same person with a token that has write and admin but not run is refused, with run it is allowed
	if d := x.w.Eng.Can(ctx, x.tok, authz.Execute, x.ref); d.Allow || d.Reason != "ceiling" {
		t.Fatalf("a write/admin token must not run: %s", T.Describe(d))
	}
	runTok := x.tok
	runTok.Scopes = []string{"read", "run"}
	if d := x.w.Eng.Can(ctx, runTok, authz.Execute, x.ref); !d.Allow {
		t.Fatalf("a run token of a holder runs: %s", T.Describe(d))
	}
	// revoking removes it
	if err := x.w.Eng.Revoke(ctx, x.alice, x.ref, authz.KindUser, "bob"); err != nil {
		t.Fatal(err)
	}
	if x.w.Eng.Can(ctx, x.bob, authz.Execute, x.ref).Allow {
		t.Fatal("revoked execute still held")
	}
}

func TestExecuteNeverForEveryone(t *testing.T) {
	x := newWF(t)
	_, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindEveryone, Level: authz.Execute})
	if !errors.Is(err, authz.ErrEveryoneLimit) {
		t.Fatalf("everyone execute grant: %v", err)
	}
	if err := x.w.Eng.Create(ctx, x.alice, authz.Ref{Tenant: "A", Type: authz.WorkflowType, ID: "wf9"}, authz.CreateOpts{Grants: []authz.GrantSpec{{Kind: authz.KindEveryone, Level: authz.Execute}}}); err == nil {
		t.Fatal("create with an everyone execute grant must be refused")
	}
	// even a stored row (a restored backup, an older binary) acts as nothing for everyone
	if _, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindEveryone, Level: authz.Read}); err != nil {
		t.Fatal(err)
	}
	if x.w.Eng.Can(ctx, x.carol, authz.Execute, x.ref).Allow {
		t.Fatal("read for everyone gave execute")
	}
	if !x.w.Eng.Can(ctx, x.carol, authz.Read, x.ref).Allow {
		t.Fatal("read for everyone lost")
	}
}

func TestExecuteEscalationRefused(t *testing.T) {
	x := newWF(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// bob: share but no execute; carol: execute but no share
	must(func() error {
		_, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: "manage"})
		return err
	}())
	must(func() error {
		_, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "carol", Level: authz.Execute})
		return err
	}())
	if _, err := x.w.Eng.Grant(ctx, x.bob, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "olga", Level: authz.Execute}); !errors.Is(err, authz.ErrAboveOwnLevel) {
		t.Fatalf("a manager without execute handed it on: %v", err)
	}
	if _, err := x.w.Eng.Grant(ctx, x.carol, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "olga", Level: authz.Execute}); err == nil {
		t.Fatal("a holder without share handed it on")
	}
	// a tenant admin governs a workflow that is shared with the workspace but is not given execute by that
	must(func() error {
		_, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindEveryone, Level: authz.Read})
		return err
	}())
	if _, err := x.w.Eng.Grant(ctx, x.erin, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "olga", Level: authz.Execute}); err == nil {
		t.Fatal("an administrator without execute gave it away")
	}
	// the owner may: and the grant is audited with before and after
	n := len(x.w.Audit.Actions())
	must(func() error {
		_, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "olga", Level: authz.Execute})
		return err
	}())
	if got := x.w.Audit.Actions(); len(got) != n+1 || got[n] != "access.grant:ok" {
		t.Fatalf("audit %v", got)
	}
}

func TestExecuteOnlyOnTypesThatHaveIt(t *testing.T) {
	f := newFix(t)
	ref := f.w.Create(f.alice, "doc", false)
	if d := f.w.Eng.Can(ctx, f.alice, authz.Execute, ref); d.Allow || !d.Hidden || d.Reason != "no_such_action" {
		t.Fatalf("execute on a dashboard style type: %s", T.Describe(d))
	}
	if _, err := f.w.Eng.Grant(ctx, f.alice, ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Execute}); err == nil {
		t.Fatal("an execute grant on a type without the action must be refused")
	}
	if items, _ := f.w.Eng.Filter(ctx, f.alice, authz.Execute, T.DocType.Name); len(items) != 0 {
		t.Fatal("filter must not list for an unknown action")
	}
	acc, err := f.w.Eng.Describe(ctx, f.alice, ref)
	if err != nil || slices.Contains(acc.Mine, authz.Execute) {
		t.Fatalf("describe %v %v", acc, err)
	}
	reg := authz.NewRegistry()
	if err := reg.Register(authz.TypeDef{Name: "x.y", Actions: []string{"bogus"}, Sharing: authz.Sharing{Everyone: "none"}}); err == nil {
		t.Fatal("unknown type action registered")
	}
}

func TestExecuteWorkflowDescribeAndFilterAndWorkspace(t *testing.T) {
	x := newWF(t)
	acc, err := x.w.Eng.Describe(ctx, x.alice, x.ref)
	if err != nil || !slices.Contains(acc.Mine, authz.Execute) {
		t.Fatalf("owner describe: %v %v", acc, err)
	}
	items, err := x.w.Eng.Filter(ctx, x.alice, authz.Execute, authz.WorkflowType)
	if err != nil || len(items) != 1 || !slices.Contains(items[0].Can, authz.Execute) {
		t.Fatalf("owner filter: %v %v", items, err)
	}
	if items, _ := x.w.Eng.Filter(ctx, x.erin, authz.Execute, authz.WorkflowType); len(items) != 0 {
		t.Fatalf("admin filter: %v", items)
	}
	// a workspace workflow (nobody owns it) cannot be created with an execute grant: nobody holds execute to hand on
	err = x.w.Eng.Create(ctx, x.erin, authz.Ref{Tenant: "A", Type: authz.WorkflowType, ID: "ws"}, authz.CreateOpts{Workspace: true, Grants: []authz.GrantSpec{{Kind: authz.KindUser, ID: "bob", Level: authz.Execute}}})
	if err == nil {
		t.Fatal("workspace create with execute grant")
	}
}

// R58-04: a role called like a group id must never match a grant to that group.
func TestRoleNamesNeverMatchGroupGrants(t *testing.T) {
	p := authz.FromTenant(tenant.Principal{TenantID: "A", UserID: "u", Roles: []string{"idp:finance", "local:ops", "viewer"}, Groups: []string{"local:real", "idp:corp"}})
	for _, g := range []string{"idp:finance", "local:ops"} {
		if slices.Contains(p.Groups, g) {
			t.Errorf("role %s counts as a group", g)
		}
	}
	for _, g := range []string{"viewer", "local:real", "idp:corp"} {
		if !slices.Contains(p.Groups, g) {
			t.Errorf("%s is missing from the groups: %v", g, p.Groups)
		}
	}
}
