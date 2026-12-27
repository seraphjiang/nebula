# Migration to OpenTelemetry (M9)

`nebula migrate` moves logs, traces and metrics from Splunk, ClickHouse, Prometheus and OpenSearch into the OpenTelemetry
data model, stored in ClickHouse or OpenSearch. Queries and dashboards are translated by separate components
(M9.3 `core/migrate/translate`, M9.4 `core/migrate/dashboards`) that plug into the same engine. Requirement text:
`docs/REQUIREMENTS.md`, "Migration request".

## 1. Architecture and extension ownership

Per `docs/decisions/0001-extension-owned-interfaces.md` the migration interfaces are not core seams. The first-party
`nebula.migrate` extension owns four versioned extension points (`APIVersion` 1):

| Point | Go interface (`core/migrate/iface.go`) | Contribution |
|---|---|---|
| `migration.source` | `Source`, built by `SourceFactory` | `Descriptor` (id, label, configSchema, credentialSchema, signals, queryLanguage) |
| `migration.sink` | `Sink`, built by `SinkFactory` | `Descriptor` |
| `migration.translator` | `Translator` (query text, from, to -> text + `Report`) | `TranslatorInfo` |
| `migration.dashboard-importer` | `DashboardImporter` (export file -> Nebula dashboards + `Report`) | `ImporterInfo` |

Rules that keep this portable:

- `core/migrate` (interfaces, record model, registry, engine) imports only the standard library and yaml. Every source and
  sink is its own package (`core/migrate/sources/<name>`, `core/migrate/sinks/<name>`) that imports only `core/migrate`.
  `core/migrate/builtin` registers the four reference sources and two reference sinks with owner `builtin`; they can be
  shipped as separate extensions that depend on `nebula.migrate` and register the same factories through the generic
  extension point mechanism (owner = extension id, per tenant enablement through `migrate.Allow`).
- Outbound HTTP goes through `Params.HTTP`, supplied by the host: the connector grade client (`netguard`), so SSRF policy
  is the operator's (`connectors.allowed_address_ranges`, ...). A job can only narrow it (`allowedAddressRanges`).
- Credentials are never in `Params.Config`: `Params.Secret(name)` returns them, resolved by the host from `secretRef`.
- Translators and importers are registered in the same `Registry` (`RegisterTranslator`, `RegisterImporter`); the engine
  and the importers call them through `migrate.Translator`. The engine translates a job filter when its language differs
  from the source's native one.

### 1.1 Contribution descriptors (extension points, X15)
The generic mechanism of ADR 0001 (`provides.points[]` with a JSON Schema of one contribution, `contributes.points.<pointId>[]`,
`dependencies[]`; Go side `extdeps.Service.Points(ctx, pointID)`) is not wired in yet. The registry is shaped to match it: the
`nebula.migrate` extension will provide four points with owner `nebula.migrate`, `version` 1, and a contribution is the declarative
descriptor, the implementation is resolved by id from the in-process registry (`Registry.Source(id, allow)` and friends):

| Point | Contribution fields (JSON) |
|---|---|
| `migration.source` | `id` (`^[a-z][a-z0-9-]{0,62}$`), `label`, `version`, `signals[]` (logs, traces, metrics), `queryLanguage`, `configSchema`, `credentialSchema` (the fields of `migrate.Descriptor`; `owner` is the contributing extension, filled by core) |
| `migration.sink` | same, without `queryLanguage` |
| `migration.translator` | `id`, `label`, `from`, `to` (`TranslatorInfo`) |
| `migration.dashboard-importer` | `id`, `label`, `format` (`ImporterInfo`) |

A contributing extension (for example `nebula.migrate-splunk`) lists `nebula.migrate` in `dependencies` (with the point and range), and
registers the descriptor in its manifest; until the loader exists the built in package registers the same descriptor through
`builtin.Register` with owner `builtin`. `Allow` maps to per tenant enablement of the owner.

## 2. Canonical model (`core/migrate/model.go`)

