package workflow

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/corr"
	"nebula.dev/nebula/core/server/query"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/tenant"
)

// Configuration keys (registered in cmd/nebula/wire_workflow.go).
const (
	KeyEnabled         = "workflow.enabled"
	KeyMaxConcurrent   = "workflow.max_concurrent_runs"
	KeyMaxPerTenant    = "workflow.max_concurrent_runs_per_tenant"
	KeyMaxPerStarter   = "workflow.max_concurrent_runs_per_person"
	KeyMaxQueued       = "workflow.max_queued_runs_per_tenant"
	KeyQueueTimeoutSec = "workflow.queue_timeout_seconds"
	KeyRunsPerDay      = "workflow.max_runs_per_day"
	KeyMaxRuntimeSec   = "workflow.max_runtime_seconds"
	KeyRetentionDays   = "workflow.run_retention_days"
	KeyStepRecords     = "workflow.max_step_records_per_run"
	KeyHeartbeatMs     = "workflow.heartbeat_ms"
	KeyExecutor        = "workflow.executor"
	KeyAllowWeak       = "workflow.process_allow_weak_isolation"
)

// Limits are the operator ceilings; a definition can only ask for less (WORKFLOWS 3.6). Read per call (the configuration is hot).
type Limits struct {
	Enabled         bool
	MaxConcurrent   int // runs executing at once on this server
	MaxPerTenant    int
	MaxPerStarter   int
	MaxQueued       int // waiting runs per tenant; more are refused at the start
	QueueTimeout    time.Duration
	RunsPerDay      int // per tenant, counted over the last 24 hours
	MaxRuntime      time.Duration
	StepTimeout     time.Duration
	RetentionDays   int
	MaxStepRecords  int
	MaxRows         int
	MaxQueries      int
	MaxRetries      int
	MemoryMB        int
	Heartbeat       time.Duration
	MissedBeats     int
	StartTimeout    time.Duration // how long a worker may take to send its first message
	StepGrace       time.Duration
	CancelGrace     time.Duration
	MaxMessageBytes int
	MaxWriteBytes   int
	MaxViolations   int
	SyncWaitMax     time.Duration
}

// DefaultLimits are the conservative values used when no configuration is wired.
func DefaultLimits() Limits {
	return Limits{Enabled: true, MaxConcurrent: 16, MaxPerTenant: 8, MaxPerStarter: 4, MaxQueued: 50, QueueTimeout: time.Minute, RunsPerDay: 2000,
		MaxRuntime: 24 * time.Hour, StepTimeout: 5 * time.Minute, RetentionDays: 30, MaxStepRecords: 5000, MaxRows: 1000000, MaxQueries: 1000, MaxRetries: 100,
		MemoryMB: 1024, Heartbeat: 2 * time.Second, MissedBeats: 3, StartTimeout: 10 * time.Second, StepGrace: 2 * time.Second, CancelGrace: 2 * time.Second,
		MaxMessageBytes: 4 << 20, MaxWriteBytes: 16 << 20, MaxViolations: 5, SyncWaitMax: 60 * time.Second}
}

// Auditor records audit entries (the audit log). A nil auditor makes every state change fail closed.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Backends is what steps reach, always through the control plane and always as the run's identity. Query goes through the language
// router and datasource.Service.Query (X42's facade replaces it later behind the same call). The others are not connected yet in a
// stock server: they answer unavailable until the extensions that own the targets register.
type Backends interface {
	Query(ctx context.Context, req query.Request) (*query.Result, error)
	Write(ctx context.Context, w WriteCall) (int64, error)
	Refresh(ctx context.Context, kind, resource string, args map[string]any) (any, error)
	Action(ctx context.Context, extension, action string, args map[string]any) (any, error)
}

// WriteCall is one write the control plane applies after it checked the step, the target, the key and the identity.
type WriteCall struct {
	Target         Target
	Mode           string
	KeyColumns     []string
	IdempotencyKey string
	Frames         json.RawMessage
	MaxRows        int
}

// ErrUnavailable is what the stock backends answer for a target that is not connected.
var ErrUnavailable = errors.New("workflow: not available")

// PrincipalResolver returns the current rights of a person (for run as user: a role removed mid run denies the next step, for
// creator delegations: the creator's rights now). ok false means the person is gone or disabled.
type PrincipalResolver interface {
	Resolve(ctx context.Context, tenantID, userID string) (p tenant.Principal, ok bool, err error)
}

