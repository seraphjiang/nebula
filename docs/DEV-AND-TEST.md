# Testing, dev server and telemetry

Principle: **if it ships, it is tested the way it ships.** Dev and distribution builds use the same build functions, the same artifact layout and the same instrumentation. They differ only in watch mode and sourcemaps.

## 1. Test layers
| Layer | Tooling | Runs | Status |
|---|---|---|---|
| Contract: manifest schema, OpenAPI, SDK types, example manifests | Node script (`tests/contract`) | On every change, < 5s | **Running now** (`npm test`) |
| Go unit and integration | `go test`, ephemeral SQLite and Postgres (containers) | Local and CI | M1 |
| Frontend unit | Vitest + Testing Library | Local and CI | M2 |
| API conformance | The same fixtures run against REST and MCP | CI | M1 |
| Extension runtime: load, isolate, unload | Real browser, reference extensions built against older SDKs | CI | M2 |
| UI end to end | Playwright | Local, CI, remote | M2 |
| Agent flows | Scripted fake model provider (deterministic) | CI | M2b |
| Agent quality evals | Real models, scored | Scheduled, never blocks merges | M2b+ |
| Tenant isolation | Cross-tenant negative tests in pooled and silo mode | CI, required | M3 |
| Sandbox security | CSS leak, DOM escape, permission denial, WASM limits | CI, required | M2 and M5 |
| Performance budgets | Build time, bundle size, boot time, activation time | CI | M2 |
| Parity | The same e2e suite against `nebula dev` and the dist binary | CI | M2 |

## 2. UI tests: headless, local or remote, with authentication
- **One suite, any target.** `BASE_URL` selects the target. Default: start a local server. Set it to run the same tests against a remote or staging environment.
- **Headless by default** (Chromium, with Firefox and WebKit in CI). `--headed`, Playwright UI mode and trace viewer for debugging. Remote browsers via a Playwright server or a browser grid (e.g. on AWS).
- **Authentication without clicking through login every time.**
  - A setup project logs in once per role (`admin`, `user`, `viewer`) and per tenant, then saves `storageState` for the tests to reuse.
  - Local and CI: the server runs with `NEBULA_TEST_MODE=1`, which enables `POST /_test/login` (a session for a role and tenant). The route does not exist otherwise, and the server refuses to start in test mode (or with `--dev`) on a non-loopback listen address, and on any start without `NEBULA_DEV_LOCAL_ONLY=1` (or `--dev-local-only`), which states the server is reachable from this machine only (a local reverse proxy, even at the root, makes remote clients look like loopback; using it logs a SECURITY alarm). `nebula dev` and the test harness set it. Dev tokens and the test login also refuse requests carrying Forwarded, X-Forwarded-*, X-Real-Ip or Via, or from a non-loopback peer, or with a Host other than localhost, 127.0.0.1, [::1] or the bound address (DNS rebinding). The `nebula dev` front door applies the same check and answers 403 instead of stripping the headers. Implemented in `core/server/testmode`; see `docs/TESTING.md`.
  - Remote: a service account with a scoped token, or a login against a real test tenant.
  - The real login flow (local password and OIDC) is tested separately against a bundled mock identity provider, so the happy path and failure paths are covered once, not in every test.
- **Stable selectors.** Tests use roles, accessible names and `data-nebula-*` attributes, which are the same hooks external browser agents use.
- **Built-in checks.** Accessibility (axe) and visual snapshots on key screens. Console errors fail a test unless allowlisted.
- **Failure artifacts.** Trace, video, screenshot and the matching OpenTelemetry trace ID.

## 3. Dev server (`nebula dev`)
One command runs everything. A supervisor watches all sources and a **build graph** decides what to rebuild.

### Build graph
Every target declares its inputs and outputs, and the supervisor hashes inputs. A change selects only the affected targets and everything downstream, and skips anything whose input hash did not change. The result is assembled into the same layout the distribution uses.

| Changed | Rebuild | What happens in the running app |
|---|---|---|
| `core/server/**/*.go` | Go server (incremental) | Server restarts. DB, sessions and installed extensions are kept. The browser reconnects. |
| `api/openapi.yaml` | Regenerate Go stubs, TS client, MCP tool definitions, docs, then the targets that depend on them | Server restarts, shell reloads |
| `schema/**` | Regenerate types, revalidate every manifest | Errors show in the dev overlay |
| `packages/sdk/**`, `packages/ui/**` | Rebuild package and the shell (which builds the shared `kit-*.js` files), type-check all extensions | The kit file names (content hashes) change with the kit, `boot.js` carries the new names, the page reloads. Extensions do not need a rebuild unless types fail (X23), and a hot swapped extension keeps importing the one shared kit through the import map. |
| `core/web/shell/**` | Shell bundle | Hot update, or page reload |
| `extensions/<x>/web/**` | Only extension x | Extension x is deactivated and activated again in place. No page reload and no other extension is touched. |
| `extensions/<x>/server/**` | Only the WASM module of x | The module is swapped in the runtime. No server restart. |
| `extensions/<x>/nebula.json` | Validate and refresh the boot payload | Nav and permissions update live |
| Tests, docs | Nothing | |
| Unknown path | Conservative full check, and a log line saying which rule was missing | |

Build errors are shown in a browser overlay and in the terminal, and the last good build stays running.

