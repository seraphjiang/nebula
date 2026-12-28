package workflow

import (
	"context"
	"encoding/json"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
)

// StartRequest is the one request every entry (the UI, the API, an agent, later the scheduler) passes through Service.Start: there is
// no second path that skips validation (WORKFLOWS 5).
type StartRequest struct {
	Workflow string
	Params   map[string]any
	Version  int           // 0: the latest
	Wait     time.Duration // sync: at most 60 s; the start returns early when the run finishes
}

// Start validates the caller's right to run the workflow, its parameters and quotas, writes the audit row, creates the run and hands
// it to the scheduler. done is true when the run finished within Wait.
func (s *Service) Start(ctx context.Context, req StartRequest) (run *Run, done bool, err error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, false, err
	}
	l := s.o.Limits(ctx)
	if !l.Enabled {
		return nil, false, apierr.New(503, "unavailable", "workflows are switched off on this server", "Ask an operator.")
	}
	ap := authz.FromTenant(p)
	if err := s.need(ctx, ap, authz.Execute, req.Workflow); err != nil { // never implied by write (S-062)
		return nil, false, err
	}
	w, err := s.db.getDef(ctx, p.TenantID, req.Workflow, req.Version)
	if err != nil {
		return nil, false, mapErr(err)
	}
	def, err := ParseDefinition(w.Definition)
	if err != nil {
		return nil, false, apierr.Internal()
	}
	// a trigger enables a path, it never grants one (WORKFLOWS 3.8): this entry is a person or an API credential
	trigger := "api"
	if p.AuthMethod == tenant.AuthSession {
		trigger = "manual"
	}
	if !triggerAllowed(def, trigger) {
		return nil, false, apierr.Forbidden("trigger_not_enabled", "this workflow cannot be started this way", "Add the trigger to the workflow, or start it another way.")
	}
	params, perr := ResolveParams(def, req.Params)
	if perr != nil {
		return nil, false, perr
	}
	sp := startParams{tenant: p.TenantID, wf: w, def: def, params: params, starter: p, authzP: ap, kind: def.Run.As.Kind, trigger: trigger, ctx: ctx}
	// run identity (WORKFLOWS 4): a stored identity is only started from a session, never by a token that happens to hold run (R54-03)
	var delegation *Delegation
	if def.Run.As.Kind != "user" && p.AuthMethod != tenant.AuthSession {
		return nil, false, apierr.Forbidden("session_required", "this workflow runs with a stored identity, so it can only be started from a signed-in session", "Open it in the workflow editor and press Run.")
	}
	switch def.Run.As.Kind {
	case "creator":
		delegation, err = s.checkDelegation(ctx, p.TenantID, def.ID, def.Run.As.Delegation, w.Version)
		if err != nil {
			return nil, false, err
		}
		sp.delegation = delegation.ID
	case "service":
		if s.o.Identities == nil {
			return nil, false, apierr.New(501, "identity_unavailable", "service identities are not available yet", "Run the workflow as yourself, or ask an operator.")
		}
	}
	// quotas: the rest are checked when the run is admitted
	if n, err := s.db.countRunsSince(ctx, p.TenantID, s.o.Now().Add(-24*time.Hour)); err != nil {
		return nil, false, apierr.Internal()
	} else if l.RunsPerDay > 0 && n >= l.RunsPerDay {
		return nil, false, apierr.New(429, "limit_exceeded", "this workspace reached its limit of workflow runs for today", "Wait until runs of the last 24 hours drop out of the count, or ask an administrator to raise the limit.")
	}
	rc, err := s.startRun(sp, l)
	if err != nil {
		return nil, false, apierr.Internal()
	}
	switch def.Run.As.Kind {
	case "creator":
		rc.runPrinc, err = s.creatorPrincipal(ctx, p.TenantID, delegation, def)
		if err != nil {
			return nil, false, err
		}
	case "service":
		rc.runPrinc, err = s.o.Identities.Principal(ctx, p.TenantID, def.Run.As.Identity, def.Run.As.Scopes)
		if err != nil {
			return nil, false, apierr.Forbidden("identity_denied", "the service identity of this workflow cannot be used right now", "Ask the person who set it up.")
		}
	}
	ph := Hash(rc.run.Params)
	err = s.auditThen(ctx, audit.Entry{Action: "workflow.run.start", Target: "workflow-run/" + rc.run.ID,
		Detail: map[string]any{"workflow": def.ID, "version": w.Version, "hash": w.Hash, "trigger": trigger, "identity": def.Run.As.Kind, "paramsHash": ph, "correlation": rc.run.Correlation}}, func() error {
		return s.persist(ctx, rc)
	})
	if err != nil {
		return nil, false, mapErr(err)
	}
	if err := s.admit(rc); err != nil {
		_, _ = s.db.markState(ctx, p.TenantID, rc.run.ID, []string{StateQueued}, StateFailed, &RunError{Class: ClassUnavailable, Code: "refused", Message: "The run was refused because too many runs are waiting."}, s.o.Now())
		return nil, false, err
	}
	wait := min(req.Wait, l.SyncWaitMax)
	if def.Run.Mode == "async" {
		wait = 0
	}
	if wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-rc.finished:
			done = true
		case <-t.C:
		case <-ctx.Done(): // a client that goes away does not cancel the run: it belongs to the system, not to the request
		}
	}
	r, err := s.db.getRun(ctx, p.TenantID, rc.run.ID)
	if err != nil {
		return nil, false, apierr.Internal()
	}
	return s.view(ctx, ap, r, true), done, nil
}

