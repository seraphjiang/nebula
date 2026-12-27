# Area: the shell (browser host)

Threat model. The shell (`shell/`, `packages/sdk`) is the trusted browser host. Extensions run in the same realm, so the shell must keep working when an extension is hostile: it must not let an extension spoof or auto-click a confirmation, read shell state, capture what it should not, or redirect the module graph. The person's session token, the confirm, consent and approval dialogs, and the page services (`ctx.page.capture`, `ctx.page.context`, `ctx.ui.openDialog`, `ctx.agent`) are the assets.

Look for:

1. **Dialog integrity**: a decoy over Allow or Approve (z-order, `pointer-events`, removed and re-appended hosts, `elementFromPoint` checks that use replaceable DOM APIs), trusted-gesture checks that an extension can satisfy (synthetic events, `isTrusted`, `userActivation`, timing windows), dialogs that time out into "allow", state shared through DOM an extension can query, focus traps an extension can defeat.
2. **Captured natives** (`shell/native.ts`): any check at click time that calls a live prototype method or getter instead of the captured one; captured too late (after an extension could import); something captured but returned to extension code.
3. **Frozen built-ins and seals** (`shell/boot.js`, `shell/kit/seal.ts`): objects the shell shares with extensions that stay mutable (Preact `options`, `Component.prototype`, kit exports, SDK objects, registries, maps returned by reference), per-extension facades that expose another extension's objects.
4. **Boot and loading**: the import map (written by the shell; can a payload field redirect `preact` or `@nebula/ui`?), module URLs from `/v1/boot` (same origin only, content addressed), CSP (`script-src` needs `'unsafe-inline'` for the import map: can any shell code put attacker markup into the document?), `base-uri`, `frame-src`, `form-action`, `connect-src`.
5. **Markup sinks**: every `innerHTML`, `dangerouslySetInnerHTML`, `insertAdjacentHTML`, markdown or SVG path in the shell with data from the server, an extension, the agent or the URL. URL parameters used as selectors, routes, redirects (`#token=`, `?next=`).
6. **Secrets in the page**: tokens in `sessionStorage` or the DOM, tokens in URLs or logs, secret-like fields in the page context sent to the agent, masking that can be bypassed, screenshots that include redacted fields.
7. **SDK host**: `ctx.api.fetch` path validation (open redirects, `..`, encoded slashes, protocol-relative URLs), `ctx.storage` namespacing, permission checks done on the client only (the server must enforce too), extension-controlled strings reaching `eval`-like sinks or CSS.
8. **Agent and automation surface**: `window.nebula` commands an extension can call to approve, install, change policy or read data; commands that need the confirm dialog but can be run without it; automation that can set credentials.

For each hole say whether the fix is in the shell, in the SDK, or in the server contract, and whether already installed extensions must change (usually they do not; say so).
