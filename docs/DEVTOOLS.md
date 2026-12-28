# Developer tools (nebula.devtools)

`extensions/devtools` is a normal extension (id `nebula.devtools`, closed shadow root, no permissions) that shows how Nebula itself behaves, for developers, testers and AI agents. It is administrator only and off unless config `ui.devtools.enabled` is on (on by default with `server.dev` or test mode, like `ui.automation.enabled`; a tenant can only switch it off for itself; env `NEBULA_UI_DEVTOOLS`). It also needs `ui.automation.enabled`, because it reads the command registry and the page context.

Install it like any extension (`nebula.devtools` from the store or `--extensions`), approve it with no permissions. When the switches are on and the user is an administrator, a "Developer tools" entry appears (route `/devtools`, deep link `?panel=<name>`). For anyone else there is no nav entry, no `ext.nebula.devtools.*` command and no recorded data; the route says why.

## What it uses

Only public surfaces: `ctx.api.fetch` (`/v1/extensions`, `/v1/config`, `/v1/flags`, `/v1/flags/evaluate`; all admin scoped on the server, so a non-admin gets 403 whatever the UI does), `window.nebula` (commands, page context, theme) and the standard browser performance APIs. No server endpoint was added: there is no metrics endpoint, so the only server counter is `/healthz`.

One small additive browser API was needed because a browser cannot show extensions what the shell fetched: `window.nebula.diagnostics` (shell/diagnostics.ts), a read-only, frozen object that exists for administrators when `ui.devtools.enabled` is on (`/v1/boot` reports `ui.devtools.enabled`; every method throws `forbidden` otherwise):

| Member | What |
|---|---|
| `enabled` | on for this user |
| `requests()` | last 200 API calls made through the shell's wrapped fetch (shell screens, extension `ctx.api`, `ctx.data`, `ctx.storage`): method, path with query values removed, status, ms, `X-Request-Id`, trace id, source (`shell`, an extension id, or `automation`) |
| `extensions()` | per extension import and activate time, and the error that stopped it |
| `clear()` | empty the request log |

Never recorded: headers, bodies, query values, tokens. Same origin only: calls to other origins are neither recorded nor changed. A recorder problem never breaks a request. The shell sends a W3C `traceparent` on recorded calls; a server run with `--telemetry` continues that trace, so the trace id shown is the OpenTelemetry trace id.

## Panels

| Panel | Shows |
|---|---|
| Extensions | installed extensions: state, policy, granted and pending permissions, commands, tools, renderers, datasource types and routes they contribute, import and activate time, load errors. A Hot reload button appears only against `nebula dev` and reloads the shell (the dev server hot-swaps rebuilt extensions by itself). |
| Commands | the live registry (`commands.listAll()`), filter, a run form generated from the command's input schema, result or error, and the history of runs with source. Runs started from the form count as `automation` (the public API has one scripted entry point); clicks elsewhere show as `click`. Destructive commands still ask a person. |
| Page context | `page.describe()` as JSON, whether the DOM script block is present, and which controls were redacted (their values are never in the context). |
| Requests | the recorded calls, newest first, filter by text, errors only (4xx, 5xx, failed), slow calls marked, request id, trace id with a link when you set a viewer template (for example `http://localhost:16686/trace/{traceId}`; http(s) only, saved in this browser), and Copy as curl. The curl has `$NEBULA_TOKEN`, `VALUE` placeholders for query values, `@body.json` and a fresh Idempotency-Key: no secret. |
| Performance | navigation timing, first contentful paint, bundle sizes loaded (resource timing, by kind), long tasks, JS heap estimate (Chromium), extension activation, a `/healthz` check. |
| Config | `GET /v1/config`: every key with value and layer (default, file, env, flag, tenant), tenant-overridable and hot flags, filter by text and layer; `GET /v1/flags` with the evaluation for you. Secrets show `[redacted]` (flagged by the server, and keys that look like credentials are masked here as well). Note that dev and test mode switch `ui.automation.enabled` and `ui.devtools.enabled` on without changing the stored value shown. |
| Theme | themes and color mode (through `theme.set`, `theme.mode`), design tokens with their computed values. |

## Commands and page context

Read-only commands for scripts and the agent (all `ext.nebula.devtools.*`): `open-panel {panel}`, `extensions`, `commands {source?}`, `run-history`, `page-context`, `requests {errorsOnly?, limit?}`, `performance`, `config {prefix?, source?}`, `theme`. The page publishes agent context `devtools` (current panel) and every control has `data-testid` and an accessible name, so `window.nebula.page.describe()` lists the tables (`ext-table`, `cmd-table`, `history-table`, `req-table`, `bundle-table`, `cfg-table`, `flag-table`, `token-table`).

## Tests and budget

- `tests/views/diagnostics.spec.ts`: recorder (no values/headers/bodies, malformed percent-encoding, cross-origin untouched, failures never break a call, ring of 200).
- `tests/ext/devtools.test.mjs`: curl without secrets, trace links, schema form, redaction, bundle classification, config masking.
- `tests/ui/devtools.spec.mjs` (Playwright, real binary): every panel, a scripted model that sees only `describe()` and uses only commands, axe in light and dark for every panel, keyboard tabs, viewer sees nothing and gets 403 from the server, switched off by config, secret config value never in the page.
- `cmd/nebula/wire_ui_test.go`: `ui.devtools.enabled` table (platform, dev, test mode, tenant).
- Size: `tests/ext/size.test.mjs` budget 26.5 KB JS / 2.5 KB CSS gzip (measured 25.4 / 2.0); the shell's recorder added about 0.7 KB to the initial app chunk (budget in `tests/views/size.test.mjs`).

## Journeys (X33.2)

With `telemetry.journey.mode` `local` (the default in `--dev` and test mode) the shell keeps the last 20 journeys of this tab in memory (never sent, never stored) and `window.nebula.diagnostics.journeys()` returns them, for administrators with devtools enabled, like `requests()`. Each journey carries `trust: "client-claimed"` (nothing in it is verified, R48-01) and has a header and steps with route template, action, expected and observed result and outcome (convention in docs/REPLAY.md, worked example in docs/TRACE.md). In `server` mode the same API is empty: the data lives on the server (`GET /v1/journeys`). A "Journeys" panel in the developer tools extension is a follow-up. In `server` mode the shell's `traceparent` for API calls uses the journey's trace id and the open step's span id, so server request spans hang off the step; in `local` and `off` mode it stays random (nothing correlates).
