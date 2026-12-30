package scheduler

import (
	"context"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/notify"
)

// startEngine rebuilds the queue from the stored rows and starts the dispatcher and the sweeper (X35.2c). Rows left `running` by a
// process that stopped are executor_lost: they run again only when the kind is idempotent and attempts remain.
func (s *Service) startEngine() {
	ctx := context.Background()
	s.recoverRuns(ctx)
	if s.o.ManualDispatch {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		t := time.NewTicker(time.Second)
		defer t.Stop()
		last := s.o.Now()
		for {
			select {
			case <-s.done:
				return
			case <-s.eng.wake:
				s.Dispatch()
			case <-t.C:
				s.Dispatch()
				s.syncDirty(ctx)
				if now := s.o.Now(); now.Sub(last) >= s.limits(ctx, "").SweepEvery {
					last = now
					s.Sweep(ctx)
				}
			}
		}
	}()
}

func (s *Service) recoverRuns(ctx context.Context) {
	rs, err := s.db.runsInStates(ctx, RunQueued, RunRunning)
	if err != nil {
		s.log.Error("scheduler: runs not recovered", "err", err)
		return
	}
	for _, r := range rs {
		j, err := s.db.getJob(ctx, r.Tenant, r.JobID)
		if err != nil {
			r.State, r.Reason, r.FinishedAt = RunCancelled, "job_deleted", s.o.Now()
			_ = s.db.updateRun(ctx, r)
			continue
		}
		if r.State == RunRunning {
			if BuiltinKinds[j.Kind].Idempotent && r.Attempt <= j.Policy.RetryMax {
				r.State, r.ErrorCode, r.NextAttemptAt = RunQueued, "executor_lost", s.o.Now()
				_ = s.db.updateRun(ctx, r)
			} else {
				r.State, r.ErrorCode, r.ErrorMessage, r.FinishedAt = RunFailed, "executor_lost", "the server stopped while the run was executing", s.o.Now()
				_ = s.db.updateRun(ctx, r)
				continue
			}
		}
		s.eng.mu.Lock()
		due := r.NextAttemptAt
		if due.IsZero() {
			due = s.o.Now()
		}
		s.eng.pend[r.Tenant] = append(s.eng.pend[r.Tenant], &pend{tenant: r.Tenant, runID: r.ID, jobID: r.JobID, due: due})
		s.eng.mu.Unlock()
	}
}

// Sweep is the periodic pass of the core: lifetimes, authority rechecks, the missed run pass, history retention, hourly summaries.
// It is safe to call at any time (tests call it with their clock).
func (s *Service) Sweep(ctx context.Context) {
	now := s.o.Now()
	jobs, err := s.db.allJobs(ctx)
	if err != nil {
		s.log.Error("scheduler: sweep", "err", err)
		return
	}
	for _, j := range jobs {
		s.sweepJob(ctx, j, now)
	}
	s.lagPass(ctx, jobs, now)
	tenants, _ := s.db.tenants(ctx)
	for _, t := range tenants {
		lim := s.limits(ctx, t)
		keep := max(lim.CatchUpWindow, time.Hour) // the run key of an occurrence a provider may still deliver must stay (R81-02)
		_, _ = s.db.pruneRuns(ctx, t, now.Add(-time.Duration(lim.HistoryDays)*24*time.Hour), now.Add(-keep), lim.HistoryMaxPerJob)
	}
	s.flushSummaries(false)
	s.syncDirty(ctx)
	s.Dispatch()
}

