# Trace extension (M8.8)

`extensions/trace` (id `nebula.trace`, routes `/traces` and `/traces/:id`) searches distributed traces and reads one trace as a span waterfall. It is an ordinary extension: permissions `datasource:*`, `kv` and `agent:contribute`; it talks to the server only through `ctx.data.listDatasources`, `ctx.api.fetch` (`POST /v1/query`) and `ctx.storage`.

## What it does (and what it took from Jaeger UI, Grafana Tempo and OpenSearch Observability traces)

| Idea | How it works here |
|---|---|
| Search by service, operation, duration range, status, tags, time range (Jaeger search form, Tempo search) | A form; the filters are turned into a query for the datasource type (below). Results list: start, root span, trace id link, span and error counts, duration bar. |
| Trace timeline (Jaeger, Tempo) | One SVG `role="tree"`: a row per span, indent by depth, collapse and expand, a bar placed on the trace's time axis, errors marked with a warning glyph and the danger colour, the critical path outlined. Keyboard: Up/Down/Home/End move, Left/Right collapse, expand or go to parent/child, Enter selects, `*` expands all. |
| Span detail (all three) | Service, status, kind, offset, duration and self time, ids, attributes, events (an `events` array inside the attributes). |
| Trace to logs (Tempo "logs for this span", Grafana Explore split) | Log lines with the trace id (or the selected span id) queried through `/v1/query` on the same datasource (or another one chosen under "Where the data lives"); "Open in Explorer" opens the Explorer with the same query (it fills the editor, it does not run). |
| Service RED panel (Jaeger "monitor", Tempo service graph metrics) | Per service over the range from server spans: requests, rate, error ratio, p50/p95/p99. |
| Dependencies (Jaeger "System architecture", Tempo service graph) | A list `caller -> callee` with calls, errors and average duration, derived from the latest 5000 spans of the range; only calls whose two ends are both in that sample count. Not a graph drawing: a list is readable, sortable and testable. |

## X24.3 redesign (docs/UX-FLOWS.md, slices S7 and S9 for the list)

- **The list opens by itself** on the latest traces (newest first, duration bars) over the shared `ctx.time` range (default last hour, `ctx.time.setDefault` only while the list is shown). An empty first list widens once to 24 hours with a way back (`widened-note`); a banner (`defaults-banner`, once, remembered under `trace.prefs`) says what is shown.
- **One scope bar** (`scope-bar`): data source, the kit `RangePicker` with "Shared range / Own range" (`range-link`), Options (`options`), Search. **A plain filter bar** (`filter-bar`) under it: Service (`f-service`, suggestions from the service table), Status (`f-status`), Slower than (`f-min`, `500`, `500ms`, `1.5s`, `2m`). They apply on change or Enter; `clear` empties them. Operation (`f-operation`), Max duration (`f-max`), Limit (`f-limit`), Tags (`f-tags`) and "Where the data lives" moved under Options; the "List latest traces" and quick filter chips are gone because the page is never empty.
- A changed shared range runs the search again; "Own range" keeps this page's. A range in a link is this page's own unless it is the one in force.
- **Pivots** (bound to the exact destination, `_shared/src/links.ts`): "Metrics for <service>" from a row, the Services table or a trace opens Metrics with that service as a filter and the same range; Metrics' "Traces for <service>" opens `/traces?service=...` and searches.
- Commands: `set-range-link` is new; `set-range` changes the shared range while linked. Context for the agent (`trace_state`) is unchanged.

## Phones (X25.28, X25.29)

