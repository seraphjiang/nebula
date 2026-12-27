# Sample data (X18)

The `nebula.sample-data` extension (`extensions/sample-data`) lets an administrator install OpenTelemetry example data into a
datasource they choose, refresh it, and remove it again. A new workspace then has logs, traces and metrics to explore. The data
is a small online shop of five services (`frontend`, `checkout`, `payment`, `inventory`, `auth`): requests become spans, spans
emit logs that carry their `trace_id` and `span_id`, and request counters, a duration histogram and CPU and memory gauges are
derived from the same requests, so the three signals tell one story. It is the same generator the dev data stack uses
(`docs/DEVDATA.md`).

## What it creates

| Datasource type | What is written | Marker |
|---|---|---|
| OpenSearch | indices `otel-logs-<ns>`, `otel-traces-<ns>`, `otel-metrics-<ns>`, default namespace `nebula-sample` | index `_meta."nebula-sample"` and a `nebula_sample: true` field on every document |
| ClickHouse | database `nebula_sample` (option `database`, created if missing) with the OTel exporter tables `otel_logs`, `otel_traces`, `otel_metrics_gauge`, `otel_metrics_sum`, `otel_metrics_histogram` | table comment `nebula-sample:sample-data`; the database carries it too when we created it |
| Prometheus | remote write of the metrics, name prefix `sample_` (option `prefix`), labels `job="nebula-sample"` and `nebula_sample="true"` | the labels |

The namespace, database and prefix must contain the word `sample`; anything else is refused before a request is made.
OpenSearch and ClickHouse take all three datasets (logs, traces, metrics). Prometheus takes metrics only (the others are skipped
with a warning in the plan). More targets (S3 or Parquet files, later datasource types) are added as separate sinks (below).

If the Prometheus datasource does not accept remote write (`--web.enable-remote-write-receiver`), the plan is blocked and says so;
the page offers **Download series file** (`GET /v1/sampledata/export`, small preset only), an OpenMetrics file for
`promtool tsdb create-blocks-from openmetrics`. Removal of Prometheus series needs `--web.enable-admin-api`; without it removal
fails with an explanation (the series carry `job="nebula-sample"` and expire with the retention) and **Stop tracking** (`forget`)
drops only Nebula's record.

## Data modes

- **Deterministic (default).** A fixed seed (42): the same documents, ids and values on every install and refresh. The generator
  always builds the same window at a fixed anchor time and then shifts every timestamp so the window ends at now (rounded down to
  30 s). Two runs are byte identical apart from the time base. Use it for demos and tests. A `seed` may be pinned to get a
  different but still repeatable data set.
- **Random.** A new random seed (53 bits, exact in a browser) per install or refresh. The seed is stored and shown in the status;
  pass it again (`mode: random`, `seed: <value>`) to replay that run.

Sizes: `small` (3 hours, about 300 traces) and `medium` (24 hours, about 3000 traces, about 11k spans and 10k logs).
The time window is relative to now. A refresh (calling install again) resets Nebula's own sample objects and writes the window
again ending at the new now. For Prometheus a refresh only appends samples newer than what is stored (Prometheus rejects a
second value for an existing timestamp).

## API

All under `/v1/sampledata/`, defined in `api/openapi.yaml` (tag `sampledata`), also MCP tools.

| Operation | Scope | What |
|---|---|---|
| `GET datasets` (`sampledataDatasets`) | read | datasets, sizes, modes, supported datasource types and their options |
| `POST plan` (`sampledataPlan`) | admin | preview: target names, state (`absent`, `ours`, `foreign`), action (`create`, `replace`, `refuse`), row counts, window, warnings, `blocked` |
| `POST install` (`sampledataInstall`) | admin | needs `confirm: true`; background job; `202` with the install; calling again refreshes; `dryRun=true` answers like plan |
| `GET status` (`sampledataStatus`) | admin | installs of the tenant: state, mode, seed, window, rows, exact targets, progress, error |
| `POST remove` (`sampledataRemove`) | admin | needs `confirm: true`; deletes exactly the tracked targets (`forget: true` only stops tracking); `dryRun=true` shows the install |
| `GET export` (`sampledataExport`) | admin | OpenMetrics file as JSON (`filename`, `content`), small preset |

Request body (plan and install): `datasourceId`, `datasets` (`logs`, `traces`, `metrics`), `preset`, `mode`, `seed`, `options`
(`namespace` / `database` / `prefix`), `writeDatasourceId`, `confirm`. States: `installing`, `installed`, `failed`, `removing`,
`remove_failed`. Errors: `confirmation_required` (422), `sample_data_collision` (409), `sample_data_unsupported` (422),
`sample_data_write_denied` (502), `write_datasource_mismatch` (422), `sample_data_disabled` (403), `insufficient_scope` (403).

## Safety

- **Only the chosen datasource.** The request names one datasource id of the caller's tenant (token datasource allowlists apply).
  Nothing else is contacted. Datasources of other types (S3, CloudWatch...) are refused.
