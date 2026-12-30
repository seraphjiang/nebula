package svcid

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
)

// LevelLifetime is the lifetime ceiling by security level: the C14 row of docs/SECURITY-LEVELS.md (1 year, 90, 30 and 7 days) for the
// identity (`expiresAt`) and for each credential version. A doc test reads the row so code and table cannot drift (R55-01 style).
var LevelLifetime = map[string]time.Duration{
	"open":     365 * 24 * time.Hour,
	"standard": 90 * 24 * time.Hour,
	"strict":   30 * 24 * time.Hour,
	"hardened": 7 * 24 * time.Hour,
}

// Auditor records audit rows. The service refuses to change anything without one (fail closed, S-066 style).
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Options configure the service. Every hook that is nil takes the safe answer.
type Options struct {
	Authz *authz.Engine
	Audit Auditor
	// Level returns the security level of the tenant. Nil means standard until X37.2 lands (as in the workflow module).
	Level func(ctx context.Context, tenantID string) string
	// StepUp reports whether the caller confirmed their identity again recently (X32.3). Nil means never: at standard and strict the
	// operations that need step-up are refused (fail closed). Four eyes (hardened) answers 501 until X37.4.
	StepUp func(ctx context.Context, p tenant.Principal) bool
	// Principals gives the current rights of a person: the binder and the second approver of a binding are read again at every mint.
	// Nil means no run principal is minted (fail closed).
	Principals PrincipalResolver
	// SubjectWrite checks that the caller holds `write` on the workflow or job being bound (the owners of those types decide). Nil: no binding.
	SubjectWrite func(ctx context.Context, p tenant.Principal, kind, id string) error
	// SubjectHash returns the content hash of what a subject would run now (workflow BindingHash with pinned children, the job hash with its
	// source). With it set, Bind and Review take the hash from the owner of the subject and a client-sent hash is only an expectation that must
	// match (a stale view is a conflict); without it only in-process callers that compute the hash themselves can bind.
	SubjectHash func(ctx context.Context, p tenant.Principal, kind, id string) (string, error)
	// SecondApprover names the second administrator who approved a binding at the hardened level (four eyes, X37.4). Nil: 501 there.
	SecondApprover func(ctx context.Context, binder tenant.Principal, what string) (approverID string, err error)
	// CredentialsEnabled is the switch for issued credentials (decision 3: off by default, internal run principals only).
	CredentialsEnabled func(ctx context.Context) bool
	// MaxIdentities is the per tenant ceiling (default 50).
	MaxIdentities func(ctx context.Context) int
	// UserExists says whether a person of the tenant has this name, so an identity cannot be named like a person (reserved names).
	UserExists func(ctx context.Context, tenantID, name string) bool
	// TrustedProxies are the proxies whose X-Forwarded-For is believed (empty: the connection peer is the source).
	TrustedProxies []netip.Prefix
	// Sleep delays failing requests (tests replace it). Now is the clock.
	Sleep func(ctx context.Context, d time.Duration)
	Now   func() time.Time
	Log   *slog.Logger
	// OnAuthority is told, after the change is stored, that an identity or a binding of the workspace lost or changed authority (disable, revoke,
	// revoke credentials, enable, unbind, expiry, a level cap). The scheduler uses it to stop runs that are executing under that authority
	// (X35.2f) without waiting for its sweep. It must return quickly; nil: nothing is told.
	OnAuthority func(tenantID string)
	// FailDelay is the delay added to a failing request once its kid is under a flood (default 500 ms).
	FailDelay time.Duration
}

// Service is the service identity control plane.
type Service struct {
	o   Options
	db  *db
	src SourceResolver

	addrFails *failures // by source bucket: 20 failures in 10 minutes refuse the address for 10 minutes
	kidFails  *failures // by kid: 100 failures in 10 minutes raise an alarm and delay failing requests only
	failRow   *onceEvery
	routeRow  *onceEvery
	alarmRow  *onceEvery

	delayed atomic.Int64 // failing requests inside a flood delay right now (capped)

	touchMu sync.Mutex
	touches map[string]*touchState
}

