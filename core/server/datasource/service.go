// Package datasource manages tenant data sources: validated config in its own SQLite database, secrets in the
// vault, and read-only queries through the connector registry with scope, allowlist, row cap, timeout and audit.
package datasource

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
	"nebula.dev/nebula/core/server/vault"
)

const (
	DefaultRows    = 1000
	DefaultHardCap = 10000
	DefaultTimeout = 30 * time.Second
)

// Secrets is the part of the vault the service needs. *vault.Vault implements it.
type Secrets interface {
	Put(ctx context.Context, name string, values map[string]string) error
	Get(ctx context.Context, name string) (map[string]string, error)
	Delete(ctx context.Context, name string) error
}

var _ Secrets = (*vault.Vault)(nil)

// AuditEvent is one security relevant action on a datasource. It never contains secret values.
type AuditEvent struct {
	Time         time.Time
	Tenant, User string
	Action       string // create, delete, test, query
	DatasourceID string
	Type         string
	Query        string // the query as sent, truncated; may be empty
	Rows         int
	Truncated    bool
	Duration     time.Duration
	Outcome      string // ok, denied, error
	Error        string
	Source       string // "automation" when the call came from a scripted UI command, "" otherwise
}

// Auditor receives audit events. Record must not block for long and must not fail the request.
type Auditor interface {
	Record(ctx context.Context, e AuditEvent)
}

type allowKey struct{}

// WithAllowlist (or tenant.Principal.Datasources, which an authenticator sets for scoped tokens) restricts the principal to the given datasource ids (a token's datasource allowlist).
// An empty list means no datasource at all. A context without it is unrestricted (an interactive user session).
// The token authenticator sets this for every request made with a scoped token.
func WithAllowlist(ctx context.Context, ids []string) context.Context {
	if ids == nil {
		ids = []string{}
	}
	return context.WithValue(ctx, allowKey{}, ids)
}

func allowlist(ctx context.Context) ([]string, bool) {
	if p, ok := tenant.PrincipalFrom(ctx); ok && p.Datasources != nil {
		return p.Datasources, true
	}
	v, ok := ctx.Value(allowKey{}).([]string)
	return v, ok
}

// Config tunes the service. Zero values mean the defaults.
type Config struct {
	Registry *connector.Registry // default connector.Default
	Secrets  Secrets             // required
	Auditor  Auditor
	Log      *slog.Logger
	HardCap  int           // largest row count any query may return
	Timeout  time.Duration // per query and per test
	// Guard, when set, enforces per-tenant and per-token query budgets (rate, concurrency, estimated cost).
	Guard *Guard
	// Limits, when set, replaces HardCap and Timeout on every call, so limits can follow a hot reloaded
	// configuration and a tenant's tightened overrides. Non positive results fall back to HardCap and Timeout.
	Limits func(ctx context.Context) (maxRows int, timeout time.Duration)
}

// limits returns the row cap and timeout in force for the caller.
func (s *Service) limits(ctx context.Context) (int, time.Duration) {
	rows, timeout := s.cfg.HardCap, s.cfg.Timeout
	if s.cfg.Limits != nil {
		r, t := s.cfg.Limits(ctx)
		if r > 0 {
			rows = r
		}
		if t > 0 {
			timeout = t
		}
	}
	return rows, timeout
}

type Service struct {
	db      *sql.DB
	cfg     Config
	schemas sync.Map // type|kind -> *jsonschema.Schema
	log     *slog.Logger
}

// Datasource is the API shape. It has no secret fields, by construction.
type Datasource struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Type         string          `json:"type"`
	Capabilities []string        `json:"capabilities,omitempty"`
	Config       json.RawMessage `json:"config,omitempty"`
	CreatedAt    time.Time       `json:"createdAt"`
}

type CreateRequest struct {
	Name    string            `json:"name"`
	Type    string            `json:"type"`
	Config  json.RawMessage   `json:"config"`
	Secrets map[string]string `json:"secrets"`
}

