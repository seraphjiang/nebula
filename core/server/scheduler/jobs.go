package scheduler

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/tenant"
)

var secretFieldRe = regexp.MustCompile(`(?i)(secret|passw|token|api[-_ ]?key|credential|authorization|private[-_ ]?key|bearer)`)

func newID(prefix string) string {
	b := make([]byte, idRandomBytes)
	_, _ = rand.Read(b)
	return prefix + b32.EncodeToString(b)[:26]
}

func principalOf(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok || p.UserID == "" {
		return p, apierr.Unauthorized("missing or invalid credentials")
	}
	return p, nil
}

func (s *Service) ref(tenantID, id string) authz.Ref {
	return authz.Ref{Tenant: tenantID, Type: authz.JobType, ID: id}
}

func denial(d authz.Decision) error {
	switch {
	case d.Err != nil:
		return apierr.Internal()
	case d.Hidden:
		return apierr.NotFound("no such job", "It may not exist, or you may not have access to it.")
	case d.Reason == "ceiling":
		return apierr.Forbidden("insufficient_scope", "this credential is not allowed to do that", "Use a session or a token with the run scope.")
	}
	return apierr.Forbidden("forbidden_resource", "you do not have access to do that", "Ask the owner of the job for access.")
}

func (s *Service) need(ctx context.Context, ap authz.Principal, action, id string) error {
	if s.o.Authz == nil {
		return apierr.Internal() // fail closed: no engine, no access
	}
	d := s.o.Authz.Can(ctx, ap, action, s.ref(ap.Tenant, id))
	if !d.Allow {
		s.auditDenied(ctx, ap, "job."+action, id, d.Reason)
		return denial(d)
	}
	return nil
}

func (s *Service) auditDenied(ctx context.Context, ap authz.Principal, action, id, reason string) {
	if s.o.Audit != nil {
		_ = s.o.Audit.Record(ctx, audit.Entry{Action: action, Target: "job/" + id, Outcome: "denied", Tenant: ap.Tenant, Actor: ap.ID, Detail: map[string]any{"reason": reason}})
	}
}

// auditThen records the audit row first and only then commits: when the log cannot take the row, nothing changes.
func (s *Service) auditThen(ctx context.Context, e audit.Entry, commit func() error) error {
	if s.o.Audit == nil {
		return apierr.New(503, "audit_unavailable", "the audit log is not available", "Try again later; nothing was changed.")
	}
	e.Outcome = "ok"
	if err := s.o.Audit.Record(ctx, e); err != nil {
		return apierr.New(503, "audit_unavailable", "the audit log is not available", "Try again later; nothing was changed.")
	}
	return commit()
}

func mapErr(err error) error {
	var ae *apierr.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ae):
		return err
	case errors.Is(err, ErrNotFound):
		return apierr.NotFound("no such job", "It may not exist, or you may not have access to it.")
	case errors.Is(err, ErrVersionConflict):
		return apierr.Conflict("version_conflict", "the job was changed by someone else", "Load the current version and apply your change again.")
	case errors.Is(err, authz.ErrDenied), errors.Is(err, authz.ErrExists):
		return authz.APIError(err)
	case errors.Is(err, ErrBadSchedule), errors.Is(err, ErrNoOccurrence):
		return apierr.Validation(err.Error(), "")
	}
	return apierr.Internal()
}

// JobSpec is what a person sends to create a job.
type JobSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Kind        string          `json:"kind"`
	Params      json.RawMessage `json:"params,omitempty"`
	Schedules   []Schedule      `json:"schedules"`
	Identity    IdentityRef     `json:"identity,omitempty"`
	Recipients  []string        `json:"recipients,omitempty"`
	Policy      *Policy         `json:"policy,omitempty"`
}

func validationErr(path, issue string) error {
	return apierr.Validation("the job is not valid", "Fix the field and send it again.", apierr.Detail{Path: path, Issue: issue})
}

// checkParams enforces the parameter rules of SCHEDULER 6: an object, at most 16 KiB, no secret (by field name or because the
// scheduler.run redaction sink would change it). A secret has no place in a job: it would be stored, hashed and shown (S-084).
func (s *Service) checkParams(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return json.RawMessage(`{}`), nil
	}
	if len(raw) > maxParamsBytes {
		return nil, validationErr("params", "at most 16 KiB")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v map[string]any
	if err := dec.Decode(&v); err != nil || v == nil {
		return nil, validationErr("params", "must be a JSON object")
	}
	var bad string
	var walk func(any, string, int)
	walk = func(x any, path string, depth int) {
		if depth > 16 || bad != "" {
			if bad == "" {
				bad = path
			}
			return
		}
		switch t := x.(type) {
		case map[string]any:
			for k, e := range t {
				if secretFieldRe.MatchString(k) {
					bad = path + "." + k
					return
				}
				walk(e, path+"."+k, depth+1)
			}
		case []any:
			for i, e := range t {
				walk(e, path+"["+strconv.Itoa(i)+"]", depth+1)
			}
		}
	}
	walk(v, "params", 0)
	if bad != "" {
		return nil, validationErr(bad, "parameters never hold a secret; a job that needs a credential uses a datasource or a channel")
	}
	if _, rep := s.o.Redact.Apply(context.Background(), redact.SinkSchedulerRun, v); rep.Total() > 0 {
		return nil, validationErr("params", "a value looks like a secret and cannot be stored in a job")
	}
	return canonical(raw), nil
}

