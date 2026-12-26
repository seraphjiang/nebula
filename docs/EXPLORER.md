# Explorer extension (M8.6)

`extensions/explorer` (id `nebula.explorer`, route `/explorer`) is the log and table search page. It is an ordinary extension: it needs the permissions `datasource:*` and `kv`, and it talks to the server only through `ctx.data.listDatasources`, `ctx.api.fetch` (`/v1/query`, `/v1/query/analyze`, `/v1/query-languages`) and `ctx.storage`. The older `nebula.explore` sample is left as it was.

## What it does (and what it took from OpenSearch Dashboards Discover)

| Kept from Discover | How it works here |
|---|---|
| Query bar with a language switch | Tabs for the languages the selected datasource supports among PPL and SQL (`GET /v1/query-languages` intersected with the datasource's `queryLanguages`). Ctrl+Enter runs. |
| Query validation and hints | `POST /v1/query/analyze` after a short pause: line and column diagnostics, a one-line explanation, completion chips. Never blocks a run. |
| Time filter | Preset and custom range (`now-15m` or RFC 3339). Sent as `timeRange`; PPL also sends `timeField` (default `@timestamp`, editable). |
| Field list with top values | Built from the result frame: type, number of rows with a value, top 5 values with counts. For PPL, `+` and `-` add `where field = 'v'` (or `!=`). No index pattern: fields are whatever the query returns. |
| Histogram | A second query, `<your search> | stats count() by span(<timeField>, <interval>)`, only for plain PPL searches (no `stats`, `head`, `top`, ...). Otherwise it counts the returned rows and says so. Click a bar to zoom in. |
| Document table with expandable rows | First 8 columns, `Show more` pages of 100, an expanded row shows the full JSON. A row with `trace_id` links to `/traces/<id>?ds=<datasource>` (the Trace extension, M8.8, owns that page). |
| Saved queries | `ctx.storage`: scope `user` (only me) or `tenant` (the workspace; writing needs an admin). Keys `explorer.q:<id>`. |

Left out on purpose: saved objects, index patterns, the Discover sidebar of "selected" fields, per-field popover visualizations. Frames of shape `timeseries` draw a chart and `trace` frames draw a simple span list, so the page is not tied to log data.

## Structure

- `web/src/logic.ts` pure: field stats, buckets, query rewriting, spans, share-link encoding. `tests/ext/explorer.test.mjs`.
- `web/src/store.ts` state and behaviour (the page, the commands and the tests all use it); it lives as long as the extension, so leaving the page keeps the query and the result.
- `web/src/app.tsx` the view, `web/src/index.ts` registration.

## Commands

Registered as agent actions, so they appear as `ext.nebula.explorer.<id>` in `window.nebula.commands` (docs/AUTOMATION.md): `set-query {text, datasource?, language?}`, `set-range`, `set-time-field`, `run` (returns a summary: row counts, fields, histogram, first row, diagnostics), `get-state`, `toggle-row`, `add-filter`, `share-link`, `open-saved`; `save-query` and `delete-saved` are not declared safe, so a script needs a person's confirmation. The page also publishes a summary to the agent as context `explorer`.

## Tests

`tests/ui/explorer.spec.mjs`: a fake-backed suite that always runs (`tests/harness/fakedata.mjs`) and a suite on the live dev stack (`NEBULA_DEVDATA=1`, `docs/DEVDATA.md`; ClickHouse needs the password from the devdata env file; loopback is allowed through the operator setting `NEBULA_CONNECTORS_ALLOWED_RANGES=127.0.0.1/32`).
