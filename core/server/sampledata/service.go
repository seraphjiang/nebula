// Package sampledata is the server side of the sample data extension (nebula.sample-data): the API that lets an
// admin install, refresh and remove OpenTelemetry example data in a datasource they select. The data and the
// writers are in core/sampledata; this package adds what a server needs around them: admin and confirmation
// checks, credential resolution from the vault (never from the request), tracking of exactly what was created in
// the module database, background jobs with progress, audit and per tenant isolation. See docs/SAMPLE-DATA.md.
package sampledata

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/sampledata"
	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// Configuration keys.
const (
	KeyEnabled    = "sampledata.enabled"
	KeyJobTimeout = "sampledata.job_timeout"
)

var migrations = []string{
	`CREATE TABLE installs (
		tenant TEXT NOT NULL, id TEXT NOT NULL, datasource_id TEXT NOT NULL, datasource_name TEXT NOT NULL, type TEXT NOT NULL,
		state TEXT NOT NULL,            -- installing, installed, failed, removing, remove_failed
		signals TEXT NOT NULL, options TEXT NOT NULL, preset TEXT NOT NULL, mode TEXT NOT NULL, seed INTEGER NOT NULL,
		write_datasource_id TEXT NOT NULL DEFAULT '',
		targets TEXT NOT NULL DEFAULT '[]',   -- exactly what was created: removal deletes these and nothing else
		rows INTEGER NOT NULL DEFAULT 0, win_from TEXT NOT NULL DEFAULT '', win_to TEXT NOT NULL DEFAULT '',
		stage TEXT NOT NULL DEFAULT '', done INTEGER NOT NULL DEFAULT 0, total INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '',
		actor TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
		PRIMARY KEY (tenant, id), UNIQUE (tenant, datasource_id))`,
}

// Datasources is the part of the datasource service this module needs.
type Datasources interface {
	Resolve(ctx context.Context, id string) (*datasource.Resolved, error)
}

// Auditor records audit entries (the audit log, or nil).
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Options configure the service.
type Options struct {
	Datasources Datasources
	Audit       Auditor
	Log         *slog.Logger
	// Enabled and JobTimeout follow the configuration (hot). Nil means enabled and 15 minutes.
	Enabled    func(ctx context.Context) bool
	JobTimeout func(ctx context.Context) time.Duration
	// Now is replaceable for tests.
	Now func() time.Time
}

// Service tracks installs and runs jobs.
type Service struct {
	db  *sql.DB
	o   Options
	log *slog.Logger
	wg  sync.WaitGroup
}

