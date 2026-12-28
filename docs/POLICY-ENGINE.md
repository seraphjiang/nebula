# Policy evaluation engine, decision cache and extension conformance (design, X37.1)

Design only. Decision: `docs/adr/0005-security-levels-and-policy-engine.md`. Model: `docs/AUTHORIZATION.md` and ADR 0004 (this page makes the evaluation, caching and conformance precise and testable; where it disagrees with ADR 0004 section 7, this page wins and ADR 0004 is amended). Levels: `docs/SECURITY-LEVELS.md`. Tests: `docs/TESTING-SECURITY.md`.

## 1. Scope

Every request that touches data or a setting goes through one function: HTTP operations, MCP tools, the SDK bridge (X32.2), WASM host functions, agent runs, jobs, SSE streams, the Search extension, exports. "One function" means one package (`core/server/authz`) and one set of tables; call sites differ only in how they build the request. A call site that decides on its own is a bug found by the scan rule of section 9.

## 2. Evaluation pipeline

`Can(ctx, req) Decision` with `req = {principal, action, resource, context}` and `Decision = {allow, visible, reason, policyVersion, cached}`. Steps (first failing step denies; steps 6 to 9 are a union):

0. **Level and policy gate** (new): site level controls that apply to the request (C-controls of `docs/SECURITY-LEVELS.md`: step-up required for this operation, extension blocked by level, `everyone` write forbidden, token older than the ceiling). Pure function of (level, request attributes); never allows, only denies or requires a challenge (`step_up_required` is a deny with a retry hint).
1. Authenticated principal and tenant; resource in the same tenant (else 404 semantics).
2. Credential ceiling (scopes, datasource list of a token).
3. Type gate (type registered, extension enabled and approved and not `blocked:level`, `resources:<type>` granted).
4. Principal expansion: groups, role bindings, service identity state (disabled or expired denies).
5. Resource lookup: owner, parent, resource generation (one indexed read, or supplied by the caller that already loaded the row).
6. Role permissions on the type (all, own, pattern).
7. Owner.
8. ACL entries (user, groups, `everyone`).
9. Parent ACL.
10. Deny by default: 404 without `visible`, 403 with `visible` but no action.

The decision records the **reason code** of the step that decided (`D-ALLOW-OWNER`, `D-ALLOW-ACL`, `D-ALLOW-ROLE`, `D-DENY-CEILING`, `D-DENY-LEVEL`, `D-DENY-TYPE`, `D-DENY-DEFAULT`, `D-DENY-TENANT`, `D-DENY-ERROR`, ...) and the policy version it was computed under. The reason is for the simulator and the audit; the caller of an API sees only 403/404 and a human hint (S-039).

Lists: `AccessPredicate(ctx, type, action)` returns SQL for stores, `Filter(ctx, type, action, ids)` for non SQL sources; both are built from the same tables and are tested equal to per row `Can` (property test). A list never calls `Can` per row.

## 3. Inputs and the policy version

The decision depends on: principal (user or service identity, state), credential (scopes, datasources, issue time), group membership, role bindings, roles, grants on the resource and its parent, resource owner, type registry and extension state, site level and tenant level, tenant policy (`sharing.everyone_write` and other policy keys), time (service identity expiry, step-up freshness; these are checked outside the cache, section 7). Each input family has an **epoch counter** (a monotonic integer; a change in that family increments it in the same transaction as the change):

| Counter | Scope | Incremented by |
|---|---|---|
| `E_site` | whole site | level raise or tenant level change, floor config change, type registry change (extension install, update, block, remove), engine version change |
| `E_tenant` | one tenant | role create, edit, delete; role binding change; group create or delete; tenant policy change; extension grant of `resources:<type>`; migration step |
| `E_principal` | (tenant, principal) | group membership change of that principal; user disabled, enabled, deleted; service identity disabled, expired, rotated, deleted; a token, session, OAuth grant or credential of that principal revoked (credential revocation also drops the credential from the auth cache) |
| `E_type` | (tenant, type) | grant or ownership change that is a type wide rule: role permission of that type with scope `all` or a pattern, adminAccess change, `everyone` policy for the type |
| `G_res` | (tenant, type, id) | any grant, owner, parent or delete of that resource; a move into or out of a space bumps the resource and the space |

