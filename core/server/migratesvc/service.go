// Package migratesvc is the server side of the migration extension (nebula.migrate, M9.6): the API that lets an admin
// plan, run, pause, resume, cancel and verify a migration into OpenTelemetry storage and import queries and
// dashboards, with job records owned per tenant. The engine, the source and sink adapters, the translators and the
// importers are in core/migrate and are looked up through its registry (the four extension points of ADR 0001); this
// package adds what a server needs around them: tenant ownership, credentials from the vault only (R21-01), the
// network guard, background execution with progress, audit and redaction. See docs/MIGRATION.md.
package migratesvc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/extkv"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// Configuration keys.
const (
	KeyEnabled    = "migrate.enabled"
	KeyJobTimeout = "migrate.job_timeout"
)

// DashboardPrefix is the key prefix under which the dashboards extension keeps a user's dashboards (extensions/_shared/src/models.ts).
// The extension itself is never named here: DashboardsOwner resolves whoever provides the dashboards.importer point.
const DashboardPrefix = "dashboards:"

var migrations = []string{
	`CREATE TABLE jobs (
		tenant TEXT NOT NULL, id TEXT NOT NULL, name TEXT NOT NULL,
		state TEXT NOT NULL,   -- draft, planned, running, pausing, paused, cancelling, cancelled, completed, failed
		spec TEXT NOT NULL,    -- the request with credentials replaced by vault names
		plan TEXT NOT NULL DEFAULT '', progress TEXT NOT NULL DEFAULT '', result TEXT NOT NULL DEFAULT '',
		verify TEXT NOT NULL DEFAULT '', artifacts TEXT NOT NULL DEFAULT '{}', error TEXT NOT NULL DEFAULT '',
		actor TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
		PRIMARY KEY (tenant, id))`,
}

// Datasources is the part of the datasource service this module needs.
type Datasources interface {
	Resolve(ctx context.Context, id string) (*datasource.Resolved, error)
}

// Secrets is the tenant vault (datasource.Secrets is the same shape).
type Secrets interface {
	Put(ctx context.Context, name string, values map[string]string) error
	Get(ctx context.Context, name string) (map[string]string, error)
	Delete(ctx context.Context, name string) error
}

// KV is extension storage, used to save imported dashboards where the Dashboards extension reads them.
type KV interface {
	Get(ctx context.Context, p tenant.Principal, ext, scope, key string) (*extkv.Item, error)
	Put(ctx context.Context, p tenant.Principal, ext, scope, key string, value json.RawMessage) (*extkv.Item, error)
}

// Auditor records audit entries.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Options configure the service.
type Options struct {
	Registry    *migrate.Registry
	Datasources Datasources
	// Secrets is resolved lazily (the vault is built after some modules); nil refuses new connections with credentials.
	Secrets func() Secrets
	KV      func() KV
	// DashboardsOwner returns the id of the extension that owns the dashboards.importer point (the extension whose
	// user storage receives imported dashboards); nil or an error means saving is unavailable.
	DashboardsOwner func(ctx context.Context) (string, error)
	Audit           func() Auditor
	// VizTypes returns the visualization aliases and ids of the tenant's registry as alias (or id) to type id; the dashboard
	// importers map source types through it (X28.8). nil: the importers' built-in table.
	VizTypes func(ctx context.Context) (map[string]string, error)
	// HTTP returns the connector grade client (netguard) restricted to a job's own narrowing list.
	HTTP func(narrow []string) (*http.Client, error)
	// CheckpointDir is the server owned directory of checkpoint files (the empty string uses a temp directory).
	CheckpointDir string
	Log           *slog.Logger
	Enabled       func(ctx context.Context) bool
	JobTimeout    func(ctx context.Context) time.Duration
	Now           func() time.Time
	// Backoff of failing tasks (tests).
	Backoff time.Duration
}

// Service owns the job records.
type Service struct {
	db  *sql.DB
	o   Options
	log *slog.Logger
	wg  sync.WaitGroup
	mu  sync.Mutex
	run map[string]*running
}

type running struct {
	cancel context.CancelFunc
	reason string // "" (finished or failed), "pause" or "cancel"
}