func triggerAllowed(def *Definition, trigger string) bool {
	if len(def.Triggers) == 0 {
		return true
	}
	for _, t := range def.Triggers {
		if t.Type == trigger || (trigger == "manual" && t.Type == "api") {
			return true
		}
	}
	return false
}

// view fills the live parts of a run record: the steps in flight and the percentage.
func (s *Service) view(ctx context.Context, ap authz.Principal, r *Run, full bool) *Run {
	steps, _ := s.db.listSteps(ctx, ap.Tenant, r.ID, false)
	cur := []string{}
	for _, st := range steps {
		if st.State == "running" {
			cur = append(cur, st.Key)
		}
	}
	r.Progress.Current = cur
	if r.Progress.StepsTotal > 0 {
		if def, err := s.db.getDef(ctx, ap.Tenant, r.Workflow.ID, r.Workflow.Version); err == nil {
			if d, err := ParseDefinition(def.Definition); err == nil && !hasLoops(d) {
				pc := r.Progress.StepsDone * 100 / r.Progress.StepsTotal
				if r.State == StateSucceeded {
					pc = 100
				}
				r.Progress.Percent = &pc
			}
		}
	}
	if full {
		r.Steps = steps
	}
	return r
}

func hasLoops(d *Definition) bool {
	l := false
	Walk(d.Steps, 1, func(s Step, _ int) { l = l || s.Type == "loop" })
	return l
}

// readableRun returns the run when the caller started it or may read its workflow; anything else is the same 404 as a missing run.
func (s *Service) readableRun(ctx context.Context, p tenant.Principal, runID string) (*Run, bool, error) {
	if s.o.Authz == nil {
		return nil, false, apierr.Internal()
	}
	r, err := s.db.getRun(ctx, p.TenantID, runID)
	if err != nil {
		return nil, false, apierr.NotFound("no such run", "It may not exist, or you may not have access to it.")
	}
	ap := authz.FromTenant(p)
	reader := s.o.Authz.Can(ctx, ap, authz.Read, s.ref(p.TenantID, r.Workflow.ID)).Allow
	if !reader && r.starter != p.UserID {
		return nil, false, apierr.NotFound("no such run", "It may not exist, or you may not have access to it.")
	}
	return r, reader, nil
}

