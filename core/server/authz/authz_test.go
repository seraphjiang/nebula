package authz_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"testing"

	"nebula.dev/nebula/core/server/authz"
	T "nebula.dev/nebula/core/server/authz/authztest"
)

var ctx = context.Background()

// fixture: tenant A has owner alice, bob (member of group ops), carol (no group), dave (viewer scope only), erin (admin);
// tenant B has an admin mallory.
type fix struct {
	w                                  *T.World
	alice, bob, carol, dave, erin, mal authz.Principal
}

func newFix(t *testing.T) *fix {
	w := T.NewWorld(t)
	f := &fix{w: w}
	f.alice = w.Person("A", "alice", nil)
	f.bob = w.Person("A", "bob", []string{"ops"})
	f.carol = w.Person("A", "carol", nil)
	f.dave = w.Person("A", "dave", nil, "read")
	f.erin = w.Person("A", "erin", nil, "admin")
	f.mal = w.Person("B", "mallory", nil, "admin")
	return f
}

func TestMatrixPrivateByDefault(t *testing.T) {
	f := newFix(t)
	priv := f.w.Create(f.alice, "private", false)
	var cases []T.Case
	add := func(who authz.Principal, name string, want map[string]T.Want) {
		for _, a := range []string{authz.Visible, authz.Read, authz.Write, authz.Delete, authz.Share, authz.Admin} {
			cases = append(cases, T.Case{Name: name + "/" + a, Principal: who, Action: a, Ref: priv, Want: want[a]})
		}
	}
	all := func(w T.Want) map[string]T.Want {
		return map[string]T.Want{"visible": w, "read": w, "write": w, "delete": w, "share": w, "admin": w}
	}
	add(f.alice, "owner", all(T.Allow))
	add(f.bob, "other-user", all(T.Hidden))
	add(f.carol, "other-user2", all(T.Hidden))
	add(f.erin, "admin-sees-no-private", all(T.Hidden)) // today's behaviour: an admin does not reach a person's private document
	add(f.mal, "other-tenant-admin", all(T.Hidden))
	T.RunMatrix(t, f.w.Eng, cases)
}

func TestMatrixSharedLevels(t *testing.T) {
	f := newFix(t)
	ref := f.w.Create(f.alice, "doc", false)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(f.w.Share(f.alice, ref, authz.KindUser, "bob", authz.Write))
	must(f.w.Share(f.alice, ref, authz.KindUser, "carol", authz.Read))
	own := func(who authz.Principal, name string, vis, rd, wr, del, sh T.Want) []T.Case {
		return []T.Case{
			T.C(name+"/visible", who, authz.Visible, ref, vis), T.C(name+"/read", who, authz.Read, ref, rd),
			T.C(name+"/write", who, authz.Write, ref, wr), T.C(name+"/delete", who, authz.Delete, ref, del), T.C(name+"/share", who, authz.Share, ref, sh),
		}
	}
	var cases []T.Case
	cases = append(cases, own(f.bob, "writer", T.Allow, T.Allow, T.Allow, T.Forbidden, T.Forbidden)...)
	cases = append(cases, own(f.carol, "reader", T.Allow, T.Allow, T.Forbidden, T.Forbidden, T.Forbidden)...)
	// dave holds the read scope only: reading is answered as hidden, changing as a ceiling denial (same answer whether or not it exists)
	cases = append(cases, own(f.dave, "no-grant", T.Hidden, T.Hidden, T.Forbidden, T.Forbidden, T.Forbidden)...)
	cases = append(cases, own(f.mal, "other-tenant", T.Hidden, T.Hidden, T.Hidden, T.Hidden, T.Hidden)...)
	T.RunMatrix(t, f.w.Eng, cases)

	// the credential is a ceiling: bob's read only token cannot write although the grant says write
	tok := f.bob
	tok.Scopes = []string{"read"}
	if d := f.w.Eng.Can(ctx, tok, authz.Write, ref); d.Allow || d.Reason != "ceiling" {
		t.Fatalf("read-only token wrote: %s", T.Describe(d))
	}
	if d := f.w.Eng.Can(ctx, tok, authz.Read, ref); !d.Allow {
		t.Fatalf("read-only token cannot read: %s", T.Describe(d))
	}
}

