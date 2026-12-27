# UX flows and information design (Explorer, Metrics, Traces, cross-signal)

Status: proposal for the product owner. No product code was changed. Request: `docs/REQUIREMENTS.md`, "UX flow and information design" (2026-12-27). Prototypes (static HTML, real tokens from `packages/ui`): `docs/ux/proto/index.html`; screenshots (webp, light/dark, 1440/390): `docs/ux/proto/shots/`.

Method: I read the current screens (`docs/ux/after3/`: Explorer, Metrics, Traces list and detail), `docs/UX-CRITIQUE-2.md`, `docs/EXPLORER.md`, `METRICS.md`, `TRACE.md`, and compared with OpenSearch Dashboards Discover, Kibana Discover, Grafana Explore, Honeycomb, Datadog Logs Explorer, Splunk Search and Linear (from knowledge, nothing copied).

## 0. Diagnosis: why today's screens feel wrong

The previous critiques fixed craft (spacing, tokens, mobile). What remains is structure. In every data page the **form comes first and the answer last**:

| Page today | What the eye lands on | Problem |
|---|---|---|
| Explorer | Page title and subtitle, then a toolbar with datasource, 5 range buttons, Custom, a "TIME FIELD" text input, Run; then a PPL/SQL tab strip, then an empty-looking textarea | 4 decisions (datasource, range, time field, language) before any data; results start at y=370 of 900 and the table is cut off at 4 rows |
| Metrics | Title, subtitle, then a three-row control block (source, range, Range/Instant, step, unit, chart type) then a PromQL textarea | 8 controls before the chart; the user must know PromQL to get anything; chart starts at y=455 |
| Traces | Title, a 7-field search form (service, operation, status, min/max duration, limit, tags textarea), then an empty state saying "press Search" | Nothing is shown until the user fills a form or clicks "List latest traces"; the Jaeger form is the weakest part of Jaeger |
| Trace detail | A "< Traces" link, title, chips, buttons, a 2-row timeline, then two cards below | The timeline is the answer but it is a 2-row strip and the span detail is pushed below it; right half empty |

Common causes: (1) no defaults that run, (2) every option has equal visual weight, (3) sections stacked vertically so results sink below the fold, (4) each page re-asks datasource and range and forgets the answer when you leave, (5) the three signals are three separate apps with link-outs ("Open in Explorer", "Metrics for frontend") that carry a query but not the context (time window, filters).

## 1. Principles (apply to every screen)

1. **Answer first.** Every data page opens with a result on screen, produced by defaults. Zero input to first useful view.
2. **One scope bar.** Datasource, time range, refresh, and the one primary action live in one sticky bar, identical in Logs, Metrics and Traces. Choices are remembered per user and per page and carried across pages.
3. **One query bar, no mode tabs.** A single input; structure appears as pills; the language is a detail the user can reveal, not a prerequisite.
4. **Click beats type.** Every value on screen (field value, service name, span, series, histogram bar) can be clicked to filter, pivot or zoom.
5. **Progressive disclosure.** Rare knobs (time field, limit, step, unit, chart type, tags) live under one "Options" per page with automatic defaults and are shown as a value only when changed.
6. **Density is a setting with a good default.** Rows are 28 px, one line, monospace only for data. Detail is on demand (expand), not in the list.
7. **Never lose the user's place.** State survives navigation (it already does in the store); pivots carry context; back returns to the exact earlier view.

## 2. Shared scope bar and shell (applies to all four journeys)

```
[nav rail 56px] | Logs   [ otel-logs ▾ ] [ Last 1 hour ▾ ] [ Off ▾ ]  ....  Share   [ Run  Ctrl Enter ]
```

- **Nav rail collapsed by default on data pages** (the shell already has hide/expand, per user, M2e). 192 px more width for results. Expanded on Home/Admin.
- **Page title is the signal name** ("Logs", "Metrics", "Traces") inside the bar; delete the large title plus description block (about 90 px of height).
- **Datasource chip**: lists only datasources that fit this signal (logs/traces: OpenSearch/ClickHouse; metrics: Prometheus). Health dot. Last choice remembered per signal.
- **Range chip** (`Last 1 hour`): one picker everywhere with presets (5m, 15m, 1h, 6h, 24h, 7d), custom absolute with browser time zone and a UTC toggle, and "Compare to previous period" later. Typing `now-2h` is accepted. The range is **global per user session across the three signals** (so a pivot keeps the window), with an unlink icon in the picker to pin per page.
- **Refresh chip**: Off by default; 10s/30s/1m.
- **One primary button**, right, always `Run` (`Search` on Traces); Ctrl/Cmd+Enter. Everything else is a quiet text button (`Share`, `Save`).