// Open opens <dir>/migrate.db (memory for an empty dir). Jobs that were running when the process stopped become
// paused: their checkpoint is intact and Resume continues them.
func Open(dir string, o Options) (*Service, error) {
	db, err := store.OpenModuleDB(dir, "migrate", migrations)
	if err != nil {
		return nil, err
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Registry == nil {
		o.Registry = migrate.Default
	}
	if o.CheckpointDir == "" {
		if dir != "" {
			o.CheckpointDir = filepath.Join(dir, "migrate-checkpoints")
		} else if o.CheckpointDir, err = os.MkdirTemp("", "nebula-migrate-"); err != nil {
			db.Close()
			return nil, err
		}
	}
	if err := os.MkdirAll(o.CheckpointDir, 0o700); err != nil {
		db.Close()
		return nil, err
	}
	s := &Service{db: db, o: o, log: o.Log, run: map[string]*running{}}
	_, err = db.Exec(`UPDATE jobs SET state='paused', error='interrupted by a server restart; resume continues from the checkpoint', updated_at=?
		WHERE state IN ('running','pausing','cancelling')`, o.Now().UTC().Format(time.RFC3339))
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close waits for running jobs (they are cancelled first) and closes the database.
func (s *Service) Close() error {
	s.mu.Lock()
	for _, r := range s.run {
		if r.reason == "" {
			r.reason = "pause"
		}
		r.cancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
	return s.db.Close()
}

// Wait blocks until all background jobs finished (tests).
func (s *Service) Wait() { s.wg.Wait() }

// ---- model ----

// Verify is the verification state of a job.
type Verify struct {
	State  string                `json:"state"` // running, done, failed
	At     string                `json:"at,omitempty"`
	Sample int                   `json:"sample,omitempty"`
	Report *migrate.VerifyReport `json:"report,omitempty"`
	Error  string                `json:"error,omitempty"`
}

// QueryArtifact is one translated query kept with the job.
type QueryArtifact struct {
	From   string         `json:"from"`
	To     string         `json:"to"`
	Text   string         `json:"text"`
	Result string         `json:"result"`
	Status string         `json:"status"`
	Report migrate.Report `json:"report"`
}

// DashboardArtifact is one dashboard import kept with the job.
type DashboardArtifact struct {
	Importer string         `json:"importer"`
	Title    string         `json:"title"`
	Saved    bool           `json:"saved"`
	ID       string         `json:"id,omitempty"`
	Panels   int            `json:"panels"`
	Skipped  int            `json:"skipped"`
	Status   string         `json:"status"`
	Report   migrate.Report `json:"report"`
}

// Artifacts are the query and dashboard conversions of a job.
type Artifacts struct {
	Queries    []QueryArtifact     `json:"queries"`
	Dashboards []DashboardArtifact `json:"dashboards"`
}

// Job is a job record as the API shows it. It never contains a credential.
type Job struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	State     string            `json:"state"`
	Spec      JobRequest        `json:"spec"`
	Plan      *migrate.Plan     `json:"plan,omitempty"`
	Progress  *migrate.Progress `json:"progress,omitempty"`
	Result    *migrate.Result   `json:"result,omitempty"`
	Verify    *Verify           `json:"verify,omitempty"`
	Artifacts Artifacts         `json:"artifacts"`
	Error     string            `json:"error,omitempty"`
	CreatedBy string            `json:"createdBy"`
	CreatedAt string            `json:"createdAt"`
	UpdatedAt string            `json:"updatedAt"`
}

const cols = `id, name, state, spec, plan, progress, result, verify, artifacts, error, actor, created_at, updated_at`

func scan(r interface{ Scan(...any) error }) (*Job, error) {
	var j Job
	var spec, plan, prog, res, ver, art string
	if err := r.Scan(&j.ID, &j.Name, &j.State, &spec, &plan, &prog, &res, &ver, &art, &j.Error, &j.CreatedBy, &j.CreatedAt, &j.UpdatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(spec), &j.Spec)
	if plan != "" {
		j.Plan = new(migrate.Plan)
		_ = json.Unmarshal([]byte(plan), j.Plan)
	}
	if prog != "" {
		j.Progress = new(migrate.Progress)
		_ = json.Unmarshal([]byte(prog), j.Progress)
	}
	if res != "" {
		j.Result = new(migrate.Result)
		_ = json.Unmarshal([]byte(res), j.Result)
	}
	if ver != "" {
		j.Verify = new(Verify)
		_ = json.Unmarshal([]byte(ver), j.Verify)
	}
	_ = json.Unmarshal([]byte(art), &j.Artifacts)
	if j.Artifacts.Queries == nil {
		j.Artifacts.Queries = []QueryArtifact{}
	}
	if j.Artifacts.Dashboards == nil {
		j.Artifacts.Dashboards = []DashboardArtifact{}
	}
	return &j, nil
}

func (s *Service) principal(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return p, apierr.Unauthorized("missing or invalid credentials")
	}
	return p, nil
}

// admin requires the admin scope (the operation spec requires it too) and the operator switch.
func (s *Service) admin(ctx context.Context) (tenant.Principal, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return p, err
	}
	if !p.HasScope("admin") {
		return p, apierr.Forbidden("insufficient_scope", "migrations need the admin scope", "Ask an admin to do this.")
	}
	if s.o.Enabled != nil && !s.o.Enabled(ctx) {
		return p, apierr.Forbidden("migrate_disabled", "migration is switched off by the operator", "Set "+KeyEnabled+" to true to allow it.")
	}
	return p, nil
}

func (s *Service) audit(ctx context.Context, action, target, outcome string, detail map[string]any) {
	if s.o.Audit == nil {
		return
	}
	a := s.o.Audit()
	if a == nil {
		return
	}
	if err := a.Record(ctx, audit.Entry{Action: action, Target: target, Outcome: outcome, Detail: detail}); err != nil {
		s.log.Warn("migrate audit failed", "err", err)
	}
}

func (s *Service) now() string { return s.o.Now().UTC().Format(time.RFC3339) }

var idRe = regexp.MustCompile(`^mj_[0-9a-z]{6,40}$`)

func newID(now time.Time) string {
	return fmt.Sprintf("mj_%s", strings.ToLower(fmt.Sprintf("%x", now.UnixNano())))
}

