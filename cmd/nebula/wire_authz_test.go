package main

import (
	"context"
	"testing"

	"nebula.dev/nebula/core/server/auth"
	"nebula.dev/nebula/core/server/authz"
)

// The identity directory the access engine uses to check that a person or group named in a grant exists (X36.5a).
func TestIdentityDirectoryResolvesOnlyRealActivePeopleOfTheTenant(t *testing.T) {
	db, err := auth.OpenDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := auth.New(auth.Config{DB: db, DefaultTenant: "acme", InsecureCookies: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	alice, err := s.CreateUser(ctx, "acme", "alice", "correct horse battery staple", []string{"editor"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser(ctx, "acme", "dis", "correct horse battery staple", []string{"viewer"}); err != nil {
		t.Fatal(err)
	}
	dis, ok, _ := identityDirectory{s}.ResolvePrincipal(ctx, "acme", authz.KindUser, "dis")
	if !ok {
		t.Fatalf("active user not resolved")
	}
	yes := true
	if _, err := s.UpdateUser(ctx, "acme", dis, auth.UserPatch{Disabled: &yes}); err != nil {
		t.Fatal(err)
	}
	d := identityDirectory{s}
	for _, c := range []struct {
		tenant, name string
		kind         authz.Kind
		want         bool
	}{
		{"acme", "alice", authz.KindUser, true},
		{"acme", "ALICE", authz.KindUser, true},
		{"acme", alice.ID, authz.KindUser, true},
		{"acme", "dis", authz.KindUser, false}, // disabled: nothing new is shared with an account that cannot sign in
		{"acme", "nobody", authz.KindUser, false},
		{"globex", "alice", authz.KindUser, false}, // another tenant
		{"acme", "editor", authz.KindGroup, true},
		{"acme", "no-such-role", authz.KindGroup, false},
		{"globex", "editor", authz.KindGroup, true}, // built in roles exist in every tenant
		{"acme", "x", authz.KindService, false},
		{"acme", "x", authz.KindEveryone, false},
	} {
		if _, ok, err := d.ResolvePrincipal(ctx, c.tenant, c.kind, c.name); err != nil || ok != c.want {
			t.Errorf("%s %s %q: got %v (err %v), want %v", c.tenant, c.kind, c.name, ok, err, c.want)
		}
	}
	if got := d.DisplayName(ctx, "acme", authz.KindUser, alice.ID); got != "alice" {
		t.Errorf("display name %q", got)
	}
	if got := d.DisplayName(ctx, "globex", authz.KindUser, alice.ID); got != "" {
		t.Errorf("display name leaks across tenants: %q", got)
	}
}