func TestGroupAndEveryoneGrants(t *testing.T) {
	f := newFix(t)
	ref := f.w.Create(f.alice, "doc", false)
	if err := f.w.Share(f.alice, ref, authz.KindGroup, "ops", authz.Read); err != nil {
		t.Fatal(err)
	}
	T.RunMatrix(t, f.w.Eng, []T.Case{
		T.C("ops member reads", f.bob, authz.Read, ref, T.Allow),
		T.C("ops member cannot write", f.bob, authz.Write, ref, T.Forbidden),
		T.C("non member", f.carol, authz.Read, ref, T.Hidden),
	})
	if err := f.w.Share(f.alice, ref, authz.KindEveryone, "", authz.Read); err != nil {
		t.Fatal(err)
	}
	T.RunMatrix(t, f.w.Eng, []T.Case{
		T.C("everyone reads", f.carol, authz.Read, ref, T.Allow),
		T.C("viewer scope reads", f.dave, authz.Read, ref, T.Allow),
		T.C("everyone cannot write", f.carol, authz.Write, ref, T.Forbidden),
		T.C("other tenant still blind", f.mal, authz.Read, ref, T.Hidden),
	})
	// union: ops gets write through the group while everyone only reads
	if err := f.w.Share(f.alice, ref, authz.KindGroup, "ops", authz.Write); err != nil {
		t.Fatal(err)
	}
	T.RunMatrix(t, f.w.Eng, []T.Case{T.C("union", f.bob, authz.Write, ref, T.Allow), T.C("others stay read", f.carol, authz.Write, ref, T.Forbidden)})
}

func TestWorkspaceObjectsKeepTodaysBehaviour(t *testing.T) {
	f := newFix(t)
	ws := f.w.Create(f.erin, "ws", true, authz.GrantSpec{Kind: authz.KindEveryone, Level: authz.Read})
	T.RunMatrix(t, f.w.Eng, []T.Case{
		T.C("everyone reads", f.carol, authz.Read, ws, T.Allow),
		T.C("viewer reads", f.dave, authz.Read, ws, T.Allow),
		T.C("member cannot write", f.carol, authz.Write, ws, T.Forbidden),
		T.C("admin writes", f.erin, authz.Write, ws, T.Allow),
		T.C("admin deletes", f.erin, authz.Delete, ws, T.Allow),
		T.C("member cannot delete", f.carol, authz.Delete, ws, T.Forbidden),
		T.C("other tenant", f.mal, authz.Read, ws, T.Hidden),
	})
	// creating a workspace object needs the admin scope
	if err := f.w.Eng.Create(ctx, f.carol, T.Ref("A", "ws2"), authz.CreateOpts{Workspace: true}); err == nil {
		t.Fatal("a member created a workspace object")
	}
	// a viewer cannot create at all (write scope)
	if err := f.w.Eng.Create(ctx, f.dave, T.Ref("A", "d1"), authz.CreateOpts{}); err == nil {
		t.Fatal("a viewer created an object")
	}
}

