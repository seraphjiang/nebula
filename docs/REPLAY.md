# Journey telemetry and replay (design, X33.1)

Status: phase P1 (journey telemetry: sections 2 to 4, no replay, no AI) is built (X33.2). Replay (sections 5 to 8) is still design only. As built in P1: `core/server/journey` (ingest, redaction, per tenant store), SDK `ctx.journey` (`packages/sdk/src/journey.ts`), `shell/journey/`, the Traces, Explorer, Metrics, Dashboards and Extensions admin steps; notes in section 12. Decision record: `docs/adr/0003-replay-journey-telemetry-ai-models.md`. The AI side (model extension, root cause analysis) is in `docs/AI-MODELS.md`. Security findings S-022 to S-030 are in `docs/SECURITY-DESIGN-REVIEW.md` section 7a.

## 1. Vocabulary

| Word | Meaning |
|---|---|
| Journey | One person's goal-bounded sequence in the app, for example "find the slow checkout trace". One OpenTelemetry trace. Ends on idle (5 minutes), tab close, sign out or an explicit `end()`. |
| Step | One user action and its result: a span `nebula.step` (child of the journey root span). |
| Expectation | What the code that handled the action said should happen, declared before the action's effect: route reached, element shown, count shown, request status. |
| Observation | What happened, measured after settle: the actual route, element, status, error. |
| Outcome | `ok`, `mismatch` (expected and observed differ), `error`, `timeout`, `cancelled`, `skipped`. |
| Replay | Re-presenting a recorded journey: Level 0 as data, Level 1 as a re-enactment in the stage (sections 5 to 8). |

## 2. The convention: `nebula.journey` version 1

### 2.1 Shape on OpenTelemetry

- **Journey root span** `nebula.journey` (kind `INTERNAL`). One per journey. Attributes in 2.2.
- **Step span** `nebula.step`, child of the root, one per user action; its `traceparent` is what the shell sends on every API call made while the step is open, so server request spans are children of the step span (this is the correlation to existing server traces, 3.2).
- **Events on a step span** (OTel span events) for small facts: `nebula.expect` (the expectation when it is declared after the span started), `nebula.observe`, `exception` (OTel standard, message truncated and redacted), `nebula.note` (an allowlisted code, not free text).
- **Log records** (OTel Logs) with `trace_id` and `span_id` of the step, event name `nebula.journey.log`, for things that are not a step: page load finished, extension failed to load, shell notice shown. Same attribute namespace, severity set, body is a short fixed code string (`route.loaded`), never free text.
- A journey records **at most one root, N steps, no nested steps** in v1 (a flat list keeps replay simple). A step that is a consequence of another (a redirect) is marked `nebula.step.cause = <step index>` instead of nesting.

### 2.2 Attributes (all under `nebula.*`; `ver` = version introduced)

Journey root span:

| Attribute | Type | Meaning |
|---|---|---|
| `nebula.schema.version` | string `"1"` | convention version; required on root and steps |
| `nebula.journey.id` | string (ULID) | stable id, also in the trace state |
| `nebula.journey.name` | string, enum or registered code | optional goal code, for example `explorer.find-error`; never free text |
| `nebula.journey.start.route` | string | route template where it began |
| `nebula.session.id` | string (random per tab, not the auth session) | correlation to the page load; never derived from a cookie or token |
| `nebula.app.version` | string | shell version and build id (`nebula.shell.version`) |
| `nebula.mode` | `local` or `server` | which telemetry mode produced it |
| `nebula.actor.kind` | `user`, `automation`, `agent` | who drove the steps (the `window.nebula` automation API counts as `automation`; agent runs as `agent`) |
| `nebula.viewport` | string `WxH` bucketed to 100 px | for replay layout only |
| `nebula.locale`, `nebula.theme` | string | replay fidelity |

Step span:

| Attribute | Type | Meaning |
|---|---|---|
| `nebula.step.index` | int | 0 based, strictly increasing |
| `nebula.step.cause` | int | optional, index of the step that caused this one |
| `nebula.route` | string | route **template** (`/traces/:id`), never the concrete path |
| `nebula.route.params` | map of name to value | **only allowlisted** path and query parameters (2.4); other names appear in `nebula.route.params.dropped` (list of names) |
| `nebula.route.query_keys` | string list | names of all query parameters present, values excluded |
| `nebula.ext.id`, `nebula.ext.version` | string | extension that owns the page or action (the revision a replay must load) |
| `nebula.action.kind` | enum | `navigate`, `click`, `select`, `toggle`, `input`, `submit`, `key`, `command`, `dialog`, `scroll-to`, `load` |
| `nebula.action.target` | string | stable target id: `data-testid`, or `role:name` of the control from the accessible name (a registered label code, not user text), or the command id `ext.nebula.trace.search` |
| `nebula.action.value.class` | enum | `none`, `enum`, `number`, `redacted`; the value itself only for `enum` and bounded `number` via the allowlist |
| `nebula.action.value` | string | allowlisted only |
| `nebula.action.input.length` | int | for `input`: length bucket, not the text |
| `nebula.replay.class` | enum `read`, `write`, `destructive`, `unknown` | **hint** from the emitter; replay recomputes it server side (6.3) |
| `nebula.expected.kind` | enum | `route`, `element`, `text-code`, `count`, `request`, `state` |
| `nebula.expected.target` | string | what it refers to (route template, test id, operationId) |
| `nebula.expected.value` | string/number | allowlisted only (a status code, a route template, a count bucket) |
| `nebula.expected.within_ms` | int | settle budget, default 3000 |
| `nebula.observed.kind`, `.target`, `.value` | as expected | measured after settle |
| `nebula.observed.duration_ms` | int | action to settle |
| `nebula.outcome` | enum | see vocabulary |
| `nebula.error.code` | string | a registered code (`api.403`, `ext.load_failed`), never a message |
| `nebula.source` | string | **set by the server**: `shell`, `ext:<id>@<ver>`, `automation`; ignored if sent |
| `nebula.tenant` | string | **set by the server**, and only when `telemetry.no_tenant` is off, same rule as server spans |

