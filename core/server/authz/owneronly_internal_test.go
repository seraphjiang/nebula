package authz

import (
	"context"
	"testing"

	"nebula.dev/nebula/core/server/audit"
)

type noDir struct{}

func (noDir) ResolvePrincipal(_ context.Context, _ string, k Kind, name string) (string, bool, error) {
	return name, true, nil
}

type noAudit struct{}

func (noAudit) Record(context.Context, audit.Entry) error { return nil }

// X25.p27a: a grant of an owner-only action that was not made by the owner (or the system) carries nothing, whatever wrote the row: before this rule an
// administrator who was lent `use` could pass it on, and those rows must not keep working. Can and Filter agree.
func TestOwnerOnlyGrantsByAnyoneElseAreInert(t *testing.T) {
	reg := NewRegistry()
	for _, d := range CoreTypes() {
		if d.Name == ServiceIdentityType {
			if err := reg.Register(d); err != nil {
				t.Fatal(err)
			}
		}
	}
	e, err := New(Config{Dir: t.TempDir(), Types: reg, Audit: noAudit{}, Directory: noDir{}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx := context.Background()
	owner := Principal{Tenant: "A", ID: "alice", Kind: KindUser, Scopes: []string{"admin"}, Session: true}
	ref := Ref{Tenant: "A", Type: ServiceIdentityType, ID: "si_1"}
	if err := e.Create(ctx, owner, ref, CreateOpts{}); err != nil {
		t.Fatal(err)
	}
	put := func(by, who string) {
		tx, _ := e.st.db.BeginTx(ctx, nil)
		if err := putGrantTx(ctx, tx, ref, GrantSpec{Kind: KindUser, ID: who, Level: Use}, by); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	person := func(id string) Principal {
		return Principal{Tenant: "A", ID: id, Kind: KindUser, Scopes: []string{"read", "write", "admin"}, Session: true}
	}
	put("alice", "bob")       // by the owner: counts
	put("ada", "carol")       // by someone else (a legacy re-lend): inert
	put("", "dan")            // no recorded granter: inert
	put("system:seed", "fay") // adoption by the system: counts
	for who, want := range map[string]bool{"bob": true, "carol": false, "dan": false, "fay": true} {
		if got := e.Can(ctx, person(who), Use, ref).Allow; got != want {
			t.Errorf("%s holds use = %v, want %v", who, got, want)
		}
		items, err := e.Filter(ctx, person(who), Use, ServiceIdentityType)
		if err != nil || (len(items) == 1) != want {
			t.Errorf("filter for %s: %v %v", who, items, err)
		}
	}
	// the row still gives visibility: the person can see the object exists
	if !e.Can(ctx, person("carol"), Visible, ref).Allow {
		t.Error("the inert grant still carries the rest of its level")
	}
}

// R131-01: a legacy row that lends `use` to a bare role name (made by the owner) carries no `use` for the people who hold the role, while the same level to a
// local group or an idp group still counts. The row is not removed. R131-03: a line is logged once for the ignored row.
func TestOwnerOnlyGrantToARoleNameIsInert(t *testing.T) {
	reg := NewRegistry()
	for _, d := range CoreTypes() {
		if d.Name == ServiceIdentityType {
			_ = reg.Register(d)
		}
	}
	e, err := New(Config{Dir: t.TempDir(), Types: reg, Audit: noAudit{}, Directory: noDir{}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx := context.Background()
	owner := Principal{Tenant: "A", ID: "alice", Kind: KindUser, Scopes: []string{"admin"}, Session: true}
	ref := Ref{Tenant: "A", Type: ServiceIdentityType, ID: "si_1"}
	if err := e.Create(ctx, owner, ref, CreateOpts{}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"ops", "local:team", "idp:sre"} {
		tx, _ := e.st.db.BeginTx(ctx, nil)
		if err := putGrantTx(ctx, tx, ref, GrantSpec{Kind: KindGroup, ID: id, Level: Use}, "alice"); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	in := func(g string) Principal {
		return Principal{Tenant: "A", ID: "ada", Kind: KindUser, Groups: []string{g}, Scopes: []string{"read", "write", "admin"}, Session: true}
	}
	for g, want := range map[string]bool{"ops": false, "local:team": true, "idp:sre": true} {
		if got := e.Can(ctx, in(g), Use, ref).Allow; got != want {
			t.Errorf("a member of %s holds use = %v, want %v", g, got, want)
		}
	}
	if !e.Can(ctx, in("ops"), Visible, ref).Allow {
		t.Error("the row still carries the rest of its level")
	}
	n := 0
	e.ignored.Range(func(k, _ any) bool { n++; return true })
	if n != 1 {
		t.Errorf("one ignored row is noted once, got %d", n)
	}
}
