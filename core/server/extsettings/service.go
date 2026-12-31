// Package extsettings stores and serves the values of the settings an extension declares in contributes.settings (G9.1). The declaration is
// validated at install (core/server/manifest.ParseSettings); this package validates every value against it on every write, applies the defaults
// on every read, and keeps each value inside the tenant, the extension, and (for user scope) the person it belongs to.
package extsettings

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// Limits.
const (
	// MaxBody is the largest PUT body.
	MaxBody = 64 << 10
	// MaxBytesPerExtension caps the stored value bytes of the tenant and datasource scope settings of one extension in one tenant: what an administrator
	// writes. User scope values do not count against it (R175-05), so many people's values can never make an administrator's change fail.
	MaxBytesPerExtension = 2 << 20
	// MaxBytesPerOwner caps the user scope bytes of one person for one extension (32 settings of at most 8 KiB each is the declared maximum, which this
	// allows only in part); the number of people is the number of members of the tenant.
	MaxBytesPerOwner = 64 << 10
	// PermSettings is the extension permission that opens the two operations to extension-bound tokens.
	PermSettings = "settings"
)

var migrations = []string{`
CREATE TABLE ext_setting (
  tenant TEXT NOT NULL,
  ext_id TEXT NOT NULL,
  scope TEXT NOT NULL,          -- tenant | user | datasource
  owner TEXT NOT NULL DEFAULT '', -- user id (user scope), datasource id (datasource scope), '' (tenant scope)
  key TEXT NOT NULL,
  value TEXT NOT NULL,          -- one validated JSON value
  updated_by TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL,
  PRIMARY KEY (tenant, ext_id, scope, owner, key)
);
`}

// Migrations is exported for the frozen hash test.
func Migrations() []string { return migrations }

// Guard says what the tenant did with an extension; extensions.Service implements it.
type Guard interface {
	// SettingsFor returns the extension's declared settings, its granted permissions and whether it is installed, approved and loading now.
	SettingsFor(ctx context.Context, id string) (*manifest.SettingsSchema, []string, bool)
}

// Auditor records audit entries.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Options configure the service.
type Options struct {
	Guard Guard
	Audit Auditor
	Log   *slog.Logger
	Now   func() time.Time
	// MaxBytes overrides MaxBytesPerExtension and MaxOwnerBytes MaxBytesPerOwner (tests use small ones).
	MaxBytes, MaxOwnerBytes int
}

// Service is the settings store.
type Service struct {
	o  Options
	db *sql.DB
}

// Open opens the module database in dir (empty: in memory).
func Open(dir string, o Options) (*Service, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = MaxBytesPerExtension
	}
	if o.MaxOwnerBytes <= 0 {
		o.MaxOwnerBytes = MaxBytesPerOwner
	}
	db, err := store.OpenModuleDB(dir, "extsettings", migrations)
	if err != nil {
		return nil, err
	}
	// one writer at a time: the per-extension byte cap is checked against a total another write could change
	db.SetMaxOpenConns(1)
	return &Service{o: o, db: db}, nil
}

// Close closes the database.
func (s *Service) Close() error { return s.db.Close() }

var extIDRe = regexp.MustCompile(`^[a-z0-9]+(\.[a-z0-9-]+)+$`)
var dsIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Prop is one declared setting as the API shows it.
type Prop struct {
	*manifest.SettingProp
	Writable bool `json:"writable"` // whether the caller may change it
}

// Settings is the GET answer.
type Settings struct {
	ExtID      string         `json:"extId"`
	Schema     []Prop         `json:"schema"`
	Values     map[string]any `json:"values"`
	Set        []string       `json:"set"`   // keys with a stored value (the rest show their default)
	Stale      []string       `json:"stale"` // stored values the declared schema no longer accepts; the default is shown instead
	Datasource string         `json:"datasource,omitempty"`
}

func (s *Service) audit(ctx context.Context, p tenant.Principal, ext, outcome string, detail map[string]any) {
	if s.o.Audit == nil {
		return
	}
	e := audit.Entry{Action: "extsettings.put", Target: ext, Outcome: outcome, Detail: detail, Tenant: p.TenantID, Actor: p.UserID}
	if err := s.o.Audit.Record(context.WithoutCancel(ctx), e); err != nil {
		s.o.Log.Warn("extsettings: audit failed", "err", err)
	}
}

