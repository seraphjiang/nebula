# Metrics extension (M8.7)

`extensions/metrics` (id `nebula.metrics`, route `/metrics`) is the PromQL page. It is an ordinary extension, not part of the core: it needs the permissions `datasource:*`, `kv` and `agent:contribute`, and talks to the server only through `ctx.data` (metric and label names), `ctx.api.fetch` (`/v1/query`, `/v1/query/analyze`) and `ctx.storage`. Charts come from `@nebula/ui/charts` (`docs/CHARTS.md`).

## What it does (and what it took from Grafana Explore and Perses)

| Idea | How it works here |
|---|---|
| Query editor with feedback | One or more PromQL queries (A to F). `POST /v1/query/analyze` after a short pause: line and column diagnostics, a one-line explanation, completion chips. Metric and label names come from the datasource (`labelValues` of `__name__`, `labels` through the datasource query API) and are passed to analyze as context. Inside a label value (`up{job="de`) the values of that label, narrowed by the metric before the brace, are fetched and offered. Diagnostics never block a run. |
| Instant and range | A toggle. Range charts the series over the time range; instant evaluates at the end of the range and shows the latest value per series as bars (a table underneath). |
| Range picker and step | The shared preset and custom range picker (`now-1h` or RFC 3339), a step list (auto, 15s to 1h; auto shows the resolution the server will probably pick). The step goes to `/v1/query` as `step`; the server may raise it and says so in a warning, which is shown. |
| Several queries and series | Queries run in parallel; a failed one shows its error without hiding the others. All series share one chart and legend, named `A: ...` when there is more than one query. Legend buttons hide series (Shift shows only one). |
| Zoom | Drag on the chart (or Enter twice with the arrow keys): the range becomes the selection and the queries run again; `Reset zoom` goes back one level. |
| Units | A unit selector (number, percent, percent of 1, seconds, milliseconds, bytes, requests per second) formats axis, tooltip, legend table and instant values. |
| Copy and share | `Copy as PromQL` copies the active query. `Copy link` copies `/metrics?ds=..&q=..&q=..&mode=..&from=..&to=..&step=..&unit=..` and puts it in the address bar; reading a link checks every field and drops what is invalid (nothing runs on load). |
| Saved queries | `ctx.storage` keys `metrics.q:<id>`, scope `user` (only me) or `tenant` (workspace; writing needs an admin). Every saved query records its **owner** (the user id) and the list shows it. |
| States | Loading skeleton, empty (no datasource, nothing run yet, no series), error with the server's message, partial error (one of several queries failed). |

Left out on purpose: alerts, exemplars, recording rules, dashboards (M8.10 saves panels from here), per-series colour overrides.

## X24.3 redesign (docs/UX-FLOWS.md, slices S6 and S9 for Metrics)

