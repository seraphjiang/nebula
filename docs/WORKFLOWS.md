# Workflows: definition, execution, isolation (design, X41.1)

Design only. Decision record: `docs/adr/0006-workflow-engine.md`. Query access for steps: `docs/QUERY-ENGINE.md` (ADR 0007). End to end trace and redaction: `docs/OBSERVABILITY-E2E.md` (ADR 0008). Threats: `docs/SECURITY-DESIGN-REVIEW.md` section 7e (S-062 to S-075). Format: `schema/workflow.schema.json`, examples `docs/examples/workflows/*.json`, test `tests/unit/workflow-schema.test.mjs`. Nothing in this page is built except the schema and the example test. The user request is the last section of `docs/REQUIREMENTS.md` (2026-12-28).

## 1. What a workflow is

A workflow is a typed JSON document (data, never code) that describes a bounded graph of steps: run a query, reshape the rows, write them to an index or dataset, then rebuild a visualization, metric, dashboard or report from them. A person, the API, an agent over MCP or the scheduler (X35) starts a run. A run has an identity, limits, a trace and an audit trail, and executes in an isolated worker, never in the server's request path or main goroutine.

Non goals for v1: arbitrary user code in steps (no scripts; extensions add step kinds through `contributes.workflowSteps` later, run in their own sandbox), long lived human approval flows, distributed transactions across data stores (a run is at least once with idempotent writes, section 7.6), a general purpose ETL engine (large joins belong in the data store; the query engine of X42 pushes work down).

Shape of the system (all boxes are replaceable behind the interface named under them):

```
 trigger (human, API, MCP, scheduler)            editor UI / API / MCP tools
        |                                                   |
        v                                                   v
 +-----------------+  authorize (X36 can)   +----------------------------+
 | workflow service|----------------------->| authz engine (core/server) |
 | (control plane) |  audit, quota, cost    +----------------------------+
 | validates, plans|
 | persists run    |  RPC: Start / Heartbeat / Cancel / Progress / Result
 +--------+--------+-----------------------------------------------+
          |  Executor interface (section 7)                         |
          v                                                         v
  in-process isolated worker   separate OS process   remote service   container / serverless
  (goroutine + WASM or fenced   (re-exec of nebula,    (mTLS RPC)       (job per run)
   step runner, never main)      seccomp, rlimits)
          |  every data access is a call back to the control plane or the query engine:
          v  step -> QueryEngine.Query / Write / Ref actions, with the run's identity, per call authorization
```

The control plane holds state and decides. Workers hold nothing durable: they receive a signed run envelope, execute steps and stream events. A worker has no database handle, no vault handle and no listening port; its only outbound path is the RPC back to the control plane (and, for remote classes, a named endpoint the operator configured).

## 2. Terms

| Term | Meaning |
|---|---|
| Definition | The JSON document (format 1). Versioned, owned resource of type `workflow` (X36). |
| Run | One execution of one definition version with bound parameters. State machine in section 6.1. |
| Step | One node. Has an id, a type, optional `timeoutMs`, `retry`, `onError`. |
| Attempt | One try of one step (retry creates attempts). Attempts have ids; effects are idempotent per `(run, step, iteration)`. |
| Executor | Where a run executes (section 7). Chosen by operator policy through `run.executorClass`, never by the definition naming an endpoint. |
| Identity | The principal the run acts as: the person who started it, or a service identity (X35.3). |

## 3. Definition format (format 1)

A definition is a JSON object validated by `schema/workflow.schema.json` (structural half) and by the semantic validator (X41.2, reference implementation of the rules in the test). Problems are reported as `file: CODE path: message` with the stable codes of section 3.9, like the tour format (`TOUR0xx`). The schema has `additionalProperties: false` nearly everywhere: unknown members are errors, so a typo never silently disables a limit.

### 3.1 Top level

| Member | Meaning |
|---|---|
| `format` | `1`. |
| `id` | `^[a-z][a-z0-9-]{0,63}$`, unique per tenant. |
| `title`, `description` | Plain text, no markup characters. |
| `params` | Typed parameters (3.2). |
| `run` | Limits and identity (3.7). `run.as` and `run.maxRuntimeMs` are required: there is no unlimited run and no default identity. |
| `triggers` | How a run may start (3.8). Empty or missing means "manual and API only if the role allows". |
| `steps` | The root sequence, 1 to 100 steps, depth at most 6, at most 300 steps in total. |
| `outputs` | Named expressions evaluated at the end; the result of a run. |

No member holds a secret, a URL, a host name, a file path or an image name. Data sources, identities, extensions, dashboards and workflows are referenced by id and resolved by the control plane under the run's identity. The validator refuses secret-looking keys and values (WF017) and URLs (WF019).

### 3.2 Parameters

`params.<name>` has a `type` (`string`, `number`, `integer`, `boolean`, `duration`, `string[]`, `object`), optional `required`, `default`, `enum`, `min`, `max`, `maxItems`, `maxLength`. A run supplies values; the control plane validates and coerces them before a worker sees them (unknown names are refused, missing required ones too, list and string sizes are bounded; unbounded input has no type). There is no `secret` parameter type: a secret never enters a run as a parameter (section 10). Parameters appear in expressions as `${params.name}` and in query text, where they are bound, not concatenated (3.5).

### 3.3 Step types

Every step has `id` (unique in the definition, WF006), `type`, optional `title`, `timeoutMs`, `retry`, `onError` (`fail` default, or `continue`, which records the failure and lets later steps test `${steps.<id>.status}`).

| Type | Required members | What it does | Authorization (section 9) |
|---|---|---|---|
| `query` | `datasource`, `language`, `query` | One query through the query engine (ADR 0007) with `from`, `to`, `maxRows`, `cache`. Output: a frame set. | `datasource:query` on the datasource, plus the engine's row and field filters |
| `transform` | `input`, `op` | Bounded in memory frame operations in the worker: `union`, `join`, `project`, `filter`, `aggregate`, `sort`, `limit`, `rename`, `derive`. No I/O. The operators are `core/server/frameops` (shared with the query engine, G1.1); a result over the step's row cap (`maxRows`) the cell cap (2,000,000 cells, so a frame of 3 columns holds at most 666,666 rows whatever `maxRows` says; the error names the rows that fit) or the width cap (1,000 columns) is a `limit_exceeded` step error, checked while it is built and for an input frame before its row view is built. Output column names are unique: `join` names a clashing right column `c_right`, `c_right2`, ...; `project`, `aggregate` and `rename` refuse a repeated name (`invalid`). A cancelled run stops a long transform at the next poll. | none beyond the run's own data |
| `write` | `target`, `input`, `idempotencyKey` | Writes frames to an `index` or `dataset` with `append`, `upsert` (needs `key`) or `replace`. | `write` on the target resource, per call |
| `visualization.refresh`, `metric.refresh`, `dashboard.refresh`, `report.render` | `resource` | Rebuild or refresh the named resource through its extension's published action; for a report, render and store. | `write` (or the type's refresh action) on the resource |
| `workflow.call` | `workflow` | Runs another workflow as a child run (sync wait or fire and forget); depth at most 3, no cycles (WF022); the child runs as the same identity unless the child's `run.as` is a service identity the caller holds `use` on. | `execute` on the child |
| `action.call` | `extension`, `action` | Calls a published extension action (the same actions the command palette and agents use, with schema checked `args`). | the action's own check |
| `sequence` | `steps` | Steps in order. | none |
| `parallel` | `branches` (2 to 16) | Branches run at once, `maxConcurrency`, `join: all` or `any` (`any` cancels the rest), `onBranchError: failFast` or `collect`. | none |
| `loop` | `forEach`, `as`, `maxIterations`, `steps` | Iterates a list. `maxIterations` is required and at most 1000 (WF009); a list longer than the limit fails the run with `limit_exceeded`, it is never truncated silently. `maxConcurrency` up to 16. | none |
| `decision` | `cases[{when, steps}]`, `otherwise` | The first case whose expression is true runs. | none |
| `wait` | `durationMs` | Bounded delay (at most 5 min, counted against `maxRuntimeMs`). | none |
| `fail` | `message` | Fails the run with a plain message (an assertion). | none |

