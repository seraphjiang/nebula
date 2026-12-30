# Performance and load tests (X8)

Reproducible, pure Go and Node, no external load tool. Everything starts its own processes on ephemeral loopback ports
with synthetic data (the built-in `static` connector, an in-memory store, the well-known `--dev` tokens). Nothing
talks to a real service.

```
npm run perf:smoke        # about 3 to 4 min: benchmarks + load + every endpoint (1 and 8 clients) + shell + every page + dev rebuild, then the budget check
npm run perf -- --full    # about 12 min: longer runs, steadier numbers (3 benchmark repetitions, 32 clients x 8 s, endpoints at 1, 8 and 32 clients, 5 page visits per cell)
node tests/perf/run.mjs --no-pages --no-api   # only the older suites (about 40 s)
npm run perf:pages        # only the page load times (node tests/perf/pages.mjs --runs 3 --out pages.json)
node tests/perf/run.mjs --report              # also renders docs/perf/LATEST.md and docs/perf/latest.json from this run
node tests/perf/report.mjs a.json b.json c.json --out docs/perf/LATEST.md --json docs/perf/latest.json   # median of repeated runs
npm run bench             # Go benchmarks only, human readable
node tests/perf/compare.mjs --results perf-results.json [--baseline older.json]
```

## What is measured
| Group | How | Metrics |
|---|---|---|
| Go benchmarks | `*_bench_test.go` next to the code: `spec.Parse`, `spec` input schemas, MCP `tools/list` round trip through the handler, `buildTools`, `GET /v1/extensions`, bearer token verify, trusted-proxy verify, vault AES-GCM seal+open, frame JSON encoding (10 and 1000 rows) | ns/op, B/op, allocs/op |
| API load | `cmd/nebula-bench` builds (or takes `-bin`) the real binary, starts it on `127.0.0.1:0`, creates a static datasource, then N concurrent keep-alive clients hammer each endpoint for a fixed time: `healthz`, `listExtensions`, `listDatasources`, `listDatasourceTypes`, `queryStatic100Rows` (native datasource query), `queryLangPromQLRange` and `queryLangPromQLInstant` (`POST /v1/query` through the language layer to a Prometheus datasource with a bearer secret, backed by an in-process fake HTTP server, so every call reads the credential from the vault), `analyzeQuery` (`POST /v1/query/analyze`), `mcpToolsList`, `agentStream` (SSE, built-in fake model) | requests, rps, p50/p95/p99/max ms, error rate; server RSS start/peak/end, server CPU seconds, boot time |
| Shell | size of the embedded shell assets (gzip level 9) and boot time in headless Chromium (`tests/perf/shell-boot.mjs`: navigation start until `<html data-ready>`, fresh browser context per run, first run dropped) | gzip bytes, raw bytes, median/p95 boot ms |
| Dev server | the real `core/dev` supervisor on a scratch copy of the repository (the checkout is never touched): cold start, edit a shell source until `reload-shell`, edit a Go constant until the restarted server is healthy | ms |

The server runs with the query cost guard lifted through a scratch config file (its defaults, 120 queries per token per
minute and 8 concurrent, would turn the test into a rate-limit test; the guard has its own unit tests) and with
`--agent-provider fake`. Connectors may reach the fake backend only through `NEBULA_CONNECTORS_ALLOWED_RANGES=127.0.0.1/32`.
A static datasource has no query language, so `POST /v1/query` is measured against the Prometheus fake; the static
connector is covered by `queryStatic100Rows`. Agent sessions rotate over a pool of 512 (a busy session answers 409).
The boot-time and dev-rebuild parts report why they were skipped when node, Playwright's Chromium or `node_modules`
is missing; budgets for them are not "required", so a skip never fails a run.

