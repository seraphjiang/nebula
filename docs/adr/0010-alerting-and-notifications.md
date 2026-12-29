# ADR 0010: alerting, anomaly detection and notifications

Status: proposed (backlog X34.1), 2026-12-28. Design only, nothing is built. Details: `docs/ALERTING.md` (rules, evaluation, states, silences, routing, anomaly detectors) and `docs/NOTIFICATIONS.md` (the channel point, the message model, egress, redaction, delivery). Related: ADR 0009 (scheduler and service identities: alerting evaluates on it), ADR 0003 (AI models, the only path for AI explanation), ADR 0004 (authorization), ADR 0005 (levels), ADR 0007 (query engine), ADR 0008 (redaction). Threats: `docs/SECURITY-DESIGN-REVIEW.md` section 7g (S-105 to S-120). The decisions that need the user are in section 5.

## 1. Context

The request (docs/REQUIREMENTS.md, 2026-12-27) is: alerting, anomaly detection and notification as extensions on core interfaces, with permissions, audit, secrets in the vault and egress limits, security reviewed before building (R47-08). Three facts shape the design.

1. Alert evaluation is unattended execution. ADR 0009 already decided who acts (a service identity bound to a job, capped by the rule author's live rights) and how the clock works (core owns policy, an implementation owns only the clock). Alerting must not invent a second runner.
2. A notification is data leaving the system. Every channel is an egress sink (S-024): the person who writes a rule must not be able to choose where data goes, and what goes out must be what the author could read.
3. Silences and pauses hide incidents. They are an attacker's tool as much as an operator's, so they get RBAC, a time limit and an audit row (S-087).

## 2. Decisions

1. **Rules are evaluated by the core scheduler, as job kind `alert.evaluate`, one job per rule group** (ADR 0009 decision 7). The alerting extension owns the rule editor, the states and the history views; the evaluator, the state machine, the store and the dispatcher are core code behind the SDK types, so an extension cannot weaken them. A datasource ruler (a Prometheus or Loki ruler, a CloudWatch alarm) is not the system of record; it may be imported or mirrored later by an adapter extension through the same rule types.
2. **Rule authors never choose recipients.** A rule carries a severity, labels from a tenant defined set and a closed annotation template. Which channel and which people receive a notification is decided only by the routing policy (`nebula.alerting.policy`), a separate resource that an alert admin owns. A viewer's rule cannot become an exfiltration channel.
3. **Evaluation authority is ADR 0009 verbatim**: the rule group is bound to a service identity with purpose `alert`; the effective rights of a run are the identity's, the binder's ceiling and the author's live rights (`contentCap: author`). A rule whose author lost `query` on its datasource evaluates to `denied` and the group goes `pending_review`. The binding hash covers what widens authority (datasource, query text, identity, interval) and not what only changes a threshold, duration or label.
4. **Notification channels are extensions behind one core interface** (`contributes.notifications`, `notify.Send`). The core owns the message model, templates, escaping, redaction, rate limits, retries, effect records, egress policy and audit. A channel extension owns only transport: declarative first (the core implements the wire protocols `http-post` and `smtp` from a declared adapter, the extension holds no code that sees a message), WASM later with credential injection by the host, exactly as for AI providers (AI-MODELS 5.1a).
5. **A channel is data, not an extension install**: a `core.channel` resource (tenant scoped) is an instance of a channel type with its configuration and its secret slots in the vault. Creating one needs step-up (four eyes at `hardened`); using one needs the `use` action; secrets are never readable (`none`).
6. **Alert states live in the core store, history is insert only.** A state transition is the unit that notifies. Silences mute notifications, never evaluation or history. Acknowledgement is a flag, not a mute.
7. **Anomaly detection is a detector interface** (`contributes.detectors`): a pure function from numeric series to a score and an expected band, run in the core worker or a WASM sandbox with no network and no tenant secrets. The built in detector is statistical (seasonal baseline with a robust deviation, no model needed). An AI model may only explain a firing alert, only through the X33 gateway, never decides a state and never writes notification text on its own.
8. **A system notification class exists that nothing but an admin can silence.** The scheduler's dead man's switch, a security level alarm, a failing notification path and an expiring trigger key use it. It does not run on the scheduler and does not pass through rule routing, so a broken scheduler or a mistaken silence cannot hide its own alarm (S-097).
9. **Everything is bounded**: rules per tenant, series per rule, query cost per group, notifications per tenant, per channel and per recipient per minute, with a digest above the threshold and a single incident for the storm. All limits are config keys tightened by level.
10. **Security first order**: scheduler core (X35.2) and service identities (X35.3) exist before the first rule evaluates; until step-up (X32.3) and four eyes (X37.4) exist, channel creation, routing changes and broad silences fail closed above `open`, as delegations do.

## 3. Alternatives considered

| Alternative | Why not |
|---|---|
| Let a datasource ruler (Prometheus, Loki, CloudWatch) own rules and call us for notification | Different semantics and authority per datasource; no single audit and no author rights cap; works for one backend only. Kept as an import adapter later. |
| Rule authors pick the receivers per rule | A viewer who can write a rule could send query results to any webhook (R47-08). Routing by admin owned policy plus labels is the same power with a control point. |
| Every channel is arbitrary extension code that calls its API | The extension would see every message and every secret; SSRF and credential theft land in extension code. Declarative adapters keep that code in the core. |
| Channel credentials in the rule or the extension settings | Secrets would reach rule exports, logs and the browser. `core.channel` secret slots in the vault, injected by host. |
| Silences as a property of the rule | A silence is usually about a symptom (a host, a time window), not a rule; matchers over labels are the proven model. They also need their own RBAC and expiry. |
| Free form notification templates (Go templates, handlebars with logic) | Code execution and markup injection in email and chat. A closed variable set with per channel escaping covers the need. |
| Anomaly detection only through an AI model | Not reproducible, costs money, sends data out, fails offline. Statistics first, AI as an optional explanation. |
| Detector extensions with network access to fetch their own data | A detector would become an exfiltration path with a numeric input. Pure compute only. |

## 4. Consequences

- New core packages (X34.2): `core/server/alerting` (rules, groups, states, history, silences, policy), `core/server/notify` (channels, message model, dispatcher, providers registry). New types: `nebula.alerting.rule`, `nebula.alerting.silence`, `nebula.alerting.policy`, `core.channel`; new scopes `alerts:read`, `alerts:write`, `alerts:silence`, `alerts:admin`, `notify:send`, `notify:provide`; new job kind `alert.evaluate` registered with the scheduler (`contentCap: author`, `audit: summary`).
- The SDK gains `packages/sdk/src/alerting.ts` and `notify.ts` (types, `ctx.alerts`, `ctx.notify`), two manifest points (`contributes.notifications`, `contributes.detectors`) and two conformance targets (`conformNotify`, `conformDetector`).
- ADR 0009 ties change nothing; REPORTING 6b and SCHEDULER 12 already name the interface: `notify.Send(ctx, channel, message)` is this ADR's send.
- Level controls C23 to C25 (silence duration limit, notification rate and third party channels, alert history retention) join `docs/SECURITY-LEVELS.md` in X34.2 (proposed values in `docs/ALERTING.md` section 12).
- Cost: one query batch per group per interval (counted in the tenant's evaluation budget), one authorization decision per run, one effect record per delivery.

## 5. Decisions that need the user

Each has a recommended default that is built unless overruled. Security items first. The full list with the alternatives is repeated in `docs/ALERTING.md` section 17 and `docs/NOTIFICATIONS.md` section 15.

1. **Routing is owned by an admin policy, authors only set severity and labels** (default). Alternative: authors choose receivers per rule (convenient, an exfiltration path).
2. **Channels are core protocols with declarative adapters first** (`http-post`, `smtp`; chat tools as declarative templates over `http-post`); WASM channel code later (default). Alternative: allow extension code channels now (more reach, more risk).
3. **Third party egress (a chat SaaS, a paging service) is off by default**; turning it on needs the channel's egress statement (named hosts) and step-up, and is refused at `hardened` unless the operator allowlists the host. First channels: webhook and email.
4. **Recipients**: both allowlists (internal users, domains) empty by default; external recipients need admin approval with an expiry (same as reports, ADR 0009 decision 8).
5. **What a notification may contain**: closed template (rule name, state, time, link; the numeric value only when the author may read the data); labels are included only for channels whose policy says so and only keys on the tenant's label allowlist; no series text, no query text (default). Alternative: include all labels (useful, labels often hold identifiers).
6. **Silences**: reason required; maximum duration 7 d at `open` and `standard`, 24 h at `strict`, 4 h at `hardened` (C23); matchers must stay within what the silencer may `write`; a silence with no rule matcher or matching more than 10 rules needs an alert admin with step-up; the system class cannot be silenced by anyone but an admin and never for more than 4 h.
7. **Acknowledge** is a flag for people holding `alerts:write` on the rule, not a mute (default). Alternative: ack mutes.
8. **Missing data**: a rule's default is state `nodata` after 3 missed evaluations, notified as a warning (default). Alternative: keep last state (quiet, hides a dead source).
9. **Limits (defaults at `standard`)**: 500 rules per tenant, 50 rules per group, 1,000 series per rule, evaluation interval at least 30 s, notifications 120 per minute per tenant and 30 per minute per channel, digest above 10 per group per 5 minutes, delivery retried 5 times over 30 minutes then dead lettered.
10. **Binding hash scope**: datasource, query, identity, interval (default); threshold, `for`, severity and labels edit without re-approval. Alternative: every edit re-approves (safer, unusable for tuning).
11. **Anomaly detection**: statistical seasonal baseline first (daily and weekly seasonality, 14 days minimum history, 28 day training window, robust deviation), detectors are pure compute with no network (default). Alternatives: external model services as detectors (sends data out), or built in only (no extension point).
12. **AI explanation is off by default**, only for a firing alert on request of a person (never automatically), through the X33 gateway with the class ceiling of the datasource, shown in the UI, never put into a notification (default). Alternative: allow it into notification text under an admin switch.
13. **History retention**: 90 days at `open` and `standard`, 30 at `strict`, 14 at `hardened` (C25); audit keeps hashes longer by its own policy.
14. **Agent tools**: list and read are free; silence, pause and unpause need a person's approval and fall under the taint rule (R43-03); the agent may draft a rule (state `draft`, never active without a person approving the binding) (default). Alternative: no write tools.
15. **System notifications**: admin managed channel list; with none configured, a banner and an audit row only. Default recipients: none (the operator must name them at install). Alternative: email all site admins by default (leaks admin addresses to the mail path nobody configured).
16. **Names to freeze**: `contributes.notifications`, `contributes.detectors`, scopes `alerts:*` and `notify:*`, types `nebula.alerting.*` and `core.channel`, job kind `alert.evaluate`, config prefix `alerting.*`, `notify.*`, `anomaly.*`.
17. **Delivery semantics**: at least once with an effect key per delivery (a duplicate is possible after a crash, a loss is not). Alternative: at most once (silent loss on crash, rejected).
18. **Level controls**: add C23 (silence duration), C24 (notification rates and third party channels), C25 (alert history retention) to SECURITY-LEVELS in X34.2.

## 5a. Decisions taken while building X34.2a (2026-12-28)

The user had not overruled the section 5 defaults, so they are built as written. Where the build had to choose, the choice is recorded here (a different choice needs a change to this list first):

1. Approving and pausing a rule group are `write` plus step-up, not new actions; the engine's type specific actions stay `execute` and `use`. "Evaluate now" is `read` with `query`.
2. The scopes `alerts:read`, `alerts:write`, `alerts:silence`, `alerts:admin` are known token scopes with implications (write carries read, admin carries read, write, silence; `admin` carries all four) and are ceilings only on the alerting types (`authz.TypeDef.Ceilings`); `notify:send` is a known scope that nothing implies. A service identity may hold none of them (ALERTING 9 said it may hold `alerts:read`; the evaluator does not need it). OAuth consent never offers them.
3. `notify:provide` is a manifest permission an extension must declare to contribute `contributes.notifications` (shown at install, like `viz:render`); `notify:send` is a manifest permission for extensions that send through an existing channel. Detectors need no permission.
4. Channel types are declarative in this version: the manifest validator refuses `adapter.kind: wasm`. Detectors may be `wasm` (pure compute) or `builtin` for ids starting with `nebula.`.
5. The routing policy is `Everyone: none` and admin only; rules, groups and silences are shared `read` with everyone only by a grant.
6. OpenAPI routes and `ctx.alerts` / `ctx.notify` host bindings are not in 2a: they arrive with the services (X34.2b, X34.2d) so the contract check and the route handlers land together.

## 5b. Decisions taken while building X34.2b (2026-12-28)

1. Step-up is read from config `serviceidentity.level` until the level service exists: none at open, step-up at standard and strict (refused while none exists), four eyes at hardened (501).
2. `notify:send` is required to send, also for sessions; it is never implied by admin. The creator of a channel holds `use`; write and admin never imply it. A `notify:send` token may `use` a granted channel (ceiling on the channel type).
3. A `failing` channel still delivers; the circuit breaker is 2c.
4. Delivery bodies are kept 7 days for classes `test` and `system` only; provider responses are never kept.
5. The channel's `host` is a field of the channel; a config schema key named `host` is skipped. New config key `notify.link_origin` (https origin) builds links.
6. The egress check runs at create, at update and again at every delivery attempt (R85-03).
7. Receivers are refused with `policy` and `ctx.alerts` is not built until 2d; smtp answers 501 until 4b.

## 5c. Decisions taken while building X34.2c (2026-12-28)

1. The circuit breaker has no state of its own: it is derived from the channel health row (consecutive failures, time of the last one), plus one in-memory probe marker per channel.
2. A storm is counted per alert rule and channel (the rule is the alert group). Merged messages are not queued and use no rate limit; the digest is the `alert.group` template with the count. Top 10 names are not carried because the closed template has no field for them.
3. Two closed system templates were added: `system.storm` and `system.rate_limited`.
4. `Signal` takes a signal name; the rate is one per name per 15 minutes. Repeating daily while a condition persists is the caller's job (scheduler lag and others).
5. A refused message to a rate limited address is refused with `rate`; the notice is queued once per address and hour.

## 5d. Decisions taken while building X34.2d-1 (2026-12-28)

- Alerting operations use the scopes read and write; the alerts:* scopes become usable by tokens with `ctx.alerts` (2d-3).
- Approving a group is session only, needs step-up (four eyes at hardened), the right to use the identity and query on each rule's datasource, and the hash the caller saw.
- A new rule is pending until its group is approved; changing a group's identity or interval keeps the approved body evaluating while the change waits for review.
- Instance labels and history values are masked for a reader without `query` on the rule's datasource; a rule with more series than the limit is one error state, never a truncated result.

## 5e. Decisions taken while building X34.2d-2 (2026-12-29)

- A silence stores the rules it reaches (its scope) and a hash of them when it is made; a rule created later is not covered. The silencer's rights are read again each time the silence applies: a person who is gone, demoted or no longer an alert administrator (for a broad silence) mutes nothing.
- A broad silence (no positive anchor, or more than ten rules) is made by an alert administrator with step-up and reaches the selected rules of every owner; a narrower one reaches only rules the person may write, and naming one they may not looks like naming one that does not exist.
- The system silence is its own control (session, administrator, step-up, at most four hours at every level, `alerting.system.silence`); a rule silence never reaches the system class.
- The routing policy and the system silence use the `admin` scope and need a session; a rule author never reads the policy. Receivers are used by core senders only (`SendCore`); a person's `Send` still names a channel it may `use`. A receiver without a channel is banner only (status `banner`, nothing leaves).
- An error or series-cap round never steps the other instances of a rule (pass 90): unknown is not no data. Saved query rules are refused until the evaluator can resolve them.

## 6. Tasks, sizes and order

Sizes S under 1 day, M 1 to 3, L 3 to 7. Full text in `docs/BACKLOG.md` (X34.2 to X34.6). Every task carries the definition of done of `docs/TESTING-SECURITY.md` section 1.

| Id | Size | Needs |
|---|---|---|
| X34.2a SDK types and manifest points, `notify` and `alerting` OpenAPI, scopes, authz types and matrix | M | X36.3a, X35.3 |
| X34.2b notify core: channel resource, vault slots, message model, templates and escaping, redaction profile `notify`, egress via guarded dialer, effect records | L | 2a, X35.3 |
| X34.2c dispatcher: queue, retry, dedupe, rate limits, storm digest, system class, channel health | M | 2b |
| X34.2d alerting core: rule and group store, state machine, history, silences, policy router | L | 2a |
| X34.2e job kind `alert.evaluate` (rule groups, query batch, contentCap, nodata and error handling, cost limits) | M | 2d, X35.2c |
| X34.2f conformance kits (`conformNotify`, `conformDetector`), mock channel, chaos tests (ALR-S, NTF-S) | M | 2b, 2d |
| X34.3a rules and groups UI (from a panel or query), states, history | L | 2e, X35.4b |
| X34.3b silences and pauses UI, policy editor, channel admin, test notification | M | 3a, 2c |
| X34.4a webhook channel extension (`http-post`) | S | 2b |
| X34.4b email (SMTP) channel extension | M | 2b |
| X34.4c one chat tool channel (declarative over `http-post`) | S | 4a |
| X34.5a detector interface, built in seasonal baseline, anomaly rule type | L | 2e |
| X34.5b anomaly UI (band chart, sensitivity, preview) and tuning | M | 5a, 3a |
| X34.5c AI explanation of a firing alert through the gateway | S | 5a, X33.3 |
| X34.6a Home and Dashboards alert state | S | 3a |
| X34.6b agent tools | S | 2d |
| X34.6c Help, tour, sample alerts in the sample data extension | S | 3b |

Order: 2a; 2b and 2d in parallel; 2c and 2e; 2f gates the merge of 2c and 2e; 4a (webhook is the first end to end channel) with 3a; 3b; 4b; 5a; 4c, 5b, 5c, 6a to 6c. Rough total: 3 L, 8 M, 7 S.