func validatePolicy(p *Policy, level string, retryCeiling int, idempotent bool, maxTimeout time.Duration) (Policy, error) {
	out := DefaultPolicy()
	if p == nil {
		if level == "hardened" {
			out.Missed = "run_latest"
		}
		return out, nil
	}
	out = *p
	if out.Concurrency == "" {
		out.Concurrency = "forbid"
	}
	if out.Missed == "" {
		out.Missed = "run_latest"
	}
	if out.TimeoutMs == 0 {
		out.TimeoutMs = 300000
	}
	switch {
	case out.RetryMax < 0 || out.RetryMax > min(5, retryCeiling):
		return out, validationErr("policy.retryMax", fmt.Sprintf("0 to %d", min(5, retryCeiling)))
	case out.Concurrency == "replace" && !idempotent:
		return out, validationErr("policy.concurrency", "replace needs a kind that is safe to repeat")
	case !slices.Contains([]string{"forbid", "queue", "replace"}, out.Concurrency):
		return out, validationErr("policy.concurrency", "forbid, queue or replace")
	case !slices.Contains([]string{"skip", "run_latest", "catch_up"}, out.Missed):
		return out, validationErr("policy.missed", "skip, run_latest or catch_up")
	case out.Missed == "catch_up" && level == "hardened":
		return out, validationErr("policy.missed", "catch up is not allowed at this security level")
	case out.TimeoutMs < 1000 || out.TimeoutMs > maxTimeout.Milliseconds():
		return out, validationErr("policy.timeoutMs", fmt.Sprintf("1000 to %d", maxTimeout.Milliseconds()))
	case len(out.NotifyOnFailure) > 10:
		return out, validationErr("policy.notifyOnFailure", "at most 10 channels")
	}
	return out, nil
}

type workflowParams struct {
	WorkflowID string         `json:"workflowId"`
	Parameters map[string]any `json:"parameters"`
}

func parseWorkflowParams(raw json.RawMessage) (workflowParams, error) {
	var wp workflowParams
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&wp); err != nil || wp.WorkflowID == "" {
		return wp, validationErr("params", "workflow.run takes exactly {workflowId, parameters}")
	}
	return wp, nil
}

// workflowExecute reports whether a person holds `execute` on the workflow now (their rights as the directory says today).
func (s *Service) workflowExecute(ctx context.Context, tenantID, userID, workflowID string) (bool, string) {
	if s.o.Authz == nil || s.o.Principals == nil {
		return false, "principal_unavailable" // fail closed: nobody to ask
	}
	p, ok, err := s.o.Principals.Resolve(ctx, tenantID, userID)
	if err != nil {
		return false, "principal_unavailable"
	}
	if !ok {
		return false, "person_gone"
	}
	ap := authz.FromTenant(p)
	ap.Session = true // the person's own rights, not the ceiling of any credential they hold
	d := s.o.Authz.Can(ctx, ap, authz.Execute, authz.Ref{Tenant: tenantID, Type: authz.WorkflowType, ID: workflowID})
	if !d.Allow {
		return false, "execute_lost"
	}
	return true, ""
}

