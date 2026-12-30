// Package notifyapi serves the notification operations of api/openapi.yaml. It is a separate package because core/server/manifest imports
// notify (for the manifest checks) and the HTTP layer imports manifest, so notify itself cannot import the HTTP layer.
package notifyapi

import (
	"context"
	"encoding/json"
	"strconv"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/notify"
	"nebula.dev/nebula/core/server/tenant"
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

// Module serves the notification operations of api/openapi.yaml. Every administrative operation needs a signed-in session; none is open to
// service credentials (x-nebula-service is absent on all of them, and service identities never hold notify:send).
func Module(s *notify.Service) httpapi.Module {
	return httpapi.Module{Name: "notify", Handlers: map[string]httpapi.Handler{
		"listNotifyChannels": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.List(ctx)
			if err != nil {
				return nil, err
			}
			out := map[string]any{"items": items, "degraded": false}
			if p, ok := tenant.PrincipalFrom(ctx); ok {
				out["degraded"] = s.Degraded(ctx, p.TenantID) // a system notice of this workspace could not be delivered (the banner on Home)
			}
			return out, nil
		},
		"createNotifyChannel": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b notify.CreateRequest
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			b.DryRun = r.DryRun
			return s.Create(ctx, b)
		},
		"getNotifyChannel": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.Get(ctx, r.Path["id"]) },
		"updateNotifyChannel": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b notify.UpdateRequest
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			b.DryRun = r.DryRun
			return s.Update(ctx, r.Path["id"], b)
		},
		"deleteNotifyChannel": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return nil, s.Delete(ctx, r.Path["id"], r.DryRun)
		},
		"setNotifyChannelSecret": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b struct {
				Value string `json:"value"`
			}
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			return s.SetSecret(ctx, r.Path["id"], r.Path["slot"], b.Value, r.DryRun)
		},
		"setNotifyChannelState": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b struct {
				Action string `json:"action"`
			}
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			return s.SetState(ctx, r.Path["id"], b.Action, r.DryRun)
		},
		"reviewNotifyChannel": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b struct {
				ExpectHash string `json:"expectHash"`
			}
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			return s.Review(ctx, r.Path["id"], b.ExpectHash, r.DryRun)
		},
		"testNotifyChannel": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.Test(ctx, r.Path["id"]) },
		"sendNotification": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b notify.SendRequest
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			return s.Send(ctx, b)
		},
		"listNotices": func(ctx context.Context, r *httpapi.Request) (any, error) {
			n, _ := strconv.Atoi(r.Query.Get("limit"))
			return s.Inbox(ctx, n)
		},
		"markNoticeRead": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return nil, s.MarkNoticeRead(ctx, r.Path["id"])
		},
		"getNotifyDelivery": func(ctx context.Context, r *httpapi.Request) (any, error) { return s.Delivery(ctx, r.Path["id"]) },
	}}
}