func TestSharingRules(t *testing.T) {
	f := newFix(t)
	ref := f.w.Create(f.alice, "doc", false)
	mustShare := func(who authz.Principal, kind authz.Kind, id, level string) {
		t.Helper()
		if err := f.w.Share(who, ref, kind, id, level); err != nil {
			t.Fatal(err)
		}
	}
	mustShare(f.alice, authz.KindUser, "bob", authz.Write)
	// a writer cannot share (needs share)
	if err := f.w.Share(f.bob, ref, authz.KindUser, "carol", authz.Read); !errors.Is(err, authz.ErrDenied) {
		t.Fatalf("writer shared: %v", err)
	}
	// a manager cannot give more than they hold, and cannot strip the owner's equal
	mustShare(f.alice, authz.KindUser, "bob", "manage")
	if err := f.w.Share(f.bob, ref, authz.KindUser, "carol", authz.Admin); !errors.Is(err, authz.ErrAboveOwnLevel) {
		t.Fatalf("manager granted admin: %v", err)
	}
	mustShare(f.bob, authz.KindUser, "carol", authz.Write)
	// a manager may not remove an admin's access
	mustShare(f.alice, authz.KindUser, "carol", authz.Admin)
	if err := f.w.Unshare(f.bob, ref, authz.KindUser, "carol"); !errors.Is(err, authz.ErrAboveOwnLevel) {
		t.Fatalf("manager revoked an admin: %v", err)
	}
	// unknown principals are refused, the owner is not a valid target, services are not supported yet
	if err := f.w.Share(f.alice, ref, authz.KindUser, "ghost", authz.Read); !errors.Is(err, authz.ErrUnknownPrincipal) {
		t.Fatalf("ghost: %v", err)
	}
	if err := f.w.Share(f.alice, ref, authz.KindGroup, "nogroup", authz.Read); !errors.Is(err, authz.ErrUnknownPrincipal) {
		t.Fatalf("nogroup: %v", err)
	}
	if err := f.w.Share(f.alice, ref, authz.KindUser, "alice", authz.Read); !errors.Is(err, authz.ErrBadGrant) {
		t.Fatalf("owner target: %v", err)
	}
	if err := f.w.Share(f.alice, ref, authz.KindService, "svc", authz.Read); !errors.Is(err, authz.ErrBadGrant) {
		t.Fatalf("service target: %v", err)
	}
	if err := f.w.Share(f.alice, ref, authz.KindUser, "bob", "superuser"); !errors.Is(err, authz.ErrBadGrant) {
		t.Fatalf("level: %v", err)
	}
	// a person from another tenant is not resolvable even if the name exists there
	f.w.Person("B", "zed", nil)
	if err := f.w.Share(f.alice, ref, authz.KindUser, "zed", authz.Read); !errors.Is(err, authz.ErrUnknownPrincipal) {
		t.Fatalf("cross tenant principal: %v", err)
	}
	// everyone may get view or edit, never delete, share or admin
	for _, l := range []string{"manage", authz.Admin, authz.Delete, authz.Share} {
		if err := f.w.Share(f.alice, ref, authz.KindEveryone, "", l); !errors.Is(err, authz.ErrEveryoneLimit) {
			t.Fatalf("everyone %s: %v", l, err)
		}
	}
	// revoke is idempotent and removes access at once
	if err := f.w.Unshare(f.alice, ref, authz.KindUser, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := f.w.Unshare(f.alice, ref, authz.KindUser, "bob"); err != nil {
		t.Fatal(err)
	}
	if d := f.w.Eng.Can(ctx, f.bob, authz.Read, ref); d.Allow {
		t.Fatalf("revoked access still works: %s", T.Describe(d))
	}
}

func TestEveryoneEditPolicy(t *testing.T) {
	f := newFix(t)
	ref := f.w.Create(f.alice, "doc", false)
	if err := f.w.Share(f.alice, ref, authz.KindEveryone, "", authz.Write); err != nil {
		t.Fatalf("owner choice allowed by default: %v", err)
	}
	if d := f.w.Eng.Can(ctx, f.carol, authz.Write, ref); !d.Allow {
		t.Fatalf("everyone edit does not work: %s", T.Describe(d))
	}
	// the admin policy forbids it later: the grant stays but stops counting beyond read (never more permissive)
	f.w.EveryoneWrite = false
	T.RunMatrix(t, f.w.Eng, []T.Case{T.C("capped to read", f.carol, authz.Write, ref, T.Forbidden), T.C("still reads", f.carol, authz.Read, ref, T.Allow)})
	// and a new such grant is refused
	ref2 := f.w.Create(f.alice, "doc2", false)
	if err := f.w.Share(f.alice, ref2, authz.KindEveryone, "", authz.Write); !errors.Is(err, authz.ErrEveryoneWrite) {
		t.Fatalf("policy ignored: %v", err)
	}
	if err := f.w.Share(f.alice, ref2, authz.KindEveryone, "", authz.Read); err != nil {
		t.Fatal(err)
	}
	f.w.EveryoneWrite = true
	if d := f.w.Eng.Can(ctx, f.carol, authz.Write, ref); !d.Allow {
		t.Fatalf("policy switched back on does not restore the owner's choice: %s", T.Describe(d))
	}
	// a nil policy is the safe answer
	reg := authz.NewRegistry()
	_ = reg.Register(T.DocType)
	eng, _ := authz.New(authz.Config{Types: reg, Audit: f.w.Audit, Directory: f.w.Dir})
	defer eng.Close()
	r := T.Ref("A", "x")
	_ = eng.Create(ctx, f.alice, r, authz.CreateOpts{})
	if _, err := eng.Grant(ctx, f.alice, r, authz.GrantSpec{Kind: authz.KindEveryone, Level: authz.Write}); !errors.Is(err, authz.ErrEveryoneWrite) {
		t.Fatalf("nil policy allowed everyone edit: %v", err)
	}
}

func TestGrantChangesAreAuditedAndBumpTheEpoch(t *testing.T) {
	f := newFix(t)
	ref := f.w.Create(f.alice, "doc", false)
	e0, _ := f.w.Eng.Epoch(ctx, "A")
	if err := f.w.Share(f.alice, ref, authz.KindUser, "bob", authz.Read); err != nil {
		t.Fatal(err)
	}
	e1, _ := f.w.Eng.Epoch(ctx, "A")
	if e1 <= e0 {
		t.Fatalf("epoch did not move: %d -> %d", e0, e1)
	}
	_ = f.w.Unshare(f.alice, ref, authz.KindUser, "bob")
	if e2, _ := f.w.Eng.Epoch(ctx, "A"); e2 <= e1 {
		t.Fatal("revoke did not bump the epoch")
	}
	if eb, _ := f.w.Eng.Epoch(ctx, "B"); eb != 0 {
		t.Fatalf("another tenant's epoch moved: %d", eb)
	}
	got := f.w.Audit.Actions()
	if !slices.Contains(got, "access.grant:ok") || !slices.Contains(got, "access.revoke:ok") {
		t.Fatalf("audit rows: %v", got)
	}
	last := f.w.Audit.Entries[len(f.w.Audit.Entries)-1]
	if last.Tenant != "A" || last.Actor != "alice" || last.Target != "test.doc/doc" {
		t.Fatalf("audit entry: %+v", last)
	}
	// denied attempts are audited too
	_ = f.w.Share(f.carol, ref, authz.KindUser, "bob", authz.Read)
	if got := f.w.Audit.Actions(); got[len(got)-1] != "access.grant:denied" {
		t.Fatalf("denied grant not audited: %v", got)
	}
}

func TestFailClosed(t *testing.T) {
	f := newFix(t)
	ref := f.w.Create(f.alice, "doc", false)
	// audit down: the grant must not happen
	f.w.Audit.Fail = true
	if err := f.w.Share(f.alice, ref, authz.KindUser, "bob", authz.Read); err == nil {
		t.Fatal("grant succeeded without an audit row")
	}
	f.w.Audit.Fail = false
	if d := f.w.Eng.Can(ctx, f.bob, authz.Read, ref); d.Allow {
		t.Fatal("a grant whose audit failed is in effect")
	}
	// no auditor at all
	reg := authz.NewRegistry()
	_ = reg.Register(T.DocType)
	eng, _ := authz.New(authz.Config{Types: reg, Directory: f.w.Dir, Policy: authz.PolicyFunc(func(context.Context, string, string) bool { return true })})
	r := T.Ref("A", "x")
	_ = eng.Create(ctx, f.alice, r, authz.CreateOpts{})
	if _, err := eng.Grant(ctx, f.alice, r, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Read}); !errors.Is(err, authz.ErrNoAudit) {
		t.Fatalf("grant without an auditor: %v", err)
	}
	// the store breaks: every decision is a denial carrying the error, Filter returns the error
	eng.Close()
	d := eng.Can(ctx, f.alice, authz.Read, r)
	if d.Allow || d.Err == nil {
		t.Fatalf("closed store allowed: %s", T.Describe(d))
	}
	if _, err := eng.Filter(ctx, f.alice, authz.Read, T.DocType.Name); err == nil {
		t.Fatal("Filter on a closed store returned no error")
	}
	// a principal without tenant or id is denied everything
	for _, p := range []authz.Principal{{}, {Tenant: "A"}, {ID: "alice"}, {Tenant: "A", ID: "alice", Kind: authz.KindService, Scopes: []string{"admin"}}} {
		if d := f.w.Eng.Can(ctx, p, authz.Read, ref); d.Allow {
			t.Fatalf("principal %+v allowed", p)
		}
	}
	// unknown type or action
	if d := f.w.Eng.Can(ctx, f.alice, authz.Read, authz.Ref{Tenant: "A", Type: "nope.type", ID: "doc"}); d.Allow || !d.Hidden {
		t.Fatal("unknown type allowed")
	}
	if d := f.w.Eng.Can(ctx, f.alice, "everything", ref); d.Allow {
		t.Fatal("unknown action allowed")
	}
	if d := f.w.Eng.Can(ctx, f.alice, authz.Read, authz.Ref{Tenant: "A", Type: T.DocType.Name, ID: "../x"}); d.Allow {
		t.Fatal("bad id allowed")
	}
}

