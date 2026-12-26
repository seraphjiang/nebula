package vault

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// ErrNotFound is returned when a secret does not exist for the calling tenant.
var ErrNotFound = errors.New("vault: secret not found")

var migrations = []string{
	`CREATE TABLE tenant_keys (
		tenant TEXT NOT NULL, version INTEGER NOT NULL, wrapped BLOB NOT NULL, key_id TEXT NOT NULL, created_at TEXT NOT NULL,
		PRIMARY KEY (tenant, version))`,
	`CREATE TABLE secrets (
		tenant TEXT NOT NULL, name TEXT NOT NULL, version INTEGER NOT NULL, sealed BLOB NOT NULL, updated_at TEXT NOT NULL,
		PRIMARY KEY (tenant, name))`,
	// Per-secret data keys (v2): every secret carries its own data key, wrapped by the master key, and the id of
	// the master key that wrapped it. Rows written before this migration have wrapped_dek NULL and still use the
	// tenant key in tenant_keys until they are rewritten or rotated.
	`ALTER TABLE secrets ADD COLUMN wrapped_dek BLOB`,
	`ALTER TABLE secrets ADD COLUMN key_id TEXT NOT NULL DEFAULT ''`,
}

// Vault is the encrypted secret store. All methods read the tenant from the context principal.
type Vault struct {
	db   *sql.DB
	prov KeyProvider
	mu   sync.RWMutex // writes and key rotation take the write lock; Get takes the read lock so it never sees a half rotated state
	dek  *dekCache
}

// Open opens (creating if needed) the vault database in dir ("" means in memory) with a key provider.
func Open(dir string, prov KeyProvider) (*Vault, error) {
	db, err := store.OpenModuleDB(dir, "vault", migrations)
	if err != nil {
		return nil, err
	}
	return &Vault{db: db, prov: prov, dek: newDEKCache(DefaultDEKTTL, DefaultDEKCacheSize)}, nil
}

func (v *Vault) Close() error { v.dek.clear(); return v.db.Close() }

// SetDEKCache tunes the cache of unwrapped data keys: how long one may live and how many are kept. A ttl of 0
// turns the cache off (every Get unwraps, which with a KMS is one network call).
func (v *Vault) SetDEKCache(ttl time.Duration, size int) { v.dek = newDEKCache(ttl, size) }

// ValidName reports whether name is acceptable as a secret name: 1 to 256 characters, no control characters.
// The name is bound into every ciphertext and sent (hashed) as KMS context, so it must stay printable.
func ValidName(name string) error {
	if name == "" || len(name) > 256 {
		return errors.New("vault: a secret name must be 1 to 256 characters")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return errors.New("vault: a secret name must not contain control characters")
		}
	}
	return nil
}

func seal(key []byte, plain []byte, aad string) ([]byte, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		return nil, err
	}
	n := make([]byte, g.NonceSize())
	if _, err := rand.Read(n); err != nil {
		return nil, err
	}
	return g.Seal(n, n, plain, []byte(aad)), nil
}

func open(key, sealed []byte, aad string) ([]byte, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		return nil, err
	}
	if len(sealed) < g.NonceSize() {
		return nil, errors.New("vault: sealed secret is truncated")
	}
	p, err := g.Open(nil, sealed[:g.NonceSize()], sealed[g.NonceSize():], []byte(aad))
	if err != nil {
		return nil, errors.New("vault: cannot decrypt secret (tampered, or from another tenant)")
	}
	return p, nil
}

func secretAAD(tn, name string, version int) string {
	return tn + "\x00" + name + "\x00" + strconv.Itoa(version)
}

type querier interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

// dekAAD is what a wrapped data key is bound to: its tenant and secret name. A wrapped key copied to another
// secret or tenant cannot be unwrapped.
func dekAAD(tn, name string) string { return tn + "\x00" + name }

// dataAAD binds the ciphertext to its tenant and name, and marks the per-secret format.
func dataAAD(tn, name string) string { return tn + "\x00" + name + "\x00v2" }

func newDEK() ([]byte, error) {
	k := make([]byte, 32)
	_, err := rand.Read(k)
	return k, err
}

// sealSecret encrypts plain under a fresh data key and returns the ciphertext, the wrapped data key and the id of
// the master key that wrapped it.
func (v *Vault) sealSecret(ctx context.Context, tn, name string, plain []byte) (sealed, wrapped []byte, keyID string, err error) {
	dek, err := newDEK()
	if err != nil {
		return nil, nil, "", err
	}
	defer clear(dek)
	if sealed, err = seal(dek, plain, dataAAD(tn, name)); err != nil {
		return nil, nil, "", err
	}
	wrapped, keyID, err = v.prov.Wrap(ctx, dek, dekAAD(tn, name))
	return sealed, wrapped, keyID, err
}

