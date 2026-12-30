package extstore

import (
	"context"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/extsrc/exttest"
	"nebula.dev/nebula/core/server/sign"
)

// S-004 / X45.0d: the reserved first-party ids cannot be put on a workspace by a tenant administrator's own signed upload (the probe of pass 144:
// a trusted tenant key signed nebula.dashboards@9.9.9 and nebula.evil@9.9.9 and both installed active).
func TestUploadRefusesReservedIdsFromATenantAdmin(t *testing.T) {
	h := newHarness(t) // h.key is a key the tenant administrator trusted
	for _, id := range []string{"nebula.dashboards", "nebula.evil"} {
		a := exttest.Package(t, id, "9.9.9", []string{"kv"})
		r := h.upload("adm-a", "", a, exttest.Sign(h.key, a, id, "9.9.9"), "")
		h.wantErr(r, 403, "reserved_namespace")
		if !strings.Contains(r.Raw, "reserved first-party id") {
			t.Errorf("plain message: %s", r.Raw)
		}
		h.wantErr(h.do("POST", "/v1/store/extensions/"+id+"/install", "adm-a", map[string]any{"version": "9.9.9", "registry": "upload", "grantPermissions": []string{}}), 404, "not_found")
		if _, ok, _ := h.st.GetExt(adminCtx("A", "x"), id); ok {
			t.Fatalf("%s must not be installed", id)
		}
	}
	rows := h.audit("extension.upload")
	if len(rows) != 2 {
		t.Fatalf("every refusal leaves an audit row: %d", len(rows))
	}
	for _, e := range rows {
		if e.Outcome == "ok" {
			t.Errorf("refusal recorded as success: %+v", e)
		}
	}
	// an id of the tenant's own still uploads and installs
	if r := h.upload("adm-a", "", h.pkgFor("1.0.0", []string{"kv"}), "", ""); r.Status == 403 && r.Body["code"] == "reserved_namespace" {
		t.Fatal("an ordinary id is not reserved")
	}
}

// The first-party set still installs: from an operator source, and from any source when the package is signed by the first-party release key.
func TestFirstPartyIdsStillInstall(t *testing.T) {
	fpSK, fpPK, _ := sign.GenerateKey()
	h := newHarnessWith(t, func(c *Config) { c.FirstPartyKeys = sign.NewKeyring(fpPK) })
	if _, err := h.svc.AddTrustedKey(adminCtx("A", "alice"), fpPK.File(), "first party", false); err != nil {
		t.Fatal(err)
	}
	id := "nebula.dashboards"
	a := exttest.Package(t, id, "1.0.0", []string{"kv"})
	if r := h.upload("adm-a", "", a, exttest.Sign(fpSK, a, id, "1.0.0"), ""); r.Status != 201 || r.Body["stored"] != true {
		t.Fatalf("a package signed with the first-party key uploads: %s", r.Raw)
	}
	if r := h.do("POST", "/v1/store/extensions/"+id+"/install", "adm-a", map[string]any{"version": "1.0.0", "registry": "upload", "grantPermissions": []string{}}); r.Status != 201 {
		t.Fatalf("and installs: %s", r.Raw)
	}
	// the same id signed by a key that is not the first-party key is refused even though the tenant trusts that key
	b := exttest.Package(t, "nebula.evil", "1.0.0", nil)
	h.wantErr(h.upload("adm-a", "", b, exttest.Sign(h.key, b, "nebula.evil", "1.0.0"), ""), 403, "reserved_namespace")
	// an operator source (the harness registry "main" is configured by the operator) carries first-party ids
	if err := h.svc.guardIdentity(context.Background(), "A", "main", "nebula.search", "", nil); err != nil {
		t.Fatalf("operator source: %v", err)
	}
	if err := h.svc.guardIdentity(context.Background(), "A", "upload", "nebula.search", "", nil); err == nil {
		t.Fatal("tenant upload source")
	}
}

