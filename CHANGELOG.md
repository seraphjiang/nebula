# Changelog

Versions are x.y.z (semantic): major breaks a public interface, minor adds, patch fixes. Source: the VERSION file; `node scripts/version.mjs bump patch|minor|major|x.y.z [--tag]`.

## 0.1.0 (2026-12-27)

- First tracked release: extension-first core, data experience (Explorer, Metrics, Traces), migration, feedback, shell security, UX passes 1 to 3.

## Unreleased

### Added

- X33.2 (journey telemetry, phase P1; no replay, no AI): `telemetry.journey.mode` (`off` in production, `local` in dev and test mode, `server` only by operator choice, tenants may only lower it), `telemetry.journey.retention` (7 days, at most 30) and `telemetry.journey.sample`; `/v1/boot` reports `ui.journey.mode`.
- X33.2b: `core/server/journey` and the operations `POST/GET/DELETE /v1/journeys`, `GET /v1/journeys/{id}`, `GET/PUT /v1/journeys/pause`: strict schema (no field for source, tenant or person), server side redaction against a per route field registry (deny by default, keyed hash for ids, banned names and secret shapes), tenant and person stamping from the credential, size and rate caps, retention janitor, per person pause, own journeys visible to the person, tenant admins see all and every such read is audited (S-022, S-029, S-030).
- X33.2c: SDK `ctx.journey` (`step`, `fields`, `trackCommand`, `mode`) and the manifest permission `journey:emit`.
- X33.2d: shell instrumentation as a lazy chunk (route, commands, shell dialogs, errors, sign out), the traceparent of API calls hangs off the open step in server mode, the "Activity recording on" indicator with a pause control, `window.nebula.diagnostics.journeys()` in local mode.
- X33.2e: Traces, Explorer, Metrics, Dashboards and the Extensions admin screens (through the shell commands) emit journeys. Shell size budgets raised (comment in `tests/views/size.test.mjs`).
- X33.2f: docs `docs/TRACE.md` (worked example), `docs/REPLAY.md` section 12 (as built), `docs/DEVTOOLS.md`, `docs/PERF.md`.

### Security

- NEBULA-SA-2026-0003 (S-025, major, interim X32.19): every model call now passes one redaction pass for credentials (private keys, bearer and basic tokens, JWTs, vendor API keys, cloud and VCS tokens, `password=` pairs, passwords in URLs) over the system prompt, history, tool results and tool call arguments; a `model_egress` audit row (provider, host, payload SHA-256, size, redaction count, tenant, principal, never text) is written before each call, including failed ones; the view context from the page is no longer sent unless the operator sets `agent.send_page_context` (default false). The full AI gateway (X33.3b) is still to come.
- NEBULA-SA-2026-0001 (S-001, blocker): extension files under `/ext/` are no longer served to anonymous callers or to tenants that did not install them, only a list of non-document file types is served, and every response carries a sandbox CSP, `nosniff` and `Cross-Origin-Resource-Policy`. Packages with `.html`, `.svg`, `.xml` or `.pdf` under `web/` are refused at install. Authors with such files must rebuild, bump and re-sign.
- S-001 follow-ups: authenticated `/ext/` responses are private to the browser; worker and service worker loads from `/ext/` are refused and the shell CSP is `worker-src blob:`.
- S-003 (major, partial): the storage API checks the calling extension (`X-Nebula-Ext`), keeps writes in the caller's namespace, allows cross-extension reads only with `kv:read:<id>` for keys marked `shared`, and audits them. This is a guard rail until extension-bound tokens (X32.2); the issue is not closed.
- S-005 (major, partial): revocations are sticky (a registry dropping an entry does not lift it), are honoured only from the first-party key, the operator advisory key, the pinned publisher key or a registry inside the namespaces the operator granted it, and registries over the network need operator index keys.
- S-009 (major): dependency installs run the revocation gate and the install checks; revoked or blocked visualization packs never own an id or alias.
- NEBULA-SA-2026-0002 (R44-01, S-008, major): visualization packs that are not first-party are blocked ("needs sandbox support") until the frame runtime exists; the new operator key `viz.allow_in_realm_packs` (default off, development and test only, refused at start without `--dev` or test mode) lets them mount, and the `viz:render` approval text says that such a pack runs with the full session. First-party means a core extension in the `nebula.` namespace from the operator's own extension directory, an operator-configured source, or a release signed by the first-party key.
- R44-02 (minor): the `/ext/` bearer cookie in token mode is set by the server (`POST /ext/_session`: HttpOnly, SameSite=Strict, 8 hours at most), cleared on sign-out and when the shell has no token, and a tab that finds another tab replaced it says so.
- R44-03 (minor): a revocation authorised only by a key a tenant pinned applies to the tenants whose installed version that key signed, not to the fleet.
- R44-04 (nit): admins see a persistent notice in the Extensions settings when `extensions.scan.mode` is not `enforce` (`scanMode` on `GET /v1/store/policy`); the scan sentences in the approval and install dialogs say a scan is a screen, not proof that an extension is safe.
- R45-01 (minor): help topics record their extension and whether it is first-party (server verdict `firstParty` in the boot payload); a first-party topic wins an id clash and beats a more specific third-party route, and the Help viewer says which extension added a topic that is not first-party.
- R45-02 (nit): `.webm` is served from `/ext/` only for first-party extensions (a native decoder is the only attack surface that remains in a served type); `.vtt` and `.md` stay open to all. `nebula.help` is unaffected.
- R45-03 (minor): an operator (platform) source cannot take the name of an existing tenant source (`AddPlatform` checks the tenants' sources; startup refuses), so installs recorded from a tenant source can never read as operator trusted.
- S-015 (minor): every JSON Schema compiler denies external references.
- S-019 (minor): a server without `--dev` refuses to start with the development unsigned default.