`E_*` live in tables (`authz_epoch`) and in memory (atomic integers); `G_res` is a column on `authz_resources` plus a bounded in memory map (an absent entry means "the value of the `E_type` current when the map was last cleared", and the map is cleared together with the cache at start). Hierarchy: a change to a space bumps `G_res` of the space and `E_type` of every child type that declares that space as parent (cheap, rare, and exact enough; the alternative of walking children is not worth it).

The **policy version vector** of a decision is `(E_site, E_tenant, E_principal, E_type, G_res(resource), G_res(parent))`. A cached decision is valid only if every component equals the current value.

## 4. Interfaces (for the build)

```
type Engine interface {
  Can(ctx, Request) (Decision, error)               // error => deny (fail closed)
  Filter(ctx, Principal, Type, Action, ids []string) ([]string, error)
  AccessPredicate(ctx, Principal, Type, Action) (SQL, args, error)
  Explain(ctx, Request) (Explanation, error)        // uncached, full steps, simulator and search
  PolicyVersion(tenant string) Vector               // for tests and metrics
}
```
`Explain` never reads or writes the cache, so the simulator cannot be wrong because of the cache and the cache cannot hide a bug from it. The cache is a wrapper (`cachedEngine`) around the plain evaluator (`plainEngine`); `authz.cache` off means `plainEngine` only, and the product must be correct either way.

## 5. The decision cache

- **Key**: `(tenant, principalKey, action, type, resourceId)`; value: `{allow, visible, reasonCode, vector, computedAt}`. Sharded **per tenant** (a map per tenant behind its own lock); the tenant is also inside the key and is asserted equal to the request's tenant on every lookup (defence in depth against shard confusion). Nothing is ever read from one tenant's shard for another tenant, and a test builds two tenants with identical principal and resource ids and asserts independence.
- **Validation on read** (a hit is used only if all hold): vector components equal the current counters (a handful of atomic loads); `now - computedAt <= maxStaleness` (section 7); entry not flagged by a verification mismatch; level unchanged (it is in `E_site`).
- **Admission**: only decisions with a complete, error free evaluation; never a decision computed while a counter changed during the evaluation (the evaluator reads the vector before and after and drops the entry if it moved, so a racing change can never be cached with the old vector under the new counters).
- **Eviction**: LRU per shard with entry and byte caps (default 100 000 entries and 32 MB per site, 16 MB per tenant), plus drop of the whole shard on `E_site` or `E_tenant` change (cheap and rare; also because most entries would fail validation anyway).
- **What is never cached**: decisions whose inputs include time or a challenge (step-up freshness, service identity expiry within 60 s of now, a token within 60 s of expiry), `Explain`, decisions during startup before counters are loaded, decisions when the policy store reported any error in the same request.
- **Principal expansion cache** (groups and bindings per principal) uses the same counters as above (`E_tenant`, `E_principal`); it is the larger win, since `Can` itself is two indexed reads.

## 6. Invalidation matrix (every event must have a test)

| Event | Counter bumped | Effect | Test name (planned, `docs/TESTING-SECURITY.md` section 5) |
|---|---|---|---|
| Grant added or removed on a resource | `G_res` | next check recomputes | `TestInvalidate_GrantChange` |
| Resource owner changed or resource deleted or moved | `G_res` (and parent) | same | `TestInvalidate_OwnerParent` |
| Group membership change | `E_principal` for each affected member (a bulk group change bumps `E_tenant`) | same | `TestInvalidate_Membership` |
| Role edited, binding added or removed | `E_tenant` | all of the tenant's entries invalid | `TestInvalidate_RoleBinding` |
| User disabled or deleted, service identity disabled | `E_principal`, plus session and token revocation | denied at once, also on long running streams (re-check each step) | `TestInvalidate_PrincipalState` |
| Token, session, OAuth grant, credential revoked or rotated | `E_principal` and the auth cache entry dropped | the old credential fails authentication; cached decisions for it invalid | `TestInvalidate_CredentialRevoke` |
| Type wide policy (`everyone` write, adminAccess) changed | `E_type` | all entries of the type invalid | `TestInvalidate_TypePolicy` |
| Extension installed, updated, blocked, revoked, resource types changed | `E_site` | all invalid | `TestInvalidate_TypeRegistry` |
| Level raised, floor changed | `E_site` | all invalid; the new floors apply from the next request | `TestInvalidate_LevelRaise` |
| Migration step or `nebula access migrate` | `E_tenant` | all invalid | `TestInvalidate_Migration` |
| Engine upgrade (new binary) | cache is process local and empty at start | n/a | covered by start |
| Another node changed policy | counters are re-read from the table (single node: not needed) | within the staleness bound, section 7 | `TestInvalidate_MultiNodeBound` (two engine instances on one database file) |