Recommendation per question:

| Question | Recommendation | Why |
|---|---|---|
| Collapse the nav on data pages? | Yes, rail by default, expand with `[` | Results width is the scarcest resource; Linear, Datadog and Honeycomb all go icon-rail for work surfaces |
| Global or per-page range? | Global, with unlink | The cross-signal journey needs the same window; a mismatch is the top cause of "no data" confusion |
| Show the language (PPL/SQL/PromQL)? | As a small label inside the query bar, not tabs | Most users never need to name it; power users click it |

## 3. Explorer (logs)

### 3.1 Jobs and first minute

Jobs, in frequency order: (1) "what is happening / broke right now" (scan latest, narrow to errors); (2) "find this thing" (an id, a message, a customer); (3) "how bad and since when" (volume over time, grouped by field); (4) "what led up to it" (events around one event, then the trace). Rare: ad hoc analytics with PPL/SQL stats.

First minute story: user opens Logs. Without typing, they see the last 15 minutes of events from the default datasource, newest first, a histogram with errors in red, and a field list. A one-line banner says "Showing the latest events from otel-logs for the last 15 minutes. Nothing to fill in; change datasource or range any time." They see red rows, click `severity_text` -> top values popover -> click `+` on ERROR. The histogram and list narrow; a pill `severity:ERROR` appears. They click the payment spike bar (drag to zoom), expand one event, and click **Open trace**. Prototype: `explorer-first-run.html`, `explorer-results.html`.

### 3.2 Information architecture (top to bottom, with relative size)

1. **Scope bar** (52 px, fixed).
2. **Query bar** (44 px; grows to 3 lines for multi-line PPL). The visual anchor: the only large bordered input, focus ring, `/` focuses it.
3. **Histogram** (about 90 px, full width). Events over time, errors stacked in danger colour, drag to brush, click to zoom. Always visible; collapsible with `h`.
4. **Body, two columns**: **field sidebar 232 px** (left, collapsible, resizable) and **events list** (rest, about 65% of the screen height). The eye lands on: the red severity gutters in the list, then the histogram spike, then the query bar.

Deliberate rank: list > histogram > fields > query chrome. Today the chrome outweighs the data.

### 3.3 Data presentation (recommendation and why)

| Question | Recommendation | Why |
|---|---|---|
| Table or events list? | **Events list by default** (one line per event: time, severity, service, message), **Table** as a toggle for chosen columns | Logs are read as sentences; a table of 8 truncated columns hides the message (the current screen cuts the body and trace_id). OSD Discover's new default and Datadog both do this |
| Which columns by default? | Auto-detected from OTel semantic conventions: `@timestamp`, `severity_text`, `service.name`, `body`; for unknown schemas the first timestamp, first low-cardinality string, longest string | A zero-config useful default; remembered per datasource |
| Column management | In the sidebar: hover a field shows `+` (add column); in Table mode drag header to reorder, header menu to remove; "Columns 4" menu to reset | One obvious gesture, discoverable on hover |
| Field summary | Sidebar groups: Columns, Common (coverage over 50%), All fields; each row shows type glyph and coverage %; click opens a popover with the **top 5 values with percentage bars** and `+` / `-` filter buttons, "Add as column", "Visualize" | Replaces typing `where field='x'`; matches Discover's field popover without its per-field charts |
| Expanded row | Inline under the row (not a flyout), tabs `Fields` (key/value with `+`/`-` per field) / `JSON` / `Context` (events before and after); pivot buttons: Open trace, Metrics for service, Events around this one, Copy | Keeps place in the list; the pivots are the cross-signal entry |
| Time | Show `HH:mm:ss.SSS` in the row, full date in the tooltip and in the expanded row; zone is the browser zone with a visible label in the range picker; UTC toggle | Dates in every row waste 90 px |
| Highlighting | Matched search terms in `<mark>`; severity as left gutter (3 px) plus a small caps label; ERROR red, WARN amber, others muted; no coloured rows | Scan by the gutter; text stays legible in both themes |
| Density | 28 px rows, one line, message truncates with ellipsis; `Wrap` toggle in the header; density from the user's global density setting | Matches Datadog/Linear compactness |
| Histogram | Stacked by severity group (error vs other), interval auto (about 60 buckets) and shown ("1 min buckets"); respects the query | Shows both volume and the failing fraction in one chart |
| Paging | Infinite scroll by 100 with a sticky "Showing 100 of 1,842" footer; no "Show more" button | Matches the mental model of a log tail |
| Tail / live | `Live` option in Refresh chip (later) | Common job, deferred |