Standard attributes reused: `exception.type` (code only), `http.request.method` and `http.response.status_code` and `http.route` on the server request spans, `session.id` is **not** used (it would suggest the auth session).

Attributes not on this list are dropped by the redactor. New attributes need a schema version bump (minor additions allowed inside v1 if optional: `1.1` etc., the `version` string is `major.minor`).

### 2.3 JSON Schema (the ingest contract; `api/openapi.yaml` embeds it, X33.2a)

The wire format for `POST /v1/journeys` is a compact JSON batch, not raw OTLP, so the server can validate strictly; the server converts to OTLP spans and logs for export.

```json
{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "https://nebula.invalid/schema/journey.v1.json",
  "title": "nebula.journey batch v1",
  "type": "object",
  "additionalProperties": false,
  "required": ["schema", "journey", "steps"],
  "properties": {
    "schema": { "const": "1" },
    "journey": {
      "type": "object", "additionalProperties": false,
      "required": ["id", "startedAt", "session"],
      "properties": {
        "id": { "type": "string", "pattern": "^[0-9A-HJKMNP-TV-Z]{26}$" },
        "name": { "type": "string", "pattern": "^[a-z0-9.-]{1,64}$" },
        "startedAt": { "type": "string", "format": "date-time" },
        "endedAt": { "type": "string", "format": "date-time" },
        "session": { "type": "string", "pattern": "^[A-Za-z0-9_-]{16,32}$" },
        "app": { "type": "string", "maxLength": 40 },
        "actor": { "enum": ["user", "automation", "agent"] },
        "viewport": { "type": "string", "pattern": "^[0-9]{3,4}x[0-9]{3,4}$" },
        "locale": { "type": "string", "maxLength": 16 },
        "theme": { "type": "string", "maxLength": 24 },
        "traceId": { "type": "string", "pattern": "^[0-9a-f]{32}$" }
      }
    },
    "steps": {
      "type": "array", "maxItems": 200,
      "items": { "$ref": "#/$defs/step" }
    },
    "logs": {
      "type": "array", "maxItems": 100,
      "items": {
        "type": "object", "additionalProperties": false, "required": ["at", "code"],
        "properties": {
          "at": { "type": "string", "format": "date-time" },
          "step": { "type": "integer", "minimum": 0 },
          "severity": { "enum": ["debug", "info", "warn", "error"] },
          "code": { "type": "string", "pattern": "^[a-z0-9._-]{1,64}$" }
        }
      }
    }
  },
  "$defs": {
    "scalar": { "type": ["string", "number", "boolean"], "maxLength": 256 },
    "expect": {
      "type": "object", "additionalProperties": false, "required": ["kind"],
      "properties": {
        "kind": { "enum": ["route", "element", "text-code", "count", "request", "state"] },
        "target": { "type": "string", "maxLength": 128 },
        "value": { "$ref": "#/$defs/scalar" },
        "withinMs": { "type": "integer", "minimum": 0, "maximum": 60000 }
      }
    },
    "step": {
      "type": "object", "additionalProperties": false,
      "required": ["index", "spanId", "at", "route", "action", "outcome"],
      "properties": {
        "index": { "type": "integer", "minimum": 0 },
        "spanId": { "type": "string", "pattern": "^[0-9a-f]{16}$" },
        "at": { "type": "string", "format": "date-time" },
        "durationMs": { "type": "integer", "minimum": 0 },
        "cause": { "type": "integer", "minimum": 0 },
        "route": { "type": "string", "pattern": "^/[A-Za-z0-9/:_.-]{0,127}$" },
        "params": { "type": "object", "maxProperties": 8, "additionalProperties": { "$ref": "#/$defs/scalar" } },
        "paramsDropped": { "type": "array", "maxItems": 16, "items": { "type": "string", "maxLength": 40 } },
        "queryKeys": { "type": "array", "maxItems": 16, "items": { "type": "string", "maxLength": 40 } },
        "ext": { "type": "object", "additionalProperties": false, "required": ["id", "version"],
                 "properties": { "id": { "type": "string", "maxLength": 80 }, "version": { "type": "string", "maxLength": 40 } } },
        "action": {
          "type": "object", "additionalProperties": false, "required": ["kind", "target"],
          "properties": {
            "kind": { "enum": ["navigate","click","select","toggle","input","submit","key","command","dialog","scroll-to","load"] },
            "target": { "type": "string", "maxLength": 128 },
            "valueClass": { "enum": ["none", "enum", "number", "redacted"] },
            "value": { "$ref": "#/$defs/scalar" },
            "inputLength": { "type": "integer", "minimum": 0 },
            "classHint": { "enum": ["read", "write", "destructive", "unknown"] }
          }
        },
        "expected": { "$ref": "#/$defs/expect" },
        "observed": { "$ref": "#/$defs/expect" },
        "outcome": { "enum": ["ok", "mismatch", "error", "timeout", "cancelled", "skipped"] },
        "errorCode": { "type": "string", "pattern": "^[a-z0-9._-]{1,48}$" }
      }
    }
  }
}
```

