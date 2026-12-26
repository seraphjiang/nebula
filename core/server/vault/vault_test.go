package vault

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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
	// Different data keys per secret, even for the same name in two tenants.
	var ka, kb []byte
	v.db.QueryRow(`SELECT wrapped_dek FROM secrets WHERE tenant='A' AND name='ds/1'`).Scan(&ka)
	v.db.QueryRow(`SELECT wrapped_dek FROM secrets WHERE tenant='B' AND name='ds/1'`).Scan(&kb)
	if len(ka) == 0 || bytes.Equal(ka, kb) {
		t.Fatal("secrets share a wrapped data key")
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
	// Even with A's wrapped data key copied along, the wrap is bound to the tenant and secret name.
	v.db.Exec(`UPDATE secrets SET wrapped_dek = (SELECT wrapped_dek FROM secrets WHERE tenant='A' AND name='ds/1') WHERE tenant='B' AND name='ds/1'`)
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
	var beforeSealed, beforeDEK, beforeB []byte
	v.db.QueryRow(`SELECT sealed, wrapped_dek FROM secrets WHERE tenant='A' AND name='one'`).Scan(&beforeSealed, &beforeDEK)
	v.db.QueryRow(`SELECT wrapped_dek FROM secrets WHERE tenant='B'`).Scan(&beforeB)
	if err := v.RotateTenantKey(as("A")); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[string]string{"one": "1", "two": "2"} {
		if got, err := v.Get(as("A"), n); err != nil || got["k"] != want {
			t.Fatalf("%s after rotation: %v %v", n, got, err)
		}
	}
	var afterSealed, afterDEK, afterB []byte
	v.db.QueryRow(`SELECT sealed, wrapped_dek FROM secrets WHERE tenant='A' AND name='one'`).Scan(&afterSealed, &afterDEK)
	v.db.QueryRow(`SELECT wrapped_dek FROM secrets WHERE tenant='B'`).Scan(&afterB)
	if bytes.Equal(beforeSealed, afterSealed) || bytes.Equal(beforeDEK, afterDEK) {
		t.Fatal("tenant A secrets were not given new data keys")
	}
	if !bytes.Equal(beforeB, afterB) {
		t.Fatal("rotating tenant A touched tenant B's key")
	}
	if got, _ := v.Get(as("B"), "one"); got["k"] != "b1" {
		t.Fatal("tenant B secret damaged")
	}
	if err := v.RotateTenantKey(as("Z")); err != nil { // no secrets: no-op
		t.Fatal(err)
	}
	// The old wrapped data key opens nothing any more: putting it back must fail to decrypt the new ciphertext.
	v.db.Exec(`UPDATE secrets SET wrapped_dek = ? WHERE tenant='A' AND name='one'`, beforeDEK)
	if _, err := v.Get(as("A"), "one"); err == nil {
		t.Fatal("an old data key still opens re-encrypted data")
	}
}

