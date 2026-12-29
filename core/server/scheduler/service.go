// Package scheduler is the core of unattended work (X35.2, ADR 0009, docs/SCHEDULER.md): jobs, schedules, runs, the signed trigger
// endpoint and the checks around them. The core owns jobs, authorization and runs; an implementation (provider) owns only the clock and
// is told ids and schedules, never parameters or identities. Every entry (clock, manual, API) goes through the same checks. Run policy
// (retry, concurrency, missed run enumeration, history, sweeper) is X35.2c; until then a run that passes the checks is handed to the
// Executor, whose default leaves it queued.
package scheduler

import (
	"context"
	"log/slog"
	"math/rand"
	"net/netip"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/tenant"
)

// Configuration keys (registered in cmd/nebula/wire_scheduler.go).
const (
	KeyTriggerSources      = "scheduler.trigger_sources"
	KeyTriggerMaxInFlight  = "scheduler.trigger_max_in_flight"
	KeyAddrFailures        = "scheduler.trigger_failures_per_minute"
	KeyAddrBlockSec        = "scheduler.trigger_block_seconds"
	KeyMinIntervalSec      = "scheduler.min_interval_sec"
	KeyMaxJobs             = "scheduler.max_jobs"
	KeyCatchUpWindow       = "scheduler.catch_up_window"
	KeyManualPerJobHour    = "scheduler.manual_runs_per_job_hour"
	KeyManualPerPersonHour = "scheduler.manual_runs_per_person_hour"
	KeyIdentityRunsHour    = "scheduler.identity_runs_per_hour"
	KeyKeyOverlap          = "scheduler.trigger_key_overlap"
	KeyReplayPerMinute     = "scheduler.trigger_replays_per_minute"
	KeyProvider            = "scheduler.provider"
	KeyMaxConcurrent       = "scheduler.max_concurrent_runs"
	KeyGlobalConcurrent    = "scheduler.max_concurrent_runs_global"
	KeyRetryBaseSec        = "scheduler.retry_base_seconds"
	KeyRetryCapSec         = "scheduler.retry_cap_seconds"
	KeyHistoryDays         = "scheduler.history_days"
	KeyHistoryMaxPerJob    = "scheduler.history_max_per_job"
	KeyMissedGraceSec      = "scheduler.missed_grace_seconds"
	KeyCatchUpMax          = "scheduler.catch_up_max"
	KeyPauseMaxDays        = "scheduler.pause_max_days"
	KeyEnabled             = "scheduler.enabled"
	KeySyncMinInterval     = "scheduler.sync_min_interval"
	KeySweepEvery          = "scheduler.sweep_interval"
	KeyTrustedProxies      = "auth.trusted_proxies"
)

// Limits are the ceilings the service reads per call (the configuration is hot) and the level tightens (SCHEDULER 11, C19 to C22).
type Limits struct {
	MinIntervalSec      int64
	MaxJobs             int
	CatchUpWindow       time.Duration
	TriggerMaxInFlight  int64
	AddrFailuresPerMin  int
	AddrBlock           time.Duration
	ManualPerJobHour    int
	ManualPerPersonHour int
	IdentityRunsPerHour int // hourly run budget of one identity; scheduled runs keep half
	KeyOverlap          time.Duration
	ReplayPerMinute     int // sends of one occurrence (or one refused envelope) a minute, counted per run key, never against the key
	// run policy (X35.2c)
	MaxConcurrentRuns    int           // runs executing at once for one tenant (fair queue beyond it)
	GlobalConcurrentRuns int           // runs executing at once on this server
	RetryMaxCeiling      int           // the most `retry.max` a job may ask for
	RetryBase, RetryCap  time.Duration // backoff: base x 2^(attempt-1) with full jitter, at most cap
	HistoryDays          int           // finished runs are kept this long
	HistoryMaxPerJob     int           // and at most this many per job
	MissedGrace          time.Duration // an occurrence is "missed" only this long after it was due (the provider may still deliver it)
	CatchUpMax           int           // runs of a catch_up policy at most
	PauseMax             time.Duration // longest pause of a job
	SyncMinInterval      time.Duration // at most one Sync per tenant per this long (a burst of edits is one call)
	SweepEvery           time.Duration
}

// DefaultLimits are the `standard` column of SCHEDULER 11 and the numbers of SCHEDULER 5 and 8.
func DefaultLimits() Limits {
	return Limits{MinIntervalSec: 60, MaxJobs: 200, CatchUpWindow: time.Hour, TriggerMaxInFlight: 64, AddrFailuresPerMin: 30, AddrBlock: 10 * time.Minute,
		ManualPerJobHour: 6, ManualPerPersonHour: 20, IdentityRunsPerHour: 120, KeyOverlap: 24 * time.Hour, ReplayPerMinute: 10,
		MaxConcurrentRuns: 10, GlobalConcurrentRuns: 32, RetryMaxCeiling: 5, RetryBase: 30 * time.Second, RetryCap: 15 * time.Minute, HistoryDays: 30, HistoryMaxPerJob: 1000,
		MissedGrace: 2 * time.Minute, CatchUpMax: 3, PauseMax: 30 * 24 * time.Hour, SweepEvery: time.Minute, SyncMinInterval: 10 * time.Second}
}

