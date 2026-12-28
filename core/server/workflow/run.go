package workflow

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/corr"
	"nebula.dev/nebula/core/server/tenant"
)

// runCtl is the control plane's state for one active run. Only the control plane moves a run between states; a worker reports
// events and cannot move a run into a state itself (WORKFLOWS 6.1).
type runCtl struct {
	s          *Service
	tenant     string
	run        *Run
	def        *Definition
	raw        json.RawMessage
	steps      map[string]Step
	params     map[string]any
	kind       string // user, creator, service
	delegation string

	starter  tenant.Principal // as the credential showed it at the start
	authzP   authz.Principal
	runPrinc tenant.Principal // user kind without a resolver: the narrowed principal fixed at the start
	need     []string
	allowed  []string // scopes the starter held at the start, narrowed to what the steps need
	baseCtx  context.Context

	lim        Limits
	maxRuntime time.Duration
	maxRows    int
	maxQueries int
	maxRetries int
	memBytes   int64
	maxOutput  int
	depth      int
	bypass     bool

	mu                                      sync.Mutex
	cred                                    string
	attempt                                 int
	seen                                    map[int64]bool
	maxSeq                                  int64
	violations                              int
	hello                                   bool
	lastBeat                                time.Time
	handle                                  Handle
	timers                                  map[string]*time.Timer
	stepKeys                                map[string]bool
	stepsDone                               map[string]bool
	rowsRead, rowsWritten, queries, retries int64
	decision                                *decision
	decided                                 chan struct{}
	doneMsg                                 *donePayload
	finished                                chan struct{}
	queueTimer                              *time.Timer
	queuedAt                                time.Time
	runStart                                time.Time
}

type decision struct {
	State, Class, Code, Message, StepID string
	KillNow                             bool
}

func newCred() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// decide fixes the outcome of the run (the first caller wins) and tells the drive loop to stop the worker.
func (rc *runCtl) decide(state, class, code, msg, stepID string) {
	rc.decideKill(state, class, code, msg, stepID, false)
}

func (rc *runCtl) decideKill(state, class, code, msg, stepID string, kill bool) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if rc.decision != nil {
		if kill {
			rc.decision.KillNow = true
		}
		return
	}
	rc.decision = &decision{State: state, Class: class, Code: code, Message: msg, StepID: stepID, KillNow: kill}
	close(rc.decided)
}

// effective limits: the minimum of the definition and the operator ceilings at the time of the run (a ceiling lowered later wins at
// the next start).
func effective(def *Definition, l Limits) (maxRuntime time.Duration, maxRows, maxQueries, maxRetries int, mem int64, maxOut int) {
	maxRuntime = time.Duration(def.Run.MaxRuntimeMs) * time.Millisecond
	if l.MaxRuntime > 0 && maxRuntime > l.MaxRuntime {
		maxRuntime = l.MaxRuntime
	}
	pick := func(defv, ceil int) int {
		switch {
		case defv > 0 && ceil > 0:
			return min(defv, ceil)
		case defv > 0:
			return defv
		}
		return ceil
	}
	maxRows = pick(def.Run.MaxRows, l.MaxRows)
	maxQueries = pick(def.Run.MaxQueries, l.MaxQueries)
	maxRetries = l.MaxRetries
	if def.Run.MaxRetries != nil {
		maxRetries = min(*def.Run.MaxRetries, max(l.MaxRetries, 0))
		if l.MaxRetries <= 0 {
			maxRetries = *def.Run.MaxRetries
		}
	}
	memMB := def.Run.MemoryMb
	if memMB <= 0 {
		memMB = 256
	}
	if l.MemoryMB > 0 && memMB > l.MemoryMB {
		memMB = l.MemoryMB
	}
	mem = int64(memMB) << 20
	maxOut = MaxStepOutputBytes
	if def.Run.MaxOutputKb > 0 && def.Run.MaxOutputKb*1024 < maxOut {
		maxOut = def.Run.MaxOutputKb * 1024
	}
	return
}

