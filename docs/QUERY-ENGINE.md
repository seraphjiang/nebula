# Query engine: one public interface for data that is not metadata (design, X42.1)

Design only. Decision record: `docs/adr/0007-query-engine.md`. Consumers: workflows (`docs/WORKFLOWS.md`), visualization compute (section 9), traces and logs (`docs/OBSERVABILITY-E2E.md`). Threats: `docs/SECURITY-DESIGN-REVIEW.md` section 7e (S-066, S-068, S-074). The user request is the last section of `docs/REQUIREMENTS.md` (2026-12-28): a backend query engine that can proxy, federate, union and recalculate, does access control for queries over data that lives in other databases, data sources or APIs, and that every extension backend follows.

"Data that is not metadata" means telemetry and business data that stays in its own store (OpenSearch indices, Prometheus series, ClickHouse tables, S3 objects, CloudWatch, Datadog); metadata (dashboards, saved queries, extension documents, settings) stays in Nebula's own stores under the authorization engine (ADR 0004).

## 1. What exists today (read from the tree, 2026-12-28)

| Piece | Where | What it already does |
|---|---|---|
| Connector | `core/server/connector/connector.go` | Stateless: `Query(ctx, Instance, Request) ([]Frame, error)`, `Test`, JSON schemas for config, secrets and query. Result is the column major `Frame` with `Meta`. Connectors are read only. Network access through `connector/netguard` clients. |
| Datasource service | `core/server/datasource/service.go` (`Query`), `guard.go`, `queryexec.go`, `hostadapter.go` | The one choke point today: query scope, token allowlist, query schema validation, row cap, timeout, per tenant cost guard (`Guard.Admit`, token buckets), secret injection from the vault, redaction of the executed query, audit row. |
| Language router | `core/server/query` (`Router.Run`, `Executor`, `Binding`, `Language`) | `POST /v1/query`: parse and analyze a language (PPL, SQL, PromQL), validate, insert the time range, build the datasource type's native query (`Binding`), run through the `Executor` (the datasource service), fill `Meta.Shape`. |
| Entry points | `/v1/datasources/{id}/query`, `/v1/query`, MCP tools derived from the spec, SDK `ctx.data.query` (calls the same HTTP), WASM host function `datasource.query` (`wasmhost/hostfuncs.go`, same service) | All end in `datasource.Service.Query`. |
| Consumers | `extensions/explorer`, `metrics`, `trace`, `dashboards`, `explore` (sample), `migrate` (server side `migratesvc`), agent tools, sample data checks, workflows (new) | Frontends call the HTTP API; none holds a connector directly. |

So the choke point exists; what is missing is a **public contract above it** that adds a planner (multiple sources), post processing, field and row restriction, a result cache with epochs, streaming, and a way for another extension to implement the planner without being able to skip enforcement. Nothing here replaces connectors.

## 2. Design in one picture

```
 callers: REST /v1/query, MCP, SDK ctx.data.query, WASM datasource.query, workflow Data.Query, viz compute, agent tools
                                              |
                                              v
 +--------------------------- core/server/queryengine  (enforcement shell, NOT replaceable) ---------------------------+
 |  1 identify: principal from the credential, tenant from the credential, correlation id, caller kind                  |
 |  2 authorize each source: policy engine can(datasource:query, ds)  -> Decision + Restriction (row filter, field mask)|
 |  3 limits: rows, bytes, timeout, concurrency, cost units, federation limits   4 cache lookup (epoch vector)          |
 |  5 call the Planner (replaceable) with SourceAccess handles only  6 verify result against restrictions (always)       |
 |  7 redact, cache store, audit row, trace span, metrics                                                              |
 +-------------------------------------------|----------------------------------------------------------------------+
                                             v
 Planner / Federator implementation (extension `nebula.queryengine`, built in reference; admin may choose another)
    plan: proxy | union | federate | recalculate, pushdown by capability
    executes sources ONLY through SourceAccess{Query(ctx, sourceRef, NativeQuery)}  <- enforcement shell issues the handle
                                             v
                      connector.Connector (per datasource type)  via netguard, credentials injected by the shell
```