func (s *Service) sweepJob(ctx context.Context, j *Job, now time.Time) {
	switch j.State {
	case StatePaused:
		if j.StateReason == "kind_missing" {
			if s.o.Handlers[j.Kind] != nil {
				s.resume(ctx, j, "scheduler")
			}
			return
		}
		if !j.StateUntil.IsZero() && !now.Before(j.StateUntil) {
			s.resume(ctx, j, "scheduler")
		}
		return
	case StateActive:
	default:
		// a job that is in review, expired or ended must not have a run still executing (X35.2f)
		if s.hasRunning(j) {
			why := j.StateReason
			if why == "" {
				why = j.State
			}
			s.stopRunning(ctx, j, why)
		}
		return
	}
	if !j.ExpiresAt.IsZero() && !now.Before(j.ExpiresAt) {
		s.stopRunning(ctx, j, "expired")
		_ = s.recordAudit(ctx, audit.Entry{Action: "job.expire", Target: "job/" + j.ID, Tenant: j.Tenant, Actor: "scheduler", Outcome: "ok", Detail: map[string]any{"reason": "lifetime"}}) // restricting: applied even when the row fails
		s.setJob(ctx, j, func(x *Job) { x.State, x.StateReason = StateExpired, "lifetime" })
		return
	}
	if state, reason, move := s.admit(ctx, j, now); state == RunDenied {
		if move == "" {
			move = StatePendingReview
		}
		_ = s.recordAudit(ctx, audit.Entry{Action: "job.review", Target: "job/" + j.ID, Tenant: j.Tenant, Actor: "scheduler", Outcome: "denied", Detail: map[string]any{"reason": reason}})
		s.setJob(ctx, j, func(x *Job) { x.State, x.StateReason = move, reason })
		s.stopRunning(ctx, j, reason)
		return
	}
	// the live identity check (revoked or disabled identity, demoted binder, changed binding) for a job whose run is executing: the next
	// trigger would be denied, so the run that is going must not carry on under an authority that is gone (X35.2f)
	if s.hasRunning(j) {
		if why := s.mintForRun(ctx, j, "sweep"); why != "" && why != "unavailable" && why != "bad_request" {
			_ = s.recordAudit(ctx, audit.Entry{Action: "job.review", Target: "job/" + j.ID, Tenant: j.Tenant, Actor: "scheduler", Outcome: "denied", Detail: map[string]any{"reason": why}})
			s.setJob(ctx, j, func(x *Job) { x.State, x.StateReason = StatePendingReview, why })
			s.stopRunning(ctx, j, why)
			return
		}
	}
	s.missedPass(ctx, j, now)
}

// resume sets a paused job active again after the authority check (a paused job that lost its rights goes to review instead).
func (s *Service) resume(ctx context.Context, j *Job, who string) bool {
	now := s.o.Now()
	if state, reason, move := s.admit(ctx, &Job{ID: j.ID, Tenant: j.Tenant, Kind: j.Kind, Identity: j.Identity, Binding: j.Binding, Hash: j.Hash, WorkflowHash: j.WorkflowHash, Policy: j.Policy, Params: j.Params, Owner: j.Owner, CreatedBy: j.CreatedBy, State: StateActive, ExpiresAt: j.ExpiresAt, Version: j.Version}, now); state == RunDenied {
		if move == "" {
			move = StatePendingReview
		}
		s.setJob(ctx, j, func(x *Job) { x.State, x.StateReason, x.StateUntil = move, reason, time.Time{} })
		return false
	}
	// restoring authority is audited first and fails closed at strict and hardened: no row, no resume (R81-06)
	if err := s.recordAudit(ctx, audit.Entry{Action: "job.resume", Target: "job/" + j.ID, Tenant: j.Tenant, Actor: who, Outcome: "ok"}); err != nil && s.auditStrict(ctx, s.level(ctx, j.Tenant)) {
		return false
	}
	s.setJob(ctx, j, func(x *Job) {
		x.State, x.StateReason, x.StateUntil = StateActive, "", time.Time{}
		x.CheckedUntil = now // the pause is not a gap: nothing is caught up for it
	})
	return true
}

