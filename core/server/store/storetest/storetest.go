// Package storetest is the conformance suite every store.Store implementation must pass.
// Memory and SQLite run the same tests, so they cannot drift apart.
package storetest

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

func ctxFor(tenantID, user string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tenantID, UserID: user})
}

// Run executes the suite. fresh must return an empty store each call.
func Run(t *testing.T, fresh func(t *testing.T) store.Store) {
	t.Run("every operation requires a tenant", func(t *testing.T) {
		s, ctx := fresh(t), context.Background()
		check := func(name string, err error) {
			if !errors.Is(err, tenant.ErrNoTenant) {
				t.Errorf("%s: %v", name, err)
			}
		}
		_, _, err := s.GetExt(ctx, "a.b")
		check("GetExt", err)
		_, err = s.ListExt(ctx)
		check("ListExt", err)
		check("PutExt", s.PutExt(ctx, store.TenantExt{ID: "a.b"}))
		check("DeleteExt", s.DeleteExt(ctx, "a.b"))
		_, _, err = s.UserPref(ctx, "a.b")
		check("UserPref", err)
		check("SetUserPref", s.SetUserPref(ctx, "a.b", true))
	})

	t.Run("fields round trip and put is an upsert", func(t *testing.T) {
		s, ctx := fresh(t), ctxFor("A", "u")
		at := time.Date(2026, 12, 26, 4, 0, 0, 123, time.UTC)
		in := store.TenantExt{ID: "x.y", Version: "1.2.3", Policy: "opt-in", Granted: []string{"kv", "datasource:prometheus"}, PinVersion: "1.2.3", InstalledAt: at}
		if err := s.PutExt(ctx, in); err != nil {
			t.Fatal(err)
		}
		got, ok, err := s.GetExt(ctx, "x.y")
		if err != nil || !ok {
			t.Fatalf("%v %v", ok, err)
		}
		if got.Version != in.Version || got.Policy != in.Policy || got.PinVersion != in.PinVersion || !slices.Equal(got.Granted, in.Granted) || !got.InstalledAt.Equal(at) {
			t.Errorf("round trip changed the record:\n in: %+v\nout: %+v", in, got)
		}
		in.Policy, in.Granted = "required", nil
		if err := s.PutExt(ctx, in); err != nil {
			t.Fatal(err)
		}
		got, _, _ = s.GetExt(ctx, "x.y")
		if got.Policy != "required" || len(got.Granted) != 0 {
			t.Errorf("upsert did not replace: %+v", got)
		}
		if l, _ := s.ListExt(ctx); len(l) != 1 {
			t.Errorf("upsert created a duplicate: %d", len(l))
		}
		if _, ok, _ := s.GetExt(ctx, "no.such"); ok {
			t.Error("found a record that was never stored")
		}
	})

	t.Run("tenants are isolated", func(t *testing.T) {
		s, a, b := fresh(t), ctxFor("A", "u"), ctxFor("B", "u")
		_ = s.PutExt(a, store.TenantExt{ID: "x.y", Version: "1"})
		if _, ok, _ := s.GetExt(b, "x.y"); ok {
			t.Error("tenant B can read tenant A's extension")
		}
		if l, _ := s.ListExt(b); len(l) != 0 {
			t.Error("tenant B lists tenant A's extension")
		}
		_ = s.DeleteExt(b, "x.y")
		if _, ok, _ := s.GetExt(a, "x.y"); !ok {
			t.Error("tenant B deleted tenant A's extension")
		}
		_ = s.PutExt(b, store.TenantExt{ID: "x.y", Version: "9"}) // same id, different tenant
		if g, _, _ := s.GetExt(a, "x.y"); g.Version != "1" {
			t.Error("tenant B overwrote tenant A's extension")
		}
		_ = s.SetUserPref(a, "x.y", true)
		if set, _, _ := s.UserPref(b, "x.y"); set {
			t.Error("user pref leaked across tenants")
		}
	})

	t.Run("user prefs are per user and removed with the extension", func(t *testing.T) {
		s, u1, u2 := fresh(t), ctxFor("A", "u1"), ctxFor("A", "u2")
		_ = s.PutExt(u1, store.TenantExt{ID: "x.y"})
		_ = s.PutExt(u1, store.TenantExt{ID: "x.yz"})
		_ = s.SetUserPref(u1, "x.y", true)
		_ = s.SetUserPref(u1, "x.yz", true)
		if set, _, _ := s.UserPref(u2, "x.y"); set {
			t.Error("pref leaked between users")
		}
		if set, en, _ := s.UserPref(u1, "x.y"); !set || !en {
			t.Error("pref not stored")
		}
		_ = s.SetUserPref(u1, "x.y", false)
		if set, en, _ := s.UserPref(u1, "x.y"); !set || en {
			t.Error("pref not updated to false")
		}
		_ = s.SetUserPref(u2, "x.y", true)
		_ = s.DeleteExt(u1, "x.y")
		if set, _, _ := s.UserPref(u1, "x.y"); set {
			t.Error("pref survived uninstall (user 1)")
		}
		if set, _, _ := s.UserPref(u2, "x.y"); set {
			t.Error("pref survived uninstall (user 2)")
		}
		if set, _, _ := s.UserPref(u1, "x.yz"); !set {
			t.Error("uninstalling x.y removed the pref of x.yz")
		}
	})

	t.Run("list is sorted and delete of a missing id is not an error", func(t *testing.T) {
		s, c := fresh(t), ctxFor("A", "u")
		for _, id := range []string{"c.c", "a.a", "b.b"} {
			_ = s.PutExt(c, store.TenantExt{ID: id})
		}
		l, _ := s.ListExt(c)
		if len(l) != 3 || l[0].ID != "a.a" || l[1].ID != "b.b" || l[2].ID != "c.c" {
			t.Errorf("%v", l)
		}
		if err := s.DeleteExt(c, "never.was"); err != nil {
			t.Errorf("deleting a missing id: %v", err)
		}
	})
}