// Put stores (replacing) a named set of secrets for the calling tenant. Every call uses a new data key.
func (v *Vault) Put(ctx context.Context, name string, values map[string]string) error {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return err
	}
	if err := ValidName(name); err != nil {
		return err
	}
	plain, _ := json.Marshal(values)
	v.mu.Lock()
	defer v.mu.Unlock()
	defer v.dek.clear()
	sealed, wrapped, keyID, err := v.sealSecret(ctx, tn, name, plain)
	if err != nil {
		return err
	}
	_, err = v.db.ExecContext(ctx, `INSERT INTO secrets (tenant, name, version, sealed, wrapped_dek, key_id, updated_at) VALUES (?,?,0,?,?,?,?)
		ON CONFLICT (tenant, name) DO UPDATE SET version = 0, sealed = excluded.sealed, wrapped_dek = excluded.wrapped_dek,
		key_id = excluded.key_id, updated_at = excluded.updated_at`,
		tn, name, sealed, wrapped, keyID, time.Now().UTC().Format(time.RFC3339))
	return err
}

// openRow decrypts one stored row, in the per-secret format or the legacy tenant-key format.
func (v *Vault) openRow(ctx context.Context, q querier, tn, name string, ver int, sealed, wrapped []byte, keyID string) ([]byte, error) {
	if wrapped != nil {
		ck := cacheKey(tn, name, keyID, wrapped)
		dek, ok := v.dek.get(ck)
		defer func() { clear(dek) }() // dek is this call's own copy
		if !ok {
			var err error
			if dek, err = v.prov.Unwrap(ctx, wrapped, keyID, dekAAD(tn, name)); err != nil {
				return nil, err
			}
			v.dek.put(ck, dek)
		}
		return open(dek, sealed, dataAAD(tn, name))
	}
	var tw []byte
	var tid string
	if err := q.QueryRowContext(ctx, `SELECT wrapped, key_id FROM tenant_keys WHERE tenant = ? AND version = ?`, tn, ver).Scan(&tw, &tid); err != nil {
		return nil, fmt.Errorf("vault: data key for version %d: %w", ver, err)
	}
	k, err := v.prov.Unwrap(ctx, tw, tid, tn)
	if err != nil {
		return nil, err
	}
	return open(k, sealed, secretAAD(tn, name, ver))
}

// Get returns the decrypted secrets. Only server-side code that needs them (connectors) should call it.
func (v *Vault) Get(ctx context.Context, name string) (map[string]string, error) {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return nil, err
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	var ver int
	var sealed, wrapped []byte
	var keyID string
	err = v.db.QueryRowContext(ctx, `SELECT version, sealed, wrapped_dek, key_id FROM secrets WHERE tenant = ? AND name = ?`, tn, name).Scan(&ver, &sealed, &wrapped, &keyID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	plain, err := v.openRow(ctx, v.db, tn, name, ver, sealed, wrapped, keyID)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	if err := json.Unmarshal(plain, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Delete removes a secret. Deleting a missing one is not an error.
func (v *Vault) Delete(ctx context.Context, name string) error {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	defer v.dek.clear()
	_, err = v.db.ExecContext(ctx, `DELETE FROM secrets WHERE tenant = ? AND name = ?`, tn, name)
	return err
}

type row struct {
	tn, name string
	ver      int
	sealed   []byte
	wrapped  []byte
	keyID    string
}

// reencrypt gives every secret of tenant tn (all tenants when tn is empty) a new data key, in one transaction.
// The old data keys are destroyed, so a leaked old wrapped key (or a backup of it) no longer opens current data.
// Legacy tenant keys are removed once nothing uses them.
func (v *Vault) reencrypt(ctx context.Context, tn string) (int, error) {
	defer v.dek.clear()
	q, args := `SELECT tenant, name, version, sealed, wrapped_dek, key_id FROM secrets`, []any{}
	if tn != "" {
		q, args = q+` WHERE tenant = ?`, append(args, tn)
	}
	rows, err := v.db.QueryContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	var list []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.tn, &r.name, &r.ver, &r.sealed, &r.wrapped, &r.keyID); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	type upd struct {
		r            row
		sealed, wrap []byte
		keyID        string
	}
	var ups []upd
	for _, r := range list {
		plain, err := v.openRow(ctx, v.db, r.tn, r.name, r.ver, r.sealed, r.wrapped, r.keyID)
		if err != nil {
			return 0, fmt.Errorf("vault: secret %q of tenant %q: %w", r.name, r.tn, err)
		}
		s, w, id, err := v.sealSecret(ctx, r.tn, r.name, plain)
		clear(plain)
		if err != nil {
			return 0, err
		}
		ups = append(ups, upd{r, s, w, id})
	}
	tx, err := v.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339)
	for _, u := range ups {
		if _, err := tx.ExecContext(ctx, `UPDATE secrets SET version = 0, sealed = ?, wrapped_dek = ?, key_id = ?, updated_at = ? WHERE tenant = ? AND name = ?`,
			u.sealed, u.wrap, u.keyID, now, u.r.tn, u.r.name); err != nil {
			return 0, err
		}
	}
	dq, dargs := `DELETE FROM tenant_keys`, []any{}
	if tn != "" {
		dq, dargs = dq+` WHERE tenant = ?`, append(dargs, tn)
	}
	if _, err := tx.ExecContext(ctx, dq, dargs...); err != nil {
		return 0, err
	}
	return len(ups), tx.Commit()
}

// RotateTenantKey gives every secret of the calling tenant a new data key and drops its legacy tenant key.
func (v *Vault) RotateTenantKey(ctx context.Context) error {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	_, err = v.reencrypt(ctx, tn)
	return err
}

// ReencryptAll gives every secret of every tenant a new data key (operator operation, not tenant scoped).
// Use it when a data key may have leaked. Rotating the master key does not need it: see RewrapAll.
func (v *Vault) ReencryptAll(ctx context.Context) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.reencrypt(ctx, "")
}

