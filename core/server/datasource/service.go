// Package datasource manages tenant data sources: validated config in its own SQLite database, secrets in the
// vault, and read-only queries through the connector registry with scope, allowlist, row cap, timeout and audit.
package datasource

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"nebula.dev/nebula/core/server/httpapi"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"nebula.dev/nebula/core/schemasafe"
	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/corr"
	"nebula.dev/nebula/core/server/query"
	rdx "nebula.dev/nebula/core/server/redact"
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
	// QueryHash (first 12 hex digits of sha256) and QueryLen describe the full query text, so an audit row can tie to a query without
	// holding the text, which may carry secrets or personal data. Set by the service.
	QueryHash string
	QueryLen  int
	// Identity is the operator's name of a server owned identity this datasource uses (awsCredentials environment), "" when it uses none.
	Identity string
}

// Auditor receives audit events. Record must not block for long and must not fail the request.
type Auditor interface {
	Record(ctx context.Context, e AuditEvent)
}

// StrictAuditor is implemented by an Auditor that can refuse: create, update and delete call RecordStrict before the change commits and
// do not make it when it fails (R142-01), the same rule as the other audited admin writes. Query and denial rows use Record and are never dropped.
type StrictAuditor interface {
	RecordStrict(ctx context.Context, e AuditEvent) error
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

type shadowKey struct{}

// WithShadow marks a query as a shadow run of the query engine (R63-04): it is a second execution of a request the person already made,
// so it does not use the person's cost guard budget a second time, and its audit row says "shadow". Only server code can set it (an
// unexported context key); nothing a client sends is read as this mark.
func WithShadow(ctx context.Context) context.Context {
	return context.WithValue(ctx, shadowKey{}, true)
}

func isShadow(ctx context.Context) bool { v, _ := ctx.Value(shadowKey{}).(bool); return v }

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
	// TypeGate, when set, decides whether the caller's tenant may use a datasource type. It is how a type
	// contributed by an extension is available only where that extension is enabled. Built-in types always pass
	// the gate's caller (the gate is only asked about types whose Source is not "builtin").
	TypeGate func(ctx context.Context, d connector.Descriptor) bool
	// Languages is the query language registry POST /v1/query uses (default query.Default). Extension languages are
	// registered into it, see RegisterManifestTypes.
	Languages *query.Registry
	// Health, when set, turns on the background connection probe and supplies its settings (read at every sweep). See health.go.
	Health func() HealthSettings
	// HealthTick is how often the probe looks for datasources that are due (default 30s). HealthFailureFloor is the least time between
	// two probes of a failing datasource (default 15m). Now replaces the clock. All three exist for tests.
	HealthTick, HealthFailureFloor time.Duration
	Now                            func() time.Time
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

	hm *healthMonitor

	routerOnce sync.Once
	router     *query.Router

	// runQuery is the server path of POST /v1/query (X42.2a). Nil means the router of this service (legacy); the query engine
	// facade installs itself here and decides by its mode. Read at every call, so a hot reloaded mode takes effect at once.
	runQuery atomic.Pointer[QueryRunner]

	// hidden bounds the audit rows of refusals on the language path (R146-01): one principal's probing of datasource ids cannot flood the log.
	hidden hiddenDenials
}

// QueryRunner runs one language query for the POST /v1/query handler.
type QueryRunner func(ctx context.Context, req query.Request) (*query.Result, error)

// SetQueryRunner replaces the function the POST /v1/query handler calls (nil restores the router). It changes no check: the
// runner is expected to end in this service's Query, which keeps every guard (docs/QUERY-ENGINE.md section 8).
func (s *Service) SetQueryRunner(f QueryRunner) {
	if f == nil {
		s.runQuery.Store(nil)
		return
	}
	s.runQuery.Store(&f)
}

// AuthorizeQuery is the authorization step of Query as a function of its own, for the query engine shell: the same principal,
// the same 'query' scope and the same datasource allowlist, with the same errors. It writes no audit row (the shell has its own)
// and touches no data.
func (s *Service) AuthorizeQuery(ctx context.Context, id string) error {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return apierr.Unauthorized("missing or invalid credentials")
	}
	if !p.HasScope("query") {
		return apierr.Forbidden("insufficient_scope", "this operation needs the 'query' scope", "Use a token that has the query scope.")
	}
	if !s.allowed(ctx, id) {
		return notAllowed(id)
	}
	return nil
}

