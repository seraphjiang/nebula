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
			x.w.Group("A", "local:ops")
			id = "local:ops"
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
	x.w.Group("A", "local:ops")
	x.w.Group("A", "local:plain")
	if lent, err := x.w.Eng.CheckGroupMember(ctx, "A", "erin", "local:ops"); err != nil || len(lent) != 0 {
		t.Fatalf("a group that holds nothing: %v %v", lent, err)
	}
	if _, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindGroup, ID: "local:ops", Level: authz.Use}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindGroup, ID: "local:plain", Level: authz.Read}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.w.Eng.CheckGroupMember(ctx, "A", "erin", "local:ops"); !errors.Is(err, authz.ErrOwnerOnly) {
		t.Errorf("an administrator adds herself to a group that holds use: %v", err)
	}
	if lent, err := x.w.Eng.CheckGroupMember(ctx, "A", "alice", "local:ops"); err != nil || len(lent) != 1 || lent[0] != x.ref {
		t.Errorf("the owner adds someone: %v %v", lent, err)
	}
	if lent, err := x.w.Eng.CheckGroupMember(ctx, "A", "erin", "local:plain"); err != nil || len(lent) != 0 {
		t.Errorf("a group that holds only read is anyone's to fill: %v %v", lent, err)
	}
	// another tenant's group of the same name is not this one
	if lent, err := x.w.Eng.CheckGroupMember(ctx, "B", "mallory", "local:ops"); err != nil || len(lent) != 0 {
		t.Errorf("tenant B: %v %v", lent, err)
	}
}

// R131-01: the use of an identity is not lent to a bare role name (an administrator could give herself the role); a group of Nebula or of the provider is fine.
func TestUseIsNotLentToARoleName(t *testing.T) {
	x := newSI(t)
	x.w.Group("A", "ops") // resolves as a bare name, as a role does
	x.w.Group("A", "local:team")
	for _, dry := range []bool{false, true} {
		var err error
		g := authz.GrantSpec{Kind: authz.KindGroup, ID: "ops", Level: authz.Use}
		if dry {
			_, err = x.w.Eng.CheckGrant(ctx, x.alice, x.ref, g)
		} else {
			_, err = x.w.Eng.Grant(ctx, x.alice, x.ref, g)
		}
		if !errors.Is(err, authz.ErrOwnerOnlyRole) {
			t.Errorf("owner lends use to a role name (dry %v): %v", dry, err)
		}
	}
	if _, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindGroup, ID: "ops", Level: authz.Read}); err != nil {
		t.Errorf("read to a role name stays possible: %v", err)
	}
	if _, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindGroup, ID: "local:team", Level: authz.Use}); err != nil {
		t.Errorf("use to a local group: %v", err)
	}
}

// R131-02: replacing a grant takes back what it held, so only the owner may replace one that holds an owner-only level.
func TestReplacingALentUseIsTheOwnersAlone(t *testing.T) {
	x := newSI(t)
	ada := x.w.Person("A", "ada", nil, "admin")
	ada.Session = true
	if _, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Use}); err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{false, true} {
		g := authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Read}
		var err error
		if dry {
			_, err = x.w.Eng.CheckGrant(ctx, ada, x.ref, g)
		} else {
			_, err = x.w.Eng.Grant(ctx, ada, x.ref, g)
		}
		if !errors.Is(err, authz.ErrOwnerOnly) {
			t.Errorf("ada replaces bob's use (dry %v): %v", dry, err)
		}
	}
	if d := x.w.Eng.Can(ctx, x.bob, authz.Use, x.ref); !d.Allow {
		t.Error("bob lost use")
	}
	if _, err := x.w.Eng.Grant(ctx, x.alice, x.ref, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: authz.Read}); err != nil {
		t.Errorf("the owner may replace it: %v", err)
	}
}
