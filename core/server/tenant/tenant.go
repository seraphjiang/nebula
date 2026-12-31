// Package tenant carries the authenticated principal and tenant through context.
// Everything that touches tenant data must take a context and read the tenant from here, never from request input.
package tenant

import (
	"context"
	"errors"
	"slices"
)

// AuthMethod says how a principal authenticated. It is set where the principal is built and never derived from role names (roles
// come from user data and group mappings, so a role called "token" must not change what a person may do).
type AuthMethod string

const (
	// AuthUnset is a principal an operator configured directly (static dev tokens, tests): not a session, not an API token and not an OAuth grant.
	AuthUnset AuthMethod = ""
	// AuthSession is a signed-in person: a login session, a trusted proxy identity.
	AuthSession AuthMethod = "session"
	// AuthToken is an API token (an automation).
	AuthToken AuthMethod = "token"
	// AuthOAuth is an OAuth grant (an MCP or other client acting for a user).
	AuthOAuth AuthMethod = "oauth"
	// AuthExtBound is an extension-bound capability token (X32.2): code of one sandboxed extension acting for a person with the
	// minimal scopes the shell asked for. It is automated for every rule that treats a person and an automation differently.
	AuthExtBound AuthMethod = "ext-bound"
	// AuthService is a service identity (X35.3, ADR 0009): a run principal minted by the control plane or a presented `nbsi_` credential.
	// It is automated for every rule that treats a person and an automation differently, is never a session, never an approver and
	// never the second party of a four eyes approval. The authorization engine knows it as KindService and answers no object decision.
	AuthService AuthMethod = "service"
)

// Automated reports whether the credential is an API token or an OAuth grant rather than a person at a browser.
func (m AuthMethod) Automated() bool {
	return m == AuthToken || m == AuthOAuth || m == AuthExtBound || m == AuthService
}

type Principal struct {
	// AuthMethod is how the credential was checked (R37-04). Use it, not Roles, to tell a person from an automation.
	AuthMethod AuthMethod `json:"authMethod,omitempty"`
	TenantID   string     `json:"tenant"`
	UserID     string     `json:"user"`
	Name       string     `json:"name,omitempty"`
	Roles      []string   `json:"roles"`
	Scopes     []string   `json:"scopes"`
	// Datasources restricts which data sources the principal may use. nil means unrestricted (subject to scopes);
	// a non-nil slice, even an empty one, is an allowlist of datasource ids. "*" in the list allows all.
	Datasources []string `json:"datasources"`
	// TokenID identifies the credential a request came with (a hash prefix, never the secret). Empty for
	// requests that were not made with a bearer token. Set by the HTTP layer; used for per-token budgets.
	TokenID string `json:"-"`
	// ExtID is the extension an extension-bound token was minted for ("" for every other credential). It comes only from the
	// verified token, never from a header or a body, and the HTTP layer copies it into WithExtCaller (S-003, S-034).
	ExtID string `json:"-"`
	// ExtPerms are the extension permissions an extension-bound token holds (the grants the tenant approved, narrowed to what the shell
	// asked for, X32.2c). Empty for every other credential. The HTTP layer lets the token call only operations that name one of them.
	ExtPerms []string `json:"-"`
	// Groups are the access groups the person belongs to right now: "local:<name>" for a group managed in Nebula and "idp:<name>" for a
	// group the identity provider named in the login claim (X36.3b). Computed from the stores at every request, never from a
	// request or a credential; empty for API tokens and OAuth grants (a token acts with its own scopes, not its owner's groups).
	Groups []string `json:"-"`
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
var impliedByAdmin = []string{"read", "write", "query", "agent", "admin", "alerts:read", "alerts:write", "alerts:silence", "alerts:admin"}

// impliedBy lists, per alerting scope, the stronger alerting scopes that carry it (X34.2a, ALERTING 9): write includes read, admin includes
// all three. notify:send is never implied. Nothing else implies an alerting scope except `admin`.
var impliedBy = map[string][]string{
	"alerts:read":    {"alerts:write", "alerts:admin"},
	"alerts:write":   {"alerts:admin"},
	"alerts:silence": {"alerts:admin"},
}

// HasScope reports whether the principal may use a scope.
func (p Principal) HasScope(scope string) bool {
	if slices.Contains(p.Scopes, scope) {
		return true
	}
	for _, s := range impliedBy[scope] {
		if slices.Contains(p.Scopes, s) {
			return true
		}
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

type provisioningKey struct{}

// WithProvisioning marks a request as made by `nebula provision` (G7.2). The HTTP layer sets it only for a request that sends
// X-Nebula-Source: provision AND is made by an administrator with a credential that is not bound to an extension; for anyone
// else the header is ignored, so the mark of a provisioned object cannot be set or lifted by a normal write.
func WithProvisioning(ctx context.Context) context.Context {
	return context.WithValue(context.WithValue(ctx, provisioningKey{}, true), sourceKey{}, "provision")
}

// Provisioning reports whether the request was accepted as a provisioning request.
func Provisioning(ctx context.Context) bool { b, _ := ctx.Value(provisioningKey{}).(bool); return b }

type extCallerKey struct{}

// WithExtCaller records which extension says it is making the request (the X-Nebula-Ext header the SDK sets). Until
// extension-bound capability tokens exist (S-002) this is a claim by code in the browser, so it can only NARROW what is
// allowed (the claimed extension's own grants apply); it never widens a caller beyond what the session can already do
// and it is never the only barrier for tenant isolation.
func WithExtCaller(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, extCallerKey{}, id)
}

// ExtCallerFrom returns the claimed calling extension id, or "" for a direct session call.
func ExtCallerFrom(ctx context.Context) string { s, _ := ctx.Value(extCallerKey{}).(string); return s }
