# Feature flags

Flags turn behaviour on and off without a deploy. Definitions come from three places, most specific first:

1. **Tenant definition**, stored with `PUT /v1/flags/{key}` (admin). Affects only that tenant.
2. **Platform definition**, the list in config key `flags.global` (see `docs/CONFIG.md`). Hot reloadable. This is the only place a rule can target other tenants.
3. **Code declaration**, `Service.Declare(flags.Def{...})`. The default can be changed by config key `flags.defaults` (`key=variant`, `on`/`off` for booleans).

## Kill switches (win over everything)

- config `flags.kill`: list of flag keys served their kill variant (`off` for booleans) to everyone.
- a definition with `"kill": true` does the same for that flag.
- config `flags.enabled=false`: every flag serves its default, rules are ignored.

## Definition

```json
{
  "kind": "variant",
  "variants": ["classic", "new"],
  "default": "classic",
  "rules": [
    { "users": ["alice"], "serve": "new" },
    { "tenants": ["acme"], "roles": ["admin"], "serve": "new" },
    { "percent": 10, "by": "user", "serve": "new" }
  ]
}
```

Booleans use `"kind": "boolean"` and the variants `on` and `off` (default `off`). Rules are tried in order, first match wins. A rule matches when every selector it sets matches (tenants, roles, users) and, if `percent` is set, the subject falls in that slice. Buckets are `sha256(flagKey, id) mod 10000`: stable across restarts, independent between flags, and raising the percentage only adds subjects. `by: tenant` buckets whole tenants instead of users.

## Evaluation context

Built from the authenticated principal: tenant, user id and roles. Without a principal only platform and code definitions apply.

## Using flags

Go (core and extensions):

```go
svc.Declare(flags.Def{Key: "search.new-ranker", Kind: flags.Boolean})
if svc.Enabled(ctx, "search.new-ranker") { ... }
ns := svc.Namespace("acme.ext") // an extension may only touch keys under its prefix
```

UI shell: `GET /v1/flags/evaluate` returns `{"flags": {"<key>": {"enabled": true, "variant": "on", "reason": "rule[0]"}}}` for the caller.

Admin API (scope `admin`, writes accept `dryRun=true`, MCP writes require approval): `GET /v1/flags`, `PUT /v1/flags/{key}`, `DELETE /v1/flags/{key}`. Every change is reported to the `config.Auditor` the server was given.
