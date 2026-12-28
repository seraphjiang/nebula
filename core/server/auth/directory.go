package auth

import (
	"context"

	"nebula.dev/nebula/core/server/tenant"
)

// LookupUser finds an active user of the tenant by id or by user name. Used by the access engine to check that a person named in a
// grant exists; a disabled user is not found, so nothing new is shared with an account that cannot sign in.
func (s *Service) LookupUser(ctx context.Context, tenantID, nameOrID string) (id, username string, ok bool, err error) {
	u, err := s.userByID(ctx, tenantID, nameOrID)
	if err == nil && u == nil {
		u, err = s.userByName(ctx, tenantID, nameOrID)
	}
	if err != nil || u == nil || u.Disabled {
		return "", "", false, err
	}
	return u.ID, u.Username, true, nil
}

// UserName returns the user name for an id, or "" when the user does not exist (any more).
func (s *Service) UserName(ctx context.Context, tenantID, id string) string {
	if u, err := s.userByID(ctx, tenantID, id); err == nil && u != nil {
		return u.Username
	}
	return ""
}

// HasRole reports whether the tenant has a role with that name (built in or custom). Until local groups exist a group in an access
// list is a role: it is what an identity provider's groups map to.
func (s *Service) HasRole(ctx context.Context, tenantID, name string) (bool, error) {
	tab, err := s.roleTable(ctx, tenantID)
	if err != nil {
		return false, err
	}
	_, ok := tab[name]
	return ok, nil
}

// IsBuiltinRole reports one of the built in role names (admin, editor, member, viewer). A server without the identity module
// (static tokens, a trusted proxy only) still has these roles, so they are the groups it can share with.
func IsBuiltinRole(name string) bool { _, ok := builtinRoles[name]; return ok }

// CurrentPrincipal is the person's rights now (roles, groups and bindings read fresh), for work that outlives a request, such as a
// workflow run (S-063). ok is false when the person is gone or disabled. The result is never a session.
func (s *Service) CurrentPrincipal(ctx context.Context, tenantID, userID string) (tenant.Principal, bool, error) {
	u, err := s.userByID(ctx, tenantID, userID)
	if err != nil {
		return tenant.Principal{}, false, err
	}
	if u == nil || u.Disabled {
		return tenant.Principal{}, false, nil
	}
	p, err := s.effective(ctx, u)
	if err != nil {
		return tenant.Principal{}, false, err
	}
	return p, len(p.Scopes) > 0, nil
}
