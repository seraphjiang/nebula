package scheduler

import (
	"context"
	"encoding/json"
	"io"
	"strconv"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
)

// Module serves the scheduler operations of api/openapi.yaml (SCHEDULER 8). The trigger operation is the only one without a
// credential: its body is signed (x-nebula-authz signed-trigger).
func (s *Service) Module() httpapi.Module {
	return httpapi.Module{Name: "scheduler", Handlers: map[string]httpapi.Handler{
		"triggerScheduler": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var body []byte
			if r.Stream != nil {
				body, _ = io.ReadAll(io.LimitReader(r.Stream, MaxEnvelopeBytes+1)) // never reads more than the cap plus one byte
			}
			return s.Trigger(ctx, TriggerRequest{Body: body, RemoteAddr: r.RemoteAddr, Header: r.Header})
		},
		"listJobs": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.ListJobs(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]*JobView, 0, len(items))
			for _, j := range items {
				out = append(out, s.view(ctx, j, true))
			}
			p, _ := principalOf(ctx)
			return map[string]any{"items": out, "health": s.ProviderHealth(p.TenantID), "lag": s.LagHealth(p.TenantID), "metrics": s.Metrics(p.TenantID)}, nil
		},
		"approveJob": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b struct {
				Hash string `json:"hash"`
			}
			if err := json.Unmarshal(r.Body, &b); err != nil || b.Hash == "" {
				return nil, apierr.Validation("send the hash of the version you were shown", "Open the job again and approve what is shown.")
			}
			if r.DryRun {
				return nil, s.CheckApprove(ctx, r.Path["id"])
			}
			j, err := s.ApproveJob(ctx, r.Path["id"], b.Hash)
			if err != nil {
				return nil, err
			}
			return s.view(ctx, j, false), nil
		},
		"createJob": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b JobSpec
			if err := json.Unmarshal(r.Body, &b); err != nil {
				return nil, apierr.Validation("the request body does not match the schema", "")
			}
			return s.CreateJob(ctx, b, r.DryRun)
		},
		"getJob": func(ctx context.Context, r *httpapi.Request) (any, error) {
			j, err := s.GetJob(ctx, r.Path["id"])
			if err != nil {
				return nil, err
			}
			return s.view(ctx, j, true), nil
		},
		"runJob": func(ctx context.Context, r *httpapi.Request) (any, error) {
			run, _, err := s.RunNow(ctx, r.Path["id"], r.IdempotencyKey)
			return run, err
		},
		"getJobRun": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.GetRun(ctx, r.Path["runId"]) },
		"listJobRuns": func(ctx context.Context, r *httpapi.Request) (any, error) {
			limit, _ := strconv.Atoi(r.Query.Get("limit"))
			items, next, err := s.ListRuns(ctx, r.Path["id"], r.Query.Get("cursor"), limit)
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items, "nextCursor": next}, nil
		},
		"cancelJobRun": func(ctx context.Context, r *httpapi.Request) (any, error) {
			if r.DryRun {
				return nil, nil
			}
			return s.CancelRun(ctx, r.Path["runId"])
		},
		"pauseJob": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b struct {
				Until  time.Time `json:"until"`
				Reason string    `json:"reason"`
			}
			if err := json.Unmarshal(r.Body, &b); err != nil {
				return nil, apierr.Validation("the request body does not match the schema", "")
			}
			if r.DryRun {
				return nil, nil
			}
			j, err := s.PauseJob(ctx, r.Path["id"], b.Until, b.Reason)
			if err != nil {
				return nil, err
			}
			return s.view(ctx, j, false), nil
		},
		"resumeJob": func(ctx context.Context, r *httpapi.Request) (any, error) {
			if r.DryRun {
				return nil, nil
			}
			j, err := s.ResumeJob(ctx, r.Path["id"])
			if err != nil {
				return nil, err
			}
			return s.view(ctx, j, false), nil
		},
		"revokeTriggerKey": func(ctx context.Context, r *httpapi.Request) (any, error) {
			if r.DryRun {
				return nil, nil
			}
			return nil, s.RevokeTriggerKey(ctx, r.Path["kid"])
		},
		"rotateTriggerKey": func(ctx context.Context, r *httpapi.Request) (any, error) {
			if r.DryRun {
				return nil, nil
			}
			return s.RotateTriggerKey(ctx, r.Path["provider"])
		},
	}}
}

// JobView is a job as the API shows it: the stored job plus what is worked out when it is read (never stored).
type JobView struct {
	*Job
	NextRun      *time.Time `json:"nextRun,omitempty"`
	NotScheduled bool       `json:"notScheduled,omitempty"`
	LastRun      *Run       `json:"lastRun,omitempty"`
	// WorkflowChanged: the workflow was edited (or may run longer) since the job was made or last approved. The hash and time limit of the view
	// are then the ones approval checks now, so a person approves what would run (R85-02).
	WorkflowChanged bool `json:"workflowChanged,omitempty"`
}

// view adds the next occurrence (only for a job that can run: active, in its lifetime), whether the clock refused it, and the last run
// (without its result and error text, which a list does not need and a reader may not see: the run history applies that rule).
func (s *Service) view(ctx context.Context, j *Job, withLast bool) *JobView {
	v := &JobView{Job: j}
	if j.Kind == KindWorkflowRun && j.State == StatePendingReview {
		if wp, err := parseWorkflowParams(j.Params); err == nil {
			if wh, timeout, err := s.liveWorkflow(ctx, j.Tenant, j, wp); err == nil {
				cp := *j
				cp.Policy.TimeoutMs = timeout
				if h := HashJob(&cp, wh); h != j.Hash {
					cp.Hash, cp.WorkflowHash = h, wh
					v.Job, v.WorkflowChanged = &cp, true
				}
			}
		}
	}
	now := s.o.Now()
	if j.State == StateActive && (j.ExpiresAt.IsZero() || now.Before(j.ExpiresAt)) {
		var best time.Time
		for _, sc := range j.Schedules {
			c, err := Compile(sc)
			if err != nil {
				continue
			}
			if n, ok := c.Next(now); ok && (best.IsZero() || n.Before(best)) {
				best = n
			}
		}
		if !best.IsZero() && (j.ExpiresAt.IsZero() || best.Before(j.ExpiresAt)) {
			v.NextRun = &best
		}
	}
	for _, id := range s.ProviderHealth(j.Tenant).Refused {
		if id == j.ID {
			v.NotScheduled = true
		}
	}
	if withLast {
		if rs, _, err := s.db.runsPage(ctx, j.Tenant, j.ID, "", 1); err == nil && len(rs) == 1 {
			r := *rs[0]
			r.ResultSummary, r.ErrorMessage = "", ""
			v.LastRun = &r
		}
	}
	return v
}
