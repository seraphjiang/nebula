package auth

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
)

// proxyIssuer marks users that were provisioned for identities vouched for by the trusted reverse proxy.
const proxyIssuer = "proxy"

// MapProxy maps an identity accepted by trusted-proxy auth onto a stored user (hosted deployments that run the
// identity module and the proxy authenticator side by side). The user is created on first sight and is then
// visible to admins like any other user: roles can be assigned, the account disabled, tokens capped.
//
// Roles of the resulting principal are the union of:
//   - the proxy baseline (admin when the identity is in the admin allowlist, otherwise read, query and agent),
//   - roles stored on the user, and
//   - roles mapped from the groups the proxy forwarded (X-Forwarded-Groups) through the tenant's group mappings.
//
// The allowlist is the source of truth for the admin role of proxy users: being listed grants it on the next request
// and being removed revokes it. A disabled user is refused. The principal's user id is the stored user's id.
func (s *Service) MapProxy(ctx context.Context, base tenant.Principal, id httpapi.ProxyIdentity) (tenant.Principal, bool) {
	u, err := s.proxyUser(ctx, base.TenantID, id)
	if err != nil {
		s.log.Error("auth: proxy user", "err", err)
		return tenant.Principal{}, false
	}
	if u.Disabled {
		return tenant.Principal{}, false
	}
	s.touchExternal(ctx, base.TenantID, u.ID)
	eff, err := s.effective(ctx, u)
	if err != nil {
		s.log.Error("auth: proxy roles", "err", err)
		return tenant.Principal{}, false
	}
	out := base
	out.AuthMethod = tenant.AuthSession
	out.UserID = u.ID
	out.Roles = uniq(append(append([]string{}, base.Roles...), eff.Roles...))
	out.Groups = eff.Groups
	out.Scopes = uniq(append(append([]string{}, base.Scopes...), eff.Scopes...))
	if slices.Contains(base.Scopes, "admin") && base.Datasources == nil {
		out.Datasources = nil // an operator configured administrator keeps every data source; an admin scope from a role does not widen the role's list (P10-14)
	} else if len(eff.Roles) > 0 {
		out.Datasources = eff.Datasources // roles given to this user decide which data sources they may use
	}
	return out, true
}

func (s *Service) proxyUser(ctx context.Context, tid string, id httpapi.ProxyIdentity) (*User, error) {
	groups := uniq(id.Groups)
	for attempt := 0; attempt < 2; attempt++ {
		u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE tenant_id=? AND ext_issuer=? AND ext_sub=?`,
			tid, proxyIssuer, id.Subject), tid)
		if err == nil {
			roles := slices.DeleteFunc(slices.Clone(u.Roles), func(r string) bool { return r == "admin" })
			if id.Admin {
				roles = append(roles, "admin")
			}
			if !slices.Equal(roles, u.Roles) || !slices.Equal(groups, u.Groups) {
				if _, err := s.db.ExecContext(ctx, `UPDATE users SET roles=?, groups=? WHERE tenant_id=? AND id=?`,
					jsonList(roles), jsonList(groups), tid, u.ID); err != nil {
					return nil, err
				}
				u.Roles, u.Groups = roles, groups
				s.noteIdPGroups(ctx, tid, groups)
				_ = s.changed(ctx, tid) // effective access moved: the policy epoch moves with it (R58-05); a failure is logged, the request stands
			}
			return u, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		name := strings.ToLower(strings.TrimSpace(id.Display))
		if !s.usernameAllowed(ctx, tid, name) {
			name = strings.ToLower(id.Subject)
		}
		if !s.usernameAllowed(ctx, tid, name) { // R75-02: the display name and the subject both failed the shared check (svc: prefix, a service identity's name)
			name = "proxy:" + hashSecret(id.Subject)[:16]
		}
		if exists, _ := s.userByName(ctx, tid, name); exists != nil {
			name = name + "#" + newID("")[:6] // never merge with an existing account of the same name
		}
		roles := []string{"member"} // keeps API tokens of plain proxied users within their caps
		if id.Admin {
			roles = append(roles, "admin")
		}
		nu := &User{ID: newID("u_"), Username: name, Roles: roles, Groups: groups, External: true, tenantID: tid}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO users(tenant_id,id,username,pw_hash,roles,groups,ext_issuer,ext_sub,created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
			tid, nu.ID, name, "", jsonList(roles), jsonList(groups), proxyIssuer, id.Subject, s.unix()); err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				continue // a concurrent first request created it
			}
			return nil, err
		}
		s.noteIdPGroups(ctx, tid, groups)
		return nu, nil
	}
	return nil, errors.New("auth: could not provision proxy user")
}