Extensions add step types later through a contribution point with a JSON Schema for the step and a declared authorization check; the engine never loads code from a definition.

### 3.4 Control flow semantics

- **Sequence**: root `steps` and `sequence` run in order; a failed step (after retries, with `onError: fail`) ends the enclosing sequence and bubbles up.
- **Parallel**: branches are separate scopes. A step in one branch cannot read a sibling's output (WF021); after the join all branch outputs are readable. Concurrency is capped by the step, by `run`, and by tenant quota, whichever is lowest.
- **Loop**: iteration `i` gets `${as}` bound to element `i` and `${loop.index}`; outputs of steps inside are collected per iteration as `${steps.<loopId>.items[i]}`; `${steps.<loopId>.count}` is the number of iterations run. Iterations are independent runs of the body and idempotency keys must include the loop variable (the example uses `${run.id}-${svc}`).
- **Decision**: expressions are side effect free and bounded (3.5).
- **Retry**: `retry: {attempts 2..10, backoff {fixed|exponential, initialMs, maxMs, factor, jitter}, on [...]}`. The classes are `timeout`, `unavailable`, `rate_limited`, `executor_lost`, `error`. Denied (authorization), invalid and `limit_exceeded` are never retried, whatever the definition says. A retry of a `write` needs its idempotency key (always required) and a stable one (section 7.6). The run caps total retries with `run.maxRetries`.
- **Timeout**: `timeoutMs` per attempt (default `run.stepTimeoutMs`, else the operator default). `run.maxRuntimeMs` is a wall clock cap on the whole run including waits and retries; a step timeout greater than the run cap is an error (WF012). Both are enforced by the control plane; a worker that does not stop is killed (section 8).
- **Cancel**: a run can be cancelled by its starter, an admin or the system (quota, shutdown). Cancel is a state, not a crash: workers stop at the next step boundary and are killed after a grace period.

### 3.5 Expressions

Strings of the form `${...}` and `when`, `forEach`, `input` and `outputs` values use a small expression language (a CEL like subset): literals, `params.*`, `steps.<id>.{status,output,rowsWritten,error}`, `run.{id,startedAt}`, `now`, the loop variable, comparison, boolean operators, arithmetic, `size`, `has`, `contains`, `startsWith`, `duration`, list indexing and a short allow listed function set. No loops, no recursion, no user functions, no I/O, no regular expressions of unbounded cost (RE2 only, input capped); evaluation has a step budget and a size cap, so every expression terminates (WF020 for a syntax or unknown name error). `steps.<id>` refers only to steps that completed earlier in document order and are visible in the scope (WF021).

Query text is a template with bound values: `${params.service}` inside a `query` string is passed to the language binding as a typed argument and escaped for that language (label value, string literal, identifier), never spliced as raw text, so a parameter cannot add clauses (S-063 test). Where a language cannot bind a value safely, the validator rejects the interpolation at validation time and the author uses a parameter of type `enum`.

### 3.6 Limits (all hard, all enforced outside the worker)

Absolute maxima are in the schema; the operator sets lower ceilings per tenant and per identity, and a definition can only ask for less than the ceiling at the time of the run (a ceiling lowered later wins). The effective value is the minimum of definition, identity, tenant and site values.

### 3.7 `run`

`as` (3.1, section 4), `mode` (`sync`, `async`, `either`), `maxRuntimeMs` (1 s to 24 h), `stepTimeoutMs`, `memoryMb` (16 to 4096, default 256), `maxOutputKb` (result and per step output cap), `maxRows` (rows read per run), `maxQueries`, `maxRetries`, `concurrency` (runs of this definition at once, 1 to 8), `executorClass` (a class name such as `default`, `reports`, `remote-batch`; the operator maps a class to an executor, so a definition cannot point a run at an endpoint).

### 3.8 Triggers

`manual` (UI button), `api` (REST call), `mcp` (agent tool, `approval`: `always`, `writes` (default), `never`), `schedule` (cron or `everyMs` of at least 60 s, `timezone`, `missed`: `skip` (default), `run_once`, `catch_up` with `maxCatchUp`). A trigger enables a path; it never grants it: the caller still needs `execute` on the workflow (section 9). A `schedule` trigger needs `run.as` of kind `service` or `creator` (WF015): there is no login at 03:00, so the run acts as a service identity or as the creator through a stored delegation (section 4.2a); copying or borrowing a stored user session is exactly what the design forbids. `mcp` with `approval: never` on a workflow that writes or runs as a service identity or a creator delegation is refused (WF025).

### 3.9 Rule codes

Codes are stable; messages may improve. "Schema" rules are checked by `schema/workflow.schema.json` (annotated with `x-rule`), "doc test" rules by the reference checker in `tests/unit/workflow-schema.test.mjs`, "engine" rules need state the document does not have.

| Code | Rule | Checked by |
|---|---|---|
| WF001 | not a JSON object, or a required top level member is missing | schema |
| WF002 | unknown member (typo, or an attempt to add a forbidden member such as `url` or `secret`) | schema |
| WF003 | `format` is not 1 | schema |
| WF004 | `id` is not `^[a-z][a-z0-9-]{0,63}$` | schema |
| WF005 | `title` empty, too long or containing markup characters | schema |
| WF006 | step id malformed or used twice | schema, doc test |
| WF007 | unknown step type or a step that matches no type | schema |
| WF008 | reference to a parameter that is not declared | doc test |
| WF009 | loop without `maxIterations`, or above 1000 | schema |
| WF010 | parallel with fewer than 2 or more than 16 branches | schema |
| WF011 | retry attempts or backoff outside the bounds | schema |
| WF012 | `maxRuntimeMs` outside 1 s to 24 h, or a step timeout above `maxRuntimeMs` | schema, doc test |
| WF013 | nesting deeper than 6 | doc test |
| WF014 | more than 300 steps in total | doc test |
| WF015 | `schedule` trigger on a workflow that runs as neither a service identity nor a creator with a valid stored delegation (decision 1 of section 15; the delegation itself is checked by the engine, X41.5, not by the schema) | doc test |
| WF016 | `run.as` is not `user`, `creator` with a `delegation` reference, or `service` with an `identity` | schema |
| WF017 | a secret-looking key or value in the definition | doc test |
| WF018 | `upsert` without `key`, or a retried write without an idempotency key | doc test |
| WF019 | a URL or host literal in a step (endpoints are never in definitions) | doc test |
| WF020 | expression syntax error, unknown function or unknown name | doc test |
| WF021 | reference to a step that has not completed before, or sits in a sibling scope | doc test |
| WF022 | sub-workflow cycle or depth above 3 | engine |
| WF023 | `sync` mode with `maxRuntimeMs` above the synchronous cap (60 s) | doc test |
| WF024 | `memoryMb` outside 16 to 4096 | schema |
| WF025 | `mcp` trigger with `approval: never` on a workflow that writes or runs as a service identity | doc test |
| WF026 | duplicate trigger, or schedule interval under 60 s | doc test |

Engine only checks at run time (not rule codes of the document): the identity still exists and is allowed, ceilings of tenant and site, definition version pinned by hash, parameters valid, every referenced resource exists and is visible to the identity.

## 4. Run identity and the credential model

A run acts as exactly one identity, fixed when the run is created and recorded in the run row (`actor`, `identity`, `trigger`, `startedBy`).

