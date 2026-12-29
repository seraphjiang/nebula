# Authorization: model, rules, API and admin UI (design, X36.1)

Built so far: see "As built" in the ADR (X36.3a engine, X36.3b groups, roles, bindings, the `execute` action and the `run` scope, X36.4a/b the Access page: matrix by person and by resource, groups and roles editors; the matrix is computed in the browser, there is no `matrix` operation yet). Section 10 lists the `/v1/access/*` operations; a workspace workflow holds `execute` for nobody (WORKFLOWS 9.1, R58-08); a bare name in an access list must mean one thing, so a role and a local group cannot share a name and a role cannot start with `idp:` or `local:` (R58-04, R58-06; the Share dialog, X36.5b, must show the resolved target: "role ops" or "group local:ops"); `matrix`, `simulate`, `history`, `me/access`, `grants:add` and owner transfer are still to build.

Design only. Decision record: `docs/adr/0004-authorization-and-sharing.md`. What a person sees and may do when sharing: `docs/SHARING.md`. Evidence and gaps found: `docs/AUTHORIZATION-AUDIT.md`. Findings S-031 to S-048: `docs/SECURITY-DESIGN-REVIEW.md` section 7b. Today's scopes and tokens: `docs/INTERFACES.md`, `docs/PROVISIONING.md`.

## 1. Concepts

| Term | Meaning |
|---|---|
| Principal | Who acts: a user, a service identity, or (internally) the system. Built from the credential: tenant, id, groups, ceiling scopes. |
| Resource | `(tenant, type, id)` with an owner and an optional parent. Types are registered by core and by extensions. |
| Action | What is done: the six levels `visible read write delete share admin`, plus type specific actions (`query`, `use`, `run`, `export`). |
| Level | An action bundle used in sharing: `visible < read < write`; `delete`, `share` separate; `admin` all. |
| Role | A named set of type permissions. Template roles ship; admins copy them. |
| Binding | Role to principal (user, group, service). The OpenSearch role mapping. |
| Grant | Object level ACL entry: resource, principal, level, who granted, when. |
| Ceiling | The scopes of a token or OAuth grant: can only remove access. |
| Epoch | Per tenant counter bumped on any change; cache key. |

## 2. Resource types and actions

A type is declared once (core in Go, extensions in the manifest):

```jsonc
{ "type": "nebula.dashboards.dashboard",        // namespace = extension id (core types: core.*)
  "title": "Dashboard", "plural": "Dashboards",
  "actions": ["visible","read","write","delete","share","admin"],   // default; add type specific ones
  "parent": "nebula.dashboards.space",           // optional: grants on the parent are inherited
  "sharing": { "everyone": "read", "groups": true, "users": true },  // ceiling the owner may use; "none" disables
  "adminAccess": "implicit",                     // implicit | audited | none
  "auditReads": false,
  "ownerField": "createdBy" }                     // informational; the engine stores the owner itself
```

Core types and their `adminAccess`: `core.datasource` (implicit; extra action `query`), `core.extension` (implicit), `core.token` (implicit: admin revokes, never reads the secret), `core.service` (identity, extra action `use`), `core.agent-session` (none), `core.feedback` (audited), `core.journey` (audited), `core.aimodel` (implicit; `use`), `core.job` and `core.report` (implicit; `run`), `core.config`, `core.flag`, `core.audit`, `core.access` (implicit; the access system governs itself, `access-admin` role). Secrets (provider keys, registry credentials, vault values) are `none`: replace and delete only.

## 3. Principals

- **Users**: from login, proxy or OIDC. Disabled users fail at step 1 of evaluation.
- **Groups**: `local:<name>` created in the UI or API; `idp:<name>` from the verified claim of the IdP (or the trusted proxy header the operator configured). IdP groups are read only and are the OpenSearch backend roles. A local group cannot take an `idp:` name. Groups do not nest in v1 (an explicit non goal; flat groups are explainable).
- **Built in groups**: `everyone` (all active users of the tenant), `services` (all service identities).
- **Service identities** (X35): no interactive login; tokens only; carry roles, grants and an `expires`. Their tokens have the identity as principal and the credential ceiling as usual. Creating, rotating, disabling them is `core.service` admin. `use` lets a person bind a job to it.

