# Design system and design language (M2.8, X21)

Nebula's browser UI is a calm, dense, professional observability-tool look (think Grafana, Linear, Vercel): neutral surfaces, one indigo accent, semantic colours only where they carry meaning, tabular numerals for data, light and dark themes. Everything is built from CSS custom properties ("tokens") defined once in `packages/ui/src/styles.css` and shipped by `@nebula/ui`.

## Design language (X21)

The audit (`docs/UX-AUDIT.md`) and the Grafana comparison (`docs/UX-COMPARISON.md`) set the direction: calm and quiet like Linear and Vercel, as dense as Grafana where data is on screen, and fast to use from the keyboard. Principles, in priority order:

1. **Answer the first question on the first screen.** Home says what is connected, what needs attention and what to do next. An empty state always names the next step.
2. **Keyboard first, mouse welcome.** Everything is a command; the palette (Ctrl/Cmd K) reaches pages, commands with input forms, extension commands and the agent. Focus is always visible and always returns to where it was.
3. **One accent, state in dots.** Indigo marks the primary action and the current location. Status uses a 6 to 8 px dot plus text, never a loud pill. Destructive actions are quiet until confirmed.
4. **Borders, not shadows.** Surfaces are separated by 1 px hairlines and small surface steps; shadow is reserved for things that float (menus, palette, dialogs, toasts).
5. **Motion explains, never decorates.** 120 to 320 ms, ease-out; pages rise 6 px, menus scale in, progress eases. Nothing loops except spinners. Reduced motion removes all of it.
6. **Light and dark are designed separately.** Dark is not an inversion: surface steps are re-tuned (#09090b page, #111113 card, #1b1b1f muted), accent and semantic colours are re-picked for contrast on dark, borders lighten instead of darken. Both pass the same contrast table.

### Type

Font: **Inter Variable** (latin subset, SIL OFL, about 28 KB woff2, rebuilt by scripts/subset-font.sh, `shell/fonts/`, served from `/_shell/fonts/`, preloaded, `font-display: swap`), then the system stack (`ui-sans-serif, system-ui, ...`). The font is declared once in the document (`shell/shell.css`); shadow roots inherit the family name. Default OpenType features; tabular numerals are used wherever numbers align. Letter spacing is -0.003em for text and -0.025em on page titles.

| Role | Token | Size / weight | Use |
|---|---|---|---|
| Page title | `--nb-text-2xl` | 24 / 650 | one per page (`.nb-page-title`) |
| Section title | `--nb-text-sm` | 13 / 600 | Home sections, card headings (`.nb-section-title`) |
| Dialog and empty-state title | `--nb-text-md`/`lg` | 14 to 16 / 600 | |
| Body | `--nb-text-md` | 14 / 400 (13 in compact density) | forms, prose |
| Table and list text | `--nb-text-sm` | 13 / 400 to 550 | |
| Secondary and hints | `--nb-text-xs` | 12 / 400, `--nb-muted-fg` | |
| Overline and table header | `--nb-text-2xs` | 11 / 600, uppercase, 0.06 to 0.08em | nav section labels, column headers |
| Display (rare) | `--nb-text-3xl` | 32 / 650 | sign-in and onboarding hero |

### Spacing, radius, elevation

4 px grid: 4, 8, 12, 16, 20, 24, 32, 40 (`--nb-space-1..10`). Page padding 28 x 32 (20 x 16 under 860 px). Section gap 28, card padding 14 to 18, row padding by density. Radii: 4 (chips, kbd), 6 (controls), 10 (cards, tables), 14 to 16 (dialogs, palette), full (pills, dots). Elevation: level 0 flat with 1 px border (cards, tables, toolbars, stats), level 1 `--nb-shadow-1` (rare), level 2 `--nb-shadow-2` (menus, toasts), level 3 `--nb-shadow` (dialogs, palette).

### Colour roles

Neutral scale (zinc), one accent (indigo), four semantic tones. Roles, not shades, are the API: `--nb-bg` page, `--nb-card` raised surface, `--nb-sidebar`, `--nb-muted` subtle fill (inputs at rest, table header, code), `--nb-hover`, `--nb-accent` selected tint; text `--nb-fg`, `--nb-muted-fg`; lines `--nb-border` (decoration), `--nb-border-strong` (separation), `--nb-input` (control edge, 3:1). Data visualisation uses `--nb-series-1..8`, validated at 3:1 on every surface in both modes (`packages/ui/scripts/contrast.mjs`); series 1 (blue) is the default single-series colour, so a lone line never uses the brand indigo and cannot be confused with a control.

### Navigation states

Resting items use `--nb-muted-fg`; hover adds `--nb-hover`; the current page gets `--nb-accent` tint, `--nb-accent-fg` text, a 3 px indigo bar on the sidebar edge and `aria-current="page"`. Links never take the link colour inside the chrome (a lesson of the audit: an unlayered `a {}` rule beat the layered kit classes; the shell now uses `a:where(:not([class]))`).

### Motion tokens

`--nb-dur-1` 120 ms (hover, press), `--nb-dur-2` 200 ms (menus, overlays), `--nb-dur-3` 320 ms (page rise, progress). Easings: `--nb-ease` (0.2, 0, 0, 1) for entering, `--nb-ease-in` for leaving, `--nb-ease-spring` for the rare overshoot. `prefers-reduced-motion: reduce` sets all durations to 0 and removes keyframes. `.nb-stagger` gives list children a 30 ms stagger up to four, then a constant 120 ms.

### Density

Three modes on any ancestor, normally `<html data-density>`: default, `compact` (28 px controls, 13 px text, 5 px row padding; for tables and query tools), `comfortable` (38 px controls, 14 px rows). The user chooses in the theme menu or with the command `density.set`; the choice is stored in `localStorage` (`nebula.density`) and applied by `boot.js` before first paint. Custom properties inherit into every shadow root, so extensions follow without changes.

#### Observability density (X39)

Explorer, Metrics, Traces and Dashboards read their spacing from one token set, `--nb-obs-*` (`packages/ui/src/styles.css`, section "X39 observability density"): page margins, section gaps, card and panel padding, log row height and font, tile width and height, dashboard grid row and gap, table row padding, histogram height. The default is **compact** (a log row is 20 px plus its border, page margins 12 x 16 px, tiles 64 px high, grid rows 44 px); `data-density="comfortable"` restores the earlier air (30 px rows, 28 x 32 px margins, 88 px tiles). The person's setting is the existing one (Settings, Appearance and density, the theme menu, command `density.set`, remembered per user in the browser by the shell): Default is compact for these pages and Compact is about 15 percent tighter still on a mouse (Compact also tightens controls everywhere; X25.69), Comfortable is roomy. **Phones and coarse pointers always take the roomy values** (`@media (max-width: 640px), (pointer: coarse)`), so the 40 px touch target never shrinks and the wrapped phone rows stay. A page opts in with manifest `contributes.nav[].pageDensity: "dense"`; the shell then sets `data-page="dense"` on the main area (`.nb-main[data-page="dense"]` takes margins from the tokens, and publishes `--nb-dn-*` aliases that the kit's data pieces read; the same pieces on other pages keep their own spacing). No page hard-codes a value: the tokens are on `:root` only so the document's setting inherits into every shadow root. Tiles: `StatTiles` (`.nb-tiles`) lays `StatCard`s on a grid whose every cell is one size; the dashboard grid evens the height of stat panels that share a row (`evenTiles`, `extensions/dashboards/web/src/grid.tsx`) and takes its row height and gap from the tokens. Log rows (`extensions/explorer/web/src/events.tsx`, style.css): fixed grid columns (time 12ch, level 5ch, service, message) on screens wider than 640 px, monospace message, level in danger, warning or muted text colour (all pass 4.5:1 on the card in both themes) plus a left stripe for errors and warnings, up to three `name=value` chips for the other fields (full text in the tooltip, all fields in the expanded key-value block), hover and a selection ring, keys j, k, arrow up and down, Home, End, Enter or o.