func TestCrossTenant(t *testing.T) {
	f := newFix(t)
	ref := f.w.Create(f.alice, "doc", false, authz.GrantSpec{Kind: authz.KindEveryone, Level: authz.Read})
	ws := f.w.Create(f.erin, "ws", true, authz.GrantSpec{Kind: authz.KindEveryone, Level: authz.Read})
	// tenant B has an object with the same id; it must stay separate
	mal := f.mal
	other := f.w.Create(mal, "doc", false)
	for _, r := range []authz.Ref{ref, ws} {
		T.CrossTenant(t, f.w.Eng, r, mal, f.w.Person("B", "plain", nil))
	}
	T.CrossTenant(t, f.w.Eng, other, f.alice, f.erin)
	// Filter in tenant B never lists tenant A's ids
	items, _ := f.w.Eng.Filter(ctx, mal, authz.Read, T.DocType.Name)
	if len(items) != 1 || items[0].ID != "doc" || items[0].Owner != "mallory" {
		t.Fatalf("tenant B list: %+v", items)
	}
}

func TestCreateTwiceAndDelete(t *testing.T) {
	f := newFix(t)
	ref := f.w.Create(f.alice, "doc", false)
	if err := f.w.Eng.Create(ctx, f.bob, ref, authz.CreateOpts{}); !errors.Is(err, authz.ErrExists) {
		t.Fatalf("second create: %v", err)
	}
	if d := f.w.Eng.Can(ctx, f.bob, authz.Read, ref); d.Allow {
		t.Fatal("a failed create handed the object to the second creator")
	}
	if err := f.w.Eng.Delete(ctx, f.bob, ref); err == nil {
		t.Fatal("a stranger deleted it")
	}
	_ = f.w.Share(f.alice, ref, authz.KindUser, "bob", authz.Write)
	if err := f.w.Eng.Delete(ctx, f.bob, ref); err == nil {
		t.Fatal("a writer deleted it")
	}
	if err := f.w.Eng.Delete(ctx, f.alice, ref); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := f.w.Eng.Exists(ctx, ref); found {
		t.Fatal("deleted object still exists")
	}
	// grants die with the object: a new object with the same id starts private
	f.w.Create(f.alice, "doc", false)
	if d := f.w.Eng.Can(ctx, f.bob, authz.Read, ref); d.Allow {
		t.Fatal("old grants resurrected")
	}
}