// startParams is everything the common start path needs; the entry points (a person, a child call, later the scheduler) fill it.
type startParams struct {
	tenant     string
	wf         *Workflow
	def        *Definition
	params     map[string]any
	starter    tenant.Principal
	authzP     authz.Principal
	kind       string
	delegation string
	trigger    string
	parent     string
	depth      int
	bypass     bool
	ctx        context.Context // for correlation only
}

func (s *Service) startRun(sp startParams, l Limits) (*runCtl, error) {
	def := sp.def
	maxRuntime, maxRows, maxQ, maxRetry, mem, maxOut := effective(def, l)
	now := s.o.Now()
	ph, _ := json.Marshal(sp.params)
	red := s.redactJSON(ph)
	run := &Run{
		ID:        newRunID(),
		Workflow:  RunWorkflow{ID: def.ID, Version: sp.wf.Version, Hash: sp.wf.Hash},
		State:     StateQueued,
		Params:    red,
		Progress:  Progress{StepsTotal: countSteps(def), Current: []string{}},
		Identity:  RunIdentity{Kind: sp.kind},
		Trigger:   RunTrigger{Type: sp.trigger, By: sp.starter.UserID},
		CreatedAt: now, Correlation: corr.CorrelationID(sp.ctx), Parent: sp.parent, starter: sp.starter.UserID, depth: sp.depth,
	}
	switch sp.kind {
	case "creator":
		run.Identity.ID = sp.delegation
	case "service":
		run.Identity.ID = def.Run.As.Identity
	}
	rc := &runCtl{s: s, tenant: sp.tenant, run: run, def: def, raw: sp.wf.Definition, params: sp.params, kind: sp.kind, delegation: sp.delegation,
		starter: sp.starter, authzP: sp.authzP, lim: l, maxRuntime: maxRuntime, maxRows: maxRows, maxQueries: maxQ, maxRetries: maxRetry, memBytes: mem, maxOutput: maxOut,
		depth: sp.depth, bypass: sp.bypass, steps: map[string]Step{}, seen: map[int64]bool{}, timers: map[string]*time.Timer{}, stepKeys: map[string]bool{}, stepsDone: map[string]bool{},
		decided: make(chan struct{}), finished: make(chan struct{}), baseCtx: corr.Detached(sp.ctx), attempt: 1}
	Walk(def.Steps, 1, func(st Step, _ int) { rc.steps[st.ID] = st })
	need := s.needs(sp.ctx, sp.tenant, def)
	rc.allowed = intersect(need, scopesHeld(sp.starter, need))
	rc.need = need
	rc.runPrinc = narrow(sp.starter, rc.allowed, "run:"+run.ID)
	if sp.kind != "user" {
		rc.runPrinc = tenant.Principal{} // set by the caller from the authority record
	}
	return rc, nil
}

func scopesHeld(p tenant.Principal, want []string) []string {
	var out []string
	for _, x := range want {
		if p.HasScope(x) {
			out = append(out, x)
		}
	}
	return out
}

// persist writes the queued run row (the audit row came first).
func (s *Service) persist(ctx context.Context, rc *runCtl) error {
	ph := Hash(rc.run.Params)
	return s.db.insertRun(ctx, rc.tenant, rc.run, "", ph, rc.delegation)
}

func key(tenantID, id string) string { return tenantID + "/" + id }

// admit starts the run now when there is capacity, queues it otherwise, refuses it when the queue is full.
func (s *Service) admit(rc *runCtl) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return apierr.New(503, "unavailable", "the server is shutting down", "Try again shortly.")
	}
	if !rc.bypass && !s.fits(rc) {
		queued := 0
		for _, q := range s.queue {
			if q.tenant == rc.tenant {
				queued++
			}
		}
		if queued >= rc.lim.MaxQueued {
			return apierr.RateLimited("too many workflow runs are waiting", "Wait for running workflows to finish and start it again.", 30*time.Second)
		}
		s.queue = append(s.queue, rc)
		rc.queuedAt = s.o.Now()
		if rc.lim.QueueTimeout > 0 {
			rc.queueTimer = time.AfterFunc(rc.lim.QueueTimeout, func() { s.queueExpired(rc) })
		}
		return nil
	}
	s.launchLocked(rc)
	return nil
}

