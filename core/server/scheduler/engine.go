package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/tenant"
)

// The run engine (X35.2c, SCHEDULER 7): the core owns retry, concurrency, the fair queue, timeouts, history and the missed run policy,
// so replacing the provider cannot change any of it. A run is a row in the store first (state queued, with its persisted retry timer
// NextAttemptAt); the in memory queue is rebuilt from the rows at start, so a restart resumes every timer.

// Handler runs one attempt of a run of one kind. It gets the stored job (never anything the caller of the trigger sent) and the run,
// whose RunKey and Attempt are the base of its own effect keys: a kind that is not idempotent writes an effect record keyed
// (tenant, job, run key, effect name) BEFORE the external effect, so a retry or a replay after a crash cannot send twice. The context
// ends at the timeout of the job or when the run is cancelled. The returned value is the result summary: it is redacted through the
// scheduler.run sink and bounded before it is stored.
type Handler interface {
	Run(ctx context.Context, job *Job, run *Run) (any, error)
}

// HandlerFunc adapts a function to Handler.
type HandlerFunc func(ctx context.Context, job *Job, run *Run) (any, error)

func (f HandlerFunc) Run(ctx context.Context, j *Job, r *Run) (any, error) { return f(ctx, j, r) }

// HandlerError is an error a handler classifies. Retry says the cause is transient (unavailable, a datasource blip); an error that is
// not a HandlerError is never retried. Validation, denial and limit errors must be Permanent (SCHEDULER 7).
type HandlerError struct {
	Code    string
	Message string
	Retry   bool
}

func (e *HandlerError) Error() string { return e.Code + ": " + e.Message }

// Transient returns a retryable handler error.
func Transient(code, msg string) error { return &HandlerError{Code: code, Message: msg, Retry: true} }

// Permanent returns a handler error that is never retried.
func Permanent(code, msg string) error { return &HandlerError{Code: code, Message: msg} }

const (
	maxResultBytes  = 64 << 10
	maxErrorMessage = 512
	maxMissedRows   = 3
	kindMaxTimeout  = 15 * time.Minute
	// workflowTimeoutGrace is added to the run limit of a workflow to make the time limit of its job (R84-01): the workflow stops itself first
	// and says why; the job limit is only the backstop. workflowMaxTimeout is the ceiling of the kind: the workflow module caps a run at 24 hours.
	workflowTimeoutGrace = 30 * time.Second
	workflowMaxTimeout   = 24*time.Hour + workflowTimeoutGrace
)

type pend struct {
	tenant, runID, jobID string
	due                  time.Time
}

type runCtl struct {
	cancel    context.CancelFunc
	reason    string // set before cancel: "cancelled" or "replaced"
	cancelled bool
	detail    string // why a run stopped by the core was stopped (authority_lost: the denial reason)
	tenant    string
	job       string
}

// engine is the in memory side: the queue, who runs, the fairness cursor. Everything durable is in the run rows.
type engine struct {
	mu        sync.Mutex
	pend      map[string][]*pend // by tenant, oldest first
	running   map[string]*runCtl // by tenant/run id
	byJob     map[string]string  // tenant/job id -> tenant/run id of the run executing now
	perTenant map[string]int
	global    int
	lastT     string // the tenant served last (round robin cursor)
	wake      chan struct{}
	wg        sync.WaitGroup
	closed    bool
	sums      map[string]*summary
}

type summary struct {
	tenant, job            string
	hour                   int64
	runs, failed, denied   int
	retried, skipped, lost int
}

func (e *engine) init() {
	e.pend = map[string][]*pend{}
	e.running = map[string]*runCtl{}
	e.byJob = map[string]string{}
	e.perTenant = map[string]int{}
	e.sums = map[string]*summary{}
	e.wake = make(chan struct{}, 1)
}

func rk(tenant, id string) string { return tenant + "/" + id }

func (s *Service) poke() {
	select {
	case s.eng.wake <- struct{}{}:
	default:
	}
}

// ---- enqueue and the per job concurrency policy ----

