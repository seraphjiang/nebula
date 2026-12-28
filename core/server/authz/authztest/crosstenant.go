package authztest

import (
	"context"
	"testing"

	"nebula.dev/nebula/core/server/authz"
)

// CrossTenant asserts the tenant wall for one object: principals of other tenants (give an admin among them) get a hidden denial
// for every action on it, even when their own tenant has an object with the same type and id, never list it, and cannot read or
// change its ACL. owner is the principal of the object's tenant that owns it.
func CrossTenant(t *testing.T, eng *authz.Engine, ref authz.Ref, outsiders ...authz.Principal) {
	t.Helper()
	ctx := context.Background()
	if len(outsiders) == 0 {
		t.Fatal("CrossTenant needs at least one principal of another tenant")
	}
	for _, o := range outsiders {
		if o.Tenant == ref.Tenant {
			t.Fatalf("outsider %s is in the object's tenant", o.ID)
		}
		for _, a := range []string{authz.Visible, authz.Read, authz.Write, authz.Delete, authz.Share, authz.Admin} {
			// asked with the foreign tenant in the reference (a confused caller) and with the outsider's own tenant (the id only)
			if d := eng.Can(ctx, o, a, ref); d.Allow || !d.Hidden {
				t.Errorf("tenant %s principal %s: %s on %s = %s, want hidden", o.Tenant, o.ID, a, ref, Describe(d))
			}
			own := ref
			own.Tenant = o.Tenant
			_, ownHas, _ := eng.Exists(ctx, own) // an object with the same id in the outsider's own tenant is a different object
			if d := eng.Can(ctx, o, a, own); d.Allow && !ownHas {
				t.Errorf("tenant %s principal %s: %s on its own tenant's %s = %s (object does not exist there)", o.Tenant, o.ID, a, own, Describe(d))
			}
			items, err := eng.Filter(ctx, o, a, ref.Type)
			if err != nil {
				t.Fatal(err)
			}
			for _, it := range items {
				if it.ID == ref.ID && !ownHas {
					t.Errorf("tenant %s principal %s lists %s with %s", o.Tenant, o.ID, ref, a)
				}
			}
		}
		if _, err := eng.Describe(ctx, o, ref); err == nil {
			t.Errorf("tenant %s principal %s can describe %s", o.Tenant, o.ID, ref)
		}
		if _, err := eng.Grant(ctx, o, ref, authz.GrantSpec{Kind: authz.KindEveryone, Level: authz.Read}); err == nil {
			t.Errorf("tenant %s principal %s can share %s", o.Tenant, o.ID, ref)
		}
		if err := eng.Revoke(ctx, o, ref, authz.KindEveryone, ""); err == nil {
			t.Errorf("tenant %s principal %s can revoke on %s", o.Tenant, o.ID, ref)
		}
		if err := eng.Delete(ctx, o, ref); err == nil {
			t.Errorf("tenant %s principal %s can delete %s", o.Tenant, o.ID, ref)
		}
	}
}