## Every endpoint, every page, authorization cost (X38)
The readable tables are in **`docs/perf/LATEST.md`** (generated; median of three runs of the smoke-size suite plus the full endpoint set, raw numbers in `docs/perf/latest.json`). They answer three questions:
| Question | Suite | How |
|---|---|---|
| How many requests per second and how fast, per endpoint? | `api` in `cmd/nebula-bench` (`-suites api`, `-api-clients 1,8,32`, `-api-duration 1.5s`; smoke: clients 1 and 8, 0.4 s) | Every `GET` operation of `api/openapi.yaml` and the main writes (`extStoragePut`, `upsertFlag`, `updateDatasource`, `createAgentSession`, `createDatasource`, `setMyExtensionEnabled`) against the real binary with synthetic data (a static datasource, an installed extension, a session, a flag, stored documents). The path parameters are filled from the seeded data. An endpoint is first probed once and measured only when it answers 2xx; the others are listed as skipped with the reason (a signed-in feedback item, a visualization pack, a migration job and a registry are not seeded yet, X38.6). Closed loop of N keep-alive clients; RPS, p50/p95/p99, error rate. |
| How long does a page take to load? | `tests/perf/pages.mjs` | Headless Chromium, light theme, 1440 and 390 wide, every shell route and every nav route of the 15 first-party extensions (core, viz packs, help, sample data with dashboard templates, dashboards, explorers, search...) installed in a fresh server. Cold = a new browser context with an empty cache; warm = a second visit in the same context. Per cell the median of N visits of: ready (navigation start to `<html data-ready>`), settled (last response finished), largest contentful paint, bytes transferred, request count. |
| What does authorization cost? | `BenchmarkAuth*` in `core/server/httpapi/bench_test.go` | Credential lookup, scope check, and the same cheap handler with and without a credential; X36 and X37 compare against them. Real token verification and trusted-proxy verification already have `BenchmarkTokenAuth` and `BenchmarkProxyAuth`. |

Results JSON: `perf-results.json` (keys `api.endpoints.<operationId>.runs.<clients>`, `pages.pages.<route>.<width>.<cold|warm>`, `bench`). Flattened metric names: `api.<operationId>.c<clients>.<rps|p50Ms|p95Ms|p99Ms|errorRate>` and `page.<route>.w<width>.<cold|warm>.<readyMs|settledMs|lcpMs|bytes>`. The budgets for them are generic `patterns` in `budgets.json` (one glob per family, so a new endpoint or page is covered the moment it is measured): error rate exactly 0, RPS at least 5, p95 at most 1.5 s, p99 at most 4 s, page ready at most 8 s, cold transfer at most 3 MiB. Regression against a baseline: RPS 70 percent, page time 150 percent, page bytes 25 percent (with noise floors). `perf.test.mjs` tests the flattening, the patterns and the report.

The box is shared and noisy: run the suite several times and give `report.mjs` all the files, it takes the median of every number. Run-to-run noise of a single cell is 20 to 50 percent on latency, so read the tables for orders of magnitude and for outliers, not for 10 percent differences.

First numbers (2026-12-27, 16 vCPU shared box, medians of three runs, details in `docs/perf/LATEST.md`):
- **Endpoints** (46 measured, 7 skipped, 0 errors in every run): the cheap reads (version, flags, extension points, query languages, store search) do 8,000 requests per second with one client and 45,000 to 100,000 with 8 to 32 clients, p99 under 1.5 ms. Reads that touch a store (extensions, datasources, tokens, audit, boot, roles) do 4,500 to 5,500 with one client and 8,000 to 12,000 with 8 or 32, p95 2 to 11 ms at 32 clients. Writes: 3,300 to 4,500 with one client; `createDatasource` is the slowest write (2,000 at one client, 800 at 32 clients, p99 165 ms: it validates and seals a credential per call). Outliers to watch: `GET /v1/datasources/health` 115 to 180 rps (p99 620 ms at 32 clients) and `GET /v1/sampledata/export` 23 to 195 rps.
- **Pages** (15 routes x 2 widths, cold and warm): shell ready (`<html data-ready>`) 220 to 240 ms cold and warm for every page, last response finished at about 200 ms, largest contentful paint 100 to 250 ms, 490 to 560 KB transferred cold (about 100 to 160 KB warm), 76 to 91 requests. Pages are dominated by the shell and extension bundles, not by data; the 390 px width is not slower than 1440.
- **Authorization path today**: credential lookup 75 ns, scope check 17 ns, both without allocation. A whole request with a credential costs 8.7 us against 8.3 us for a public one (+0.45 us, +7 allocations). X36 (resource checks) and X37 (policy cache) must stay within a few microseconds of this.
- `shell.gzipBytes` (whole embedded dist, 73 files) measures 272,533 bytes against the 150 KiB budget, so the old absolute shell budget fails on a clean build; the figure of 82,962 in the table below predates the shared kit chunks (X23). This is not new in X38 (the budget metric is unchanged) but the smoke run reports it, see the backlog.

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
Machine: cloud VM, 16 vCPU (x86-64), Linux, Go 1.27.5. The load driver and the server share the same 16 cores, so
throughput is a lower bound for the server alone. `--full` mode (32 clients x 8 s per endpoint, 3 benchmark
repetitions, fastest kept). **A GitHub-hosted runner has fewer, slower, shared cores: expect roughly 3 to 10 times
lower throughput and higher latency there. Use these numbers as a reference for this machine only; the published
trend page shows the CI-runner numbers.** Run-to-run noise on this shared machine is 20 to 100% for the heavier
endpoints (two consecutive runs gave 295 us and 627 us for the 1000-row frame encode), so read order of magnitude.

