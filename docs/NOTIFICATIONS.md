# Notification channels (design, X34.1)

Status: design, 2026-12-28. Built in X34.2b: channel resource, message pipeline, queue and dispatcher, guarded dialer, redaction sink `notify`, routes and `ctx.notify`. Also built in X34.2c: circuit breaker, storm digests, per recipient limit, system signals. Built in X34.4a: the webhook channel extension `nebula.notify.webhook`. Built in X34.4b: the `smtp` protocol and the email channel extension `nebula.notify.email` (the relay is named by the instance admin and still passes the operator allowlist and the third party switch at create and at every send). Built in X34.4c: the Slack incoming webhook channel extension `nebula.notify.slack`. Built in X34.4d: notices of extension center events (templates `center.*`, link only, `Service.Notice`). Not yet built: other channel type extensions. Decision record: `docs/adr/0010-alerting-and-notifications.md`. Consumers: alerting (`docs/ALERTING.md`), reports (`docs/REPORTING.md` 50), the scheduler's dead man's switch and the security alarms (`docs/SCHEDULER.md` 12, `docs/SECURITY-LEVELS.md`), workflow steps and extensions (`notify:send`). Threats: `docs/SECURITY-DESIGN-REVIEW.md` section 7g (S-105 to S-120); the egress rules are S-024.

## 1. Goal and principle

One core interface through which Nebula tells people and tools something happened. A **channel** is where a message goes (a webhook, an email server, a chat tool). Every channel is a **data egress sink**. Therefore the core, never the channel extension, decides what a message may contain, to whom, how often and through which hosts; the extension supplies only transport and its declared egress statement. A person who can write an alert rule, a report or a workflow step cannot choose a destination.

## 2. Roles

| Role | Does | Does not |
|---|---|---|
| Notification core (`core/server/notify`) | channel resource, message model, templates and escaping, redaction, recipient allowlists, egress policy, rate limits, queue and retries, effect records, audit | know a vendor protocol beyond `http-post` and `smtp` |
| Channel extension (`contributes.notifications`) | declares a channel type: adapter, egress hosts, secret slots, body mapping, limits, config schema | see tenant data other than the rendered message, hold a secret value, call `/v1`, choose recipients |
| Sender (alerting, reports, scheduler, workflows, extensions with `notify:send`) | submits a `NotifyRequest` naming a **receiver or channel it may use**, a closed template and variables | pick a host, send raw markup, attach data it could not read |
| Admin | creates channels (step-up), allowlists recipients and hosts, approves external recipients, reads delivery state | read a secret back |

## 3. Manifest point: `contributes.notifications`

```jsonc
"contributes": {
  "notifications": [{
    "id": "nebula.notify.webhook",                 // channel type id, dotted, unique per tenant (ADR 0002 id rules)
    "title": "Webhook",
    "engines": { "notify": "^1.0.0" },
    "adapter": {
      "kind": "declarative", "protocol": "http-post",     // core implemented: http-post | smtp
      "request": { "method": "POST", "contentType": "application/json",
                   "bodyMap": { "text": "{{summary}}", "title": "{{title}}", "link": "{{link}}", "state": "{{state}}", "severity": "{{severity}}" } },
      "credential": { "slot": "target", "inject": "url" }  // the whole URL is the secret (many chat webhooks carry the token in the URL)
    },
    // or { "kind": "wasm", "module": "server/channel.wasm", "credential": { "slot": "token" } }  (later, X34.4+; credential injection by host)
    "egress": { "hosts": [] },                     // webhook: the tenant names the host in the channel instance, shown and approved at create (see 8)
    "configSchema": { "type": "object", "properties": { "host": { "type": "string" } }, "required": ["host"] },
    "credentialSlots": [{ "slot": "target", "label": "Target URL", "kind": "url" }],
    "format": "text",                              // text | markdown-lite | html-email: the escaping profile (6)
    "limits": { "maxBodyBytes": 16384, "maxPerMinute": 60, "timeoutMs": 5000 },
    "recipients": { "kind": "none" }               // none | address (email) | handle (chat): what a recipient looks like
  }]
}
```