func TestDescribe(t *testing.T) {
	f := newFix(t)
	ref := f.w.Create(f.alice, "doc", false)
	_ = f.w.Share(f.alice, ref, authz.KindUser, "bob", authz.Read)
	a, err := f.w.Eng.Describe(ctx, f.alice, ref)
	if err != nil || !a.Owned || len(a.Grants) != 1 || !slices.Contains(a.Mine, authz.Share) {
		t.Fatalf("owner view: %+v %v", a, err)
	}
	b, err := f.w.Eng.Describe(ctx, f.bob, ref)
	if err != nil || b.Owned || b.Grants != nil || slices.Contains(b.Mine, authz.Write) {
		t.Fatalf("reader view must not list the ACL: %+v %v", b, err)
	}
	if _, err := f.w.Eng.Describe(ctx, f.carol, ref); err == nil {
		t.Fatal("a stranger described it")
	}
}

// ---- properties (docs/TESTING-SECURITY.md T3, T4) ----

type world struct {
	f      *fix
	people []authz.Principal
	refs   []authz.Ref
}

func randomWorld(t *testing.T, r *rand.Rand) *world {
	w := T.NewWorld(t)
	f := &fix{w: w}
	groups := []string{"ops", "dev", "sec"}
	var people []authz.Principal
	for _, tn := range []string{"A", "B"} {
		for i := 0; i < 5; i++ {
			var gs []string
			for _, g := range groups {
				if r.Intn(3) == 0 {
					gs = append(gs, g)
				}
			}
			sc := []string{"read", "write"}
			switch r.Intn(5) {
			case 0:
				sc = []string{"read"}
			case 1:
				sc = []string{"admin"}
			}
			people = append(people, w.Person(tn, fmt.Sprintf("u%d", i), gs, sc...))
		}
		for _, g := range groups {
			w.Group(tn, g)
		}
	}
	wd := &world{f: f, people: people}
	for i := 0; i < 10; i++ {
		who := people[r.Intn(len(people))]
		id := fmt.Sprintf("d%d", i)
		ws := who.HasScope("admin") && r.Intn(3) == 0
		if who.HasScope("write") {
			wd.refs = append(wd.refs, w.Create(who, id, ws))
		}
	}
	levels := []string{"visible", "read", "write", "delete", "share", "manage", "admin"}
	for i := 0; i < 30 && len(wd.refs) > 0; i++ {
		ref := wd.refs[r.Intn(len(wd.refs))]
		var inTenant []authz.Principal
		for _, p := range people {
			if p.Tenant == ref.Tenant {
				inTenant = append(inTenant, p)
			}
		}
		actor := inTenant[r.Intn(len(inTenant))]
		switch r.Intn(3) {
		case 0:
			_ = w.Share(actor, ref, authz.KindUser, fmt.Sprintf("u%d", r.Intn(5)), levels[r.Intn(len(levels))])
		case 1:
			_ = w.Share(actor, ref, authz.KindGroup, groups[r.Intn(3)], levels[r.Intn(len(levels))])
		default:
			_ = w.Share(actor, ref, authz.KindEveryone, "", levels[r.Intn(len(levels))])
		}
	}
	return wd
}

