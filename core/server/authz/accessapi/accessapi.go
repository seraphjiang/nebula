// Package accessapi serves the per object access operations (getResourceAccess, setResourceGrant, removeResourceGrant) over the
// authorization engine. It adds no rule of its own: who may see the access list, who may change it and how far is decided by the
// engine (docs/SHARING.md section 5); this package validates input, maps errors and writes nothing else.
package accessapi

import (
	"context"
	"encoding/json"
	"strings"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
)

// Namer is optionally implemented by the engine's Directory to show a person's name instead of an id.
type Namer interface {
	DisplayName(ctx context.Context, tenantID string, kind authz.Kind, id string) string
}

type grantOut struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	Level     string `json:"level"`
	GrantedBy string `json:"grantedBy,omitempty"`
	GrantedAt string `json:"grantedAt,omitempty"`
}

type accessOut struct {
	OwnedByMe bool       `json:"ownedByMe"`
	Workspace bool       `json:"workspace"`
	Mine      []string   `json:"mine"`
	Grants    []grantOut `json:"grants,omitempty"`
	Policy    policyOut  `json:"policy"`
}

type policyOut struct {
	EveryoneWrite bool `json:"everyoneWrite"`
}

// Module returns the handlers. namer may be nil.
func Module(eng *authz.Engine, namer Namer) httpapi.Module {
	ref := func(ctx context.Context, r *httpapi.Request) (authz.Principal, authz.Ref, error) {
		p, ok := tenant.PrincipalFrom(ctx)
		if !ok {
			return authz.Principal{}, authz.Ref{}, apierr.Unauthorized("missing or invalid credentials")
		}
		return authz.FromTenant(p), authz.Ref{Tenant: p.TenantID, Type: r.Path["type"], ID: r.Path["id"]}, nil
	}
	describe := func(ctx context.Context, ap authz.Principal, rf authz.Ref) (any, error) {
		a, err := eng.Describe(ctx, ap, rf)
		if err != nil {
			return nil, authz.APIError(err)
		}
		out := accessOut{OwnedByMe: a.Owned, Workspace: a.Workspace, Mine: a.Mine, Policy: policyOut{EveryoneWrite: eng.EveryoneWriteAllowed(ctx, rf.Tenant, rf.Type)}}
		for _, g := range a.Grants {
			go_ := grantOut{Kind: string(g.Kind), ID: g.ID, Level: g.Level, GrantedBy: g.GrantedBy, GrantedAt: g.GrantedAt}
			if namer != nil && (g.Kind == authz.KindUser) {
				go_.Name = namer.DisplayName(ctx, rf.Tenant, g.Kind, g.ID)
			}
			out.Grants = append(out.Grants, go_)
		}
		return out, nil
	}
	return httpapi.Module{Name: "access", Handlers: map[string]httpapi.Handler{
		"getResourceAccess": func(ctx context.Context, r *httpapi.Request) (any, error) {
			ap, rf, err := ref(ctx, r)
			if err != nil {
				return nil, err
			}
			return describe(ctx, ap, rf)
		},
		"setResourceGrant": func(ctx context.Context, r *httpapi.Request) (any, error) {
			ap, rf, err := ref(ctx, r)
			if err != nil {
				return nil, err
			}
			var b struct {
				Kind      string `json:"kind"`
				Principal string `json:"principal"`
				Level     string `json:"level"`
			}
			if err := json.Unmarshal(r.Body, &b); err != nil {
				return nil, apierr.Validation("the request body must be {kind, principal, level}", "Send kind (user, group or everyone), the principal's name and a level.")
			}
			spec := authz.GrantSpec{Kind: authz.Kind(b.Kind), ID: strings.TrimSpace(b.Principal), Level: b.Level}
			if spec.Kind != authz.KindEveryone && spec.ID == "" {
				return nil, apierr.Validation("principal is required for a person or a group", "Name the person or the group.")
			}
			if r.DryRun {
				if _, err := eng.CheckGrant(ctx, ap, rf, spec); err != nil {
					return nil, authz.APIError(err)
				}
				return describe(ctx, ap, rf)
			}
			if _, err := eng.Grant(ctx, ap, rf, spec); err != nil {
				return nil, authz.APIError(err)
			}
			return describe(ctx, ap, rf)
		},
		"removeResourceGrant": func(ctx context.Context, r *httpapi.Request) (any, error) {
			ap, rf, err := ref(ctx, r)
			if err != nil {
				return nil, err
			}
			kind, id := authz.Kind(r.Query.Get("kind")), strings.TrimSpace(r.Query.Get("principal"))
			if kind != authz.KindEveryone && id == "" {
				return nil, apierr.Validation("principal is required for a person or a group", "Name the person or the group.")
			}
			if r.DryRun {
				if _, err := eng.Describe(ctx, ap, rf); err != nil {
					return nil, authz.APIError(err)
				}
				return describe(ctx, ap, rf)
			}
			if err := eng.RevokeByName(ctx, ap, rf, kind, id); err != nil {
				return nil, authz.APIError(err)
			}
			return describe(ctx, ap, rf)
		},
	}}
}
