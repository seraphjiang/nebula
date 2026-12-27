# UX critique 2 (independent re-review after the punch-list fixes, 2026-12-27)

Method: the real binary at main (`dbe531c`) with fake data, `scripts/ux-shots.mjs` plus two extra scenes (agent panel with "Send page data" off and on), 1440 and 390 px, light and dark, every screen viewed (172 captures; Admin > Settings tab did not capture because its tab no longer exists). A subset (16 desktop, 3 mobile contact sheets of 12 captures each) is in `docs/ux/critique2/`. Names below are `<scene>-<theme>-<width>`; every name that is not in the folder is one of the 172 captures from the same run. Product code was not touched.

## Verdict

A real step up. Home, Explorer, Metrics, Traces, Dashboards, Search, Sample data, Data sources and the agent panel now look like one product, and 390 px is now designed (one-row toolbar with a Filters sheet, results first, tables as cards). A first-time visitor would no longer say "proof of concept". What is left is not layout but craft: details that Linear, Vercel and Honeycomb get right and that show here as raw data leaking into the UI, tables that are still not clean, a navigation that still highlights two things at once, an agent panel that is correct but flat when maximised, and a sign-in and breadcrumb layer that were not touched. Nothing is a release blocker for an internal test site; the first three majors are what a design-literate reviewer sees in the first minute.

## Status of the 25 punch-list items

