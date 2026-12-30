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