1. **`as: user` (login identity).** The run acts as the person who started it. A start from the UI, the API or MCP gives the control plane the caller's principal. The run receives no copy of the session, cookie or API token. It receives a **run credential**: an opaque, run bound, short lived token minted by the control plane, valid for the run's `maxRuntimeMs` plus a grace period, never longer than the parent token, bound to tenant, run id and executor instance, revocable at once (cancel, caller removed, role change), and only usable at the RPC endpoint for that run. Each data access is authorized live as the person (a role removed mid run denies the next step). A scheduled or API-key-less start cannot use this mode: `as: user` workflows are started by a present human or by an API credential of a person; the scheduler cannot start them (WF015); a schedule uses `as: service` or `as: creator`.
2. **`as: service` (service identity from X35).** The run acts as a service principal (`docs/SERVICE-IDENTITIES.md`, X35.1/X35.3): an identity with its own role set, credentials in the vault, lifetime ceilings by level (C14: 1 year, 90, 30, 7 days), rotation and revocation, never usable as a login or by the extension bridge. The effective scope of a run is the intersection of (a) the identity's scope, (b) the step kinds' declared needs, (c) `run.as.scopes` if present, and (d) what the **binder** was allowed to delegate when the workflow was bound (a viewer cannot bind an admin scoped identity). The run credential is minted from the identity by the control plane; the identity's own long lived credential never leaves the vault and never reaches a worker.
3. **Binding is privileged.** Creating or changing a workflow with `run.as.kind = service` needs the grant `serviceidentity:use:<id>` held by the author, admin step-up (C7), an audit row, and a **definition hash binding**: the binding records the sha256 of the definition's identity relevant parts (all steps, `run`, `triggers`). Any edit that changes them invalidates the binding until re-approved, so an editor cannot swap steps under an approved identity (confused deputy, S-062). At `hardened`, binding needs four eyes (C10, C14): a second administrator approves the exact definition hash. At `strict` and above the approver is never the author.
### 4.2a Creator delegation (`as: creator`, R54-01)

A **delegation** is an authority record owned by the control plane, never a session, cookie or token copy. It stores: tenant, workflow id, creator principal, the definition binding hash, the **rights ceiling**, `approvedAt`, `expiresAt`, `lastReviewedAt` and the approver (second administrator at `hardened`). Nothing in it can be presented as a credential.

- **Rights ceiling.** At approval the control plane records the creator's rights intersected with what the steps declare (step kinds' needs, `run.as.scopes`). Each run credential is minted per run from the **intersection of the creator's current rights and the ceiling**. A creator who later gains a role does not widen the schedule (the ceiling holds); one who loses a role narrows it at once (current rights), and a run that needs a right it no longer has is `denied`, not retried.
- **Lifetime and review ceiling, as for service identities (C14).** `expiresAt` is at most 1 year at `open`, 90 days at `standard`, 30 at `strict` and 7 at `hardened` (the C14 row of SECURITY-LEVELS: 1 year, 90, 30 and 7 days for the four levels; a doc test reads that row so the two cannot drift), and a last-reviewed date is required; an expired or unreviewed delegation pauses the schedule with a plain message. Extending it is a new approval (step-up, four eyes at `hardened`).
- **Binding hash.** The hash covers all steps, `run`, `triggers` and parameter defaults, and **pins every `workflow.call` child by the child's own binding hash** (not by id alone): editing a child under a parent's delegation invalidates the parent's delegation until re-approved.
- **Revocation.** A delegation is revoked or paused when the creator revokes all sessions, resets credentials, loses step-up capability, is demoted (loses a role the ceiling needs), is disabled or deleted. The admin access view lists delegations (creator, workflow, ceiling, expiry, last review) with a revoke button; revoke cancels running runs within the heartbeat interval.
- **Approval.** Creating one needs step-up at `standard` and `strict` and four eyes at `hardened`, plus an audit row.
- **Tests:** promotion after approval does not widen; demotion narrows; child workflow edited after approval refuses the parent; session revoke and credential reset pause the schedule; expiry by level; a delegation cannot be exchanged for a token at any endpoint.
- **Extension impact:** none in v1 (no extension step kinds).

4. **Delegation limits.** A service run cannot start a workflow as a different service identity unless the child's binding exists and the caller's identity holds `use` on it. A run can never mint or widen a credential. Agents running a workflow through MCP act as the person who owns the agent session; a service identity run started by an agent needs approval each time unless the trigger says otherwise and the level allows it (never at `strict` or above for writes).
5. **Revocation and ownership.** Disabling an identity, removing the owner or the binder's `use` grant pauses the workflow's schedules and cancels its running runs within the heartbeat interval. Jobs have an expiry and a last-reviewed date (X35 review notes).
6. **Decision cache.** Before the authorization decision cache (X36.3b) exists, every step does one uncached `Can` (cheap: one SQLite read). The design does not depend on the cache; with it, the decision vector epochs make a revocation visible within the staleness bound of the level (C11).

## 5. Triggers and entry points

| Entry | Who | Checks before the run exists |
|---|---|---|
| UI "Run" button, `POST .../runs` | person in the session | `execute` on the workflow (never implied by `write`), parameters valid, quota, identity binding or delegation valid |
| API | person or API token holder | same, plus token scope `run` (a distinct scope: a generic `write` token cannot start a run) and `Idempotency-Key`; for a service bound or delegated workflow the start is **session only** or needs fresh step-up (the R50-04 precedent), and such workflows take enum or typed parameters only |
| MCP tool `workflow.run` | an agent acting for a person | same, plus the approval rule (section 12) |
| Scheduler (X35) | the scheduler extension | job kind `workflow.run`, signed single use trigger `{tenant, jobId, workflowId, runKey}`; the trigger carries no credential; the workflow service re-checks binding, identity or delegation state (ceiling, expiry, review), and quota and applies the missed run policy |

Every entry produces the same `RunRequest` and passes through `Service.Start`. There is no second path that skips validation.

## 6. Execution: sync, async, progress, partial results

### 6.1 States

`queued` -> `starting` -> `running` -> one of `succeeded`, `failed`, `cancelled`, `timed_out`, `limit_exceeded`. Also `paused` (approval pending) before `queued` for runs that need an approval, and `lost` for a run whose executor stopped heartbeating (becomes `failed` with error class `executor_lost` after the retry policy for the whole run, default no re-execution). Step states: `pending`, `running`, `succeeded`, `failed`, `skipped`, `cancelled`, `timed_out`. Transitions are written by the control plane only; a worker reports events and cannot move a run into a state itself.

### 6.2 Sync and async

- **Sync** (`Prefer: wait=<seconds>` on `POST /v1/workflows/{id}/runs`, at most 60 s, only for workflows with `mode` `sync` or `either`): the server starts the run and waits up to the requested time; if the run is finished the response is `200` with the result, otherwise `202` with the run resource and a `Location`, exactly like an async start. The wait never holds a worker or a database transaction, only the HTTP request. A client disconnect does not cancel the run (the run belongs to the system, not to the request) unless the caller used `?cancelOnDisconnect=true`.
- **Async**: `202` plus a run id; the client polls the run, streams events (SSE) or reads partial results.

### 6.3 Progress and partial results

Progress is derived from step states: `{stepsTotal, stepsDone, current: [stepIds], percent}` (percent only when the plan is static; loops report `iteration i of n`). Partial results are the outputs of completed steps, bounded by `maxOutputKb`, read through the step output endpoint with paging (rows by cursor) and available while the run is still running; they are stored in the run record (section 9.4 for retention and redaction), not in the worker. A result that exceeds the cap is stored truncated with `truncated: true` and the run continues; a write step never loses rows to this cap because rows go to the target, not the record.

### 6.4 API proposal (not in `api/openapi.yaml`)

Added only when X41.4 starts; shaped here so the contract can be reviewed first. Every operation gets `x-nebula-scope`, `x-nebula-authz`, `Idempotency-Key` and `dryRun` on writes, tenant from the credential, and run `x-nebula-mcp` as in section 12.