// CreateJob stores a new job. A job whose kind needs no identity is active at once (its approval ends by the level lifetime); every
// other job waits in pending_review for the approval of its binding (ApproveJob).
func (s *Service) CreateJob(ctx context.Context, spec JobSpec, dry bool) (*Job, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	ap := authz.FromTenant(p)
	if d := s.o.Authz.Can(ctx, ap, authz.Create, authz.Ref{Tenant: p.TenantID, Type: authz.JobType}); !d.Allow {
		s.auditDenied(ctx, ap, "job.create", "", d.Reason)
		return nil, denial(d)
	}
	kind, ok := BuiltinKinds[spec.Kind]
	if !ok {
		return nil, validationErr("kind", "unknown job kind")
	}
	name := strings.TrimSpace(spec.Name)
	if n := len([]rune(name)); n < 3 || n > maxNameLen || strings.ContainsAny(name, "\r\n\x00<>") || strings.Contains(strings.ToLower(name), "://") {
		return nil, validationErr("name", "3 to 120 characters of plain text")
	}
	if len([]rune(spec.Description)) > maxDescriptionLen {
		return nil, validationErr("description", "at most 1000 characters")
	}
	if len(spec.Recipients) > maxRecipients {
		return nil, validationErr("recipients", "at most 25")
	}
	params, err := s.checkParams(spec.Params)
	if err != nil {
		return nil, err
	}
	now := s.o.Now()
	lvl := s.level(ctx, p.TenantID)
	lim := s.limits(ctx, p.TenantID)
	if len(spec.Schedules) < 1 || len(spec.Schedules) > MaxSchedules {
		return nil, validationErr("schedules", "1 to 5 schedules")
	}
	scheds := make([]Schedule, len(spec.Schedules))
	for i, sc := range spec.Schedules {
		sc = sc.Normalize()
		if sc.Type == TypeInterval && sc.Anchor.IsZero() {
			sc.Anchor = now.Truncate(time.Second)
		}
		if _, err := Validate(sc, now, lim.MinIntervalSec); err != nil {
			return nil, validationErr("schedules["+strconv.Itoa(i)+"]", strings.TrimPrefix(err.Error(), "scheduler: "))
		}
		scheds[i] = sc
	}
	switch kind.Identity {
	case "none", "workflow":
		if spec.Identity.Type != "" && spec.Identity.Type != IdentityNone {
			return nil, validationErr("identity", "this kind has no identity of its own")
		}
		spec.Identity = IdentityRef{Type: IdentityNone}
	case "required":
		if spec.Identity.Type != IdentityService || !authz.ValidID(spec.Identity.ID) {
			return nil, validationErr("identity", "this kind runs as a service identity: {type: service, id}")
		}
	}
	pol, err := validatePolicy(spec.Policy, lvl, s.limits(ctx, p.TenantID).RetryMaxCeiling, kind.Idempotent, timeoutCeiling(spec.Kind))
	if err != nil {
		return nil, err
	}
	j := &Job{ID: newID(jobIDPrefix), Tenant: p.TenantID, Name: name, Description: spec.Description, Kind: spec.Kind, Params: params, Schedules: scheds,
		Identity: spec.Identity, Recipients: spec.Recipients, Policy: pol, State: StatePendingReview, StateReason: "binding_not_approved",
		Owner: p.UserID, CreatedBy: p.UserID, CreatedAt: now, UpdatedAt: now, Version: 1}
	if spec.Kind == KindWorkflowRun {
		wp, err := parseWorkflowParams(params)
		if err != nil {
			return nil, err
		}
		wh, runtime, err := s.workflowTarget(ctx, p.TenantID, wp)
		if err != nil {
			return nil, err
		}
		if j.Policy.TimeoutMs, err = alignTimeout(spec.Policy, j.Policy.TimeoutMs, runtime); err != nil {
			return nil, err
		}
		// the author must be able to run the workflow now: scheduling it is unattended use of that right (S-094). `write` on the job never implies it.
		if ok, why := s.workflowExecute(ctx, p.TenantID, p.UserID, wp.WorkflowID); !ok {
			s.auditDenied(ctx, ap, "job.create", "", why)
			return nil, apierr.NotFound("no such workflow", "It may not exist, or you may not have access to it.")
		}
		j.WorkflowHash = wh
	}
	if spec.Kind == KindReportRun {
		h, rp, err := s.reportHash(ctx, p.TenantID, params)
		if err != nil {
			return nil, err
		}
		// the author must be able to read the report now: scheduling it is unattended use of that right (the content never exceeds the author's)
		if ok, why := s.reportReaders(ctx, p.TenantID, rp.ReportID, p.UserID); !ok {
			s.auditDenied(ctx, ap, "job.create", "", why)
			return nil, apierr.NotFound("no such report", "It may not exist, or you may not have access to it.")
		}
		j.WorkflowHash = h
	}
	j.Hash = HashJob(j, j.WorkflowHash)
	if kind.Identity == "none" {
		j.State, j.StateReason = StateActive, ""
		j.ExpiresAt = now.Add(LevelLifetime[lvl])
	}
	if n, err := s.db.countJobs(ctx, p.TenantID); err != nil {
		return nil, apierr.Internal()
	} else if n >= lim.MaxJobs {
		return nil, apierr.New(422, "limit_exceeded", "this workspace has reached its limit of scheduled jobs", "Ask an administrator; a job that is no longer needed is ended by whatever made it (an alert group ends the old job when it is approved again).")
	}
	if dry {
		return j, nil
	}
	err = s.auditThen(ctx, audit.Entry{Action: "job.create", Target: "job/" + j.ID, Detail: map[string]any{"kind": j.Kind, "hash": j.Hash, "schedules": len(j.Schedules), "state": j.State, "paramFields": paramFields(params)}}, func() error {
		if err := s.o.Authz.Create(ctx, ap, s.ref(p.TenantID, j.ID), authz.CreateOpts{}); err != nil {
			return err
		}
		if err := s.db.insertJob(ctx, j); err != nil {
			_ = s.o.Authz.Remove(ctx, s.ref(p.TenantID, j.ID))
			return err
		}
		return nil
	})
	if err != nil {
		return nil, mapErr(err)
	}
	s.markDirty(j.Tenant)
	return j, nil
}