| Go benchmark | Time/op | Bytes/op | Allocs/op |
|---|---:|---:|---:|
| `spec.Parse` (embedded OpenAPI) | 5.9 ms | 2,455,762 | 44,543 |
| `spec` input schemas, all operations | 54 us | 77,376 | 572 |
| MCP `tools/list` through the handler | 211 us | 43,385 | 573 |
| `buildTools` | 77 us | 91,417 | 700 |
| `GET /v1/extensions` through the handler | 9.1 us | 7,920 | 42 |
| bearer token verify | 66 ns | 0 | 0 |
| trusted-proxy verify | 165 ns | 32 | 2 |
| vault seal + open (AES-256-GCM) | 1.8 us | 2,736 | 9 |
| vault credential Get, data key cached | 25 us | 3,150 | 46 |
| vault credential Get, cache off | 28 us | 4,499 | 51 |
| vault credential Put (new data key, wrap, seal, store) | 63 us | 3,651 | 32 |
| frame JSON encode, 10 rows | 4.3 us | 944 | 23 |
| frame JSON encode, 1000 rows | 295 us | 51,742 | 2,004 |

The vault Get is dominated by the SQLite read, not by key handling: with a local key provider the cache saves only about
10% (25 vs 28 us). It matters with a KMS provider, where every uncached Get adds a network round trip. The OpenAPI document
grew since the first measurement (spec parse 1.9 to 5.9 ms, 13,850 to 44,543 allocations), which is why those budgets were raised.

| Endpoint (32 clients) | Requests/s | p50 ms | p95 ms | p99 ms | Errors |
|---|---:|---:|---:|---:|---:|
| `GET /healthz` | 73,474 | 0.30 | 1.08 | 2.02 | 0 |
| `GET /v1/extensions` | 63,456 | 0.34 | 1.25 | 2.53 | 0 |
| `GET /v1/datasources` | 4,529 | 5.55 | 18.3 | 27.8 | 0 |
| `GET /v1/datasource-types` | 4,691 | 4.76 | 19.9 | 31.4 | 0 |
| `POST /v1/datasources/{id}/query` (static, 100 rows) | 8,704 | 2.65 | 10.2 | 15.9 | 0 |
| `POST /v1/query` PromQL range (fake Prometheus, 2 series x 60 points, vault read per call) | 2,276 | 9.66 | 41.0 | 62.7 | 0 |
| `POST /v1/query` PromQL instant (same) | 3,055 | 8.32 | 25.4 | 41.5 | 0 |
| `POST /v1/query/analyze` (PromQL) | 8,537 | 2.38 | 12.1 | 20.1 | 0 |
| `POST /mcp` `tools/list` | 7,275 | 3.45 | 11.4 | 18.3 | 0 |
| SSE agent stream (fake model, one message to EOF) | 1,741 | 17.2 | 32.8 | 42.1 | 0 |

With the default guard (120 queries per token per minute) the same endpoints answer 429 after two seconds of load: that is
the product behaving as designed, and the reason the driver lifts it.