// levelFloor tightens the limits to the level (never loosens: the configured value is the standard column).
func levelFloor(l Limits, level string) Limits {
	switch level {
	case "strict":
		l.MinIntervalSec = max(l.MinIntervalSec, 300)
		l.MaxJobs = min(l.MaxJobs, 100)
		l.CatchUpWindow = min(l.CatchUpWindow, 15*time.Minute)
		l.ManualPerJobHour = min(l.ManualPerJobHour, 4)
		l.ManualPerPersonHour = min(l.ManualPerPersonHour, 10)
		l.MaxConcurrentRuns, l.RetryMaxCeiling, l.HistoryDays = min(l.MaxConcurrentRuns, 5), min(l.RetryMaxCeiling, 3), min(l.HistoryDays, 14)
		l.CatchUpMax, l.PauseMax = min(l.CatchUpMax, 1), min(l.PauseMax, 7*24*time.Hour)
	case "hardened":
		l.MinIntervalSec = max(l.MinIntervalSec, 900)
		l.MaxJobs = min(l.MaxJobs, 50)
		l.CatchUpWindow = 0
		l.ManualPerJobHour = min(l.ManualPerJobHour, 2)
		l.ManualPerPersonHour = min(l.ManualPerPersonHour, 5)
		l.MaxConcurrentRuns, l.RetryMaxCeiling, l.HistoryDays = min(l.MaxConcurrentRuns, 3), min(l.RetryMaxCeiling, 2), min(l.HistoryDays, 7)
		l.CatchUpMax, l.PauseMax = 0, min(l.PauseMax, 24*time.Hour)
	}
	return l
}

// LevelLifetime is SECURITY-LEVELS C14 for job approvals and bindings: 1 year, 90, 30 and 7 days.
var LevelLifetime = map[string]time.Duration{
	"open": 365 * 24 * time.Hour, "standard": 90 * 24 * time.Hour, "strict": 30 * 24 * time.Hour, "hardened": 7 * 24 * time.Hour,
}

// Auditor records audit entries. A nil auditor makes every state change fail closed.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Secrets is the vault. Trigger keys are stored under the key's tenant, never in the scheduler's database.
type Secrets interface {
	Put(ctx context.Context, name string, values map[string]string) error
	Get(ctx context.Context, name string) (map[string]string, error)
	Delete(ctx context.Context, name string) error
}

// PrincipalResolver returns the current rights of a person (a job's author and approver are checked live at every trigger).
type PrincipalResolver interface {
	Resolve(ctx context.Context, tenantID, userID string) (p tenant.Principal, ok bool, err error)
}

// Workflows is what a workflow.run job needs from the workflow store.
type Workflows interface {
	// ScheduleTarget validates the parameters against the workflow's schema and returns the stored definition hash. A missing workflow
	// is ErrNotFound; any other error is shown to the person as the reason.
	ScheduleTarget(ctx context.Context, tenantID, workflowID string, params map[string]any) (hash string, err error)
}

// WorkflowRuntime is an optional part of Workflows: the longest the workflow may run (its own run.maxRuntimeMs, capped by the operator).
// A Workflows that has it makes the job time limit follow the workflow (R84-01); without it the generic default stays.
type WorkflowRuntime interface {
	ScheduleRuntime(ctx context.Context, tenantID, workflowID string) (time.Duration, error)
}