type Page struct {
	Items      []Datasource `json:"items"`
	NextCursor *string      `json:"nextCursor"`
}

type QueryRequest struct {
	Query     json.RawMessage `json:"query"`
	TimeRange *struct {
		From string `json:"from"`
		To   string `json:"to"`
	} `json:"timeRange"`
	MaxRows int `json:"maxRows"`
}

// Frame mirrors the spec's Frame; Meta is the connector's meta.
type QueryResult struct {
	Frames   []connector.Frame `json:"frames"`
	Warnings []string          `json:"warnings,omitempty"`
}

var migrations = []string{
	`CREATE TABLE datasources (
		seq INTEGER PRIMARY KEY AUTOINCREMENT,
		tenant TEXT NOT NULL, id TEXT NOT NULL, name TEXT NOT NULL, type TEXT NOT NULL,
		config TEXT NOT NULL, created_at TEXT NOT NULL,
		UNIQUE (tenant, id), UNIQUE (tenant, name))`,
}

// Open opens the datasource database in dir ("" means in memory).
func Open(dir string, cfg Config) (*Service, error) {
	if cfg.Secrets == nil {
		return nil, errors.New("datasource: a secrets store is required")
	}
	if cfg.Registry == nil {
		cfg.Registry = connector.Default
	}
	if cfg.HardCap <= 0 {
		cfg.HardCap = DefaultHardCap
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	db, err := store.OpenModuleDB(dir, "datasource", migrations)
	if err != nil {
		return nil, err
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Service{db: db, cfg: cfg, log: cfg.Log}, nil
}

func (s *Service) Close() error { return s.db.Close() }

func secretName(id string) string { return "datasource/" + id }

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "ds_" + hex.EncodeToString(b)
}

// ---- schema validation ----

func (s *Service) schema(c connector.Connector, kind string) (*jsonschema.Schema, error) {
	key := c.Type() + "|" + kind
	if v, ok := s.schemas.Load(key); ok {
		return v.(*jsonschema.Schema), nil
	}
	var raw json.RawMessage
	switch kind {
	case "config":
		raw = c.ConfigSchema()
	case "secrets":
		raw = c.SecretsSchema()
	default:
		raw = c.QuerySchema()
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage(`{}`)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("connector %s %s schema: %w", c.Type(), kind, err)
	}
	comp := jsonschema.NewCompiler()
	u := "connector://" + c.Type() + "/" + kind
	if err := comp.AddResource(u, doc); err != nil {
		return nil, err
	}
	sch, err := comp.Compile(u)
	if err != nil {
		return nil, fmt.Errorf("connector %s %s schema: %w", c.Type(), kind, err)
	}
	s.schemas.Store(key, sch)
	return sch, nil
}

func (s *Service) check(c connector.Connector, kind, path string, raw []byte) []apierr.Detail {
	sch, err := s.schema(c, kind)
	if err != nil {
		return []apierr.Detail{{Path: path, Issue: "connector schema is broken: " + err.Error()}}
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return []apierr.Detail{{Path: path, Issue: "not valid JSON"}}
	}
	verr := sch.Validate(inst)
	if verr == nil {
		return nil
	}
	var ve *jsonschema.ValidationError
	if !errors.As(verr, &ve) {
		return []apierr.Detail{{Path: path, Issue: verr.Error()}}
	}
	var out []apierr.Detail
	var walk func(u jsonschema.OutputUnit)
	walk = func(u jsonschema.OutputUnit) {
		if len(u.Errors) == 0 && u.Error != nil {
			out = append(out, apierr.Detail{Path: path + u.InstanceLocation, Issue: u.Error.String()})
		}
		for _, c := range u.Errors {
			walk(c)
		}
	}
	walk(*ve.BasicOutput())
	if len(out) == 0 {
		out = append(out, apierr.Detail{Path: path, Issue: ve.Error()})
	}
	if len(out) > 10 {
		out = out[:10]
	}
	return out
}

func (s *Service) connectorFor(t string) (connector.Connector, error) {
	c, ok := s.cfg.Registry.Get(t)
	if !ok {
		return nil, apierr.Validation("unknown datasource type "+strconv.Quote(t),
			"Available types: "+strings.Join(s.cfg.Registry.Types(), ", "),
			apierr.Detail{Path: "type", Issue: "not a registered connector"})
	}
	return c, nil
}

// secretKeys returns the property names the connector declares as secrets.
func (s *Service) secretKeys(c connector.Connector) []string {
	var sc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(c.SecretsSchema(), &sc)
	var ks []string
	for k := range sc.Properties {
		ks = append(ks, k)
	}
	return ks
}

// ---- audit / authz helpers ----

func (s *Service) audit(ctx context.Context, e AuditEvent) {
	if s.cfg.Auditor == nil {
		return
	}
	p, _ := tenant.PrincipalFrom(ctx)
	e.Tenant, e.User, e.Time = p.TenantID, p.UserID, time.Now().UTC()
	e.Source = tenant.SourceFrom(ctx)
	if len(e.Query) > 2048 {
		e.Query = e.Query[:2048] + "...(truncated)"
	}
	s.cfg.Auditor.Record(ctx, e)
}

func notAllowed(id string) error {
	return apierr.Forbidden("datasource_not_allowed", "this token may not use datasource "+id,
		"Use a token whose datasource allowlist includes it, or ask an admin for one.")
}

func (s *Service) allowed(ctx context.Context, id string) bool {
	l, restricted := allowlist(ctx)
	return !restricted || slices.Contains(l, id)
}

func notFound(id string) error {
	return apierr.NotFound("no such datasource: "+id, "List datasources with GET /v1/datasources.")
}

// ---- CRUD ----

func (s *Service) Create(ctx context.Context, req CreateRequest, dryRun bool) (*Datasource, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return nil, apierr.Unauthorized("missing or invalid credentials")
	}
	var det []apierr.Detail
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 128 {
		det = append(det, apierr.Detail{Path: "name", Issue: "must be 1 to 128 characters"})
	}
	c, err := s.connectorFor(req.Type)
	if err != nil {
		return nil, err
	}
	cfg := bytes.TrimSpace(req.Config)
	if len(cfg) == 0 || string(cfg) == "null" {
		cfg = []byte(`{}`)
	}
	det = append(det, s.check(c, "config", "config", cfg)...)
	// A secret setting placed in config would be stored and returned in clear.
	var cm map[string]json.RawMessage
	if json.Unmarshal(cfg, &cm) == nil {
		for _, k := range s.secretKeys(c) {
			if _, bad := cm[k]; bad {
				det = append(det, apierr.Detail{Path: "config/" + k, Issue: "this is a secret: send it in secrets, not config"})
			}
		}
	}
	sec := req.Secrets
	if sec == nil {
		sec = map[string]string{}
	}
	sb, _ := json.Marshal(sec)
	det = append(det, s.check(c, "secrets", "secrets", sb)...)
	if len(det) > 0 {
		return nil, apierr.Validation("the datasource is invalid", "Fix the listed fields. GET /v1/datasource-types/"+req.Type+" has the schemas.", det...)
	}
	ds := &Datasource{ID: newID(), Name: name, Type: req.Type, Capabilities: []string{"query", "test"},
		Config: json.RawMessage(cfg), CreatedAt: time.Now().UTC().Truncate(time.Second)}
	if dryRun {
		ds.ID = "dry-run"
		return ds, nil
	}
	// Secrets first: a row without its secrets would be unusable, while orphan secrets are cleaned below.
	if len(sec) > 0 {
		if err := s.cfg.Secrets.Put(ctx, secretName(ds.ID), sec); err != nil {
			return nil, err
		}
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO datasources (tenant, id, name, type, config, created_at) VALUES (?,?,?,?,?,?)`,
		p.TenantID, ds.ID, ds.Name, ds.Type, string(cfg), ds.CreatedAt.Format(time.RFC3339))
	if err != nil {
		_ = s.cfg.Secrets.Delete(ctx, secretName(ds.ID))
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, apierr.Conflict("datasource_exists", "a datasource named "+strconv.Quote(name)+" already exists", "Pick another name.")
		}
		return nil, err
	}
	s.audit(ctx, AuditEvent{Action: "create", DatasourceID: ds.ID, Type: ds.Type, Outcome: "ok"})
	s.log.Info("datasource created", "tenant", p.TenantID, "id", ds.ID, "type", ds.Type)
	return ds, nil
}

func scan(r interface{ Scan(...any) error }) (*Datasource, error) {
	var d Datasource
	var cfg, created string
	if err := r.Scan(&d.ID, &d.Name, &d.Type, &cfg, &created); err != nil {
		return nil, err
	}
	d.Config = json.RawMessage(cfg)
	d.CreatedAt, _ = time.Parse(time.RFC3339, created)
	d.Capabilities = []string{"query", "test"}
	return &d, nil
}

const cols = `id, name, type, config, created_at`

func (s *Service) Get(ctx context.Context, id string) (*Datasource, error) {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return nil, apierr.Unauthorized("missing or invalid credentials")
	}
	if !s.allowed(ctx, id) { // do not reveal whether a hidden datasource exists
		return nil, notFound(id)
	}
	d, err := scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM datasources WHERE tenant = ? AND id = ?`, tn, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFound(id)
	}
	return d, err
}