// enqueue puts an admitted run in the queue under the concurrency policy of its job: forbid skips an occurrence that finds the job busy
// (running or waiting for a retry), queue keeps at most one waiting, replace cancels the old run (never for a kind that is not
// idempotent: that is refused when the job is created). The returned run is the stored row.
func (s *Service) enqueue(ctx context.Context, j *Job, r *Run) *Run {
	e := &s.eng
	var cancelIDs []string
	e.mu.Lock()
	busy := false
	_, running := e.byJob[rk(j.Tenant, j.ID)]
	waiting := 0
	for _, p := range e.pend[j.Tenant] {
		if p.jobID == j.ID {
			waiting++
		}
	}
	busy = running || waiting > 0
	skip := ""
	switch j.Policy.Concurrency {
	case "queue":
		if busy && waiting >= 1 {
			skip = "overlap"
		}
	case "replace":
		if busy {
			cancelIDs = s.replaceLocked(j)
		}
	default: // forbid
		if busy {
			skip = "overlap"
		}
	}
	if skip != "" {
		e.mu.Unlock()
		r.State, r.Reason, r.FinishedAt = RunSkipped, skip, s.o.Now()
		_ = s.db.updateRun(ctx, r)
		s.note(j.Tenant, "run.skipped", "job/"+j.ID, "skipped")
		s.count(j, func(x *summary) { x.skipped++ })
		return r
	}
	due := r.NextAttemptAt
	if due.IsZero() {
		due = s.o.Now()
	}
	e.pend[j.Tenant] = append(e.pend[j.Tenant], &pend{tenant: j.Tenant, runID: r.ID, jobID: j.ID, due: due})
	e.mu.Unlock()
	for _, id := range cancelIDs { // the store is written after the lock is released
		if old, err := s.db.getRun(ctx, j.Tenant, id); err == nil && old.State == RunQueued {
			old.State, old.Reason, old.FinishedAt = RunCancelled, "replaced", s.o.Now()
			_ = s.db.updateRun(ctx, old)
		}
	}
	s.poke()
	return r
}

// replaceLocked takes the waiting runs of the job out of the queue (the caller marks them cancelled after it released the lock) and tells
// the running one to stop. e.mu is held; it returns the ids of the waiting runs.
func (s *Service) replaceLocked(j *Job) []string {
	e := &s.eng
	var ids []string
	keep := e.pend[j.Tenant][:0]
	for _, p := range e.pend[j.Tenant] {
		if p.jobID != j.ID {
			keep = append(keep, p)
			continue
		}
		ids = append(ids, p.runID)
	}
	e.pend[j.Tenant] = keep
	if id, ok := e.byJob[rk(j.Tenant, j.ID)]; ok {
		if c := e.running[id]; c != nil {
			c.reason, c.cancelled = "replaced", true
			c.cancel()
		}
	}
	return ids
}

// ---- dispatch (fair per tenant) ----

// Dispatch starts every queued run that may start now: due, its job not running, the tenant under its concurrency cap, the server under
// its global cap. Tenants are served round robin, so one tenant's backlog never starves another (S-083). The background dispatcher calls
// it; tests with ManualDispatch call it themselves.
func (s *Service) Dispatch() {
	e := &s.eng
	now := s.o.Now()
	base := s.limits(context.Background(), "")
	caps := map[string]int{}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return
	}
	for {
		if e.global >= base.GlobalConcurrentRuns {
			return
		}
		var tenants []string
		for t, l := range e.pend {
			if len(l) > 0 {
				tenants = append(tenants, t)
			}
		}
		sort.Strings(tenants)
		// start after the tenant served last
		i := sort.SearchStrings(tenants, e.lastT)
		if i < len(tenants) && tenants[i] == e.lastT {
			i++
		}
		started := false
		for n := 0; n < len(tenants) && !started; n++ {
			t := tenants[(i+n)%len(tenants)]
			c, ok := caps[t]
			if !ok {
				c = s.limits(context.Background(), t).MaxConcurrentRuns
				caps[t] = c
			}
			if e.perTenant[t] >= c {
				continue
			}
			for k, p := range e.pend[t] {
				if p.due.After(now) {
					continue
				}
				if _, busy := e.byJob[rk(t, p.jobID)]; busy {
					continue
				}
				e.pend[t] = slices.Delete(e.pend[t], k, k+1)
				if len(e.pend[t]) == 0 {
					delete(e.pend, t)
				}
				s.startLocked(p)
				e.lastT = t
				started = true
				break
			}
		}
		if !started {
			return
		}
	}
}