// Open opens the module database in dir (empty: memory).
func Open(dir string, o Options) (*Service, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Sleep == nil {
		o.Sleep = func(ctx context.Context, d time.Duration) {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-t.C:
			case <-ctx.Done():
			}
		}
	}
	if o.FailDelay == 0 {
		o.FailDelay = 500 * time.Millisecond
	}
	if o.Log == nil {
		o.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	d, err := openDB(dir)
	if err != nil {
		return nil, err
	}
	return &Service{o: o, db: d, src: SourceResolver{Trusted: o.TrustedProxies},
		addrFails: newFailures(20, 10*time.Minute, 50000), kidFails: newFailures(100, 10*time.Minute, 50000),
		failRow: newOnceEvery(time.Minute, 50000), routeRow: newOnceEvery(time.Minute, 50000), alarmRow: newOnceEvery(10*time.Minute, 50000), touches: map[string]*touchState{}}, nil
}

// Close closes the database.
func (s *Service) Close() error { s.flushTouches(); return s.db.Close() }

// ---- errors, levels, audit ----

// ErrDenied is why a run principal could not be minted. Reason is a short code for the run state `denied` (never shown with ids).
type ErrDenied struct{ Reason string }

func (e *ErrDenied) Error() string { return "svcid: denied (" + e.Reason + ")" }

func (s *Service) level(ctx context.Context, tenantID string) string {
	if s.o.Level != nil {
		if l := s.o.Level(ctx, tenantID); LevelLifetime[l] > 0 {
			return l
		}
	}
	return "standard"
}

func principalOf(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok || p.UserID == "" {
		return p, apierr.Unauthorized("missing or invalid credentials")
	}
	return p, nil
}

// person requires a signed-in session: identities are administered by people, never by a token, an OAuth grant or a service (S-088).
func person(ctx context.Context) (tenant.Principal, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return p, err
	}
	if p.AuthMethod != tenant.AuthSession {
		return p, apierr.Forbidden("session_required", "service identities are managed by a signed-in person", "Sign in and use the Access page.")
	}
	return p, nil
}

// strong applies the approval strength of SERVICE-IDENTITIES 4 for widening operations: none at open, step-up at standard and strict
// (refused until X32.3 provides it), four eyes at hardened (501 until X37.4). It also needs the admin scope (access:admin).
func (s *Service) strong(ctx context.Context, p tenant.Principal, what string) error {
	if !p.HasScope("admin") {
		return apierr.Forbidden("admin_required", "this needs the administrator permission", "Ask a workspace administrator.")
	}
	switch s.level(ctx, p.TenantID) {
	case "hardened":
		return apierr.New(501, "four_eyes_unavailable", "a second approver is needed at this security level and approvals by two people are not available yet", "Ask an operator.")
	case "standard", "strict":
		if s.o.StepUp == nil || !s.o.StepUp(ctx, p) {
			return apierr.Forbidden("step_up_required", "confirm your identity again to "+what, "Sign in again and retry.")
		}
	}
	return nil
}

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

// auditSystem writes a row that has no person behind it (authentication failures, sweeps). Failure to write is logged, never fatal here.
func (s *Service) auditSystem(ctx context.Context, tenantID, action, target, outcome string, detail map[string]any) {
	if s.o.Audit == nil {
		return
	}
	if tenantID == "" {
		tenantID = audit.SystemTenant
	}
	if err := s.o.Audit.Record(context.WithoutCancel(ctx), audit.Entry{Action: action, Target: target, Outcome: outcome, Tenant: tenantID, Actor: "_system", Detail: detail}); err != nil {
		s.o.Log.Warn("svcid: audit row not written", "action", action, "err", err.Error())
	}
}

func (s *Service) ref(tenantID, id string) authz.Ref {
	return authz.Ref{Tenant: tenantID, Type: authz.ServiceIdentityType, ID: id}
}

func denial(d authz.Decision) error {
	switch {
	case d.Err != nil:
		return apierr.Internal()
	case d.Hidden:
		return apierr.NotFound("no such service identity", "It may not exist, or you may not have access to it.")
	case d.Reason == "ceiling":
		return apierr.Forbidden("insufficient_scope", "this credential is not allowed to do that", "Use a signed-in session.")
	}
	return apierr.Forbidden("forbidden_resource", "you do not have access to do that", "Ask the owner of the identity for access.")
}

// RequireUse is the check of another module that binds work to an identity (the alert rule groups): the person holds `use` on it. It answers
// a refusal exactly like the identity's own routes do.
func (s *Service) RequireUse(ctx context.Context, p tenant.Principal, id string) error {
	_, err := s.RequireUseProof(ctx, p, id)
	return err
}

