package svcid

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/store"
)

// Identity states. expired is derived from expiresAt at read time (and persisted by Sweep); revoked is final.
const (
	StateActive   = "active"
	StateDisabled = "disabled"
	StateRevoked  = "revoked"
	StateExpired  = "expired"
)

// Identity is a service identity as the API shows it: metadata only, no credential field, no hash (SERVICE-IDENTITIES 11).
type Identity struct {
	ID                string        `json:"id"`
	Name              string        `json:"name"`
	Purpose           string        `json:"purpose"`
	PurposeKind       string        `json:"purposeKind"`
	Owner             string        `json:"owner"`
	Scopes            []string      `json:"scopes"`
	Datasources       DatasourceSet `json:"datasources"`
	AllowedSources    []string      `json:"allowedSources"`
	State             string        `json:"state"`
	ExpiresAt         time.Time     `json:"expiresAt"`
	LastReviewedAt    time.Time     `json:"lastReviewedAt"`
	ReviewDueAt       time.Time     `json:"reviewDueAt"`
	CredentialMode    string        `json:"credentialMode"`
	CredentialVersion int           `json:"credentialVersion"`
	CreatedBy         string        `json:"createdBy"`
	ApprovedBy        string        `json:"approvedBy,omitempty"`
	Level             string        `json:"level"`
	CreatedAt         time.Time     `json:"createdAt"`
	Version           int           `json:"version"`
	Tenant            string        `json:"-"`
}

// Credential is one version's row (never the secret).
type Credential struct {
	Kid                string     `json:"kid"`
	Version            int        `json:"version"`
	CreatedAt          time.Time  `json:"createdAt"`
	ExpiresAt          time.Time  `json:"expiresAt"`
	PreviousValidUntil *time.Time `json:"previousValidUntil,omitempty"`
	RevokedAt          *time.Time `json:"revokedAt,omitempty"`
	LockedAt           *time.Time `json:"lockedAt,omitempty"`
	LastUsedAt         *time.Time `json:"lastUsedAt,omitempty"`
	LastUsedFrom       string     `json:"lastUsedFrom,omitempty"`
	UseCount           int        `json:"useCount"`

	tenant, identity string
	hash             []byte
	claims           string
}

var migrations = []string{`
CREATE TABLE si_identity (
  tenant TEXT NOT NULL, id TEXT NOT NULL, name TEXT NOT NULL, purpose TEXT NOT NULL, purpose_kind TEXT NOT NULL, owner TEXT NOT NULL,
  scopes TEXT NOT NULL, datasources TEXT NOT NULL CHECK (datasources LIKE '[%'), allowed_sources TEXT NOT NULL DEFAULT '[]',
  state TEXT NOT NULL, expires_at INTEGER NOT NULL, last_reviewed_at INTEGER NOT NULL, review_due_at INTEGER NOT NULL,
  credential_mode TEXT NOT NULL DEFAULT 'none', credential_version INTEGER NOT NULL DEFAULT 0,
  created_by TEXT NOT NULL, approved_by TEXT NOT NULL DEFAULT '', level TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  version INTEGER NOT NULL DEFAULT 1, PRIMARY KEY (tenant, id));
CREATE UNIQUE INDEX si_identity_name ON si_identity (tenant, name);
CREATE TABLE si_credential (
  kid TEXT NOT NULL PRIMARY KEY, tenant TEXT NOT NULL, identity TEXT NOT NULL, version INTEGER NOT NULL,
  hash BLOB NOT NULL, claims TEXT NOT NULL, created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL,
  previous_valid_until INTEGER NOT NULL DEFAULT 0, revoked_at INTEGER NOT NULL DEFAULT 0, locked_at INTEGER NOT NULL DEFAULT 0,
  last_used_at INTEGER NOT NULL DEFAULT 0, last_used_from TEXT NOT NULL DEFAULT '', use_count INTEGER NOT NULL DEFAULT 0,
  UNIQUE (tenant, identity, version));
`, bindingMigration}

type db struct{ *sql.DB }

func openDB(dir string) (*db, error) {
	d, err := store.OpenModuleDB(dir, "svcid", migrations)
	if err != nil {
		return nil, err
	}
	return &db{d}, nil
}

func ms(t time.Time) int64 { return t.UTC().UnixMilli() }
func fromMS(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v).UTC()
}
func optMS(v int64) *time.Time {
	if v == 0 {
		return nil
	}
	t := fromMS(v)
	return &t
}

const idCols = `id,name,purpose,purpose_kind,owner,scopes,datasources,allowed_sources,state,expires_at,last_reviewed_at,review_due_at,credential_mode,credential_version,created_by,approved_by,level,created_at,version`