// ServiceIdentities is the interface to the service identity module (X35.3c). Without it a definition that runs as a service identity
// validates and is stored, and a start is refused with a plain message. The implementation is a control plane call: no credential exists on
// this path, the principal is minted for the run (SERVICE-IDENTITIES 5, 6) and every call re-checks the binding live.
type ServiceIdentities interface {
	// Principal mints the run principal for the identity bound to the workflow: its ceiling narrowed to the scopes the run asks for. Hash is the
	// binding hash of exactly the version that runs; a bound workflow whose hash changed, or whose binder lost the right, is refused.
	Principal(ctx context.Context, r IdentityRequest) (tenant.Principal, error)
}

// IdentityRequest is what the workflow service tells the identity module for one mint.
type IdentityRequest struct {
	Tenant   string
	Workflow string
	Identity string
	RunID    string
	Scopes   []string
	Hash     string
}

// Options configure the service.
type Options struct {
	Authz      *authz.Engine
	Audit      Auditor
	Backends   Backends
	Executor   Executor
	Limits     func(ctx context.Context) Limits
	Principals PrincipalResolver
	Identities ServiceIdentities
	// Level returns the security level of the tenant (open, standard, strict, hardened); it sets the delegation lifetime ceiling
	// (SECURITY-LEVELS C14: 1 year, 90, 30 and 7 days). Nil means standard until X37.2 lands.
	Level func(ctx context.Context, tenantID string) string
	// StepUp reports whether the caller confirmed their identity again recently (X37 step-up). Nil means never: approving a stored
	// authority at standard and strict then fails closed.
	StepUp func(ctx context.Context, p tenant.Principal) bool
	Redact *redact.Engine
	Log    *slog.Logger
	Now    func() time.Time
}

// Service is the workflow control plane.
type Service struct {
	o      Options
	db     *db
	log    *slog.Logger
	mu     sync.Mutex
	runs   map[string]*runCtl // active runs by tenant/id
	queue  []*runCtl
	nrun   int
	closed bool
	wg     sync.WaitGroup
}