### Iconography

One outline set of 24 px glyphs, 1.75 px stroke, round caps (`packages/ui/src/icons.ts`), drawn at 14 to 18 px, at 75% opacity at rest and 100% on hover or when current. Decorative by default (`aria-hidden`). Rule: an icon never carries meaning alone; it always has a text label or an accessible name.

### Components added or changed in X21

Quiet destructive button (`.nb-btn-quiet-danger`), flat inputs, uppercase table headers, empty state with a soft accent glow and a ring around the icon, sections and status dots (`.nb-section`, `.nb-dot`), menu radio marks, the command palette v2 (own entry `@nebula/ui/palette`: fuzzy match with highlighted characters, sections, recents, inline input forms generated from command schemas, "ask the agent" fallback, focus restore, combobox and listbox semantics), Home v2 (`shell/views/home.tsx`: greeting, quick actions, getting-started checklist with progress, recent pages, data source health probes, extension attention counts, apps).

### Ranked fix list (from the comparison)

Done in the foundation slice: Home, palette v2, bundled Inter and type scale, navigation states, quiet destructive actions, flat controls, density, motion tokens. Next (X21.4, owned by the data-experience polish): a shared data toolbar (range and refresh), a chart panel frame, linked pivots between logs, metrics and traces, starter queries and last-query restore, a fixed Traces filter layout, saved views.

