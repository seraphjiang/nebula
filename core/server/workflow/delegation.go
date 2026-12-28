package workflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
)

// Creator delegations (WORKFLOWS 4.2a, R54-01): the authority record behind `run.as.kind = creator`. It is never a session, cookie or
// token copy and nothing in it can be presented as a credential. It stores the definition binding hash (steps, run, triggers,
// parameters, and every workflow.call child pinned by the child's own binding hash), the rights ceiling recorded at approval, the
// approval and review dates and the expiry. Each run credential is minted per run from the intersection of the creator's current
// rights and the ceiling: a creator who gains a role does not widen the schedule, one who loses a role narrows it at once.
// Service identity bindings (X35.3, X41.5) reuse the same shape later; ServiceIdentities is the interface for that.

// Delegation is the stored record.
type Delegation struct {
	ID             string            `json:"id"`
	Workflow       string            `json:"workflow"`
	Creator        string            `json:"creator"`
	BindingHash    string            `json:"bindingHash"`
	Children       map[string]string `json:"children,omitempty"`
	Ceiling        []string          `json:"ceiling"`
	Level          string            `json:"level"`
	Approver       string            `json:"approver,omitempty"`
	ApprovedAt     time.Time         `json:"approvedAt"`
	ExpiresAt      time.Time         `json:"expiresAt"`
	LastReviewedAt time.Time         `json:"lastReviewedAt"`
	RevokedAt      *time.Time        `json:"revokedAt,omitempty"`
	RevokedReason  string            `json:"revokedReason,omitempty"`
	Version        int               `json:"version,omitempty"` // the stored version of the workflow this was approved for (answer to a create or a preview)
	Status         string            `json:"status"`            // active, expired, review_due, stale (definition changed), revoked
}

// Lifetime and review ceilings by security level: the C14 row of docs/SECURITY-LEVELS.md (1 year, 90, 30 and 7 days). A doc test
// reads that row so the two cannot drift.
var LevelLifetime = map[string]time.Duration{
	"open":     365 * 24 * time.Hour,
	"standard": 90 * 24 * time.Hour,
	"strict":   30 * 24 * time.Hour,
	"hardened": 7 * 24 * time.Hour,
}

// Authority errors a start can return (plain text, no ids).
var (
	errDelegationMissing = apierr.Forbidden("delegation_invalid", "this workflow's stored authority is missing, revoked, expired or out of date", "The owner approves the workflow again before it can run.")
)

func (s *Service) level(ctx context.Context, tenantID string) string {
	if s.o.Level != nil {
		if l := s.o.Level(ctx, tenantID); LevelLifetime[l] > 0 {
			return l
		}
	}
	return "standard"
}

func (d *db) putDelegation(ctx context.Context, tenantID string, x *Delegation) error {
	ch, _ := json.Marshal(x.Children)
	ce, _ := json.Marshal(x.Ceiling)
	_, err := d.ExecContext(ctx, `INSERT INTO wf_delegations(tenant,id,workflow,creator,binding_hash,children,ceiling,level,approver,approved_at,expires_at,last_reviewed_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(tenant,workflow,id) DO UPDATE SET creator=excluded.creator, binding_hash=excluded.binding_hash, children=excluded.children,
		  ceiling=excluded.ceiling, level=excluded.level, approver=excluded.approver, approved_at=excluded.approved_at, expires_at=excluded.expires_at,
		  last_reviewed_at=excluded.last_reviewed_at, revoked_at='', revoked_reason=''`,
		tenantID, x.ID, x.Workflow, x.Creator, x.BindingHash, string(ch), string(ce), x.Level, x.Approver, ts(x.ApprovedAt), ts(x.ExpiresAt), ts(x.LastReviewedAt))
	return err
}