- **Only under the sample prefix and marker.** Names are validated against the sample patterns before any request; every created
  object carries the marker; reset, write and removal act only on objects that carry it (a sink inspects first).
- **Collisions are refused.** If an index or table of the target name exists without the marker, the plan shows `refuse`, install
  answers 409, and nothing is created or written (the check runs for all targets before the first write). Removal of a target
  that lost its marker is refused too.
- **Removal deletes exactly what was created.** Targets are recorded in the module database (`sampledata.db`) per tenant.
  Removal deletes those and nothing else, and drops the ClickHouse database only if it carries our marker and is empty.
- **Credentials stay in the vault.** The request carries no secret. The sink connection is built server side from the datasource's
  config and vault secrets. Writing may need a credential the read datasource does not have: pass `writeDatasourceId`, another
  datasource of the same type and the **same URL** whose vault credential may write (`write_datasource_mismatch` otherwise: it may
  change who writes, never where). Errors, status and audit never contain secret values. `tlsInsecureSkipVerify` datasources and
  SigV4 OpenSearch are not supported for writing.
- **SSRF.** All requests go through the connector network guard (`netguard`): loopback and private ranges need the operator's
  `connectors.allowed_address_ranges`, redirects are never followed, a datasource's `allowedAddressRanges` can only narrow.
- **Admin, explicit, audited, per tenant.** Plan, install, status and remove need the admin scope (spec and handler). Install and
  remove need `confirm: true`; remove in the UI needs the datasource name typed; the commands `install` and `remove` ask a person in
  the shell. Audit entries: `sampledata.install`, `.install.finish`, `.remove`, `.remove.finish`, `.forget` with tenant, actor,
  datasource, seed, counts. Tracking is per tenant.
- **Operator switch.** `sampledata.enabled` (default true) turns writing off; `sampledata.job_timeout` bounds a job
  (`docs/CONFIG.md`).
- **Restarts.** Jobs that were running when the server stopped are marked failed; install again or remove cleans up (the targets
  were recorded before writing started).

## Sink interface (adding targets)

`core/sampledata/sink.go`:

```go
type Sink interface {
    Kind() string; Signals() []Signal; Options() []OptionDef
    Targets(signals []Signal, opts map[string]string) ([]Target, error) // pure
    Inspect(ctx, Target) (State, error)    // absent | ours | foreign
    Prepare(ctx, Target) error             // create with marker, or reset when ours; ErrCollision when foreign
    Write(ctx, Target, Batch) error
    Count(ctx, Target) (int64, error)
    Remove(ctx, Target) error              // only when ours
}
sampledata.Register("<datasource type>", func(Conn) (Sink, error) {...})
```

A new store (S3 or Parquet files, a future datasource type) is one file with a `Register` call in `init()`: the install logic, the
API, the UI (options come from `Options()`), tracking and audit do not change. `Conn` builds from a datasource's config and vault
secrets (`ConnFromDatasource`) and sends every request through the SSRF guard.

Unification note: the migration engine defines a similar sink for OTel record batches (`core/migrate`, on its own branch when
this was written; it was not on `main`). This interface works on the generator's model (`Log`, `Span`, `Metric`). Unifying means a
thin adapter converting `Batch` to the migration batch, or moving this interface to the migration package once it lands.

## UI and commands

The page `/sample-data` (nav section Admin): pick the datasource (and an optional write credential), size, dataset checkboxes, data
mode with an explanation and an optional seed, the type's options, then **Preview** (targets, actions, counts, collisions),
**Install** (progress bar while the job runs) and the **Installed sample data** list with mode, seed, window, targets, **Refresh**,
**Remove** (dialog, type the datasource name) and **Stop tracking**. Non-admins see an explanation.

Commands (`window.nebula.commands`, prefix `ext.nebula.sample-data.`): `get-state`, `select-datasource`, `configure`, `preview`,
`status` (safe) and `install`, `remove` (a person confirms in the shell). The page publishes the context `sample-data` (names,
counts, states, no credentials).

## Dashboards (X28.7)

A fresh workspace used to show an empty Dashboards list. `nebula.sample-data` now contributes three ready-made dashboards to the
`dashboards.template` extension point (`extensions/sample-data/templates/*.json`, declared in `nebula.json`, attached in
`web/src/index.ts`):

| Template id | Data | Panels (wave 1 types only) |
|---|---|---|
| `otel-red` | Prometheus with the sample metrics | markdown note; stat requests per second, error ratio, p95 latency, services up; time series rate, errors and p95 duration by service; bar requests per 5 minutes |
| `otel-logs-overview` | OpenSearch with the sample logs | stat log lines and errors; time series volume; pie by severity; bar top services; heatmap volume by service over time; table of recent errors |
| `otel-host-process` | Prometheus with the sample metrics | gauge CPU; stat memory, services up, requests per second; time series CPU by service, memory stacked by service, request rate by service |