A **mutation check** per row (AGENTS.md section 8): remove the counter bump, watch the test fail, restore. A **coverage guard**: a Go test enumerates every exported function of the policy store packages that writes a policy table and fails unless the function is marked (a registered `bump` list) or listed as not policy relevant; a new write path without a bump fails CI.

## 7. Negative caching, staleness, failure mode

- **Negative (deny) entries** are cached with the same vector validation, so a grant that arrives after the deny invalidates it through the same counters. They are capped at 25 percent of a tenant shard and 1 000 per principal so that a scanner probing random ids cannot flush useful entries (S-050), and a negative entry's maximum age is the lesser of the staleness bound and 5 s. Errors are never cached (neither allow nor deny).
- **Staleness bound** (maximum age of any entry, and in a multi node deployment the maximum delay before another node sees a counter change): `authz.cache_ttl` default 5 s, hard ceiling by level (C11: 30, 10, 5, 2 s). On a single node, counters change in memory in the same call that commits the write, so a change is effective for the very next request (bound zero); the TTL only limits entry age. Multi node: counters are polled every `ttl/2` (a `SELECT n FROM authz_epoch` of a few rows per active tenant); if the poll fails or is older than the ttl, the cache is **bypassed** (plain evaluation) and `authz_cache_bypass_total` increments; if plain evaluation cannot read the store, the request is denied.
- **Fail closed**: any error in the engine, store, cache validation or vector read yields deny with `D-DENY-ERROR`, a 503-class error for the caller where it is not a plain 403/404, an alarm counter, and never an allow. A panic in evaluation is recovered and is a deny. A circuit breaker turns the cache off (plain evaluation) when the verification sampler (section 8) finds a mismatch.
- **Never across tenants**: shard per tenant, tenant asserted in key and on read, no principal key reuse across tenants (the principal key is `(tenant, kind, id)`), cache keys built in one function that takes a typed `TenantID`.
- **Time based inputs** (expiry of a token, a service identity, step-up freshness) are evaluated after the cache lookup from the principal and credential themselves (they are in the request, not in policy), so a cached allow cannot outlive an expiry.
- **Streams and long operations** call `Can` at every step; the cache bound applies per call.

## 8. Performance budget, benchmarks, observability

Budgets (laptop class CPU, single core, measured by `go test -bench`, recorded in `docs/perf/` by the same mechanism as the other budgets, a regression of more than 20 percent fails CI):

| Case | Budget |
|---|---|
| `Can`, cache hit | p99 under 5 microseconds, 0 allocations |
| `Can`, cache miss (principal expansion cached) | p99 under 200 microseconds |
| `Can`, everything cold | p99 under 2 ms |
| `AccessPredicate` list of 1000 with 200 grants (ADR 0004) | under 5 ms added |
| Whole request overhead of authorization (`Server.execute`), p99 | under 150 microseconds hit, 1 ms miss |
| Invalidation (counter bump) | under 20 microseconds, no lock held while evaluating |
| Cache memory | at most 32 MB per site by default; tests assert the cap |
| Benchmarks | `BenchmarkCanHit`, `BenchmarkCanMiss`, `BenchmarkCanCold`, `BenchmarkFilter1000`, `BenchmarkPredicate`, `BenchmarkInvalidate`, `BenchmarkParallelCan` (contended, 16 goroutines, with a writer bumping counters) |

**Decision log**: every deny, every grant, role, level and policy change (never sampled), and allows sampled at the level's rate (C18). A row: time, tenant, principal, via (session, token id, extension id), action, type, resource id (hash for types marked sensitive), decision, reason code, policy vector, cache hit or miss, request id. No resource content, no names (S-055). Stored in the core audit store for changes and denies; allows go to the telemetry log pipeline, not the audit chain (volume). Retention per `docs/SECURITY-LEVELS.md` and tenant. **Metrics**: `authz_decisions_total{decision,reason}`, `authz_cache_{hit,miss,evict,bypass}_total`, `authz_cache_invalidations_total{counter}`, `authz_decision_seconds` histogram, `authz_cache_mismatch_total`, `authz_errors_total`, `authz_policy_epoch{counter}`.