## 4. Roles, templates and action groups

Role document:

```jsonc
{ "name": "dashboard-author", "template": false, "permissions": [
  { "type": "nebula.dashboards.dashboard", "actions": ["read","write","delete","share"], "scope": "own" },
  { "type": "nebula.dashboards.dashboard", "actions": ["read"], "scope": "all" },
  { "type": "core.datasource", "actions": ["query"], "ids": ["prod-metrics","logs-*"] } ] }
```

`scope`: `all`, `own` (objects the principal owns), or a list of ids/patterns (`*` suffix globs only; no regex). Templates (immutable): `admin`, `editor`, `member`, `viewer` (as today), `dashboard-author`, `datasource-user`, `auditor` (read `core.audit` and `core.access`), `access-admin`, `service-reader`, `service-writer`. A role may declare `ceiling: ["read","query"]` for service use.

Action groups shown in the UI: Viewer (`visible`, `read`), Editor (+`write`), Manager (+`delete`, `share`), Admin. Presets over the six atoms; custom groups are roles, not another concept.

## 5. Evaluation

Defined in the ADR section 7. Pseudocode:

```go
func (e *Engine) Can(ctx context.Context, p Principal, action string, r Ref) Decision {
    x := e.expand(p)                       // groups, bindings, epoch (cached)
    if r.Tenant != p.Tenant            { return deny404() }
    if !p.Ceiling.Allows(action, r)    { return deny403("credential_scope") }
    t, ok := e.types.Get(r.Type)       // enabled and approved for the tenant and user
    if !ok || !t.Enabled(p)            { return deny404() }
    if e.rolePermits(x, t, action, r)  { return allow(via("role")) }   // all | own | pattern
    if r.Owner == p.ID                 { return allow(via("owner")) }
    if e.aclPermits(x, r, action)      { return allow(via("grant")) }
    if t.Parent != "" && e.aclPermits(x, r.Parent, action) && t.Inherit { return allow(via("parent")) }
    if e.aclPermits(x, r, "visible")   { return deny403(hint) }        // may know it exists
    return deny404()
}
```

`Decision` carries the reason chain (which role, grant or owner rule, used by the simulator and the audit). Admin handling: the built in `admin` role carries `all` permissions on every type except `adminAccess: none` types, and `audited` types allow admin and write an audit row (with the optional reason).

## 6. Rule per operation and the CI test (answers S-032)

Every operation in `api/openapi.yaml` gets `x-nebula-authz`:

```yaml
x-nebula-scope: write              # the credential ceiling, unchanged
x-nebula-authz:
  type: core.datasource            # resource type (or "none" with a reason, see below)
  action: write                    # action checked
  id: path.id                      # where the resource id comes from: path.<param>, body.<field>, query.<param>, none (collection)
  list: true                       # collection reads filter results by AccessPredicate; no per row call
  create: { parent: body.space }   # a create checks the type permission (and the parent), the creator becomes owner
```

Collections: `list` operations are authorized as "visible items only"; create operations check the create permission of the type. Operations that are not about a resource declare `type: core.self` (the principal itself: `getMe`, own tokens), `type: core.public` (health only) or `type: none` plus `reason:` text (static catalog data, such as `listQueryLanguages`); `none` is reviewed in the audit table and counted (budget in the test, a new one needs a reason a reviewer accepts).

The **CI test** (`tests/contract/authz-rules.test.mjs` plus a Go test `core/server/httpapi/authz_rules_test.go`, X36.2c) fails when:

