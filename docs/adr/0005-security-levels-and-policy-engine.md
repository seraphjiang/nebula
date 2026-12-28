# ADR 0005: security levels (a one way door), the policy evaluation engine and the extension conformance rule

Status: proposed (backlog X37.1), 2026-12-27. Design only: nothing here is built. Details: `docs/SECURITY-LEVELS.md` (levels, one way door, upgrade path), `docs/POLICY-ENGINE.md` (evaluation, cache, performance, extension conformance), `docs/TESTING-SECURITY.md` (tests from day one), `docs/ACCESS-SEARCH.md` (searchable access control), `docs/EVALUATION-X33-X36.md` (value, complexity, order). Requirement: `docs/REQUIREMENTS.md` ("Security levels, policy engine, testing from day one, searchable access control"). Builds on ADR 0003 (journeys, AI), ADR 0004 (authorization and sharing, amended below). Findings S-049 to S-060 in `docs/SECURITY-DESIGN-REVIEW.md` section 7d.

## 1. Context

Security features now arrive faster than a site can adopt them: the sandbox (X32.2), step-up (X32.3), the authorization engine (X36), service identities (X35), journeys and AI (X33). Many are breaking for extensions or for people. A site that is running today cannot switch all of them on at once, and a site that switched them on must not be able to fall back by accident, by a restore, by a stolen admin session or by a bad config file. Today every security relevant setting is an independent key that any operator edit, `patchConfig` call or restore can loosen (S-049). Meanwhile every request must be evaluated by one engine that is fast enough to run on every call (ADR 0004 section 7 sketches an epoch cache; this ADR makes it precise and testable).

## 2. Decisions

