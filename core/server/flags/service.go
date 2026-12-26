package flags

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// Configuration keys of the flag system.
const (
	KeyEnabled  = "flags.enabled"
	KeyKill     = "flags.kill"
	KeyDefaults = "flags.defaults"
	KeyGlobal   = "flags.global"
)

func init() { Register(config.Default) }

// Register declares the flag system's configuration keys.
func Register(r *config.Registry) {
	r.Register(
		config.Key{Name: KeyEnabled, Type: config.Bool, Default: true, Hot: true, Env: "NEBULA_FLAGS_ENABLED",
			Description: "Master switch. When false every flag serves its default and rules are ignored."},
		config.Key{Name: KeyKill, Type: config.List, Hot: true, Env: "NEBULA_FLAGS_KILL",
			Description: "Flag keys to kill: each serves its kill variant (off for boolean flags) to everyone, whatever its rules say."},
		config.Key{Name: KeyDefaults, Type: config.Map, Hot: true, Env: "NEBULA_FLAGS_DEFAULTS",
			Description: "Overrides the default variant of flags declared in code, as key=variant pairs (for boolean flags on or off)."},
		config.Key{Name: KeyGlobal, Type: config.JSON, Hot: true, Env: "NEBULA_FLAGS_GLOBAL", DefaultDoc: "[]",
			Default:     "[]",
			Description: "Platform flag definitions: a JSON list of flag objects (key, kind, variants, default, kill, rules). The only place rules can target other tenants.",
			Validate: func(v any) error {
				_, err := parseGlobal(string(v.(config.JSONValue)))
				return err
			}},
	)
}

func parseGlobal(raw string) (map[string]Def, error) {
	var list []Def
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&list); err != nil {
		return nil, fmt.Errorf("expected a list of flag definitions: %v", err)
	}
	out := map[string]Def{}
	var problems []string
	for i, d := range list {
		if _, dup := out[d.Key]; dup {
			problems = append(problems, fmt.Sprintf("[%d] duplicate flag %q", i, d.Key))
		}
		for _, p := range d.Validate() {
			problems = append(problems, fmt.Sprintf("[%d] %s: %s", i, d.Key, p))
		}
		out[d.Key] = d.Normalize()
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	return out, nil
}

var migrations = []string{
	`CREATE TABLE flag (
		tenant     TEXT NOT NULL,
		key        TEXT NOT NULL,
		def        TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		updated_by TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (tenant, key)
	)`,
}

// MaxTenantFlags bounds how many flag definitions one tenant can store.
const MaxTenantFlags = 500

// Service evaluates flags and stores per-tenant definitions.
type Service struct {
	cfg *config.Config
	db  *sql.DB
	aud config.Auditor

	mu       sync.RWMutex
	declared map[string]Def

	global atomic.Pointer[globalSnap]

	cmu    sync.Mutex
	tcache map[string]map[string]Def
}

type globalSnap struct {
	raw  config.JSONValue
	defs map[string]Def
}

// Open creates the service. dir is the module database directory (empty: in memory). aud may be nil.
func Open(dir string, cfg *config.Config, aud config.Auditor) (*Service, error) {
	db, err := store.OpenModuleDB(dir, "flags", migrations)
	if err != nil {
		return nil, err
	}
	if aud == nil {
		aud = config.NopAuditor{}
	}
	return &Service{cfg: cfg, db: db, aud: aud, declared: map[string]Def{}, tcache: map[string]map[string]Def{}}, nil
}

func (s *Service) Close() error { return s.db.Close() }

// Declare registers flags that code uses, with their built in defaults. It panics on an invalid definition: that
// is a programming error. Declaring the same key twice with a different definition also panics.
func (s *Service) Declare(defs ...Def) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range defs {
		if p := d.Validate(); len(p) > 0 {
			panic(fmt.Sprintf("flags: invalid declaration of %q: %s", d.Key, strings.Join(p, "; ")))
		}
		n := d.Normalize()
		if old, ok := s.declared[n.Key]; ok && fmt.Sprint(old) != fmt.Sprint(n) {
			panic("flags: conflicting declarations of " + n.Key)
		}
		s.declared[n.Key] = n
	}
}

// Namespace returns a handle for an extension or core area that may only declare and read keys starting with prefix.
func (s *Service) Namespace(prefix string) *Namespace {
	if !strings.HasSuffix(prefix, ".") {
		prefix += "."
	}
	return &Namespace{s: s, prefix: prefix}
}

// Namespace scopes the Go API to one key prefix, for example an extension id.
type Namespace struct {
	s      *Service
	prefix string
}

