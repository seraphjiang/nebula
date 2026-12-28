# ADR 0009: scheduler, service identities and reporting

Status: proposed (backlog X35.1), 2026-12-28. Design only. Details: `docs/SCHEDULER.md`, `docs/SERVICE-IDENTITIES.md`, `docs/REPORTING.md`. Related: ADR 0004 (authorization), ADR 0005 (levels C14), ADR 0006 (workflows, section 4.2a delegations, X41.5), ADR 0007 (query engine), ADR 0008 (redaction). Threats: `docs/SECURITY-DESIGN-REVIEW.md` section 7f (S-078 to S-092). The decisions that need the user are in section 5 below.

## 1. Context

Three things already wait for unattended execution: alerting (X34), reporting (X35.6) and scheduled workflows (X41.5). Today nothing runs without a present person. The first unattended run is the first moment where "who is acting" has no human answer, so the identity model must exist before the first scheduled job. The workflow engine already has the shape: a stored authority record (creator delegation, WORKFLOWS 4.2a) with a rights ceiling, a binding hash, lifetime ceilings by level and live re-checks (`Options.Principals`, `Options.StepUp`, `Options.Identities`).

## 2. Decisions

1. **The core owns jobs, authorization and runs; an implementation owns only the clock.** A scheduler implementation (the built in extension, a cloud adapter, a mock) is told which jobs and schedules exist and answers by sending a signed trigger. Retry, concurrency, missed run policy, history, quotas, identity checks and audit are core code, so replacing the implementation cannot change security behavior. One path: every entry (clock, manual, API, catch up) goes through `Service.Trigger`.
2. **Triggers are signed, single use, tenant bound and carry no credential.** Envelope `{tenant key id, jobId, scheduledFor, runKey, nonce, issuedAt, expiresAt}`; the run key is a unique constraint (replay returns the existing run), `scheduledFor` must be a real occurrence of the job's stored schedule inside the missed run window, so a leaked trigger key can run only defined jobs at their own times, and not even twice. The tenant comes from the key id, never from the body.
3. **Service identities are principals of their own** (resource type `core.serviceidentity`, principal kind `service`), narrow by construction: scopes from a short allowlist (never `admin`, `agent`, `approve:auto`), an explicit datasource list, no roles, no groups, no ownership of resources, never a session, never an approver. Their long lived credential is optional (default none: a job identity is used only through run principals minted by the control plane). When issued, the credential encodes its permissions but the server still reads the live record on every use, so revoke is immediate and claims can only narrow.
4. **Binding is a delegation, with the same rules as WORKFLOWS 4.2a.** `use` on the identity (new action on the new type), step-up at `standard` and `strict`, four eyes at `hardened`; the effective scope of a run is identity scope, intersected with the job kind's declared need, the binder's rights at bind time (ceiling), and for reports the author's live rights. A change to the job (hash over kind, parameters, identity, schedule, recipients) pauses it as `pending_review` until re-approved. Removal or demotion of the creator or binder pauses it.
5. **Lifetimes follow SECURITY-LEVELS C14** (1 year, 90, 30, 7 days) for identity credentials, bindings and job approvals, with a last reviewed date, read by a doc test so code and table cannot drift.
6. **Reporting is a job kind run as a service identity** (CSV and JSON first). Data comes only through the query engine under the run principal; delivery only through X34 notification channels (egress sinks); recipients are an allowlist; default delivery is an authenticated link, not an attachment. PNG and PDF wait for a separately reviewed renderer (token less, no network, one time data feed).
7. **Alerting (X34) evaluates through the scheduler** as job kind `alert.evaluate`; the scheduler's own health (missed, denied, failing runs) is an alertable signal; pausing a job is as sensitive as silencing an alert.
8. **Security first order:** service identities (X35.3) and the core interface (X35.2) before the built in scheduler runs anything; until step-up exists (X32.3) the paths that need it fail closed at `standard` and above, as delegations do today.

## 3. Alternatives considered

| Alternative | Why not |
|---|---|
| Jobs run as the creator's session or token | The credential outlives the person's judgment; creator removal, demotion and password reset must stop it; WORKFLOWS 4.2a already chose a delegation record instead of a copy. Kept only as the delegation form. |
| One all powerful "system" identity for all jobs | Ambient authority. A viewer's report would run with the system's rights (confused deputy). |
| The scheduler implementation holds the service credential and calls the API | A cloud account compromise becomes a Nebula compromise. Triggers carry no rights. |
| Self contained signed credential (JWT) valid until expiry | Cannot be revoked at once; widening by claim forgery after key leak. Claims narrow, the record decides. |
| Cloud scheduler as the system of record for schedules | The tenant could not see or audit what exists; the core would trust the cloud for what to run. The core pushes the desired set; the implementation never invents jobs. |
| Attach report files by default | Mail is outside every control we have. Link with authenticated download keeps authorization, audit and revocation. |
| Headless browser PNG/PDF in v1 | A browser fed by tenant content is the highest risk component here; needs its own isolation review. CSV and JSON cover the common need. |

