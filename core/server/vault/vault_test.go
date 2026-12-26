package vault

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"nebula.dev/nebula/core/server/tenant"
)

func as(tn string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: "u"})
}

func newVault(t *testing.T) (*Vault, *LocalProvider, string) {
	t.Helper()
	dir := t.TempDir()
	p, err := OpenLocalProvider(filepath.Join(dir, "keys", "vault.key"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := Open(dir, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { v.Close() })
	return v, p, dir
}

func TestLocalKeyFileCreatedWithMode0600AndReused(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "vault.key")
	p, err := OpenLocalProvider(path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", st, err)
	}
	w, id, err := p.Wrap(context.Background(), []byte("0123456789abcdef0123456789abcdef"), "A")
	if err != nil {
		t.Fatal(err)
	}
	p2, err := OpenLocalProvider(path) // reopened: same key
	if err != nil {
		t.Fatal(err)
	}
	if k, err := p2.Unwrap(context.Background(), w, id, "A"); err != nil || string(k) != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("unwrap after reopen: %v", err)
	}
	if _, err := p2.Unwrap(context.Background(), w, id, "B"); err == nil {
		t.Fatal("a wrapped key must not unwrap for another tenant")
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenLocalProvider(path); err == nil {
		t.Fatal("a world-readable key file must be refused")
	}
}

func TestPutGetRoundTripAndNoPlaintextOnDisk(t *testing.T) {
	v, _, dir := newVault(t)
	const canary = "CANARY-s3cr3t-value-123"
	if err := v.Put(as("A"), "ds/1", map[string]string{"password": canary}); err != nil {
		t.Fatal(err)
	}
	got, err := v.Get(as("A"), "ds/1")
	if err != nil || got["password"] != canary {
		t.Fatalf("get: %v %v", got, err)
	}
	v.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	files, _ := filepath.Glob(filepath.Join(dir, "vault.db*"))
	if len(files) == 0 {
		t.Fatal("no db files")
	}
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if bytes.Contains(b, []byte(canary)) {
			t.Fatalf("plaintext secret found in %s", f)
		}
	}
	if err := v.Put(as("A"), "ds/1", map[string]string{"password": "new"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := v.Get(as("A"), "ds/1"); got["password"] != "new" {
		t.Fatalf("overwrite: %v", got)
	}
	if err := v.Delete(as("A"), "ds/1"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get(as("A"), "ds/1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

func TestNoTenantIsRefused(t *testing.T) {
	v, _, _ := newVault(t)
	if err := v.Put(context.Background(), "x", nil); !errors.Is(err, tenant.ErrNoTenant) {
		t.Fatalf("put: %v", err)
	}
	if _, err := v.Get(context.Background(), "x"); !errors.Is(err, tenant.ErrNoTenant) {
		t.Fatalf("get: %v", err)
	}
}

func TestTenantIsolation(t *testing.T) {
	v, _, _ := newVault(t)
	v.Put(as("A"), "ds/1", map[string]string{"k": "A-secret"})
	v.Put(as("B"), "ds/1", map[string]string{"k": "B-secret"})
	a, _ := v.Get(as("A"), "ds/1")
	b, _ := v.Get(as("B"), "ds/1")
	if a["k"] != "A-secret" || b["k"] != "B-secret" {
		t.Fatalf("a=%v b=%v", a, b)
	}
	v.Put(as("A"), "only-a", map[string]string{"k": "x"})
	if _, err := v.Get(as("B"), "only-a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("tenant B read tenant A's secret: %v", err)
	}
	if err := v.Delete(as("B"), "only-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get(as("A"), "only-a"); err != nil {
		t.Fatalf("tenant B deleted tenant A's secret: %v", err)
	}
	// Different data keys per tenant.
	var ka, kb []byte
	v.db.QueryRow(`SELECT wrapped FROM tenant_keys WHERE tenant='A'`).Scan(&ka)
	v.db.QueryRow(`SELECT wrapped FROM tenant_keys WHERE tenant='B'`).Scan(&kb)
	if bytes.Equal(ka, kb) {
		t.Fatal("tenants share a wrapped data key")
	}
}

// A ciphertext copied into another tenant's row (a DB-level attack) must not decrypt there, even when the
// attacker also copies the wrapped data key.
func TestCiphertextCannotBeMovedAcrossTenants(t *testing.T) {
	v, _, _ := newVault(t)
	v.Put(as("A"), "ds/1", map[string]string{"k": "A-secret"})
	v.Put(as("B"), "ds/1", map[string]string{"k": "B-secret"})
	if _, err := v.db.Exec(`UPDATE secrets SET sealed = (SELECT sealed FROM secrets WHERE tenant='A' AND name='ds/1') WHERE tenant='B' AND name='ds/1'`); err != nil {
		t.Fatal(err)
	}
	if got, err := v.Get(as("B"), "ds/1"); err == nil {
		t.Fatalf("moved ciphertext decrypted: %v", got)
	}
	// Even with A's wrapped key copied over B's key row, the wrap is bound to the tenant id.
	v.db.Exec(`UPDATE tenant_keys SET wrapped = (SELECT wrapped FROM tenant_keys WHERE tenant='A') WHERE tenant='B'`)
	if _, err := v.Get(as("B"), "ds/1"); err == nil {
		t.Fatal("moved wrapped key unwrapped for another tenant")
	}
}

func TestTamperedCiphertextFails(t *testing.T) {
	v, _, _ := newVault(t)
	v.Put(as("A"), "n", map[string]string{"k": "v"})
	var s []byte
	v.db.QueryRow(`SELECT sealed FROM secrets`).Scan(&s)
	s[len(s)-1] ^= 1
	v.db.Exec(`UPDATE secrets SET sealed = ?`, s)
	if _, err := v.Get(as("A"), "n"); err == nil {
		t.Fatal("tampering not detected")
	}
}

func TestRotateTenantKeyReencryptsAndDestroysOldKey(t *testing.T) {
	v, _, _ := newVault(t)
	v.Put(as("A"), "one", map[string]string{"k": "1"})
	v.Put(as("A"), "two", map[string]string{"k": "2"})
	v.Put(as("B"), "one", map[string]string{"k": "b1"})
	var beforeSealed, beforeBKey []byte
	v.db.QueryRow(`SELECT sealed FROM secrets WHERE tenant='A' AND name='one'`).Scan(&beforeSealed)
	v.db.QueryRow(`SELECT wrapped FROM tenant_keys WHERE tenant='B'`).Scan(&beforeBKey)
	if err := v.RotateTenantKey(as("A")); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[string]string{"one": "1", "two": "2"} {
		if got, err := v.Get(as("A"), n); err != nil || got["k"] != want {
			t.Fatalf("%s after rotation: %v %v", n, got, err)
		}
	}
	var afterSealed, afterBKey []byte
	var ver, nkeys int
	v.db.QueryRow(`SELECT sealed, version FROM secrets WHERE tenant='A' AND name='one'`).Scan(&afterSealed, &ver)
	v.db.QueryRow(`SELECT wrapped FROM tenant_keys WHERE tenant='B'`).Scan(&afterBKey)
	v.db.QueryRow(`SELECT COUNT(*) FROM tenant_keys WHERE tenant='A'`).Scan(&nkeys)
	if bytes.Equal(beforeSealed, afterSealed) || ver != 2 || nkeys != 1 {
		t.Fatalf("not rotated: ver=%d keys=%d", ver, nkeys)
	}
	if !bytes.Equal(beforeBKey, afterBKey) {
		t.Fatal("rotating tenant A touched tenant B's key")
	}
	if got, _ := v.Get(as("B"), "one"); got["k"] != "b1" {
		t.Fatal("tenant B secret damaged")
	}
	if err := v.RotateTenantKey(as("Z")); err != nil { // no secrets: no-op
		t.Fatal(err)
	}
}

func TestMasterKeyRotationRewrapsAndOldDataStaysReadable(t *testing.T) {
	v, p, dir := newVault(t)
	v.Put(as("A"), "n", map[string]string{"k": "v"})
	v.Put(as("B"), "n", map[string]string{"k": "w"})
	old := p.CurrentKeyID()
	if err := p.RotateMaster(); err != nil {
		t.Fatal(err)
	}
	if p.CurrentKeyID() == old {
		t.Fatal("current key id did not change")
	}
	if got, err := v.Get(as("A"), "n"); err != nil || got["k"] != "v" {
		t.Fatalf("readable with old key still in ring: %v %v", got, err)
	}
	n, err := v.RewrapAll(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("rewrap: %d %v", n, err)
	}
	var id string
	v.db.QueryRow(`SELECT key_id FROM tenant_keys WHERE tenant='A'`).Scan(&id)
	if id != p.CurrentKeyID() {
		t.Fatalf("key still wrapped under %s", id)
	}
	if n, _ := v.RewrapAll(context.Background()); n != 0 {
		t.Fatalf("second rewrap did %d", n)
	}
	// Survives a restart: new provider instance loads the rotated ring.
	v.Close()
	p2, err := OpenLocalProvider(filepath.Join(dir, "keys", "vault.key"))
	if err != nil {
		t.Fatal(err)
	}
	v2, err := Open(dir, p2)
	if err != nil {
		t.Fatal(err)
	}
	defer v2.Close()
	if got, err := v2.Get(as("B"), "n"); err != nil || got["k"] != "w" {
		t.Fatalf("after restart: %v %v", got, err)
	}
}

func TestWrongMasterKeyCannotReadData(t *testing.T) {
	v, _, dir := newVault(t)
	v.Put(as("A"), "n", map[string]string{"k": "v"})
	v.Close()
	other, err := OpenLocalProvider(filepath.Join(t.TempDir(), "other.key"))
	if err != nil {
		t.Fatal(err)
	}
	other.ring.Current = "local-1" // same key id, different key material
	v2, err := Open(dir, other)
	if err != nil {
		t.Fatal(err)
	}
	defer v2.Close()
	if _, err := v2.Get(as("A"), "n"); err == nil {
		t.Fatal("data readable with the wrong master key")
	}
}

// ---- KMS provider with a fake client ----

type fakeKMS struct {
	calls int
	key   *LocalProvider
}

func (f *fakeKMS) Encrypt(ctx context.Context, keyID string, pt []byte, ec map[string]string) ([]byte, error) {
	f.calls++
	w, _, err := f.key.Wrap(ctx, pt, keyID+"|"+ec["tenant"])
	return w, err
}
func (f *fakeKMS) Decrypt(ctx context.Context, keyID string, ct []byte, ec map[string]string) ([]byte, error) {
	f.calls++
	return f.key.Unwrap(ctx, ct, f.key.CurrentKeyID(), keyID+"|"+ec["tenant"])
}

func TestKMSProviderEndToEnd(t *testing.T) {
	lp, _ := OpenLocalProvider(filepath.Join(t.TempDir(), "k"))
	kms := &fakeKMS{key: lp}
	prov, err := NewKMSProvider(kms, "arn:aws:kms:eu-west-1:1:key/abc")
	if err != nil {
		t.Fatal(err)
	}
	v, err := Open(t.TempDir(), prov)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	v.Put(as("A"), "n", map[string]string{"k": "v"})
	v.Put(as("B"), "n", map[string]string{"k": "w"})
	if got, err := v.Get(as("A"), "n"); err != nil || got["k"] != "v" {
		t.Fatalf("%v %v", got, err)
	}
	if kms.calls == 0 {
		t.Fatal("KMS was not used")
	}
	var kid string
	v.db.QueryRow(`SELECT key_id FROM tenant_keys WHERE tenant='A'`).Scan(&kid)
	if kid != "arn:aws:kms:eu-west-1:1:key/abc" {
		t.Fatalf("key id %q", kid)
	}
	// Encryption context is tenant bound.
	v.db.Exec(`UPDATE tenant_keys SET wrapped = (SELECT wrapped FROM tenant_keys WHERE tenant='A') WHERE tenant='B'`)
	if _, err := v.Get(as("B"), "n"); err == nil {
		t.Fatal("KMS wrap moved across tenants")
	}
	if _, err := NewKMSProvider(nil, "x"); err == nil {
		t.Fatal("nil client accepted")
	}
}

var _ = sql.ErrNoRows
