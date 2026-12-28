# End to end trace, logs and redaction of Nebula itself (design, X43.1)

Design only. Decision record: `docs/adr/0008-e2e-trace-and-redaction.md`. Related: `docs/WORKFLOWS.md`, `docs/QUERY-ENGINE.md`, `docs/REPLAY.md` (journeys, X33), `docs/AI-MODELS.md` (agent egress, X33), `docs/SECURITY-LEVELS.md`. Threats: `docs/SECURITY-DESIGN-REVIEW.md` section 7e (S-069 to S-072, S-075). The user request is the last section of `docs/REQUIREMENTS.md` (2026-12-28): trace and log end to end; in dev debug mode full request, response, trace and span information; in production redact PII and sensitive information.

This is about Nebula observing itself (its requests, queries, runs, extensions). Observability of customer data is the product and is not covered here.

## 1. What exists today (read from the tree, 2026-12-28)

| Piece | Where | Note |
|---|---|---|
| Request id | `core/server/httpapi/requestid.go`, `X-Request-Id` header, error bodies, audit rows | one id per HTTP request, not propagated to the browser's next call or to other components |
| Request spans | `core/server/telemetry` (opt in OTLP/HTTP, JSON, no dependency) | method, normalized route, status, tenant id only; no body, no query values, no user id |
| Structured logs | `slog` through `log.level` | free form attributes at the call sites; today's discipline is by convention (for example `datasource.redact` replaces the secret values of the call in connector errors) |
| Audit | hash chained store (`core/server/audit`) | insert only; event rows from services |
| Journey telemetry | `core/server/journey` (`sanitize.go`, `redact.go`, `fields.go`) | per route field registry, banned names, secret-shape and Luhn checks, id hashing with HMAC, per person pause, retention (X33.2) |
| Agent egress redaction | `core/server/agent/egress.go` (`Redact`, `prepareEgress`) | credential-shaped patterns, one pass over system prompt, messages and tool results, hash and size for the audit row |

Findings: three separate redaction implementations with different rule sets; no correlation between a user action in the shell and the work it causes; no way to follow a request through the query engine, a workflow run, an extension or an executor; no debug mode with full detail (developers use ad hoc logging and devtools), and nothing that makes production logs provably free of personal data.

## 2. Goals and rules

1. One **correlation id** and one **trace context** follow a user action from the shell through every hop.
2. **Two modes** with different guarantees: dev debug (full detail, only on a loopback developer machine) and production (nothing sensitive is written, ever, by construction).
3. **Redaction happens before the write** (sink `workflow.run` for stored workflow run output and errors, X41.2a), at the sink boundary, by one library used by every sink (logs, traces, audit, telemetry, journeys, agent egress). A sink cannot be given an unredacted value by the type system and by a test that finds unwrapped sinks.
4. Fail closed: when redaction cannot decide (error, timeout, oversize) the value is dropped, not written.
5. Secrets and credentials are never written in any mode, including dev debug.

## 3. Correlation id and trace context

Two identifiers, both on every hop:

| Id | Format | Created by | Purpose |
|---|---|---|---|
| `correlationId` | `c_` plus 16 random bytes in base32 (26 chars) | the shell for each user initiated action (a click, a command, a page load); the server mints one when absent or invalid (API clients, scheduler, MCP) | groups everything one action caused, including async work later (a workflow run keeps the id of the request that started it, and a scheduled run gets a new id linked to the job) |
| W3C trace context (`traceparent`, `tracestate`) | standard | the shell SDK starts the root span; the server continues it; the server always creates its own server span | spans, timing, causality; export to an OTLP collector |

Rules at the edge (S-070): a client supplied `traceparent` or `X-Nebula-Correlation` is parsed strictly (fixed length, hex or base32, no other characters); invalid values are ignored and replaced, never echoed into logs raw. They are identifiers, never inputs to authorization, tenant choice or rate limits. The sampling decision is the server's (a client flag cannot force full tracing). The response carries `X-Nebula-Correlation` and `traceresponse`, so the shell and the journey recorder (section 8) can store them. `X-Request-Id` stays as the per request id and is attached as a span attribute.

### 3.1 Propagation by component

