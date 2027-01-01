package main

import (
	"context"
	"flag"
	"io"

	"nebula.dev/nebula/core/server/auth"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/authz/accessapi"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/extkv"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
)

// KeyEveryoneWrite is the workspace policy "an owner may give everyone edit access" (X36.5a, ADR 0004 section 6, user answer
// 2026-12-27: allowed by the owner's choice, an administrator can forbid it). It is an ordinary tenant setting, not on the security
// ratchet list (R50-06): an admin can forbid it and allow it again. The security levels (X37.4) will set it to false at strict and hardened.
const KeyEveryoneWrite = "sharing.everyone_write"

// The authorization engine (X36.3a). It is built before the modules that use it (file name order: wire_auth, wire_authz,
// wire_extkv) and shared through Services.Authz.
func init() {
	config.Default.Register(config.Key{Name: KeyEveryoneWrite, Type: config.Bool, Default: true, Tenant: true, Hot: true, Env: "NEBULA_SHARING_EVERYONE_WRITE",
		Description: "Whether the owner of an item (a dashboard) may give everyone in the workspace edit access to it. Viewing by everyone is always the owner's choice. Setting it to false does not delete grants already made: they stop counting beyond view access. An administrator can change it either way."})
	RegisterServeModule(ServeModule{Name: "authz", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			reg := authz.NewRegistry()
			for _, d := range append(extkv.ManagedTypes(), authz.CoreTypes()...) {
				if err := reg.Register(d); err != nil {
					return httpapi.Module{}, nil, err
				}
			}
			var dir authz.Directory = builtinDirectory{} // no identity module: only the built in roles are groups, nobody can be named
			var namer accessapi.Namer
			if env.Services != nil && env.Services.Identity != nil {
				d := identityDirectory{env.Services.Identity}
				dir, namer = d, d
			}
			cf := env.Config
			eng, err := authz.New(authz.Config{Dir: env.DBDir, Types: reg, Audit: auditFor(env.Services), Directory: dir,
				Policy: authz.PolicyFunc(func(ctx context.Context, _ string, _ string) bool {
					if cf == nil {
						return false // no configuration: the safe answer
					}
					return cf.For(ctx).Bool(KeyEveryoneWrite)
				})})
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			if env.Services != nil {
				env.Services.Authz = eng
				if env.Services.Identity != nil { // a grant never survives its person (docs/SHARING.md rule 5)
					claimUserData(env.Services.Identity, "authz", func(ctx context.Context, tenantID, userID string) error {
						return eng.RemovePrincipalGrants(ctx, tenantID, authz.KindUser, userID)
					})
					// groups, memberships, roles and bindings live in the identity database: every committed change bumps the
					// tenant's policy epoch, and a deleted group takes the grants made to it along (X36.3b)
					env.Services.Identity.OnAccessChange(func(ctx context.Context, tenantID string) error { return eng.BumpEpoch(ctx, tenantID) })
					// access an owner alone may lend (service identity use) is not handed out by adding someone to a group that holds it (R129-02)
					env.Services.Identity.SetMemberGate(func(ctx context.Context, tenantID, actorID, groupID string) ([]string, error) {
						refs, err := eng.CheckGroupMember(ctx, tenantID, actorID, groupID)
						if err != nil {
							return nil, authz.APIError(err)
						}
						out := make([]string, 0, len(refs))
						for _, r := range refs {
							out = append(out, r.String())
						}
						return out, nil
					})
					env.Services.Identity.OnGroupRemoved(func(ctx context.Context, tenantID, groupID string) error {
						return eng.RemovePrincipalGrants(ctx, tenantID, authz.KindGroup, groupID)
					})
				}
			}
			resolve := func(ctx context.Context, p tenant.Principal, typ, id string) string {
				if env.Services == nil || env.Services.KV == nil {
					return id
				}
				return env.Services.KV.ResolveManaged(ctx, p, typ, id)
			}
			provisioned := func(ctx context.Context, tenantID, typ, id string) bool {
				return env.Services != nil && env.Services.KV != nil && env.Services.KV.Provisioned(ctx, tenantID, typ, id)
			}
			mod := accessapi.Module(eng, namer, resolve, accessapi.WithProvisioned(provisioned))
			return mod, eng, nil
		}
	}})
}

// identityDirectory adapts the identity service to authz.Directory. A group is local:<name>, idp:<name>, a role name (grants made
// before local groups existed) or the bare name of a local group.
type identityDirectory struct{ s *auth.Service }

func (d identityDirectory) ResolvePrincipal(ctx context.Context, tenantID string, kind authz.Kind, name string) (string, bool, error) {
	switch kind {
	case authz.KindUser:
		id, _, ok, err := d.s.LookupUser(ctx, tenantID, name)
		return id, ok, err
	case authz.KindGroup:
		return d.s.ResolveGroup(ctx, tenantID, name)
	}
	return "", false, nil
}

func (d identityDirectory) DisplayName(ctx context.Context, tenantID string, kind authz.Kind, id string) string {
	if kind == authz.KindUser {
		return d.s.UserName(ctx, tenantID, id)
	}
	return ""
}

func auditFor(s *Services) authz.Auditor {
	if s == nil {
		return nil // no auditor: the engine refuses to change a grant (fail closed)
	}
	return strictAudit{s}
}

// builtinDirectory is the directory of a server without the identity module: people cannot be resolved (so cannot be shared with by
// name), the built in roles are the groups.
type builtinDirectory struct{}

func (builtinDirectory) ResolvePrincipal(_ context.Context, _ string, kind authz.Kind, name string) (string, bool, error) {
	return name, kind == authz.KindGroup && auth.IsBuiltinRole(name), nil
}