// paramFields lists the top level field names (the audit row never holds parameters verbatim).
func paramFields(raw json.RawMessage) []string {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(raw, &m)
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// liveWorkflow is what a workflow.run job would be approved with now: the stored hash of the workflow and the time limit (raised when the
// workflow may run longer than when the job was made). ApproveJob and the job view both use it, so the hash a person is shown is the one approval checks (R85-02).
func (s *Service) liveWorkflow(ctx context.Context, tenantID string, j *Job, wp workflowParams) (wh string, timeoutMs int64, err error) {
	var runtime time.Duration
	if wh, runtime, err = s.workflowTarget(ctx, tenantID, wp); err != nil {
		return "", 0, err
	}
	timeoutMs = j.Policy.TimeoutMs
	if runtime > 0 && time.Duration(timeoutMs)*time.Millisecond < runtime {
		timeoutMs = (runtime + workflowTimeoutGrace).Milliseconds()
	}
	return wh, timeoutMs, nil
}

// workflowTarget returns the stored definition hash of the workflow and the longest it may run (0 when the store does not say).
func (s *Service) workflowTarget(ctx context.Context, tenantID string, wp workflowParams) (string, time.Duration, error) {
	if s.o.Workflows == nil {
		return "", 0, apierr.New(503, "unavailable", "workflows are not available on this server", "Ask an operator.")
	}
	h, err := s.o.Workflows.ScheduleTarget(ctx, tenantID, wp.WorkflowID, wp.Parameters)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return "", 0, apierr.NotFound("no such workflow", "It may not exist, or you may not have access to it.")
		}
		var ae *apierr.Error
		if errors.As(err, &ae) {
			return "", 0, err
		}
		return "", 0, apierr.Internal()
	}
	var runtime time.Duration
	if rl, ok := s.o.Workflows.(WorkflowRuntime); ok {
		if runtime, err = rl.ScheduleRuntime(ctx, tenantID, wp.WorkflowID); err != nil {
			return "", 0, apierr.Internal()
		}
	}
	return h, runtime, nil
}

// alignTimeout derives the time limit of a workflow.run job from the run limit of its workflow (R84-01): none given means the run limit plus
// a grace; a limit shorter than the run limit is refused, naming both, because the job would cut a run part way and never repeat it.
func alignTimeout(given *Policy, current int64, runtime time.Duration) (int64, error) {
	if runtime <= 0 {
		return current, nil
	}
	need := (runtime + workflowTimeoutGrace).Milliseconds()
	if given == nil || given.TimeoutMs == 0 {
		return need, nil
	}
	if time.Duration(current)*time.Millisecond < runtime {
		return 0, validationErr("policy.timeoutMs", fmt.Sprintf("%d ms is shorter than the %d ms this workflow may run (run.maxRuntimeMs); use at least %d ms or leave it out", current, runtime.Milliseconds(), runtime.Milliseconds()))
	}
	return current, nil
}

// GetJob returns a job the caller may read; a job the caller may not see answers like a missing one.
func (s *Service) GetJob(ctx context.Context, id string) (*Job, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, authz.FromTenant(p), authz.Read, id); err != nil {
		return nil, err
	}
	j, err := s.db.getJob(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	return j, nil
}

// JobStatus is the little a read of the state of a job gives: no body, no owner, no schedule, no params (R118).
type JobStatus struct {
	ID, Kind, State, Reason string
	// ByPerson says the reason is text a person typed when pausing (not a code the scheduler wrote), R120-02.
	ByPerson bool
}

