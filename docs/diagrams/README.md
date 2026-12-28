# Architecture diagrams

Seven diagrams for the project README, generated with [Archify](https://github.com/tt-a1i/archify) 3.5 (Apache-2.0, an Agent Skill that renders typed JSON into interactive diagrams). The JSON files in `src/` are the source of truth; the `.html` files (single-file interactive viewer with light and dark themes) and `img/*.svg`, `img/*-light.png` are generated from them. Edit the JSON, never the outputs.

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