| # | Item | Status | Evidence |
|---|---|---|---|
| 1 | Restyle Home buttons/links with kit classes | closed | `home-light-1440`: "Check connections" and "Manage" are quiet links, same in dark |
| 2 | Dashboards rebuilt (header, cards, actions) | closed | `dashboards-light-1440`: PageHeader, Import/New, thumbnail cards. The empty state with actions was not captured (seeded boards), so it is unverified |
| 3 | Search on palette rows | partly | `search-results-light-1440`: rows, highlight, group header, Enter hint are good; the secondary line prints raw indexed text ("Panel 1 timeseries x {} Panel 2 ...") and the first screen has no `/` hint (see N-02) |
| 4 | Sample data rebuilt | closed | `sample-data-light-1440`: kit checkboxes/radios, numbered cards, sticky action bar with summary, one explanation per option |
| 5 | Mobile data pages: one-row toolbar, result first | closed | `mobile-390-c1` (Explorer, Metrics): source + Filters + Run on one row, results on the first screen |
| 6 | Mobile tables as cards; waterfall scrolls | partly | tables are cards (`mobile-390-c1` Traces, `c2` Extensions, Store, Data sources); the waterfall in `mobile-390-c1` (trace detail) is still crushed: "0 r" ruler clipped, bars flush to the right edge, no sticky label column |
| 7 | Traces/Services cell alignment | partly | `traces-services-light-1440`: the first column's row dividers sit a few px off the other columns (visible jog under "frontend", "auth"), and the last divider overshoots the card's bottom edge; header text and cells now align |
| 8 | Data sources: quiet actions, health dot | closed | `datasources-dark-1440`: Test + "..." menu, dot plus "checked just now", ids still shown but quiet |
| 9 | Navigation merged, unique icons | partly | Groups are now Apps / Workspace / Account and icons are unique, but `datasources-light-1440` highlights both "Data sources" and "Settings" as current, and Hello (sparkle, same as the agent) is still under Apps |
| 10 | Home: collapse Getting started, no strike-through, one health line | partly | strike-through gone, health line is consistent; but at 2 of 4 done the card still takes the whole fold, and light shows "Not checked yet" while dark (same data, later capture) shows "Healthy" with no loading cue (`home-light-1440`) |
| 11 | Home data-source rows with agent open | closed | `agent-approval-light-1440` (in folder as `agent-data-on-dark-1440` family): names no longer wrap, status on its own line |
| 12 | Agent panel chips, prompts, column, composer | partly | human chip ("Explorer"), three suggested prompts, Enter/Shift Enter hint, 720 px column (`agent-max-light-1440`); but maximised the context chip and toggle row is left-aligned to a different edge than the 720 px column, and the composer is still one line |
| 13 | Palette titles, sections, breadcrumbs | partly | `palette-typed-light-1440`: verb titles ("List extensions"), "Go to · Workspace" instead of paths; rows still repeat "Commands" instead of one group header and the list is not grouped by section |
| 14 | Trace detail one header, short id, fill column | partly | `trace-detail-light-1440`: chips, middle-truncated id with copy, legend fixed; the top-bar breadcrumb "Home > Traces" and the page's own "< Traces" are both present, and the right column below Logs is a void |
| 15 | Merge diagnostics, strip API paths | partly | Explorer is closed (`explorer-error-light-1440`: one message plus "2 more problems"); an API path still leaks in `dashboard-view-light-1440`: "no such datasource: x List datasources with GET /v1/datasources" |
| 16 | One label style, one kbd, hidden on touch | partly | kbd is now one "Ctrl Enter" chip and hidden on touch; labels are still three styles: inline `TIME FIELD` (Explorer), inline `STEP/UNIT/CHART` (Metrics), stacked above inputs (Traces) |
| 17 | Hide Saved queries, bare "METRICS (3)" disclosure | partly | both are now quiet one-line disclosures, but "SAVED QUERIES 0" and "METRICS (3)" still show as caret rows in `explorer-results-light-1440` and `metrics-results-dark-1440` |
| 18 | Settings > Extensions one destination, Unsigned once, row menus | partly | one Extensions page, one tab bar, one amber banner (`admin-installed-light-1440`); Policy is still a select on all 9 rows and "Uninstall" is nine red buttons |
| 19 | One indigo for links, accent, primary | partly | primary and nav accent are aligned; text links in tables and chart-adjacent areas ("Metrics", "Traces", "Open in Explorer") are a more violet blue than the primary |
| 20 | Sign-in: reveal, orphan, footer, background | open | `signin-light-1440`: unchanged (no show/hide, "continue." orphan, key glyph on SSO, flat page) |
| 21 | Breadcrumbs only on nested pages, one PageHeader | open | every top-level page still shows "Home > Explorer" above a "Explorer" title (`explorer-results-light-1440`, `metrics-results-dark-1440`, `settings-light-1440`); subtitle widths still differ (about 330 px Metrics, 520 px Admin, full Sample data) |
| 22 | Unify time pickers, show absolute range | partly | Dashboards view now uses the same 15m/1h/6h/24h/7d segment plus Custom; no page shows the resolved absolute range beside it |
| 23 | Quiet result summary | closed | `explorer-results-light-1440`: check + muted "4 rows in 14 ms" |
| 24 | Contrast of small muted text | partly | not measured; light field-type column and dark table headers look improved but 11 px caps headers in dark are still the lowest-contrast text on screen (`admin-installed-dark-1440`) |
| 25 | Hide sample extensions; copy | partly | copy is fixed ("Connect the systems Nebula reads from..."); Hello is still in Apps and Home's app list |

Tally: 6 closed, 17 partly, 2 open.

## Ranked findings

### Blockers

None. The product no longer has anything that reads as broken or unfinished at first sight.

### Major

**N-01. Raw data and API vocabulary leak into the UI** (`dashboard-view-light-1440`, `search-results-light-1440`, `traces-results-light-1440`). Dashboard panel errors print "no such datasource: x List datasources with GET /v1/datasources"; Search result subtitles show indexed JSON ("Panel 1 timeseries x {} Panel 2 timeseries x {}"); Traces footnote says "Spans, errors and duration are counted over the matching spans of each trace." Linear and Honeycomb never show an HTTP verb or a serialised object to a user. Fix: map error codes to sentences with a next action ("This panel's data source was deleted. Pick another." plus a Choose source button); build search snippets from titles, panel names and counts ("3 panels: Panel 1, Panel 2, ..."); keep API paths in a "Details" disclosure.

**N-02. Dashboard view is a wall of error cards** (`dashboard-view-light-1440`). Even allowing for the test seed, every panel renders a large 160 px error card with a repeated Try again, no panel chrome, no way to fix the cause in one click, and Save is a disabled primary. A panel error should be compact (icon, one line, "Choose source"), the panel should keep its title bar menu, and a dashboard with all panels failing should say so once in a banner ("3 panels cannot load: their data source is gone"). This is what Grafana does and what a user on a broken board needs.

**N-03. Navigation highlights two items and keeps non-apps in Apps** (`datasources-light-1440`, `settings-light-1440`). Data sources is a tab inside Settings and a sidebar item, so both rows light up; Hello sits under Apps with the agent's sparkle. Fix: make Data sources the only entry (Settings keeps Workspace and Tokens) or highlight one by longest-prefix; tag devtools/sample extensions with a `category: sample` and hide them from Apps and Home unless the "show sample apps" setting is on.

**N-04. The agent panel is correct but flat when maximised, and does not show what it sent** (`agent-max-light-1440`, `agent-data-off-light-1440`, `agent-data-on-dark-1440`). The context chip and the Send-page-data toggle hug the left edge while messages and composer sit in a centred 720 px column, so the page has two alignments; the composer is one line; the "Sent to the model (2, 2 withheld)" disclosure never opens in the capture and gives no hint of what "withheld" is, which is the privacy-critical string. With data on, the only change is a green toggle: nothing shows which rows or query text went. Fix: put the chip row, toggle and messages in the same column; make the composer auto-grow to 6 lines; render "Withheld: query text, 4 result rows" as a muted line that becomes "Sent: query text, 4 rows (1.2 KB) View" when on, and make the toggle visually quieter when off.

**N-05. Tables are still not clean** (`traces-services-light-1440`, `traces-results-light-1440`). Services dividers jog between first column and the rest and overshoot the card; table numerals are right-aligned but the P95 bar breaks the rhythm with a 140 px bar next to a number set 20 px away; the "Open" column links ("Traces Metrics") are two tiny violet links per row. Fix: one `td` padding token, borders on `tr`, a fixed bar track width with the number in a fixed-width right-aligned cell, and a single row action ("Open" with a menu, or the whole row clickable with hover).

**N-06. Tables of extensions are heavy and repetitive** (`admin-installed-light-1440`, `admin-store-light-1440`). Nine identical green "Active" pills, nine "default-on" selects, nine red Uninstall buttons; in the Store every row says "Unsigned" with a dot again (the banner on Installed says it once, the Store did not follow) and "Installed" in a bright green pill on every row. Fix: show status only when it is not the default (needs attention, blocked); policy as a text value that opens a menu; Uninstall in a row "..." menu; in Store, hide the Unsigned dot when everything is unsigned (use the banner) and show Installed as a quiet check.

**N-07. Breadcrumb duplicates the title on every top-level page** (`explorer-results-light-1440`, `metrics-results-dark-1440`, `settings-light-1440`, `trace-detail-light-1440`). "Home > Explorer" above "Explorer", and on trace detail a second "< Traces" back link. Linear shows the breadcrumb only when nested, and Vercel never repeats the title. Fix: top bar shows the page title only for top-level routes and a breadcrumb for nested ones (Extensions > Store, Traces > trace); drop the in-page back link (or the top bar crumb).

**N-08. Sign-in is the only screen not touched by the polish pass** (`signin-light-1440`, `mobile-390-c3`). No password reveal, "continue." orphan, key glyph for SSO, no footer (version, docs), no error styling check beyond the alert, flat page. It is the first screen anyone sees. Fix: eye toggle, `text-wrap: balance` on the lede, a small footer ("Nebula v..., Docs, Status"), an SSO button that names the provider when known.

### Minor

**N-09. Home still spends the fold on onboarding** (`home-light-1440`). At 2 of 4 steps done Getting started is 230 px tall and the useful content (what is connected, what needs attention) starts at 265 px. Collapse to one progress row after the first two steps, expand on click. Also "Not checked yet" in light vs "Healthy · 1 min ago" in dark for the same sources suggests a check happens late: show a skeleton or "Checking..." until the first result.

**N-10. Home "Extensions 9 installed, 0 need attention" is two large stat cards for a quiet fact** (`home-light-1440`). Make it a single line "9 extensions, all approved" that turns into an attention card only when needed.

**N-11. Toolbar label styles** (`explorer-results-light-1440`, `metrics-results-dark-1440`, `traces-results-light-1440`). Inline TIME FIELD, inline STEP/UNIT/CHART, stacked Service/Operation/Status. Pick stacked small labels above controls or none; Traces' six stacked fields plus a tag textarea is a form where Honeycomb offers a filter bar of chips.