// Open opens <dir>/sampledata.db (memory for an empty dir). Jobs that were running when the process stopped are
// marked failed (the data they wrote is tracked, so a new install or a removal cleans up).
func Open(dir string, o Options) (*Service, error) {
	db, err := store.OpenModuleDB(dir, "sampledata", migrations)
	if err != nil {
		return nil, err
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	s := &Service{db: db, o: o, log: o.Log}
	now := o.Now().UTC().Format(time.RFC3339)
	_, err = db.Exec(`UPDATE installs SET state = CASE state WHEN 'installing' THEN 'failed' ELSE 'remove_failed' END,
		error = 'interrupted by a server restart; run install again or remove', updated_at = ? WHERE state IN ('installing','removing')`, now)
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close waits for running jobs and closes the database.
func (s *Service) Close() error {
	s.wg.Wait()
	return s.db.Close()
}

// Wait blocks until all background jobs finished (tests).
func (s *Service) Wait() { s.wg.Wait() }

// ---- model ----

// Install is the status of one datasource's sample data.
type Install struct {
	ID                string              `json:"id"`
	DatasourceID      string              `json:"datasourceId"`
	DatasourceName    string              `json:"datasourceName"`
	Type              string              `json:"type"`
	State             string              `json:"state"`
	Datasets          []string            `json:"datasets"`
	Preset            string              `json:"preset"`
	Mode              string              `json:"mode"`
	Seed              int64               `json:"seed"`
	Options           map[string]string   `json:"options"`
	WriteDatasourceID string              `json:"writeDatasourceId,omitempty"`
	Targets           []sampledata.Target `json:"targets"`
	Rows              int64               `json:"rows"`
	From              string              `json:"from,omitempty"`
	To                string              `json:"to,omitempty"`
	Progress          Progress            `json:"progress"`
	Error             string              `json:"error,omitempty"`
	// Signing is "region, service" of a SigV4 datasource the data was written through (X25.p26-5), so a wrong region or service is seen.
	Signing     string `json:"signing,omitempty"`
	InstalledBy string `json:"installedBy"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
}

// Progress of the running or last job.
type Progress struct {
	Stage string `json:"stage"`
	Done  int64  `json:"done"`
	Total int64  `json:"total"`
}

const cols = `id, datasource_id, datasource_name, type, state, signals, options, preset, mode, seed, write_datasource_id, targets, rows, win_from, win_to, stage, done, total, error, actor, created_at, updated_at`

func scan(r interface{ Scan(...any) error }) (*Install, error) {
	var in Install
	var sig, opt, tg string
	if err := r.Scan(&in.ID, &in.DatasourceID, &in.DatasourceName, &in.Type, &in.State, &sig, &opt, &in.Preset, &in.Mode, &in.Seed, &in.WriteDatasourceID, &tg,
		&in.Rows, &in.From, &in.To, &in.Progress.Stage, &in.Progress.Done, &in.Progress.Total, &in.Error, &in.InstalledBy, &in.CreatedAt, &in.UpdatedAt); err != nil {
		return nil, err
	}
	json.Unmarshal([]byte(sig), &in.Datasets)
	json.Unmarshal([]byte(opt), &in.Options)
	json.Unmarshal([]byte(tg), &in.Targets)
	if in.Targets == nil {
		in.Targets = []sampledata.Target{}
	}
	return &in, nil
}

func (s *Service) principal(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return p, apierr.Unauthorized("missing or invalid credentials")
	}
	return p, nil
}

// admin requires the admin scope on the credential (the operation spec requires it too; this is the handler side).
func (s *Service) admin(ctx context.Context) (tenant.Principal, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return p, err
	}
	if !p.HasScope("admin") {
		return p, apierr.Forbidden("insufficient_scope", "installing sample data needs the admin scope", "Ask an admin to do this.")
	}
	if s.o.Enabled != nil && !s.o.Enabled(ctx) {
		return p, apierr.Forbidden("sample_data_disabled", "sample data is switched off by the operator", "Set "+KeyEnabled+" to true to allow it.")
	}
	return p, nil
}

// Status lists the installs of the caller's tenant.
func (s *Service) Status(ctx context.Context, datasourceID string) ([]Install, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return nil, err
	}
	q := `SELECT ` + cols + ` FROM installs WHERE tenant = ?`
	args := []any{p.TenantID}
	if datasourceID != "" {
		q += ` AND datasource_id = ?`
		args = append(args, datasourceID)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY datasource_name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Install{}
	for rows.Next() {
		in, err := scan(rows)
		if err != nil {
			return nil, err
		}
		in.Signing = s.signing(ctx, in)
		out = append(out, *in)
	}
	return out, rows.Err()
}

// signing names the region and service a SigV4 install is signed for: those of the write datasource when one was used, else of the source itself.
// It reads the stored configuration only (never a secret) and is empty for any other authentication or when the datasource is gone.
func (s *Service) signing(ctx context.Context, in *Install) string {
	if in.Type != "opensearch" || s.o.Datasources == nil {
		return ""
	}
	id := in.DatasourceID
	if in.WriteDatasourceID != "" {
		id = in.WriteDatasourceID
	}
	r, err := s.o.Datasources.Resolve(ctx, id)
	if err != nil || r == nil {
		return ""
	}
	var c struct{ AuthType, Region, Service string }
	if json.Unmarshal(r.Config, &c) != nil || c.AuthType != "sigv4" || c.Region == "" {
		return ""
	}
	if c.Service == "" {
		c.Service = "es"
	}
	return c.Region + ", " + c.Service
}

func (s *Service) byDatasource(ctx context.Context, tn, dsID string) (*Install, error) {
	in, err := scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM installs WHERE tenant = ? AND datasource_id = ?`, tn, dsID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return in, err
}

func (s *Service) audit(ctx context.Context, action, target, outcome string, detail map[string]any) {
	if s.o.Audit == nil {
		return
	}
	if err := s.o.Audit.Record(ctx, audit.Entry{Action: action, Target: target, Outcome: outcome, Detail: detail}); err != nil {
		s.log.Warn("sampledata audit failed", "err", err)
	}
}

// ---- requests ----

// Request is the body of plan and install.
type Request struct {
	DatasourceID      string            `json:"datasourceId"`
	Datasets          []string          `json:"datasets"`
	Preset            string            `json:"preset"`
	Mode              string            `json:"mode"`
	Seed              int64             `json:"seed"`
	Options           map[string]string `json:"options"`
	WriteDatasourceID string            `json:"writeDatasourceId"`
	Confirm           bool              `json:"confirm"`
}

type prepared struct {
	res   *datasource.Resolved
	sink  sampledata.Sink
	spec  sampledata.Spec
	write string
}

func (s *Service) connFor(ctx context.Context, r *datasource.Resolved, writeID string) (sampledata.Conn, error) {
	base, err := sampledata.ConnFromDatasource(r.Type, r.Config, r.Secrets)
	if err != nil {
		return base, apierr.Validation(err.Error(), "Pick an OpenSearch, ClickHouse or Prometheus datasource that is reachable for Nebula.")
	}
	if base.Precheck != nil { // the operator gates of the server's own AWS identity, before any request is built
		if err := base.Precheck(ctx); err != nil {
			return base, apierr.Validation(err.Error(), "")
		}
	}
	if writeID == "" || writeID == r.ID {
		return base, nil
	}
	w, err := s.o.Datasources.Resolve(ctx, writeID)
	if err != nil {
		return base, err
	}
	wc, err := sampledata.ConnFromDatasource(w.Type, w.Config, w.Secrets)
	if err != nil {
		return base, apierr.Validation("write datasource: "+err.Error(), "")
	}
	if wc.Precheck != nil {
		if err := wc.Precheck(ctx); err != nil {
			return base, apierr.Validation("write datasource: "+err.Error(), "")
		}
	}
	if w.Type != r.Type || !sampledata.SameEndpoint(base, wc) {
		return base, apierr.New(http.StatusUnprocessableEntity, "write_datasource_mismatch",
			"the write datasource must be of the same type and point at the same endpoint as the target datasource",
			"It may only change who writes, never where. Create a datasource with the write credential and the same URL.")
	}
	return wc, nil
}

func (s *Service) prepare(ctx context.Context, rq Request) (*prepared, error) {
	if rq.DatasourceID == "" {
		return nil, apierr.Validation("datasourceId is required", "Choose the datasource the sample data goes to.")
	}
	res, err := s.o.Datasources.Resolve(ctx, rq.DatasourceID)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(sampledata.Kinds(), res.Type) {
		return nil, apierr.Validation("datasources of type "+res.Type+" cannot receive sample data", "Supported types: "+strings.Join(sampledata.Kinds(), ", ")+".")
	}
	conn, err := s.connFor(ctx, res, rq.WriteDatasourceID)
	if err != nil {
		return nil, err
	}
	sink, err := sampledata.NewSink(res.Type, conn)
	if err != nil {
		return nil, apierr.Validation(err.Error(), "")
	}
	var sig []sampledata.Signal
	for _, d := range rq.Datasets {
		g := sampledata.Signal(d)
		if !g.Valid() {
			return nil, apierr.Validation("unknown dataset "+d, "Use logs, traces or metrics.")
		}
		sig = append(sig, g)
	}
	if len(sig) == 0 {
		return nil, apierr.Validation("select at least one dataset", "Use logs, traces or metrics.")
	}
	if rq.Preset == "" {
		rq.Preset = "small"
	}
	sp := sampledata.Spec{Signals: sig, Options: rq.Options, Preset: rq.Preset, Mode: rq.Mode, Seed: rq.Seed, Now: s.o.Now()}
	if _, _, err := sp.Build(); err != nil {
		return nil, apierr.Validation(err.Error(), "")
	}
	if sp, err = sp.Resolved(); err != nil {
		return nil, apierr.Validation(err.Error(), "")
	}
	if _, err := sink.Targets(sig, rq.Options); err != nil {
		return nil, apierr.Validation(err.Error(), "Options: "+optionHelp(sink))
	}
	return &prepared{res: res, sink: sink, spec: sp, write: rq.WriteDatasourceID}, nil
}

func optionHelp(s sampledata.Sink) string {
	var b []string
	for _, o := range s.Options() {
		b = append(b, o.Name+" ("+o.Description+")")
	}
	return strings.Join(b, "; ")
}

// Plan says what an install would create, without writing.
func (s *Service) Plan(ctx context.Context, rq Request) (*sampledata.Plan, error) {
	if _, err := s.admin(ctx); err != nil {
		return nil, err
	}
	pr, err := s.prepare(ctx, rq)
	if err != nil {
		return nil, err
	}
	pl, err := sampledata.BuildPlan(ctx, pr.sink, pr.spec)
	if err != nil {
		return nil, s.mapErr(err)
	}
	return pl, nil
}

func (s *Service) mapErr(err error) error {
	var ae *apierr.Error
	var he *sampledata.HTTPError
	switch {
	case errors.As(err, &ae):
		return ae
	case errors.Is(err, sampledata.ErrCollision):
		return apierr.Conflict("sample_data_collision", err.Error(), "Choose another namespace or database name. Nebula never changes data that is not sample data.")
	case errors.Is(err, sampledata.ErrUnsupported):
		return apierr.New(http.StatusUnprocessableEntity, "sample_data_unsupported", err.Error(), "Use the export operation to get the series as a file.")
	case errors.As(err, &he) && (he.Status == 401 || he.Status == 403):
		return apierr.New(http.StatusBadGateway, "sample_data_write_denied", err.Error(), "Pass writeDatasourceId: a datasource with the same URL and a credential that may write.")
	case errors.As(err, &he) && he.Status == 404:
		// X25.p25-1: the shared plain-sentence rules turn any "404" or "not found" into "That item could not be found. It may have been removed.", which
		// says nothing about what was being done; name the step and the likely cause in words those rules leave alone
		return apierr.New(http.StatusBadGateway, "sample_data_target_missing", stepName(he)+" failed: the store says the index or collection does not exist.",
			"Check the collection or index name in the datasource address, and that a data access policy lets the signing identity create indexes in it.")
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return apierr.New(http.StatusGatewayTimeout, "sample_data_timeout", "the datastore did not answer in time", "")
	}
	return apierr.New(http.StatusBadGateway, "sample_data_failed", err.Error(), "Check the datasource with Test connection.")
}

// stepName says what the writer was doing when the store refused, from the step word the sinks put in front of the index or table name.
func stepName(he *sampledata.HTTPError) string {
	verb, name, _ := strings.Cut(he.What, " ")
	what := map[string]string{"create": "creating the index", "inspect": "reading the index", "bulk": "writing documents to the index", "reset": "removing the old index",
		"delete": "removing the index", "count": "counting the documents of the index"}[verb]
	if what == "" {
		return "a sample data step (" + he.What + ")"
	}
	if name != "" {
		what += " " + name
	}
	return what
}

// failText is what an install or removal that failed shows in its status: the plain message of the mapped error, without the code word in front.
func (s *Service) failText(err error) string {
	if ae, ok := s.mapErr(err).(*apierr.Error); ok {
		return ae.Message
	}
	return err.Error()
}

func newID() string { return fmt.Sprintf("sd_%d", time.Now().UnixNano()) }

func (s *Service) timeout(ctx context.Context) time.Duration {
	if s.o.JobTimeout != nil {
		if d := s.o.JobTimeout(ctx); d > 0 {
			return d
		}
	}
	return 15 * time.Minute
}

// Install creates or refreshes the sample data and starts the job. It answers at once with the install in state
// installing (or the running one, when the same install is already in progress).
func (s *Service) Install(ctx context.Context, rq Request) (*Install, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	if !rq.Confirm {
		return nil, apierr.New(http.StatusUnprocessableEntity, "confirmation_required",
			"installing writes data into the selected datasource; send confirm: true to proceed",
			"Call plan first and show the targets to the person who decides.")
	}
	pr, err := s.prepare(ctx, rq)
	if err != nil {
		return nil, err
	}
	// Refuse before anything is written when a target collides or the store cannot take the data.
	pl, err := sampledata.BuildPlan(ctx, pr.sink, pr.spec)
	if err != nil {
		return nil, s.mapErr(err)
	}
	for _, t := range pl.Targets {
		if t.Action == "refuse" {
			s.audit(ctx, "sampledata.install", rq.DatasourceID, "denied", map[string]any{"reason": "collision", "target": t.Name})
			return nil, s.mapErr(fmt.Errorf("%w: %s", sampledata.ErrCollision, t.Name))
		}
	}
	if pl.Blocked {
		return nil, s.mapErr(fmt.Errorf("%w: %s", sampledata.ErrUnsupported, strings.Join(pl.Warnings, "; ")))
	}
	use, _ := sampledata.Effective(pr.sink, pr.spec.Signals)
	sigs := make([]string, len(use))
	for i, g := range use {
		sigs[i] = string(g)
	}
	opts, _ := sampledata.ResolveOptions(pr.sink.Options(), rq.Options)
	prev, err := s.byDatasource(ctx, p.TenantID, pr.res.ID)
	if err != nil {
		return nil, err
	}
	if prev != nil && (prev.State == "installing" || prev.State == "removing") {
		return prev, nil // idempotent: the job is already running
	}
	now := s.o.Now().UTC().Format(time.RFC3339)
	sj, _ := json.Marshal(sigs)
	oj, _ := json.Marshal(opts)
	id := newID()
	if prev != nil {
		id = prev.ID
		_, err = s.db.ExecContext(ctx, `UPDATE installs SET state='installing', datasource_name=?, signals=?, options=?, preset=?, mode=?, seed=?, write_datasource_id=?, stage='prepare', done=0, total=0, error='', actor=?, updated_at=? WHERE tenant=? AND id=?`,
			pr.res.Name, string(sj), string(oj), pr.spec.Preset, pr.spec.Mode, pr.spec.Seed, pr.write, p.UserID, now, p.TenantID, id)
	} else {
		_, err = s.db.ExecContext(ctx, `INSERT INTO installs(tenant,id,datasource_id,datasource_name,type,state,signals,options,preset,mode,seed,write_datasource_id,stage,actor,created_at,updated_at)
			VALUES(?,?,?,?,?,'installing',?,?,?,?,?,?,'prepare',?,?,?)`, p.TenantID, id, pr.res.ID, pr.res.Name, pr.res.Type, string(sj), string(oj), pr.spec.Preset, pr.spec.Mode, pr.spec.Seed, pr.write, p.UserID, now, now)
	}
	if err != nil {
		return nil, err
	}
	s.audit(ctx, "sampledata.install", rq.DatasourceID, "ok", map[string]any{"datasets": sigs, "preset": pr.spec.Preset, "mode": pr.spec.Mode, "seed": pr.spec.Seed, "targets": len(pl.Targets), "refresh": prev != nil})
	jctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.timeout(ctx))
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		s.runInstall(jctx, p.TenantID, id, prev, pr)
	}()
	return s.get(ctx, p.TenantID, id)
}