// Status reads the state of one job of the caller's tenant WITHOUT the per-person read check. It is for a caller that has already authorised the person
// for the thing the job belongs to (an alert group's own evaluation job: the person may read the group, so they may know whether it is checked), and it
// exposes only the id, kind, state and state reason. A job of another tenant, or none, is a plain 404; the tenant comes from the credential in ctx.
func (s *Service) Status(ctx context.Context, id string) (*JobStatus, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.db.getJob(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	return &JobStatus{ID: j.ID, Kind: j.Kind, State: j.State, Reason: strings.TrimSpace(j.StateReason), ByPerson: j.State == StatePaused && j.StatePausedBy != ""}, nil
}

// ListJobs returns the jobs the caller may read.
func (s *Service) ListJobs(ctx context.Context) ([]*Job, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	items, err := s.o.Authz.Filter(ctx, authz.FromTenant(p), authz.Read, authz.JobType)
	if err != nil {
		return nil, apierr.Internal()
	}
	allowed := map[string]bool{}
	for _, it := range items {
		allowed[it.ID] = true
	}
	all, err := s.db.listJobs(ctx, p.TenantID)
	if err != nil {
		return nil, apierr.Internal()
	}
	out := []*Job{}
	for _, j := range all {
		if allowed[j.ID] {
			out = append(out, j)
		}
	}
	return out, nil
}

// ApproveJob approves the stored version of a job (hash must equal expectHash, the one the approver was shown). Rules: `write` on the
// job; a person's session; step-up at standard and strict, four eyes at hardened (not available yet, so refused: fail closed, ADR 0009
// choice 18); for workflow.run the author and the approver both hold `execute` on the workflow now and the workflow hash is read
// again; a kind that needs a service identity cannot be approved until service identities exist (X35.3).
func (s *Service) ApproveJob(ctx context.Context, id, expectHash string) (*Job, error) {
	return s.approveJob(ctx, id, expectHash, false)
}

// CheckApprove is the dry run of ApproveJob (P11-05): the checks that depend on the caller and the security level (session, write, step-up, four eyes,
// identity support) without the hash and without storing anything, so the page can say up front that approving is not possible here.
func (s *Service) CheckApprove(ctx context.Context, id string) error {
	_, err := s.approveJob(ctx, id, "", true)
	return err
}

func (s *Service) approveJob(ctx context.Context, id, expectHash string, dry bool) (*Job, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if p.AuthMethod != tenant.AuthSession {
		return nil, apierr.Forbidden("session_required", "a job is approved by a signed-in person", "Sign in and approve it.")
	}
	ap := authz.FromTenant(p)
	if err := s.need(ctx, ap, authz.Write, id); err != nil {
		return nil, err
	}
	j, err := s.db.getJob(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	if j.State == StateDisabled { // R99-01: ended is terminal, also for the dry run; before any step-up, binding or hash work
		return nil, apierr.Conflict("job_ended", "an ended job is not approved again", "Make a new job instead.")
	}
	lvl := s.level(ctx, p.TenantID)
	switch lvl {
	case "hardened":
		return nil, apierr.New(501, "four_eyes_unavailable", "a second approver is needed at this security level and approvals by two people are not available yet", "Ask an operator.")
	case "standard", "strict":
		if s.o.StepUp == nil || !s.o.StepUp(ctx, p) {
			return nil, apierr.Forbidden("step_up_required", "confirm your identity again to approve this job", "Confirm your password or passkey and try again.")
		}
	}
	kind := BuiltinKinds[j.Kind]
	if kind.Identity == "required" && s.o.Identities == nil {
		return nil, apierr.New(501, "identity_unavailable", "service identities are not available on this server, so this kind of job cannot be approved", "Ask an operator.")
	}
	if dry {
		return j, nil
	}
	wh := ""
	if j.Kind == KindWorkflowRun {
		wp, err := parseWorkflowParams(j.Params)
		if err != nil {
			return nil, apierr.Internal()
		}
		var timeout int64
		if wh, timeout, err = s.liveWorkflow(ctx, p.TenantID, j, wp); err != nil {
			return nil, err
		}
		j.Policy.TimeoutMs = timeout
		for _, who := range []string{j.CreatedBy, p.UserID} { // the author and the approver
			if ok, why := s.workflowExecute(ctx, p.TenantID, who, wp.WorkflowID); !ok {
				s.auditDenied(ctx, ap, "job.approve", id, why)
				return nil, apierr.Forbidden("forbidden_resource", "the author and the approver of a scheduled workflow both need the right to run it", "Ask the owner of the workflow for access.")
			}
		}
	}
	if j.Kind == KindReportRun {
		h, rp, err := s.reportHash(ctx, p.TenantID, j.Params)
		if err != nil {
			return nil, err
		}
		wh = h
		if ok, why := s.reportReaders(ctx, p.TenantID, rp.ReportID, j.CreatedBy, p.UserID); !ok {
			s.auditDenied(ctx, ap, "job.approve", id, why)
			return nil, apierr.Forbidden("forbidden_resource", "the author and the approver of a scheduled report both need to be able to read it", "Ask the owner of the report for access.")
		}
	}
	now := s.o.Now()
	nh := HashJob(j, wh)
	if expectHash == "" || expectHash != nh {
		ae := apierr.Conflict("version_conflict", "the job or its workflow changed after you looked at it", "Load it again, check what it does and approve again.")
		ae.Details = []apierr.Detail{{Path: "hash", Issue: nh}} // R85-02: what would be approved now
		return nil, ae
	}
	ceil := Ceiling{Scopes: []string{}, Datasources: []string{}}
	if kind.Identity == "required" {
		// the approval of authority is the binding of the identity (use, step-up or four eyes were applied there): it has to be active, for this
		// identity and for exactly this version of the job; the ceiling is the binding's
		bj, err := s.o.Identities.Bound(ctx, p.TenantID, id)
		if err != nil || bj.Identity != j.Identity.ID || bj.Hash != nh {
			return nil, apierr.Conflict("binding_required", "bind the service identity to this version of the job first", "Open the job, choose the identity and confirm; then approve.")
		}
		ceil = Ceiling{Scopes: append([]string{}, bj.Scopes...), Datasources: append([]string{}, bj.Datasources...)}
	}
	old := j.Version
	j.WorkflowHash, j.Hash = wh, nh
	j.Binding = &Binding{Hash: nh, Ceiling: ceil, ApprovedBy: p.UserID, ApprovedAt: now, ExpiresAt: now.Add(LevelLifetime[lvl]), LastReviewedAt: now, Level: lvl}
	j.ExpiresAt = j.Binding.ExpiresAt
	j.State, j.StateReason, j.StatePausedBy, j.ConsecutiveDenied, j.UpdatedAt = StateActive, "", "", 0, now
	err = s.auditThen(ctx, audit.Entry{Action: "job.approve", Target: "job/" + id, Detail: map[string]any{"hash": nh, "level": lvl}}, func() error { return s.db.updateJob(ctx, j, old) })
	if err != nil {
		return nil, mapErr(err)
	}
	s.markDirty(j.Tenant)
	return j, nil
}

// admit applies the authority checks every run passes before it leaves queued (SCHEDULER 9, the part that exists before X35.2c and
// X35.3): job state and expiry, the binding hash against the hash of what would run now (a workflow edit after approval changes it)
// and, for workflow.run, the live `execute` of the author and the approver. It returns the reason of a denial ("" when admitted) and
// the state the job moves to, if any. It never starts anything.
func (s *Service) admit(ctx context.Context, j *Job, now time.Time) (state, reason, moveJob string) {
	switch j.State {
	case StateActive:
	case StatePaused:
		return RunSkipped, "job_paused", ""
	case StatePendingReview:
		return RunDenied, "pending_review", ""
	case StateExpired:
		return RunDenied, "expired", ""
	default:
		return RunDenied, "job_" + j.State, ""
	}
	if !j.ExpiresAt.IsZero() && !now.Before(j.ExpiresAt) {
		return RunDenied, "expired", StateExpired
	}
	// a job approved at a weaker level than the tenant has now is pended, and its lifetime is capped by the current level (R81-04, like svcid R80-01)
	cur := s.level(ctx, j.Tenant)
	start := j.CreatedAt
	if j.Binding != nil {
		start = j.Binding.ApprovedAt
		if levelRank[j.Binding.Level] < levelRank[cur] {
			return RunDenied, "level_raised", StatePendingReview
		}
	}
	if life := LevelLifetime[cur]; life > 0 && !start.IsZero() && !now.Before(start.Add(life)) {
		return RunDenied, "expired", StateExpired
	}
	kind := BuiltinKinds[j.Kind]
	if kind.Identity != "none" && j.Binding == nil {
		return RunDenied, "binding_missing", StatePendingReview
	}
	wh := ""
	if j.Kind == KindWorkflowRun {
		wp, err := parseWorkflowParams(j.Params)
		if err != nil {
			return RunDenied, "params_invalid", StatePendingReview
		}
		if s.o.Workflows == nil {
			return RunDenied, "workflows_unavailable", ""
		}
		h, err := s.o.Workflows.ScheduleTarget(ctx, j.Tenant, wp.WorkflowID, wp.Parameters)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return RunDenied, "target_missing", StatePendingReview
			}
			return RunDenied, "params_invalid", StatePendingReview
		}
		wh = h
		who := []string{j.CreatedBy}
		if j.Binding != nil && j.Binding.ApprovedBy != j.CreatedBy {
			who = append(who, j.Binding.ApprovedBy)
		}
		for _, u := range who {
			if ok, why := s.workflowExecute(ctx, j.Tenant, u, wp.WorkflowID); !ok {
				return RunDenied, why, StatePendingReview
			}
		}
	}
	if j.Kind == KindReportRun {
		h, rp, err := s.reportHash(ctx, j.Tenant, j.Params)
		if err != nil {
			var ae *apierr.Error
			if errors.As(err, &ae) && ae.Status == 404 {
				return RunDenied, "target_missing", StatePendingReview
			}
			if ae != nil && ae.Status == 422 {
				return RunDenied, "params_invalid", StatePendingReview
			}
			return RunDenied, "reports_unavailable", ""
		}
		wh = h
		who := []string{j.CreatedBy}
		if j.Binding != nil && j.Binding.ApprovedBy != j.CreatedBy {
			who = append(who, j.Binding.ApprovedBy)
		}
		if ok, why := s.reportReaders(ctx, j.Tenant, rp.ReportID, who...); !ok {
			return RunDenied, why, StatePendingReview
		}
	}
	if j.Binding != nil && HashJob(j, wh) != j.Binding.Hash {
		return RunDenied, "binding_changed", StatePendingReview
	}
	return "", "", ""
}