```yaml
# PROPOSAL (X41.4). Paths under /v1, area "workflows".
/workflows:
  get:  { operationId: listWorkflows,  x-nebula-scope: read,  x-nebula-authz: { filter: workflow } }
  post: { operationId: createWorkflow, x-nebula-scope: write, x-nebula-authz: { check: "workflow:create" } } # body: definition; dryRun validates only
/workflows/{id}:
  get:    { operationId: getWorkflow,    x-nebula-scope: read }   # ?version=
  put:    { operationId: updateWorkflow, x-nebula-scope: write }  # If-Match: definition version; rebinding rules of section 4.3
  delete: { operationId: deleteWorkflow, x-nebula-scope: write }
/workflows/{id}/validate:
  post: { operationId: validateWorkflow, x-nebula-scope: read, x-nebula-mcp: true } # body: definition or version; returns [{code,path,message}]
/workflows/{id}/runs:
  get:  { operationId: listWorkflowRuns, x-nebula-scope: read }   # filters: state, trigger, identity, since
  post: { operationId: startWorkflowRun, x-nebula-scope: run, x-nebula-mcp: true } # body {params, version?}; header Prefer: wait=N; 200 done | 202 accepted
/workflow-runs/{runId}:
  get:  { operationId: getWorkflowRun, x-nebula-scope: read }     # state, progress, error {class, code, message}, timings, identity, trigger
/workflow-runs/{runId}/events:
  get:  { operationId: streamWorkflowRunEvents, x-nebula-scope: read } # SSE, Last-Event-ID resume; step_started, step_succeeded, progress, partial, log (redacted)
/workflow-runs/{runId}/steps/{stepId}/output:
  get:  { operationId: getWorkflowStepOutput, x-nebula-scope: read }   # paged frames (cursor), truncated flag; partial results while running
/workflow-runs/{runId}/cancel:
  post: { operationId: cancelWorkflowRun, x-nebula-scope: write, x-nebula-mcp: true }
/workflow-runs/{runId}/approve:
  post: { operationId: approveWorkflowRun, x-nebula-scope: admin }     # paused runs; step-up; never the starter at strict and above
```

Run resource sketch: `{id, workflow: {id, version, hash}, state, params (redacted copy), progress: {stepsTotal, stepsDone, current, percent}, identity: {kind, id}, trigger: {type, by}, startedAt, finishedAt, error: {class, code, message, stepId}, output (truncated flag), links}`. Error classes: `denied`, `invalid`, `timeout`, `unavailable`, `rate_limited`, `limit_exceeded`, `executor_lost`, `cancelled`, `internal`. The message is plain text without hosts, paths or ids (the UX rule).

### 6.5 As built in X41.2a (2026-12-28)

The control plane, validator, expression evaluator, `inproc` executor and the operations below exist in `core/server/workflow` and `api/openapi.yaml`. Where the build differs from the proposal above, the build wins:

- Operations built: list, create, get, update (`expectVersion` query for the If-Match check), delete, validate (`POST /v1/workflows/validate`, body is the definition, so a draft can be checked before it is stored), list runs, start, get run, step output (paged), cancel, and the creator delegation operations (create, list, revoke; session only). Not built: SSE events, `approve`, delegation review.
- Start always answers `202` with the run resource; `?wait=N` (at most 60 seconds) holds the response until the run is finished, and the state in the body tells whether it is. There is no `Prefer` header and no `Location` yet. A token starts with the `run` scope; a signed-in session starts with the `execute` right alone (the server lets a session pass the `run` scope check, the object right still decides).
- Run states: `queued`, `starting`, `running`, `succeeded`, `failed`, `cancelled`, `timed_out`, `limit_exceeded`. Step status inside expressions is `ok`, `failed` or `skipped`. A worker reports a step that will be retried as `step.finished` with status `retrying` so the control plane stops that attempt's timer during the backoff.
- A string parameter used in query text must have an `enum` in the definition (numbers and booleans are fine); the validator reports WF020 otherwise, so a starter can only choose among words the author listed (R64-04). Values are also checked as plain words below.
- Query values are plain words (`A-Z a-z 0-9 _ . : @ / + -`, at most 256 characters, no `--`, `/*`, `*/`, `//`); the control plane renders the query text from the definition's template, so a parameter never changes the shape of a query. Query text may not reference step outputs (WF020).
- A run still queued at a restart fails as `unavailable` (`restarted_before_start`); a run that was executing fails as `executor_lost`.
- Variables of a `loop` body are not visible after the loop (tighter than the schema alone; WF008).
- Delegation lifetime follows SECURITY-LEVELS C14; at `hardened` creation answers 501 until four eyes exist; at `standard` and `strict` it needs `Options.StepUp`, which the server does not wire yet, so creator delegations are refused there (fail closed) and work at `open`.
- A creator delegation is keyed by (workflow, name), so another workflow can use the same name without touching it (R64-02). Its approved hash is compared with the hash of the exact stored version that runs, at the start, at dry run and at each step; an older version is refused with `delegation_invalid` (R64-01). Delete is `DELETE /v1/workflows/{id}/delegations/{delegationId}`. Creating one requires the `version` the approver was shown (400 `version_required` without it) and answers 409 `version_conflict` when a newer version is stored (R70-01); approving also requires the preview's `bindingHash` and answers 409 `child_changed` naming a called workflow edited since, and every called workflow must be readable by the approver (R71); with `dryRun` it returns the ceiling, the pinned children and the end date that would be recorded, status `preview` (R70-02).
- The run's person is read again before every step (`Options.Principals`, wired to `auth.Service.CurrentPrincipal`): a person who is disabled, removed or loses a right is denied at the next step. A password reset alone does not stop a run yet.
- Service identities: `ServiceIdentities.Principal(ctx, IdentityRequest)` (X35.3c) mints the run principal at the start and before each step; without the module a start for a service bound workflow answers unavailable.
- Chaos: cases C1 to C7 and C10 to C12 run against both `inproc` and `process` (`go test -race -tags workflowfault ./core/server/workflow`); C8 is `TestRestartFailsRunsInProgress` (database side) plus `TestProcessWorkerDiesWithTheServer` (a stand in server is killed, its worker must go); C9 (helper processes, descriptor exhaustion, real memory exhaustion) is `TestChaosC9*` for `process` only. The real memory case needs a run without `-race` (the race detector reserves too much address space for an address space limit), so it skips under `-race`: run `go test -tags workflowfault -run C9 ./core/server/workflow` once as well.

### 6.6 As built in X41.2b (2026-12-28): the process executor