// Case, white space, a trailing dot and look-alike letters do not get around the rule.
func TestReservedIdVariantsAreRefused(t *testing.T) {
	h := newHarness(t)
	for _, id := range []string{"Nebula.dashboards", "NEBULA.x", " nebula.x", "nebula.x.", "nebula.", "nebula", "n\u0435bula.x", "nebula\u200b.x", "Core.x"} {
		if err := h.svc.guardIdentity(context.Background(), "A", "upload", id, h.signerID(), nil); err == nil {
			t.Errorf("%q must be refused", id)
		}
	}
	for _, id := range []string{"acme.hello", "nebulax.hello", "acme.nebula.x"} {
		if err := h.svc.guardIdentity(context.Background(), "A", "upload", id, "", nil); err != nil {
			t.Errorf("%q must pass: %v", id, err)
		}
	}
}

func (h *harness) signerID() string { return h.key.Public().ID.String() }

// A key added from a center listing signs only inside the namespaces the center lists it for; the administrator's own addTrustedKey is for everything.
func TestCenterListedKeyIsScopedToItsNamespaces(t *testing.T) {
	h := newHarness(t)
	sk, pk, _ := sign.GenerateKey()
	ctx := context.Background()
	tx, _ := h.svc.db.BeginTx(ctx, nil)
	if err := h.svc.addTrustedKeyTx(ctx, tx, "A", "alice", pk, "center c", []string{"acme.", "acme2.tool"}); err != nil {
		t.Fatal(err)
	}
	tx.Commit()
	kid := pk.ID.String()
	for _, id := range []string{"acme.x", "acme2.tool"} {
		if err := h.svc.guardIdentity(ctx, "A", "upload", id, kid, nil); err != nil {
			t.Errorf("%s is inside the listed namespaces: %v", id, err)
		}
	}
	for _, id := range []string{"other.x", "acme", "acme2.other", "acmecorp.x"} {
		if err := h.svc.guardIdentity(ctx, "A", "upload", id, kid, nil); err == nil || !strings.Contains(err.Error(), "trusted only for") {
			t.Errorf("%s is outside: %v", id, err)
		}
	}
	if err := h.svc.guardIdentity(ctx, "A", "upload", "nebula.x", kid, nil); err == nil {
		t.Error("a center key cannot sign a nebula.* id")
	}
	// end to end: an upload signed by that key outside its namespaces is refused, inside it is accepted
	out := exttest.Package(t, "other.tool", "1.0.0", nil)
	h.wantErr(h.upload("adm-a", "", out, exttest.Sign(sk, out, "other.tool", "1.0.0"), ""), 403, "signer_outside_namespace")
	in := exttest.Package(t, "acme.tool", "1.0.0", nil)
	if r := h.upload("adm-a", "", in, exttest.Sign(sk, in, "acme.tool", "1.0.0"), ""); r.Status != 201 {
		t.Fatalf("inside: %s", r.Raw)
	}
	// a second center listing adds namespaces; the administrator's own decision removes every limit
	tx, _ = h.svc.db.BeginTx(ctx, nil)
	_ = h.svc.addTrustedKeyTx(ctx, tx, "A", "alice", pk, "center d", []string{"beta."})
	tx.Commit()
	if err := h.svc.guardIdentity(ctx, "A", "upload", "beta.x", kid, nil); err != nil {
		t.Errorf("union: %v", err)
	}
	if _, err := h.svc.AddTrustedKey(adminCtx("A", "alice"), pk.File(), "mine", false); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.guardIdentity(ctx, "A", "upload", "other.x", kid, nil); err != nil {
		t.Errorf("trusted by the administrator for everything: %v", err)
	}
	if err := h.svc.guardIdentity(ctx, "A", "upload", "nebula.x", kid, nil); err == nil {
		t.Error("even then not a nebula.* id")
	}
	// a key already trusted without limits is not narrowed by a later center confirmation
	tx, _ = h.svc.db.BeginTx(ctx, nil)
	_ = h.svc.addTrustedKeyTx(ctx, tx, "A", "alice", pk, "center e", []string{"gamma."})
	tx.Commit()
	if err := h.svc.guardIdentity(ctx, "A", "upload", "other.x", kid, nil); err != nil {
		t.Errorf("still unlimited: %v", err)
	}
}
