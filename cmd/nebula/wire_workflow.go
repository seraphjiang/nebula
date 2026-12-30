package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"time"

	"nebula.dev/nebula/core/server/auth"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/query"
	"nebula.dev/nebula/core/server/tenant"
	"nebula.dev/nebula/core/server/workflow"
)

// Workflow control plane (X41.2a, docs/WORKFLOWS.md, ADR 0006). The file name sorts after wire_authz and wire_vault on purpose: the
// module needs the authorization engine, the audit log and the datasource service. Steps run in the isolated in process executor; the
// separate process executor is X41.2b. Query steps go through datasource.Service.Query as the run's principal.
func init() {
	i64 := func(v int64) *int64 { return &v }
	ik := func(name, env string, def, lo, hi int64, desc string) config.Key {
		return config.Key{Name: name, Type: config.Int, Default: def, Min: i64(lo), Max: i64(hi), Hot: true, Env: env, Description: desc}
	}
	config.Default.Register(
		config.Key{Name: workflow.KeyEnabled, Type: config.Bool, Default: true, Hot: true, Env: "NEBULA_WORKFLOW_ENABLED",
			Description: "Whether workflows can be started. Off refuses every start with a plain message; stored definitions and past runs stay readable."},
		ik(workflow.KeyMaxConcurrent, "NEBULA_WORKFLOW_MAX_CONCURRENT_RUNS", 16, 1, 1024, "Workflow runs executing at once on this server; more wait in the queue."),
		ik(workflow.KeyMaxPerTenant, "NEBULA_WORKFLOW_MAX_CONCURRENT_RUNS_PER_TENANT", 8, 1, 1024, "Workflow runs executing at once for one workspace."),
		ik(workflow.KeyMaxPerStarter, "NEBULA_WORKFLOW_MAX_CONCURRENT_RUNS_PER_PERSON", 4, 1, 1024, "Workflow runs executing at once for one person or token."),
		ik(workflow.KeyMaxQueued, "NEBULA_WORKFLOW_MAX_QUEUED_RUNS_PER_TENANT", 50, 0, 100000, "Workflow runs one workspace may have waiting; a start beyond it is refused."),
		ik(workflow.KeyQueueTimeoutSec, "NEBULA_WORKFLOW_QUEUE_TIMEOUT_SECONDS", 60, 1, 86400, "Seconds a workflow run may wait for a free slot before it fails."),
		ik(workflow.KeyRunsPerDay, "NEBULA_WORKFLOW_MAX_RUNS_PER_DAY", 2000, 1, 10000000, "Workflow runs one workspace may start in 24 hours."),
		ik(workflow.KeyMaxRuntimeSec, "NEBULA_WORKFLOW_MAX_RUNTIME_SECONDS", 86400, 1, 604800, "Longest a workflow run may take; a definition can ask for less, never more."),
		ik(workflow.KeyRetentionDays, "NEBULA_WORKFLOW_RUN_RETENTION_DAYS", 30, 1, 3650, "Days finished workflow runs and their step records are kept."),
		ik(workflow.KeyStepRecords, "NEBULA_WORKFLOW_MAX_STEP_RECORDS_PER_RUN", 5000, 10, 1000000, "Step records kept for one workflow run (loops count each pass)."),
		ik(workflow.KeyHeartbeatMs, "NEBULA_WORKFLOW_HEARTBEAT_MS", 2000, 100, 60000, "Milliseconds between the heartbeats of a running workflow; a run that misses three is failed as lost."),
	)
	config.Default.Register(
		config.Key{Name: workflow.KeyExecutor, Type: config.String, Default: "process", Env: "NEBULA_WORKFLOW_EXECUTOR",
			Validate: func(v any) error {
				if v == "process" || v == "inproc" {
					return nil
				}
				return errors.New("must be process or inproc")
			},
			Description: "Where workflow steps run: process (default; a separate worker process per run that holds only the run credential, is killed on cancel or timeout and dies with the server) or inproc (goroutines inside the server: weaker, for development and small query-only setups). Read at startup."},
		config.Key{Name: workflow.KeyAllowWeak, Type: config.Bool, Default: false, Env: "NEBULA_WORKFLOW_PROCESS_ALLOW_WEAK_ISOLATION",
			Description: "Let the process executor start workers when the isolation the security level needs (user, network and pid namespaces) is not available on this host. Off: such a run fails as unavailable. On: it runs with weaker isolation and the server logs a warning at every start. Read at startup."},
	)
	RegisterServeModule(ServeModule{Name: "workflow", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			if env.Services == nil || env.Services.Authz == nil {
				env.Log.Warn("workflow: the authorization engine is off, so workflows are not served")
				return httpapi.Module{}, nil, nil
			}
			o := workflow.Options{Authz: env.Services.Authz, Audit: strictAudit{env.Services}, Log: env.Log}
			if cf := env.Config; cf != nil {
				o.Limits = func(context.Context) workflow.Limits {
					l := workflow.DefaultLimits()
					l.Enabled = cf.Bool(workflow.KeyEnabled)
					l.MaxConcurrent = int(cf.Int(workflow.KeyMaxConcurrent))
					l.MaxPerTenant = int(cf.Int(workflow.KeyMaxPerTenant))
					l.MaxPerStarter = int(cf.Int(workflow.KeyMaxPerStarter))
					l.MaxQueued = int(cf.Int(workflow.KeyMaxQueued))
					l.QueueTimeout = time.Duration(cf.Int(workflow.KeyQueueTimeoutSec)) * time.Second
					l.RunsPerDay = int(cf.Int(workflow.KeyRunsPerDay))
					l.MaxRuntime = time.Duration(cf.Int(workflow.KeyMaxRuntimeSec)) * time.Second
					l.RetentionDays = int(cf.Int(workflow.KeyRetentionDays))
					l.MaxStepRecords = int(cf.Int(workflow.KeyStepRecords))
					l.Heartbeat = time.Duration(cf.Int(workflow.KeyHeartbeatMs)) * time.Millisecond
					return l
				}
			}
			o.Backends = workflowBackends{env.Services}
			if cf := env.Config; cf == nil || cf.String(workflow.KeyExecutor) != "inproc" {
				weak := cf != nil && cf.Bool(workflow.KeyAllowWeak)
				px, err := workflow.NewProcess(workflow.ProcessConfig{AllowWeak: weak, Log: env.Log})
				if err != nil {
					return httpapi.Module{}, nil, err
				}
				o.Executor = px
				// say at boot, not at the first run, when the default executor cannot run on this host
				if missing := px.Startup("standard"); len(missing) > 0 {
					if weak {
						env.Log.Warn("workflow: this host lacks isolation the standard level needs; workers run with weaker isolation because "+workflow.KeyAllowWeak+" is on", "missing", missing)
					} else {
						env.Log.Error("workflow: the process executor cannot run on this host, so every workflow run will fail as unavailable until this is fixed: enable unprivileged user namespaces and Landlock (Linux 5.13+), set "+workflow.KeyAllowWeak+"=true to accept weaker isolation, or set "+workflow.KeyExecutor+"=inproc", "missing", missing)
					}
				}
			} else {
				env.Log.Warn("workflow: steps run inside the server process (workflow.executor=inproc); this is the weakest isolation class")
				o.Executor = workflow.NewInProc()
			}
			if env.Services.Identity != nil {
				// the run's identity is read again before each step: a person who is disabled, removed or loses a role stops at the next step
				o.Principals = identityResolver{env.Services.Identity}
			}
			if currentSvcid != nil {
				o.Identities = svcidWorkflows{currentSvcid} // X35.3c: service identity run principals, from a binding, never a credential
			}
			svc, err := workflow.Open(env.DBDir, o)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			// A removed person's stored authority ends with them (S-070): delegations are revoked and runs that use them cancelled.
			if env.Services.Identity != nil {
				claimUserData(env.Services.Identity, "workflow", func(ctx context.Context, tn, id string) error {
					return svc.RevokeCreatorAuthority(ctx, tn, id, "user removed", true)
				})
			}
			// A password reset or a disable ends the person's sessions; their runs end with them (R65-01).
			if env.Services.Identity != nil {
				env.Services.Identity.OnUserSessionsRevoked(func(ctx context.Context, tn, id string) {
					svc.CancelUserRuns(tn, id, "The person who started this run was signed out.")
				})
			}
			currentWorkflow = svc
			return svc.Module(), svc, nil
		}
	}})
}

// workflowBackends connects what steps may reach. Only queries are connected: they run through datasource.Service.Query as the run's
// principal. Writes, refreshes and extension actions answer "not connected" until their owners (X42, X43) provide the call.
type workflowBackends struct{ s *Services }

func (b workflowBackends) Query(ctx context.Context, req query.Request) (*query.Result, error) {
	if b.s.Datasources == nil {
		return nil, workflow.ErrUnavailable
	}
	return b.s.Datasources.Router().Run(ctx, req)
}
func (workflowBackends) Write(context.Context, workflow.WriteCall) (int64, error) {
	return 0, workflow.ErrUnavailable
}
func (workflowBackends) Refresh(context.Context, string, string, map[string]any) (any, error) {
	return nil, workflow.ErrUnavailable
}
func (workflowBackends) Action(context.Context, string, string, map[string]any) (any, error) {
	return nil, workflow.ErrUnavailable
}

// identityResolver gives the workflow engine the current rights of a person (S-063, R64-03).
type identityResolver struct{ s *auth.Service }

func (r identityResolver) Resolve(ctx context.Context, tenantID, userID string) (tenant.Principal, bool, error) {
	return r.s.CurrentPrincipal(ctx, tenantID, userID)
}
