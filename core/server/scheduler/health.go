package scheduler

import (
	"context"
	"errors"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/audit"
)

// The dead man's switch (X35.7d, SCHEDULER 8, R72-07). It does not run on the scheduler: the core's own sweep compares, for every active
// scheduled job, the newest occurrence that is due (computed by arithmetic) with the runs it has. An occurrence that has no run, or only a
// "missed" row, is late; the lag of a tenant is that of its latest job. Warning after 2 intervals or 5 minutes, failed after 15 minutes
// (whichever is longer for the job). A change of state calls Options.OnHealth, which the server wires to the notification path and /healthz.

// Scheduler health states.
const (
	LagOK      = "ok"
	LagWarning = "scheduler_lag"
	LagFailed  = "scheduler_down"
)

const (
	lagWarnMin = 5 * time.Minute
	lagFailMin = 15 * time.Minute
)

// LagHealth is what a tenant (or the server) is told: the state and the lag, nothing else (no job names).
type LagHealth struct {
	State      string    `json:"state"`
	LagSeconds int64     `json:"lagSeconds"`
	Jobs       int       `json:"jobsLate"`
	Since      time.Time `json:"since,omitempty"`
}

type lagTable struct {
	mu        sync.Mutex
	by        map[string]LagHealth
	scheduled map[string]bool      // tenants that have at least one active scheduled job (what "the whole instance" is measured over)
	since     map[string]time.Time // job id: when the sweep first saw it active; an occurrence before that (a pause, a start of the server) is not lag
}

// LagHealth returns the last computed state of a tenant (ok before the first sweep).
func (s *Service) LagHealth(tenantID string) LagHealth {
	s.lag.mu.Lock()
	defer s.lag.mu.Unlock()
	if h, ok := s.lag.by[tenantID]; ok {
		return h
	}
	return LagHealth{State: LagOK}
}

// LagInstanceWide says whether the clock is late or down for the whole instance: at least one workspace has scheduled jobs and every one of
// them is late or down. This, and nothing narrower, may turn the unauthenticated /healthz status to degraded (R89-03): one workspace's
// condition is read by that workspace on an authenticated route (`lag` of GET /v1/jobs).
func (s *Service) LagInstanceWide() bool {
	s.lag.mu.Lock()
	defer s.lag.mu.Unlock()
	n := 0
	for tn := range s.lag.scheduled {
		n++
		if s.lag.by[tn].State == "" || s.lag.by[tn].State == LagOK {
			return false
		}
	}
	return n > 0
}

// LagOverall is the worst state over all tenants and the largest lag (the /healthz field).
func (s *Service) LagOverall() LagHealth {
	s.lag.mu.Lock()
	defer s.lag.mu.Unlock()
	out := LagHealth{State: LagOK}
	for _, h := range s.lag.by {
		if lagRank(h.State) > lagRank(out.State) {
			out.State, out.Since = h.State, h.Since
		}
		out.LagSeconds = max(out.LagSeconds, h.LagSeconds)
		out.Jobs += h.Jobs
	}
	return out
}

func lagRank(s string) int {
	switch s {
	case LagFailed:
		return 2
	case LagWarning:
		return 1
	}
	return 0
}

// lagPass computes the lag of every tenant from the jobs the sweep just read.
func (s *Service) lagPass(ctx context.Context, jobs []*Job, now time.Time) {
	type acc struct {
		state  string
		lag    time.Duration
		late   int
		active int
	}
	by := map[string]*acc{}
	for _, j := range jobs {
		a := by[j.Tenant]
		if a == nil {
			a = &acc{state: LagOK}
			by[j.Tenant] = a
		}
		if j.State != StateActive || len(j.Schedules) == 0 {
			s.lag.mu.Lock()
			delete(s.lag.since, j.ID)
			s.lag.mu.Unlock()
			continue
		}
		s.lag.mu.Lock()
		if s.lag.since == nil {
			s.lag.since = map[string]time.Time{}
		}
		if _, ok := s.lag.since[j.ID]; !ok {
			s.lag.since[j.ID] = now
		}
		since := s.lag.since[j.ID]
		s.lag.mu.Unlock()
		a.active++
		lag, interval, ok := s.jobLag(ctx, j, now, since)
		if !ok {
			continue
		}
		warn := max(lagWarnMin, 2*interval)
		fail := max(lagFailMin, warn+lagWarnMin)
		st := LagOK
		switch {
		case lag > fail:
			st = LagFailed
		case lag > warn:
			st = LagWarning
		}
		if st != LagOK {
			a.late++
		}
		if lagRank(st) > lagRank(a.state) {
			a.state = st
		}
		a.lag = max(a.lag, lag)
	}
	s.lag.mu.Lock()
	s.lag.scheduled = map[string]bool{}
	s.lag.mu.Unlock()
	for tn, a := range by {
		if a.active > 0 {
			s.lag.mu.Lock()
			s.lag.scheduled[tn] = true
			s.lag.mu.Unlock()
		}
		next := LagHealth{State: a.state, LagSeconds: int64(a.lag / time.Second), Jobs: a.late}
		if a.state == LagOK {
			next.LagSeconds = 0
		}
		s.lag.mu.Lock()
		if s.lag.by == nil {
			s.lag.by = map[string]LagHealth{}
		}
		old := s.lag.by[tn]
		if old.State == "" {
			old.State = LagOK
		}
		next.Since = old.Since
		if old.State != next.State {
			next.Since = now
		}
		s.lag.by[tn] = next
		s.lag.mu.Unlock()
		if old.State != next.State {
			_ = s.recordAudit(ctx, audit.Entry{Action: "scheduler.lag", Target: "scheduler", Tenant: tn, Actor: "scheduler", Outcome: map[bool]string{true: "ok", false: "denied"}[next.State == LagOK],
				Detail: map[string]any{"from": old.State, "to": next.State, "lagSeconds": next.LagSeconds, "jobsLate": next.Jobs}})
			s.log.Warn("scheduler: lag state changed", "tenant", tn, "from", old.State, "to", next.State, "lagSeconds", next.LagSeconds)
		}
		if old.State != next.State && s.o.OnHealth != nil {
			s.o.OnHealth(tn, old.State, next)
		}
	}
}

