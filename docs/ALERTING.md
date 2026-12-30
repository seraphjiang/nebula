# Alerting and anomaly detection (design, X34.1)

Status: design, 2026-12-28. Built: the store, state machine, history, label registry, approval and API (X34.2d-1). Silences, system silence, pause, routing policy with dry run and receivers (X34.2d-2). Not yet built: `ctx.alerts`, the evaluator. Decision record: `docs/adr/0010-alerting-and-notifications.md`; the delivery side is `docs/NOTIFICATIONS.md`; the clock and the runner are `docs/SCHEDULER.md` and `docs/SERVICE-IDENTITIES.md` (ADR 0009). Threats: `docs/SECURITY-DESIGN-REVIEW.md` section 7g (S-105 to S-120). Requirement: `docs/REQUIREMENTS.md` ("Alerting, anomaly detection and notifications"); R47-08.

## 1. Shape

```
 rule editor (extension)       core                                              core
 +--------------------+   +---------------------------------+   +------------------------------+
 | rules, groups,     |-->| rule store (nebula.alerting.*)  |   | notify dispatcher            |
 | silences, policy   |   | group = job `alert.evaluate`    |   | (docs/NOTIFICATIONS.md)      |
 | (UI, no authority) |   +---------------+-----------------+   +--------------^---------------+
 +--------------------+                   | scheduler trigger (ADR 0009)         | transition
                                          v                                      |
                 run principal = identity ∩ binder ceiling ∩ author live rights   |
                                          |                                      |
                       query engine (read only, cost limited) -> series          |
                                          |                                      |
                 condition / detector -> state machine -> history (insert only) --+
                                                          silences and routing policy apply here
```

The extension draws screens and holds no authority. The evaluator, state machine, store, silences, router and dispatcher are core code, so removing or replacing the extension does not change what is checked.

## 2. Rule model

Types in `packages/sdk/src/alerting.ts` (sketch, final in X34.2a):

```ts
export type Severity = "info" | "warning" | "critical";
export interface AlertRule {
  id: string;                      // ULID
  group: string;                   // rule group id; the unit that is scheduled and bound
  name: string;                    // plain text, 3 to 80 chars, no newline, markup or URL scheme text
  expr: RuleExpr;                  // what is measured
  condition: Condition;            // when it is bad
  for?: Duration;                  // pending time before firing (default 0)
  keepFiring?: Duration;           // hold after the condition clears (flap guard, default 0)
  noData: "nodata" | "ok" | "keep"; // default "nodata" (decision 8)
  onError: "error" | "keep";       // default "error"
  severity: Severity;
  labels: Record<string, string>;  // keys and values from the tenant label registry only (section 7)
  annotation: AnnotationTemplate;  // closed template, NOTIFICATIONS 6
  state: "draft" | "active" | "paused" | "pending_review" | "denied";
  version: number; hash: string;   // binding hash (section 3.2)
}
export type RuleExpr =
  | { kind: "query"; datasource: string; query: string; params?: Record<string, string | number> }   // query engine, read only
  | { kind: "savedQuery"; id: string; revision?: number }                                              // resolved to a hash at approval
  | { kind: "anomaly"; source: RuleExpr; detector: string; sensitivity: "low" | "medium" | "high"; seasonality?: "none" | "daily" | "weekly" | "auto" };
export type Condition =
  | { op: "gt" | "gte" | "lt" | "lte" | "eq" | "ne"; value: number; reduce: "last" | "avg" | "min" | "max" | "sum" | "count"; window?: Duration }
  | { op: "outside_band" }                       // only for anomaly rules
  | { op: "absent" };                            // no series at all
export interface RuleGroup {
  id: string; name: string; interval: Duration;  // at least the floor (section 12)
  identity: string;                              // service identity id (purpose `alert`)
  rules: AlertRule[];                            // at most 50
  state: "active" | "paused" | "pending_review" | "denied";
  pausedUntil?: string; pauseReason?: string;
}
```

Rules:
- A rule never names a recipient, channel or URL. `labels` carry routing meaning only through the policy (section 7).
- `name` and every label key and value are plain text with length limits; label values are validated against the label registry (`alerting.labels`, a tenant list of keys and either an enum or a pattern). A key outside the registry is refused at save. This is what stops an author inventing `team=attacker-room` or `severity=page` beyond what an admin allowed.
- `query` is a statement the query engine classes as read only; anything else is refused at save (422) and at run. Parameters are typed and bound, never concatenated.
- A rule in `draft` is never evaluated. The agent and imports create drafts.

## 3. Evaluation (decision 1)

