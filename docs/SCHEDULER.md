# Scheduler: jobs, schedules, runs, triggers (design, X35.1)

Design only, nothing is built. ADR: `docs/adr/0009-scheduler-and-service-identities.md`. Identity side: `docs/SERVICE-IDENTITIES.md`. Reports: `docs/REPORTING.md`. Threats: `docs/SECURITY-DESIGN-REVIEW.md` section 7f (S-078 to S-092). Sizes S under 1 day, M 1 to 3, L 3 to 7.

## 1. Shape in one picture

```
 clock (implementation: built in, cloud adapter, mock)     core (always the same code)
 +----------------------------+  Sync(desired set)  +-------------------------------------------+
 | knows ids and schedules,   | <------------------ | job store (core.job), schedule expansion  |
 | nothing else               |  signed trigger     | Service.Trigger: verify -> dedupe -> kind |
 |                            | ------------------> | lookup -> identity/binding check -> quota |
 +----------------------------+                     | -> run record -> executor (kind handler)  |
                                                    | retry, concurrency, missed run, history   |
                                                    +-------------------------------------------+
 manual run, API, MCP, catch up: same Service.Trigger, other trigger source.
```

An implementation is a timekeeper. It cannot decide what a job does, as whom, how often it retries or whether it may overlap. That is what makes "an admin can turn it off or replace it" safe.

## 2. Terms