- **Default and choice.** Config key `workflow.executor` (`process` default, or `inproc`; read at startup, env `NEBULA_WORKFLOW_EXECUTOR`). `inproc` logs a warning at startup. `workflow.process_allow_weak_isolation` (default off) lets workers start when the isolation of the level is missing. `workflow.Open` without an executor still defaults to `inproc` (library and test default); the server wiring always sets one.
- **Worker.** The server starts itself: `/proc/self/exe workflow-worker` (`workflow.WorkerMain`); the binary is a constant in the code, never configuration, and the argument list is fixed by the wiring. The wire is two pipes (child descriptors 3 and 4), one JSON line per frame (`env`, `call`, `reply`, `cancel`); stdin, stdout and stderr are `/dev/null`, so nothing a worker prints is read or logged. Calls from parallel branches are multiplexed by id; the server answers at most 64 at once and applies back pressure beyond that. A frame longer than the run's bound (the largest message the control plane accepts plus 16 KiB, at most 20 MiB) is refused before it is decoded; a malformed frame or a closed pipe ends the worker.
- **What the child holds.** The envelope (definition, parameters, limits, run credential) and nothing else: an empty environment but `TMPDIR`, `HOME`, `GOMAXPROCS`, `GOMEMLIMIT`, `GOGC`; no inherited descriptor (exec passes only the two pipes); a private temp directory as its working directory, removed afterwards. It never holds a principal, scope, session, token, vault secret or datasource credential, so it cannot hold an admin or agent scope; every query, write and action is a call that the control plane authorizes as the run's identity. Everything it reports (step outputs, error messages, the run result, parameters) passes the `workflow.run` redaction sink in the control plane before it is stored, exactly as for `inproc` (test `TestProcessOutputsAreRedactedAndBounded`, canary test `TestProcessWorkerHoldsNothingButItsCredential` reads `/proc/<pid>/environ` and `/proc/<pid>/fd`).
- **Isolation set, as built.** Always: separate process, new session (the group is killed as one), parent death signal (SIGKILL) plus end of file on the pipe, rlimits applied by the control plane through `prlimit` right after the start and before the worker is sent its envelope (core 0, 64 descriptors, file size 1 MiB, CPU seconds = run deadline + 15 as a backstop to the control plane's timers, address space = memory limit + 2 GiB except in a `-race` binary), clean environment, private temp directory. **Filesystem (`noFilesystem`, R66-01, R67-01):** the worker sets no-new-privs and installs a Landlock ruleset before it reads anything. The ruleset handles every right the kernel's ABI knows (the 13 base rights, refer at ABI 2, truncate at ABI 3, device ioctl at ABI 5, and at ABI 6 the signal and abstract unix socket scopes; the unix-resolve right is added where the kernel accepts it). It grants read and execute of the worker's own binary and of the system library directories, and everything inside the private temp directory, and nothing else: not the data directory or its databases, the vault key, the configuration, `/proc` or `/sys`, for reading, writing, truncating (by path or `O_TRUNC`), creating, linking, renaming or removing. **A Landlock ABI below 3 is no confinement** (a ruleset without the truncate right leaves every file the server owns open to `truncate(2)`), so `noFilesystem` is then false and `standard` and above fail closed. **File metadata (`noFileMetadata`, R67-01):** `chmod`, `chown`, `utimes` and extended attributes are not Landlock rights in any ABI, and the worker is the same kernel user as the server inside its user namespace, so a seccomp deny list (EPERM) refuses the whole chmod, chown, utime and xattr families, `ptrace`, `process_vm_*`, `io_uring`, `perf_event_open`, `bpf`, `userfaultfd`, `kcmp`, the kernel keyring calls (`add_key`, `request_key`, `keyctl`) and every unix socket (`socket(AF_UNIX)` and `socketpair`, which also closes pathname and abstract socket connects, R67-02). The deny list is installed with the Landlock rules; it is not the allow list seccomp sandbox of the `hardened` level, so `seccomp` stays false. Landlock and seccomp apply to a thread, and a Go program has many, so the worker installs both on one locked thread and executes itself (`--confine --seal`, then `--confined --sealed`); the new image has one thread that carries them, every thread it creates inherits them, and it checks before it continues that `/etc` is out of reach and that `chmod` answers EPERM.  When the host allows unprivileged user namespaces (probed at startup by starting a throwaway worker, answer cached for a minute, failures included): new user, network, pid, ipc and uts namespaces (no network but the pipes; the worker is init of its own pid space, so killing it kills everything it started; a **process cap of 256** per worker through `RLIMIT_NPROC`, which is counted per namespace and uid there and so never touches the server's own count). The pid namespace does not hide anything: `/proc` is still the host's, and it is the Landlock rules that make it unreadable to the worker. `rpcOnlyDataAccess` is reported true only when the user, network and pid namespaces, the Landlock ruleset (ABI 3 or newer) and the seccomp filter are all in force (no file, no file metadata, no network, no unix socket, no foreign process); with any missing it is false. Rule (R67-02): no part of the server may leave a pathname unix socket in its home that grants authority; the worker cannot connect to one, but that is defense in depth, and `TestServerCodeOpensNoPathnameUnixSocket` fails when server code starts listening on one so the addition has to be argued for. On amd64 the filter also refuses every syscall number with the x32 bit set (R68-01), so the x32 numbering of a denied call cannot slip past the list. What stays readable (R68-03): metadata of the server's files, not their contents: `stat` (names and sizes), `inotify_add_watch` on a directory (write activity) and `name_to_handle_at`; `/proc/<server pid>/exe` and `cwd` are refused. Closing that needs a mount namespace with `pivot_root` or a dedicated uid. Not built: a dedicated uid (needs root to switch) and an allow-list seccomp sandbox (the filter above is a deny list). `Isolation()` reports each element honestly. Tests: `TestChaosC9WorkerCannotReachTheServersFiles` (the worker tries to open, truncate, chmod, retime, label, rename, remove and chown the database and the vault key, to read `/proc/<server pid>/mem` and `environ` and to connect to a unix socket; every attempt must fail, its own temp dir stays usable, and size, mode, times and content of the files are compared afterwards) and `TestAttackListIsDeniedExceptTheOwnTempDir` (the reviewer's attack list as a table; only the three operations inside the temp dir may succeed).
- **Fail closed.** Required set by level (`requiredIsolation`): `open` the always-present set; `standard` and `strict` add the three namespaces (no network, pid, user), the private temp, `noFilesystem`, `noFileMetadata` and `rpcOnlyDataAccess` (so a kernel without Landlock ABI 3 (Linux 6.2), without seccomp or without user namespaces fails closed at `standard` and above); `hardened` adds the dedicated uid and seccomp, which this build does not have, so at `hardened` no worker starts. The check runs at every worker start. A run that cannot get its isolation fails with `unavailable` and never falls back to `inproc`; `workflow.process_allow_weak_isolation` is the operator's explicit, logged override. Deviation from 7.1a: the level still defaults to `standard` because `Options.Level` is not wired (X37.2).
- **Liveness.** The control plane owns the clock as before. Added: a worker may take `Limits.StartTimeout` (10 s) to send its first message; after `done` the process has 5 s to exit before it is killed; every admitted message counts as a sign of life.
- **Cancel, timeout, kill.** `Cancel(grace)` sends a cancel frame (the worker cancels its context and finishes the step boundary), after the grace the whole process group is killed; `Kill` is SIGKILL to the group and never blocks; it does nothing once the worker was waited for (the pid may belong to another process by then; the kill is made under a lock that the reaper takes first), and leftovers of a worker without a pid namespace are ended while the leader is still an unreaped zombie (`waitid` with `WNOWAIT`), so the group id cannot belong to anyone else. After a kill the session is fenced: nothing the worker still sends is accepted.
- **Restart.** The worker dies with the server (death signal and pipe end of file), `Open` marks the leftover runs `executor_lost` (decision 4). The thread that starts a worker stays locked until the worker is gone, because the death signal is tied to it.
- **R65-01 done.** `auth.Service.OnUserSessionsRevoked` runs after a password reset or a disable ended a person's sessions; the workflow wiring calls `Service.CancelUserRuns(tenant, user)`, which cancels that person's queued and running runs. Creator delegations are not revoked by it (they have their own revocation, 4.2a).
- **R65-02 done.** `TestNestedThousandLoopsStopAtTheStepRecordLimit` (both executors): three nested 1000 item loops of a non-query step stop at `max_step_records_per_run` with `limit_exceeded`, in seconds, with at most the limit of step records stored.
- **Startup.** The server probes the isolation at boot and logs at Error when the default executor cannot run on the host (naming `workflow.process_allow_weak_isolation` and `workflow.executor`), so the failure is seen at startup, not at the first run.
- **Open.** Seccomp and dedicated uid; the isolation view in the status API and UI (the data is in `Isolation()`, no endpoint reads it yet); cgroup limits (only rlimits); a per tenant level (`Options.Level`); worker pools (one process per run).

## 7. Executor interface and RPC contract

### 7.1 Why an interface

The engine must not run user-defined logic (even declarative step logic such as `transform` over large frames, or an extension's step) in the server main thread. The control plane (scheduling, state, authorization, audit) is small and trusted; the **executor** runs steps. Four classes implement one interface, so a heavy tenant can offload to a remote service or a container without changing a definition:

| Class | Isolation | Use | Cost |
|---|---|---|---|
| `inproc` isolated worker | a pool of goroutines running the step runner with per run memory accounting and a panic fence; `transform`s over large data run in a fenced buffer pool; extension steps run in the WASM host (`core/server/wasmhost`, memory pages and timeouts) | default, small runs, dev | cheapest, weakest: a Go memory exhaustion in the shared process is not containable per run, so this class limits itself to steps that cannot allocate unboundedly (frames capped before they are held) and is refused at `hardened` for anything but built in step kinds |
| `process` | a separate OS process (re-exec of the same binary in `worker` mode) per run or per pool slot, started with rlimits (address space, CPU, files, processes), a new session, closed inherited descriptors, no network except the RPC socket (Linux: user, network and mount namespaces, seccomp; see 7.1a for what is required and what happens when it is missing), a private temp dir that is removed afterwards | production default for any run with transforms, and for service identities | process start per run, tens of ms |
| `remote` | a service of the operator's choice reached over mutually authenticated TLS (named endpoint, pinned certificate or SPIFFE style id, set by the operator in configuration, never by a definition) | tenants that need capacity isolation or a different network zone | network round trip per event |
| `container` / `serverless` | one container or function invocation per run (an adapter extension: Kubernetes job, ECS task, Lambda style), receives the run envelope and a one time RPC endpoint | burst capacity, hard memory limits from the platform | cold start |

The server never executes definitions' logic itself; `inproc` is the same worker code behind a goroutine boundary, with the same RPC messages (so the code path is identical in all classes, tested once by the conformance kit).

### 7.1a Process isolation is required, not best effort (R54-04)

- **Dedicated identity.** Workers run under a dedicated unprivileged uid (or a user namespace with no mapping to the server's uid) that cannot read the data directory, the SQLite files, the vault master key file or the server's memory (no ptrace, `/proc/<pid>` hidden or not readable, `PR_SET_DUMPABLE` off on the server). The required isolation set is: dedicated uid or user namespace, rlimits, no network but the RPC socket, mount namespace without the data dir, seccomp with ptrace denied.
- **Fail closed.** At `standard` and above the control plane refuses to start process workers when the required set is not present; the check runs at **start of the executor** (and on every pool re-spawn), not at run time. A run that needs a process executor then fails with `unavailable` and a plain message; it never falls back to `inproc` or to a weaker process class. At `open` the weaker set may run, loudly.
- **Visible.** The effective isolation (each element: present or absent) is shown in the operator status API and in the workflow UI, with an alarm metric and an audit row when it is weaker than the level requires. A process worker without the isolation set has the trust of `inproc` and is documented as such.
- **Tests (X41.2b, X41.7):** a CI case "isolation unavailable" refuses to start at `standard`; in the supported path a canary worker cannot read the database file, the vault key file or `/proc/<server>/mem`, and cannot ptrace the server.

### 7.2 Go interface (sketch, package `core/server/workflow/executor`)

```go
type Executor interface {
    // Class returns the executor class name the operator maps (default, reports, ...).
    Class() string
    // Start launches (or leases) a worker for one run and returns a handle. It never blocks on the run.
    Start(ctx context.Context, env RunEnvelope) (Handle, error)
    // Capacity reports free slots and the per-run ceilings the executor enforces (memory, cpu, output).
    Capacity(ctx context.Context) (Capacity, error)
}
type Handle interface {
    Events() <-chan Event            // StepStarted, StepFinished, Progress, Partial, Log, Heartbeat, Done
    Cancel(ctx context.Context, grace time.Duration) error // idempotent
    Kill() error                     // hard stop; always available, never blocks longer than 1 s
    Wait(ctx context.Context) (Result, error)
}
```

`RunEnvelope` is the only thing a worker gets: run id and attempt, tenant (informational), definition (immutable copy and hash), bound parameters, effective limits, run credential, RPC endpoint and nonce, trace context (`traceparent` and the correlation id of ADR 0008), the redaction profile id and a deadline. It contains no vault secret, no datasource credential and no long lived token.

### 7.3 RPC contract (control plane <-> worker)

Transport: a unix socket (process), a loopback channel (inproc) or mTLS gRPC or HTTP/2 (remote, container). Messages are JSON documents or protobuf with the same fields; every message carries `runId`, `attempt`, `seq`, `traceparent`. Authentication: the run credential (bearer, bound to run, attempt and executor instance); the control plane rejects any message for a run not in `starting` or `running`, a stale attempt or a repeated `seq` (replay).

| Direction | Call | Purpose |
|---|---|---|
| worker to control | `Hello{nonce, version, caps}` | first message; control answers with the envelope or `Refuse` |
| worker to control | `Heartbeat{seq, stepsInFlight, rssBytes, cpuMs}` | every 2 s (configurable); three misses (6 s) mark the executor lost |
| worker to control | `Data.Query{stepId, iteration, queryRef, args}` -> frames stream | a query step does not hold datasource credentials: the control plane runs the query through the query engine as the run identity and streams frames back with a row and byte cap |
| worker to control | `Data.Write{stepId, iteration, target, idempotencyKey, frames}` | the control plane checks `(stepId, target)` against the immutable definition copy of the run (a write step names its target, and a target the step does not name is refused as `denied` however writable it is for the run identity), authorizes, applies the write, records the effect key |
| worker to control | `Action.Call{stepId, extension, action, args}` | extension actions through the normal authorization path |
| worker to control | `Event{kind, stepId, iteration, status, error, output ref}` | `StepStarted`, `StepFinished`, `Progress`, `Partial` (chunked, bounded), `Log` (already passed the redactor in the worker AND again in the control plane) |
| worker to control | `Done{status, outputsRef}` | end of run |
| control to worker | `Cancel{reason, graceMs}` | cooperative stop; after grace the executor kills the worker |
| control to worker | `Ack{seq}` and `Credit{n}` | flow control for result streaming |

Result streaming is credit based: a worker may send at most `n` chunks beyond the last `Ack`; a chunk is at most 256 KiB; the whole of a step's output is capped by `maxOutputKb` and `maxRows`. A worker that ignores credit is killed (S-065, "huge output" chaos case).

Heartbeat and liveness: the control plane owns the clock. An executor that misses three heartbeats is `lost`: the control plane first calls `Cancel`, then `Kill` through the executor handle, then marks the attempt `executor_lost`, then applies retry policy (a step in flight is retried only if its class allows it; a write step in flight is checked against its effect record first, section 7.6). A hung worker that still heartbeats is stopped by the step timeout and run cap, which the control plane tracks independently of the worker's own timers.

Cancellation: `Cancel` is idempotent, always answered with an ack; a step that has a side effect in flight finishes or is rolled back by idempotency (never half applied rows: writes are batched and each batch is atomic at the target when the target supports it, otherwise recorded per batch).

### 7.4 Delivery semantics

The engine is **at least once at the step attempt level and effectively once at the target** where the target supports an idempotency key: every `write` carries `idempotencyKey` (rendered from the expression), the control plane records `(tenant, workflow, step, target, key)` with the outcome before and after the write and returns the earlier outcome for a repeat; an `upsert` with `key` is naturally idempotent; `append` without target support (an index that cannot deduplicate) is at least once and the doc says so per target. **Exactly once is not promised** for non idempotent extension actions: `action.call` declares `idempotent: true|false` in its published schema; the validator warns on a retry of a non idempotent action and the engine refuses automatic retry of it. Queries are retried freely (read only).

### 7.5 Placement and failover

The control plane picks the executor class from `run.executorClass` (default `default`) after policy: tenant policy, identity policy and security level may force a class (for example `process` or remote at `strict`). If the chosen executor has no capacity the run waits in `queued` up to a queue timeout, then fails with `unavailable`; it never falls back to a weaker class silently, and a process executor whose isolation is weaker than the level requires does not start at all (7.1a). A control plane restart marks every running run `lost` after the heartbeat deadline and applies run level policy (`resume` for runs whose steps are all idempotent and which opted in with `run.resumeOnRestart` in a later format revision; v1 fails them with `executor_lost`, which keeps the first version simple and safe).

### 7.6 Idempotency summary

Run start: `Idempotency-Key` header, same body returns the same run. Step attempt: `(runId, stepId, iteration, attempt)`. Write effect: the rendered `idempotencyKey`, recorded in the effect table (tenant, workflow, step, target, key, hash of payload, outcome, expires after the retention window); the same key with a different payload hash is an error (`conflict`), so a key collision cannot silently drop different data. A key built from untrusted data can only conflict within its own workflow, step and target.

## 8. Sandbox, resource limits and crash containment

Principles: the main server process never executes step logic; anything that can allocate, loop or block runs behind an executor boundary; every limit is enforced by something that is not the thing being limited.

| Resource | Enforced by | Result when exceeded |
|---|---|---|
| wall clock per attempt | control plane timer, then `Cancel`, then `Kill` | `timeout`, retry per policy |
| wall clock per run | control plane timer | `timed_out`, run cancelled, workers killed |
| memory | `process`: address space and cgroup or rlimit where available, plus worker self accounting of frames; `container`: platform limit; `inproc`: frame buffer accounting (no allocation of frames over the cap) and WASM pages for extension steps | worker killed, step attempt `executor_lost` or `limit_exceeded` (accounting trip), never a crash of the server |
| CPU | rlimit/cgroup (process, container); step budgets in the expression engine | `limit_exceeded` or kill |
| output size, rows, queries, retries | counted by the control plane on the RPC (not by the worker) | `limit_exceeded`, run fails with a plain message |
| concurrency | per definition, tenant, identity, executor | `queued` then `unavailable` |
| network | `process`/`container`: none except RPC; remote: operator network policy | connection refused (worker) |
| data access | only through the RPC with the run credential | `denied` |

Crash containment: a worker panic, kill, OOM kill, segfault or hang appears as a closed socket or missed heartbeats; the handle returns `executor_lost`; the control plane records it, cleans up (temp dir, credential revoke), and leaves everything else running. The control plane's own code around the RPC is panic-fenced per run (a panic in handling run A is recovered, run A fails, run B continues) and the run table is the only state, so a restart loses nothing durable.

### 8.1 Chaos test plan (X41.7; each case runs at every executor class that exists, in CI for `inproc` and `process`)

All use a real control plane, a fake datasource (`httptest`, loopback), and a worker built with a fault injection hook gated by a test build tag (never compiled into release).

| # | Fault | Setup | Assertions |
|---|---|---|---|
| C1 | Kill the worker during a query step | `SIGKILL` the worker pid after `StepStarted` | run ends `failed` with class `executor_lost` within 3 heartbeats; server process alive; `/healthz` ok during; no goroutine or fd leak (compared before and after); temp dir gone; credential revoked; other concurrent run unaffected and succeeds |
| C2 | Kill during a write step | kill after `Data.Write` accepted, before `Done` | effect record exists; a retried run with the same key writes nothing twice (row count equals expected); payload mismatch with same key returns `conflict` |
| C3 | Out of memory | step allocates beyond `memoryMb` (fault hook) | worker is killed by the limit (process) or accounting trips (inproc); run `limit_exceeded` or `executor_lost`; server RSS does not grow by more than the cap plus margin; other runs fine |
| C4 | Infinite loop (CPU) | worker spins after `StepStarted`, still heartbeating | step timeout fires, `Cancel` then `Kill`; run ends `timeout`; CPU returns to idle within 2 s of the kill |
| C5 | Hang with no heartbeat | worker stops all I/O | executor marked lost in 6 s +/- 1 s; kill; run `executor_lost` |
| C6 | Huge output | worker streams frames without honoring credit, then one 1 GB chunk | stream cut at the cap, worker killed, run `limit_exceeded`, record size within the cap, server memory bounded |
| C7 | Worker sends garbage, wrong attempt, replayed `seq`, a foreign run id | fuzzed frames | each rejected and counted; run not corrupted; worker killed after N violations |
| C8 | Control plane restart mid run | restart the server process (test harness) | runs `lost` then `failed executor_lost`; no zombie workers (process group killed by the death pipe / pdeathsig); queued runs resume |
| C9 | Fork bomb, fd exhaustion, real memory exhaustion, reading the server's files (fault hooks) | worker forks 5000 helpers, opens descriptors until refused, allocates until refused, opens the database, the vault key and `/proc/<server>/mem` | `RLIMIT_NPROC` (256 per worker, with the user namespace), `RLIMIT_NOFILE` and `RLIMIT_AS` stop them; Landlock refuses the file opens; only the worker's group is affected and its helpers die with it |
| C10 | Cancel storm | cancel 1000 runs at once | all reach `cancelled`; no deadlock; bounded memory |
| C11 | Quota and queue | submit 10x capacity | extra runs `queued` then `unavailable` with plain message; admitted runs unaffected |
| C12 | Slow datasource | fake datasource delays | step timeout, retry with backoff, jitter within bounds, total retries cap holds |

Pass criterion for the whole suite: the HTTP server answers a probe (every 100 ms) with p99 under 250 ms throughout, no panic escapes, and the run table is consistent (every run terminal or queued).

## 9. Authorization, audit, quotas, cost

### 9.1 Per step authorization (X36 engine)

Authorization is checked by the control plane on every data access, as the run's identity, with the engine's `Can(principal, action, resource)` (`core/server/authz`):

| When | Action |
|---|---|
| start | `workflow:execute` on the definition (and `serviceidentity:use` for service binding at bind time, live check at start) |
| each `query` | `datasource:query` on the datasource, field and row filters of the query engine (ADR 0007 section 6) |
| each `write` | `write` on the target (index, dataset) |
| each refresh or render | the resource's write or refresh action |
| each `action.call` | the action's declared check |
| each `workflow.call` | `execute` on the child |

**The `execute` action (R54-03; built in the engine by X36.3b: resource type `core.workflow`, action `execute`, scope `run`).** `execute` is a separate action on the `workflow` resource. Granting it on a workflow that is service bound or delegated (`as: service` or `as: creator`) widens who can drive a privileged identity, so it needs step-up (four eyes at `hardened`), is never granted to `everyone`, and is never wider than the binder's or delegator's own rights (the run rights are still capped by 4.2 and 4.2a, whatever the grantee holds). Starting such a run uses the distinct `run` token scope or a session (section 5). **Workspace workflows (R58-08).** A workflow nobody owns (created for the whole workspace) holds `execute` for nobody: the tenant `admin` role does not carry it, a workspace object cannot be created with an `execute` grant, and `everyone` never gets it. It runs only from a trigger bound to a service identity or a creator delegation (X41.5), never from a person pressing Run. An administrator who wants to run one makes it theirs (transfer to an owner) or is given `execute` by the owner; this is deliberate (S-062: governing a workflow is not driving its identity).

A starter with only `execute` reads **their own runs and their own outputs** (9.4) but not steps, parameters of others' runs, or other people's outputs.

The definition is not a capability: a user who can edit a workflow but cannot query a datasource cannot make a run query it, because the run's identity is checked, not the author. For `as: user` the run's identity is the starter; for `as: service` the service identity's effective scope. Authorization failure is `denied`, not retried, and recorded. The worker's claims about what it is doing are never trusted for authorization; the control plane derives the resource from the RPC arguments it validated and checks `(stepId, target)` against the definition copy (7.3).

Before the decision cache (X36.3b) lands every `Can` is a fresh read; the workflow service starts on that (section 4.6).

### 9.2 Audit rows

Written by the control plane (hash chained audit store), never by the worker: `workflow.create|update|delete|bind`, `workflow.run.start` (actor, identity, trigger, definition hash, parameters hash), `workflow.run.finish` (state, error class, duration, rows read and written, steps), `workflow.step.denied`, `workflow.write` (target, key, row count, payload hash), `workflow.cancel`, `workflow.approve`. Rows carry the correlation id and the run id (ADR 0008), never row contents or parameter values (parameters are stored as hash plus a redacted copy for display).

### 9.3 Quotas and cost limits

Per tenant, per identity and per definition: runs per day, concurrent runs, rows read, rows written, queries, wall clock seconds, worker memory seconds and remote executor minutes. Defaults are conservative and shown in the UI; exceeded quotas fail the start with `limit_exceeded` and an actionable message. A per run `cost estimate` before start (rows from the query engine plan, queries, worker class) is shown on dry run and compared to the identity's budget; a scheduled workflow whose estimate exceeds the budget does not start and raises an alert (X34).

### 9.4 Run records, retention, redaction

Run rows, step records and bounded outputs are stored per tenant with a retention (default 30 days, runs of service identities 90). Everything written to the record, a log or a trace first passes the redaction engine of ADR 0008 with the workflow's profile. Outputs may contain tenant data and are served to principals with `read` on the workflow, or to the person who started that run (an `execute` holder reads their own runs and their own outputs only), and, where the query engine marked fields as restricted, with the same field filters applied again (the output of a step is not a way around a field mask).

## 10. Secrets

No secret in definitions (WF017, schema has no field for it), parameters (no secret type), run records, logs, events or outputs. Datasource credentials stay in the vault and are injected by the control plane or query engine at the connector call; a worker never sees them. Service identity credentials stay in the vault; a worker sees only the run credential. `action.call` args are scanned: values in fields the action declares as `secret` are refused at validation. Env and files of a `process` worker are minimal and contain only the socket path and nonce. If a step output looks like a credential (shape rules of the redaction engine), it is redacted before storage and an audit note is written.

## 11. Editor UI sketch

A core extension `extensions/workflows` (`nebula.workflows`, built in X41.3: form editor with outline and inspector instead of drag, JSON tab, plain validation messages, run view, history and the Who can run it tab; no dry run with cost, graph view or live events yet). Sketch for review:

```
 Workflows                                 [ New ]  [ Import JSON ]
 +-------------------+-------------------------------------------------+
 | list: name, owner |  refresh-latency-dashboard     v3   [Run] [...]  |
 | identity, last run|  Steps (outline, drag to reorder)   | Inspector  |
 |  ok / failed / ... |   1 query    prometheus-main promql | type, ds   |
 |                   |   2 transform project               | limits     |
 |                   |   3 write    dataset latency-p99    | retry      |
 |                   |   4 dashboard.refresh latency-overview| timeout   |
 |                   |  Parameters | Triggers | Run as | Limits tabs     |
 +-------------------+--------------------------------------+-----------+
 | Validate (WF codes inline, click jumps to the step)  |  Run history   |
 | Dry run: plan, cost estimate, who it runs as          |  step timeline |
 +--------------------------------------------------------------------+
```

Principles: a step list with an inspector (no free canvas in v1; a read only graph view for parallel and loops), a JSON tab that round trips with the form, validation as you type with plain messages (rule code in a tooltip), a **Run as** card that shows the effective identity and scope and the approval state, a dry run that validates and shows the plan and cost without running, run history with a per step timeline and partial results while running. High information density (X39): tables and timelines, not cards. Everything is keyboard reachable and passes the shell accessibility checks; no developer vocabulary in user text.

## 12. MCP tools and approval rules

Derived from the spec (`x-nebula-mcp`), so they follow the same scope and authorization path as REST.

| Tool | Effect | Approval |
|---|---|---|
| `workflows.list`, `workflows.get`, `workflows.validate`, `runs.get`, `runs.list`, `runs.output` | read | none (output goes through egress redaction before a model sees it, ADR 0003) |
| `workflows.create`, `workflows.update` (draft, never bound to a service identity) | write | approval in the agent panel, shows the definition diff |
| `workflows.run` | start a run | `approval` of the trigger: `writes` (default) asks when the workflow has any write, refresh or action step; `always` asks every time; `never` is refused for writes and service identities (WF025) |
| `runs.cancel` | stop | approval only for runs started by someone else |
| `workflows.bind_identity`, `serviceidentity.*` | privilege | **not exposed to agents**: UI only, step-up, four eyes by level |
| `workflows.approve_run` | privilege | not exposed to agents |

The taint rule (X32.13) applies: an agent session that read untrusted data (a log line, a document) cannot start a writing workflow without a fresh approval, and tool results are data, not instructions.

## 13. Interplay

- **Scheduler (X35)**: job kind `workflow.run`; the scheduler carries a signed trigger only; missed run policy comes from the trigger and the scheduler's own limits; run history joins job history by run key.
- **Query engine (X42)**: the only way a step reads data (ADR 0007); `Data.Query` over the RPC is a call of `QueryEngine.Query` with the run identity.
- **Observability (X43)**: each run has a trace; steps are spans; logs and events are redacted before write (ADR 0008).
- **Alerting (X34)**: a failed or quota-limited scheduled run raises an alert; a workflow may be an alert action (later).

## 14. Test plan

Unit: schema and rule codes (this commit); expression evaluator (termination, budget, injection through templates); state machine (property test: only legal transitions); retry and backoff arithmetic; idempotency table. Contract: the new operations in the spec with scope, authz and MCP flags (the permission matrix test covers them as soon as they are added). Authorization: per step denial, run as user after role removal, service identity scope intersection, definition hash binding invalidation, cross tenant run read denied, schedule trigger forgery refused. Chaos: section 8.1. Security: `docs/SECURITY-DESIGN-REVIEW.md` section 7e tests. Conformance kit for executors (`Start`, `Cancel`, `Kill`, heartbeat loss, credit, envelope contents): every executor class and the cloud adapter sample pass the same kit.

## 15. Decisions (answered 2026-12-28)

The user answered four of the eight; the other four were taken at the recommended answer and may be overruled.

1. **Scheduled workflows and `as`. DECIDED (user): creator or service identity, plus a grantable `execute` action.** A schedule may run as a service identity or as the person who created it, through a stored delegation. The workflow resource gets a new action `execute` (run) in the X36 model, separate from `read` and `write`. The owner or creator can grant `execute` to users, groups and roles, so people can run a workflow without editing it. A run started by a person with `execute` runs as that person (or as the bound service identity if the definition says so), never with more rights than the starter holds. Consequences recorded in the security review (S-062): a stored creator delegation is bound to the definition hash (any change to steps invalidates it until the creator re-approves), expires when the creator is disabled, loses a role, or is deleted, and is listed in the admin access view; the schedule runs with the creator's rights at run time capped by the ceiling recorded at approval (never wider than either, 4.2a); step-up is required to create a delegation at `standard` and `strict`, and four eyes at `hardened`; `execute` is never implied by `write`, never granted to `everyone` by default, and WF015 allows `as: creator` only with a delegation reference (schema form `{kind: "creator", delegation}`, section 4.2a). Review points R54-01 and R54-03 are folded into 4.2a, 5 and 9.
2. **Default executor. DECIDED (user): `process`** is the default at `standard` and above for anything with a `transform` or extension step; `inproc` only for query and refresh workflows and dev; remote and container executors follow (X41.6).
3. **Delivery guarantee. DEFAULT TAKEN:** at least once with idempotent writes, no exactly once promise; say what each target supports.
4. **Restart. DECIDED (user):** runs in progress when the server restarts fail as `executor_lost`; resume with an explicit `resumeOnRestart` is a later option.
5. **Binding approval. DEFAULT TAKEN:** step-up at `standard` and `strict`, four eyes at `hardened`.
6. **Expression language. DEFAULT TAKEN:** small own grammar (3.5) with CEL naming, so a later move to CEL stays a superset.
7. **Extension step kinds. DECIDED (user):** none in v1; 15 built-in kinds plus `action.call`.
8. **Retention of outputs. DEFAULT TAKEN:** bounded, redacted outputs in the run record (1 MiB per step, 30 days); counts only at `hardened`.
