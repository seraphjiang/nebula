# ADR 0004: authorization for every API, resource sharing and the access control UI

Status: proposed (backlog X36.1), 2026-12-27. Amended 2026-12-27 by the user's answers (no explicit deny entries in v1, everyone can edit by owner choice, `/openapi.json` and `/llms.txt` need a credential by default, migration preserves today's behaviour; see ADR 0005 section 3) and by ADR 0005 (security levels, policy engine and cache in `docs/POLICY-ENGINE.md` supersede section 7 where they differ; extension conformance). Design only: nothing here is built. Details: `docs/AUTHORIZATION.md` (model, rules, API, admin UI), `docs/SHARING.md` (what a person sees and may do), evidence: `docs/AUTHORIZATION-AUDIT.md`, findings S-031 to S-048 in `docs/SECURITY-DESIGN-REVIEW.md` section 7b. The user's request is in `docs/REQUIREMENTS.md` ("Authorization for every API, sharing and an easy access control UI"). Builds on ADR 0001 (extensions), ADR 0002 (visualizations), ADR 0003 (journeys, AI models); service identities come from X35.

## 1. Context

What exists (audit, `docs/AUTHORIZATION-AUDIT.md`): the tenant comes from the credential (strong); every operation has one scope (`read`, `write`, `query`, `agent`, `admin`) checked in one place (`Server.execute`, shared by REST and MCP); a role is a fixed list of scopes plus a datasource allowlist; groups exist only as IdP group names mapped to roles. There is no resource model: five services wrote their own ownership check (datasources by allowlist, agent sessions, tokens, feedback, extension storage owner key) and everything else is scope only. Stored documents (dashboards, saved queries) are either private to the author or readable by the whole workspace and writable by admins only. A missing `x-nebula-scope` silently becomes `read` or `write`, and idempotent replay skips authorization (S-031).

Four coming features multiply the problem: journeys (private by nature, ADR 0003), alert rules, jobs and reports that run as a service identity (X35), and AI use (budgets, confirmation).

## 2. Decisions

1. **One central, deny by default check**, `can(principal, action, resource)` in `core/server/authz`, called by every service, by the HTTP layer for every operation and MCP tool, and by extensions only through the SDK or the WASM host (never an implementation of their own). Authentication stays as is.
2. **Two layers.** (A) *Type level permissions* in **roles**: "this role may `read` all dashboards, `write` own, `query` datasources A and B". This is the OpenSearch Security role. (B) *Object level grants* on a **resource**: owner plus an ACL of (principal, level). Access is the union of what A and B allow; there is no explicit deny in v1 (section 5).
3. **Levels**: `visible`, `read`, `write`, `delete`, `share`, `admin`. `read` implies `visible`; `write` implies `read`; `delete` and `share` are separate (a writer cannot delete or share unless given them); `admin` implies all and also moves ownership. A resource type may add its own actions (`query` on a datasource, `use` on a service identity, `run` on a job) that sit beside the six.
4. **Principals**: user, group, service identity (X35), and two built in groups: `everyone` (all users of the tenant, not service identities) and `authenticated-services`. Groups are local or imported from the IdP (the OpenSearch "backend roles").
5. **Default is owner only.** A resource a person creates has that person as owner (all levels) and an empty ACL; nothing else gives access except a role with a type level permission and the tenant admin rule for types that allow it. Sharing adds ACL entries.
6. **Extensions declare resource types** in the manifest (`contributes.resources`); core registers them under the extension's namespace; extensions authorize through `ctx.access` / host function `authz.can`, never with their own tables.
7. **Every operation and MCP tool must carry an authorization rule** (`x-nebula-authz`: resource type, action, how to find the resource id); a CI test fails otherwise. Scopes remain, as the **ceiling of a credential** (a token or OAuth grant can never exceed its scopes), and as the coarse default of the built in roles.
8. **Admin UI and per user sharing UI** on the same engine; both write the same tables; every change is audited with before and after.
9. **Behaviour preserving migration**; no resource becomes more visible than it is today (section 10).
10. **Follow OpenSearch Security** for the vocabulary and the import (section 5), deviate where a deny by default product with extension resources needs it, and say so.

## 3. The model in one picture