- **Job**: the stored definition of unattended work: kind, parameters, schedule, identity binding, policy. Resource type `core.job`, owned by a person (the owner is accountable, may be a group's lead), tenant scoped.
- **Schedule**: when. Three forms: `cron` (five fields, IANA time zone, no seconds), `interval` (every N seconds from an anchor; floor by level), `once` (a timestamp). A job may have several schedules (at most 5).
- **Run**: one execution attempt series for one occurrence. Identified by a run key plus a random `r_` id. The run key is `base32(sha256(tenant | jobId | class | scheduledFor-or-nonce))` where `class` is `sched` for a scheduled occurrence (and its retries and catch up), and `man` for a manual or API run (then the last parts are the **person id** and the caller's `Idempotency-Key`, or a server nonce: `sha256(tenant | jobId | man | personId | key)`, so two people sending the same header value get their own runs, R73-02). The two key spaces are disjoint by construction, so a manual run can never consume the key of an occurrence (R72-10, S-100). Attempts are numbered inside the run.
- **Trigger**: the signed message that asks the core to start the run for an occurrence.
- **Kind**: what runs (`workflow.run`, `report.run`, `alert.evaluate`, `export.run`, later others), contributed through `contributes.jobs` or built in.
- **Implementation (provider)**: contributed through `contributes.scheduler`. Exactly one is active per tenant.

## 3. Data model

```
Job {
  id            "j_" + 26 base32           tenant        from the credential, immutable
  name, description                          kind          registered kind id, immutable after create
  params        object validated by the kind's schema (section 6); never a secret (S-084)
  schedules     [{type, expr|every|at, tz, anchor}]  (<= 5)
  identity      { type: "service", id } | { type: "creator", delegationId } | none (kinds that need no data access)
  binding       { hash, ceiling{scopes,datasources}, approvedBy, approvedAt, expiresAt, lastReviewedAt }
  policy        { retry{max, backoff}, concurrency, missed, timeoutMs, notifyOnFailure[] }
  state         active | paused | pending_review | expired | disabled     + stateReason, stateUntil, statePausedBy   (disabled = ended, terminal: nothing leaves it, no approval, resume, pause, sweep or late background decision (`setJob` keeps it); not counted against the job limit, R97-01, R99-01)
  owner, createdBy, createdAt, version (optimistic, If-Match)
}
Run {
  id "r_...", jobId, jobVersion, tenant, runKey, scheduledFor, triggerSource (schedule|manual|api|catch_up|retry),
  startedBy (person or "scheduler:<impl id>"), identity (service id or delegation id) + creator + binder,
  state queued|running|succeeded|failed|denied|skipped|timed_out|cancelled|missed,
  attempt, startedAt, finishedAt, resultSummary (bounded, redacted), error{code, message}, correlationId, effectKeys[]
}
```

`state` of a job is derived by the core on each trigger and by a sweeper every minute; the sweeper moves jobs to `expired` (past `expiresAt`) and `pending_review` (binding hash mismatch, creator or binder gone or demoted, identity disabled, review overdue). A job is never silently kept active when its authority record is invalid; the first run after the cause is the failure that pauses it, not a failure that retries forever.

## 4. The implementation interface

Go (package `core/server/scheduler`, sketch) and its SDK mirror in `@nebula/sdk` (`packages/sdk/src/scheduler.ts`):

```go
type Provider interface {
    ID() string
    Capabilities() Capabilities            // schedule types it can express, min interval, supports once, tz support, max jobs
    // Sync makes the implementation's clock equal to the desired set. Idempotent, full state, never partial deltas
    // (a lost delta cannot leave a stale job behind). Returns per job whether it was accepted and why not.
    Sync(ctx context.Context, tenantID string, desired []Entry) ([]EntryResult, error)
    Health(ctx context.Context, tenantID string) Health
    Close(ctx context.Context) error
}
type Entry struct { JobID string; Version int64; Schedules []Schedule; NotBefore, NotAfter time.Time }   // no params, no identity
```

The provider receives **no parameters, no identity, no secrets**: only ids, versions and schedules. The built in provider calls `Service.Trigger` in process with a locally signed envelope (same code path, same verification, so the test suite for the HTTP path covers it). A cloud provider calls `POST /v1/scheduler/triggers` with the envelope; the cloud side holds only the trigger key for that tenant and provider.

`contributes.scheduler` manifest shape:

```json
{ "contributes": { "scheduler": [ { "id": "nebula.scheduler.builtin", "title": "Built in scheduler",
    "capabilities": { "types": ["cron","interval","once"], "minIntervalSec": 60, "tz": true, "maxJobs": 2000 },
    "egress": [] } ] } }
```

A provider extension that needs egress (cloud API) declares named hosts under the existing egress rules (S-024); the guarded dialer applies.

Sync happens on: job create, update, pause, resume, delete; provider switch; level change; startup (full reconcile); and every 5 minutes (drift repair). A provider that answers `unsupported` for an entry never gets that job run approximately, and it does **not** quietly pause the job: a provider caused pause is an **incident** (R72-12, S-102): health state `provider_degraded`, a separate audit row `scheduler.provider.refused` naming the job ids (capped), a banner on Home and in the Jobs page, and a metric; the job keeps its `active` state and shows `not scheduled: provider refused`. At most 5 jobs per `Sync` may be left unscheduled this way before the core stops trusting the answer and raises `provider_incident` for the whole tenant (the admin decides: switch provider or fix it). Reasons that are the tenant's own (schedule type outside `capabilities`) are caught at job create, not at `Sync`.

**Sync load (R72-12).** `Sync` is coalesced: at most one call per tenant per provider per `scheduler.sync_min_interval` (default 10 s, a burst of edits becomes one call with the latest full set), the periodic drift repair runs every 5 minutes plus a per tenant random jitter of up to 60 s so tenants do not start together, and a provider may answer `retryAfter`. The size of a `Sync` is bounded by `maxJobs`.

### 4.1 Choice and on/off per tenant

Config keys (declared once in code, per tenant override): `scheduler.enabled` (default true), `scheduler.provider` (extension id, default `nebula.scheduler.builtin`), `scheduler.min_interval_sec`, `scheduler.max_jobs`, `scheduler.catch_up_window`, `scheduler.max_concurrent_runs`. Changing `scheduler.provider` or turning the scheduler off or on needs the sensitive-config step-up (C7) and an audit row with before and after; it is also a loosening candidate for the X37.3a security key list when it moves away from a provider that the level requires.

Switch protocol: (1) core marks the tenant `switching` (no new triggers accepted from either provider), (2) `Sync` the full desired set to the new provider and wait for acceptance, (3) `Sync(empty)` the old provider (best effort, failure is logged and shown; the old provider's trigger key is revoked either way so a stale clock cannot run anything), (4) active. Because `runKey` is unique per occurrence, an occurrence seen by both providers runs once. Off: jobs stay stored with state `active` but runs are `skipped` with reason `scheduler_off`; manual run still works for a person with `execute`; no occurrence is queued for catch up unless the policy says so and the window allows it.

## 5. The trigger

```json
{ "v": 1, "kid": "tk_...", "job": "j_...", "at": "2026-12-28T09:00:00Z", "key": "<runKey>",
  "nonce": "<128 bit>", "iat": 1766912345, "exp": 1766912645, "sig": "<hmac-sha256 over the canonical JSON without sig>" }
```

- `kid` selects a **trigger key** (vault stored, per tenant and per provider, 256 bit, shown once to the operator for a cloud provider, rotatable with a 24 hour overlap; the built in provider gets its key from the core at start and never stores it outside the vault). The tenant is derived from the key. A body field naming a tenant does not exist.
- Verification order (every step fails closed, none echoes input): size cap 2 KiB; signature (constant time); `exp` in the future and `exp - iat` at most 300 s, skew allowance 60 s; the provider of the key is the tenant's active provider (or `switching`, no); the job exists, belongs to the tenant, is not `disabled`; `at` is a legal occurrence of one of the job's current schedules, no earlier than `now - missedWindow` and no later than `now + 60 s`; `key` equals the recomputed run key of class `sched`; unique insert of the run key (conflict means replay).
- **Replay** returns `200` with the existing run id and `replayed: true`, creates nothing, writes a low severity audit row, and counts toward a replay alarm (more than 20 per hour per key raises a health warning). An expired envelope is `401` without detail.
- **Off schedule trigger** (a valid signature for a time that is not an occurrence) is refused and audited at medium severity; this is the guard against a leaked key being used to run jobs at a chosen time.
- The endpoint takes no cookie and no bearer, is not in the OpenAPI scope table (it has `x-nebula-authz: { check: "signed-trigger" }`, a new rule class tested by the matrix), and returns identical shapes for unknown job and wrong tenant (no oracle).
- **Order of limits (R72-03, S-093; numbers R73-01).** The endpoint is anonymous and the `kid` is chosen by the sender, so a limit counted per `kid` before the signature is checked would let anyone starve the real provider, and a constant limit would throttle the real provider at ordinary load (`standard` allows 200 jobs at a 60 second floor, `open` 500 at 30 seconds). Order: (1) a global bound on in flight trigger requests and bytes (the only limit a valid request can meet before verification), and a **pre-authentication limit per source address that counts only failed verifications and unknown `kid`s**, never valid requests (default 30 failures per minute per address, then that address is refused for 10 minutes; a valid request from an address within its failure allowance is never refused because of its volume). The **source address** is resolved the way the rest of the server does it: the peer address, replaced by the forwarded client address only when the peer is in the configured trusted proxy list and never from a raw header otherwise (`auth.trusted_proxies`, one shared resolver `svcid.SourceResolver`); IPv4 counts per address and **IPv6 per /64**, so rotating addresses inside a /64 does not evade the limit. Operators list their provider's egress ranges in `scheduler.trigger_sources`: a request from a listed range is **exempt from the failure penalty** (a hostile tenant of a shared cloud range cannot put the shared address into the refused state) but not from the global bound or from signature checking; (2) parse and size cap; (3) verify the signature; (4) **only now** count the request against the key. The **per key limit is derived from the tenant's own bound**, not a constant: `limit = max(60, 2 x jobs x 60 / minIntervalSec)` per minute (200 jobs at 60 s gives 400; 500 jobs at 30 s gives 2000), so ordinary load never meets it and a valid signer can only hurt itself beyond it. A valid trigger refused by a limit gets `429` with `Retry-After`, **is not lost**: the provider retries until the envelope's `exp` (300 s), and an occurrence still unreceived when the core's own sweeper sees it due is handled by the missed run policy and shown as `scheduler_lag` (section 12). A request that fails step 3 is never counted against a key and never changes the key's state. Bad signature and replay events are **aggregated in audit**: one row per key (or per source address when the key is unknown) per minute with a count and the first and last time, never one row per request. Tests: SCH-S1 adds 10,000 bad signature requests carrying the real `kid` from several addresses do not slow or block valid triggers, and the audit chain grows by at most one row per key per minute under that load; SCH-S7 adds **"200 valid triggers a minute from one address are all accepted"** (also with an allowlisted range under a hostile neighbour's failures, and with the IPv6 /64 rotation case refused).
- The envelope is not a credential: it cannot be exchanged for a token, it authorizes only "start the run for this job at this time if everything else holds".

## 6. Job kinds (`contributes.jobs`)

```json
{ "contributes": { "jobs": [ {
  "id": "report.run", "title": "Scheduled report",
  "paramsSchema": { "$ref": "schema/report-params.json" },
  "needs": { "scopes": ["read","query"], "resources": ["core.report:execute","core.datasource:use"], "egress": ["notification"] },
  "idempotent": false, "effects": ["notify.send"], "defaultTimeoutMs": 300000, "maxTimeoutMs": 900000,
  "identity": "required", "paramPolicy": { "secretFields": [] } } ] } }
```

- The kind **declares what it needs**; the core computes the effective scope as the intersection in SERVICE-IDENTITIES section 5. A kind that declares nothing gets nothing.
- `paramsSchema` is strict JSON Schema: unknown fields refused, string parameters that reach a query are enums or the plain-word class of WORKFLOWS 6.5 (R64-04), size at most 16 KiB. A field marked secret is refused (S-084). **No `secretRef` in v1** (R72-15, S-104): no v1 kind needs a job level secret (channel credentials are injected by host from the notification channel, datasource credentials by the connector). A later kind that needs one must ship a per kind allowlist of vault names, each approved with the binding and included in the job hash.
- **`contentCap` (R72-05, S-095)**: every kind declares who the data of a run is capped by. The default, and the only value v1 kinds use, is `author`: the effective principal is also intersected with the **live rights of the job's author** (the person accountable at approval; for `workflow.run` the approver). `identityOnly` exists only for kinds that touch no tenant data (heartbeat) and a kind that declares it needs a documented review; an extension contributed kind must declare `contentCap` or it is refused at install.
- `idempotent: false` kinds must write effect records keyed `(tenant, jobId, runKey, effectName)` before the external effect, as workflow effects do (WORKFLOWS 7.6), so a retry or a replay after a crash cannot send twice. At least once is the delivery promise (WORKFLOWS decision 3); the kind states what its target supports.
- Where handlers run: v1 kinds are core or built in extension Go code (`workflow.run` delegates to the workflow executor and its process isolation, 6.6); an extension contributed kind whose handler is extension code waits for extension bound tokens (X32.2) and uses the run principal through the bridge with a capability token; until then an extension may contribute a kind only as a workflow template (`handler: { workflow: "<id>" }`), which already has isolation. This is a recommended default, see Decisions.
- The kind registry is per tenant (installed and approved extensions only); an uninstalled kind pauses its jobs with reason `kind_missing`.

## 7. Run lifecycle, retry, concurrency, missed runs

States: `queued -> running -> succeeded | failed | timed_out | cancelled`; side exits `denied` (authority check failed, never retried), `skipped` (concurrency, scheduler off, quota), `missed` (occurrence older than the window, policy `skip`).

**Retry** (core, per job policy, ceilings by level): `retry.max` 0 to 5 (default 2), exponential backoff base 30 s, factor 2, full jitter, cap 15 min. Retried: `unavailable`, `timeout`, `executor_lost`, transient datasource errors. Never retried: `denied`, validation, `limit_exceeded`, a kind's non retryable codes. Attempts keep the same run key and effect keys. The retry timer is persisted (`nextAttemptAt`), so a restart resumes it.

**Concurrency** (per job): `forbid` (default: an occurrence that finds a running run is `skipped` with reason `overlap`), `queue` (at most 1 waiting, later ones skipped), `replace` (cancel the old, start the new; refused for non idempotent kinds). Per tenant: `scheduler.max_concurrent_runs` (default 10, level ceilings), per kind caps, per identity caps. The queue is fair per tenant (round robin by tenant, then by job) so one tenant's flood does not starve another (S-083).

**Missed runs** (per job `missed`, default `run_latest`): when the process was down, the provider was away, the job was paused, or the scheduler was off, the core computes the occurrences between `lastScheduledFor` and now at startup, resume, provider switch and each sweeper pass. `skip` marks them `missed`; `run_latest` runs only the newest one and marks the rest `missed`; `catch_up` runs up to `catchUpMax` (default 3, level ceiling) of the newest within `scheduler.catch_up_window` (default 1 hour), oldest first, spaced by the job's minimum gap, and marks the rest `missed`. A catch up run has `triggerSource: catch_up` and the same authority checks as any other. Never unbounded, never from a provider's claim alone (the core derives occurrences from the stored schedule).

**Idempotency** summary: trigger replay (run key unique), retry (same run key and effect keys), provider switch (run key unique), manual run (class `man`, `Idempotency-Key` header, or a server nonce plus a bucket of 10 seconds per person and job so a double click is one run; it never touches a `sched` key), crash after effect (effect record).

**Bounds on schedule arithmetic (R72-13, S-103).** `next(schedule, after)` searches at most 5 years ahead; a schedule with no occurrence in that horizon (`0 0 31 2 *`) is refused at create. Missed occurrences are never enumerated: the core computes the newest `K = catchUpMax` occurrences by arithmetic from `now` backwards and counts the rest (`missedCount`), so a year off with a 30 second interval costs O(K), not a million items. The same horizon applies to interval and once schedules; cron field expansion is table driven and time limited (a fuzz target `FuzzCronNext`). Time: occurrences are computed in UTC from the zone; DST gaps skip the nonexistent local time, folds run once (the first); clock steps backward never re-run an occurrence (the run key already exists); clock steps forward act as missed runs (bounded above).

**Timeouts**: every kind has a default and a maximum wall clock (kind maximum, level ceiling); the control plane owns the timer, as in WORKFLOWS 8.

**History**: runs are kept 30 days and at most 1000 per job (config, level ceilings: 7 days at `hardened`, counts only); the list API pages by cursor; results are bounded (64 KiB) and pass the `scheduler.run` redaction sink (X43, a new profile) before storage; the run row links the correlation id.

## 8. API, MCP, CLI (proposal, not in `api/openapi.yaml`)

| Operation | Method and path | Authz | Notes |
|---|---|---|---|
| list, get jobs | `GET /v1/jobs`, `/v1/jobs/{id}` | `read` on `core.job` | filtered by the engine |
| create, update, delete | `POST /v1/jobs`, `PUT`, `DELETE` | `write`/`create` on `core.job`; binding rules of SERVICE-IDENTITIES 6 | `If-Match` version; update that changes the hash needs approval |
| approve binding | `POST /v1/jobs/{id}/approve` | `use` on the identity plus step-up (four eyes at `hardened`) | session only; an ended (`disabled`) job answers 409 `job_ended` before any other check, also for the dry run (R99-01) |
| end (in process only, no HTTP route; used by alert groups, R97-01) | `Service.EndJob(id, reason)` | `write` on the job | terminal: state `disabled`, waiting and running runs stopped, never resumed, not counted against the job limit; audited `job.end`; removes authority only, so no step-up |
| pause, resume | `POST /v1/jobs/{id}/pause` `{until, reason}` | `write` on the job | pause needs `until` (at most 30 days) and a reason; audited; resume by anyone with `write` or automatically |
| run now | `POST /v1/jobs/{id}/runs` | `execute` on the job | `Idempotency-Key`; runs as the bound identity, never as the person (unless the kind says so); **always the stored version with the stored parameters, no parameter overrides, no schedule change** (R72-10); class `man` key; rate limit per job (default 6/hour) and per person (20/hour), lower at `strict` and `hardened`; counts toward the identity's run budget, of which **half is reserved for scheduled runs** (manual runs can never take the identity's hourly budget below that share, R73-02); delivery kinds (reports) send only to the stored recipients |
| list runs, get run | `GET /v1/jobs/{id}/runs`, `/v1/runs/{id}` | `read` | |
| cancel run | `POST /v1/runs/{id}/cancel` | `execute` | |
| trigger | `POST /v1/scheduler/triggers` | signed envelope only | section 5 |
| provider settings, keys | `GET/PUT /v1/scheduler/settings`, `POST /v1/scheduler/trigger-keys/{provider}/rotate` | admin, step-up | the key is returned once, `x-nebula-secret-response` |
| catalog | `GET /v1/scheduler/kinds` | `read` | |

MCP read tools: `list_jobs`, `get_job`, `list_runs`. Write tools (`pause_job`, `resume_job`, `run_job`, `create_job`) are marked write, need the approval prompt every time, fall under the R43-03 taint rule (a run whose context was tainted by untrusted content needs approval with provenance for each call), and the agent cannot approve a binding or touch trigger keys at all (session only operations). A pause by an agent has the same time limit and reason as by a person and is shown on Home.

CLI: `nebula job list|get|pause|resume|run|history`, `nebula scheduler status`.

## 9. Authorization of every run

At every trigger (before a run row leaves `queued`) and again before each step the kind takes, the core checks, in this order, and each failure is a named `denied` reason: (1) scheduler enabled and the trigger's provider is active; (2) job state and `expiresAt`, review date; (3) binding hash equals the hash of the stored version that runs (R64-01: the exact version, not the latest); (4) identity state, credential version, expiry (live read); (5) for creator delegations and report authors: the person's current rights (`Principals.Resolve`); the binder's `use` grant still held (live `Can`); (6) effective scope computed (SERVICE-IDENTITIES 5); (7) quotas; (8) kind specific per step checks through the engine as the run principal. Items (4) and (5) are **live** and include: the binder is re-resolved and the job ceiling must be a subset of the binder's **current** rights, otherwise `denied` and `pending_review` (R72-11, S-101: a demoted binder pauses the job at the next trigger, the same rule as SERVICE-IDENTITIES 6); the author's current rights cap the content for every kind (`contentCap`); for `workflow.run` the approver must still hold `execute` on the workflow (section 12). A `denied` run pauses the job as `pending_review` with the reason after two consecutive denials (one is shown as a failed run; this avoids a single race pausing a good job, while a revoked identity pauses at once because the identity check is a state, not a race).

## 10. Audit

Rows (insert only, hash chained store): `job.create|update|delete|pause|resume|approve|expire|review`, `job.binding.denied`, `run.denied` (reason), `run.failed` (final failure), `run.effect` (each external effect: delivery, write, with the effect key), `run.skipped` aggregated per job per hour with a count. **Successful runs of high frequency kinds are not audited one by one** (R72-14, S-103): `run.start` and `run.finish` rows are written only for kinds with `audit: perRun` (reports, workflows with effects; low frequency by the interval floor), and for `alert.evaluate` and other `audit: summary` kinds the run table is the record and the audit store gets one hourly summary row per job (counts of runs, failures, denials) and every state change. At `strict` and `hardened` an audit failure (C9) fails the operation: for a high frequency kind that means the run is `failed` with `audit_unavailable` and is retried by the normal retry policy, never executed without its audit row; the summary design keeps the audit write rate below `jobs / 3600 + changes`, so a slow audit store cannot stop evaluation by volume. Also written: `trigger.replay`, `trigger.off_schedule`, `trigger.bad_signature` (rate limited), `scheduler.provider.switch`, `scheduler.trigger_key.rotate|revoke`, `scheduler.toggle`. Never in a row: parameters verbatim (a hash and the field names), result data, keys.

## 11. Limits and level controls

| Control | open | standard | strict | hardened |
|---|---|---|---|---|
| Min interval (`scheduler.min_interval_sec`; alert kinds may go to 30) | 30 s | 60 s | 300 s | 900 s |
| Jobs per tenant | 500 | 200 | 100 | 50 |
| Catch up window and `catchUpMax` | 24 h, 10 | 1 h, 3 | 15 min, 1 | none (`skip` or `run_latest`) |
| Concurrent runs per tenant | 20 | 10 | 5 | 3 |
| Retry max / history | 5 / 30 d | 5 / 30 d | 3 / 14 d | 2 / 7 d, counts only |
| Job approval and binding lifetime | C14 | C14 | C14 | C14 |
| Pause time limit | 30 d | 30 d | 7 d | 24 h |

These are written into SECURITY-LEVELS as controls **C19 to C22** (C18 is the policy decision log; the table above gives the numbers and the rows state the direction) (they follow the direction rule of SECURITY-LEVELS section 3). Wall clock: kind maximum 15 minutes, `workflow.run` follows WORKFLOWS 9.3. Per identity run budget per hour (SERVICE-IDENTITIES 8). Before X37.4 lands, the `standard` column applies as config defaults.

## 12. Ties

- **Alerting (X34)**: rules evaluate as job kind `alert.evaluate` **with the rule author's live rights as well as the identity's** (R72-05, S-095): an alert authored by a viewer on a datasource only an admin can query evaluates to `denied` and the rule goes `pending_review`. Notification text is a **closed template** (rule name, state, time, link, and numeric value only when the author may read the data the rule queries); labels, annotations and series values from the data are included only when the author holds read on that data and the channel's policy allows it, otherwise the message carries the link only; one job per rule group, not per rule (a group of 50 rules is one occurrence and one query batch through the query engine); the interval floor for this kind is 30 s at `open` and `standard`, 60 s above. Alert state lives in X34, the job only evaluates. Notifications go through X34 channels (egress sinks), never through the scheduler. The scheduler exposes `scheduler.runs_failed`, `scheduler.runs_denied`, `scheduler.occurrences_missed`, `scheduler.lag_seconds` as metrics and a **dead man's switch that does not run on the scheduler** (R72-07, S-097): the core's own sweeper (a core timer, once a minute, independent of any provider) compares the last received trigger and the occurrences that were due (computed by arithmetic, section 7) and sets health `scheduler_lag` (warning after 2 missed intervals or 5 minutes, failed after 15 minutes); the transition raises a notification **directly through the notification path** (X34 channel of the tenant's `scheduler.alert_channel`, or the admin banner and `/healthz` field when none is configured), not through an alert rule, and the state is exported as a metric and as the `scheduler` field of `/healthz` (lag only, no detail, for an external probe). A heartbeat job may exist for end to end checks but is never the only watcher. Test CH-S6 variant: provider dead, a health alert still fires. Pausing a job and silencing an alert use the same RBAC, time limit and audit rule (R47-08); Home shows paused jobs with remaining time.
- **Reporting (X35.6)**: job kind `report.run`, see `docs/REPORTING.md`.
- **Workflows (X41.5)**: job kind `workflow.run`. The job params are `{workflowId, parameters}`; identity comes from the workflow definition's `run.as` (service binding or creator delegation), the job itself carries no identity of its own for this kind (one authority record, not two); the trigger still passes section 9, then `Service.Start` with `RunRequest{trigger: scheduler, runKey}`; the run key doubles as the workflow run's idempotency key. A definition edit invalidates the delegation or binding (hash) and the job moves to `pending_review`. `as: user` workflows cannot be scheduled (WF015).
  **Who may schedule what (R72-04, S-094).** Scheduling a workflow is unattended use of the workflow's authority, so: (a) at **create**, at **every approval** and **live at every trigger** the job's author and approver (the person the scheduled run is accountable to) must hold `execute` on the target workflow (the same action a person needs to start it; `write` on the job never implies it), and for a workflow bound to a service identity or a delegation the approver also needs the step-up or four eyes of WORKFLOWS 15.5; losing `execute` makes the next trigger `denied` and the job `pending_review`; (b) `parameters` are validated against the workflow's parameter schema and enums at create and at approval, with the same plain word rule as a manual start, and a parameter set that the approver could not have chosen by hand (a value outside an enum) is refused; (c) the **job hash includes the workflow definition hash** (the exact stored version, with pinned `workflow.call` children by their own binding hashes), so a workflow edit after approval pauses the job (it never runs a newer definition under an older approval); (d) a job can name only a workflow in its own tenant. Tests: SCH-S2 a viewer cannot schedule a workflow they cannot run; a creator cannot pick another person's delegation or a service bound workflow without `execute`; a workflow edit after approval pauses the job; `execute` removed from the approver denies the next trigger.
