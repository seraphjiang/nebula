# ADR 0006: the workflow engine, its executors and run identities

Status: proposed (backlog X41.1), 2026-12-28. Design only: nothing here is built except `schema/workflow.schema.json`, five examples and their test. Details: `docs/WORKFLOWS.md`. Related: ADR 0004 (authorization), ADR 0005 (security levels, policy engine), ADR 0007 (query engine), ADR 0008 (end to end trace and redaction). Threats: `docs/SECURITY-DESIGN-REVIEW.md` section 7e. The request (2026-12-28, summarized): an extension that lets a user define a query, run it, write the data to an index or dataset, then rebuild visualizations, metrics, dashboards or reports; human rerun, parameters, API and MCP, run as the login or as a service identity, a scheduler hook, timeouts, memory protection, retry, loops, decisions, sequence and parallel, sandboxed execution that never crashes the server, optional delegation to a remote service or container, sync and async with progress and partial results.

## 1. Context

Nebula has single shot operations (a query, a dashboard save) and, planned in X35, a scheduler with service identities. Users need to chain them, repeat them and run them unattended. A naive implementation (a goroutine per run in the server, steps calling internal Go functions with the server's privileges) would give a hostile or mistaken definition the server's authority and its memory, and one runaway step could take the process down. The extension-first rule applies: the workflow engine is an extension on core interfaces (job kind for X35, authorization types for X36, query interface for X42), and the core stays small.

## 2. Decisions

1. **A workflow is data.** A typed JSON document (format 1, schema plus a semantic validator with stable codes `WF001` to `WF026`, same pattern as the tour format). No scripting step in v1. Definitions hold no secrets, URLs, hosts or image names; resources are referenced by id (WORKFLOWS 3).
2. **Control plane and executors are separate.** The control plane (the workflow service) validates, authorizes, persists runs, schedules, meters and audits. An **executor** runs steps. The engine never runs user defined logic in the server main thread or request path. Four executor classes sit behind one Go interface and one RPC contract: in-process isolated worker, separate OS process, remote service, container or serverless job (WORKFLOWS 7). The default for production is `process`; at `standard` and above a process executor refuses to start when its isolation set is weaker than required (WORKFLOWS 7.1a).
3. **Workers are untrusted and credential-less.** A worker receives an immutable envelope and a run credential, not a vault secret or a long lived token. Every read, write and action goes back to the control plane over RPC, where it is authorized live with the X36 engine as the run's identity and counted against limits. Workers have no database, no vault and no network except the RPC (remote classes: the operator's named endpoint).
4. **Run identity.** `as: user` (the starter, with a run bound, short lived credential minted by the control plane, never the session), `as: service` (a service identity of X35.3, scope intersected with the step kinds' needs and the binder's own delegation rights) or `as: creator` (a stored delegation, an authority record and never a session, token or cookie copy; the run credential is minted per run and capped at the intersection of the creator's rights at approval and at run time; WORKFLOWS 4.2a). Schedules need a service identity or a creator delegation (WF015); the user decision of 2026-12-28 allows both. The `workflow` resource has a grantable `execute` action; granting it on a service bound or delegated workflow needs step-up (four eyes at `hardened`). Binding a service identity needs the `use` grant, step-up, an audit row and a hash of the identity relevant definition parts; a change of steps invalidates the binding until re-approved; four eyes at `hardened` (matches SECURITY-LEVELS C10 and C14).
5. **Hard limits outside the thing limited.** Wall clock per attempt and per run, memory, output bytes and rows, query count, retries, concurrency, loop iterations (at most 1000, required), nesting and step counts are enforced by the control plane and the executor boundary. A loop is bounded by construction (no unbounded `while`), expressions are non Turing complete.
6. **Delivery semantics: at least once per attempt, effectively once per write via idempotency keys.** Every `write` has an `idempotencyKey`; the control plane keeps an effect record and refuses a repeated key with a different payload. Non idempotent extension actions are never retried automatically. No exactly once promise.
7. **Sync and async.** One start operation; `Prefer: wait=N` (at most 60 s) returns `200` when finished in time, otherwise `202` with the run. Progress, events (SSE) and partial step outputs are readable while running. The proposal for the operations is in WORKFLOWS 6.4 and is not added to `api/openapi.yaml` until X41.4.
8. **Per step authorization is the control plane's job**, not the author's: a workflow does not carry the author's rights. Audit rows are written by the control plane. Quotas and cost estimates are per tenant, identity and definition.
9. **Chaos tests are part of the design**: kill, OOM, infinite loop, no heartbeat, huge output, garbage RPC, restart (WORKFLOWS 8.1). The engine is not accepted until they pass for `inproc` and `process`.
10. **Agents get a limited tool set**: validate, read, draft, run with approval; binding identities and approving runs are UI only (WORKFLOWS 12).

## 3. Alternatives considered

| Alternative | Why not |
|---|---|
| Embed a general language (JavaScript, Lua, WASM user code) for steps | Largest attack surface and the hardest to bound; the typed steps cover the stated use cases. Extension step kinds (later) run in the existing WASM host with its limits. |
| Run steps as goroutines in the server and rely on `recover` and contexts | Go cannot kill a goroutine or cap its heap; one runaway allocation takes the process. Rejected as the default; kept only as the `inproc` class for steps that cannot allocate unboundedly, and refused at `hardened` for anything else. |
| Copy a hosted state machine service (states in JSON, Lambda tasks) | We do take the idea (typed states, retry, catch, parallel, map) but not its cost model, nor a mandatory cloud. Our steps are Nebula resources, and identities and authorization are ours. |
| Temporal or a similar durable execution engine as a dependency | Strong fit for resume after restart but adds a heavy service and a new trust domain; revisit as an executor adapter (remote class) rather than the core. |
| Let a scheduled workflow borrow the creator's session (a copy of a cookie, session or token) | Unrevocable in practice and survives role changes. Refused. The accepted form is a delegation record (WORKFLOWS 4.2a): bound to the definition hash, capped by a rights ceiling, reviewed and expiring like a service identity, revoked with the creator's sessions, credentials and roles. |
| Exactly once | Not provable across arbitrary targets; promising it is a lie. Idempotency keys give the useful part. |

## 4. Consequences

- A new core service package `core/server/workflow` (control plane) and an extension `extensions/workflows` (editor UI); executors in `core/server/workflow/executor` with a conformance kit; a `worker` mode of the binary for the `process` class. All of these are later tasks (X41.2 to X41.7).
- A new trust boundary (control plane to worker). It is in the security review (S-064, S-065, S-073) and requires the chaos suite before X41.2 can merge.
- New authorization types `workflow` (read, write, execute, delete, share, admin) and `workflow-run` (read, cancel) registered with the engine; new config keys for ceilings; new audit event names. Config reference regenerates when the keys land.
- Query steps depend on ADR 0007: until the query engine exists, X41.2 uses the existing `datasource.Service.Run` path behind the same `Data.Query` RPC so the contract does not change (WORKFLOWS 13).
- The format is versioned (`format: 1`); within `/v1` only additions.

## 5. What can start before the authorization cache

Everything in X41.2 can start on the uncached engine (`authz.Engine.Can`, one read per call). The decision cache (X36.3b) is a performance upgrade only; the design does not depend on it. What must exist first: the engine (X36.3a, done), service identities (X35.3) for any service run (X41.2 can ship user runs first), and the security level machinery (X37.2 harness) for level aware ceilings (before it, ceilings are config keys with the `standard` values).

## 6. Open points

The eight questions with recommended answers are in `docs/WORKFLOWS.md` section 15.

## 7. As built (X41.2a, 2026-12-28)

The control plane and the `inproc` executor are built as decided; the differences and the open parts are listed in `docs/WORKFLOWS.md` section 6.5. The process executor (X41.2b), editor (X41.3), service identities and scheduler (X41.5) and remote executors (X41.6) are not part of it.

## 8. As built (X41.2b, 2026-12-28)

The `process` executor exists and is the server default (`workflow.executor`); `inproc` stays as the development choice. The chaos suite C1 to C12 runs against both. What is and is not in the isolation set (Landlock filesystem rules, namespaces and rlimits; no seccomp and no dedicated uid yet, so `hardened` starts no workers; a kernel without Landlock or user namespaces fails closed at `standard`) is in `docs/WORKFLOWS.md` section 6.6.