func (s *Service) List(ctx context.Context, typ, cursor string, limit int) (*Page, error) {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return nil, apierr.Unauthorized("missing or invalid credentials")
	}
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	q := `SELECT ` + cols + `, seq FROM datasources WHERE tenant = ?`
	args := []any{tn}
	if cursor != "" {
		n, err := strconv.ParseInt(cursor, 10, 64)
		if err != nil {
			return nil, apierr.Validation("bad cursor", "Pass the nextCursor of a previous page unchanged.")
		}
		q += ` AND seq > ?`
		args = append(args, n)
	}
	if typ != "" {
		q += ` AND type = ?`
		args = append(args, typ)
	}
	if l, restricted := allowlist(ctx); restricted {
		if len(l) == 0 {
			return &Page{Items: []Datasource{}}, nil
		}
		q += ` AND id IN (?` + strings.Repeat(`,?`, len(l)-1) + `)`
		for _, id := range l {
			args = append(args, id)
		}
	}
	q += ` ORDER BY seq LIMIT ?`
	args = append(args, limit+1)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pg := &Page{Items: []Datasource{}}
	var lastSeq int64
	for rows.Next() {
		var d Datasource
		var cfg, created string
		var seq int64
		if err := rows.Scan(&d.ID, &d.Name, &d.Type, &cfg, &created, &seq); err != nil {
			return nil, err
		}
		if len(pg.Items) == limit {
			c := strconv.FormatInt(lastSeq, 10)
			pg.NextCursor = &c
			break
		}
		d.Config = json.RawMessage(cfg)
		d.CreatedAt, _ = time.Parse(time.RFC3339, created)
		d.Capabilities = []string{"query", "test"}
		pg.Items = append(pg.Items, d)
		lastSeq = seq
	}
	return pg, rows.Err()
}