// UseProof is what RequireUseProof hands back when the person holds `use` on the identity. Lookup needs one, so reading an identity without `read` cannot be
// done without having passed the use check for that very identity in the same call (R129-05). Its fields are unexported: only this package makes a valid one.
type UseProof struct{ tenantID, id string }

// RequireUseProof is RequireUse that also returns the proof Lookup takes.
func (s *Service) RequireUseProof(ctx context.Context, p tenant.Principal, id string) (UseProof, error) {
	d, err := s.needDecision(ctx, p, authz.Use, id)
	if err != nil {
		return UseProof{}, err
	}
	// R129-02: `use` that comes only through membership of a group (not as the owner, not by a grant to the person) is marked in the audit log each time it is
	// used, so the owner can see who acts through a group. If the row cannot be written the use is refused.
	if g := viaGroupsOnly(d.Via); len(g) > 0 {
		if s.o.Audit == nil {
			return UseProof{}, apierr.Internal()
		}
		if err := s.o.Audit.Record(ctx, audit.Entry{Action: "serviceidentity.use_via_group", Target: "serviceidentity/" + id, Outcome: "ok", Tenant: p.TenantID, Actor: p.UserID, Detail: map[string]any{"groups": g}}); err != nil {
			return UseProof{}, apierr.Internal()
		}
	}
	return UseProof{tenantID: p.TenantID, id: id}, nil
}

// viaGroupsOnly returns the groups a decision came through when no other source (owner, role, a grant to the person) allowed it too.
func viaGroupsOnly(via []string) []string {
	var groups []string
	for _, v := range via {
		if g, ok := strings.CutPrefix(v, "grant:group:"); ok {
			groups = append(groups, g)
			continue
		}
		return nil
	}
	return groups
}

// Standing is what a caller holds on one identity, asked without recording a denial (a page asks it for every group it draws): whether they may `use` it, and its
// display name only when they may see it at all (X25.p18-1). It grants nothing.
func (s *Service) Standing(ctx context.Context, p tenant.Principal, id string) (canUse bool, name string) {
	if s.o.Authz == nil {
		return false, ""
	}
	ap, ref := authz.FromTenant(p), s.ref(p.TenantID, id)
	canUse = s.o.Authz.Can(ctx, ap, authz.Use, ref).Allow
	if canUse || s.o.Authz.Can(ctx, ap, authz.Visible, ref).Allow {
		if x, err := s.db.get(ctx, p.TenantID, id); err == nil && x != nil {
			name = x.Name
		}
	}
	return canUse, name
}

// Lookup reads an identity for a module that has just passed RequireUseProof for the same person (it does not check `read` again, so a person who holds `use` but
// not `read` is not told 404 about an identity they may use). The proof is the guard: a zero proof is refused. What such a holder may learn is listed in
// docs/SERVICE-IDENTITIES.md section 4 (the purpose and state, the query scope and the data sources, through approval answers) and nothing else.
func (s *Service) Lookup(ctx context.Context, proof UseProof) (*Identity, error) {
	if proof.id == "" || proof.tenantID == "" {
		return nil, apierr.Internal() // no proof of use: fail closed
	}
	x, err := s.db.get(ctx, proof.tenantID, proof.id)
	if err != nil {
		return nil, mapErr(err)
	}
	x.State = s.effectiveState(ctx, x, s.o.Now())
	return x, nil
}

// CanQuery says whether an identity may run a query on a data source at all ("" for none): it holds the `query` scope and the data source. Asked on behalf of a person
// who approves work that runs as the identity, so it follows the rule of RequireUse then Lookup: `use` is checked first and is all that is needed, `read` is not
// (X25.p24-edge). Use never implies read for anything else; a person without use gets the same refusal as everywhere else.
func (s *Service) CanQuery(ctx context.Context, p tenant.Principal, id, ds string) (bool, error) {
	proof, err := s.RequireUseProof(ctx, p, id)
	if err != nil {
		return false, err
	}
	x, err := s.Lookup(ctx, proof)
	if err != nil {
		return false, err
	}
	return slices.Contains(x.Scopes, "query") && (ds == "" || x.Datasources.Has(ds)), nil
}

func (s *Service) need(ctx context.Context, p tenant.Principal, action, id string) error {
	_, err := s.needDecision(ctx, p, action, id)
	return err
}