1. an operation in the spec lacks `x-nebula-authz`, names an unknown type or action, or names an id source that is not a path, query or body field of the operation;
2. an MCP tool (every operation with `x-nebula-mcp`) is not covered, or is `readOnly` while its action is a write action;
3. a route is mounted by a module (`ExtraRoutes`, `mountModuleRoutes`, `/v1/x/...`) that is not declared in the same table (module routes must be declared with the same keys in `httpapi.Module.Routes`; the server refuses to start otherwise);
4. an operation with a `none` rule is not on the reviewed list, or the `none` count exceeds the budget;
5. a spec operation with a resource id (a path parameter named `id` or ending in `Id`) is `none`;
6. an operation's scope is weaker than its rule needs (a `write`, `delete`, `share` or `admin` action behind `read`);
7. a handler or service calls a store method that takes an id without an authz handle (a `core/secscan` Go rule: `store.Get(ctx, id)` in `httpapi` handlers, tools and jobs must be preceded by `authz.Check` or come through `authz.Scoped`; findings go to `docs/SECURITY-SCANNING.md` rules);
8. a negative runtime test: for each operation with a resource, a principal without any grant gets `404` (or `403` when `visible`), and a principal of another tenant gets `404` (generated from the spec, run against the real binary in `tests/e2e`, `NEBULA_TEST_MODE`).

The runtime enforcement is in `Server.execute`: after the scope check and validation, before the handler, `authz.Check(ctx, rule, req)` runs for every operation, REST and MCP alike, so a handler can no longer be reached without it. Handlers that need the loaded row (to look at its `parent`) call `authz.Scoped(ctx).Get(...)` which re-checks. For creates the engine records ownership in the same transaction as the row. Authorization failures use `apierr` with codes `not_found` (hidden), `forbidden_resource` and `insufficient_scope`, and a hint that never names who could grant it unless the caller has `visible` (then: "Ask the owner" and the owner display name).

Idempotency: the key includes the user, the credential and the operation, and the authorization check precedes the lookup (S-031).

Tokens and the empty data source list (R91-02): at run time an API token with an empty `datasources` list reaches no data source (`MayUseDatasource`: empty is none, `*` is all). The revoke check (`tokenHeld`, P11-01) reads the empty list as `*` on purpose: an administrator who holds fewer data sources than all of them cannot revoke or list as revocable (`canRevoke: false`) a token whose list is empty. The check is stricter than the run time rule and never looser.

## 7. Caching, revocation, performance

Tables: `authz_resources(tenant,type,id,owner,parent,created)`, `authz_grants(tenant,type,id,principal_kind,principal,level,granted_by,granted_at)`, `authz_groups`, `authz_group_members`, `authz_roles`, `authz_bindings`, `authz_epoch(tenant, n)`, `authz_history`. Resource rows live beside the data row (same transaction) so owner and ACL cannot diverge.

- Principal expansion is cached by `(tenant, principal, epoch)`; the cache is dropped on any epoch change. Single node: exact. Several nodes: epoch read at most every `authz.cache_ttl` (default 5 s, max 30 s), documented as the revocation window.
- Streams (SSE, agent runs, jobs) re-check at every step.
- Lists: `AccessPredicate(ctx, type, action)` returns SQL (`owner = ? OR id IN (grants of my principals) OR role scope`) that stores AND into their queries; for non SQL sources `Filter` takes a page of ids. Budget: a list of 1000 items with 200 grants must stay within 5 ms added (`tests/perf`).
- Evaluation of `can` for one resource is two indexed reads at most after the cache.

## 8. Audit

Audit rows (`core/server/audit`, never content): every grant added, changed or removed, every role, binding, group, membership and ownership change (before and after, actor, request id, source `ui`, `api`, `migration`, `import`), every denial (sampled per principal and per minute beyond 20, count kept; grant changes are never sampled), reads of types with `auditReads` or `adminAccess: audited`, simulator use, break glass. Change history is the same data, shown as the "History" tab (section 9) with undo for a single grant change (writes a new row).

## 9. Admin UI (design)

A single page `Access` (route `/access`, core extension `nebula.access`, admin and `access-admin` only), four tabs, three principles: a question first ("Who can see this dashboard?"), a safe default on every control, and an explanation for every decision.

