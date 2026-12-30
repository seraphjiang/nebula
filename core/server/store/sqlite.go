package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"time"

	"nebula.dev/nebula/core/server/tenant"

	_ "modernc.org/sqlite" // pure Go driver: no cgo, keeps the single static binary
)

// migrations are applied in order inside one transaction each. Never edit one that has shipped; append a new one.
var migrations = []string{
	`CREATE TABLE ext (
		tenant       TEXT NOT NULL,
		id           TEXT NOT NULL,
		version      TEXT NOT NULL,
		policy       TEXT NOT NULL,
		granted      TEXT NOT NULL DEFAULT '[]',
		pin_version  TEXT NOT NULL DEFAULT '',
		installed_at TEXT NOT NULL,
		PRIMARY KEY (tenant, id)
	) WITHOUT ROWID;
	CREATE TABLE user_pref (
		tenant  TEXT NOT NULL,
		user    TEXT NOT NULL,
		ext     TEXT NOT NULL,
		enabled INTEGER NOT NULL,
		PRIMARY KEY (tenant, user, ext)
	) WITHOUT ROWID;
	CREATE INDEX user_pref_ext ON user_pref (tenant, ext);`,
}

type SQLite struct{ db *sql.DB }

// OpenSQLite opens (and migrates) a database file. Use ":memory:" only for tests via OpenSQLiteMemory.
func OpenSQLite(path string) (*SQLite, error) {
	q := url.Values{}
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "synchronous(NORMAL)")
	return open("file:" + path + "?" + q.Encode())
}

func open(dsn string) (*SQLite, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // one writer; SQLite serializes anyway and this avoids SQLITE_BUSY surprises
	s := &SQLite{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *SQLite) Close() error { return s.db.Close() }

func (s *SQLite) migrate() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS schema_version (version INTEGER NOT NULL)`); err != nil {
		return err
	}
	var cur int
	err := s.db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_version`).Scan(&cur)
	if err != nil {
		return err
	}
	if cur > len(migrations) {
		return fmt.Errorf("database schema is version %d but this binary only knows %d: refusing to open a database from a newer Nebula", cur, len(migrations))
	}
	for v := cur; v < len(migrations); v++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[v]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", v+1, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_version (version) VALUES (?)`, v+1); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLite) GetExt(ctx context.Context, id string) (TenantExt, bool, error) {
	t, err := tenant.ID(ctx)
	if err != nil {
		return TenantExt{}, false, err
	}
	row := s.db.QueryRowContext(ctx, `SELECT id, version, policy, granted, pin_version, installed_at FROM ext WHERE tenant = ? AND id = ?`, t, id)
	e, err := scanExt(row.Scan)
	if err == sql.ErrNoRows {
		return TenantExt{}, false, nil
	}
	return e, err == nil, err
}

func scanExt(scan func(...any) error) (TenantExt, error) {
	var e TenantExt
	var granted, at string
	if err := scan(&e.ID, &e.Version, &e.Policy, &granted, &e.PinVersion, &at); err != nil {
		return e, err
	}
	if err := json.Unmarshal([]byte(granted), &e.Granted); err != nil {
		return e, fmt.Errorf("corrupt granted list for %s: %w", e.ID, err)
	}
	var err error
	e.InstalledAt, err = time.Parse(time.RFC3339Nano, at)
	return e, err
}

func (s *SQLite) ListExt(ctx context.Context) ([]TenantExt, error) {
	t, err := tenant.ID(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, version, policy, granted, pin_version, installed_at FROM ext WHERE tenant = ? ORDER BY id`, t)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TenantExt{}
	for rows.Next() {
		e, err := scanExt(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *SQLite) ListAllExt(ctx context.Context) ([]TenantInstall, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT tenant, id, version, policy, granted, pin_version, installed_at FROM ext ORDER BY tenant, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TenantInstall
	for rows.Next() {
		var t string
		e, err := scanExt(func(dest ...any) error { return rows.Scan(append([]any{&t}, dest...)...) })
		if err != nil {
			return nil, err
		}
		out = append(out, TenantInstall{Tenant: t, Ext: e})
	}
	return out, rows.Err()
}

func (s *SQLite) PutExt(ctx context.Context, e TenantExt) error {
	t, err := tenant.ID(ctx)
	if err != nil {
		return err
	}
	g := e.Granted
	if g == nil {
		g = []string{}
	}
	granted, _ := json.Marshal(g)
	_, err = s.db.ExecContext(ctx, `INSERT INTO ext (tenant, id, version, policy, granted, pin_version, installed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (tenant, id) DO UPDATE SET version = excluded.version, policy = excluded.policy,
		granted = excluded.granted, pin_version = excluded.pin_version, installed_at = excluded.installed_at`,
		t, e.ID, e.Version, e.Policy, string(granted), e.PinVersion, e.InstalledAt.UTC().Format(time.RFC3339Nano))
	return err
}

func (s *SQLite) DeleteExt(ctx context.Context, id string) error {
	t, err := tenant.ID(ctx)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_pref WHERE tenant = ? AND ext = ?`, t, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ext WHERE tenant = ? AND id = ?`, t, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLite) UserPref(ctx context.Context, extID string) (bool, bool, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return false, false, tenant.ErrNoTenant
	}
	var en int
	err := s.db.QueryRowContext(ctx, `SELECT enabled FROM user_pref WHERE tenant = ? AND user = ? AND ext = ?`, p.TenantID, p.UserID, extID).Scan(&en)
	if err == sql.ErrNoRows {
		return false, false, nil
	}
	return err == nil, en == 1, err
}

func (s *SQLite) SetUserPref(ctx context.Context, extID string, enabled bool) error {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return tenant.ErrNoTenant
	}
	v := 0
	if enabled {
		v = 1
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO user_pref (tenant, user, ext, enabled) VALUES (?, ?, ?, ?)
		ON CONFLICT (tenant, user, ext) DO UPDATE SET enabled = excluded.enabled`, p.TenantID, p.UserID, extID, v)
	return err
}

// EraseUser deletes a removed person's extension preferences (the erasure hook, S-029).
func (s *SQLite) EraseUser(ctx context.Context, tenantID, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM user_pref WHERE tenant = ? AND user = ?`, tenantID, userID)
	return err
}
