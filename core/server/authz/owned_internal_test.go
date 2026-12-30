package authz

import (
	"context"
	"testing"
)

// R143-02: what a removed person owned. A private object is erased when the caller says so, a shared one is handed to the successor, an owner-only
// one (a service identity) is never handed over, a person's own tenant only, and the audit row carries counts and ids.
func TestReleaseOwnedHandsOverOrErases(t *testing.T) {
	reg := NewRegistry()
	for _, d := range CoreTypes() {
		if d.Name == ServiceIdentityType {
			if err := reg.Register(d); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := reg.Register(TypeDef{Name: "x.doc", Title: "Doc", Sharing: Sharing{Everyone: "read", Users: true, Groups: true}}); err != nil {
		t.Fatal(err)
	}
	e, err := New(Config{Dir: t.TempDir(), Types: reg, Audit: noAudit{}, Directory: noDir{}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx := context.Background()
	adopt := func(tn, typ, id, owner string, grants ...GrantSpec) Ref {
		ref := Ref{Tenant: tn, Type: typ, ID: id}
		if ok, _, err := e.Adopt(ctx, ref, AdoptOpts{Owner: owner, Grants: grants, Source: "test"}); err != nil || !ok {
			t.Fatalf("adopt %s: %v %v", id, ok, err)
		}
		return ref
	}
	private := adopt("A", "x.doc", "private1", "pat")
	shared := adopt("A", "x.doc", "shared1", "pat", GrantSpec{Kind: KindGroup, ID: "viewer", Level: Read})
	selfOnly := adopt("A", "x.doc", "self1", "pat", GrantSpec{Kind: KindUser, ID: "pat", Level: Write})
	ident := adopt("A", ServiceIdentityType, "si_1", "pat")
	theirs := adopt("A", "x.doc", "quinns", "quinn")
	elsewhere := adopt("B", "x.doc", "pat-in-b", "pat")

	owned, err := e.OwnedBy(ctx, "A", "pat")
	if err != nil || len(owned) != 4 {
		t.Fatalf("owned %v %v", owned, err)
	}
	for _, o := range owned {
		wantShared := o.Ref == shared
		if o.Shared != wantShared {
			t.Errorf("%s shared=%v, want %v", o.Ref, o.Shared, wantShared)
		}
		if o.OwnerOnly != (o.Ref == ident) {
			t.Errorf("%s ownerOnly=%v", o.Ref, o.OwnerOnly)
		}
	}
	if _, _, err := e.ReleaseOwned(ctx, "A", "pat", "", nil); err == nil {
		t.Error("a release without a successor")
	}
	if _, _, err := e.ReleaseOwned(ctx, "A", "pat", "pat", nil); err == nil {
		t.Error("the person as their own successor")
	}
	erased, handed, err := e.ReleaseOwned(ctx, "A", "pat", "root", func(o Owned) bool { return o.Ref == private || o.Ref == selfOnly })
	if err != nil || erased != 3 || handed != 1 {
		t.Fatalf("erased %d handed %d: %v", erased, handed, err)
	}
	ownerOf := func(r Ref) (string, bool) { o, ok, _ := e.Exists(ctx, r); return o, ok }
	for _, r := range []Ref{private, selfOnly, ident} {
		if _, ok := ownerOf(r); ok {
			t.Errorf("%s was not erased (a service identity is never handed over)", r)
		}
	}
	if o, ok := ownerOf(shared); !ok || o != "root" {
		t.Errorf("the shared object belongs to %q (%v), want the successor", o, ok)
	}
	if o, _ := ownerOf(theirs); o != "quinn" {
		t.Errorf("another person's object changed owner: %q", o)
	}
	if o, _ := ownerOf(elsewhere); o != "pat" {
		t.Errorf("another tenant's object changed owner: %q", o)
	}
}