| | Before | After |
|---|---|---|
| Sign-in | ![](screenshots/before/signin-light-desktop.webp) | ![](screenshots/signin-light-desktop.webp) |
| Shell and extension page | ![](screenshots/before/hello-light-desktop.webp) | ![](screenshots/hello-light-desktop.webp) |
| Agent panel | ![](screenshots/before/agent-approval-light-desktop.webp) | ![](screenshots/agent-approval-light-desktop.webp) |

The tokens below are the default theme. A theme is a swappable CSS file in the `nb-theme` cascade layer (the kit lives in `nb-base`), selected by config key `ui.theme` or at runtime: see `docs/THEMING.md`. Every UI action is also a command and every page describes itself for AI: see `docs/AUTOMATION.md`.

## Screenshots

All captured by `tests/ui/screens.spec.mjs` against the real binary (see "Regenerating" below). Naming: `<screen>-<light|dark>-<desktop|mobile>.webp`; desktop is 1280x800, mobile is 390x800.

| Screen | Light | Dark | Mobile (light) |
|---|---|---|---|
| Sign-in | [signin-light-desktop](screenshots/signin-light-desktop.webp) | [signin-dark-desktop](screenshots/signin-dark-desktop.webp) | [signin-light-mobile](screenshots/signin-light-mobile.webp) |
| Sign-in, wrong password | [light](screenshots/signin-error-light-desktop.webp) | [dark](screenshots/signin-error-dark-desktop.webp) | [mobile](screenshots/signin-error-light-mobile.webp) |
| First-run setup | [setup-light-desktop](screenshots/setup-light-desktop.webp) | [setup-dark-desktop](screenshots/setup-dark-desktop.webp) | [setup-light-mobile](screenshots/setup-light-mobile.webp) |
| Admin > Installed | [light](screenshots/admin-installed-light-desktop.webp) | [dark](screenshots/admin-installed-dark-desktop.webp) | [mobile](screenshots/admin-installed-light-mobile.webp), [dark mobile](screenshots/admin-installed-dark-mobile.webp) |
| Admin > Store | [light](screenshots/admin-store-light-desktop.webp) | [dark](screenshots/admin-store-dark-desktop.webp) | [mobile](screenshots/admin-store-light-mobile.webp) |
| Admin > Revocations | [light](screenshots/admin-revocations-light-desktop.webp) | [dark](screenshots/admin-revocations-dark-desktop.webp) | [mobile](screenshots/admin-revocations-light-mobile.webp) |
| Admin > Audit log | [light](screenshots/admin-audit-light-desktop.webp) | [dark](screenshots/admin-audit-dark-desktop.webp) | [mobile](screenshots/admin-audit-light-mobile.webp) |
| Admin > Settings | [light](screenshots/admin-settings-light-desktop.webp) | [dark](screenshots/admin-settings-dark-desktop.webp) | [mobile](screenshots/admin-settings-light-mobile.webp) |
| My extensions | [light](screenshots/my-extensions-light-desktop.webp) | [dark](screenshots/my-extensions-dark-desktop.webp) | [mobile](screenshots/my-extensions-light-mobile.webp) |
| Sample extension (hello) | [light](screenshots/hello-light-desktop.webp) | [dark](screenshots/hello-dark-desktop.webp) | [mobile](screenshots/hello-light-mobile.webp) |
| Agent panel with an approval | [light](screenshots/agent-approval-light-desktop.webp) | [dark](screenshots/agent-approval-dark-desktop.webp) | [mobile](screenshots/agent-approval-light-mobile.webp), [dark mobile](screenshots/agent-approval-dark-mobile.webp) |
| Command palette | [light](screenshots/palette-light-desktop.webp) | [dark](screenshots/palette-dark-desktop.webp) | [mobile](screenshots/palette-light-mobile.webp) |
| Page not found | [light](screenshots/not-found-light-desktop.webp) | [dark](screenshots/not-found-dark-desktop.webp) | [mobile](screenshots/not-found-light-mobile.webp) |