// ErrExecutorUnavailable is not returned today; the stub executor accepts every run.
var _ = errors.New

// startRun inserts the run row (the unique run key decides replays) and applies admit. existing is true when the key was known.
func (s *Service) startRun(ctx context.Context, j *Job, r *Run) (out *Run, existing bool, err error) {
	if err := s.db.insertRun(ctx, r); err != nil {
		if errors.Is(err, ErrDuplicateRun) {
			old, gerr := s.db.getRunByKey(ctx, r.Tenant, r.RunKey)
			if gerr != nil {
				return nil, true, gerr
			}
			return old, true, nil
		}
		return nil, false, err
	}
	return s.admitRun(ctx, j, r)
}

// admitRun applies the authority checks to a run row that was just inserted and hands it to the executor.
func (s *Service) admitRun(ctx context.Context, j *Job, r *Run) (out *Run, existing bool, err error) {
	now := s.o.Now()
	state, reason, move := s.admit(ctx, j, now)
	if state != "" {
		r.State, r.Reason, r.FinishedAt = state, reason, now
		r.ErrorCode = reason
		if err := s.db.updateRun(ctx, r); err != nil {
			return r, false, err
		}
		if state == RunDenied {
			s.afterDenied(ctx, j, r, reason, move)
		} else {
			s.note(j.Tenant, "run.skipped", "job/"+j.ID, "skipped")
		}
		return r, false, nil
	}
	if reason := s.mintForRun(ctx, j, r.ID); reason != "" { // an identity kind runs only with a principal minted from a live binding (X35.3d)
		if err := s.denyMint(ctx, j, r, reason, now); err != nil {
			return r, false, err
		}
		return r, false, nil
	}
	if j.ConsecutiveDenied != 0 {
		s.setJob(ctx, j, func(x *Job) { x.ConsecutiveDenied = 0 })
	}
	if !r.ScheduledFor.IsZero() {
		s.setJob(ctx, j, func(x *Job) {
			if r.ScheduledFor.After(x.LastScheduledFor) {
				x.LastScheduledFor = r.ScheduledFor
			}
		})
	}
	if r.Class == ClassSched && !s.enabled(ctx, j.Tenant) { // the scheduler is off for this tenant: occurrences are skipped, a manual run still works
		r.State, r.Reason, r.FinishedAt = RunSkipped, "scheduler_off", now
		_ = s.db.updateRun(ctx, r)
		s.note(j.Tenant, "run.skipped", "job/"+j.ID, "skipped")
		return r, false, nil
	}
	if r.Class == ClassSched && j.Identity.ID != "" {
		lim := s.limits(ctx, j.Tenant)
		if n, err := s.db.countIdentityRuns(ctx, j.Tenant, j.Identity.ID, now.Add(-time.Hour)); err == nil && n > lim.IdentityRunsPerHour {
			r.State, r.Reason, r.FinishedAt = RunSkipped, "quota", now
			_ = s.db.updateRun(ctx, r)
			s.note(j.Tenant, "run.skipped", "job/"+j.ID, "skipped")
			return r, false, nil
		}
	}
	r = s.enqueue(ctx, j, r)
	return r, false, nil
}