```
 credential (session, token, grant) ---> Principal {tenant, user|service id, groups, ceiling scopes}
                                              |
 HTTP op / MCP tool / SDK / WASM host --> can(principal, action, resource)
                                              |  1 tenant match   2 ceiling   3 type enabled for tenant
                                              |  4 role permissions on the type (all | own | pattern)
                                              |  5 owner   6 ACL (user, group, everyone)   7 parent (folder)
                                              v  allow | deny(visible? 404 : 403)   + audit
 stores: resources(tenant,type,id,owner,parent)  grants(resource,principal,level)  groups  roles  bindings  history
```

Resource reference: `(tenant, type, id)`, type `<namespace>.<name>` (`core.datasource`, `nebula.dashboards.dashboard`, `nebula.alerting.rule`). Core types: `core.datasource`, `core.extension`, `core.token`, `core.service`, `core.agent-session`, `core.feedback`, `core.journey`, `core.aimodel`, `core.config`, `core.audit`, `core.access` (this system itself), `core.job`, `core.report`.

## 4. Principals, roles, role templates

- **User**: id, name, state (active, disabled), groups. **Group**: local (managed in Nebula) or IdP (members come from the token claim at login, read only in the UI). **Service identity**: no password, credentials are tokens bound to the identity, created by an admin, never a person's session; it has roles and grants exactly like a user, plus `expires`, `owner team`, and `use` control (section 8).
- **Role** = named set of type permissions: `{type, actions[], scope: all | own | ids/patterns, conditions?}`. Built in roles keep their names and scopes (`admin`, `editor`, `member`, `viewer`) so nothing changes for operators; they are immutable **role templates** that the admin copies and edits. More templates: `dashboard-author`, `datasource-user` (query a list), `auditor` (read audit and access history, nothing else), `access-admin` (manage groups and grants but not extensions or config), `service-reader`, `service-writer`. A role may be bound to a user, group or service identity (**role binding**, the OpenSearch "role mapping").
- **Action groups** (OpenSearch term): named bundles of actions, shown in the UI as the levels `Viewer` (`read`), `Editor` (`read`, `write`), `Manager` (`read`, `write`, `delete`, `share`), `Admin`. The six levels are the atoms; action groups and templates are presets over them.
- The `admin` scope in a role is kept as a super user of the tenant for compatibility (all core types, all actions) except types marked `adminAccess: none` or `audited` (section 7).

## 5. Where we follow OpenSearch Security and where we differ

| OpenSearch Security | Nebula | Differences and reasons |
|---|---|---|
| Role: `cluster_permissions`, `index_permissions` (patterns, `allowed_actions`, DLS, FLS, masked fields), `tenant_permissions` | Role: type permissions (`core.datasource` with an id or pattern list and actions, any resource type). Cluster permissions map to `core.*` admin types. Index patterns map to datasource id plus index/pattern conditions (connector specific, `docs/AUTHORIZATION.md` section 13) | Type based instead of path based, because extensions add resource types. Wildcards stay patterns, never regex on actions. |
| Role mapping: `users`, `backend_roles`, `hosts`, `and_backend_roles` | Role binding: users, groups (IdP groups are the backend roles), service identities. `and_backend_roles` imports as a group intersection group or is reported. | No `hosts` (a client address is not an identity; use a proxy or network policy). |
| Action groups (`read`, `write`, `crud`, `indices_all`...) and single permission strings (`indices:data/read/search`) | Actions per type (`core.datasource:query`), action groups as bundles, six common levels | Our action names are stable and typed per resource type; import maps the known OpenSearch groups and strings and reports the rest. |
| Tenants (Global, Private, custom) for Dashboards saved objects, with read/write per tenant | **Spaces**: a resource type `core.space` that groups dashboards and saved queries (parent of its children, ACL inherited). Global becomes the `everyone` grant, Private becomes owner only | The Nebula tenant is a hard isolation boundary (one customer, one data set); an OpenSearch tenant is a soft grouping of saved objects. We do not weaken the hard boundary, so OpenSearch tenants import as spaces. |
| Document level security (query), field level security (include or exclude), field masking | Row filter, field include or exclude and masking on a datasource permission, enforced by the connector (`capabilities.rowFilter`, `fieldMask`) and injected by the server | Later phase (X36.8). A connector that cannot enforce it refuses the restriction (S-047). Prometheus: label matchers as the row filter. |
| Explicit deny | None in v1 | Union of grants is easy to explain and to audit; deny rules make order matter and are the main source of mistakes. An admin removes a grant instead. Revisit if a real need appears. |
| Super admin certificates, `plugins.security.restapi.roles_enabled` | Operator tokens and break glass outside the tenant (config, CLI), tenant `admin` role inside | Same split: operator versus tenant admin. |
| No object level sharing | Per object ACL and sharing UI | OSD added document sharing late and per plugin; ours is core. |
| Audit log categories | Audit rows for denials, every grant and role change, and listed reads | Reuses `core/server/audit`. |