- **Phone targets**: at 640 px and below every control is at least 40 x 40 px (kit rules in `packages/ui`, the extension's own in `web/src/style.css`); `scripts/ux-metrics.mjs` records the smallest control of each screen as `minTarget`, and `tests/ui/x25-phone.spec.mjs` asserts it at 390.
- **The list**: the summary is one line of four figures (it scrolls sideways when it must); a trace is a grid of 40 px cells (name, trace id, row menu) then start and duration, then spans and errors. The row menu is a cell of its row.
- **The waterfall** is drawn stacked when its panel is under 560 px: each span is two lines (name with its duration, then the bar over the whole width), the figure is as wide as the panel (no sideways scroll), names are cut with an ellipsis only at the end when they do not fit, and a row is 46 px high. Wider panels keep the label column and bars side by side; a figure that still has to scroll shows a shadow at the edge that has more.
- Counts use `plural()` (`extensions/_shared/src/count.ts`): "1 error", "2 errors".

## Queries per datasource type

All go through `POST /v1/query`; nothing is concatenated from raw user text.

- **OpenSearch** (PPL, default indices `otel-traces-demo` and `otel-logs-demo`, configurable): `source=<index> | where <conditions> | eval err = if(upper(status_code) = 'ERROR', 1, 0) | stats count(), sum(err), max(duration_ms), min(@timestamp) by trace_id | ... | head N`. Values go through the scanner helpers in `extensions/_shared/src/ppl.ts` (`stringLiteral`, `fieldRef`; the same code that builds the Explorer's filters). The aggregate covers only the matching spans, so a second query reads the root spans of the listed traces. The error flag uses `upper(status_code) = 'ERROR'` inside `eval` and the root spans are read with two `where` commands: found on the live stack, OpenSearch 2.17 PPL evaluates `if(status_code = 'ERROR', ...)` on a keyword field as false and does not parse a parenthesised `or` group after `and`. A trace by id uses `shape: "trace"` with `traceColumns` mapping the index columns to the frame contract.
- **ClickHouse** (SQL, default tables `otel.otel_traces` and `otel.otel_logs`): the filters are `{name:Type}` bound parameters in the request `params`; the time range uses `{from}` and `{to}`; a trace by id is `WHERE TraceId = {traceId:String}`. The search lists whole traces (`TraceId IN (SELECT ... matching spans)`), so spans, errors and duration cover the full trace.
- Index and table names are validated (`[A-Za-z0-9_.*-]` for an index, `db.table` identifiers for ClickHouse); trace and span ids must be hex before they appear in any query text (the Explorer link writes them in, the Explorer has no parameters).
- Tag keys are the attribute keys as stored (`http_route` in the OpenSearch demo data, `http.route` in ClickHouse's); values are matched exactly.

## Deep links

`/traces/<traceId>?ds=<datasource id or name>` opens the waterfall (the Explorer's trace links point here). Without `ds` the current datasource is used. A bad id or unknown datasource shows a message and sends nothing.

## Commands and agent

Registered as agent actions, so they appear as `ext.nebula.trace.<id>` in `window.nebula.commands` (docs/AUTOMATION.md); all are read-only and `safe`: `set-datasource`, `set-range`, `search`, `open-trace` (navigates and returns a description), `select-span`, `toggle-span`, `expand-all`, `collapse-all`, `load-logs`, `load-services`, `load-dependencies`, `get-state`. Registry commands: `nebula.trace.open`, `nebula.trace.services`. The page publishes context `trace` (search summary, open trace, selected span; attribute values and log bodies are not included).

Agent extension points (M2g, `contributes.agent`): tools `find_traces` and `get_trace` (read-only), context provider `trace_state`, renderer `waterfall` (`{traceId, datasource?}` renders a waterfall in a message, with its own store), slash command `/trace <id>`.

## Journey telemetry: the Traces page as the worked example (X33.2)

Off in production. When an operator sets `telemetry.journey.mode` (docs/CONFIG.md) the shell and the Traces page record a person's steps: which page, which action, what the code expected and what happened. The convention is `nebula.journey` v1 (docs/REPLAY.md section 2); this is what a real session on the Traces page produces:

| Step | Who emits it | Target | Expected | Observed |
|---|---|---|---|---|
| Open `/traces` (first page load, then every navigation) | shell | `nav:nebula.trace` | route `/traces` | route `/traces` |
| Press Search | `nebula.trace` | `search` (class `read`) | count of rows `some` | count `some` or `none` (a `mismatch` step) |
| Pick a time range | `nebula.trace` | `time-range`, enum value such as `now-1h` | none | none |
| Open a trace | `nebula.trace` then shell | `trace-open`, then `nav:nebula.trace` on `/traces/:id` | route `/traces/:id` | route `/traces/:id`, param `id` as a keyed hash |
| Select a span | `nebula.trace` | `span-select` | none | none |

What is never recorded: the query parameters except the registered `from` and `to` (relative ranges only), service names, operation names, tags and anything typed (a typed filter is not even a step: only the Search press is, with no text), trace ids (only a 12 character keyed hash made on the server), the URL fragment, response data, titles. Registration lives in `store.ts` (`registerFields`): `/traces` has `from` and `to`, `/traces/:id` has `id` as `id-hash`. The server has the same registry and ignores whatever else arrives (`core/server/journey/fields.go`).

Privacy notes (the text an admin sees before turning it on): "Nebula will record the pages you open and the actions you take (page, action, expected and observed result, allowlisted parameters). It does not record what you type, query text, names or data values. Kept 7 days by default (at most 30). While it is on, every signed-in person sees an indicator in the top bar and can pause recording for themselves. People see their own journeys; tenant admins can see everyone's, and each such read is written to the audit log. Nothing is recorded on the sign-in page." Defaults (user confirmed): off in production, local in dev and test; recording to the server is the operator's explicit choice.

The wrapper is `extensions/_shared/src/telemetry.ts` (`track`, `registerFields`): `ctx.journey` is a no-op unless the manifest asks for `journey:emit` and the mode is not `off`. Tests: `tests/ext/telemetry.test.mjs` and `tests/ui/journey-telemetry.spec.mjs` (real clicks in `local`, nothing in `off`, canary values never stored in `server`).

## Structure

- `web/src/model.ts` pure: spans from frames, tree, critical path, self time, trace rows, RED, dependencies, formatting.
- `web/src/queries.ts` pure: the request builders per datasource type and the validation.
- `extensions/_shared/src/scope.tsx` and `scope-state.ts` hold the scope bar pieces and the page side of `ctx.time` (Explorer, Metrics and Traces).
- `web/src/store.ts` state and behaviour, shared by the pages, the commands and the tests; `web/src/waterfall.tsx`, `web/src/app.tsx`, `web/src/index.ts`.
- Critical path: from the root that ends last, repeatedly the child that ends last. An approximation that is right for the usual call tree and cheap; spans that run in parallel but end earlier are not on it.

## Tests

`tests/ext/trace.test.mjs` (model, query builders with injection cases, store with a fake context, first open, duration units, shared range, auto-widen), `tests/ui/data-ux.spec.mjs` (X24.3: first open, filter bar, range across pages, pivots), `tests/ui/trace.spec.mjs`: an always-on suite against a fake OpenSearch that answers the trace queries (`tests/harness/faketrace.mjs`) with axe checks in light and dark and keyboard navigation of the waterfall, a scripted-model test using only commands, and a suite on the live dev stack (`NEBULA_DEVDATA=1`, `docs/DEVDATA.md`) for OpenSearch and ClickHouse.

## Changes around this time (X25.dr-2)

Alerting, Traces and Metrics show **Changes around this time**: up to three deploy or release lines found in the logs shortly before the time on screen (an alert's firing time, or the page's range looked at from six hours back). Nothing is built in about a product: a change is a log line whose body contains one of a list of words (default `deploy`, `release`, `rollout`, `rollback`, `upgrade`, any case: OpenSearch like ignores case). The setting is the user value `changes.config` of the extension, `{ "datasource": "<name or id>", "source": "<index or table>", "words": ["deploy", ...] }`; without it the default OpenSearch or ClickHouse data source and the demo log source are read, and Traces uses its own configured logs source. A missing logs source, a refusal or no match draws nothing. The extensions that show it ask for `datasource:opensearch`, `datasource:clickhouse` and `kv`.
