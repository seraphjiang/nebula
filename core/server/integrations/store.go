package integrations

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

var migrations = []string{`
CREATE TABLE integrations (
  tenant TEXT NOT NULL,
  name TEXT NOT NULL,
  flow TEXT NOT NULL,             -- authorization_code | client_credentials
  auth_url TEXT NOT NULL DEFAULT '',
  token_url TEXT NOT NULL,
  client_id TEXT NOT NULL,
  scopes TEXT NOT NULL DEFAULT '[]',
  enabled INTEGER NOT NULL DEFAULT 0,
  allowed_roles TEXT NOT NULL DEFAULT '[]',
  allowed_users TEXT NOT NULL DEFAULT '[]',
  connected INTEGER NOT NULL DEFAULT 0,
  token_expires TEXT NOT NULL DEFAULT '',
  updated_by TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL,
  PRIMARY KEY (tenant, name)
);
CREATE TABLE oauth_states (
  state_hash TEXT PRIMARY KEY,    -- sha256 of the state: a copy of the database holds no usable state
  tenant TEXT NOT NULL,
  user_id TEXT NOT NULL,
  name TEXT NOT NULL,
  verifier TEXT NOT NULL,
  redirect_uri TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  used INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE webhooks (
  tenant TEXT NOT NULL,
  name TEXT NOT NULL,
  url TEXT NOT NULL,
  events TEXT NOT NULL DEFAULT '[]',
  enabled INTEGER NOT NULL DEFAULT 0,
  has_secret INTEGER NOT NULL DEFAULT 0,
  updated_by TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL,
  PRIMARY KEY (tenant, name)
);
CREATE TABLE deliveries (
  id TEXT PRIMARY KEY,
  tenant TEXT NOT NULL,
  webhook TEXT NOT NULL,
  event TEXT NOT NULL,
  status TEXT NOT NULL,           -- pending | ok | failed | dead
  attempts INTEGER NOT NULL DEFAULT 0,
  next_at TEXT NOT NULL,
  http_status INTEGER NOT NULL DEFAULT 0,
  result TEXT NOT NULL DEFAULT '',
  body_bytes INTEGER NOT NULL DEFAULT 0,
  digest TEXT NOT NULL DEFAULT '',
  body BLOB,                      -- kept only while a retry may still need it, then cleared
  created_at TEXT NOT NULL,
  finished_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX deliveries_due ON deliveries(status, next_at);
CREATE INDEX deliveries_hook ON deliveries(tenant, webhook, created_at);
CREATE TABLE digest_keys (
  tenant TEXT PRIMARY KEY,
  key BLOB NOT NULL
);
`}

// Migrations is exported for the frozen hash test.
func Migrations() []string { return migrations }

type db struct{ sql *sql.DB }

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func parseTS(s string) time.Time { t, _ := time.Parse(time.RFC3339Nano, s); return t }

func randID(prefix string, n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func hashOf(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

var errGone = errors.New("integrations: not found")

// digestKey returns the workspace's HMAC key for payload digests, creating it on first use.
func (d *db) digestKey(ctx context.Context, tenant string) ([]byte, error) {
	var key []byte
	err := d.sql.QueryRowContext(ctx, `SELECT key FROM digest_keys WHERE tenant=?`, tenant).Scan(&key)
	if err == nil {
		return key, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	nk := make([]byte, 32)
	if _, err := rand.Read(nk); err != nil {
		return nil, err
	}
	if _, err := d.sql.ExecContext(ctx, `INSERT OR IGNORE INTO digest_keys(tenant,key) VALUES(?,?)`, tenant, nk); err != nil {
		return nil, err
	}
	err = d.sql.QueryRowContext(ctx, `SELECT key FROM digest_keys WHERE tenant=?`, tenant).Scan(&key)
	return key, err
}
