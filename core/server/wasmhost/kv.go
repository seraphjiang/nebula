package wasmhost

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"sync"

	"nebula.dev/nebula/core/server/store"
)

// KV is tenant-scoped storage for extensions. The host always passes the caller's tenant and the extension id;
// guests can never name either, so one tenant (or extension) cannot read another's keys.
type KV interface {
	Get(ctx context.Context, tenant, ext, key string) (val string, found bool, err error)
	Set(ctx context.Context, tenant, ext, key, val string) error
	Delete(ctx context.Context, tenant, ext, key string) error
	List(ctx context.Context, tenant, ext, prefix string, limit int) ([]string, error)
}

// ErrKVQuota is returned by a QuotaKV when a new key would exceed the key-count limit.
var ErrKVQuota = errors.New("kv key quota exceeded")

// QuotaKV is a KV that can enforce a per-(tenant, extension) key-count limit atomically with the write.
// Overwriting an existing key never counts against the quota.
type QuotaKV interface {
	SetLimited(ctx context.Context, tenant, ext, key, val string, maxKeys int) error
}

type kvKey struct{ tenant, ext, key string }

// MemoryKV is an in-process KV (tests, no --db).
type MemoryKV struct {
	mu sync.Mutex
	m  map[kvKey]string
}

func NewMemoryKV() *MemoryKV { return &MemoryKV{m: map[kvKey]string{}} }

func (k *MemoryKV) Get(_ context.Context, t, e, key string) (string, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.m[kvKey{t, e, key}]
	return v, ok, nil
}

func (k *MemoryKV) Set(_ context.Context, t, e, key, val string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.m[kvKey{t, e, key}] = val
	return nil
}

func (k *MemoryKV) SetLimited(_ context.Context, t, e, key, val string, maxKeys int) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, exists := k.m[kvKey{t, e, key}]; !exists && maxKeys > 0 {
		n := 0
		for kk := range k.m {
			if kk.tenant == t && kk.ext == e {
				n++
			}
		}
		if n >= maxKeys {
			return ErrKVQuota
		}
	}
	k.m[kvKey{t, e, key}] = val
	return nil
}

func (k *MemoryKV) Delete(_ context.Context, t, e, key string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.m, kvKey{t, e, key})
	return nil
}

func (k *MemoryKV) List(_ context.Context, t, e, prefix string, limit int) ([]string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []string
	for kk := range k.m {
		if kk.tenant == t && kk.ext == e && strings.HasPrefix(kk.key, prefix) {
			out = append(out, kk.key)
		}
	}
	sort.Strings(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

var kvMigrations = []string{
	`CREATE TABLE wasm_kv (tenant TEXT NOT NULL, ext TEXT NOT NULL, k TEXT NOT NULL, v TEXT NOT NULL, PRIMARY KEY (tenant, ext, k))`,
}

// SQLiteKV persists extension KV in the module database "wasmhost" under dir (empty dir means in-memory).
type SQLiteKV struct{ db *sql.DB }

func OpenSQLiteKV(dir string) (*SQLiteKV, error) {
	db, err := store.OpenModuleDB(dir, "wasmhost", kvMigrations)
	if err != nil {
		return nil, err
	}
	return &SQLiteKV{db: db}, nil
}

func (k *SQLiteKV) Close() error { return k.db.Close() }

func (k *SQLiteKV) Get(ctx context.Context, t, e, key string) (string, bool, error) {
	var v string
	err := k.db.QueryRowContext(ctx, `SELECT v FROM wasm_kv WHERE tenant=? AND ext=? AND k=?`, t, e, key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	return v, err == nil, err
}

func (k *SQLiteKV) Set(ctx context.Context, t, e, key, val string) error {
	_, err := k.db.ExecContext(ctx, `INSERT INTO wasm_kv (tenant, ext, k, v) VALUES (?,?,?,?)
		ON CONFLICT(tenant, ext, k) DO UPDATE SET v=excluded.v`, t, e, key, val)
	return err
}

func (k *SQLiteKV) SetLimited(ctx context.Context, t, e, key, val string, maxKeys int) error {
	res, err := k.db.ExecContext(ctx, `INSERT INTO wasm_kv (tenant, ext, k, v)
		SELECT ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM wasm_kv WHERE tenant=? AND ext=? AND k=?)
		OR (SELECT COUNT(*) FROM wasm_kv WHERE tenant=? AND ext=?) < ?
		ON CONFLICT(tenant, ext, k) DO UPDATE SET v=excluded.v`, t, e, key, val, t, e, key, t, e, maxKeys)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrKVQuota
	}
	return nil
}

func (k *SQLiteKV) Delete(ctx context.Context, t, e, key string) error {
	_, err := k.db.ExecContext(ctx, `DELETE FROM wasm_kv WHERE tenant=? AND ext=? AND k=?`, t, e, key)
	return err
}

func (k *SQLiteKV) List(ctx context.Context, t, e, prefix string, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 100
	}
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix)
	rows, err := k.db.QueryContext(ctx, `SELECT k FROM wasm_kv WHERE tenant=? AND ext=? AND k LIKE ? ESCAPE '\' ORDER BY k LIMIT ?`, t, e, esc+"%", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