## 4. Consequences

- New core packages: `core/server/scheduler` (jobs, runs, triggers, kinds registry), `core/server/svcid` (identities, credentials, binding); new types `core.job`, `core.serviceidentity`, `core.report`; new action `use`; new scope-free principal kind; new `tenant.AuthService` (automated, like `AuthExtBound`: step-up and approval rules treat it as non person).
- The workflow engine's `ServiceIdentities` interface gains `State` and a live check hook; `run.as.kind: creator` and `service` finally have a trigger (X41.5).
- Level controls: C14 is read by identity creation, binding and job approval; four new controls (job interval floor, jobs per tenant, catch up window, report delivery mode) join SECURITY-LEVELS in X35.2 and are listed in `docs/SCHEDULER.md` section 11.
- Extensions get two contribution points (`contributes.scheduler`, `contributes.jobs`); both are conformance targets (`conformScheduler`, `conformJob`).
- Cost: one authorization decision plus one identity state read per run and per step; negligible next to the work.

## 5. Decisions

Each needs the user; the recommended default is what the design assumes and what gets built unless overruled. None is built yet. Security items first.

1. **Who owns the policy: core or implementation?** Default: the core owns retry, concurrency, missed runs, quotas, history and every authority check; implementations own only the clock and receive no parameters or identities (decision 1 above). Alternative: let a cloud scheduler own retries. Rejected by default because a swap would change security behavior.
2. **Binding approval strength.** Default: step-up at `standard` and `strict`, four eyes at `hardened` (matches WORKFLOWS 15.5 and your request). This is stricter than SECURITY-LEVELS C14 at `standard` ("`use` grant required"); amend the C14 row to match, or keep C14 and accept binding without step-up at `standard`.
3. **Does a service identity get a long lived credential?** Default: no. Job identities are used only through run principals minted by the control plane (`credentialMode: none`); an issued credential (for an outside CI caller) is an exception with step-up (four eyes at `hardened`), a short ceiling (C14) and a route allowlist (`x-nebula-service`). Alternative: always issue one (simpler, larger leak surface).
4. **Scope ceiling of a service identity.** Default: only `read`, `query`, `run` (and `write` with a stated purpose); never `admin`, `agent`, `approve:auto`, `access:admin`; no chaining (cannot create or bind identities); the datasource wildcard `*` is allowed at `open` and `standard`, refused at `strict` and `hardened`. Alternative: allow `*` at `standard` only with step-up and a warning.
5. **Trigger signature.** Default: HMAC-SHA256 with a per tenant per provider key in the vault (simple for a cloud adapter; the key can only start defined jobs at their real occurrence times, once). Alternative: Ed25519 so a verifying side never holds a signing secret (no difference here because the provider needs to sign, so only worth it when providers are third party, later).
6. **Extension contributed job kinds in v1.** Default: only core and built in extension kinds, plus extension kinds whose handler is a workflow template (so isolation exists). Extension code handlers wait for extension bound tokens (X32.2). Alternative: allow extension handlers now through the bridge (more power, less isolation).
7. **Reports and the author's rights.** Default: a report's content is capped by the author's live rights as well as the identity's (R47-08), so a report pauses when its author leaves, is demoted or loses `read` on the source. Alternative: identity only (reports survive staff changes, but a viewer can then publish what an identity can read).
8. **Report delivery.** Default: authenticated link by default; attachments off at `standard` and above (policy `reports.attachments`); recipients must be internal users or on a domain allowlist; external recipients need admin approval per report with an expiry (step-up, never at `hardened`); at most 25 recipients; no recipients derived from data. Alternative: attachments allowed with the allowlist (more convenient, mail is outside our controls).
9. **PNG and PDF.** Default: not offered until the renderer design (REPORTING 8) has a separate security review; CSV and JSON ship first. Alternative: ship a browser based renderer earlier (not recommended; the backlog already amends X35 this way).
10. **Missed runs.** Default `run_latest` for new jobs, `catch_up` bounded (3 runs, 1 hour at `standard`), none at `hardened`; the core, not the provider, decides. Alternative: `skip` as the default (loses data for reports and alert evaluations after downtime).
11. **Pausing jobs.** Default: pause needs `write` on the job, a reason and an `until` (at most 30 days at `standard`, 7 at `strict`, 24 hours at `hardened`), is audited and shown on Home; an agent may pause only with approval (R43-03). Alternative: indefinite pause allowed for admins.
12. **Agent tools for identities.** Default: agents may list, and with approval disable or revoke; agents may not issue or rotate credentials, widen scopes, grant `use`, approve a binding or touch trigger keys (session only, step-up). Alternative: no write tools at all.
13. **Manual run with the scheduler off.** Default: allowed for a person with `execute` (runs as the bound identity; the person is the `startedBy`). Alternative: off means nothing runs.
14. **Level controls.** Default: adopt the four proposed controls (min interval, jobs per tenant, catch up window, pause limit; SCHEDULER 11) as C18 to C21 in SECURITY-LEVELS in X37.4a, and the C14 amendment of decision 2.
15. **Alert evaluation floor.** Default 30 seconds at `open` and `standard`, 60 above, evaluated in rule groups. Alternative: 10 seconds at `open` for tests only.
16. **Artifact retention.** Default: report artifacts 30 days (`open`, `standard`), 14 (`strict`), 3 (`hardened`); history rows per SCHEDULER 7. Alternative: operator chosen with no level ceiling.