// Open opens <dir>/workflow.db (memory for an empty dir), marks runs a previous process left unfinished as failed, and returns the
// service. Runs in progress at a restart fail as executor_lost (WORKFLOWS 15, decision 4).
func Open(dir string, o Options) (*Service, error) {
	d, err := openDB(dir)
	if err != nil {
		return nil, err
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Limits == nil {
		o.Limits = func(context.Context) Limits { return DefaultLimits() }
	}
	if o.Executor == nil {
		o.Executor = NewInProc()
	}
	if o.Redact == nil {
		o.Redact = redact.Default()
	}
	if o.Backends == nil {
		o.Backends = unavailableBackends{}
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	s := &Service{o: o, db: d, log: o.Log, runs: map[string]*runCtl{}}
	ctx := context.Background()
	lost, err := d.failInterrupted(ctx, o.Now())
	if err != nil {
		d.Close()
		return nil, err
	}
	for _, x := range lost {
		s.auditSystem(ctx, x.Tenant, "workflow.run.finish", "workflow-run/"+x.Run.ID, "failed", map[string]any{"state": StateFailed, "errorClass": x.Run.Error.Class, "workflow": x.Run.Workflow.ID, "restart": true})
	}
	if len(lost) > 0 {
		s.log.Warn("workflow: runs interrupted by a restart were marked failed", "count", len(lost))
	}
	l := o.Limits(ctx)
	_ = d.prune(ctx, o.Now().AddDate(0, 0, -max(l.RetentionDays, 1)), o.Now().AddDate(0, 0, -max(l.RetentionDays, 1)))
	return s, nil
}

// Close stops accepting runs, cancels the running ones and closes the database.
func (s *Service) Close() error {
	s.mu.Lock()
	s.closed = true
	var active []*runCtl
	for _, rc := range s.runs {
		active = append(active, rc)
	}
	for _, rc := range s.queue {
		active = append(active, rc)
	}
	s.mu.Unlock()
	for _, rc := range active {
		rc.decide(StateFailed, ClassUnavailable, "shutdown", "The server is shutting down.", "")
	}
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	return s.db.Close()
}

type unavailableBackends struct{}

func (unavailableBackends) Query(context.Context, query.Request) (*query.Result, error) {
	return nil, fmt.Errorf("%w: no data source is connected to the workflow engine", ErrUnavailable)
}
func (unavailableBackends) Write(context.Context, WriteCall) (int64, error) {
	return 0, fmt.Errorf("%w: writing to indexes and datasets is not connected yet", ErrUnavailable)
}
func (unavailableBackends) Refresh(context.Context, string, string, map[string]any) (any, error) {
	return nil, fmt.Errorf("%w: refreshing this kind of item is not connected yet", ErrUnavailable)
}
func (unavailableBackends) Action(context.Context, string, string, map[string]any) (any, error) {
	return nil, fmt.Errorf("%w: extension actions are not connected to workflows yet", ErrUnavailable)
}

// ---- helpers shared by the operations ----

var b32 = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

func newID(prefix string, n int) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	s := b32.EncodeToString(b)
	return prefix + s[:n]
}

func newRunID() string { return newID("r_", 26) }

func principalOf(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok || p.UserID == "" {
		return p, apierr.Unauthorized("missing or invalid credentials")
	}
	return p, nil
}

func (s *Service) ref(tenantID, id string) authz.Ref {
	return authz.Ref{Tenant: tenantID, Type: authz.WorkflowType, ID: id}
}

// denial turns a refused decision into the public error: hidden is the same 404 as a missing item (no existence oracle).
func denial(d authz.Decision) error {
	switch {
	case d.Err != nil:
		return apierr.Internal()
	case d.Hidden:
		return apierr.NotFound("no such workflow", "It may not exist, or you may not have access to it.")
	case d.Reason == "ceiling":
		return apierr.Forbidden("insufficient_scope", "this credential is not allowed to do that", "Use a session or a token with the run scope to start a workflow.")
	}
	return apierr.Forbidden("forbidden_resource", "you do not have access to do that", "Ask the owner of the workflow for access.")
}

func (s *Service) need(ctx context.Context, ap authz.Principal, action, id string) error {
	if s.o.Authz == nil {
		return apierr.Internal() // fail closed: no engine, no access
	}
	d := s.o.Authz.Can(ctx, ap, action, s.ref(ap.Tenant, id))
	if !d.Allow {
		s.auditDenied(ctx, ap, "workflow."+action, id, d.Reason)
		return denial(d)
	}
	return nil
}

func (s *Service) auditDenied(ctx context.Context, ap authz.Principal, action, id, reason string) {
	if s.o.Audit != nil {
		_ = s.o.Audit.Record(ctx, audit.Entry{Action: action, Target: "workflow/" + id, Outcome: "denied", Tenant: ap.Tenant, Actor: ap.ID, Detail: map[string]any{"reason": reason}})
	}
}

// auditThen records the audit row first and only then commits: when the log cannot take the row, nothing changes (S-066).
func (s *Service) auditThen(ctx context.Context, e audit.Entry, commit func() error) error {
	if s.o.Audit == nil {
		return apierr.New(503, "audit_unavailable", "the audit log is not available", "Try again later; nothing was changed.")
	}
	e.Outcome = "ok"
	if err := s.o.Audit.Record(ctx, e); err != nil {
		return apierr.New(503, "audit_unavailable", "the audit log is not available", "Try again later; nothing was changed.")
	}
	if err := commit(); err != nil {
		e.Outcome = "failed"
		_ = s.o.Audit.Record(ctx, e)
		return err
	}
	return nil
}

func (s *Service) auditSystem(ctx context.Context, tenantID, action, target, outcome string, detail map[string]any) {
	if s.o.Audit == nil {
		return
	}
	if err := s.o.Audit.Record(ctx, audit.Entry{Action: action, Target: target, Outcome: outcome, Tenant: tenantID, Actor: "_system", Detail: detail}); err != nil {
		s.log.Warn("workflow: audit row not written", "action", action, "err", err.Error())
	}
}

func validationError(ps []Problem) error {
	d := make([]apierr.Detail, 0, len(ps))
	for _, p := range ps {
		d = append(d, apierr.Detail{Path: p.Path, Issue: p.Code + ": " + p.Message})
	}
	return apierr.Validation("the workflow definition has problems", "Fix the listed rules (WF codes); docs/WORKFLOWS.md section 3.9 explains each.", d...)
}

func (s *Service) validateOpts(ctx context.Context, tenantID string) ValidateOptions {
	return ValidateOptions{Resolve: func(id string) (*Definition, bool) {
		w, err := s.db.getDef(ctx, tenantID, id, 0)
		if err != nil {
			return nil, false
		}
		d, err := ParseDefinition(w.Definition)
		return d, err == nil
	}}
}

// ValidateDoc validates a document for the caller's tenant (the validate operation, and dry run of create and update).
func (s *Service) ValidateDoc(ctx context.Context, raw []byte) ([]Problem, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	ps, _ := Validate(raw, s.validateOpts(ctx, p.TenantID))
	if ps == nil {
		ps = []Problem{}
	}
	return ps, nil
}

// ---- definitions ----

// Create stores a new definition owned by the caller. dry validates only.
func (s *Service) Create(ctx context.Context, raw []byte, dry bool) (*Workflow, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	ap := authz.FromTenant(p)
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	ps, def := Validate(raw, s.validateOpts(ctx, p.TenantID))
	if len(ps) > 0 {
		return nil, validationError(ps)
	}
	if d := s.o.Authz.Can(ctx, ap, authz.Create, authz.Ref{Tenant: p.TenantID, Type: authz.WorkflowType}); !d.Allow {
		s.auditDenied(ctx, ap, "workflow.create", def.ID, d.Reason)
		return nil, denial(d)
	}
	if def.Run.As.Kind != "user" && p.AuthMethod != tenant.AuthSession {
		// a stored identity is bound by a person at a browser (WORKFLOWS 4.3): tokens do not bind
		return nil, apierr.Forbidden("session_required", "binding a stored identity needs a signed-in session", "Sign in and save the workflow again.")
	}
	hash := Hash(raw)
	w := &Workflow{ID: def.ID, Title: def.Title, Hash: hash, Owner: p.UserID, Definition: json.RawMessage(raw), AsKind: def.Run.As.Kind}
	if dry {
		w.Version = 1
		return w, nil
	}
	now := s.o.Now()
	err = s.auditThen(ctx, audit.Entry{Action: "workflow.create", Target: "workflow/" + def.ID, Detail: map[string]any{"hash": hash, "runAs": def.Run.As.Kind, "steps": countSteps(def)}}, func() error {
		if err := s.o.Authz.Create(ctx, ap, s.ref(p.TenantID, def.ID), authz.CreateOpts{}); err != nil {
			return err
		}
		v, err := s.db.putDef(ctx, p.TenantID, def.ID, p.UserID, p.UserID, raw, hash, true, 0, now)
		if err != nil {
			_ = s.o.Authz.Remove(ctx, s.ref(p.TenantID, def.ID))
			return err
		}
		w.Version = v
		return nil
	})
	if err != nil {
		if errors.Is(err, authz.ErrExists) {
			return nil, apierr.Conflict("already_exists", "a workflow with that id already exists", "Choose another id.")
		}
		return nil, mapErr(err)
	}
	w.CreatedAt, w.UpdatedAt, w.UpdatedBy = now, now, p.UserID
	return w, nil
}

func countSteps(d *Definition) int {
	n := 0
	Walk(d.Steps, 1, func(Step, int) { n++ })
	return n
}

func mapErr(err error) error {
	var ae *apierr.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ae):
		return err
	case errors.Is(err, ErrNotFound):
		return apierr.NotFound("no such workflow", "It may not exist, or you may not have access to it.")
	case errors.Is(err, ErrVersionConflict):
		return apierr.Conflict("version_conflict", "the workflow was changed by someone else", "Load the current version and apply your change again.")
	case errors.Is(err, authz.ErrDenied), errors.Is(err, authz.ErrExists):
		return authz.APIError(err)
	}
	return apierr.Internal()
}