type scanner interface{ Scan(...any) error }

func scanIdentity(tenantID string, r scanner) (*Identity, error) {
	var x Identity
	var sc, ds, as string
	var exp, rev, due, cr int64
	if err := r.Scan(&x.ID, &x.Name, &x.Purpose, &x.PurposeKind, &x.Owner, &sc, &ds, &as, &x.State, &exp, &rev, &due, &x.CredentialMode, &x.CredentialVersion, &x.CreatedBy, &x.ApprovedBy, &x.Level, &cr, &x.Version); err != nil {
		return nil, err
	}
	x.Tenant = tenantID
	x.ExpiresAt, x.LastReviewedAt, x.ReviewDueAt, x.CreatedAt = fromMS(exp), fromMS(rev), fromMS(due), fromMS(cr)
	_ = json.Unmarshal([]byte(sc), &x.Scopes)
	_ = json.Unmarshal([]byte(as), &x.AllowedSources)
	if x.Scopes == nil {
		x.Scopes = []string{}
	}
	if x.AllowedSources == nil {
		x.AllowedSources = []string{}
	}
	var err error
	if x.Datasources, err = parseStored(ds); err != nil { // a record with a null or broken list is refused, never read as unrestricted (S-098)
		return nil, err
	}
	return &x, nil
}

var errNotFound = errors.New("svcid: not found")