// startLocked marks the run as executing in memory and starts its goroutine. e.mu is held.
func (s *Service) startLocked(p *pend) {
	e := &s.eng
	ctx, cancel := context.WithCancel(context.Background())
	ctl := &runCtl{cancel: cancel, tenant: p.tenant, job: p.jobID}
	e.running[rk(p.tenant, p.runID)] = ctl
	e.byJob[rk(p.tenant, p.jobID)] = rk(p.tenant, p.runID)
	e.perTenant[p.tenant]++
	e.global++
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer cancel()
		s.attempt(ctx, ctl, p)
		e.mu.Lock()
		delete(e.running, rk(p.tenant, p.runID))
		delete(e.byJob, rk(p.tenant, p.jobID))
		e.perTenant[p.tenant]--
		e.global--
		e.mu.Unlock()
		s.poke()
	}()
}

// WaitIdle blocks until nothing is executing (tests; Close uses the same wait after cancelling).
func (s *Service) WaitIdle() { s.eng.wg.Wait() }

// ---- one attempt ----

func (s *Service) backoff(attempt int, lim Limits) time.Duration {
	d := lim.RetryBase
	for i := 1; i < attempt && d < lim.RetryCap; i++ {
		d *= 2
	}
	d = min(d, lim.RetryCap)
	return time.Duration(s.o.Rand() * float64(d)) // full jitter
}

func (s *Service) auditStrict(ctx context.Context, level string) bool {
	return level == "strict" || level == "hardened"
}

// attempt runs one attempt of one run: it checks the authority again (the job may have changed since the run was queued), runs the
// handler under the timeout, and stores the outcome or schedules the retry.
func (s *Service) attempt(ctx context.Context, ctl *runCtl, p *pend) {
	bg := context.Background()
	r, err := s.db.getRun(bg, p.tenant, p.runID)
	if err != nil || r.State != RunQueued {
		return // cancelled or deleted while it waited
	}
	j, err := s.db.getJob(bg, p.tenant, p.jobID)
	if err != nil {
		s.finish(bg, nil, r, RunCancelled, "job_deleted", "the job no longer exists", false)
		return
	}
	now := s.o.Now()
	if state, reason, move := s.admit(bg, j, now); state != "" {
		r.State, r.Reason, r.ErrorCode, r.FinishedAt = state, reason, reason, now
		_ = s.db.updateRun(bg, r)
		if state == RunDenied {
			s.afterDenied(bg, j, r, reason, move)
			s.count(j, func(x *summary) { x.denied++ })
		}
		return
	}
	h := s.o.Handlers[j.Kind]
	if h == nil {
		s.pauseKindMissing(bg, j, r)
		return
	}
	// a kind that runs as a service identity gets its principal minted from the live binding now; the handler reads it from its context
	// with tenant.PrincipalFrom, so everything it does is checked as that identity and never as the person who approved the job
	var rp *tenant.Principal
	if mp, ok, why := s.mintPrincipal(bg, j, r.ID); why != "" {
		_ = s.denyMint(bg, j, r, why, now)
		s.count(j, func(x *summary) { x.denied++ })
		return
	} else if ok {
		rp = &mp
	}
	lvl := s.level(bg, j.Tenant)
	kind := BuiltinKinds[j.Kind]
	if kind.Audit == "perRun" {
		if err := s.recordAudit(bg, audit.Entry{Action: "run.start", Target: "job/" + j.ID, Tenant: j.Tenant, Actor: "scheduler", Outcome: "ok", Detail: map[string]any{"run": r.ID, "attempt": r.Attempt + 1, "source": r.TriggerSource}}); err != nil && s.auditStrict(bg, lvl) {
			// at strict and above a run is never executed without its audit row: it fails as audit_unavailable and is retried
			r.Attempt++
			s.finish(bg, j, r, RunFailed, "audit_unavailable", "the audit log is not available", true)
			return
		}
	}
	r.Attempt++
	r.State, r.NextAttemptAt, r.Reason = RunRunning, time.Time{}, ""
	if r.StartedAt.IsZero() {
		r.StartedAt = now
	}
	if err := s.db.updateRun(bg, r); err != nil {
		s.log.Error("scheduler: run row not written", "err", err)
		return
	}
	if faultAt("run_started") != nil {
		return // chaos suite: the process died with the run row Running and the kind not begun
	}
	timeout := min(time.Duration(j.Policy.TimeoutMs)*time.Millisecond, timeoutCeiling(j.Kind))
	hctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if rp != nil {
		hctx = tenant.WithPrincipal(hctx, *rp)
	}
	res, herr := s.callHandler(hctx, h, j, r)
	if res != nil { // a handler may return what it did even when it failed (the link to the workflow run of a failed attempt)
		r.ResultSummary = s.summarize(res)
	}
	if faultAt("after_effect") != nil {
		return // chaos suite: the process died after the effect and before the result was stored
	}
	switch {
	case herr == nil:
		s.finish(bg, j, r, RunSucceeded, "", "", false)
	case ctl.cancelled:
		msg := ""
		if ctl.detail != "" {
			msg = "the job lost its authority (" + ctl.detail + "); the run was stopped and is not started again"
		}
		s.finish(bg, j, r, RunCancelled, ctl.reason, msg, false)
	case errors.Is(hctx.Err(), context.DeadlineExceeded) && asHandlerError(herr) != nil:
		// the handler decided what a timeout means for its kind (a started run with effects must not run again), so its answer wins
		he := asHandlerError(herr)
		s.finish(bg, j, r, RunTimedOut, he.Code, he.Message, he.Retry)
	case errors.Is(hctx.Err(), context.DeadlineExceeded):
		s.finish(bg, j, r, RunTimedOut, "timeout", "the run took longer than its time limit", true)
	case errors.Is(ctx.Err(), context.Canceled): // the server is stopping: the run is picked up again at the next start
		if BuiltinKinds[j.Kind].Idempotent {
			s.requeue(bg, j, r, "executor_lost")
		} else {
			// a stop is not a fault of the job: the history says cancelled (server stopped), like a run a person cancelled (R84-02)
			s.finish(bg, nil, r, RunCancelled, "server_stopped", "the server stopped while the run was executing", false)
			s.count(j, func(x *summary) { x.lost++ })
		}
	default:
		var he *HandlerError
		if errors.As(herr, &he) {
			s.finish(bg, j, r, RunFailed, he.Code, he.Message, he.Retry)
		} else {
			s.finish(bg, j, r, RunFailed, "failed", "the run failed", false)
		}
	}
}

