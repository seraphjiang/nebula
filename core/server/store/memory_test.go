package store

import (
	"context"
	"errors"
	"testing"

	"nebula.dev/nebula/core/server/tenant"
)

func ctxFor(tenantID, user string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tenantID, UserID: user})
}

func TestEveryOperationRequiresTenant(t *testing.T) {
	m := NewMemory()
	ctx := context.Background()
	if _, _, err := m.GetExt(ctx, "a.b"); !errors.Is(err, tenant.ErrNoTenant) {
		t.Errorf("GetExt: %v", err)
	}
	if _, err := m.ListExt(ctx); !errors.Is(err, tenant.ErrNoTenant) {
		t.Errorf("ListExt: %v", err)
	}
	if err := m.PutExt(ctx, TenantExt{ID: "a.b"}); !errors.Is(err, tenant.ErrNoTenant) {
		t.Errorf("PutExt: %v", err)
	}
	if err := m.DeleteExt(ctx, "a.b"); !errors.Is(err, tenant.ErrNoTenant) {
		t.Errorf("DeleteExt: %v", err)
	}
	if _, _, err := m.UserPref(ctx, "a.b"); !errors.Is(err, tenant.ErrNoTenant) {
		t.Errorf("UserPref: %v", err)
	}
	if err := m.SetUserPref(ctx, "a.b", true); !errors.Is(err, tenant.ErrNoTenant) {
		t.Errorf("SetUserPref: %v", err)
	}
}

func TestTenantsAreIsolated(t *testing.T) {
	m := NewMemory()
	a, b := ctxFor("A", "u"), ctxFor("B", "u")
	if err := m.PutExt(a, TenantExt{ID: "x.y", Version: "1"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := m.GetExt(b, "x.y"); ok {
		t.Error("tenant B can read tenant A's extension")
	}
	if l, _ := m.ListExt(b); len(l) != 0 {
		t.Error("tenant B lists tenant A's extension")
	}
	_ = m.DeleteExt(b, "x.y")
	if _, ok, _ := m.GetExt(a, "x.y"); !ok {
		t.Error("tenant B deleted tenant A's extension")
	}
	_ = m.SetUserPref(a, "x.y", true)
	if set, _, _ := m.UserPref(b, "x.y"); set {
		t.Error("user pref leaked across tenants")
	}
}

func TestUserPrefsArePerUserAndRemovedWithExtension(t *testing.T) {
	m := NewMemory()
	u1, u2 := ctxFor("A", "u1"), ctxFor("A", "u2")
	_ = m.PutExt(u1, TenantExt{ID: "x.y"})
	_ = m.SetUserPref(u1, "x.y", true)
	if set, _, _ := m.UserPref(u2, "x.y"); set {
		t.Error("pref leaked between users")
	}
	if set, en, _ := m.UserPref(u1, "x.y"); !set || !en {
		t.Error("pref not stored")
	}
	_ = m.DeleteExt(u1, "x.y")
	if set, _, _ := m.UserPref(u1, "x.y"); set {
		t.Error("pref survived uninstall")
	}
}

func TestListIsSorted(t *testing.T) {
	m := NewMemory()
	c := ctxFor("A", "u")
	for _, id := range []string{"c.c", "a.a", "b.b"} {
		_ = m.PutExt(c, TenantExt{ID: id})
	}
	l, _ := m.ListExt(c)
	if len(l) != 3 || l[0].ID != "a.a" || l[2].ID != "c.c" {
		t.Errorf("%v", l)
	}
}
