// Package alertingapi serves the alerting operations of api/openapi.yaml (X34.2d). It is a separate package so the alerting core keeps no
// dependency on the HTTP layer.
package alertingapi

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"nebula.dev/nebula/core/server/alerting"
	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
)

func decode(r *httpapi.Request, v any) error {
	if len(r.Body) == 0 {
		return nil
	}
	if err := json.Unmarshal(r.Body, v); err != nil {
		return apierr.Validation("the request body does not match the schema", "")
	}
	return nil
}

// Module serves the alerting operations. None of them is open to service credentials: the evaluator is core code and an identity never reads
// or changes rules (ADR 0010 5a).
func Module(s *alerting.Service) httpapi.Module {
	return httpapi.Module{Name: "alerting", Handlers: map[string]httpapi.Handler{
		"listAlertGroups": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.ListGroups(ctx)
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
		"createAlertGroup": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b alerting.GroupRequest
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			b.DryRun = r.DryRun
			return s.CreateGroup(ctx, b)
		},
		"getAlertGroup": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.GetGroup(ctx, r.Path["id"]) },
		"updateAlertGroup": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b alerting.GroupUpdate
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			b.DryRun = r.DryRun
			return s.UpdateGroup(ctx, r.Path["id"], b)
		},
		"deleteAlertGroup": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return nil, s.DeleteGroup(ctx, r.Path["id"])
		},
		"approveAlertGroup": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b struct {
				Hash string `json:"hash"`
			}
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			return s.ApproveGroup(ctx, r.Path["id"], b.Hash, r.DryRun)
		},
		"pauseAlertGroup": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b struct {
				Reason string    `json:"reason"`
				Until  time.Time `json:"until"`
			}
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			return s.PauseGroup(ctx, r.Path["id"], b.Reason, b.Until)
		},
		"resumeAlertGroup": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.ResumeGroup(ctx, r.Path["id"]) },
		"listAlertSilences": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.ListSilences(ctx)
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
		"createAlertSilence": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b alerting.SilenceRequest
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			b.DryRun = r.DryRun
			return s.CreateSilence(ctx, b)
		},
		"getAlertSilence": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.GetSilence(ctx, r.Path["id"]) },
		"expireAlertSilence": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return nil, s.ExpireSilence(ctx, r.Path["id"])
		},
		"createSystemSilence": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b alerting.SystemSilenceRequest
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			return s.SystemSilence(ctx, b)
		},
		"clearSystemSilence": func(ctx context.Context, r *httpapi.Request) (any, error) { return nil, s.ClearSystemSilence(ctx) },
		"getAlertPolicy":     func(ctx context.Context, r *httpapi.Request) (any, error) { return s.GetPolicy(ctx) },
		"putAlertPolicy": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b alerting.Policy
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			return s.PutPolicy(ctx, b, r.DryRun)
		},
		"listAlertPolicyVersions": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.PolicyVersions(ctx)
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
		"dryRunAlertPolicy": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b alerting.Policy
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			return s.PolicyDryRun(ctx, b)
		},
		"listAlertRules": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.ListRules(ctx, r.Query.Get("group"))
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
		"createAlertRule": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b alerting.RuleRequest
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			b.DryRun = r.DryRun
			return s.CreateRule(ctx, b)
		},
		"getAlertRule": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.GetRule(ctx, r.Path["id"]) },
		"updateAlertRule": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b alerting.RuleUpdate
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			b.DryRun = r.DryRun
			return s.UpdateRule(ctx, r.Path["id"], b)
		},
		"deleteAlertRule": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return nil, s.DeleteRule(ctx, r.Path["id"])
		},
		"listAlertInstances": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.Instances(ctx, r.Path["id"])
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
		"listFiringAlerts": func(ctx context.Context, r *httpapi.Request) (any, error) {
			n, _ := strconv.Atoi(r.Query.Get("limit"))
			return s.FiringInstances(ctx, n)
		},
		"getAlertHistory": func(ctx context.Context, r *httpapi.Request) (any, error) {
			n, _ := strconv.Atoi(r.Query.Get("limit"))
			items, err := s.History(ctx, r.Path["id"], n)
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
		"ackAlertInstance": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b struct {
				Note string `json:"note"`
			}
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			return nil, s.Ack(ctx, r.Path["id"], r.Path["fingerprint"], b.Note)
		},
	}}
}
