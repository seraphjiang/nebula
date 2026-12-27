// Package extkv is the per-user / per-tenant key-value storage behind ctx.storage in the SDK.
// Values are JSON documents. Rows are keyed by (tenant, extension, owner, key): the tenant and the owner (the
// calling user, or "" for tenant-wide data) always come from the authenticated principal, never from the request.
package extkv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// Configuration keys.
const (
	KeyMaxValueBytes = "extstorage.max_value_bytes"
	KeyMaxKeys       = "extstorage.max_keys"
)

func init() { Register(config.Default) }

// Register declares the storage limits as configuration keys.
func Register(r *config.Registry) {
	min1 := int64(1)
	r.Register(
		config.Key{Name: KeyMaxValueBytes, Type: config.Int, Default: 262144, Min: &min1, Hot: true, Env: "NEBULA_EXTSTORAGE_MAX_VALUE_BYTES",
			Description: "Largest JSON value one extension storage key may hold, in bytes."},
		config.Key{Name: KeyMaxKeys, Type: config.Int, Default: 2000, Min: &min1, Hot: true, Env: "NEBULA_EXTSTORAGE_MAX_KEYS",
			Description: "Most keys one extension may keep per owner (per user, or per tenant for the shared scope)."},
	)
}

var migrations = []string{
	`CREATE TABLE ext_kv (
		tenant     TEXT NOT NULL,
		ext        TEXT NOT NULL,
		owner      TEXT NOT NULL,
		key        TEXT NOT NULL,
		value      TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		PRIMARY KEY (tenant, ext, owner, key)
	)`,
	// S-003: a key is private to its extension unless the owner marks it shared. Rows written before this column existed
	// stay private, except the two documents the first-party search extension has always indexed (see transitionalShared).
	`ALTER TABLE ext_kv ADD COLUMN shared INTEGER NOT NULL DEFAULT 0`,
	`UPDATE ext_kv SET shared=1 WHERE (ext='nebula.dashboards' AND substr(key,1,11)='dashboards:') OR (ext='nebula.explore' AND substr(key,1,8)='queries:')`,
}

// transitionalShared lists keys of first-party extensions that count as shared without the owner saying so, because the
// shipped dashboards and explore extensions predate the shared flag and nebula.search reads them with kv:read. A new
// extension must pass shared:true instead; this table is closed (never extended) and goes away when those two do.
var transitionalShared = map[string]string{"nebula.dashboards": "dashboards:", "nebula.explore": "queries:"}

// Guard tells the storage API which extensions the calling tenant runs and what they were granted. It is how a
// cross-extension read is checked against kv:read:<id> on the server (S-003) instead of only in the SDK.
type Guard interface {
	// CallerGrants reports the permissions granted to extension id in the calling tenant and whether it is installed,
	// approved and loading for the calling user. ctx carries the principal.
	CallerGrants(ctx context.Context, id string) (granted []string, loaded bool)
}

// Auditor receives one entry per cross-extension read (allowed or refused).
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Limits are read per request so hot reloads apply.
type Limits func() (maxValueBytes, maxKeys int)

type Service struct {
	db     *sql.DB
	limits Limits
	guard  Guard
	audit  Auditor
}

// SetGuard turns on server-side caller checks for the HTTP API. Without a guard only the "direct call" rule applies.
func (s *Service) SetGuard(g Guard) { s.guard = g }

// SetAudit records cross-extension reads.
func (s *Service) SetAudit(a Auditor) { s.audit = a }

// Open opens <dir>/extkv.db (in memory for an empty dir). A nil limits means the defaults.
func Open(dir string, limits Limits) (*Service, error) {
	db, err := store.OpenModuleDB(dir, "extkv", migrations)
	if err != nil {
		return nil, err
	}
	if limits == nil {
		limits = func() (int, int) { return 262144, 2000 }
	}
	return &Service{db: db, limits: limits}, nil
}

func (s *Service) Close() error { return s.db.Close() }

// PurgeExt deletes everything an extension stored in a tenant (user and tenant scope). The extensions service calls it
// when the extension is uninstalled, so a later install of the same id starts empty.
func (s *Service) PurgeExt(ctx context.Context, tenantID, ext string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM ext_kv WHERE tenant=? AND ext=?`, tenantID, ext)
	return err
}

// Item is one stored document.
type Item struct {
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value"`
	UpdatedAt string          `json:"updatedAt"`
	Shared    bool            `json:"shared,omitempty"` // readable by extensions holding kv:read:<this extension>
}

var (
	errScope  = errors.New("scope must be user or tenant")
	errTooBig = errors.New("value too large")
	errFull   = errors.New("too many keys")
)

// owner resolves the row owner from the principal. Tenant-wide writes need the admin role or scope.
func owner(p tenant.Principal, scope string, write bool) (string, error) {
	switch scope {
	case "user":
		return "u:" + p.UserID, nil
	case "tenant":
		if write && !p.HasScope("admin") {
			return "", apierr.Forbidden("tenant_storage_admin_only", "only an admin may write tenant-wide extension storage", "Use scope user for personal data.")
		}
		return "t:", nil
	}
	return "", errScope
}