## 6. Defaults and sharing (summary; the rules are in `docs/SHARING.md`)

Private by default; the owner can add `read` or `write` (and optionally `share`, `delete`) for a user, a group or `everyone`. Sharing with `everyone` as `write` is **the owner's choice** (user answer 2026-12-27, amending the first recommendation of read only unless an admin enables edit); a tenant policy per type (`sharing.everyone_write`) can still forbid it, and the security levels of ADR 0005 set its default (allowed at `open` and `standard`, forbidden at `strict` and `hardened`); read for `everyone` is allowed by default. A person may grant at most the level they hold and only with `share`. Admins see and manage every resource of the types they govern, reassign orphaned ones, and every other person's private resource opened by an admin is audited. No anonymous or link sharing in v1: a link is an identifier, not an authorization.

## 7. Evaluation order, caching, revocation

Order (first failing step denies; steps 4 to 7 are a union):

1. **Authenticated principal and tenant** from the credential. The resource must be in the same tenant (a different tenant is `404`).
2. **Credential ceiling**: scope of the token or OAuth grant must include the operation's scope, and the token datasource list the datasource. A ceiling can only remove.
3. **Type gate**: the resource type exists, its extension is enabled and approved for the tenant (and for the user, `setMyExtensionEnabled`), the extension's `resources:<type>` permission is granted.
4. **Role permissions** on the type (through user, group and service bindings): `all`, `own`, or a pattern.
5. **Owner**.
6. **ACL** entries for the user, any of their groups, `everyone`.
7. **Parent** (space or folder) ACL, for types that declare a parent, with `inherit`.
8. **Deny by default.** Without `visible` the caller gets the same `404` as for a missing id; with `visible` but not the action, `403 forbidden` with a human hint ("Ask the owner for edit access").

Special rules: `adminAccess` of a type is `implicit` (tenant admins pass step 4 for everything, the default), `audited` (admin access is allowed and every use is written to the audit with a reason field optional; journeys and exports use this, matching the confirmed ADR 0003 decision), or `none` (secrets such as stored credentials: even an admin cannot read them, only replace).

**Caching and revocation.** A decision is never put into a credential (S-038). Principal expansion (groups, bindings) is computed per request from tables guarded by a per tenant **epoch** that increments on any change of groups, bindings, roles or grants; an in memory cache keyed by (tenant, principal, epoch) holds the expansion; on one node a change is effective for the next request, on several nodes the epoch row is read at most every `authz.cache_ttl` (default 5 s, hard maximum 30 s). Disabling a user, removing a binding or deleting a service identity takes effect at the next request, including long lived streams (SSE and agent runs re-check at every step and tool call). Lists never call `can` per row: types provide an `AccessPredicate` (SQL) the store ANDs into its query, with `Filter(ids)` for the rest.

## 8. Extensions, service identities and the features that use it

- **Extension resource types**: `contributes.resources: [{type, title, actions?, levels?, parent?, adminAccess?, sharing: {everyone: read|write|none}, ownerField?}]`. Core namespaces the type by the extension id; an extension can only create or check its own types (S-042). Extension storage keeps working: `ctx.storage` documents become resources of a type the extension declares (`documents` is the default type, owner default, ACL empty), which is how existing dashboards and queries get sharing without code changes, plus `ctx.access` for the Share dialog and explicit checks.
- **Service identities (X35)**: created in credential management, with roles and grants like users. A job, alert rule or report is bound to one identity (`runAs`). To bind it the creator needs `use` on the identity and `read` on every resource the job names, checked at create and edit (S-037). Each run is authorized live as the identity; a revoked grant fails the next run, audited as a denial of the identity, never as the creator.
- **X33**: `core.journey` is `adminAccess: audited`, owner is the recorded person, `read` for the owner, tenant admins read all audited (the confirmed decision); replay and RCA evidence are built only from journeys and traces the requester can `read` (the model never sees more than its user); `core.aimodel` has `use` and budgets per principal and per tenant.
- **X34**: `nebula.alerting.rule` resource, owner is the author, evaluated as a service identity; notification content is limited to what the identity can read and the channel's recipients are checked (section 8 of `docs/AUTHORIZATION.md`).
- **X35**: `core.job`, `core.report`, `core.service` resources; the scheduler extension implementation (built in or cloud) never holds credentials of people, only the identity's token; delivering a report to someone without `read` needs an admin acknowledgement.

