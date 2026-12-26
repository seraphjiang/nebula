# Design system and UI polish (M2.8)

Nebula's browser UI is a calm, dense, professional observability-tool look (think Grafana, Linear, Vercel): neutral surfaces, one indigo accent, semantic colours only where they carry meaning, tabular numerals for data, light and dark themes. Everything is built from CSS custom properties ("tokens") defined once in `packages/ui/src/styles.css` and shipped by `@nebula/ui`.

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
| Typography | `--nb-font` (system stack, no web font), `--nb-mono`, `--nb-text-xs/sm/md/lg/xl/2xl` (12, 13, 14, 16, 20, 26 px), `--nb-leading`, `--nb-leading-tight`. Numbers in tables and stat cards use `font-variant-numeric: tabular-nums` (class `nb-num` for your own) |
| Motion | `--nb-ease`, `--nb-dur-1` 120 ms, `--nb-dur-2` 200 ms. Under `prefers-reduced-motion: reduce` the durations become 0 and animations are switched off |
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
| Navigation | `Tabs`, `Breadcrumbs`, `Sidebar`, `TopBar`, `AppShell`, `CommandPalette`, `Kbd` |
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
