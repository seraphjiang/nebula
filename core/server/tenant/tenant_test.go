package tenant

import (
	"context"
	"errors"
	"testing"
)

func TestAdminImpliesStandardScopesOnly(t *testing.T) {
	admin := Principal{TenantID: "A", Scopes: []string{"admin"}}
	for _, s := range []string{"read", "write", "query", "agent", "admin"} {
		if !admin.HasScope(s) {
			t.Errorf("admin should imply %s", s)
		}
	}
	for _, s := range []string{"approve:auto", "run", "something:else", ""} { // run (R55-02) is never implied by admin or write
		if admin.HasScope(s) {
			t.Errorf("admin must not imply %q", s)
		}
	}
	if !(Principal{Scopes: []string{"admin", "approve:auto"}}).HasScope("approve:auto") {
		t.Error("an explicit approve:auto grant must work")
	}
	if (Principal{Scopes: []string{"read"}}).HasScope("write") {
		t.Error("read must not imply write")
	}
}

func TestIDRequiresPrincipalWithTenant(t *testing.T) {
	if _, err := ID(context.Background()); !errors.Is(err, ErrNoTenant) {
		t.Errorf("empty ctx: %v", err)
	}
	ctx := WithPrincipal(context.Background(), Principal{UserID: "u"}) // no tenant
	if _, err := ID(ctx); !errors.Is(err, ErrNoTenant) {
		t.Errorf("principal without tenant: %v", err)
	}
	ctx = WithPrincipal(context.Background(), Principal{TenantID: "A"})
	if id, err := ID(ctx); err != nil || id != "A" {
		t.Errorf("%q %v", id, err)
	}
}

func TestSourceLabel(t *testing.T) {
	if SourceFrom(context.Background()) != "" {
		t.Fatal("no label by default")
	}
	if SourceFrom(WithSource(context.Background(), "automation")) != "automation" {
		t.Fatal("label lost")
	}
}
