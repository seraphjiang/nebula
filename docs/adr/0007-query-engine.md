# ADR 0007: a query engine extension and a mandatory enforcement shell for data queries

Status: proposed (backlog X42.1), 2026-12-28. Design only. Details: `docs/QUERY-ENGINE.md`. Related: ADR 0004 (authorization), ADR 0005 (policy engine and levels), ADR 0006 (workflows), ADR 0008 (trace and redaction). Threats: `docs/SECURITY-DESIGN-REVIEW.md` section 7e (S-066, S-068, S-074).

## 1. Context

Queries over data that lives elsewhere already pass one choke point, `datasource.Service.Query` (scope, allowlist, schema, row cap, timeout, cost guard, secret injection, redaction, audit), under the language router (`core/server/query`). That works for one source and one query. The user asked for a backend query engine that can proxy, federate, union and recalculate, enforce access per datasource and, where supported, per field and row (X36.8), and that every extension backend (explorer, metrics, trace, dashboards, workflows, visualization compute) follows. The risk of "an engine extension" is that a replaceable component sits on the most sensitive path: whoever replaces it could skip authorization.

## 2. Decisions

1. **One public interface**, `queryengine.Engine` (`Plan`, `Query`, `Stream`, `Capabilities`), with one request type that covers proxy, union, federate, recalculate and pushdown (QUERY-ENGINE 3).
2. **Split the engine in two.** An **enforcement shell** in core (identity, authorization per source, restrictions, limits, credentials, cache epochs, audit, redaction, tracing) that cannot be replaced or turned off, and a **planner** (the extension `nebula.queryengine`, replaceable by admin choice, same model as the scheduler of X35) that plans and executes through `SourceAccess` handles issued by the shell. A planner never receives credentials, connectors, network clients or unrestricted data.
3. **Connectors keep their interface.** `Connector.Query` is unchanged. New capability is expressed through optional interfaces (`CapabilityProvider`, `StreamQuerier`, `Explainer`) and one new optional field `Request.Restrict` (a typed restriction AST, never text). A connector that does not implement them still works; restricted principals then get `restriction_unsupported` or exact engine side enforcement, never an unrestricted result (fail closed).
4. **Restrictions are typed and verified.** The policy engine returns `Restriction` (row filter AST, field allow, deny, mask). Connectors enforce natively when they declare it; the shell verifies every result frame regardless. Joins on masked keys and aggregates over denied fields are refused (lineage tracked through compute).
5. **Cache is keyed by tenant, restriction fingerprint and an epoch vector** drawn from the authorization engine's counters plus datasource and write-target epochs; authorization is never served from the cache.
6. **Migration without a big bang**: an engine facade over today's service with a `legacy | shadow | engine` mode, equivalence conformance first, then explorer and metrics, trace, dashboards, workflows, WASM host, restrictions last (QUERY-ENGINE 8, ordered with risks). Frontends do not change; they already enter through the same HTTP API.
7. **Visualization compute, aggregation and enrichment are engine operators**, one implementation, one review, working on restricted frames (QUERY-ENGINE 9).
8. **Security rules carried over**: requests carry datasource ids, never URLs; the network guard stays in the connectors; credentials are injected per call by the shell; tenant comes from the credential; limits are hard.

## 3. Alternatives considered

| Alternative | Why not |
|---|---|
| Put federation into each extension backend | N implementations of access control and limits; the exact fragmentation this ADR removes. |
| Make the whole engine (including enforcement) the replaceable extension | A replacement could skip authorization; the shell split removes that class of bug at the cost of a narrower planner API. |
| Use an external federated SQL engine (Trino style) as the core | Heavy dependency and a second authorization system; fine as a contributed planner behind `SourceAccess`, not as the core. |
| Change `Connector.Query` to take a plan | Breaks every connector and extension at once; optional interfaces keep a path with no flag day. |
| Evaluate restrictions only in the engine, never in connectors | Over reads and cannot protect aggregations at the source; native enforcement where supported, plus verification, is stronger. |

## 4. Consequences

- New package `core/server/queryengine` (shell, interfaces, conformance kit) and extension `extensions/queryengine` with the reference planner (server side Go built in, like other core extensions) in X42.2.
- `datasource.Service.Query` becomes a thin adapter and later the `legacy` mode is removed (M10). `query.Router` stays as the language layer in front of the engine.
- New config keys: `queryengine.mode`, ceilings, cache sizes and TTLs, planner choice; new audit event names; the permission matrix test must show every new operation.
- Dependencies: X36.3 (datasource permission type, `Can`, epochs) for steps M1 to M7 on the existing allowlist model; X36.8 for restrictions (M8); X37.2 harness for level aware ceilings; X43 redaction library for executed query and error redaction.
- Open question list for the user is in `docs/WORKFLOWS.md` section 15 (shared with this design); query engine specific recommendations: planner replaceable but shell fixed; `partial` off by default; no disk spill in v1.
