# Theming

Look and feel is a replaceable layer. A theme is one CSS file; changing or adding one never touches JavaScript, tests of behaviour or the server. Two themes ship: `nebula` (the kit's own tokens, the default) and `paper` (warm neutrals, teal accent, rounder corners, serif type, a skin rule or two).

## How it is wired

| Piece | Where |
|---|---|
| Kit stylesheet (tokens and every `.nb-` component), in cascade layer `nb-base` | `packages/ui/src/styles.css` |
| A theme, in cascade layer `nb-theme` (declared after `nb-base`, so a theme wins whatever the selector specificity or load order) | `shell/theme/<id>.css` |
| Loader: fetches `/_shell/themes/<id>.css`, applies it, remembers the user's choice | `shell/theme/manager.ts` |
| Default theme per tenant | config key `ui.theme` (see `docs/CONFIG.md`), delivered in `/v1/boot` as `ui.theme` |
| Runtime switch | `window.nebula.theme.set(name)` and the command `theme.set` |

The manager holds one constructable stylesheet. It is adopted by the document and, through `adoptStyles()` in `@nebula/ui`, by every shadow root that uses the kit (built-in screens, the agent panel and an extension's own copy of the kit). A swap is a single `replaceSync()` on that sheet, so everything changes together without a reload. Extensions that only use `var(--nb-*)` inherit the tokens from `<html>` as before. `<html data-nebula-theme="<id>">` names the active theme for CSS and tests.

Order of choice at boot: the user's own earlier choice (`localStorage` key `nebula.skin.<tenant id>`, so it never leaks between workspaces), else the tenant's `ui.theme`, else `nebula`. This is intentional: a user who picked a theme keeps it when an admin changes the default; to roll a theme out to everyone, say so in the change note or clear the stored choice. Unknown names fall back to `nebula`; a theme that fails to load never blocks the shell. Light, dark and "follow the OS" stay a separate choice (`theme.mode`, `data-theme`), and every theme provides all three.

## Create a theme

1. Copy `shell/theme/paper.css` to `shell/theme/<id>.css` (lowercase letters, digits, dashes). The first comment must read `/* @theme <id> "Label" */`; the build refuses a file whose id does not match its name.
2. Keep the structure: `@layer nb-base, nb-theme;` then `@layer nb-theme { ... }` containing the `@tokens-start` / `@tokens-end` block with three parts: light (`:root, :host, .nb-root`), dark (`[data-theme="dark"]`) and OS-dark (`@media (prefers-color-scheme: dark)`, values identical to dark).
3. Define every token listed in `docs/DESIGN.md` (X21 added `--nb-text-2xs`, `--nb-text-3xl`, `--nb-ease-in`, `--nb-ease-spring`, `--nb-dur-3`; the bundled font family is `"Inter Variable"` at the front of `--nb-font`, a theme may replace it) (surfaces, text, lines, accent, semantic tones, spacing, radius, elevation, typography, motion, density, layout). Optionally add a skin after the token block (component rules, still inside `@layer nb-theme`).
4. Run `node --test tests/unit/theme.test.mjs`. It fails when a token is missing, when a colour pair drops below WCAG AA (the same 159 pairs the kit checks, chart series colours included at 3:1: `packages/ui/scripts/contrast.mjs`), when light, dark and OS-dark drift apart, when the file uses `@import`, `url()` or scripts, or when shell code names a theme.
5. Build (`npm run build:shell`). The theme appears in `window.nebula.theme.list()` and in the `theme.set` command's schema; select it with `ui.theme: <id>` or per tenant through `PATCH /v1/config`.

Do: keep tokens as the only place colours live; put layout tweaks in the skin. Do not: add JavaScript, fetch fonts or images (the CSP allows only same-origin and `data:`), or restyle extension internals.

## Tests

- `tests/unit/theme.test.mjs`: the contract above, including a proof that it can fail, and that the build ships and lists each file.
- `tests/ui/automation.spec.mjs` (themes): swaps `paper` at runtime and checks the chrome and a shadow-DOM view changed, light and dark both work, the set of JavaScript files loaded is identical before and after, the choice survives a reload, an unknown name is refused, and `ui.theme` in a config file selects the boot theme.