- **Answer first.** The page opens on a chart with no input: the person's last builder for this data source, else the first template the metric names allow (request rate: `sum by (service) (rate(<counter>_total[5m]))`, else a p95 of a `_bucket` histogram, else `up`). The range is the shared `ctx.time` range (default last hour); if the first result is empty it widens once to 24 hours and says so (`widened-note`, "Back to ..."). A banner (`defaults-banner`, once, remembered, `dismiss-banner`) says what is shown. Changing anything yourself removes it.
- **One scope bar** (`scope-bar`): data source, the kit `RangePicker` with "Shared range / Own range" (`range-link`), Options, Run. No page title block. Options (`options`) holds Step (`step-select`), Unit (`unit-select`), chart type (`kind-*`) and Range/Instant (`mode-range`, `mode-instant`), which used to sit in the toolbar.
- **Builder by default** (`builder`): starting points (`template-request-rate`, `template-latency-p95`, `template-cpu`, `template-memory`, `template-targets-up`), Metric (`b-metric`, a typed field with the datasource's metric names), Show (`b-fn`: rate, increase, value, p50, p95, p99; percentiles only for `_bucket` metrics), Combine (`b-agg`: sum, average, maximum, minimum, none), Group by (`group-<label>`), label filters as pills (`filter-add-open`, `filter-label`, `filter-op`, `filter-value`, `filter-add`, `filter-pill-N`, `filter-remove-N`). The chart follows each change. The PromQL it compiles to is always shown (`compiled-promql`); `edit-promql` switches query A to text (`query-text-A`); `to-builder` goes back only when the text has the builder's shape, otherwise `no-builder` says so. A link, a saved query or a pivot whose PromQL has that shape opens in the builder (a pivot from Traces arrives as a visible `service` filter pill). Queries B to F stay PromQL rows. Compile and parse: `web/src/builder.ts` (label values are escaped, metric and label names validated; `tests/ext/metrics.test.mjs`).
- **Range**: a range in a link, a saved query or the one automatic widening belongs to this page only (`override`); a range that equals the one in force is not an override. Zoom (drag on the chart) sets the range, shared while linked, and `Reset zoom` goes back.
- **Pivots**: "Traces for <service>" (`traces-link-<service>`) opens `/traces?service=...` bound to that exact address (`_shared/src/links.ts`); the range travels in the link only when this page's range is its own. From Traces, "Metrics for <service>" opens the builder with that service as a filter.
- **Errors** are plain: PromQL parse errors read "The PromQL could not be read: ..." with the datasource's text behind `Details`.
- Remembered per user (`ctx.storage`, key `metrics.prefs`): last data source, the builder per data source, banner seen.

## Standard monitoring sets (X40)

The sample data carries the metrics a team normally watches, under their OpenTelemetry names (Prometheus form) and the exporter equivalents, so the
Metrics page can be tried on them and the dashboard templates (`otel-red`, `otel-host-use`, `otel-k8s-cluster`, `otel-runtime`, `otel-db-client`) have something to draw.
The full tables (OTel name, Prometheus name, unit, what it tells you, what to alert on) are in `docs/SAMPLE-DATA.md` under "Standard monitoring sets".
To watch the same things on a real system: host metrics from the OTel `hostmetrics` receiver or node_exporter; pods, containers and nodes from `kubeletstats`
(or cAdvisor); deployments, pod phase and restarts from `k8s_cluster` (or kube-state-metrics); the JVM from the OTel Java agent's runtime metrics, Go from the
Prometheus Go client or the OTel Go runtime instrumentation; databases from the client instrumentation's `db.client.operation.duration`; services from
`http.server.request.duration` and `http.server.active_requests`.

Starting points to type in the Metrics page (prefix `sample_` in the demo):

| Question | PromQL |
|---|---|
| CPU used per node | `1 - avg by (instance) (rate(sample_node_cpu_seconds_total{mode="idle"}[5m]))` |
| Memory used per node | `1 - sample_node_memory_MemAvailable_bytes / sample_node_memory_MemTotal_bytes` |
| Filesystem fullness | `1 - sample_node_filesystem_avail_bytes / sample_node_filesystem_size_bytes` |
| Unavailable replicas | `sum by (deployment) (sample_kube_deployment_spec_replicas - sample_kube_deployment_status_replicas_available)` |
| Restarts in the last hour | `sum by (pod) (increase(sample_kube_pod_container_status_restarts_total[1h]))` |
| Pod memory against its limit | `max by (pod) (sample_container_memory_working_set_bytes) / on (pod) max by (pod) (sample_kube_pod_container_resource_limits{resource="memory"})` |
| JVM old gen against its limit | `sample_jvm_memory_used_bytes{jvm_memory_pool_name="G1 Old Gen"} / sample_jvm_memory_limit_bytes{jvm_memory_pool_name="G1 Old Gen"}` |
| Database p95 | `histogram_quantile(0.95, sum by (le, service_name, db_operation_name) (rate(sample_db_client_operation_duration_seconds_bucket[5m])))` |
| In-flight requests | `sum by (service) (sample_http_server_active_requests)` |

## Structure

- `web/src/logic.ts` pure: ranges and steps, series from frames, cursor context and completion insertion, share links, saved model. `tests/ext/metrics.test.mjs`.
- `web/src/api.ts` the calls (query, names, values) used by the page and the agent tool.
- `web/src/store.ts` state and behaviour (page, commands and tests all use it); it lives as long as the extension, so leaving the page keeps the queries and the result.
- `web/src/builder.ts` pure: the builder model (compile to PromQL, parse back, templates, plain description); `web/src/builderview.tsx` its view; the shared scope bar pieces and the page side of `ctx.time` are in `extensions/_shared/src/scope.tsx` and `scope-state.ts`.
- `web/src/app.tsx` the view, `web/src/agent.ts` and `ChartBlock.tsx` the agent side, `web/src/index.ts` registration.

## Agent surface

- **Tool `promql_query`** (`readOnly`, so it runs without asking): `{expr, datasource?, mode?, from?, to?, step?}` returns the datasource, executed query, series count and, per series (first 20), points, min, max, last and average, never raw points. It uses the user's own API call, so scopes, the datasource allowlist, cost guards and audit apply. The host audits that it ran, never its input.
- **Renderer `chart`** (`ext:nebula.metrics.chart`): props `{title?, expr?, datasource?, from?, to?, step?, unit?, kind?, series?}`. With `series` ([epoch ms, value] points) it draws without a request; with `expr` it queries as the user. Props are validated against the manifest schema first.
- **Slash command `/promql <expr>`**: a short text summary.
- **Context** `metrics`: datasource, queries (with diagnostics), query mode and builder (with a plain description), mode, range and whether it is shared, step, unit, status and series statistics.
- **Commands** (`window.nebula.commands`, `ext.nebula.metrics.*`): `set-query`, `add-query`, `remove-query`, `set-datasource`, `set-builder` (X24.3: `template`, or `metric`, `fn`, `agg`, `by`, `filters`; `queryMode` builder or promql), `set-mode`, `set-range` (`linked: false` keeps an own range),  `set-step`, `set-unit`, `run`, `zoom`, `reset-zoom`, `get-state`, `copy-promql`, `share-link`, `open-saved`; `save-query` and `delete-saved` are not declared safe, so a script needs a person's confirmation. The tool is a command too (`ext.nebula.metrics.promql_query`). No command input carries a credential: datasource credentials stay in the vault and automation cannot set them.

## Tests

- `tests/ext/metrics.test.mjs`: logic and the store against a fake context (ranges, series, completions, label values narrowed by metric and cached, parallel queries with partial errors, zoom, saved and shared round trips, the tool).
- `tests/unit/metrics-agent.test.mjs`: the real host: registrations gated by `agent:contribute` and the manifest, tool run audited without its input, bad input refused before the network, a scripted model that finds the tool in the page context and then renders the chart block, the slash command.
- `tests/ui/metrics.spec.mjs` with `tests/harness/fakeprom.mjs`: always runs, against a fake Prometheus: chart, legend, tooltip, data table, axe in light and dark, completions and label values, instant, step and unit, queries A and B, drag and keyboard zoom, error and empty states, commands, bad share links, a scripted model driven only by the page context and commands, private and shared saved queries with their owner, a viewer's refusal, no datasource.
- The same file has a suite on the live dev stack (`NEBULA_DEVDATA=1`, Prometheus on 127.0.0.1:19090 with the backfilled demo metrics, `docs/DEVDATA.md`; loopback allowed through `NEBULA_CONNECTORS_ALLOWED_RANGES=127.0.0.1/32`). The demo data ends when it was seeded, so those tests take the three hours before the newest sample instead of "now".
- X24.3: `tests/ext/metrics.test.mjs` (builder round trips, hostile values, templates, first open, shared range, auto-widen), `tests/ui/metrics.spec.mjs` (builder commands) and `tests/ui/data-ux.spec.mjs` (first open, builder, shared range across the three pages, pivots with the same range).
- Size budget: `tests/ext/size.test.mjs` (`extensions/metrics`, includes the kit and the charts entry).
