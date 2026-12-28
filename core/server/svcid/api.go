package svcid

import (
	"context"
	"encoding/json"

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

// Module serves the service identity operations of api/openapi.yaml and installs the credential authenticator. Every administrative
// operation needs a signed-in session; none of them is open to service credentials (x-nebula-service is absent on all of them).
func (s *Service) Module() httpapi.Module {
	return httpapi.Module{Name: "svcid", Authenticators: []httpapi.Authenticator{s.Authenticator()}, Handlers: map[string]httpapi.Handler{
		"listServiceIdentities": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.List(ctx)
			if err != nil {
				return nil, err
			}
			return map[string]any{"items": items}, nil
		},
		"createServiceIdentity": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b CreateRequest
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			b.DryRun = r.DryRun
			return s.Create(ctx, b)
		},
		"getServiceIdentity": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.Get(ctx, r.Path["id"])
		},
		"updateServiceIdentity": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b UpdateRequest
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			b.DryRun = r.DryRun
			return s.Update(ctx, r.Path["id"], b)
		},
		"setServiceIdentityState": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b struct {
				Action string `json:"action"`
			}
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			return s.SetState(ctx, r.Path["id"], b.Action, r.DryRun)
		},
		"issueServiceIdentityCredential": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b IssueRequest
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			b.DryRun = r.DryRun
			return s.IssueCredential(ctx, r.Path["id"], b)
		},
		"listServiceIdentityCredentials": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.Credentials(ctx, r.Path["id"])
			if err != nil {
				return nil, err
			}
			if items == nil {
				items = []*Credential{}
			}
			return map[string]any{"items": items}, nil
		},
	}}
}
