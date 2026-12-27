# UX audit (X21.1)

Method: the real binary with eight first-party extensions and fake data sources (`node scripts/ux-shots.mjs <dir>`), every screen in light and dark at 1440, 1024 and 390 px wide, viewed one by one. 144 screenshots were taken; the committed set (`docs/ux/before/`, WebP) is 1440 light, 1440 dark and 390 light. The same screens in a local open-source Grafana are in `docs/ux/compare/` and discussed in `docs/UX-COMPARISON.md`. Findings are ranked by impact on the first minute of use.

Verdict: the foundation (tokens, theming, a11y, automation) is sound and the chrome is tidy, but the product reads as a proof of concept. It is a set of correct components, not a designed product. Nothing is ugly; nothing is memorable or fast to use either.

## Ranked critique

| # | Impact | Finding | Where | Evidence |
|---|---|---|---|---|
| 1 | Critical | **Home is a link grid.** Eleven identical tiles with a route in monospace (`/explorer`), no hierarchy, no recent items, no data source or extension health, no first-run guidance. A user with no data sources sees the same page as one with ten. The empty workspace shows four admin tiles and a keyboard tip. | Home | `before/home-light-1440`, `home-empty-dark-1440` |
| 2 | Critical | **No visible path from "empty" to "first result".** Nothing says "connect a data source, then open Explorer". Speed to first useful result is the main product metric (Grafana's home has the same flaw, but its Explore auto-runs and Datadog and Honeycomb start on data). | Home, Explorer, Metrics, Traces | `explorer-light-1440`, `metrics-light-1440` |
| 3 | High | **The command palette lists only "Go to X" rows** (hint is a monospace route), is clipped at a fixed 340 px, has no sections, no recent items, no fuzzy match (substring only), no shortcuts and cannot run a command that needs input. Commands registered by extensions are one flat list with the extension id as a hint. Linear and Vercel make this the primary way to move. | Palette | `palette-light-1440` |
| 4 | High | **Typography falls back to a default system face.** The stack is `ui-sans-serif, system-ui, ...`; on a Linux or CI box without those, text renders in DejaVu Sans: wide, heavy, uneven. Every screenshot looks cheaper than it is, and visual baselines differ per machine. Headings are 26 px bold with no scale step between 16 and 20, so pages have two levels of hierarchy. | everywhere | any screenshot |
| 5 | High | **Navigation reads as a list of links.** All sidebar items are indigo (link colour) in light mode, not just the active one, so there is no "you are here". Section labels are tiny uppercase, the tenant is an input-looking box that does nothing, and the active row has the same tint as every hover. Items "Admin: Extensions" and "Settings" repeat the same page twice. | Sidebar | `home-light-1440` |
| 6 | High | **Form controls are heavy and inconsistent.** Inputs use a 3:1 mid-grey edge plus a drop shadow, selects and buttons mix heights (34 px controls beside 28 px "Apply"), labels sometimes above, sometimes beside, "Name" fields have a different border than the selects next to them (Explorer saved queries). A toolbar of five fields wraps without alignment; Traces filters wrap into a staircase. | Explorer, Metrics, Traces | `explorer-light-1440`, `traces-dark-1440` |
| 7 | High | **Destructive actions shout.** Every row in the extensions table carries a solid red Uninstall; the eye goes to the least frequent action. Primary Run buttons and tabs share the same indigo. | Admin/Extensions | `admin-installed-light-1440` |
| 8 | Medium | **Tables lack craft.** Header is a flat grey bar with sentence-case 12 px text, rows are 63 px tall because of a second line, no zebra or hover affordance beyond a faint fill, no column alignment of numbers, no sticky header in the page, status pills duplicate the row meaning ("Unsigned" next to every name, "Active" in every row). | Admin, Explorer | `admin-installed-light-1440` |
| 9 | Medium | **Charts and results float with no frame.** Explorer's histogram is a blue block in white space, Metrics' chart has no card, legend and hint text trail underneath; side panels (Saved queries) hang beside the chart with controls at default size. Dark-mode series colours are good; light-mode ones are fine; the structure around them is not. | Explorer, Metrics | `explorer-results-light-1440`, `metrics-results-dark-1440` |
| 10 | Medium | **Empty and error states are generic.** One icon, one sentence, one dashed box. No next-step action (open a data source, load example data), no keyboard hint, no retry on a failed query; errors appear as plain red text. | all | `explorer-error-light-1440`, `admin-empty-light-1440` |
| 11 | Medium | **Density is one setting.** The tokens exist (compact and comfortable) but nothing exposes them. Observability users want compact tables; first-time users want air. | all | n/a |
| 12 | Medium | **Top bar carries little.** A breadcrumb that repeats the page title two lines below, a search box, a sparkle button and a theme toggle. No workspace switcher, no user menu, no help, no time or refresh affordance where a data page needs it. | Top bar | any |
| 13 | Medium | **Agent panel is a blank column.** Context chips at the top are raw ids (`nebula.trace: trace_state`), the empty state is generic, and maximised it is a single very wide column with a tiny composer. | Agent | `agent-max-light-1440` |
| 14 | Low | **Motion is incidental.** Hover fades exist, but panel open/close, route change, tab switch, list entry, palette open have no purposeful motion; a route change shows a bare skeleton. | all | n/a |
| 15 | Low | **Mobile (390) is functional, not designed.** The drawer works; pages stack but toolbars become long vertical forms, home tiles are full-width rows, tables scroll sideways with no cue. | all at 390 | `home-light-390` |
| 16 | Low | **Iconography is consistent but thin.** One outline set, good. Some meanings are weak (Metrics and Dashboards share the "layers" icon; Search and Explorer both use a magnifier). | Sidebar | `home-light-1440` |

## What is already good (keep)

Token architecture and the theme layer; axe-clean pages; tabular numerals; a single accent; skeletons; keyboard-reachable chrome; the 4 px spacing grid; dark mode values that are designed rather than inverted (surface steps are right; text contrast is checked).

## Benchmarks: what they do that we do not

- **Linear**: one typeface used at four sizes with strict weights; a ruthless neutral palette where colour marks state only; everything is a command (`Cmd+K`, plus single-key shortcuts shown inline); lists are dense rows with hover actions; animations under 150 ms that reinforce position (panel slides, menu scale-in).
- **Vercel**: wide breathing room, 1 px borders instead of shadows, one primary action per page, status as small dots rather than pills, a project overview that answers "is it healthy" at a glance, and a first-run checklist.
- **Grafana**: time range and refresh always in the same place on data pages, a query editor with a builder/code toggle and an inspector, panels as the unit of composition, a left nav that is grouped by task not by extension. Weaknesses we should avoid: a heavy home page full of marketing, many chrome rows before content.
- **Datadog**: a faceted left rail that filters, tabular data with column chooser and density, linked pivots (log to trace to metric), side panels that keep context.
- **Honeycomb**: query first, results as one coherent canvas (chart over table), "BubbleUp" style guided exploration, query history as a first-class list.

Details and side-by-side screenshots: `docs/UX-COMPARISON.md`. Target design language and the fix list: `docs/DESIGN.md`.

## Before and after

Foundation slice (X21.2 and X21.3). `docs/ux/after/` has 1440 light, 1440 dark and 390 light for every scene; regenerate with `node scripts/ux-shots.mjs <dir>`. Traces, Explorer and Metrics internals are deliberately unchanged: the follow-up data-experience polish owns them (the Traces filter form is still a staircase, finding 6).

| Screen | Before | After | What changed |
|---|---|---|---|
| Home | ![](ux/before/home-light-1440.webp) | ![](ux/after/home-light-1440.webp) | Greeting, quick actions, getting-started checklist, recent pages, data source health, extension attention, apps |
| Home, dark | ![](ux/before/home-dark-1440.webp) | ![](ux/after/home-dark-1440.webp) | Same as light |
| Home, fresh workspace | ![](ux/before/home-empty-dark-1440.webp) | ![](ux/after/home-empty-dark-1440.webp) | Checklist and an empty state with a Connect action |
| Home, 390 px | ![](ux/before/home-light-390.webp) | ![](ux/after/home-light-390.webp) | Stacked sections, buttons wrap under step text |
| Command palette | ![](ux/before/palette-typed-light-1440.webp) | ![](ux/after/palette-typed-light-1440.webp) | Fuzzy match with highlights, sections, schema commands with input forms, agent fallback |
| Admin, Extensions | ![](ux/before/admin-installed-light-1440.webp) | ![](ux/after/admin-installed-light-1440.webp) | Quiet destructive action, neutral nav with a current-page bar, Inter |
| Explorer | ![](ux/before/explorer-light-1440.webp) | ![](ux/after/explorer-light-1440.webp) | Inter, flat inputs, same layout (data polish is X21.4) |
| Agent maximised | ![](ux/before/agent-max-dark-1440.webp) | ![](ux/after/agent-max-dark-1440.webp) | Navigation states and type; panel redesign is next |
| Sign-in | ![](ux/before/signin-light-1440.webp) | ![](ux/after/signin-light-1440.webp) | Type and control polish |

## Status of the findings after the foundation slice

| # | Status |
|---|---|
| 1 Home | done (Home v2) |
| 2 First result path | done (starter chips in Explorer, Metrics and Traces) |
| 3 Palette | done (palette v2, `@nebula/ui/palette`) |
| 4 Typography | done (bundled Inter, five-step scale) |
| 5 Navigation | done (neutral resting, current bar; root cause was an unlayered `a {}` rule) |
| 6 Form controls | done (data toolbar in Explorer, Metrics, Traces) |
| 7 Destructive actions | done in Admin; apply the `nb-btn-quiet-danger` class elsewhere |
| 8 Tables | partly: uppercase headers, 13 px text, compact density; status pills unchanged |
| 9 Charts framing | done (`ChartPanel`) |
| 10 Empty and error states | done (`ErrorState` with retry, empty states with actions) |
| 11 Density | done (default, compact, comfortable; menu and `density.set`) |
| 12 Top bar | partly: search field restyled; workspace and user menu pending |
| 13 Agent panel | pending |
| 14 Motion | done for pages, menus, palette, progress; reduced motion honoured |
| 15 Mobile | partly: Home, chrome and the data pages verified at 390 with overflow tests |
| 16 Icons | pending (distinct glyphs for Metrics and Dashboards) |

## Data experiences (X21.4)

`docs/ux/after2/` has 1440 light, 1440 dark and 390 light for Explorer, Metrics, Traces, trace detail, Settings, Admin and sign-in. Regenerate with `node scripts/ux-shots.mjs <dir>`. The shared pieces live in `@nebula/ui/data` (data toolbar, segmented range picker with presets and a custom range, chart panel, split workbench with a resizable sidebar, error state with retry, chips, key hints).

| Screen | Before | After | What changed |
|---|---|---|---|
| Explorer | ![](ux/after/explorer-light-1440.webp) | ![](ux/after2/explorer-results-light-1440.webp) | One toolbar row, fields and saved queries beside the results, wide histogram with gridlines, starter chips, Ctrl/Cmd+Enter |
| Explorer, dark | ![](ux/after/explorer-dark-1440.webp) | ![](ux/after2/explorer-results-dark-1440.webp) | Same in dark |
| Explorer, 390 px | ![](ux/after/explorer-light-390.webp) | ![](ux/after2/explorer-results-light-390.webp) | Sidebar stacks under the results, no horizontal overflow |
| Metrics | ![](ux/after/metrics-light-1440.webp) | ![](ux/after2/metrics-results-light-1440.webp) | Toolbar in two rows, chart panel with unit, reset zoom and service links to Traces |
| Traces | ![](ux/after/traces-light-1440.webp) | ![](ux/after2/traces-results-light-1440.webp) | Filter staircase replaced by a toolbar plus a filter grid, quick filters, Metrics pivots |
| Trace detail | n/a | ![](ux/after2/trace-detail-light-1440.webp) | Header with services, pivots to Metrics |
| Settings | n/a | ![](ux/after2/settings-light-1440.webp) | Pill tabs |
| Admin, Extensions | ![](ux/after/admin-installed-light-1440.webp) | ![](ux/after2/admin-installed-light-1440.webp) | Filter bar with counts, quiet signed state |
| Admin, Store | n/a | ![](ux/after2/admin-store-light-1440.webp) | One search row |
| Sign-in | ![](ux/after/signin-light-1440.webp) | ![](ux/after2/signin-light-1440.webp) | Larger card, focus on Username |

Links between the pages: a trace id opens Trace, a service opens Metrics (and back to Traces). Pivots made inside the app run once (a one-shot mark in sessionStorage, `extensions/_shared/src/links.ts`); a pasted link only fills the form.

Not done: restoring the last query, a password reveal on sign-in. Dashboards and Search still use the older shared `TimeRangePicker`.

## Critique round (X21.7c): mobile, tables, trace page, Settings

Answers to `docs/UX-CRITIQUE.md` for Explorer, Metrics, Traces, Settings and Admin. Screenshots: `docs/ux/after3/` (1440 light and dark, 390 light and dark).

| Critique item | Before | After | What changed |
|---|---|---|---|
| B3 mobile data pages | ![](ux/after2/metrics-results-light-390.webp) | ![](ux/after3/metrics-results-light-390.webp) | One toolbar row (source, Filters with the range as its summary, Run); the other options open from Filters; results come before the fields sidebar |
| B3 Traces list at 390 | ![](ux/after2/traces-results-light-390.webp) | ![](ux/after3/traces-results-light-390.webp) | Rows are cards with a label before every value, nothing clipped |
| B3 Admin and Store tables | ![](ux/after2/admin-store-light-390.webp) | ![](ux/after3/admin-store-light-390.webp) | Stacked cards: name and id first, then status, policy, actions |
| B3 waterfall | ![](ux/after2/trace-detail-light-390.webp) | ![](ux/after3/trace-detail-light-390.webp) | Drawn at a readable scale and scrolls sideways (a sticky label column is not done: the waterfall is one SVG) |
| M1 Traces table alignment | ![](ux/after2/traces-results-light-1440.webp) | ![](ux/after3/traces-results-light-1440.webp) | Bar cells are normal table cells with a flex box inside; the start column is left aligned like its header |
| M8 trace page | ![](ux/after2/trace-detail-light-1440.webp) | ![](ux/after3/trace-detail-light-1440.webp) | One header: back link, title, chips, shortened id with Copy; critical path outlined only when it is a subset; the error legend shows the real shape |
| M9 Explorer and Metrics | ![](ux/after2/explorer-results-light-1440.webp) | ![](ux/after3/explorer-results-light-1440.webp) | One keycap for the shortcut (hidden on phones), quiet result line instead of a green pill, extra problems folded ("2 more problems"), no API paths in messages, Saved queries folded until something is saved, readable field types |
| M10 Settings and N4 Store | ![](ux/after2/admin-installed-light-1440.webp) | ![](ux/after3/admin-installed-light-1440.webp) | Two tab levels (the status filter is a select), "Unsigned" said once above the Installed table (the Store keeps it per entry, it is an install decision), the Categories column only when some row has a category, inner tab "Settings" renamed "Trust" |

Guards: `tests/ui/data-ux.spec.mjs` (X21.7c blocks) and `tests/ui/settings.spec.mjs` (last test), kit tests for the Filters button and folding side panel.

Not done in this round: Uninstall and Policy in a row menu, filter chips instead of the Traces filter grid (N9), Prev/Next trace, sticky waterfall label column.