// Datasource is the API shape. It has no secret fields, by construction.
type Datasource struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Type         string   `json:"type"`
	Capabilities []string `json:"capabilities,omitempty"`
	// QueryLanguages are the languages POST /v1/query accepts for this datasource (from its type).
	QueryLanguages []string `json:"queryLanguages"`
	// Default marks the datasource experiences use when the user does not pick one: one per type and tenant.
	Default   bool            `json:"default"`
	Config    json.RawMessage `json:"config,omitempty"`
	CreatedAt time.Time       `json:"createdAt"`
	// CredentialsDropped is set on the answer to an update that changed the connection target: the stored credentials were not carried
	// over to it (they are bound to the target they were given for), so the caller must send fresh ones.
	CredentialsDropped bool `json:"credentialsDropped,omitempty"`
	// Provisioned marks a datasource that `nebula provision` created or took over (G7.2). It cannot be changed or deleted by an ordinary request
	// (409 datasource_provisioned); only a provisioning request (an administrator sending X-Nebula-Source: provision) may. It is not part of any request body.
	Provisioned bool `json:"provisioned"`
}

type CreateRequest struct {
	Name    string            `json:"name"`
	Type    string            `json:"type"`
	Config  json.RawMessage   `json:"config"`
	Secrets map[string]string `json:"secrets"`
	// Default makes this the default datasource of its type. The first datasource of a type is the default anyway.
	Default bool `json:"default"`
}

// UpdateRequest changes a datasource. Absent fields stay as they are. Config, when given, replaces the whole
// config. Secrets are merged over the stored ones: a string sets the field, null removes it. The type cannot change.
type UpdateRequest struct {
	Name    *string            `json:"name"`
	Config  json.RawMessage    `json:"config"`
	Secrets map[string]*string `json:"secrets"`
	Default *bool              `json:"default"`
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
	// M8.3: one default datasource per type and tenant. Existing rows: the oldest of each type becomes the default.
	`ALTER TABLE datasources ADD COLUMN is_default INTEGER NOT NULL DEFAULT 0`,
	`UPDATE datasources SET is_default = 1 WHERE seq IN (SELECT MIN(seq) FROM datasources GROUP BY tenant, type)`,
	`CREATE UNIQUE INDEX datasources_default ON datasources (tenant, type) WHERE is_default = 1`,
	// G7.2: set by a provisioning request only (tenant.Provisioning); an ordinary request cannot change or delete the row while it is 1.
	`ALTER TABLE datasources ADD COLUMN provisioned INTEGER NOT NULL DEFAULT 0`,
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
	s := &Service{db: db, cfg: cfg, log: cfg.Log, hm: newHealthMonitor()}
	s.startHealth()
	return s, nil
}

func (s *Service) Close() error { s.stopHealth(); return s.db.Close() }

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
	comp := schemasafe.NewCompiler()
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