The hello extension's red heading and lime paragraphs are not a design bug: its stylesheet is the CSS-isolation sentinel of the e2e suite (it must not leak into the shell, and it does not).

## Tokens

Defined in the `@tokens-start` / `@tokens-end` block of `packages/ui/src/styles.css`, on `:root, :host, .nb-root`. The dark values live under `[data-theme="dark"]` and, for "follow the OS", under `@media (prefers-color-scheme: dark)` for elements without `data-theme`. Custom properties inherit through shadow roots, so an extension that does not adopt the kit's stylesheet still gets the shell's theme by writing `var(--nb-fg)`.

| Group | Tokens |
|---|---|
| Surfaces | `--nb-bg` (page), `--nb-card` (raised), `--nb-sidebar`, `--nb-muted` (subtle fill), `--nb-hover` |
| Text | `--nb-fg`, `--nb-muted-fg`, `--nb-link` |
| Lines | `--nb-border`, `--nb-border-strong`, `--nb-input` (form control edge, 3:1 against the surface) |
| Accent (one) | `--nb-primary`, `--nb-primary-hover`, `--nb-primary-fg`, `--nb-accent` (selected tint), `--nb-accent-fg`, `--nb-ring` (focus) |
| Semantic | for `success`, `warning`, `danger`, `info`: `--nb-<tone>` (text/icon), `--nb-<tone>-bg` (tint), `--nb-<tone>-border`; plus `--nb-danger-solid` / `--nb-danger-fg` for the danger button |
| Spacing | `--nb-space-1..10` on a 4px grid (4, 8, 12, 16, 20, 24, 32, 40) |
| Radius | `--nb-radius-sm` 4, `--nb-radius` 6, `--nb-radius-lg` 10, `--nb-radius-xl` 14, `--nb-radius-full` |
| Elevation | `--nb-shadow-1` (cards), `--nb-shadow-2` (menus, toasts), `--nb-shadow` (dialogs, palette) |
| Typography | `--nb-font` (Inter Variable, then the system stack), `--nb-mono`, `--nb-text-2xs/xs/sm/md/lg/xl/2xl/3xl` (11, 12, 13, 14, 16, 20, 24, 32 px), `--nb-leading`, `--nb-leading-tight`. Numbers in tables and stat cards use `font-variant-numeric: tabular-nums` (class `nb-num` for your own) |
| Motion | `--nb-ease`, `--nb-ease-in`, `--nb-ease-spring`, `--nb-dur-1` 120 ms, `--nb-dur-2` 200 ms, `--nb-dur-3` 320 ms. Under `prefers-reduced-motion: reduce` the durations become 0 and animations are switched off |
| Density | `--nb-control-h`, `--nb-control-h-sm/-lg`, `--nb-row-pad`. Put `data-density="compact"` or `"comfortable"` on any ancestor (or `<Root density="compact">`); default is in between |
| Layout | `--nb-topbar-h`, `--nb-sidebar-w`, `--nb-rail-w` (collapsed navigation), `--nb-splitter-w` (hit area of a split bar) |