func (s *Service) needDecision(ctx context.Context, p tenant.Principal, action, id string) (authz.Decision, error) {
	if s.o.Authz == nil {
		return authz.Decision{}, apierr.Internal() // fail closed: no engine, no access
	}
	ap := authz.FromTenant(p)
	d := s.o.Authz.Can(ctx, ap, action, s.ref(p.TenantID, id))
	if !d.Allow {
		if s.o.Audit != nil {
			_ = s.o.Audit.Record(ctx, audit.Entry{Action: "serviceidentity." + action, Target: "serviceidentity/" + id, Outcome: "denied", Tenant: p.TenantID, Actor: p.UserID, Detail: map[string]any{"reason": d.Reason}})
		}
		return d, denial(d)
	}
	return d, nil
}

func mapErr(err error) error {
	var ae *apierr.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ae):
		return err
	case errors.Is(err, errNotFound):
		return apierr.NotFound("no such service identity", "It may not exist, or you may not have access to it.")
	case errors.Is(err, errNameTaken):
		return apierr.Conflict("name_taken", "a service identity with this name exists", "Pick another name.")
	case errors.Is(err, errConflict):
		return apierr.Conflict("version_conflict", "the identity was changed by someone else", "Reload it and apply your change again.")
	case errors.Is(err, authz.ErrDenied), errors.Is(err, authz.ErrExists):
		return authz.APIError(err)
	}
	return apierr.Internal()
}

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func randBase32(nbytes int) string {
	b := make([]byte, nbytes)
	if _, err := rand.Read(b); err != nil {
		panic("svcid: no randomness: " + err.Error()) // never continue with a predictable id or secret
	}
	return strings.ToLower(b32.EncodeToString(b))
}

func newID() string { return "si_" + randBase32(16)[:26] }

func (s *Service) effectiveState(ctx context.Context, x *Identity, now time.Time) string {
	if x.State == StateActive && (!now.Before(x.ExpiresAt) || !now.Before(x.LastReviewedAt.Add(LevelLifetime[s.level(ctx, x.Tenant)]))) {
		// the second term caps an approval made at a weaker level by the lifetime of the current level (R80-01), until the raise sweeper (X35.3f) exists
		return StateExpired
	}
	return x.State
}

// ---- requests ----

// CreateRequest is the body of createServiceIdentity. Datasources is a pointer so that a missing or null list is told apart from an empty
// one and refused (S-098).
type CreateRequest struct {
	Name           string    `json:"name"`
	Purpose        string    `json:"purpose"`
	PurposeKind    string    `json:"purposeKind"`
	Scopes         []string  `json:"scopes"`
	Datasources    *[]string `json:"datasources"`
	AllowedSources []string  `json:"allowedSources"`
	ExpiresInDays  int       `json:"expiresInDays"`
	DryRun         bool      `json:"-"`
}

