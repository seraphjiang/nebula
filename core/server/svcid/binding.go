package svcid

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
)

// Binding of a service identity to a subject (X35.3c, SERVICE-IDENTITIES 6, ADR 0009 decision 2 as answered in 5a): the stored approval by which
// a person lends an identity's authority to unattended code. The subject is a workflow or a scheduled job; the hash is computed by the
// subject's owner (workflow BindingHash, scheduler job hash) and only compared here. No credential is involved: a run gets a principal
// minted by the control plane (Principal), and every mint re-checks the binding, the binder and the identity live.
const (
	SubjectWorkflow = "workflow"
	SubjectJob      = "job"

	BindingActive        = "active"
	BindingPendingReview = "pending_review"
	BindingRevoked       = "revoked"

	maxReviewPeriod = 90 * 24 * time.Hour
)

var (
	subjectIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	hashRe      = regexp.MustCompile(`^[A-Za-z0-9._:-]{8,128}$`)
)

// Binding is the approval record. Scopes and Datasources are the ceiling: what the binder could delegate at approval, cut to what the
// kind needs and the identity holds. It never grows by itself (only a new bind widens it).
type Binding struct {
	ID             string        `json:"id"`
	SubjectKind    string        `json:"subjectKind"`
	SubjectID      string        `json:"subjectId"`
	Identity       string        `json:"identity"`
	Binder         string        `json:"binder"`
	Approver       string        `json:"approver,omitempty"` // the second person at hardened (four eyes)
	Scopes         []string      `json:"scopes"`
	Datasources    DatasourceSet `json:"datasources"`
	Hash           string        `json:"hash"`
	State          string        `json:"state"`
	Reason         string        `json:"reason,omitempty"`
	Level          string        `json:"level"`
	ApprovedAt     time.Time     `json:"approvedAt"`
	ExpiresAt      time.Time     `json:"expiresAt"`
	LastReviewedAt time.Time     `json:"lastReviewedAt"`
	ReviewDueAt    time.Time     `json:"reviewDueAt"`
	Version        int           `json:"version"`
	// Cut lists the requested scopes that did not make it into the ceiling (the bind form shows what was cut). Not stored.
	Cut    []string `json:"cut,omitempty"`
	Tenant string   `json:"-"`
}

// PrincipalResolver gives the current rights of a person (ok false: gone or disabled). It is the same resolver the workflow engine uses.
type PrincipalResolver interface {
	Resolve(ctx context.Context, tenantID, userID string) (p tenant.Principal, ok bool, err error)
}

// BindRequest asks to bind Identity to a subject. Scopes are what the subject's kind needs (the ceiling is cut to them); Datasources nil
// means every data source of the identity. Hash is the content hash the subject owner computed for exactly what will run.
type BindRequest struct {
	SubjectKind string
	SubjectID   string
	Identity    string
	Scopes      []string
	Datasources *DatasourceSet
	Hash        string
	DryRun      bool // check everything and compute the ceiling, store and audit nothing
}

// RunRequest is what the control plane gives to Principal for one run.
type RunRequest struct {
	Tenant      string
	SubjectKind string
	SubjectID   string
	Identity    string
	RunID       string
	Scopes      []string // what this run needs; the principal gets their intersection with the ceiling
	Hash        string   // the hash of exactly what will run now
}

// IdentityState is the answer of State: what the workflow service needs to pause before minting (SERVICE-IDENTITIES 12).
type IdentityState struct {
	State             string
	CredentialVersion int
}

var bindingMigration = `
CREATE TABLE si_binding (
  tenant TEXT NOT NULL, id TEXT NOT NULL, subject_kind TEXT NOT NULL, subject_id TEXT NOT NULL, identity TEXT NOT NULL,
  binder TEXT NOT NULL, approver TEXT NOT NULL DEFAULT '', scopes TEXT NOT NULL, datasources TEXT NOT NULL CHECK (datasources LIKE '[%'),
  hash TEXT NOT NULL, state TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '', level TEXT NOT NULL,
  approved_at INTEGER NOT NULL, expires_at INTEGER NOT NULL, last_reviewed_at INTEGER NOT NULL, version INTEGER NOT NULL DEFAULT 1,
  PRIMARY KEY (tenant, subject_kind, subject_id));
CREATE INDEX si_binding_identity ON si_binding (tenant, identity);
`