### 3.4 Input model

Minimum input to a first useful result: **none**. Defaults: datasource = last used for this signal, else the first healthy logs datasource, else sample data prompt; range = last 15 minutes; query = empty (everything); fields = auto columns; time field = the datasource's declared timestamp (never asked); limit = 100 with infinite scroll.

**Single smart query bar** (`explorer-assist.html`). Typing modes are inferred, never selected:
- plain words -> full-text over `body` (and message fields), highlighted;
- `field:value`, `field:>500`, `-field:value`, `field:(a OR b)` -> a **filter pill** (editable, removable, click to negate);
- starts with `source=` or `|` -> **PPL**; starts with `SELECT` -> **SQL**; the label inside the bar shows `Search` or `PPL` or `SQL`, clickable to force. The server's existing `analyze` endpoint continues to validate PPL/SQL and supplies diagnostics; the plain-search mode compiles to PPL (`where` clauses) client-side with the existing builders (`extensions/_shared/src/ppl.ts`), so one backend.
- Assist dropdown opens on focus or typing: **Fields** (name, type, top values), **Recent**, **Saved**, **Write it as PPL**; footer with key hints and "Compiles to PPL: show". Empty-focus shows Recent and Saved first.
- **Saved queries** are not a section on the page; they are in the bar (star icon, and "Save" in the scope bar). Scope (me/workspace) is a toggle in the save dialog, default "me".
- Errors: inline underline with column and a one-line suggestion ("Did you mean severity_text?"), never blocking Run.
- Remembered per user: datasource, range, columns per datasource, sidebar open/width, histogram open, list/table, last 20 queries (Recent).

Progressive disclosure (under `Options` in the scope bar overflow, shown as a chip only when non-default): time field, limit, sort, wrap, timezone. Language switch is never needed.

### 3.5 Keyboard flow

`/` focus query bar; `Ctrl/Cmd+Enter` run; `Esc` closes assist then blurs to the list; `j`/`k` move row; `Enter` or `o` expand; `x` toggle selection; `f` open fields search; `c` add column for the focused field; `[` toggle nav rail; `]` toggle fields sidebar; `h` toggle histogram; `t` open trace for the focused row; `m` metrics for its service; `g l`/`g m`/`g t` go to Logs/Metrics/Traces; `Ctrl+K` palette (commands already exist as `ext.nebula.explorer.*`).

### 3.6 States

Empty, loading, error and no-result are in `states.html`. Rules: name the cause, keep what the user typed, offer the next best action as buttons.
- **No datasource**: "Install sample data" (primary) / "Add data source". Sample data deep-links to the installer and returns here.
- **Loading**: rows skeleton under the (kept) histogram of the previous query dimmed; "Searching otel-logs..." with Cancel; never a blank page.
- **No results**: "No events match severity:ERROR service:payment in the last 15 minutes. The same search finds 214 in the last 24 hours" with `Widen to last 24 hours` (primary), `Remove service:payment`, `Clear filters`. The widened count comes from one cheap count query.
- **Query error**: position, message, suggestion, `Apply suggestion`, `Show the PPL`.
- **Datasource down**: cause, "Your query is kept", `Retry`, `Test connection`, `Switch datasource`.
- **Truncated**: "Showing first 10,000 events; narrow the range or filter" with the histogram still exact.

## 4. Metrics

### 4.1 Jobs and first minute

Jobs: (1) "is service X healthy" (rate, errors, latency); (2) "what changed when this alert fired" (compare, zoom, find which series moved); (3) "show me this PromQL" (power user, from a runbook). Most people do not remember PromQL; those who do paste it.

First minute: the page opens on **Request rate by service**, last hour, chart already drawn, a row of **template chips** (Request rate, Error ratio, Latency p95, CPU, Memory, "Browse 214 metrics...") and a builder-style bar with pills `rate(http_requests_total)` `by service` `env=prod`. The user clicks `Latency p95`, the chart changes; clicks the `payment` line in the legend to isolate it; sees a spike; the strip under the chart says "Spike on payment at 00:00-00:03" with `Logs` and `Traces` links that carry service and window. Prototype: `metrics.html`, `metrics-promql.html`.