- **Export (`export.run`) artifacts (R72-05)**: an export artifact is readable only by the job's **author and binder** and by anyone holding `read` on the job resource **who could also run the stored query now** (the engine decides as that reader with the query's source restrictions); the download is audited, authenticated, never a public link, and expires with the retention of REPORTING 6. Sharing an export means sharing the job with `read`, which shows the same warning as sharing a report.
- **Security levels (X37)**: a level raise lowers ceilings atomically; jobs above the new ceilings (interval, lifetime) move to `pending_review` and are listed in the impact report (X37.4b), none is deleted.

## 13. Testing and chaos plan

Test ids `SCH-*`; every task carries the definition of done of `docs/TESTING-SECURITY.md` section 1; harness from X37.2a (`authztest` world DSL, injected clock, printed seeds).

**Unit and property**
- SCH-U1 schedule expansion (also: `0 0 31 2 *` refused at create, the 5 year horizon, `next()` time bounded, missed occurrences after a 3 year clock jump computed by arithmetic in O(K) with `missedCount`): cron and interval across DST gaps and folds, leap days, month ends, time zones with half hour offsets; property: occurrences strictly increase and `occurrence(at)` agrees with `next()`.
- SCH-U2 run key determinism and uniqueness; trigger canonical JSON stable (golden vectors, fuzz `FuzzTriggerEnvelope`: no panic, no accept of mutated input).
- SCH-U3 policy: retry schedule bounds, backoff jitter bounds, concurrency decisions (table), missed run computation (property: never more than `catchUpMax`, always newest, never future).
- SCH-U4 state machine: model test with random sequences (create, update, pause, approve, revoke, expire, switch, restart); invariant: a run never starts when authority is invalid at that moment.

