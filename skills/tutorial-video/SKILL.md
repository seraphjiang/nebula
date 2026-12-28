---
name: tutorial-video
description: Record a short captioned tutorial or demo video of any web app from a JSON "tour" (steps with a caption, an action such as click or type, a target selector and an expected result). Use when asked to make a tutorial, walkthrough, demo, help or onboarding video, a screen recording with a visible click dot and subtitles, or to re-record one after the UI changed. Outputs webm, WebVTT captions, transcript, story JSON and a poster; works for any URL (or a local static build) with Playwright; ffmpeg optional.
---

# Tutorial video from a tour file

A tour is data: one JSON file lists the steps. The recorder drives a real Chromium through it, draws a pointer that glides to each target with a ripple on every click, shows each caption long enough to read, and writes the video plus everything an accessible page needs. Because the source is a file, the video can be re-recorded when the UI changes and checked in CI.

All paths below are relative to this skill's directory (`skills/tutorial-video/` in a repo; copy the folder anywhere).

## Dependencies (check these first)

| Need | Detail |
|---|---|
| Node.js | 20 or newer (tested on 22). Check `node -v`. ES modules, no build step |
| Playwright | `playwright` 1.66.1 or newer (any 1.4x+ works; `playwright-core` also works). Not bundled: `npm install --save-dev playwright@1.66.1` in the project that uses the skill (the scripts import it from there) |
| Browser | `npx playwright install chromium` (about 430 MB in `~/.cache/ms-playwright`, plus 290 MB for the headless shell). On Linux add `--with-deps` or install the shared libraries (libnss3, libatk1.0-0, libgbm1, libasound2 ...) |
| Display | None: headless. No X server needed. `--headed` only for debugging |
| ffmpeg | OPTIONAL, only for `postprocess.mjs` (compress, mp4, ffmpeg-drawn subtitles, thumbnail). `sudo apt-get install -y ffmpeg`, `brew install ffmpeg` or `winget install ffmpeg`. Without it everything else works and the raw webm is used |
| Fonts | Captions are drawn by the browser, so the machine needs a font for the caption language. Latin: any system font. Chinese, Japanese, Korean: install a CJK font (`sudo apt-get install -y fonts-noto-cjk`) or the captions show empty boxes. Set `theme.fontFamily` to match |
| npm packages | none besides Playwright (the validator, recorder and server use Node built-ins only) |
| Disk and time | a 15 s clip is about 0.3 to 1 MB (more before `postprocess`); recording runs in real time (the clip length) plus about 3 s start-up |
| Network | the target URL only; the recorder serves a local directory itself with `--serve` (127.0.0.1, read only) |

## Steps

1. Install: `npm i -D playwright@1.66.1 && npx playwright install chromium`.
2. Write `<id>.tour.json` (format below; the file name must be `<id>.tour.json`). Start from `examples/demo/demo.tour.json`. One idea per tour, 5 to 20 seconds, 4 to 8 steps.
3. Validate: `node scripts/validate.mjs <file-or-dir>`. Prints rule codes (`TV0xx`) and warnings; exit 1 on errors.
4. Dry run against the app, no video, no pauses (fails fast when a selector drifted): `node scripts/record.mjs tour.json --url=http://localhost:3000 --check`.
5. Record: `node scripts/record.mjs tour.json --url=http://localhost:3000 --out=media` (or `--serve=dist` for a static build). Light and dark: `--scheme=dark`; phone: `--viewport=phone` (390x844) or `--viewport=800x600`. Variants get a suffix: `id-phone-dark.webm`.
6. Review: open the webm and the poster; read `<id>.txt`; check the `.vtt`. Look for: a caption covering what it talks about, a spinner in the poster, a step that ends before the result appears (add `expect`), a clip over 20 s (split it).
7. Optional: `node scripts/postprocess.mjs media/<id>.webm --budget-kb=800 [--mp4]`.
8. Re-record when the UI changes: run step 4 in CI; a failing `--check` names the step id and caption. Fix the selector, run step 5 again. A failed recording never overwrites the previous files (they are staged and moved only when all are complete).

## Tour format (format 1; schema in `tour.schema.json`)