1. **Who can do what** (the matrix). Rows: people and groups (search, filter by group, role, state). Columns: resource types (Dashboards, Saved queries, Data sources, Extensions, Alerts, Reports, Journeys, Access). Each cell shows the strongest level (none, view, edit, manage, admin) from roles; hover shows why (role name, group). Click a cell: a side panel with the roles and grants behind it and a one click "Change" using presets. Toggle "by person" or "by resource" (pivot: choose a resource, see who can reach it and through what, with a link to its Share dialog).
2. **Groups and roles**. Groups: members, source (local or IdP badge), roles bound. Roles: template gallery with a one line description and "Use this template"; the permission editor is a list of type rows with checkboxes for the six levels and a scope selector (all, own, selected), not a JSON editor (JSON view for export and import).
3. **Simulator**. "Can [person or service] [action] [resource]?" with type ahead for all three; answer "Yes, because they are in group Ops, which has role Dashboard author" or "No, nothing grants it. Fix: add the group to role X" with a button that opens the matching dialog prefilled. It also answers "What can [person] see?" (counts per type). Admin only, audited (S-048).
4. **History**. Who changed what and when, filter by person, target, type; export; "Revert this change" for single changes.

Easy defaults: new tenants start with the four built in roles, a group `Everyone` and the template roles; a "Share with workspace" policy per type with presets "Private (nobody)", "Read only", "Allow edit" (default at the `open` and `standard` levels, the owner chooses; forbidden by the `strict` and `hardened` levels, ADR 0005); a first run checklist ("Add an admin group, review shared dashboards"); warnings in plain words for risky changes (granting write to everyone, removing the last admin, a service identity with admin). All strings obey the "no developer vocabulary" rule (`AGENTS.md` section 6). Help topic `access` and a quick tour (`docs/HELP.md`), a11y spec in light and dark, keyboard operable matrix.

Delegation: role `access-admin` can manage groups, bindings and grants but not extensions, config, vault or raising its own roles to `admin` (the engine refuses privilege escalation: you cannot grant a role containing a permission you do not hold).

## 10. API (additive, `/v1/access/...`, all `core.access`)

| Operation | Scope | MCP |
|---|---|---|
| `GET /v1/access/types` (registered types, actions, sharing limits) | read | tool |
| `GET/POST /v1/access/groups`, `GET/PATCH/DELETE .../{id}`, members add/remove | admin | read tools; writes need approval |
| `GET/PUT/DELETE /v1/access/roles/{name}`; templates `GET /v1/access/role-templates` | admin | same |
| `GET/PUT/DELETE /v1/access/bindings` | admin | same |
| `GET /v1/access/matrix?by=person\|resource&type=` | admin | tool |
| `POST /v1/access/simulate` `{principal, action, resource}` | admin | tool |
| `GET /v1/access/history` | admin | tool |
| `GET/PUT /v1/resources/{type}/{id}/grants` (read or replace ACL), `POST .../grants:add`, `DELETE .../grants/{principalKind}/{principal}` | needs `share` on the resource (resource rule) | tool, approval for writes |
| `POST /v1/resources/{type}/{id}/owner` (transfer) | `admin` on the resource | approval |
| `GET /v1/resources/{type}/{id}/access` (effective access list: who can do what, for the Share dialog) | `share` or `admin` | tool |
| `GET /v1/me/access` (my effective permission per type, for the UI to hide controls) | read | tool |

All writes have `dryRun`, `Idempotency-Key`, validate that principals exist in the tenant, and bump the epoch in the same transaction as the grant change; the audit row goes to the separate audit database just before that transaction commits (no change without a row; a failed commit can leave a row for a change that did not happen, R50-07).

## 11. Extensions (SDK and host)