// afterDenied writes the audit row of a denial and pauses the job: at once for a cause that is a state (binding changed, execute
// lost, expired), after two denials in a row for the rest (SCHEDULER 9).
func (s *Service) afterDenied(ctx context.Context, j *Job, r *Run, reason, move string) {
	if s.o.Audit != nil {
		_ = s.o.Audit.Record(ctx, audit.Entry{Action: "run.denied", Target: "job/" + j.ID, Outcome: "denied", Tenant: j.Tenant, Actor: "scheduler", Detail: map[string]any{"reason": reason, "run": r.ID, "source": r.TriggerSource}})
	}
	s.setJob(ctx, j, func(x *Job) {
		x.ConsecutiveDenied++
		if move == "" && x.ConsecutiveDenied >= 2 && x.State == StateActive {
			move = StatePendingReview
		}
		if move != "" && x.State == StateActive {
			x.State, x.StateReason = move, reason
		}
	})
}

// setJob applies a change to the stored job (best effort with one retry on a version conflict) and mirrors it into j.
func (s *Service) setJob(ctx context.Context, j *Job, f func(*Job)) {
	for i := 0; i < 3; i++ {
		cur, err := s.db.getJob(ctx, j.Tenant, j.ID)
		if err != nil {
			return
		}
		old := cur.Version
		before, reason, until, by := cur.State, cur.StateReason, cur.StateUntil, cur.StatePausedBy
		f(cur)
		if cur.State != before && cur.StatePausedBy == by { // the state moved on: a pause by a person does not carry over (only PauseJob sets a new one)
			cur.StatePausedBy = ""
		}
		if before == StateDisabled { // R99-01: an ended job stays ended, whatever a stale decision (a late resume, expiry or review move) asks
			cur.State, cur.StateReason, cur.StateUntil, cur.StatePausedBy = before, reason, until, by
		}
		if cur.State != before {
			s.markDirty(cur.Tenant)
		}
		cur.UpdatedAt = s.o.Now()
		if err := s.db.updateJob(ctx, cur, old); err == nil {
			*j = *cur
			return
		}
	}
}

// ---- manual runs ----