func (s *Service) Get(ctx context.Context, p tenant.Principal, ext, scope, key string) (*Item, error) {
	o, err := owner(p, scope, false)
	if err != nil {
		return nil, err
	}
	it := Item{Key: key}
	var v string
	err = s.db.QueryRowContext(ctx, `SELECT value, updated_at FROM ext_kv WHERE tenant=? AND ext=? AND owner=? AND key=?`, p.TenantID, ext, o, key).Scan(&v, &it.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	it.Value = json.RawMessage(v)
	return &it, err
}

func (s *Service) List(ctx context.Context, p tenant.Principal, ext, scope, prefix string, limit int) ([]Item, error) {
	o, err := owner(p, scope, false)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT key, value, updated_at FROM ext_kv WHERE tenant=? AND ext=? AND owner=? AND substr(key,1,?)=? ORDER BY key LIMIT ?`,
		p.TenantID, ext, o, len(prefix), prefix, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Item{}
	for rows.Next() {
		var it Item
		var v string
		if err := rows.Scan(&it.Key, &v, &it.UpdatedAt); err != nil {
			return nil, err
		}
		it.Value = json.RawMessage(v)
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, rows.Err()
}

func (s *Service) Put(ctx context.Context, p tenant.Principal, ext, scope, key string, value json.RawMessage) (*Item, error) {
	o, err := owner(p, scope, true)
	if err != nil {
		return nil, err
	}
	maxBytes, maxKeys := s.limits()
	if len(value) > maxBytes {
		return nil, fmt.Errorf("%w: %d bytes, limit %d", errTooBig, len(value), maxBytes)
	}
	var n int
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(key=?),0) FROM ext_kv WHERE tenant=? AND ext=? AND owner=?`, key, p.TenantID, ext, o).Scan(&n, &exists); err != nil {
		return nil, err
	}
	if exists == 0 && n >= maxKeys {
		return nil, fmt.Errorf("%w: limit %d", errFull, maxKeys)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = s.db.ExecContext(ctx, `INSERT INTO ext_kv(tenant,ext,owner,key,value,updated_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(tenant,ext,owner,key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, p.TenantID, ext, o, key, string(value), now)
	return &Item{Key: key, Value: value, UpdatedAt: now}, err
}

func (s *Service) Delete(ctx context.Context, p tenant.Principal, ext, scope, key string) error {
	o, err := owner(p, scope, true)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM ext_kv WHERE tenant=? AND ext=? AND owner=? AND key=?`, p.TenantID, ext, o, key)
	return err
}

func mapErr(err error) error {
	var ae *apierr.Error
	switch {
	case errors.As(err, &ae):
		return ae
	case errors.Is(err, errScope):
		return apierr.Validation(err.Error(), "Use user or tenant.")
	case errors.Is(err, errTooBig):
		return apierr.New(http.StatusRequestEntityTooLarge, "value_too_large", err.Error(), "Store less per key; the limit is the config key "+KeyMaxValueBytes+".")
	case errors.Is(err, errFull):
		return apierr.Conflict("too_many_keys", err.Error(), "Delete keys you no longer need; the limit is the config key "+KeyMaxKeys+".")
	}
	return apierr.Internal()
}

// Module serves the extStorage* operations.
func (s *Service) Module() httpapi.Module {
	who := func(ctx context.Context) (tenant.Principal, error) {
		p, ok := tenant.PrincipalFrom(ctx)
		if !ok {
			return p, apierr.Unauthorized("missing or invalid credentials")
		}
		return p, nil
	}
	return httpapi.Module{Name: "extkv", Handlers: map[string]httpapi.Handler{
		"extStorageList": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := who(ctx)
			if err != nil {
				return nil, err
			}
			limit := 200
			if v := r.Query.Get("limit"); v != "" {
				fmt.Sscanf(v, "%d", &limit)
				limit = max(1, min(limit, 1000))
			}
			items, err := s.List(ctx, p, r.Path["extId"], r.Path["scope"], r.Query.Get("prefix"), limit)
			if err != nil {
				return nil, mapErr(err)
			}
			return map[string]any{"items": items}, nil
		},
		"extStorageGet": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := who(ctx)
			if err != nil {
				return nil, err
			}
			it, err := s.Get(ctx, p, r.Path["extId"], r.Path["scope"], r.Path["key"])
			if err != nil {
				return nil, mapErr(err)
			}
			if it == nil {
				return nil, apierr.NotFound("no such key", "GET the list operation to see which keys exist.")
			}
			return it, nil
		},
		"extStoragePut": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := who(ctx)
			if err != nil {
				return nil, err
			}
			var body struct {
				Value json.RawMessage `json:"value"`
			}
			if err := json.Unmarshal(r.Body, &body); err != nil || len(body.Value) == 0 {
				return nil, apierr.Validation("the request body must be {\"value\": <json>}", "Send the document under the value key.")
			}
			if r.DryRun {
				if _, err := owner(p, r.Path["scope"], true); err != nil {
					return nil, mapErr(err)
				}
				return &Item{Key: r.Path["key"], Value: body.Value}, nil
			}
			it, err := s.Put(ctx, p, r.Path["extId"], r.Path["scope"], r.Path["key"], body.Value)
			if err != nil {
				return nil, mapErr(err)
			}
			return it, nil
		},
		"extStorageDelete": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := who(ctx)
			if err != nil {
				return nil, err
			}
			if r.DryRun {
				return nil, nil
			}
			if err := s.Delete(ctx, p, r.Path["extId"], r.Path["scope"], r.Path["key"]); err != nil {
				return nil, mapErr(err)
			}
			return nil, nil
		},
	}}
}
