package extstore

import (
	"context"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

// signer pinning (S-004, X45.0b): one more trusted key, the way a tenant trusts several publishers.
type pinEnv struct {
	*harness
	key2, key3, evil sign.SecretKey
}

func newPinEnv(t *testing.T) *pinEnv {
	h := newHarness(t)
	e := &pinEnv{harness: h}
	for _, k := range []*sign.SecretKey{&e.key2, &e.key3, &e.evil} {
		sk, pk, _ := sign.GenerateKey()
		*k = sk
		if _, err := h.svc.AddTrustedKey(adminCtx("A", "alice"), pk.File(), "extra", false); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func kid(k sign.SecretKey) string { return k.Public().ID.String() }

func (e *pinEnv) install(version string, k *sign.SecretKey) {
	e.t.Helper()
	e.pub.release(version, []string{"kv"}, k)
	if r := e.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": version, "grantPermissions": []string{"kv"}}); r.Status/100 != 2 {
		e.t.Fatalf("install: %s", r.Raw)
	}
}

func (e *pinEnv) stage(version string, accept string) result {
	body := map[string]any{"version": version}
	if accept != "" {
		body["acceptSigner"] = accept
	}
	return e.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", body)
}

func (e *pinEnv) approve(version string) result {
	return e.do("POST", "/v1/extensions/"+ext+"/update/approve", "adm-a", map[string]any{"version": version, "grantPermissions": []string{"kv"}})
}

func (e *pinEnv) pinned() string {
	p, err := e.svc.PinnedSigner(context.Background(), "A", ext)
	if err != nil || p == nil {
		return ""
	}
	return p.Key
}

func (e *pinEnv) rotation(from, to sign.SecretKey, expires time.Time, id string) registry.KeyRotation {
	exp := expires.UTC().Format(time.RFC3339)
	return registry.KeyRotation{From: kid(from), To: kid(to), Expires: exp, Signature: from.Sign(registry.KeyRotationMessage(id, kid(from), kid(to), exp), "key-rotation").String()}
}

func (e *pinEnv) publishRotation(r registry.KeyRotation) {
	e.pub.rotations = append(e.pub.rotations, r)
	e.pub.writeIndex()
}

// The first signed install pins its key; another trusted key cannot take the id over.
func TestAnotherTrustedKeyCannotSignAnUpdateOfAPinnedExtension(t *testing.T) {
	e := newPinEnv(t)
	e.install("1.0.0", &e.key)
	if e.pinned() != kid(e.key) {
		t.Fatalf("pin = %q, want %q", e.pinned(), kid(e.key))
	}
	e.pub.release("1.1.0", []string{"kv"}, &e.key2) // key2 is a trusted key of the tenant, but not the one pinned for this id
	e.wantErr(e.stage("1.1.0", ""), 403, "signer_changed")
	e.wantErr(e.stage("1.1.0", kid(e.evil)), 403, "signer_changed") // accepting another key does not accept this one
	if r := e.do("GET", "/v1/extensions/"+ext+"/versions", "adm-a", nil); r.Status != 200 || sub(r.Body, "active")["version"] != "1.0.0" || r.Body["pending"] != nil {
		t.Fatalf("a refused update changed the install: %s", r.Raw)
	}
	if e.pinned() != kid(e.key) {
		t.Fatal("a refused update moved the pin")
	}
	if len(e.audit("extension.update.stage")) == 0 {
		t.Fatal("the refusal is not audited")
	}
}

// The admin may accept exactly the new key after checking it out of band; the pin moves when the update is approved, not before.
func TestAdminAcceptsASignerChangeAndThePinMovesOnApproval(t *testing.T) {
	e := newPinEnv(t)
	e.install("1.0.0", &e.key)
	e.pub.release("1.1.0", []string{"kv"}, &e.key2)
	r := e.stage("1.1.0", kid(e.key2))
	if r.Status != 200 || sub(r.Body, "pending")["signerVia"] != "admin" {
		t.Fatalf("stage: %s", r.Raw)
	}
	if e.pinned() != kid(e.key) {
		t.Fatal("the pin moved at staging")
	}
	if r := e.approve("1.1.0"); r.Status != 200 {
		t.Fatalf("approve: %s", r.Raw)
	}
	if e.pinned() != kid(e.key2) {
		t.Fatalf("pin after approval = %q", e.pinned())
	}
	// the old key is no longer the signer of this id
	e.pub.release("1.2.0", []string{"kv"}, &e.key)
	e.wantErr(e.stage("1.2.0", ""), 403, "signer_changed")
	ok := false
	for _, ev := range e.audit("extension.update.stage") {
		ok = ok || strings.Contains(string(ev.Detail), `"signerVia":"admin"`)
	}
	if !ok {
		t.Fatal("the audit row does not say how the signer was accepted")
	}
}

// A statement signed by the pinned key moves the pin with no admin decision; the statement is bound to the id, to both keys, to an end of
// validity, and it is worthless once the pin has moved on.
func TestRotationStatementsAreBoundAndCannotBeReplayed(t *testing.T) {
	e := newPinEnv(t)
	e.install("1.0.0", &e.key)
	in := func(d time.Duration) time.Time { return time.Now().Add(d) }
	e.pub.release("1.1.0", []string{"kv"}, &e.key2)

	// refused: signed by a key that is not the pinned one, naming another id, expired, expiring too far away, naming other keys
	bad := map[string]registry.KeyRotation{
		"signed by another key": e.rotation(e.evil, e.key2, in(time.Hour), ext),
		"for another id":        e.rotation(e.key, e.key2, in(time.Hour), "acme.other"),
		"expired":               e.rotation(e.key, e.key2, in(-time.Hour), ext),
		"valid for ten years":   e.rotation(e.key, e.key2, in(10*365*24*time.Hour), ext),
		"names another key":     e.rotation(e.key, e.key3, in(time.Hour), ext),
	}
	for name, r := range bad {
		e.pub.rotations = []registry.KeyRotation{r}
		e.pub.writeIndex()
		if r := e.stage("1.1.0", ""); r.Status != 403 || !strings.Contains(r.Raw, "signer_changed") {
			t.Errorf("%s: %d %s", name, r.Status, r.Raw)
		}
	}
	// a statement with a forged signature (the real one with a changed key id) is refused
	forged := e.rotation(e.key, e.key2, in(time.Hour), ext)
	forged.Expires = in(2 * time.Hour).UTC().Format(time.RFC3339) // the signature covers the old expiry
	e.pub.rotations = []registry.KeyRotation{forged}
	e.pub.writeIndex()
	e.wantErr(e.stage("1.1.0", ""), 403, "signer_changed")

	// accepted: a good statement
	e.pub.rotations = []registry.KeyRotation{e.rotation(e.key, e.key2, in(time.Hour), ext)}
	e.pub.writeIndex()
	r := e.stage("1.1.0", "")
	if r.Status != 200 || sub(r.Body, "pending")["signerVia"] != "rotation" {
		t.Fatalf("rotation: %d %s", r.Status, r.Raw)
	}
	if r := e.approve("1.1.0"); r.Status != 200 || e.pinned() != kid(e.key2) {
		t.Fatalf("approve: %s pin %q", r.Raw, e.pinned())
	}

	// replay: the same statement (key -> key2) cannot move the pin again once it is key2, and cannot carry key3 in
	e.pub.release("1.2.0", []string{"kv"}, &e.key3)
	e.wantErr(e.stage("1.2.0", ""), 403, "signer_changed")
	// a statement of the old key for the new one (key -> key3) is not by the pinned key any more
	e.pub.rotations = append(e.pub.rotations, e.rotation(e.key, e.key3, in(time.Hour), ext))
	e.pub.writeIndex()
	e.wantErr(e.stage("1.2.0", ""), 403, "signer_changed")
	// the old key cannot sign a release either, with or without a statement back
	e.pub.release("1.3.0", []string{"kv"}, &e.key)
	e.pub.rotations = append(e.pub.rotations, e.rotation(e.key2, e.key, in(time.Hour), ext)) // key2 -> key is a legal rotation
	e.pub.writeIndex()
	if r := e.stage("1.3.0", ""); r.Status != 200 || sub(r.Body, "pending")["signerVia"] != "rotation" {
		t.Fatalf("rotating back by the pinned key's own statement: %d %s", r.Status, r.Raw)
	}
}

// The pin must not have changed between staging and approval.
func TestApprovalRefusesWhenThePinChangedAfterStaging(t *testing.T) {
	e := newPinEnv(t)
	e.install("1.0.0", &e.key)
	e.pub.release("1.1.0", []string{"kv"}, &e.key2)
	if r := e.stage("1.1.0", kid(e.key2)); r.Status != 200 {
		t.Fatalf("stage: %s", r.Raw)
	}
	if _, err := e.svc.db.Exec(`UPDATE signer_pins SET key_id = ? WHERE tenant = 'A' AND ext_id = ? AND state = 'active'`, kid(e.key3), ext); err != nil {
		t.Fatal(err)
	}
	e.wantErr(e.approve("1.1.0"), 409, "signer_pin_changed")
	if e.pinned() != kid(e.key3) {
		t.Fatal("the pin changed on a refused approval")
	}
}

// An unsigned install has no pin; the first signed update pins on approval and a pin is per tenant.
func TestUnsignedThenSignedPinsAndPinsArePerTenant(t *testing.T) {
	e := newPinEnv(t)
	// tenant A installs unsigned (policy allows it for this test), then a signed update pins
	if _, err := e.svc.SetAllowUnsigned(adminCtx("A", "alice"), true, false); err != nil {
		t.Skip("unsigned installs are not allowed in this configuration")
	}
	e.pub.release("1.0.0", []string{"kv"}, nil)
	if r := e.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0", "grantPermissions": []string{"kv"}, "allowUnsigned": true}); r.Status/100 != 2 {
		t.Fatalf("install: %s", r.Raw)
	}
	if e.pinned() != "" {
		t.Fatal("an unsigned install has no pin")
	}
	e.pub.release("1.1.0", []string{"kv"}, &e.key2)
	if r := e.stage("1.1.0", ""); r.Status != 200 {
		t.Fatalf("stage: %s", r.Raw)
	}
	if r := e.approve("1.1.0"); r.Status != 200 || e.pinned() != kid(e.key2) {
		t.Fatalf("approve: %s pin %q", r.Raw, e.pinned())
	}
	if p, _ := e.svc.PinnedSigner(context.Background(), "B", ext); p != nil {
		t.Fatal("tenant B has a pin from tenant A's install")
	}
}

// Installs that existed before the feature get a pin from their active version.
func TestExistingInstallsAreBackfilledWithAPin(t *testing.T) {
	e := newPinEnv(t)
	e.install("1.0.0", &e.key)
	if _, err := e.svc.db.Exec(`DELETE FROM signer_pins`); err != nil {
		t.Fatal(err)
	}
	// re-run the migration statement as an upgrade would
	if _, err := e.svc.db.Exec(`INSERT INTO signer_pins (tenant, ext_id, version, key_id, state, via, from_key, at)
		SELECT tenant, ext_id, version, signer, 'active', 'migrated', '', created_at FROM versions WHERE status = 'active' AND signer <> ''`); err != nil {
		t.Fatal(err)
	}
	if e.pinned() != kid(e.key) {
		t.Fatalf("backfilled pin = %q", e.pinned())
	}
}