### 3.1 Job kind `alert.evaluate`

One scheduler job per rule group; params `{groupId}`. Registered by core with `contentCap: author`, `audit: summary` (hourly summary rows plus state changes, denials and effects; ADR 0009 table row 15), minimum interval from `scheduler.min_interval_sec` but not below 30 s at `open` and `standard`, 60 s above (ADR 0009 decision 15).

One trigger runs the whole group: expressions are collected, identical queries merged, the batch goes to the query engine as one request with a group time budget (`alerting.group_timeout_sec`, default 20 s, at most half the interval). Rules run in order; a rule that exceeds its share is `error` for this round (state `error`, not `firing`), the others continue.

**Approving a group makes its job (X25.p13-1).** `ApproveGroup` calls `Options.Jobs.Ensure` as the approver: create the `alert.evaluate` job for the group when none exists (the link group to job is `al_group_job`), bind it to the group's identity with scope `query`, approve it and resume a pause. It uses the approver's own rights and the level's step-up at each step and never acts as the system; if a step is refused, the approval of the group stands, `schedule.state` is `not_scheduled` with the reason, and approving again retries. A group whose identity or interval changed gets a new job and the old one is ended (`EndJob`, state `disabled`: terminal, never runs, holds no slot of the job limit) and its binding is revoked, as the approver and with their rights (R97-01). What stops the old job is the evaluator, not the pause (R96-01): `EvaluateGroup` is given the id of the job that runs it and refuses (permanent `superseded`, no retry, audit `alerting.evaluate.superseded` at most once per job per hour, nothing evaluated) whenever the group's current job in `al_group_job` is another one, so a lapsed pause, a pause refused at the hardened level, or an approver who cannot read the old job leave nothing running twice. A group with no recorded job (a job made by hand) still evaluates. When the old job could not be read, ended or unbound, the approval response says so in `schedule.reason` and in the `alerting.group.schedule` row (`note`). The page says Running only when `schedule.state` is `scheduled`. Audit: `alerting.group.schedule` (plus the scheduler's and the identity module's own rows). Routine evaluation rounds are folded into one `alerting.evaluate` audit row per group per hour (with `rounds`); a round with an error, a denial, skipped queries or a state change is written at once.

**Implementation (X34.2e).** `Service.EvaluateGroup` (`eval.go`) and the scheduler handler (`handler.go`). A round is skipped when the group was never approved or is paused; the job identity must equal the approved identity. A rule whose author is gone, lost `query` or lost the data source is an `error` observation, the group becomes `pending_review` once and `system.alert_review` is sent. An unknown is never no data: a failed, cut, denied or skipped round leaves the other instances alone (R90-02). Rule labels are laid over series labels, so data cannot choose the labels routing and silences match on. Inline rules may name `language` (ppl, promql or sql; part of the binding hash only when set); without it they take the first query language of their data source type. Anomaly rules evaluate to `error` until the detector exists (X34.3). Notices go through an outbox (`outbox.go`, table `al_outbox`, X34.2e-2): the row is written in the transaction of the history row, the evaluator sends from it after each round (any group of the workspace sends what a crash left), the routing policy is read when the row is sent, and a row is closed as failed after ten attempts or an hour with an audit row `alerting.notify`.

### 3.2 Authority and the binding hash

- The group is bound to a service identity of purpose `alert` (preset "Evaluate alerts", SERVICE-IDENTITIES 11). Binding is a delegation: `use` on the identity, step-up at `standard` and `strict`, four eyes at `hardened`, lifetimes by C14.
- Effective rights of a run: identity scope, intersected with the kind's need (`query` on the named datasources, read only), the binder's ceiling and the **live rights of each rule's author** (R72-05, S-095). A rule whose author lost `query` on its datasource evaluates to `denied` (the rule, not the whole group, is skipped for this round) and the group becomes `pending_review` after the first denial so a person sees it. Removing a person never silently stops the alarm: the group stays visible, the rule shows `denied` and the owner is notified through the system class.
- **Binding hash** covers what could widen authority: the group's identity, interval, and for each rule the datasource, the query text (or the saved query's content hash, `latest` waits for re-approval, S-096) and the anomaly detector id. When the rule lists `routeLabelKeys` (R93-01) those keys are part of it too (a rule without the list hashes as before). It does not cover threshold, `for`, `keepFiring`, severity, labels, annotation or the rule name, because those only change what is sent to people who the routing policy already decided about. A hash change moves the group to `pending_review`; the previous version keeps evaluating until a person declines, otherwise a tuning edit would blind the alarm (decision 10: the old approved version continues, the new one waits).
- Manual "evaluate now" (preview) runs the same code as the author, with the author's rights, never sends notifications, and is rate limited (6 per hour per person).