// GetRun returns a run to its starter or a reader of the workflow. A starter with only execute sees their own run and outputs,
// not the step records.
func (s *Service) GetRun(ctx context.Context, runID string) (*Run, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	r, reader, err := s.readableRun(ctx, p, runID)
	if err != nil {
		return nil, err
	}
	return s.view(ctx, authz.FromTenant(p), r, reader), nil
}

// RunPage is a page of runs.
type RunPage struct {
	Items      []*Run  `json:"items"`
	NextCursor *string `json:"nextCursor"`
}

// ListRuns lists runs: all runs of a workflow for a reader, otherwise the caller's own.
func (s *Service) ListRuns(ctx context.Context, workflow, state string, since time.Time, limit int, cursor string) (*RunPage, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	ap := authz.FromTenant(p)
	f := RunFilter{Workflow: workflow, State: state, Since: since, Limit: limit, Cursor: cursor, Starter: p.UserID}
	if workflow != "" {
		if d := s.o.Authz.Can(ctx, ap, authz.Visible, s.ref(p.TenantID, workflow)); !d.Allow {
			return nil, denial(d)
		}
		if s.o.Authz.Can(ctx, ap, authz.Read, s.ref(p.TenantID, workflow)).Allow {
			f.Starter = ""
		}
	}
	runs, next, err := s.db.listRuns(ctx, p.TenantID, f)
	if err != nil {
		return nil, apierr.Internal()
	}
	pg := &RunPage{Items: make([]*Run, 0, len(runs))}
	for _, r := range runs {
		pg.Items = append(pg.Items, s.view(ctx, ap, r, false))
	}
	if next != "" {
		pg.NextCursor = &next
	}
	return pg, nil
}

// Cancel stops a run: a queued run at once, a running one at the next step boundary and after a grace period by killing the worker.
// Allowed for the starter and for anyone who may write the workflow. It is idempotent.
func (s *Service) Cancel(ctx context.Context, runID string) (*Run, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	r, err := s.db.getRun(ctx, p.TenantID, runID)
	if err != nil {
		return nil, apierr.NotFound("no such run", "It may not exist, or you may not have access to it.")
	}
	ap := authz.FromTenant(p)
	if r.starter != p.UserID {
		if d := s.o.Authz.Can(ctx, ap, authz.Write, s.ref(p.TenantID, r.Workflow.ID)); !d.Allow {
			s.auditDenied(ctx, ap, "workflow.cancel", r.Workflow.ID, d.Reason)
			return nil, apierr.NotFound("no such run", "It may not exist, or you may not have access to it.")
		}
	}
	if Terminal(r.State) {
		return s.view(ctx, ap, r, true), nil
	}
	err = s.auditThen(ctx, audit.Entry{Action: "workflow.cancel", Target: "workflow-run/" + runID, Detail: map[string]any{"workflow": r.Workflow.ID, "by": p.UserID, "starter": r.starter}}, func() error {
		rc := s.active(p.TenantID, runID)
		if rc == nil {
			return nil
		}
		s.cancelWhere(func(x *runCtl) bool { return x == rc }, "Cancelled by "+p.UserID+".")
		return nil
	})
	if err != nil {
		return nil, mapErr(err)
	}
	if rc := s.active(p.TenantID, runID); rc != nil {
		select {
		case <-rc.finished:
		case <-time.After(5 * time.Second):
		case <-ctx.Done():
		}
	}
	r, err = s.db.getRun(ctx, p.TenantID, runID)
	if err != nil {
		return nil, apierr.Internal()
	}
	return s.view(ctx, ap, r, true), nil
}

// StepOutputPage is one page of a step's stored output (rows by cursor while the run may still be running).
type StepOutputPage struct {
	Key        string          `json:"key"`
	StepID     string          `json:"stepId"`
	State      string          `json:"state"`
	Truncated  bool            `json:"truncated"`
	Output     json.RawMessage `json:"output,omitempty"`
	NextCursor *string         `json:"nextCursor"`
}