```json
{ "format": 1, "id": "orders", "title": "Load the orders report", "lang": "en",
  "start": "/?tab=home", "ready": { "visible": "h1" }, "redact": ["#account-email"], "poster": "report",
  "theme": { "dotColor": "#e11d48", "cursor": "arrow" },
  "steps": [
    { "id": "open", "caption": "Open the Report tab.", "action": "click", "target": "[data-testid=tab-report]",
      "expect": { "urlIncludes": "tab=report", "visible": "[data-testid=load]" } } ] }
```

- Step: `id`, `caption` (one plain sentence, up to 140 characters, no markup), `action`, `target`, `hold` (minimum ms to stay), `expect`, `optional`.
- Actions: `click`, `type` (`text`), `point` (default), `wait` (target or expect), `goto` (`url`, same origin only), `press` (`key`, optional target to focus), `scroll` (`target` or `by` pixels).
- `target`: a Playwright selector (CSS, `text=`, `role=`); the first match is used. Prefer `data-testid` or role selectors over layout classes.
- `expect` (the expected result, waited for before the step ends, and kept in the story): `visible`, `hidden` (selectors), `urlIncludes` (checks the address, including query parameters), `text`.
- `ready`: what must be true before the first frame counts (wait for data, not time). `login`: selectors only; values come from the environment.
- `theme`: `cursor` dot or arrow, `dotColor`, `dotSize`, `rippleColor`, `glideMs`, `captionColor`, `captionBackground`, `fontFamily`, `fontSize` (`auto` or px), `captionPosition`, `safeAreaPct`. Same keys in `--theme=file.json` for a house style shared by all tours.

## Outputs (all next to each other in `--out`)

`<id>.webm` (silent VP9 video), `<id>.vtt` (captions), `<id>.txt` (transcript), `<id>.story.json` (steps with `start`, `end`, `action`, `target`, the page path and the query keys (never values or the fragment) after the step, and `expect`: also useful as a test oracle or for a step-by-step player), `<id>.poster.png` (taken after `ready`, or after step `poster`, with the overlay hidden and no spinner).

## Rules this skill holds to

- Secrets never go in a tour. Sign in with `--storage-state=file` (or `TUTORIAL_STORAGE_STATE`), or env `TUTORIAL_USER` and `TUTORIAL_PASSWORD` plus a `login` block of selectors; the sign-in runs in a separate, unrecorded context. The recorder refuses to type into a password field, and the validator rejects secret-looking `text`. Blur personal data with `redact` (applies to video and poster). Record against fake or seeded data.
- Deterministic: every action waits for its target and `expect`; the only fixed waits are pacing (reading time from the caption length, pointer glide).
- Captions on by default, always with a transcript. No autoplay, no loop, no sound.
- Same origin media when embedding (works with a strict CSP `media-src 'self'`).
- The recorder follows only the origin it is given; `goto` to another origin is refused. It uses a real browser: do not point it at systems you do not own.

## Embedding with captions

```html
<video controls preload="metadata" poster="orders.poster.png" width="640">
  <source src="orders.webm" type="video/webm">
  <track kind="captions" src="orders.vtt" srclang="en" label="English" default>
</video>
<details><summary>Transcript</summary><p><a href="orders.txt">Read the transcript</a></p></details>
```

Record with `--captions=none` when the page shows the `<track>` (otherwise captions appear twice); use the default `burn` for a file shared outside a page.

## Tips learned

- Wait for data: use `ready` and `expect`, never extra holds. Poster on a spinner means `ready.hidden` or `poster` is missing.
- Short clips (5 to 20 s) get watched; split a long flow. Keep files under about 1 MB: lower viewport, fewer steps, `postprocess`.
- Slow, human pacing is the default (about 14 characters a second, 2.6 s minimum); raise it with `--pace=1.3`.
- Keep the first step a `point` so the viewer sees the page before anything moves.
- If a step targets a button that only appears for some users, mark it `optional`.
- Phone: re-check selectors, menus often collapse; record `--viewport=phone` separately.
- Run `--check` in CI on every UI change; it is fast and catches drift without a video.
- Tests: `node --test skills/tutorial-video/test/*.test.mjs` (validator always; the recorder tests skip with a message when Chromium is missing).