func validateSources(list []string) ([]string, error) {
	out := []string{}
	if len(list) > 20 {
		return nil, errors.New("at most 20 allowed source ranges")
	}
	for _, c := range list {
		p, err := netip.ParsePrefix(strings.TrimSpace(c))
		if err != nil {
			a, aerr := netip.ParseAddr(strings.TrimSpace(c))
			if aerr != nil {
				return nil, fmt.Errorf("%q is not an address range", c)
			}
			p = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
		}
		if s := p.Masked().String(); !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out, nil
}

// holds checks that the creator holds what they hand to the identity (no confused deputy at the first step).
func holds(p tenant.Principal, scopes []string, ds DatasourceSet) error {
	for _, sc := range scopes {
		if sc == "run" && p.AuthMethod == tenant.AuthSession {
			continue // a session starts runs without the scope (WORKFLOWS 5)
		}
		if !p.HasScope(sc) {
			return apierr.Forbidden("scope_not_held", "you cannot give the identity the "+sc+" scope because you do not hold it yourself", "")
		}
	}
	if p.Datasources == nil { // unrestricted person
		return nil
	}
	if ds.IsAll() {
		if !slices.Contains(p.Datasources, "*") {
			return apierr.Forbidden("datasource_not_held", "you cannot give the identity every data source because you cannot use every data source yourself", "")
		}
		return nil
	}
	for _, id := range ds.Slice() {
		if !p.MayUseDatasource(id) {
			return apierr.Forbidden("datasource_not_held", "you cannot give the identity the data source "+id+" because you cannot use it yourself", "")
		}
	}
	return nil
}

// holdsToStop is R87-01: stopping an identity (disable, revoke, end credentials, unbind) removes authority, but a restricted administrator
// who could stop automation on data sources he cannot reach holds a power his own limit was meant to refuse (the same rule as taking a role
// away, R86-02). The owner may always stop their own identity. `run` and `approve:auto` are never implied by admin, so they are left out of
// the check when the actor lacks them; the data source part still applies.
func holdsToStop(p tenant.Principal, owner string, scopes []string, ds DatasourceSet) error {
	if owner != "" && owner == p.UserID {
		return nil
	}
	keep := make([]string, 0, len(scopes))
	for _, sc := range scopes {
		if (sc != "run" && sc != "approve:auto") || p.HasScope(sc) {
			keep = append(keep, sc)
		}
	}
	if err := holds(p, keep, ds); err != nil {
		return apierr.Forbidden("escalation_refused", "you cannot stop this identity because it holds more than you do (scopes or data sources outside your own)", "Ask an administrator who holds the same scopes and data sources, or the owner.")
	}
	return nil
}

func (s *Service) checkDatasourceLevel(ctx context.Context, tenantID string, ds DatasourceSet) error {
	if ds.IsAll() {
		if l := s.level(ctx, tenantID); l == "strict" || l == "hardened" {
			return apierr.Validation("the wildcard data source is not allowed at this security level", "Name the data sources the identity needs.")
		}
	}
	return nil
}

// Create makes a service identity (SERVICE-IDENTITIES 4: access:admin plus step-up at standard and strict, four eyes at hardened). The
// caller becomes its owner. The identity starts with credentialMode none.
func (s *Service) Create(ctx context.Context, req CreateRequest) (*Identity, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	req.Name, req.Purpose = strings.TrimSpace(req.Name), strings.TrimSpace(req.Purpose)
	if err := ValidName(req.Name); err != nil {
		return nil, apierr.Validation(err.Error(), "")
	}
	if n := len([]rune(req.Purpose)); n < 3 || n > 500 {
		return nil, apierr.Validation("say what the identity is for (3 to 500 characters)", "")
	}
	if !slices.Contains(PurposeKinds, req.PurposeKind) {
		return nil, apierr.Validation("purposeKind must be one of "+strings.Join(PurposeKinds, ", "), "")
	}
	scopes, err := ValidateScopes(req.Scopes, req.PurposeKind)
	if err != nil {
		return nil, apierr.Validation(err.Error(), "")
	}
	ds, err := ParseDatasources(req.Datasources)
	if err != nil {
		return nil, apierr.Validation("datasources is required: list the data sources, or [] for none", "An empty list means the identity can use no data source.")
	}
	sources, err := validateSources(req.AllowedSources)
	if err != nil {
		return nil, apierr.Validation(err.Error(), "")
	}
	if err := s.checkDatasourceLevel(ctx, p.TenantID, ds); err != nil {
		return nil, err
	}
	if s.o.UserExists != nil && s.o.UserExists(ctx, p.TenantID, req.Name) {
		return nil, apierr.Validation("a person already has this name", "Pick another name.")
	}
	// the permission to create comes from the engine (admin scope), so it is the same rule as everywhere; the approval strength follows
	if d := s.o.Authz.Can(ctx, authz.FromTenant(p), authz.Create, authz.Ref{Tenant: p.TenantID, Type: authz.ServiceIdentityType}); !d.Allow {
		return nil, denial(d)
	}
	if err := s.strong(ctx, p, "create a service identity"); err != nil {
		return nil, err
	}
	if err := holds(p, scopes, ds); err != nil {
		return nil, err
	}
	lvl := s.level(ctx, p.TenantID)
	life := LevelLifetime[lvl]
	if req.ExpiresInDays < 0 {
		return nil, apierr.Validation("expiresInDays cannot be negative", "")
	}
	if req.ExpiresInDays > 0 {
		if d := time.Duration(req.ExpiresInDays) * 24 * time.Hour; d < life {
			life = d
		}
	}
	max := 50
	if s.o.MaxIdentities != nil {
		max = s.o.MaxIdentities(ctx)
	}
	if n, err := s.db.count(ctx, p.TenantID); err != nil {
		return nil, apierr.Internal()
	} else if n >= max {
		return nil, apierr.New(429, "limit_exceeded", "this workspace reached its limit of service identities", "Revoke one that is no longer used.")
	}
	now := s.o.Now().UTC()
	review := life / 2
	if review > 90*24*time.Hour {
		review = 90 * 24 * time.Hour
	}
	x := &Identity{ID: newID(), Tenant: p.TenantID, Name: req.Name, Purpose: req.Purpose, PurposeKind: req.PurposeKind, Owner: p.UserID, Scopes: scopes, Datasources: ds,
		AllowedSources: sources, State: StateActive, ExpiresAt: now.Add(life), LastReviewedAt: now, ReviewDueAt: now.Add(review), CredentialMode: "none",
		CreatedBy: p.UserID, Level: lvl, CreatedAt: now, Version: 1}
	if req.DryRun {
		return x, nil
	}
	ref := s.ref(p.TenantID, x.ID)
	err = s.auditThen(ctx, audit.Entry{Action: "serviceidentity.create", Target: "serviceidentity/" + x.ID,
		Detail: map[string]any{"name": x.Name, "purposeKind": x.PurposeKind, "scopes": x.Scopes, "datasources": x.Datasources.Slice(), "expiresAt": x.ExpiresAt.Format(time.RFC3339), "level": lvl}}, func() error {
		if err := s.o.Authz.Create(ctx, authz.FromTenant(p), ref, authz.CreateOpts{}); err != nil {
			return err
		}
		if err := s.db.insert(ctx, x); err != nil {
			_ = s.o.Authz.Remove(ctx, ref) // the resource row must not outlive a failed insert
			return err
		}
		return nil
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return x, nil
}

// Get returns one identity (needs read on it; hidden otherwise). The state shows `expired` when the date has passed.
func (s *Service) Get(ctx context.Context, id string) (*Identity, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Read, id); err != nil {
		return nil, err
	}
	x, err := s.db.get(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	x.State = s.effectiveState(ctx, x, s.o.Now())
	return x, nil
}

// List returns the identities the caller may read (the engine filters, no per row decision).
func (s *Service) List(ctx context.Context) ([]*Identity, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	items, err := s.o.Authz.Filter(ctx, authz.FromTenant(p), authz.Read, authz.ServiceIdentityType)
	if err != nil {
		return nil, apierr.Internal()
	}
	allowed := map[string]bool{}
	for _, it := range items {
		allowed[it.ID] = true
	}
	all, err := s.db.list(ctx, p.TenantID)
	if err != nil {
		return nil, apierr.Internal()
	}
	out := []*Identity{}
	now := s.o.Now()
	for _, x := range all {
		if allowed[x.ID] {
			x.State = s.effectiveState(ctx, x, now)
			out = append(out, x)
		}
	}
	return out, nil
}

// UpdateRequest changes scopes, datasources or the allowed source list. A change that only narrows needs write on the identity; one that
// widens anything also needs the admin permission, every new scope held by the editor and the approval strength of a create.
type UpdateRequest struct {
	Scopes         *[]string `json:"scopes"`
	Datasources    *[]string `json:"datasources"`
	AllowedSources *[]string `json:"allowedSources"`
	Version        int       `json:"version"`
	DryRun         bool      `json:"-"`
}

func (s *Service) Update(ctx context.Context, id string, req UpdateRequest) (*Identity, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Write, id); err != nil {
		return nil, err
	}
	x, err := s.db.get(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	if x.State == StateRevoked {
		return nil, apierr.Conflict("revoked", "a revoked identity cannot be changed", "")
	}
	if req.Version != 0 && req.Version != x.Version {
		return nil, mapErr(errConflict)
	}
	old := *x
	widen := false
	if req.Scopes != nil {
		sc, err := ValidateScopes(*req.Scopes, x.PurposeKind)
		if err != nil {
			return nil, apierr.Validation(err.Error(), "")
		}
		for _, v := range sc {
			if !slices.Contains(x.Scopes, v) {
				widen = true
			}
		}
		x.Scopes = sc
	}
	if req.Datasources != nil {
		ds, err := ParseDatasources(req.Datasources)
		if err != nil {
			return nil, apierr.Validation("datasources must be a list", "")
		}
		if err := s.checkDatasourceLevel(ctx, p.TenantID, ds); err != nil {
			return nil, err
		}
		if !ds.SubsetOf(x.Datasources) {
			widen = true
		}
		x.Datasources = ds
	}
	if req.AllowedSources != nil {
		src, err := validateSources(*req.AllowedSources)
		if err != nil {
			return nil, apierr.Validation(err.Error(), "")
		}
		if len(src) == 0 && len(x.AllowedSources) > 0 { // dropping the source restriction widens where the credential works
			widen = true
		}
		x.AllowedSources = src
	}
	if widen {
		if err := s.strong(ctx, p, "widen a service identity"); err != nil {
			return nil, err
		}
		if err := holds(p, x.Scopes, x.Datasources); err != nil {
			return nil, err
		}
	}
	if req.DryRun {
		return x, nil
	}
	now := s.o.Now().UTC()
	err = s.auditThen(ctx, audit.Entry{Action: "serviceidentity.update", Target: "serviceidentity/" + id, Detail: map[string]any{
		"widened": widen, "level": s.level(ctx, p.TenantID),
		"before": map[string]any{"scopes": old.Scopes, "datasources": old.Datasources.Slice()}, "after": map[string]any{"scopes": x.Scopes, "datasources": x.Datasources.Slice()}}}, func() error {
		if err := s.db.update(ctx, x, now); err != nil {
			return err
		}
		return s.o.Authz.BumpEpoch(ctx, p.TenantID) // cached decisions drop; the live record check already uses the new record
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return x, nil
}

// Actions of SetState.
const (
	ActionDisable           = "disable"
	ActionEnable            = "enable"
	ActionRevoke            = "revoke"
	ActionRevokeCredentials = "revoke_credentials"
)

// SetState disables, enables or revokes an identity, or ends its credentials. Disable and revoke are the safe direction (write on the
// identity, no step-up, an agent with approval may do them); enable gives authority back and needs what a widening needs. Revoke is
// final, ends every credential and takes effect on the next request: the record decides on every use.
func (s *Service) SetState(ctx context.Context, id, action string, dry bool) (*Identity, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	return s.setState(ctx, p, id, action, dry)
}

func (s *Service) setState(ctx context.Context, p tenant.Principal, id, action string, dry bool) (*Identity, error) {
	if !slices.Contains([]string{ActionDisable, ActionEnable, ActionRevoke, ActionRevokeCredentials}, action) {
		return nil, apierr.Validation("action must be disable, enable, revoke or revoke_credentials", "")
	}
	if err := s.need(ctx, p, authz.Write, id); err != nil {
		return nil, err
	}
	x, err := s.db.get(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	if x.State == StateRevoked {
		return nil, apierr.Conflict("revoked", "a revoked identity is final", "Create a new one.")
	}
	if action != ActionEnable { // enable is a widening and has its own check
		if err := holdsToStop(p, x.Owner, x.Scopes, x.Datasources); err != nil {
			return nil, err
		}
	}
	switch action {
	case ActionEnable:
		if x.State != StateDisabled {
			return nil, apierr.Conflict("not_disabled", "only a disabled identity can be enabled", "")
		}
		if !s.o.Now().Before(x.ExpiresAt) {
			return nil, apierr.Conflict("expired", "the identity has expired; renewing it needs a new approval", "Create a new identity.")
		}
		if err := s.strong(ctx, p, "enable a service identity"); err != nil {
			return nil, err
		}
	case ActionDisable:
		if x.State != StateActive {
			return nil, apierr.Conflict("not_active", "only an active identity can be disabled", "")
		}
	}
	if dry {
		return x, nil
	}
	now := s.o.Now().UTC()
	err = s.auditThen(ctx, audit.Entry{Action: "serviceidentity." + strings.TrimSuffix(action, "_credentials"), Target: "serviceidentity/" + id,
		Detail: map[string]any{"action": action, "before": x.State, "level": s.level(ctx, p.TenantID)}}, func() error {
		switch action {
		case ActionDisable:
			x.State = StateDisabled
		case ActionEnable:
			x.State = StateActive
		case ActionRevoke:
			x.State = StateRevoked
		case ActionRevokeCredentials:
			x.CredentialMode = "none"
		}
		if action == ActionRevoke || action == ActionRevokeCredentials {
			if err := s.db.revokeCreds(ctx, p.TenantID, id, now); err != nil {
				return err
			}
		}
		if err := s.db.update(ctx, x, now); err != nil {
			return err
		}
		return s.o.Authz.BumpEpoch(ctx, p.TenantID)
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.authorityChanged(p.TenantID)
	return x, nil
}

// authorityChanged tells the subscriber (Options.OnAuthority) that something of the workspace ended or changed.
func (s *Service) authorityChanged(tenantID string) {
	if s.o.OnAuthority != nil {
		s.o.OnAuthority(tenantID)
	}
}

// Sweep persists expiry (an identity past expiresAt becomes `expired`, its credentials stop working because the record check already says so)
// and caps nothing else yet (the level raise cap is X35.3f). Run it from a ticker.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	now := s.o.Now().UTC()
	due, err := s.db.expireDue(ctx, now)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, x := range due {
		x.State = StateExpired
		if err := s.db.update(ctx, x, now); err != nil {
			continue
		}
		s.auditSystem(ctx, x.Tenant, "serviceidentity.expire", "serviceidentity/"+x.ID, "ok", map[string]any{"expiresAt": x.ExpiresAt.Format(time.RFC3339)})
		_ = s.o.Authz.BumpEpoch(ctx, x.Tenant)
		s.authorityChanged(x.Tenant)
		n++
	}
	return n, nil
}

// ---- the narrow run principal ----

// MintRequest asks for the principal of one run. Datasources is a pointer on purpose: nil is refused (ErrNilDatasources), an empty set
// is a request for no data source at all. Scopes is what the job kind needs intersected with the binder's ceiling by the caller; the run
// gets the identity's own scopes narrowed to it (an empty list means no scope, never all).
type MintRequest struct {
	RunID       string
	Scopes      []string
	Datasources *DatasourceSet
}

// Mint builds the principal of a run: AuthMethod service, user id svc:<id>, no roles, no groups, scopes and datasources the intersection of
// the identity's record and the request, TokenID the run id. It reads the live record, so a disabled, revoked or expired identity (or
// another tenant's) is refused with *ErrDenied. This is the control plane's call: no credential is involved or created. Binder
// ceilings, the author's rights and step-up belong to the binding (X35.3c) and are applied by the caller before it asks.
func (s *Service) Mint(ctx context.Context, tenantID, id string, req MintRequest) (tenant.Principal, error) {
	if tenantID == "" || id == "" || req.RunID == "" {
		return tenant.Principal{}, &ErrDenied{"bad_request"}
	}
	if req.Datasources == nil {
		return tenant.Principal{}, ErrNilDatasources
	}
	x, err := s.db.get(ctx, tenantID, id)
	if err != nil {
		if errors.Is(err, errNotFound) {
			return tenant.Principal{}, &ErrDenied{"unknown_identity"}
		}
		return tenant.Principal{}, &ErrDenied{"unavailable"} // an unreadable or corrupt record (a null list) mints nothing
	}
	if st := s.effectiveState(ctx, x, s.o.Now()); st != StateActive {
		return tenant.Principal{}, &ErrDenied{"identity_" + st}
	}
	return buildPrincipal(x, intersectScopes(x.Scopes, req.Scopes), x.Datasources.Intersect(*req.Datasources), req.RunID)
}

// buildPrincipal is the single place a service tenant.Principal is built. Datasources comes from a DatasourceSet and is never nil; the
// check below makes the invariant a refusal rather than a convention (S-098).
func buildPrincipal(x *Identity, scopes []string, ds DatasourceSet, tokenID string) (tenant.Principal, error) {
	p := tenant.Principal{AuthMethod: tenant.AuthService, TenantID: x.Tenant, UserID: "svc:" + x.ID, Name: x.Name,
		Roles: []string{}, Groups: []string{}, Scopes: append([]string{}, scopes...), Datasources: ds.Slice(), TokenID: tokenID}
	if p.Datasources == nil || p.Scopes == nil {
		return tenant.Principal{}, ErrNilDatasources
	}
	return p, nil
}

// NameTaken reports whether a service identity of the tenant has this name (revoked ones count: a name stays reserved). The identity module
// uses it so no person, local or provisioned just in time, can be called like an identity (R75-02). A read error answers true (fail closed).
func (s *Service) NameTaken(ctx context.Context, tenantID, name string) bool {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM si_identity WHERE tenant=? AND name=?`, tenantID, strings.ToLower(name)).Scan(&n); err != nil {
		return true
	}
	return n > 0
}