**Authorization and security (named, each fails on the old behavior)**
- SCH-S1 trigger: bad signature, expired, future `iat`, wrong key tenant, unknown job, other tenant's job (same answer as unknown), off schedule time, replayed (one run), concurrent replays (100 goroutines, one run), body naming another tenant (ignored).
- SCH-S2 confused deputy: a viewer cannot bind an admin scoped identity; a binder without `use` is refused; widening the identity after binding does not widen the job (ceiling); job edit pauses it; a report as an identity cannot read a datasource the author cannot.
- SCH-S3 stale authority: creator removed, demoted, password reset, sessions revoked, identity disabled, expired, binder's `use` revoked: the next trigger is `denied`, running runs are cancelled within the heartbeat interval; an older definition version never runs under a newer approval.
- SCH-S4 permission matrix (X38 style): every new operation by anonymous, garbage, revoked, viewer, editor, admin, other tenant's admin, service credential (refused on session only operations), per scope token.
- SCH-S5 secrets: canary secrets in params (refused at create), in results and errors (redacted before storage, the X43 canary sweep covers the run table, audit rows, logs, spans).
- SCH-S6 provider: a provider that returns a different job set than asked cannot cause runs (core derives occurrences); a switch with both providers firing runs once; a revoked trigger key is dead at once.
- SCH-S8 manual runs (R73-02 variants: two people with the same `Idempotency-Key` get one run each; manual runs of one person on many jobs cannot exhaust the identity's hourly budget, the scheduled share stays reserved): a manual run does not consume the next scheduled occurrence (same minute, same key text tried); a manual run with extra parameters or a changed schedule is refused; rate limits per job and per person; double click is one run.
- SCH-S9 content cap per kind: an alert authored by a viewer on an admin only datasource evaluates to `denied` and goes `pending_review`; an export artifact is refused to a reader who could not run the query; alert notification text carries no series values unless the author may read them.
- SCH-S10 workflow jobs: see section 12 (R72-04 tests).
- SCH-S11 provider incidents: a provider answering `unsupported` for 6 jobs raises `provider_incident` and leaves the jobs `active` and shown as not scheduled; `Sync` coalescing (100 edits in a second produce one call), jittered drift repair.
- SCH-S7 flooding: 10,000 jobs create attempts hit the cap with plain errors; one tenant's burst leaves another tenant's p99 start latency within 2 times its quiet value; interval below the floor refused; cron `* * * * * *` refused (five fields only).

**Chaos (CH-S1 to CH-S12, `go test -race -tags schedulerfault`, same fault hook idea as the workflow suite)**
1. Kill the server between "run row created" and "kind started": restart marks `executor_lost` or resumes the retry, exactly once effect.
2. Kill after the external effect and before the result is stored: retry does not repeat the effect (effect record).
3. Clock jumps forward 3 days: bounded catch up, nothing else.
4. Clock jumps back 1 hour: no occurrence re-runs.
5. DST spring forward and fall back with an hourly and a daily 02:30 job.
6. Provider crash and recovery: full `Sync` repairs drift, no duplicate, no lost job.
7. Provider switch while a run is in progress and while a trigger is in flight.
8. Database busy and full (write errors): trigger answers 503, nothing half written, audit failure follows `audit.on_failure` of the level.
9. Thundering herd after 6 hours down: queue stays bounded, health reports lag, fairness holds.
10. Revoke identity during a run: cancelled within the heartbeat, run row says why.
11. Level raise during runs: ceilings applied, in flight runs finish or cancel by rule, jobs listed in the impact report.
12. Slow kind that outlives the next occurrence under `forbid`, `queue`, `replace`.

**Conformance kit** (`packages/testkit`): `conformScheduler(provider)` drives `Sync`, a fake clock, trigger delivery (late, early, duplicated, out of order, dropped) and asserts the core's behavior; `conformJob(kind)` checks the kind's schema strictness, declared needs against what the handler actually calls (denied if more), idempotency claim (run twice with the same key, effects once), timeout handling, secret canary. The mock provider of X35.5 is the first target.

## 14. Task split

See the backlog (X35.2 to X35.7, each with sub tasks, sizes and dependencies) and the order in `docs/adr/0009-scheduler-and-service-identities.md` section 6. Decisions that need the user: ADR 0009 section 5.

## 15. Choices made while building X35.2a and X35.2b (2026-12-28)

- Run key text: every part is length prefixed (8 byte big endian) before hashing, so `|` in the formula means "unambiguous concatenation" and no Idempotency-Key text can be read as another field. `at` is UTC RFC 3339 with nanoseconds trimmed.
- Status: a new trigger and a replay both answer 200 (the spec has one success status); `replayed` tells them apart.
- Failures that count against the source address are only malformed bodies, unknown key ids and bad signatures. A valid signature with an expired time, a missing job or an off schedule time is audited (aggregated) but never penalizes the address, so a provider with a clock problem cannot lock itself out.
- The accepted time window is `max(scheduler.catch_up_window, 10 minutes)` back and 60 seconds forward, because the provider retries until the envelope expires (300 seconds); at `hardened` the catch up window is none but the retry window still exists.
- The global bound counts requests in flight (config `scheduler.trigger_max_in_flight`); the bytes bound is the 1 MiB body ceiling of the server plus the 2 KiB read cap of the handler, which never reads more than 2049 bytes.
- Trigger keys: a rotation makes the new key active and the previous one `previous` for `scheduler.trigger_key_overlap`; there is one kid per secret, so rotation never reuses a kid. The vault name is `scheduler/trigger-key/<kid>`; the scheduler database holds no secret.
- Level: no level service exists yet (X37.2), so `Options.Level` nil means `standard`; development and test servers run as `open` so a fixture admin can rotate a key. Operations that need step-up fail closed above `open` until `Options.StepUp` is wired.
- Binding approval of kinds that need a service identity answers 501 until X35.3; such jobs stay `pending_review` and their runs are `denied` (`pending_review`). A job of a kind with no identity (`heartbeat`) is active at create with an expiry by the C14 lifetime. `workflow.run` jobs wait for `ApproveJob`.
- Manual runs are counted by run rows of class `man`, so a denied manual run still counts; a replay of the same key creates and counts nothing.
- `auth.trusted_proxies` is registered here (it did not exist); the address is resolved by `svcid.SourceResolver` (trusted proxies, forwarded chain read from the right, IPv6 by /64).
- The HTTP surface added is the minimum the trigger needs to be tested end to end: `listJobs`, `createJob`, `getJob`, `runJob`, `getJobRun`, `rotateTriggerKey`, `triggerScheduler`. Update, delete, pause, approve over HTTP and the settings API come with X35.2c and X35.2d.

### Pass 76 changes (R76-01 to R76-05)

- R76-01: a peer that is not an IP address (unix socket) is treated as a trusted proxy when `auth.trusted_proxies` is set and its forwarded chain is read. When no client can be attributed (no proxies configured, or only a proxy address is known) the request has no per address bucket: only the global bound and the signature apply, so an anonymous caller cannot fill a shared bucket and lock out a provider. A warning is logged once.
- R76-02: the run key is looked up after the signature and before the key limit. A known run key is a replay, limited per run key (`scheduler.trigger_replays_per_minute`, default 10) and never counted against the signing key. A verified envelope that is refused afterwards (expired, off schedule, unknown job, wrong provider) is limited per envelope with the same number. The key's own budget is charged only for a request that creates a run.
- R76-03: counting and inserting a manual run is one step under a mutex; the per job, per person and half identity budget limits hold under 60 concurrent callers.
- R76-04: the wiring always sets `Options.Provider` from `scheduler.provider` (default `nebula.scheduler.builtin`); a key of another provider is refused. The admin switch is X35.2d.
- R76-05: revoking a trigger key is session only, like rotation.
- Fuzz: `scripts/fuzz.mjs` runs `FuzzCronNext` and `FuzzTriggerEnvelope` for 10 seconds each (`FUZZ_TIME` for a longer run); group `go-fuzz` in `tests/groups.json` and part of `npm run test:go`.
- R77-03: a failed trigger from a request with no attributable client address is held for 250 ms (at most 64 held at once, the rest answered at once). An administrator revokes a key over `DELETE /v1/scheduler/trigger-keys/{kid}` (session only, audited, no overlap).

## 16. Choices made while building X35.2c (2026-12-28)

- Handlers: `Options.Handlers` maps a kind to `Handler.Run(ctx, job, run)`. An error is retried only when it is a `HandlerError` with `Retry` set (`Transient`); every other error, a panic and a denial are final. A job whose kind has no handler is paused with reason `kind_missing`, and resumes by itself when the handler returns. `workflow.run` has no runner yet (X41.5), so such jobs pause the same way.
- Queue: in memory, rebuilt at start from the run rows (`queued` rows keep `nextAttemptAt`, so a restart resumes the timers). Tenants are served round robin, runs of a tenant in order, per tenant cap `scheduler.max_concurrent_runs`, global cap `scheduler.max_concurrent_runs_global`.
- Retry: `retry.max` retries after the first attempt (at most `min(5, level ceiling)`: strict 3, hardened 2). Delay is a uniform random value in `[0, min(cap, base x 2^(attempt-1))]` (full jitter). Timeout is a retryable failure; cancel and denial are not.
- Concurrency: `forbid` skips an occurrence that finds the job running or waiting (reason `overlap`); `queue` lets one wait; `replace` cancels the old run (reason `replaced`) and is refused when the job is created for a kind that is not idempotent.
- Authority is checked again at the start of every attempt (`admit`); a denial ends the run and follows the pause rules of SCHEDULER 9.
- Audit: kinds with `perRun` audit write `run.start` and `run.finish`; at strict and hardened a run whose start row cannot be written fails with retryable `audit_unavailable`. Other kinds write an hourly `run.summary` row per job; failures write `run.failed`.
- Missed runs (sweeper, every `scheduler.sweep_interval`): occurrences between the later of the last accepted occurrence, the last check and the job creation, and now minus `scheduler.missed_grace_seconds`. `skip` records up to 3 `missed` rows, `run_latest` runs the newest one (any age), `catch_up` runs the newest `scheduler.catch_up_max` inside the catch up window. Runs use the run key of the occurrence, so a late delivery from the provider is a replay. Resuming from a pause does not catch up the paused time.
- Quota: scheduled runs count against the hourly identity budget in full (a run over it is `skipped` with reason `quota`); manual runs keep their half.
- A run that was `running` when the process stopped is `executor_lost`: it runs again only for an idempotent kind with attempts left, otherwise it fails.
- Retention: finished runs older than `scheduler.history_days` and beyond `scheduler.history_max_per_job` per job are deleted by the sweeper; unfinished runs never.
- HTTP added: `listJobRuns`, `cancelJobRun`, `pauseJob` (bounded by `scheduler.pause_max_days`, strict 7 days, hardened 24 hours), `resumeJob`.

## 17. Choices made while building X35.4a and the pass 81 fixes (2026-12-28)

- `Provider` (Go): `ID`, `Capabilities`, `Attach(Host)`, `Sync(tenant, desired)`, `Health`, `Close`. `Host.Fire(tenant, job, at)` is the only way a provider starts a run: the core signs an envelope with the active trigger key of that provider (created and kept in the vault on first use, never shown) and calls `Trigger` with a loopback source, so the replay rules, the off schedule guard, the occurrence window and the run key checks apply unchanged. A key of a provider that is not `scheduler.provider` is refused.
- `Sync` carries the full set of active jobs of a tenant (ids, versions, schedules, not before and not after; nothing else), at most once per tenant per `scheduler.sync_min_interval`, on every create, approve and state change, at start for all tenants, and as drift repair every 5 minutes plus up to 60 seconds of jitter. A failed `Sync` is `provider_degraded` and tried again. Refused entries stay `active`; they write `scheduler.provider.refused` (ids capped at 20) and more than 5 refusals in one `Sync` is `provider_incident`. `Service.ProviderHealth(tenant)` returns the state; the Home banner is UI work (X35.4b).
- `scheduler.enabled` (tenant override): while off, the clock gets an empty set, occurrences are `skipped` with reason `scheduler_off`, a manual run still works. The step-up for changing it waits for the sensitive config list (X37.3a).
- Built in provider: in process timer, 1 second tick, at most 8 fires at once. The next fire time of every job is persisted in `scheduler-clock.json` (atomic write, mode 0600) and survives a restart. After a stop it fires an occurrence at most 1 minute late; older ones are left to the missed run policy of the core, so the provider never overrides `skip`. A refusal that may pass (429, 5xx) is retried for 5 minutes. A corrupt file is rebuilt from the next `Sync`.
- Run principal: for identity kinds `attempt()` mints the principal from the binding at every attempt, before the `run.start` audit row, and puts it in the handler context (`tenant.PrincipalFrom`). A refusal denies the run and pends the job (R81-03). Kinds with no identity get no principal in the context.
- R81-02: the sweeper never deletes a run younger than max(catch up window, 1 hour), so an occurrence a second provider may still deliver is a replay. R81-04: `admit` pends a job whose binding level is weaker than the current level (`level_raised`) and caps the lifetime by approval time plus the lifetime of the current level. R81-05: result summary and error text of identity kind runs are shown only to callers with `execute`. R81-06: `ResumeJob` writes its audit row first and fails closed at strict and hardened; restricting transitions (expire, review) are applied even when the row cannot be written. R81-07: a shutdown requeue applies only to idempotent kinds, `cancelWaiting` reads one job in SQL, and `replace` writes the cancelled rows after the engine lock is released. R81-01 (`expectHash` on binding) is in the identity module, left to its owner.

## 18. Choices made while building X41.5 and the pass 82 fixes (2026-12-28)

- `workflow.run`: `Options.WorkflowRunner` (wired where workflows are served; otherwise such jobs pause as `kind_missing`). The handler starts the run with `workflow.Service.StartScheduled` and waits for it, so the scheduler run ends in the state of the workflow run, `forbid` skips an occurrence that finds the last run still going, and a cancel or timeout of the scheduler run cancels the workflow run. The scheduler run's `resultSummary` holds `{workflowRun, workflow, version, state}` (no outputs); the workflow run's `schedule` field holds `{job, run}`, and `wf_runs` keeps `sched_job`, `sched_run` and a unique `sched_key`.
- Authority: the job has no identity of its own. `admit` still checks, at every attempt, job state, lifetime, the binding hash with the workflow hash read now, the approval level (`level_raised`) and `execute` of author and approver. `StartScheduled` then checks the workflow side: the stored hash equals the hash the job approval covers (`workflow_changed` otherwise), `run.as` is a service identity or a creator delegation (never `user`), the definition lists a `schedule` trigger (a trigger enables a path, it never grants one), the parameters still fit, and the delegation or identity binding for that exact version is live. The run principal is minted by the workflow module as for a manual start; the scheduler never sees it.
- Idempotency and retry: the workflow run key is the scheduler run key plus the attempt, so one attempt starts at most one workflow run. A refusal before a run exists (module busy, audit down, workflows switched off) is retried. A run that started and failed is final unless the definition has no step with an effect and the error class is the world's (unavailable, timeout, rate limited, executor lost); then the next attempt is a new workflow run. After a crash `workflow.run` is not idempotent, so the scheduler fails the run (`executor_lost`) and never starts it again.
- Pass 82: the built in clock hands due occurrences to per tenant workers (2 per tenant, 8 in all) and `Poll` never waits or retries (R82-01); `Service.Fire` skips the per address accounting through an unexported flag (R82-02); a set over the provider's `maxJobs` is cut in job id order, reported as refused with the audit row and health change (R82-03); the clock file load caps entries and tenants and the save syncs the directory, and a failing `Sync` logs once per change of state (R82-04).

## 19. Choices made for the pass 83 fixes (2026-12-28)

- R83-01: after a `workflow.run` has started, a timeout or cancel is final unless the workflow is read-only. The handler stops the workflow run and returns a permanent `timeout` error. The engine honours a handler's own error over its default timeout retry rule, so a workflow with effects is never started twice.
- R83-02: `StartScheduled` writes the run row and its idempotency key in one INSERT. The unique index on `wf_runs(tenant, sched_key)` makes concurrent calls with one key store one row and one `workflow.run.start` audit row.
- R83-03: scheduled runs and manual runs have separate `RunsPerDay` counters. A busy schedule cannot use up the people's budget, and the reverse. The built-in clock logs, at most once a minute, when a tenant's pending list drops its oldest occurrence.

## 20. Choices made for the pass 84 fixes (2026-12-28)

- R84-01: a `workflow.run` job derives its time limit from the stored workflow. The workflow store reports the longest a run may take (`run.maxRuntimeMs` capped by `workflow.max_runtime_seconds`, optional interface `WorkflowRuntime`). With no `policy.timeoutMs` the job gets that plus a 30 s grace; a given `timeoutMs` shorter than the workflow limit is a 422 that names both numbers; a longer one is kept. The ceiling of the kind is 24 h plus the grace (other kinds keep 15 min). The time limit is part of the job hash for this kind, so a person approves it with the job and the approve dialog shows it. Approval raises a stored limit that has fallen below the workflow's limit. Jobs approved before this change get a new hash and wait for approval once more.
- Not done: a separate concurrency cap for long scheduled workflows. A run still holds one of the tenant's run slots for its whole length; the tenant and server caps apply. Recorded in the backlog.
- R84-02: a non-idempotent run stopped by a graceful shutdown ends as `cancelled` with code `server_stopped` (it is not started again), not as `failed` / `executor_lost`. A crash found by the recovery pass still reads `executor_lost`.
- R85-02: the view of a `pending_review` workflow job recomputes the hash and time limit exactly as `ApproveJob` does (`liveWorkflow`, shared) and marks `workflowChanged` when they differ from the stored ones, so the hash a person sends is the one approval checks. A `version_conflict` also names the current hash in `details`. The stored hash is not rewritten on read: approval writes it.

## 21. Choices made while building X35.2e and X35.5a (2026-12-28)

- Fault points are named hooks, `faultAt(point)` in `fault.go` (a no-op in production) and `fault_on.go` (build tag `schedulerfault`, `SetFault`, `ClearFaults`, `ErrFaultDie`). Points: `run_started` (run row is running, the kind has not begun), `after_effect` (the kind returned, the result is not stored) and `db.write` (every insert and update of jobs and runs). A "die" point makes the engine stop at once; the test then calls `restart()`, which closes the service and opens a new one on the same directory, so `recoverRuns` runs as after a kill.
- CH-S1 to CH-S12 are in `core/server/scheduler/chaos_test.go`. Run: `go test -race -tags schedulerfault ./core/server/scheduler`. A kind that is safe to repeat is run again after a crash with the same run key (its effect, keyed by the run key, is one); `workflow.run` is not started again (`failed`, `executor_lost`). A long clock jump forward is bounded by the missed run policy (the catch up runs the newest occurrence; overlapping ones are `skipped` with reason `overlap`, the rest are `missed` rows, at most `maxMissedRows`); a jump back runs nothing again.
- CH-S10 found a gap: a run that is already executing is not stopped when its job loses authority; a waiting run is denied when it comes to its start. Recorded as X35.2f. The chaos test asserts what is true today (the job goes to `pending_review`, nothing new starts).
- The mock provider (`core/server/scheduler/mock`) has a clock that moves only when the test calls `Advance`, and a `Script` for late (one long jump), early (`Early`), duplicate, out of order (`Reverse`) and dropped (`DropEvery`) deliveries, plus `Crash`. The conformance kit for Go providers is `core/server/scheduler/schedtest` (`Conform(t, Factory)`): it drives the provider with a recording host, a minute at a time (a provider may leave an occurrence older than its late window to the core's missed run pass), and is run against the mock and the built in provider. What the core does with the bad deliveries is tested in `delivery_test.go` and in the chaos suite, not in the provider kit, because the core needs the real service.
- `conformScheduler(provider, { advance })` and `conformJob(kind)` in `@nebula/testkit` are the JS twins for providers and kinds written in JS (`packages/testkit/src/scheduler.mjs`, tests in `packages/testkit/test/scheduler.test.mjs`). `conformJob` checks the shape, a strict params schema (no secret looking names, bounded strings), declared needs against what the kind calls, the idempotency claim (the same run key twice is one effect; effects of a non idempotent kind are keyed by the run key), the stop within 1 s of the signal, and a canary secret in the environment that must not appear in a result, error or log. A check that never returns fails after 1.5 s.

## 22. Choices made while building X35.2f and X35.7d (2026-12-28)

- X35.2f: a run that is executing is stopped when its job loses authority. The sweep does it for four causes: `admit` denies the active job (level raised, binding changed, target missing, workflow rights gone, expiry), the job is already in a review, expired or ended state, or, for a job with an executing run of an identity kind, the live mint check of the identity module is refused (identity revoked or disabled, binder demoted; a transient `unavailable` never stops a run). A paused job is not stopped: a pause only cancels the waiting runs. `stopRunning` cancels the run context; the run ends `cancelled` with code `authority_lost` and a message with the reason, whatever the kind and whatever the retry policy, and is never started again, also not after a restart. One audit row `run.stopped` names the job, the reason and the count. `Service.RecheckJob(tenant, job)` runs the same check at once: whoever revokes or disables an identity can call it instead of waiting for the sweep (the sweep, every minute by default, is the bound when nobody calls it; the svcid package was not changed).
- X35.7d, core side: the dead man's switch runs in the core sweep. For every active scheduled job it looks at the newest due occurrence and walks back (at most 64) through the unbroken row of occurrences the provider did not deliver: a run counts as delivered only if it came from a trigger (not a catch up run and not a `missed` row), because the catch up is the core covering for a dead clock. Lag is the time since the oldest of that row. The job is late after the larger of 5 minutes and 2 intervals, failed after the larger of 15 minutes and that plus 5 minutes. An occurrence before the sweep first saw the job active (a pause, a start of the server) is not lag. A tenant's state is its worst job; a change calls `Options.OnHealth` once and writes the audit row `scheduler.lag`.

## 23. Choices made while wiring X35.7d and X35.2f (2026-12-28)

- **Identity hook.** `svcid.Options.OnAuthority(tenantID)` is a small new callback (no change of what svcid decides). It is called after the change is stored by disable, enable, revoke and revoke credentials (also `Retire`), `Unbind`, the expiry `Sweep` and `SweepLevel` when it changed something. `cmd/nebula` sets it to `recheckSchedulerTenant`, which runs `scheduler.Service.RecheckTenant` on its own goroutine (30 s bound): every job of that workspace with an executing run gets the sweep's authority check, so the run stops within moments, not at the next sweep. A binder demotion is not an event of svcid (it is a change of the person's rights); the live mint check at the next sweep (one minute by default) catches it. An `Update` that narrows an identity does not call the hook either; the same sweep covers it.
- **Notice.** `Options.OnHealth` is set to send `system.scheduler_lag` through `notify.Service.Signal` (closed template, `lagSeconds` and the link `/jobs`, at most one per 15 minutes per workspace) to the workspace's system receivers (`notify.system_receivers`). There is no separate `scheduler.alert_channel` key: the system receivers are that channel. With no receiver nothing leaves; the audit row `scheduler.lag` and the degraded status remain. Recovery sends nothing.
- **`/healthz` (R89-03).** No new field, and only instance wide conditions: the status turns `degraded` when the clock is late or down for every workspace that has scheduled jobs (`LagInstanceWide`). One workspace's lag is read by that workspace in the `lag` field of `GET /v1/jobs`. For the same reason the notification module no longer feeds `/healthz` (`DegradedAny` is gone): a workspace whose system channel fails sees `degraded` in the authenticated channel list (`GET /v1/notify/channels`), and a test guards the hook in `cmd/nebula/main.go`.
- **Metrics.** `GET /v1/jobs` (read) also answers `lag` (`state`, `lagSeconds`, `jobsLate`, `since`) and `metrics` (`runsFailed`, `runsDenied`, `occurrencesMissed`, `lagSeconds`) of the caller's workspace: counts only. The counters are per workspace and start at zero when the server starts. The server has no metrics registry or export route yet; a Prometheus style export is a later step.

