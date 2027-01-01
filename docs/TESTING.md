# Testing guide

How the suites are laid out, how many tests there are, how to run each layer (including vanilla Nebula and extensions), and how the browser UI harness works. The design background is in `docs/DEV-AND-TEST.md`; CI is in `docs/CI.md`.

## What we have (run `npm run test:inventory` for the live numbers)

Counts at the time of writing (X20.3). Go and node counts are declared tests (a test that loops over cases counts once); Playwright counts come from its own listing.

| Layer | Tests | Run it | Needs |
|---|---|---|---|
| Go tests (41 packages; race detector in CI) | 551 (6 of them need the dev stack) | `npm run test:go`, one package `go test ./core/server/vault` | nothing |
| Go benchmarks | 13 | `npm run bench` | nothing |
| Contract: OpenAPI, manifests, SDK types | 38 checks | `npm run test:contract` | nothing |
| Node unit: SDK host, perf and CI tooling, extension logic, agent, theme, doc guards | 103 | `npm run test:unit` | nothing |
| UI kit (`@nebula/ui`) | 52 | `npm run test:ui` | nothing |
| Shell views (happy-dom) and shell size budget | 81 | `npm run test:views` | nothing |
| Node e2e: real binary and Chromium, plus the extension test kit and conformance of three extensions | 40 | `npm run test:e2e` | Go, Chromium |
| Playwright UI harness (roles, OIDC mock, a11y, visual, extensions, automation) | 101 run by default, 3 gated by `NEBULA_DEVDATA=1`, 52 skipped unless asked (`NEBULA_SHOTS`) | `npm run test:ui:e2e` | Go, Chromium |
| **Vanilla suite**: the platform with no extensions | 25 browser/API + 3 guard | `npm run test:vanilla` | Go, Chromium |

Total: about 1050 tests. Only the dev stack ones need containers: the 6 Go and 3 Playwright tests gated by `NEBULA_DEVDATA=1` (`npm run devdata:up`, then `npm run test:devdata` for Go and `NEBULA_DEVDATA=1 npm run test:ui:e2e` for the browser ones; CI runs the Go ones in the `datastack` job). Everything else uses fakes on `127.0.0.1`.

`npm test` runs everything except the dev stack ones as parallel groups (`tests/groups.json`, `docs/TEST-RUNNER.md`: DAG scheduler, load aware, logs under `reports/test-runner/`, one summary table, JUnit and JSON). `npm run test:serial` is the old one-after-the-other chain (contract, typecheck, unit, UI kit, builds, views, Go, node e2e, UI harness, vanilla) and the reference: `npm run test:parity` proves both run the same tests. `npm run test:group -- <ids>` and `npm run test:changed` run subsets.

**Fail fast order (X31).** Cheap deterministic checks run first, the slow browser stage last: contract, typecheck, unit, UI kit, shell build, views and the size and budget tests (`tests/views/size.test.mjs`, `shell-gzip-ratchet.test.mjs`), extension builds, security scan, ux ratchet, then Go, then node e2e, then `test:ui:e2e` (about 3 to 5 minutes) and the vanilla Playwright run. `test:serial` is in that order and stops at the first red step. The parallel runner starts the cheap groups (tier 0) before Go (tier 1) and the browser groups (tier 2), and when a cheap group is red it does not start the browser tier: those groups are listed `not-run` and the run is red (`--keep-going` runs them anyway). `NEBULA_TEST_SERIAL=1 npm test` runs the serial chain.

**`npm run test:quick`** runs only the cheap groups (the ones marked `quick` in `tests/groups.json`, also `node scripts/test.mjs --quick`; serial twin `test:quick:serial`) for use while editing; it is not a replacement for `npm test` before a commit. Timing is in `docs/CI.md`.

## Suites and how to run subsets