### 4.2 Information architecture

1. Scope bar (datasource, range, refresh, Run).
2. Template chips row (36 px) then the query bar (44 px; builder pills or PromQL; mode label inside the bar).
3. **Chart card, about 55% of the viewport height**: title with auto unit and step, chart with grid and the anomaly band, a one-line **context strip** (spike detection, pivot links).
4. **Legend table** below (series, last, max, avg; sortable; click isolates, shift-click multi-select; hover highlights the line).

Eye lands on: the chart lines, then the highlighted band, then the legend. Query bar is secondary.

### 4.3 Data presentation

| Question | Recommendation | Why |
|---|---|---|
| Chart type default | Lines, auto-switch to bars for counters shown as increase; Area/Bars under Options | Lines are right for rate/latency; chart type is not a daily decision (currently a permanent control) |
| Legend | Table (last, max, avg) not chips; max 8 series coloured, rest in "Other" with a "show all" | Gives numbers without hovering; Grafana's table legend is the most used feature in Explore |
| Hover | One shared crosshair with a tooltip listing all series sorted by value | Standard; already in `@nebula/ui/charts` |
| Units, step | Auto by metric type (name suffix `_seconds`, `_bytes`, `_total` -> rate) and by range; shown in the chart subtitle, editable under Options | 2 of the 8 current toolbar controls disappear |
| Zoom | Drag on chart to zoom the global range; `Reset zoom` returns | Already exists; keep and make the range chip show the zoom |
| Instant vs Range | Instant is a view (`Table` tab next to the legend), not a mode toggle | A single query answers both; the toggle is a PromQL internals leak |
| Multiple queries | `+ Add query` below the bar; A/B chips; Compare to previous period as a per-chart toggle later | Keep, but hidden until needed |
| Anomaly hint | Client-side simple band where the latest window exceeds mean + 3 sigma, labelled | Gives the chart a "so what" without ML |

### 4.4 Input model

Default: last metric explorer state, else **Request rate by service** if `http_requests_total` or `http_server_duration` exists, else the most-populated counter. Builder: pick metric (searchable list with type and description, recent first), aggregation function (`rate`, `increase`, `avg`, `p95` via `histogram_quantile`), `by` labels, label filters as pills with value autocomplete (existing `labelValues`). The builder compiles to PromQL which is always one click away (`PromQL` link; editing it switches the bar to code mode with the existing analyze diagnostics; going back to Builder is offered only when the expression is recognised). Remembered: last metric and group-by per datasource, unit per metric.

### 4.5 Keyboard

`/` focus bar; `Ctrl+Enter` run; `1`..`6` apply templates; `l` toggle legend table; `z` reset zoom; `Shift+click` legend isolates; arrows move the crosshair when the chart is focused; `t` jump to traces for the selected series' service; `g l/m/t`.

### 4.6 States

No metrics: "Install sample data" / "Add Prometheus". No series: "http_requests_total has no samples in the last hour; samples exist from 3 hours ago" with `Last 6 hours`, `Browse metrics`. PromQL error: position and suggestion. Partial failure of one query shows on its chip only. Loading keeps the previous chart dimmed with a thin progress line at the top.

## 5. Traces

### 5.1 Jobs and first minute

Jobs: (1) "what is slow or failing right now" (overview, outliers); (2) "find the trace for this request or customer" (trace id, attribute); (3) "why is this trace slow" (critical path, error span); (4) "which services depend on which" (rare, keep as a tab).

First minute: Traces opens on the last hour with the **RED summary** (five stat tiles: Requests, Error rate, p50, p95, p99, each with delta against the previous period and a sparkline), the **latency scatter** (each dot a trace, red when it has an error, y = duration), and the list below sorted slowest first. No search is required. They drag a box around the high-latency cluster; the filter bar gains `duration > 612ms` and the list narrows; they click the top row. Prototype: `traces.html`.

### 5.2 Information architecture (list)

1. Scope bar. 2. **RED strip** (about 100 px). 3. **Scatter** (about 190 px with caption). 4. **Filter bar** (single line of pills with "Add filter" typeahead: service, operation, status, duration, attribute `key=value`). 5. **Results table** (rest) with tabs `Traces | Services | Dependencies`. The eye lands on the big numbers, then the red dots, then the first red row.

