# Extension dependencies and points (X15, ADR 0001)

Core knows two generic mechanisms: dependencies and extension points. Everything else (a migration framework, a data-source family) is an extension that owns its interface.

## Manifest
- `dependencies[]`: `{id, range?, api?, points?: {pointId: range}, optional?}`. At most 64. `range` is an npm-style range on the dependency's version; `api` on its `provides.apiVersion`.
- `provides`: `{apiVersion, points: [{id, version, title?, description?, schema, maxContributions?}]}`. Point ids look like `owner.name` (`^[a-z][a-z0-9-]*(\.[a-z][a-z0-9-]*)+$`). `schema` is a JSON Schema every contribution must satisfy. `maxContributions` defaults to 100.
- `contributes.points`: `{pointId: [contribution, ...]}`. The owner must be a declared dependency with a `points` range.

## Rules (enforced by `core/server/extdeps`)
- Install and enable resolve dependencies first. Missing, out-of-range, cyclic and policy-weakening graphs are refused with problems: `missing_dependency`, `version_out_of_range`, `missing_point`, `dependency_cycle`, `policy_conflict`, `point_conflict`, `point_owner_not_dependency`, `invalid_contribution`, `too_many_contributions`.
- A dependency cannot have a weaker policy than its dependents (blocked < opt-in < default-on < required).
- Disable and uninstall are refused with `has_dependents`; a cascade needs `cascade: true` plus the confirm token from the plan. Updates re-check the graph. State is per tenant and every decision is audited.
- Sources (R17): the same id in several registries is never picked silently. Offers carry source, trust (builtin > operator > tenant) and digest. Different digests give `ambiguous_source` until the admin picks via `sources`; a dependency from a less trusted source than its dependent gives `untrusted_source`. The plan pins source and digest per step; the confirm token covers them and execution fails with `plan_changed` if anything moved.
- Limits: `extensions.deps.max_steps` (64), `extensions.deps.max_depth` (16), `extensions.deps.lookup_timeout` (15s). Beyond them: `graph_too_large`, `lookup_timeout`.

## API
`POST /v1/extensions/plan` (admin, dry run, MCP read-only), `GET /v1/extensions/{id}/dependencies`, `GET /v1/extension-points`. Install: `withDependencies` + `confirm` (else 409 `dependencies_required`). Delete / policy patch: `cascade` + `confirm`.

## Frontend SDK
`ctx.points.provide(pointId, {onContribution, onImplementation})`, `ctx.points.contribute(pointId, key, impl)`, `ctx.points.version(pointId)`. Static contributions come from the manifest and are validated by the server (authoritative) and by a JSON Schema subset in the browser. Contributing to an absent owner throws: optional-dependency contributors should wrap it in try/catch. See `extensions/points-owner` and `extensions/points-contributor`, and `docs/ISOLATION.md`.

## Core points: `explorer.row-actions` (G4.1)
Owner `nebula.explorer`, version 1. A contribution is `{id, label, route}`: `id` `^[a-z][a-z0-9-]{0,30}$`, `label` up to 40 characters, `route` an own path template up to 200 characters (`/traces?service={service}`). `{field}` is replaced by the URL-encoded value of that field of the row; a row without a plain value for it does not show the action, and a result that is not an own path is never followed. A route with a `.` or `..` segment (also `%2e`), a backslash or a bad escape is refused (R165-01): by the manifest schema, by the filler for each row, and by the shell navigate. At most 20 contributions. Contribute by manifest only (`dependencies[].points` `{"explorer.row-actions": "^1.0.0"}` and `contributes.points`); the sample is `extensions/explorer-actions-sample`. The shell reads `GET /v1/extension-points` again after every extension write on its screens, so enabling or disabling a contributor changes the menu without a reload. Not in v1: a `command` contribution (an extension cannot run a command by id yet).