const bindCols = `id,subject_kind,subject_id,identity,binder,approver,scopes,datasources,hash,state,reason,level,approved_at,expires_at,last_reviewed_at,version`

func scanBinding(tenantID string, r scanner) (*Binding, error) {
	var b Binding
	var sc, ds string
	var ap, ex, rv int64
	if err := r.Scan(&b.ID, &b.SubjectKind, &b.SubjectID, &b.Identity, &b.Binder, &b.Approver, &sc, &ds, &b.Hash, &b.State, &b.Reason, &b.Level, &ap, &ex, &rv, &b.Version); err != nil {
		return nil, err
	}
	b.Tenant = tenantID
	b.ApprovedAt, b.ExpiresAt, b.LastReviewedAt = fromMS(ap), fromMS(ex), fromMS(rv)
	_ = json.Unmarshal([]byte(sc), &b.Scopes)
	if b.Scopes == nil {
		b.Scopes = []string{}
	}
	var err error
	if b.Datasources, err = parseStored(ds); err != nil { // a null or broken list is refused, never read as unrestricted (S-098)
		return nil, err
	}
	b.ReviewDueAt = b.LastReviewedAt.Add(reviewPeriod(b.Level))
	return &b, nil
}

var levelRank = map[string]int{"open": 0, "standard": 1, "strict": 2, "hardened": 3}

// reviewPeriod is half the lifetime of the level, at most 90 days (SERVICE-IDENTITIES 6).
func reviewPeriod(level string) time.Duration {
	d := LevelLifetime[level]
	if d == 0 {
		d = LevelLifetime["standard"]
	}
	return min(d/2, maxReviewPeriod)
}