Focus: every interactive element shows a 2px `--nb-ring` outline with 2px offset on keyboard focus (`:focus-visible`), and text fields add a soft halo.

### Contrast is checked, not eyeballed

`packages/ui/scripts/contrast.mjs` reads the token block and computes WCAG ratios for every pair the stylesheet uses (body, secondary and link text on each surface; button labels; badge and alert text on its tint; the input edge and focus ring at the 3:1 non-text level) in light and dark, and checks that the OS-dark block equals the explicit dark block. 111 pairs, all pass AA. Run `node packages/ui/scripts/contrast.mjs` for the table; `packages/ui/test/contrast.spec.ts` runs it in `npm test` (and proves it can fail). Changing a colour that breaks a pair fails the test. The Playwright suite adds axe (which measures real rendered contrast) for every screen in both themes: `tests/ui/design.spec.mjs`.

## Using it

```tsx
import { Button, Card, Badge, PageHeader, EmptyState, Alert, Switch, Icon, StatCard, Toolbar, FormField, Input } from "@nebula/ui";
```

From an extension, `mount(shadowRoot, host, vnode)` adopts the stylesheet into your shadow root and follows the shell's theme (`Root` watches `<html data-theme>`). Without the kit, use the tokens directly: `color: var(--nb-fg); background: var(--nb-card); border: 1px solid var(--nb-border)`.

| Area | Components |
|---|---|
| Actions | `Button` (variants `primary secondary outline ghost danger`, sizes `sm md lg`, `loading`, `block`), `IconButton` |
| Forms | `Input`, `Select`, `Switch`, `FormField` (label, hint, error around any control) |
| Navigation | `Tabs`, `Breadcrumbs`, `Sidebar`, `TopBar`, `AppShell`, `Kbd`; `CommandPalette` lives in the separate entry `@nebula/ui/palette` |
| Structure | `PageHeader`, `Card` (title, actions, footer), `Panel`, `Toolbar`, `ToolbarSeparator`, `StatCard` |
| Data | `Table`, `DataTable`, `Badge` (tones `neutral primary success warning danger info`, `dot`), `Avatar` |
| Feedback | `Alert`, `ToastProvider`/`useToast`, `Tooltip`, `Dialog`, `Spinner`, `Skeleton`, `EmptyState` |
| AI | `ChatPanel`, `StreamingText`, `ToolCallCard`, `ApprovalPrompt`, `Citation` |
| Icons | `Icon` (Preact) and `iconEl` (plain DOM) draw from `ICONS`, about 45 inline SVG paths in `icons.ts`; no icon font, no network. Decorative by default (`aria-hidden`); pass `label` to make one meaningful |

Existing exports and props are unchanged; everything above `Button`'s `loading`/`block`, `Badge`'s `info`/`dot`, `Card`'s `footer` and `Root`'s `density` is additive.

## The shell

The chrome (sidebar, top bar, theme menu, toasts) is plain DOM in `shell/app.ts` so the first paint stays small; it uses the same `.nb-` classes as the Preact components, because the build writes `shell.css` as the kit's stylesheet followed by `shell/shell.css`. Screens (Home, 404, sign-in, Admin, My extensions) are Preact views in shadow roots that adopt the same sheet. Extensions are in their own shadow roots and receive tokens through inheritance only: the shell never injects component CSS into them (tested in `tests/ui/design.spec.mjs`).