// access resolves who is asking and for which extension. An extension may touch only its own id; any caller needs the extension installed, approved
// and loading for this tenant; an extension calling (not the shell itself) needs the settings permission. It returns the declared schema.
func (s *Service) access(ctx context.Context, extID string) (tenant.Principal, *manifest.SettingsSchema, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok || p.TenantID == "" {
		return p, nil, apierr.Unauthorized("missing credentials")
	}
	if !extIDRe.MatchString(extID) {
		return p, nil, apierr.NotFound("no such extension", "Use the extension id from GET /v1/extensions.")
	}
	caller := tenant.ExtCallerFrom(ctx)
	if p.ExtID != "" {
		caller = p.ExtID
	}
	if caller != "" && caller != extID {
		s.audit(ctx, p, extID, "denied", map[string]any{"why": "foreign_extension"})
		return p, nil, apierr.Forbidden("ext_settings_foreign", "an extension can read and change only its own settings", "Call this with the extension's own id.")
	}
	if s.o.Guard == nil {
		return p, nil, apierr.NotFound("no such extension", "")
	}
	schema, granted, loaded := s.o.Guard.SettingsFor(ctx, extID)
	if !loaded {
		return p, nil, apierr.NotFound("this workspace has no running extension "+extID, "Install and approve the extension first.")
	}
	if caller != "" && !slices.Contains(granted, PermSettings) {
		s.audit(ctx, p, extID, "denied", map[string]any{"why": "no_permission"})
		return p, nil, apierr.Forbidden("ext_settings_permission", "the extension was not granted the settings permission", "Add settings to its permissions and approve it.")
	}
	return p, schema, nil
}

// mayAdmin: a person or admin token with the admin scope, never an extension-bound token and never a service identity.
func mayAdmin(p tenant.Principal) bool {
	return p.HasScope("admin") && p.ExtID == "" && p.AuthMethod != tenant.AuthExtBound && p.AuthMethod != tenant.AuthService
}

// mayUser: a setting of user scope belongs to a person, so the caller must be one (or act for one); a service identity has no person.
// p112b (ruling): the operation itself needs only the read scope, so a viewer or member can set their OWN preferences. What may then write is a
// credential that holds the write scope (as before: a token or extension-bound token the person made with it) or the person's own interactive session
// (AuthSession, whatever roles they hold). A read-only API token, OAuth grant or extension-bound token never writes, so a credential that was given
// to read cannot change what an extension does for the person. Tenant and datasource scope are untouched: the admin scope, never a token of an extension.
func mayUser(p tenant.Principal) bool {
	if p.UserID == "" || p.AuthMethod == tenant.AuthService {
		return false
	}
	return p.HasScope("write") || p.AuthMethod == tenant.AuthSession
}

func (s *Service) mayWrite(p tenant.Principal, pr *manifest.SettingProp) bool {
	switch pr.Scope {
	case manifest.ScopeUser:
		return mayUser(p)
	default:
		return mayAdmin(p)
	}
}

type rowKey struct{ scope, owner, key string }

func ownerFor(p tenant.Principal, scope, ds string) string {
	switch scope {
	case manifest.ScopeUser:
		return p.UserID
	case manifest.ScopeDatasource:
		return ds
	}
	return ""
}

// Get returns the declared settings with their effective values for the caller (datasource "" leaves datasource scope settings out).
func (s *Service) Get(ctx context.Context, extID, ds string) (*Settings, error) {
	p, schema, err := s.access(ctx, extID)
	if err != nil {
		return nil, err
	}
	if ds != "" {
		if !dsIDRe.MatchString(ds) {
			return nil, apierr.Validation("the datasource id is not valid", "Use an id from GET /v1/datasources.")
		}
		if !p.MayUseDatasource(ds) {
			return nil, apierr.Forbidden("datasource_forbidden", "this credential may not use that datasource", "")
		}
	}
	out := &Settings{ExtID: extID, Schema: []Prop{}, Values: map[string]any{}, Set: []string{}, Stale: []string{}, Datasource: ds}
	if schema == nil {
		return out, nil
	}
	stored := map[rowKey]string{}
	rows, err := s.db.QueryContext(ctx, `SELECT scope, owner, key, value FROM ext_setting
WHERE tenant = ? AND ext_id = ? AND ((scope = 'tenant' AND owner = '') OR (scope = 'user' AND owner = ?) OR (scope = 'datasource' AND owner = ? AND ? != ''))`,
		p.TenantID, extID, p.UserID, ds, ds)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var sc, ow, k, v string
		if err := rows.Scan(&sc, &ow, &k, &v); err != nil {
			return nil, err
		}
		stored[rowKey{sc, ow, k}] = v
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, pr := range schema.Props {
		out.Schema = append(out.Schema, Prop{SettingProp: pr, Writable: s.mayWrite(p, pr) && (pr.Scope != manifest.ScopeDatasource || ds != "")})
		if pr.Scope == manifest.ScopeDatasource && ds == "" {
			continue
		}
		if raw, ok := stored[rowKey{pr.Scope, ownerFor(p, pr.Scope, ds), pr.Key}]; ok {
			if v, err := manifest.DecodeSettingValue(json.RawMessage(raw)); err == nil && pr.Validate(v) == nil {
				out.Values[pr.Key] = v
				out.Set = append(out.Set, pr.Key)
				continue
			}
			out.Stale = append(out.Stale, pr.Key)
		}
		if pr.Default != nil {
			out.Values[pr.Key] = pr.Default
		}
	}
	return out, nil
}