| Other | Value |
|---|---|
| Server boot to healthy | 76 ms |
| Server RSS start / peak under load | 48.8 MB / 64.6 MB |
| Shell bundle (33 files, whole build) | 250,524 bytes raw, 82,962 bytes gzip (largest file `chunk-UHUE64IJ.js`) |
| Shell boot in headless Chromium, median of 10 (p95) | 134 ms (141 ms), local loopback |
| Dev server cold start (all targets built, server up) | 10.3 s |
| Dev server: edit shell source until reload event | 102 ms |
| Dev server: edit Go source until new server healthy | 1.4 s |

The first rows are what `tests/perf/budgets.json` was derived from. Re-measure with `npm run perf -- --full` after
changing hardware class or after an intentional performance change, and update the table together with the budgets.

## Size tracking
Every build and iteration is measured and kept in git, so size growth is visible per commit.

```
npm run size                       # measure the current build (needs build:shell, build:ext, ui:build; add -- --build to run them), print the tables, run the gate
npm run size -- --browser          # plus browser metrics from headless Chromium
npm run size -- --record           # append a line to docs/perf/size-history.jsonl, regenerate docs/perf/SIZE.md
npm run size:record                # = scripts/record-size.sh: build everything, measure with browser metrics, record
node scripts/size-backfill.mjs --count 10   # seed the history from past commits (scratch worktrees; ones that fail to build are skipped)
```
What is measured (raw, gzip level 9, brotli quality 11):
- **Homepage critical path** (`home.*`): `index.html`, `shell.css`, `boot.js`, `sdk.js`, `app.js` and every chunk it imports statically (the shared kit files too, resolved through `kit.json`, when the app imports them). Deterministic, this is what the gate uses.
- **Homepage as loaded** (`homeLoaded.*`, with `--browser`): every file Chromium actually requested until the network was idle, including the chunks `app.js` imports dynamically before it reports ready and the agent panel.
- **Sign-in path** (`login.*`), **whole shell** (`shell.*`, per-file table), **every extension bundle** (`ext.<id>.*`, JS plus CSS), **@nebula/ui** (`ui.*`) and the **Go binary** stripped with `-ldflags "-s -w"` (`go.bytes`, `go.gzip`).
- **Browser** (`browser.*`, median of 5 cold-cache runs, loopback): ready time (navigation start to `<html data-ready>`), first contentful paint, requests and transferred bytes until ready and in total, long tasks over 50 ms and their summed time (`tests/perf/home-metrics.mjs`).

- **Wire bytes** (`browser.wireIdentity`, `browser.wireGzip`, `browser.wireBrotli`, with `--browser`): the files of the homepage fetched once more with `Accept-Encoding: identity`, `gzip` and `br, gzip`, summing the `Content-Length` the server really sends. `browser.transferToReady` is what Chromium (which offers br) measured.

Recording. `docs/perf/size-history.jsonl` holds one JSON line per run: `{v, sha, subject, ts, metrics}`; `docs/perf/SIZE.md` is generated from it (latest, delta versus the previous run and versus 10 runs ago, a 20-run sparkline). `scripts/record-size.sh` is the entry point for a git `post-commit` hook; nothing installs the hook for you, the script header shows the two lines to put in `.git/hooks/post-commit`. A repeated record of the same commit with the same numbers adds nothing. `perf.yml` measures on the runner and the Pages site gets a `size.html` page (history from git plus the published build) and `data/size-history.json` next to the performance trend; `ci.yml` job `perf-smoke` prints the tables into the job summary.

Gate. The homepage critical path gzip may grow at most 10% versus the last recorded value (`tests/views/size.test.mjs`, also `npm run size` and the CI step). An intentional bigger growth: run with `NEBULA_SIZE_ALLOW_GROWTH=1`, then `npm run size:record` so the new value becomes the reference. The older absolute budgets in `tests/views/size.test.mjs` and `tests/ext/size.test.mjs` are unchanged.