func (s *Service) fits(rc *runCtl) bool {
	if s.nrun >= rc.lim.MaxConcurrent {
		return false
	}
	nt, ns, nw := 0, 0, 0
	for _, r := range s.runs {
		if r.tenant != rc.tenant {
			continue
		}
		nt++
		if r.run.starter == rc.run.starter {
			ns++
		}
		if r.run.Workflow.ID == rc.run.Workflow.ID {
			nw++
		}
	}
	wc := rc.def.Run.Concurrency
	if wc <= 0 {
		wc = 1
	}
	return nt < rc.lim.MaxPerTenant && ns < rc.lim.MaxPerStarter && nw < wc
}

func (s *Service) launchLocked(rc *runCtl) {
	s.runs[key(rc.tenant, rc.run.ID)] = rc
	s.nrun++
	s.wg.Add(1)
	go rc.drive()
}

// release frees the slot of a finished run and starts waiting runs that fit, in arrival order.
func (s *Service) release(rc *runCtl) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.runs[key(rc.tenant, rc.run.ID)]; ok {
		delete(s.runs, key(rc.tenant, rc.run.ID))
		s.nrun--
	}
	s.drainLocked()
}

func (s *Service) drainLocked() {
	if s.closed {
		return
	}
	for i := 0; i < len(s.queue); {
		q := s.queue[i]
		if s.fits(q) {
			s.queue = slices.Delete(s.queue, i, i+1)
			if q.queueTimer != nil {
				q.queueTimer.Stop()
			}
			s.launchLocked(q)
			continue
		}
		i++
	}
}

func (s *Service) queueExpired(rc *runCtl) {
	s.mu.Lock()
	idx := slices.Index(s.queue, rc)
	if idx < 0 {
		s.mu.Unlock()
		return
	}
	s.queue = slices.Delete(s.queue, idx, idx+1)
	s.mu.Unlock()
	rc.finishUnstarted(StateFailed, &RunError{Class: ClassUnavailable, Code: "queue_timeout", Message: "There was no capacity to start this run in time. Try again later."})
}

// finishUnstarted ends a run that never reached a worker (queue timeout, cancel while queued, shutdown).
func (rc *runCtl) finishUnstarted(state string, e *RunError) {
	s := rc.s
	ctx := contextTenant(rc.tenant)
	rc.s.auditSystem(ctx, rc.tenant, "workflow.run.finish", "workflow-run/"+rc.run.ID, "ok", map[string]any{"state": state, "errorClass": e.Class, "workflow": rc.run.Workflow.ID, "started": false})
	if ok, err := s.db.markState(ctx, rc.tenant, rc.run.ID, []string{StateQueued}, state, e, s.o.Now()); err != nil || !ok {
		return
	}
	rc.mu.Lock()
	rc.run.State = state
	rc.mu.Unlock()
	select {
	case <-rc.finished:
	default:
		close(rc.finished)
	}
}

func (s *Service) active(tenantID, id string) *runCtl {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rc := s.runs[key(tenantID, id)]; rc != nil {
		return rc
	}
	for _, q := range s.queue {
		if q.tenant == tenantID && q.run.ID == id {
			return q
		}
	}
	return nil
}

// cancelWhere cancels every active or queued run that matches.
func (s *Service) cancelWhere(match func(rc *runCtl) bool, reason string) {
	s.mu.Lock()
	var hit []*runCtl
	for _, rc := range s.runs {
		if match(rc) {
			hit = append(hit, rc)
		}
	}
	var qhit []*runCtl
	keep := s.queue[:0]
	for _, q := range s.queue {
		if match(q) {
			qhit = append(qhit, q)
		} else {
			keep = append(keep, q)
		}
	}
	s.queue = keep
	s.mu.Unlock()
	for _, rc := range hit {
		rc.decide(StateCancelled, ClassCancelled, "cancelled", reason, "")
	}
	for _, q := range qhit {
		if q.queueTimer != nil {
			q.queueTimer.Stop()
		}
		q.finishUnstarted(StateCancelled, &RunError{Class: ClassCancelled, Code: "cancelled", Message: reason})
	}
}

