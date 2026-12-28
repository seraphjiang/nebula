package workflow

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
)

// Module serves the workflow operations of api/openapi.yaml (WORKFLOWS 6.4). Authorization is the service's: every handler goes
// through the owned resource type core.workflow and writes its audit row before the change commits.
func (s *Service) Module() httpapi.Module {
	return httpapi.Module{Name: "workflow", Handlers: map[string]httpapi.Handler{
		"listWorkflows": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.List(ctx)
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
		"createWorkflow": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.Create(ctx, r.Body, r.DryRun)
		},
		"getWorkflow": func(ctx context.Context, r *httpapi.Request) (any, error) {
			v, _ := strconv.Atoi(r.Query.Get("version"))
			return s.Get(ctx, r.Path["id"], v)
		},
		"updateWorkflow": func(ctx context.Context, r *httpapi.Request) (any, error) {
			v, _ := strconv.Atoi(r.Query.Get("expectVersion"))
			return s.Update(ctx, r.Path["id"], r.Body, v, r.DryRun)
		},
		"deleteWorkflow": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return nil, s.Delete(ctx, r.Path["id"], r.DryRun)
		},
		"validateWorkflow": func(ctx context.Context, r *httpapi.Request) (any, error) {
			ps, err := s.ValidateDoc(ctx, r.Body)
			if err != nil {
				return nil, err
			}
			return map[string]any{"valid": len(ps) == 0, "problems": ps}, nil
		},
		"listWorkflowRuns": func(ctx context.Context, r *httpapi.Request) (any, error) {
			lim, _ := strconv.Atoi(r.Query.Get("limit"))
			var since time.Time
			if v := r.Query.Get("since"); v != "" {
				t, err := time.Parse(time.RFC3339, v)
				if err != nil {
					return nil, apierr.Validation("since must be a date and time", "")
				}
				since = t
			}
			return s.ListRuns(ctx, r.Path["id"], r.Query.Get("state"), since, lim, r.Query.Get("cursor"))
		},
		"startWorkflowRun": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b struct {
				Params  map[string]any `json:"params"`
				Version int            `json:"version"`
			}
			if len(r.Body) > 0 {
				if err := json.Unmarshal(r.Body, &b); err != nil {
					return nil, apierr.Validation("the request body does not match the schema", "")
				}
			}
			wait, _ := strconv.Atoi(r.Query.Get("wait"))
			if r.DryRun { // a dry run checks right, trigger and parameters without creating a run or an effect
				return s.StartDryRun(ctx, StartRequest{Workflow: r.Path["id"], Params: b.Params, Version: b.Version})
			}
			run, _, err := s.Start(ctx, StartRequest{Workflow: r.Path["id"], Params: b.Params, Version: b.Version, Wait: time.Duration(wait) * time.Second})
			return run, err
		},
		"getWorkflowRun": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.GetRun(ctx, r.Path["runId"])
		},
		"getWorkflowStepOutput": func(ctx context.Context, r *httpapi.Request) (any, error) {
			cur, _ := strconv.Atoi(r.Query.Get("cursor"))
			lim, _ := strconv.Atoi(r.Query.Get("limit"))
			return s.StepOutput(ctx, r.Path["runId"], r.Path["stepId"], cur, lim)
		},
		"cancelWorkflowRun": func(ctx context.Context, r *httpapi.Request) (any, error) {
			if r.DryRun {
				return s.GetRun(ctx, r.Path["runId"])
			}
			return s.Cancel(ctx, r.Path["runId"])
		},
		"createWorkflowDelegation": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b DelegationRequest
			if len(r.Body) > 0 {
				if err := json.Unmarshal(r.Body, &b); err != nil {
					return nil, apierr.Validation("the request body does not match the schema", "")
				}
			}
			if r.DryRun {
				return map[string]any{"dryRun": true}, nil
			}
			return s.CreateDelegation(ctx, r.Path["id"], b)
		},
		"listWorkflowDelegations": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.ListDelegations(ctx, r.Path["id"])
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
		"revokeWorkflowDelegation": func(ctx context.Context, r *httpapi.Request) (any, error) {
			if r.DryRun {
				return nil, nil
			}
			return nil, s.RevokeDelegation(ctx, r.Path["id"], strings.TrimSpace(r.Path["delegationId"]))
		},
	}}
}