| Hop | How the context travels | What is recorded (span and attributes, from an allow list of keys) |
|---|---|---|
| Shell (browser) | `@nebula/sdk` host `fetch` wrapper adds the headers; an action id from `window.nebula` commands | span `ui.action`: command id, route template, outcome; no input values |
| API (`httpapi`) | middleware puts both ids and the span in `context.Context`; `slog` handler adds `correlationId`, `traceId`, `spanId` to every log line made with that context | span `http.server`: method, route template, status, tenant id (opaque), principal kind (user, token, service), operation id |
| Authorization | child span only for denies and slow decisions | action, resource type, decision (allow, deny), policy epoch; not ids of other people's resources |
| Query engine | child spans `queryengine.plan`, `queryengine.source`, `queryengine.compute`, cache hit or miss | datasource id, type, language, rows, bytes, cache, restriction fingerprint (hash), limit that tripped; query text only as hash and length |
| Datasource connectors | child span `connector.query`; outbound `traceparent` to a datasource only when its configuration sets `propagate: true` | endpoint class (not host), status, duration; default off so no internal ids leak to third parties |
| Workflows | run id as a span link and attribute; every step is a span; envelope carries `traceparent` and `correlationId`; RPC messages carry both | workflow id and version, run id, step id, type, attempt, state, error class; no parameters, no outputs |
| Executors (process, remote, container) | in the run envelope and every RPC message; remote executors may export their own spans to the same collector with the same trace id | executor class, worker pid hash, resource accounting |
| Extensions (browser) | the SDK bridge forwards the context on `ctx.api.fetch` and `ctx.data.query` (the extension cannot forge another action's ids; the bridge assigns ids) | extension id, point or command id |
| Extensions (WASM server part) | host function calls get the context of the request; `datasource.query` and `kv` calls become child spans | extension id, host call name, duration |
| Scheduler | job run key and trigger span link; the signed trigger carries a correlation id | job id, run key, missed run policy |
| Agent | session id as link; every tool call is a span; the model call is a span with token counts and the egress hash and size | tool name, approval state, payload size and hash (the egress audit row), never prompts or tool results |

Span names come from templates (`http.server GET /v1/workflows/:id/runs`), never from user input, to bound cardinality. Attribute keys are an allow list per span kind; unknown keys are dropped (not redacted: dropped). Values are capped (256 chars), counts capped (32 attributes, 16 events), so a span is a bounded record.

Exporters: OTLP/HTTP (existing `telemetry` package grows), plus structured JSON logs to stdout. Nebula does not store logs and traces in production unless the operator points it at its own Nebula datasource (an OTel collector writing to ClickHouse or OpenSearch, which Nebula then explores like any other signal: dogfooding with a dashboard `nebula-self`, X39 and X40 give the metric set).

## 4. Modes

### 4.1 Dev debug mode

Purpose: a developer sees the full request and response of a call, the spans, the plan of a query, the steps of a run, in the devtools extension. Rules:

- **Eligibility is a conjunction, checked at start and at every capture**: (a) the server runs in dev or test mode (`server.dev`, `NEBULA_TEST_MODE`), (b) every listener is bound to loopback, (c) the security level is `open` (and at `open` only on loopback; level `standard` and above remove the capture routes and code path from production builds, matching SECURITY-LEVELS C16), (d) **positive operator proof**: an explicit local-only flag (`observability.debug_local_only`, never defaulted, ignored in hosted deployments) and a **per-process random viewer token** that the viewer must present, generated at start and written to a file with mode 0600 (never logged or served); loopback and header checks are tripwires, not proof, because a local reverse proxy presents remote clients as loopback and need not add forwarded headers, so they are never relied on alone, (e) every peer is loopback, always (a non-loopback peer is refused), and `Via`, `Forwarded`, `X-Forwarded-*`, `X-Real-IP`, any `CF-*` header or a non-loopback `Host` are violations, plus no OIDC provider and no TLS terminated upstream. At an existing `open` site it stays off by default. Closing R49-03b (`server.dev` and `testmode.enabled` on non-loopback not checked) is a precondition. Any violation: startup refuses with a plain message, or at runtime capture turns off and an audit row and an alarm metric are written. A hosted deployment cannot enable it by any config key, flag, environment variable, tenant setting or API call (the same rule as `NEBULA_TEST_MODE` today, S-056).
- **What it keeps**: full request and response headers and bodies (bounded: 256 KiB each), query text and plans, workflow run records with parameters and outputs, spans with all attributes, extension host calls. Kept in a **memory ring buffer** (default 200 entries or 32 MiB), never written to disk, never exported over OTLP, never logged, cleared on exit. The viewer is the devtools extension on the same loopback server; reading is audited like any admin read.
- **Credential floor stays on**: the redaction engine's `floor` ruleset (credentials, tokens, cookies, Authorization, vault values, private keys, session ids) applies in debug mode too. Debug mode lifts PII rules and size limits only. A developer who needs a token reads it from their own config, not from a capture.
- **Visible**: a banner on every page and a response header `X-Nebula-Debug: on` so a captured screenshot or a HAR file shows the mode.

### 4.2 Production mode

- Request and response bodies are never captured. Logs carry ids, route templates, status, durations, counts, error classes and codes. Spans carry the attribute allow list. Query text appears as hash and length (and the language), workflow parameters and step outputs never.
- Everything written to a sink passes the redaction engine (section 5) with the production profile, after the allow list and before the write.
- **Diagnostic capture (optional, decision 3 in the ADR)**: an admin can enable a time boxed, scoped capture (one route or one principal or one workflow, at most 15 minutes, at most 100 requests) that keeps redacted, truncated request and response bodies in the same memory ring (not on disk), audited, step-up required at `standard`, four eyes at `strict`, unavailable at `hardened`. It is the answer to "I need to see a real failing request in production" without turning debug mode on.
- Sampling: head sampling by trace id (default 10 percent, errors always kept via tail rule in the collector); the sample rate is an operator setting.

### 4.3 Mode matrix by security level (proposed rows for SECURITY-LEVELS, to be added when X43.3 lands)

| Control | open | standard | strict | hardened |
|---|---|---|---|---|
| Dev debug capture | loopback and dev mode only | route removed from production builds | removed | removed |
| Redaction profile floor | `prod` | `prod` | `strict` | `strict` plus tokenization required for user identifiers |
| Diagnostic capture | allowed with step-up | step-up | four eyes | off |
| Log and trace retention ceiling | 30 days | 14 days | 7 days | 3 days |
| Query text in audit rows | redacted text | redacted text | hash only unless tenant allows text | hash only |
| Propagate trace context to datasources | allowed per datasource | per datasource, admin | per datasource, admin step-up | off |

## 5. The redaction engine

One Go package `core/server/redact`, no dependencies, RE2 only (no catastrophic backtracking), used by every sink. The existing `agent.Redact` pattern list and the journey rules (`bannedNames`, `looksSecret`, Luhn) move into it as rule sets; their current tests become golden tests of the library, so the move is behavior preserving (X43.3 first task).

### 5.1 Model

```go
type Engine interface {
    // Apply returns a redacted copy. It never mutates the input, never panics, always returns within the budget.
    Apply(ctx context.Context, sink Sink, v Value) (Value, Report)
}
// Sink identifies where the value is going; each has a profile and a field registry.
type Sink string // "log", "trace.attr", "trace.event", "audit", "telemetry", "journey", "agent.egress", "debug.ring", "metric.label"
```

`Value` is a structured value (map, list, string, number) with a path; strings are scanned, structures walked, bytes treated as text only up to a cap. `Report` has counts per rule class (never the matched text), whether anything was dropped, and whether the budget was hit.

### 5.2 Rule types, in evaluation order

| # | Rule type | Detail |
|---|---|---|
| 1 | **Floor** (not configurable, not allow-listable) | Credential shaped values (Bearer, Basic, JWT, vendor keys, AWS keys, private key blocks, `Authorization` and `Cookie` header values, passwords in URLs, OAuth callback parameters, `nbl_` tokens, 40 character secret near the word secret), and values of any field whose name matches the secret word list. Action: replace the value with `[redacted:secret]`. Same list as `agent/egress.go` today. |
| 2 | **Field name rules** | A normalized field name (lower case, `_` and `-` removed, split on case and dots) matched as a whole word or word sequence against classes: `secret` (password, token, apikey, auth, session, cookie, signature, jwt, bearer, private key), `pii.identity` (name, firstname, lastname, fullname, email, phone, mobile, address, street, zip, dob, birthdate, ssn, nationalid, passport, license), `pii.network` (ip, ipaddress, remoteaddr, useragent, deviceid), `pii.financial` (card, cardnumber, iban, account, routing), `free_text` (message, body, prompt, content, comment, note, description when the sink asks for it), `query_text`. Each class has an action per sink and profile. |
| 3 | **Pattern rules** | On every string value, regardless of the field name: email, phone (E.164 and common national forms), IPv4 and IPv6 (public and private), payment card numbers (digits with Luhn), IBAN (mod 97), US SSN and similar national ids with context checks, UUIDs in contexts that identify a person (only via field rule), long hex or base64 strings of high entropy, URLs with a query string (keep scheme, host class and path template, drop query), file system paths with user names (`/home/<name>/`, `C:\Users\<name>\`), geo coordinates with more than 3 decimals. Each pattern has a validator to cut false positives (Luhn, mod 97, checksum, entropy threshold). |
| 4 | **Allow list** | Field paths and values known to be safe stay as they are even if a name or pattern rule would hit them (trace and span ids, route templates, status, duration, counts, `tenantId` opaque id, extension ids, error codes). An allow entry never applies to the floor (rule 1) and never to `pii.identity` values in sinks that persist for more than the debug ring. Entries are data (`observability.redaction.allow`), changes need admin and are audited, a tenant can add entries only for its own sinks and only for classes not marked `locked`. |
| 5 | **Sink registry** | Like the journey registry: for sinks with a known schema (audit events, journey steps, span attributes) only registered fields are written; the rest are dropped (not redacted), so a new field is not logged by accident. Unregistered free form logs go through rules 1 to 3 plus a size cap. |

### 5.3 Actions

`drop` (remove the field), `mask` (`[redacted:<class>]`, default), `partial` (keep the last 4 digits of a card or the domain of an email in the dev and standard profile only), `hash` (HMAC-SHA256 with a per tenant key held in the vault, truncated to 12 hex chars) and `tokenize` (deterministic token `tok_<class>_<10 chars>` from the same HMAC with a class label).

**Deterministic tokenization (optional, off by default)**: lets an operator correlate "the same user or IP did X, then Y" without seeing the value. It is HMAC (not hash) with a per tenant key that never leaves the vault, never for secrets, rotated on a schedule (tokens change at rotation, documented), and low entropy inputs (email, IPv4) remain guessable by anyone holding the key or able to submit chosen inputs and read the token: the token is therefore a pseudonym, not anonymization, and is itself treated as personal data (retention and access as for logs; S-075). A tenant admin can disable it; `hardened` requires it for user identifiers in logs, instead of masking, so incident correlation is possible without names.

### 5.4 Placement: before the write, by construction

- **Logger**: a `slog.Handler` wrapper redacts attributes and the message before it reaches the writer; the repository code uses only the wrapped logger (static test: no other writer to stdout or files from request paths; the security scan gets a rule banning `fmt.Print*` and `log.Print*` outside `cmd`).
- **Traces**: the exporter takes attributes only through `span.Set(key, value)` where the key must be registered (allow list) and the value passes the engine; events and links likewise.
- **Audit**: `audit.Append(Event)` takes a typed event whose free text fields pass the engine at construction; hash chain computed over the redacted form (so verification never needs the original).
- **Telemetry and journeys**: use the same engine with their registries; journeys keep the HMAC `id-hash` rule.
- **Agent egress**: `prepareEgress` calls the engine with sink `agent.egress` (floor plus data class rules of the AI gateway); the audit row keeps the hash and size of the final payload as today.
- **Metrics labels**: label values must be from an enum or a registered template, never free text (cardinality and privacy).
- Panics inside the engine are recovered at the call; the result is drop plus a counter. A per call budget (default 200 microseconds per KiB, input capped at 64 KiB, the rest dropped) prevents regex abuse (S-069: a hostile input must not make logging a denial of service).

### 5.5 Rules as data

Rules ship in the binary (versioned `redact.rules.v1`), tenant additions are allowed ("tighten only": extra field names, extra patterns with a regex compile and cost check, extra drop fields); removal or weakening of shipped rules is not possible through configuration. A ruleset change is audited and takes effect on reload. Rules are tested at load: every pattern is compiled and run against the canary corpus before it is accepted.

## 6. What must never be logged, traced or audited (any mode, any sink)

Credentials, tokens, cookies, session ids, API keys, CSRF tokens, OAuth codes and states, vault secrets and key material (DEKs, KEKs, HMAC keys, signing keys), `Authorization` headers, private keys, one time passwords, step-up tokens. Request and response bodies in production. Query results (rows) and the contents of datasets and indices. Query text in logs (hash and length only; redacted text in audit by tenant policy). Workflow parameters, step inputs and outputs, and run envelopes (ids and counts only). Agent prompts, model answers and tool results (hash and size). Raw user text from forms, feedback screenshots and uploads. Full URLs with query strings (route templates only). Personal identifiers in clear in production (email, name, phone, address, client IP: hash or token, or truncated /24 for IPv4 in audit for abuse handling). Stack traces with argument values. Debug captures anywhere other than the memory ring. Content of sandbox frame messages. Secret config values (`config` keys marked secret).

## 7. Log injection and log forging (S-070)

Structured JSON only: one event per line, attributes are values, never part of the message template or a key. Control characters, newlines, ANSI escapes, bidirectional overrides and zero width characters are escaped or removed from strings before the write; strings are length capped (1 KiB per value), attribute counts capped. A user controlled string is never used as a log key, a span name, a metric name or label name. Viewers render values as text, never as HTML or markdown; the devtools viewer uses `textContent`. A forged line inside a value cannot look like a separate event because the line is one JSON object with escaped content; the audit chain is never fed by the log pipe.

## 8. Retention and access control

| Data | Where | Default retention | Access |
|---|---|---|---|
| Structured logs | stdout to the operator's collector, not stored by Nebula | operator's policy; Nebula documents a 14 day ceiling for production at `standard` (table 4.3) | operator only; tenant admins see their tenant's logs only through a Nebula datasource backed by the collector with tenant filtering (row restriction of X36.8) |
| Traces and spans | OTLP to the collector | head sampled, 7 days | same as logs; tenant id on every span, and the self observability datasource is restricted per tenant |
| Audit rows | audit store (hash chained) | per existing audit policy | `core.audit` read, audited |
| Debug ring | memory | until exit, at most 1 hour | loopback developer |
| Diagnostic capture | memory ring | at most 15 minutes after the window | the admin who enabled it, audited |
| Journeys | journey store (ADR 0003) | 7 days, at most 30 | as ADR 0003 |

Authorization type `core.diagnostics` (actions `read`, `configure`, `capture`) gates the viewer and the capture settings; tenant data is filtered by tenant, platform logs (no tenant) are operator only; reads by an admin of data that may identify a person are audited (`diagnostics.read`). Export of logs and traces from the product is a step-up action. Deleting a person's data (a data subject request) covers journeys, audit pseudonyms and tokens by key rotation or deletion of the per person HMAC key where tokenization is on.

## 9. Interplay with journey telemetry (X33) and agent egress

- Journey telemetry is a client side, per person, registry gated record of what the person tried. The end to end trace is server side and technical. They connect through the correlation id: the response header gives the shell the id of each call and the journey step stores it (`correlationId` field, registered, opaque), so replay and RCA (X33) can open the server trace of a failing step, and a trace can show the journey step that caused it (when journeys are on and the person did not pause).
- One redaction library: `journey/redact.go` and `agent/egress.go` become thin callers of `core/server/redact` with their sinks and profiles. Behavior must not change at the move (golden tests); afterwards a new secret shape added once protects all sinks. The three consumers run the same canary corpus (section 10).
- Agent tool calls are spans; the model call span carries the egress hash and size from the audit row, so a trace shows what an agent did without containing what it saw.

## 10. Test plan, including the canary corpus

### 10.1 Canary corpus

A fixture `tests/fixtures/redaction-canaries.json` (generated, deterministic, documented as fake) holds canaries per class, each with a unique marker so a hit identifies the source: fake emails (`canary-e1@example.invalid`), phone numbers, Luhn valid test card numbers, test IBANs, fake national ids, IPv4 and IPv6 in documentation ranges, JWT samples, `Bearer` tokens, vendor key shapes and the published example AWS key, password fields, private key blocks, cookies, URLs with credentials, user names in file paths. Each canary has variants: URL encoded, base64, JSON escaped inside a JSON string inside a JSON string, mixed case, with zero width characters or homoglyphs inserted, split across two fields, in a multi line stack trace, in a header, in a query string, in a connector error message, in a span attribute and in an event.

### 10.2 Harness

1. **End to end sink sweep** (X43.5): start the server in production mode with all sinks pointed at temp captures (stdout log file, a fake OTLP receiver, an audit store dump, journey store, agent egress capture, metrics endpoint, panic output); inject canaries at every ingress (HTTP body, query string, headers, workflow parameters, datasource response rows, extension storage values, agent tool results, a failing connector error); drive the main flows (query, workflow run, dashboard load, agent call); then search every capture for every canary and every variant. Zero hits tolerated. A hit prints the sink and the canary id, never the value, and fails the test.
2. **Test the test**: a mutation run disables one rule at a time (a build tag switch) and requires the sweep to fail, so a sweep that cannot see leaks is caught.
3. **Unit and property tests**: `Apply` is idempotent and total (fuzz: never panics, always within the time budget, output contains no planted floor secret); allow list never overrides the floor; tenant additions cannot weaken; field name normalization; each validator (Luhn, mod 97, entropy) with positive and negative cases; false positive corpus of harmless text (build ids, UUIDs of resources, version strings, hashes in allowed fields) must pass through unchanged where the allow list says so.
4. **Sink completeness**: a test enumerates every writer (log handler constructors, exporter constructors, audit append sites found by a repository scan) and fails when one is not registered in `redact.Sinks`; the security scanner gets the rules from 5.4.
5. **Debug mode guards**: starts only on loopback in dev mode with the explicit local-only flag and a viewer token (a request without the token is refused even from loopback); refused with a non loopback listener, with an OIDC provider, with level `standard`, with a spoofed forwarded header at runtime (capture turns off and alarms); the response header and banner appear; capture buffers hold no credential canary even in debug mode.
6. **Propagation tests**: one trace id across a UI action, API, query engine (two sources), a workflow run with a worker process, an extension host call and a connector (fake datasource asserting the `traceparent` only when `propagate` is on); invalid and hostile `traceparent` and correlation headers replaced; response headers present.
7. **Log injection**: strings with newlines, ANSI, bidi overrides and quotes in every user controlled field produce exactly one valid JSON line per event with escaped content.
8. **Performance**: benchmarks for `Apply` (budget: p99 under 100 microseconds for a 1 KiB log line, 20 microseconds for a typical 6 attribute span) and the overhead of tracing at 10 percent sampling (under 2 percent on the perf smoke).
9. **Retention and access**: cross tenant read of self observability data denied; export needs step-up; retention janitor removes data after the limit.

## 11. Config keys (proposed; `docs/CONFIG.md` regenerates when they land)

`observability.mode` (`production` default, `dev` only with loopback), `observability.trace.sample_percent`, `observability.propagate_to_datasources` (default false, per datasource override), `observability.redaction.profile` (`prod`, `strict`; the level raises the floor), `observability.redaction.rules` and `.allow` (tenant, tighten only for rules), `observability.redaction.tokenize` (`off`, `hmac`), `observability.retention.days` (ceiling by level), `observability.capture.enabled`, `.max_minutes`, `.max_requests`.

## 12. Backlog mapping

X43.2 context propagation (ids, middleware, SDK, spans for query engine, workflows and executors), X43.3 redaction engine and rules (move journey and agent egress rules first, then sinks), X43.4 dev debug mode and viewer, X43.5 tests (canary sweep, guards, propagation). Dependencies and order in `docs/BACKLOG.md`.

## 13. Implementation status (X43.2, X43.3a, X43.5 start; 2026-12-28)

Built: `core/server/corr` (ids, strict parsing, child spans with an attribute allow list and template names, sink hook), `core/server/redact` (engine, rules, handler, canary corpus and sweep), propagation in `httpapi`, `audit`, `telemetry`, `datasource.Query`, the wasm host call dispatch, the health probe, `@nebula/sdk` `trace.ts` and the host fetch wrapper. Decisions made while building: (1) the correlation id is 28 characters (`c_` plus 26 base32), the design said 26 for the base32 part; (2) the correlation id is stored inside the hashed audit `detail` (`correlationId`), not as a new column, so the chain of existing rows stays valid; (3) the sampled flag of a client is ignored, and so is the client's trace id: the server draws a fresh random number per request against `observability.trace.sample_percent` (default 10; R60-04, it first hashed the trace id, which let a client choose the outcome), request spans of the telemetry exporter are all exported as before, internal hops that must agree carry the decision in the server's own traceparent flags; (4) a client `tracestate` is dropped; (5) field class `account` of section 5.2 is narrowed to `accountnumber` and `bankaccount` (a cloud account id is not personal data); `name` alone is not a class, only `firstname`, `lastname`, `fullname`, `username` and the like; (6) the secret class is the design's word list, not the journey list (`key`, `code`, `state` stay allowed as log field names, journeys keep their stricter `BannedName`); (7) decoded variants that hit mask the whole value (percent, JSON escapes, look alike characters) or the one base64 token; a secret split over two fields is not detected (documented limit, caught by field names where the fields are named); (8) the sweep found a gap in agent egress (a credential in a JSON string inside tool arguments, hidden by escaped quotes): tool arguments are now redacted per string leaf and the floor has an escaped quote pattern, a strict improvement over the moved behavior.

Status after review pass 60 (R60-04 to R60-10): the sinks `audit`, `telemetry`, `trace.event`, `debug.ring` and `metric.label` are registered in `redact.DefaultSinks` but nothing calls them yet (audit `Detail` is still written as the caller gave it; only the correlation id is added); the wired sinks are `log` (the slog handler), `trace.attr` (child spans), `journey` and `agent.egress`. Wrapping the other writers and the completeness test that fails on an unwrapped writer is X43.3b, and that test is the gate before any of them is used. The telemetry middleware now takes ids through `corr.Begin`, so a traceparent that is not exactly W3C lower case 55 characters is replaced (it was lower-cased or accepted with extra fields before). Performance (same machine, `go test -bench`): one request log line 112 us and 875 allocations before, 18 us and 54 allocations after; a 64 KiB hostile log value 151 ms before, 2 ms after (the scan stops at twice the sink's `MaxString`, trigger words and byte features skip rules that cannot match, `redact/internal_test.go` proves the prefilters never change a result). The agent egress sink has its own caps: 256 KiB per string (the rest is dropped and marked `[truncated]`) and 2 MiB per call, the upstream caps (8 KiB context, 32 KiB tool output) stay the real bound. The allow list matches full dotted paths from the root of a value, only for values up to 128 bytes, never inside JSON text found in a string. Known limits: a secret split over two fields, and a keyword value with escaped quotes under several levels of JSON escaping inside a log message (attributes are walked as JSON and are covered).

Status after review pass 61 (R61-01 to R61-04): every optimization of the engine is a shortcut that must give the same result as the full rules, and a differential test enforces it (gates and prefilters on and off for every floor pattern and pattern class, caps on and off). Text with any non ASCII byte runs every rule, because Go's case folding (`(?i)` folds U+017F with s) and the look alike folding are not visible to byte features. Field names over 64 bytes are classified (not cached), over 1 KiB they are a secret. A JSON string is parsed within `MaxInput` before any scan cap, so member name rules still apply to members after a large value. Sampling note: `corr.Begin` ignores flags from outside, so a second Nebula process (the workflow executor, X41) that receives a request draws sampling again: one request can be sampled in one process and not in the other. Decide when the executor lands: either the executor takes the decision from a signed envelope field set by the control plane, or the executor samples on its own and links by trace id only.
