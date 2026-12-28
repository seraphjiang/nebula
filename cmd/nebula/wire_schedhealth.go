package main

import (
	"context"
	"time"

	"nebula.dev/nebula/core/server/scheduler"
)

// The glue between the scheduler, the identity module and the notification path (X35.7d, X35.2f; SCHEDULER 22):
//   - an identity or binding that ended tells the scheduler at once, so a run that is executing under it stops (recheckSchedulerTenant);
//   - a change of the lag state of the clock sends the system notice `system.scheduler_lag` to the workspace's system receivers
//     (notify.system_receivers), or, when there are none, leaves the audit row and the `lag` field of GET /v1/jobs;
//   - /healthz carries nothing new: its status turns `degraded` only while the clock is late or down for the whole instance.

// recheckSchedulerTenant is svcid.Options.OnAuthority. It must not block the caller, so the check runs on its own goroutine with a bound.
func recheckSchedulerTenant(tenantID string) {
	sc := currentScheduler
	if sc == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		sc.RecheckTenant(ctx, tenantID)
	}()
}

// lagSignaler is what the notification service offers (notify.Service.Signal).
type lagSignaler interface {
	Signal(ctx context.Context, tn, name, template string, vars map[string]any, about string) int
}

// schedulerLagSignal is scheduler.Options.OnHealth: it tells the workspace when the clock goes late or down. Recovery is not sent (the
// next late state is a new notice); Signal rate limits per name, so a flapping clock is one notice in 15 minutes.
func schedulerLagSignal(get func() lagSignaler) func(tenantID, from string, now scheduler.LagHealth) {
	return func(tn, _ string, now scheduler.LagHealth) {
		if now.State == scheduler.LagOK {
			return
		}
		sig := get()
		if sig == nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			sig.Signal(ctx, tn, "scheduler_lag", "system.scheduler_lag", map[string]any{"lagSeconds": now.LagSeconds, "link": "/jobs"}, "")
		}()
	}
}

// schedulerLagDegraded says whether the clock is late or down for the whole instance (every workspace that has scheduled jobs). Only that
// is instance wide: /healthz is unauthenticated and shared, so a condition of one workspace never changes it (R89-03); that workspace reads
// it from the `lag` field of GET /v1/jobs.
func schedulerLagDegraded() bool {
	sc := currentScheduler
	return sc != nil && sc.LagInstanceWide()
}