// Update replaces the definition (needs write). expectVersion 0 skips the If-Match check. Changing steps, run, triggers or
// parameters invalidates delegations bound to the old hash until they are approved again.
func (s *Service) Update(ctx context.Context, id string, raw []byte, expectVersion int, dry bool) (*Workflow, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	ap := authz.FromTenant(p)
	if err := s.need(ctx, ap, authz.Write, id); err != nil {
		return nil, err
	}
	ps, def := Validate(raw, s.validateOpts(ctx, p.TenantID))
	if len(ps) > 0 {
		return nil, validationError(ps)
	}
	if def.ID != id {
		return nil, apierr.Validation("the id in the document differs from the id in the path", "A workflow id cannot be changed.")
	}
	cur, err := s.db.getDef(ctx, p.TenantID, id, 0)
	if err != nil {
		return nil, mapErr(err)
	}
	if curDef, perr := ParseDefinition(cur.Definition); perr == nil && asKey(curDef.Run.As) != asKey(def.Run.As) && def.Run.As.Kind != "user" && p.AuthMethod != tenant.AuthSession {
		return nil, apierr.Forbidden("session_required", "changing the identity a workflow runs as needs a signed-in session", "Sign in and save the workflow again.")
	}
	hash := Hash(raw)
	w := &Workflow{ID: id, Title: def.Title, Hash: hash, Owner: cur.Owner, Definition: json.RawMessage(raw), AsKind: def.Run.As.Kind}
	if dry {
		w.Version = cur.Version + 1
		return w, nil
	}
	now := s.o.Now()
	err = s.auditThen(ctx, audit.Entry{Action: "workflow.update", Target: "workflow/" + id, Detail: map[string]any{"hash": hash, "previousHash": cur.Hash, "runAs": def.Run.As.Kind}}, func() error {
		v, err := s.db.putDef(ctx, p.TenantID, id, cur.Owner, p.UserID, raw, hash, false, expectVersion, now)
		w.Version = v
		return err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	w.CreatedAt, w.UpdatedAt, w.UpdatedBy = cur.CreatedAt, now, p.UserID
	return w, nil
}

func asKey(a RunAs) string { return a.Kind + "/" + a.Delegation + "/" + a.Identity }

// Delete removes a workflow (needs delete); runs in progress are cancelled, finished runs stay until their retention ends.
func (s *Service) Delete(ctx context.Context, id string, dry bool) error {
	p, err := principalOf(ctx)
	if err != nil {
		return err
	}
	ap := authz.FromTenant(p)
	if err := s.need(ctx, ap, authz.Delete, id); err != nil {
		return err
	}
	if dry {
		return nil
	}
	err = s.auditThen(ctx, audit.Entry{Action: "workflow.delete", Target: "workflow/" + id}, func() error {
		if err := s.o.Authz.Delete(ctx, ap, s.ref(p.TenantID, id)); err != nil {
			return err
		}
		return s.db.deleteDef(ctx, p.TenantID, id)
	})
	if err != nil {
		return mapErr(err)
	}
	s.cancelWhere(func(rc *runCtl) bool { return rc.tenant == p.TenantID && rc.run.Workflow.ID == id }, "The workflow was deleted.")
	return nil
}

// Get returns a definition: with the document for a caller who may read it, metadata only for one who may just see and run it.
func (s *Service) Get(ctx context.Context, id string, version int) (*Workflow, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	ap := authz.FromTenant(p)
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	if d := s.o.Authz.Can(ctx, ap, authz.Visible, s.ref(p.TenantID, id)); !d.Allow {
		return nil, denial(d)
	}
	w, err := s.db.getDef(ctx, p.TenantID, id, version)
	if err != nil {
		return nil, mapErr(err)
	}
	if !s.o.Authz.Can(ctx, ap, authz.Read, s.ref(p.TenantID, id)).Allow {
		w.Definition = nil // visible and executable, not readable
		w.Hash = ""
	}
	if d, perr := ParseDefinition(w.Definition); perr == nil {
		w.AsKind = d.Run.As.Kind
	}
	return w, nil
}

// List returns the workflows the caller may see (metadata only).
func (s *Service) List(ctx context.Context) ([]Workflow, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	items, err := s.o.Authz.Filter(ctx, authz.FromTenant(p), authz.Visible, authz.WorkflowType)
	if err != nil {
		return nil, apierr.Internal()
	}
	ok := map[string]authz.Item{}
	for _, it := range items {
		ok[it.ID] = it
	}
	all, err := s.db.listDefs(ctx, p.TenantID)
	if err != nil {
		return nil, apierr.Internal()
	}
	out := []Workflow{}
	for _, w := range all {
		if it, yes := ok[w.ID]; yes {
			w.Owner = it.Owner
			out = append(out, w)
		}
	}
	return out, nil
}

// ---- time and misc ----

func (s *Service) correlation(ctx context.Context) string { return corr.CorrelationID(ctx) }

func contextTenant(tenantID string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tenantID, UserID: "_system"})
}

func firstWord(s string) string {
	if i := strings.IndexByte(s, ' '); i > 0 {
		return s[:i]
	}
	return s
}
