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
		"disableServiceIdentity": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.Retire(ctx, r.Path["id"], ActionDisable, r.DryRun)
		},
		"revokeServiceIdentity": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.Retire(ctx, r.Path["id"], ActionRevoke, r.DryRun)
		},
		"getServiceIdentityBinding": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.GetBinding(ctx, r.Path["kind"], r.Path["subject"])
		},
		"bindServiceIdentity": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b struct {
				Identity    string    `json:"identity"`
				Scopes      []string  `json:"scopes"`
				Datasources *[]string `json:"datasources"`
				ExpectHash  string    `json:"expectHash"`
			}
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			if s.o.SubjectHash == nil { // a client-sent hash is only an expectation: without the owner's hash there is nothing to compare it with
				return nil, apierr.New(503, "unavailable", "binding is not available on this server", "Ask an operator.")
			}
			req := BindRequest{SubjectKind: r.Path["kind"], SubjectID: r.Path["subject"], Identity: b.Identity, Scopes: b.Scopes, Hash: b.ExpectHash, DryRun: r.DryRun}
			if b.Datasources != nil { // omitted: every data source of the identity (the ceiling is cut by the binder either way); [] is none
				d, err := ParseDatasources(b.Datasources)
				if err != nil {
					return nil, apierr.Validation(err.Error(), "")
				}
				req.Datasources = &d
			}
			return s.Bind(ctx, req)
		},
		"reviewServiceIdentityBinding": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var b struct {
				ExpectHash string `json:"expectHash"`
			}
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			if s.o.SubjectHash == nil {
				return nil, apierr.New(503, "unavailable", "binding is not available on this server", "Ask an operator.")
			}
			if r.DryRun {
				return s.GetBinding(ctx, r.Path["kind"], r.Path["subject"])
			}
			return s.Review(ctx, r.Path["kind"], r.Path["subject"], b.ExpectHash)
		},
		"unbindServiceIdentity": func(ctx context.Context, r *httpapi.Request) (any, error) {
			if r.DryRun {
				return nil, nil
			}
			return nil, s.Unbind(ctx, r.Path["kind"], r.Path["subject"])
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
