package authz_test

import (
	"errors"
	"slices"
	"testing"

	"nebula.dev/nebula/core/server/authz"
	T "nebula.dev/nebula/core/server/authz/authztest"
)

// X25.p27a (R129-02): the use of a service identity is lent by its owner alone. A person who was lent it (an administrator, who holds `share`) cannot hand it
// on, directly or through a group, and cannot take back what the owner lent to others.
func TestUseIsLentByTheOwnerAlone(t *testing.T) {
	x := newSI(t)
	ada := authz.Principal{}
	ada = x.w.Person("A", "ada", nil, "admin")
	ada.Session = true
	if _, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "ada", Level: authz.Use}); err != nil {
		t.Fatalf("the owner lends use: %v", err)
	}
	if _, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Use}); err != nil {
		t.Fatal(err)
	}
	if d := x.w.Eng.Can(ctx, ada, authz.Use, x.ref); !d.Allow {
		t.Fatalf("ada holds the use she was lent: %s", T.Describe(d))
	}
	// what Ada holds: share (the administrator role) and use. She still cannot lend it on.
	acc, err := x.w.Eng.Describe(ctx, ada, x.ref)
	if err != nil || !slices.Contains(acc.Mine, authz.Share) || !slices.Contains(acc.Mine, authz.Use) || !slices.Equal(acc.OwnerOnly, []string{authz.Use}) {
		t.Fatalf("describe for ada: %+v %v", acc, err)
	}
	if own, _ := x.w.Eng.Describe(ctx, x.alice, x.ref); len(own.OwnerOnly) != 0 {
		t.Errorf("the owner has nothing owner-only to be told: %v", own.OwnerOnly)
	}
	for _, kind := range []authz.Kind{authz.KindUser, authz.KindGroup} {
		id := "carol"
		if kind == authz.KindGroup {
			x.w.Group("A", "ops")
			id = "ops"
		}
		_, err := x.w.Eng.Grant(ctx, ada, x.ref, authz.GrantSpec{Kind: kind, ID: id, Level: authz.Use})
		if !errors.Is(err, authz.ErrOwnerOnly) {
			t.Errorf("ada lends use on to a %s: %v", kind, err)
		}
		if _, err := x.w.Eng.CheckGrant(ctx, ada, x.ref, authz.GrantSpec{Kind: kind, ID: id, Level: authz.Use}); !errors.Is(err, authz.ErrOwnerOnly) {
			t.Errorf("the dry run says something else for a %s: %v", kind, err)
		}
	}
	if d := x.w.Eng.Can(ctx, x.carol, authz.Use, x.ref); d.Allow {
		t.Fatal("carol got use from ada")
	}
	// she cannot take back what the owner lent to Bob either; the owner can
	if err := x.w.Eng.Revoke(ctx, ada, x.ref, authz.KindUser, "bob"); !errors.Is(err, authz.ErrOwnerOnly) {
		t.Errorf("ada revokes bob's use: %v", err)
	}
	if d := x.w.Eng.Can(ctx, x.bob, authz.Use, x.ref); !d.Allow {
		t.Error("bob lost use to ada's revoke")
	}
	if err := x.w.Eng.Revoke(ctx, x.alice, x.ref, authz.KindUser, "bob"); err != nil {
		t.Errorf("the owner takes use back: %v", err)
	}
	// the error code a page maps
	if ae := authz.APIError(authz.ErrOwnerOnly); ae == nil || ae.Error() == "" {
		t.Error("no API error")
	}
	// an administrator who holds no use keeps getting the plain error (the order of the checks is unchanged)
	if _, err := x.w.Eng.Grant(ctx, x.erin, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "carol", Level: authz.Use}); !errors.Is(err, authz.ErrAboveOwnLevel) {
		t.Errorf("erin has no use to give: %v", err)
	}
	// the other levels are not owner-only: a manager may still share read access
	if _, err := x.w.Eng.Grant(ctx, x.erin, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "carol", Level: authz.Read}); err != nil {
		t.Errorf("sharing read is not restricted: %v", err)
	}
}

// Adding someone to a group is lending what the group holds: only the owner of every identity whose use the group holds may do it (the check of auth.AddMember).
func TestGroupMemberCheckFollowsTheOwner(t *testing.T) {
	x := newSI(t)
	x.w.Group("A", "ops")
	x.w.Group("A", "plain")
	if lent, err := x.w.Eng.CheckGroupMember(ctx, "A", "erin", "ops"); err != nil || len(lent) != 0 {
		t.Fatalf("a group that holds nothing: %v %v", lent, err)
	}
	if _, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindGroup, ID: "ops", Level: authz.Use}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindGroup, ID: "plain", Level: authz.Read}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.w.Eng.CheckGroupMember(ctx, "A", "erin", "ops"); !errors.Is(err, authz.ErrOwnerOnly) {
		t.Errorf("an administrator adds herself to a group that holds use: %v", err)
	}
	if lent, err := x.w.Eng.CheckGroupMember(ctx, "A", "alice", "ops"); err != nil || len(lent) != 1 || lent[0] != x.ref {
		t.Errorf("the owner adds someone: %v %v", lent, err)
	}
	if lent, err := x.w.Eng.CheckGroupMember(ctx, "A", "erin", "plain"); err != nil || len(lent) != 0 {
		t.Errorf("a group that holds only read is anyone's to fill: %v %v", lent, err)
	}
	// another tenant's group of the same name is not this one
	if lent, err := x.w.Eng.CheckGroupMember(ctx, "B", "mallory", "ops"); err != nil || len(lent) != 0 {
		t.Errorf("tenant B: %v %v", lent, err)
	}
}
