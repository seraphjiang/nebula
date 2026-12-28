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
| `videos` | `src` (`.webm`), `captions` (`.vtt`) and `transcript` (`.txt`), all required, plus `seconds` (whole seconds of the file; the page shows the file's own length once its metadata is there) and an optional `poster` (a still of the page, never a frame with a loading spinner) |

`@nebula/sdk` `ctx.help` (`packages/sdk/src/help.ts`): `topics()`, `topic(id)`, `forRoute(path?)`, `canOpen(topic?)`, `open(topic?, section?)`, `registerViewer(open)` (permission `help:viewer`, one viewer at a time) and `onChange`. `open` returns false with no viewer or an unknown topic, so a page draws its Help link only when `canOpen(topic)` is true (`extensions/_shared/src/help-link.tsx`: `useHelp(ctx.help)` in `activate`, `<HelpLink topic section />` in the page). Pages never build an address.

## The extension

Routes `/help` and `/help/:topic?s=<section>&from=<page>`, a Help button in the top bar (`contributes.topbar`), the `?` key (only when focus is on the page body or a plain shell control, so typing `?` in a field or dialog types it), commands `nebula.help.open` and `ext.nebula.help.open|topics|search`, a topic list, search over all topics, deep links that scroll to and focus the section, and a "Back to the page" button (the `from` must be a same-site path). The text of the product topics lives in `extensions/help/web/help/*.md` (Getting started, Dashboards incl. the editor, templates and Share, Explorer, Metrics, Traces, Migration, Extensions, Settings). A page that is itself an extension brings its own topic: Data sources, Search, Sample data and Feedback contribute theirs from their own manifest (`extensions/<id>/web/help/*.md`, `contributes.help`). Each has a Help link in its page header (`HelpLink` in extensions, `ShellHelpLink` in `shell/views/helplink.tsx` for the shell's Settings and Extensions pages). Every core page must have a topic: `tests/unit/help.test.mjs` fails when one of the routes it lists has none, and `tests/ui/help-coverage.spec.mjs` drives the top bar button, the `?` key and the page link for each page.

A page without a guide: the plain index shows a warning-toned "No guide for this page yet" naming the page (its title, passed as `page` next to `from`; display text only) and one sentence listing what the guides cover.

## Security of help content

- Markdown is parsed into a data tree and drawn with Preact nodes (`extensions/help/web/src/markdown.ts`, `render.tsx`): no raw HTML (it shows as text), no images, no `innerHTML`. Links are only same-site paths, `https://` without credentials (opened with `rel="noopener noreferrer nofollow"` in a new tab) and `help:<topic>#<section>`; `javascript:`, `data:`, `http:`, `//host`, relative and dot-segment targets are plain text.
- The host (`helpTopicsFromManifests`) drops any file path that is not a plain file under `web/` of the right type, and resolves the rest to `/ext/<id>/<version>/...` of the contributing extension. The server serves only `web/` of an extension.
- CSP: `media-src 'self'` (explicit), `frame-src 'none'`, `object-src 'none'`; no embeds. A topic from a third-party extension goes through the same parser and the same rules, with three differences (R45): on an id clash a first-party topic wins; the viewer marks a topic that is not first-party with the extension that added it; and `.webm` videos are served from `/ext/` only for first-party extensions (a third-party topic can still use markdown and captions, but its videos do not load).
- A video without captions and a transcript is not shown. No autoplay, no loop, no sound track.
- Tests: `tests/unit/help.test.mjs` (hostile markdown, topic validation, registry), `core/server/httpapi/help_media_test.go`, `tests/ui/help.spec.mjs`, `tests/ui/help-tours.spec.mjs`.

## Quick tours: one source, three outputs (X30.5)

The source is data: `extensions/help/tours/<id>.tour.json` (format 1, schema in `extensions/help/tours/tour.schema.json`, checker `scripts/lib/tour-source.mjs`). A step has an `id`, a plain one sentence `caption`, an `action` (`click`, `type`, `point`, `key`, `select`, `command`, `none`) with its `target` selector, an optional `wait` selector, `hold` ms and `optional`. Problems have stable rule codes `TOUR001` to `TOUR019` (printed as `file: CODE path: message`; the list is `RULES` in the checker): unknown property, bad ids, an unsafe selector, a secret-looking `type` text, a length outside 30 to 90 s, a topic or video entry missing from `extensions/help/nebula.json`.

`node scripts/record-tours.mjs [names] [--tours=dir] [--out=dir] [--budget-kb=600] [--check | --validate]`:

1. validate every tour, a failure stops here (nothing is booted or written);
2. boot the real binary with fake data (`scripts/lib/ux-env.mjs`) and drive the real UI along the steps with Playwright; a step that cannot find its target fails naming the tour, step id and caption;
3. encode a silent VP9 webm into a scratch directory (a quality ladder stops at the first file under the budget) beside `<id>-tour.vtt` (captions), `<id>-tour.txt` (transcript) and `<id>-tour.story.json` (the steps with their recorded times);
4. only then move the four files over the old ones and update `seconds` in the manifest. A tour that fails to validate, complete, encode or fit never touches the last good recording.

`--check` runs step 2 with no recording and no pauses (what `tests/ui/help-tours.spec.mjs` does in `npm test`): it fails when a page has drifted from a tour, and a second test fails when a caption was edited without re-recording (captions, transcript and story must equal the source). Media sit under `web/media` (not beside it) because the server serves only `web/`.

The page draws the captions in a line under the video (the track is loaded but hidden, so the browser does not paint it over the picture); search hits show a breadcrumb (`Topic › Section`). Posters are made from the recording with ffmpeg at 5 s (`ffmpeg -ss 5 -i x-tour.webm -frames:v 1 -vf scale=800:-1 -q:v 6 x-tour.poster.jpg`): the recorder does not write them yet.

### The general skill

The recorder idea is packaged for any web app as the Agent Skill `skills/tutorial-video/` (tour format with a validator, headless Chromium recorder with a gliding dot, click ripple and captions, WebVTT, transcript, story JSON, poster, optional ffmpeg stage, demo page and tests; `skills/tutorial-video/README.md` lists every dependency and the steps). Nebula's tours keep their own format and `scripts/record-tours.mjs` (they boot the real binary and check against the help manifest); the skill is the reusable form.

### Story mode

Under each video the help page shows the same tour as steps (`extensions/help/web/src/story-mode.tsx`, data from `<id>-tour.story.json`, listed as `story` in the manifest's video entry): the current step's caption, Previous and Next, a clickable timeline with the times, "Play from this step". Choosing a step shows that moment of the video; moving the video moves the steps; arrow keys, Home and End step through; nothing plays or advances by itself and there are no transitions (so `prefers-reduced-motion` is honoured by construction). The story file is parsed strictly (`story.ts`: plain strings, forward times, at most 30 steps) and drawn as text nodes. Without a story file the video, captions and transcript still work.

Not done yet (X30.6, second priority): one page explainers and workflow diagrams per topic.
