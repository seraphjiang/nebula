# Testing guide

How the suites are laid out, how to run subsets, and how the browser UI harness works. The design background is in `docs/DEV-AND-TEST.md`; CI is in `docs/CI.md`.

## Suites and how to run subsets

`npm test` runs everything in order: contract, typecheck, unit, UI component tests, builds, Go, the older shell e2e, and the UI harness. Run one part while you work:

| What | Command | Time |
|---|---|---|
| Contract (OpenAPI, manifest, SDK types) | `npm run test:contract` | seconds |
| Unit (SDK host, perf, CI scripts) | `npm run test:unit` | seconds |
| Go, one package | `go test ./core/server/testmode` | seconds |
| Go, everything with race detector | `npm run test:go` | about a minute |
| Original shell e2e (node:test) | `npm run test:e2e` | about 15 s |
| **UI harness (Playwright)** | `npm run test:ui:e2e` | about 10 s warm |
| One UI file or test | `npm run test:ui:e2e -- tests/ui/auth.spec.mjs` or `-g "viewer"` | seconds |
| Only tests that can run on a remote target | `npm run test:ui:e2e -- --grep @remote` | seconds |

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
- Headed / debugging: `NEBULA_UI_HEADED=1`, `npx playwright test -c tests/harness/playwright.config.mjs --ui`, `npx playwright show-trace <trace.zip>`. Other knobs: `NEBULA_UI_WORKERS`, `NEBULA_UI_RETRIES` (default 0 locally, 2 when `CI` is set), `NEBULA_CHROMIUM` (path of a Chromium binary; by default the newest one in the Playwright browser cache), `NEBULA_UI_REPORT_DIR` (default `reports/`).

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
