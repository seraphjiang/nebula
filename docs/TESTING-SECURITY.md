# Testing authorization and security levels from day one (design, X37.1)

Design only. Companion of `docs/TESTING.md` and `AGENTS.md` section 8. Decision: `docs/adr/0005-security-levels-and-policy-engine.md`. The user's rule: testing automation since day 1. This page is part of the definition of done of every task in X33 to X37 that touches data, operations, extensions or policy.

## 1. Definition of done (added to every such task)

A task is not done unless, in the same commit series: (1) the **deny by default route coverage** test is green and its ratchet did not grow; (2) the **authorization matrix** rows for the types and actions it adds exist and pass at every level it supports; (3) a **negative test** exists for each new guard and a **mutation check** was run (break the guard, the test fails, restore; mention it in the commit); (4) **cross tenant** negatives exist for each new resource type and operation; (5) a new extension or a changed manifest passes **`conformAccess`**; (6) a new policy write path has its **invalidation test** and counter bump registered; (7) a new control (`docs/SECURITY-LEVELS.md` section 3) has its **level matrix row**; (8) the feature has an **e2e** that runs against the real binary with two users and two tenants; (9) security relevant behaviour has an advisory or CHANGELOG line per `docs/SECURITY-POLICY.md`. The reviewer checks this list (`AGENTS.md` section 11).

## 2. Layers, what each proves, where it runs