## 6. Tasks, sizes, dependencies and order

Sizes S under 1 day, M 1 to 3, L 3 to 7. Full task text is in `docs/BACKLOG.md` (X35.2 to X35.7). Every task carries the definition of done of `docs/TESTING-SECURITY.md` section 1.

| Id | Size | Needs |
|---|---|---|
| X35.2a job, schedule, run types and stores, schedule expansion | M | X36.3a (types registry, `core.job`), X37.2a |
| X35.2b `Service.Trigger`, signed trigger endpoint, trigger keys, replay, off schedule | M | 2a, vault |
| X35.2c run policy: retry, concurrency, missed runs, history, quotas, sweeper, audit, kind registry | L | 2a, 2b |
| X35.2d manifest points (`contributes.scheduler`, `contributes.jobs`), `Provider.Sync`, admin on/off and switch, config keys, SDK types | M | 2c |
| X35.2e conformance kit and chaos suite CH-S1 to CH-S12 (harness first, gates the merge of 2c) | M | 2a |
| X35.3a `core.serviceidentity`, action `use`, `AuthService`, scope set, lifecycle, shared delegation extraction | M | X36.3a, X36.3b |
| X35.3b credentials: format, live check, rotation, lock, `x-nebula-service` route flag | M | 3a |
| X35.3c binding and approval: ceiling, hash, review, pause rules, wire workflow `Identities`; step-up and four eyes hooks | M | 3a, X32.3 (fail closed until then) |
| X35.3d API, MCP, CLI, permission matrix, agent tool rules | S | 3a to 3c |
| X35.3e admin UI tab in Access, Help, a11y | M | 3d |
| X35.3f level ceilings (C14 doc test), sweeper, impact report lines | S | 3a, X37.4a |
| X35.4a built in provider extension (timer loop, persisted next fire, startup reconcile) | M | 2b to 2d |
| X35.4b Jobs admin and list UI (state, runs, pause with until, approve) | M | 2d, 3c |
| X35.4c Help topic, tour, docs | S | 4b |
| X35.5a mock provider (late, early, duplicate, out of order, drop) as conformance target | S | 2e |
| X35.5b cloud adapter sample (EventBridge style signer, no live cloud calls in tests) | M | 5a |
| X35.6a report resource, CSV/JSON pipeline through the query engine, redaction, artifacts | M | X42.2, 2c, 3c |
| X35.6b delivery: recipients allowlist, approvals, link page, channel send, acknowledgement | M | 6a, X34.2 |
| X35.6c UI, history, Help, tour, sample reports | M | 6b |
| X35.6d PNG and PDF renderer (after its own review) | L, later | 6a, review |
| X35.6e RPT and chaos tests | S | 6a, 6b (written with them) |
| X35.7a `alert.evaluate` kind | M | X34.3, 2c |
| X35.7b Home tiles for jobs and reports | S | 4b, 6a |
| X35.7c agent tools to list and pause jobs | S | 2d |
| X35.7d scheduler health metrics, heartbeat job | S | 2c |

Order: 2e harness and 2a with 3a in parallel; 2b; 3b and 3c (3c needs step-up to be useful above `open`); 2c (merge gated by the chaos suite) ; 2d; 3d; 4a; 5a; X41.5 (workflow.run kind and delegation trigger); 3e with 4b; 6a; 6b; 7a with X34.3; 4c, 6c, 7b to 7d; 3f; 5b; 6d last. Rough total: about 12 M, 1 L, 6 S to land everything except the renderer.

## 5a. Answers (2026-12-28)

The owner answered four of the sixteen decisions; the other twelve are taken at the recommended default and may be overruled.

- Decision 2 (binding approval): step-up at standard and strict, four eyes at hardened. SECURITY-LEVELS C14 is amended to match.
- Decision 3 (credentials): none by default, internal run principals only; an issued credential is the exception.
- Decision 6 (job kinds from extensions in v1): built-in kinds plus workflow templates; extension code handlers wait for X32.2.
- Decision 8 (delivery): link by default, no attachments at standard and above, recipient allowlist, external recipients need admin approval with an expiry and are refused at hardened.