// PutRequest is the PUT body: values by key (null puts a setting back to its default) and, for datasource scope settings, the datasource.
type PutRequest struct {
	Values     map[string]json.RawMessage `json:"values"`
	Datasource string                     `json:"datasource"`
}

// Put validates every change against the declared schema and the caller's rights and applies them all or none (dryRun: validates only).
func (s *Service) Put(ctx context.Context, extID string, body []byte, dryRun bool) (*Settings, error) {
	p, schema, err := s.access(ctx, extID)
	if err != nil {
		return nil, err
	}
	deny := func(why string, status string, d ...apierr.Detail) error {
		s.audit(ctx, p, extID, "denied", map[string]any{"why": why, "issues": len(d)})
		if status == "forbidden" {
			return apierr.Forbidden("ext_settings_forbidden", "you may not change these settings", "Tenant and datasource settings are changed by an administrator; your own settings by you.")
		}
		return apierr.Validation("the settings are invalid", "Fix the listed problems; nothing was changed.", d...)
	}
	if len(body) > MaxBody {
		return nil, deny("body_size", "", apierr.Detail{Issue: "body is too large"})
	}
	if err := manifest.NoDupKeys(body); err != nil {
		return nil, deny("shape", "", apierr.Detail{Issue: err.Error()})
	}
	var req PutRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || req.Values == nil {
		return nil, deny("shape", "", apierr.Detail{Issue: `the body is {"values": {key: value|null}, "datasource": id}`})
	}
	if len(req.Values) == 0 || len(req.Values) > manifest.MaxSettingProps {
		return nil, deny("shape", "", apierr.Detail{Path: "values", Issue: "name 1..32 settings"})
	}
	if schema == nil {
		return nil, deny("no_settings", "", apierr.Detail{Path: "values", Issue: "the extension declares no settings"})
	}
	if req.Datasource != "" && !dsIDRe.MatchString(req.Datasource) {
		return nil, deny("datasource", "", apierr.Detail{Path: "datasource", Issue: "is not a datasource id"})
	}
	keys := make([]string, 0, len(req.Values))
	for k := range req.Values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	type change struct {
		pr    *manifest.SettingProp
		owner string
		raw   []byte // nil: reset
	}
	var changes []change
	var problems []apierr.Detail
	forbidden := false
	var reset, set []string
	for _, k := range keys {
		pr, ok := schema.Prop(k)
		if !ok { // includes every prototype-pollution name: only declared keys exist
			problems = append(problems, apierr.Detail{Path: "values." + safeKey(k), Issue: "is not a setting of this extension"})
			continue
		}
		if !s.mayWrite(p, pr) {
			forbidden = true
			continue
		}
		if pr.Scope == manifest.ScopeDatasource {
			if req.Datasource == "" {
				problems = append(problems, apierr.Detail{Path: "values." + k, Issue: "is a datasource setting: name the datasource"})
				continue
			}
			if !p.MayUseDatasource(req.Datasource) {
				forbidden = true
				continue
			}
		}
		c := change{pr: pr, owner: ownerFor(p, pr.Scope, req.Datasource)}
		if string(bytes.TrimSpace(req.Values[k])) == "null" {
			reset = append(reset, k)
			changes = append(changes, c)
			continue
		}
		v, err := manifest.DecodeSettingValue(req.Values[k])
		if err == nil {
			err = pr.Validate(v)
		}
		if err == nil {
			err = noCredential(v)
		}
		if err != nil {
			problems = append(problems, apierr.Detail{Path: "values." + k, Issue: err.Error()})
			continue
		}
		b, _ := json.Marshal(v)
		c.raw = b
		set = append(set, k)
		changes = append(changes, c)
	}
	if forbidden {
		return nil, deny("forbidden", "forbidden")
	}
	if len(problems) > 0 {
		return nil, deny("validation", "", problems...)
	}
	if !dryRun {
		now := s.o.Now().UTC().Format(time.RFC3339Nano)
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		for _, c := range changes {
			if c.raw == nil {
				_, err = tx.ExecContext(ctx, `DELETE FROM ext_setting WHERE tenant=? AND ext_id=? AND scope=? AND owner=? AND key=?`, p.TenantID, extID, c.pr.Scope, c.owner, c.pr.Key)
			} else {
				_, err = tx.ExecContext(ctx, `INSERT INTO ext_setting(tenant,ext_id,scope,owner,key,value,updated_by,updated_at) VALUES(?,?,?,?,?,?,?,?)
ON CONFLICT(tenant,ext_id,scope,owner,key) DO UPDATE SET value=excluded.value, updated_by=excluded.updated_by, updated_at=excluded.updated_at`,
					p.TenantID, extID, c.pr.Scope, c.owner, c.pr.Key, string(c.raw), p.UserID, now)
			}
			if err != nil {
				return nil, err
			}
		}
		// two budgets (R175-05): what administrators write (tenant and datasource scope) shares one cap; what a person writes is capped per person
		// R176-05: only the budget of a scope this request adds to is checked (a reset only frees room), so a person over their own cap after a limit
		// change can still change a tenant value, and an administrator whose shared values are over the cap can still change their own.
		var writesShared, writesOwn bool
		for _, c := range changes {
			if c.raw != nil {
				if c.pr.Scope == "user" {
					writesOwn = true
				} else {
					writesShared = true
				}
			}
		}
		var shared, own int
		if writesShared {
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(LENGTH(value)+LENGTH(key)+LENGTH(owner)),0) FROM ext_setting WHERE tenant=? AND ext_id=? AND scope != 'user'`, p.TenantID, extID).Scan(&shared); err != nil {
				return nil, err
			}
		}
		if writesOwn {
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(LENGTH(value)+LENGTH(key)+LENGTH(owner)),0) FROM ext_setting WHERE tenant=? AND ext_id=? AND scope = 'user' AND owner=?`, p.TenantID, extID, p.UserID).Scan(&own); err != nil {
				return nil, err
			}
		}
		if (writesShared && shared > s.o.MaxBytes) || (writesOwn && own > s.o.MaxOwnerBytes) {
			s.audit(ctx, p, extID, "denied", map[string]any{"why": "too_large"})
			return nil, apierr.Conflict("ext_settings_too_large", "this extension's settings would be larger than the workspace allows", "Reset settings you no longer need.")
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		s.audit(ctx, p, extID, "ok", map[string]any{"set": set, "reset": reset, "datasource": req.Datasource}) // names only, never values
	}
	return s.Get(ctx, extID, req.Datasource)
}

