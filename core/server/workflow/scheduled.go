package workflow

import (
	"context"
	"errors"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
)

// The scheduler hook (X41.5, SCHEDULER 12, WORKFLOWS 4.2a). A scheduled start is the one entry that has no person: the authority is the
// stored record of the workflow itself (a service identity binding or a creator delegation), checked for the exact stored version, and
// the job that asked is the trigger. The scheduler has already decided that its job may run now (job state, approval level, author and
// approver `execute`, binding hash); this method decides that the workflow may.

// ScheduledStart is one request of the scheduler.
type ScheduledStart struct {
	Tenant   string
	Workflow string
	// Hash is the definition hash the job approval covers; a stored version with another hash is refused (the scheduler never runs a newer
	// definition under an older approval).
	Hash   string
	Params map[string]any
	Job    string // scheduler job id
	JobRun string // scheduler run id
	Key    string // idempotency key: scheduler run key and attempt; the same key returns the same workflow run
}

// ScheduledError is a refusal of a scheduled start. Retry says the cause is temporary (the server is busy or the module unavailable): the
// scheduler may try again. Everything else is final for the run.
type ScheduledError struct {
	Code    string
	Message string
	Retry   bool
}

func (e *ScheduledError) Error() string { return e.Code + ": " + e.Message }

func schedRefuse(code, msg string, retry bool) error {
	return &ScheduledError{Code: code, Message: msg, Retry: retry}
}

// StartScheduled starts the workflow run for a scheduler job. The returned run may be new or the one an earlier call with the same key made.
func (s *Service) StartScheduled(ctx context.Context, req ScheduledStart) (*Run, error) {
	l := s.o.Limits(ctx)
	if !l.Enabled {
		return nil, schedRefuse("workflows_off", "workflows are switched off on this server", true)
	}
	if old, err := s.db.getRunBySchedKey(ctx, req.Tenant, req.Key); err == nil {
		return old, nil
	}
	w, err := s.db.getDef(ctx, req.Tenant, req.Workflow, 0)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, schedRefuse("workflow_missing", "the workflow no longer exists", false)
		}
		return nil, schedRefuse("unavailable", "the workflow store is not available", true)
	}
	if w.Hash != req.Hash {
		return nil, schedRefuse("workflow_changed", "the workflow was edited after the job was approved", false)
	}
	def, err := ParseDefinition(w.Definition)
	if err != nil {
		return nil, schedRefuse("workflow_invalid", "the stored workflow cannot be read", false)
	}
	if def.Run.As.Kind == "user" {
		return nil, schedRefuse("run_as_user", "a workflow that runs as the person who starts it cannot be scheduled", false)
	}
	if !triggerAllowed(def, "schedule") || len(def.Triggers) == 0 {
		return nil, schedRefuse("trigger_not_enabled", "this workflow does not list a schedule trigger", false) // a trigger enables a path, it never grants one
	}
	params, perr := ResolveParams(def, req.Params)
	if perr != nil {
		return nil, schedRefuse("params_invalid", "the stored parameters no longer fit the workflow", false)
	}
	starter := tenant.Principal{TenantID: req.Tenant, UserID: "job:" + req.Job, AuthMethod: tenant.AuthService}
	sctx := tenant.WithPrincipal(ctx, starter)
	sp := startParams{tenant: req.Tenant, wf: w, def: def, params: params, starter: starter, authzP: authz.FromTenant(starter), kind: def.Run.As.Kind, trigger: "schedule", ctx: sctx}
	var delegation *Delegation
	switch def.Run.As.Kind {
	case "creator":
		delegation, err = s.checkDelegation(sctx, req.Tenant, def.ID, def.Run.As.Delegation, w.Version)
		if err != nil {
			return nil, schedRefuse("delegation_invalid", "the stored authority of this workflow is missing, revoked, expired or out of date", false)
		}
		sp.delegation = delegation.ID
	case "service":
		if s.o.Identities == nil {
			return nil, schedRefuse("identity_unavailable", "service identities are not available", true)
		}
	}
	if n, err := s.db.countScheduledRunsSince(sctx, req.Tenant, s.o.Now().Add(-24*time.Hour)); err != nil {
		return nil, schedRefuse("unavailable", "the run count is not available", true)
	} else if l.RunsPerDay > 0 && n >= l.RunsPerDay {
		return nil, schedRefuse("quota", "this workspace reached its limit of workflow runs for today", false)
	}
	rc, err := s.startRun(sp, l)
	if err != nil {
		return nil, schedRefuse("unavailable", "the run could not be prepared", true)
	}
	switch def.Run.As.Kind {
	case "creator":
		rc.runPrinc, err = s.creatorPrincipal(sctx, req.Tenant, delegation, def)
	case "service":
		rc.runPrinc, err = s.identityPrincipal(sctx, req.Tenant, def, w.Version, rc.run.ID)
	}
	if err != nil {
		return nil, schedRefuse("identity_denied", "the identity of this workflow cannot be used right now", false)
	}
	rc.run.Schedule = &RunSchedule{Job: req.Job, Run: req.JobRun}
	// the row and its key are one INSERT: a second call with the same key is refused by the unique index before any audit row or quota use exists
	ph := Hash(rc.run.Params)
	if err := s.db.insertScheduledRun(sctx, req.Tenant, rc.run, ph, rc.delegation, req.Job, req.JobRun, req.Key); err != nil {
		if errors.Is(err, errDuplicateKey) {
			if old, gerr := s.db.getRunBySchedKey(ctx, req.Tenant, req.Key); gerr == nil {
				return old, nil
			}
		}
		return nil, schedRefuse("unavailable", "the run could not be recorded", true)
	}
	// audited once the run exists; a run that cannot be audited never starts
	if err := s.auditThen(sctx, audit.Entry{Action: "workflow.run.start", Target: "workflow-run/" + rc.run.ID, Tenant: req.Tenant, Actor: starter.UserID,
		Detail: map[string]any{"workflow": def.ID, "version": w.Version, "hash": w.Hash, "trigger": "schedule", "identity": def.Run.As.Kind, "paramsHash": ph, "correlation": rc.run.Correlation, "job": req.Job, "jobRun": req.JobRun}}, func() error { return nil }); err != nil {
		_, _ = s.db.markState(sctx, req.Tenant, rc.run.ID, []string{StateQueued}, StateFailed, &RunError{Class: ClassUnavailable, Code: "audit_unavailable", Message: "The run was not started because the audit log is not available."}, s.o.Now())
		var ae *apierr.Error
		if errors.As(err, &ae) && ae.Status == 503 {
			return nil, schedRefuse("audit_unavailable", "the audit log is not available", true)
		}
		return nil, schedRefuse("unavailable", "the run could not be recorded", true)
	}
	if err := s.admit(rc); err != nil {
		_, _ = s.db.markState(sctx, req.Tenant, rc.run.ID, []string{StateQueued}, StateFailed, &RunError{Class: ClassUnavailable, Code: "refused", Message: "The run was refused because too many runs are waiting."}, s.o.Now())
		return nil, schedRefuse("busy", "too many runs are waiting", true)
	}
	return rc.run, nil
}