func (d *db) getBinding(ctx context.Context, tenantID, kind, id string) (*Binding, error) {
	b, err := scanBinding(tenantID, d.QueryRowContext(ctx, `SELECT `+bindCols+` FROM si_binding WHERE tenant=? AND subject_kind=? AND subject_id=?`, tenantID, kind, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return b, err
}

func (d *db) putBinding(ctx context.Context, b *Binding, expectVersion int) error {
	sc, _ := json.Marshal(b.Scopes)
	ds, _ := json.Marshal(b.Datasources.Slice())
	if expectVersion == 0 {
		_, err := d.ExecContext(ctx, `INSERT INTO si_binding (tenant,`+bindCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			b.Tenant, b.ID, b.SubjectKind, b.SubjectID, b.Identity, b.Binder, b.Approver, string(sc), string(ds), b.Hash, b.State, b.Reason, b.Level, ms(b.ApprovedAt), ms(b.ExpiresAt), ms(b.LastReviewedAt), b.Version)
		return err
	}
	r, err := d.ExecContext(ctx, `UPDATE si_binding SET identity=?,binder=?,approver=?,scopes=?,datasources=?,hash=?,state=?,reason=?,level=?,approved_at=?,expires_at=?,last_reviewed_at=?,version=?
		WHERE tenant=? AND subject_kind=? AND subject_id=? AND version=?`,
		b.Identity, b.Binder, b.Approver, string(sc), string(ds), b.Hash, b.State, b.Reason, b.Level, ms(b.ApprovedAt), ms(b.ExpiresAt), ms(b.LastReviewedAt), b.Version, b.Tenant, b.SubjectKind, b.SubjectID, expectVersion)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return apierr.Conflict("version_conflict", "the binding changed while you were working on it", "Load it again and retry.")
	}
	return nil
}

// markBinding moves an active binding to a state with a reason (a compare and set on the state, so a race writes once).
func (d *db) markBinding(ctx context.Context, tenantID, kind, id, from, to, reason string) (bool, error) {
	r, err := d.ExecContext(ctx, `UPDATE si_binding SET state=?, reason=?, version=version+1 WHERE tenant=? AND subject_kind=? AND subject_id=? AND state=?`, to, reason, tenantID, kind, id, from)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n == 1, nil
}

// ---- approval strength ----

// approval applies the strength of ADR 0009 5a decision 2 to a binding: nothing at open, step-up at standard and strict (refused while no
// step-up exists: fail closed), four eyes at hardened (501 until X37.4 provides SecondApprover). It returns the second person at hardened.
func (s *Service) approval(ctx context.Context, p tenant.Principal, what string) (string, error) {
	switch s.level(ctx, p.TenantID) {
	case "hardened":
		if s.o.SecondApprover == nil || s.o.Principals == nil {
			return "", apierr.New(501, "four_eyes_unavailable", "a second approver is needed at this security level and approvals by two people are not available yet", "Ask an operator.")
		}
		id, err := s.o.SecondApprover(ctx, p, what)
		if err != nil {
			return "", err
		}
		if id == "" || id == p.UserID || strings.HasPrefix(id, "svc:") { // an identity or the same person is not a second party
			return "", apierr.Forbidden("second_approver_required", "a second person who is not you has to approve this", "Ask another administrator.")
		}
		cur, ok, err := s.o.Principals.Resolve(ctx, p.TenantID, id)
		if err != nil {
			return "", apierr.Internal()
		}
		if !ok || !cur.HasScope("admin") {
			return "", apierr.Forbidden("second_approver_required", "the second approver has to be an administrator of this workspace", "Ask another administrator.")
		}
		return id, nil
	case "standard", "strict":
		if s.o.StepUp == nil || !s.o.StepUp(ctx, p) {
			return "", apierr.Forbidden("step_up_required", "confirm your identity again to "+what, "Sign in again and retry.")
		}
	}
	return "", nil
}

// heldBy says whether a person holds a scope for delegation. A session starts runs without the run scope (WORKFLOWS 5), so run counts as held.
func heldBy(p tenant.Principal, scope string) bool {
	return scope == "run" || p.HasScope(scope)
}

// datasourcesOf is the data source set of a person's principal: nil means unrestricted (never a nil set on the identity side).
func datasourcesOf(p tenant.Principal) DatasourceSet {
	if p.Datasources == nil || slices.Contains(p.Datasources, "*") {
		return AllDatasources()
	}
	d, err := NewDatasourceSet(p.Datasources...)
	if err != nil {
		return NoDatasources() // an unreadable list grants nothing
	}
	return d
}

func (s *Service) subjectWrite(ctx context.Context, p tenant.Principal, kind, id string) error {
	if s.o.SubjectWrite == nil {
		return apierr.New(503, "unavailable", "binding is not available on this server", "Ask an operator.")
	}
	return s.o.SubjectWrite(ctx, p, kind, id)
}

// resolveHash is the hash a binding or review is made for. With SubjectHash wired the owner of the subject decides and a given hash must
// agree (the person saw an older version otherwise); without it the in-process caller's hash is used.
func (s *Service) resolveHash(ctx context.Context, p tenant.Principal, kind, id, given string) (string, error) {
	if s.o.SubjectHash == nil {
		return given, nil
	}
	h, err := s.o.SubjectHash(ctx, p, kind, id)
	if err != nil {
		return "", err
	}
	if given != "" && given != h {
		return "", apierr.Conflict("version_conflict", "the "+kind+" changed after you looked at it", "Load it again, check what it does and bind again.")
	}
	return h, nil
}

func validSubject(kind, id string) error {
	if kind != SubjectWorkflow && kind != SubjectJob {
		return apierr.Validation("the subject kind is not valid", "Use workflow or job.")
	}
	if !subjectIDRe.MatchString(id) {
		return apierr.Validation("the subject id is not valid", "")
	}
	return nil
}

// ---- operations ----

// Bind binds an identity to a subject (or rebinds, which is the only way to widen): the caller is a person in a session who holds `use` on
// the identity (live) and `write` on the subject, approved at the level's strength. The ceiling is computed from the identity, the kind's
// needs and the binder's own rights now, so a viewer cannot schedule an admin scoped query (SERVICE-IDENTITIES 5).
func (s *Service) Bind(ctx context.Context, req BindRequest) (*Binding, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if err := validSubject(req.SubjectKind, req.SubjectID); err != nil {
		return nil, err
	}
	if req.Scopes == nil || len(req.Scopes) > 16 {
		return nil, apierr.Validation("scopes are required", "List the scopes the subject needs (it may be an empty list).")
	}
	if err := s.need(ctx, p, authz.Use, req.Identity); err != nil {
		return nil, err
	}
	if err := s.subjectWrite(ctx, p, req.SubjectKind, req.SubjectID); err != nil {
		return nil, err
	}
	if s.o.SubjectHash != nil && req.Hash == "" && !req.DryRun { // R81-01: the person must have seen what they bind (the preview returns the hash)
		return nil, apierr.New(400, "hash_required", "the hash of what you are binding is required", "Preview with dryRun first and send its hash as expectHash.")
	}
	hash, err := s.resolveHash(ctx, p, req.SubjectKind, req.SubjectID, req.Hash)
	if err != nil {
		return nil, mapErr(err)
	}
	if !hashRe.MatchString(hash) {
		return nil, apierr.Validation("the content hash is missing or not valid", "Bind the subject from its own page.")
	}
	req.Hash = hash
	x, err := s.db.get(ctx, p.TenantID, req.Identity)
	if err != nil {
		return nil, apierr.NotFound("no such service identity", "It may not exist, or you may not have access to it.")
	}
	if st := s.effectiveState(ctx, x, s.o.Now()); st != StateActive {
		return nil, apierr.Conflict("identity_not_active", "this service identity is "+st+" and cannot be bound", "Use another identity or ask an administrator.")
	}
	approver, err := s.approval(ctx, p, "bind this identity")
	if err != nil {
		return nil, err
	}
	ceilingScopes, cut := cutScopes(x.Scopes, req.Scopes, p)
	ceilingDS := x.Datasources.Intersect(datasourcesOf(p))
	if req.Datasources != nil {
		ceilingDS = ceilingDS.Intersect(*req.Datasources)
	}
	now := s.o.Now()
	lvl := s.level(ctx, p.TenantID)
	b := &Binding{ID: "bd_" + randBase32(16)[:26], SubjectKind: req.SubjectKind, SubjectID: req.SubjectID, Identity: x.ID, Binder: p.UserID, Approver: approver,
		Scopes: ceilingScopes, Datasources: ceilingDS, Hash: req.Hash, State: BindingActive, Level: lvl, ApprovedAt: now, LastReviewedAt: now, Version: 1, Tenant: p.TenantID,
		ExpiresAt: now.Add(LevelLifetime[lvl])}
	if !x.ExpiresAt.IsZero() && x.ExpiresAt.Before(b.ExpiresAt) {
		b.ExpiresAt = x.ExpiresAt // approvals expire with the identity
	}
	b.ReviewDueAt = now.Add(reviewPeriod(lvl))
	expect := 0
	if old, err := s.db.getBinding(ctx, p.TenantID, req.SubjectKind, req.SubjectID); err == nil {
		b.ID, b.Version, expect = old.ID, old.Version+1, old.Version
	} else if !errors.Is(err, errNotFound) {
		return nil, apierr.Internal()
	}
	if req.DryRun {
		b.Cut = cut
		return b, nil
	}
	err = s.auditThen(ctx, audit.Entry{Action: "serviceidentity.bind", Target: "serviceidentity/" + x.ID, Detail: map[string]any{
		"subject": req.SubjectKind + "/" + req.SubjectID, "hash": req.Hash, "scopes": ceilingScopes, "cut": cut, "level": lvl, "approver": approver}},
		func() error { return s.db.putBinding(ctx, b, expect) })
	if err != nil {
		return nil, mapErr(err)
	}
	b.Cut = cut
	return b, nil
}

// cutScopes returns the ceiling scopes (identity ∩ needed ∩ held by the binder, sorted) and the needed ones that were left out.
func cutScopes(identity, needed []string, binder tenant.Principal) (kept, cut []string) {
	kept, cut = []string{}, []string{}
	for _, sc := range needed {
		if slices.Contains(kept, sc) || slices.Contains(cut, sc) {
			continue
		}
		if slices.Contains(identity, sc) && slices.Contains(ServiceScopes, sc) && heldBy(binder, sc) {
			kept = append(kept, sc)
		} else {
			cut = append(cut, sc)
		}
	}
	slices.Sort(kept)
	slices.Sort(cut)
	return kept, cut
}

// Review re-approves an unchanged binding (hash equal) after a pause or before the review date. It never widens: the ceiling is cut to the
// binder's rights now, and a changed hash needs a new Bind.
func (s *Service) Review(ctx context.Context, kind, id, hash string) (*Binding, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if err := validSubject(kind, id); err != nil {
		return nil, err
	}
	b, err := s.db.getBinding(ctx, p.TenantID, kind, id)
	if err != nil {
		return nil, apierr.NotFound("no binding for this subject", "")
	}
	if err := s.need(ctx, p, authz.Use, b.Identity); err != nil {
		return nil, err
	}
	if err := s.subjectWrite(ctx, p, kind, id); err != nil {
		return nil, err
	}
	// the subject's CURRENT hash decides, not what the reviewer sent: a changed subject needs a new bind, and the audit row says what it covered (R80-02)
	hash, err = s.resolveHash(ctx, p, kind, id, hash)
	if err != nil {
		return nil, mapErr(err)
	}
	now := s.o.Now()
	if b.State == BindingRevoked || !now.Before(b.ExpiresAt) || !now.Before(b.ApprovedAt.Add(LevelLifetime[s.level(ctx, p.TenantID)])) || hash != b.Hash {
		return nil, apierr.Conflict("bind_again", "this binding cannot be reviewed because it ended or what it covers changed", "Bind the identity again.")
	}
	x, err := s.db.get(ctx, p.TenantID, b.Identity)
	if err != nil || s.effectiveState(ctx, x, now) != StateActive {
		return nil, apierr.Conflict("identity_not_active", "the service identity is not active", "Use another identity or ask an administrator.")
	}
	approver, err := s.approval(ctx, p, "review this binding")
	if err != nil {
		return nil, err
	}
	nb := *b
	nb.Scopes, _ = cutScopes(x.Scopes, b.Scopes, p) // never grows: only scopes already in the ceiling that the reviewer and the identity still hold
	nb.Datasources = b.Datasources.Intersect(x.Datasources).Intersect(datasourcesOf(p))
	nb.State, nb.Reason, nb.LastReviewedAt, nb.Approver, nb.Binder, nb.Version = BindingActive, "", now, approver, p.UserID, b.Version+1
	if cur := s.level(ctx, p.TenantID); levelRank[cur] > levelRank[nb.Level] { // approved at the stronger level now: record it and cap the end by it
		nb.Level = cur
	}
	if end := nb.ApprovedAt.Add(LevelLifetime[nb.Level]); end.Before(nb.ExpiresAt) {
		nb.ExpiresAt = end
	}
	nb.ReviewDueAt = now.Add(reviewPeriod(nb.Level))
	err = s.auditThen(ctx, audit.Entry{Action: "serviceidentity.binding.review", Target: "serviceidentity/" + b.Identity, Detail: map[string]any{
		"subject": kind + "/" + id, "hash": b.Hash, "approver": approver}}, func() error { return s.db.putBinding(ctx, &nb, b.Version) })
	if err != nil {
		return nil, mapErr(err)
	}
	return &nb, nil
}

// Unbind ends a binding. It only removes authority, so it needs `write` on the subject and no step-up.
func (s *Service) Unbind(ctx context.Context, kind, id string) error {
	p, err := person(ctx)
	if err != nil {
		return err
	}
	if err := validSubject(kind, id); err != nil {
		return err
	}
	if err := s.subjectWrite(ctx, p, kind, id); err != nil {
		return err
	}
	b, err := s.db.getBinding(ctx, p.TenantID, kind, id)
	if err != nil {
		return apierr.NotFound("no binding for this subject", "")
	}
	owner := ""
	if x, err := s.db.get(ctx, p.TenantID, b.Identity); err == nil {
		owner = x.Owner
	}
	if b.Binder == p.UserID && b.Binder != "" {
		owner = p.UserID
	}
	if err := holdsToStop(p, owner, b.Scopes, b.Datasources); err != nil { // R87-01
		return err
	}
	err = mapErr(s.auditThen(ctx, audit.Entry{Action: "serviceidentity.unbind", Target: "serviceidentity/" + b.Identity, Detail: map[string]any{"subject": kind + "/" + id}}, func() error {
		_, err := s.db.ExecContext(ctx, `UPDATE si_binding SET state=?, reason='unbound', version=version+1 WHERE tenant=? AND subject_kind=? AND subject_id=?`, BindingRevoked, p.TenantID, kind, id)
		return err
	}))
	if err == nil {
		s.authorityChanged(p.TenantID)
	}
	return err
}

// GetBinding returns the binding of a subject: the identity's `read` right is needed (metadata only, never a hash of a secret: there is none).
func (s *Service) GetBinding(ctx context.Context, kind, id string) (*Binding, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := validSubject(kind, id); err != nil {
		return nil, err
	}
	b, err := s.db.getBinding(ctx, p.TenantID, kind, id)
	if err != nil {
		return nil, apierr.NotFound("no binding for this subject", "")
	}
	if err := s.need(ctx, p, authz.Read, b.Identity); err != nil {
		return nil, apierr.NotFound("no binding for this subject", "")
	}
	return b, nil
}

// State is the identity's state now (SERVICE-IDENTITIES 12), so the workflow service can pause before minting.
func (s *Service) State(ctx context.Context, tenantID, id string) (IdentityState, error) {
	x, err := s.db.get(ctx, tenantID, id)
	if err != nil {
		return IdentityState{}, &ErrDenied{"unknown_identity"}
	}
	return IdentityState{State: s.effectiveState(ctx, x, s.o.Now()), CredentialVersion: x.CredentialVersion}, nil
}

// pend moves an active binding to pending_review (once, audited as the system) and returns the denial. A binding that changed state in the
// meantime is left alone.
func (s *Service) pend(ctx context.Context, b *Binding, reason string) error {
	if ok, err := s.db.markBinding(context.WithoutCancel(ctx), b.Tenant, b.SubjectKind, b.SubjectID, BindingActive, BindingPendingReview, reason); err == nil && ok {
		s.auditSystem(ctx, b.Tenant, "serviceidentity.binding.pending_review", "serviceidentity/"+b.Identity, "denied", map[string]any{"subject": b.SubjectKind + "/" + b.SubjectID, "reason": reason})
	}
	return &ErrDenied{reason}
}

// Principal mints the run principal of a bound subject, after every live check of SERVICE-IDENTITIES 5 and 6. The result is the narrow
// service principal: scopes and data sources are the intersection of the ceiling, the run's needs and the identity now. Any failure is an
// *ErrDenied (run state `denied`); a failure that proves the authority is gone also moves the binding to pending_review, so the job or
// workflow stays stopped until a person reviews it. No credential exists on this path.
func (s *Service) Principal(ctx context.Context, r RunRequest) (tenant.Principal, error) {
	if r.Tenant == "" || r.SubjectID == "" || r.Identity == "" || r.RunID == "" || r.SubjectKind == "" {
		return tenant.Principal{}, &ErrDenied{"bad_request"}
	}
	b, err := s.db.getBinding(ctx, r.Tenant, r.SubjectKind, r.SubjectID)
	if err != nil {
		return tenant.Principal{}, &ErrDenied{"binding_missing"}
	}
	if b.Identity != r.Identity {
		return tenant.Principal{}, &ErrDenied{"binding_identity_mismatch"}
	}
	if b.State != BindingActive {
		return tenant.Principal{}, &ErrDenied{"binding_" + b.State}
	}
	now := s.o.Now()
	switch {
	case r.Hash == "" || r.Hash != b.Hash:
		return tenant.Principal{}, s.pend(ctx, b, "hash_mismatch")
	}
	if why := bindingStop(b, s.level(ctx, r.Tenant), now); why != "" { // level raised, expired or review overdue (R80-01), the same rule the sweeper applies
		return tenant.Principal{}, s.pend(ctx, b, why)
	}
	if s.o.Principals == nil || s.o.Authz == nil {
		return tenant.Principal{}, &ErrDenied{"unavailable"} // nothing to prove the binder with: no mint
	}
	binder, ok, err := s.o.Principals.Resolve(ctx, r.Tenant, b.Binder)
	if err != nil {
		return tenant.Principal{}, &ErrDenied{"unavailable"}
	}
	if !ok {
		return tenant.Principal{}, s.pend(ctx, b, "binder_gone")
	}
	if b.Approver != "" {
		if _, ok, err := s.o.Principals.Resolve(ctx, r.Tenant, b.Approver); err != nil {
			return tenant.Principal{}, &ErrDenied{"unavailable"}
		} else if !ok {
			return tenant.Principal{}, s.pend(ctx, b, "approver_gone")
		}
	}
	// the ceiling must still be a subset of what the binder holds now (R72-11): it is never narrowed silently
	for _, sc := range b.Scopes {
		if !heldBy(binder, sc) {
			return tenant.Principal{}, s.pend(ctx, b, "binder_demoted")
		}
	}
	if !b.Datasources.SubsetOf(datasourcesOf(binder)) {
		return tenant.Principal{}, s.pend(ctx, b, "binder_demoted")
	}
	if d := s.o.Authz.Can(ctx, authz.FromTenant(binder), authz.Use, s.ref(r.Tenant, b.Identity)); !d.Allow {
		if d.Err != nil {
			return tenant.Principal{}, &ErrDenied{"unavailable"}
		}
		return tenant.Principal{}, s.pend(ctx, b, "binder_lost_use")
	}
	ds := b.Datasources
	return s.Mint(ctx, r.Tenant, b.Identity, MintRequest{RunID: r.RunID, Scopes: intersectScopes(b.Scopes, r.Scopes), Datasources: &ds})
}

// Retire disables or revokes an identity from a person's session or an API token holding `write` (the safe direction, ADR 0009 decision 12:
// an agent may do it with approval; the MCP layer demands the approval). Enable, widening and credentials stay with SetState and a session.
func (s *Service) Retire(ctx context.Context, id, action string, dry bool) (*Identity, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if action != ActionDisable && action != ActionRevoke {
		return nil, apierr.Validation("action must be disable or revoke", "")
	}
	if p.AuthMethod != tenant.AuthSession && p.AuthMethod != tenant.AuthToken { // never a service principal, an extension or a third party grant
		return nil, apierr.Forbidden("session_required", "this is done by a person or their API token", "Use the Access page or your token.")
	}
	if !p.HasScope("write") {
		return nil, apierr.Forbidden("insufficient_scope", "this operation needs the 'write' scope", "Use a token with write.")
	}
	return s.setState(ctx, p, id, action, dry)
}

// ActiveBinding is the control plane's read of a binding (no caller, no engine decision): nil error only for an active one. The scheduler
// uses it to see whether a job may be approved.
func (s *Service) ActiveBinding(ctx context.Context, tenantID, kind, id string) (*Binding, error) {
	b, err := s.db.getBinding(ctx, tenantID, kind, id)
	if err != nil {
		return nil, err
	}
	if b.State != BindingActive || !s.o.Now().Before(b.ExpiresAt) {
		return nil, errNotFound
	}
	return b, nil
}