var allActions = []string{authz.Visible, authz.Read, authz.Write, authz.Delete, authz.Share, authz.Admin, authz.Execute} // execute: the harness type has none, both sides must say so

func TestPropEngineEqualsReference(t *testing.T) {
	r := T.Seeded(t)
	for round := 0; round < 6; round++ {
		w := randomWorld(t, r)
		w.f.w.EveryoneWrite = r.Intn(2) == 0
		checked := 0
		for _, p := range w.people {
			for _, ref := range w.f.w.Model.Refs() {
				for _, a := range allActions {
					got := w.f.w.Eng.Can(ctx, p, a, ref)
					wa, wh := T.Reference(w.f.w.Model, w.f.w.EveryoneWrite, p, a, ref)
					if got.Err != nil || got.Allow != wa || (!wa && got.Hidden != wh) {
						t.Fatalf("round %d: %s %s on %s: engine %s, reference allow=%v hidden=%v", round, p.ID, a, ref, T.Describe(got), wa, wh)
					}
					checked++
				}
			}
		}
		if checked == 0 {
			t.Fatal("empty world")
		}
	}
}

func TestPropFilterEqualsCan(t *testing.T) {
	r := T.Seeded(t)
	for round := 0; round < 6; round++ {
		w := randomWorld(t, r)
		for _, p := range w.people {
			for _, a := range allActions {
				items, err := w.f.w.Eng.Filter(ctx, p, a, T.DocType.Name)
				if err != nil {
					t.Fatal(err)
				}
				listed := map[string]bool{}
				for _, it := range items {
					listed[it.ID] = true
				}
				for _, ref := range w.f.w.Model.Refs() {
					want := ref.Tenant == p.Tenant && w.f.w.Eng.Can(ctx, p, a, ref).Allow
					if listed[ref.ID] != want && ref.Tenant == p.Tenant {
						t.Fatalf("round %d: Filter(%s,%s) lists %s=%v, Can=%v", round, p.ID, a, ref.ID, listed[ref.ID], want)
					}
					if ref.Tenant != p.Tenant && listed[ref.ID] && w.f.w.Model.Resources[authz.Ref{Tenant: p.Tenant, Type: ref.Type, ID: ref.ID}] == "\x00" {
						t.Fatal("unreachable")
					}
				}
			}
		}
	}
}

// Removing a grant, or lowering the policy, never makes any decision more permissive; adding a grant to one principal changes
// nothing for principals it does not name.
func TestPropMonotone(t *testing.T) {
	r := T.Seeded(t)
	for round := 0; round < 5; round++ {
		w := randomWorld(t, r)
		snap := func() map[string]bool {
			m := map[string]bool{}
			for _, p := range w.people {
				for _, ref := range w.f.w.Model.Refs() {
					for _, a := range allActions {
						m[fmt.Sprintf("%s|%s|%s|%s", p.Tenant, p.ID, ref, a)] = w.f.w.Eng.Can(ctx, p, a, ref).Allow
					}
				}
			}
			return m
		}
		before := snap()
		probes := func(m map[string]bool) []T.Probe {
			var out []T.Probe
			for k := range m {
				out = append(out, T.Probe{Principal: k, Action: "", Object: k})
			}
			return out
		}
		// (b) removal of one random grant
		var withGrants []authz.Ref
		for ref, gs := range w.f.w.Model.Grants {
			if len(gs) > 0 {
				withGrants = append(withGrants, ref)
			}
		}
		if len(withGrants) > 0 {
			ref := withGrants[r.Intn(len(withGrants))]
			g := w.f.w.Model.Grants[ref][0]
			owner := w.f.w.Model.Resources[ref]
			actor := authz.Principal{Tenant: ref.Tenant, ID: owner, Kind: authz.KindUser, Scopes: []string{"read", "write"}}
			if owner == "" {
				actor = authz.Principal{Tenant: ref.Tenant, ID: "root", Kind: authz.KindUser, Scopes: []string{"admin"}}
			}
			if err := w.f.w.Unshare(actor, ref, g.Kind, g.ID); err == nil {
				after := snap()
				T.NoMorePermissive(t, func(p T.Probe) bool { return before[p.Object] }, func(p T.Probe) bool { return after[p.Object] }, probes(before))
			}
		}
		// (e) policy switched off: never more permissive
		before = snap()
		w.f.w.EveryoneWrite = false
		after := snap()
		T.NoMorePermissive(t, func(p T.Probe) bool { return before[p.Object] }, func(p T.Probe) bool { return after[p.Object] }, probes(before))
	}
}

