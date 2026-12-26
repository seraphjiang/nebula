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

## Structure

- `web/src/logic.ts` pure: ranges and steps, series from frames, cursor context and completion insertion, share links, saved model. `tests/ext/metrics.test.mjs`.
- `web/src/api.ts` the calls (query, names, values) used by the page and the agent tool.
- `web/src/store.ts` state and behaviour (page, commands and tests all use it); it lives as long as the extension, so leaving the page keeps the queries and the result.
- `web/src/app.tsx` the view, `web/src/agent.ts` and `ChartBlock.tsx` the agent side, `web/src/index.ts` registration.

## Agent surface

- **Tool `promql_query`** (`readOnly`, so it runs without asking): `{expr, datasource?, mode?, from?, to?, step?}` returns the datasource, executed query, series count and, per series (first 20), points, min, max, last and average, never raw points. It uses the user's own API call, so scopes, the datasource allowlist, cost guards and audit apply. The host audits that it ran, never its input.
- **Renderer `chart`** (`ext:nebula.metrics.chart`): props `{title?, expr?, datasource?, from?, to?, step?, unit?, kind?, series?}`. With `series` ([epoch ms, value] points) it draws without a request; with `expr` it queries as the user. Props are validated against the manifest schema first.
- **Slash command `/promql <expr>`**: a short text summary.
- **Context** `metrics`: datasource, queries (with diagnostics), mode, range, step, unit, status and series statistics.
- **Commands** (`window.nebula.commands`, `ext.nebula.metrics.*`): `set-query`, `add-query`, `remove-query`, `set-datasource`, `set-mode`, `set-range`, `set-step`, `set-unit`, `run`, `zoom`, `reset-zoom`, `get-state`, `copy-promql`, `share-link`, `open-saved`; `save-query` and `delete-saved` are not declared safe, so a script needs a person's confirmation. The tool is a command too (`ext.nebula.metrics.promql_query`). No command input carries a credential: datasource credentials stay in the vault and automation cannot set them.

## Tests

- `tests/ext/metrics.test.mjs`: logic and the store against a fake context (ranges, series, completions, label values narrowed by metric and cached, parallel queries with partial errors, zoom, saved and shared round trips, the tool).
- `tests/unit/metrics-agent.test.mjs`: the real host: registrations gated by `agent:contribute` and the manifest, tool run audited without its input, bad input refused before the network, a scripted model that finds the tool in the page context and then renders the chart block, the slash command.
- `tests/ui/metrics.spec.mjs` with `tests/harness/fakeprom.mjs`: always runs, against a fake Prometheus: chart, legend, tooltip, data table, axe in light and dark, completions and label values, instant, step and unit, queries A and B, drag and keyboard zoom, error and empty states, commands, bad share links, a scripted model driven only by the page context and commands, private and shared saved queries with their owner, a viewer's refusal, no datasource.
- The same file has a suite on the live dev stack (`NEBULA_DEVDATA=1`, Prometheus on 127.0.0.1:19090 with the backfilled demo metrics, `docs/DEVDATA.md`; loopback allowed through `NEBULA_CONNECTORS_ALLOWED_RANGES=127.0.0.1/32`). The demo data ends when it was seeded, so those tests take the three hours before the newest sample instead of "now".
- Size budget: `tests/ext/size.test.mjs` (`extensions/metrics`, includes the kit and the charts entry).
