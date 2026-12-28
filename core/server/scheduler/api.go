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
			return map[string]any{"items": items}, nil
		},
		"createJob": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b JobSpec
			if err := json.Unmarshal(r.Body, &b); err != nil {
				return nil, apierr.Validation("the request body does not match the schema", "")
			}
			return s.CreateJob(ctx, b, r.DryRun)
		},
		"getJob": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.GetJob(ctx, r.Path["id"]) },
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
			return s.PauseJob(ctx, r.Path["id"], b.Until, b.Reason)
		},
		"resumeJob": func(ctx context.Context, r *httpapi.Request) (any, error) {
			if r.DryRun {
				return nil, nil
			}
			return s.ResumeJob(ctx, r.Path["id"])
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
