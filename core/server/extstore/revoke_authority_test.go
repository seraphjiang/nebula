package extstore

import (
	"context"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/extsrc"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
	"nebula.dev/nebula/core/server/store"
)

// scoped is a source with an operator grant and nothing else; authorizeRevocation only asks it for its namespaces.
type scoped struct {
	extsrc.Source
	ns []string
}

func (s scoped) RevokeNamespaces() []string { return s.ns }

func signRev(sk sign.SecretKey, id, version string, withdrawn bool) string {
	return sk.Sign(registry.RevocationMessage(id, version, withdrawn), "revocation").String()
}

// S-005 items 2 and 3 (R43-02): who may revoke what.
func TestRevocationAuthority(t *testing.T) {
	advSK, advPK, _ := sign.GenerateKey()
	fpSK, fpPK, _ := sign.GenerateKey()
	evilSK, evilPK, _ := sign.GenerateKey()
	h := newHarnessWith(t, func(c *Config) {
		c.AdvisoryKeys = sign.NewKeyring(advPK)
		c.FirstPartyKeys = sign.NewKeyring(fpPK)
	})
	// acme.hello installed from the key tenant A pinned; tenant A also trusts evil's key for other things
	h.pub.release("1.0.0", []string{"kv"}, &h.key)
	h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0", "grantPermissions": []string{"kv"}})
	if _, err := h.svc.AddTrustedKey(adminCtx("A", "alice"), evilPK.File(), "evil", false); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rv := func(id, sig string) extsrc.Revocation {
		return extsrc.Revocation{ID: id, Version: "1.0.0", Signature: sig}
	}
	acme := scoped{ns: []string{"acme."}}
	cases := []struct {
		name       string
		src        scoped
		r          extsrc.Revocation
		ok, signed bool
	}{
		{"granted namespace, unsigned", acme, rv(ext, ""), true, false},
		{"no grant, unsigned", scoped{}, rv(ext, ""), false, false},
		{"grant for another namespace", scoped{ns: []string{"other."}}, rv(ext, ""), false, false},
		{"first-party id, registry with a grant", acme, rv("nebula.hello", ""), false, false},
		{"first-party id, even a (mis)granted nebula. prefix", scoped{ns: []string{"nebula."}}, rv("nebula.hello", ""), false, false},
		{"first-party id, advisory key", scoped{}, rv("nebula.hello", signRev(advSK, "nebula.hello", "1.0.0", false)), false, false},
		{"first-party id, first-party key", scoped{}, rv("nebula.hello", signRev(fpSK, "nebula.hello", "1.0.0", false)), true, true},
		{"advisory key, no grant", scoped{}, rv("zeta.other", signRev(advSK, "zeta.other", "1.0.0", false)), true, true},
		{"advisory signature over another id", scoped{}, rv("zeta.other", signRev(advSK, "zeta.different", "1.0.0", false)), false, false},
		{"pinned key of the installed version", scoped{}, rv(ext, signRev(h.key, ext, "1.0.0", false)), true, true},
		{"a trusted but not pinned key", scoped{}, rv(ext, signRev(evilSK, ext, "1.0.0", false)), false, false},
		{"pinned key signing another publisher's id", scoped{}, rv("zeta.other", signRev(h.key, "zeta.other", "1.0.0", false)), false, false},
		{"garbage signature", scoped{}, rv(ext, "not a signature"), false, false},
	}
	for _, c := range cases {
		ok, signed := h.svc.authorizeRevocation(ctx, c.src, c.r)
		if ok != c.ok || signed != c.signed {
			t.Errorf("%s: ok=%v signed=%v, want ok=%v signed=%v", c.name, ok, signed, c.ok, c.signed)
		}
	}
}

// A registry cannot revoke first-party ids through Refresh, and says so in the result and the audit log.
func TestRegistryCannotRevokeFirstPartyOrForeignIds(t *testing.T) {
	h := newHarness(t)
	h.pub.revokeEntry(registry.Revocation{ID: "nebula.dashboards", Version: "*", Reason: "hostile mirror"})
	h.pub.revokeEntry(registry.Revocation{ID: "zeta.rival", Version: "*", Reason: "not this registry's namespace"})
	res, err := h.svc.Refresh(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Revoked) != 0 || len(res.Rejected) != 2 {
		t.Fatalf("%+v", res)
	}
	if rv, _ := h.svc.isRevoked("nebula.dashboards", "1.0.0"); rv {
		t.Fatal("a registry revoked a first-party extension")
	}
	if rv, _ := h.svc.isRevoked("zeta.rival", "1.0.0"); rv {
		t.Fatal("a registry revoked an id outside its namespace")
	}
	if p, err := h.log.Query(adminCtx(audit.SystemTenant, "ops"), audit.Filter{Action: "store.revocation.rejected", Limit: 10}); err != nil || len(p.Items) != 2 {
		t.Fatal("rejected revocations are audited")
	}
}