| What | Command | Time |
|---|---|---|
| Contract (OpenAPI, manifest, SDK types) | `npm run test:contract` | seconds |
| Unit (SDK host, perf, CI scripts, inventory) | `npm run test:unit` | seconds |
| Go, one package | `go test ./core/server/testmode` | seconds |
| Go, everything with race detector | `npm run test:go` | about a minute |
| Node e2e (real binary, extension kit tests) | `npm run test:e2e` | about 1 minute |
| **UI harness (Playwright)** | `npm run test:ui:e2e` | about 10 s warm |
| One UI file or test | `npm run test:ui:e2e -- tests/ui/auth.spec.mjs` or `-g "viewer"` | seconds |
| Only tests that can run on a remote target | `npm run test:ui:e2e -- --grep @remote` | seconds |
| **Vanilla Nebula (no extensions)** | `npm run test:vanilla` | about 30 s |
| **One extension: conformance** | `npm run ext:test -- extensions/hello-ext` or `nebula ext test <dir>` | about 5 s |
| Test inventory (counts per layer) | `npm run test:inventory` (`-- --json`) | 4 s |

## Integration tests against OpenSearch, Prometheus and ClickHouse (M8.12)

Some tests need real stores: the connector tests (`core/server/connector/devdata`), the sample data path (`core/server/sampledata` `TestLiveDevStack`: install into each store through the real service, check the data, remove it), the query languages (`core/server/datasource` `TestDevData*`) and the migration translators (`core/migrate/...` `TestLive*`). They are **opt in**: they skip with a hint unless `NEBULA_DEVDATA=1`, so `go test ./...` on a laptop needs no containers. Locally run `npm run devdata:up` and set `NEBULA_DEVDATA=1` (the stack's own env file supplies the ClickHouse password; see docs/DEVDATA.md).

CI runs them in the `datastack` job of `.github/workflows/ci.yml`:
- OpenSearch 2.17.1 and ClickHouse 24.8 are service containers and Prometheus v2.55.1 a `docker run` (it needs a command line flag), all on loopback ports, all pinned to a version. The ClickHouse password is made in the job from the run id; no secret is read and the box's `devdata.env` is never used (`NEBULA_DEVDATA_ENV=/nonexistent`).
- The demo data is seeded, then the tests above run. A failing test fails the job. So does a **skipped or missing** one: `scripts/ci/require-ran.mjs` lists the tests that must pass, so a stack that was not reached cannot read as green.
- The artifact `devdata-reports` (kept 30 days, uploaded even on failure) holds the `go test -json` output, the JUnit file and the logs of every container.
- `tests/unit/ci-datastack.test.mjs` fails when the job drops a container, uses an unpinned tag or a literal secret, reaches for the devdata env file, loses the exit code or the artifact, or names a test that does not exist.

An OpenSearch Serverless (`aoss`) case is deliberately **not** run: no emulator of the collection API exists and nothing here talks to a real cloud account. The write path for a collection is covered by `core/sampledata/sigv4_test.go` and `core/server/sampledata/sigv4_service_test.go` against a fake store that verifies the SigV4 signature and the collection's limits (X50.1); a real collection needs a person with an AWS account.

## Vanilla Nebula (`tests/vanilla/`)

The vanilla suite proves the platform stands alone: the server starts with an empty extension directory and nothing installed. It uses the same harness as `tests/ui` (fixtures, roles, error gate, axe) with its own config (`tests/vanilla/playwright.config.mjs`) and global setup. When the extension bootstrap list exists (X17.2) the setup must leave it empty. With nothing installed, the Data sources entry is gone and `/admin/datasources` shows "Install the Datasources extension" (tests/vanilla/boot.spec.mjs); the full page is tested in `tests/ui/datasources.spec.mjs`.

The `tests/ui` harness (`tests/harness/server.mjs`) is the opposite: `startServer` always puts the required core extensions (manifest `coreExtension: true`) into the registry and `installCoreExtensions(url, adminToken)` installs them default-on for a tenant, as `nebula provision` does on a deployment; the global setup does it for every test tenant, specs that start their own server call it themselves.

| File | What it proves |
|---|---|
| `boot.spec.mjs` | health and boot payload (no extensions, empty import map); Home says "No extension pages yet" and the nav holds only core entries; a viewer sees no admin entries; My extensions explains itself; the extension manager (installed, store, revocations, audit, settings) opens for an admin; a clear not-found; the first paint requests no extension code and stays within a wire-size budget; axe on core screens in light and dark; no console errors (the error gate is on) |
| `signin.spec.mjs` | real local sign-in with no test mode: one-time setup token (works once), wrong password refused, right password lands in an empty shell |
| `lifecycle.spec.mjs` | first extension: install from the Store tab, approve (default on), it appears in the nav and renders, uninstall, the nav and boot payload are empty again; the same through the API |
| `openapi.spec.mjs` | OpenAPI conformance against the live server: every read operation without path parameters answers a documented status with a body that matches its schema; no credential is a documented 401, a viewer gets a documented 403 on admin operations; unknown extension is a documented 404; a bad body is a documented 422 |
| `guard.test.mjs` | no code under `core`, `cmd`, `shell`, `packages/sdk/src` or `packages/ui/src` names an extension id in a string literal (ids from `extensions/*/nebula.json` plus the planned ones). The guard has its own negative test; add an exception only in the file's `ALLOW` table with a reason |

CI runs it as the `vanilla` job (the `build` and `docker` jobs wait for it). Findings it already produced: `GET /v1/flags` answered `{"items":null}` when no flag existed (now `[]`), and the Home screen gave no hint that no extension pages exist.

## Extension test kit (`packages/testkit`, `@nebula/testkit`)

Plain ESM with types (`src/index.d.ts`), used by the in-repo extensions and meant for third parties (`npm i -D @nebula/testkit playwright-core`; needs a `nebula` binary: `NEBULA_BIN`, `nebula` on PATH, or the repository).

```js
import { startServer, launchBrowser, openExtension, runAgent, script, runConformance } from "@nebula/testkit";
const server = await startServer({ extensionDir: "./dist-ext" });   // or { extensions: ["hello-ext"] } in this repo, or { package: "x.nebulaext" }; none = vanilla
await server.installAndApprove("acme.thing", { policy: "default-on", grant: "requested" }); // or grant: [] / ["kv"]
const admin = await server.loginAs("admin", "acme");                // { token, call(method, path, body) }
const browser = await launchBrowser();
const ext = await openExtension(browser, server, "acme.thing");    // pierces closed roots ONLY when the server is in test mode
await ext.locator("h1").textContent();
await runAgent(ext.page, script([{ command: "ext.acme.thing.refresh" }])); // a scripted model: sees window.nebula.page.describe() and commands only
```

`runConformance({ dir })` starts a server with the extension, installs and approves it, opens it and runs: `manifest` (schema valid, web files exist), `permissions` (warnings: wildcards, unused grants), `bundle-size` (gzip budget, defaults 60 KB JS and 8 KB CSS), `isolation` (shadow root, no light DOM, no stylesheet in the document, shell styles unchanged, hostile CSS inside the root does not restyle the shell), `a11y` (axe, serious and critical fail), `commands` (ids `ext.<id>.<name>` lowercase, descriptions, input schemas compile, no credential-looking fields), `no-secrets-in-commands` (a password field is refused and never echoed into history or page context), `no-console-errors`, and `uninstall-cleanup` (no stored documents, nav entry, commands or session keys left). Each check is also exported for use inside your own tests (`checkIsolation`, `checkA11y`, ...), and `assertConformance(results)` throws on any failure. Warnings never fail.

From the command line: `nebula ext test <dir> [--skip a11y,isolation] [--js-budget N] [--route /path]` (finds `@nebula/testkit` in `node_modules`, or `packages/testkit` in a checkout, or `NEBULA_TESTKIT_CLI`; needs Node 22 on PATH; tests the binary you ran) or `npx nebula-ext-test <dir>`. Extensions that register their route at runtime (not in the manifest nav) need `--route`. Proven by `tests/ext/conformance.test.mjs` (hello-ext, explorer, devtools) and `tests/ext/testkit.test.mjs` (a deliberately bad extension fails the right checks); `tests/ui/devtools.spec.mjs` boots through the kit.

Today the registry is read when the server starts, so an extension has to be in the extension directory before `startServer` returns; installing from a source at runtime is X16.

## UX fixtures (`scripts/ux-fixtures.mjs`)

For the UX review (docs/UX-REVIEW-3.md): a real Nebula server from the current build (real sign-in, nothing forced open), a loopback SMTP relay and a loopback https extension center, so the two notice kinds that need an operator setup can be seen in a browser: `notify.channel_no_recipients` (an email channel whose last recipient was removed) and `store.version_blocked` (a newer version of an installed extension that a subscribed center blocked).

```
npm run build                      # or set NEBULA_BIN; without either the script builds a binary into a temp directory
node scripts/ux-fixtures.mjs       # prints the URL, the sign-in, the relay and center ports and the notices now raised; Ctrl-C stops everything
node scripts/ux-fixtures.mjs --json | --plain | --smtp-port=<port>
```

- Sign in at the printed URL as `root` with the printed password (made at start, throwaway). Open `/notices` (or the bell) for both notices and `/store` for `acme.reports` 1.1.0. `--plain` starts the same things and raises nothing (subscribe, install, empty a channel yourself).
- Both fixtures bind 127.0.0.1 on random ports (`tests/harness/uxfixtures`, a Go program). The center's certificate is generated at start (an ECDSA key that lives in that process), written to a temp directory and handed to the one server process through `SSL_CERT_FILE`; it is never committed and never put in a system or browser store. The center subscription is the server's own feature (https required, pinned index key, granted namespace `acme.`); the fixture only publishes a signed index where `acme.reports` 1.1.0 is revoked.
- Stopping: only the pids the script spawned (server, fixture program), by exact pid; the temp directory goes with them. Port 8210 is never touched.
- The relay accepts any login and keeps the messages (plain or STARTTLS); it never forwards mail. Limit: a Nebula server dials relays only on ports 465 and 587 and refuses local names and loopback-only hosts for a channel, so the seeded email channel names the reserved public name `example.com` (only looked up, never sent to) and cannot deliver to the relay. The relay is there for a client or an operator drill that can reach it; `--smtp-port=587` binds 587 when the box allows it. Creating the channel needs DNS for that name: with no DNS the script stops with the server's message.
- Test: `tests/e2e/ux-fixtures.test.mjs` (group `e2e-kit`: `npm run test:group -- e2e-kit`).

## UI harness (`tests/harness/`)

Playwright (`@playwright/test`, a devDependency) with Chromium, headless by default. Specs live in `tests/ui/*.spec.mjs` and import everything from one place:

```js
import { test, expect } from "../harness/fixtures.mjs";
test("viewer sees the nav @remote", async ({ asRole, a11y }) => {
  const page = await asRole("viewer", "acme"); // already logged in
  await page.goto("/");
  await expect(page.locator("nav")).toBeVisible();
  await a11y(page);
});
```

### Targets: local or remote
- Default: the global setup builds the shell and the real `nebula` binary (`go build`), starts it on an ephemeral `127.0.0.1` port with `NEBULA_TEST_MODE=1` and the sample extension installed for every test tenant, and stops it afterwards. `NEBULA_BIN=/path/to/nebula` skips the build.
- `BASE_URL=https://host/base npm run test:ui:e2e`: test that target; nothing is built or started. Tag specs that can run there with `@remote` in the title and select them with `--grep @remote`. Visual baselines are skipped on remote targets unless `NEBULA_UI_VISUAL=1`.
- Headed / debugging: `NEBULA_UI_HEADED=1`, `npx playwright test -c tests/harness/playwright.config.mjs --ui`, `npx playwright show-trace <trace.zip>`. Other knobs: `NEBULA_UI_WORKERS`, `NEBULA_UI_RETRIES` (default 0 locally, 2 when `CI` is set), `NEBULA_CHROMIUM` (path of a Chromium binary; by default the newest one in the Playwright browser cache), `NEBULA_UI_REPORT_DIR` (default `reports/`). `NEBULA_TEST_SLOW` (a factor, default 1 alone and 2 inside `npm test`) multiplies the test and expect timeouts; see docs/TEST-RUNNER.md.

### Authentication
`asRole(role, tenant)` gives a Page in its own browser context, logged in as `admin`, `editor` or `viewer` in a tenant (default `acme`; `NEBULA_UI_TENANTS` lists the tenants the setup seeds). `apiAs(role, tenant)` gives an authenticated API client. Logins are done over HTTP once per role and tenant and cached as Playwright `storageState` files (a private temp directory, never under `reports/`), so tests start logged in.

Credentials for a role, first match wins:
1. `NEBULA_UI_TOKEN_<ROLE>` or `NEBULA_UI_TOKEN`: a bearer token (service account for a remote target).
2. `NEBULA_UI_USER_<ROLE>` + `NEBULA_UI_PASSWORD_<ROLE>`, or `NEBULA_UI_USER` + `NEBULA_UI_PASSWORD`: real login at `/auth/login`.
3. The test login: automatic for a server the harness started; for a remote target in test mode set `NEBULA_UI_TEST_LOGIN=1`.
Without a credential the run fails with a message naming the role. Secrets come from the environment only. Traces and videos can contain request headers: set `NEBULA_UI_ARTIFACTS=off` for runs that use real credentials.

Roles map to scopes: admin = `admin`; editor = `read write query agent`; viewer = `read`.

### The test login endpoint (server side)
`POST /_test/login {"role":"admin|editor|viewer","tenant":"acme"}` returns a token and sets an HttpOnly, SameSite=Strict cookie; `POST /_test/logout` revokes it. Code: `core/server/testmode`, wired in `cmd/nebula/wire_testmode.go`. It cannot be enabled by accident:
- Inert unless `NEBULA_TEST_MODE=1` (config key `testmode.enabled`; environment only, rejected in a config file, no flag). Off means the route does not exist.
- The server refuses to start in test mode unless `server.addr` is a literal loopback IP (`localhost`, `0.0.0.0`, `:port` and any other address are refused).
- Every request must come from a loopback peer and carry no `Forwarded` / `X-Forwarded-*` / `X-Real-Ip` header, so a proxy in front of the loopback listener cannot expose it. Tokens are in memory only.
Tests: `core/server/testmode/testmode_test.go` and `cmd/nebula/wire_testmode_test.go`.

### Mock OIDC provider
`tests/harness/oidcmock` wraps `core/server/auth/oidctest` as a process; `startOidcMock()` in `server.mjs` starts it and returns `setUser(claims)` (who the next login signs in as) and `behave({Expired:true})` (misbehaviour switches). `tests/ui/oidc.spec.mjs` starts a server with `--auth --oidc-*` flags against it and runs the real browser login, including a refused expired token. No real identity provider is involved.

### Design screenshots and the design suite
`tests/ui/screens.spec.mjs` captures the documentation screenshots (only with `NEBULA_SHOTS=<dir>`), `tests/ui/design.spec.mjs` runs axe on every screen in light and dark and tests the theme toggle, the narrow-screen drawer and token inheritance. See `docs/DESIGN.md`.

### Gates and checks
- **Error gate (automatic, on by default).** Any `console.error`, uncaught page error, failed request or HTTP status 400 or above seen by any page of the test fails it. Allow expected noise per test or file with `test.use({ allowedErrors: [/401/] })`. `tests/ui/error-gate.spec.mjs` proves the gate fires.
- **Accessibility.** `await a11y(page, { include?, disable?, failOn? })` injects `axe-core` from `node_modules` (no CDN) and fails on `serious` and `critical` violations (`NEBULA_UI_A11Y_FAIL_ON` changes the levels). All violations are attached to the report as `axe-violations.json`. Disable a rule only with a comment saying why.
- **Visual snapshots.** `await expect(locator).toHaveScreenshot("name.png")`. Baselines are in `tests/ui/__snapshots__/<spec>/<name>-chromium.png`, one set for all platforms, compared with tolerance (`maxDiffPixelRatio 0.03`, `threshold 0.25`, animations off) so anti-aliasing noise passes and layout changes fail. **Update flow:** change the UI on purpose, run `npm run test:ui:e2e:update`, review the PNG diff in the pull request, commit it. A failing run writes `*-actual.png` and `*-diff.png` next to the trace in `reports/ui-artifacts/`.

Cases marked `test.fail()` (the self tests of the gates) print with a cross in the list reporter and count as passed: they are green only when the check really fired.

### Reports
JUnit goes to `reports/ui-e2e.xml` (read by `scripts/ci/summarize.mjs`), an HTML report to `reports/ui-html/`, and traces, videos and screenshots of failures to `reports/ui-artifacts/`. Retries are on in CI only; a test that passes on retry is reported as flaky.

### Remote-mode self test
`tests/ui/remote-mode.spec.mjs` starts separate servers and runs the `@remote` specs against them as a child `playwright test` with `BASE_URL` set, once per credential kind (test login, bearer token, user and password, none).