func (s *Service) Delete(ctx context.Context, id string) error {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return apierr.Unauthorized("missing or invalid credentials")
	}
	if !s.allowed(ctx, id) {
		return notFound(id)
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM datasources WHERE tenant = ? AND id = ?`, tn, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return notFound(id)
	}
	if err := s.cfg.Secrets.Delete(ctx, secretName(id)); err != nil {
		return err
	}
	s.audit(ctx, AuditEvent{Action: "delete", DatasourceID: id, Outcome: "ok"})
	return nil
}

// ---- connector calls ----

func (s *Service) instance(ctx context.Context, id string) (connector.Connector, connector.Instance, *Datasource, error) {
	d, err := s.Get(ctx, id)
	if err != nil {
		return nil, connector.Instance{}, nil, err
	}
	c, ok := s.cfg.Registry.Get(d.Type)
	if !ok {
		return nil, connector.Instance{}, nil, apierr.New(http.StatusConflict, "connector_unavailable",
			"the connector for type "+d.Type+" is not installed on this server", "Ask an admin to enable it.")
	}
	sec, err := s.cfg.Secrets.Get(ctx, secretName(id))
	if errors.Is(err, vault.ErrNotFound) {
		sec = map[string]string{}
	} else if err != nil {
		return nil, connector.Instance{}, nil, err
	}
	return c, connector.Instance{ID: d.ID, Config: d.Config, Secrets: sec}, d, nil
}

// redact removes every secret value from a connector error before it reaches a client, a log or the audit trail.
func redact(msg string, secrets map[string]string) string {
	for _, v := range secrets {
		if len(v) >= 3 {
			msg = strings.ReplaceAll(msg, v, "[redacted]")
		}
	}
	return msg
}

type result struct {
	frames []connector.Frame
	err    error
}

// run calls f with the timeout enforced even when a connector ignores its context.
func (s *Service) run(ctx context.Context, f func(ctx context.Context) ([]connector.Frame, error)) ([]connector.Frame, error) {
	_, timeout := s.limits(ctx)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ch := make(chan result, 1)
	go func() {
		defer func() {
			if v := recover(); v != nil {
				ch <- result{err: fmt.Errorf("connector panic: %v", v)}
			}
		}()
		fr, err := f(ctx)
		ch <- result{fr, err}
	}()
	select {
	case r := <-ch:
		return r.frames, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Service) mapErr(ctx context.Context, err error, secrets map[string]string) error {
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return apierr.New(http.StatusGatewayTimeout, "query_timeout", "the datasource did not answer within "+timeoutOf(s, ctx).String(),
			"Narrow the time range or the query.")
	}
	if errors.Is(err, context.Canceled) {
		return apierr.New(499, "canceled", "the request was canceled", "")
	}
	return apierr.New(http.StatusBadGateway, "datasource_error", redact(err.Error(), secrets), "Check the datasource settings with POST /v1/datasources/{id}/test.")
}

// Test checks connectivity. A failing check is a normal answer (ok=false), not an HTTP error.
func (s *Service) Test(ctx context.Context, id string) (map[string]any, error) {
	c, in, d, err := s.instance(ctx, id)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	_, err = s.run(ctx, func(ctx context.Context) ([]connector.Frame, error) { return nil, c.Test(ctx, in) })
	out := map[string]any{"ok": err == nil}
	ev := AuditEvent{Action: "test", DatasourceID: id, Type: d.Type, Outcome: "ok", Duration: time.Since(start)}
	if err != nil {
		msg := s.mapErr(ctx, err, in.Secrets).(*apierr.Error).Message
		out["message"] = msg
		ev.Outcome, ev.Error = "error", msg
	}
	s.audit(ctx, ev)
	return out, nil
}

// Query runs one read-only query: schema checked, row capped, time limited, audited.
func (s *Service) Query(ctx context.Context, id string, req QueryRequest) (*QueryResult, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return nil, apierr.Unauthorized("missing or invalid credentials")
	}
	if !p.HasScope("query") {
		return nil, apierr.Forbidden("insufficient_scope", "this operation needs the 'query' scope", "Use a token that has the query scope.")
	}
	if !s.allowed(ctx, id) {
		s.audit(ctx, AuditEvent{Action: "query", DatasourceID: id, Query: string(req.Query), Outcome: "denied", Error: "not in token allowlist"})
		return nil, notAllowed(id)
	}
	c, in, d, err := s.instance(ctx, id)
	if err != nil {
		return nil, err
	}
	ev := AuditEvent{Action: "query", DatasourceID: id, Type: d.Type, Query: string(req.Query)}
	if det := s.check(c, "query", "query", req.Query); len(det) > 0 {
		ev.Outcome, ev.Error = "error", "invalid query"
		s.audit(ctx, ev)
		return nil, apierr.Validation("the query does not match the datasource's query schema",
			"GET /v1/datasource-types/"+d.Type+" has the query schema.", det...)
	}
	cr := connector.Request{Query: req.Query}
	if req.TimeRange != nil {
		var e1, e2 error
		cr.From, e1 = time.Parse(time.RFC3339, req.TimeRange.From)
		cr.To, e2 = time.Parse(time.RFC3339, req.TimeRange.To)
		if e1 != nil || e2 != nil || cr.To.Before(cr.From) {
			return nil, apierr.Validation("timeRange must be RFC 3339 timestamps with from <= to", "Example: 2026-01-01T00:00:00Z.",
				apierr.Detail{Path: "timeRange", Issue: "invalid"})
		}
	}
	limit := req.MaxRows
	if limit <= 0 {
		limit = DefaultRows
	}
	hardCap, _ := s.limits(ctx)
	limit = min(limit, hardCap)
	cr.MaxRows = limit
	if s.cfg.Guard != nil {
		release, gerr := s.cfg.Guard.Admit(ctx, p.TenantID, p.TokenID, EstimateCost(limit, cr.From, cr.To))
		if gerr != nil {
			ev.Outcome, ev.Error = "denied", apierr.From(gerr).Code
			s.audit(ctx, ev)
			return nil, gerr
		}
		defer release()
	}
	start := time.Now()
	frames, err := s.run(ctx, func(ctx context.Context) ([]connector.Frame, error) { return c.Query(ctx, in, cr) })
	ev.Duration = time.Since(start)
	if err != nil {
		err = s.mapErr(ctx, err, in.Secrets)
		ev.Outcome, ev.Error = "error", apierr.From(err).Message
		s.audit(ctx, ev)
		return nil, err
	}
	res := &QueryResult{Frames: frames}
	if res.Frames == nil {
		res.Frames = []connector.Frame{}
	}
	for i := range res.Frames {
		f := &res.Frames[i]
		for j, col := range f.Values {
			if len(col) > limit {
				f.Values[j] = col[:limit]
				f.Meta.Truncated = true
			}
		}
		if f.Meta.Truncated {
			f.Meta.RowLimit = limit
			res.Warnings = append(res.Warnings, fmt.Sprintf("frame %q truncated to %d rows", f.Name, limit))
			ev.Truncated = true
		}
		f.Meta.Warnings = redactAll(f.Meta.Warnings, in.Secrets)
		f.Meta.ExecutedQuery = redact(f.Meta.ExecutedQuery, in.Secrets)
		if len(f.Values) > 0 && len(f.Values[0]) > ev.Rows {
			ev.Rows = len(f.Values[0])
		}
	}
	ev.Outcome = "ok"
	s.audit(ctx, ev)
	return res, nil
}

func redactAll(in []string, secrets map[string]string) []string {
	for i := range in {
		in[i] = redact(in[i], secrets)
	}
	return in
}

// TypeInfo describes a connector type for GET /v1/datasource-types/{type}.
func (s *Service) TypeInfo(t string) (map[string]any, error) {
	c, ok := s.cfg.Registry.Get(t)
	if !ok {
		return nil, apierr.NotFound("no such datasource type: "+t, "Available types: "+strings.Join(s.cfg.Registry.Types(), ", "))
	}
	obj := func(raw json.RawMessage) any {
		if len(bytes.TrimSpace(raw)) == 0 {
			return map[string]any{}
		}
		return raw
	}
	out := map[string]any{"type": c.Type(), "title": c.Title(),
		"configSchema": obj(c.ConfigSchema()), "secretsSchema": obj(c.SecretsSchema()), "querySchema": obj(c.QuerySchema())}
	if e, ok := c.(interface{ Examples() []map[string]any }); ok {
		out["examples"] = e.Examples()
	}
	return out, nil
}

func timeoutOf(s *Service, ctx context.Context) time.Duration { _, t := s.limits(ctx); return t }
