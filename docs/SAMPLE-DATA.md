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
| ClickHouse | database `nebula_sample` (option `database`, created if missing) with the OTel exporter tables `otel_logs`, `otel_traces`, `otel_metrics_gauge`, `otel_metrics_sum`, `otel_metrics_histogram` | table comment `nebula-sample:nebula.sample-data`; the database carries it too when we created it |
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