| # | Layer | Proves | Tool | Group (section 6) |
|---|---|---|---|---|
| T1 | **Deny by default route coverage** | every spec operation, module route, MCP tool and `/v1/x` route has an authorization rule; a new one without it fails; `none` rules are on a reviewed list with a budget | `tests/contract/authz-rules.test.mjs` plus Go `authz_rules_test.go` (ADR 0004 / `docs/AUTHORIZATION.md` section 6 items 1 to 8). **Day one (before the engine exists)**: the same test runs against today's scopes with a **ratchet file** (`tests/contract/authz-ratchet.json`: operations known to lack a resource rule; the file may only shrink; a new operation not in it must have a rule) | `authz-contract` |
| T2 | **Authorization matrix** | for each resource type x action x principal class (owner, writer, reader, group member, non member, everyone, service identity, admin, auditor, other tenant admin) x level, the expected decision, from a table in the repo (`tests/authz/matrix/*.json`, one file per type, extensions contribute theirs) run against the engine and, at e2e, against the HTTP API | table driven Go test and a generated e2e | `authz-matrix` |
| T3 | **Reference evaluator** | the engine equals a deliberately naive reference implementation (`tests/authz/reference`, under 200 lines, no cache, evaluates the written rules literally from the stored tables) on randomised policies | Go native fuzz and `testing/quick`, seeds recorded | `authz-prop` |
| T4 | **Property tests** | (a) **monotone under level raise**: for any store and request, decision(L+1) is never more permissive than decision(L); (b) **monotone under grant removal** (and group removal, binding removal, role narrowing); (c) **grant addition never widens another principal**; (d) **deny by default**: a principal with no binding, no ownership, no grant is denied everything except `core.self`; (e) **ceiling**: a token never exceeds its scope; (f) **tenant**: no request returns or affects another tenant's resource; (g) **Filter equals per row Can** and `AccessPredicate` equals `Filter`; (h) **explain equals decide**: `Explain().allow == Can().allow` | generators for principals, groups, roles, grants, spaces; shrinking | `authz-prop` |
| T5 | **Cache equivalence and invalidation** | (a) cached engine equals plain engine on random operation sequences interleaving checks and policy writes (the writes include every row of `docs/POLICY-ENGINE.md` section 6); (b) each invalidation event row has its named test; (c) the coverage guard fails when a policy write function has no registered bump; (d) staleness bound honoured on two engine instances over one database (clock injected); (e) race test under `-race` with writers and readers; (f) cache never serves across tenants with identical ids; (g) negative caching: grant after deny is visible at once; error never cached; (h) fail closed on injected store errors; (i) verification sampler detects a deliberately broken bump (mutation) | Go, injected clock, `-race` | `authz-cache` |
| T6 | **One way door** | an attempted downgrade through every path of `docs/SECURITY-LEVELS.md` section 5.2 fails and the level is unchanged: API, CLI, MCP, config file lower than stored (ignored, alarm, health degraded), env, `patchConfig` below a floor, restore of an old backup (running site and fresh site), import bundle, direct SQL `UPDATE` and `DELETE` (trigger), SQL bypass (MAC and chain fail at start), deleted anchor, replayed old raise request, extension and agent and service identity token attempt, concurrency (two raises, raise and cancel), crash in the middle of a raise (atomic), plus a contract test that the spec contains no operation that can lower the level | Go plus e2e with the real binary and a scratch state dir | `levels` |
| T7 | **Level matrix** | every control row of the levels table: behaviour at each level, including that an extension declared `standard` is `blocked:level` at `strict`, still readable data, re-enabled by an updated version; impact report content equals what the raise then does (report-then-raise oracle); shadow mode never enforces | table driven | `levels` |
| T8 | **Cross tenant** | a generated suite: for every operation with a resource, a principal of tenant B (also an admin) gets 404, lists contain nothing, search returns nothing, cache and log do not mix, extension storage and journeys isolated | against the real binary (`NEBULA_TEST_MODE`), generated from the spec | `authz-e2e` |
| T9 | **Extension conformance kit** | `conformAccess` (`docs/POLICY-ENGINE.md` section 9.2) per extension in `extensions/` at its declared level, plus the scan rules; fixtures of deliberately non conforming extensions that must be blocked (ad hoc owner check, own ACL table, undeclared route, user id parameter, lying `securityLevel`) | node:test, kit | `ext-conformance` |
| T10 | **Migration oracle** | old decision (scopes, owner rules, allowlists) versus new `can` on a generated fixture of principals, operations and resources: no case more permissive; also run again at each level raise for the data of the previous level | Go | `authz-migration` |
| T11 | **Access search** | RBAC of the search itself (a viewer cannot search others' access, a user sees only own scope), results equal a brute force over `Explain`, pagination stable, export capped and audited, no oracle on resources the caller cannot see | Go plus e2e | `authz-e2e` |
| T12 | **Per feature e2e** | share a dashboard, revoke, immediate denial; scheduler runs as service identity, identity loses a grant, next run denied; journey owner versus admin audited read; AI call denied at a level; replay token refuses non read operations; alert silence needs RBAC; report to a recipient without read needs acknowledgement | Playwright and node e2e, real binary | `authz-e2e` and each feature's group |
| T13 | **Performance regression** | the budgets of `docs/POLICY-ENGINE.md` section 8 as benchmarks with a 20 percent regression gate; list predicate budget | `go test -bench` plus a checker script | `authz-perf` |
| T14 | **Fuzz** | native `FuzzCan`, `FuzzFilter`, `FuzzLevelRecord` (corrupt records, MACs, anchor), `FuzzAccessSearchQuery` (query parser), `FuzzManifestResources`; a nightly longer run; crashers committed as regression seeds | Go fuzz | `authz-prop` (short), nightly (long) |
| T15 | **Static scan rules** | the `core/secscan` rule that handlers do not call id taking store methods without an authz handle, and the extension rules of `docs/POLICY-ENGINE.md` section 9.2, with positive and negative fixtures | existing scanner | `security` |
| T16 | **Mutation checks** | a script `scripts/authz-mutate.mjs` (planned) applies a list of one-line mutations to `core/server/authz` (drop the tenant check, skip the ceiling, forget a counter bump, reverse the level compare, allow on error) and asserts the suite fails for each; run in CI weekly and by the reviewer on engine changes | node plus go | `authz-mutation` (scheduled) |

## 3. The harness (built first, X37.2)

Test helpers shared by all layers: `authztest.World` (builds tenants, users, groups, roles, service identities, resources and grants from a short DSL), the reference evaluator, the generator of random worlds and request sequences with a printed seed, an injected clock, a policy writer that records which counters it bumped, a level setter that goes through the real raise path, an HTTP driver for e2e that logs in as any principal of the world (the test login endpoint stays refused off loopback). Everything is in `core/server/authz/authztest` (Go) and `packages/testkit` (JS side, extension kit). Writing it first means the engine is developed against the oracle and the first engine commit already has the properties green.

## 4. Level matrix and authorization matrix file formats (design)

`tests/authz/matrix/<type>.json`: `{type, actions[], cases:[{name, setup:[...world ops], principal, action, resource, levels:{open: allow|deny|n/a, standard:..., strict:..., hardened:...}}]}`. A test fails if a type registered in the code has no matrix file, if a declared action has no case, or if a level column is missing. Extension types are added by the extension's own `tests/authz.json`, picked up by the kit. `tests/authz/levels.json`: for each control Cn, the observable behaviour per level and the request used to observe it.

## 5. Naming the invalidation tests

The names in `docs/POLICY-ENGINE.md` section 6 are fixed so the coverage guard and the docs test can check that each exists (a unit test reads the table and greps the Go test names; the doc test is added with X37.2).

## 6. Wiring into the parallel runner and CI

`docs/TEST-RUNNER.md` does not exist yet (X31.1 is open). The groups below follow the manifest shape of X31.1 (`tests/groups.json`: id, command, needs, produces, resources, weight, shardable) so they can be added the day the runner lands; until then they are added to the serial chain of `package.json` as `test:authz` and called from `npm test` (the gate: nothing merges or deploys unless it is green).

| Group id | Command (planned) | Needs | Weight | Shard |
|---|---|---|---|---|
| `authz-contract` | `node --test tests/contract/authz-rules.test.mjs` and `go test ./core/server/httpapi -run AuthzRules` | spec only | 1 | no |
| `authz-prop` | `go test ./core/server/authz/... -run 'Prop|Reference|Fuzz' -fuzztime=10s` | none | 2 | by package |
| `authz-cache` | `go test -race ./core/server/authz/... -run 'Invalidate|Cache'` | none | 2 | no |
| `authz-matrix` | `go test ./core/server/authz/... -run Matrix` | none | 1 | by type |
| `levels` | `go test ./core/server/seclevel/... ./cmd/nebula -run 'OneWay|Level'` | binary | 2 | no |
| `authz-migration` | `go test ./core/server/authz/migrate -run Oracle` | none | 1 | no |
| `ext-conformance` | `node --test tests/ext/conformance-authz.test.mjs` | built extensions | 2 | by extension |
| `authz-e2e` | `node --test tests/e2e/authz-*.test.mjs` | binary, ports | 4 | by file |
| `authz-perf` | `go test -bench . -run xxx ./core/server/authz/...` and `scripts/ci/authz-bench-check.mjs` | quiet CPU | 2 | no (runs alone) |
| `authz-mutation` | `node scripts/authz-mutate.mjs` | none | 3 | scheduled weekly, not on every push |

All groups use random ports and temp state dirs (X31.3), print one line per group in the summary, and fail the run on any red. CI (X31.5) runs each group as a matrix job; the nightly job runs the long fuzz (10 minutes per target) and the mutation script; failing seeds are uploaded as artifacts and committed as regression seeds. Target: all `authz-*` groups under 90 s wall time on the 16 vCPU box when parallel.

## 7. What day one means in order

1. X37.2 (S to M): the harness, the route coverage ratchet against today's scopes, the matrix file format with the first types (`core.datasource`, `core.token`, extension storage) written against **today's** behaviour, the migration oracle skeleton (old decision function extracted as a pure function for the oracle), the doc test for this page's names.
2. Each following task adds its rows (section 1). No task lands "tests later".