// RewrapAll re-wraps every data key under the provider's current master key. Run it after rotating the master
// key (LocalProvider.RotateMaster, a new static key, or a new KMS key id). Secret ciphertexts are not touched.
// It is an operator operation, not tenant scoped. It returns how many data keys were re-wrapped.
func (v *Vault) RewrapAll(ctx context.Context) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	defer v.dek.clear()
	cur := v.prov.CurrentKeyID()
	rows, err := v.db.QueryContext(ctx, `SELECT tenant, name, version, sealed, wrapped_dek, key_id FROM secrets WHERE wrapped_dek IS NOT NULL AND key_id <> ?`, cur)
	if err != nil {
		return 0, err
	}
	var list []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.tn, &r.name, &r.ver, &r.sealed, &r.wrapped, &r.keyID); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	type tk struct {
		tn      string
		ver     int
		wrapped []byte
		id      string
	}
	rows, err = v.db.QueryContext(ctx, `SELECT tenant, version, wrapped, key_id FROM tenant_keys WHERE key_id <> ?`, cur)
	if err != nil {
		return 0, err
	}
	var tks []tk
	for rows.Next() {
		var r tk
		if err := rows.Scan(&r.tn, &r.ver, &r.wrapped, &r.id); err != nil {
			rows.Close()
			return 0, err
		}
		tks = append(tks, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	type wr struct {
		w  []byte
		id string
	}
	secW := make([]wr, len(list))
	for i, r := range list {
		k, err := v.prov.Unwrap(ctx, r.wrapped, r.keyID, dekAAD(r.tn, r.name))
		if err != nil {
			return 0, fmt.Errorf("vault: secret %q of tenant %q: %w", r.name, r.tn, err)
		}
		w, id, err := v.prov.Wrap(ctx, k, dekAAD(r.tn, r.name))
		if err != nil {
			return 0, err
		}
		secW[i] = wr{w, id}
	}
	tkW := make([]wr, len(tks))
	for i, r := range tks {
		k, err := v.prov.Unwrap(ctx, r.wrapped, r.id, r.tn)
		if err != nil {
			return 0, err
		}
		w, id, err := v.prov.Wrap(ctx, k, r.tn)
		if err != nil {
			return 0, err
		}
		tkW[i] = wr{w, id}
	}
	tx, err := v.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	for i, r := range list {
		if _, err := tx.ExecContext(ctx, `UPDATE secrets SET wrapped_dek = ?, key_id = ? WHERE tenant = ? AND name = ?`, secW[i].w, secW[i].id, r.tn, r.name); err != nil {
			return 0, err
		}
	}
	for i, r := range tks {
		if _, err := tx.ExecContext(ctx, `UPDATE tenant_keys SET wrapped = ?, key_id = ? WHERE tenant = ? AND version = ?`, tkW[i].w, tkW[i].id, r.tn, r.ver); err != nil {
			return 0, err
		}
	}
	return len(list) + len(tks), tx.Commit()
}

// KeyUsage reports how many data keys each master key id wraps (secrets plus legacy tenant keys). It carries no
// secret material, so `nebula keys status` can show it and an operator can tell when an old master key is unused.
func (v *Vault) KeyUsage(ctx context.Context) (map[string]int, error) {
	out := map[string]int{}
	for _, q := range []string{
		`SELECT key_id, COUNT(*) FROM secrets WHERE wrapped_dek IS NOT NULL GROUP BY key_id`,
		`SELECT key_id, COUNT(*) FROM tenant_keys GROUP BY key_id`,
	} {
		rows, err := v.db.QueryContext(ctx, q)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			var n int
			if err := rows.Scan(&id, &n); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] += n
		}
		rows.Close()
	}
	return out, nil
}