func (s *Service) connectorFor(ctx context.Context, t string) (connector.Connector, error) {
	c, ok := s.cfg.Registry.Get(t)
	if ok && !s.gated(ctx, c) {
		ok = false
	}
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

// lent is the name of the server owned identity a datasource config uses, "" for none.
func lent(c connector.Connector, cfg []byte) string {
	if l, ok := c.(connector.IdentityLender); ok {
		return l.LentIdentity(cfg)
	}
	return ""
}

func (s *Service) audit(ctx context.Context, e AuditEvent) {
	if s.cfg.Auditor == nil {
		return
	}
	s.stamp(ctx, &e)
	s.cfg.Auditor.Record(ctx, e)
}

func (s *Service) stamp(ctx context.Context, e *AuditEvent) {
	p, _ := tenant.PrincipalFrom(ctx)
	e.Tenant, e.User, e.Time = p.TenantID, p.UserID, time.Now().UTC()
	e.Source = tenant.SourceFrom(ctx)
	if isShadow(ctx) {
		e.Source = "shadow"
	}
	if e.Query != "" {
		h := sha256.Sum256([]byte(e.Query))
		e.QueryHash, e.QueryLen = hex.EncodeToString(h[:6]), len(e.Query)
	}
	if len(e.Query) > 2048 {
		e.Query = e.Query[:2048] + "...(truncated)"
	}
}

// auditStrict records a change that must not happen unrecorded. An auditor that cannot refuse (a log only) never fails it.
func (s *Service) auditStrict(ctx context.Context, e AuditEvent) error {
	sa, ok := s.cfg.Auditor.(StrictAuditor)
	if !ok {
		s.audit(ctx, e)
		return nil
	}
	s.stamp(ctx, &e)
	if err := sa.RecordStrict(ctx, e); err != nil {
		s.cfg.Log.Error("datasource audit write failed; the change was refused", "action", e.Action, "err", err)
		return apierr.New(http.StatusServiceUnavailable, "audit_unavailable", "the change was not made because it could not be recorded in the audit log",
			"Retry shortly; if it persists the audit store needs attention.")
	}
	return nil
}

// hiddenDenials counts refusals per principal and minute. The first hiddenDenialRows of a minute each get a row; the rest are counted and
// the first refusal of the next minute carries the number, so a denial is never dropped without a trace.
type hiddenDenials struct {
	mu sync.Mutex
	m  map[string]*hiddenWindow
}

type hiddenWindow struct {
	start      time.Time
	rows       int
	suppressed int
}

const hiddenDenialRows = 20

// take reports whether this refusal gets its own row and how many earlier ones of the previous window were left out.
func (h *hiddenDenials) take(key string, now time.Time) (write bool, carried int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.m == nil {
		h.m = map[string]*hiddenWindow{}
	}
	w := h.m[key]
	if w == nil || now.Sub(w.start) >= time.Minute {
		if len(h.m) > 10000 {
			h.m = map[string]*hiddenWindow{}
		}
		if w != nil {
			carried = w.suppressed
		}
		w = &hiddenWindow{start: now}
		h.m[key] = w
	}
	if w.rows >= hiddenDenialRows {
		w.suppressed++
		return false, 0
	}
	w.rows++
	return true, carried
}

// auditHidden records a refusal on a path that answers 404 for a datasource the caller's token or role may not use (R146-01): the same row as the
// native route's denial (`datasource.query.denied`), no query text. The caller still sees a plain 404, so nothing says the datasource exists.
func (s *Service) auditHidden(ctx context.Context, id string) {
	p, _ := tenant.PrincipalFrom(ctx)
	key := p.TenantID + "|" + p.TokenID + "|" + p.UserID
	write, carried := s.hidden.take(key, time.Now())
	if !write {
		return
	}
	msg := "not in token allowlist"
	if carried > 0 {
		msg += " (" + strconv.Itoa(carried) + " more refusals in the minute before were not listed)"
	}
	s.audit(ctx, AuditEvent{Action: "query", DatasourceID: id, Outcome: "denied", Error: msg})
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

// gated reports whether the caller's tenant may use the type (an extension provided type needs its extension enabled).
func (s *Service) gated(ctx context.Context, c connector.Connector) bool {
	d := connector.Describe(c)
	if d.Source == connector.SourceBuiltin || s.cfg.TypeGate == nil {
		return true
	}
	return s.cfg.TypeGate(ctx, d)
}

// validateSettings checks config and secrets against the type's schemas and the rule that a secret field must
// never be placed in config. path prefixes are the JSON paths reported to the client.
func (s *Service) validateSettings(ctx context.Context, c connector.Connector, cfg []byte, sec map[string]string) []apierr.Detail {
	det := s.check(c, "config", "config", cfg)
	if g, ok := c.(connector.ConfigGuard); ok && len(det) == 0 {
		if err := g.CheckConfig(ctx, cfg); err != nil {
			det = append(det, apierr.Detail{Path: "config", Issue: err.Error()})
		}
	}
	var cm map[string]json.RawMessage
	if json.Unmarshal(cfg, &cm) == nil {
		for _, k := range s.secretKeys(c) {
			if _, bad := cm[k]; bad {
				det = append(det, apierr.Detail{Path: "config/" + k, Issue: "this is a secret: send it in secrets, not config"})
			}
		}
	}
	if sec == nil {
		sec = map[string]string{}
	}
	if g, ok := c.(connector.SecretsGuard); ok && len(det) == 0 {
		if err := g.CheckSecrets(ctx, cfg, sec); err != nil {
			det = append(det, apierr.Detail{Path: "secrets", Issue: err.Error()})
		}
	}
	sb, _ := json.Marshal(sec)
	return append(det, s.check(c, "secrets", "secrets", sb)...)
}

func normConfig(raw json.RawMessage) []byte {
	cfg := bytes.TrimSpace(raw)
	if len(cfg) == 0 || string(cfg) == "null" {
		return []byte(`{}`)
	}
	return cfg
}

func validName(name string) *apierr.Detail {
	if name == "" || len(name) > 128 {
		return &apierr.Detail{Path: "name", Issue: "must be 1 to 128 characters"}
	}
	return nil
}

func (s *Service) Create(ctx context.Context, req CreateRequest, dryRun bool) (*Datasource, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return nil, apierr.Unauthorized("missing or invalid credentials")
	}
	var det []apierr.Detail
	name := strings.TrimSpace(req.Name)
	if d := validName(name); d != nil {
		det = append(det, *d)
	}
	c, err := s.connectorFor(ctx, req.Type)
	if err != nil {
		return nil, err
	}
	cfg := normConfig(req.Config)
	sec := req.Secrets
	if sec == nil {
		sec = map[string]string{}
	}
	det = append(det, s.validateSettings(ctx, c, cfg, sec)...)
	if len(det) > 0 {
		return nil, apierr.Validation("the datasource is invalid", "Fix the listed fields. GET /v1/datasource-types/"+req.Type+" has the schemas.", det...)
	}
	ds := &Datasource{ID: newID(), Name: name, Type: req.Type, Config: json.RawMessage(cfg), CreatedAt: time.Now().UTC().Truncate(time.Second), Provisioned: tenant.Provisioning(ctx)}
	if !ds.Provisioned && req.Default { // R178-01: taking the default flag from a provisioned datasource is a change of it, as in Update (also as a dry run)
		var held string
		if err := s.db.QueryRowContext(ctx, `SELECT name FROM datasources WHERE tenant = ? AND type = ? AND is_default = 1 AND provisioned = 1`, p.TenantID, req.Type).Scan(&held); err == nil {
			return nil, errProvisioned(held)
		}
	}
	s.decorate(ds)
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
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		_ = s.cfg.Secrets.Delete(ctx, secretName(ds.ID))
		return nil, err
	}
	defer tx.Rollback()
	var others int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM datasources WHERE tenant = ? AND type = ?`, p.TenantID, ds.Type).Scan(&others); err != nil {
		_ = s.cfg.Secrets.Delete(ctx, secretName(ds.ID))
		return nil, err
	}
	ds.Default = others == 0 || req.Default
	if ds.Default {
		if _, err := tx.ExecContext(ctx, `UPDATE datasources SET is_default = 0 WHERE tenant = ? AND type = ?`, p.TenantID, ds.Type); err != nil {
			_ = s.cfg.Secrets.Delete(ctx, secretName(ds.ID))
			return nil, err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO datasources (tenant, id, name, type, config, created_at, is_default, provisioned) VALUES (?,?,?,?,?,?,?,?)`,
		p.TenantID, ds.ID, ds.Name, ds.Type, string(cfg), ds.CreatedAt.Format(time.RFC3339), b2i(ds.Default), b2i(ds.Provisioned))
	if err == nil {
		if aerr := s.auditStrict(ctx, AuditEvent{Action: "create", DatasourceID: ds.ID, Type: ds.Type, Outcome: "ok", Identity: lent(c, cfg)}); aerr != nil {
			_ = s.cfg.Secrets.Delete(ctx, secretName(ds.ID))
			return nil, aerr
		}
		err = tx.Commit()
	}
	if err != nil {
		_ = s.cfg.Secrets.Delete(ctx, secretName(ds.ID))
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, apierr.Conflict("datasource_exists", "a datasource named "+strconv.Quote(name)+" already exists", "Pick another name.")
		}
		return nil, err
	}
	s.log.Info("datasource created", "tenant", p.TenantID, "id", ds.ID, "type", ds.Type)
	return ds, nil
}