// ---- the drive loop: one goroutine per started run ----

func (rc *runCtl) drive() {
	s := rc.s
	defer s.wg.Done()
	defer s.release(rc)
	ctx := contextTenant(rc.tenant)
	defer func() {
		if p := recover(); p != nil { // the panic fence: run A fails, run B continues
			s.log.Error("workflow: run panicked", "run", rc.run.ID, "panic", fmt.Sprint(p))
			rc.mu.Lock()
			if rc.decision == nil {
				rc.decision = &decision{State: StateFailed, Class: ClassInternal, Message: "The run failed unexpectedly."}
			}
			rc.mu.Unlock()
			rc.finish(ctx)
		}
	}()
	ok, err := s.db.markState(ctx, rc.tenant, rc.run.ID, []string{StateQueued}, StateStarting, nil, s.o.Now())
	if err != nil || !ok {
		rc.mu.Lock()
		rc.decision = &decision{State: StateCancelled, Class: ClassCancelled, Message: "The run was cancelled before it started."}
		rc.mu.Unlock()
		select {
		case <-rc.finished:
		default:
			close(rc.finished)
		}
		return
	}
	rc.mu.Lock()
	rc.run.State = StateStarting
	rc.cred = newCred()
	rc.lastBeat = s.o.Now()
	rc.runStart = s.o.Now()
	cred, attempt := rc.cred, rc.attempt
	rc.mu.Unlock()

	env := RunEnvelope{RunID: rc.run.ID, Attempt: attempt, Tenant: rc.tenant, Definition: rc.raw, DefHash: rc.run.Workflow.Hash, Params: rc.params,
		Limits: EnvLimits{MemoryBytes: rc.memBytes, MaxOutput: rc.maxOutput, MaxRows: min(rc.maxRows, 1000000), StepTimeoutMs: int(rc.lim.StepTimeout / time.Millisecond), MaxMessageBytes: max(rc.lim.MaxMessageBytes, rc.lim.MaxWriteBytes)},
		Cred:   cred, Deadline: s.o.Now().Add(rc.maxRuntime), Heartbeat: rc.lim.Heartbeat, Correlation: rc.run.Correlation}
	h, err := s.o.Executor.Start(rc.baseCtx, env, &session{rc: rc})
	if err != nil {
		rc.decide(StateFailed, ClassUnavailable, "executor", "No worker could be started for this run.", "")
		rc.finish(ctx)
		return
	}
	rc.mu.Lock()
	rc.handle = h
	rc.mu.Unlock()

	runTimer := time.NewTimer(rc.maxRuntime)
	defer runTimer.Stop()
	hb := rc.lim.Heartbeat
	if hb <= 0 {
		hb = 2 * time.Second
	}
	beat := time.NewTicker(max(hb/2, time.Millisecond))
	defer beat.Stop()
	missed := time.Duration(max(rc.lim.MissedBeats, 1)) * hb
	for waiting := true; waiting; {
		select {
		case <-h.Done():
			waiting = false
		case <-rc.decided:
			rc.mu.Lock()
			kill := rc.decision.KillNow
			rc.mu.Unlock()
			if kill {
				_ = h.Kill()
			} else {
				h.Cancel(rc.lim.CancelGrace)
			}
			select {
			case <-h.Done():
			case <-time.After(rc.lim.CancelGrace + time.Second):
				_ = h.Kill()
			}
			waiting = false
		case <-runTimer.C:
			rc.decide(StateTimedOut, ClassTimeout, "run_timeout", "The run took longer than its time limit.", "")
		case <-beat.C:
			rc.mu.Lock()
			limit := missed
			if !rc.hello && rc.lim.StartTimeout > limit { // a worker process needs time to start before its first message
				limit = rc.lim.StartTimeout
			}
			if rc.doneMsg != nil { // the run is over; the process only has to exit
				limit = max(limit, 5*time.Second)
			}
			late := s.o.Now().Sub(rc.lastBeat) > limit
			rc.mu.Unlock()
			if late {
				rc.decideKill(StateFailed, ClassExecutorLost, "no_heartbeat", "The worker stopped responding and was stopped.", "", true)
			}
		}
	}
	rc.finish(ctx)
}