**Verification sampler** (production safety net): 1 in 200 cache hits is re-evaluated by the plain engine in the background; a mismatch (the cached allow would be a deny now) increments `authz_cache_mismatch_total`, logs a critical event with both vectors, evicts the entry, and after 3 mismatches in a minute opens the circuit breaker (cache off until restart or admin reset). In tests the sampler runs at 100 percent.

## 9. All extensions follow the authorization design

### 9.1 The conformance rule

An extension conforms (`engines.securityLevel` of `standard` or higher) when:

1. **Manifest declares**: `contributes.resources` for every kind of stored object it owns (type name, actions beyond the six levels, parent type, `adminAccess`, sharing defaults), and every route it serves (`/v1/x/<ext>/...`) with the action and the resource id source (the same `x-nebula-authz` shape as the core spec) so the framework authorizes before the WASM or server code runs (closes S-035).
2. **Uses the context APIs**: reads and writes through `ctx.storage` (typed to a declared resource) or `ctx.access` (check, share dialog, list filter) and WASM `authz.can`; list and search results come from `ctx.access.filter` or storage queries that apply the predicate; it never compares users, owners, roles or groups itself to allow or deny (no ad hoc ownership checks), and UI hiding of a button is never the control.
3. **Principal is never an argument**: the extension never passes a user id to select whose data to read; the framework supplies the principal.
4. **No own tables of access**: no ACL, share or role stored in extension storage.
5. **Declares what it needs** (permissions, egress hosts, AI use, `journey:emit`) and nothing else; sensitive operations name their step-up class.
6. **Passes the conformance kit** for its declared level.

### 9.2 Enforcement

- **Static**: `core/secscan` and `nebula ext scan` rules (planned ids `AUTHZ-ADHOC-OWNER`, `AUTHZ-OWN-ACL`, `AUTHZ-UNDECLARED-ROUTE`, `AUTHZ-USER-AS-PARAM`): comparisons of an owner or user field against the current user in code that guards a branch or a response, tables or keys named acl, share, role, grant in extension storage, routes in code not in the manifest, and a user id taken from request input to choose data.
- **Dynamic**: `@nebula/testkit` `conformAccess(manifest, harness)` (X36.3c) runs the extension against the generated matrix: two users, a group, `everyone`, two tenants; for each declared type and action it asserts private by default, share then read, revoke then deny at once, cross tenant 404, list filtered, undeclared routes refused, an attempt to forge `X-Nebula-Ext` or a user id parameter refused. Runs at each declared level (level matrix). A conformance **report** (hash of manifest bundle, kit version, levels passed) is produced; at `hardened` it is signed into the manifest.
- **CI**: `tests/ext/conformance-authz.test.mjs` iterates over every directory under `extensions/` and fails if one has no `engines.securityLevel` or fails the kit at its declared level; the list of exceptions (`tests/ext/authz-exempt.json`) may only shrink (ratchet) and each entry has a reason and an expiry. Admission of third party extensions (store, upload) runs the same scan and kit, shows the result in the approval dialog, and the platform blocks the extension at the site's level when it does not meet it (state `blocked:level`).
- **Runtime**: even a lying or buggy extension is held by core: its requests carry the extension bound capability token, the bridge maps permissions to operations, and the engine checks resource rules on every call (S-053).

### 9.3 Re-implementation list (from `docs/AUTHORIZATION-AUDIT.md`; sizes are estimates, S under 1 day, M 1 to 3, L 3 to 7; lines are current non test Go or TS/TSX lines read from the tree on 2026-12-27)