### Dev and distribution parity
- Same bundler and the same configuration for dev and dist. Extensions are always bundled, never served as raw unbundled modules, so what runs in dev is what ships.
- Same artifact layout, same import map mechanism, same manifest loading, same sandbox.
- Differences are limited to: watch and live-reload, unminified output with inline sourcemaps, and dev-only extensions (devtools).
- CI runs the e2e suite against both modes. A failure in only one of them is a parity bug.

## 4. Telemetry mode (also works on a real running deployment)
Turned on with `nebula dev --telemetry`, or in any environment with `NEBULA_TELEMETRY=debug` or config. The code is in the distribution too, but it is off by default and costs nothing when off.

- **OpenTelemetry traces end to end.** Browser (document load, fetch, user interaction, route changes) to server to datasource calls to WASM extension calls. W3C `traceparent` is propagated across all of it. Spans carry `nebula.tenant`, `nebula.extension.id` and `nebula.user` (configurable and PII-scrubbed). Exported over OTLP to any collector, with sampling controls.
- **Local trace viewer.** `nebula dev` can start an embedded viewer, or send to Jaeger or Tempo.
- **Profiling.** Go `pprof` and runtime metrics (admin-only), optional continuous profiling. In the browser: User Timing marks for extension activate, route mount and query, Long Tasks and Web Vitals, plus a per-extension cost report (bundle size, activation time, memory). `nebula dev profile` captures a CPU profile.
- **Devtools extension (`nebula.devtools`).** An ordinary extension, enabled only in dev or telemetry mode. It shows loaded extensions and versions, build status, the context snapshot the agent receives, agent tool calls, the event bus, slow renders, and links from each request to its trace.
- **Sourcemaps.** Shipped with the distribution but served only to authorized admins or developers.
- **Tests and traces meet.** E2E runs tag requests with a test-run ID, so a failed test links to its trace.
- **Agents debug too.** Traces and profiles are available through MCP in telemetry mode, so an agent can answer "why is this page slow?".

## 5. Rules
- A feature is not done until its contract, tests and docs are in the same commit.
- `npm test` is the one command that runs everything available locally, and it must stay fast.
- Flaky tests are quarantined within a day and fixed or deleted within a week.

## Dev server: browser overlay, hot swap, and parity with the release build

- When the page is served by `nebula dev` (the proxy sets a `nebula-dev` cookie, the shell then probes `/__dev/status`), the shell loads `/__dev/client.js` from the dev proxy. That client opens `/__dev/events` and: shows an in-page overlay with the build error of any failing target (text only, never HTML; replayed to pages that load late; cleared by the next successful build, also when the edit is simply undone), re-activates a rebuilt extension in place without reloading the page (`hot-swap`; a failed swap falls back to a reload), and reloads the page for `reload-shell` and `refresh-boot`. A reload that arrives while a build is broken waits until it is fixed. A production server never serves or loads the client; the shell contains only the cookie check, the probe and two small hooks.
- `nebula dev` serves the shell from `dist/shell` on disk (`--shell-dir`), so a shell change needs no server rebuild.
- Parity: `core/dev/parity_test.go` builds a release layout (`scripts/build.mjs` plus `go build`) and a dev layout (the supervisor's executor) in two scratch copies and requires identical `dist/shell`, embedded shell, extension bundles and manifests, and identical bytes served by the release binary, the dev binary and the dev server with `--shell-dir`. The only allowed differences, each listed with its reason in the test: `dist/sdk` and `dist/ui` (package builds used for type checking), `.nebula/dev/bin/server-N` (unstripped dev binary instead of `bin/nebula`), `.nebula/dev/dev.db` (dev state).
- Browser tests: `tests/e2e/dev.test.mjs` (real `nebula dev` on a scratch copy, real Chromium), `core/dev/test/client.test.mjs` (client logic).

## UX metrics and evidence (X25)
- `node scripts/ux-metrics.mjs` boots the real binary with the fake data sources and measures, per screen and viewport, the share of the viewport that is content, chrome and empty, visible characters, controls above the fold, smallest font and row height, and, per task from Home, the steps (click, typed field, key, required decision) and the time to the expected result. Output: `docs/ux/review3/metrics.json` and `metrics.md`. Use `--only=density` or `--only=tasks` (the other half of the file is kept), `--widths=1440,390`, `--reps=3`, `--shots=<dir>`.
- `--budget=ratchet` exits 1 when a step count or the smallest font is worse than `docs/ux/review3/budget-ratchet.json`; `--budget=target` checks the proposed bar (`budget-target.json`) and fails until the fix lanes land. Time is reported but never budgeted (machine noise). The browser run is not part of `npm test`; the pure functions (`scripts/lib/ux-metrics-lib.mjs`) and the committed numbers against the ratchet are checked by `tests/unit/ux-metrics.test.mjs` in a few milliseconds. After a UX fix lane, re-run the script, commit the new `metrics.json`, and lower the ratchet.
- `node scripts/ux-capture.mjs shot|video` records the evidence for a finding: a screenshot per UI defect (`docs/ux/review3/shots/`), a short video per flow problem (`docs/ux/review3/video/`, Playwright recordVideo trimmed to the flow and re-encoded with ffmpeg, a few hundred KB). Add a new defect to `scripts/lib/ux-findings.mjs` and a new flow to `scripts/lib/ux-flows.mjs` (the same flows are what `ux-metrics.mjs` counts).
- Compare with Grafana: start it as in `scripts/ux-compare-grafana.mjs`, then `node scripts/ux-metrics.mjs --only=grafana --grafana=<port>`.