### 3.3 Cost and load limits

| Limit | Default (`standard`) | Key |
|---|---|---|
| rules per tenant | 500 | `alerting.max_rules` |
| rules per group | 50 | `alerting.max_group_rules` |
| series per rule per evaluation | 1,000 (more is an `error` state with a notice, never silently truncated) | `alerting.max_series` |
| rows read per query | the query engine's tenant limit; an alert query has half of it | `alerting.max_rows` |
| group time budget | 20 s | `alerting.group_timeout_sec` |
| evaluations per tenant per minute | 600 query executions | `alerting.eval_budget_per_min` |
| consecutive errors before the rule is auto paused with a system notice | 20 | `alerting.error_pause_after` |

Over budget evaluations are skipped and counted (`alerting.evaluations_skipped_total`), the group shows `lagging`, and one aggregated system notice fires; load never turns into unbounded queue growth. The query engine's own limits and quotas apply on top.

## 4. Alert state

Per **instance** (one series, identified by the rule id and the fingerprint of its label set):

```
          condition true                  for elapsed
 normal ----------------> pending ----------------------> firing
   ^                         | condition false              |
   |                         v                              | condition false
   |                       normal                           v
   |         keepFiring elapsed or no longer matching     resolving (keepFiring) -- true again --> firing
   +----------------------------------------------- resolved <----+
 special: nodata (no series for N rounds), error (query failed, denied, over limit), both notify as a warning
```

- Transitions are computed once per evaluation by the core. A transition `to firing`, `to resolved`, `to nodata`, `to error` is a **notification event**; `pending` and `resolving` are not.
- Instance count per rule is bounded by `alerting.max_series`. Instances absent for 24 hours are removed (their history stays).
- `acknowledged {by, at, note}` is a flag on a firing instance, not a state and not a mute. It is shown in the UI and in notifications of the group but suppresses nothing.
- `suppressed` (by a silence or a pause) is a computed attribute at dispatch time, never stored as state, so a silence cannot change what evaluation concludes.
- The evaluation of a paused group does not run. Pausing is audited, needs a reason and `until`, and shows on Home (ADR 0009 decision 11, C22).

## 5. History

Insert only table `alert_event` (hash chained like the audit chain for tamper evidence): `{id, tenant, ruleId, ruleVersion, fingerprint, from, to, at, valueClass, valueHash, labelsHash, evalId, silenceIds[], routeId}`. Values and label values are not in the row; they live in a sibling `alert_sample` table `{eventId, value, labels}` that a reader sees only when they hold `query` on the rule's datasource now (S-112): a viewer with `read` on the rule sees the state timeline and times, and a masked value. Retention by C25 (default 90 days `open` and `standard`, 30 `strict`, 14 `hardened`); the sweeper removes expired samples first, events second. Export of history is a read of the same rules, no bulk path around them (X36.2c CI rule: it uses `Filter`).

Audit (the audit store, hash only) separately records every definition and control change (section 11).

## 6. Silences, pauses, acknowledgements (RBAC, S-109)

A **silence** `{id, matchers[], startsAt, endsAt, reason, createdBy, createdAt, ruleIds? }` mutes **notifications** only for instances matching all matchers (label equality, inequality, regex with a length and complexity limit, RE2 semantics). Evaluation, state, history and the UI all continue; a silenced firing instance shows "silenced until T by P: reason".

Rules (enforced in core, tests ALR-S4):
1. **Reason required** (3 to 200 chars, plain text); `endsAt` required and not later than `alerting.silence.max_hours` (C23: 168 h at `open` and `standard`, 24 h `strict`, 4 h `hardened`). No indefinite silence, ever. Extension is a new silence with a new audit row.
2. **Scope within rights**: the silencer needs `write` on every rule the matchers select, evaluated at create (the set of matching rules is computed and stored as the *scope* with a hash) and again live whenever the silence is applied. A silence that selects nothing by rule (labels only, such as `env=prod`) selects the rules the person can `write`; it cannot reach rules they cannot.
3. **Broad silences** (match more than 10 rules, or any matcher that selects across groups of other owners) need `alerts:admin` with step-up (four eyes at `hardened`).
4. **System class** (NOTIFICATIONS 12) cannot be silenced by a rule matcher; only an admin silence of up to 4 h through a separate control, audited as `alerting.system.silence`.
5. **Visible**: Home and the alerting tab show a banner with the count of active silences and the nearest expiry; a silence that expires within 30 minutes appears in the owner's digest; expired silences stay in the list for 30 days.
6. **Agent**: `silence_alert` and `pause_group` are agent write tools. They require a person's approval in the session, fall under the taint rule (R43-03: evidence from telemetry or a page is untrusted and cannot make the agent silence), and are never offered to a service identity.
7. A **pause** of a group is the same RBAC, same maximum, reason and `until` (C22), same audit; the difference is that evaluation stops, so the group shows `paused` on Home and the dead man's switch of the group is not required (the pause is itself visible).
8. **Acknowledge** needs `alerts:write` on the rule and writes a row `alerting.alert.ack`.