// EraseUser deletes the user scope values of a removed person (the erasure hook).
func (s *Service) EraseUser(ctx context.Context, tenantID, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM ext_setting WHERE tenant=? AND scope='user' AND owner=?`, tenantID, userID)
	return err
}

// CountUser counts what EraseUser would delete.
func (s *Service) CountUser(ctx context.Context, tenantID, userID string) (map[string]int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ext_setting WHERE tenant=? AND scope='user' AND owner=?`, tenantID, userID).Scan(&n); err != nil {
		return nil, err
	}
	return map[string]int{"extension settings": n}, nil
}

// noCredential refuses text that has the shape of a credential: settings are plain values, credentials belong to the credential store.
func noCredential(v any) error {
	var texts []string
	switch x := v.(type) {
	case string:
		texts = []string{x}
	case []any:
		for _, e := range x {
			if t, ok := e.(string); ok {
				texts = append(texts, t)
			}
		}
	}
	for _, t := range texts {
		if redact.Credentials(t) != t {
			return errors.New("looks like a credential; settings are stored as plain values, use the credential store for secrets")
		}
	}
	return nil
}

// safeKey shortens an unknown key for an error path.
func safeKey(k string) string {
	if len(k) > 40 {
		return k[:40] + "..."
	}
	return k
}

// Module serves getExtSettings and putExtSettings (api/openapi.yaml, area G9).
func (s *Service) Module() httpapi.Module {
	return httpapi.Module{Name: "extsettings", Handlers: map[string]httpapi.Handler{
		"getExtSettings": func(ctx context.Context, r *httpapi.Request) (any, error) {
			out, err := s.Get(ctx, r.Path["extId"], r.Query.Get("datasource"))
			return out, mapErr(err)
		},
		"putExtSettings": func(ctx context.Context, r *httpapi.Request) (any, error) {
			out, err := s.Put(ctx, r.Path["extId"], r.Body, r.DryRun)
			return out, mapErr(err)
		},
	}}
}

func mapErr(err error) error {
	if err == nil {
		return nil
	}
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return err
	}
	return apierr.Internal()
}