The templates are data (a dashboard v2 document, `schemaVersion: 2`, `nebula.viz.*` type ids, PromQL and PPL text), never code. They name
their data source symbolically (`@metrics`, `@logs`) and their sample names with the tokens `{{prefix}}` and `{{logsIndex}}`; `bindTemplate`
fills them from the installs (`GET /v1/sampledata/status`: the Prometheus `prefix`, the OpenSearch `namespace`, only for finished installs and
only with values the sinks accept, so a token can never carry a query fragment). `validateTemplate` refuses unknown keys, any viz id that is not a
`nebula.viz.*` id, queries that name another data source and raw HTML in markdown, and runs before every create. Types are looked up in the
registry by the Dashboards page (a missing pack shows "Needs ..." and Install); no template ships its own renderer.

On the Dashboards page: the empty state shows **Start from a template** (a layout preview, the panel count and types, what it needs), and
the same cards stay under the dashboard list as **Templates**. Before the data exists the card says what to install and links to
`/sample-data`; after an install **Use template** creates a personal dashboard in one click. The Sample data success state has **Open dashboards**.
Only an administrator can see the installs, so for everyone else the cards say an administrator installs the sample data first.
ClickHouse installs are not used by the templates (the logs and metrics shapes of its tables differ); the cards then ask for OpenSearch and Prometheus.

### Dashboards for every workspace (operator option)

Off by default. An operator turns it on per tenant by writing one key of the Dashboards extension's tenant storage:

```
PUT /v1/ext-storage/nebula.dashboards/tenant/templates:provision
{"value": {"templates": ["*"]}}          # or a list: ["otel-red", "otel-logs-overview"]
```

(a loop over the tenants with an admin token of each, for example from `nebula provision`'s scripts). From then on, when an administrator of that
tenant opens Dashboards and a listed template is ready (its sample data is installed), it is created once as the shared dashboard `tpl-<template id>`
(tenant scope, everyone in the workspace sees it, marked `provisionedBy`), without a click. It is idempotent: an existing `tpl-<id>` is never
touched, and after the sample data is removed the next administrator visit deletes the dashboards it provisioned (only those). Honest limit: it
runs in an administrator's browser, so a tenant gets the dashboards at that administrator's first visit after the install, not at the moment of the
install.

### Information density of the templates page

Measured on the 1280 x 800 screenshot of the empty state with the sample data installed (the same spec asserts the share and attaches `content-share.json`):
the three template cards sit at y 470 to 750, so they use about 35 percent of the first screen. The "Build your first dashboard" block above them (illustration, one
sentence, three buttons) uses about 270 px, 34 percent, and the page header 120 px. Each card is one row: a 96 px layout preview, title, one sentence,
"9 panels: markdown, stat, timeseries, bar" and the action; the types listed are the ones the dashboard really uses. Reading the screenshot, the next gain is not in the cards but above
them: with templates present the primary path is a card, so the empty-state block could shrink to a header line with the three buttons, which would lift the cards to
about 60 percent of the screen. That was left alone because the block is shared with the case without templates. On a phone (390 px) the cards stack and the
buttons wrap under the text. The spec fails when the cards fall below a third of the first screen.

## Tests

- `core/sampledata`: generator determinism and shift, deterministic and random modes (byte identical data, replay from the seed),
  every sink against a fake store (create, refresh does not double, remove, foreign collision untouched, name constraints,
  Prometheus without receiver or admin API, OpenMetrics export).
- `core/server/sampledata`: install, refresh, remove, tracking, audit without secrets, admin and confirmation, collision,
  separate write credential used and never exposed, other tenant sees and removes nothing, default guard blocks loopback,
  restart marks jobs failed.
- `tests/ui/sample-data.spec.mjs`: a scripted model driving the page with commands only, deterministic and random runs compared
  in a fake OpenSearch that accepts writes, the page by hand (collision refused, progress, typed remove, a11y light and dark).
- Live (`NEBULA_DEVDATA=1`, `go test ./core/server/sampledata -run TestLiveDevStack`): installs into the dev stack's OpenSearch
  (`otel-*-nebula-sample-it`), ClickHouse (`nebula_sample_it`) and Prometheus (`itsample_`), checks counts, refreshes, removes and
  verifies the stack's own `otel-*-demo` data is untouched. The dev Prometheus has no admin API, so its test series stay until the
  retention removes them.

## Trying it on a deployment

1. Install the extension (admin, Extensions page) and grant `datasource:*`.
2. The datasource's address must be reachable under the operator's network policy, and its credential must be allowed to create
   indices or tables and write.
3. Open **Sample data**, choose the datasource, keep the defaults, **Preview**, **Install**. Explore it with queries such as
   `source=otel-logs-nebula-sample | stats count() by service` (OpenSearch, PPL) or
   `SELECT ServiceName, count() FROM nebula_sample.otel_logs GROUP BY ServiceName` (ClickHouse).
