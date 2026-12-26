# Performance and load tests (X8)

Reproducible, pure Go and Node, no external load tool. Everything starts its own processes on ephemeral loopback ports
with synthetic data (the built-in `static` connector, an in-memory store, the well-known `--dev` tokens). Nothing
talks to a real service.

```
npm run perf:smoke        # about 20 s: benchmarks + load + shell + dev rebuild, then the budget check
npm run perf -- --full    # about 80 s: longer runs, steadier numbers (3 benchmark repetitions, 32 clients x 8 s)
npm run bench             # Go benchmarks only, human readable
node tests/perf/compare.mjs --results perf-results.json [--baseline older.json]
```

## What is measured
| Group | How | Metrics |
|---|---|---|
| Go benchmarks | `*_bench_test.go` next to the code: `spec.Parse`, `spec` input schemas, MCP `tools/list` round trip through the handler, `buildTools`, `GET /v1/extensions`, bearer token verify, trusted-proxy verify, vault AES-GCM seal+open, frame JSON encoding (10 and 1000 rows) | ns/op, B/op, allocs/op |
| API load | `cmd/nebula-bench` builds (or takes `-bin`) the real binary, starts it on `127.0.0.1:0`, creates a static datasource, then N concurrent keep-alive clients hammer each endpoint for a fixed time: `healthz`, `listExtensions`, `queryStatic100Rows` (datasource query), `mcpToolsList`, `agentStream` | requests, rps, p50/p95/p99/max ms, error rate; server RSS start/peak/end, server CPU seconds, boot time |
| Shell | size of the embedded shell assets (gzip level 9) and boot time in headless Chromium (`tests/perf/shell-boot.mjs`: navigation start until `<html data-ready>`, fresh browser context per run, first run dropped) | gzip bytes, raw bytes, median/p95 boot ms |
| Dev server | the real `core/dev` supervisor on a scratch copy of the repository (the checkout is never touched): cold start, edit a shell source until `reload-shell`, edit a Go constant until the restarted server is healthy | ms |

`agentStream` is reported as skipped until the agent gateway (M2b) is wired: the driver probes
`POST /v1/agent/sessions`, and when it answers 201 it automatically measures the SSE stream (read to EOF) as well.
The boot-time and dev-rebuild parts report why they were skipped when node, Playwright's Chromium or `node_modules`
is missing; budgets for them are not "required", so a skip never fails a run.

## Budgets (`tests/perf/budgets.json`)
- **Absolute budgets** are deliberately generous, 20 to 100 times the numbers below, so a 2 vCPU shared runner passes
  and only order-of-magnitude regressions (an accidental O(n^2), a blocking call, a leaked goroutine) trip them.
  Error rates must be exactly 0 and are `required`.
- **Deterministic metrics have tight budgets**: allocations per op, bundle gzip size (limit 150 KiB; regression limit 10%).
- **Regression check** (`regression` section): a metric may be at most `maxPct` worse than the baseline (default
  100%, i.e. twice as slow; throughput 60% lower; allocations 25%). Tiny values below a `noiseFloor` and p50/p99/RSS
  are not compared. The baseline is the previous run published by `perf.yml`, taken from the live site, so it comes
  from the same runner class. Without a baseline only absolute budgets apply.
- **Variance**: on shared CI runners expect 20 to 50% run-to-run noise on latency and throughput and a few percent
  on ns/op. That is why time limits are loose and allocation/size limits are tight. Do not tighten a time budget
  without looking at several published runs on the trend page first. Change budgets in the same PR that explains why.

## CI
- `ci.yml` job `perf-smoke`: runs the smoke suite on every push and PR and enforces the absolute budgets.
- `perf.yml`: nightly (03:17 UTC) and manual (`workflow_dispatch`, optional `full`). Measures, then the `publish` job
  compares with the previously published run, builds the site and deploys it (also when the comparison failed,
  so the failing numbers are public), then fails the run. Raw results: `data/perf-latest.json` and
  `data/perf-history.json` on the Pages site, trend sparklines in `perf.html`. Results are also kept as the
  `perf-results` artifact for 90 days.

## Measured numbers (not CI-runner numbers)
Machine: cloud VM, 16 vCPU (AMD EPYC), Linux, Go 1.27.5. The load driver and the server share the same 16 cores, so
throughput is a lower bound for the server alone. `--full` mode (32 clients x 8 s per endpoint, 3 benchmark
repetitions, fastest kept). **A GitHub-hosted runner has fewer, slower, shared cores: expect roughly 3 to 10 times
lower throughput and higher latency there. Use these numbers as a reference for this machine only; the published
trend page shows the CI-runner numbers.**

| Go benchmark | Time/op | Bytes/op | Allocs/op |
|---|---:|---:|---:|
| `spec.Parse` (embedded OpenAPI) | 1.94 ms | 777,697 | 13,850 |
| `spec` input schemas, all operations | 14.0 us | 22,096 | 163 |
| MCP `tools/list` through the handler | 63.7 us | 18,635 | 242 |
| `buildTools` | 20.3 us | 31,360 | 252 |
| `GET /v1/extensions` through the handler | 7.9 us | 7,888 | 41 |
| bearer token verify | 57 ns | 0 | 0 |
| trusted-proxy verify | 135 ns | 32 | 2 |
| vault seal + open (AES-256-GCM) | 2.4 us | 2,736 | 9 |
| frame JSON encode, 10 rows | 4.2 us | 880 | 23 |
| frame JSON encode, 1000 rows | 304 us | 51,668 | 2,003 |

| Endpoint (32 clients) | Requests/s | p50 ms | p95 ms | p99 ms | Errors |
|---|---:|---:|---:|---:|---:|
| `GET /healthz` | 72,114 | 0.32 | 1.08 | 1.85 | 0 |
| `GET /v1/extensions` | 86,798 | 0.26 | 0.86 | 1.37 | 0 |
| `POST /v1/datasources/{id}/query` (static, 100 rows) | 10,929 | 2.18 | 7.87 | 11.7 | 0 |
| `POST /mcp` `tools/list` | 35,098 | 0.70 | 1.84 | 2.83 | 0 |
| SSE agent stream | skipped: agent gateway not wired yet | | | | |

| Other | Value |
|---|---|
| Server boot to healthy | 22 ms |
| Server RSS start / peak under load | 18.5 MB / 31.8 MB |
| Shell bundle (5 files) | 10,740 bytes raw, 5,163 bytes gzip (largest file `app.js`) |
| Shell boot in headless Chromium, median of 10 (p95) | 45.7 ms (53.3 ms), local loopback |
| Dev server cold start (all targets built, server up) | 3.2 s |
| Dev server: edit shell source until reload event | 67 ms |
| Dev server: edit Go source until new server healthy | 0.91 s |

The first rows are what `tests/perf/budgets.json` was derived from. Re-measure with `npm run perf -- --full` after
changing hardware class or after an intentional performance change, and update the table together with the budgets.