The **enforcement shell** is core code: it owns identity, authorization, restrictions, limits, credentials, caching epochs, audit and redaction. A **planner** is a replaceable implementation (the built in reference engine, or a contributed one) that turns a request into source queries and post operations. A planner never sees a credential, a connector, a network client or an unrestricted result: it receives `SourceAccess` handles that run a native query through the shell (authorization and restrictions were decided before planning and are applied again at each source call). This is how "extensions' backends follow the engine" without letting a replacement engine become a bypass (S-068).

## 3. The public interface (Go, sketch; TypeScript twin in `@nebula/sdk` later)

```go
// package queryengine
type Engine interface {
    // Plan validates, resolves sources, authorizes, estimates cost and returns the plan. It touches no data.
    Plan(ctx context.Context, r Request) (*Plan, error)
    // Query plans and runs. Result frames are the existing connector.Frame, with Meta extended (section 3.2).
    Query(ctx context.Context, r Request) (*Result, error)
    // Stream runs and delivers frames in chunks with credit based flow control (workflows, large exports).
    Stream(ctx context.Context, r Request) (Cursor, error)
    // Capabilities describes sources and operations the caller may use (for editors and agents). Filtered by authorization.
    Capabilities(ctx context.Context) (Capabilities, error)
}

type Request struct {
    Sources  []SourceQuery   // 1..8
    Combine  Combine         // none (one source: proxy) | union | federate{Join} 
    Compute  []Op            // recalculate: filter, project, aggregate, rate, rollup, derive, sort, limit, rename, bucket
    Time     TimeRange       // absolute or relative ("now-1h"), bound once for all sources
    Limits   Limits          // asks only; the shell clamps to ceilings
    Cache    CacheMode       // use | bypass | refresh
    Caller   Caller          // {kind: ui|api|workflow|agent|viz|system, id}; informational and for quotas, never for authorization
}
type SourceQuery struct {
    Alias      string
    Datasource string          // id; never a URL or host
    Language   string          // optional: a language handled by query.Router (ppl, sql, promql, ...)
    Query      string          // language text, or
    Native     json.RawMessage // the type's own query document (validated by the connector's QuerySchema)
    Params     map[string]any  // typed bindings; never spliced into text
}
```

### 3.1 Modes

| Mode | Meaning | How |
|---|---|---|
| proxy | One source, one query, result as is (plus restriction, limits, cache, audit). This is today's behavior and the first migration target. | `Sources` has one entry, `Compute` empty. |
| union | Several sources with the same logical shape (for example two clusters, prod and staging), concatenated with a `source` column. | Frames are checked for compatible fields (name, type); incompatible fields are an error unless `align: byName` drops or null fills as asked; per source row caps then a total cap. |
| federate | Join or enrich across sources (logs by service with a Prometheus rate, traces with a metric). | A join in the engine on declared keys with a bounded build side (default 100 000 rows, memory accounted), hash join only, left/inner, no cross joins; both inputs are post restriction (section 6). Pushdown first: filters, projections and time buckets travel to the source query where the connector declares it can. |
| recalculate | Post processing of a result: filter, derived fields, aggregates, rate and increase, rollups to a coarser step, top n, unit conversion. | A small typed operator set (the same set as workflow `transform`), executed in the engine on frames already restricted; operators are pure and memory bounded. Where the connector can do an operator natively (declared in capabilities), the planner pushes it down and the shell verifies the result shape. |
| pushdown | An optimization, not a mode: the planner moves operators into the native query. | Driven by `Capabilities.Pushdown` of each connector, never by guessing; a pushdown is verified by an equivalence test per connector (conformance, section 8). |

### 3.2 Result