## 7. Routing policy (decision 2)

The policy resource `nebula.alerting.policy` (one per tenant, versions kept, `write` is `alerts:admin`) is a small tree:

```ts
export interface RoutingPolicy {
  receivers: { id: string; channel: string; recipients?: string[]; sendResolved: boolean; labelsIncluded: string[] }[];   // channel = core.channel id
  routes: { match: Matcher[]; receiver: string; groupBy: string[]; groupWait: Duration; groupInterval: Duration; repeatInterval: Duration; continue?: boolean }[];
  default: string;                                   // receiver id; required
  escalation?: { after: Duration; to: string }[];     // unacknowledged critical only
}
```

- Routing is a pure function of labels and severity: `route(instance) -> receivers`. First match wins unless `continue`. No code, no templates.
- A receiver references a channel the policy author holds `use` on (checked at save and at each send, so a demoted admin's policy keeps working only if the channel's own approval is valid) and a recipients subset of that channel's allowlist.
- `labelsIncluded` is the list of label keys that may appear in a notification to this receiver; it must be a subset of the label registry's `external` keys when the channel is external, and empty by default (decision 5).
- Grouping: instances of the same rule group, `groupBy` keys and receiver form one notification per window; `groupWait` default 30 s, `groupInterval` 5 min, `repeatInterval` 4 h (`critical` 1 h), minimum 5 min, tightened by C24.
- Escalation never goes to a recipient outside the receiver list; it only changes the receiver after a time without acknowledgement.
- A policy change is audited with a diff, takes effect on the next evaluation round, and a **dry run** shows which existing alert instances would route where, before saving.
- No default policy ships with recipients. Until an admin creates one, the default receiver is "banner only": alerts appear in the UI and on Home, nothing leaves the system (secure default, S-105).

## 8. Anomaly detection (decision 7)

### 8.1 The detector interface

`contributes.detectors` manifest point; contract `engines: { "detector": "^1.0.0" }`:

```jsonc
"contributes": { "detectors": [{
  "id": "nebula.anomaly.seasonal", "title": "Seasonal baseline",
  "engines": { "detector": "^1.0.0" },
  "runtime": { "kind": "builtin" },                    // or { "kind": "wasm", "module": "server/detector.wasm" }
  "params": [{ "key": "sensitivity", "type": "enum", "values": ["low","medium","high"], "default": "medium" }],
  "minHistory": "14d", "step": "1m..1h",
  "limits": { "maxPoints": 50000, "maxMillis": 2000 }
}]}
```

```ts
export interface Detector {
  /** Learn a baseline from history. Pure: no clock, no network, no storage except the returned bytes. */
  fit(history: Float64Array, times: Float64Array, params: DetectorParams): FitResult;       // model bytes <= 256 KiB
  /** Score recent points against a model. */
  score(model: Uint8Array, recent: Float64Array, times: Float64Array, params: DetectorParams): ScoreResult;
}
export interface ScoreResult { score: number[]; expected: number[]; lower: number[]; upper: number[]; anomalous: boolean[]; confidence: number }
```

- A detector sees **numbers and timestamps only**, never labels, query text or tenant ids, and runs in the core worker (built in) or a WASM instance with no imports except math, a fuel limit and a memory cap (`wasmhost` profile `pure`). It has no network, storage, clock or secrets. A malicious or buggy detector can only return wrong scores; wrong scores are bounded by section 8.3 and visible.
- The core owns the model store (`anomaly_model`, tenant and rule scoped, versioned, size and count capped), the training schedule (a core job kind `anomaly.fit`, nightly per rule, bound to the same identity, budgeted) and the evaluation, so detectors are replaceable.
- An anomaly rule evaluates its `source` query like any rule, scores the recent window and fires on `outside_band` with the configured sensitivity. The band is stored with the history sample so the UI can chart it.

### 8.2 The built in detector (X34.5a)