func asHandlerError(err error) *HandlerError {
	var he *HandlerError
	if errors.As(err, &he) {
		return he
	}
	return nil
}

func (s *Service) callHandler(ctx context.Context, h Handler, j *Job, r *Run) (res any, err error) {
	defer func() {
		if x := recover(); x != nil {
			s.log.Error("scheduler: handler panicked", "kind", j.Kind, "panic", fmt.Sprint(x))
			res, err = nil, Permanent("handler_panic", "the handler failed unexpectedly")
		}
	}()
	return h.Run(ctx, j, r)
}

// finish stores the outcome of an attempt. A retryable failure with attempts left goes back to the queue with its timer.
func (s *Service) finish(ctx context.Context, j *Job, r *Run, state, code, msg string, retryable bool) {
	now := s.o.Now()
	if retryable && j != nil && r.Attempt <= j.Policy.RetryMax && (BuiltinKinds[j.Kind].Idempotent || code != "executor_lost") {
		lim := s.limits(ctx, j.Tenant)
		r.State, r.ErrorCode, r.ErrorMessage = RunQueued, code, s.cleanMsg(msg)
		r.NextAttemptAt = now.Add(s.backoff(r.Attempt, lim))
		_ = s.db.updateRun(ctx, r)
		s.eng.mu.Lock()
		s.eng.pend[j.Tenant] = append(s.eng.pend[j.Tenant], &pend{tenant: j.Tenant, runID: r.ID, jobID: j.ID, due: r.NextAttemptAt})
		s.eng.mu.Unlock()
		s.count(j, func(x *summary) { x.retried++ })
		return
	}
	r.State, r.ErrorCode, r.ErrorMessage, r.FinishedAt, r.NextAttemptAt = state, code, s.cleanMsg(msg), now, time.Time{}
	if state == RunCancelled || state == RunSucceeded {
		r.Reason = code
		if state == RunSucceeded {
			r.Reason, r.ErrorCode = "", ""
		}
	}
	_ = s.db.updateRun(ctx, r)
	if j == nil {
		return
	}
	s.count(j, func(x *summary) {
		x.runs++
		if state != RunSucceeded && state != RunCancelled {
			x.failed++
		}
	})
	if BuiltinKinds[j.Kind].Audit == "perRun" {
		_ = s.recordAudit(ctx, audit.Entry{Action: "run.finish", Target: "job/" + j.ID, Tenant: j.Tenant, Actor: "scheduler", Outcome: map[bool]string{true: "ok", false: "denied"}[state == RunSucceeded],
			Detail: map[string]any{"run": r.ID, "state": state, "code": code, "attempts": r.Attempt}})
	} else if state != RunSucceeded && state != RunCancelled {
		s.note(j.Tenant, "run.failed", "job/"+j.ID, "denied")
	}
	if state == RunFailed || state == RunTimedOut {
		_ = s.recordAudit(ctx, audit.Entry{Action: "run.failed", Target: "job/" + j.ID, Tenant: j.Tenant, Actor: "scheduler", Outcome: "denied", Detail: map[string]any{"run": r.ID, "code": code, "attempts": r.Attempt}})
	}
}

