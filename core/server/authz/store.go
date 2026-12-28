package authz

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/store"
)

// Never edit a shipped migration; append a new one.
var migrations = []string{`
CREATE TABLE authz_resources (
  tenant     TEXT NOT NULL,
  type       TEXT NOT NULL,
  id         TEXT NOT NULL,
  owner      TEXT NOT NULL,           -- user id; '' = nobody (a workspace object)
  created_at TEXT NOT NULL,
  PRIMARY KEY (tenant, type, id)
);
CREATE TABLE authz_grants (
  tenant     TEXT NOT NULL,
  type       TEXT NOT NULL,
  id         TEXT NOT NULL,
  pkind      TEXT NOT NULL,           -- user | group | everyone
  pid        TEXT NOT NULL,           -- user id, group name, or '*'
  level      TEXT NOT NULL,
  granted_by TEXT NOT NULL,
  granted_at TEXT NOT NULL,
  PRIMARY KEY (tenant, type, id, pkind, pid, level)
);
CREATE INDEX authz_grants_principal ON authz_grants (tenant, type, pkind, pid);
CREATE TABLE authz_epoch (
  tenant TEXT NOT NULL PRIMARY KEY,
  n      INTEGER NOT NULL
);
`}

type resource struct {
	Ref     Ref
	Owner   string
	Created string
}

type grantRow struct {
	Kind      Kind   `json:"kind"`
	ID        string `json:"id"`
	Level     string `json:"level"`
	GrantedBy string `json:"grantedBy"`
	GrantedAt string `json:"grantedAt"`
}

type sqlStore struct{ db *sql.DB }

func openStore(dir string) (*sqlStore, error) {
	db, err := store.OpenModuleDB(dir, "authz", migrations)
	if err != nil {
		return nil, err
	}
	return &sqlStore{db: db}, nil
}

func (s *sqlStore) getResource(ctx context.Context, ref Ref) (*resource, error) {
	r := resource{Ref: ref}
	err := s.db.QueryRowContext(ctx, `SELECT owner, created_at FROM authz_resources WHERE tenant=? AND type=? AND id=?`, ref.Tenant, ref.Type, ref.ID).Scan(&r.Owner, &r.Created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *sqlStore) grants(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, ref Ref) ([]grantRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT pkind, pid, level, granted_by, granted_at FROM authz_grants WHERE tenant=? AND type=? AND id=? ORDER BY pkind, pid, level`, ref.Tenant, ref.Type, ref.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []grantRow
	for rows.Next() {
		var g grantRow
		if err := rows.Scan(&g.Kind, &g.ID, &g.Level, &g.GrantedBy, &g.GrantedAt); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *sqlStore) listResources(ctx context.Context, tenantID, typ string) ([]resource, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, owner, created_at FROM authz_resources WHERE tenant=? AND type=? ORDER BY id`, tenantID, typ)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []resource
	for rows.Next() {
		r := resource{Ref: Ref{Tenant: tenantID, Type: typ}}
		if err := rows.Scan(&r.Ref.ID, &r.Owner, &r.Created); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// grantsByID reads the grants of the type in the tenant that can apply to the principal (its user id, its groups, everyone).
func (s *sqlStore) grantsByID(ctx context.Context, tenantID, typ string, userID string, groups []string) (map[string][]grantRow, error) {
	q := `SELECT id, pkind, pid, level, granted_by, granted_at FROM authz_grants WHERE tenant=? AND type=? AND (pkind='everyone' OR (pkind='user' AND pid=?)`
	args := []any{tenantID, typ, userID}
	if len(groups) > 0 {
		q += ` OR (pkind='group' AND pid IN (?` + strings.Repeat(",?", len(groups)-1) + `))`
		for _, g := range groups {
			args = append(args, g)
		}
	}
	rows, err := s.db.QueryContext(ctx, q+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]grantRow{}
	for rows.Next() {
		var id string
		var g grantRow
		if err := rows.Scan(&id, &g.Kind, &g.ID, &g.Level, &g.GrantedBy, &g.GrantedAt); err != nil {
			return nil, err
		}
		out[id] = append(out[id], g)
	}
	return out, rows.Err()
}

func (s *sqlStore) epoch(ctx context.Context, tenantID string) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT n FROM authz_epoch WHERE tenant=?`, tenantID).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return n, err
}

func bumpEpoch(ctx context.Context, tx *sql.Tx, tenantID string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO authz_epoch(tenant, n) VALUES(?, 1) ON CONFLICT(tenant) DO UPDATE SET n = n + 1`, tenantID)
	return err
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }
