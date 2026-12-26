# Nebula against Grafana (X21.1)

Grafana OSS 11.3 ran locally (`docker run --name nebula-dev-grafana --network host`, loopback only, anonymous admin) with the same Prometheus used for the Nebula metrics demo. `scripts/ux-compare-grafana.mjs <port> <dir>` captured home, Explore, a four-panel dashboard, data sources, org settings, admin settings, the command palette (empty and typed) and a 404 in light and dark at 1440, 1024 and 390. Screenshots are in `docs/ux/compare/` (1440 light/dark, 390 light) for comparison only; nothing of Grafana is copied. Grafana has no logs or traces data in this run, so log and trace comparisons use Nebula's own screens.

Screens compared: Nebula `before/home-*` and `before/metrics-results-*` against `compare/home-*`, `compare/explore-*`, `compare/dashboard-*`, `compare/palette-typed-*`.

| Dimension | Grafana | Nebula before | Gap | Fix (see DESIGN.md) |
|---|---|---|---|---|
| Layout | Left nav (grouped by task), top bar with breadcrumbs and a central search box, content with page toolbar (time range, refresh) pinned top right | Left nav grouped by extension origin, page title repeated under breadcrumb, controls in the page flow | Data pages have no consistent toolbar; the title appears twice | Page header with breadcrumb merged into the top bar; a shared data toolbar (range, refresh) component |
| Density | Compact, 12 to 13 px text, 28 px controls, tight panels | 14 px, 34 px controls, 63 px table rows | Looks sparse and a bit toy-like; yet inputs are heavier than needed | Three density modes, compact default for data views, 13 px base for tables |
| Hierarchy | Strong: panel titles, muted legends, single blue primary | Two levels (26 px heading, body); every item has the same weight | Everything competes | Five-step type scale with weight roles; muted/secondary roles; one primary per view |
| Speed to first result | Explore runs the last query on open; dashboards render real panels immediately; datasource picker remembers | Explorer opens to an empty "Run a query" state; nothing is pre-filled | The first useful result needs three steps | Home shows data source health and a one-click "Open Explorer with a starter query"; empty states offer the next step |
| Keyboard flows | Ctrl+K search with sections (Pages, Actions, Recent); `g` then letter chords; time-range shortcuts | Ctrl+K lists "Go to ..."; no recents, no chords | Palette is the weakest part | Palette v2: sections, fuzzy match, recents, run commands with input forms, shortcut hints |
| Empty states | Plain text and a docs link; the home is marketing heavy | One icon and a sentence | Roughly equal; Grafana's are not better, ours can be | Composition with a primary and a secondary action, checklist on Home |
| Error states | Inline red bar with query error and inspector | Red text, no retry | Missing retry and details | Error state with message, detail disclosure and Retry |
| Responsiveness | Collapsing nav, panels reflow in a single column; time picker stays | Drawer nav; toolbars become long forms | Toolbars need wrapping rules | Toolbar that wraps in a single row group; sticky action bar at 390 |
| Typography and colour | Inter; calm dark theme with clear surface steps; orange accent | System font fallback (DejaVu on this box) | First impression | Bundled variable Inter (latin subset, same-origin, `font-display: swap`) |
| Charts | Panels in cards with thin frame, legend below, hover crosshair | Charts without a frame | Structure | Panel frame component for charts, legend row and hover readout |

## Ranked fix list

1. Home becomes an operations page (health, recent, quick actions, checklist). Done in the foundation slice.
2. Palette v2. Done in the foundation slice.
3. Bundled Inter and a five-step type scale; compact density default for data tables. Done.
4. Navigation states (neutral resting items, strong active marker, grouped sections). Done.
5. Quiet destructive actions, consistent control heights, softer inputs. Done.
6. Data toolbar and chart frame shared components (follow-up for the Explorer, Metrics and Trace polish agent).
7. Linked navigation between logs, metrics and traces (X21.4).
8. Starter queries and last-query restore in data views (X21.4).
