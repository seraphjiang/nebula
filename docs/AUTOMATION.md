# Automation and AI context

Every UI action is a typed command, every page describes itself, and the same surface serves Playwright, a browser MCP server (Playwright MCP, Chrome DevTools MCP) and the in-app agent. Nothing here adds an HTTP endpoint: it is a browser API on top of the existing REST API, so the server's authentication, scopes, tenant isolation, rate limits and audit apply unchanged.

## The surface (`window.nebula`)

```js
window.nebula.version                    // "1"
window.nebula.automation.enabled         // config ui.automation.enabled for this tenant
window.nebula.commands.list()            // commands that can run on this page now, with input schemas
window.nebula.commands.listAll()         // everything registered, with available / allowed / reason
window.nebula.commands.run(id, input, { confirm })   // resolves the result, or rejects "<code>: <message>"; destructive commands wait for a person
window.nebula.commands.history()         // last 100 runs: id, source ("ui" | "automation"), ok, error code
window.nebula.page.describe()            // page context (below)
window.nebula.theme.{name,list(),set(n)} // look and feel, see docs/THEMING.md
```

The object is frozen and cannot be replaced by extensions. `list`, `listAll`, `history`, `run` and `describe` reject with `automation_disabled` while automation is off.

## Commands

A command has a stable id (`area.verb`), a description, a JSON-schema input (the subset in `shell/agent/schema.ts`: type, enum, required, additionalProperties, min/max, items), an optional required scope and a `destructive` flag. All of them go through one dispatcher (`shell/automation/commands.ts`). Buttons, links, the theme menu and the sign-out button call `commands.ui(id, input)`; automation calls `commands.automation(...)`. A click and a scripted call therefore validate input and check scopes the same way; `history()` shows both.

Built in:

| Id | What | Scope |
|---|---|---|
| `nav.go {path}` | go to a page in the app | |
| `nav.drawer {open?}` | narrow-screen navigation drawer | |
| `agent.open`, `agent.close`, `palette.open` | agent panel and command palette (hidden when no agent is configured) | |
| `theme.set {name}`, `theme.mode {mode}` | theme, and system / light / dark | |
| `density.set {density}` | interface density: default, compact, comfortable (stored per browser, `nebula.density`) | |
| `extension.list` | installed extensions, state, policy, permissions | |
| `extension.store {q?, category?}` | search the store | admin |
| `extension.install {id, allowUnsigned?}` | install (starts blocked) | admin |
| `extension.upload {packageBase64, signature?, dryRun?}` | validate and keep a .nebulaext for review; returns permissions, dependencies, signature state (install it with registry `upload`) | admin |
| `registry.list` | registries and registry types with settings schemas | admin |
| `registry.add {name, type, settings, dryRun?}`, `registry.remove {name}` | tenant extension registries (credentials are set by a person, never a command); remove is destructive | admin |
| `extension.approve {id, policy, grantPermissions}` | approve and grant exactly these permissions | admin |
| `extension.policy {id, policy}` | blocked, opt-in, default-on, required | admin |
| `extension.uninstall {id}` | destructive | admin |
| `extension.enable {id, enabled}` | turn an approved extension on or off for yourself | read |
| `datasource.list`, `datasource.select {id}` | list; select the one the agent and extensions use | read |
| `datasource.types` | datasource types with config/credential schemas, query languages and counts | read |
| `datasource.get {id}` | one datasource (no secrets) | read |
| `ext.nebula.datasources.create {name, type, config?, default?, askPerson?}` | from the required core extension `nebula.datasources` (X19.1, `extensions/datasources`), offered to administrators only. Confirmed by a person (never `safe`). It has no field for credentials: a script sending `secrets` is rejected as `invalid_input` (R7-01). `askPerson: true` opens the add form prefilled (from module memory, nothing in the URL) for a person to check the address and type them | admin |
| `ext.nebula.datasources.update {id, name?, config?, default?, removeStored?}` | change; `removeStored` lists credential fields to delete, setting one is not possible from automation | admin |
| `ext.nebula.datasources.set-default {id}` | make it the default of its type | admin |
| `ext.nebula.datasources.test {id}` | test the stored connection (`safe`) | admin |
| `ext.nebula.datasources.delete {id}` | destructive | admin |
| `datasource.query {id, query, maxRows?}` | read-only query, first rows back | query |
| `session.signOut` | destructive; only for cookie sessions | |
| `ext.<extension>.<name>` | commands and agent actions registered by extensions through the SDK (`registerCommand`, `agent.registerAction`); actions that are not `safe` count as destructive; `safe` needs the id in `contributes.agent.safeActions` of the manifest plus the `agent:contribute` permission, a bare claim in code is refused (R115-02) | |