- **Sidebar**: brand mark, workspace (tenant), Home, sections (Apps, Account, Administration) with icons, user card with Sign out at the bottom. An extension's nav entry may set `icon` (a name from `ICONS`) and `section`.
- **Top bar**: breadcrumb (derived from the nav entry; "Admin: Extensions" reads Admin > Extensions), command palette hint (Ctrl/Cmd K), agent panel toggle, theme menu. The palette and agent buttons appear once the lazily loaded agent module reports in (bus topics `core.agent.state`, `core.agent.toggle`, `core.palette.open`).
- **Theme**: System, Light or Dark from the top bar menu. The choice is stored in `localStorage` (`nebula.theme`; absent means System), applied before first paint by `boot.js`, and written to `<html data-theme>`. Views and the agent panel follow it live.
- **Narrow screens** (under 860 px): the sidebar becomes a drawer opened from the top bar (Escape or the scrim closes it), the palette hint collapses to an icon, only the last breadcrumb shows, tables scroll inside their frame, and the agent panel takes the full width.
- **States**: skeletons while a page or list loads, empty states with an icon and a next step, an alert on errors, a branded 404, a "Nebula could not start" card with Try again when boot fails.
- **Sign-in / setup**: centred card with the brand mark, field errors under each field, an alert for server errors, a "single sign-on" button next to the password form when OIDC is enabled.

## Regenerating screenshots

```
NEBULA_SHOTS=/tmp/shots npm run test:ui:e2e -- tests/ui/screens.spec.mjs     # all screens x light/dark x desktop/mobile
NEBULA_SHOTS=/tmp/shots NEBULA_SHOTS_ONLY=signin,palette npm run test:ui:e2e -- tests/ui/screens.spec.mjs
```

The spec is skipped unless `NEBULA_SHOTS` is set. The sign-in and setup pages are shown by faking `/auth/status` (the harness server has no identity module), the agent panel by faking the agent gateway with a scripted event stream. Convert with Pillow (`Image.save(..., "WEBP", quality=82)`); the committed set is about 770 KB.

## Budgets

| Budget | Before | Now | Limit |
|---|---|---|---|
| `@nebula/ui` `dist/index.js` (gzip) | 10.0 KB limit | 16.6 KB | 17 KB |
| `@nebula/ui` `dist/ui.css` (gzip) | 3.0 KB limit | 7.4 KB | 8 KB |
| Shell initial load of the app | 7 KB limit | 10.5 KB | 12 KB |
| Shell initial load of sign-in | 19 KB limit | 26.8 KB | 28 KB |
| Shell lazy screens | 22 KB limit | 29.1 KB | 31 KB |
| Whole shell (all files, includes the 7.9 KB `shell.css`) | 44 KB limit | 61.7 KB | 66 KB |

The growth buys two themes, about 45 components and a real chrome; the biggest single cost is the stylesheet, embedded once as text for shadow roots and once as `shell.css` for the light DOM.

## Data pages (X21.4)

`@nebula/ui/data` holds the shared data-page parts: `DataToolbar`, `RangePicker` (presets plus a custom range), `Segmented`, `ChartPanel`, `Workbench` (split layout, resizable sidebar), `ErrorState` (retry), `Chips`, `KeyHint`. Tokens only, both themes, usable at 390 px. Budget: `dist/data.js` 10 KB gzip. Tabs have a `pill` variant for Settings.

### Choices, row menus and status (X22)

`Checkbox` and `Radio` (main entry) are drawn by the kit with a label and an optional one-line description; native browser controls are not used in pages. `RowMenu` and `StatusDot` (data entry) are the quiet way to show row actions and health: a `...` menu with the destructive item last (it opens a confirm dialog), and a 7 px dot with words instead of a pill on every row. Dashboards (card grid, empty state with a starter), Search (grouped result rows, example searches), Sample data (four numbered steps with a sticky action bar and a success state) and Data sources (health from the server record, single Test action) are built this way.
