# Architecture diagrams

Seven diagrams for the project README, generated with [Archify](https://github.com/tt-a1i/archify) 3.5 (Apache-2.0, an Agent Skill that renders typed JSON into interactive diagrams). The JSON files in `src/` are the source of truth; the `.html` files (single-file interactive viewer with light and dark themes) and `img/*.svg`, `img/*-light.png` and the animated `img/*.webp` are generated from them. Edit the JSON, never the outputs.

| File | Type | Shows |
|---|---|---|
| `01-system` | architecture | shell, core server, stores, extension host, datasources, agent gateway, sandbox origin |
| `02-dataflow-query` | sequence | a query from the UI through authn, authz, router, connector and back |
| `03-dataflow-install` | workflow | extension install, verification, scan, approval and enable |
| `04-interfaces` | architecture | public interfaces and their dependencies |
| `05-security` | architecture | trust boundaries and security interfaces |
| `06-microfrontend` | architecture | shell boot, import map, closed roots, slots |
| `07-extension-framework` | architecture | authoring, sources, admission, lifecycle, runtimes |

## Rebuild

Archify is untrusted third-party code: clone it into its own empty directory outside this repository, read its `SKILL.md` and the scripts you run, and install with `npm ci --ignore-scripts` there. Run it from a scratch directory with paths as arguments (never from inside the Archify directory). A Chromium is needed for the browser check and the SVG export (`ARCHIFY_CHROME=/path/to/chrome`).

```
node <archify>/bin/archify.mjs finalize architecture src/01-system.json out/01-system.html --quality showcase --json
node <archify>/bin/archify.mjs export-svg architecture src/01-system.json out/img/01-system --theme both
```

Use the type that matches the file (`sequence`, `workflow`, `architecture`). `finalize` runs validation, layout checks and a real-browser check; `export-svg` writes the `-light` and `-dark` SVGs. The PNG fallback is a headless Chromium screenshot of the light SVG at its `viewBox` size. Keep every label free of hostnames, home paths, account ids and names: `tests/unit/diagrams.test.mjs` checks this and that each JSON source is structurally valid and each README image exists.

The generated HTML and SVG embed Archify's viewer code and the JetBrains Mono font (SIL OFL); see `NOTICE`.

## Live by default

1. Archify 3.5 starts a viewer in Still motion. After `finalize`, run `node scripts/diagrams-live.mjs`: it patches the two viewer lines so the page starts Live (a reader who pauses keeps the pause, stored as `still`). It is idempotent and throws if Archify changed the code, and `tests/unit/diagrams.test.mjs` fails when a page is not live.
2. Re-record the README animations with `node scripts/record-diagrams.mjs [--only 01-system] [--scheme light|dark|both] [--out dir]`. It opens each page in headless Chromium (1280x720, presentation stage, Live motion), records 12 s after a 2.5 s warm-up and encodes a looping animated WebP at 1000 px width and 10 fps (quality lowered automatically until it is under 1.5 MB; currently 340-650 KB each). Dependencies, none installed by the script: `playwright` with its Chromium (`npx playwright install chromium`) and `ffmpeg` built with libwebp (`ffmpeg -encoders | grep libwebp_anim`). The pages are local static files, so no application data can appear in a recording; look at a frame or two anyway.
3. The README uses `<picture>`: reduced-motion readers get the static SVG, dark readers the dark WebP. GitHub strips `<video>` and `<iframe>`, hence animated images.

## Live page on GitHub Pages

`scripts/ci/site.mjs --diagrams docs/diagrams` (run by the `pages` job in `ci.yml` and the publish job in `perf.yml`, so neither deploy drops it) copies the seven HTML files into the site and generates `diagrams/index.html`, which embeds each in an iframe (title, full screen link, light and dark, phone width). Published at `https://seraphjiang.github.io/nebula/diagrams/`; the README links it first. Pages must be enabled on the repository with source "GitHub Actions".

The seven HTML files are about 870 KB each because each embeds Archify's viewer and font. They are not deduplicated: Archify emits self-contained files and the viewer code is inlined and parameterised by the diagram, so a shared asset would mean forking the generator.