// RunNow starts a manual or API run of the stored version with the stored parameters (SCHEDULER 8; no overrides exist). It needs
// `execute` on the job and runs as the bound identity, never as the person. The run key is class `man` with the person id, so it can
// never use the key of an occurrence and two people never share one. idem is the caller's Idempotency-Key; without one a server key
// per person and job and 10 second bucket makes a double click one run. Rate limited per job and per person; manual runs of an
// identity never take more than half of its hourly budget (the rest is reserved for scheduled runs).
func (s *Service) RunNow(ctx context.Context, jobID, idem string) (run *Run, replayed bool, err error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, false, err
	}
	if len(idem) > maxIdempotencyKey {
		return nil, false, apierr.Validation("the Idempotency-Key is too long", "Use at most 128 characters.")
	}
	ap := authz.FromTenant(p)
	if err := s.need(ctx, ap, authz.Execute, jobID); err != nil {
		return nil, false, err
	}
	j, err := s.db.getJob(ctx, p.TenantID, jobID)
	if err != nil {
		return nil, false, mapErr(err)
	}
	now := s.o.Now()
	if idem == "" {
		idem = "bucket:" + strconv.FormatInt(now.Unix()/10, 10)
	}
	key := ManKey(p.TenantID, jobID, p.UserID, idem)
	if old, err := s.db.getRunByKey(ctx, p.TenantID, key); err == nil {
		return old, true, nil // the same request again: the same run, no new count
	}
	lim := s.limits(ctx, p.TenantID)
	since := now.Add(-time.Hour)
	src := SourceAPI
	if p.AuthMethod == tenant.AuthSession {
		src = SourceManual
	}
	r := &Run{ID: newID(runIDPrefix), Tenant: p.TenantID, JobID: j.ID, JobVersion: j.Version, Class: ClassMan, RunKey: key, TriggerSource: src, StartedBy: p.UserID,
		IdentityType: j.Identity.Type, IdentityID: j.Identity.ID, State: RunQueued, CreatedAt: now}
	// counting and inserting are one step: two callers cannot both see room for the last slot (R76-03)
	s.manualMu.Lock()
	if old, err := s.db.getRunByKey(ctx, p.TenantID, key); err == nil {
		s.manualMu.Unlock()
		return old, true, nil
	}
	over := func(msg string) (*Run, bool, error) {
		s.manualMu.Unlock()
		return nil, false, apierr.RateLimited(msg, "Wait and try again.", time.Hour)
	}
	if n, err := s.db.countManual(ctx, p.TenantID, jobID, "", "", since); err != nil {
		s.manualMu.Unlock()
		return nil, false, apierr.Internal()
	} else if n >= lim.ManualPerJobHour {
		return over("this job was started by hand too often")
	}
	if n, err := s.db.countManual(ctx, p.TenantID, "", p.UserID, "", since); err != nil {
		s.manualMu.Unlock()
		return nil, false, apierr.Internal()
	} else if n >= lim.ManualPerPersonHour {
		return over("you started jobs by hand too often")
	}
	if j.Identity.ID != "" {
		if n, err := s.db.countManual(ctx, p.TenantID, "", "", j.Identity.ID, since); err != nil {
			s.manualMu.Unlock()
			return nil, false, apierr.Internal()
		} else if n >= lim.IdentityRunsPerHour/2 {
			return over("the identity of this job has used its share of manual runs this hour")
		}
	}
	ierr := s.db.insertRun(ctx, r)
	s.manualMu.Unlock()
	if ierr != nil {
		if errors.Is(ierr, ErrDuplicateRun) {
			if old, err := s.db.getRunByKey(ctx, p.TenantID, key); err == nil {
				return old, true, nil
			}
		}
		return nil, false, apierr.Internal()
	}
	got, _, err := s.admitRun(ctx, j, r)
	if err != nil {
		return nil, false, apierr.Internal()
	}
	return got, false, nil
}

// GetRun returns a run when the caller may read its job.
func (s *Service) GetRun(ctx context.Context, id string) (*Run, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	r, err := s.db.getRun(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	if err := s.need(ctx, authz.FromTenant(p), authz.Read, r.JobID); err != nil {
		return nil, err
	}
	s.limitRunView(ctx, authz.FromTenant(p), r, r.JobID)
	return r, nil
}

// denyMint ends a run whose run principal could not be minted (the binding or the identity no longer allows it) and pends the job for
// review, except for a cause that is the identity module being unavailable (a state of the server, not of the job).
func (s *Service) denyMint(ctx context.Context, j *Job, r *Run, reason string, now time.Time) error {
	move := StatePendingReview
	if reason == "unavailable" || reason == "bad_request" {
		move = ""
	}
	r.State, r.Reason, r.ErrorCode, r.FinishedAt, r.NextAttemptAt = RunDenied, reason, reason, now, time.Time{}
	if err := s.db.updateRun(ctx, r); err != nil {
		return err
	}
	s.afterDenied(ctx, j, r, reason, move)
	return nil
}

var levelRank = map[string]int{"open": 0, "standard": 1, "strict": 2, "hardened": 3}