func (s *Service) get(ctx context.Context, tn, id string) (*Install, error) {
	return scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM installs WHERE tenant=? AND id=?`, tn, id))
}

func (s *Service) runInstall(ctx context.Context, tn, id string, prev *Install, pr *prepared) {
	fail := func(err error) {
		msg := s.failText(err)
		s.db.Exec(`UPDATE installs SET state='failed', error=?, updated_at=? WHERE tenant=? AND id=?`, msg, s.o.Now().UTC().Format(time.RFC3339), tn, id)
		s.audit(ctx, "sampledata.install.finish", pr.res.ID, "failed", map[string]any{"error": msg})
	}
	// Targets of an earlier install that the new one no longer wants are removed first (they are tracked, ours).
	if prev != nil && len(prev.Targets) > 0 {
		use, _ := sampledata.Effective(pr.sink, pr.spec.Signals)
		want, _ := pr.sink.Targets(use, pr.spec.Options)
		var stale []sampledata.Target
		for _, t := range prev.Targets {
			if !slices.ContainsFunc(want, func(w sampledata.Target) bool { return w.Name == t.Name }) {
				stale = append(stale, t)
			}
		}
		if err := sampledata.RemoveTargets(ctx, pr.sink, stale); err != nil {
			fail(fmt.Errorf("removing targets of the earlier install: %w", err))
			return
		}
	}
	var last time.Time
	res, err := sampledata.Run(ctx, pr.sink, pr.spec, func(p sampledata.Progress) {
		if p.Stage == "write" && time.Since(last) < 300*time.Millisecond {
			return
		}
		last = time.Now()
		s.db.Exec(`UPDATE installs SET stage=?, done=?, total=? WHERE tenant=? AND id=?`, p.Stage, p.Done, p.Total, tn, id)
	})
	if res != nil && len(res.Targets) > 0 {
		// Record what exists even after a failure, so removal can clean up a half finished run.
		ts := make([]sampledata.Target, len(res.Targets))
		for i, t := range res.Targets {
			ts[i] = t.Target
		}
		tj, _ := json.Marshal(ts)
		s.db.Exec(`UPDATE installs SET targets=? WHERE tenant=? AND id=?`, string(tj), tn, id)
	}
	if err != nil {
		fail(err)
		return
	}
	s.db.Exec(`UPDATE installs SET state='installed', error='', stage='done', rows=?, done=total, win_from=?, win_to=?, updated_at=? WHERE tenant=? AND id=?`,
		res.Rows, res.From.UTC().Format(time.RFC3339), res.To.UTC().Format(time.RFC3339), s.o.Now().UTC().Format(time.RFC3339), tn, id)
	s.audit(ctx, "sampledata.install.finish", pr.res.ID, "ok", map[string]any{"rows": res.Rows, "seed": res.Seed})
}

// RemoveRequest is the body of remove.
type RemoveRequest struct {
	DatasourceID string `json:"datasourceId"`
	Confirm      bool   `json:"confirm"`
	// Forget stops tracking the install without deleting anything. For a store that cannot delete (Prometheus
	// without its admin API): the data stays and expires with the retention.
	Forget bool `json:"forget"`
}

// Remove deletes exactly the tracked targets, in a background job.
func (s *Service) Remove(ctx context.Context, rq RemoveRequest, dryRun bool) (*Install, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	in, err := s.byDatasource(ctx, p.TenantID, rq.DatasourceID)
	if err != nil {
		return nil, err
	}
	if in == nil {
		return nil, apierr.NotFound("no sample data is installed in this datasource", "Call status to see installs.")
	}
	if dryRun {
		return in, nil
	}
	if !rq.Confirm {
		return nil, apierr.New(http.StatusUnprocessableEntity, "confirmation_required",
			"removing deletes the sample indices or tables listed in the install; send confirm: true to proceed",
			"Call remove with dryRun=true to see what would be deleted.")
	}
	if in.State == "removing" || in.State == "installing" {
		return in, nil
	}
	if rq.Forget {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM installs WHERE tenant=? AND id=?`, p.TenantID, in.ID); err != nil {
			return nil, err
		}
		s.audit(ctx, "sampledata.forget", in.DatasourceID, "ok", map[string]any{"targets": len(in.Targets)})
		in.State = "forgotten"
		return in, nil
	}
	res, err := s.o.Datasources.Resolve(ctx, in.DatasourceID)
	if err != nil {
		return nil, err
	}
	conn, err := s.connFor(ctx, res, in.WriteDatasourceID)
	if err != nil {
		return nil, err
	}
	sink, err := sampledata.NewSink(res.Type, conn)
	if err != nil {
		return nil, apierr.Validation(err.Error(), "")
	}
	now := s.o.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.ExecContext(ctx, `UPDATE installs SET state='removing', stage='remove', error='', updated_at=? WHERE tenant=? AND id=?`, now, p.TenantID, in.ID); err != nil {
		return nil, err
	}
	s.audit(ctx, "sampledata.remove", in.DatasourceID, "ok", map[string]any{"targets": len(in.Targets)})
	jctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.timeout(ctx))
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		if err := sampledata.RemoveTargets(jctx, sink, in.Targets); err != nil {
			msg := s.failText(err)
			s.db.Exec(`UPDATE installs SET state='remove_failed', error=?, updated_at=? WHERE tenant=? AND id=?`, msg, s.o.Now().UTC().Format(time.RFC3339), p.TenantID, in.ID)
			s.audit(jctx, "sampledata.remove.finish", in.DatasourceID, "failed", map[string]any{"error": msg})
			return
		}
		s.db.Exec(`DELETE FROM installs WHERE tenant=? AND id=?`, p.TenantID, in.ID)
		s.audit(jctx, "sampledata.remove.finish", in.DatasourceID, "ok", map[string]any{"targets": len(in.Targets)})
	}()
	in.State, in.Progress.Stage = "removing", "remove"
	return in, nil
}