// jobLag is how late the newest due occurrence of the job is: zero when it has a real run (or is not yet due after the grace of the
// provider), the time since it was due when it has none or only a missed row.
func (s *Service) jobLag(ctx context.Context, j *Job, now, since time.Time) (lag, interval time.Duration, ok bool) {
	var occ time.Time
	var cs *Compiled
	for _, sc := range j.Schedules {
		c, err := Compile(sc)
		if err != nil {
			continue
		}
		if o, found := c.Prev(now); found && o.After(occ) {
			occ, cs = o, c
		}
	}
	if cs == nil || occ.Before(j.CreatedAt) || occ.Before(since) {
		return 0, 0, false
	}
	interval = time.Hour
	if n, found := cs.Next(occ); found {
		interval = n.Sub(occ)
	}
	have := func(at time.Time) (bool, bool) { // received, readable
		r, err := s.db.getRunByKey(ctx, j.Tenant, SchedKey(j.Tenant, j.ID, at))
		if err == nil {
			return r.State != RunMissed && r.TriggerSource != SourceCatchUp, true
		}
		return false, errors.Is(err, ErrNotFound)
	}
	got, readable := have(occ)
	if !readable {
		return 0, 0, false
	}
	if got {
		return 0, interval, true
	}
	// the clock is late for this occurrence; the lag starts at the oldest occurrence in the unbroken row of those it did not deliver
	first := occ
	for i := 0; i < 64; i++ {
		p, found := cs.Prev(first.Add(-time.Nanosecond))
		if !found || p.Before(j.CreatedAt) || p.Before(since) {
			break
		}
		if got, readable := have(p); got || !readable {
			break
		}
		first = p
	}
	return max(now.Sub(first), 0), interval, true
}

// Metrics are the counters of a tenant since the server started, and its lag now: scheduler.runs_failed, scheduler.runs_denied,
// scheduler.occurrences_missed and scheduler.lag_seconds (SCHEDULER 8). Counts only; no job name, no id.
type Metrics struct {
	RunsFailed        int64 `json:"runsFailed"`
	RunsDenied        int64 `json:"runsDenied"`
	OccurrencesMissed int64 `json:"occurrencesMissed"`
	LagSeconds        int64 `json:"lagSeconds"`
}

type counters struct {
	mu sync.Mutex
	by map[string]*Metrics
}

func (c *counters) add(tenantID string, f func(*Metrics)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.by == nil {
		c.by = map[string]*Metrics{}
	}
	m := c.by[tenantID]
	if m == nil {
		m = &Metrics{}
		c.by[tenantID] = m
	}
	f(m)
}

// Metrics returns the counters of a tenant.
func (s *Service) Metrics(tenantID string) Metrics {
	s.met.mu.Lock()
	var m Metrics
	if x := s.met.by[tenantID]; x != nil {
		m = *x
	}
	s.met.mu.Unlock()
	m.LagSeconds = s.LagHealth(tenantID).LagSeconds
	return m
}

// RecheckTenant runs the authority check for every job of the tenant that has a run executing: the hook of the identity module, which says
// "something of this workspace ended" without naming the job.
func (s *Service) RecheckTenant(ctx context.Context, tenantID string) {
	jobs, err := s.db.allJobs(ctx)
	if err != nil {
		return
	}
	now := s.o.Now()
	for _, j := range jobs {
		if j.Tenant == tenantID && s.hasRunning(j) {
			s.sweepJob(ctx, j, now)
		}
	}
}