### 5.3 Presentation

| Question | Recommendation | Why |
|---|---|---|
| Search form or filter bar? | Filter pills in one bar, same grammar as Explorer (`service:payment status:error duration:>500ms`) | Replaces 7 inputs and a tags textarea with one control the user already knows |
| What do the RED tiles show? | Over the current filter and range; deltas vs the previous period; click a tile to sort or filter (click Error rate -> `status:error`) | Honeycomb-style: summaries are controls |
| Why a scatter? | Shows outliers and clusters that a sorted list hides; brush selects a range | Honeycomb heatmap and Tempo both made this the entry point; one SVG |
| List columns | Start, root span (service bold, op muted), spans, duration bar plus value, error badge; the duration bar is relative to the slowest in the list | Duration bar is scannable; drop min/max duration inputs |
| Trace id search | Pasting a 32-hex id anywhere in the filter bar or palette opens that trace directly | Job 2 in one gesture |
| Services tab | The RED table per service (rate, errors, p50/p95/p99) with row click -> filter; Dependencies stays a list | Already built, fix alignment |

### 5.4 Trace detail (`traces-detail.html`)

1. Header row: `< Traces` (and one breadcrumb only, remove the shell one), operation as title, chips (duration, spans, services, errors), short id with copy.
2. **Insight strip**: "Slowest part: payment POST /charge took 52% of the trace" plus `Logs for this trace` and `Metrics for payment`. It is computed from the critical path and error spans.
3. **Timeline (about 65% width, full height)**: ruler, one row per span, service colour from the series palette, indent, collapse arrows, error triangle, durations inline (inside the bar when it fills over 84% of the width), critical path outlined; sticky label column and ruler; collapsed to services by default if over 200 spans.
4. **Span drawer (right, 340 px, resizable)**: title, timings (duration, self, offset), tabs `Attributes | Logs 3 | Metrics`; pivot buttons. On mobile it is a bottom sheet.

The right column no longer shows a void, and the span detail is next to the timeline instead of below it. Logs for the span are embedded as a tab (the data layer already exists: trace id and span id query), with `Open in Logs`.

### 5.5 Input model, keyboard, states

Input: nothing required; filter bar assist suggests services and operations from the current data; duration accepts `500ms`, `>1s`; limit hidden (25 per page, infinite scroll). Remembered: datasource, last filters per user (cleared on explicit "Clear").
Keyboard: `/` focus filter bar; `j/k` rows; `Enter` open; in detail `up/down` span, `left/right` collapse/expand, `*` expand all, `l` logs for the span, `m` metrics for its service, `e` jump to next error span, `Esc` or `u` back to the list with the same scroll and filters.
States: no traces ("No trace has status:error in the last 15 minutes; 38 match in the last hour" with `Last hour`, `Remove status:error`); trace not found (retention hint plus "search by id in another datasource"); partial trace ("3 spans are missing their parent", shown as a dashed row, not an error); loading keeps the summary and skeleton rows.

## 6. Cross-signal journey: logs -> metrics -> traces -> back

Job: "something is wrong with payment". Story:
1. Logs: errors cluster at 00:00-00:03, service payment. Expand an event: `Metrics for payment`.
2. Metrics opens with `service=payment`, the same window, template `Error ratio` selected. A strip shows the spike and `Traces` / `Logs`.
3. Traces opens with filters `service:payment status:error` and the window. The user opens the slowest trace, the insight strip names the failing span; `3 logs on this span` opens Logs filtered to `trace_id`.
4. Back returns to Metrics exactly as left (state is kept by the stores already), then Logs.

Design rules:
- **A shared context object**: `{ range, service?, trace_id?, filters[] }` held by the shell (`ctx.session`), set by pivots, read by every signal page. Shown as a **context chip** in the scope bar ("payment" pill, with an x to drop) and applied as an explicit pill in the page's bar (so the user sees and can edit what is carried). Nothing is carried silently.
- **Pivot menu is the same everywhere**: row/point/span actions `Logs`, `Metrics`, `Traces`, labelled by what they will filter ("Metrics for payment", "Logs for this trace"). Each pivot opens the target page in the same tab and **pushes a back-stack entry**; the top-left of the scope bar shows `< Back to Metrics: payment error ratio` (browser Back does the same). A pivot never changes the other page's saved defaults.
- **Correlation keys**: `service.name`, `trace_id`, `span_id`, and the shared time window; when the target datasource lacks a field, the pivot says so ("Logs have no service.name; using trace_id").
- **Split view later**: Grafana-style side-by-side (logs next to metrics) using the existing split panes; not in the first slices.