// Module serves the sampledata operations.
func (s *Service) Module() httpapi.Module {
	return httpapi.Module{Name: "sampledata", Handlers: map[string]httpapi.Handler{
		"sampledataDatasets": func(ctx context.Context, r *httpapi.Request) (any, error) {
			if _, err := s.principal(ctx); err != nil {
				return nil, err
			}
			return catalog(), nil
		},
		"sampledataPlan": func(ctx context.Context, r *httpapi.Request) (any, error) {
			rq, err := decode[Request](r.Body)
			if err != nil {
				return nil, err
			}
			return s.Plan(ctx, rq)
		},
		"sampledataInstall": func(ctx context.Context, r *httpapi.Request) (any, error) {
			rq, err := decode[Request](r.Body)
			if err != nil {
				return nil, err
			}
			if r.DryRun {
				return s.Plan(ctx, rq)
			}
			return s.Install(ctx, rq)
		},
		"sampledataStatus": func(ctx context.Context, r *httpapi.Request) (any, error) {
			if _, err := s.admin(ctx); err != nil {
				return nil, err
			}
			items, err := s.Status(ctx, r.Query.Get("datasourceId"))
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
		"sampledataRemove": func(ctx context.Context, r *httpapi.Request) (any, error) {
			rq, err := decode[RemoveRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.Remove(ctx, rq, r.DryRun)
		},
		"sampledataExport": func(ctx context.Context, r *httpapi.Request) (any, error) {
			if _, err := s.admin(ctx); err != nil {
				return nil, err
			}
			return exportFile(r.Query.Get("preset"), r.Query.Get("mode"), r.Query.Get("seed"), s.o.Now())
		},
	}}
}

func decode[T any](b json.RawMessage) (T, error) {
	var v T
	if len(b) == 0 {
		return v, apierr.Validation("a JSON body is required", "")
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return v, apierr.Validation("the request body does not match the schema", err.Error())
	}
	return v, nil
}