// requeue puts a run back without using up an attempt (the process was stopping).
func (s *Service) requeue(ctx context.Context, j *Job, r *Run, why string) {
	r.State, r.Reason, r.NextAttemptAt = RunQueued, why, s.o.Now()
	r.Attempt = max(r.Attempt-1, 0)
	_ = s.db.updateRun(ctx, r)
}

func (s *Service) recordAudit(ctx context.Context, e audit.Entry) error {
	if s.o.Audit == nil {
		return errors.New("no audit log")
	}
	return s.o.Audit.Record(ctx, e)
}

func (s *Service) cleanMsg(m string) string {
	if m == "" {
		return ""
	}
	m = redact.Hygiene(s.o.Redact.Message(redact.SinkSchedulerRun, m))
	return redact.Truncate(m, maxErrorMessage)
}

// summarize turns a result into the bounded, redacted summary that is stored.
func (s *Service) summarize(v any) string {
	if v == nil {
		return ""
	}
	out, _ := s.o.Redact.Apply(context.Background(), redact.SinkSchedulerRun, v)
	b, err := json.Marshal(out)
	if err != nil || len(b) > maxResultBytes {
		return `{"truncated":true}`
	}
	return string(b)
}

// pauseKindMissing handles a job whose kind has no handler (an uninstalled extension kind): the job is paused with the reason, the run
// is denied. It is a state of the job, not a failure that retries forever.
func (s *Service) pauseKindMissing(ctx context.Context, j *Job, r *Run) {
	now := s.o.Now()
	r.State, r.Reason, r.ErrorCode, r.FinishedAt = RunDenied, "kind_missing", "kind_missing", now
	_ = s.db.updateRun(ctx, r)
	s.setJob(ctx, j, func(x *Job) {
		if x.State == StateActive {
			x.State, x.StateReason = StatePaused, "kind_missing"
		}
	})
	_ = s.recordAudit(ctx, audit.Entry{Action: "job.pause", Target: "job/" + j.ID, Tenant: j.Tenant, Actor: "scheduler", Detail: map[string]any{"reason": "kind_missing", "kind": j.Kind}})
}

// count adds to the hourly summary row of a job (kinds with audit "summary" write one row per job per hour, not one per run).
func (s *Service) count(j *Job, f func(*summary)) {
	h := s.o.Now().Unix() / 3600
	s.eng.mu.Lock()
	defer s.eng.mu.Unlock()
	k := rk(j.Tenant, j.ID)
	x := s.eng.sums[k]
	if x == nil || x.hour != h {
		if x != nil {
			s.flushSummaryLocked(x)
		}
		x = &summary{tenant: j.Tenant, job: j.ID, hour: h}
		s.eng.sums[k] = x
	}
	failed, denied := x.failed, x.denied
	f(x)
	if d, dd := x.failed-failed, x.denied-denied; d > 0 || dd > 0 {
		s.met.add(j.Tenant, func(m *Metrics) { m.RunsFailed += int64(d); m.RunsDenied += int64(dd) })
	}
}