func (d *db) get(ctx context.Context, tenantID, id string) (*Identity, error) {
	x, err := scanIdentity(tenantID, d.QueryRowContext(ctx, `SELECT `+idCols+` FROM si_identity WHERE tenant=? AND id=?`, tenantID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return x, err
}

func (d *db) list(ctx context.Context, tenantID string) ([]*Identity, error) {
	rows, err := d.QueryContext(ctx, `SELECT `+idCols+` FROM si_identity WHERE tenant=? ORDER BY name`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Identity
	for rows.Next() {
		x, err := scanIdentity(tenantID, rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (d *db) count(ctx context.Context, tenantID string) (n int, err error) {
	err = d.QueryRowContext(ctx, `SELECT COUNT(*) FROM si_identity WHERE tenant=? AND state<>'revoked'`, tenantID).Scan(&n)
	return
}

func jsonList(v []string) string {
	if v == nil {
		v = []string{}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func (d *db) insert(ctx context.Context, x *Identity) error {
	ds, _ := json.Marshal(x.Datasources.Slice())
	_, err := d.ExecContext(ctx, `INSERT INTO si_identity(tenant,id,name,purpose,purpose_kind,owner,scopes,datasources,allowed_sources,state,expires_at,last_reviewed_at,review_due_at,credential_mode,credential_version,created_by,approved_by,level,created_at,updated_at,version)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, x.Tenant, x.ID, x.Name, x.Purpose, x.PurposeKind, x.Owner, jsonList(x.Scopes), string(ds), jsonList(x.AllowedSources), x.State,
		ms(x.ExpiresAt), ms(x.LastReviewedAt), ms(x.ReviewDueAt), x.CredentialMode, x.CredentialVersion, x.CreatedBy, x.ApprovedBy, x.Level, ms(x.CreatedAt), ms(x.CreatedAt), x.Version)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return errNameTaken
	}
	return err
}

var errNameTaken = errors.New("svcid: name taken")

func (d *db) update(ctx context.Context, x *Identity, now time.Time) error {
	ds, _ := json.Marshal(x.Datasources.Slice())
	res, err := d.ExecContext(ctx, `UPDATE si_identity SET scopes=?, datasources=?, allowed_sources=?, state=?, expires_at=?, last_reviewed_at=?, review_due_at=?, credential_mode=?, credential_version=?, updated_at=?, version=version+1
		WHERE tenant=? AND id=? AND version=?`, jsonList(x.Scopes), string(ds), jsonList(x.AllowedSources), x.State, ms(x.ExpiresAt), ms(x.LastReviewedAt), ms(x.ReviewDueAt), x.CredentialMode, x.CredentialVersion, ms(now), x.Tenant, x.ID, x.Version)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errConflict
	}
	x.Version++
	return nil
}

var errConflict = errors.New("svcid: version conflict")

func (d *db) remove(ctx context.Context, tenantID, id string) {
	_, _ = d.ExecContext(ctx, `DELETE FROM si_identity WHERE tenant=? AND id=?`, tenantID, id)
}

const credCols = `kid,tenant,identity,version,hash,claims,created_at,expires_at,previous_valid_until,revoked_at,locked_at,last_used_at,last_used_from,use_count`

func scanCred(r scanner) (*Credential, error) {
	var c Credential
	var cr, ex, pv, rv, lk, lu int64
	if err := r.Scan(&c.Kid, &c.tenant, &c.identity, &c.Version, &c.hash, &c.claims, &cr, &ex, &pv, &rv, &lk, &lu, &c.LastUsedFrom, &c.UseCount); err != nil {
		return nil, err
	}
	c.CreatedAt, c.ExpiresAt = fromMS(cr), fromMS(ex)
	c.PreviousValidUntil, c.RevokedAt, c.LockedAt, c.LastUsedAt = optMS(pv), optMS(rv), optMS(lk), optMS(lu)
	return &c, nil
}

// credByKid is the one global lookup (R73-05): the kid index is unique across tenants and the row names the tenant.
func (d *db) credByKid(ctx context.Context, kid string) (*Credential, error) {
	c, err := scanCred(d.QueryRowContext(ctx, `SELECT `+credCols+` FROM si_credential WHERE kid=?`, kid))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return c, err
}

func (d *db) creds(ctx context.Context, tenantID, identity string) ([]*Credential, error) {
	rows, err := d.QueryContext(ctx, `SELECT `+credCols+` FROM si_credential WHERE tenant=? AND identity=? ORDER BY version DESC`, tenantID, identity)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Credential
	for rows.Next() {
		c, err := scanCred(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (d *db) insertCred(ctx context.Context, c *Credential) error {
	_, err := d.ExecContext(ctx, `INSERT INTO si_credential(kid,tenant,identity,version,hash,claims,created_at,expires_at) VALUES(?,?,?,?,?,?,?,?)`,
		c.Kid, c.tenant, c.identity, c.Version, c.hash, c.claims, ms(c.CreatedAt), ms(c.ExpiresAt))
	return err
}

func (d *db) revokeCreds(ctx context.Context, tenantID, identity string, now time.Time) error {
	_, err := d.ExecContext(ctx, `UPDATE si_credential SET revoked_at=? WHERE tenant=? AND identity=? AND revoked_at=0`, ms(now), tenantID, identity)
	return err
}

func (d *db) lockCred(ctx context.Context, kid string, now time.Time) {
	_, _ = d.ExecContext(ctx, `UPDATE si_credential SET locked_at=? WHERE kid=? AND locked_at=0`, ms(now), kid)
}

func (d *db) touchCred(ctx context.Context, kid, from string, now time.Time, n int) {
	_, _ = d.ExecContext(ctx, `UPDATE si_credential SET last_used_at=?, last_used_from=?, use_count=use_count+? WHERE kid=?`, ms(now), from, n, kid)
}

func (d *db) kidExists(ctx context.Context, kid string) bool {
	var n int
	_ = d.QueryRowContext(ctx, `SELECT COUNT(*) FROM si_credential WHERE kid=?`, kid).Scan(&n)
	return n > 0
}

// retirePrevious sets previous_valid_until on the credential row of the version that was current (the previous version's row, R73-06)
// and ends every older version at once: at most two versions are ever live.
func (d *db) retirePrevious(ctx context.Context, tenantID, identity string, current int, graceUntil, now time.Time) error {
	if _, err := d.ExecContext(ctx, `UPDATE si_credential SET previous_valid_until=? WHERE tenant=? AND identity=? AND version=?`, ms(graceUntil), tenantID, identity, current); err != nil {
		return err
	}
	_, err := d.ExecContext(ctx, `UPDATE si_credential SET previous_valid_until=? WHERE tenant=? AND identity=? AND version<? AND (previous_valid_until=0 OR previous_valid_until>?)`, ms(now), tenantID, identity, current, ms(now))
	return err
}

// expireDue lists the active identities past their expiry (for Sweep).
func (d *db) expireDue(ctx context.Context, now time.Time) ([]*Identity, error) {
	rows, err := d.QueryContext(ctx, `SELECT tenant FROM si_identity WHERE state='active' AND expires_at<=? GROUP BY tenant`, ms(now))
	if err != nil {
		return nil, err
	}
	var tenants []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err == nil {
			tenants = append(tenants, t)
		}
	}
	rows.Close()
	var out []*Identity
	for _, t := range tenants {
		xs, err := d.list(ctx, t)
		if err != nil {
			return nil, err
		}
		for _, x := range xs {
			if x.State == StateActive && !x.ExpiresAt.After(now) {
				out = append(out, x)
			}
		}
	}
	return out, nil
}