1. **Four named security levels** per site: `open` (0), `standard` (1), `strict` (2), `hardened` (3). A level is a set of **floors** on named controls (section 3 of `docs/SECURITY-LEVELS.md`). Configuration may be stricter than the floor of the level and never looser. A control has a direction (more restrictive is a larger value), so "effective value = max(level floor, configured)" and a level raise can only remove behaviour.
2. **One way door.** The level of a site is monotonic. It is stored as a high water mark in three places (the hash chained audit store, a sealed record in the core database, and an anchor file outside the backup set) plus an optional external witness; the server adopts the highest of them. No UI, API, MCP tool, config file, environment variable, flag, backup restore, import or extension can lower it. A request to lower it is refused (API) or ignored with a critical alarm and a health failure (config, env, restore). There is **no in product break glass**; the only way to a lower level is a new site (a fresh installation without the data) and the guarantee against the host root is explicitly out of scope (section 5 of `docs/SECURITY-LEVELS.md`).
3. **Impact first.** A raise needs a dry run report (who is locked out, which extensions stop, which decisions change, which clients fail), an acknowledgement bound to the report hash, admin step-up, and may be scheduled. An observe (shadow) mode evaluates the next level's rules in log only mode before the raise.
4. **Upgrade path.** Existing sites become `open` at upgrade (today's behaviour, preserved, with the shadow evaluator on). New production installs start at `standard`; `open` on a new install needs an explicit flag and is for evaluation. Dev and test mode are `open` and are refused on any non loopback listener in production (existing rule).
5. **Extensions declare the highest level they conform to** (`engines.securityLevel`) plus `contributes.resources` and permissions. The platform blocks (state `blocked:level`, data kept) every extension whose declaration is below the site level, and refuses to install one. The declaration is a filter, not a trust anchor: the platform enforces the level for every extension regardless (S-053).
6. **One policy engine** (`core/server/authz`, ADR 0004) evaluates every request: HTTP, MCP, SDK bridge, WASM host, jobs, streams. Level and policy are inputs of the same `can`. The decision cache is keyed and validated by a vector of epoch counters (site, tenant, principal, resource type, resource generation), never serves across tenants, fails closed, has a hard staleness bound that tightens with the level, and has a test that proves every invalidation event (`docs/POLICY-ENGINE.md` sections 5 to 7).
7. **Every extension follows the authorization design**, and the first party ones are re-implemented where they do not (list with sizes in `docs/POLICY-ENGINE.md` section 9). A conformance kit and a CI test enforce it; a third party extension that does not conform is blocked at the site's level.
8. **Tests from day one**: each task's definition of done includes the tests of `docs/TESTING-SECURITY.md` for what it touches; the harness (deny by default route coverage as a ratchet, reference evaluator, cross tenant generator, level matrix) is built before the engine (X37.2).
9. **Searchable access control** (who can do what on which resource; grants; action catalog; history) in the access extension, API and MCP, itself authorized and audited (`docs/ACCESS-SEARCH.md`).

## 3. Amendments to ADR 0004 from the user's answers (applied in ADR 0004 and `docs/SHARING.md`)

| Question | Answer | Effect |
|---|---|---|
| Explicit deny entries | none in v1 | unchanged (allows only, union); wording confirmed in ADR 0004 sections 2 and 5 |
| Per user sharing openness | everyone can edit, by owner choice | the owner may share write access with `everyone`; an admin policy per type can still forbid it (`sharing.everyone_write`, default allowed at `open` and `standard`, forbidden at `strict` and `hardened`, see levels) |
| `/openapi.json`, `/llms.txt` | credential required by default | `api.public_docs` default off in production; the level floor forces it off at `standard` and above |
| Migration | preserve today's behaviour | dry run, oracle test, and a CI test that fails if any decision becomes more permissive (also at every level raise, section 7 of `docs/SECURITY-LEVELS.md`) |

## 4. Threat model (summary; entries S-049 to S-060 in `docs/SECURITY-DESIGN-REVIEW.md` section 7d)

Assets: the level record, the policy tables (roles, grants, groups, epochs), the decision cache, the decision and level audit trail, the conformance claims of extensions. Attackers: a tenant admin, a site admin account that is phished, an operator who wants to "just turn it off", a restore from an old backup, a hostile extension, a person probing for existence (oracle), a request flood against the engine.

| Threat | S | Answer |
|---|---|---|
| Settings can be loosened one by one, no ratchet | S-049 | levels with floors, `patchConfig` refuses a value below the floor |
| Cache serves a stale allow, crosses tenants, is poisoned or flooded | S-050 | epoch vector, tenant shards, bounded negatives, verification sampling and circuit breaker |
| Downgrade by restore, config, env, API, direct database edit | S-051 | triple high water mark, anchor outside backups, refuse and alarm |
| Raise locks everyone out or blocks needed extensions | S-052 | dry run, shadow mode, recovery token that obeys the level, scheduled raise with cancel |
| Extension lies about its level | S-053 | the platform enforces; claim is a filter; admission runs the kit; hardened needs a signed report |
| Access search leaks the permission map | S-054 | RBAC of search, own scope for people, rate limit, audited, step-up for export |
| Decision log leaks or floods | S-055 | reasons not content, sampling of allows, retention, per tenant access |
| Debug and test endpoints at a high level | S-056 | removed at `standard` and above, refused outside loopback |
| Legacy extension runtime stays on forever | S-057 | legacy mode off at `standard` |
| `open` is itself unsafe for new installs | S-058 | new production installs start at `standard` |
| Level state is the same across tenants | S-059 | site floor plus a monotonic tenant level above it |
| Policy changes by extensions or jobs | S-060 | only through `core.access` actions; jobs cannot change level or policy |

## 5. Alternatives considered

1. **Feature flags per control, no levels**: what exists; no ratchet, too many combinations to test, nobody can say "we are hardened". Kept as the controls inside a level.
2. **Downgrade allowed with step-up and audit**: an attacker with an admin session, or a restore, makes the door two way; the whole point is that the posture cannot be argued down. Rejected.
3. **A downgrade by break glass (two person, offline key)**: considered; rejected for v1 because every break glass becomes the normal path under pressure, and the real emergency (a raise that locks people out) is solved without lowering: the recovery token works at every level, and dry run plus shadow mode prevent the situation. Revisit only with a real incident.
4. **Per tenant levels only**: a multi tenant site needs a floor the operator controls; tenants can only go above it (S-059).
5. **External policy engine (OPA, Cedar, OpenFGA)**: see ADR 0004 section 11; the `can` and `Filter` interfaces are the exit path.
6. **No cache**: two indexed reads per check are cheap for single decisions, but list filtering, streams and MCP loops multiply them; the cache is a measured optimisation behind a switch, and the engine must be correct with it off (equivalence test).

## 6. Consequences

New: level store and guard (`core/server/seclevel`), `/v1/security/*`, `nebula security` CLI, extension manifest `engines.securityLevel`, conformance kit, the access search. Costs: first party extensions and several core services are re-implemented (`docs/POLICY-ENGINE.md` section 9), every task carries test work, and operators lose the ability to quietly loosen things; the benefit is a statement ("this site is `strict`") that is true and checkable. Phases and sizes: `docs/BACKLOG.md` X37.

## Amendments from review pass 48 (R48-06 to R48-10)

- **Bundle stamps are advisory (R48-06).** An import or migration bundle never changes the stored level. A stamp above the site level is refused or routed through the normal raise flow; only the host restore CLI into an empty state directory may adopt a backup stamp. No API path writes the level tables except the raise flow.
- **Recovery tokens (R48-07).** Single use, bound to the minting operator and the redeeming address, hash only in logs, witnessed. A recovery session cannot add or elevate an admin at `strict` or `hardened` without two tokens from two operators and the level's step-up and four eyes.
- **Four eyes on the target level, one step at a time (R48-08).** A raise to `strict` or `hardened` needs a second admin whatever the current level; levels cannot be skipped; the impact report lists the admins who can still sign in.
- **First start is audited (R48-09).** `security.level.initial` in the audit chain, `site_born_at_level` in the sealed record and the anchor; a data directory with level audit events and no record refuses to start.
- **Public health is minimal (R48-10).** `/healthz` says only `degraded`; the reason is on the authenticated admin status and the banner.

Details: `docs/SECURITY-LEVELS.md` sections 5.1, 5.2, 5.3, 6 and 7, and `docs/POLICY-ENGINE.md` section 9.
