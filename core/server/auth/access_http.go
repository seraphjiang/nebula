package auth

import (
	"context"
	"encoding/json"
	"strings"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
)

// accessHandlers serves /v1/access/{groups,roles,role-templates,bindings} (X36.3b). The rules (escalation, last administrator, ghost
// principals, audit before commit) are in access.go so that every caller gets them; this layer validates input, requires a signed-in
// session for every change (R50-04: who has access is a person's decision, a leaked admin token cannot add an administrator) and maps
// results. The tenant is the principal's, never an argument. The type catalog (listAccessTypes) is served by core/server/authz/accessapi.
func (s *Service) accessHandlers() map[string]httpapi.Handler {
	me := func(ctx context.Context) (tenant.Principal, error) {
		p, ok := tenant.PrincipalFrom(ctx)
		if !ok {
			return tenant.Principal{}, apierr.Unauthorized("missing or invalid credentials")
		}
		return p, nil
	}
	// write is the shape of every change: the principal, the session rule, then fn.
	write := func(action string, fn func(ctx context.Context, p tenant.Principal, r *httpapi.Request) (any, error)) httpapi.Handler {
		return func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			if p.AuthMethod != tenant.AuthSession {
				if aud := s.cfg.Audit; aud != nil {
					_ = aud.Record(ctx, audit.Entry{Action: action, Target: "access", Outcome: "denied", Detail: map[string]any{"reason": "not_a_session"}, Tenant: p.TenantID, Actor: p.UserID})
				}
				return nil, apierr.Forbidden("session_required", "access can only be changed from a signed-in session, not with an API token", "Sign in to the web app to change who has access.")
			}
			return fn(ctx, p, r)
		}
	}
	read := func(fn func(ctx context.Context, p tenant.Principal, r *httpapi.Request) (any, error)) httpapi.Handler {
		return func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := me(ctx)
			if err != nil {
				return nil, err
			}
			return fn(ctx, p, r)
		}
	}
	items := func(v any) map[string]any { return map[string]any{"items": v} }
	group := func(ctx context.Context, p tenant.Principal, id string) (any, error) {
		g, err := s.GetGroup(ctx, p.TenantID, id)
		if err != nil {
			return nil, err
		}
		return g, nil
	}
	type roleOut struct {
		Role
		Bindings int `json:"bindings"`
	}
	roleView := func(ctx context.Context, p tenant.Principal, names ...string) ([]roleOut, error) {
		rs, err := s.ListRoles(ctx, p.TenantID)
		if err != nil {
			return nil, err
		}
		bs, err := s.ListBindings(ctx, p.TenantID, "", "")
		if err != nil {
			return nil, err
		}
		n := map[string]int{}
		for _, b := range bs {
			n[b.Role]++
		}
		out := []roleOut{}
		for _, r := range rs {
			if len(names) == 0 || r.Name == names[0] {
				out = append(out, roleOut{Role: r, Bindings: n[r.Name]})
			}
		}
		return out, nil
	}
	binding := func(ctx context.Context, p tenant.Principal, kind, principal, role string) (any, error) {
		bs, err := s.ListBindings(ctx, p.TenantID, role, principal)
		if err != nil {
			return nil, err
		}
		for _, b := range bs {
			if b.Kind == kind {
				return b, nil
			}
		}
		return Binding{Kind: kind, Principal: principal, Role: role}, nil
	}
	decode := func(r *httpapi.Request, v any) error {
		if err := json.Unmarshal(r.Body, v); err != nil {
			return apierr.Validation("the request body is not valid", "Send a JSON object as described in the API.")
		}
		return nil
	}
	return map[string]httpapi.Handler{
		"listAccessGroups": read(func(ctx context.Context, p tenant.Principal, _ *httpapi.Request) (any, error) {
			gs, err := s.ListGroups(ctx, p.TenantID)
			return items(gs), err
		}),
		"getAccessGroup": read(func(ctx context.Context, p tenant.Principal, r *httpapi.Request) (any, error) {
			return group(ctx, p, r.Path["id"])
		}),
		"createAccessGroup": write("access.group.create", func(ctx context.Context, p tenant.Principal, r *httpapi.Request) (any, error) {
			var b struct{ Name, Description string }
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			return s.CreateGroup(ctx, p, strings.TrimSpace(b.Name), b.Description, r.DryRun)
		}),
		"updateAccessGroup": write("access.group.update", func(ctx context.Context, p tenant.Principal, r *httpapi.Request) (any, error) {
			var b struct{ Description string }
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			if err := s.UpdateGroup(ctx, p, r.Path["id"], b.Description, r.DryRun); err != nil {
				return nil, err
			}
			return group(ctx, p, r.Path["id"])
		}),
		"deleteAccessGroup": write("access.group.delete", func(ctx context.Context, p tenant.Principal, r *httpapi.Request) (any, error) {
			return nil, s.DeleteGroup(ctx, p, r.Path["id"], r.DryRun)
		}),
		"addAccessGroupMember": write("access.member.add", func(ctx context.Context, p tenant.Principal, r *httpapi.Request) (any, error) {
			if err := s.AddMember(ctx, p, r.Path["id"], r.Path["user"], r.DryRun); err != nil {
				return nil, err
			}
			return group(ctx, p, r.Path["id"])
		}),
		"removeAccessGroupMember": write("access.member.remove", func(ctx context.Context, p tenant.Principal, r *httpapi.Request) (any, error) {
			if err := s.RemoveMember(ctx, p, r.Path["id"], r.Path["user"], r.DryRun); err != nil {
				return nil, err
			}
			return group(ctx, p, r.Path["id"])
		}),
		"listAccessRoles": read(func(ctx context.Context, p tenant.Principal, _ *httpapi.Request) (any, error) {
			v, err := roleView(ctx, p)
			return items(v), err
		}),
		"getAccessRole": read(func(ctx context.Context, p tenant.Principal, r *httpapi.Request) (any, error) {
			v, err := roleView(ctx, p, r.Path["name"])
			if err != nil {
				return nil, err
			}
			if len(v) == 0 {
				return nil, apierr.NotFound("no such role", "List roles with GET /v1/access/roles.")
			}
			return v[0], nil
		}),
		"listAccessRoleTemplates": read(func(context.Context, tenant.Principal, *httpapi.Request) (any, error) {
			return items(RoleTemplates()), nil
		}),
		"putAccessRole": write("access.role.put", func(ctx context.Context, p tenant.Principal, r *httpapi.Request) (any, error) {
			var b Role
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			b.Name, b.Builtin = r.Path["name"], false
			if err := s.PutRoleBy(ctx, p, b, r.DryRun); err != nil {
				return nil, err
			}
			if r.DryRun {
				return roleOut{Role: b}, nil
			}
			v, err := roleView(ctx, p, b.Name)
			if err != nil || len(v) == 0 {
				return nil, apierr.Internal()
			}
			return v[0], nil
		}),
		"deleteAccessRole": write("access.role.delete", func(ctx context.Context, p tenant.Principal, r *httpapi.Request) (any, error) {
			return nil, s.DeleteRoleBy(ctx, p, r.Path["name"], r.DryRun)
		}),
		"listAccessBindings": read(func(ctx context.Context, p tenant.Principal, r *httpapi.Request) (any, error) {
			bs, err := s.ListBindings(ctx, p.TenantID, r.Query.Get("role"), r.Query.Get("principal"))
			return items(bs), err
		}),
		"putAccessBinding": write("access.binding.put", func(ctx context.Context, p tenant.Principal, r *httpapi.Request) (any, error) {
			var b Binding
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			b.Principal = strings.TrimSpace(b.Principal)
			if r.DryRun {
				if err := s.CheckBinding(ctx, p, b); err != nil {
					return nil, err
				}
				return b, nil
			}
			if _, err := s.PutBinding(ctx, p, b, true); err != nil {
				return nil, err
			}
			return binding(ctx, p, b.Kind, b.Principal, b.Role)
		}),
		"deleteAccessBinding": write("access.binding.delete", func(ctx context.Context, p tenant.Principal, r *httpapi.Request) (any, error) {
			b := Binding{Kind: r.Query.Get("kind"), Principal: strings.TrimSpace(r.Query.Get("principal")), Role: r.Query.Get("role")}
			if r.DryRun {
				return nil, s.CheckDeleteBinding(ctx, p, b)
			}
			return nil, s.DeleteBinding(ctx, p, b, true)
		}),
	}
}