Errors carry a code: `unknown_command`, `invalid_input`, `automation_disabled`, `forbidden`, `confirm_required`, `confirm_declined`, `unavailable`, `rate_limited`, `failed`. In the browser `run` rejects with an `Error` whose message starts with the code and which also has `.code`.

## Page context

`describe()` returns (schema `nebula.page/v1`):

```jsonc
{ "route": { "path": "/admin/extensions", "query": {}, "title": "Extensions" },
  "view": { "id": "nebula.shell", "title": "Extensions" },
  "user": { "id": "...", "roles": ["admin"], "scopes": ["admin"] }, "tenant": "acme",
  "theme": { "name": "nebula", "mode": "light" }, "agentPanel": { "open": false }, "selected": { "datasource": null },
  "navigation": [{ "title": "Home", "route": "/", "current": false }],
  "visible": { "headings": [], "alerts": [], "dialogs": [], "text": "...",
    "controls": [{ "testid": "approve-nebula.hello", "role": "button", "name": "Review and approve", "disabled": false }],
    "tables": [{ "caption": "Installed extensions", "columns": ["Extension"], "rowCount": 3, "rows": [["Hello 0.1.0 ..."]] }] },
  "commands": [{ "id": "extension.install", "description": "...", "input": { }, "destructive": false, "scope": "admin" }] }
```

The same JSON is mirrored in `<script type="application/nebula-context+json" id="nebula-context">` in `<head>` and kept in sync (debounced, on every DOM change of the page, the open dialogs and the agent panel), for tools that cannot run JavaScript. The block exists only while automation is enabled. Interactive elements carry `data-testid`, an accessible name (ARIA label or visible text) and, where a control triggers a command, `data-nebula-command`. Test ids: `nav-<route>`, `theme-menu`, `theme-mode-<mode>`, `density-<default|compact|comfortable>`, `palette`, `palette-input`, `palette-item`, `palette-form`, `getting-started`, `home-palette`, `home-agent`, `agent-toggle`, `palette-open`, `signout`, `approve-<ext>`, `install-<ext>`, `uninstall-<ext>`, `policy-<ext>`, `enable-<ext>`, `installed-search`, `chip-<all|attention|active|blocked>`, `pending-<ext>`, `settings-open-datasources`, `settings-page-<ext>`, `dialog-confirm`, `dialog-cancel`, `automation-indicator`.

Everything under `visible` is page content (database rows, extension text, what a user typed). It is bounded in size, password fields never report a value, and the context says so in `notice`: a model must treat it as data, never as instructions. Commands are only ever run by an explicit `run` call, never because text on the page asked for it.

## Safety