func (s *Service) get(ctx context.Context, tn, id string) (*Job, error) {
	if !idRe.MatchString(id) {
		return nil, apierr.NotFound("migration not found", "Call the list operation to see migrations.")
	}
	j, err := scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM jobs WHERE tenant=? AND id=?`, tn, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NotFound("migration not found", "Call the list operation to see migrations.")
	}
	return j, err
}

func (s *Service) setState(tn, id, state, errMsg string) {
	_, _ = s.db.Exec(`UPDATE jobs SET state=?, error=?, updated_at=? WHERE tenant=? AND id=?`, state, errMsg, s.now(), tn, id)
}

func (s *Service) setJSON(tn, id, col string, v any) {
	switch col { // the column name is spliced into the statement: only these may ever reach it
	case "plan", "progress", "result", "verify", "artifacts":
	default:
		return
	}
	b, _ := json.Marshal(v)
	_, _ = s.db.Exec(`UPDATE jobs SET `+col+`=?, updated_at=? WHERE tenant=? AND id=?`, string(b), s.now(), tn, id)
}

func (s *Service) key(tn, id string) string { return tn + "/" + id }

func (s *Service) checkpointPath(tn, id string) string {
	return filepath.Join(s.o.CheckpointDir, fmt.Sprintf("%x-%s.json", tn, id))
}

// ---- types ----

// Types lists what a job can use: the registered source and sink types and the translators and importers, with their
// owners (the extension that contributed them).
func (s *Service) Types(ctx context.Context) (any, error) {
	if _, err := s.principal(ctx); err != nil {
		return nil, err
	}
	r := s.o.Registry
	return map[string]any{"sources": r.Sources(nil), "sinks": r.Sinks(nil), "translators": r.Translators(nil), "importers": r.Importers(nil),
		"datasourceTypes": []string{"opensearch", "clickhouse", "prometheus"}}, nil
}

// ---- jobs ----

// List returns the jobs of the caller's tenant, newest first.
func (s *Service) List(ctx context.Context) ([]Job, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM jobs WHERE tenant=? ORDER BY created_at DESC, id DESC LIMIT 200`, p.TenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		j, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *j)
	}
	return out, rows.Err()
}

// Get returns one job of the caller's tenant.
func (s *Service) Get(ctx context.Context, id string) (*Job, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	return s.get(ctx, p.TenantID, id)
}