Hard limits (also enforced server side, section 4.3): batch at most 64 KB after JSON encoding, 200 steps, 100 logs, every string at most 256 bytes. The schema has no field for bodies, headers, query text, cookie, token, free text or user agent. `nebula.source`, tenant, principal and ingest time are not in the payload: the server adds them.

### 2.4 The per field allowlist (redaction by default deny)

A value of a URL parameter, an action target value, or an observed/expected value is recorded **only** if its owner registered it:

```ts
// in a route registration or ctx.journey.registerFields (SDK), data only
ctx.journey.fields({
  "/traces/:id":  { id: { class: "id-hash" }, ds: { class: "enum", values: ["opensearch", "clickhouse"] } },
  "/explorer":    { range: { class: "enum", values: ["15m", "1h", "24h", "7d"] }, limit: { class: "number", max: 1000 } },
});
```

| Class | Recorded as | Notes |
|---|---|---|
| `enum` | the value if it is in the declared `values`, else `redacted` | the safe default for choices |
| `number` | the value if within `[min, max]` (bounded), else a bucket | counts, limits |
| `id-hash` | `HMAC(tenant key, value)` truncated to 12 hex, **computed on the server** (the browser sends `redacted` and the id class; for replay the id is then not recoverable by design) | lets you see "same trace opened twice" without the id; replay of this step renders the page with a placeholder id |
| `public` | the value as is, 64 bytes max | only for values that are public by construction (a route name); needs a reviewer note in the registration; the scanner flags `public` on names like `q`, `query`, `token`, `email` |

Anything not registered: name goes to `paramsDropped` and the value is never read into the event. Banned by name regardless of registration (a built-in deny list, case insensitive, also applied server side): `token`, `access_token`, `id_token`, `code`, `state`, `secret`, `password`, `pass`, `key`, `apikey`, `auth`, `session`, `cookie`, `sig`, `signature`, `jwt`, `bearer`, `authorization`. Banned by value pattern: anything matching the secret detectors that the page capture already uses (bearer tokens, JWT shape, `AKIA...`, long hex or base64 runs over 32 chars, email shape unless class `public` and owner note, credit card Luhn). Query text (PPL, SQL, PromQL), search text, filter text values, dashboards titles, datasource names, and every response or request body are never fields.