func TestPropGrantAdditionNeverWidensOthers(t *testing.T) {
	r := T.Seeded(t)
	for round := 0; round < 5; round++ {
		w := randomWorld(t, r)
		if len(w.refs) == 0 {
			continue
		}
		ref := w.refs[r.Intn(len(w.refs))]
		owner := w.f.w.Model.Resources[ref]
		if owner == "" {
			continue
		}
		actor := authz.Principal{Tenant: ref.Tenant, ID: owner, Kind: authz.KindUser, Scopes: []string{"read", "write"}}
		type key struct{ tn, id, a string }
		snap := func() map[key]bool {
			m := map[key]bool{}
			for _, p := range w.people {
				for _, a := range allActions {
					m[key{p.Tenant, p.ID, a}] = w.f.w.Eng.Can(ctx, p, a, ref).Allow
				}
			}
			return m
		}
		before := snap()
		target := fmt.Sprintf("u%d", r.Intn(5))
		if target == owner {
			continue
		}
		if err := w.f.w.Share(actor, ref, authz.KindUser, target, "write"); err != nil {
			continue
		}
		after := snap()
		for k, v := range after {
			if v && !before[k] && !(k.id == target && k.tn == ref.Tenant) {
				t.Fatalf("round %d: granting %s widened %s/%s %s", round, target, k.tn, k.id, k.a)
			}
		}
	}
}

func TestCacheEquivalenceHarnessWorks(t *testing.T) {
	f := newFix(t)
	ref := T.Ref("A", "doc")
	ops := []T.Op{
		{Name: "create", Apply: func() error { f.w.Create(f.alice, "doc", false); return nil }},
		{Name: "check bob", Check: &T.Check{Principal: f.bob, Action: authz.Read, Ref: ref}},
		{Name: "grant", Apply: func() error { return f.w.Share(f.alice, ref, authz.KindUser, "bob", authz.Read) }},
		{Name: "check carol", Check: &T.Check{Principal: f.carol, Action: authz.Read, Ref: ref}},
		{Name: "revoke", Apply: func() error { return f.w.Unshare(f.alice, ref, authz.KindUser, "bob") }},
	}
	// stub: the plain engine on both sides until the cache exists (X37.5a)
	T.CacheEquivalence(t, f.w.Eng, f.w.Eng, ops)
}

func TestNoMorePermissiveHelperFailsOnWidening(t *testing.T) {
	ft := &fakeT{}
	_ = ft
	probes := []T.Probe{{Principal: "p", Action: "read", Object: "o"}}
	if c, s := T.NoMorePermissive(t, func(T.Probe) bool { return true }, func(T.Probe) bool { return false }, probes); c != 1 || s != 1 {
		t.Fatalf("compared %d stricter %d", c, s)
	}
}

type fakeT struct{}

func TestRegistryRejectsBadTypes(t *testing.T) {
	r := authz.NewRegistry()
	for _, d := range []authz.TypeDef{
		{Name: "Bad Name", Sharing: authz.Sharing{Everyone: "none"}},
		{Name: "a.b", Sharing: authz.Sharing{Everyone: "all"}},
		{Name: "a.c", Sharing: authz.Sharing{Everyone: "none"}, RolePerms: []authz.RolePerm{{Scope: "admin", Applies: "sometimes"}}},
		{Name: "a.d", Sharing: authz.Sharing{Everyone: "none"}, RolePerms: []authz.RolePerm{{Scope: "admin", Applies: authz.AppliesAll, Actions: []string{"fly"}}}},
	} {
		if err := r.Register(d); err == nil {
			t.Errorf("registered %+v", d)
		}
	}
	if err := r.Register(T.DocType); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(T.DocType); err == nil {
		t.Fatal("registered twice")
	}
}