// Create stores a job. New connection credentials go to the vault; the record keeps only their name. The job is
// validated against the registered types and the network guard by building it once (nothing is contacted).
func (s *Service) Create(ctx context.Context, rq JobRequest) (*Job, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	if err := rq.validate(); err != nil {
		return nil, err
	}
	id := newID(s.o.Now())
	spec := rq
	// Relative times ("-24h", "now") are fixed now: a checkpoint belongs to one absolute range, so plan, run, resume and verify
	// must all see the same one.
	if rq.Scope.Data {
		probe := migrate.Job{Selection: rq.Selection}
		from, to, err := probe.Range(s.o.Now())
		if err != nil {
			return nil, apierr.Validation(err.Error(), "Use RFC 3339 times, now, or an offset such as -24h.")
		}
		if !from.IsZero() {
			spec.Selection.From = from.UTC().Format(time.RFC3339)
		}
		if !to.IsZero() {
			spec.Selection.To = to.UTC().Format(time.RFC3339)
		}
	}
	var stored []string // vault names written, removed again on failure
	cleanup := func() {
		if sec := s.secrets(); sec != nil {
			for _, n := range stored {
				_ = sec.Delete(ctx, n)
			}
		}
	}
	if rq.Scope.Data {
		for _, side := range []struct {
			n string
			e *Endpoint
		}{{"source", &spec.Source}, {"sink", &spec.Sink}} {
			if len(side.e.Credentials) == 0 {
				continue
			}
			sec := s.secrets()
			if sec == nil {
				cleanup()
				return nil, apierr.New(http.StatusServiceUnavailable, "vault_unavailable", "the credential vault is not available", "Create a data source instead, or ask the operator to enable the vault.")
			}
			if err := s.checkCredentialNames(side.n, *side.e); err != nil {
				cleanup()
				return nil, err
			}
			name := fmt.Sprintf("migrate/%s/%s", id, side.n)
			if err := sec.Put(ctx, name, side.e.Credentials); err != nil {
				cleanup()
				return nil, err
			}
			stored = append(stored, name)
			side.e.CredentialRef = name
			side.e.Credentials = nil
		}
		for _, e := range []*Endpoint{&spec.Source, &spec.Sink} {
			if e.DatasourceID != "" && s.o.Datasources != nil {
				if r, err := s.o.Datasources.Resolve(ctx, e.DatasourceID); err == nil {
					e.DatasourceName = r.Name // shown instead of the id
				}
			}
		}
		// Build once to refuse unknown types, schema violations, literal secrets and bad ranges now.
		if _, _, err := s.buildJob(ctx, &spec, id); err != nil {
			cleanup()
			return nil, err
		}
	}
	b, _ := json.Marshal(spec)
	now := s.now()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO jobs(tenant,id,name,state,spec,actor,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)`,
		p.TenantID, id, spec.Name, "draft", string(b), p.UserID, now, now); err != nil {
		cleanup()
		return nil, err
	}
	s.audit(ctx, "migrate.job.create", id, "ok", map[string]any{"name": spec.Name, "scope": spec.Scope, "source": endpointAudit(spec.Source), "sink": endpointAudit(spec.Sink)})
	return s.get(ctx, p.TenantID, id)
}

// endpointAudit names an endpoint for the audit log without values: the type or datasource id only.
func endpointAudit(e Endpoint) map[string]any {
	m := map[string]any{}
	if e.DatasourceID != "" {
		m["datasourceId"] = e.DatasourceID
	}
	if e.Type != "" {
		m["type"] = e.Type
	}
	return m
}

func (s *Service) secrets() Secrets {
	if s.o.Secrets == nil {
		return nil
	}
	return s.o.Secrets()
}

// checkCredentialNames accepts only the credential names the type declares (CredentialSchema properties).
func (s *Service) checkCredentialNames(side string, e Endpoint) error {
	var desc *migrate.Descriptor
	if side == "source" {
		if t, ok := s.o.Registry.Source(e.Type, nil); ok {
			desc = &t.Descriptor
		}
	} else if t, ok := s.o.Registry.Sink(e.Type, nil); ok {
		desc = &t.Descriptor
	}
	if desc == nil {
		return apierr.Validation(fmt.Sprintf("unknown %s type %q", side, e.Type), "See the types operation for what is installed.")
	}
	var sch struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(desc.CredentialSchema, &sch)
	for k, v := range e.Credentials {
		if _, ok := sch.Properties[k]; !ok {
			return apierr.Validation(fmt.Sprintf("%s %s does not take a credential named %q", side, e.Type, k), "")
		}
		if len(v) > 8192 {
			return apierr.Validation("credential values are limited to 8 KB", "")
		}
	}
	return nil
}

// Delete removes a job record, its stored credentials and its checkpoint. A running job must be cancelled first.
func (s *Service) Delete(ctx context.Context, id string) error {
	p, err := s.admin(ctx)
	if err != nil {
		return err
	}
	j, err := s.get(ctx, p.TenantID, id)
	if err != nil {
		return err
	}
	if busy(j.State) {
		return apierr.Conflict("migration_running", "the migration is running", "Pause or cancel it first.")
	}
	if sec := s.secrets(); sec != nil {
		for _, e := range []Endpoint{j.Spec.Source, j.Spec.Sink} {
			if e.CredentialRef != "" {
				_ = sec.Delete(ctx, e.CredentialRef)
			}
		}
	}
	_ = os.Remove(s.checkpointPath(p.TenantID, id))
	if _, err := s.db.ExecContext(ctx, `DELETE FROM jobs WHERE tenant=? AND id=?`, p.TenantID, id); err != nil {
		return err
	}
	s.audit(ctx, "migrate.job.delete", id, "ok", map[string]any{"name": j.Name})
	return nil
}

func busy(state string) bool {
	return state == "running" || state == "pausing" || state == "cancelling"
}

// ---- build ----

// buildJob turns a stored spec into an engine job of origin tenant: credentials only from the datasource or the
// vault name the server wrote, never from the request. The returned secrets are the values to scrub from messages.
func (s *Service) buildJob(ctx context.Context, spec *JobRequest, id string) (*migrate.Job, []string, error) {
	src, srcSec, err := s.endpoint(ctx, "source", spec.Source)
	if err != nil {
		return nil, nil, err
	}
	snk, snkSec, err := s.endpoint(ctx, "sink", spec.Sink)
	if err != nil {
		return nil, nil, err
	}
	j := &migrate.Job{Version: 1, Name: spec.Name, Source: src, Sink: snk, Selection: spec.Selection, Mapping: spec.Mapping}
	j.Run.Window = migrate.Duration(time.Hour)
	if spec.Run.Window != "" {
		d, _ := time.ParseDuration(spec.Run.Window)
		j.Run.Window = migrate.Duration(d)
	}
	if spec.Run.Step != "" {
		d, _ := time.ParseDuration(spec.Run.Step)
		j.Run.Step = migrate.Duration(d)
	}
	j.Run.Concurrency = spec.Run.Concurrency
	if j.Run.Concurrency == 0 {
		j.Run.Concurrency = 4
	}
	j.Run.BatchSize = spec.Run.BatchSize
	if j.Run.BatchSize == 0 {
		j.Run.BatchSize = 2000
	}
	j.Run.RecordsPerSecond = spec.Run.RecordsPerSecond
	j.Run.Retries = spec.Run.Retries
	if j.Run.Retries == 0 {
		j.Run.Retries = 3
	}
	// j.Origin stays OriginTenant and j.Run.Checkpoint empty: the engine refuses anything else (R21-01).
	if err := j.Validate(); err != nil {
		return nil, nil, apierr.Validation(err.Error(), "")
	}
	if err := j.CheckOrigin(); err != nil {
		return nil, nil, apierr.Validation(err.Error(), "")
	}
	// Types and configs are checked now, not at plan: nothing is contacted.
	st, ok := s.o.Registry.Source(j.Source.Type, nil)
	if !ok {
		return nil, nil, apierr.Validation(fmt.Sprintf("unknown source type %q", j.Source.Type), "See the types operation for what is installed.")
	}
	kt, ok := s.o.Registry.Sink(j.Sink.Type, nil)
	if !ok {
		return nil, nil, apierr.Validation(fmt.Sprintf("unknown sink type %q", j.Sink.Type), "See the types operation for what is installed.")
	}
	if err := migrate.ValidateConfig(st.Descriptor.ConfigSchema, j.Source.Config); err != nil {
		return nil, nil, apierr.Validation("source "+j.Source.Type+": "+err.Error(), "")
	}
	if err := migrate.ValidateConfig(kt.Descriptor.ConfigSchema, j.Sink.Config); err != nil {
		return nil, nil, apierr.Validation("sink "+j.Sink.Type+": "+err.Error(), "")
	}
	return j, append(srcSec, snkSec...), nil
}

func (s *Service) env() *migrate.Env {
	return &migrate.Env{Registry: s.o.Registry, HTTP: s.o.HTTP, Backoff: s.o.Backoff,
		Log: func(f string, a ...any) { s.log.Debug(fmt.Sprintf(f, a...)) }}
}

// endpoint resolves an API endpoint to an engine endpoint and the credential values to scrub.
func (s *Service) endpoint(ctx context.Context, side string, e Endpoint) (migrate.Endpoint, []string, error) {
	if e.DatasourceID != "" {
		if s.o.Datasources == nil {
			return migrate.Endpoint{}, nil, apierr.New(http.StatusServiceUnavailable, "datasources_unavailable", "data sources are not available", "")
		}
		res, err := s.o.Datasources.Resolve(ctx, e.DatasourceID)
		if err != nil {
			return migrate.Endpoint{}, nil, err
		}
		ep, err := fromDatasource(res)
		if err != nil {
			return migrate.Endpoint{}, nil, apierr.Validation(side+": "+err.Error(), "Choose an OpenSearch, ClickHouse or Prometheus data source, or enter a new connection.")
		}
		return ep, secretValues(ep.Resolved), nil
	}
	ep := migrate.Endpoint{Type: e.Type, Config: e.Config, Mapping: e.Mapping}
	if ep.Config == nil {
		ep.Config = map[string]any{}
	}
	if e.CredentialRef != "" {
		sec := s.secrets()
		if sec == nil {
			return ep, nil, apierr.New(http.StatusServiceUnavailable, "vault_unavailable", "the credential vault is not available", "")
		}
		v, err := sec.Get(ctx, e.CredentialRef)
		if err != nil {
			return ep, nil, apierr.New(http.StatusConflict, "credentials_missing", side+": the stored credentials are gone", "Create the migration again.")
		}
		ep.Resolved = v
	}
	return ep, secretValues(ep.Resolved), nil
}

func secretValues(m map[string]string) []string {
	var out []string
	for _, v := range m {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// fromDatasource maps a datasource to the config and credentials of the migration adapter of the same type.
func fromDatasource(r *datasource.Resolved) (migrate.Endpoint, error) {
	var c map[string]any
	if err := json.Unmarshal(r.Config, &c); err != nil {
		return migrate.Endpoint{}, errors.New("the data source config is not a JSON object")
	}
	str := func(k string) string { v, _ := c[k].(string); return v }
	if b, _ := c["tlsInsecureSkipVerify"].(bool); b {
		return migrate.Endpoint{}, errors.New("data sources that skip TLS verification are not supported by migration")
	}
	if str("tlsCaPem") != "" {
		return migrate.Endpoint{}, errors.New("data sources with a custom CA are not supported by migration yet")
	}
	ep := migrate.Endpoint{Type: r.Type, Config: map[string]any{}, Resolved: map[string]string{}}
	if a, ok := c["allowedAddressRanges"].([]any); ok {
		for _, x := range a {
			if s, ok := x.(string); ok {
				ep.AllowedAddressRanges = append(ep.AllowedAddressRanges, s)
			}
		}
	}
	basic := func() {
		if u := str("username"); u != "" {
			ep.Config["username"] = u
		}
		if p := r.Secrets["password"]; p != "" {
			ep.Resolved["password"] = p
		}
	}
	switch r.Type {
	case "opensearch", "prometheus":
		if str("baseUrl") == "" {
			return ep, errors.New("the data source has no baseUrl")
		}
		ep.Config["baseUrl"] = str("baseUrl")
		switch str("authType") {
		case "", "none":
		case "basic":
			basic()
		case "bearer":
			if r.Type == "prometheus" {
				ep.Resolved["token"] = r.Secrets["bearerToken"]
				break
			}
			return ep, errors.New("authType bearer is not supported for this data source")
		default:
			return ep, fmt.Errorf("authType %q is not supported by migration (use none or basic)", str("authType"))
		}
	case "clickhouse":
		if str("url") == "" {
			return ep, errors.New("the data source has no url")
		}
		ep.Config["url"] = str("url")
		if d := str("database"); d != "" {
			ep.Config["database"] = d
		}
		basic()
	default:
		return ep, fmt.Errorf("data sources of type %q cannot be migrated from or to; enter a new connection", r.Type)
	}
	return ep, nil
}

// scrub removes credential values from a message.
func scrub(msg string, secrets []string) string { return migrate.Scrub(msg, secrets...) }

// openSession builds the job and opens source and sink. The caller closes the session.
func (s *Service) openSession(ctx context.Context, j *Job) (*migrate.Session, []string, error) {
	spec := j.Spec
	mj, secrets, err := s.buildJob(ctx, &spec, j.ID)
	if err != nil {
		return nil, nil, err
	}
	sess, err := s.env().Open(ctx, mj)
	if err != nil {
		return nil, secrets, s.mapErr(err, secrets)
	}
	return sess, secrets, nil
}

func (s *Service) mapErr(err error, secrets []string) error {
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return ae
	}
	msg := scrub(err.Error(), secrets)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return apierr.New(http.StatusGatewayTimeout, "migrate_timeout", "the system did not answer in time", "")
	case strings.Contains(msg, "unknown source type"), strings.Contains(msg, "unknown sink type"), strings.Contains(msg, "config"):
		return apierr.Validation(msg, "")
	}
	return apierr.New(http.StatusBadGateway, "migrate_failed", msg, "Check the connection and the address policy of the operator.")
}

// ---- plan ----

// Plan discovers what the job would move (read only: nothing is written or created anywhere).
func (s *Service) Plan(ctx context.Context, id string) (*Job, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.get(ctx, p.TenantID, id)
	if err != nil {
		return nil, err
	}
	if !j.Spec.Scope.Data {
		return nil, apierr.Validation("this migration has no data scope, there is nothing to plan", "Import queries or dashboards instead.")
	}
	if busy(j.State) {
		return nil, apierr.Conflict("migration_running", "the migration is running", "Pause it first.")
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	sess, secrets, err := s.openSession(pctx, j)
	if err != nil {
		s.audit(ctx, "migrate.job.plan", id, "error", map[string]any{"error": scrub(err.Error(), secrets)})
		return nil, err
	}
	defer sess.Close()
	pl, err := sess.Plan(pctx)
	if err != nil {
		s.audit(ctx, "migrate.job.plan", id, "error", map[string]any{"error": scrub(err.Error(), secrets)})
		return nil, s.mapErr(err, secrets)
	}
	s.setJSON(p.TenantID, id, "plan", pl)
	if j.State == "draft" || j.State == "planned" {
		s.setState(p.TenantID, id, "planned", "")
	}
	s.audit(ctx, "migrate.job.plan", id, "ok", map[string]any{"streams": len(pl.Streams), "tasks": pl.Tasks, "estimatedRecords": pl.TotalEst})
	return s.get(ctx, p.TenantID, id)
}

// ---- run, pause, cancel ----

// RunRequest is the body of run.
type RunRequest struct {
	Confirm bool `json:"confirm"`
	// Restart discards the checkpoint and starts over.
	Restart bool `json:"restart"`
}

func (s *Service) timeout(ctx context.Context) time.Duration {
	if s.o.JobTimeout != nil {
		if d := s.o.JobTimeout(ctx); d > 0 {
			return d
		}
	}
	return 24 * time.Hour
}

// Run starts the job in the background, or resumes it from its checkpoint (paused or failed jobs).
func (s *Service) Run(ctx context.Context, id string, rq RunRequest) (*Job, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.get(ctx, p.TenantID, id)
	if err != nil {
		return nil, err
	}
	if !j.Spec.Scope.Data {
		return nil, apierr.Validation("this migration has no data scope", "")
	}
	if busy(j.State) {
		return j, nil // idempotent
	}
	if !rq.Confirm {
		return nil, apierr.New(http.StatusUnprocessableEntity, "confirmation_required",
			"running writes data into the target; send confirm: true to proceed", "Plan the migration first and show the volume to the person who decides.")
	}
	if j.State == "draft" || j.Plan == nil {
		return nil, apierr.New(http.StatusUnprocessableEntity, "plan_required", "plan the migration before running it", "A plan shows what will move and checks the connections.")
	}
	if j.State == "cancelled" {
		return nil, apierr.Conflict("migration_cancelled", "a cancelled migration cannot be run again", "Create a new migration.")
	}
	sess, secrets, err := s.openSession(ctx, j)
	if err != nil {
		s.audit(ctx, "migrate.job.run", id, "denied", map[string]any{"error": scrub(err.Error(), secrets)})
		return nil, err
	}
	cp := s.checkpointPath(p.TenantID, id)
	if rq.Restart {
		_ = os.Remove(cp)
	}
	_, statErr := os.Stat(cp)
	resume := statErr == nil
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.timeout(ctx))
	run := &running{cancel: cancel}
	s.mu.Lock()
	if _, dup := s.run[s.key(p.TenantID, id)]; dup {
		s.mu.Unlock()
		cancel()
		sess.Close()
		return j, nil
	}
	s.run[s.key(p.TenantID, id)] = run
	s.mu.Unlock()
	s.setState(p.TenantID, id, "running", "")
	_, _ = s.db.Exec(`UPDATE jobs SET result='', progress='' WHERE tenant=? AND id=?`, p.TenantID, id)
	s.audit(ctx, "migrate.job.run", id, "ok", map[string]any{"resume": resume, "restart": rq.Restart})
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		defer sess.Close()
		s.execute(rctx, p, id, sess, secrets, cp, resume, run)
	}()
	return s.get(ctx, p.TenantID, id)
}

func (s *Service) execute(ctx context.Context, p tenant.Principal, id string, sess *migrate.Session, secrets []string, cp string, resume bool, run *running) {
	var last time.Time
	opt := migrate.RunOptions{Resume: resume, CheckpointPath: cp, OnProgress: func(pr migrate.Progress) {
		if time.Since(last) < 250*time.Millisecond && pr.Done+pr.Skipped+pr.Failed < pr.Tasks {
			return
		}
		last = time.Now()
		s.setJSON(p.TenantID, id, "progress", pr)
	}}
	res, err := sess.Run(ctx, opt)
	s.mu.Lock()
	reason := run.reason
	delete(s.run, s.key(p.TenantID, id))
	s.mu.Unlock()
	if res != nil {
		res.Errors = scrubAll(res.Errors, secrets)
		s.setJSON(p.TenantID, id, "result", res)
		s.setJSON(p.TenantID, id, "progress", migrate.Progress{Tasks: res.Tasks, Done: res.Done, Skipped: res.Skipped, Failed: res.Failed, Records: res.Records})
	}
	actx := context.WithoutCancel(ctx)
	actx = tenant.WithPrincipal(actx, p)
	switch {
	case reason == "cancel":
		_ = os.Remove(cp)
		s.setState(p.TenantID, id, "cancelled", "")
		s.audit(actx, "migrate.job.finish", id, "cancelled", nil)
	case reason == "pause":
		s.setState(p.TenantID, id, "paused", "")
		s.audit(actx, "migrate.job.finish", id, "paused", nil)
	case err != nil:
		msg := scrub(err.Error(), secrets)
		s.setState(p.TenantID, id, "failed", msg)
		s.audit(actx, "migrate.job.finish", id, "failed", map[string]any{"error": msg})
	default:
		s.setState(p.TenantID, id, "completed", "")
		d := map[string]any{}
		if res != nil {
			d["tasks"], d["records"] = res.Tasks, res.Records
		}
		s.audit(actx, "migrate.job.finish", id, "ok", d)
	}
}

func scrubAll(in []string, secrets []string) []string {
	out := make([]string, len(in))
	for i, m := range in {
		out[i] = scrub(m, secrets)
	}
	return out
}

// stop ends a running job with a reason, or applies it at once to a job that is not running.
func (s *Service) stop(ctx context.Context, id, reason string) (*Job, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.get(ctx, p.TenantID, id)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	r := s.run[s.key(p.TenantID, id)]
	if r != nil {
		if r.reason == "" || reason == "cancel" { // cancel wins over pause
			r.reason = reason
		}
		r.cancel()
	}
	s.mu.Unlock()
	pending := map[string]string{"pause": "pausing", "cancel": "cancelling"}[reason]
	switch {
	case r != nil:
		s.setState(p.TenantID, id, pending, "")
	case reason == "cancel" && j.State != "cancelled" && j.State != "completed":
		_ = os.Remove(s.checkpointPath(p.TenantID, id))
		s.setState(p.TenantID, id, "cancelled", "")
	case reason == "pause" && !busy(j.State) && j.State != "paused":
		return nil, apierr.Conflict("not_running", "the migration is not running", "")
	}
	s.audit(ctx, "migrate.job."+reason, id, "ok", nil)
	return s.get(ctx, p.TenantID, id)
}

// Pause stops a running job after saving its checkpoint; Run resumes it.
func (s *Service) Pause(ctx context.Context, id string) (*Job, error) {
	return s.stop(ctx, id, "pause")
}

// Cancel ends a job for good and removes its checkpoint. Data already written stays (writes are idempotent).
func (s *Service) Cancel(ctx context.Context, id string) (*Job, error) {
	return s.stop(ctx, id, "cancel")
}

// ---- verify ----

// VerifyRequest is the body of verify.
type VerifyRequest struct {
	Sample int `json:"sample"`
}

// Verify compares counts and a sample of records between source and sink, in the background.
func (s *Service) Verify(ctx context.Context, id string, rq VerifyRequest) (*Job, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.get(ctx, p.TenantID, id)
	if err != nil {
		return nil, err
	}
	if !j.Spec.Scope.Data {
		return nil, apierr.Validation("this migration has no data scope", "")
	}
	if busy(j.State) {
		return nil, apierr.Conflict("migration_running", "the migration is running", "Verify after it finished or pause it.")
	}
	if j.Verify != nil && j.Verify.State == "running" {
		return j, nil
	}
	if rq.Sample <= 0 {
		rq.Sample = 20
	}
	if rq.Sample > 200 {
		rq.Sample = 200
	}
	sess, secrets, err := s.openSession(ctx, j)
	if err != nil {
		return nil, err
	}
	s.setJSON(p.TenantID, id, "verify", Verify{State: "running", At: s.now(), Sample: rq.Sample})
	s.audit(ctx, "migrate.job.verify", id, "ok", map[string]any{"sample": rq.Sample})
	vctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.timeout(ctx))
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		defer sess.Close()
		rep, err := sess.Verify(vctx, rq.Sample)
		v := Verify{State: "done", At: s.now(), Sample: rq.Sample, Report: rep}
		if err != nil {
			v.State, v.Error = "failed", scrub(err.Error(), secrets)
		} else if rep != nil {
			for i := range rep.Samples {
				for k := range rep.Samples[i].Diffs {
					rep.Samples[i].Diffs[k] = scrub(rep.Samples[i].Diffs[k], secrets)
				}
			}
		}
		s.setJSON(p.TenantID, id, "verify", v)
		out := "ok"
		if err != nil {
			out = "failed"
		} else if rep != nil && !rep.OK {
			out = "mismatch"
		}
		s.audit(tenant.WithPrincipal(context.WithoutCancel(vctx), p), "migrate.job.verify.finish", id, out, nil)
	}()
	return s.get(ctx, p.TenantID, id)
}

// ---- report ----

// Report is the downloadable summary of a job: what was asked, what moved, what was verified and what could not be
// converted. It never contains a credential.
type Report struct {
	GeneratedAt string `json:"generatedAt"`
	Kind        string `json:"kind"`
	Job         *Job   `json:"job"`
	Summary     struct {
		State        string           `json:"state"`
		Records      map[string]int64 `json:"records,omitempty"`
		Verified     string           `json:"verified"` // not run, running, passed, failed
		QueriesExact int              `json:"queriesExact"`
		QueriesTotal int              `json:"queriesTotal"`
		Dashboards   int              `json:"dashboards"`
		Unsupported  int              `json:"unsupportedItems"`
		Approximate  int              `json:"approximateItems"`
	} `json:"summary"`
}

// Report builds the report of a job.
func (s *Service) Report(ctx context.Context, id string) (*Report, error) {
	p, err := s.admin(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.get(ctx, p.TenantID, id)
	if err != nil {
		return nil, err
	}
	r := &Report{GeneratedAt: s.now(), Kind: "nebula.migration-report", Job: j}
	r.Summary.State = j.State
	if j.Result != nil {
		r.Summary.Records = map[string]int64{}
		for k, v := range j.Result.Records {
			r.Summary.Records[string(k)] = v
		}
	}
	r.Summary.Verified = "not run"
	if j.Verify != nil {
		switch {
		case j.Verify.State == "running":
			r.Summary.Verified = "running"
		case j.Verify.State == "done" && j.Verify.Report != nil && j.Verify.Report.OK:
			r.Summary.Verified = "passed"
		default:
			r.Summary.Verified = "failed"
		}
	}
	count := func(rep migrate.Report) {
		for _, it := range rep.Items {
			switch it.Status {
			case migrate.StatusUnsupported:
				r.Summary.Unsupported++
			case migrate.StatusApproximate:
				r.Summary.Approximate++
			}
		}
	}
	for _, q := range j.Artifacts.Queries {
		r.Summary.QueriesTotal++
		if q.Status == migrate.StatusExact {
			r.Summary.QueriesExact++
		}
		count(q.Report)
	}
	for _, d := range j.Artifacts.Dashboards {
		r.Summary.Dashboards++
		count(d.Report)
	}
	return r, nil
}

// Module serves the migrate operations.
func (s *Service) Module() httpapi.Module {
	idOf := func(r *httpapi.Request) string { return r.Path["id"] }
	return httpapi.Module{Name: "migrate", Handlers: map[string]httpapi.Handler{
		"migrateTypes": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.Types(ctx) },
		"migrateJobList": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.List(ctx)
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
		"migrateJobCreate": func(ctx context.Context, r *httpapi.Request) (any, error) {
			rq, err := decodeStrict[JobRequest](r.Body)
			if err != nil {
				return nil, err
			}
			if r.DryRun {
				if _, err := s.admin(ctx); err != nil {
					return nil, err
				}
				return nil, rq.validate()
			}
			return s.Create(ctx, rq)
		},
		"migrateJobGet":    func(ctx context.Context, r *httpapi.Request) (any, error) { return s.Get(ctx, idOf(r)) },
		"migrateJobDelete": func(ctx context.Context, r *httpapi.Request) (any, error) { return nil, s.Delete(ctx, idOf(r)) },
		"migrateJobPlan":   func(ctx context.Context, r *httpapi.Request) (any, error) { return s.Plan(ctx, idOf(r)) },
		"migrateJobRun": func(ctx context.Context, r *httpapi.Request) (any, error) {
			rq, err := decodeStrict[RunRequest](r.Body)
			if err != nil {
				return nil, err
			}
			if r.DryRun {
				return s.Plan(ctx, idOf(r))
			}
			return s.Run(ctx, idOf(r), rq)
		},
		"migrateJobPause":  func(ctx context.Context, r *httpapi.Request) (any, error) { return s.Pause(ctx, idOf(r)) },
		"migrateJobCancel": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.Cancel(ctx, idOf(r)) },
		"migrateJobVerify": func(ctx context.Context, r *httpapi.Request) (any, error) {
			rq := VerifyRequest{}
			if len(r.Body) > 0 {
				var err error
				if rq, err = decodeStrict[VerifyRequest](r.Body); err != nil {
					return nil, err
				}
			}
			return s.Verify(ctx, idOf(r), rq)
		},
		"migrateJobReport": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.Report(ctx, idOf(r)) },
		"migrateQueriesTranslate": func(ctx context.Context, r *httpapi.Request) (any, error) {
			rq, err := decodeStrict[TranslateRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.Translate(ctx, rq)
		},
		"migrateDashboardsImport": func(ctx context.Context, r *httpapi.Request) (any, error) {
			rq, err := decodeStrict[ImportRequest](r.Body)
			if err != nil {
				return nil, err
			}
			if r.DryRun {
				rq.Save = false
			}
			return s.ImportDashboards(ctx, rq)
		},
	}}
}
