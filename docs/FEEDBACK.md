# Feedback (X26): `nebula.feedback`

Any signed-in person can tell the admins of their workspace what is wrong, what could be better or what they cannot find, from the page they are on, in a few seconds: a note, a picture of the page, optionally details about the page. Admins read it in an inbox. It is a required core extension (`coreExtension: true`, `docs/PROVISIONING.md`), shipped apart from the binary like `nebula.datasources`.

## What a person sees

- **Where**: the keyboard shortcut Alt+Shift+F, the command palette ("Send feedback"), or the Send feedback button of the Feedback page. The dialog is drawn by the shell around the extension's content (`ctx.ui.openDialog`), so it opens on any page, also when no route of the extension is open. Escape closes it; focus returns to where it was.
- **The dialog**: kind (something is wrong, an idea, a question), the message (plain text, 4000 characters), an optional picture, optional page details, Send.
- **Picture, one click**: "Capture this page" takes the picture without a permission prompt (see below). The preview shows the picture; dragging on it draws a blur box (heavy pixelation under a grey veil, not reversible); every box can be moved with the arrow keys, resized with Shift and the arrows, removed with Delete. "Hide an area" adds a box for keyboard users. "Remove picture" removes it.
- **Picture, paste**: Ctrl+V (Cmd+V) anywhere in the dialog, or the "Paste from clipboard" button (`navigator.clipboard.read`, which the browser may ask about once). Accepted: PNG, JPEG and WebP, up to 10 MB before it is decoded, and plain text (appended to the message, control characters removed). Anything else (SVG, GIF, HTML, a renamed file) is refused in plain words. The image is decoded and redrawn on a canvas, which drops every piece of metadata (EXIF, GPS, text chunks), scaled to at most 1600 px, and encoded under 480 KB (PNG first, then JPEG, then smaller). The same re-encode is applied to captures.
- **Page details**: off by default and chosen per feedback. When ticked the dialog lists exactly what will be sent and each item opens to show its real JSON: page (route), extensions and versions, screen (viewport, theme, density), browser (user agent, language), the last client errors (message only, at most five) and the names (never inputs) of the last commands. Extension page data (what extensions publish for the agent, `ctx.agent.publishContext`) is a second, separate choice, "Include page data", also off by default.
- **After sending**: a thank-you with a link to "What I sent". Anyone can see their own feedback and its status; they never see admin notes.
- **Admins**: the Feedback entry in the Admin section (the nav title shows "(n new)"), a quiet notice when something new arrived (checked once at start and every five minutes while the tab is visible; no email, no push). The inbox is a table (status with words, kind, message, sender, page, time, thumbnail) with filter by status and kind, search over text, sender and page, keyboard navigation (arrow keys or j and k between rows, Enter opens), "Show more" paging, CSV export (no pictures, no page details). The detail page shows the message, the screenshot (click to enlarge), the page details they sent, a status select (New, Triaged, Done, Won't fix, with a plain sentence for each), admin notes and Delete (confirmed).

## Page capture: decision

`ctx.page.capture()` (permission `page:capture`) is a shell service. The shell renders the visible page itself, in the page: it clones the DOM (the shell, open shadow roots, and the closed roots the shell created, which only the shell holds), inlines the computed styles of the visible elements and draws the clone as an SVG `foreignObject` image on a canvas (`shell/capture.ts`). No request is made, no permission prompt is shown, nothing leaves the page. If the browser taints the canvas or cannot draw the SVG, it falls back to `getDisplayMedia({ preferCurrentTab })`, which the browser asks the person about. If that fails too the message says to paste an image instead.

- **Why a shell service and not extension code**: an extension must never reach into closed shell roots or other extensions' closed roots (`docs/ISOLATION.md`). Only the shell holds those references (`closedRoots` in `shell/app.ts`); the extension receives pixels, nothing else.
- **Blanked**: elements marked `data-nebula-redact` (or inside one) keep their box and lose their content; password inputs and inputs or textareas that look secret (`autocomplete` cc-, one-time-code, password; `data-nebula-secret`; a name, id or label matching password, secret, token, credential, api key, private, bearer, otp, cvv, card number) keep their box and show a mask. The number of blanked elements is reported and shown to the person ("2 sensitive fields were hidden for you").
- **Left out**: anything marked `data-nebula-capture-ignore` (the dialogs the shell draws, so the form never shows itself), scripts, styles, frames, video, audio. Images are inlined only when their pixels are readable; background images are dropped.
- **Limits**: pseudo-elements (`::before`, `::after`) and web fonts are not drawn, sticky elements are drawn at their natural place, content past 3000 elements is cut. The person always sees the preview and can blur or remove before sending.

Extension authors: mark anything that must never appear in a picture or a page snapshot with `data-nebula-redact`. Use it for tokens, personal data, query results that hold customer data.

## Who may take the picture and read the page (R36-01)

The permission texts say what happens: `page:capture` "Take pictures of the page you are on, including what other extensions show, after a click or key press in it. You are told each time." `page:context` "... Data other extensions publish about the page is shared only if you agree in a dialog the shell shows". The shell enforces it (`shell/pageguard.ts`, `docs/ISOLATION.md`): both calls reject without user activation and a trusted input in the last 3 s, show a shell notice ("<extension> took a picture of this page" / "read page details"), allow 10 calls a minute per extension and are logged. `ctx.page.context` is asynchronous. `includeSensitive: true` opens the shell's consent dialog ("Share page data with <extension>?", with the list of what is published); declining rejects the call. The feedback extension keeps working: the Capture button, the ticks of "Attach details" and "Include page data" (which raises the consent dialog) and Send are clicks or key presses, so they count. Scripted use (`ext.nebula.feedback.capture`, `attach-page-details` from an agent or Playwright `evaluate`) has no gesture and is refused with a plain message; use real input (Playwright `click`).

## Page context: decision

`ctx.page.context({ includeSensitive })` (permission `page:context`, `shell/pagectx.ts`) reuses the agent context machinery: `buildContextParts` decides which extension snapshots and context providers are included (sensitive by default, only a manifest-declared `sensitive: false` key is included without the opt-in, `docs/AGENT-EXPERIENCE.md`), `maskSecrets` masks secret-like fields, and a second pass blanks authorization, cookie and session fields and token-looking strings at any depth; the query string keeps only non-secret parameters. It returns `entries` (what the dialog lists) and `data` (exactly what is sent). The server scrubs the context again (`feedback.Scrub`), so a client that skips the masking still cannot store a secret-like key or a token-like string. The context is capped at 16 KB.

## API (`api/openapi.yaml`, tag `feedback`)

| Operation | Who | Notes |
|---|---|---|
| `POST /v1/feedback` (`feedbackSubmit`) | any signed-in user session (scope `read`, the lowest, `x-nebula-session-only`; an API token or OAuth grant gets 403 `session_required`) | strict body (`additionalProperties: false`), `Idempotency-Key`, not an MCP tool: a person sends it. 201 with the item. |
| `GET /v1/feedback` (`feedbackList`) | admin: all of the tenant; others: only their own | filters `status`, `category`, `q`, cursor paging, `counts` per status (the inbox badge). MCP read-only tool. |
| `GET /v1/feedback/{id}` (`feedbackGet`) | admin: any of the tenant, with notes; others: only their own, no notes | the screenshot only with `image=true`. MCP read-only tool. |
| `PATCH /v1/feedback/{id}` (`feedbackUpdate`) | admin | `status` and/or `comment` (admin notes, at most 2000 characters). MCP tool with approval. |
| `DELETE /v1/feedback/{id}` (`feedbackDelete`) | admin | with `dryRun`. MCP tool with approval. |
| `GET /v1/feedback/export` (`feedbackExport`) | admin | CSV text in JSON (`filename`, `mediaType`, `content`); cells that start with `=`, `+`, `-`, `@` are prefixed with an apostrophe. |

**Authorisation decision.** A user can send and can read the status of their own submissions; they cannot read other people's, cannot see notes, cannot change anything. An admin sees all feedback of the tenant. The tenant always comes from the credential. Another tenant's items answer 404, never 403.

**Storage.** One SQLite file per module (`feedback.db`, `store.OpenModuleDB`): items and notes per tenant; screenshot and thumbnail as bytes (blobs), the page context as JSON text. Limits (configuration, `docs/CONFIG.md`): `feedback.enabled`, `feedback.rate_per_hour` (20 per user per hour, in memory), `feedback.image_max_kb` (512, at most 700: the request body ceiling of the server is 1 MiB), `feedback.tenant_quota_mb` (200), `feedback.max_items` (5000), and inside the tenant quota one person's own cap: `feedback.user_max_items` (50) and `feedback.user_quota_mb` (20), 0 = no cap. The quota check, the rate token and the insert are one locked transaction, and the rate token is spent only after both quota checks passed. The rate map in memory drops idle users (at most once a minute) and holds at most 10000 users. Fixed: text 4000 characters, note 2000, thumbnail 24 KB and at most 400 px on a side, page context 16 KB, image sides 1 to 8192 px and at most 16 megapixels (width times height; the browser would decode 4 bytes per pixel; the client reads the header and refuses before decoding, with a plain message).

**Images.** The server decodes the base64 strictly, sniffs the bytes (PNG signature, JPEG SOI, RIFF/WEBP; never the declared type, a name or a header), reads only the image header for the dimensions (pixels are never decoded) and refuses a declared type that differs from the real one. It returns images only as data URLs it built itself from the sniffed type, so no other type can reach an `<img>`. The shell's CSP allows `img-src 'self' data:`; there is no image URL and no `blob:` source.

**Text.** Stored and returned verbatim, never interpreted: every view renders it as text (Preact text nodes, `white-space: pre-wrap`), and the audit log never holds it (only sizes and flags).

**No outbound requests.** The service makes no HTTP call and follows no URL from user text (`TestNoOutboundCalls`).

**Audit.** `feedback.submit` (category, character count, image bytes, whether context was attached; denied entries for the rate limit and the quota), `feedback.view` (an admin read a screenshot or page context of someone else's item: item id, owner, which kinds, never the content), `feedback.status`, `feedback.comment`, `feedback.delete`, `feedback.export`.

## Automation (`docs/AUTOMATION.md`)

Everyone: `ext.nebula.feedback.open`, `close`, `get-draft`, `set-draft`, `capture`, `remove-screenshot`, `hide-area`, `attach-page-details`, `send` (not safe: a person confirms), `my-feedback`. Admins only (not registered for others): `inbox-state`, `inbox-filter`, `inbox-open`, `set-status`, `add-note`, `delete` and `export` (not safe). No command takes or returns a secret; `get-draft` and the page context published for the agent (`feedback`, `sensitive: false` in the manifest) hold counts and flags, never the message or the picture. Agent tools (admins only, read-only, declared in the manifest, permission `agent:contribute`): `list_feedback` and `get_feedback` (text, notes and the page details the person attached; never a picture). The same data is available as the MCP tools of `feedbackList` and `feedbackGet`.

## Isolation

The draft lives in a closure of the extension and is rendered into closed shadow roots the shell created; another extension cannot read it, the picture or the page services (`tests/e2e/isolation.test.mjs`, "another extension cannot read a feedback draft or capture"). `ctx.page.capture` and `ctx.page.context` refuse an extension without `page:capture` or `page:context`. See `docs/ISOLATION.md`.

## Tests

`core/server/feedback` (authorisation matrix, rate limit, caps, sniffing, scrubbing, audit, HTTP flow), `packages/sdk/test/host.test.mjs` (permissions of the page services), `tests/ext/feedback.test.mjs` (images, boxes, page context, error log, draft and inbox stores), `tests/ui/feedback.spec.mjs` (Playwright: capture, paste, blur, page details, send, inbox, roles, scripted model, axe in both themes, 390 px, baselines), `tests/e2e/isolation.test.mjs`.