// missedPass finds the occurrences nobody delivered and applies the missed run policy of the job (SCHEDULER 6).
func (s *Service) missedPass(ctx context.Context, j *Job, now time.Time) {
	lim := s.limits(ctx, j.Tenant)
	dueEnd := now.Add(-lim.MissedGrace)
	base := j.CreatedAt
	for _, t := range []time.Time{j.LastScheduledFor, j.CheckedUntil} {
		if t.After(base) {
			base = t
		}
	}
	if !dueEnd.After(base) {
		return
	}
	var cs []*Compiled
	for _, sc := range j.Schedules {
		c, err := Compile(sc)
		if err != nil {
			return
		}
		cs = append(cs, c)
	}
	k := 0
	switch j.Policy.Missed {
	case "run_latest":
		k = 1
	case "catch_up":
		k = min(lim.CatchUpMax, 10)
	}
	m := MissedOccurrences(cs, base, dueEnd, k+maxMissedRows)
	if m.Count == 0 {
		s.setJob(ctx, j, func(x *Job) { x.CheckedUntil = dueEnd })
		return
	}
	s.met.add(j.Tenant, func(x *Metrics) { x.OccurrencesMissed += m.Count })
	newest := m.Newest
	run := []time.Time{}
	missed := []time.Time{}
	for i := len(newest) - 1; i >= 0; i-- { // newest first
		at := newest[i]
		if len(run) < k && (j.Policy.Missed == "run_latest" || !at.Before(now.Add(-lim.CatchUpWindow))) {
			run = append(run, at)
		} else if len(missed) < maxMissedRows {
			missed = append(missed, at)
		}
	}
	for i := len(run) - 1; i >= 0; i-- { // oldest first
		s.startScheduled(ctx, j, run[i], now)
	}
	for _, at := range missed {
		r := &Run{ID: newID(runIDPrefix), Tenant: j.Tenant, JobID: j.ID, JobVersion: j.Version, Class: ClassSched, RunKey: SchedKey(j.Tenant, j.ID, at), ScheduledFor: at,
			TriggerSource: SourceCatchUp, StartedBy: "scheduler:core", IdentityType: j.Identity.Type, IdentityID: j.Identity.ID, State: RunMissed, Reason: "missed", CreatedAt: now, FinishedAt: now}
		_ = s.db.insertRun(ctx, r)
	}
	_ = s.recordAudit(ctx, audit.Entry{Action: "run.missed", Target: "job/" + j.ID, Tenant: j.Tenant, Actor: "scheduler", Outcome: "ok",
		Detail: map[string]any{"missed": m.Count, "ran": len(run), "policy": j.Policy.Missed}})
	s.setJob(ctx, j, func(x *Job) { x.CheckedUntil = dueEnd })
}

func (s *Service) startScheduled(ctx context.Context, j *Job, at, now time.Time) {
	r := &Run{ID: newID(runIDPrefix), Tenant: j.Tenant, JobID: j.ID, JobVersion: j.Version, Class: ClassSched, RunKey: SchedKey(j.Tenant, j.ID, at), ScheduledFor: at,
		TriggerSource: SourceCatchUp, StartedBy: "scheduler:core", IdentityType: j.Identity.Type, IdentityID: j.Identity.ID, State: RunQueued, CreatedAt: now}
	_, _, _ = s.startRun(ctx, j, r) // a duplicate key is the provider having delivered it: nothing to do
}

// ---- service methods ----

// PauseJob pauses a job until a time (needs write). The pause is bounded by the level and ends by itself; waiting runs are cancelled.
func (s *Service) PauseJob(ctx context.Context, id string, until time.Time, reason string) (*Job, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, authz.FromTenant(p), authz.Write, id); err != nil {
		return nil, err
	}
	if n := len([]rune(reason)); n < 1 || n > 200 {
		return nil, validationErr("reason", "1 to 200 characters")
	}
	if err := notify.PlainText(reason, 1, 200); err != nil { // the same input rule as the reason of a group pause (R122-05): no control, zero width or direction characters, no markup, no link
		return nil, validationErr("reason", err.Error())
	}
	now := s.o.Now()
	lim := s.limits(ctx, p.TenantID)
	if until.IsZero() || !until.After(now) || until.After(now.Add(lim.PauseMax)) {
		return nil, validationErr("until", "a time in the future, within the pause limit of this security level")
	}
	j, err := s.db.getJob(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	if j.State != StateActive {
		return nil, apierr.Conflict("job_not_active", "only an active job can be paused", "Check the state of the job.")
	}
	s.setJob(ctx, j, func(x *Job) {
		if x.State == StateActive {
			x.State, x.StateReason, x.StateUntil, x.StatePausedBy = StatePaused, reason, until, p.UserID
		}
	})
	s.cancelWaiting(ctx, j, "job_paused")
	_ = s.recordAudit(ctx, audit.Entry{Action: "job.pause", Target: "job/" + j.ID, Tenant: j.Tenant, Actor: p.UserID, Detail: map[string]any{"until": until.UTC().Format(time.RFC3339)}})
	return j, nil
}