Every source emits `LogRecord`, `Span` and `MetricPoint` (OTel logs, traces and metrics data model); sinks consume only these.
Attribute values are strings in v1 (typed attributes, arrays and nested bodies are flattened to strings, out of scope).
Each record carries a deterministic `ID` (sha256 of source type, stream and the source's own identity, 32 hex). Time is UTC.

Severity (`migrate.NormSeverity`): text is upper-cased and mapped to the OTel base number; numbers follow the OTel table
(TRACE 1-4, DEBUG 5-8, INFO 9-12, WARN 13-16, ERROR 17-20, FATAL 21-24).

| Source text | OTel text | Number |
|---|---|---|
| TRACE, VERBOSE, FINEST | TRACE | 1 |
| DEBUG, FINE, DBG | DEBUG | 5 |
| INFO, INFORMATION, NOTICE | INFO | 9 |
| WARN, WARNING | WARN | 13 |
| ERROR, ERR, SEVERE | ERROR | 17 |
| CRITICAL, FATAL, ALERT, EMERG, EMERGENCY, PANIC | FATAL | 21 |
| syslog 0-7 | 0,1,2 FATAL; 3 ERROR; 4 WARN; 5,6 INFO; 7 DEBUG | |

An unparsable level keeps the original text and number 0 (unspecified). `trace_id` is normalised to 32 lower case hex
digits (dashes removed, `0x` prefix stripped, left-padded if it is shorter hex; all zero means none), `span_id` to 16.

## 3. Mapping tables per source

### 3.1 Splunk (REST export, `sources/splunk`)
Streams are Splunk indexes (`GET /services/data/indexes`: `totalEventCount`, `minTime`, `maxTime`). Reading uses
`POST /services/search/jobs/export` with `search index="<idx>" <filter>`, `earliest_time` and `latest_time` (epoch seconds),
`output_mode=json`, `adhoc_search_level=verbose`, streamed line by line (`{"preview":false,"result":{...}}`).

| Splunk | OTel log record |
|---|---|
| `_time` | Time |
| `_raw` | Body |
| `host` | resource `host.name` |
| `sourcetype` (override: `mapping.serviceField`) | resource `service.name`; also attribute `splunk.sourcetype` |
| `index` | attribute `splunk.index` |
| `source` | attribute `log.file.path` (and `splunk.source`) |
| field `level`, `log_level`, `severity`, `loglevel`; else first level word in `_raw` | SeverityText / SeverityNumber |
| field `trace_id`, `traceId`, `span_id`, `spanId`; else `trace_id=<hex>` / `"trace_id":"<hex>"` in `_raw` | TraceId / SpanId |
| `_cd` (bucket:offset, unique per index) | ID = hash(index, `_cd`) |
| any other extracted field not starting with `_` (and not in the skip list `punct`, `linecount`, `timestartpos`, `timeendpos`, `splunk_server`, `date_*`, `eventtype`, `tag`) | Attributes (same name) |

Auth: `Authorization: Bearer <token>` (Splunk authentication token) or HTTP basic user and password. Splunk has no trace or
metric export here: only logs (metric indexes through `mstats`, and HEC/Observability data, are out of scope).
Splunk "events" are all logs; structured JSON events keep `_raw` as Body and their JSON fields become attributes when
Splunk extracted them.
**Validation status: developed against a fake HTTP server built from the documented REST shapes. Not validated against a real
Splunk instance.**

### 3.2 ClickHouse (`sources/clickhouse`)
Streams are tables of one database (`system.tables`, `total_rows`). Default mode `otel` expects the OpenTelemetry ClickHouse
exporter schema; `generic` maps arbitrary tables through `mapping`. The table's signal comes from its name
(`otel_logs`, `otel_traces`, `otel_metrics_gauge|sum|histogram`, also with the exporter's prefixes) or from
`mapping.tables.<name>.signal`. Rows are read with a window predicate on the time column and streamed as JSONEachRow
(`readonly=2`). Column lookup is case insensitive; every logical field can be overridden with `mapping.tables.<name>.columns`.

| Signal | Logical field -> default column (exporter schema) |
|---|---|
| logs | time `Timestamp`, traceId `TraceId`, spanId `SpanId`, severityText `SeverityText`, severityNumber `SeverityNumber`, body `Body`, resource `ResourceAttributes` (map), service `ServiceName` (resource `service.name` when missing), scope `ScopeName`, attributes `LogAttributes` (map) |
| traces | time `Timestamp`, traceId, spanId, parentSpanId `ParentSpanId`, name `SpanName`, kind `SpanKind`, status `StatusCode`, message `StatusMessage`, duration `Duration` (ns, end = start + duration), resource `ResourceAttributes`, service `ServiceName`, attributes `SpanAttributes` |
| metrics gauge | time `TimeUnix`, name `MetricName`, description `MetricDescription`, unit `MetricUnit`, value `Value`, resource, service, attributes `Attributes`, start `StartTimeUnix` |
| metrics sum | gauge fields plus `IsMonotonic`, `AggregationTemporality` (1 delta, 2 cumulative, or text) |
| metrics histogram | time, name, attributes, `Count`, `Sum`, `BucketCounts`, `ExplicitBounds` (len bounds + 1 counts) |

Generic mode: `mapping.tables.<t>.columns` names the column for each logical field (`time` is required), `attributeColumns`
lists columns copied to attributes, and `restAsAttributes: true` copies every unmapped column (attributes are stringified; a
Map column is merged into attributes). Kinds and status codes accept the OTel names (`SPAN_KIND_SERVER`, `Server`, `STATUS_CODE_ERROR`) and are
normalised to `SERVER`, `ERROR`, ... . Record ID: hash(database, table, the row's JSON); two completely identical
rows collapse to one record.

### 3.3 Prometheus (`sources/prometheus`)
Streams are metric families (`/api/v1/label/__name__/values`, `/api/v1/metadata` for types). A family with
`<n>_bucket`, `<n>_sum` and `<n>_count` is one histogram stream `<n>`. Data is read with `query_range` per window and chunk
(at most 10000 steps per request, window boundaries aligned to the step so chunks neither overlap nor leave gaps).

| Prometheus | OTel metric point |
|---|---|
| `counter` (metadata) or `_total` | sum, monotonic, cumulative; name unchanged (the `_total` suffix is kept so PromQL stays valid) |
| `gauge`, unknown | gauge |
| `histogram` | histogram: `_bucket{le}` cumulative counts are converted to per bucket counts, `ExplicitBounds` are the finite `le`s, `_count` -> Count, `_sum` -> Sum; points exist only where `_bucket`, `_count` and `_sum` all have a sample |
| `summary` | `<n>{quantile}` gauge with attribute `quantile`; `<n>_sum`, `<n>_count` monotonic sums |
| label `job` | resource `service.name` |
| label `instance` | resource `service.instance.id` |
| other labels (not `__name__`, `le`) | attributes |
| metadata help, unit | Description, Unit |
| sample timestamp | Time (step aligned); StartTime unset |

Resolution is the job's `step` (default 60s): Prometheus is a sampled store and the migration re-samples at the step, it is not a
raw sample copy (remote read is not used). Staleness: `query_range` already omits stale periods (a stale marker ends a
series, no point is produced for a gap); explicit NaN and infinite samples are skipped and counted as a warning.
Exemplars are out of scope for v1 (optional per the request). ID: hash(name, sorted labels, timestamp).

### 3.4 OpenSearch (`sources/opensearch`)
Streams are indices matching `selection.names` (`_cat/indices`, dot-indices skipped, `docs.count` as estimate). The schema
of each index is detected from its mapping, or forced with `mapping.indices.<glob>.schema`:

| Schema | Detection | Log fields | Span fields |
|---|---|---|---|
| `otel` (the dev stack and Nebula's own layout) | has `trace_id` or `severity_text`/`body` | `@timestamp`, `body`, `severity_text`, `severity_number`, `trace_id`, `span_id`, `service`, `host`, `resource.*`, `attributes.*` | `@timestamp` start, `end_time` or `duration_ms`, `trace_id`, `span_id`, `parent_span_id`, `name`, `kind`, `status_code`, `status_message`, `service` |
| `ecs` | has `ecs.version` or `log.level` | `@timestamp`, `message` (Body), `log.level`, `trace.id`, `span.id`, `service.name`, `host.name`, `labels.*`, other fields | (APM spans: `span.id`, `parent.id`, `span.name`, `span.duration.us`, `transaction.*`: logs only in v1) |
| `generic` | otherwise | `mapping.indices.<glob>.fields` names the source field of time (required), body, severity, traceId, spanId, service, host | name, spanId, parentSpanId, kind, status, start, end |

A document is a trace span when `mapping.indices.<glob>.signal` is `traces`, or `span_id` plus one of `parent_span_id`,
`end_time`, `duration_ms` exist. Other `_source` fields are flattened (`a.b.c`) into attributes (prefixes `attributes.` and
`labels.` are stripped; `resource.*` goes to the resource). Service and host become resource `service.name`, `host.name`.
Reading uses the scroll API with a time-sorted range query (`gte`, `lt`) plus an optional `query_string` filter;
PIT with `search_after` is a possible later replacement (same interface). ID: hash(index, `_id`).

Engine level mapping overrides apply to every source (`mapping:` in the job): `resource: {key: value}` adds resource attributes
when absent, `attributeRename: {from: to}` renames attribute and resource keys (the dev data uses `http_route`, semantic
convention is `http.route`), `dropAttributes: [keys]`.

## 4. Targets

### 4.1 ClickHouse sink (`sinks/clickhouse`)
Tables (created when `createTables: true`, default), names configurable, defaults follow the OpenTelemetry ClickHouse exporter and
the dev stack:

| Table | Columns |
|---|---|
| `otel_logs` | `Timestamp DateTime64(9)`, `TraceId`, `SpanId`, `SeverityText`, `SeverityNumber`, `ServiceName`, `Body`, `ResourceAttributes Map(String,String)`, `ScopeName`, `LogAttributes Map`, `RecordId` |
| `otel_traces` | `Timestamp DateTime64(9)`, `TraceId`, `SpanId`, `ParentSpanId`, `SpanName`, `SpanKind`, `ServiceName`, `ResourceAttributes`, `SpanAttributes`, `Duration UInt64` (ns), `StatusCode`, `StatusMessage`, `RecordId` |
| `otel_metrics_gauge` | `TimeUnix DateTime64(9)`, `StartTimeUnix`, `MetricName`, `MetricDescription`, `MetricUnit`, `ServiceName`, `ResourceAttributes`, `Attributes`, `Value Float64`, `RecordId` |
| `otel_metrics_sum` | gauge columns plus `IsMonotonic Bool`, `AggregationTemporality Int32` (2 cumulative, 1 delta) |
| `otel_metrics_histogram` | gauge fields without `Value`, plus `Count UInt64`, `Sum Float64`, `BucketCounts Array(UInt64)`, `ExplicitBounds Array(Float64)`, `AggregationTemporality` |

Engine `ReplacingMergeTree` ordered by (service, time, `RecordId`): replays collapse on merge, and `count` in verify uses
`uniqExact(RecordId)`. Inserts are JSONEachRow with `input_format_skip_unknown_fields=1`, so an existing dev-stack style table
without `RecordId` and the extra columns works too (then there is no replay protection and sample fetch is skipped).

### 4.2 OpenSearch sink (`sinks/opensearch`)
Indices `otel-logs-<ns>`, `otel-traces-<ns>`, `otel-metrics-<ns>` (`namespace`, default `migrated`; names are overridable).
Documents (`index` op, `_id` = record ID, so replays overwrite):

| Signal | Fields |
|---|---|
| logs | `@timestamp`, `trace_id`, `span_id`, `severity_text`, `severity_number`, `body`, `scope_name`, `service`, `host`, `resource{}`, `attributes{}` |
| traces | `@timestamp` (start), `end_time`, `duration_ms`, `trace_id`, `span_id`, `parent_span_id`, `name`, `kind`, `status_code`, `status_message`, `service`, `resource{}`, `attributes{}` |
| metrics | `@timestamp`, `name`, `type`, `unit`, `description`, `value`, `monotonic`, `temporality`, `count`, `sum`, `bounds`, `bucket_counts`, `service`, `resource{}`, `attributes{}` |

`service` and `host` repeat `resource.service.name` / `resource.host.name` so the Explorer and the dev stack queries work
unchanged. With `dataStream: true` the sink creates an index template with a data stream and uses the `create` op
(409 on a replay is success). Strings are mapped as keywords by a dynamic template (timestamps as dates, body as text).
Bulk: batches of `batchSize` documents, item errors are examined one by one: 429 and 5xx are retried with exponential
backoff and jitter, other 4xx are permanent and reported (first reason plus count), never silently dropped.

## 5. Jobs, resumability, idempotency

Job file (yaml), `nebula migrate plan|run|resume|verify -f job.yaml`:
```yaml
version: 1
name: ch-to-os
source:
  type: clickhouse                 # a registered source type
  config: {url: "http://<host>:8123", database: otel, username: nebula}
  secrets: {password: {env: CH_PASSWORD}}   # secretRef: env or file only
  allowedAddressRanges: ["10.0.0.0/8"]      # optional, can only narrow operator policy
sink:
  type: opensearch
  config: {baseUrl: "http://<host>:9200", namespace: migrated}
selection: {names: ["otel_*"], from: "2026-12-01T00:00:00Z", to: "2026-12-02T00:00:00Z", filter: "ServiceName = 'checkout'"}
mapping: {resource: {deployment.environment: prod}, attributeRename: {http_route: http.route}}
run: {window: 1h, concurrency: 4, batchSize: 2000, recordsPerSecond: 0, retries: 3, checkpoint: ./job.checkpoint.json}
```
- Credentials: only `secretRef` (`env: NAME` or `file: /path`, file must not be group or world readable). Literal secrets
  (a `password`, `token`, `secret`, `apiKey` key in `config`) fail validation; secrets never reach logs, plan output,
  errors or the checkpoint (the job fingerprint hashes the spec without secret values).
- Windows: the selected time range is cut into `run.window` slices. A task is (stream, window). Workers
  (`run.concurrency`) read a task, normalise, write batches to the sink (rate limited by `recordsPerSecond`) and the task is marked done in the checkpoint
  (JSON file, written atomically after each task) only after the sink accepted everything. A failing task retries
  (`run.retries`, backoff) and is then marked failed; other tasks continue; the run exits non zero.
- `resume` loads the checkpoint (same job fingerprint required, else refused), skips done tasks and retries failed ones.
  `run` refuses an existing checkpoint unless `--restart`. A crash loses at most the in-flight tasks, which rerun.
- Idempotency: record IDs are deterministic, the OpenSearch sink overwrites by `_id`, the ClickHouse sink collapses by `RecordId`
  on merge. A re-run of any window gives the same final data.
- `plan` is read only: discovers streams and estimated volumes (documents or rows, series times steps), windows, tasks and
  warnings (schemas detected, unmapped columns, translated filters). Nothing is written, nothing is created in the sink.
- `verify`: per signal (metrics: per metric) source count vs sink count over the job range, plus a sample of
  `--sample N` (default 20) records per stream re-read from the source, fetched from the sink by ID and diffed field by field (time at
  millisecond precision, ids, severity, body, resource, attributes). Exit 0 only when counts match and no diff exists.
  The sink target should hold only the migrated data of that range, otherwise counts differ by design.

## 6. Cutover plan
1. `plan` the job, review volume and the mapping; run a one day pilot into a scratch target and `verify` it.
2. Backfill history oldest to newest in windows; `resume` after any interruption; `verify` the range.
3. Dual write: send new telemetry to old and new systems (collector with two exporters) from a chosen cutover time T.
4. Run a final incremental migration for [last migrated, T) and `verify` it.
5. Switch Nebula dashboards (translated, see M9.3, M9.4) and alerts to the new datasources, compare key panels side by side.
6. Keep the old system read only for the retention period, then decommission.

## 7. Limits and out of scope
Typed attributes and nested bodies (strings only), Prometheus raw samples (re-sampled at `step`), exemplars, native
histograms, Splunk metrics and HEC data, saved searches and alerts of Splunk (query translation covers searches),
OpenSearch APM span documents in ECS, live tail migration (use dual write), deletes and updates in the source after a window
was moved, ordering guarantees (sinks are unordered), and exactly-once on ClickHouse before merges. Splunk is validated
against fixtures only (see 3.1).

## 8. Testing
Unit tests with fakes (`httptest` servers shaped like the documented APIs: Splunk, OpenSearch, Prometheus, ClickHouse) run
always. Live tests (`NEBULA_DEVDATA=1`, dev stack of `docs/DEVDATA.md`, tables and indices prefixed `migrate_test_`, removed afterwards)
migrate ClickHouse to OpenSearch, OpenSearch to ClickHouse and Prometheus to ClickHouse and run `verify`.

## 9. The extension, its API and its UI (M9.6)

`nebula.migrate` (`extensions/migrate`) owns the four points of section 1.1 (manifest `provides.points`, ids `migration.source`, `migration.sink`,
`migration.translator`, `migration.dashboard-importer`; the id pattern of points forbids capitals) and the wizard. `nebula.migrate-adapters`
(`extensions/migrate-adapters`) depends on it and contributes the reference adapters declaratively; the Go implementations are in `core/migrate` and
are registered by `cmd/nebula/wire_xmigrate.go` with owner `builtin`. `core/server/migratesvc/manifest_test.go` fails when the manifest and the
registry differ. A third party extension adds a source by listing `nebula.migrate` in `dependencies` and contributing a descriptor; the server resolves the
implementation by id from the registry.

### 9.1 API (`api/openapi.yaml`, tag `migrate`, admin scope, MCP tools included)
| Operation | Does |
|---|---|
| `GET /v1/migrate/types` | installed source and sink types, translators, importers (read scope) |
| `GET/POST /v1/migrate/jobs`, `GET/DELETE /v1/migrate/jobs/{id}` | job records of the caller's tenant |
| `POST .../plan` | dry run: connects, discovers streams, volumes, windows; writes nothing, creates nothing in the target |
| `POST .../run` | background run or resume from the checkpoint; needs `confirm: true` and a plan; `restart` discards the checkpoint |
| `POST .../pause`, `.../cancel` | pause keeps the checkpoint (run resumes), cancel ends the job and removes it |
| `POST .../verify` | counts and sample diff (section 5), background, result on the job |
| `GET .../report` | the downloadable JSON report (`nebula.migration-report`): spec, plan, result, verification, converted queries and dashboards, summary |
| `POST /v1/migrate/queries/translate` | one query through the translators with its report, optionally attached to a job |
| `POST /v1/migrate/dashboards/import` | converts an export with an importer. Without `save` it only reports; with `save` every datasource placeholder must be bound (`bindings`) and the dashboards are written to the caller's storage of `nebula.dashboards` (never overwriting: ids get a suffix) and open there |

Job states: `draft`, `planned`, `running`, `pausing`, `paused`, `cancelling`, `cancelled`, `completed`, `failed`. A server restart turns running jobs into
`paused` (their checkpoint is intact). Config keys: `migrate.enabled` (default true), `migrate.job_timeout` (default 24h).

### 9.2 Who may name what (R21-01)
A job has an `Origin`. The zero value is `OriginTenant`; only `ParseJob` and `LoadJob` (operator job files for the CLI) produce `OriginOperator`.
`Job.CheckOrigin` (called by `Env.Open` and `Session.Run`) refuses a tenant job that has `secrets` (env or file references: an arbitrary read primitive that
would send any environment variable or readable file to an address the job names) or `run.checkpoint` (an arbitrary write location). The API has no such fields (strict
decoder and `additionalProperties: false`); the server picks checkpoint files itself (`<db dir>/migrate-checkpoints/<tenant hex>-<job id>.json`, mode 0600).
An endpoint is either `datasourceId` (the server resolves config and vault credential; only none/basic auth of opensearch, prometheus and clickhouse data sources) or
a new connection `type` + `config` + `credentials`: the credentials are written to the tenant vault as `migrate/<job id>/<side>`, the record keeps only the name,
and the engine receives them as `Endpoint.Resolved` (not serialisable). A literal secret in `config` is refused. Deleting the job deletes the vault entry.
Tests: `TestR2101TenantJobsRefuseEnvFileSecretsAndCheckpointPath` (`core/migrate`), `TestR2101TenantCannotUseEnvFileSecretsOrCheckpointPaths`
(`core/server/migratesvc`), and the HTTP case in `tests/ui/migrate.spec.mjs`; they fail when `CheckOrigin` or the strict decoder is removed.

Other guards: every outbound request uses the netguard client (operator policy, a job only narrows with `allowedAddressRanges`); job rows, runs, reports and
artifacts are scoped by tenant (another tenant gets `not_found`); every step writes an audit row (`migrate.job.create|plan|run|pause|cancel|finish|verify|verify.finish|delete`,
`migrate.query.translate`, `migrate.dashboard.import`) with type names and counts only; error text and verification diffs are scrubbed of every credential value of the job.

### 9.3 The wizard (`/migrate`)
List of migrations (empty state with a starter), then five steps: Source (type from the registry, connection by data source or new connection; credential fields are masked
and cleared once the server holds them), What to move (data, queries, dashboards; time range, names, target), Plan (dry run table and warnings), Run (confirm dialog, progress bar,
pause, resume, cancel), Verify and report (counts, samples, download). Queries and dashboards have their own tools (also reachable without a job). Commands
`ext.nebula.migrate.*` (`get-state`, `define`, `create`, `open`, `plan`, `run`, `pause`, `cancel`, `verify`, `status`, `report`, `translate-query`) cover the same flow; none accepts a credential, `run`
and `cancel` need a person. The page context `migrate` holds names, counts and states only. Budget: `extensions/migrate` 38 KB JS and 3 KB CSS gzip (`tests/ext/size.test.mjs`).

### Dashboards import point (`dashboards.importer`)

`nebula.dashboards` owns the point `dashboards.importer` (`{id,label,route}`); `nebula.migrate` contributes the Grafana, OpenSearch Dashboards and Splunk importers and has an optional dependency on it. The Dashboards list then shows an "Import from <label>" button per contribution that opens `/migrate?tool=dashboards&importer=<id>`. The server never names the dashboards extension: imported dashboards are saved into the user storage of whichever extension owns the point (`Options.DashboardsOwner`, resolved through the extension point registry). Relative time ranges (`-24h`, `now`) of a job are fixed to absolute times when the job is created, so a resume uses the same checkpoint fingerprint.

### Visualization types on dashboard import (X28.8)

The OpenSearch Dashboards and Grafana (and Splunk) importers write v2 dashboards (`schemaVersion` 2: `panel.viz {type, options}`, `panel.queries[]`, `dashboard.requires`).
A source type is an alias in the registry's namespace (`osd:pie`, `osd:horizontal_bar`, `osd:input_control_vis`, `grafana:piechart`, `grafana:barchart`, `grafana:text`, ...) and the
session maps it to a registered type id through the aliases of the visualization registry (`ImportRequest.Viz`, built by `migratesvc` from the same list as
`GET /v1/visualizations`, blocked packs excluded; without a registry the table `dashboards.DefaultVizAliases` of the wave 1 packs applies, a test keeps it equal
to their manifests). Examples: line and area to `nebula.viz.timeseries` (area sets `mode: area`), histogram and horizontal bar to `nebula.viz.bar` (`orientation`),
pie to `nebula.viz.pie` (`donut`), metric to `nebula.viz.stat`, Grafana gauge and bar gauge to `nebula.viz.gauge`, markdown and Grafana text panels to `nebula.viz.markdown`
(a panel without a query; raw HTML is removed from the text). `unit`, `min` and `max` of a Grafana panel are kept as options only where the type's schema takes them.

A type no installed pack knows (`osd:vega`, `osd:region_map`, `grafana:geomap`, `splunk:scatter`, a pie when the pack is off) is not dropped: the panel is a placeholder with
`viz.type` equal to the alias, keeps its translated query when there is one (a type without aggregations, like Vega, gets no query), the report says
`no installed visualization pack provides "osd:pie"` and the dashboard's `requires` lists the alias, so the Dashboards page shows the missing-type banner with Install and the
panel draws its data as a table until the pack is installed. Panels that cannot be translated at all (query errors, library panels, news and list panels) are still skipped and listed.
Splunk HTML panels still become the dashboard description. Tests: `core/migrate/dashboards/all` (goldens, `TestUnknownTypesBecomePlaceholders`, `TestMarkdownCarriesNoHTML`, `TestDefaultAliasesMatchManifests`).
