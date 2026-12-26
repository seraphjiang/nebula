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
}

// Vault is the encrypted secret store. All methods read the tenant from the context principal.
type Vault struct {
	db   *sql.DB
	prov KeyProvider
	mu   sync.Mutex // serializes writes and key rotation
}

// Open opens (creating if needed) the vault database in dir ("" means in memory) with a key provider.
func Open(dir string, prov KeyProvider) (*Vault, error) {
	db, err := store.OpenModuleDB(dir, "vault", migrations)
	if err != nil {
		return nil, err
	}
	return &Vault{db: db, prov: prov}, nil
}

func (v *Vault) Close() error { return v.db.Close() }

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

// dataKey returns the tenant's current data key and version, creating the first one when create is set.
func (v *Vault) dataKey(ctx context.Context, q querier, tn string, create bool) ([]byte, int, error) {
	var ver int
	var wrapped []byte
	var keyID string
	err := q.QueryRowContext(ctx, `SELECT version, wrapped, key_id FROM tenant_keys WHERE tenant = ? ORDER BY version DESC LIMIT 1`, tn).Scan(&ver, &wrapped, &keyID)
	if errors.Is(err, sql.ErrNoRows) {
		if !create {
			return nil, 0, ErrNotFound
		}
		return v.newDataKey(ctx, tn, 1)
	}
	if err != nil {
		return nil, 0, err
	}
	k, err := v.prov.Unwrap(ctx, wrapped, keyID, tn)
	return k, ver, err
}

func (v *Vault) newDataKey(ctx context.Context, tn string, ver int) ([]byte, int, error) {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, 0, err
	}
	w, id, err := v.prov.Wrap(ctx, k, tn)
	if err != nil {
		return nil, 0, err
	}
	_, err = v.db.ExecContext(ctx, `INSERT INTO tenant_keys (tenant, version, wrapped, key_id, created_at) VALUES (?,?,?,?,?)`,
		tn, ver, w, id, time.Now().UTC().Format(time.RFC3339))
	return k, ver, err
}

// Put stores (replacing) a named set of secrets for the calling tenant.
func (v *Vault) Put(ctx context.Context, name string, values map[string]string) error {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return err
	}
	if name == "" {
		return errors.New("vault: a secret name is required")
	}
	plain, _ := json.Marshal(values)
	v.mu.Lock()
	defer v.mu.Unlock()
	k, ver, err := v.dataKey(ctx, v.db, tn, true)
	if err != nil {
		return err
	}
	sealed, err := seal(k, plain, secretAAD(tn, name, ver))
	if err != nil {
		return err
	}
	_, err = v.db.ExecContext(ctx, `INSERT INTO secrets (tenant, name, version, sealed, updated_at) VALUES (?,?,?,?,?)
		ON CONFLICT (tenant, name) DO UPDATE SET version = excluded.version, sealed = excluded.sealed, updated_at = excluded.updated_at`,
		tn, name, ver, sealed, time.Now().UTC().Format(time.RFC3339))
	return err
}

// Get returns the decrypted secrets. Only server-side code that needs them (connectors) should call it.
func (v *Vault) Get(ctx context.Context, name string) (map[string]string, error) {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return nil, err
	}
	var ver int
	var sealed []byte
	err = v.db.QueryRowContext(ctx, `SELECT version, sealed FROM secrets WHERE tenant = ? AND name = ?`, tn, name).Scan(&ver, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var wrapped []byte
	var keyID string
	if err := v.db.QueryRowContext(ctx, `SELECT wrapped, key_id FROM tenant_keys WHERE tenant = ? AND version = ?`, tn, ver).Scan(&wrapped, &keyID); err != nil {
		return nil, fmt.Errorf("vault: data key for version %d: %w", ver, err)
	}
	k, err := v.prov.Unwrap(ctx, wrapped, keyID, tn)
	if err != nil {
		return nil, err
	}
	plain, err := open(k, sealed, secretAAD(tn, name, ver))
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
	_, err = v.db.ExecContext(ctx, `DELETE FROM secrets WHERE tenant = ? AND name = ?`, tn, name)
	return err
}

// RotateTenantKey replaces the calling tenant's data key and re-encrypts all its secrets under the new one.
// The old data key is destroyed, so a leaked old wrapped key (or backup of it) no longer opens current data.
func (v *Vault) RotateTenantKey(ctx context.Context) error {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	oldKey, oldVer, err := v.dataKey(ctx, v.db, tn, false)
	if errors.Is(err, ErrNotFound) {
		return nil // nothing stored yet
	}
	if err != nil {
		return err
	}
	newKey := make([]byte, 32)
	if _, err := rand.Read(newKey); err != nil {
		return err
	}
	w, id, err := v.prov.Wrap(ctx, newKey, tn)
	if err != nil {
		return err
	}
	newVer := oldVer + 1
	rows, err := v.db.QueryContext(ctx, `SELECT name, version, sealed FROM secrets WHERE tenant = ?`, tn)
	if err != nil {
		return err
	}
	type item struct {
		name   string
		sealed []byte
	}
	var items []item
	for rows.Next() {
		var it item
		var ver int
		if err := rows.Scan(&it.name, &ver, &it.sealed); err != nil {
			rows.Close()
			return err
		}
		if ver != oldVer {
			rows.Close()
			return fmt.Errorf("vault: secret %q is on key version %d, expected %d", it.name, ver, oldVer)
		}
		plain, err := open(oldKey, it.sealed, secretAAD(tn, it.name, ver))
		if err != nil {
			rows.Close()
			return err
		}
		if it.sealed, err = seal(newKey, plain, secretAAD(tn, it.name, newVer)); err != nil {
			rows.Close()
			return err
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	tx, err := v.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := tx.ExecContext(ctx, `INSERT INTO tenant_keys (tenant, version, wrapped, key_id, created_at) VALUES (?,?,?,?,?)`, tn, newVer, w, id, now); err != nil {
		return err
	}
	for _, it := range items {
		if _, err := tx.ExecContext(ctx, `UPDATE secrets SET version = ?, sealed = ?, updated_at = ? WHERE tenant = ? AND name = ?`, newVer, it.sealed, now, tn, it.name); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM tenant_keys WHERE tenant = ? AND version < ?`, tn, newVer); err != nil {
		return err
	}
	return tx.Commit()
}

// RewrapAll re-wraps every tenant's data key under the provider's current master key. Run it after rotating
// the master key (LocalProvider.RotateMaster, or a new KMS key id). Secrets are not touched. It is an operator
// operation, not tenant scoped. It returns how many data keys were re-wrapped.
func (v *Vault) RewrapAll(ctx context.Context) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	rows, err := v.db.QueryContext(ctx, `SELECT tenant, version, wrapped, key_id FROM tenant_keys WHERE key_id <> ?`, v.prov.CurrentKeyID())
	if err != nil {
		return 0, err
	}
	type kr struct {
		tn      string
		ver     int
		wrapped []byte
		id      string
	}
	var list []kr
	for rows.Next() {
		var r kr
		if err := rows.Scan(&r.tn, &r.ver, &r.wrapped, &r.id); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	rows.Close()
	for _, r := range list {
		k, err := v.prov.Unwrap(ctx, r.wrapped, r.id, r.tn)
		if err != nil {
			return 0, err
		}
		w, id, err := v.prov.Wrap(ctx, k, r.tn)
		if err != nil {
			return 0, err
		}
		if _, err := v.db.ExecContext(ctx, `UPDATE tenant_keys SET wrapped = ?, key_id = ? WHERE tenant = ? AND version = ?`, w, id, r.tn, r.ver); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}