## 9. Threat model (summary; full entries S-031 to S-048 in `docs/SECURITY-DESIGN-REVIEW.md` section 7b)

Assets: ACLs and bindings (integrity: a wrong grant is a data breach), group membership, the audit log, every resource's existence and metadata, service identity credentials. Attackers: another user in the tenant, a viewer, a token with narrower scope, a hostile extension, an admin of another tenant, a person who leaves, a compromised IdP group claim.

| Threat | S | Answer |
|---|---|---|
| Replay or retry skips the check | S-031 | Bound to principal, check first (X36.2b) |
| New route or tool without a rule | S-032 | `x-nebula-authz` required, CI test, module routes in the same table |
| No sharing, only whole workspace | S-033 | Resource model, owner plus ACL |
| Extension claims or poisons types and ACLs | S-042 | Namespaced types, manifest permission, principal never an argument |
| Confused deputy, run as | S-037 | `use`, creator must read, live check at run time |
| Stale access after revocation | S-038 | Epoch, no decisions in credentials, per request evaluation |
| Existence leaks and list or search bypass | S-039, S-043 | 404 without `visible`, `AccessPredicate`, `Filter`, lint |
| Share escalation | S-040 | At most what you hold, `share`, policy for `everyone` write, tenant bound |
| Lockout, orphans | S-041 | Last admin guard, break glass outside tenants, reassign flow |
| Migration widens access | S-045 | Oracle test old versus new, dry run, snapshot |
| Import widens or mis maps | S-046 | Fail closed, report, confirm wildcards |
| DLS/FLS bypass | S-047 | Connector enforced, refuse otherwise, later phase |
| Audit gaps or flood | S-044 | Denials and changes always, grant changes never sampled |
| Simulator as oracle | S-048 | Admin only, audited |
| IdP group claim forged (proxy mode) | existing S-019 area | Groups only from the verified token or trusted proxy header configured by the operator; local groups cannot shadow IdP groups (prefix `idp:`) |

## 10. Migration of existing data (behaviour preserving)