// finish writes the terminal state: the audit row first, then the record. It is idempotent per run.
func (rc *runCtl) finish(ctx context.Context) {
	s := rc.s
	rc.mu.Lock()
	for _, t := range rc.timers {
		t.Stop()
	}
	rc.timers = map[string]*time.Timer{}
	d := rc.decision
	done := rc.doneMsg
	rc.cred = "" // the run credential dies with the run
	h := rc.handle
	rowsR, rowsW, queries, retries, stepsDone := rc.rowsRead, rc.rowsWritten, rc.queries, rc.retries, len(rc.stepsDone)
	rc.mu.Unlock()
	if h != nil {
		_ = h.Kill() // fences the worker: nothing it still sends is accepted
	}
	state, e := StateSucceeded, (*RunError)(nil)
	var outputs json.RawMessage
	switch {
	case d != nil:
		state, e = d.State, &RunError{Class: d.Class, Code: d.Code, Message: d.Message, StepID: d.StepID}
	case done != nil && done.Status == "succeeded":
		outputs = done.Outputs
	case done != nil:
		state = stateForClass(done.Class, done.Status)
		e = &RunError{Class: done.Class, Message: s.safeMessage(done.Message), StepID: done.StepID}
	default:
		state, e = StateFailed, &RunError{Class: ClassExecutorLost, Code: "worker_ended", Message: "The worker ended without finishing the run."}
	}
	if e != nil {
		e.Message = s.safeMessage(e.Message)
	}
	var trunc bool
	if state == StateSucceeded {
		outputs, trunc = boundOutput(rawAny(outputs), rc.maxOutput)
		outputs = s.redactJSON(outputs)
	}
	detail := map[string]any{"state": state, "workflow": rc.run.Workflow.ID, "hash": rc.run.Workflow.Hash, "rowsRead": rowsR, "rowsWritten": rowsW, "queries": queries, "retries": retries,
		"steps": stepsDone, "durationMs": s.o.Now().Sub(rc.runStart).Milliseconds(), "correlation": rc.run.Correlation, "identity": rc.run.Identity.Kind}
	if e != nil {
		detail["errorClass"] = e.Class
	}
	// audit before commit; a finished run must still end up terminal when the log is down, so the failure is logged and counted
	if s.o.Audit == nil {
		s.log.Warn("workflow: no audit log, run finish not audited", "run", rc.run.ID)
	} else if err := s.o.Audit.Record(ctx, audit.Entry{Action: "workflow.run.finish", Target: "workflow-run/" + rc.run.ID, Outcome: "ok", Tenant: rc.tenant, Actor: rc.run.starter, Detail: detail}); err != nil {
		s.log.Error("workflow: run finish audit row not written", "run", rc.run.ID, "err", err.Error())
	}
	if outputs != nil {
		_ = s.db.setRunOutput(ctx, rc.tenant, rc.run.ID, outputs, trunc)
	}
	_ = s.db.setCounters(ctx, rc.tenant, rc.run.ID, rowsR, rowsW, queries, retries, stepsDone)
	if ok, err := s.db.markState(ctx, rc.tenant, rc.run.ID, []string{StateStarting, StateRunning}, state, e, s.o.Now()); err != nil || !ok {
		s.log.Warn("workflow: run state not written", "run", rc.run.ID)
	}
	rc.mu.Lock()
	rc.run.State = state
	rc.mu.Unlock()
	s.cancelWhere(func(c *runCtl) bool { return c.tenant == rc.tenant && c.run.Parent == rc.run.ID }, "The parent run ended.")
	select {
	case <-rc.finished:
	default:
		close(rc.finished)
	}
}

func rawAny(raw json.RawMessage) any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return map[string]any{}
	}
	return v
}

func stateForClass(class, status string) string {
	switch {
	case status == "cancelled" || class == ClassCancelled:
		return StateCancelled
	case class == ClassTimeout:
		return StateTimedOut
	case class == ClassLimit:
		return StateLimitExceeded
	}
	return StateFailed
}