`Result{Frames []connector.Frame, Plan Summary, Warnings}`. `Frame.Meta` gains (additive): `Source` (alias), `Cache {hit, ageMs}`, `Restricted {fields, rows}` (booleans only, never the filter text), `Partial` (a source failed and policy allowed a partial answer), `Truncated` by which limit. Meta never carries credentials, internal hosts or a native query that contains injected restrictions (the executed query shown to a user is the user's own query; the injected predicate stays in the audit row of the admin, redacted).

### 3.3 Errors

Stable codes through `apierr`: `datasource_not_allowed`, `restriction_unsupported` (the datasource type cannot enforce the restriction for this query form; refused, never run unrestricted), `limit_exceeded` (with which limit), `rate_limited`, `source_unavailable`, `source_timeout`, `plan_invalid`, `query_invalid` (diagnostics from `query.Language`), `partial_result_refused`. User text follows the UX rule (no ids or paths).

## 4. The connector contract it consumes, and exactly what changes

Unchanged: `Connector` (`Type`, `Title`, schemas, `Test`, `Query`), `Instance`, `Frame`, `Registry`, registration in `init()`, statelessness, read only, netguard clients. Every existing connector keeps working with no edit.

Added, all **optional interfaces** the engine discovers with a type assertion (nothing breaks, no big bang):

| Addition | Purpose | Default when a connector does not implement it |
|---|---|---|
| `CapabilityProvider.Capabilities() Capabilities` | Declares pushdown operators (`filter`, `project`, `aggregate`, `timeBucket`, `sort`, `limit`), `rowFilter` (can enforce a typed predicate), `fieldMask` (can drop fields and mask values), `streaming`, `cancel`, `maxRows`, cost hints, languages. | Nothing pushed down; `rowFilter` and `fieldMask` false, so restricted principals get `restriction_unsupported` for that datasource unless the engine can apply the restriction exactly after the fetch (section 6.3). |
| `Request.Restrict *Restriction` (new field on `connector.Request`) | The typed restriction the shell computed: `RowFilter` (an AST of comparisons over named fields, and/or/not, no free text), `Fields` (allow list, deny list, masks). A connector that declares `rowFilter` must enforce it in the native query. | Field absent means no restriction. A connector that declares `rowFilter` and ignores it fails the conformance test. |
| `StreamQuerier.QueryStream(ctx, in, req) (FrameStream, error)` | Chunked frames with cancellation. | The engine calls `Query` and chunks the result. |
| `Explainer.Explain(ctx, in, req) (Explain, error)` | Cost and shape without data, feeds `Plan` and the cost estimate. | Cost estimate from `datasource.EstimateCost` (rows, days). |
| `Meta.Source` and the cache fields | See 3.2. | Filled by the shell. |

Not changed: the connector never receives a principal, a tenant name or a policy; it receives a typed `Restriction`. It never calls the vault; the shell decrypts per call into `Instance.Secrets` and drops it afterwards (as `datasource.Service.Query` does today).

## 5. Planner interface and the extension point

`contributes.queryEngine` (id, version, `planner` entry): an implementation of

```go
type Planner interface {
    Plan(ctx context.Context, r Request, caps SourceCapabilities) (Plan, error)
    Execute(ctx context.Context, p Plan, src SourceAccess) (Cursor, error) // all data via src
}
type SourceAccess interface { // issued by the shell, one per request
    Query(ctx context.Context, source string, n NativeQuery) (FrameStream, error) // authorization, restriction, limits, audit applied inside
}
```

The built in reference planner (`nebula.queryengine`, in process Go) implements proxy, union, federate (hash join), recalculate and pushdown for the shipped connectors. An admin may turn it off or choose another planner (same model as the scheduler of X35: `contributes` plus an admin choice; at least one planner must be active; the shell's own `proxy` path exists so the product works without any planner extension: single source, no compute). A contributed planner from a third party runs in the WASM host or as a remote service behind the executor idea of ADR 0006 (section 7 there); it gets only `SourceAccess` and its input, with the sandbox limits of the host. It is checked at install by the conformance kit; at `strict` and above it is a signed, pinned extension (C5).

## 6. Access control: datasource, field and row

### 6.1 Decision path (every source of every request)

1. Authenticate: principal and tenant come from the credential, never from the request.
2. Datasource level: `can(principal, datasource:query, datasource:<id>)` through the policy engine of ADR 0004 and 0005 (today: token allowlist and role permission; becomes role permissions of the `core.datasource` type in X36.3). Denied sources fail the request with `datasource_not_allowed` before planning; the error does not reveal whether the id exists to a caller without `visible` (S-045 pattern).
3. Restriction lookup: `Access.Restrictions(ctx, principal, datasource) (Restriction, error)` from the policy engine: row filter and field masks attached to the permission (X36.8, "DLS and FLS"). Until X36.8 exists the hook returns the empty restriction and the interface is already in place, so no consumer changes later.
4. Capability check: if a restriction is non empty and the connector does not declare the matching capability for this query form, apply 6.3 or fail with `restriction_unsupported`.
5. Rewrite: the shell passes `Request.Restrict` to the connector (pushed down) and/or applies the engine side filter. A connector that enforces natively is still verified (6.2).

### 6.2 Verification after the fact (defence in depth)

The shell inspects every result frame: no field outside the allowed set (names and labels), masked fields carry the mask, and rows pass the row filter when it is checkable on the returned columns. A violation drops the result, writes an audit row `query.restriction_violation` with the connector type and raises an alarm metric: a bug in a connector must not leak data (S-047).

### 6.3 Engine side enforcement (when a connector cannot)

Allowed only when exact: a field deny or mask is applied after the fetch (the fetch may over read, which is acceptable only when the fields are not used to compute anything else in the source's own aggregation: a query that aggregates over a masked field at the source is refused). A row filter is applied after the fetch only if the filter's fields are present in the result and the query is not an aggregation that already collapsed rows; otherwise `restriction_unsupported`. Ordering problems (limit before filter would return too few rows) are solved by pushing the predicate into the query where the type supports it, else refused. Fail closed is the rule; the capability matrix in the doc of each connector says what is supported.

### 6.4 Federation, derived data, side channels

- Restrictions apply per source before any join or compute. A join key over a masked field is refused (a join is an equality oracle); a derived field inherits the strictest restriction of the fields it reads (field lineage is tracked through `Compute`), so `aggregate(count)` over a denied field is refused unless a policy marks the field `aggregate_only` (later, explicit).
- **Restricted or masked fields are refused in every non projection position (R54-06).** Lineage covers predicates (`WHERE`, `HAVING`, join conditions), `ORDER BY`, `GROUP BY`, window partitions and orders, `DISTINCT`, top-k and limit-with-sort, and any compute input: a masked or denied field in such a position is refused with `restriction_unsupported`, because filtering, ordering or grouping on it is a search oracle (`WHERE ssn LIKE '1%'`, binary search on row presence, `ORDER BY field LIMIT 1`). Only projection (where the mask is applied to the output) is allowed. A language without a parser that can prove the positions refuses restricted sources. Row filters have the dual problem: counts, ordering, limits and totals are computed after the row filter.
- The cache key includes the restriction fingerprint (hash of the effective restriction), so two principals with different masks never share an entry, and a principal never sees a result computed for a broader one (section 7).
- Error messages and `Plan` output never contain the restriction predicate, only that one exists.
- Time range, row counts and cost estimates are computed after restriction so the `total` is not an oracle for hidden rows (S-047 test).

## 7. Limits, cache, audit

**Limits** (all hard, clamped by the minimum of request, identity, tenant, site): rows per source and total, bytes, wall clock per source and overall, concurrent queries per tenant and identity (extends `Guard`), cost units, sources per request (8), federation build side rows and bytes, compute operator count, memory per request (accounted; exceeding fails with `limit_exceeded`, nothing spills to disk in v1). Workflow runs and agents pass `Caller` for per caller quotas.

**Cache**: in memory LRU per tenant, bounded bytes, optional later persistence encrypted with a tenant key. Key = hash of (tenant, datasource id, datasource config version, normalized request, bound time range snapped to a bucket, restriction fingerprint, engine and planner version). An entry stores the **epoch vector** it was computed under: `E_tenant` (policy), `E_datasource(id)` (config, secret rotation, enable, delete), `E_source(target)` (a workflow `write` to an index or dataset that the datasource reads bumps it, so a refresh workflow's dashboard sees new data at once), `E_principal` (role or grant change, X36). A hit requires equal epochs; otherwise it is a miss. TTL by source (default 15 s for relative "now" ranges, longer for closed historical ranges), singleflight for identical concurrent requests, errors cached only for 2 s, never cache `partial` results. `cache: bypass` is allowed to everyone, `refresh` needs `write` on nothing but is rate limited. Because epochs come from the authorization engine's counters (ADR 0005 section 6), a revoked grant invalidates immediately in a single node; across nodes the staleness bound of the level (C11) applies and is the same bound as for decisions. Cache hits still pass steps 1 to 3 (authorization is never served from the result cache).

**Audit**: one row per engine request, hash chained, by the shell: actor, run identity, caller kind and id, correlation id, sources and languages, query hash (text only where the audit policy for the tenant allows it, after redaction, ADR 0008), restriction fingerprint, rows, bytes, cache hit, duration, outcome (`ok`, `denied`, `limit`, `error`, `partial`). Denials and limit refusals are audited like successes. Sampling of successful reads is a tenant setting; denials are never sampled (C1).

## 8. Migration plan: every extension backend through the engine, no big bang

Principle: the engine ships first as a facade over today's `datasource.Service.Query` with identical behavior, every consumer already enters through the choke point, so most migrations are "no code change, same tests green, then opt in to features". Each step lands with the conformance tests of 8.2 and a rollback (a config flag `queryengine.mode`: `legacy` (direct), `shadow` (engine runs and its answer is compared with the legacy one, legacy is returned; diffs hold hashes and shapes only, never rows, and shadow runs as the same principal with the same restriction under a bounded load share since it doubles query load), `engine`).

### 8.1 Ordered steps with risk

| Step | Scope | What changes | Risk | Size |
|---|---|---|---|---|
| M0 | Conformance suite and golden captures | Record request and frame golden files for explorer, metrics, trace and dashboards queries against the dev data stack and fakes; measure p50 and p99 | none | M |
| M1 | Engine facade (proxy mode only) | `queryengine.Engine` wraps `datasource.Service.Query` and the `query.Router` executor; shell steps 1, 2, 7 as today; new fields optional; `queryengine.mode=shadow` | low: same code path; risk is accidental behavior change in error shapes, caught by M0 goldens | M |
| M2 | Explorer and Metrics (log and PromQL search) | Frontends unchanged (they call the same HTTP); the server path flips to `engine`; Explorer gets `cache` and a `union` of data sources (query two clusters) behind a flag | low: read only, no stored objects; highest traffic so perf budget matters | S |
| M3 | Trace | Same flip; trace to logs gets federation (log lines of a trace id across two sources) after M5 | low | S |
| M4 | Dashboards and saved queries | Panels with several queries move to one engine request with shared time range and cache (fewer calls); dashboard variables resolve through the engine | medium: panels are the heaviest consumer and the cache epochs must be right; ship cache off by default | M |
| M5 | Federation and recalculate in the reference planner | Hash join, union, compute operators, pushdown for ClickHouse, OpenSearch (PPL) and PromQL | medium: new code, memory accounting, correctness of pushdown (equivalence tests) | L |
| M6 | Workflows (`Data.Query`) and agent tools | Workflow query steps and MCP query tools enter with `Caller` kind `workflow` and `agent`; per caller quotas | medium: new principals (service identities), cost control | S |
| M7 | WASM host `datasource.query` and `migratesvc` | Same call, different entry; migrate jobs use the engine for verify queries only | low | S |
| M8 | Restrictions (X36.8) | Implement `Restrict` in connectors one at a time (ClickHouse row policy or WHERE wrap, OpenSearch filter, Prometheus label matcher injection); the engine side fallback 6.3 for the rest | high: a bug leaks data; adversarial test suite first (S-047) | L |
| M9 | Contributed planners and the admin choice | `contributes.queryEngine`, conformance kit as a gate | medium: new trust boundary | M |
| M10 | Remove `legacy` mode | Delete the direct path after two releases in `engine` with no shadow diffs | low | S |

### 8.2 Conformance tests (a kit in `core/server/queryengine/conformance`, every planner and every connector with new capabilities runs it)

1. **Equivalence**: for a corpus of requests per connector type, `legacy` and `engine` frames are equal (names, types, values, meta that is not new).
2. **Authorization**: a principal without the datasource permission gets the same error code and shape on every entry (REST, MCP, SDK, WASM, workflow); cross tenant ids look like not found.
3. **Restriction**: for each restriction kind, results contain no forbidden field or row on a generated corpus including adversarial queries (aliases, subqueries, unions, wildcards, `SELECT *`, aggregates over masked fields, joins on masked keys); a connector declaring `rowFilter` that leaks fails. Oracle cases (R54-06): `WHERE <masked> LIKE 'a%'`, range and equality predicates, `ORDER BY <masked> LIMIT 1`, `GROUP BY <masked>`, `HAVING`, `DISTINCT`, window `PARTITION BY` and `ORDER BY`, top-k on a masked field, `COUNT` with a masked predicate, binary search on row presence, a restricted field reached through an alias or subquery; each is refused with `restriction_unsupported`.
4. **Limits**: rows, bytes, timeout, concurrency and federation limits trip with the right code and free resources (no goroutine or memory leak).
5. **Cache**: a hit equals a miss; each epoch bump (policy, datasource edit, secret rotation, workflow write) causes a miss; two principals with different restrictions never share; cross tenant keys never collide.
6. **Pushdown equivalence**: pushed down and engine side results equal on a fixed dataset.
7. **Failure**: a source that times out, errors, returns malformed or huge frames, or panics yields the documented outcome (`fail` by default, `partial` only when asked and allowed).
8. **Audit and redaction**: exactly one audit row per request, credentials and canaries never in logs, meta, errors or traces (ADR 0008 canary corpus).

## 9. Visualization compute, aggregation and enrichment on top

The engine's `Compute` operators are the one place to recalculate, so there is one implementation and one security review:

- **Visualization compute**: a visualization type (`viz: {type, version, options}`, ADR 0002) may declare `compute` in its data requirements (for example `rate` over a counter, `topN`, `histogram` bucketing, a percent of total). The dashboard host sends the requirement as `Compute` operators with the panel query; packs never compute over restricted fields in their own code because they receive frames after restriction. A pack that needs an operator the engine does not have gets the frames and computes on its own (display only; the data is already restricted).
- **Aggregation for logs and traces**: log search (Explorer) uses `aggregate` and `bucket` for histograms and top values (field value counts are computed on restricted frames, so a hidden field gives no counts). Trace views use a `traceSummary` operator set (span counts, error counts, duration percentiles per service and operation) that is implemented once and used by the trace page, workflows and alert rules.
- **Enrichment**: a `lookup` operator adds fields from a second source or from a small dataset (service owner, environment, deployment version) through the federate path with the same restriction rules (join key must not be masked); enrichment of logs with trace fields (service, status) and of traces with log counts is a documented recipe, not a hidden join. Enrichment results are labeled with `Meta.Source` per field so the UI shows where a value came from.
- **Where it runs**: always in the engine process behind the limits; heavy recalculation belongs in the data store (pushdown) or in a workflow on an executor of ADR 0006 that writes a dataset which visualizations then read.

## 10. Failure and security model

| Concern | Rule |
|---|---|
| SSRF | Requests never carry a URL or host. A datasource's endpoint is configuration validated at save and used only by connectors through `connector/netguard` clients: private, loopback and link local ranges refused unless the operator allows a narrow range, checks at dial time on the resolved address (DNS rebinding), no redirects to other hosts, an allow list of schemes, bounded response size and time. The engine adds no new egress. A planner extension has no network. Query text that contains URLs (for example in `file()` or `url()` table functions of a SQL dialect) is refused by the language binding allow lists (SQL: no table functions that reach the network or file system). |
| Credential injection | Secrets are decrypted per call by the shell (`Instance.Secrets`), held only for the call, never passed to a planner, never in `Meta`, errors, logs, traces or cache entries; the executed query shown to users is redacted by the same redaction library (ADR 0008). |
| Tenant isolation | Tenant from the credential only; datasource ids are resolved inside the tenant; cache, plans, quotas and connection pools are keyed by tenant; federation across tenants does not exist (a source from another tenant cannot be named, and the shell's lookup returns not found); metrics and logs about queries are tenant labeled and redacted. |
| Failure | A source failure fails the request by default (`onSourceError: fail`); `partial` is opt in per request, allowed only for union and recalculation of independent sources, marks `Meta.Partial`, is never cached and is refused where the policy requires complete data (reports). A planner that panics or exceeds its budget is stopped and the request fails; the shell stays up (panic fences per request). Circuit breaker per datasource (open after N consecutive failures, half open probes) so a dead source does not exhaust workers. |
| Resource abuse | All limits in section 7; a federation build side that exceeds memory fails with `limit_exceeded`; per tenant concurrency pools so one tenant cannot starve another. |
| Injection | Parameters are bound by the language bindings, never concatenated; restriction predicates are typed ASTs rendered by the connector, never text from a user or a policy author concatenated into a query. |
| Replacement engine | Cannot bypass enforcement (section 2); is tested by the conformance kit; a violation found at runtime disables the planner for the tenant and raises an alarm. |

## 11. Backlog mapping

X42.2 interface, enforcement shell and reference planner (proxy first), X42.3 migrate explorer and metrics (M1, M2), X42.4 migrate trace, dashboards, viz and workflows (M3, M4, M6, M7), X42.5 federation, recalculate and enrichment layer (M5, section 9), X42.6 restrictions (M8, depends on X36.8), X42.7 contributed planners (M9). Details and dependencies in `docs/BACKLOG.md`.

## 12. Status: first slice built (X42.2a, 2026-12-28)

Package `core/server/queryengine`; wiring `cmd/nebula/wire_xqueryengine.go` (config keys `queryengine.*`, see `docs/CONFIG.md`).

- **Interface**: `Engine{Plan, Query}`, `Request{Sources (one), Combine (none), Time, Limits, Restrict, Caller, Principal (filled by the shell, never read from the caller)}`, `Result{Frames, Warnings, Plan, Truncated, Restricted}`. `Stream` and `Capabilities` come with the planner.
- **Shell**: the router's executor is replaced by `shellExec` per request, so every source call passes authorization (`Config.Authorize`, today `datasource.Service.AuthorizeQuery`: principal, `query` scope, token allowlist; the authorization engine datasource permission plugs in here with X36.3e), the row ceiling and the timeout, and then ends in `datasource.Service.Query`, which keeps its own guard, secret injection and audit. Result row and byte caps, per tenant concurrency, error redaction (`redact.Message` on message, hint and details; an error that is not an `apierr` becomes a fixed sentence), one audit row per request (hash and length of the query, never the text, never the restriction rule, correlation id, caller kind), span `queryengine.query` with allow listed attributes.
- **Restrictions (R54-06)**: `Restriction{Fields (deny, mask), RowFilter (reserved)}`. A restricted field is allowed only as a bare column of the projection (SQL select list, PPL `fields`/`table`); every other position, a calculation over it, a subquery, union, join, window, a string that names it, a native query, an unknown language or any row filter is refused with `restriction_unsupported` before a source runs (conservative: it may refuse a safe query). Allowed projections are enforced engine side after the fetch (denied columns and labels removed, masked values replaced, aliases followed) and verified. Corpus: `core/server/queryengine/restrict_test.go`. No policy source exists yet, so nothing in production sets `Request.Restrict`.
- **Modes**: `legacy` (default, untouched), `shadow` (legacy answers; `queryengine.shadow_percent` of requests also run on the engine in the background, same principal, same pinned clock, at most `shadow_max_inflight` at once; only error code, counts and hashes are compared and logged), `engine`. The flip is `Service.SetQueryRunner`; the only flipped route is `POST /v1/query` (explorer, metrics and trace use it). `POST /v1/datasources/{id}/query` and the other entry points are unchanged.
- **Equivalence and goldens (M0)**: `core/server/datasource/queryengine_test.go` records request, what the connector received, status and body of 17 cases (explorer, metrics, trace shapes and the error cases) in `testdata/queryengine/*.json` and asserts `engine` and `shadow` return the same bytes. Regenerate with `-update-golden`.
- **Known difference**: the legacy path returns a backend error text after removing only the datasource's own stored secrets, so a driver error that carries a connection string reaches the caller. The engine redacts it (`TestQueryEngineRedactsBackendErrorsLegacyDoesNot`). Moving the redaction into `datasource.Service.mapErr` for legacy as well is a small follow up.
- **Errors (S-078, R63-01)**: connector error text, including an `apierr` a connector builds from upstream text, passes `redact.Credentials` (the credential floor: DSNs and URLs with a password, tokens, Authorization headers, key ids and signatures; addresses stay for the administrator and the operator) in `datasource.Service` and in the shell, so legacy and engine mode return the same text.
- **Stars (R63-02)**: when the SQL projection has a star, any position (`ORDER BY 2`, `GROUP BY 1`, `LIMIT n BY 2`), `ALL`, `tuple(...)`, `DISTINCT`, a star modifier (`EXCEPT`, `REPLACE`, `APPLY`) and `COLUMNS(...)` is refused.
- **Shadow cost (R63-04)**: a shadow run is marked (`datasource.WithShadow`), skips the cost guard and the per tenant concurrency slot, is not started when the person's own query was refused with 429, and both audit rows carry `shadow`.


## Variables in a query (M8.10)

`POST /v1/query` takes `vars` beside `text`: `{"env": "prod"}` or `{"env": ["a","b"]}` for a multi value variable. `$env` and `${env}` in the text name them. The server binds the values per language and never splices them as syntax (`core/server/query/vars.go`), before the router or the query engine sees the request, with the same datasource checks as the run:

| Language | Binding |
|---|---|
| SQL on ClickHouse | the reference becomes `{nbl_v_env:String}` (`Array(String)` for several values) and the value travels in `params` (the connector writes a String parameter in the escaped text form ClickHouse reads: backslash, tab, line break and NUL are escaped once on the wire, M8.11, so the value you gave is the value bound; an Array literal is sent as built; the type is read only from a placeholder outside quotes and comments, and one name used with two different types is refused); inside a quoted string only a literal that is exactly the reference can be bound |
| PPL, PromQL, SQL on OpenSearch | one string literal of the language, quote, backslash and line breaks escaped; several values outside a literal are a comma list of literals; a control character is refused; the bound text is lexed again and each value must stay inside its own literal |

A reference to a name that is not in `vars` stays as written (`$__rate_interval`). A reference in a comment or a quoted name is refused. A multi value variable inside a literal is refused (use it outside quotes). Dashboards send only the variables a panel's text uses; a panel saves `{datasourceId, language, query}` and runs through this call as the person who views it, so the datasource allowlist, tenant, rate limit (`Retry-After`) and audit are the server's. A panel on a query that is not PPL, SQL or PromQL runs natively and may not use variables. Tests: `core/server/query/vars_test.go` (hostile values per language), `core/server/datasource/m8_query_test.go`, `tests/ui/dashboards-m810.spec.mjs` (dev data stack).

## Transform operators (G1.1)

`core/server/frameops` is the one pure set of frame transforms: `filter` (an expression through an injected `Evaluator`, or structured conditions `{col, op, value}` with eq, ne, lt, le, gt, ge, contains, prefix, in, exists, which need no evaluator), `project`, `rename`, `calc`, `union`, `join` (inner, left), `sort`, `limit`, `aggregate`. It imports neither the workflow engine nor a connector implementation. `Limits{MaxRows, MaxCells}` (defaults 100,000 rows, 2,000,000 cells and 1,000 columns; the cell cap is the memory bound and the column cap the bound on the operators that cost rows x columns; `Cancel` is polled every 2,048 rows in the long loops) are checked while a result is built, so a join or union stops at the cap instead of allocating first. Output column names are unique (a join suffixes a clash `_right`, `_right2`; project, aggregate and rename refuse a repeat). `FromFrame` and `ToFrame` convert `connector.Frame` and keep labels, unit and meta for columns that survive. The workflow `transform` step already runs on it. The query engine does not call it yet: G1.2 adds an optional `transforms` list to `POST /v1/query` and to a dashboard panel, applied after restriction (so a transform sees only what the caller may see), and the same operators then serve recalculation (X42.2b).

## Built in languages are registered, not special (G2.1)

PPL, PromQL and SQL live in `core/server/query/builtin`; the router (`core/server/query`), the query engine and the datasource service work on `query.Language` and the registry they are given. `cmd/nebula/wire_query.go` calls `builtin.RegisterDefault()` once at start, and extension languages (`contributes.queryLanguages`) are added to the same registry. Two small seams replaced the places where the router named a grammar: the optional `query.TimeFilterer` (PPL applies `timeField`; other languages get the existing warning) and `query.Tokens(lang, text)`, the one lexical profile that both the grammars and variable binding use. The variable quoting table (`styleOf`) still keys on the three language ids: it is a security rule of binding, not grammar. `TestOnlyTheProcessWiringImportsTheBuiltinGrammars` fails when any other non test file imports the builtin package.