| Component | Today | Needs | Size |
|---|---|---|---|
| `core/server/httpapi` (3.7k lines) | scope check in `execute`, five hand checks, `x-nebula-scope` default | `x-nebula-authz` rule table, `authz.Check` in `execute`, module route table, MCP parity (X36.2c) | L |
| `core/server/extkv` (0.8k) | owner key plus `shared` flag plus `kv:read:<id>` | documents become resources, owner, ACL, `Filter` on lists, remove the `X-Nebula-Ext` trust (with X32.2) | M |
| `core/server/auth` (5.7k) | roles, tokens, group mappings, sessions | groups, role templates, bindings, credential revocation bumps `E_principal`, token owner as resource, service identities | L |
| `core/server/datasource` (4.3k) | allowlist in role and token | allowlist becomes role permissions of `core.datasource`, `query` action, per datasource resource | M |
| `core/server/agent` (4.9k) | session and approval owner rows, tools through `execute` | sessions as resources (`adminAccess: none`), tools through `Can`, taint rules, AI gateway use | M |
| `core/server/feedback` (1.7k) | submitter or admin | resource with `adminAccess: audited` | S |
| `core/server/wasmhost` (2.2k) | `/v1/x` GET read, others admin; extension decides | manifest route rules, `authz.can` host function, deny undeclared | M |
| `core/server/extensions`, `extstore`, `registry` (1.8k, 4.8k) | install and approval | type registry, `blocked:level`, `engines.securityLevel` check, `resources:<type>` permission, `E_site` bump | M |
| `core/server/migratesvc` (2.4k) | admin only | job resources, per job `run` action, delegated admin | M |
| `core/server/flags`, `config` (1.1k, 2.0k) | admin scope | `core.config` type, floors enforced on `patchConfig` (S-049) | M |
| `core/server/vault` (1.9k) | admin scope | `adminAccess: none` for secret values, `use` for service identities | S |
| `core/server/audit` (0.4k) | append only chain | access events, level events, search indexes | S |
| `core/server/viz`, `telemetry`, `events`, `flags` | scope only | type declarations (`none` with reason, or resource types) | S |
| `extensions/dashboards` (1.0k) | storage user and tenant scope | resource type, Share dialog, private default, spaces (X36.5b) | M |
| `extensions/explorer` (1.4k) | saved queries in storage | resource type, Share dialog | M |
| `extensions/search` (0.2k) | lists across extensions | `ctx.access.filter` on every source (S-043) | S |
| `extensions/datasources` (0.7k) | admin UI | `core.datasource` resource UI, grants view | S |
| `extensions/feedback` (0.9k) | inbox | resource type, own versus admin view through engine | S |
| `extensions/migrate` (0.8k), `trace` (1.2k), `metrics` (1.1k) | read through `ctx.data` | declarations, kit run (no own stored objects except job references) | S each |
| `extensions/help`, `sample-data`, `devtools`, `viz-basic`, `viz-text`, `viz-controls`, `hello-ext`, `agent-sample`, `points-*`, `explore` | scope only or static | manifest `engines.securityLevel` and declarations, kit run | S each (batch of one day total) |
| `extensions/_shared` (1.5k) | `journey.ts` helper and kit | `ctx.access` wrappers, Share dialog trigger | S |
| shell (`shell/`, Share dialog, access UI) | none | `ctx.access.openShareDialog`, level banners, security page | M (inside X36.5a and X37) |

Totals: roughly 4 L, 11 M and about 20 S items, on the order of 8 to 10 weeks of one engineer's work spread over X36 and X37 phases; most of it is already inside X36.2c to X36.5. The extra work due to this ADR is the declarations, the kit runs at each level, and `blocked:level`. Third party: any extension that stores data without `contributes.resources`, serves routes without declarations, or has no `engines.securityLevel` runs only at `open` and is blocked from `standard`; authors rebuild, bump and re-sign (policy `docs/SECURITY-POLICY.md` section 5.3).

## Amendments from review pass 48 (level handling, R48-06 to R48-10)

The level gate (step 0) reads the stored level only; nothing the engine receives can raise it. In particular: an imported bundle's stamp is data, never an input of the level (R48-06); raise requests are evaluated for four eyes on the target level and one step at a time (R48-08); recovery sessions are a separate principal kind that the engine refuses for `core.access` admin creation at `strict` and `hardened` unless two operator tokens are present (R48-07); the public health endpoint exposes no level information and no ignored-config reason (R48-10); a missing level record on a data directory that has level audit events is a start refusal, not an `open` default (R48-09). Tests live in the T6 group of `docs/TESTING-SECURITY.md`.