Validated at install: size caps, exact host names (no wildcards, no private ranges, no IP literals), slot names only, `bodyMap` variables from the closed set (6) with no functions, protocol in the core allowlist, id collisions refused, `nebula.` prefix only for first party signed. The install dialog lists the egress hosts (or "the tenant names the host"), the protocol, the data classes it may carry and "third party service" when the host is not operator allowlisted. A channel type with a WASM adapter needs the stronger approval of AI-MODELS 3 (code that sees messages) and is not offered in v1.

**Why declarative first**: the core performs the HTTP or SMTP, so the extension holds no code that sees a message or a secret, and SSRF, redirects, DNS rebinding, header injection and size limits are implemented once, tested once (S-106).

## 4. The channel resource (`core.channel`)

A channel instance is tenant data (the type is extension supplied):

```ts
export interface Channel {
  id: string; name: string;                 // plain text 3 to 80
  type: string;                             // "nebula.notify.webhook"
  config: Record<string, unknown>;          // validated by the type's configSchema, no secrets inside
  egressHost: string;                       // the resolved exact host (webhook) or the SMTP host; shown, approved
  external: boolean;                        // true for a host that is not on the operator's internal list
  recipients: { users: string[]; domains: string[]; external: { address: string; approvedBy: string; until: string }[] };   // allowlists, empty by default. approvedBy is the person who added the address, and is replaced by the reviewer when the channel is reviewed (R202-04); an entry stored before R201-03 keeps an empty approvedBy and is not checked again while unchanged
  state: "active" | "disabled" | "failing" | "blocked" | "pending_review";
  health: { lastOk?: string; lastError?: string; consecutiveFailures: number };
  approvedAt: string; lastReviewedAt: string; version: number; hash: string;
}
```

- Secrets are in the vault by slot, written once by an admin (a dedicated write only route), never returned, never in exports, config diff, audit or logs (`none` on the secret field). Rotation is an audited write; an old value is destroyed.
- Create and update need `write` on `core.channel` and **step-up** (four eyes at `hardened`); the egress host change counts as a new approval. A hash over type, host, recipients allowlist (each outside address with its expiry and approver) and format changes the state to `pending_review` (the channel stops sending until re-approved), so a compromised editor cannot silently redirect traffic.
- Lifetimes follow C14: review at `reviewPeriod(level)`, a channel past it becomes `pending_review`.
- `external: true` (third party egress) is allowed only when the tenant policy `notify.third_party` is on (off by default), the host statement is approved, and the level allows it (C24; refused at `hardened` unless the operator allowlists the host).
- A channel cannot be deleted while a receiver in the routing policy references it (409 with the list); disabling is allowed and audited and shows on Home.

## 5. Message model and interfaces

```ts
export type NotifyClass = "alert" | "report" | "workflow" | "system" | "test";
export interface NotifyMessage {            // closed: the only fields a template or adapter ever sees
  id: string; class: NotifyClass; tenant: string;
  title: string;                            // closed template, from the sender's template id (6)
  summary: string;                          // closed template
  state?: "firing" | "resolved" | "nodata" | "error" | "info";
  severity?: "info" | "warning" | "critical";
  at: string;                               // ISO time
  link: string;                             // absolute link to a Nebula page on the tenant's own origin; nothing else
  count?: number;                           // grouped instances
  items?: { name: string; state: string; value?: string }[];   // at most 20; `value` only when allowed (7)
  labels?: Record<string, string>;          // only keys the receiver includes (ALERTING 7), values redacted
  dedupeKey: string;                        // effect key
}
export interface NotifyRequest {
  template: string;                         // "alert.group", "alert.resolved", "report.ready", "system.scheduler_lag", "test"
  vars: Record<string, string | number>;    // typed against the template's variable schema
  target: { receiver: string } | { channel: string; recipients?: string[] };  // receivers come from the routing policy; direct channel needs `use`
  idempotencyKey: string;
  purpose: string;                          // declared by the sender, audited ("alert.group", "report.delivery")
}
export interface NotifyApi {               // ctx.notify, permission notify:send; server side `notify.Send(ctx, req)`
  channels(): Promise<readonly { id: string; name: string; type: string; external: boolean }[]>;   // only channels the caller may `use`
  send(req: NotifyRequest): Promise<{ id: string; status: "queued" | "refused"; reason?: NotifyRefusal }>;
  status(id: string): Promise<DeliveryStatus>;
}
export type NotifyRefusal = "channel_unknown" | "not_allowed" | "recipient_not_allowed" | "rate" | "disabled" | "policy" | "template_unknown" | "vars_invalid" | "level";
```