## 7. Delete from today's UI

1. Page title plus description paragraphs on Explorer/Metrics/Traces (about 90 px each).
2. The "TIME FIELD" text input from the main toolbar (to Options; auto-detected).
3. The PPL/SQL tab strip (language is inferred; label inside the bar).
4. The five separate range buttons plus Custom, replaced by the single range chip.
5. Metrics: Step, Unit, Chart type, Range/Instant toggle rows (to Options and auto).
6. Traces: the seven-field search form, Tags textarea, "Where the data lives" disclosure, Limit field, Min/Max duration inputs, and the "List latest traces / Quick filters" empty state (the page is never empty).
7. Explorer: the "Click a bar to zoom in" caption (replace with cursor and tooltip), the standalone "Saved queries" section (moves into the query bar), the per-page datasource selectors styled differently from each other.
8. Duplicate breadcrumb (shell top bar plus the page's own "< Traces").
9. Duplicate experiences: `extensions/explore` (the older `nebula.explore` sample) next to `extensions/explorer`; keep one Logs page. Also the `Hello` nav item and the separate `Search` app unless they earn a place (Search becomes the palette).
10. Raw full ISO timestamp column in the list; trace ids and span ids as default columns.

## 8. Implementation plan (slices, agents can build in parallel after S1)

Each slice lists acceptance criteria for Playwright (use the existing `window.nebula.commands` and fake data harness `tests/harness/fakedata.mjs`; add `data-testid` as named). "Visible without scroll" means within the 1440x900 viewport.

**S1. Shared scope bar and session context (foundation, blocks S2-S6).** `@nebula/ui` `ScopeBar` (datasource chip, range chip, refresh chip, primary button), shell session store `{range, service, trace_id, filters}` and back-stack, per-user persisted choices, nav rail collapsed on data routes.
- AC: opening `/explorer`, `/metrics`, `/traces` shows `[data-testid=scope-bar]` with identical order of controls; no `Run`/`Search` button other than the primary one. Changing range on `/explorer`, navigating to `/traces` keeps the same range label; reload keeps it (`localStorage`/kv). Datasource choice persists per signal after reload. Rail is collapsed (`aria-expanded=false`) on these routes at 1440. Page `h1`-block with description paragraph is absent.

**S2. Explorer zero-input first run.** Auto-run on open with defaults (last 15 min, default datasource, auto columns), banner, histogram, events list.
- AC: with the fake data stack, `goto /explorer` shows at least 10 `[data-testid=event-row]` and the histogram within 3 s with no clicks; the Run button was never pressed; banner `[data-testid=defaults-banner]` visible once and dismissible; the first event row is visible without scroll (y < 520). With no datasource, `[data-testid=empty-no-datasource]` shows `Install sample data` primary button.

**S3. Explorer events list, expanded row, field sidebar.** Events/Table toggle, severity gutter, highlight, inline expand with Fields/JSON/Context tabs, sidebar groups, top-values popover with +/-, add-column, infinite scroll.
- AC: clicking `field-severity_text` opens `[data-testid=field-popover]` listing at most 5 values with percentages; clicking `+` on ERROR adds pill `severity:ERROR` and every visible row has severity ERROR; `j` then `Enter` expands the row and shows the `Open trace` button; hovering a field and clicking `+` adds a column that persists after reload; the 4 default columns exist for the OTel fake data; mobile 390: rows are two-to-three lines and no horizontal scroll (`scrollWidth <= clientWidth`).

**S4. Smart query bar (shared component).** Pills, mode inference, assist dropdown (Fields, Recent, Saved, PPL), saved queries moved in, inline diagnostics.
- AC: typing `ser` shows a listbox with option `service:` first; Tab accepts; typing `severity:ERROR ` produces a pill; typing `source=otel-logs-demo | head 5` switches the label to `PPL` and returns 5 rows; Esc closes the listbox and keeps focus on the bar; `/` anywhere focuses the bar; a typo field shows the suggestion and `Apply suggestion` fixes it; Recent shows the last query after reload.

**S5. Explorer states.** Skeleton, no-result with widen action, error with suggestion, datasource-down.
- AC: a query with zero hits shows `[data-testid=no-results]` with the button `Widen to last 24 hours` and clicking it runs and returns rows; killing the fake datasource shows `[data-testid=error-datasource]` with `Retry`, and the query text is unchanged.

**S6. Metrics: templates, builder, chart-first layout, legend table.** 
- AC: `goto /metrics` draws a chart with at least 1 series with no input; template chip `Latency p95` changes the PromQL (visible under `PromQL` toggle) and re-renders; Step/Unit/Chart controls are not in the toolbar but under `Options`; the chart's top is above y=260 and its height is at least 40% of the viewport; clicking a legend row isolates that series (other lines get `aria-hidden`/opacity class); `Instant` toggle is gone and a `Table` tab exists; a PromQL typo shows an inline diagnostic.

**S7. Traces: RED summary, scatter, filter bar.**
- AC: `goto /traces` shows 5 stat tiles and at least 1 trace row with no input; brushing the scatter adds a `duration:` pill and reduces the row count; typing `service:payment` makes a pill and filters; pasting a 32-hex id navigates to `/traces/<id>`; there is no element with label `Tags` or `Limit` in the default view.

**S8. Trace detail: insight strip and span drawer.**
- AC: detail shows the timeline above the fold with the span drawer to its right at 1440 (drawer left edge is greater than timeline right edge) and as a bottom sheet at 390; the insight strip names the span with the largest self time; pressing `e` selects the next error span; the Logs tab lists log lines for the selected span id; `u` returns to the list with filters intact; only one breadcrumb is present.

**S9. Cross-signal pivots and back stack.**
- AC: from an Explorer expanded row, `Metrics for payment` opens `/metrics` with a `service=payment` pill and the same range; `Traces` from there opens with `service:payment`; the scope bar shows `Back to Metrics`; Back restores the previous query, scroll and selection; dropping the context chip removes the pill on the target page; a pivot with a missing correlation field shows the explanatory note.

**S10. Cleanup.** Remove items in section 7; remove `nebula.explore` and the duplicate nav entries; palette absorbs Search.
- AC: no `/explore` route; the nav contains one entry per signal; screenshot spec (`scripts/ux-shots.mjs`) updated and rerun at 1440 and 390 in both themes without horizontal overflow.

Order: S1 -> (S2, S6, S7 in parallel) -> (S3, S4, S8) -> (S5, S9) -> S10. Each slice is independently shippable behind the existing extension flags.

## 9. Open questions for the product owner (recommended answers)

1. **Should the time range be global across Logs, Metrics and Traces?** Recommended: yes, with an unlink toggle; the journey depends on it.
2. **Which default range on first run: 15 minutes or 1 hour?** Recommended: 15 minutes for Logs (fast, fresh) and 1 hour for Metrics and Traces (charts need history); when a datasource has no data in that range (typical for sample data), auto-extend once to the range that has data and say so.
3. **Is a Lucene-like `field:value` plain search syntax acceptable as the primary language, with PPL/SQL as the power mode?** Recommended: yes; PPL remains the engine, and the bar shows the compiled PPL.
4. **Does the Metrics builder replace the raw PromQL editor for most users?** Recommended: yes, builder by default, PromQL one click away; keep paste-PromQL working (it switches mode automatically).
5. **Should the nav rail default to collapsed on data pages for everyone?** Recommended: yes, with a persisted per-user override.
6. **Do we remove the older `explore` sample extension and the Search app now?** Recommended: remove `nebula.explore` in S10 (it duplicates Explorer); fold Search into the palette; keep Hello only in the dev profile.

## 10. Prototype index

`docs/ux/proto/index.html` opens all: `explorer-first-run`, `explorer-results`, `explorer-fields`, `explorer-assist`, `metrics`, `metrics-promql`, `traces`, `traces-detail`, `states`. `tokens.css` is copied verbatim from the `@tokens-start`..`@tokens-end` block of `packages/ui/src/styles.css` (regenerate with `sed -n '/@tokens-start/,/@tokens-end/p' packages/ui/src/styles.css`); `proto.css` only uses `--nb-*` tokens and the bundled Inter font. Add `?theme=dark` for dark. Screenshots: `docs/ux/proto/shots/<page>-<light|dark>-<1440|390>.webp` (36 files, about 1.1 MB). The prototypes are mock data, not a spec of pixel values; the tokens, spacing rhythm and the structure are the spec.