// S-005 gap 2: absence from a later index never lifts a revocation; reinstalling the same version or the same bytes stays refused.
func TestRevocationsAreStickyAndSurviveReinstallAndRestart(t *testing.T) {
	h := newHarness(t)
	arch := h.pub.release("1.0.0", []string{"kv"}, &h.key)
	h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0", "grantPermissions": []string{"kv"}})
	h.pub.revoke("1.0.0", "compromised")
	if res, err := h.svc.Refresh(context.Background()); err != nil || len(res.Revoked) != 1 {
		t.Fatalf("%v %+v", err, res)
	}
	h.pub.dropRevocations() // the registry stops listing it: mistake, compromise or a rolled back index
	if _, err := h.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rv, why := h.svc.isRevoked(ext, "1.0.0"); !rv || why != "compromised" {
		t.Fatalf("revocation was lifted by absence: %v %q", rv, why)
	}
	if rv, _ := h.svc.digestRevoked(context.Background(), hexSum(arch)); !rv {
		t.Fatal("the revoked content is not remembered by digest")
	}
	h.do("DELETE", "/v1/extensions/"+ext, "adm-a", nil)
	h.wantErr(h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0", "grantPermissions": []string{"kv"}}), 403, "revoked")
	a := h.pkgFor("1.0.0", nil)
	h.wantErr(h.upload("adm-a", "", a, h.sigFor(a, "1.0.0"), ""), 403, "revoked")
	h.open() // a restart keeps it
	if rv, _ := h.svc.isRevoked(ext, "1.0.0"); !rv {
		t.Fatal("revocation lost on restart")
	}
	// the registry's own authorized withdrawal does lift it; an unauthorized one (outside the namespace) does not
	h.pub.revokeEntry(registry.Revocation{ID: "zeta.rival", Version: "*", Withdrawn: true})
	h.pub.revokeEntry(registry.Revocation{ID: ext, Version: "1.0.0", Withdrawn: true})
	if _, err := h.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rv, _ := h.svc.isRevoked(ext, "1.0.0"); rv {
		t.Fatal("an authorized withdrawal must lift the revocation")
	}
}

// S-019: the dev default for tenants is refused outside --dev, with an error that says how to proceed.
func TestProductionRefusesDevDefaults(t *testing.T) {
	cfg := Config{DBDir: t.TempDir(), Dir: t.TempDir(), DefaultAllowUnsigned: true}
	if _, err := OpenWithState(cfg, nil, nil, func(registry.State) ([]*registry.Client, error) { return nil, nil }); err == nil ||
		!strings.Contains(err.Error(), "--dev") || !strings.Contains(err.Error(), "extensions.allow_unsigned") {
		t.Fatalf("a production start with the dev default must be refused with guidance: %v", err)
	}
	cfg.Dev = true
	svc, err := OpenWithState(cfg, store.NewMemory(), nil, func(registry.State) ([]*registry.Client, error) { return nil, nil })
	if err != nil {
		t.Fatalf("a dev start must work: %v", err)
	}
	svc.Close()
}

// R44-03: a revocation authorised only by a key some tenant pinned reaches the tenants whose installed version that key
// signed, not the whole fleet. Tenant A installed 1.0.0 signed by the pinned key; tenant B runs an unsigned local copy of
// the same id and version and must keep running it.
func TestPinnedKeyRevocationIsScopedToTenantsRunningThatKeysVersion(t *testing.T) {
	h := newHarnessWith(t, func(c *Config) { c.RegistryRevokeNamespaces = nil })
	h.pub.release("1.0.0", []string{"kv"}, &h.key)
	h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0", "grantPermissions": []string{"kv"}})
	ctxA, ctxB := adminCtx("A", "alice"), adminCtx("B", "bob")
	if _, err := h.ext.Patch(ctxA, ext, extensions.PolicyPatch{Policy: ptr("required")}, false); err != nil {
		t.Fatal(err)
	}
	h.st.PutExt(ctxB, store.TenantExt{ID: ext, Version: "1.0.0", Policy: "required", Granted: []string{"kv"}})
	h.pub.revokeEntry(registry.Revocation{ID: ext, Version: "1.0.0", Reason: "publisher key revokes its own release",
		Signature: signRev(h.key, ext, "1.0.0", false)})
	res, err := h.svc.Refresh(context.Background())
	if err != nil || len(res.Rejected) != 0 {
		t.Fatalf("%v %+v", err, res)
	}
	bootOn := func(c context.Context) int { b, _ := h.ext.Boot(c); return len(b.Extensions) }
	if bootOn(ctxA) != 0 {
		t.Fatal("the tenant that runs the pinned key's version must have it revoked")
	}
	if bootOn(ctxB) != 1 {
		t.Fatal("a tenant whose copy that key did not sign must not be revoked by another tenant's pin")
	}
	if v, _ := h.ext.Get(ctxB, ext); v.State == "revoked" {
		t.Fatalf("tenant B state = %s", v.State)
	}
	if _, rev := h.svc.Revoked(ext, "1.0.0"); rev {
		t.Fatal("a scoped revocation must not appear as a fleet-wide one")
	}
	// A cannot reinstall it; B has no version row signed by the key, so it stays free
	h.do("DELETE", "/v1/extensions/"+ext, "adm-a", nil)
	h.wantErr(h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0"}), 409, "registry_error") // the registry client itself refuses a version its index lists as revoked
	h.open()                                                                                                                            // survives a restart
	if bootOn(ctxB) != 1 {
		t.Fatal("scope lost on restart (B revoked)")
	}
}

// R43-02: lifting a revocation needs the authority that made it. A registry with a namespace grant cannot withdraw a revocation that the
// operator advisory key signed (or a first-party key), even when that registry carried the signed entry itself.
func TestAWithdrawalNeedsTheAuthorityOfTheRevocation(t *testing.T) {
	advSK, advPK, _ := sign.GenerateKey()
	h := newHarnessWith(t, func(c *Config) { c.AdvisoryKeys = sign.NewKeyring(advPK) })
	ctx := context.Background()
	h.pub.revokeEntry(registry.Revocation{ID: ext, Version: "1.0.0", Reason: "advisory", Signature: signRev(advSK, ext, "1.0.0", false)})
	if res, err := h.svc.Refresh(ctx); err != nil || len(res.Revoked) != 1 {
		t.Fatalf("%v %+v", err, res)
	}
	// the same registry now lists an unsigned withdrawal (granted namespace): it must not lift a signed revocation
	h.pub.revokeEntry(registry.Revocation{ID: ext, Version: "1.0.0", Withdrawn: true})
	if _, err := h.svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if rv, _ := h.svc.isRevoked(ext, "1.0.0"); !rv {
		t.Fatal("an unsigned registry withdrawal lifted a revocation signed by the operator advisory key")
	}
	// a withdrawal signed by the same authority does
	h.pub.revokeEntry(registry.Revocation{ID: ext, Version: "1.0.0", Withdrawn: true, Signature: signRev(advSK, ext, "1.0.0", true)})
	if _, err := h.svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if rv, _ := h.svc.isRevoked(ext, "1.0.0"); rv {
		t.Fatal("the advisory key could not withdraw its own revocation")
	}
}

// R91-01: a registry that lists the same entry again, unsigned, must not turn a signed revocation into an unsigned one that its own unsigned
// withdrawal can lift.
func TestRelistingARevocationUnsignedKeepsItSigned(t *testing.T) {
	advSK, advPK, _ := sign.GenerateKey()
	h := newHarnessWith(t, func(c *Config) { c.AdvisoryKeys = sign.NewKeyring(advPK) })
	ctx := context.Background()
	h.pub.revokeEntry(registry.Revocation{ID: ext, Version: "1.0.0", Reason: "advisory", Signature: signRev(advSK, ext, "1.0.0", false)})
	if _, err := h.svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	h.pub.dropRevocations()
	h.pub.revokeEntry(registry.Revocation{ID: ext, Version: "1.0.0", Reason: "same entry, unsigned"})
	if _, err := h.svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	h.pub.dropRevocations()
	h.pub.revokeEntry(registry.Revocation{ID: ext, Version: "1.0.0", Withdrawn: true})
	if _, err := h.svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if rv, _ := h.svc.isRevoked(ext, "1.0.0"); !rv {
		t.Fatal("re-listing a signed revocation unsigned made it liftable by an unsigned withdrawal")
	}
}

// R91-01: rows written before the migration have unknown authority and become signed (only a signed withdrawal lifts them).
func TestMigrationMarksOldRevocationsSigned(t *testing.T) {
	dir := t.TempDir()
	db, err := store.OpenModuleDB(dir, "extstore", migrations[:6])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO revocations(registry,ext_id,version,reason,seen_at,signed) VALUES('main','acme.hello','1.0.0','x','t',0)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = store.OpenModuleDB(dir, "extstore", migrations)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var signed int
	if err := db.QueryRow(`SELECT signed FROM revocations`).Scan(&signed); err != nil || signed != 1 {
		t.Fatalf("signed = %d, %v", signed, err)
	}
}
