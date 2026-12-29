package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"net/netip"
	"time"

	"nebula.dev/nebula/core/server/auth"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/scheduler"
	"nebula.dev/nebula/core/server/scheduler/builtin"
	"nebula.dev/nebula/core/server/svcid"
	"nebula.dev/nebula/core/server/tenant"
	"nebula.dev/nebula/core/server/workflow"
)

// Scheduler core (X35.2a, X35.2b; docs/SCHEDULER.md, ADR 0009). Jobs, schedules, the signed trigger endpoint and the manual run. The
// file name sorts after wire_workflow and wire_vault: the module needs the authorization engine, the audit log, the vault and the
// workflow store. No scheduler implementation ships yet (X35.4a), so nothing triggers by itself; run policy is X35.2c.
func init() {
	i64 := func(v int64) *int64 { return &v }
	ik := func(name, env string, def, lo, hi int64, desc string) config.Key {
		return config.Key{Name: name, Type: config.Int, Default: def, Min: i64(lo), Max: i64(hi), Hot: true, Env: env, Description: desc}
	}
	tik := func(name, env string, def, lo, hi int64, bound, desc string) config.Key {
		k := ik(name, env, def, lo, hi, desc)
		k.Tenant, k.TenantBound = true, bound
		return k
	}
	config.Default.Register(
		config.Key{Name: scheduler.KeyTriggerSources, Type: config.List, Hot: true, Env: "NEBULA_SCHEDULER_TRIGGER_SOURCES",
			Description: "Address ranges (CIDR or single addresses) the scheduler providers call the trigger endpoint from, for example the egress ranges of a cloud scheduler. A request from a listed range is exempt from the failure penalty of the trigger endpoint, but never from the signature check or the global bound. Empty (default): no range is exempt."},
		config.Key{Name: scheduler.KeyTrustedProxies, Type: config.List, Hot: true, Env: "NEBULA_AUTH_TRUSTED_PROXIES",
			Description: "Addresses and ranges of reverse proxies whose forwarded client address (X-Forwarded-For, read from the right) is believed. Used by the trigger endpoint's per address limits. Empty (default): the header is never read and the peer address counts."},
		ik(scheduler.KeyTriggerMaxInFlight, "NEBULA_SCHEDULER_TRIGGER_MAX_IN_FLIGHT", 64, 1, 100000, "Scheduler trigger requests handled at once on this server, before any signature is checked; more get 429."),
		ik(scheduler.KeyAddrFailures, "NEBULA_SCHEDULER_TRIGGER_FAILURES_PER_MINUTE", 30, 1, 100000, "Failed trigger verifications (bad signature, unknown key id, malformed body) one source address may cause per minute before it is refused. Valid requests are never counted. IPv6 counts per /64."),
		ik(scheduler.KeyAddrBlockSec, "NEBULA_SCHEDULER_TRIGGER_BLOCK_SECONDS", 600, 1, 86400, "Seconds a source address stays refused after it exceeded the failure limit of the trigger endpoint."),
		tik(scheduler.KeyMinIntervalSec, "NEBULA_SCHEDULER_MIN_INTERVAL_SECONDS", 60, 1, 86400, "min", "Smallest gap in seconds between two occurrences of a job. The security level raises it (strict 300, hardened 900). A tenant may raise it for itself, never lower it."),
		tik(scheduler.KeyMaxJobs, "NEBULA_SCHEDULER_MAX_JOBS", 200, 1, 100000, "max", "Scheduled jobs one workspace may have. The security level lowers it (strict 100, hardened 50). A tenant may lower it for itself, never raise it."),
		config.Key{Name: scheduler.KeyCatchUpWindow, Type: config.Duration, Default: time.Hour, Hot: true, Env: "NEBULA_SCHEDULER_CATCH_UP_WINDOW", Min: i64(0), Max: i64(86400),
			Description: "How far back an occurrence may be and still be accepted from a trigger (never less than 10 minutes). The security level shortens it (strict 15 minutes, hardened none)."},
		ik(scheduler.KeyManualPerJobHour, "NEBULA_SCHEDULER_MANUAL_RUNS_PER_JOB_HOUR", 6, 1, 1000, "Runs started by hand or by API for one job in an hour."),
		ik(scheduler.KeyManualPerPersonHour, "NEBULA_SCHEDULER_MANUAL_RUNS_PER_PERSON_HOUR", 20, 1, 10000, "Runs one person may start by hand or by API in an hour."),
		ik(scheduler.KeyIdentityRunsHour, "NEBULA_SCHEDULER_IDENTITY_RUNS_PER_HOUR", 120, 2, 1000000, "Runs one service identity may have in an hour; manual runs may use at most half of it, the rest is kept for scheduled runs."),
		config.Key{Name: scheduler.KeyProvider, Type: config.String, Default: "nebula.scheduler.builtin", Hot: true, Env: "NEBULA_SCHEDULER_PROVIDER",
			Description: "Id of the active scheduler implementation. A trigger signed by the key of another provider is refused. Changing it moves the clock; the switch protocol with step-up is X35.2d."},
		ik(scheduler.KeyReplayPerMinute, "NEBULA_SCHEDULER_TRIGGER_REPLAYS_PER_MINUTE", 10, 1, 1000, "How often one occurrence (one run key) may be sent again per minute, and one refused envelope may be sent again; counted per run key, never against the signing key's budget."),
		tik(scheduler.KeyMaxConcurrent, "NEBULA_SCHEDULER_MAX_CONCURRENT_RUNS", 10, 1, 1000, "max", "Runs of one workspace executing at once; more wait in a fair queue. The security level lowers it (strict 5, hardened 3). A tenant may lower it for itself, never raise it."),
		ik(scheduler.KeyGlobalConcurrent, "NEBULA_SCHEDULER_MAX_CONCURRENT_RUNS_GLOBAL", 32, 1, 10000, "Runs executing at once on this server, over all workspaces."),
		ik(scheduler.KeyRetryBaseSec, "NEBULA_SCHEDULER_RETRY_BASE_SECONDS", 30, 1, 3600, "Base of the retry delay of a failed run: base x 2 to the attempt, with full jitter, at most the cap."),
		ik(scheduler.KeyRetryCapSec, "NEBULA_SCHEDULER_RETRY_CAP_SECONDS", 900, 1, 86400, "Longest delay between two attempts of a run."),
		tik(scheduler.KeyHistoryDays, "NEBULA_SCHEDULER_HISTORY_DAYS", 30, 1, 3650, "max", "Days finished runs are kept. The security level shortens it (strict 14, hardened 7). A tenant may shorten it for itself, never extend it."),
		ik(scheduler.KeyHistoryMaxPerJob, "NEBULA_SCHEDULER_HISTORY_MAX_PER_JOB", 1000, 10, 1000000, "Finished runs kept per job; the oldest are removed first."),
		ik(scheduler.KeyMissedGraceSec, "NEBULA_SCHEDULER_MISSED_GRACE_SECONDS", 120, 10, 86400, "How long after its time an occurrence must be unseen before it counts as missed (the provider may still deliver it)."),
		ik(scheduler.KeyCatchUpMax, "NEBULA_SCHEDULER_CATCH_UP_MAX", 3, 0, 100, "Most missed occurrences a job with the catch_up policy runs after a gap. The security level lowers it (strict 1, hardened 0)."),
		ik(scheduler.KeyPauseMaxDays, "NEBULA_SCHEDULER_PAUSE_MAX_DAYS", 30, 1, 365, "Longest pause of a job. The security level shortens it (strict 7 days, hardened 24 hours)."),
		config.Key{Name: scheduler.KeySweepEvery, Type: config.Duration, Default: time.Minute, Hot: true, Env: "NEBULA_SCHEDULER_SWEEP_INTERVAL", Min: i64(5), Max: i64(3600),
			Description: "How often the scheduler checks lifetimes, authority, missed occurrences and history retention."},
		config.Key{Name: scheduler.KeyEnabled, Type: config.Bool, Default: true, Hot: true, Tenant: true, Env: "NEBULA_SCHEDULER_ENABLED",
			Description: "Whether scheduled jobs run. When off, jobs stay stored and active but their occurrences are skipped (reason scheduler_off) and the clock gets an empty set; a person with execute can still run a job by hand. A tenant may turn it off for itself."},
		config.Key{Name: scheduler.KeySyncMinInterval, Type: config.Duration, Default: 10 * time.Second, Hot: true, Env: "NEBULA_SCHEDULER_SYNC_MIN_INTERVAL", Min: i64(1), Max: i64(3600),
			Description: "At most one full Sync of the schedule set per workspace and provider per this long; a burst of edits becomes one call with the latest set."},
		config.Key{Name: scheduler.KeyKeyOverlap, Type: config.Duration, Default: 24 * time.Hour, Hot: true, Env: "NEBULA_SCHEDULER_TRIGGER_KEY_OVERLAP", Min: i64(60), Max: i64(604800),
			Description: "How long a rotated trigger key keeps working next to its replacement, so a cloud scheduler can be updated without a gap."},
	)
	RegisterServeModule(ServeModule{Name: "scheduler", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			if env.Services == nil || env.Services.Authz == nil || env.Services.Secrets == nil {
				env.Log.Warn("scheduler: the authorization engine or the vault is off, so the scheduler is not served")
				return httpapi.Module{}, nil, nil
			}
			cf := env.Config
			o := scheduler.Options{Authz: env.Services.Authz, Audit: strictAudit{env.Services}, Secrets: env.Services.Secrets, Log: env.Log}
			if cf != nil {
				o.Limits = func(ctx context.Context, tenantID string) scheduler.Limits {
					v := cf.For(ctx)
					l := scheduler.DefaultLimits()
					l.MinIntervalSec = v.Int(scheduler.KeyMinIntervalSec)
					l.MaxJobs = int(v.Int(scheduler.KeyMaxJobs))
					l.CatchUpWindow = v.Duration(scheduler.KeyCatchUpWindow)
					l.TriggerMaxInFlight = cf.Int(scheduler.KeyTriggerMaxInFlight)
					l.AddrFailuresPerMin = int(cf.Int(scheduler.KeyAddrFailures))
					l.AddrBlock = time.Duration(cf.Int(scheduler.KeyAddrBlockSec)) * time.Second
					l.ManualPerJobHour = int(cf.Int(scheduler.KeyManualPerJobHour))
					l.ManualPerPersonHour = int(cf.Int(scheduler.KeyManualPerPersonHour))
					l.IdentityRunsPerHour = int(cf.Int(scheduler.KeyIdentityRunsHour))
					l.KeyOverlap = cf.Duration(scheduler.KeyKeyOverlap)
					l.ReplayPerMinute = int(cf.Int(scheduler.KeyReplayPerMinute))
					l.MaxConcurrentRuns = int(v.Int(scheduler.KeyMaxConcurrent))
					l.GlobalConcurrentRuns = int(cf.Int(scheduler.KeyGlobalConcurrent))
					l.RetryBase = time.Duration(cf.Int(scheduler.KeyRetryBaseSec)) * time.Second
					l.RetryCap = time.Duration(cf.Int(scheduler.KeyRetryCapSec)) * time.Second
					l.HistoryDays = int(v.Int(scheduler.KeyHistoryDays))
					l.HistoryMaxPerJob = int(cf.Int(scheduler.KeyHistoryMaxPerJob))
					l.MissedGrace = time.Duration(cf.Int(scheduler.KeyMissedGraceSec)) * time.Second
					l.CatchUpMax = int(cf.Int(scheduler.KeyCatchUpMax))
					l.PauseMax = time.Duration(cf.Int(scheduler.KeyPauseMaxDays)) * 24 * time.Hour
					l.SweepEvery = cf.Duration(scheduler.KeySweepEvery)
					l.SyncMinInterval = cf.Duration(scheduler.KeySyncMinInterval)
					return l
				}
				// a list that does not parse is read as empty (no range is exempt, no proxy is trusted): the safe direction for both
				o.TriggerSources = func() []netip.Prefix { p, _ := svcid.ParseTrusted(cf.List(scheduler.KeyTriggerSources)); return p }
				o.TrustedProxies = func() []netip.Prefix { p, _ := svcid.ParseTrusted(cf.List(scheduler.KeyTrustedProxies)); return p }
				// the key of a provider that is not the active one is refused (R76-04); the switch itself is X35.2d
				o.Provider = func(context.Context, string) (string, bool) { return cf.String(scheduler.KeyProvider), false }
				o.Enabled = schedulerOn(cf)
			} else {
				o.Provider = func(context.Context, string) (string, bool) { return "nebula.scheduler.builtin", false }
			}
			// Development and test servers have no step-up and no security level yet: they run as `open` so the admin session of a
			// fixture can rotate a key. Every other server uses the interim level every other module reads (`serviceidentity.level`, default
			// `standard`, X37.2): the identity, the group approval and the job approval then agree, so an operator who set `open` gets a group whose
			// job can be approved, and at `standard` or above all of them fail closed together, up front (X25.p16-1). The level can only be
			// ratcheted stricter, so reading it here widens nothing.
			switch {
			case env.Dev || (cf != nil && (cf.Bool("server.dev") || cf.Bool("testmode.enabled"))):
				o.Level = func(context.Context, string) string { return "open" }
			case cf != nil:
				lvl := cf.String("serviceidentity.level")
				o.Level = func(context.Context, string) string { return lvl }
			}
			if env.Services.Identity != nil {
				o.Principals = schedulerPrincipals{env.Services.Identity}
			}
			o.OnHealth = schedulerLagSignal(func() lagSignaler {
				if currentNotify == nil {
					return nil
				}
				return currentNotify
			})
			wt := &workflowTargets{svc: currentWorkflow}
			o.Workflows = wt
			if currentWorkflow != nil {
				o.WorkflowRunner = wt // the kind workflow.run exists only where workflows are served; otherwise such jobs pause as kind_missing
			}
			if currentAlerting != nil { // the kind alert.evaluate: one evaluation of a rule group (X34.2e)
				if o.Handlers == nil {
					o.Handlers = map[string]scheduler.Handler{}
				}
				o.Handlers[scheduler.KindAlertEvaluate] = currentAlerting.Handler()
			}
			if currentReports != nil { // the kind report.run: the content hash of the report is part of the job hash, the handler writes the artifact (X35.6a)
				o.Reports = currentReports
				if o.Handlers == nil {
					o.Handlers = map[string]scheduler.Handler{}
				}
				o.Handlers[scheduler.KindReportRun] = currentReports.Handler()
			}
			if currentSvcid != nil {
				o.Identities = svcidJobs{currentSvcid} // jobs of the identity kinds take their run principal from a binding (X35.3d)
			}
			svc, err := scheduler.Open(env.DBDir, o)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			if wf := currentWorkflow; wf != nil {
				o.Workflows.(*workflowTargets).svc = wf
			}
			// the built in clock (X35.4a); another provider id in `scheduler.provider` means a provider extension owns the clock instead
			if !noEffects(cf) && (cf == nil || cf.String(scheduler.KeyProvider) == builtin.ID) {
				clock, err := builtin.New(env.DBDir, nil, env.Log)
				if err != nil {
					_ = svc.Close()
					return httpapi.Module{}, nil, err
				}
				svc.UseProvider(clock)
			}
			currentScheduler = svc
			return svc.Module(), svc, nil
		}
	}})
}