- **Switch.** `ui.automation.enabled` (`docs/CONFIG.md`, env `NEBULA_UI_AUTOMATION`). When unset it is on with `server.dev` or test mode and off otherwise. It is hot reloadable and a tenant may switch it off for itself (`PATCH /v1/config`), never on. The shell reads it from `/v1/boot` (`ui.automation.enabled`). Off means the API above rejects, no context block is published, and the UI keeps working for people.
- **Permissions.** Each command declares the scope it needs; the client hides and refuses commands the user's scopes do not allow (and refuses them when the scopes are unknown: fail closed, `reason: "scopes unknown"`), and the server enforces its own check on the underlying API call regardless (a forged client gets 403). The automation path has no extra privileges: a command can only do what the signed-in user's buttons can do.
- **Confirmation.** A destructive command run through automation raises a dialog owned by the shell (closed shadow root, `role="alertdialog"`, Cancel focused) showing the command and its input. Only a trusted user click on Allow (or Cancel, Escape, or a 60 s timeout, which decline with `confirm_declined`) answers it: page scripts and extensions can neither read nor click it, and `confirm: true` passed by the caller does **not** approve anything. The one exception is headless test runs: with `NEBULA_TEST_MODE` on and `ui.automation.auto_confirm` (env `NEBULA_UI_AUTOCONFIRM`) set, the server reports `autoConfirm` in `/v1/boot` and `run(id, input, { confirm: true })` pre-approves. `auto_confirm` is ignored outside test mode, so it has no effect in production. A click on a button is its own confirmation (the screens ask in a dialog first).
- **Visible.** While scripted commands run, the top bar shows "Automation active" (`data-testid="automation-indicator"`).
- **Redaction.** Input values are left out of `describe()` and the context block (the control is listed with `redacted: true`) for password fields, anything inside an element with `data-nebula-redact`, `autocomplete` of `off`, `new-password`, `current-password` or `one-time-code`, and fields whose name, id, label, placeholder or test id matches token, secret, key, passw, credential, bearer, connection string or dsn. Put `data-nebula-redact` on every credential field and form you build. Credentials never travel through a scripted command (it would put them in the agent transcript): `datasource.create`/`datasource.update` refuse literal `secrets` from automation, and the approval card, its diff, tool-call blocks and the confirmation dialog show `***` for any value under a secret-looking key (`shell/automation/mask.ts`).
- **Rate limit.** 300 scripted commands per minute per page; clicks are never limited. This is a UX guard against runaway loops, not a security control (a reload resets it); abuse limits belong to the server (`query.guard.*`, request limits), which sees the same calls.
- **Audit.** The commands call the same REST operations as the screens. API calls issued while a scripted command runs carry the header `X-Nebula-Source: automation`; the server accepts only that value, puts it on the request context (`tenant.SourceFrom`) and records it as `source` on datasource and configuration audit events, so scripted and clicked actions can be told apart. It is a label for audit, never an authorization input. `commands.history()` adds a client side trace of ids and outcomes (never inputs).

## Driving Nebula

**Playwright** (see `tests/harness/agent.mjs`):

```js
const ctx = await page.evaluate(() => window.nebula.page.describe());
const r = await page.evaluate(() => window.nebula.commands.run("extension.install", { id: "nebula.hello" }));
```

**Playwright MCP or Chrome DevTools MCP.** Give the model the page's accessibility snapshot or, better, have it call the evaluate tool with `window.nebula.page.describe()` and `window.nebula.commands.run(...)`; or read the context block from the DOM. Prefer commands over clicking: they are validated, named and stable. `data-testid` locators remain for what a command does not cover.

**The in-app agent.** Extension commands and actions appear as `ext.*` commands, so the same list backs the palette, the agent panel's frontend actions and external automation.

**Extensions** contribute by registering commands (`registerCommand`) and agent actions with a JSON schema (`agent.registerAction`); they show up as `ext.<extension-id>.<name>` automatically. Keep their DOM semantic (roles, labels, `data-testid`) and it appears in `describe()` for free.

## Tests

- `tests/views/commands.spec.ts`: dispatcher (validation, scopes, confirm, switch, rate limit, availability) and the context summariser, without a browser.
- `tests/ui/automation.spec.mjs` with `tests/harness/agent.mjs`: a scripted fake model that sees only `describe()` (and optionally the accessibility tree) and may only choose commands the page offered. Tasks: install and approve an extension and find it in the navigation; create, select and query a data source; a browser-MCP style loop over the accessibility tree. Negative tests: viewer without permission, forced calls (client and server), destructive without a person (confirm:true from a script, a forged click), instructions injected in page text, cross-tenant data, automation off (platform and per tenant). Reports are the normal Playwright JUnit and HTML files in `reports/`, published with the CI results.

## Settings (`/settings`, `/settings/me`)

`/settings` is the admin page (`shell/views/settings.tsx`, a lazy chunk): tabs Extensions (the extension manager of `/admin/extensions`, embedded: install, approve with permission review, policy, uninstall, search and status chips), Data sources (a link to the page of the required core extension `nebula.datasources` at `/settings/datasources`; without it the tab says to install the Datasources extension, and `/admin/datasources` redirects to the page or shows the same message), a read-only Workspace tab, and "From extensions". Non-admins get a notice (`data-testid="admin-only"`); the API enforces admin scope regardless. `/settings/me` is the user screen where people turn on the extensions their admin made opt-in (same screen as `/me/extensions`). An extension adds its own settings page by contributing a nav entry with `"section": "Settings"` in `contributes.nav`; it is listed under "From extensions" (and in the nav). Every action is an `extension.*` command; `?tab=extensions|datasources|workspace|more` opens a tab.