## Performance budgets: size, build time, boot time, first paint (X2)
What existed before X2, all still in force: the shell gzip ratchet (`tests/views/shell-gzip-ratchet.test.mjs`, baseline `tests/perf/shell-gzip-baseline.json`, hard cap 307200 B), the views budget (`BUDGET` in `tests/views/size.test.mjs`, initial app, login, lazy screens, total, kit), the extension bundle sizes (`tests/ext/size.test.mjs`), the vanilla wire check in `tests/vanilla/boot.spec.mjs`, the size history (`scripts/record-size.sh`, `docs/perf/size-history.jsonl`), the shell boot time in the perf run (`tests/perf/shell-boot.mjs`, absolute budgets in `tests/perf/budgets.json`) and the API and Go benchmark budgets above. What X2 adds, each as a test in an existing group, deterministic by median and generous ceilings:

| Budget | Test (group) | Measures | Ceiling | Baseline file |
|---|---|---|---|---|
| Boot time, first boot | `tests/perf/boot-time.test.mjs` (e2e-dev) | the real binary, `--wasm` and the core extensions in the registry, spawn until `/healthz` 200 (poll step 100 ms), on a fresh EMPTY data directory (migrations, extension install), median of 3 starts | max(3 x baseline, 3 s) | `tests/perf/boot-baseline.json` (`firstBootMs`) |
| Boot time, warm | same test | the same, median of 5 restarts on the same scratch data directory | max(3 x baseline, 2 s) | same file (`medianMs`) |
| Build time | `tests/perf/build-time.test.mjs` (e2e-dev, not a quick group: three shell and three Go builds cost about 8 s) | `buildShell` into a scratch directory and `go build -ldflags "-s -w" ./cmd/nebula` into one, median of 3 each, warm cache; a compile error shows the stderr tail | max(2 x baseline, 1.5 s shell / 30 s Go) | `tests/perf/build-baseline.json` |
| First paint | `tests/vanilla/paint.spec.mjs` (vanilla-e2e) | DOMContentLoaded, first contentful paint and `data-ready` of the vanilla shell, median of 3 reloads (Navigation and Paint Timing, each read at its own moment) | 4 s, 5 s, 8 s | none: fixed ceilings in the spec |

**What actually limits (the floor, not the multiplier).** On this box every ceiling is bound by its floor, not by "3 x" or "2 x": warm boot 308 ms x 3 = 0.9 s is below the 2 s floor, first boot 714 ms x 3 = 2.1 s is below 3 s, the shell build 72 ms x 2 and the Go build 826 ms x 2 are far below 1.5 s and 30 s. A boot that grows from 0.3 s to 1.9 s still passes. The floors are there so the full run (load average 12 to 20) does not flake them. They were set from numbers measured under load (24 busy processes, load average 16 to 24; the `loaded` block of each baseline file): warm boot 819 to 835 ms (2.7 x the idle median), first boot 1198 to 1346 ms (1.9 x), shell build 259 to 363 ms, warm Go build 2.3 to 4.1 s. Floors: warm boot 2 s (2.4 x the worst loaded sample), first boot 3 s (2.2 x the worst loaded sample), shell 1.5 s (4 x), Go 30 s (the cold-cache Go build takes 26 s here and a CI job may have a cold cache, so the Go floor is "a cold build fits", not a loaded one). A wrapper binary that sleeps 3.5 s before it starts fails the boot test (first boot 4.1 s against 3 s). The failure messages say which term binds.

Numbers seen on the 16 vCPU box (2026-12-30; a CI runner is slower): **first boot on an empty data directory 714 ms, warm restart 308 ms** (the 100 ms poll step is part of both; the real boot is below); **shell build 72 ms**, **Go build 0.8 s warm and 26.2 s cold** (fresh `GOCACHE`; recorded by hand with `NEBULA_PERF_RECORD=1 NEBULA_PERF_COLD=1 node --test tests/perf/build-time.test.mjs`, not run by the test), `npm run build:ext` 2.1 s, `npm run ui:build` 2.4 s (timed by hand, not tested); **first paint on warm reloads: DOMContentLoaded 30 ms, first contentful paint 52 ms, ready 130 ms** (the cold first load: 160, 190 and 1015 ms). The paint ceilings are about 100 times the warm numbers on purpose: they catch a shell that became an order of magnitude slower to show anything, nothing finer.