// currentScheduler is the scheduler service (built after the identity module, which reads it when a job binding needs its hash); nil when not served.
var currentScheduler *scheduler.Service

// currentWorkflow is the workflow service built by wire_workflow.go (which sorts first); nil when workflows are not served.
var currentWorkflow *workflow.Service

type schedulerPrincipals struct{ s *auth.Service }

func (r schedulerPrincipals) Resolve(ctx context.Context, tenantID, userID string) (tenant.Principal, bool, error) {
	return r.s.CurrentPrincipal(ctx, tenantID, userID)
}

// workflowTargets adapts the workflow service to what the scheduler asks of it.
type workflowTargets struct{ svc *workflow.Service }

func (w *workflowTargets) ScheduleTarget(ctx context.Context, tenantID, id string, params map[string]any) (string, error) {
	if w.svc == nil {
		return "", errors.New("workflows are not served")
	}
	h, err := w.svc.ScheduleTarget(ctx, tenantID, id, params)
	if errors.Is(err, workflow.ErrNotFound) {
		return "", scheduler.ErrNotFound
	}
	return h, err
}

// Start, Wait and Cancel are the workflow.run kind (X41.5): they map the workflow module's refusals to the scheduler's own error type.
func (w *workflowTargets) Start(ctx context.Context, r scheduler.WorkflowStart) (scheduler.WorkflowRef, error) {
	if w.svc == nil {
		return scheduler.WorkflowRef{}, &scheduler.RunnerError{Code: "unavailable", Message: "workflows are not served", Retry: true}
	}
	run, err := w.svc.StartScheduled(ctx, workflow.ScheduledStart{Tenant: r.Tenant, Workflow: r.Workflow, Hash: r.Hash, Params: r.Params, Job: r.Job, JobRun: r.JobRun, Key: r.Key})
	if err != nil {
		var se *workflow.ScheduledError
		if errors.As(err, &se) {
			return scheduler.WorkflowRef{}, &scheduler.RunnerError{Code: se.Code, Message: se.Message, Retry: se.Retry}
		}
		return scheduler.WorkflowRef{}, &scheduler.RunnerError{Code: "unavailable", Message: "the workflow run could not be started", Retry: true}
	}
	// whether the workflow only reads decides if a stopped run may be started again; when it cannot be told, it counts as having effects
	info, ierr := w.svc.ScheduledInfo(ctx, r.Tenant, run.ID)
	return scheduler.WorkflowRef{ID: run.ID, ReadOnly: ierr == nil && info.ReadOnly}, nil
}