func (n *Namespace) Declare(defs ...Def) {
	for _, d := range defs {
		if !strings.HasPrefix(d.Key, n.prefix) {
			panic(fmt.Sprintf("flags: %q is outside the namespace %q", d.Key, n.prefix))
		}
	}
	n.s.Declare(defs...)
}

func (n *Namespace) Enabled(ctx context.Context, key string) bool {
	return n.s.Enabled(ctx, n.prefix+strings.TrimPrefix(key, n.prefix))
}

func (n *Namespace) Variant(ctx context.Context, key string) string {
	return n.s.Variant(ctx, n.prefix+strings.TrimPrefix(key, n.prefix))
}

func (s *Service) globalDefs() map[string]Def {
	raw := s.cfg.JSON(KeyGlobal)
	if g := s.global.Load(); g != nil && g.raw == raw {
		return g.defs
	}
	defs, err := parseGlobal(string(raw))
	if err != nil {
		defs = map[string]Def{} // config validation prevents this; never serve garbage
	}
	s.global.Store(&globalSnap{raw: raw, defs: defs})
	return defs
}

func (s *Service) tenantDefs(ctx context.Context, tenantID string) (map[string]Def, error) {
	s.cmu.Lock()
	if m, ok := s.tcache[tenantID]; ok {
		s.cmu.Unlock()
		return m, nil
	}
	s.cmu.Unlock()
	rows, err := s.db.QueryContext(ctx, `SELECT def FROM flag WHERE tenant = ?`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]Def{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var d Def
		if json.Unmarshal([]byte(raw), &d) == nil && len(d.Validate()) == 0 {
			m[d.Key] = d.Normalize()
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.cmu.Lock()
	s.tcache[tenantID] = m
	s.cmu.Unlock()
	return m, nil
}

func (s *Service) drop(tenantID string) {
	s.cmu.Lock()
	delete(s.tcache, tenantID)
	s.cmu.Unlock()
}

// Source says where a resolved definition came from.
type Source string

const (
	SourceTenant Source = "tenant"
	SourceGlobal Source = "global"
	SourceCode   Source = "code"
)

type resolved struct {
	def Def
	src Source
}

// resolve returns the definition in force for a key, or false.
func (s *Service) resolve(key string, tdefs map[string]Def) (resolved, bool) {
	if d, ok := tdefs[key]; ok {
		return resolved{d, SourceTenant}, true
	}
	if d, ok := s.globalDefs()[key]; ok {
		return resolved{d, SourceGlobal}, true
	}
	s.mu.RLock()
	d, ok := s.declared[key]
	s.mu.RUnlock()
	if !ok {
		return resolved{}, false
	}
	if v, ok := s.cfg.Map(KeyDefaults)[key]; ok {
		o := d
		o.Default = v
		if len(o.Validate()) == 0 {
			d = o
		}
	}
	return resolved{d, SourceCode}, true
}

func (s *Service) killed(key string) string {
	if !s.cfg.Bool(KeyEnabled) {
		return "flags-disabled"
	}
	for _, k := range s.cfg.List(KeyKill) {
		if k == key {
			return "kill-switch"
		}
	}
	return ""
}

func (s *Service) subjectDefs(ctx context.Context, sub Subject) map[string]Def {
	if sub.Tenant == "" {
		return nil
	}
	m, err := s.tenantDefs(ctx, sub.Tenant)
	if err != nil {
		return nil // storage trouble: fall back to platform and code definitions
	}
	return m
}

// disabledResult is what flags-disabled serves: the default, ignoring rules.
func (s *Service) one(r resolved, sub Subject) Result {
	k := s.killed(r.def.Key)
	if k == "flags-disabled" {
		return result(r.def, r.def.Default, k)
	}
	return evaluate(r.def, sub, k)
}

// EvaluateFor resolves a flag for an explicit subject. Unknown flags are off with reason "unknown".
func (s *Service) EvaluateFor(ctx context.Context, sub Subject, key string) Result {
	r, ok := s.resolve(key, s.subjectDefs(ctx, sub))
	if !ok {
		return Result{Key: key, Variant: Off, Reason: "unknown"}
	}
	return s.one(r, sub)
}

func subjectOf(ctx context.Context) Subject {
	if p, ok := tenant.PrincipalFrom(ctx); ok {
		return SubjectFrom(p)
	}
	return Subject{}
}

// Evaluate resolves a flag for the principal in ctx (platform and code definitions only without one).
func (s *Service) Evaluate(ctx context.Context, key string) Result {
	return s.EvaluateFor(ctx, subjectOf(ctx), key)
}

// Enabled is the common boolean check.
func (s *Service) Enabled(ctx context.Context, key string) bool { return s.Evaluate(ctx, key).Enabled }

// Variant returns the served variant name.
func (s *Service) Variant(ctx context.Context, key string) string {
	return s.Evaluate(ctx, key).Variant
}

// Keys lists every known flag key (code, platform and the caller's tenant), sorted.
func (s *Service) keys(tdefs map[string]Def) []string {
	set := map[string]bool{}
	s.mu.RLock()
	for k := range s.declared {
		set[k] = true
	}
	s.mu.RUnlock()
	for k := range s.globalDefs() {
		set[k] = true
	}
	for k := range tdefs {
		set[k] = true
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// EvaluateAll resolves every known flag for the principal in ctx.
func (s *Service) EvaluateAll(ctx context.Context) map[string]Result {
	sub := subjectOf(ctx)
	tdefs := s.subjectDefs(ctx, sub)
	out := map[string]Result{}
	for _, k := range s.keys(tdefs) {
		if r, ok := s.resolve(k, tdefs); ok {
			out[k] = s.one(r, sub)
		}
	}
	return out
}

// Info is one flag as the admin API lists it.
type Info struct {
	Key        string `json:"key"`
	Source     Source `json:"source"`
	Definition Def    `json:"definition"`
}

// List returns every flag's definition in force for the caller's tenant.
func (s *Service) List(ctx context.Context) ([]Info, error) {
	id, err := tenant.ID(ctx)
	if err != nil {
		return nil, err
	}
	tdefs, err := s.tenantDefs(ctx, id)
	if err != nil {
		return nil, err
	}
	out := []Info{} // never nil: an empty list is [] in the API, not null
	for _, k := range s.keys(tdefs) {
		if r, ok := s.resolve(k, tdefs); ok {
			out = append(out, Info{Key: k, Source: r.src, Definition: r.def})
		}
	}
	return out, nil
}

// ErrTooMany is returned when a tenant exceeds MaxTenantFlags.
var ErrTooMany = fmt.Errorf("flags: a tenant can store at most %d flag definitions", MaxTenantFlags)

func summary(d Def) string {
	return fmt.Sprintf("kind=%s default=%s kill=%t rules=%d", d.Kind, d.Default, d.Kill, len(d.Rules))
}

// Upsert stores a tenant definition. With dryRun it validates and returns the definition without storing.
func (s *Service) Upsert(ctx context.Context, d Def, dryRun bool) (Info, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return Info{}, tenant.ErrNoTenant
	}
	if probs := d.Validate(); len(probs) > 0 {
		return Info{}, &InvalidError{Problems: probs}
	}
	d = d.Normalize()
	tdefs, err := s.tenantDefs(ctx, p.TenantID)
	if err != nil {
		return Info{}, err
	}
	old, existed := tdefs[d.Key]
	if !existed && len(tdefs) >= MaxTenantFlags {
		return Info{}, ErrTooMany
	}
	info := Info{Key: d.Key, Source: SourceTenant, Definition: d}
	if dryRun {
		return info, nil
	}
	b, _ := json.Marshal(d)
	_, err = s.db.ExecContext(ctx, `INSERT INTO flag (tenant, key, def, updated_at, updated_by) VALUES (?,?,?,?,?)
		ON CONFLICT(tenant, key) DO UPDATE SET def = excluded.def, updated_at = excluded.updated_at, updated_by = excluded.updated_by`,
		p.TenantID, d.Key, string(b), time.Now().UTC().Format(time.RFC3339), p.UserID)
	if err != nil {
		return Info{}, err
	}
	s.drop(p.TenantID)
	before := ""
	if existed {
		before = summary(old)
	}
	s.aud.Record(ctx, config.AuditEvent{Time: time.Now().UTC(), Tenant: p.TenantID, User: p.UserID, Action: "flag.upsert",
		Target: d.Key, Before: before, After: summary(d), Outcome: "ok"})
	return info, nil
}

// Delete removes the tenant's own definition (the platform or code definition applies again). It reports whether one existed.
func (s *Service) Delete(ctx context.Context, key string) (bool, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return false, tenant.ErrNoTenant
	}
	tdefs, err := s.tenantDefs(ctx, p.TenantID)
	if err != nil {
		return false, err
	}
	old, existed := tdefs[key]
	if !existed {
		return false, nil
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM flag WHERE tenant = ? AND key = ?`, p.TenantID, key); err != nil {
		return false, err
	}
	s.drop(p.TenantID)
	s.aud.Record(ctx, config.AuditEvent{Time: time.Now().UTC(), Tenant: p.TenantID, User: p.UserID, Action: "flag.delete",
		Target: key, Before: summary(old), Outcome: "ok"})
	return true, nil
}

// InvalidError carries every problem with a definition.
type InvalidError struct{ Problems []string }

func (e *InvalidError) Error() string {
	return "invalid flag definition: " + strings.Join(e.Problems, "; ")
}