Rules: a sender never passes free text. `title` and `summary` always come from a template with typed variables (6). `send` returns `queued` once the message is in the durable queue; delivery is asynchronous. `status` shows `queued | sent | failed | dead | suppressed` with the reason code and the effect key, never a provider response body (7). HTTP surface (spec derived): `GET /v1/notify/channels`, `POST /v1/notify/send` (session or token with `notify:send`), `GET /v1/notify/deliveries/{id}`, admin `/v1/notify/channels` CRUD, `POST /v1/notify/channels/{id}/test` (section 13), all with `x-nebula-authz`, none MCP exposed except `list` and `status` (read only); `send` is an MCP tool only for approval (R43-03).

## 6. Templates and escaping (S-108)

- Templates are shipped by core and by sender extensions as data (`contributes.notifyTemplates`, later; v1 core templates only). A template is plain text with `{{var}}` slots from the sender's declared, typed variable list. No conditionals, loops, functions, includes or partials: there is nothing to execute or to inject a template into.
- The renderer escapes per **format profile** of the channel type: `text` (strip control characters except newline, collapse), `markdown-lite` (escape the markup characters of the target, neutralize mentions such as `@channel`, `@here`, `<!channel>` and links with a scheme other than https; link text is plain), `html-email` (HTML escape every variable; the HTML skeleton is a core constant; no images, no remote content, no inline script or styles from variables), `json` (values are JSON strings built by a serializer, never by concatenation).
- **Email**: subject is plain text, at most 120 characters, CR and LF refused (header injection), the From address and Reply-To are the channel's configured values, never variables; recipients come from the allowlisted set, one message per envelope with no cc or bcc from data; the body is rendered per recipient, no recipient lists in headers of other recipients.
- **Links** are built by core from ids, on the tenant's own origin, never from data. The link opens an authenticated page; opening it changes nothing (GET only); no token or capability is inside the URL in v1 (S-117).
- Variable values are length limited (rule name 80, label value 64, summary 300, whole body per the channel's `maxBodyBytes`), truncated with an ellipsis, never wrapped in markup.
- The test fixture set for each profile carries injection strings (CRLF, `<script>`, markdown link tricks, `@channel`, Unicode bidi controls, zero width characters, very long values) and requires an exact output; every channel extension passes the same set through the conformance kit.

## 7. Redaction and content rules (S-105, S-112)

Order in the pipeline: template render, **content cap**, **redaction**, size limit, then escaping for the target. Never escape before redacting.

1. **Content cap**: variables that carry data (series values, label values, rows) are filled only if the content principal (the alert rule's author, the report's author, ADR 0009 `contentCap`) may read the source now and the receiver's policy allows it. Otherwise the field is omitted and the message keeps its link. A viewer's rule that targets an admin only datasource therefore produces a message with name, state, time and link only.
2. **Labels**: only keys in the receiver's `labelsIncluded` and, for an `external` channel, only keys flagged `external` in the label registry (default none). Values pass the redaction profile.
3. **Redaction profile `notify`** in `core/server/redact` (ADR 0008): the floor rules (credentials, tokens, private keys, JWTs, AWS keys, bearer values, passwords in URLs, the existing agent egress set) always apply and cannot be disabled; field name rules and pattern rules with validators apply to values; the channel's allow list may relax only non floor rules, and only with admin approval recorded on the channel. Redaction runs before the write of the delivery record, so stored copies are already redacted.
4. **What is stored**: the delivery record keeps the template id, a hash of the rendered body, the length, the redaction count and status; the body itself is stored only for `test` messages and system class messages for 7 days (to debug delivery), redacted, and never for alert or report bodies (a hash is enough to prove what was sent, without a second copy of data).
5. **Provider responses** are never stored or returned beyond a status class (2xx, 4xx, 5xx, timeout, refused) and a numeric code. A response body can carry secrets or internal addresses and is a blind SSRF oracle (S-106).
6. **No attachments in v1** (reports use links; REPORTING 6b), no images, no remote content.

## 8. Egress and secrets (S-106, S-107; S-024 rules)

- **Named hosts**: a channel instance names one exact host (or for SMTP one relay host and port). The core resolves and **pins** the address for the connection (resolve, check, connect to the checked IP; rebinding is therefore not possible), refuses private, loopback, link local, metadata and unique local ranges (netguard), IP literals and non standard schemes, allows ports 443 (and for SMTP 465 or 587 with required TLS; port 25 and plain text refused).
- **No redirects** are followed (a 3xx is a failure with that status class), response size capped at 4 KiB read and discarded, request timeout 5 s, connect timeout 2 s, concurrent connections per channel 4.
- **TLS** verified against the system roots (operator may add a CA bundle for an internal relay), no insecure skip; SMTP STARTTLS or implicit TLS required (what a relay sends is capped: 64 KiB per line, 1 MiB per transaction; above the open level an SMTP relay must be on `notify.allowed_hosts`, where an empty list stays "no restriction" for http-post only): only EHLO is sent before TLS, and a relay that does not offer STARTTLS (or strips it) is a permanent `refused`, never a clear text fallback; the login is sent only inside TLS.
- **Credential injection by host**: the secret value is put into the request by the core at send (URL, header or SMTP auth). It never enters a message, a log, an error text, a delivery record or a WASM instance. Errors are mapped to codes (`dns`, `connect`, `tls`, `timeout`, `status_4xx`, `status_5xx`, `refused`) with no raw text.
- **Third party** (`external: true`) is off by default (`notify.third_party`), needs the named host, step-up and the level (C24).
- **Operator host policy**: `notify.allowed_hosts` (operator, config file only, not tenant settable) may restrict channels to a list; `notify.internal_hosts` marks hosts as not external (for a corporate chat server). Both are read at every send, so an operator can cut a tenant off at once.
- **Outbound only**: this design has no inbound endpoint for channels (no chat buttons that change state), so there is no new unauthenticated surface.

## 9. Permissions and authorization

| Subject | Needs |
|---|---|
| list channels (metadata) | `read` on the channel (a sender sees only channels it may `use`) |
| create, edit, rotate secret, change recipients, delete | `write` on `core.channel` plus step-up (four eyes at `hardened`); secrets are write only |
| route a policy receiver to a channel, send a test, use from a workflow or extension | `use` on the channel (never implied by `write` or `admin`, never granted to everyone; like service identities) |
| approve an external recipient or host | **today `write` plus step-up** (the `core.channel` type has no `approve` action yet; a separate one is a BACKLOG follow-up, R201-04). Intended: `approve` on the channel, `alerts:admin` or admin, step-up, with an expiry |
| send through `notify.Send` (token or extension) | scope `notify:send`, `use` on the target channel, template id declared in the sender's manifest (`contributes.notifyUse`: templates, purposes, rate) |
| provide a channel type | `notify:provide` (implied by `contributes.notifications`, shown at install) |

Service identities never hold `notify:send`; delivery from alerting, reports and the scheduler is performed by the dispatcher on behalf of the **job**, with the identity of the policy's channel `use` check done when the policy or report is saved and again at send (live). Cache rules follow ADR 0004 (decision cache keyed by tenant epoch).

## 10. Audit

`notify.channel.create|update|rotate|disable|enable|delete|review|block` (diff hash, never a value), `notify.recipient.add|approve|expire|remove`, `notify.channel.recipient_erased` and `notify.channel.no_recipients` (a removed person left an allowlist; counts only, R149-01), `notify.send` (queued: channel, template, purpose, sender, count of recipients, body hash, dedupe key; aggregated per channel per minute for alert class when above 20 per minute), `notify.delivery` (final status: sent, failed code, dead), `notify.refused` (reason code), `notify.test`, `notify.storm` (digest started and ended), `notify.system` (system class sends, never aggregated), `notify.channel.health` (failing and recovered transitions). Rows carry the body hash only. Failure to write the audit row at `strict` and above makes the send refused with `audit_unavailable` (queued messages wait).

## 11. Limits, storms, levels (S-110)

| Limit | Default (`standard`) | Key |
|---|---|---|
| notifications per tenant per minute | 120 | `notify.rate.tenant_per_min` |
| per channel per minute | 30 (a channel type may lower it) | `notify.rate.channel_per_min` |
| per recipient per hour | 20 messages, per address, counted across channels | `notify.rate.recipient_per_hour` |
| recipients per message | 25 (as reports) | `notify.max_recipients` |
| storm digest threshold | more than 10 messages per group per 5 minutes for one receiver | `notify.storm.threshold` |
| queue length per tenant | 5,000 then new alert class messages merge into the digest | `notify.queue.max` |
| retries | 5 over 30 minutes (1, 2, 5, 10, 12 min with jitter), then `dead` | `notify.retry.max` |
| message and body size | per channel type, at most 16 KiB (email 64 KiB) | |

The **dispatcher** is a core worker: durable queue (SQLite table, claim by lease), fair across tenants (round robin per tenant), per channel concurrency 4, per channel circuit breaker (opens after 5 consecutive failures for 5 minutes, then one probe), exponential backoff with jitter. **Storm control**: above the thresholds, individual messages are replaced by one digest per group and receiver (counts, top 10 names, link) until the rate falls under half the threshold for 5 minutes; the start and end are `notify.storm` audit rows and one `system` notice; a recipient who hits the hourly limit receives one "rate limited" digest per hour, never silence without trace. Limits are per tenant first, so one tenant cannot consume another's share.

Proposed level control **C24** (added to SECURITY-LEVELS in X34.2): tenant rate (240, 120, 60, 30 per minute); third party channels (`open` and `standard` allowed with host statement, `strict` only operator allowlisted hosts, `hardened` operator allowlisted only); attachments never; external recipients (allowed with approval, allowed with approval and 30 day expiry, 7 day expiry, refused).

## 12. System notification class (decision 8, S-097)

For messages whose absence would hide an incident: scheduler lag (dead man's switch), failing notification channel, security level alarm (`security.level.config_lower`), expiring trigger key or credential, audit chain failure, backup failure and similar core signals. Properties:
- Sent by core code directly to the **system receivers** (`notify.system.receivers`, a list of channel ids and recipients chosen by the operator or the site admin at install; none by default means banner plus audit row only, nothing leaves).
- Does not pass the routing policy, rule evaluation, silences, per rule pauses or the scheduler; does not depend on the alerting extension being enabled.
- Cannot be silenced by a rule matcher; an admin may silence a named system signal for at most 4 hours (audited, step-up), and the banner stays.
- Rate limited by signal (one per signal per 15 minutes, repeated daily while the condition persists), bounded template set (core constants), no data values.
- If the system channel itself fails, the failure is a banner on Home, read from the `degraded` flag of the authenticated channel list (per workspace; `/healthz` stays instance wide and never shows one workspace's state, R89-03), not a loop of attempts.

### 12.1 The admin notice inbox (p22-5)

The eight system notices (`audit.chain_broken`, `audit.checkpoint_late`, `audit.row_key_unreadable`, `store.source_unreachable`, `store.version_blocked`, `store.extension_not_loaded`, `store.extension_id_long`, `notify.channel_no_recipients`) used to leave the product only through channels, and a new workspace has none. The `Notice` hook now also writes each one (for administrators, `admins` true) into the inbox table `nt_inbox` of `notify.db`, always, in addition to the channels. The text is the template's with its checked variables: no address, reason or person name; a variable that fails its check writes nothing. A repeat of the same event (same key) is one row. Kept 90 days and at most 500 per workspace. `GET /v1/notices?limit=` (administrators, own workspace) answers `{items: [{id, kind, title, text, link, createdAt, read, resolved}], unread}` newest first, `unread` counting the whole workspace; `POST /v1/notices/{id}/read` marks one (204; another workspace's id is 404). `resolved` is set when the condition ends (the audit log checks sound again). `store.extension_not_loaded` (R171-01) is raised for the workspaces that ran the extension (R172-03; every workspace for the server's own extension directory), once per distinct drop, when the server leaves an extension out at start (the catalog scan, the extension store, the wasm host scan) or a first-party install takes its title; it names the extension id only (the reason is in the server log). `store.extension_id_long` (R177-02b) is raised the same way for an extension that still loads although its id is longer than the 80 characters a new install may have (the cap is `manifest.MaxExtensionIDLen`; the notice shows the first 80 characters). Center notices (`center.*`) stay channel only.

Lifecycle (R157-02..04). A repeat of an open notice is the same row. A repeat after the notice was resolved is a new incident: the row opens again, unread, with the new time. The audit watch resolves `audit.chain_broken` when a check comes back sound and `audit.row_key_unreadable` when the row key reads, from the state of the check and not from a change inside one process, so a stop, repair and restart closes them (first look 2 seconds after start, then every 30 seconds and after each verify). Beyond 500 rows per workspace the trim removes resolved or read rows first (oldest first), then unread ones, and never the newest unread open row of a kind: a flood of one kind (an administrator can make `notify.channel_no_recipients` at will) cannot push out a break notice. Channel messages keep their own idempotency key (`key:channel`): a repeat of an incident is not mailed again.

## 13. Delivery pipeline

```
 NotifyRequest -> authorize sender (scope, `use`, template declared) -> resolve receiver / recipients (allowlists)
   -> silence check (alert class only; not system) -> group and storm control -> render closed template
   -> content cap -> redaction (profile notify) -> size limit -> escape for target format
   -> egress check (operator host policy, channel state, level) -> rate limits -> queue (effect key = dedupe key)
   -> dispatcher: claim -> inject secret -> guarded dial (pinned IP, no redirects) -> status class -> effect record
   -> success, retry with backoff, or dead letter (+ system notice when a critical alert could not be delivered)
```

- **Semantics**: at least once. The effect key is `tenant|channel|dedupeKey`; the queue refuses a second record for the same key, and a duplicate after a crash between send and record is possible and accepted (a duplicate is an annoyance, a loss is an incident). Providers that support idempotency keys get the effect key in a header.
- **Critical alerts that fail on every channel** raise a system class notice (channel failing) and show on Home; a receiver may name a **fallback receiver** used when the first dead letters.
- **Test notification** (`POST /v1/notify/channels/{id}/test`): needs `use` on the channel, goes to the channel's configured test recipient (the person's own address for email if allowlisted, otherwise the channel's fixed target), sends the fixed `test` template with no data, is rate limited (5 per hour per person, 20 per tenant), is audited, and returns the status class only. It cannot be used to probe other hosts or address lists (S-118).
- **Resolved messages** and **repeats** follow the receiver settings (ALERTING 7).

## 14. Conformance kit, mock channel, tests

`@nebula/sdk/testing` gains `conformNotify(channelType)`: manifest validation cases (wildcards, private hosts, unknown variables, protocol), the escaping fixtures for its profile (6), secret never in any observable value (canary), egress canary to an undeclared host fails, redirect not followed, private address and DNS rebinding refused, size and time limits, retry and dedupe behavior against a mock server, idempotency header when supported, tenant isolation of queues. A **mock channel** (`nebula.notify.mock`, test only, shipped as the sample) records messages in memory with the declared egress of loopback test servers allowed only when `NEBULA_TEST_MODE` is set.

Tests: **NTF-U** template parser (no logic accepted), escaping profiles, matcher of recipients, rate limiter and digest arithmetic, retry schedule. **NTF-S1** SSRF and rebinding (loopback, link local, metadata, IPv6 mapped, decimal and octal IP forms, redirect to internal, DNS answering a public then a private address). **NTF-S2** secret canary never in messages, errors, delivery records, audit, logs, exports, a WASM instance. **NTF-S3** injection fixtures per profile, CRLF in subject, `@channel`, bidi controls. **NTF-S4** content cap: viewer's alert produces link only; labels only by registry; redaction floor cannot be relaxed. **NTF-S5** recipients: empty allowlist refuses, external needs approval and expires, per recipient hour limit, no cc or bcc from data. **NTF-S6** storm: 10,000 transitions produce a bounded number of sends and one digest and one system notice, other tenants unaffected. **NTF-S7** system class unaffected by silences and a stopped scheduler, one per signal per 15 minutes. **NTF-S8** channel edit moves to `pending_review` and stops sending. **NTF-S9** level: third party channel at `hardened` refused, level raise disables non compliant channels with notice. **NTF-S10** test notification limits. **CH-N** chaos: provider slow, drops, 5xx, duplicates, crash between send and record, clock step.

## 15. Decisions and open questions

The decisions for the user are in ADR 0010 section 5 (numbers 2 to 5, 9, 15, 17 and 18 concern this document). Open questions with recommended defaults: inbound actions from chat (acknowledge by button) are not in v1 (recommended: later, each its own review, signed per user actions with a live check); personal notification preferences (a person subscribing their own address) are not in v1 (recommended: later through an allowlist of their own verified address); web push and in app inbox as a built in channel type (recommended: yes, an `inapp` channel in X34.6, no egress, the safest first channel and the default receiver after "banner only"); SMS and paging services (recommended: later as declarative `http-post` channels with third party statement); attachments (recommended: never for alerts, links only).
