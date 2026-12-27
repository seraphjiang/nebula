# tutorial-video

A reusable Agent Skill (see `SKILL.md`) and a small toolkit that turns a JSON "tour" into a captioned tutorial video of any web app: a dot that glides to each click target with a ripple on the click, subtitles timed to reading speed, WebVTT captions, a transcript, story JSON with timestamps and an optional poster frame. It grew out of how Nebula builds its help videos, and has no Nebula dependency.

## Dependencies

- Node.js 20+ (tested with 22)
- `playwright` (1.66.1 or newer) in the project that runs it: `npm install --save-dev playwright@1.66.1`
- Chromium for Playwright: `npx playwright install chromium` (about 430 MB, plus 290 MB headless shell; on Linux `--with-deps` or the shared libraries libnss3, libatk1.0-0, libgbm1, libasound2)
- Headless: no display server required
- Optional: ffmpeg (4.x or newer; the `subtitles` filter needs libass) for `scripts/postprocess.mjs`: `sudo apt-get install -y ffmpeg`, `brew install ffmpeg`, `winget install ffmpeg`
- Optional: a font for non-Latin captions, for example `sudo apt-get install -y fonts-noto-cjk`
- No other npm packages

## Quick start

```sh
npm install --save-dev playwright@1.66.1 && npx playwright install chromium
node scripts/validate.mjs examples/demo/demo.tour.json
node scripts/record.mjs examples/demo/demo.tour.json --serve=examples/demo --out=out      # records the bundled demo page
node scripts/record.mjs my.tour.json --url=http://localhost:3000 --out=media --scheme=dark --viewport=phone
node scripts/record.mjs my.tour.json --url=http://localhost:3000 --check                  # CI: no video, fails on drift
node scripts/postprocess.mjs out/demo.webm --budget-kb=800 --mp4                          # optional, needs ffmpeg
node --test test/*.test.mjs                                                               # the skill's own tests
```

## Files

| Path | What |
|---|---|
| `SKILL.md` | the instructions an agent follows (dependencies, steps, format, rules, tips) |
| `tour.schema.json` | JSON Schema of the format (documentation; `scripts/lib/tour.mjs` is the authority) |
| `scripts/validate.mjs`, `scripts/lib/tour.mjs` | validator with rule codes TV001 to TV021, reading-time model, VTT, transcript and story builders |
| `scripts/record.mjs`, `scripts/lib/record.mjs`, `scripts/lib/overlay.mjs` | the recorder and the in-page overlay (pointer, ripple, caption bar, redaction) |
| `scripts/postprocess.mjs` | ffmpeg stage: compress to a size budget, mp4, burned subtitles, thumbnail; prints the install command when ffmpeg is absent |
| `examples/demo/` | a tiny local page and `demo.tour.json` that records end to end with no network |
| `test/` | `node --test`; recorder tests skip with a message when Chromium is not installed |

## How it works

1. `validate`: strict JSON (unknown keys, unsafe selectors, secret-looking text and bad ids are errors), warnings for clips over 90 s or a click with no expected result.
2. `record`: launches headless Chromium with `recordVideo`, injects the overlay in a closed shadow root (so page CSS cannot restyle it; it keeps its state in `sessionStorage` to survive full navigations), opens `start`, waits for `ready`, then per step shows the caption, glides the real mouse to the target (so hover states show), acts, waits for `expect`, and stays for max(`hold`, reading time of the caption).
3. Writes into a scratch directory first and moves the files into `--out` only when every file is complete and non-empty.

## Style (the theme object)

Defaults are in `DEFAULT_THEME` (`scripts/lib/tour.mjs`). Override per tour (`"theme": {...}`) or for a whole house style (`--theme=theme.json`):

```json
{ "cursor": "arrow", "dotColor": "#e11d48", "dotSize": 26, "glideMs": 700,
  "captionBackground": "rgba(15,23,42,.85)", "captionPosition": "bottom", "safeAreaPct": 8, "fontSize": 28 }
```

## Adapting selectors

Selectors are Playwright selectors against the live page. Prefer `data-testid`, `role=button[name="Save"]` or `text=` over generated class names. When the UI changes, `--check` names the failing step; fix its `target` or `expect`, run `--check` again, then record.

## Accessibility and embedding

Captions are on by default (burned in, and as `.vtt`), a transcript is written next to every video, there is no sound, autoplay or loop, and the reduced-motion media query turns the ripple and glide off. Embed with `<video controls preload="metadata" poster=...>` plus `<track kind="captions" default>` and a link to the transcript (example in `SKILL.md`), and record with `--captions=none` when the page shows the track. Serve the files from the same origin as the page.

## Security

Secrets never belong in a tour: use `--storage-state` or `TUTORIAL_USER` and `TUTORIAL_PASSWORD` with the selectors in `login`; the sign-in is not recorded. The recorder refuses to type into password fields, follows only the origin it was given, and `redact` blurs elements in the video and poster. The static server (`--serve`) binds to 127.0.0.1 and cannot read outside its directory.