func scanDelegation(sc interface{ Scan(...any) error }) (*Delegation, error) {
	var x Delegation
	var ch, ce, ap, ex, lr, rv string
	if err := sc.Scan(&x.ID, &x.Workflow, &x.Creator, &x.BindingHash, &ch, &ce, &x.Level, &x.Approver, &ap, &ex, &lr, &rv, &x.RevokedReason); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(ch), &x.Children)
	_ = json.Unmarshal([]byte(ce), &x.Ceiling)
	x.ApprovedAt, x.ExpiresAt, x.LastReviewedAt = parseTS(ap), parseTS(ex), parseTS(lr)
	if t := parseTS(rv); !t.IsZero() {
		x.RevokedAt = &t
	}
	return &x, nil
}

const delegCols = `id, workflow, creator, binding_hash, children, ceiling, level, approver, approved_at, expires_at, last_reviewed_at, revoked_at, revoked_reason`

// getDelegation is keyed by (tenant, workflow, id): the name a definition chooses is private to that workflow (R64-02).
func (d *db) getDelegation(ctx context.Context, tenantID, workflowID, id string) (*Delegation, error) {
	x, err := scanDelegation(d.QueryRowContext(ctx, `SELECT `+delegCols+` FROM wf_delegations WHERE tenant=? AND workflow=? AND id=?`, tenantID, workflowID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return x, err
}

func (d *db) listDelegations(ctx context.Context, tenantID, workflow string) ([]*Delegation, error) {
	q := `SELECT ` + delegCols + ` FROM wf_delegations WHERE tenant=?`
	args := []any{tenantID}
	if workflow != "" {
		q += ` AND workflow=?`
		args = append(args, workflow)
	}
	rows, err := d.QueryContext(ctx, q+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Delegation
	for rows.Next() {
		x, err := scanDelegation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// bindingHashOf computes the binding hash of a stored workflow including its pinned children (recursively, depth bounded).
func (s *Service) bindingHashOf(ctx context.Context, tenantID, id string, depth int) (hash string, children map[string]string, err error) {
	return s.bindingHashOfVersion(ctx, tenantID, id, 0, depth)
}

// bindingHashOfVersion hashes one exact stored version of the workflow (0: the latest); its children are the latest versions, pinned by hash.
func (s *Service) bindingHashOfVersion(ctx context.Context, tenantID, id string, version, depth int) (hash string, children map[string]string, err error) {
	w, err := s.db.getDef(ctx, tenantID, id, version)
	if err != nil {
		return "", nil, err
	}
	def, err := ParseDefinition(w.Definition)
	if err != nil {
		return "", nil, err
	}
	children = map[string]string{}
	if depth < MaxCallDepth {
		for _, c := range def.ChildWorkflows() {
			ch, _, err := s.bindingHashOf(ctx, tenantID, c, depth+1)
			if err != nil {
				children[c] = "missing"
				continue
			}
			children[c] = ch
		}
	}
	h, err := BindingHash(w.Definition, children)
	return h, children, err
}

// reached is a workflow some workflow.call leads to, and the direct child of the approved workflow it was reached through (the same id for a direct child).
type reached struct{ ID, Via string }

// reachableWorkflows lists every workflow reachable through workflow.call from the given direct children, the children included, to the call depth
// the runner allows: direct children first, then the rest, each sorted. A workflow that cannot be loaded is still listed (the read check then
// refuses it like any other).
func (s *Service) reachableWorkflows(ctx context.Context, tenantID string, direct map[string]string) []reached {
	seen := map[string]bool{}
	var out []reached
	type item struct{ id, via string }
	var queue []item
	roots := make([]string, 0, len(direct))
	for c := range direct {
		roots = append(roots, c)
	}
	slices.Sort(roots)
	for _, c := range roots {
		queue = append(queue, item{c, c})
	}
	for depth := 0; len(queue) > 0 && depth <= MaxCallDepth; depth++ {
		var next []item
		for _, it := range queue {
			if seen[it.id] {
				continue
			}
			seen[it.id] = true
			out = append(out, reached{it.id, it.via})
			w, err := s.db.getDef(ctx, tenantID, it.id, 0)
			if err != nil {
				continue
			}
			if def, err := ParseDefinition(w.Definition); err == nil {
				kids := def.ChildWorkflows()
				slices.Sort(kids)
				for _, k := range kids {
					next = append(next, item{k, it.via})
				}
			}
		}
		queue = next
	}
	return out // breadth first: every direct child comes before anything deeper
}

// DelegationRequest asks for a stored authority for the workflow named in run.as.delegation.
type DelegationRequest struct {
	ExpiresInDays int `json:"expiresInDays"` // 0: the ceiling of the level
	// Version is the stored version the approver was shown (R70-01) and is required (R71-02): a missing, zero or negative value answers 400
	// version_required. When the latest stored version differs the answer is 409 and nothing is recorded.
	Version int `json:"version"`
	// BindingHash is the hash the preview returned (parent version plus every called workflow as it was then) and is required to approve
	// (R71-01): an edit of a called workflow after the preview answers 409 child_changed and names it. Children is the preview's id to hash
	// map, used only to name what changed; the hash alone decides.
	BindingHash string            `json:"bindingHash,omitempty"`
	Children    map[string]string `json:"children,omitempty"`
	DryRun      bool              `json:"-"` // check everything and return what would be recorded (the ceiling, the pinned children, the end date) without recording it
}

// CreateDelegation records the authority for the workflow's run.as.delegation id: the caller (a signed-in session holding write on
// the workflow) becomes the creator. Step-up is required at standard and strict, four eyes at hardened, none at open; until those
// exist (Options.StepUp) creation is refused at those levels (fail closed).
func (s *Service) CreateDelegation(ctx context.Context, workflowID string, req DelegationRequest) (*Delegation, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if p.AuthMethod != tenant.AuthSession {
		return nil, apierr.Forbidden("session_required", "a stored authority is approved by a signed-in person", "Sign in and approve it in the workflow's Run as card.")
	}
	ap := authz.FromTenant(p)
	if err := s.need(ctx, ap, authz.Write, workflowID); err != nil {
		return nil, err
	}
	if err := s.need(ctx, ap, authz.Execute, workflowID); err != nil { // the creator must be able to run it: the delegation never widens that
		return nil, err
	}
	w, err := s.db.getDef(ctx, p.TenantID, workflowID, 0)
	if err != nil {
		return nil, mapErr(err)
	}
	if req.Version <= 0 {
		return nil, apierr.New(400, "version_required", "the version you were shown is required", "Send version, and bindingHash when approving, from the preview.")
	}
	if !req.DryRun && req.BindingHash == "" {
		return nil, apierr.New(400, "version_required", "the binding hash of the preview is required", "Ask for the preview first and send its bindingHash with the approval.")
	}
	if req.Version != w.Version {
		return nil, apierr.Conflict("version_conflict", "the workflow was changed after you opened it", "Reload it, look at the new steps and approve again.")
	}
	def, err := ParseDefinition(w.Definition)
	if err != nil {
		return nil, apierr.Internal()
	}
	if def.Run.As.Kind != "creator" || def.Run.As.Delegation == "" {
		return nil, apierr.Validation("this workflow does not run as its creator", "Set run.as to kind creator with a delegation name first.")
	}
	lvl := s.level(ctx, p.TenantID)
	switch lvl {
	case "hardened":
		return nil, apierr.New(501, "four_eyes_unavailable", "a second approver is needed at this security level and approvals by two people are not available yet", "Ask an operator.")
	case "standard", "strict":
		if s.o.StepUp == nil || !s.o.StepUp(ctx, p) {
			return nil, apierr.Forbidden("step_up_required", "confirm your identity again to approve a stored authority", "Sign in again and retry.")
		}
	}
	life := LevelLifetime[lvl]
	if req.ExpiresInDays > 0 {
		if d := time.Duration(req.ExpiresInDays) * 24 * time.Hour; d < life {
			life = d
		}
	}
	hash, children, err := s.bindingHashOfVersion(ctx, p.TenantID, workflowID, w.Version, 0) // the exact version checked above, never a newer one
	if err != nil {
		return nil, apierr.Internal()
	}
	// the approver must be able to read every workflow it calls: they are consenting to what those steps do (R71-03, so no hash goes to someone who may not read it)
	for _, c := range s.reachableWorkflows(ctx, p.TenantID, children) { // direct children and everything they call in turn (R72-01): the hash covers all of them
		if err := s.need(ctx, ap, authz.Read, c.ID); err != nil {
			msg := "you cannot read a workflow this one calls (" + c.ID + "), so you cannot lend your access to it"
			if c.Via != c.ID { // never name a workflow the approver may not see: say which readable one leads to it (R74-01)
				msg = "you cannot read a workflow that " + c.Via + " calls, so you cannot lend your access to it"
			}
			return nil, apierr.Forbidden("child_not_readable", msg, "Ask for read access to it, or remove the call.")
		}
	}
	if !req.DryRun && hash != req.BindingHash { // a called workflow was edited after the preview (the parent's own version was checked above)
		var changed []string
		for c, h := range children {
			if req.Children[c] != h {
				changed = append(changed, c)
			}
		}
		slices.Sort(changed)
		if len(req.Children) == 0 || len(changed) == 0 { // nothing to name (R72-02): say only that what was shown is out of date
			return nil, apierr.Conflict("preview_outdated", "what you were shown is out of date", "Reload, look at the steps again and approve again.")
		}
		return nil, apierr.Conflict("child_changed", "a workflow this one calls was changed after the preview: "+strings.Join(changed, ", "), "Reload, look at the new steps and approve again.")
	}
	// the ceiling: the creator's rights now, narrowed to what the steps need (never admin, run, agent or approve:auto)
	var ceiling []string
	pr := authz.FromTenant(p)
	for _, sc := range s.needs(ctx, p.TenantID, def) {
		if pr.HasScope(sc) {
			ceiling = append(ceiling, sc)
		}
	}
	now := s.o.Now()
	x := &Delegation{ID: def.Run.As.Delegation, Workflow: workflowID, Creator: p.UserID, BindingHash: hash, Children: children, Ceiling: ceiling, Level: lvl,
		ApprovedAt: now, ExpiresAt: now.Add(life), LastReviewedAt: now, Version: w.Version}
	if req.DryRun { // the same answer the real call would record, so the approver sees the server's ceiling, not an estimate (R70-02)
		x.Status = "preview"
		return x, nil
	}
	err = s.auditThen(ctx, audit.Entry{Action: "workflow.bind", Target: "workflow/" + workflowID, Detail: map[string]any{"delegation": x.ID, "bindingHash": hash, "expiresAt": ts(x.ExpiresAt), "level": lvl, "ceiling": ceiling}}, func() error {
		return s.db.putDelegation(ctx, p.TenantID, x)
	})
	if err != nil {
		return nil, mapErr(err)
	}
	x.Status = "active"
	return x, nil
}

// Review records that the creator looked at the delegation again (needs the same access as creating it).
func (s *Service) ReviewDelegation(ctx context.Context, workflowID, id string) (*Delegation, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	x, err := s.db.getDelegation(ctx, p.TenantID, workflowID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	ap := authz.FromTenant(p)
	if x.Creator != p.UserID || p.AuthMethod != tenant.AuthSession {
		return nil, apierr.NotFound("no such delegation", "It may not exist, or it is not yours.")
	}
	if err := s.need(ctx, ap, authz.Write, x.Workflow); err != nil {
		return nil, err
	}
	now := s.o.Now()
	err = s.auditThen(ctx, audit.Entry{Action: "workflow.bind", Target: "workflow/" + x.Workflow, Detail: map[string]any{"delegation": id, "review": true}}, func() error {
		_, e := s.db.ExecContext(ctx, `UPDATE wf_delegations SET last_reviewed_at=? WHERE tenant=? AND workflow=? AND id=? AND revoked_at=''`, ts(now), p.TenantID, x.Workflow, id)
		return e
	})
	if err != nil {
		return nil, mapErr(err)
	}
	x.LastReviewedAt = now
	s.statusOf(ctx, p.TenantID, x)
	return x, nil
}

// ListDelegations is the admin access view: the creator, the workflow, the ceiling, the expiry, the last review (needs read on the
// workflow, or lists the caller's own).
func (s *Service) ListDelegations(ctx context.Context, workflowID string) ([]*Delegation, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	ap := authz.FromTenant(p)
	if workflowID != "" {
		if err := s.need(ctx, ap, authz.Read, workflowID); err != nil {
			return nil, err
		}
	}
	all, err := s.db.listDelegations(ctx, p.TenantID, workflowID)
	if err != nil {
		return nil, apierr.Internal()
	}
	out := []*Delegation{}
	for _, x := range all {
		if workflowID == "" && x.Creator != p.UserID {
			continue
		}
		s.statusOf(ctx, p.TenantID, x)
		out = append(out, x)
	}
	return out, nil
}

// RevokeDelegation ends the authority (the creator, or anyone holding write on the workflow) and cancels runs that use it.
func (s *Service) RevokeDelegation(ctx context.Context, workflowID, id string) error {
	p, err := principalOf(ctx)
	if err != nil {
		return err
	}
	x, err := s.db.getDelegation(ctx, p.TenantID, workflowID, id)
	if err != nil {
		return mapErr(err)
	}
	if err := s.need(ctx, authz.FromTenant(p), authz.Write, x.Workflow); err != nil {
		return err
	}
	return s.revoke(ctx, p.TenantID, x, "revoked by "+p.UserID, p.UserID)
}

func (s *Service) revoke(ctx context.Context, tenantID string, x *Delegation, reason, actor string) error {
	err := s.auditThen(ctx, audit.Entry{Action: "workflow.bind", Target: "workflow/" + x.Workflow, Tenant: tenantID, Actor: actor, Detail: map[string]any{"delegation": x.ID, "revoked": true, "reason": reason}}, func() error {
		_, e := s.db.ExecContext(ctx, `UPDATE wf_delegations SET revoked_at=?, revoked_reason=? WHERE tenant=? AND workflow=? AND id=? AND revoked_at=''`, ts(s.o.Now()), reason, tenantID, x.Workflow, x.ID)
		return e
	})
	if err != nil {
		return mapErr(err)
	}
	s.cancelWhere(func(rc *runCtl) bool { return rc.tenant == tenantID && rc.delegation == x.ID }, "The stored authority of this workflow was revoked.")
	return nil
}

// RevokeCreatorAuthority revokes every delegation a person created: called when the person revokes all sessions, resets credentials,
// is demoted, disabled or removed (WORKFLOWS 4.2a). It also erases their runs when erase is set (S-029).
func (s *Service) RevokeCreatorAuthority(ctx context.Context, tenantID, userID, reason string, erase bool) error {
	all, err := s.db.listDelegations(ctx, tenantID, "")
	if err != nil {
		return err
	}
	for _, x := range all {
		if x.Creator == userID && x.RevokedAt == nil {
			if err := s.revoke(ctx, tenantID, x, reason, "_system"); err != nil {
				return err
			}
		}
	}
	s.cancelWhere(func(rc *runCtl) bool { return rc.tenant == tenantID && rc.run.starter == userID }, "The person who started this run no longer has access.")
	if erase {
		return s.db.deleteUserRuns(ctx, tenantID, userID)
	}
	return nil
}

// CancelUserRuns cancels every queued and running run a person started (R65-01: a password reset or a disable ends their sessions, so
// what they started under them must not go on). Delegations stay; they have their own revocation.
func (s *Service) CancelUserRuns(tenantID, userID, reason string) {
	s.cancelWhere(func(rc *runCtl) bool { return rc.tenant == tenantID && rc.run.starter == userID }, reason)
}

// statusOf fills Status from the current clock and the current definitions.
func (s *Service) statusOf(ctx context.Context, tenantID string, x *Delegation) {
	now := s.o.Now()
	switch {
	case x.RevokedAt != nil:
		x.Status = "revoked"
	case !now.Before(x.ExpiresAt):
		x.Status = "expired"
	case now.Sub(x.LastReviewedAt) > LevelLifetime[x.Level]:
		x.Status = "review_due"
	default:
		x.Status = "active"
		if h, _, err := s.bindingHashOf(ctx, tenantID, x.Workflow, 0); err != nil || h != x.BindingHash {
			x.Status = "stale"
		}
	}
}

// checkDelegation is the live check of a start (and of a child call): active, bound to this exact definition and children.
//
// version is the exact stored version that will run (0: the latest). The approved hash must equal the hash of THAT version, so an older
// stored version never runs under an authority nobody approved for it (R64-01).
func (s *Service) checkDelegation(ctx context.Context, tenantID, workflowID, id string, version int) (*Delegation, error) {
	x, err := s.db.getDelegation(ctx, tenantID, workflowID, id) // a delegation of another workflow is never found here (R55-02, R64-02)
	if err != nil {
		return nil, errDelegationMissing
	}
	s.statusOf(ctx, tenantID, x)
	if x.Status != "active" {
		return nil, errDelegationMissing
	}
	h, _, err := s.bindingHashOfVersion(ctx, tenantID, workflowID, version, 0)
	if err != nil || h != x.BindingHash {
		return nil, errDelegationMissing
	}
	return x, nil
}

// creatorPrincipal builds the run principal of a delegated run: the creator's current rights intersected with the ceiling.
func (s *Service) creatorPrincipal(ctx context.Context, tenantID string, x *Delegation, def *Definition) (tenant.Principal, error) {
	need := s.needs(ctx, tenantID, def)
	if s.o.Principals == nil {
		return tenant.Principal{}, apierr.New(501, "identity_unavailable", "this server cannot look up the creator's current rights", "Ask an operator.")
	}
	cur, ok, err := s.o.Principals.Resolve(ctx, tenantID, x.Creator)
	if err != nil {
		return tenant.Principal{}, apierr.Internal()
	}
	if !ok {
		return tenant.Principal{}, errDelegationMissing
	}
	return narrow(cur, intersect(x.Ceiling, need), "delegation:"+x.ID), nil
}

// CurrentBindingHash is the binding hash of the latest stored version of a workflow (what a service identity binding is made for now).
func (s *Service) CurrentBindingHash(ctx context.Context, tenantID, id string) (string, error) {
	w, err := s.db.getDef(ctx, tenantID, id, 0)
	if err != nil {
		return "", err
	}
	h, _, err := s.bindingHashOfVersion(ctx, tenantID, id, w.Version, 0)
	return h, err
}

// identityPrincipal mints the run principal of a workflow that runs as a service identity: the binding hash of the exact version that runs
// is computed here (steps, run, triggers, params and pinned children, WORKFLOWS 4.2a), so an edit after the approval stops the run.
func (s *Service) identityPrincipal(ctx context.Context, tenantID string, def *Definition, version int, runID string) (tenant.Principal, error) {
	if s.o.Identities == nil {
		return tenant.Principal{}, errNoAccess
	}
	h, _, err := s.bindingHashOfVersion(ctx, tenantID, def.ID, version, 0)
	if err != nil {
		return tenant.Principal{}, errNoAccess
	}
	return s.o.Identities.Principal(ctx, IdentityRequest{Tenant: tenantID, Workflow: def.ID, Identity: def.Run.As.Identity, RunID: runID, Scopes: def.Run.As.Scopes, Hash: h})
}

// narrow returns a run principal: the person's roles for display, only the listed scopes (those the person holds now), never a
// session, so session only operations refuse it.
func narrow(base tenant.Principal, scopes []string, tokenID string) tenant.Principal {
	held := tenant.Principal{Scopes: base.Scopes}
	var sc []string
	for _, x := range scopes {
		if held.HasScope(x) && x != "admin" && x != "run" && x != "agent" && x != "approve:auto" {
			sc = append(sc, x)
		}
	}
	slices.Sort(sc)
	base.Scopes = sc
	base.AuthMethod = tenant.AuthToken
	base.TokenID = tokenID
	base.Groups = slices.Clone(base.Groups)
	return base
}

func intersect(a, b []string) []string {
	var out []string
	for _, x := range a {
		if slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}