The fragment (`#...`) of a URL is never read (the shell's `#token=` development flow lives there).

### 2.5 Examples

A person opens Trace, filters slow traces, opens one; the expected result matches except one step.

```json
{
  "schema": "1",
  "journey": { "id": "01JH8Q0T3M8E9K4Z7X5N2B1C6D", "name": "trace.find-slow", "startedAt": "2026-12-27T09:12:03Z",
               "session": "pQ3xT9aLm2vB7cRk", "app": "nebula-shell@0.9.4", "actor": "user", "viewport": "1400x900",
               "locale": "en", "theme": "light", "traceId": "4bf92f3577b34da6a3ce929d0e0e4736" },
  "steps": [
    { "index": 0, "spanId": "00f067aa0ba902b7", "at": "2026-12-27T09:12:03Z", "durationMs": 412,
      "route": "/traces", "params": {}, "queryKeys": [], "ext": { "id": "nebula.trace", "version": "1.4.0" },
      "action": { "kind": "navigate", "target": "nav:traces", "valueClass": "none", "classHint": "read" },
      "expected": { "kind": "element", "target": "trace-list", "withinMs": 3000 },
      "observed": { "kind": "element", "target": "trace-list" }, "outcome": "ok" },
    { "index": 1, "spanId": "b7ad6b7169203331", "at": "2026-12-27T09:12:09Z", "durationMs": 640,
      "route": "/traces", "params": { "service": "checkout" }, "paramsDropped": [], "queryKeys": ["service", "min"],
      "ext": { "id": "nebula.trace", "version": "1.4.0" },
      "action": { "kind": "input", "target": "f-service", "valueClass": "redacted", "inputLength": 8, "classHint": "read" },
      "expected": { "kind": "count", "target": "trace-rows", "value": "1-100" },
      "observed": { "kind": "count", "target": "trace-rows", "value": "0" }, "outcome": "mismatch" },
    { "index": 2, "spanId": "e457b5a2e4d86bd1", "at": "2026-12-27T09:12:15Z",
      "route": "/traces/:id", "params": { "id": "9c1f2ab04d7e" }, "paramsDropped": ["ds"],
      "ext": { "id": "nebula.trace", "version": "1.4.0" },
      "action": { "kind": "click", "target": "row:trace-open", "valueClass": "none", "classHint": "read" },
      "expected": { "kind": "route", "target": "/traces/:id" },
      "observed": { "kind": "route", "target": "/traces/:id" }, "outcome": "ok" }
  ],
  "logs": [ { "at": "2026-12-27T09:12:09Z", "step": 1, "severity": "warn", "code": "trace.search.empty" } ]
}
```

(The field `service` above is allowlisted as `enum` only when the datasource's service list is a known registry; in the default registration it would be `redacted` and appear in `paramsDropped`. The example shows the allowlisted case.)

How it maps to OTel: the batch becomes one trace `4bf9...4736` with root span `nebula.journey` and three child spans `nebula.step` carrying the attributes of 2.2 (`nebula.step.index`, `nebula.route`, `nebula.route.params.service`, `nebula.action.kind`, `nebula.expected.kind` ...); the log row becomes a log record with the same trace id and step 1's span id.

### 2.6 Where the emitter lives (SDK)

```ts
// @nebula/sdk (permission: none for the shell; "journey:emit" for extensions, auto-granted to first party)
interface JourneyApi {
  /** Record that a user action starts; returns a step handle. Sets the traceparent used by ctx.api.fetch until the step ends. */
  step(a: { kind: ActionKind; target: string; value?: FieldValue; expect?: Expectation; classHint?: ReplayClass }): JourneyStep;
  fields(spec: FieldSpec): Disposable;   // 2.4
  /** Pure helper: wrap a command so each run is a step */
  trackCommand<T extends (...a: any[]) => any>(id: string, fn: T, expect?: Expectation): T;
  readonly mode: "off" | "local" | "server";   // so extensions skip work
}
interface JourneyStep { expect(e: Expectation): void; observe(o: Observation): void; end(outcome?: Outcome, errorCode?: string): void; }
```

The shell auto emits for routes and the command registry; an extension adds steps only for domain actions the shell cannot see. In `off` mode every method is a cheap no op. An extension's emitted steps are stamped `ext:<id>@<ver>` by the server (by the bridge's `via` once X32.2 exists; until then the shell stamps them in the realm, which a hostile in-realm extension can forge: S-022).

## 3. Relation to logs and to existing traces

### 3.1 Logs

Logs of the application (OTel logs about servers) are not changed. Journey log records carry `trace_id` and `span_id` of the step, so any log store that indexes those can join them with server logs of the same trace. Journey logs use `event.name = nebula.journey.log` and fixed codes. Nothing in a journey log has a message body from user text.

### 3.2 Existing server traces

The shell already sends `traceparent` on API calls (`docs/DEVTOOLS.md`). With journeys, the trace id is the **journey trace id** and the parent span id is the **open step's span id** (the step is the parent of those calls). Consequences:

- One trace query returns the user's step, the server request spans it caused, and database/connector child spans; the existing `nebula.trace` waterfall shows them without change (the step spans are ordinary spans with attributes).
- When no step is open (background polling), the shell uses a root `nebula.background` step per tab (not recorded as a journey step) so unrelated calls do not attach to a wrong step.
- A server not running with `--telemetry` ignores the header: nothing breaks.
- The server never trusts the incoming trace id for anything but correlation (S-022: forgeable by any caller). Authorisation never depends on a trace id.
- The OTLP export writes journey spans with `service.name = nebula-web` (the shell) distinct from `nebula` (the server), `telemetry.sdk.name = nebula.journey`.

### 3.3 Page load correlation

`nebula.session.id` is created per tab at boot and put on every journey and on the one `load` step of the first route; a journey that continues across a reload has the same session id and a new journey id linked with `nebula.journey.continues`. A page trace of the shell boot (devtools "Performance") may reference the first step through a span link; not required in v1.

## 4. Nebula emits it for itself: the worked example

### 4.1 What the shell emits automatically

| Event | Step action | Expectation | Mode |
|---|---|---|---|
| Route change (`navigate`) | `navigate`, target `nav:<id>` or `link` | `route` = the template and `element` the page's registered ready test id; settled when the page publishes ready | `local` and `server` |
| Command run (palette, button, API automation) | `command`, target the command id | the command's declared `expect` if any, else `state` with observed `ok` or the error code | both |
| Dialog open or confirm (approve extension, delete) | `dialog`, target dialog id | `state` = confirmed or cancelled (no field values) | both |
| Client error captured | step outcome `error`, `nebula.error.code` | none | both |
| Extension load failure | log `ext.load_failed` with `nebula.ext.id` | | both |
| Sign in, sign out | `command` `auth.signin`/`auth.signout`, no params; ends the journey on sign out | | both |

### 4.2 What first-party extensions add

| Extension | Steps it emits (target ids are the existing `data-testid`s) | Expectations |
|---|---|---|
| Explorer | `run-query` (class `read`, value class `redacted`, input length only; **the query text is never recorded**), `set-range` (enum), `open-trace-link` | count bucket of rows, or `error` code |
| Metrics | `set-range`, `pick-template` (enum of template ids), `group-by` (enum) | element `chart` drawn |
| Trace | `search`, `filter` (service `redacted` unless registry known), `open-trace`, `select-span` | the example in 2.5 |
| Dashboards | `open-dashboard` (`id-hash`), `edit-panel` (class `write`), `save-dashboard` (class `write`, expected `request` status 200) | element toast saved |
| Extensions admin | `install` (`destructive`), `approve` (`destructive`), `disable` (`write`) | status, with `x-nebula-step-up` noted as expected state `step-up-required` |
| Search, Help | `search` (redacted), `open-topic` (enum of topic ids) | element result list |

These are the fixture set for the replay e2e (X33.4) and demonstrate classes: `read`, `write`, `destructive`.

### 4.3 Mode, redaction and tenant rules

- **Mode** `telemetry.journey.mode` (new config key, X33.2a): `off` is the default whenever `server.dev` is false; `local` is the default in `--dev` and test mode; `server` is explicit. A tenant may tighten (`server` -> `local` -> `off`) never loosen. Hot. The shell reads it from `/v1/boot`. `local` data never leaves the browser tab (a ring of 20 journeys and 2000 steps in memory; the optional `sessionStorage` copy is not used). In `local` the devtools "Journeys" panel (X33.2e) lists them.
- **Visible indicator and pause**: in `server` mode the shell footer shows "Activity recording on" with a Pause control per person (stored as a per user preference, honoured in the shell before emitting, also by the server which drops a batch from a paused person). Tenant admins decide the default; a person may always pause.
- **Who is recorded**: `actor.kind` `user` journeys of a signed in person; agent and automation journeys are recorded with their own actor kind (useful for the agent's own audit). Anonymous pages (login) are never recorded.
- **Redaction layers**: (1) the emitter drops everything not allowlisted (2.4); (2) the ingest re-validates against the schema, applies the banned name and value pattern lists, truncates strings, caps counts, and drops a field (not the batch) on violation, counting `journey.dropped_fields`; (3) the OTLP converter only ever sees stored, validated rows.
- **Tenant scoping**: every row has the tenant from the credential (`tenant.PrincipalFrom`), never from the payload; reads are tenant filtered at the store; the replay token is tenant bound; OTLP export adds `nebula.tenant` unless `telemetry.no_tenant`. A cross tenant read test is part of X33.2.
- **Retention**: `telemetry.journey.retention` default 7 days (`server` mode), max 30; a janitor deletes rows; deleting a person's journeys is an admin API (`DELETE /v1/journeys?user=`), also run on user deletion. Exported OTLP data is the operator's collector's retention.
- **Size budget**: a step is about 400 bytes on the wire. Targets: at most 60 steps/min/tab, batches flushed every 5 s or at 32 steps or on `pagehide` via `sendBeacon` (same endpoint), 64 KB per batch, 1 batch per 2 s per principal, 200 steps per journey, 500 KB per journey stored, 100 MB per tenant (oldest dropped first, counted). Ingest p95 under 5 ms, no extra request on the user's path (background, drop on failure). Shell cost: under 2 KB gzip of code for the emitter, lazy chunk for the devtools panel. These go to `docs/PERF.md` budgets in X33.2.
- **Sampling**: `telemetry.journey.sample` (0 to 1, default 1 for `local`, 0.25 for `server` in production, decided at journey start, errors always kept via a tail buffer of the last 20 steps).

## 5. What a replay is

Two different things (the user's phrase "replay" covers both):

| | Level 0: timeline replay | Level 1: stage replay (re-driving UI steps) |
|---|---|---|
| What | The steps as data: route, action, expected vs observed, outcome, with the step's server spans and logs; a step slider that "plays" the timeline; a diff of expected and observed. | The page is drawn again in a nested stage and the **read only** steps are performed on it one by one; the expected result of each step is checked against the stage's observation and shown next to the recorded observation. |
| Needs | the journey store | store, X32.2 frame runtime, a frame buildable extension (every extension is, after X32.2), replay bridge |
| Risk | information disclosure only (section 7) | frame, bridge, tokens, neutralisation (sections 6 to 8) |
| Fidelity | exact recorded facts, no pixels | the page as the current or the recorded extension revision draws it from fixtures: structure, not the original data |
| Answers | "what did the person try and what went wrong" | "does this step still behave as it did / reproduce it now" |

**Re-rendering recorded state is the default; re-driving is limited to read steps.** What the system does *not* do: record DOM snapshots or session video (rrweb style). That would capture whatever was on screen, including data values and secrets, which the privacy rules forbid (and would be a huge store). A later phase may add redacted structural snapshots (a decision, section 11).

### 5.1 Why not re-drive the live app

Re-driving the real shell with a person's rights is a confused deputy: a replayed "click Delete" is a real delete; a replay frame inside the shell origin has the cookie (S-002); a replayed journey from another person carries nothing but must not act as them. So replay uses an isolated stage and a read only bridge, never the app itself.

## 6. Level 1: the stage

### 6.1 Parts

```
shell page (O_shell)
  replay extension frame (X32.2 sandbox, opaque, its UI: list, timeline, controls)
        |  bridge calls: ctx.replay.open(journeyId), ctx.replay.stage({slot}), play/step/pause
        v
  shell (frame loader): creates the STAGE frame as a SIBLING of the extension frame,
        positioned over the slot rectangle the extension reserved (the extension supplies only x/y/w/h)
        |  MessageChannel (shell <-> stage)
        v
  stage document  https://<sbx-site>/_sbx/replay/<core rev>/stage.html   (core code, fixed hash)
     replay driver (core) + replay bridge (core)
        |  child frame(s), one per recorded extension revision (normal X32.2 frames of the recorded rev)
        v
  recorded extension frame (opaque origin, bridge-mode build, sees ONLY the replay bridge)
```

"Nested iframe" is satisfied visually (the stage is inside the replay UI's layout) and structurally by the stage hosting the recorded extension's own frame. The replay *extension* never creates frames (it has `frame-src 'none'`, ADR 0002 section 15.2); it cannot position outside its slot; the shell clamps the rectangle to the extension's frame bounds, so a hostile replay extension cannot overlay the shell chrome (clickjacking, S-028). The slot stays visible with an overlay label "Replay stage, nothing is changed here".

### 6.2 Reuse of the X32.2 sandbox design, and the conflicts

| X32.2 / ADR 0002 section 15 rule | In the stage | Conflict and resolution |
|---|---|---|
| Opaque origin: `sandbox allow-scripts` attribute and header, never `allow-same-origin` | Same for stage and recorded frames; a unit test asserts the exact string `allow-scripts` | none |
| Separate-site sandbox origin, `/_sbx/` paths | `/_sbx/replay/<rev>/stage.html`; recorded extension frames from `/_sbx/<ext>/<rev>/frame.html` (same endpoints as normal) | none; `viz.sandbox_origin` generalises to `sandbox.origin` (X32.2 decides the name) |
| CSP `default-src 'none'`, `connect-src 'none'`, `form-action 'none'`, `base-uri 'none'` | Same on stage and recorded frames | none |
| **`frame-src 'none'` in every sandbox document** (no nested frames, no pristine realm) | **Conflict**: the stage must contain the recorded extension's frame | **Exception for the stage only**: `frame-src https://<sbx-site>` on stage.html, whose code is core with a pinned hash (not extension code). Recorded extension frames keep `frame-src 'none'`. The stage can only create frames of `/_sbx/<ext>/<rev>/frame.html` for revisions the replay token names (the shell passes the list; the stage driver refuses others; test X33.4f). A pristine realm obtained by the stage is not exploitable because the stage is first-party code and has no extension logic. Recorded in S-028. |
| `frame-ancestors https://<shell-origin>` | Stage and recorded frames both: ancestors are the shell origin and, for recorded frames, the sandbox origin (the stage) | **Conflict**: `frame-ancestors` takes the whole ancestor chain; the recorded frame has the stage (opaque origin, serves from the sbx site) and the shell as ancestors. Resolve with `frame-ancestors https://<shell-origin> https://<sbx-site>` for the recorded frame response when requested as part of a stage (a different URL, `/_sbx/<ext>/<rev>/frame.html?stage=1`, signed token carries the flag); the normal frame URL stays shell only. |
| `MessageChannel` private port, no `postMessage` to `*`, origin checks | Shell <-> stage port; stage <-> recorded frame port created by the stage; no extension sees the other | none, stage speaks the same bridge protocol as a normal host |
| Signed frame URL token (5 min, tenant, ext, rev) | The token names the journey's revisions; minted by the shell via `GET /v1/replay/{journeyId}/frames` (new operation, scope `journey:read`) | new operation, spec marked |
| Extension bound capability token (S-002 item 2) | Replaced by the **replay token**: kind `replay`, audience tenant + replayer + journey, 5 minutes, scopes = operationIds with `x-nebula-replay: read` only | the replay token is a different token class so the normal token path never gains a "replay" bypass |
| Bridge permission map `x-nebula-ext-permission` | Replay bridge maps the recorded extension's *granted* permission to operations, **and** requires `x-nebula-replay: read` on the operation: both must pass | stricter than normal |
| Legacy compatibility mode (realm extension in a compat frame) | Not replayable: "extension not frame-built, open the timeline" | first party extensions are frame built after X32.2 |
| Flood and heartbeat guard | Same; stage has a hard step budget (default 200 steps, 5 minutes) | none |
| Integrity (`web.integrity`, S-007) | The stage loads only revisions whose integrity verified; a revoked or unknown revision is never loaded | none |

What replay adds beyond X32.2: the replay token, `x-nebula-replay` marks, the stage runtime, fixture serving, step classification, neutralisation. What it needs from X32.2 that is not built: all of the sandbox. **Stage replay (Level 1) therefore waits for X32.2 and X32.9**; Level 0 does not.

### 6.3 Step classes and neutralisation

A step's **replay class** is computed by the server when the replay is opened, never taken from the emitter:

1. Collect the server request spans that are children of the step (via `http.route`/`http.request.method`, mapped to operationIds through the OpenAPI spec).
2. Class is the maximum over: the operationIds' `x-nebula-replay` mark (`read`, `write`, `destructive`; unmarked operations are `unknown`); the command registry flag `destructive` for `command` steps; `x-nebula-step-up` or approval required means `destructive`; MCP/agent tool steps with `needsApproval` mean `write`.
3. A step with no server spans keeps the emitter's `classHint` only to *lower nothing*: a UI-only step with hint `read` and no requests is `read` (navigation, toggles, selection); a hint of `write` or `destructive` is honoured (the emitter may only raise).
4. Unknown is treated as `destructive` (fail closed).

At play time:

- `read` steps are dispatched in the stage (route navigation, selection, toggles, filters, range changes: the recorded extension's page handles them against the bridge).
- `write` and `destructive` steps are **neutralised**: the driver does not dispatch the click. The step is displayed as "Skipped: would change data (install extension)", with its recorded expected and observed values, and the stage state is advanced by the recorded observation where it is a route change, otherwise left as is.
- Defence in depth if neutralisation fails or a read step makes a write call anyway (a page that writes on navigation, a bug): the replay bridge forwards only operations marked `x-nebula-replay: read`; a write operation is **answered locally** with a fixture `202 {replay: "simulated"}` and logged; the server would refuse the replay token anyway.
- Dialogs: confirm dialogs in the stage are auto answered "cancel" and shown as such; file pickers, downloads, popups, clipboard are blocked by the sandbox flags.
- Time and randomness: the stage provides a fixed clock (`Date.now`, `performance.now` offset to the recorded start) to the recorded frame through the loader runtime where the loader supports it (best effort; not a security property).

### 6.4 Data in the stage

| Mode (`replay.data`) | What the recorded page sees | Default |
|---|---|---|
| `fixture` | The replay bridge answers read operations with **fixtures**: the extension's own sample/fixture provider where it declares one (`contributes.replayFixtures`, optional, like the sample data extension), else empty results with the recorded observed counts as annotations. No data source is contacted. | default |
| `live-read` | The bridge forwards `x-nebula-replay: read` operations to the server under the replayer's own scopes with the replay token; connector calls follow existing guards and a per replay budget (50 requests, 5 minutes). | off; operator key `replay.live_reads` (default false), tenant tighten only, and a per replay switch the person sets with a visible banner |

Rationale: the recorded journey deliberately holds no response bodies. A faithful visual replay of real data needs live reads, which is exactly the data the replayer could already see in the app; therefore it is allowed only when an operator opts in, always as the replayer, never as the recorder.

## 7. What replay must never do

1. **No write operation** reaches a server or a data source: not by the replay token (server refuses), not by the bridge (answers locally), not by a dispatched step (neutralised). Test: a journey containing install, delete and save steps against a server with a canary handler that fails the test on any non-GET or non-read operationId.
2. **No real credentials in the stage**: no cookie (opaque origin, separate site), no `nebula_csrf`, no session or API token, no vault reference, no provider key; the replay token is the only secret, it is 5 minutes, one journey, read operations, held by the stage driver and never given to the recorded extension frame (that frame can only call the bridge).
3. **No outbound calls**: `connect-src 'none'`, no frames beyond the sandbox origin, no navigation (`frame-src` of the shell parent), no WebRTC/DNS canaries pass (the X32.17 egress suite runs against the stage); the bridge has no generic fetch. In `live-read` the only outbound is the server's own read path.
4. **No cross tenant** data: journey, frames and token are tenant bound; the replay token's audience includes the tenant.
5. **No execution of a revoked, unapproved or integrity failing extension revision** (fail closed, policy section 1.4).
6. **No replay of another person's data to someone without `journey:read`.**
7. **No AI use without confirmation** (docs/AI-MODELS.md section 9); Level 0 and 1 need no AI.
8. **No persistence from the stage**: no storage, no `ctx.storage` write (the bridge answers writes with the simulated response), no notifications, no clipboard.

## 8. Replay extension: shape and flow

`extensions/replay` (id `nebula.replay`, route `/replay`, first party, default off):

- Permissions: `journey:read`, `replay:stage` (ask the shell for a stage), `agent:contribute` (read-only tool `get_journey`), optional `ai:use` (section 11 of AI-MODELS, "explain this journey"). No `datasource:*`.
- List: journeys of the tenant (filters by route, outcome, actor, time; a person sees their own plus others only with `journey:read` admin). Deep link `/replay/<journeyId>`; `ctx.journey` itself never records the replay page's own steps with parameters (replay pages are `class: read`, journeys of replay are recorded like any other with `journey.name = replay.*`).
- Timeline: steps with outcome chips; expected vs observed table; correlated server spans link to `/traces/<id>?ds=...`; logs.
- Controls: step, play (speed), pause, restart, "skip neutralised steps" toggle, mode banner (`fixture` or `live-read`).
- Output: "Share as test": exports the journey as a `window.nebula`-automation script (commands only, read steps) for the UI test suite. The export contains only the recorded allowlisted fields.
- Agent: tools `list_journeys`, `get_journey` (read only, text wrapped as data), context `replay_state`.

## 9. Test plan summary (X33.2 to X33.4, X33.6)

Unit: schema accept/reject table, redactor canaries, allowlist classes, size caps, step class computation (including unknown). Server: ingest tenant scoping, `nebula.source` stamping, retention janitor, mode off 404, cross tenant read refusal, replay token refusal of every non read operation (spec enumeration). Browser e2e: the Trace example journey emitted by real clicks, stored, replayed Level 0; Level 1 with neutralised install step and the canary server; egress canaries; stage frame flags; clickjacking attempt by the replay extension; revoked revision refused; 1000-step flood.

## 10. Phases

See ADR 0003 section 11 and the backlog block X33. Level 0 ships first and has value alone (user journey debugging, with RCA later).

## 11. Decisions the user should confirm

1. Replay default is **fixture data** and no live reads; live reads are an operator opt in.
2. "Nested iframe" means a shell created **sibling** stage placed in the replay UI, not frames created by the replay extension.
3. `telemetry.journey.mode` default **off in production**, `local` in dev and test; `server` needs a tenant admin and shows an indicator with per person pause.
4. No DOM or video recording; structural redacted snapshots are a possible later phase.
5. The URL parameter default is deny: only registered, classed fields are recorded; ids are server side hashed.
6. Journeys are visible to a tenant admin (`journey:read`) and to the person themselves; confirm who else.

## 12. As built in P1 (X33.2), and where it differs from the design

- **Config**: `telemetry.journey.mode` (`off`, `local`, `server`; off in production, local with `--dev` or test mode when unset, only an operator reaches `server`; a tenant may lower it, never raise it), `telemetry.journey.retention` (days, default 7, at most 30, tenant may lower) and `telemetry.journey.sample` (percent of journeys, by journey id). `/v1/boot` reports `ui.journey.mode` for the caller's tenant.
- **API**: `POST /v1/journeys` (session only, 404 `journey_disabled` unless `server`), `GET /v1/journeys` and `GET /v1/journeys/{id}` (own; an admin may pass `user=` and reads of other people's journeys are audited as `journey.read`), `DELETE /v1/journeys?user=` (`me`, or an admin for anyone; audited as `journey.delete`), `GET` and `PUT /v1/journeys/pause`. The schema of 2.3 is in `components/schemas/JourneyBatch` with `additionalProperties: false` throughout; a body with `source`, `tenant` or a person is a 400. The admin read permission is the `admin` scope for now (`journey:read` as a separate permission arrives with the finer scopes of X32).
- **Server redaction** (`core/server/journey/sanitize.go`, `redact.go`): the registry decides which parameter of which route is recorded (`fields.go`; the client registration is a courtesy); `enum` and `number` are checked against the registered values and bounds, `id-hash` is `HMAC-SHA256(tenant key, id)` cut to 12 hex characters computed on the server (the browser sends `id:<value>`, which is never stored), a banned name is never recorded even if registered; expected, observed and action values must be lower case codes without secret shapes (bearer, JWT, AWS key, 32+ hex or base64 characters, email, card number); targets are scrubbed; a field that fails is dropped and counted (`droppedFields` in the answer), a step that cannot be made valid is dropped whole.
- **Stamping**: tenant and person come from the credential; until extension bound tokens exist (X32.2) the server cannot tell the shell from an extension holding the session, so **every stored step is `source: client-claimed`** (R48-01), the journey carries `trust: client-claimed`, the actor sent by the client is kept for display only, and no journey step is evidence for root cause analysis or replay decisions (`journey.EvidenceEligible` is false in code; viewers and the developer tools show the label). After X32.2 the source is stamped from the bridge `via`. Targets, expected and observed targets and `app` are codes (no spaces, no free text, S-026); anything else is dropped and counted. A journey id belongs to the person who sent it first, per tenant; another person's batch for that id is answered like any accepted batch and writes nothing (the id's existence is not confirmed, R48-05). Reads and deletes of other people's journeys need the audit record and are refused when it cannot be written (R48-04).
- **Limits**: 64 KB per batch, 200 steps and 100 logs per journey, 60 batches a minute per person, 200 journeys per person and 5000 per tenant (oldest evicted), retention janitor hourly.
- **Transport**: `fetch` with `keepalive` and the session headers (not `sendBeacon`, which cannot carry the auth header); a 404 from the server stops the recorder.
- **Not in P1**: OTLP conversion and export of journey spans (the data model maps one to one, 2.5; export goes with X34), the `contributes.journeyFields` manifest point (`journey:emit` is an implicit permission: an extension asks for it in its manifest and it needs no approval, because the server marks every step `client-claimed` and applies its own redaction; `implicitPermissions` in `core/server/extensions/service.go`), the devtools "Journeys" panel (the data is at `window.nebula.diagnostics.journeys()`).