// errProvisioned is the answer to an ordinary change of a provisioned datasource (G7.2). The name is the operator's own, never a secret.
func errProvisioned(name string) error {
	return apierr.Conflict("datasource_provisioned", "the datasource "+strconv.Quote(name)+" is managed by provisioning and cannot be changed or deleted here",
		"Change it in the provisioning file and run `nebula provision`; a change made here would be undone by the next run.")
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Update changes name, config, secrets or the default flag of a datasource. The merged result is validated
// against the type's schemas exactly like a create. A secret is changed or removed by naming it; the others stay.
func (s *Service) Update(ctx context.Context, id string, req UpdateRequest, dryRun bool) (*Datasource, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return nil, apierr.Unauthorized("missing or invalid credentials")
	}
	cur, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	prov := tenant.Provisioning(ctx)
	if cur.Provisioned && !prov { // also on a dry run: it answers as the real request would
		return nil, errProvisioned(cur.Name)
	}
	if !prov && req.Default != nil && *req.Default && !cur.Default { // making this the default takes the flag from the current default
		var held string
		if err := s.db.QueryRowContext(ctx, `SELECT name FROM datasources WHERE tenant = ? AND type = ? AND is_default = 1 AND provisioned = 1`, p.TenantID, cur.Type).Scan(&held); err == nil {
			return nil, errProvisioned(held)
		}
	}
	c, err := s.connectorFor(ctx, cur.Type)
	if err != nil {
		return nil, err
	}
	var det []apierr.Detail
	next := *cur
	next.Provisioned = cur.Provisioned || prov // a provisioning request that changes a datasource takes it over
	if req.Name != nil {
		next.Name = strings.TrimSpace(*req.Name)
		if d := validName(next.Name); d != nil {
			det = append(det, *d)
		}
	}
	cfg := []byte(cur.Config)
	if len(bytes.TrimSpace(req.Config)) > 0 {
		cfg = normConfig(req.Config)
		next.Config = json.RawMessage(cfg)
	}
	old, gerr := s.cfg.Secrets.Get(ctx, secretName(id))
	if gerr != nil && !errors.Is(gerr, vault.ErrNotFound) {
		return nil, gerr
	}
	sec := map[string]string{}
	// A credential belongs to the target it was given for. When the connection settings change (another URL, host, region, auth type,
	// TLS trust, anything the type does not declare harmless), the stored secrets are NOT carried over: otherwise a config-only update
	// could aim the stored token at a host the caller controls and read it back with a test or a query.
	dropped := len(old) > 0 && connectionChanged(c, cur.Config, cfg)
	if !dropped {
		for k, v := range old {
			sec[k] = v
		}
	}
	for k, v := range req.Secrets {
		if v == nil {
			delete(sec, k)
		} else {
			sec[k] = *v
		}
	}
	vd := s.validateSettings(ctx, c, cfg, sec)
	if dropped && len(vd) > 0 {
		only := true // an invalid config is reported as such; credential_required is for a valid target that lacks its credentials
		for _, d := range vd {
			only = only && strings.HasPrefix(d.Path, "secrets")
		}
		if only {
			return nil, credentialRequired(cur.Type, vd)
		}
	}
	det = append(det, vd...)
	if req.Default != nil && !*req.Default && cur.Default {
		det = append(det, apierr.Detail{Path: "default", Issue: "a type always has a default; make another datasource the default instead"})
	}
	if len(det) > 0 {
		return nil, apierr.Validation("the datasource is invalid", "Fix the listed fields. GET /v1/datasource-types/"+cur.Type+" has the schemas.", det...)
	}
	if req.Default != nil && *req.Default {
		next.Default = true
	}
	s.decorate(&next)
	next.CredentialsDropped = dropped && len(req.Secrets) == 0
	if dryRun {
		return &next, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if next.Default && !cur.Default {
		if _, err := tx.ExecContext(ctx, `UPDATE datasources SET is_default = 0 WHERE tenant = ? AND type = ?`, p.TenantID, cur.Type); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE datasources SET name = ?, config = ?, is_default = ?, provisioned = ? WHERE tenant = ? AND id = ?`,
		next.Name, string(next.Config), b2i(next.Default), b2i(next.Provisioned), p.TenantID, id); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, apierr.Conflict("datasource_exists", "a datasource named "+strconv.Quote(next.Name)+" already exists", "Pick another name.")
		}
		return nil, err
	}
	if err := s.auditStrict(ctx, AuditEvent{Action: "update", DatasourceID: id, Type: cur.Type, Outcome: "ok", Identity: lent(c, cfg)}); err != nil {
		return nil, err
	}
	switch {
	case dropped && len(sec) == 0:
		if err := s.cfg.Secrets.Delete(ctx, secretName(id)); err != nil && !errors.Is(err, vault.ErrNotFound) {
			return nil, err
		}
	case len(req.Secrets) > 0 || dropped:
		if err := s.cfg.Secrets.Put(ctx, secretName(id), sec); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.healthForget(p.TenantID, id, false)
	return &next, nil
}

// harmlessConfigKeys are settings that cannot move a credential to another place: limits and the narrowing allowlist. A type may add to
// the list, or take a key off it, with `"x-nebula-endpoint": false` / `true` on the property of its configSchema. Everything else counts
// as part of the connection target, so an unknown field of an extension type fails closed.
var harmlessConfigKeys = map[string]bool{"timeoutSeconds": true, "pageSize": true, "maxResponseBytes": true, "allowedAddressRanges": true, "maxRows": true}

// connectionChanged reports whether the new config differs from the stored one in any field that is part of the connection target.
func connectionChanged(c connector.Connector, oldCfg, newCfg []byte) bool {
	var o, n map[string]any
	if json.Unmarshal(oldCfg, &o) != nil || json.Unmarshal(newCfg, &n) != nil {
		return true
	}
	var schema struct {
		Properties map[string]struct {
			Endpoint *bool `json:"x-nebula-endpoint"`
		} `json:"properties"`
	}
	_ = json.Unmarshal(c.ConfigSchema(), &schema)
	keys := map[string]bool{}
	for k := range o {
		keys[k] = true
	}
	for k := range n {
		keys[k] = true
	}
	for k := range keys {
		if reflect.DeepEqual(o[k], n[k]) {
			continue
		}
		harmless := harmlessConfigKeys[k]
		if p, ok := schema.Properties[k]; ok && p.Endpoint != nil {
			harmless = !*p.Endpoint
		}
		if !harmless {
			return true
		}
	}
	return false
}

func credentialRequired(typ string, det []apierr.Detail) *apierr.Error {
	e := apierr.New(http.StatusUnprocessableEntity, "credential_required",
		"the connection target changed, so the stored credentials were not carried over and the new settings need credentials",
		"Send the credentials again in secrets together with the new config (GET /v1/datasource-types/"+typ+" has the credential schema). Nothing was changed.")
	e.Details = det
	return e
}

// decorate fills the fields derived from the type: capabilities and query languages.
func (s *Service) decorate(d *Datasource) {
	d.Capabilities, d.QueryLanguages = []string{"query", "test"}, []string{}
	if c, ok := s.cfg.Registry.Get(d.Type); ok {
		desc := connector.Describe(c)
		d.Capabilities, d.QueryLanguages = desc.Capabilities, desc.QueryLanguages
	}
}

func (s *Service) scan(r interface{ Scan(...any) error }, extra ...any) (*Datasource, error) {
	var d Datasource
	var cfg, created string
	var def, prov int
	dest := append([]any{&d.ID, &d.Name, &d.Type, &cfg, &created, &def, &prov}, extra...)
	if err := r.Scan(dest...); err != nil {
		return nil, err
	}
	d.Config = json.RawMessage(cfg)
	d.CreatedAt, _ = time.Parse(time.RFC3339, created)
	d.Default = def == 1
	d.Provisioned = prov == 1
	s.decorate(&d)
	return &d, nil
}

const cols = `id, name, type, config, created_at, is_default, provisioned`

func (s *Service) Get(ctx context.Context, id string) (*Datasource, error) {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return nil, apierr.Unauthorized("missing or invalid credentials")
	}
	if !s.allowed(ctx, id) { // do not reveal whether a hidden datasource exists
		return nil, notFound(id)
	}
	d, err := s.scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM datasources WHERE tenant = ? AND id = ?`, tn, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFound(id)
	}
	return d, err
}

// List returns the tenant's datasources, optionally of one type. Datasources of a type that is no longer
// available to the tenant (its extension was disabled) are still listed so they can be edited or removed.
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
		var seq int64
		d, err := s.scan(rows, &seq)
		if err != nil {
			return nil, err
		}
		if len(pg.Items) == limit {
			c := strconv.FormatInt(lastSeq, 10)
			pg.NextCursor = &c
			break
		}
		pg.Items = append(pg.Items, *d)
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
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var typ, name string
	var def, prov int
	if err := tx.QueryRowContext(ctx, `SELECT type, is_default, provisioned, name FROM datasources WHERE tenant = ? AND id = ?`, tn, id).Scan(&typ, &def, &prov, &name); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return notFound(id)
		}
		return err
	}
	if prov == 1 && !tenant.Provisioning(ctx) {
		return errProvisioned(name)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM datasources WHERE tenant = ? AND id = ?`, tn, id); err != nil {
		return err
	}
	if def == 1 { // promote the oldest remaining datasource of the type
		if _, err := tx.ExecContext(ctx, `UPDATE datasources SET is_default = 1 WHERE tenant = ? AND type = ? AND seq = (SELECT MIN(seq) FROM datasources WHERE tenant = ? AND type = ?)`, tn, typ, tn, typ); err != nil {
			return err
		}
	}
	if err := s.auditStrict(ctx, AuditEvent{Action: "delete", DatasourceID: id, Type: typ, Outcome: "ok"}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := s.cfg.Secrets.Delete(ctx, secretName(id)); err != nil {
		return err
	}
	s.healthForget(tn, id, true)
	return nil
}

// DefaultFor returns the default datasource of a type for the caller's tenant ("" when there is none or the
// token's allowlist does not include it).
func (s *Service) DefaultFor(ctx context.Context, typ string) (string, error) {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return "", apierr.Unauthorized("missing or invalid credentials")
	}
	var id string
	err = s.db.QueryRowContext(ctx, `SELECT id FROM datasources WHERE tenant = ? AND type = ? AND is_default = 1`, tn, typ).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !s.allowed(ctx, id)) {
		return "", nil
	}
	return id, err
}

// ---- connector calls ----

func (s *Service) instance(ctx context.Context, id string) (connector.Connector, connector.Instance, *Datasource, error) {
	d, err := s.Get(ctx, id)
	if err != nil {
		return nil, connector.Instance{}, nil, err
	}
	c, ok := s.cfg.Registry.Get(d.Type)
	if ok && !s.gated(ctx, c) {
		ok = false
	}
	if !ok {
		return nil, connector.Instance{}, nil, apierr.New(http.StatusConflict, "connector_unavailable",
			"the connector for type "+d.Type+" is not installed or not enabled", "Ask an admin to install or enable the extension that provides it.")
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
//
// S-078: the datasource's own stored secrets are removed first (any value, whatever it looks like), then the text passes the redaction
// library, (the credential floor only: internal addresses stay for the operator and the administrator) which removes credential shapes the service never stored: connection strings and DSNs with a password, basic-auth URLs,
// tokens, an Authorization header a proxy echoed, key ids and signatures. Every place that returns or logs connector text uses this.
func redact(msg string, secrets map[string]string) string {
	for _, v := range secrets {
		if len(v) >= 3 {
			msg = strings.ReplaceAll(msg, v, "[redacted]")
		}
	}
	return rdx.Credentials(msg)
}

// redactAPI returns e with every text passed through redact (R63-01: a connector may build an apierr from upstream text, which
// must not skip the rule). The status and the code stay; the error is copied, never changed in place; an unchanged error is returned as it is.
func redactAPI(e *apierr.Error, secrets map[string]string) *apierr.Error {
	msg, hint := redact(e.Message, secrets), redact(e.Hint, secrets)
	changed := msg != e.Message || hint != e.Hint
	det, copied := e.Details, false
	for i, d := range e.Details {
		if iss := redact(d.Issue, secrets); iss != d.Issue {
			if !copied {
				det, copied = append([]apierr.Detail(nil), e.Details...), true
			}
			det[i].Issue, changed = iss, true
		}
	}
	if !changed {
		return e
	}
	out := *e
	out.Message, out.Hint, out.Details = msg, hint, det
	return &out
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
		return redactAPI(ae, secrets)
	}
	if errors.Is(err, connector.ErrBackendUnavailable) {
		return apierr.New(http.StatusNotImplemented, "datasource_type_backend_unavailable", redact(err.Error(), secrets), "Install or enable a build of the extension that includes its server component.")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return apierr.New(http.StatusGatewayTimeout, "query_timeout", "the datasource did not answer within "+timeoutOf(s, ctx).String(),
			"Narrow the time range or the query.")
	}
	if errors.Is(err, context.Canceled) {
		return apierr.New(499, "canceled", "the request was canceled", "")
	}
	if isTransportErr(err) {
		// R47-05: dial, DNS, TLS and redirect failures name internal hosts and ports. Viewers get a fixed sentence and
		// the request id; the text stays in the server log for the operator.
		rid := httpapi.RequestID(ctx)
		s.log.Warn("datasource transport error", "requestId", rid, "err", redact(err.Error(), secrets))
		msg := "the datasource could not be reached"
		if rid != "" {
			msg += " (request " + rid + ")"
		}
		return apierr.New(http.StatusBadGateway, "datasource_unreachable", msg, "Ask an administrator to check the datasource address and network; the details are in the server log under this request id.")
	}
	return apierr.New(http.StatusBadGateway, "datasource_error", redact(err.Error(), secrets), "Check the datasource settings with POST /v1/datasources/{id}/test.")
}

// isTransportErr reports connection level failures (dial, DNS, TLS, refused redirect) as opposed to an answer from the upstream.
func isTransportErr(err error) bool {
	var (
		ne  net.Error
		dns *net.DNSError
		op  *net.OpError
		ue  *url.Error
		cv  *tls.CertificateVerificationError
		ra  x509.UnknownAuthorityError
		hn  x509.HostnameError
	)
	return errors.As(err, &ne) || errors.As(err, &dns) || errors.As(err, &op) || errors.As(err, &ue) ||
		errors.As(err, &cv) || errors.As(err, &ra) || errors.As(err, &hn) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET)
}

// Test checks connectivity. A failing check is a normal answer (ok=false), not an HTTP error.
func (s *Service) Test(ctx context.Context, id string) (map[string]any, error) {
	c, in, d, err := s.instance(ctx, id)
	if err != nil {
		return nil, err
	}
	if !connector.Describe(c).TestConnection {
		return map[string]any{"ok": true, "message": "this datasource type has no connection test"}, nil
	}
	start := time.Now()
	_, err = s.run(ctx, func(ctx context.Context) ([]connector.Frame, error) { return nil, c.Test(ctx, in) })
	out := map[string]any{"ok": err == nil}
	ev := AuditEvent{Action: "test", DatasourceID: id, Type: d.Type, Outcome: "ok", Duration: time.Since(start), Identity: lent(c, d.Config)}
	if err != nil {
		msg := s.mapErr(ctx, err, in.Secrets).(*apierr.Error).Message
		out["message"] = msg
		ev.Outcome, ev.Error = "error", msg
	}
	s.audit(ctx, ev)
	return out, nil
}

// Query runs one read-only query: schema checked, row capped, time limited, audited. It is the query path span of X43.2
// ("datasource.query"): datasource id, type, rows and the hash and length of the query text, never the text.
func (s *Service) Query(ctx context.Context, id string, req QueryRequest) (*QueryResult, error) {
	ctx, sp := corr.Start(ctx, "datasource.query")
	sp.Set("datasource.id", id)
	if sp != nil {
		sum := sha256.Sum256(req.Query)
		sp.Set("query.hash", hex.EncodeToString(sum[:6])).Set("query.len", len(req.Query))
	}
	res, err := s.query(ctx, id, req)
	if res != nil {
		rows := 0
		for _, f := range res.Frames {
			if len(f.Values) > 0 {
				rows += len(f.Values[0])
			}
		}
		sp.Set("rows", rows)
	}
	sp.End(err)
	return res, err
}

func (s *Service) query(ctx context.Context, id string, req QueryRequest) (*QueryResult, error) {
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
	ev := AuditEvent{Action: "query", DatasourceID: id, Type: d.Type, Query: string(req.Query), Identity: lent(c, d.Config)}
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
	if s.cfg.Guard != nil && !isShadow(ctx) {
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

// TypeSummary is one entry of GET /v1/datasource-types: the type's descriptor plus what the tenant has of it.
type TypeSummary struct {
	connector.Descriptor
	DatasourceCount     int    `json:"datasourceCount"`
	DefaultDatasourceID string `json:"defaultDatasourceId,omitempty"`
}

// Types lists the datasource types available to the caller, with how many datasources the tenant has of each and
// which one is the default. Types from extensions that are not enabled for the tenant are left out.
func (s *Service) Types(ctx context.Context) ([]TypeSummary, error) {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return nil, apierr.Unauthorized("missing or invalid credentials")
	}
	count, def := map[string]int{}, map[string]string{}
	rows, err := s.db.QueryContext(ctx, `SELECT type, id, is_default FROM datasources WHERE tenant = ?`, tn)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t, id string
		var d int
		if err := rows.Scan(&t, &id, &d); err != nil {
			return nil, err
		}
		if !s.allowed(ctx, id) {
			continue
		}
		count[t]++
		if d == 1 {
			def[t] = id
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []TypeSummary{}
	for _, d := range s.cfg.Registry.Descriptors() {
		if c, ok := s.cfg.Registry.Get(d.ID); !ok || !s.gated(ctx, c) {
			continue
		}
		out = append(out, TypeSummary{Descriptor: d, DatasourceCount: count[d.ID], DefaultDatasourceID: def[d.ID]})
	}
	return out, nil
}

// TypeInfo describes one type for GET /v1/datasource-types/{type}: the descriptor, plus the older field names
// (type, title, secretsSchema) and the examples a connector may publish.
func (s *Service) TypeInfo(ctx context.Context, t string) (map[string]any, error) {
	c, err := s.connectorFor(ctx, t)
	if err != nil {
		return nil, apierr.NotFound("no such datasource type: "+t, "List the types with GET /v1/datasource-types.")
	}
	d := connector.Describe(c)
	out := map[string]any{"id": d.ID, "label": d.Label, "source": d.Source, "type": d.ID, "title": d.Label,
		"configSchema": d.ConfigSchema, "credentialSchema": d.CredentialSchema, "secretsSchema": d.CredentialSchema, "querySchema": d.QuerySchema,
		"capabilities": d.Capabilities, "queryLanguages": d.QueryLanguages, "testConnection": d.TestConnection}
	if e, ok := c.(interface{ Examples() []map[string]any }); ok {
		out["examples"] = e.Examples()
	}
	return out, nil
}

func timeoutOf(s *Service, ctx context.Context) time.Duration { _, t := s.limits(ctx); return t }