func (w *workflowTargets) Wait(ctx context.Context, tenantID, runID string) (scheduler.WorkflowOutcome, error) {
	v, err := w.svc.WaitScheduled(ctx, tenantID, runID)
	if err != nil {
		return scheduler.WorkflowOutcome{}, err
	}
	return scheduler.WorkflowOutcome{RunID: v.ID, Workflow: v.Workflow, Version: v.Version, State: v.State, ErrorClass: v.ErrorClass, ErrorCode: v.ErrorCode, ReadOnly: v.ReadOnly}, nil
}

func (w *workflowTargets) Cancel(tenantID, runID string) { w.svc.CancelScheduled(tenantID, runID) }

// ScheduleRuntime lets the job time limit follow the run limit of its workflow (R84-01).
func (w *workflowTargets) ScheduleRuntime(ctx context.Context, tenantID, id string) (time.Duration, error) {
	if w.svc == nil {
		return 0, errors.New("workflows are not served")
	}
	return w.svc.ScheduleRuntime(ctx, tenantID, id)
}

// schedulerOn is scheduler.enabled, forced off while effects are off (R92-06).
func schedulerOn(cf *config.Config) func(context.Context, string) bool {
	return func(ctx context.Context, _ string) bool {
		return !noEffects(cf) && cf.For(ctx).Bool(scheduler.KeyEnabled)
	}
}