**N-12. Explorer error panel is large for a one-line problem** (`explorer-error-light-1440`). The big centred "The query failed" card plus a mono box plus Try again repeats what the editor already says in red. Show the message inline under the editor and leave the results area for a quiet "Fix the query to see results".

**N-13. Metrics chart legend and chart colours** (`metrics-results-dark-1440`). Legend is a row of `{service="frontend"}` selectors in monospace; series are green, orange, blue with no direct labels. Show the label value ("frontend") with the selector in a tooltip, and bring chart colours from the same token set as the UI (the blue in Explorer's histogram is a different saturated blue from the primary).

**N-14. Trace detail right column void and span panel** (`trace-detail-light-1440`). The Logs card is mostly empty and the column below it is blank; the span panel prints Span id and Parent as code. Move Logs under the waterfall at full width when empty (or collapse it), and show Parent as a link to the parent span.

**N-15. Sample data page is long** (`sample-data-light-1440`). The sticky bar works, but three cards for one form plus a result area below the fold means the user sees the outcome only after scrolling. Show the preview inside the sticky bar or in a right-hand summary on wide screens.

**N-16. Palette not grouped** (`palette-typed-light-1440`). Rows repeat "Commands" and "Go to · X". Use group headers (Pages, Commands, Recent) like Linear and keep the right edge for the shortcut or chevron only.

**N-17. Mobile trace waterfall** (`mobile-390-c1`, trace detail pane). Still the one 390 px screen that is not designed: the time ruler is clipped ("0 r"), bars touch the right edge, labels are tiny. Give the waterfall a horizontal scroll with a sticky label column and a minimum 480 px track.

**N-18. Dark table headers and small muted text** (`admin-installed-dark-1440`, `datasources-dark-1440`). 11 px uppercase headers at roughly 3:1 on the card; raise `--nb-muted-fg` one step in dark for text under 12 px, and re-run the contrast table.

**N-19. Violet vs indigo text links** (`traces-services-light-1440`, `trace-detail-light-1440`). Table links render about 15 degrees more violet than the primary button; use one `--nb-link` equal to the accent foreground.

**N-20. Settings > Workspace is a read-only table of seven rows with small prose about docs/CONFIG.md** (`settings-light-1440`). Worth showing as a two-column definition list with the workspace id copyable, and the doc path as a link, not a file path.

## Punch list (20, by impact)

1. Replace API paths, JSON and developer sentences in user-facing text with plain sentences and a Details disclosure (N-01).
2. Compact panel errors and a one-line banner when all panels fail (N-02).
3. Fix double-highlighted nav and hide sample/devtools extensions from Apps and Home by default (N-03).
4. Agent panel: one column for chip, toggle, messages; auto-growing composer; explicit "Sent / Withheld" lines (N-04).
5. Table pass: one cell padding token, `tr` borders, fixed bar track, single row action (N-05).
6. Extensions tables: status only when exceptional, policy as menu text, Uninstall in row menu, Store Unsigned shown once (N-06).
7. Breadcrumbs only on nested routes; drop the duplicate in-page back link (N-07).
8. Sign-in finish: reveal, text-wrap balance, footer, provider SSO label (N-08).
9. Mobile waterfall: horizontal scroll with sticky labels (N-17).
10. Home: collapse Getting started after two steps, single-line extensions status, loading cue for health (N-09, N-10).
11. One toolbar label style; Traces filter bar of chips instead of a six-field form (N-11).
12. Inline Explorer error and a quiet results placeholder (N-12).
13. Palette group headers (N-16).
14. Search subtitles from titles and counts, `/` hint on first screen (finishes item 3).
15. Metrics legend labels and token-based chart colours (N-13).
16. Trace detail: collapse empty Logs, link Parent, drop the void (N-14).
17. Dark small-text contrast raise and re-measure (N-18).
18. One link colour token (N-19).
19. Show the resolved absolute time range beside every range segment (item 22).
20. Sample data: preview or summary visible without scrolling on wide screens (N-15).