- Manifest: `contributes.resources[]` (section 2); install dialog lists the types the extension will own; permission `resources:<type>` (and the mirror for consumers: `resources:read:<type>` for an extension that reads another's, like `kv:read:<id>` today).
- SDK (`packages/sdk/src/access.ts`): `ctx.access.can(action, ref)`, `ctx.access.grants(ref)`, `ctx.access.share(ref, entries)`, `ctx.access.openShareDialog(ref)` (the shell draws the dialog, so extension code cannot fake it, same pattern as `ctx.ui.openDialog`), `ctx.access.list(type, {action})`. The calls go to the host API which uses the session's principal; there is no principal argument.
- WASM host function `authz.can(type, id, action)`; guest server routes declare their type and action in the manifest and the host enforces it before the guest runs (S-035).
- Storage: `ctx.storage` documents get a type (`documents` by default); `set` accepts `{ acl }` optionally; scope `tenant` is sugar for "grant `everyone` read and role admin write" and stays for compatibility.
- Conformance kit: `conformAccess` (testkit) checks that an extension never lists or fetches an object without a `can`-aware API, that its types are declared, and that sharing dialog calls are used.

## 12. How X33, X34 and X35 use it

| Feature | Types | Checks |
|---|---|---|
| X33 journeys | `core.journey` (audited admin access, owner = person, `auditReads`) | Ingest creates with owner; replay and RCA evidence builder call `Filter` for every source and cap by what the requester can read; AI use `core.aimodel:use`; the model call is made with the requester's reach only. |
| X34 alerting | `nebula.alerting.rule`, `nebula.alerting.group`, `nebula.alerting.silence`, `nebula.alerting.policy`, `core.channel` (built in X34.2a, `authz.AlertRuleType` and the others) | A rule is owned by its author; create needs `write` (or the token scope `alerts:write`) and `query` on its datasources at save; evaluation runs as the group's bound service identity capped by the author's live rights. Approving or pausing a group is `write` plus step-up (four eyes at `hardened`), no extra action. A silence needs `write` on every rule it selects (the service checks, the type only lets the author create). The routing policy is admin only and never shared with everyone. A channel has the action `use` (never implied, never for everyone; a token needs `admin`), secrets are `none`, and routing or sending to a channel needs `use`. Token scopes `alerts:read`, `alerts:write`, `alerts:silence`, `alerts:admin` are ceilings on these types only (`TypeDef.Ceilings`); `alerts:write` carries `alerts:read`, `alerts:admin` carries the three, `admin` carries all four, `notify:send` is never implied; a service identity holds none of them. |
| X35 scheduler, reports | `core.job`, `core.report`, `core.service` | Bind `runAs` needs `use`; each run `can(identity, run, job)` and `can(identity, read, each source)`; report delivery to a recipient without `read` needs admin acknowledgement; cloud scheduler adapters only get the job id and the identity's short lived token (never a person's). |
| Search | indexes titles | Query time `Filter` (S-043). |
| Agent and MCP | tools | The tool call runs as the user (ceiling plus roles); tool results come from `can` aware services; `approve:auto` unchanged. |

## 13. OpenSearch Security import (X36.6, `docs/MIGRATION.md` integration)

Input: `roles.yml`, `roles_mapping.yml`, `action_groups.yml`, `tenants.yml`, `internal_users.yml` (names only, never hashes), or the security REST API. Mapping:

| OpenSearch | Nebula | Fail closed |
|---|---|---|
| role `cluster_permissions` `cluster_all`, `cluster:admin/*` | `admin` template if `*`, else listed types as unmapped | unmapped dropped, listed |
| `index_permissions` patterns and `allowed_actions` | `core.datasource` permission with index conditions per datasource type; `read`, `search`, `indices:data/read/*` map to `query`; `crud`, `write` to `query` plus write on the datasource type only where the connector allows writes; `indices_all` is reported (a datasource admin is not an index admin) | unknown action strings dropped |
| `dls` / `fls` / `masked_fields` | row filter, field mask on the permission, only if the connector declares `rowFilter` / `fieldMask` (X36.8), else the role is imported without that datasource and the report says so | never imported as unrestricted |
| `tenant_permissions` (`kibana_all_read`, `kibana_all_write`) | `core.space` per tenant: read or write on the space; `__user_only` becomes owner only; `global_tenant` becomes the `everyone` grant | custom tenants become spaces with no grants until a binding exists |
| `roles_mapping` `users`, `backend_roles`, `hosts`, `and_backend_roles` | bindings to users and `idp:` groups; `hosts` reported and ignored; `and_backend_roles` becomes a group only if the IdP supplies it, else reported | no binding without a matching principal |
| built in roles (`kibana_user`, `all_access`, `readall`, ...) | `viewer`, `admin`, template per name; unknown ones reported | |
| saved object ownership and sharing | dashboards imported by the migration tool (`docs/MIGRATION-QUERIES.md`) get owner = importing admin, grants per tenant mapping above | |

