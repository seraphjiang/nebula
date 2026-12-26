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
	// Datasources restricts which data sources the principal may use. nil means unrestricted (subject to scopes);
	// a non-nil slice, even an empty one, is an allowlist of datasource ids. "*" in the list allows all.
	Datasources []string `json:"datasources"`
	// TokenID identifies the credential a request came with (a hash prefix, never the secret). Empty for
	// requests that were not made with a bearer token. Set by the HTTP layer; used for per-token budgets.
	TokenID string `json:"-"`
}

// MayUseDatasource reports whether the datasource allowlist (if any) permits id. Datasource operations must call it.
func (p Principal) MayUseDatasource(id string) bool {
	if p.Datasources == nil {
		return true
	}
	return slices.Contains(p.Datasources, "*") || slices.Contains(p.Datasources, id)
}

// impliedByAdmin are the scopes "admin" grants automatically. Anything else (for example "approve:auto",
// which lets an agent skip human approval) must be granted explicitly and is never implied.
var impliedByAdmin = []string{"read", "write", "query", "agent", "admin"}

// HasScope reports whether the principal may use a scope.
func (p Principal) HasScope(scope string) bool {
	if slices.Contains(p.Scopes, scope) {
		return true
	}
	return slices.Contains(p.Scopes, "admin") && slices.Contains(impliedByAdmin, scope)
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

type sourceKey struct{}

// WithSource records how a request was triggered. The only value the HTTP layer accepts is "automation" (the browser
// shell sets X-Nebula-Source for API calls made while it runs a scripted command), so audit events can tell it apart
// from a click. It is a label for audit, never an authorization input.
func WithSource(ctx context.Context, s string) context.Context {
	return context.WithValue(ctx, sourceKey{}, s)
}

// SourceFrom returns the label set by WithSource, or "" for an ordinary request.
func SourceFrom(ctx context.Context) string { s, _ := ctx.Value(sourceKey{}).(string); return s }
