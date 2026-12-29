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

## X24.2 redesign (docs/UX-FLOWS.md, slices S1-S5)

- **One scope bar** (`data-testid=scope-bar`): data source, the kit `RangePicker` (the range is the shared `ctx.time`, docs/INTERFACES.md section 2c; "Shared range / Own range" unlinks the page), Options (time field, row limit; rarely needed), `Run` as the one primary action. No page title block: the nav item and the top bar already say where you are.
- **Results first, no input needed.** The page opens on the last 15 minutes (`ctx.time.setDefault`), runs once (banner `defaults-banner`, once, dismissible, remembered). When the first run is empty it widens once to 24 hours and says so (`widened-note`, "Back to ..."), without changing the shared range.
- **One query bar.** Plain words and `field:value` (`-field:value`, `field:>500`, `field:(a OR b)`, `"phrases"`) are a search that compiles to PPL (SQL for a SQL-only data source) in `logic.ts` (`parseSearch`, `compileSearch`, built on the quoting helpers of `_shared/src/ppl.ts`; the compiled text is shown on request, `compiled-ppl`). Text starting with `source=` or `|` is PPL, `SELECT` is SQL; the mode label (`query-mode`) shows it and forces one. Filters in the text are pills (`pill-N`), the assist list (`assist`: fields, values of the last result, recent, saved, "write it as PPL") opens on focus: Tab accepts, arrows plus Enter choose, Esc closes. Unknown fields with a close known one get "Did you mean" (`typo`, `apply-suggestion`). Saved queries live in the bar's Saved menu (`saved-open`).
- **Events list** (`event-row`: time, severity gutter, service, message; expand in place with Fields and JSON, pivots Open trace and Metrics for the service) or **Table** with chosen columns (`view-events`, `view-table`); 100 rows at a time as the list is scrolled. Keys: `/` focus the bar, `j` and `k` move, `o` or Enter opens, `t` trace, `m` metrics, `h` histogram.
- **States**: loading skeleton, `no-results` (names the search and range, "Widen to last 24 hours", `alt-count` from one cheap count query, "Remove the last term", "Clear the search"), `error` (query refused, Try again), `error-datasource` (data source did not answer, search kept, Try again, Test connection), `empty-no-datasource` (Install sample data, Add data source).
- **Remembered per user** (`ctx.storage`, key `explorer.prefs`): last data source, Events or Table, columns per data source, source (index or table) per data source, 20 recent searches, histogram shown, banner seen. The data pages open with the navigation as an icon rail (manifest `contributes.nav[].navMode: "rail"`, per-user override).

X24.3: the scope bar pieces (`range-link` toggle, `defaults-banner`, `widened-note`, Options button, title) are now the shared components in `extensions/_shared/src/scope.tsx` with `extensions/_shared/scope.css`; Metrics and Traces use the same ones, so the range follows you across the three pages. The Explorer keeps its own range logic in `store.ts` (same rules as `_shared/src/scope-state.ts`).

## Structure

- `web/src/logic.ts` pure: field stats, buckets, query rewriting, spans, share-link encoding. `tests/ext/explorer.test.mjs`.
- `web/src/store.ts` state and behaviour (the page, the commands and the tests all use it); it lives as long as the extension, so leaving the page keeps the query and the result.
- `web/src/app.tsx` the view, `web/src/index.ts` registration.

## Commands

Registered as agent actions, so they appear as `ext.nebula.explorer.<id>` in `window.nebula.commands` (docs/AUTOMATION.md): `set-query {text, datasource?, language?}`, `set-range`, `set-time-field`, `run` (returns a summary: row counts, fields, histogram, first row, diagnostics), `get-state`, `toggle-row`, `add-filter`, `share-link`, `open-saved`, and since X24.2 `set-mode` (auto, search, ppl, sql), `set-view` (events, table), `set-range-link` (follow the shared range or keep one of the page's own) and `add-column`; `save-query` and `delete-saved` are not declared safe, so a script needs a person's confirmation. The page also publishes a summary to the agent as context `explorer`.

## Tests

`tests/ui/explorer.spec.mjs`: a fake-backed suite that always runs (`tests/harness/fakedata.mjs`) and a suite on the live dev stack (`NEBULA_DEVDATA=1`, `docs/DEVDATA.md`; ClickHouse needs the password from the devdata env file; loopback is allowed through the operator setting `NEBULA_CONNECTORS_ALLOWED_RANGES=127.0.0.1/32`).

## Showing what a capped result hides (X25.dr-1)

A search returns at most the row limit (500 by default). The page says so: "Showing the newest 500 of 1,234 events. The row limit hides the rest. First match in 07:05 to 07:10, latest in 07:35 to 07:40." The total and the first and last match come from the histogram over the whole range (a plain search or PPL that keeps one row per event), so they are right even when the rows are not. For a plain search the page asks for the order by name (`| sort - @timestamp`, or `| sort + @timestamp` after **Show oldest first**), so the cap never decides which end you see. Typed PPL and SQL keep the order they were written in and the page does not claim one.