// ResumeJob ends a pause early (needs write); the authority is checked again.
func (s *Service) ResumeJob(ctx context.Context, id string) (*Job, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, authz.FromTenant(p), authz.Write, id); err != nil {
		return nil, err
	}
	j, err := s.db.getJob(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	if j.State != StatePaused {
		return nil, apierr.Conflict("job_not_paused", "the job is not paused", "Check the state of the job.")
	}
	if !s.resume(ctx, j, p.UserID) {
		if cur, err := s.db.getJob(ctx, p.TenantID, id); err == nil && cur.State == StatePaused {
			return nil, apierr.New(503, "audit_unavailable", "the audit log is not available", "Try again later; nothing was changed.")
		}
	}
	if cur, err := s.db.getJob(ctx, p.TenantID, id); err == nil {
		j = cur
	}
	return j, nil
}

// EndJob ends a job for good (needs write): the state becomes `disabled`, which nothing leaves, so the job never runs again, a waiting or running
// run is stopped and the row no longer counts against the job limit (R97-01). It only removes authority: it needs the same right as a pause and no
// step-up. Ending an ended job is harmless. The binding of the job is the caller's to revoke (the identity service owns it).
func (s *Service) EndJob(ctx context.Context, id, reason string) (*Job, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, authz.FromTenant(p), authz.Write, id); err != nil {
		return nil, err
	}
	if n := len([]rune(reason)); n < 1 || n > 200 {
		return nil, validationErr("reason", "1 to 200 characters")
	}
	j, err := s.db.getJob(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err)
	}
	if j.State == StateDisabled {
		return j, nil
	}
	_ = s.recordAudit(ctx, audit.Entry{Action: "job.end", Target: "job/" + j.ID, Tenant: j.Tenant, Actor: p.UserID, Outcome: "ok", Detail: map[string]any{"reason": reason, "from": j.State}}) // restricting: applied even when the row fails
	s.setJob(ctx, j, func(x *Job) { x.State, x.StateReason, x.StateUntil = StateDisabled, reason, time.Time{} })
	s.cancelWaiting(ctx, j, "job_ended")
	s.stopRunning(ctx, j, "job_ended")
	if cur, err := s.db.getJob(ctx, p.TenantID, id); err == nil {
		j = cur
	}
	return j, nil
}

func (s *Service) cancelWaiting(ctx context.Context, j *Job, reason string) {
	rs, _ := s.db.queuedRunsForJob(ctx, j.Tenant, j.ID)
	for _, r := range rs {
		s.cancelRun(ctx, r, reason)
	}
}

// CancelRun cancels a waiting or running run (needs execute on its job).
func (s *Service) CancelRun(ctx context.Context, runID string) (*Run, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	r, err := s.db.getRun(ctx, p.TenantID, runID)
	if err != nil {
		return nil, mapErr(err)
	}
	if err := s.need(ctx, authz.FromTenant(p), authz.Execute, r.JobID); err != nil {
		return nil, err
	}
	if r.State != RunQueued && r.State != RunRunning {
		return r, nil
	}
	s.cancelRun(ctx, r, "cancelled")
	if got, err := s.db.getRun(ctx, p.TenantID, runID); err == nil {
		r = got
	}
	return r, nil // the caller holds execute, so the full view is theirs
}

// ListRuns pages the run history of a job, newest first (needs read on the job).
func (s *Service) ListRuns(ctx context.Context, jobID, cursor string, limit int) ([]*Run, string, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, "", err
	}
	if err := s.need(ctx, authz.FromTenant(p), authz.Read, jobID); err != nil {
		return nil, "", err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rs, next, err := s.db.runsPage(ctx, p.TenantID, jobID, cursor, limit)
	if err != nil {
		return nil, "", apierr.Internal()
	}
	for _, r := range rs {
		s.limitRunView(ctx, authz.FromTenant(p), r, jobID)
	}
	return rs, next, nil
}

// limitRunView removes what a reader of the job may not see: the result summary and the error text of a run of an identity kind are data
// read with the identity's datasources, shown only to callers who may run the job (`execute`), others get state, counts and the error code
// (R81-05).
func (s *Service) limitRunView(ctx context.Context, ap authz.Principal, r *Run, jobID string) {
	if r.ResultSummary == "" && r.ErrorMessage == "" {
		return
	}
	j, err := s.db.getJob(ctx, r.Tenant, jobID)
	if err != nil || BuiltinKinds[j.Kind].Identity != "required" {
		return
	}
	if s.o.Authz != nil && s.o.Authz.Can(ctx, ap, authz.Execute, s.ref(r.Tenant, jobID)).Allow {
		return
	}
	r.ResultSummary, r.ErrorMessage = "", ""
}