Re-recording a baseline needs a reason in the commit: `NEBULA_PERF_RECORD=1 node --test tests/perf/boot-time.test.mjs` (or `build-time.test.mjs`) rewrites the idle numbers; add `NEBULA_PERF_LOADED=1` while the box is loaded (for example 24 busy processes) to rewrite the `loaded` block. Floors are edited by hand with the reason in `_floors`. A time ceiling is not tightened without several runs, as for the budgets above. Not done: a cold Go build budget in CI (it depends on the runner's cache), and a boot budget for a large database (the scratch data is empty, so migrations and extension scans on a big workspace are not measured).

## Shared kit (X23)

Before X23 every extension bundled its own preact and the kit parts it used (about 25 KB gzip each), so the browser downloaded the kit once per extension and every kit change raised the budgets of nine extensions. Now `scripts/build.mjs shell` builds `preact`, `preact/hooks`, `preact/jsx-runtime`, `@nebula/ui`, `/data`, `/charts` and `/palette` once into `dist/shell/kit-<name>-<hash>.js` plus shared `kit-chunk-<hash>.js`; `boot.js` (names baked in at build time, no extra request) installs them in the import map and extension builds mark them external. The shell itself keeps a private copy (docs/ISOLATION.md, "Shared kit").

Measured (gzip level 9, same sources; before = main at the start of X23):

| What | Before | After |
|---|---:|---:|
| extension JS gzip: explore / dashboards / search | 26.3 / 37.8 / 26.3 KB | 8.3 / 13.1 / 4.8 KB |
| extension JS gzip: explorer / metrics / trace | 41.1 / 44.6 / 41.7 KB | 16.1 / 13.6 / 18.2 KB |
| extension JS gzip: datasources / devtools / sample-data | 32.5 / 27.2 / 26.4 KB | 9.0 / 10.9 / 7.5 KB |
| home critical path | 36.9 KB | 38.5 KB (+1.5 KB: seal, kit mode and version check code) |
| home page plus explorer, metrics and trace (JS and CSS) | 173.3 KB | 142.6 KB (home 38.5, the three extensions 56.8, kit files they load 47.4 once) |
| the same with all nine extensions | about 360 KB | about 190 KB, and each further extension costs only its own code |

The kit files are preloaded (`modulepreload`) only on pages that import extensions; a deployment without extensions and the sign-in screen never download them. Cache behaviour: `kit-*.js` names carry a content hash, so `serveAssetBytes` sends `Cache-Control: public, max-age=31536000, immutable` (regexp `hashedChunk` in `core/server/httpapi/assets.go`; `kit.json`, `boot.js` and `app.js` revalidate through the ETag). A kit change renames only the files that changed, and extensions need no rebuild for it (their bundles keep working through the import map) and no budget change: `tests/ext/size.test.mjs` budgets are now 3% above the extension's own code, the kit is budgeted once in `tests/views/size.test.mjs` (kit files 49.7 KB gzip, 52 KB budget). Trade-off: a page with extensions downloads the whole kit entries it imports (no per-extension tree shaking across the import map); the sign-in page is unchanged.

M7.4b re-measurement (main 631cc6f, gzip as `buildExt` reports it, same sources; "own copy" is the same build with `--bundle-kit`, the state before X23). Nothing in the shell changed, so the shell gzip (304,639 B) and the first paint on the wire are unchanged; the extension tests/ext/size.test.mjs budgets are already within about 3% of these numbers, so none moved.

| Extension | Own copy of preact and kit | Shared (import map) | Saved |
|---|---:|---:|---:|
| explore | 29,749 | 9,580 | 20,169 |
| dashboards | 61,298 | 25,083 | 36,215 |
| search | 31,463 | 6,949 | 24,514 |
| explorer | 59,201 | 31,630 | 27,571 |
| metrics | 59,596 | 26,086 | 33,510 |
| trace | 55,873 | 29,087 | 26,786 |
| center | 43,337 | 18,634 | 24,703 |
| access | 56,576 | 31,713 | 24,863 |
| alerting | 44,720 | 19,229 | 25,491 |

`tests/ext/sharedkit.test.mjs` now builds every first party extension and fails if a bundle imports anything but `@nebula/sdk` and the kit specifiers, or contains Preact core or kit markers.

An extension that must not depend on the shared kit builds with `node scripts/build.mjs ext <dir> --bundle-kit`; it then carries its own Preact instance and kit again (about +25 KB gzip).

## Asset delivery (compression and caching)
The server (`core/server/httpapi/assets.go`) serves `/_shell/*`, the page itself and extension `web/` files with content negotiation: `Accept-Encoding` (q values honoured) picks brotli and gzip (embedded shell: quality 11 / level 9, a one time cost per release; extension assets: brotli 5 / gzip 6 so a first request is fast) or identity; `Vary: Accept-Encoding` is on every compressible response, also the identity one. Compression runs on the first request of a content and runs outside any lock, once per distinct content (concurrent requests share it, other assets are never blocked), and is cached in memory keyed by the content hash (32 MiB cap, dropped when full), so the embedded binary only grows by the encoder, not by precompressed copies. Strong ETags are per representation (`"<hash>-br"`), `304` works through `http.ServeContent`, which also sets `Content-Length`; `Range` requests get the identity bytes. Untouched: files under 1 KiB, images/fonts/other binary types, files over 4 MiB (streamed), and the shell served from `ShellDir` (`nebula dev`, no encoder cost per rebuild). `Cache-Control`: content-hashed chunks (`chunk-<hash>.js`) are `public, max-age=31536000, immutable`; everything else, including `index.html`, `boot.js` and extension files, is `no-cache` (revalidate with a cheap 304). The CSP and framing headers of the page are unchanged. Tests: `core/server/httpapi/assets_test.go`.

Effect (this machine, loopback, 29 requests, Chromium, 9 cold runs): homepage transfer until ready 237,697 B to 77,290 B (-67%); ready time 135 to 148 ms before, 133 to 172 ms after (no measurable change on loopback, the gain is on real links); stripped binary 21,774,599 B to 22,589,703 B (+0.8 MB, +3.7%, the pure Go brotli encoder).

Measured now (commit that added the tool, this machine):

| What | Raw | Gzip | Brotli |
|---|---:|---:|---:|
| Homepage critical path (12 files) | 94,571 | 31,023 | 27,160 |
| Homepage as loaded by the browser (27 files) | 218,847 | 71,271 | 62,659 |
| Sign-in path (11 files) | 141,190 | 40,673 | 35,581 |
| Whole shell (33 files) | 250,524 | 83,096 | 72,966 |
| Extension `explore` / `dashboards` / `search` / `hello-ext` | 86,540 / 97,203 / 69,604 / 740 | 26,015 / 29,275 / 20,245 / 448 | 22,970 / 25,897 / 17,631 / 368 |
| `@nebula/ui` (JS + CSS) | 111,336 | 27,485 | 24,213 |
| Go binary, stripped | 21,663,904 | 8,864,059 | |

Browser, headless Chromium, cold cache, loopback, median of 5: ready 131 ms, first contentful paint 32 ms, 28 requests and
225,967 bytes on the wire until ready (all of it until idle, the agent panel loads before ready), 0 long tasks.
**Finding:** the server sends the shell assets uncompressed (no `Content-Encoding`), so the wire size is the raw size
(about 226 KB, not 71 KB gzip or 62 KB brotli). Serving the pre-compressed assets (or gzip middleware for `/_shell/`) would cut the
first load by about 70%; this is not done here.

## Journey telemetry (X33.2)

Off is free: the shell carries only the hooks (route step, command and dialog hooks, error hook, traceparent parent, indicator badge), which do nothing while `boot.ui.journey.mode` is `off`, and the recorder (`packages/sdk/src/journey.ts` with `shell/journey/`) is a lazy chunk fetched only for `local` and `server`. Measured gzip: app (initial) 30494 -> 31343 B, sign-in 38086 -> 38174 B (a shared chunk), lazy screens 80569 -> 84493 B, whole shell 161145 -> 165905 B. The budgets in `tests/views/size.test.mjs` were raised to 31, 37.4, 84 and 163 KB with a comment; the homepage critical path stays inside its 10% gate (51500 -> 54205 B). Runtime budgets of the recorder: at most 20 steps queued before a flush, a batch of at most 50 steps (server caps: 64 KB, 200 steps, 60 batches a minute per person), 20 journeys and 2000 steps in the local list, and no work at all in `off`. The first-party wrappers add one mode check per wrapped call in `off`.