The import is a plan first (a report of mapped, dropped, widened-and-confirmed) and never applies a permission broader than its source (S-046).

## 14. Migration of existing data

ADR 0004 section 10 is the contract; this is the procedure. `nebula access migrate [--dry-run]` (also run at first start of the version): (1) snapshot `auth`, `extkv`, `datasource`, `agent` databases; (2) create epoch, types, resources for every existing row (extkv documents, datasources, feedback, sessions, tokens) with the owners listed there; (3) translate roles and group mappings; (4) write `authz_history` rows with source `migration`; (5) run the in process oracle on a sample of up to 10 000 (principal, operation, resource) triples and refuse to finish if any new decision is more permissive; (6) switch the engine on. The report states counts and every exception. Rollback is restoring the snapshot (the old tables remain for one release, read only).

Snapshot retention (R51-01). The copy of the moved extension documents (`ext_kv_snapshot` in `extkv.db`) holds personal dashboard content, so it is not kept forever: runs older than `extensions.migration_snapshot_retention` (default 30 days, `0` keeps them) are deleted at every server start together with their saved reports; `nebula access snapshot purge [--all | --older-than 24h]` deletes them on demand. The copies also go with an extension uninstall (purge), with a removed user (erasure hook `OnUserRemoved`) and with `extkv.Service.PurgeTenant` (to be called by the tenant delete flow when one exists; there is none yet).

Migration reports (R52-04). The saved report of a run (`ext_kv_migrations`) lists, for each moved document, the tenant, the old and new key and the owner's person id, but no document content. It is not edited when a person is erased: the owner ids and keys in it stay until the run's retention window ends (30 days by default, `extensions.migration_snapshot_retention`) or an operator runs `nebula access snapshot purge`; a set retention of `0` keeps them until purged. Operators who must erase a person's ids at once run the purge command with `--all` after the erasure. `PurgeTenant` has no caller today: whoever builds the tenant delete flow must call it (the same goes for any other per-tenant store listed in this document), and its review must check that it does.

Rows that reappear after the move (a restore of an old backup, an older binary writing again) are not visible to anyone until an operator runs `nebula access migrate` (safe default: the start check runs once and leaves a marker, R51-05).

## 15. Testing and security checks

Unit: evaluation table tests (every step, deny by default, ceiling, parent, `none`, tenant), epoch invalidation, last admin guard, grant escalation refused, no explicit deny. Property test: random grants, `Filter` equals per row `Can`. Contract: section 6. e2e: two users, shared dashboard, revoke, immediate denial (no cache window on one node), cross tenant negative, replay of S-031. Mutation checks per `AGENTS.md` section 8 on the step order, the ceiling, the `everyone` expansion and the owner step. Security review of the built system is X36.9 (second pass: ingest paths of every store, search, export, agent tools).

## Data source lists of roles (P10-14, X25.86)

The data source list of a role is a limit, also for a role that carries the `admin` scope. A principal is unrestricted only when one of its roles lists `*` (the built in `admin` role does; an operator configured proxy administrator keeps every data source). What a person may hand out (binding, role, group membership, user roles, token) never exceeds the scopes and the data sources they hold; the refusal is `403 escalation_refused` (tokens: `datasource_escalation`) and is audited as a denied row. An empty list means no data source.