// ScheduledRun is what the scheduler learns about a run it started.
type ScheduledRun struct {
	ID         string
	Workflow   string
	Version    int
	State      string
	Terminal   bool
	ErrorClass string
	ErrorCode  string
	// ReadOnly is true when the definition has no step with an effect: such a run may be started again after a transient failure.
	ReadOnly bool
}

// ScheduledInfo describes a run the scheduler started, without waiting (whether the workflow only reads, for the retry rule).
func (s *Service) ScheduledInfo(ctx context.Context, tenantID, runID string) (*ScheduledRun, error) {
	r, err := s.db.getRun(ctx, tenantID, runID)
	if err != nil {
		return nil, err
	}
	return s.scheduledView(ctx, tenantID, r), nil
}

// WaitScheduled waits for a run started by StartScheduled until it ends or ctx ends. It reads the run of the tenant only.
func (s *Service) WaitScheduled(ctx context.Context, tenantID, runID string) (*ScheduledRun, error) {
	for {
		r, err := s.db.getRun(ctx, tenantID, runID)
		if err != nil {
			return nil, err
		}
		if Terminal(r.State) {
			return s.scheduledView(ctx, tenantID, r), nil
		}
		wait := 500 * time.Millisecond
		var fin <-chan struct{}
		if rc := s.active(tenantID, runID); rc != nil {
			fin, wait = rc.finished, 2*time.Second
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-fin:
		case <-t.C:
		}
		t.Stop()
	}
}

func (s *Service) scheduledView(ctx context.Context, tenantID string, r *Run) *ScheduledRun {
	v := &ScheduledRun{ID: r.ID, Workflow: r.Workflow.ID, Version: r.Workflow.Version, State: r.State, Terminal: Terminal(r.State)}
	if r.Error != nil {
		v.ErrorClass, v.ErrorCode = r.Error.Class, r.Error.Code
	}
	if w, err := s.db.getDef(ctx, tenantID, r.Workflow.ID, r.Workflow.Version); err == nil {
		if def, err := ParseDefinition(w.Definition); err == nil {
			v.ReadOnly = !def.HasWriteEffects()
		}
	}
	return v
}

// CancelScheduled stops a run the scheduler started (its attempt was cancelled or timed out).
func (s *Service) CancelScheduled(tenantID, runID string) {
	s.cancelWhere(func(rc *runCtl) bool { return rc.tenant == tenantID && rc.run.ID == runID }, "The scheduled job stopped waiting for this run.")
}

// ScheduledRunsOfJob lists the runs a job started, newest first (the history link from the job).
func (s *Service) ScheduledRunsOfJob(ctx context.Context, tenantID, job string, limit int) ([]*Run, error) {
	return s.db.runsOfSchedulerJob(ctx, tenantID, job, limit)
}
