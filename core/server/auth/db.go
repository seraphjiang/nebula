package auth

// Migrations are append-only. Secrets (session ids, API tokens, CSRF tokens, setup tokens) are stored only as
// SHA-256 hashes; they are high-entropy random values, so a fast hash is appropriate. Passwords use argon2id.
var migrations = []string{`
CREATE TABLE users (
  tenant_id TEXT NOT NULL,
  id TEXT NOT NULL,
  username TEXT NOT NULL,
  pw_hash TEXT NOT NULL DEFAULT '',
  roles TEXT NOT NULL DEFAULT '[]',
  groups TEXT NOT NULL DEFAULT '[]',
  disabled INTEGER NOT NULL DEFAULT 0,
  ext_issuer TEXT NOT NULL DEFAULT '',
  ext_sub TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  PRIMARY KEY (tenant_id, id)
);
CREATE UNIQUE INDEX users_username ON users (tenant_id, username);
CREATE UNIQUE INDEX users_ext ON users (tenant_id, ext_issuer, ext_sub) WHERE ext_issuer <> '';
CREATE TABLE sessions (
  hash TEXT PRIMARY KEY,
  csrf_hash TEXT NOT NULL,
  tenant_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  last_seen INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE INDEX sessions_user ON sessions (tenant_id, user_id);
CREATE TABLE tokens (
  id TEXT PRIMARY KEY,
  hash TEXT NOT NULL UNIQUE,
  tenant_id TEXT NOT NULL,
  owner_id TEXT NOT NULL,
  label TEXT NOT NULL DEFAULT '',
  scopes TEXT NOT NULL,
  datasources TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  revoked_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX tokens_owner ON tokens (tenant_id, owner_id);
CREATE TABLE roles (
  tenant_id TEXT NOT NULL,
  name TEXT NOT NULL,
  scopes TEXT NOT NULL,
  datasources TEXT NOT NULL,
  PRIMARY KEY (tenant_id, name)
);
CREATE TABLE group_roles (
  tenant_id TEXT NOT NULL,
  grp TEXT NOT NULL,
  role TEXT NOT NULL,
  PRIMARY KEY (tenant_id, grp, role)
);
CREATE TABLE login_failures (
  tenant_id TEXT NOT NULL,
  username TEXT NOT NULL,
  failures INTEGER NOT NULL,
  locked_until INTEGER NOT NULL DEFAULT 0,
  last_failure INTEGER NOT NULL,
  PRIMARY KEY (tenant_id, username)
);
CREATE TABLE oidc_flows (
  hash TEXT PRIMARY KEY,
  state TEXT NOT NULL,
  nonce TEXT NOT NULL,
  verifier TEXT NOT NULL,
  return_to TEXT NOT NULL,
  expires_at INTEGER NOT NULL
);
`, `
CREATE TABLE oauth_clients (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  redirect_uris TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE TABLE oauth_codes (
  hash TEXT PRIMARY KEY,
  client_id TEXT NOT NULL,
  tenant_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  redirect_uri TEXT NOT NULL,
  challenge TEXT NOT NULL,
  scopes TEXT NOT NULL,
  datasources TEXT NOT NULL,
  resource TEXT NOT NULL DEFAULT '',
  expires_at INTEGER NOT NULL,
  used INTEGER NOT NULL DEFAULT 0,
  token_id TEXT NOT NULL DEFAULT ''
);
`, `
ALTER TABLE tokens ADD COLUMN last_used_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tokens ADD COLUMN replaced_by TEXT NOT NULL DEFAULT '';
`, `
ALTER TABLE users ADD COLUMN ext_seen_at INTEGER NOT NULL DEFAULT 0;
`, `
-- X36.3b: local groups, groups imported from login claims, and bindings (a role bound to a person or a group; the OpenSearch role
-- mapping). group_roles stays for one release as a read only copy; bindings replace it.
CREATE TABLE local_groups (
  tenant_id TEXT NOT NULL,
  name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  PRIMARY KEY (tenant_id, name)
);
CREATE TABLE local_group_members (
  tenant_id TEXT NOT NULL,
  grp TEXT NOT NULL,
  user_id TEXT NOT NULL,
  added_by TEXT NOT NULL DEFAULT '',
  added_at INTEGER NOT NULL,
  PRIMARY KEY (tenant_id, grp, user_id)
);
CREATE INDEX local_group_members_user ON local_group_members (tenant_id, user_id);
CREATE TABLE idp_groups (
  tenant_id TEXT NOT NULL,
  name TEXT NOT NULL,
  source TEXT NOT NULL,            -- claim (seen in a verified login) | declared (named by an administrator before anyone logged in)
  first_seen INTEGER NOT NULL,
  last_seen INTEGER NOT NULL,
  PRIMARY KEY (tenant_id, name)
);
CREATE TABLE bindings (
  tenant_id TEXT NOT NULL,
  kind TEXT NOT NULL,              -- user | group
  principal TEXT NOT NULL,         -- a user id, local:<name> or idp:<name>
  role TEXT NOT NULL,
  created_by TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  PRIMARY KEY (tenant_id, kind, principal, role)
);
CREATE INDEX bindings_role ON bindings (tenant_id, role);
INSERT INTO bindings(tenant_id, kind, principal, role, created_by, created_at)
  SELECT tenant_id, 'group', 'idp:' || grp, role, 'migration', CAST(strftime('%s','now') AS INTEGER) FROM group_roles;
INSERT OR IGNORE INTO idp_groups(tenant_id, name, source, first_seen, last_seen)
  SELECT DISTINCT tenant_id, grp, 'declared', CAST(strftime('%s','now') AS INTEGER), CAST(strftime('%s','now') AS INTEGER) FROM group_roles;
`, `
-- R-p22-1: the step-up of removing a person has its own failure counter and lock, per signed-in user, apart from login_failures: wrong step-up
-- passwords (which anyone holding only a stolen session can try) must never lock the real administrator out of signing in.
CREATE TABLE stepup_failures (
  tenant_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  failures INTEGER NOT NULL,
  locked_until INTEGER NOT NULL DEFAULT 0,
  last_failure INTEGER NOT NULL,
  PRIMARY KEY (tenant_id, user_id)
);
`}
