# Local dev data stack (M8.1)

A throwaway stack of real data sources with realistic demo data, for building and testing the Explorer, Trace and
Metric experiences, the PPL/PromQL/SQL layer and the connectors. Everything is loopback only.

| Service | Container | Host address | Notes |
|---|---|---|---|
| OpenSearch 2.17 (single node) | `nebula-dev-opensearch` | `127.0.0.1:19200` | security plugin disabled (see below), SQL/PPL plugin included |
| Prometheus 2.55 | `nebula-dev-prometheus` | `127.0.0.1:19090` | remote-write receiver on, 48h out-of-order window |
| ClickHouse 24.8 | `nebula-dev-clickhouse` | HTTP `127.0.0.1:18123`, native `127.0.0.1:19000` | user `nebula`, database `otel`, generated password |

Volumes: `nebula-dev-opensearch-data`, `nebula-dev-prometheus-data`, `nebula-dev-clickhouse-data`. These ports do not
collide with Nebula (8210), host-app (8200) or ComfyUI (8188). Override with `NEBULA_DEV_OS_PORT`,
`NEBULA_DEV_PROM_PORT`, `NEBULA_DEV_CH_HTTP_PORT`, `NEBULA_DEV_CH_NATIVE_PORT`.

## Commands
```
npm run devdata:up       # create the env file if missing, start the containers, wait for health, seed if empty
npm run devdata:seed     # regenerate and reload the demo data (idempotent: replaces it)
npm run devdata:status   # container state and row counts
npm run devdata:down     # stop and remove the containers (data volumes stay)
bash scripts/devdata.sh reset   # also deletes the data volumes
npm run test:devdata     # connector integration tests against the live stack (NEBULA_DEVDATA=1)
```
Only containers and volumes named `nebula-dev-*` are touched. Containers have `restart: "no"`: they do not come back
after a reboot, run `devdata:up` again. Images are pinned by digest.

## Credentials
The only secret is the ClickHouse password. `devdata:up` generates it into `~/.config/nebula/devdata.env`
(`NEBULA_DEV_CH_PASSWORD=...`, mode 600; override the location with `NEBULA_DEVDATA_ENV`). The file is outside the
repository, and `.env` files are git-ignored anyway. `down` and `status` never create it. With `CLICKHOUSE_USER` set the
image locks the passwordless `default` user (verified: a `default` login is rejected).

OpenSearch and Prometheus have no authentication. That is acceptable only because their ports are bound to 127.0.0.1
and the data is synthetic, but any local process, or a web page issuing simple requests to `127.0.0.1`, can read them.
Never publish these ports, never put real data in them.

## Registering them in Nebula (SSRF guard)
Connectors refuse loopback addresses by default, and what a connector may reach is decided by the **operator**, never by
a datasource: a datasource's `allowedAddressRanges` can only narrow, and the old `allowLoopback` flag is ignored. To use
the dev stack, allow exactly its address in the platform configuration (not in the datasources):
```
NEBULA_CONNECTORS_ALLOWED_RANGES=127.0.0.1/32      # or connectors.allowed_address_ranges: ["127.0.0.1/32"]
```
`nebula serve --dev` also turns `connectors.block_private_ranges` off by default; cloud metadata and link-local addresses
can never be allowed. Then create the datasources with plain config:
- OpenSearch: `{"baseUrl":"http://127.0.0.1:19200"}` (type `opensearch`)
- Prometheus: `{"baseUrl":"http://127.0.0.1:19090"}` (type `prometheus`)
- ClickHouse: `{"url":"http://127.0.0.1:18123","database":"otel","username":"nebula"}` plus secret `password` from the env
  file (type `clickhouse`)

Do this in a development tenant. The tests set the same allowance for themselves and assert that without it, and with a
datasource that lists the range on its own, the guard blocks the connection.

## Demo data
The generator lives in `core/sampledata` and is shared with the sample data extension, which an admin uses to install the same kind of data into any datasource from the UI (`docs/SAMPLE-DATA.md`).
`cmd/nebula-devdata` generates a deterministic data set (seed 42) for the last 24 hours: five services (`frontend`,
`checkout`, `payment`, `inventory`, `auth`), about 3000 traces / 11k spans with parent and child spans, a daily load curve,
errors and slow requests, about 10k logs (levels DEBUG/INFO/WARN/ERROR, OTel-style fields) and metrics derived from the same
requests, so logs, traces and metrics tell one story. Log records carry `trace_id` and `span_id` of the span that
emitted them.

- OpenSearch: indices `otel-logs-demo` (`@timestamp, service, severity_text, severity_number, body, trace_id, span_id, host, attributes.*`)
  and `otel-traces-demo` (`@timestamp, end_time, trace_id, span_id, parent_span_id, name, service, kind, status_code, duration_ms, attributes.*`).
- ClickHouse database `otel`: `otel_logs`, `otel_traces`, `otel_metrics_gauge`, `otel_metrics_sum`, `otel_metrics_histogram`
  (column names follow the OpenTelemetry ClickHouse exporter: `Timestamp, TraceId, SpanId, ServiceName, SeverityText, Body, ...`;
  metrics are sampled once per minute).
- Prometheus (30 s resolution, backfilled through remote write, `job="demo"`): `http_server_requests_total{service,route,method,status}`,
  `http_server_request_duration_seconds_{bucket,sum,count}{service}`, `process_cpu_usage`, `process_resident_memory_bytes`, `up`.

Example queries:
```
PPL   source=otel-logs-demo | stats count() by service
PPL   source=otel-traces-demo | where status_code = 'ERROR' | stats count(), avg(duration_ms) by service
PromQL sum by (service) (rate(http_server_requests_total[5m]))
PromQL histogram_quantile(0.95, sum by (le, service) (rate(http_server_request_duration_seconds_bucket[1h])))
SQL   SELECT ServiceName, count() FROM otel.otel_logs GROUP BY ServiceName      -- ClickHouse
SQL   SELECT count() FROM otel.otel_logs l JOIN otel.otel_traces t ON l.TraceId = t.TraceId AND l.SpanId = t.SpanId
```
Time ranges are relative to the moment of seeding. Re-seed (`npm run devdata:seed`) to move the window to now.

## Integration tests and CI
`core/server/connector/devdata/devdata_test.go` runs the OpenSearch, Prometheus and ClickHouse connectors against the live
stack: test connection (and failure cases: wrong password, unreachable port, loopback without allowlist), PPL, SQL, DSL,
PromQL instant/range/quantile/label discovery, ClickHouse SQL with time-range parameters, joins, schema discovery and
the read-only guard, and the frame shapes. They are skipped unless `NEBULA_DEVDATA=1`, so `go test ./...` and `npm test`
need no Docker. The `datastack` job in `.github/workflows/ci.yml` runs them with OpenSearch and ClickHouse as service
containers and Prometheus through `docker run` (service containers cannot pass flags), seeding with `go run ./cmd/nebula-devdata seed`.
See `docs/CI.md`.
