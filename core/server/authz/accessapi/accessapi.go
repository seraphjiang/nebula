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
	OwnerOnly []string   `json:"ownerOnly,omitempty"`
	Grants    []grantOut `json:"grants,omitempty"`
	Policy    policyOut  `json:"policy"`
}

type policyOut struct {
	EveryoneWrite bool `json:"everyoneWrite"`
}

// Resolver maps the id a person knows a document by to the id it is stored under (R52-01: the id they chose is only their alias).
// It returns id unchanged when there is no alias.
type Resolver func(ctx context.Context, p tenant.Principal, typ, id string) string

// ProvisionedFunc reports whether the resource (by its stored id) is marked as written by provisioning.
type ProvisionedFunc func(ctx context.Context, tenantID, typ, id string) bool

// Option changes how the module is built.
type Option func(*options)

type options struct{ provisioned ProvisionedFunc }

// WithProvisioned makes the grant operations refuse (409 dashboard_provisioned) a resource that provisioning wrote, unless the request is a
// provisioning request: who may see a provisioned object is as fixed as its content (R180-03).
func WithProvisioned(f ProvisionedFunc) Option { return func(o *options) { o.provisioned = f } }

// Module returns the handlers. namer and resolve may be nil.
func Module(eng *authz.Engine, namer Namer, resolve Resolver, opts ...Option) httpapi.Module {
	var o options
	for _, f := range opts {
		f(&o)
	}
	// provisionedGuard refuses a change of the grants of a provisioned resource. It runs only for someone who holds the right to share it, so the
	// mark is told to the person who could have changed it and to nobody else; a provisioning request passes.
	provisionedGuard := func(ctx context.Context, ap authz.Principal, rf authz.Ref) error {
		if o.provisioned == nil || tenant.Provisioning(ctx) {
			return nil
		}
		if d := eng.Can(ctx, ap, authz.Share, rf); !d.Allow {
			return nil
		}
		if o.provisioned(ctx, rf.Tenant, rf.Type, rf.ID) {
			return apierr.Conflict("dashboard_provisioned", "this object is managed by provisioning and who may see it cannot be changed here",
				"Change it in the provisioning file and run `nebula provision`; a change made here would be undone by the next run.")
		}
		return nil
	}
	ref := func(ctx context.Context, r *httpapi.Request) (authz.Principal, authz.Ref, error) {
		p, ok := tenant.PrincipalFrom(ctx)
		if !ok {
			return authz.Principal{}, authz.Ref{}, apierr.Unauthorized("missing or invalid credentials")
		}
		id := r.Path["id"]
		if resolve != nil {
			id = resolve(ctx, p, r.Path["type"], id)
		}
		return authz.FromTenant(p), authz.Ref{Tenant: p.TenantID, Type: r.Path["type"], ID: id}, nil
	}
	// R50-04: changing who has access is a person's decision made in a signed-in session. An API token (even with scope write), an OAuth
	// grant (an automation or an MCP client) and a static operator token are refused, so a leaked write token cannot share documents with
	// everyone. Test mode and the proxy authenticator build sessions. The decision is the typed AuthMethod, never a role name.
	sessionOnly := func(ctx context.Context, eng *authz.Engine, ap authz.Principal, rf authz.Ref, action string) error {
		if p, ok := tenant.PrincipalFrom(ctx); ok && p.AuthMethod == tenant.AuthSession {
			return nil
		}
		eng.AuditDenied(ctx, ap, action, rf, "not_a_session")
		return apierr.Forbidden("session_required", "access to documents can only be changed from a signed-in session, not with an API token", "Open the document in the web app and use Share.")
	}
	describe := func(ctx context.Context, ap authz.Principal, rf authz.Ref) (any, error) {
		a, err := eng.Describe(ctx, ap, rf)
		if err != nil {
			return nil, authz.APIError(err)
		}
		out := accessOut{OwnedByMe: a.Owned, Workspace: a.Workspace, Mine: a.Mine, OwnerOnly: a.OwnerOnly, Policy: policyOut{EveryoneWrite: eng.EveryoneWriteAllowed(ctx, rf.Tenant, rf.Type)}}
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
		"listAccessTypes": typesHandler(eng),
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
			if err := sessionOnly(ctx, eng, ap, rf, "access.grant"); err != nil {
				return nil, err
			}
			if err := provisionedGuard(ctx, ap, rf); err != nil {
				return nil, err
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
			if err := sessionOnly(ctx, eng, ap, rf, "access.revoke"); err != nil {
				return nil, err
			}
			if err := provisionedGuard(ctx, ap, rf); err != nil {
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
