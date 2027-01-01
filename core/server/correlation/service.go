package correlation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

var migrations = []string{`
CREATE TABLE correlation (
  tenant TEXT NOT NULL,
  name TEXT NOT NULL,
  def TEXT NOT NULL,            -- the validated Input as JSON
  updated_by TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL,
  PRIMARY KEY (tenant, name)
);
`}

// Migrations is exported for the frozen hash test.
func Migrations() []string { return migrations }

// Auditor records audit entries.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Options configure the service.
type Options struct {
	Audit Auditor
	Log   *slog.Logger
	Now   func() time.Time
	// MaxPerTenant overrides the cap on records per workspace (default MaxPerTenant); tests use a small one.
	MaxPerTenant int
}

// Service stores and serves the correlation records of every workspace, each only to its own.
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
	if o.MaxPerTenant <= 0 {
		o.MaxPerTenant = MaxPerTenant
	}
	db, err := store.OpenModuleDB(dir, "correlation", migrations)
	if err != nil {
		return nil, err
	}
	return &Service{o: o, db: db}, nil
}

// Close closes the database.
func (s *Service) Close() error { return s.db.Close() }

func (s *Service) audit(ctx context.Context, p tenant.Principal, action, name, outcome string, detail map[string]any) {
	if s.o.Audit == nil {
		return
	}
	e := audit.Entry{Action: action, Target: name, Outcome: outcome, Detail: detail, Tenant: p.TenantID, Actor: p.UserID}
	if err := s.o.Audit.Record(context.WithoutCancel(ctx), e); err != nil {
		s.o.Log.Warn("correlation: audit failed", "err", err)
	}
}

func principal(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok || p.TenantID == "" {
		return p, apierr.Unauthorized("missing credentials")
	}
	return p, nil
}

// List returns this workspace's records by name.
func (s *Service) List(ctx context.Context) ([]Record, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT name, def, updated_by, updated_at FROM correlation WHERE tenant = ? ORDER BY name`, p.TenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Record{}
	admin := p.HasScope("admin") // R175-05: who last changed a record is for the people who manage them, not for every reader
	for rows.Next() {
		var r Record
		var def string
		if err := rows.Scan(&r.Name, &def, &r.UpdatedBy, &r.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(def), &r.Input); err != nil {
			s.o.Log.Warn("correlation: unreadable stored record skipped", "name", r.Name)
			continue
		}
		if !admin {
			r.UpdatedBy = ""
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func issues(ps []Problem) []apierr.Detail {
	d := make([]apierr.Detail, 0, len(ps))
	for _, p := range ps {
		d = append(d, apierr.Detail{Path: p.Path, Issue: p.Issue})
	}
	return d
}

// Put validates and stores one record (dryRun: validates only). The count cap is checked in the same transaction as the write.
func (s *Service) Put(ctx context.Context, name string, body []byte, dryRun bool) (*Record, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	deny := func(why string, d ...apierr.Detail) error {
		target, detail := name, map[string]any{"issues": len(d), "why": why}
		if !ValidName(name) { // R175-05: a refused name is text nobody checked; the row holds a fixed word and the length, never the text
			target, detail["nameLength"] = "(invalid name)", len(name)
		}
		s.audit(ctx, p, "correlation.put", target, "denied", detail)
		return apierr.Validation("the correlation is invalid", "Fix the listed problems.", d...)
	}
	if !ValidName(name) {
		return nil, deny("name", apierr.Detail{Path: "name", Issue: "is lower case letters, digits and dashes, at most 64 characters"})
	}
	in, err := Decode(body)
	if err != nil {
		return nil, deny("shape", apierr.Detail{Issue: err.Error()})
	}
	if ps := in.Validate(); len(ps) > 0 {
		return nil, deny("validation", issues(ps)...)
	}
	rec := &Record{Name: name, Input: *in, UpdatedAt: s.o.Now().UTC().Format(time.RFC3339Nano), UpdatedBy: p.UserID}
	if dryRun {
		return rec, nil
	}
	def, _ := json.Marshal(in)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM correlation WHERE tenant = ? AND name = ?`, p.TenantID, name).Scan(&exists); err != nil {
		return nil, err
	}
	if exists == 0 {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM correlation WHERE tenant = ?`, p.TenantID).Scan(&n); err != nil {
			return nil, err
		}
		if n >= s.o.MaxPerTenant {
			s.audit(ctx, p, "correlation.put", name, "denied", map[string]any{"why": "too_many"})
			return nil, apierr.Conflict("too_many_correlations", "this workspace already has the most correlations it may hold", "Delete one you no longer need.")
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO correlation(tenant,name,def,updated_by,updated_at) VALUES(?,?,?,?,?)
ON CONFLICT(tenant,name) DO UPDATE SET def=excluded.def, updated_by=excluded.updated_by, updated_at=excluded.updated_at`, p.TenantID, name, string(def), p.UserID, rec.UpdatedAt); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.audit(ctx, p, "correlation.put", name, "ok", map[string]any{"source": in.Source.Field, "page": in.Target.Page, "replaced": exists > 0})
	return rec, nil
}

// Delete removes one record; it reports whether there was one.
func (s *Service) Delete(ctx context.Context, name string, dryRun bool) (bool, error) {
	p, err := principal(ctx)
	if err != nil {
		return false, err
	}
	if !ValidName(name) {
		return false, nil
	}
	if dryRun {
		var n int
		err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM correlation WHERE tenant = ? AND name = ?`, p.TenantID, name).Scan(&n)
		return n > 0, err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM correlation WHERE tenant = ? AND name = ?`, p.TenantID, name)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.audit(ctx, p, "correlation.delete", name, "ok", nil)
	}
	return n > 0, nil
}

// Module serves listCorrelations, putCorrelation and deleteCorrelation (api/openapi.yaml, area G8).
func (s *Service) Module() httpapi.Module {
	return httpapi.Module{Name: "correlation", Handlers: map[string]httpapi.Handler{
		"listCorrelations": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.List(ctx)
			if err != nil {
				return nil, mapErr(err)
			}
			return map[string]any{"items": items}, nil
		},
		"expandCorrelations": func(ctx context.Context, r *httpapi.Request) (any, error) {
			rows, err := s.Expand(ctx, r.Body)
			if err != nil {
				return nil, mapErr(err)
			}
			return map[string]any{"rows": rows}, nil
		},
		"putCorrelation": func(ctx context.Context, r *httpapi.Request) (any, error) {
			rec, err := s.Put(ctx, r.Path["name"], r.Body, r.DryRun)
			if err != nil {
				return nil, mapErr(err)
			}
			return rec, nil
		},
		"deleteCorrelation": func(ctx context.Context, r *httpapi.Request) (any, error) {
			ok, err := s.Delete(ctx, r.Path["name"], r.DryRun)
			if err != nil {
				return nil, mapErr(err)
			}
			if !ok {
				return nil, apierr.NotFound("this workspace has no correlation "+r.Path["name"], "GET /v1/correlations lists them.")
			}
			return nil, nil
		},
	}}
}

func mapErr(err error) error {
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return err
	}
	if errors.Is(err, context.Canceled) { // R182-03: the client left; a quiet close, not an internal error and a log line
		return apierr.New(499, "canceled", "the request was canceled", "")
	}
	if errors.Is(err, context.DeadlineExceeded) { // R184-02: the request ran out of time (also when wrapped): a plain 504, not an internal error and a log line
		return apierr.New(http.StatusGatewayTimeout, "timeout", "the request took too long", "Try again with fewer rows.")
	}
	return apierr.Internal()
}