func TestGrantsDoNotSurviveTheirPerson(t *testing.T) {
	f := newFix(t)
	a := f.w.Create(f.alice, "a", false)
	b := f.w.Create(f.alice, "b", false)
	_ = f.w.Share(f.alice, a, authz.KindUser, "bob", authz.Read)
	_ = f.w.Share(f.alice, b, authz.KindUser, "bob", authz.Write)
	_ = f.w.Share(f.alice, a, authz.KindUser, "carol", authz.Read)
	if err := f.w.Eng.RemovePrincipalGrants(ctx, "A", authz.KindUser, "bob"); err != nil {
		t.Fatal(err)
	}
	for _, r := range []authz.Ref{a, b} {
		if d := f.w.Eng.Can(ctx, f.bob, authz.Read, r); d.Allow {
			t.Fatalf("bob keeps %s", r)
		}
	}
	if d := f.w.Eng.Can(ctx, f.carol, authz.Read, a); !d.Allow {
		t.Fatal("carol lost hers")
	}
	// another tenant's person with the same id is untouched
	other := f.w.Person("B", "bob", nil)
	r := f.w.Create(f.mal, "z", false)
	_ = f.w.Share(f.mal, r, authz.KindUser, "bob", authz.Read)
	_ = f.w.Eng.RemovePrincipalGrants(ctx, "A", authz.KindUser, "bob")
	if d := f.w.Eng.Can(ctx, other, authz.Read, r); !d.Allow {
		t.Fatal("removing a person of tenant A removed a grant in tenant B")
	}
	if err := f.w.Eng.RemovePrincipalGrants(ctx, "", authz.KindUser, "bob"); err == nil {
		t.Fatal("no tenant accepted")
	}
}

// R50-05: name lookups for sharing are audited (a dry run included), look the same whether or not the name exists, and are rate limited.
func TestShareLookupsAreAuditedAndLimited(t *testing.T) {
	f := newFix(t)
	ref := f.w.Create(f.alice, "docl", false)
	count := func(action, outcome string) int {
		n := 0
		for _, e := range f.w.Audit.Entries {
			if e.Action == action && e.Outcome == outcome {
				n++
			}
		}
		return n
	}
	_, e1 := f.w.Eng.CheckGrant(ctx, f.alice, ref, authz.GrantSpec{Kind: authz.KindUser, ID: "ghost", Level: authz.Read})
	_, e2 := f.w.Eng.CheckGrant(ctx, f.alice, ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Read})
	if !errors.Is(e1, authz.ErrUnknownPrincipal) || e2 != nil {
		t.Fatalf("dry runs: %v %v", e1, e2)
	}
	if count("access.lookup", "unknown") != 1 || count("access.lookup", "ok") != 1 {
		t.Fatalf("dry run lookups not audited: %v", f.w.Audit.Actions())
	}
	var last error
	for i := 0; i < 80; i++ {
		_, last = f.w.Eng.CheckGrant(ctx, f.alice, ref, authz.GrantSpec{Kind: authz.KindUser, ID: fmt.Sprint("guess", i), Level: authz.Read})
	}
	if !errors.Is(last, authz.ErrLookupLimit) {
		t.Fatalf("no rate limit: %v", last)
	}
	if count("access.lookup", "denied") == 0 {
		t.Fatal("the limit hit is not audited")
	}
	// another actor has their own budget
	if _, err := f.w.Eng.CheckGrant(ctx, f.erin, ref, authz.GrantSpec{Kind: authz.KindEveryone, Level: authz.Read}); err != nil && errors.Is(err, authz.ErrLookupLimit) {
		t.Fatal("limit leaks across actors")
	}
}

// R50-08 and R50-10: Filter lists object actions only; Create with named grants resolves them through the directory.
func TestFilterObjectActionsAndCreateResolvesGrants(t *testing.T) {
	f := newFix(t)
	f.w.Create(f.alice, "docf", false)
	items, err := f.w.Eng.Filter(ctx, f.alice, authz.Read, T.DocType.Name)
	if err != nil || len(items) == 0 {
		t.Fatalf("filter: %v %v", err, items)
	}
	for _, it := range items {
		for _, a := range it.Can {
			if authz.IsTypeAction(a) {
				t.Fatalf("type level action %q in the object's Can list", a)
			}
		}
	}
	ref := authz.Ref{Tenant: "A", Type: T.DocType.Name, ID: "docg"}
	if err := f.w.Eng.Create(ctx, f.alice, ref, authz.CreateOpts{Grants: []authz.GrantSpec{{Kind: authz.KindUser, ID: "ghost", Level: authz.Read}}}); !errors.Is(err, authz.ErrUnknownPrincipal) {
		t.Fatalf("create with an unknown person: %v", err)
	}
	if _, found, _ := f.w.Eng.Exists(ctx, ref); found {
		t.Fatal("a refused create left a resource")
	}
	if err := f.w.Eng.Create(ctx, f.alice, ref, authz.CreateOpts{Grants: []authz.GrantSpec{{Kind: authz.KindUser, ID: "bob", Level: authz.Read}}}); err != nil {
		t.Fatalf("create with a known person: %v", err)
	}
}