func (s *Service) flushSummaryLocked(x *summary) {
	if x.runs+x.skipped+x.denied+x.retried == 0 {
		return
	}
	go s.emit(context.Background(), []audit.Entry{{Action: "run.summary", Target: "job/" + x.job, Tenant: x.tenant, Actor: "scheduler",
		Detail: map[string]any{"hour": time.Unix(x.hour*3600, 0).UTC().Format(time.RFC3339), "runs": x.runs, "failed": x.failed, "denied": x.denied, "retried": x.retried, "skipped": x.skipped}}})
}

// flushSummaries writes the hourly rows whose hour is over (all of them with all true).
func (s *Service) flushSummaries(all bool) {
	h := s.o.Now().Unix() / 3600
	var rows []audit.Entry
	s.eng.mu.Lock()
	for k, x := range s.eng.sums {
		if all || x.hour != h {
			if x.runs+x.skipped+x.denied+x.retried > 0 {
				rows = append(rows, audit.Entry{Action: "run.summary", Target: "job/" + x.job, Tenant: x.tenant, Actor: "scheduler",
					Detail: map[string]any{"hour": time.Unix(x.hour*3600, 0).UTC().Format(time.RFC3339), "runs": x.runs, "failed": x.failed, "denied": x.denied, "retried": x.retried, "skipped": x.skipped}})
			}
			delete(s.eng.sums, k)
		}
	}
	s.eng.mu.Unlock()
	s.emit(context.Background(), rows)
}

// ---- cancel ----

// cancelRun cancels one run in memory and in the store: a waiting run becomes cancelled at once, a running one is told to stop and
// reports cancelled when its handler returns.
func (s *Service) cancelRun(ctx context.Context, r *Run, reason string) *Run {
	e := &s.eng
	e.mu.Lock()
	if c := e.running[rk(r.Tenant, r.ID)]; c != nil {
		c.reason, c.cancelled = reason, true
		c.cancel()
		e.mu.Unlock()
		return r
	}
	l := e.pend[r.Tenant]
	for k, p := range l {
		if p.runID == r.ID {
			e.pend[r.Tenant] = slices.Delete(l, k, k+1)
			break
		}
	}
	e.mu.Unlock()
	if r.State == RunQueued {
		r.State, r.Reason, r.FinishedAt, r.NextAttemptAt = RunCancelled, reason, s.o.Now(), time.Time{}
		_ = s.db.updateRun(ctx, r)
	}
	return r
}

// stopRunning tells every executing run of the job to stop because the job lost its authority (X35.2f). The run ends cancelled with code
// authority_lost and the reason in its message; it is never started again, whatever the kind (a cancelled run is final). It returns how
// many runs it told to stop; one audit row names the job, the reason and the count.
func (s *Service) stopRunning(ctx context.Context, j *Job, why string) int {
	e := &s.eng
	n := 0
	e.mu.Lock()
	for _, c := range e.running {
		if c.tenant == j.Tenant && c.job == j.ID && !c.cancelled {
			c.reason, c.detail, c.cancelled = "authority_lost", why, true
			c.cancel()
			n++
		}
	}
	e.mu.Unlock()
	if n > 0 {
		_ = s.recordAudit(ctx, audit.Entry{Action: "run.stopped", Target: "job/" + j.ID, Tenant: j.Tenant, Actor: "scheduler", Outcome: "denied", Detail: map[string]any{"reason": why, "runs": n}})
	}
	return n
}

// hasRunning says whether a run of the job is executing now.
func (s *Service) hasRunning(j *Job) bool {
	e := &s.eng
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.running {
		if c.tenant == j.Tenant && c.job == j.ID && !c.cancelled {
			return true
		}
	}
	return false
}

// RecheckJob is the hook for whoever ends an authority (a service identity revoked or disabled, a binder demoted, a level raised): it
// runs the sweep's check for one job now instead of at the next sweep.
func (s *Service) RecheckJob(ctx context.Context, tenantID, jobID string) {
	if j, err := s.db.getJob(ctx, tenantID, jobID); err == nil {
		s.sweepJob(ctx, j, s.o.Now())
	}
}

// timeoutCeiling is the longest time limit a job of the kind may have.
func timeoutCeiling(kind string) time.Duration {
	if kind == KindWorkflowRun {
		return workflowMaxTimeout
	}
	return kindMaxTimeout
}
