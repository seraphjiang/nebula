# Help and quick tours (X30)

Core offers a contribution point and a service; the `nebula.help` extension (`extensions/help`) draws the help. Core names no page.

## The point: `contributes.help`

An extension lists topics in its manifest (schema: `schema/extension.manifest.schema.json`, `contributes.help`, at most 40):

| Field | Meaning |
|---|---|
| `id`, `title`, `summary`, `order` | Identity and display; ids are global, the first extension to claim one keeps it |
| `routes` | Path prefixes of the pages the topic explains (`/traces` also matches `/traces/abc`); the Help button and the `?` key use them |
| `content` | A markdown file under the extension's own `web/` (served same origin from `/ext/<id>/<version>/web/...`) |
| `sections` | `id` and `title` of each level 2 heading (`## Title {#id}`), the targets of deep links |
| `videos` | `src` (`.webm`), `captions` (`.vtt`) and `transcript` (`.txt`), all required, plus `seconds` and an optional `poster` |

`@nebula/sdk` `ctx.help` (`packages/sdk/src/help.ts`): `topics()`, `topic(id)`, `forRoute(path?)`, `canOpen(topic?)`, `open(topic?, section?)`, `registerViewer(open)` (permission `help:viewer`, one viewer at a time) and `onChange`. `open` returns false with no viewer or an unknown topic, so a page draws its Help link only when `canOpen(topic)` is true (`extensions/_shared/src/help-link.tsx`: `useHelp(ctx.help)` in `activate`, `<HelpLink topic section />` in the page). Pages never build an address.

## The extension

Routes `/help` and `/help/:topic?s=<section>&from=<page>`, a Help button in the top bar (`contributes.topbar`), the `?` key (only when focus is on the page body or a plain shell control, so typing `?` in a field or dialog types it), commands `nebula.help.open` and `ext.nebula.help.open|topics|search`, a topic list, search over all topics, deep links that scroll to and focus the section, and a "Back to the page" button (the `from` must be a same-site path). The text of the four product topics lives in `extensions/help/web/help/*.md`.

## Security of help content

- Markdown is parsed into a data tree and drawn with Preact nodes (`extensions/help/web/src/markdown.ts`, `render.tsx`): no raw HTML (it shows as text), no images, no `innerHTML`. Links are only same-site paths, `https://` without credentials (opened with `rel="noopener noreferrer nofollow"` in a new tab) and `help:<topic>#<section>`; `javascript:`, `data:`, `http:`, `//host`, relative and dot-segment targets are plain text.
- The host (`helpTopicsFromManifests`) drops any file path that is not a plain file under `web/` of the right type, and resolves the rest to `/ext/<id>/<version>/...` of the contributing extension. The server serves only `web/` of an extension.
- CSP: `media-src 'self'` (explicit), `frame-src 'none'`, `object-src 'none'`; no embeds. A topic from a third-party extension goes through the same parser and the same rules.
- A video without captions and a transcript is not shown. No autoplay, no loop, no sound track.
- Tests: `tests/unit/help.test.mjs` (hostile markdown, topic validation, registry), `core/server/httpapi/help_media_test.go`, `tests/ui/help.spec.mjs`, `tests/ui/help-tours.spec.mjs`.

## Quick tours

`node scripts/record-tours.mjs [explorer|metrics|traces|migrate] [--budget-kb=600] [--check]` boots the real binary with fake data (`scripts/lib/ux-env.mjs`), drives the UI along `scripts/lib/tours.mjs` (one sentence per step: the caption, the transcript line and the reading pause), records with Playwright, trims, encodes a silent VP9 webm (the quality ladder stops at the first file under the budget) and writes `extensions/help/web/media/<name>-tour.{webm,vtt,txt}`; it updates `seconds` in the manifest. Tours are 30 to 90 s. `--check` runs every step with no recording and fails naming the step when the UI has drifted; `tests/ui/help-tours.spec.mjs` does the same in `npm test`. After changing a tour or a page it shows, record again and commit the three files. Media sit under `web/media` (not beside it) because the server serves only `web/`.