| Today | After migration |
|---|---|
| Built in roles `admin`, `editor`, `member`, `viewer`, custom roles with scopes and datasource lists | Same names, the same scopes as the credential ceiling and the role's type permissions generated from them (viewer: read all types, `query` datasources in its list; editor: plus write and share on own and shared resources, `agent`; admin: all). Custom roles: translated one to one with a report line each. IdP group mappings become role bindings to imported groups. |
| Extension storage `user` scope documents | Resource of the extension's `documents` type, owner = that user, ACL empty (private as today) |
| Extension storage `tenant` scope documents | Resource, owner = `tenant` (unowned), grants: `everyone` read, role `admin` write and delete (exactly today's behaviour). An admin can claim, reassign or tighten. Dashboards templates (`tpl-*`) stay `everyone` read |
| Datasources | Resource per datasource, owner = creator unknown (`tenant`), no ACL; access stays through role permissions and the allowlist, converted to role permissions of type `core.datasource` (ids). Token allowlists remain the ceiling |
| API tokens, agent sessions, feedback | Owner = the existing owner column; admin rules as today (`adminAccess` per type: tokens `implicit`, feedback `audited` for content, sessions `none`) |
| Fixture or sample dashboards from `nebula.sample-data` | Grants `everyone` read |

The migration (X36.3d) runs once per tenant at startup after a snapshot, supports `--dry-run` with a report (every changed row, every role translated), is idempotent, and must pass the oracle test: for a generated fixture of principals, operations and resources the old decision (scopes, storage owner rules, allowlists) and the new `can` agree, and no case becomes more permissive (S-045). After migration the old code paths are removed in the same release, not kept as a second system.

## 11. Alternatives considered

1. **Only extend scopes** (add `dashboards:write` scopes): scopes are per operation and per credential, cannot express "this object, that person", multiply with every extension. Kept as the ceiling only.
2. **Zanzibar style relationship tuples with an external engine** (OpenFGA, SpiceDB): powerful and a good fit for deep hierarchies, but adds a second datastore and operational burden for a lightweight single binary and the first need is flat plus one parent level. The interface (`can`, `Filter`, grants as tuples) is chosen so a tuple engine can replace the SQLite implementation later; recorded as the exit path.
3. **Policy language (OPA, Cedar)**: flexible, but a free form language makes the "easy admin UI" and the migration oracle harder, and per row list filtering needs partial evaluation. Rejected for v1; conditions stay a small closed set.
4. **Sharing inside each extension**: what we have; four new features would each invent it. Rejected.
5. **Explicit deny rules**: see section 5.

## 12. Consequences

New package `core/server/authz`, tables and API (`/v1/access/*`), manifest point and SDK `ctx.access`, spec extension `x-nebula-authz`, admin pages and a Share dialog, one migration. Every new feature gains sharing for free. Costs: a SQL lookup per request (cached by epoch), list queries that must use `AccessPredicate`, a migration that must be proven equivalent, and a breaking rename for extensions that store documents (they keep working; `ctx.storage` scopes `user` and `tenant` stay and map as above; `contributes.resources` is optional for them). Phases and sizes: `docs/BACKLOG.md` X36.2 to X36.8.

## As built (X36.3a first slice and X36.5a for dashboards)

- Engine: `core/server/authz`, uncached. Held actions are the union of role permissions (each with `Applies` all, own or unowned), the owner (all object actions) and grants to user, group or everyone. Groups are role names until local groups exist (X36.3b). The tenant comes from the credential only.
- Credential ceiling comes first: `visible` and `read` need scope `read`, other object actions and `create` need `write`, `create_shared` needs `admin`. A ceiling denial is 403 `insufficient_scope` whether or not the object exists. Without `visible` the answer is 404; with `visible` but no right it is 403 `forbidden_resource`.
- Any error in evaluation denies (fail closed). A grant change and its audit row share one transaction; no audit writer means no change.
- The `everyone` cap is evaluated at decision time: with `sharing.everyone_write` off, an existing everyone write grant acts as read, and a new one is refused. Everyone never gets delete, share or admin.
- Dashboards: documents live in extension storage under managed keys (owner marker `r:`). Scope `user` means documents I own; scope `tenant` means documents I can read but do not own. Admins keep today's reach: workspace documents yes, other people's private documents no.
- Migration: `nebula access migrate [--dry-run]` (also run at start, idempotent). The oracle test asserts no decision becomes more permissive, and none stricter.
- Not yet built: cache, level store, admin matrix UI, resource history table, manifest `contributes.resources`, `/openapi.json` and `/llms.txt` credential (`api.public_docs`). Looking up a user name when sharing can reveal that the name exists to people who may share.

## As built (X36.3b: groups, roles, bindings, `execute`)

- Groups are `local:<name>` (managed, members are active people of the tenant) and `idp:<name>` (names from the verified login claim or trusted proxy header, listed read only; an administrator may bind a role to one before anyone of it logged in, it is then `declared`). The prefix is part of the id: a local group cannot shadow an identity provider group or a role, and a claim that says `local:ops` becomes `idp:local:ops`. A bare name in an access list resolves to a role (grants made before local groups), else a local group. Tables live in the identity database (`core/server/auth/access.go`; migration 5), because effective roles are computed there on every request: `local_groups`, `local_group_members`, `idp_groups`, `bindings`. `group_roles` is a read only leftover for one release; its rows were copied into bindings of `idp:<group>`; `/v1/auth/group-mappings` reads and writes bindings.
- Roles are still scopes plus a datasource list; role templates are served by `GET /v1/access/role-templates` in scope terms. `auditor` and `access-admin` wait for X36.3e (they need the `core.access` and `core.audit` types).
- Rules in the service so REST, the alias routes and tests share them: escalation refusal (`403 escalation_refused`: putting, binding or giving by group membership a role whose scopes or datasources the actor lacks; `approve:auto` and `run` are not implied by admin, so only someone who holds them explicitly, for example an operator credential or a role that carries them, can hand them on), the last administrator guard (`409 last_admin`: any change that would leave a tenant that has an active administrator without one, including disabling, demoting and deleting users and deleting roles, groups and bindings; a tenant with no administrator at all is not locked), no ghost principals (`422 unknown_principal`; a deleted person loses memberships and bindings), audit row before commit (no audit writer, no change: `503 audit_unavailable`), refusals audited with the reason, dry run changes nothing and audits nothing.
- Every change under `/v1/access/*` needs a signed-in session (`403 session_required` for a token or OAuth grant, R50-04) and is therefore not an MCP tool; reads are admin scoped MCP read tools; `GET /v1/access/types` needs only `read`. Delegated administration (an `access-admin` that is not a full admin) is X36.3e.
- Committed changes bump the tenant epoch (`Engine.BumpEpoch`, through `Service.OnAccessChange`); deleting a local group removes the grants made to it (`OnGroupRemoved`).
- `execute`: a type lists it in `TypeDef.Actions` (only `core.workflow` does, `authz.CoreTypes`). The owner and an object `admin` grant hold it; no role permission, no level of the six and no `*` carries it; level `execute` = visible plus execute (it does not include read); everyone never gets it (grant and create refuse it, the cap drops it); a grant of it needs `share` and holding it; it cannot be put on a workspace object; the tenant admin role does not hold it. The ceiling is the distinct token scope `run` (neither write nor admin implies it, a consent screen never offers it) or a signed-in session. A type that does not list it answers `execute` as an unknown action.
- Not yet built: matrix, simulate, history and `me/access` operations, the CLI `nebula access` groups commands, SQL `AccessPredicate`, the cache, delegated administration.

Amended by reviewer pass 58 (R58-01 to R58-08): the older routes `createUser`, `updateUser`, `putRole`, `deleteRole`, `putGroupMapping` and `deleteGroupMapping` are session only too (`403 session_required`, denied audit row); resetting a password, unlocking, disabling or changing the roles of a person needs the actor to hold everything that person holds (`escalation_refused`); user updates run through the same locked, audited `mutate` path as the other changes and user deletion holds the lock across guard and removal; role names cannot start with `idp:` or `local:` and cannot equal a local group name (nor the reverse, `409 name_taken`), a legacy role named like a group is dropped from the person's groups and reported at start; the policy epoch moves on user updates and when a login changes a person's identity provider groups, a failing epoch or grant cleanup hook refuses the change (`503 access_unavailable`), and grants naming `local:<name>` are purged again when a group of that name is created; the last administrator guard counts only administrators that do not depend on a claim (no `idp:` bindings, no roles of trusted-proxy users); the alias routes fail closed without an audit writer. Open: the Share dialog showing the resolved target (X36.5b); the template probe cache of the sample-data page (R58-09, a nit in an extension, not done).

## As built (X36.4a/b: the Access page)

- `extensions/access` (`nebula.access`, core extension). Matrix by person and by resource, side panel with access level presets, groups editor, roles editor with the template gallery, first run checklist, plain language warnings. Decision: **no matrix endpoint in this slice**. The matrix is built in the browser from the list endpoints (`/v1/auth/users`, `/v1/access/groups` plus one detail call per local group with members, `/v1/access/roles`, `/v1/access/bindings`, `/v1/access/types`, `/v1/datasources`) with the server's own rules (`web/src/model.ts` mirrors `effectiveQ` and `tenant.Principal`: admin implies read, write, query, agent and admin, never `approve:auto` or `run`; `*` or admin reaches every data source). It shows what roles give; per object owners and grants are not listed (the Share dialog of the object shows them). A server side `/v1/access/matrix` stays for X36.4c if the lists get large.
- Writes are session only and every one is sent as a dry run first, then for real; a preset of several steps dry runs all steps before the first real one. The refusals `escalation_refused`, `last_admin`, `unknown_principal`, `session_required`, `group_read_only` are shown in plain words beside the control that sent them.
- Never offered what the actor does not hold: the effective scopes come from the host (`ctx.user.scopes`), data sources from the actor's roles. `approve:auto` and `run` controls are not drawn for an administrator who lacks them; templates, roles and levels the actor cannot hand on are disabled with the reason; a role that carries more than the actor holds opens read only; adding people to a group that carries such roles is not offered. The server still decides.
- New manifest permission `access:admin`: `ctx.api.fetch` refuses non GET calls to `/v1/access/*` without it (guard rail like `access:share`, `isAccessAdminWrite` in `packages/sdk/src/host.ts`). New manifest field `contributes.nav[].adminOnly`: the shell lists the entry for administrators only (data from the manifest; the page also shows a notice to anyone else, and the API refuses them).
- Not built (X36.4c): simulator, history, revert, and the read operations `matrix`, `simulate`, `history`, `me/access`.
