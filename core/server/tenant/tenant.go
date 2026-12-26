// Package tenant carries the authenticated principal and tenant through context.
// Everything that touches tenant data must take a context and read the tenant from here, never from request input.
package tenant

import (
	"context"
	"errors"
	"slices"
)

type Principal struct {
	TenantID string   `json:"tenant"`
	UserID   string   `json:"user"`
	Name     string   `json:"name,omitempty"`
	Roles    []string `json:"roles"`
	Scopes   []string `json:"scopes"`
}

// HasScope reports whether the principal may use a scope. "admin" implies every scope.
func (p Principal) HasScope(scope string) bool {
	return slices.Contains(p.Scopes, scope) || slices.Contains(p.Scopes, "admin")
}

type ctxKey struct{}

var ErrNoTenant = errors.New("tenant: no tenant in context")

func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(ctxKey{}).(Principal)
	return p, ok && p.TenantID != ""
}

// ID returns the tenant id or ErrNoTenant. Stores call this on every operation.
func ID(ctx context.Context) (string, error) {
	p, ok := PrincipalFrom(ctx)
	if !ok {
		return "", ErrNoTenant
	}
	return p.TenantID, nil
}