Statistical, no model: a seasonal decomposition with daily and weekly profiles (median per bucket), a robust deviation (median absolute deviation, scaled), a trend by a rolling median, an outlier filter in training (clipped at 5 deviations so one incident does not become the baseline), and a minimum history of 14 days (28 day training window by default; below minimum the rule shows "learning" and never fires). Sensitivity maps to the deviation multiple (low 5, medium 4, high 3). Holidays are handled as a tenant supplied list of dates to exclude from training (optional). Reproducible: same input, same output, tested with fixtures.

### 8.3 Safety of the baseline

- Poisoning: a slow ramp by an attacker teaches the baseline. Limits: a baseline may move at most 10 percent per day relative to the previous model unless a person approves a reset (audited `alerting.anomaly.baseline.reset`); hard thresholds can accompany any anomaly rule (an `and`/`or` of an anomaly and a static condition is a rule pair in one group).
- Bounds: models per tenant (`anomaly.max_models`, 200), model size 256 KiB, fit time 5 s, one fit per rule per night; over budget fits are skipped and shown.
- Cardinality: an anomaly rule is limited to 100 series (`anomaly.max_series`).

### 8.4 AI explanation (optional, S-114)

Only for a **firing** alert, only on a person's request (button "Explain"), only through the X33 gateway (`ctx.ai`, purpose `alert.explain`, declared in the alerting extension's `contributes.aiUse`). The evidence (series summary, band, nearby alerts, the rule's annotation) enters as `AiData` with `source: "telemetry"` or `"datasource"`, `trust: "untrusted"`, class computed by the gateway (ceiling of the datasource, default `internal`); label values are redacted by profile `alert.explain`. The answer is shown only to the requester, stored as an annotation with provenance (model, time, requester), marked "AI generated, not verified", and **never**: changes a state, silences, sends or writes into notification text, or calls write tools. Off by default (`anomaly.ai_explain`), the policy of X33 decides models and budgets.

## 9. Permissions and authorization (X36)

Resource types (registered in the type registry, ADR 0004):

| Type | Actions | Notes |
|---|---|---|
| `nebula.alerting.rule` | `read`, `write`, `delete`, `share` | group is a property of the rule; `write` also needs `query` on the datasources named in the rule at save (R72-05 live at run). "Evaluate now" (preview) is `read` with `query`, rate limited; there is no `execute` action. |
| `nebula.alerting.group` | `read`, `write`, `delete`, `share` | holds the binding; approving and pausing are `write` plus step-up (four eyes at `hardened`), with no extra action, as for `core.job` (decided in X34.2a). |
| `nebula.alerting.silence` | `read`, `write`, `delete` | `write` additionally needs `write` on every selected rule (section 6). |
| `nebula.alerting.policy` | `read`, `write` | `write` is `alerts:admin` only; step-up (four eyes at `hardened`). |
| `core.channel` | `read` (metadata only), `write`, `use`, `delete` | secrets `none` always (never readable, never exported); `use` is needed to route to it or send a test; defined in `docs/NOTIFICATIONS.md` section 9. |

**Who sees a group (X25.p17, server half).** A group or rule is private to its author until shared, except a workspace object: `POST /v1/alerting/groups` and `/rules` accept `shared: true`, which makes an object nobody owns (needs `create_shared`, which the admin role holds and the editor and viewer do not), governed by every administrator like a workspace job or workflow. A rule made without `shared` in a workspace group by a person who holds `create_shared` is a workspace rule too; otherwise it stays the author's own. A group view carries `access` (`mine`, `ownedByMe`, `workspace`: what the caller may do, from the access model, granting nothing) and `hiddenRules` (how many of its rules the caller cannot read). An approval needs reading every rule: a person who cannot gets `403 rules_not_readable` with the count, never the rules. A refusal for a person who may see the object but lacks the action stays `403 forbidden_resource` and carries `details: [{path: "action", issue: "write"}]`. `schedule.canReadJob` and `schedule.canWriteJob` say whether the caller may read (the Jobs page lists it) or change the evaluation job, so a page sends a person to Jobs only when it will show the job. `shared: true` on a rule needs a workspace group (`422` with `details[0].issue = group_not_shared` otherwise: the group is the unit of review, and a workspace rule inside a private group would be readable by other administrators while the group is hidden), a dry run checks the same create right as the real call, and the create audit rows carry `workspace: true|false`. An approval counts only hidden rules it covers (not drafts or denied rules). **Decision (R122-03):** `rules` still lists the ids of rules the caller cannot read, next to `hiddenRules`: the id opens nothing (404 for a rule they cannot read), the pages count "N of its M rules" from `rules.length`, and the `hash` must cover every rule body for the approval to mean what it says; hiding the ids would change those counts for no gain in secrecy. A person without read on a group still gets 404 for it everywhere; nothing here widens that.

Scopes for tokens: `alerts:read`, `alerts:write`, `alerts:silence`, `alerts:admin`, `notify:send` (extensions and workflow steps that send through an existing channel, purpose declared), `notify:provide` (channel providers, implied by `contributes.notifications`, shown at install). Service identities hold none of the alerting or notification scopes (decided in X34.2a: the evaluator is core code and needs only `query` on the datasources; an identity must never read rules, silence, change a policy or send; delivery is a core action of the dispatcher). The scopes are ceilings for tokens on the alerting types (`TypeDef.Ceilings`): `alerts:write` carries `alerts:read`, `alerts:admin` carries the three, `admin` carries all four, `notify:send` is never implied; the consent screen of OAuth never offers them. The roles map: viewer reads, editor writes rules it owns (author rights), admin and an `alerts-admin` custom role manage policy, channels and broad silences. `docs/AUTHORIZATION.md` row X34 is updated in X34.2a to the final type names. Every list read (rules, history, states, Home tiles, search, agent) goes through `Filter` (X36.2c).

**Extensions (X34.2d-3).** `ctx.alerts` (SDK `AlertsApi`) needs the manifest permissions `alerts:read` (`alerts:write` carries it), `alerts:write` (create rules, acknowledge) and `alerts:silence`; `alerts:admin` is not an extension permission. The same permissions guard every `/v1/alerting/*` call made through `ctx.api.fetch` (`alertingPermission` in `packages/sdk/src/host.ts`), on top of the `access:admin` guard for approving a group, the system silence and the routing policy (R94-03: reading the policy or its versions needs `access:admin` too, not `alerts:read`, because it holds channel ids and recipient addresses; the server already refuses a non-administrator). Approving a group needs `access:admin` alone through `ctx.api.fetch` (no `alerts:write`), because it is done by the Access extension, which holds `access:admin` and `alerts:read`. The calls run as the signed-in person; the server checks `read`, `write` and `create` on each rule, group and silence, and a rule created by an extension waits for the approval of its group. The security scan reports `alerts:write` and `alerts:silence` (MAN-PERM-ALERTS, medium). Install dialog texts: `shell/views/logic.ts`.

## 10. Tenancy, secrets, egress

- Every row has a tenant; the tenant comes from the credential or the trigger key only; foreign ids answer exactly as unknown ids; evaluation budgets, queues and rate limits are per tenant with fair scheduling (ADR 0009, S-083).
- Secrets exist only as `core.channel` secret slots (NOTIFICATIONS 8). Rules, policies, silences, history, audit and exports contain none; the secret canary sweep (SCH-S5 style) runs over all alerting tables and logs (ALR-S8).
- Egress happens only in the dispatcher (core) or a declared provider through the guarded dialer. Alerting code itself makes no network calls.

## 11. Audit

Insert only rows through the audit store (S-087 style; definitions and controls are always audited, high volume evaluation rows are summaries):

`alerting.rule.create|update|delete|pause|resume|draft.create|approve|review`, `alerting.group.create|update|delete|bind|pause|resume|pending_review|denied`, `alerting.rule.denied` (author right lost; reason), `alerting.silence.create|expire|delete|denied`, `alerting.alert.ack`, `alerting.policy.update` (with diff hash), `alerting.eval.summary` (hourly per group: rounds, errors, skipped, lag), `alerting.state` (transitions of `critical` only to keep volume down, all others in `alert_event`), `alerting.anomaly.fit|baseline.reset`, `alerting.explain` (requester, model, hash only), `alerting.system.silence`. Notification rows (`notify.*`) are in `docs/NOTIFICATIONS.md` section 10. A failed audit write at `strict` and above fails the operation (ADR 0009 row 15); the evaluation loop keeps the previous state and retries.

## 12. Config keys and levels

| Key | Default | Notes |
|---|---|---|
| `alerting.enabled` | true | admin; disabling pauses all groups (shown, not silent) |
| `alerting.max_rules`, `alerting.max_group_rules`, `alerting.max_series`, `alerting.group_timeout_sec`, `alerting.eval_budget_per_min`, `alerting.error_pause_after` | section 3.3 | tightened by level; loosening needs step-up |
| `alerting.labels` | `[]` (registry, tenant admin) | allowed label keys, enum or pattern, and `external: true` for keys that may be sent outside |
| `alerting.nodata_rounds` | 3 | rounds without data before `nodata` |
| `alerting.silence.max_hours` | C23 | 168 / 168 / 24 / 4 |
| `alerting.history_days` | C25 | 90 / 90 / 30 / 14 |
| `alerting.agent_tools` | true | agent list/silence/pause tools (silence and pause always need approval) |
| `anomaly.enabled`, `anomaly.max_models`, `anomaly.max_series`, `anomaly.ai_explain` | true, 200, 100, false | |
| `scheduler.min_interval_sec` | C19 | alert kind floor 30 s at `open` and `standard` |

Proposed level controls (added to `docs/SECURITY-LEVELS.md` in X34.2): **C23** silence and pause maximum (168 h, 168 h, 24 h, 4 h); **C24** notification rates and third party channels (see NOTIFICATIONS 11); **C25** alert history retention (90, 90, 30, 14 days). The level change impact report (X37) lists silences and pauses longer than the new maximum, which are shortened to it (audited), and channels that become non compliant (disabled `blocked:level`, owners notified).

## 13. The scheduler dead man's switch and alerting health

Alerting exposes `alerting.rounds_total`, `alerting.rounds_failed_total`, `alerting.denied_total`, `alerting.lag_seconds`, `alerting.silences_active`, `alerting.pending_review_groups` as metrics. The **dead man's switch is not a rule**: the core sweeper of ADR 0009 section 12 checks the last completed round per group and the dispatcher's own queue age, and uses the system class (NOTIFICATIONS 12) directly. An optional **heartbeat rule** (an always firing rule that a downstream tool expects) is supported as a normal rule with `condition: always` in X34.3 and is never the only protection.

## 14. User interface (X34.3, summary)

Built (X34.3a): `extensions/alerting` with the tabs Alerts, Rules and Silences (not Policy, Channels or History as a tab: history is a dialog per rule; policy and channels are X34.3b). It holds only `alerts:read`, `alerts:write` and `alerts:silence`, so approving a group, the notification channels and the routing (tab Notifications, X25.p12-03) are done in the Access extension (tab Approvals, session only, step-up where required) and the Alerting page links there.

Tabs in the alerting extension: **Alerts** (current instances, filter, state, silenced marker, ack, history link), **Rules** (groups, editor from a panel or query with a preview that shows the series and the would be state, never sends), **Silences** (create from an alert, with the computed scope shown before saving), **Policy** (routing tree with dry run, admin only), **Channels** (admin, with test notification), **History**. Plain language states, destructive actions confirmed, no raw JSON as the main path, keyboard and screen reader tested. The write flows use dry run then real (ADR 0004 pattern) so the person sees the effect first (scope of a silence, instances a policy change reroutes, rules a hash change pauses).

## 15. Tests

Each test id is a task acceptance item, listed in the security review (section 7g of `SECURITY-DESIGN-REVIEW.md`).

- **ALR-U**: state machine property tests (no transition skips `for`, `keepFiring` never lengthens beyond its bound, resolved only after a clean round), condition reducers, matcher semantics (RE2, complexity cap), label registry validation, routing function determinism, schedule of repeats.
- **ALR-S1** a viewer cannot make a rule notify anyone (no recipient fields accepted; label outside the registry refused). **ALR-S2** author loses `query`: next round `denied`, group `pending_review`, system notice, no data in the message. **ALR-S3** a hash change keeps the old approved version evaluating and the new one waiting. **ALR-S4** silence RBAC: reason, maximum, scope subset, broad needs admin, system class refused, expiry enforced, agent needs approval. **ALR-S5** history values masked for a reader without `query`. **ALR-S6** cost: 51 rules refused, 1,001 series is `error` not truncated, a slow query hits the group budget, a storm of failing queries pauses the rule and raises one notice. **ALR-S7** tenant isolation (rules, states, silences, history across two tenants, identical unknown vs foreign answers). **ALR-S8** secret canary never in rules, history, audit, logs. **ALR-S9** AI explain: injection text in a label does not change any state or call tools; the explanation never appears in a notification; off by default. **ALR-S10** detector isolation: a WASM detector with an import of network or clock fails to load; a detector that loops is killed by fuel; baseline step limit holds under a ramp attack.
- **CH-A** chaos: scheduler provider drops, duplicates and reorders triggers (no double notification by effect key), clock step, dead dispatcher (system class path alerts), database slow.
- **Chaos CH-A** (X34.2e-4, `core/server/alerting/chaos_test.go`, `go test -tags schedulerfault ./core/server/alerting`): death between send and outbox close, duplicate and repeated rounds, death in the middle of a group, overlapping rounds, clock steps, a flapping data source. CH-A4 found that two rounds of one rule could each make the same change; `Observe` now orders the rounds of a rule.
- **Conformance kit** `conformDetector` (determinism, bounds, no side effects, fuel and memory limits, numeric edge cases: NaN, gaps, constant series).

## 16. Non goals for v1

Datasource native rulers as system of record; routing by arbitrary code; user subscribed personal alerts with free recipients (needs its own review); alert text with arbitrary data; PNG snapshots in notifications (same renderer rule as reports, REPORTING 8); inbound webhooks that change alert state (acknowledgement from chat); on call schedules and paging rotations (a later extension on the policy, not core).

## 17. Open questions and recommended defaults

The user decisions (also in ADR 0010 section 5): routing owned by admin policy; declarative channels first, third party off by default; empty recipient allowlists; closed notification content with no labels by default; silence maximums (C23) and the broad silence rule; acknowledge is not a mute; `nodata` after 3 rounds; limits of section 3.3; the binding hash scope; statistical detector first with 14 day minimum history; AI explanation off and never in notification text; history retention (C25); agent tools need approval; system notification channels named by the operator at install; at least once delivery; names to freeze. Questions without a default that the owner may want to answer later: on call schedules and escalation chains beyond the simple form of section 7; whether `critical` alerts may bypass `repeatInterval` limits during an outage (recommended no, digest instead); whether alert history should be exportable (recommended yes through the normal export rules with `query` required).

**Routing labels (R93-01).** Routing and the routing preview look at the rule's own labels, its severity and only those data (series) label keys the rule lists in `routeLabelKeys` (at most 8, lower case key syntax, not `severity`); a rule label wins over a data label of the same key. A data label on any other key never selects a route. A result column or label named `severity` is kept as `series_severity`. Silences match the rule's severity and labels (which win over data labels) and the data labels. Listing a key changes the binding hash, so it needs a new approval.

**Approving needs your own right to use the group's service identity (X25.p18-1, server half).** A group runs as a service identity; approving binds it, so the approver must hold `use` on it. An administrator governs identities but never holds `use` without a grant, so a second administrator who may write the group and read every rule is still refused: `403 forbidden_resource` with `details: [{path:"serviceIdentity", issue:"use"}]`, plus `{path:"serviceIdentityName", issue:<name>}` only when the caller may see the identity (otherwise nothing names it). The same refusal comes from a dry run. It never carries a rule name, a query or the identity's owner, and a person who lacks `use` learns nothing of the identity's purpose or state (an identity they cannot see and one that does not exist answer alike). The group view says so beforehand: `approve: {can, reason, identityName?}` with `reason` one of `read_only`, `identity_use_missing`, `rules_not_readable`, `identity_unusable`, computed in the order ApproveGroup checks (it records no audit row and grants nothing). **How to share an identity:** its owner (or anyone holding `share` on it) calls `PUT /v1/resources/core.serviceidentity/{id}/grants` with `{"kind":"user","principal":"<person>","level":"use"}` (or `kind: group`), through a signed-in session; `GET /v1/resources/core.serviceidentity/{id}/access` lists the grants. `use` cannot be given to everyone or to a workspace object, so "every administrator" means one grant per person or per group; nothing was added or widened. The "Share with every administrator" dialog of a group must say it does not share the identity (UI lane). **X25.p18-5 (Jobs says no jobs yet) is not changed server side:** the count of jobs a caller cannot read is a fact about other people's objects that they cannot infer today, and the group view already says `schedule.canReadJob`; the page words the answer from that, no `hiddenJobs` number was added.

The approval check that the identity can reach the rules' data sources (`identity_cannot_query`) follows the same rule as the use check: it asks `use` of the identity and then reads it internally, so a person who may use an identity but not read it can still approve (X25.p24-edge); nothing else gets read from `use`.

**Who can approve a group that runs as an identity: lending, groups, and what a use holder learns (X25.p27a, R129-02, R129-05).** The use of a service identity is lent by its owner alone: an administrator who was lent it cannot lend it on, cannot put herself or anyone into a group that holds it, and cannot take back the owner's grants (`403 owner_only_grant`). An administrator therefore cannot reach `use` by joining a group; the owner's own addition of a person to such a group is audited with `lendsUseOf`, and use that arrives only through a group leaves a `serviceidentity.use_via_group` audit row each time (the approval and the binding checks of this module go through it). A person who holds `use` but not `read` learns, through approval answers, only that the identity is not an active alert identity and, per rule, whether it holds the `query` scope and the rule's data source; nothing else about the identity (docs/SERVICE-IDENTITIES.md section 4 lists it). Identity provider groups are set by the provider: lend `use` to a local group. A role name is not lendable at all (R131-01): an administrator can bind a role to herself.