// Options configure the service.
type Options struct {
	Authz      *authz.Engine
	Audit      Auditor
	Secrets    Secrets
	Principals PrincipalResolver
	Workflows  Workflows
	// Reports gives a report.run job the content hash of its report and the live read right of its author (X35.6a). Nil: such jobs cannot be created.
	Reports ReportTargets
	// WorkflowRunner runs the kind workflow.run (X41.5). Nil: such jobs have no handler and pause as kind_missing.
	WorkflowRunner WorkflowRunner
	// Identities binds jobs of the identity kinds to a service identity and mints their run principals (X35.3d). Nil: such jobs cannot be approved.
	Identities JobIdentities
	// Handlers run the kinds. `heartbeat` is built in; every other kind needs a handler here, and a job whose kind has none is paused as
	// kind_missing (SCHEDULER 6). Extension contributed kinds as workflow templates come with X35.2d and X41.5.
	Handlers map[string]Handler
	// ManualDispatch turns the background dispatcher and sweeper off: the caller drives them with Dispatch and Sweep (tests).
	ManualDispatch bool
	// Rand returns a number in [0,1) for the retry jitter. Nil means math/rand.
	Rand   func() float64
	Redact *redact.Engine
	Limits func(ctx context.Context, tenantID string) Limits
	// Enabled says whether the scheduler is on for a tenant (config scheduler.enabled). Nil means on. While off, scheduled runs are skipped
	// with reason scheduler_off, the clock gets an empty set, and a manual run still works.
	Enabled func(ctx context.Context, tenantID string) bool
	// Level returns the security level of the tenant. Nil means standard until X37.2 lands.
	Level func(ctx context.Context, tenantID string) string
	// StepUp reports whether the caller confirmed their identity again recently (X37 step-up). Nil means never: approving a job and
	// rotating a trigger key then fail closed at standard and above.
	StepUp func(ctx context.Context, p tenant.Principal) bool
	// Provider returns the id of the tenant's active scheduler implementation and whether a switch is in progress; a trigger signed by
	// the key of another provider is refused. The server wiring always sets it (config scheduler.provider); nil accepts any provider and
	// is for tests only.
	Provider func(ctx context.Context, tenantID string) (id string, switching bool)
	// TriggerSources are the address ranges of the operator's providers (scheduler.trigger_sources): exempt from the failure penalty,
	// not from the signature or the global bound. TrustedProxies is auth.trusted_proxies.
	TriggerSources func() []netip.Prefix
	TrustedProxies func() []netip.Prefix
	Log            *slog.Logger
	Now            func() time.Time
	// OnHealth is called when the lag state of a tenant changes (ok, scheduler_lag, scheduler_down), from the core sweep, not from any provider
	// (X35.7d). The server wires it to the notification path and the /healthz field. It must not block.
	OnHealth func(tenantID, from string, now LagHealth)
}

// Service is the scheduler core.
type Service struct {
	o        Options
	db       *db
	log      *slog.Logger
	agg      *aggregator
	addr     *addrLimiter
	keys     *keyLimiter
	replay   *keyLimiter
	warned   sync.Once
	manualMu sync.Mutex // count and insert of manual runs are one step (R76-03)
	eng      engine
	sync     syncState
	prov     Provider
	provMu   sync.Mutex
	keyMu    sync.Mutex
	infl     inflight
	holdFor  time.Duration
	slow     inflight // requests held by the unattributed failure delay (R77-03)
	mu       sync.Mutex
	done     chan struct{}
	wg       sync.WaitGroup
	// replays counts replays per key per hour for the replay alarm (more than 20 an hour raises a health warning).
	replayMu sync.Mutex
	replays  map[string]*replayCount
	lag      lagTable
	met      counters
}

type replayCount struct {
	hour int64
	n    int
}

// Open opens <dir>/scheduler.db (memory for an empty dir) and starts the audit flusher.
func Open(dir string, o Options) (*Service, error) {
	d, err := openDB(dir)
	if err != nil {
		return nil, err
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Limits == nil {
		o.Limits = func(context.Context, string) Limits { return DefaultLimits() }
	}
	if o.Rand == nil {
		o.Rand = rand.Float64
	}
	if o.Handlers == nil {
		o.Handlers = map[string]Handler{}
	}
	if _, ok := o.Handlers[KindHeartbeat]; !ok {
		o.Handlers[KindHeartbeat] = HandlerFunc(func(context.Context, *Job, *Run) (any, error) { return map[string]any{"ok": true}, nil })
	}
	if _, ok := o.Handlers[KindWorkflowRun]; !ok && o.WorkflowRunner != nil {
		o.Handlers[KindWorkflowRun] = workflowHandler{o.WorkflowRunner}
	}
	if o.Redact == nil {
		o.Redact = redact.Default()
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	s := &Service{o: o, db: d, log: o.Log, agg: newAggregator(), addr: newAddrLimiter(), keys: newKeyLimiter(), replay: newKeyLimiter(), done: make(chan struct{}), replays: map[string]*replayCount{}, holdFor: UnattributedFailureDelay}
	s.eng.init()
	s.sync.init()
	s.startEngine()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-s.done:
				return
			case <-t.C:
				s.FlushAudit(false)
			}
		}
	}()
	return s, nil
}

// Close stops the flusher, writes the pending aggregated rows and closes the database.
func (s *Service) Close() error {
	s.mu.Lock()
	select {
	case <-s.done:
	default:
		close(s.done)
	}
	s.mu.Unlock()
	s.wg.Wait()
	if p := s.provider(); p != nil {
		_ = p.Close(context.Background())
	}
	s.eng.mu.Lock()
	s.eng.closed = true
	for _, c := range s.eng.running {
		c.cancel()
	}
	s.eng.mu.Unlock()
	s.eng.wg.Wait()
	s.flushSummaries(true)
	s.FlushAudit(true)
	return s.db.Close()
}

func (s *Service) level(ctx context.Context, tenantID string) string {
	if s.o.Level != nil {
		if l := s.o.Level(ctx, tenantID); LevelLifetime[l] > 0 {
			return l
		}
	}
	return "standard"
}

func (s *Service) limits(ctx context.Context, tenantID string) Limits {
	return levelFloor(s.o.Limits(ctx, tenantID), s.level(ctx, tenantID))
}