// StepOutput returns the bounded, redacted output of one step execution (key is the step id, with [i] for a loop iteration), in
// pages of rows. Only the starter and readers of the workflow see it (an output is not a way around a field mask).
func (s *Service) StepOutput(ctx context.Context, runID, key string, cursor, limit int) (*StepOutputPage, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if _, _, err := s.readableRun(ctx, p, runID); err != nil {
		return nil, err
	}
	if !reKey.MatchString(key) {
		return nil, apierr.NotFound("no such step", "Check the step id.")
	}
	st, err := s.db.getStep(ctx, p.TenantID, runID, key)
	if err != nil {
		return nil, apierr.NotFound("no such step", "The step may not have started yet.")
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	pg := &StepOutputPage{Key: st.Key, StepID: st.StepID, State: st.State, Truncated: st.OutputTruncated}
	if len(st.Output) == 0 {
		return pg, nil
	}
	var v any
	if err := json.Unmarshal(st.Output, &v); err != nil {
		return pg, nil
	}
	if m, ok := v.(map[string]any); ok {
		if fs, ok := m["frames"].([]any); ok {
			more := false
			cut := make([]any, len(fs))
			for i, f := range fs {
				fm, _ := f.(map[string]any)
				vals, _ := fm["values"].([]any)
				nv := make([]any, len(vals))
				for c, col := range vals {
					cc, _ := col.([]any)
					lo := min(cursor, len(cc))
					hi := min(lo+limit, len(cc))
					nv[c] = cc[lo:hi]
					if hi < len(cc) {
						more = true
					}
				}
				nf := map[string]any{}
				for k, x := range fm {
					nf[k] = x
				}
				nf["values"] = nv
				cut[i] = nf
			}
			m["frames"] = cut
			if more {
				n := itoa(cursor + limit)
				pg.NextCursor = &n
			}
		}
	}
	pg.Output, _ = json.Marshal(v)
	return pg, nil
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// Isolation reports what separates the worker from the server for the configured executor.
func (s *Service) Isolation() (string, map[string]bool) {
	return s.o.Executor.Class(), s.o.Executor.Isolation()
}

// StartDryRun checks what Start checks before it creates anything (right to execute, trigger, parameters) and creates no run, no
// audit row of a start and no effect.
func (s *Service) StartDryRun(ctx context.Context, req StartRequest) (map[string]any, error) {
	p, err := principalOf(ctx)
	if err != nil {
		return nil, err
	}
	if !s.o.Limits(ctx).Enabled {
		return nil, apierr.New(503, "unavailable", "workflows are switched off on this server", "Ask an operator.")
	}
	if err := s.need(ctx, authz.FromTenant(p), authz.Execute, req.Workflow); err != nil {
		return nil, err
	}
	w, err := s.db.getDef(ctx, p.TenantID, req.Workflow, req.Version)
	if err != nil {
		return nil, mapErr(err)
	}
	def, err := ParseDefinition(w.Definition)
	if err != nil {
		return nil, apierr.Internal()
	}
	trigger := "api"
	if p.AuthMethod == tenant.AuthSession {
		trigger = "manual"
	}
	if !triggerAllowed(def, trigger) {
		return nil, apierr.Forbidden("trigger_not_enabled", "this workflow cannot be started this way", "Add the trigger to the workflow, or start it another way.")
	}
	if _, perr := ResolveParams(def, req.Params); perr != nil {
		return nil, perr
	}
	if def.Run.As.Kind == "creator" {
		if p.AuthMethod != tenant.AuthSession {
			return nil, apierr.Forbidden("session_required", "this workflow runs with a stored identity, so it can only be started from a signed-in session", "Open it in the workflow editor and press Run.")
		}
		if _, err := s.checkDelegation(ctx, p.TenantID, def.ID, def.Run.As.Delegation, w.Version); err != nil {
			return nil, err
		}
	}
	return map[string]any{"dryRun": true, "workflow": RunWorkflow{ID: w.ID, Version: w.Version, Hash: w.Hash}, "trigger": trigger}, nil
}