func TestReencryptAllTouchesEveryTenant(t *testing.T) {
	v, _, _ := newVault(t)
	v.Put(as("A"), "n", map[string]string{"k": "a"})
	v.Put(as("B"), "n", map[string]string{"k": "b"})
	var a1, b1, a2, b2 []byte
	v.db.QueryRow(`SELECT wrapped_dek FROM secrets WHERE tenant='A'`).Scan(&a1)
	v.db.QueryRow(`SELECT wrapped_dek FROM secrets WHERE tenant='B'`).Scan(&b1)
	n, err := v.ReencryptAll(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
	v.db.QueryRow(`SELECT wrapped_dek FROM secrets WHERE tenant='A'`).Scan(&a2)
	v.db.QueryRow(`SELECT wrapped_dek FROM secrets WHERE tenant='B'`).Scan(&b2)
	if bytes.Equal(a1, a2) || bytes.Equal(b1, b2) {
		t.Fatal("data keys were not replaced")
	}
	if got, _ := v.Get(as("B"), "n"); got["k"] != "b" {
		t.Fatalf("%v", got)
	}
}

// Rows written before per-secret data keys (tenant key + version) stay readable and move to the new format on
// rotation.
func TestLegacyTenantKeyRowsAreReadableAndUpgraded(t *testing.T) {
	v, p, _ := newVault(t)
	ctx := as("A")
	dek := bytes.Repeat([]byte{7}, 32)
	w, id, err := p.Wrap(ctx, dek, "A")
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := seal(dek, []byte(`{"k":"old"}`), secretAAD("A", "legacy", 1))
	if err != nil {
		t.Fatal(err)
	}
	v.db.Exec(`INSERT INTO tenant_keys (tenant, version, wrapped, key_id, created_at) VALUES ('A',1,?,?,'x')`, w, id)
	v.db.Exec(`INSERT INTO secrets (tenant, name, version, sealed, updated_at) VALUES ('A','legacy',1,?,'x')`, sealed)
	if got, err := v.Get(ctx, "legacy"); err != nil || got["k"] != "old" {
		t.Fatalf("legacy read: %v %v", got, err)
	}
	if err := p.RotateMaster(); err != nil {
		t.Fatal(err)
	}
	if n, err := v.RewrapAll(context.Background()); err != nil || n != 1 {
		t.Fatalf("rewrap legacy: %d %v", n, err)
	}
	if got, err := v.Get(ctx, "legacy"); err != nil || got["k"] != "old" {
		t.Fatalf("legacy after rewrap: %v %v", got, err)
	}
	if err := v.RotateTenantKey(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	v.db.QueryRow(`SELECT COUNT(*) FROM tenant_keys`).Scan(&n)
	var dekRow []byte
	v.db.QueryRow(`SELECT wrapped_dek FROM secrets WHERE name='legacy'`).Scan(&dekRow)
	if n != 0 || len(dekRow) == 0 {
		t.Fatalf("not upgraded: tenant keys %d", n)
	}
	if got, _ := v.Get(ctx, "legacy"); got["k"] != "old" {
		t.Fatalf("after upgrade: %v", got)
	}
}

func TestMasterKeyRotationRewrapsAndOldDataStaysReadable(t *testing.T) {
	v, p, dir := newVault(t)
	v.Put(as("A"), "n", map[string]string{"k": "v"})
	v.Put(as("B"), "n", map[string]string{"k": "w"})
	var sealedBefore []byte
	v.db.QueryRow(`SELECT sealed FROM secrets WHERE tenant='A'`).Scan(&sealedBefore)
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
	use, _ := v.KeyUsage(context.Background())
	if use[old] != 2 || len(use) != 1 {
		t.Fatalf("usage before rewrap: %v", use)
	}
	n, err := v.RewrapAll(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("rewrap: %d %v", n, err)
	}
	var id string
	var sealedAfter []byte
	v.db.QueryRow(`SELECT key_id, sealed FROM secrets WHERE tenant='A'`).Scan(&id, &sealedAfter)
	if id != p.CurrentKeyID() {
		t.Fatalf("key still wrapped under %s", id)
	}
	if !bytes.Equal(sealedBefore, sealedAfter) {
		t.Fatal("rewrap must not touch the ciphertext")
	}
	if n, _ := v.RewrapAll(context.Background()); n != 0 {
		t.Fatalf("second rewrap did %d", n)
	}
	// Now the old master key wraps nothing and can be pruned; data stays readable.
	use, _ = v.KeyUsage(context.Background())
	gone, err := p.Prune(use)
	if err != nil || len(gone) != 1 || gone[0] != old {
		t.Fatalf("prune: %v %v", gone, err)
	}
	// Survives a restart: new provider instance loads the rotated ring.
	v.Close()
	p2, err := OpenLocalProvider(filepath.Join(dir, "keys", "vault.key"))
	if err != nil {
		t.Fatal(err)
	}
	if ids := p2.KeyIDs(); len(ids) != 1 {
		t.Fatalf("ring after prune: %v", ids)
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

// Pruning a master key that still wraps data would destroy it; the caller passes usage and the key stays.
func TestPruneKeepsKeysStillInUse(t *testing.T) {
	v, p, _ := newVault(t)
	v.Put(as("A"), "n", map[string]string{"k": "v"})
	p.RotateMaster()
	use, _ := v.KeyUsage(context.Background())
	if gone, _ := p.Prune(use); len(gone) != 0 {
		t.Fatalf("pruned a key in use: %v", gone)
	}
	if got, err := v.Get(as("A"), "n"); err != nil || got["k"] != "v" {
		t.Fatalf("%v %v", got, err)
	}
}

// Every stored byte that matters is authenticated: flipping the ciphertext, the wrapped data key, the key id or
// moving the row to another name must all fail closed.
func TestTamperDetectionCoversCiphertextWrappedKeyKeyIDAndName(t *testing.T) {
	mut := map[string]func(v *Vault){
		"flip ciphertext": func(v *Vault) {
			var s []byte
			v.db.QueryRow(`SELECT sealed FROM secrets WHERE name='n'`).Scan(&s)
			s[len(s)/2] ^= 0x80
			v.db.Exec(`UPDATE secrets SET sealed = ? WHERE name='n'`, s)
		},
		"flip wrapped dek": func(v *Vault) {
			var s []byte
			v.db.QueryRow(`SELECT wrapped_dek FROM secrets WHERE name='n'`).Scan(&s)
			s[len(s)-1] ^= 1
			v.db.Exec(`UPDATE secrets SET wrapped_dek = ? WHERE name='n'`, s)
		},
		"truncate ciphertext": func(v *Vault) { v.db.Exec(`UPDATE secrets SET sealed = X'0102' WHERE name='n'`) },
		"unknown key id":      func(v *Vault) { v.db.Exec(`UPDATE secrets SET key_id = 'local-9' WHERE name='n'`) },
		"rename row":          func(v *Vault) { v.db.Exec(`UPDATE secrets SET name = 'm' WHERE name='n'`) },
		"swap with other secret": func(v *Vault) {
			v.db.Exec(`UPDATE secrets SET sealed = (SELECT sealed FROM secrets WHERE name='o'), wrapped_dek = (SELECT wrapped_dek FROM secrets WHERE name='o') WHERE name='n'`)
		},
	}
	for name, f := range mut {
		t.Run(name, func(t *testing.T) {
			v, _, _ := newVault(t)
			v.db.Exec(`DELETE FROM secrets`)
			v.Put(as("A"), "n", map[string]string{"k": "v"})
			v.Put(as("A"), "o", map[string]string{"k": "other"})
			f(v)
			for _, n := range []string{"n", "m"} {
				if got, err := v.Get(as("A"), n); err == nil && got["k"] == "v" {
					t.Fatalf("tampered row still decrypts as the original (%s)", n)
				}
			}
		})
	}
}

func TestStaticMasterKeyFromConfigAndRotation(t *testing.T) {
	k1, _ := GenerateMasterKey()
	k2, _ := GenerateMasterKey()
	p1, err := NewStaticProvider(k1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p1.RotateMaster(); !errors.Is(err, ErrStaticRing) {
		t.Fatalf("static ring must not rotate itself: %v", err)
	}
	dir := t.TempDir()
	v, err := Open(dir, p1)
	if err != nil {
		t.Fatal(err)
	}
	v.Put(as("A"), "n", map[string]string{"k": "v"})
	id1 := p1.CurrentKeyID()
	v.Close()
	// Only the new key: the old data is unreadable (a wrong key never yields plaintext).
	p2, _ := NewStaticProvider(k2, nil)
	v, _ = Open(dir, p2)
	if _, err := v.Get(as("A"), "n"); err == nil {
		t.Fatal("read with a master key that never wrapped this data")
	}
	v.Close()
	// New key plus the old one as previous: readable, and rewrap moves everything to the new key.
	p3, _ := NewStaticProvider(k2, []string{k1})
	v, _ = Open(dir, p3)
	defer v.Close()
	if got, err := v.Get(as("A"), "n"); err != nil || got["k"] != "v" {
		t.Fatalf("%v %v", got, err)
	}
	if n, err := v.RewrapAll(context.Background()); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	use, _ := v.KeyUsage(context.Background())
	if use[id1] != 0 || use[p3.CurrentKeyID()] != 1 {
		t.Fatalf("usage %v", use)
	}
	if id1 == p3.CurrentKeyID() || !strings.HasPrefix(id1, "env-") {
		t.Fatalf("ids %s %s", id1, p3.CurrentKeyID())
	}
	for _, bad := range []string{"", "not base64!!", "c2hvcnQ="} {
		if _, err := NewStaticProvider(bad, nil); err == nil {
			t.Fatalf("accepted bad key %q", bad)
		}
	}
}

func TestOpenProviderPrecedenceAndErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "k", "vault.key")
	if _, err := OpenProvider(Options{KeyFile: path}); !errors.Is(err, ErrNoKeyFile) {
		t.Fatalf("missing file must not be created implicitly: %v", err)
	}
	if _, err := OpenProvider(Options{KeyFile: path, CreateKeyFile: true}); err != nil {
		t.Fatal(err)
	}
	k, _ := GenerateMasterKey()
	p, err := OpenProvider(Options{KeyFile: path, MasterKey: k})
	if err != nil || !strings.HasPrefix(p.CurrentKeyID(), "env-") {
		t.Fatalf("a configured master key must win over the file: %v", err)
	}
	if _, err := OpenProvider(Options{Provider: "kms", KMSKeyID: "x"}); err == nil || !strings.Contains(err.Error(), "CREDENTIALS.md") {
		t.Fatalf("unregistered KMS provider: %v", err)
	}
	RegisterProvider("fake-test", func(o Options) (KeyProvider, error) { return NewStaticProvider(k, nil) })
	if _, err := OpenProvider(Options{Provider: "fake-test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenProvider(Options{}); err == nil {
		t.Fatal("no key source must be an error")
	}
}

func TestHasSecrets(t *testing.T) {
	dir := t.TempDir()
	if ok, err := HasSecrets(dir); ok || err != nil {
		t.Fatalf("empty dir: %v %v", ok, err)
	}
	p, _ := OpenLocalProvider(filepath.Join(t.TempDir(), "k"))
	v, _ := Open(dir, p)
	if ok, _ := HasSecrets(dir); ok {
		t.Fatal("no secrets yet")
	}
	v.Put(as("A"), "n", map[string]string{"k": "v"})
	v.Close()
	if ok, err := HasSecrets(dir); !ok || err != nil {
		t.Fatalf("with secrets: %v %v", ok, err)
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
	w, _, err := f.key.Wrap(ctx, pt, keyID+"|"+ec["tenant"]+"|"+ec["secret"])
	return w, err
}
func (f *fakeKMS) Decrypt(ctx context.Context, keyID string, ct []byte, ec map[string]string) ([]byte, error) {
	f.calls++
	return f.key.Unwrap(ctx, ct, f.key.CurrentKeyID(), keyID+"|"+ec["tenant"]+"|"+ec["secret"])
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
	v.db.QueryRow(`SELECT key_id FROM secrets WHERE tenant='A'`).Scan(&kid)
	if kid != "arn:aws:kms:eu-west-1:1:key/abc" {
		t.Fatalf("key id %q", kid)
	}
	// Encryption context is tenant and secret bound.
	v.db.Exec(`UPDATE secrets SET wrapped_dek = (SELECT wrapped_dek FROM secrets WHERE tenant='A') WHERE tenant='B'`)
	if _, err := v.Get(as("B"), "n"); err == nil {
		t.Fatal("KMS wrap moved across tenants")
	}
	if _, err := NewKMSProvider(nil, "x"); err == nil {
		t.Fatal("nil client accepted")
	}
}

var _ = sql.ErrNoRows

// ---- review round 1 (R1-01, R1-02, R1-03, R1-05) ----

type ctxKMS struct {
	fakeKMS
	seen []map[string]string
}

func (c *ctxKMS) Encrypt(ctx context.Context, keyID string, pt []byte, ec map[string]string) ([]byte, error) {
	c.seen = append(c.seen, ec)
	return c.fakeKMS.Encrypt(ctx, keyID, pt, ec)
}

func TestKMSContextIsBoundedPrintableAndHidesSecretName(t *testing.T) {
	lp, _ := OpenLocalProvider(filepath.Join(t.TempDir(), "k"))
	kms := &ctxKMS{fakeKMS: fakeKMS{key: lp}}
	prov, _ := NewKMSProvider(kms, "arn:aws:kms:region:1:key/abc")
	v, err := Open(t.TempDir(), prov)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	long := strings.Repeat("n", 256) + "" // longest allowed name
	for _, name := range []string{"datasource/ds_1", "name with spaces and ünï", long} {
		if err := v.Put(as("tenant-1"), name, map[string]string{"k": "v"}); err != nil {
			t.Fatalf("%q: %v", name, err)
		}
	}
	if err := v.Put(as("tenant-1"), strings.Repeat("n", 257), nil); err == nil {
		t.Fatal("over-long name accepted")
	}
	for _, bad := range []string{"", "a\x00b", "a\nb", "a\x7fb"} {
		if err := v.Put(as("tenant-1"), bad, nil); err == nil {
			t.Fatalf("name %q accepted", bad)
		}
	}
	if len(kms.seen) != 3 {
		t.Fatalf("encrypt calls: %d", len(kms.seen))
	}
	for _, ec := range kms.seen {
		total := 0
		for k, val := range ec {
			total += len(k) + len(val)
			for _, r := range val {
				if r < 0x21 || r > 0x7e {
					t.Fatalf("context %q has unprintable or control character", val)
				}
			}
			if strings.Contains(val, "datasource") || strings.Contains(val, "spaces") {
				t.Fatalf("secret name leaked into the KMS context: %v", ec)
			}
		}
		if total > 128 || ec["tenant"] != "tenant-1" || len(ec["secret"]) != 32 {
			t.Fatalf("context %v (size %d)", ec, total)
		}
	}
	// An over-long or odd tenant id is hashed, never forwarded raw.
	if c := kmsContext("bad tenant\n" + "\x00x"); strings.ContainsAny(c["tenant"], " \n") {
		t.Fatalf("%v", c)
	}
}

type countingProv struct {
	KeyProvider
	unwraps int
	mu      sync.Mutex
}

func (c *countingProv) Unwrap(ctx context.Context, w []byte, id, aad string) ([]byte, error) {
	c.mu.Lock()
	c.unwraps++
	c.mu.Unlock()
	return c.KeyProvider.Unwrap(ctx, w, id, aad)
}

func TestDEKCacheAvoidsRepeatUnwrapsAndIsClearedOnWrites(t *testing.T) {
	lp, _ := OpenLocalProvider(filepath.Join(t.TempDir(), "k"))
	cp := &countingProv{KeyProvider: lp}
	v, _ := Open(t.TempDir(), cp)
	defer v.Close()
	now := time.Now()
	v.SetDEKCache(time.Minute, 4)
	v.dek.now = func() time.Time { return now }
	v.Put(as("A"), "n", map[string]string{"k": "v1"})
	for i := 0; i < 5; i++ {
		if got, err := v.Get(as("A"), "n"); err != nil || got["k"] != "v1" {
			t.Fatalf("%v %v", got, err)
		}
	}
	if cp.unwraps != 1 {
		t.Fatalf("unwraps %d, want 1 (cached)", cp.unwraps)
	}
	// Overwrite: the cache is cleared and the new value is read, not the old key's.
	v.Put(as("A"), "n", map[string]string{"k": "v2"})
	if got, _ := v.Get(as("A"), "n"); got["k"] != "v2" || cp.unwraps != 2 {
		t.Fatalf("after put: %v unwraps %d", got, cp.unwraps)
	}
	// TTL expiry forces an unwrap again.
	now = now.Add(2 * time.Minute)
	v.Get(as("A"), "n")
	if cp.unwraps != 3 {
		t.Fatalf("after ttl: %d", cp.unwraps)
	}
	// A tampered wrapped key must not be served from the cache (its hash is part of the key).
	var w []byte
	v.db.QueryRow(`SELECT wrapped_dek FROM secrets WHERE name='n'`).Scan(&w)
	w[len(w)-1] ^= 1
	v.db.Exec(`UPDATE secrets SET wrapped_dek = ? WHERE name='n'`, w)
	if _, err := v.Get(as("A"), "n"); err == nil {
		t.Fatal("tampered wrapped key served from cache")
	}
	// Delete clears the cache, rotation too.
	v.Put(as("A"), "n", map[string]string{"k": "v3"})
	v.Get(as("A"), "n")
	v.Delete(as("A"), "n")
	if len(v.dek.m) != 0 {
		t.Fatal("cache survived delete")
	}
	v.Put(as("A"), "n", map[string]string{"k": "v4"})
	v.Get(as("A"), "n")
	v.ReencryptAll(context.Background())
	if len(v.dek.m) != 0 {
		t.Fatal("cache survived reencrypt")
	}
	// Cache off: every Get unwraps.
	v.SetDEKCache(0, 0)
	before := cp.unwraps
	v.Get(as("A"), "n")
	v.Get(as("A"), "n")
	if cp.unwraps != before+2 {
		t.Fatalf("cache off: %d", cp.unwraps-before)
	}
	// The cache is bounded.
	v.SetDEKCache(time.Minute, 2)
	for i := 0; i < 6; i++ {
		n := fmt.Sprintf("s%d", i)
		v.Put(as("A"), n, map[string]string{"k": n})
		v.Get(as("A"), n)
	}
	if len(v.dek.m) > 2 {
		t.Fatalf("cache grew to %d", len(v.dek.m))
	}
}

// Readers racing key rotation must always see consistent data (run with -race).
func TestGetRacingRotationNeverFails(t *testing.T) {
	v, p, _ := newVault(t)
	v.SetDEKCache(0, 0) // worst case: every Get unwraps
	for i := 0; i < 5; i++ {
		v.Put(as("A"), fmt.Sprintf("s%d", i), map[string]string{"k": "v"})
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				if got, err := v.Get(as("A"), fmt.Sprintf("s%d", i%5)); err != nil || got["k"] != "v" {
					errs <- fmt.Errorf("get: %v %v", got, err)
					return
				}
			}
		}()
	}
	for i := 0; i < 15; i++ {
		if i%2 == 0 {
			if _, err := v.ReencryptAll(context.Background()); err != nil {
				t.Fatal(err)
			}
		} else {
			p.RotateMaster()
			if _, err := v.RewrapAll(context.Background()); err != nil {
				t.Fatal(err)
			}
			use, _ := v.KeyUsage(context.Background())
			p.Prune(use) // the retired master key is gone: readers must never hold a stale wrapped key
		}
	}
	close(stop)
	wg.Wait()
	select {
	case err := <-errs:
		t.Fatal(err)
	default:
	}
}

// A failure while writing the re-encrypted rows rolls everything back: old ciphertext and keys still open.
func TestReencryptRollsBackOnFailure(t *testing.T) {
	v, _, _ := newVault(t)
	v.Put(as("A"), "a", map[string]string{"k": "1"})
	v.Put(as("A"), "b", map[string]string{"k": "2"})
	var aSealed, aDEK []byte
	v.db.QueryRow(`SELECT sealed, wrapped_dek FROM secrets WHERE name='a'`).Scan(&aSealed, &aDEK)
	if _, err := v.db.Exec(`CREATE TRIGGER fail_b BEFORE UPDATE ON secrets WHEN NEW.name='b' BEGIN SELECT RAISE(ABORT,'boom'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := v.ReencryptAll(context.Background()); err == nil {
		t.Fatal("expected failure")
	}
	var s2, d2 []byte
	v.db.QueryRow(`SELECT sealed, wrapped_dek FROM secrets WHERE name='a'`).Scan(&s2, &d2)
	if !bytes.Equal(aSealed, s2) || !bytes.Equal(aDEK, d2) {
		t.Fatal("row a changed although the transaction failed")
	}
	for n, w := range map[string]string{"a": "1", "b": "2"} {
		if got, err := v.Get(as("A"), n); err != nil || got["k"] != w {
			t.Fatalf("%s: %v %v", n, got, err)
		}
	}
}

// Both halves of a row (ciphertext and wrapped data key) copied to another name or tenant never open there.
func TestRowCopiedToAnotherNameOrTenantFails(t *testing.T) {
	v, _, _ := newVault(t)
	v.Put(as("A"), "src", map[string]string{"k": "A-src"})
	v.Put(as("B"), "dst", map[string]string{"k": "B-dst"})
	v.Put(as("A"), "dst", map[string]string{"k": "A-dst"})
	copyRow := `UPDATE secrets SET sealed = (SELECT sealed FROM secrets WHERE tenant='A' AND name='src'),
		wrapped_dek = (SELECT wrapped_dek FROM secrets WHERE tenant='A' AND name='src'),
		key_id = (SELECT key_id FROM secrets WHERE tenant='A' AND name='src') WHERE tenant=? AND name='dst'`
	for _, tn := range []string{"A", "B"} {
		v.db.Exec(copyRow, tn)
		if got, err := v.Get(as(tn), "dst"); err == nil {
			t.Fatalf("row copied from A/src opened as %s/dst: %v", tn, got)
		}
	}
}

// A cached data key must stay valid for a reader while writers clear the cache (run with -race).
func TestDEKCacheConcurrentClear(t *testing.T) {
	c := newDEKCache(time.Minute, 8)
	key := bytes.Repeat([]byte{7}, 32)
	c.put("k", key)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				if k, ok := c.get("k"); ok {
					if !bytes.Equal(k, key) {
						t.Error("reader saw a zeroed or altered key")
						return
					}
					for x := 0; x < 32; x++ {
						_ = k[x]
					}
					clear(k)
				}
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				c.clear()
				c.put("k", key)
			}
		}()
	}
	wg.Wait()
}
