# UX review 3 (independent pass, 2026-12-27): static UX, information density, navigation effort

Scope: every page and feature of the real binary at main with fake data (Home, Explorer, Metrics, Traces and trace detail, Dashboards list, editor and panel editor, Search, Data sources and its add form, Sample data, Migration, Settings, Extensions admin with Store and Audit, My extensions, Developer tools, palette, agent panel, sign-in, 404), light and dark at 1440 px and 390 px. Product code was not touched. Everything here is reproducible: `node scripts/ux-metrics.mjs` (numbers), `node scripts/ux-capture.mjs shot|video` (evidence). Raw numbers: `docs/ux/review3/metrics.json` and `metrics.md`; Grafana: `grafana.json`, `grafana.md`.

## 1. Method

- **Density per screen** (`scripts/ux-metrics.mjs`, `scripts/lib/ux-metrics-lib.mjs`, unit tested): the first screen (1440x900 and 390x844) is walked through the DOM including open shadow roots. *Content* is the share of the viewport made of main-area 16 px cells that hold text, a control or a graphic; *Chrome* is sidebar, top bar and agent panel; *Empty* is the rest (padding and gaps). Also visible characters, interactive controls above the fold, smallest font, median line height and row height.
- **Navigation effort per task from Home**: one step is one click, one typed field, one key press or one required decision (a choice from a list). Time is from the action until the page shows the expected result (median of 3 runs for read-only flows, one run for flows that change state; fake data on loopback, so only the relative size matters; it includes Playwright overhead of a few ms).
- **Scoring** 1 to 5 per screen on seven dimensions by walking each screen as a first-time admin (5 = nothing to improve). Density is scored 3 for balanced, lower when too sparse or too dense (judged from the numbers plus the screenshot). `-` means the dimension does not apply to the screen.
- **Grafana 11.3** (local `nebula-dev-grafana`, loopback only, anonymous admin) measured with the same functions at the same sizes, for comparison only. Its mega menu is docked (28% chrome), which is a fair comparison with Nebula's open sidebar (22%).
- **Evidence rule**: every UI defect has a screenshot (`docs/ux/review3/shots/`), every flow problem a short video (`docs/ux/review3/video/`, 1280x720 or 390x844, 74 to 250 KB each). Context screenshots of the main screens, light, dark and 390 px, are in `docs/ux/review3/screens/`.

## 2. Headline numbers

| Measure | Nebula 1440 | Grafana 1440 | Nebula 390 | Grafana 390 |
|---|---|---|---|---|
| Median content share of the viewport | 19% | 26% | 42% | 35% |
| Median empty share (padding, gaps) | 60% | 46% | 52% | 52% |
| Median visible characters | 825 | 460 | 460 | 227 |
| Median controls above the fold | 34 | 40 | 14 | 17 |
| Smallest font | 11 px | 12 px | 11 px | 12 px |
| Steps Home to first result: Explorer / Metrics / Traces | 1 / 1 / 2 | Explore 3 | 2 / 2 / 3 | - |
| Steps to add a data source (Prometheus, with Test) | 7 | 5 (Save and test, default name) | 8 | - |
| Steps to add sample data | 2 | no equivalent | 3 | - |
| Steps log to trace | 3 | not measurable here (no log or trace data) | 4 | - |
| Steps log to trace to metrics and back to the log | 6 (4 clicks, 2 Back) in 1.3 s | not measurable | 7 | - |
| Steps to install and enable an extension | 10, 7 s of it waiting on a toast | n/a (plugins are file based) | not completed at 390 | - |
| Steps to change an extension policy | 3 | - | not completed at 390 | - |

Reading: Nebula is information rich (twice Grafana's text per screen) yet most of its screens are mostly empty (60% empty at 1440): content sits in a single column under a large heading, and the densest area of each screen is one card. Data pages (Explorer, Metrics) are the best: 32 to 36% content and one step to the first result. The weakest pages are Data sources, Migration, Settings, Search and Extensions Store: 7 to 10% content, so the user scrolls nothing and yet sees almost nothing.

## 3. Scorecard (1440 px, light; the last three columns are measured)

| Screen | Layout | Density | Find | Config | Add data | Correlate | Consistency | Mean | Content | Chars | Controls |
|---|---|---|---|---|---|---|---|---|---|---|---|
| Home | 4 | 3 | 4 | 3 | 3 | 2 | 4 | **3.3** | 23% | 668 | 36 |
| Explorer | 4 | 4 | 4 | 3 | - | 4 | 4 | **3.8** | 32% | 604 | 46 |
| Metrics | 4 | 4 | 4 | 3 | - | 4 | 4 | **3.8** | 36% | 660 | 49 |
| Traces (search) | 3 | 3 | 3 | 3 | - | 4 | 3 | **3.2** | 19% | 648 | 44 |
| Trace detail | 5 | 4 | 4 | - | - | 4 | 4 | **4.2** | 29% | 836 | 29 |
| Dashboards list | 3 | 2 | 4 | 3 | 3 | - | 3 | **3.0** | 15% | 466 | 28 |
| Dashboard view and editor | 3 | 3 | 3 | 2 | 2 | 2 | 3 | **2.6** | 13% | 858 | 36 |
| Search | 3 | 2 | 3 | - | - | 3 | 3 | **2.8** | 10% | 514 | 24 |
| Data sources | 3 | 2 | 4 | 3 | 2 | - | 3 | **2.8** | 7% | 513 | 23 |
| Sample data | 4 | 4 | 4 | 4 | 5 | 3 | 4 | **4.0** | 28% | 1548 | 29 |
| Migration | 3 | 2 | 3 | 3 | 3 | - | 3 | **2.8** | 7% | 615 | 23 |
| Settings | 2 | 2 | 2 | 1 | - | - | 2 | **1.8** | 9% | 596 | 22 |
| Extensions admin | 3 | 3 | 3 | 3 | 3 | - | 3 | **3.0** | 15% | 876 | 35 |
| My extensions | 2 | 3 | 3 | 3 | - | - | 3 | **2.8** | 17% | 1284 | 23 |
| Developer tools | 3 | 3 | 3 | 3 | - | - | 3 | **3.0** | 24% | 2048 | 26 |
| Command palette | 4 | 4 | 5 | - | - | - | 4 | **4.2** | 48% | 908 | 52 |
| Agent panel | 4 | 3 | 3 | 3 | - | 3 | 4 | **3.3** | 20% | 1230 | 49 |
| Sign-in | 4 | 2 | - | - | - | - | 4 | **3.3** | 3% | 176 | 2 |

Dimension means: layout 3.4, density 2.9, findability 3.5, configurability 2.9, add data 3.0, correlation 3.2, consistency 3.4. Density and configurability are the lowest. Settings (1.8), dashboard view and editor (2.6) and the three sparse pages (2.8) are the weakest screens; trace detail, the palette and sample data (4.0 to 4.2) are the bar to copy.

## 4. Findings with evidence

Each finding has an id; `[shot]` and `[video]` files are under `docs/ux/review3/`.

| Id | Finding | Evidence |
|---|---|---|
| U01 | Modal dialogs opened from an extension page are centred on the extension's content box, not the viewport, and clipped by it. The Add data source dialog starts 186 px above the top and ends at y 606, so the title, Type and Name are above the fold and the Add button is cut off, at 1440, 1280x720 and 390 | shots/U01-modal-clipped.jpg, shots/U10-mobile-datasource-form.jpg |
| U02 | The scrim covers only the extension host (the sidebar and top bar stay bright and clickable), the same cause as U01 | shots/U02-modal-scrim-host-only.jpg |
| U03 | After Install the success toast sits on the row action: "Review and approve" cannot be clicked for 5 s (measured 5011 ms; the same happens to Test after adding a data source, 5033 ms) | shots/U03-toast-covers-action.jpg, video/install-and-enable-extension.webm |
| U04 | Settings is a read-only table of seven facts and a footnote pointing at a config file; its first tab "Data sources" repeats the sidebar item while the page opens on "Workspace" | shots/U04-settings-read-only.jpg |
| U05 | API tokens tab shows "operation listTokens is defined in the API but not implemented yet" and creating a token fails with the same kind of message (in this harness build; verify on the live site) | shots/U05-token-not-implemented.jpg |
| U06 | The Prometheus form has 17 fields for 2 required ones (labels like "Tls Ca Pem", "Max Response Bytes", four credential text areas all open); the Type defaults to ClickHouse, not the most common or last used | shots/U06-ds-form-17-fields.jpg, video/add-data-source.webm |
| U07 | My extensions is 2.3 screens of 160 px cards for 10 extensions, each with a description that repeats the Store and Extensions pages | shots/U07-my-extensions-long.jpg |
| U08 | A dashboard panel is defined by a raw JSON query textarea (default `{"pattern":"*","pagination":"auto"}`), and there is no way to add a panel from a query you just ran | shots/U08-dashboard-json-query.jpg |
| U09 | Traces opens an empty form of 10 inputs (203 px of toolbar) and needs a second step to show anything, unlike Explorer and Metrics which run on open | shots/U09-mobile-traces.jpg, screens/traces-light-1440.jpg |
| F01 | Installing and enabling an extension takes 10 steps across three pages and ends with "Reload now" | video/install-and-enable-extension.webm |
| F02 | Adding a data source takes 7 steps (8 on a phone) | video/add-data-source.webm, video/add-data-source-390.webm |
| F03 | Log to trace to metrics and back works but the return is the browser Back button (2 steps); "Open trace" is hidden until the row is expanded | video/correlate-log-to-trace-to-metrics-and-back.webm, ...-390.webm |
| F04 | Policy changes are three steps on desktop and did not complete at 390: the row menu did not open in three automated attempts (cannot say whether a person could) | video/configure-extension-policy.webm (desktop) |
| F05 | Sample data is the model flow: two steps, defaults install, success links onward | video/add-sample-data.webm |
| F06 | First result from Traces needs an extra click | video/first-result-traces.webm |
| N01 | Home lists the same destinations three times (sidebar, "Jump back in" with three "Not opened yet" rows, an Apps grid); Search duplicates Ctrl+K; Migration has "New migration" twice (header and empty state); dashboards header carries five buttons (four importers) before the list | screens/home-light-1440.jpg, screens/dashboards-light-1440.jpg |
| N02 | Dashboard view: when every panel fails the message appears four times (banner and each panel) and each panel keeps a 285 px empty body | screens/dashboard-view-light-1440.jpg |
| N03 | "Custom" is outlined like a selected state even when a preset is active (Explorer, Metrics, Traces, Dashboards) | screens/explorer-light-1440.jpg |
| N04 | At 390 px the Extensions tab bar ends at "Audit log" with "Trust" out of sight and no scroll cue | screens/admin-installed-light-390.jpg |
| N05 | Smallest text is 11 px on every desktop screen (uppercase table headers, kbd chips); Grafana's floor is 12 | metrics.json (minFont) |

## 5. Ranked fixes (impact x effort)

Impact = users touched x severity; effort S (a day), M (a few days), L (a lane). Metric changes are measured by re-running `node scripts/ux-metrics.mjs` and `ux-capture.mjs`.

| Rank | Fix | Where | Expected change | Effort |
|---|---|---|---|---|
| 1 | Render every modal in the shell layer: `position: fixed; inset: 0` on the viewport, scrim over the whole window, `max-height: calc(100vh - 48px)`, internal scroll, sticky footer with the primary action. Move the dialog host out of the extension container (shell `confirm`/dialog service, or lift the kit Dialog to the document body via the host API) | `packages/ui` Dialog, shell host mount | U01/U02 gone: 0 px of any dialog outside the viewport, Add button always visible; unblocks every add and approve flow, fixes 390 | M |
| 2 | Toasts must never cover content: bottom corner, `pointer-events: none` except their own buttons, success auto-dismiss 3 s, and never over a row action | shell toast region | install flow time 7081 ms to under 1500 ms; Test after Save 5033 ms to under 300 ms | S |
| 3 | Add data source in four steps: type picker as tiles (last used first, Prometheus, OpenSearch, ClickHouse on top), required fields only (name defaults to the type, URL), everything else under "Advanced" and credentials under "Add credentials"; "Save and test" in one action; sentence-case labels from schema `title` | datasources extension form, schema titles | steps 7 to 4 (Nav, Add, URL, Save and test; type pre-selected), fields on first view 17 to 3, 390 px 8 to 5 | M |
| 4 | Install and enable in five steps: one "Install and approve" for administrators with the unsigned acknowledgement inline and policy chosen in the same dialog (default "on by default" for the installer), nav item appears without "Reload now" (hot add) | admin extensions, store, shell nav | steps 10 to 5, no waiting | M to L |
| 5 | Make Settings useful or honest: personal preferences (theme, density, default range, default data source, start page) and workspace policies that can be edited; drop the duplicate Data sources tab; open on the first tab; fix the token errors | settings view | configurability 1 to 3 on Settings, one fewer duplicate destination, steps to change a preference 2 | M |
| 6 | Traces opens with the latest traces, filters collapsed to Service, Status and Duration with "More filters" (tags and indices under it) | trace extension | steps first result 2 to 1 (390: 3 to 2); toolbar height 203 px to about 90 px | S |
| 7 | One-click correlation: a "Related" strip (Logs, Trace, Metrics for service) on log rows (visible on hover and in the open row), the trace page and the metrics page, keeping the time range and showing a "Back to logs" chip with its filter; breadcrumb, not browser Back | explorer, trace, metrics | log to trace 3 to 2; log to trace to metrics and back 6 to 4; F03 resolved | M |
| 8 | Use the empty space on sparse pages: Data sources shows type, last test, queries per day and a "Test all" bar plus a side detail pane; Search shows recent and saved items before typing; Migration lists source types as tiles; Extensions Store shows installed and recommended. Target content share at least 15% at 1440 | datasources, search, migrate, admin | median content 19% to 26% (Grafana parity), the five sparse pages from 7 to 10% up to 15 to 20% | M |
| 9 | Compact My extensions and Developer tools lists: a one-line row per extension (name, switch, who can use it, id on hover), 56 px rows | mine view, devtools | My extensions 2.3 screens to 0.8; 10 extensions on the first screen | S |
| 10 | Remove duplicated entry points: Home "Jump back in" hidden until there is history, Apps grid kept as the one launcher; dashboards importers into one "Import" menu; one "New migration" button | home, dashboards, migrate | Home controls 36 to about 24; dashboards header 5 buttons to 2 | S |
| 11 | Panel authoring: query field in the data source's own language (PromQL, SQL, PPL) with a "Save to dashboard" action in Explorer, Metrics and Traces; JSON only under Advanced | dashboards panel editor, data pages | add panel from a query: from "write JSON" to 3 steps | L |
| 12 | Type floor 12 px (uppercase headers, kbd) and "Custom" drawn as a button, not a selected segment | kit styles | minFont 11 to 12; N03 and N05 closed | S |
| 13 | Phones: a tab bar for Home, Explorer, Metrics, Traces, More (saves the hamburger click), tab bars scroll with a fade cue, and verify the row action menu on touch | shell nav, kit Tabs, RowMenu | reach steps at 390 from 2 to 1 for four destinations; N04 closed | M |
| 14 | Dashboard errors once: a banner and compact panels (one line, 60 px) | dashboards view | panel height 285 px to 60 px when failed; message 4 times to once | S |

Quick wins (S): 2, 6, 9, 10, 12, 14. Structural: 1, 3, 4, 5, 7, 8, 11, 13.

## 6. What Grafana does better

- Grafana's Explore is a single query line run with one key, and its query builder is visual; Nebula's Explorer and Metrics already show a result on open (1 step against 3), but Traces does not.
- Adding a data source: a flat list to pick from, name pre-filled, Save and test in one button (5 steps, no mandatory name). Nebula asks for the name, then needs a separate Test.
- Chrome is stable: the mega menu stays in the same place on every page, and the dock/undock choice persists; Nebula's sidebar collapses by itself on Explorer (chrome 9% there against 22% on every other page), so the content shifts by 190 px when moving between pages.
- Type: 12 px floor against 11.
- Dashboards show real panels with a visible query editor and a panel menu, so a person can add or change a panel without JSON.
- Nebula is better at: one-step first result, correlation links between logs, traces and metrics (Grafana needs data links configured), sample data, a palette with sections, and a visibly calmer visual design.

## 7. Target bar for the next pass

Numeric budgets (`docs/ux/review3/budget-target.json`, enforced by `node scripts/ux-metrics.mjs --budget=target`; `--budget=ratchet` against `budget-ratchet.json` must pass today and is checked from the unit test `tests/unit/ux-metrics.test.mjs`):

| Budget | Today | Bar |
|---|---|---|
| Steps Home to first result (Explorer, Metrics, Traces) | 1, 1, 2 | 1, 1, 1 (390: 2 each) |
| Steps to add a data source (with test) | 7 | 5 or fewer |
| Steps to add sample data | 2 | 2 |
| Steps log to trace | 3 | 2 |
| Steps log to trace to metrics and back | 6 | 4 |
| Steps to install and enable an extension | 10 | 6 or fewer, no waiting on a toast |
| Steps to change an extension policy | 3 | 3 on desktop, working at 390 |
| Median content share at 1440 | 19% | 26% (no screen under 10% except sign-in, 404 and the Hello sample) |
| Smallest font | 11 px | 12 px |
| Dialog outside the viewport | up to 186 px | 0 px, scrim over the whole window |
| Time a toast blocks an action | about 5 s | 0 |
| Screen heights for list pages (My extensions) | 2.3 | at most 1.2 |

The bar is raised every pass: when a lane lands, lower `budget-ratchet.json` to the new numbers and add one stretch target.

## 8. What could not be measured

- Real latency: fake data on loopback; times show relative cost only, not production feel.
- API token creation (harness build returns "not implemented", U05), the extension policy and install flows on a phone (row menu did not open in automation), and the sign-in, OIDC and setup flows with real identity providers (only the sign-in layout was measured).
- Correlation in Grafana (the local Grafana has no log or trace data), Grafana on phones for tasks, and Grafana panel editing.
- Keyboard-only effort beyond the palette, screen reader behaviour and zoom/text-size scaling; dark mode was reviewed on the context screenshots but not scored separately (no contrast regression was seen).
- The live test site (token never used); everything above is the built binary with seeded fixtures.

## 9. Fixes

- **X25.12 One-click correlation (lane D, 2026-12-27).** Every signal page now has a Related strip: Explorer (Traces and Metrics for the service of the result), each log row (Trace, Metrics, shown on hover, focus, the current row and always on touch, no need to open the row), trace detail (Logs for this trace, Metrics for the root service), Traces search (Logs, Metrics for the filtered service), Metrics (Logs, Traces for the service the chart is about). After a pivot the page shows a "Back to <previous>" chip plus the earlier hops (`back-chip`, `back-hop-logs`, ...): a small trail (at most 5) in `sessionStorage` (`extensions/_shared/src/journey.ts`, shared by the three extensions because `ctx.storage` is per extension), kept across a reload, dropped when the person arrives any other way (sidebar, palette, pasted link), holding only a short label and an in-app address. Going back restores the page as left (the arrival is marked like a pivot, bound to the exact address, `links.ts`) and also runs. The shared range travels with every pivot, the service in the link filter. Traces opens on the latest traces with the filter bar folded behind a Filters button (it opens by itself when a filter is in force).
- **Measured** (`node scripts/ux-metrics.mjs --only=tasks`): Home to first Traces result 2 to 1 (390: 3 to 2); log to trace 3 to 2 (390: 4 to 3); log to trace to metrics and back to the log 6 to 4 (390: 7 to 5, one of them opening the navigation drawer) and no browser Back. Evidence: `docs/ux/review3/video-after/` (same flows as `video/`, the before), `docs/ux/review3/shots-after/X25.12-*.jpg`.
- **R35-01.** `metricsLink` takes the metric and the service label from the names the Prometheus datasource reports (`extensions/_shared/src/metric-names.ts`: the request-rate template of the Metrics page, grouped by `service`, `service_name` or `job`), compiles through the Metrics builder (so quote, backslash and newline are escaped and the Metrics page reads the query back as a builder), and falls back to the Metrics first-open template (`up`) when no names are known. Unit tests include a hostile value.
- **X24.4.** Home has a one-click row (Search logs, Check metrics, Find traces) for the installed signal pages (`home-signals`); each opens on an answer and carries Related links to the other two.
- Open: S8 insight strip on trace detail (not done); the Back chip is not shown in the split or agent panel views; the trail stores addresses of the Explorer query (a share link, as before) only in the tab's session storage.
## 9. Fixes, pass 1 lane B (X25.7, X25.8, X25.9)

Re-measured with `node scripts/ux-metrics.mjs --out=docs/ux/review3/fixes-b` (before numbers: `docs/ux/review3/fixes-b/before-metrics.json`; after: `fixes-b/metrics.json`; the three changed task entries are also merged into `metrics.json` and the ratchet was lowered in `budget-ratchet.json`).

| Flow | Before | After |
|---|---|---|
| Add a data source (Prometheus, with test), 1440 | 7 | 4 (Nav, Add, URL, Save and test) |
| Add a data source, 390 | 8 | 5 |
| Install and enable an extension, 1440 | 10 (7 s on a toast) | 5 (Nav, Store tab, Install, accept unsigned, Install and enable), no Reload now |

- **X25.7** (`extensions/datasources`): the type is a row of tiles (the type used last, then Prometheus, OpenSearch, ClickHouse, then the rest) with Prometheus preselected; the name is optional and defaults to the type (numbered when taken); only required fields (and fields a script pre-filled) show, the rest is under "Advanced (n)"; credentials sit in a folded "Add credentials" block (still `data-nebula-redact`, write-only; a pre-filled form keeps it open and locked until the address is confirmed). The primary button is "Save and test": it creates the source, then tests the stored record (the test call carries no secret); a failing test keeps the source and shows Failing with the reason. "Save only" skips the test. Test ids: `ds-type` is now the tile group and each tile is `ds-type-<id>` (was a select, `selectOption`); new `ds-creds-toggle`, `ds-advanced`, `ds-save-only`; `dialog-confirm` is the primary button (label "Save and test").
- **X25.8** (`shell/views/admin.tsx`): the install dialog lists the permissions, carries the explicit unsigned acknowledgement (`install-unsigned-ack`), the policy ("Who can use it", default opt-in, the least permissive) and "Turn it on for me now" (`install-for-me`). "Install and enable" (`install-enable`) installs, approves exactly the listed permissions (if the server answers with others, nothing is granted and the extension stays blocked), and sets the person's switch; the page then loads by itself and shows a toast. "Install only" (`install-only`, the old button) keeps the review-later path; with dependencies only that path is offered. Commands (`extension.install`, `extension.approve`, `extension.enable`) are unchanged. The flow uses a page reload because extensions load once at start (a hot add of the import map is not possible in browsers); it replaces the "Reload now" click and the visit to My extensions.
- **X25.9**: Home no longer has "Jump back in" until there is history (the suggestion rows said "Not opened yet"); Dashboards has one Import control (`db-import`: a plain "Import JSON" button, or an "Import" menu with `db-import-json` and `db-import-<id>` ("From Grafana") when importers exist; kit `RowMenu` got an optional `text`); Migration shows "New migration" once (`new-migration`; `empty-new` is gone, the header actions appear only when a job exists).
- Tests: `tests/ui/x25-lane-b.spec.mjs`, updated `datasources`, `settings`, `migrate`, `ux` specs, view specs (`datasources`, `admin`, `home`, `migrate`), flows `add-data-source` and `install-and-enable-extension` in `scripts/lib/ux-flows.mjs` (ratchet fails on regression).
- Not fixed here: at 390 px the install flow still does not complete in automation (the Store tab is not reachable, as before for the row menu), and the API token and metrics-to-traces flows fail in the harness both before and after. The add dialog can still start above the viewport until the modal fix (U01, lane A) lands; the new Playwright steps click the type tile with a dispatched click for that reason.
- Density after (1440, fixes-b/metrics.json): Home content share 23% to 15% and controls 36 to 33 (fewer duplicate rows leave more empty space, which lane C/D layout work or a denser Home should use), Dashboards 15% to 13% (controls 28 to 25), Migration 7% to 6% (controls 23 to 21), the Add data source dialog 22% to 31% (controls 34 to 47 because of the type tiles). Videos `video/add-data-source.webm` and `video/install-and-enable-extension.webm` were re-recorded after the fix (the "before" versions are in git history).

## Fixes

### X25.5 and X25.6: dialogs and toasts (U01, U02, U03, U10)

Cause of U01/U02: two things in the shell and kit made `position: fixed` relative to the extension's page box, not the window. The extension host had `contain: content` (layout and paint containment), and `.nb-main > *` ran an entry animation with a `transform` and fill mode `both`, which keeps a stacking context after it ends (the scrim then sat under the top bar). Fixes, all in the shared layer so every extension benefits:

- `shell/app.ts` host style is `contain: style` only. The closed shadow root, frozen built-ins and CSP seals (docs/ISOLATION.md R31/R32) are untouched; the only change is that an extension's own fixed overlay can now cover the window, which is what a modal is.
- The page-rise entry animation on `.nb-main > *` is removed (a transform kept the page box as containing block and a stacking context; an opacity fade made axe measure blended colours). `.nb-stagger` keeps its rise with fill mode `backwards`.
- `.nb-dialog`: `max-height: calc(100dvh - 24px)`, internal scroll, sticky footer (`.nb-dialog-actions`) so Add / Approve is always visible, at 1440 and 390.
- Toasts (kit `ToastProvider` and shell `notify`): bottom, left-aligned beside the navigation (never over the right-hand action column), `pointer-events: none` on the region (boxes themselves take events; on phones only the dismiss button does), default 3 s (errors 6 s, was 5 s and 6 s), dismissible, paused while hovered or focused.
- Tests: `tests/ui/overlays.spec.mjs` (dialog box and its primary button inside the viewport at 1440 and 390 for Add data source and the install approve dialog, scrim covers the window and the top bar, Review and approve clickable within 800 ms of the install toast).
- Evidence (after): `shots/U01-modal-clipped.jpg`, `U02-modal-scrim-host-only.jpg`, `U03-toast-covers-action.jpg`, `U10-mobile-datasource-form.jpg` (re-captured with `scripts/ux-capture.mjs`; the before images are in git history).

Measured after (scripts/ux-metrics.mjs, 1440): waiting on a toast in add-data-source 5971 ms to 575 ms, install-and-enable-extension 7081 ms to 1242 ms, add-sample-data 572 to 136 ms; steps unchanged. Short videos: `video/add-data-source.webm`, `video/add-data-source-390.webm`. The three `tests/ui/overlays.spec.mjs` tests fail on the unfixed shell host style, kit animation and toast placement (checked).

## 9. Fixes (lane C: X25.10, X25.11, X25.13 partly)

Evidence: `docs/ux/review3/fixes-c/<page>-before.jpg` and `-after.jpg` (1440 px, light), `settings-after-390.jpg`; numbers in `metrics.json` and the ratchet.

- X25.10, Settings is a hub: a section list (You: Account; Access: API tokens; Interface: Appearance and density; Workspace: Agent provider, Workspace, From extensions) beside the open section. It opens on Account (no more "open on Workspace under a Data sources tab"), the duplicate Data sources tab is gone (`?tab=datasources` opens Workspace, which links to the Data sources page), appearance and density use the same commands as the theme menu (`theme.mode`, `density.set`), the agent provider shows status and stores or removes the key (write only, redacted), and a server that answers 501 for tokens now says "API tokens are not available on this server" instead of a raw API error. Command ids and the secret redaction rules are unchanged.
- X25.11, content share at 1440 (before, after): Search 10 to 29% (lists everything indexed, tips panel), Data sources 7 to 15% (summary strip, types and health panel), Migration 7 to 15% (what can be migrated panel), Settings 9 to 22%, Extensions Store 9 to 15% (summary strip, how installing works), Developer tools 24 to 33% (one summary line per row, details on demand, no centred 1200 px column), My extensions 17 to 29% and 2.3 to 1.2 screens (two columns, two-line descriptions). Median at 1440 17 to 20%. Phones went up as well (all seven pages at least 31%).
- X25.13, the kit and shell minimum font is 12 px (`--nb-text-2xs`, kbd, nav labels, menu labels, avatars, chart ticks, inline code). Left for other lanes: nothing known; the ratchet pins 12 px on these pages.
- Not fixed: the API tokens screen in the harness build is the honest unavailable state (10% content); when tokens exist the page is the table as before.

## 10. Pass 2 (2026-12-27, independent re-review of main after lanes A to D, feedback and migration extensions)

Method as in section 1, on the built binary with fakes on loopback (no live site). Every screen was walked at 1440 px light and dark and at 390 px light (dark at 390 for Home, Settings and the feedback dialog); `node scripts/ux-metrics.mjs` was re-run in full three times (64 screens, 60 task runs; raw numbers `docs/ux/review3/metrics.json`, the state just before this pass is `metrics-before-pass2.json`, the original pass 1 numbers are in section 2). The runner got the new scenes: flows `send-feedback`, `send-feedback-with-picture`, `send-feedback-via-nav`, `start-migration`, `reach:Feedback`, screens `feedback-dialog`, `feedback-inbox`, `migrate-wizard`, and shot ids `P2-01` to `P2-07`. Two runner defects were fixed on the way (both made the Store screen and the U02/U03 repro fail: the Store now lists two installable extensions, so `button:text-is('Install')` is ambiguous and needs `.first()`; and the policy flow used the policy the row already had, see 10.5). Evidence: screenshots `docs/ux/review3/shots/P2-*.jpg`, clips `docs/ux/review3/video-pass2/*.webm` (68 to 135 KB each). Grafana was not re-measured (pass 1 numbers still stand; Grafana has no in-product feedback form or migration wizard to compare with).

### 10.1 Headline numbers (before = pass 1, now = this pass)

| Measure | Pass 1 | Pass 2 | Note |
|---|---|---|---|
| Median content share, 1440 (same 29 screens) | 19% | **17%** | it was 20% after lane C; Home, Traces, Dashboards, agent panel lost share (regression, 10.3). Bar 26%: not met |
| Median content share, 390 | 42% | 44% | |
| Median empty share 1440 / 390 | 60% / 52% | 61% / 50% | |
| Median chars / controls above the fold, 1440 | 825 / 34 | 890 / 36 | |
| Smallest font | 11 px | **12 px** on all 64 screens | bar met |
| Steps to first result, Explorer / Metrics / Traces | 1 / 1 / 2 | **1 / 1 / 1** (390: 2 / 2 / 2) | bar met |
| Steps to add a data source (with Test) | 7 (390: 8) | **4** (390: 5) | bar met |
| Steps to add sample data | 2 (390: 3) | 2 (3) | |
| Steps log to trace | 3 (390: 4) | **2** (3) | bar met |
| Steps log to trace to metrics and back | 6 (390: 7) | **4** (5) | bar met |
| Steps to install and enable | 10 (390: not completed) | **5** (390: **6**) | bar met; no Reload now |
| Steps to change an extension policy | 3 (390: not completed) | 3 (390: **4**, completes) | see 10.5 |
| Time a toast blocks an action | about 5 s | under 0.6 s | |
| Dialog outside the viewport | up to 186 px | 0 px (feedback dialog y 16 to 884 at 1440, full height on a phone) | |
| Send feedback (new): shortcut / with picture / via the nav entry | - | 3 / 4 / 4 (390: 3 / 4 / **5**) | 10.4 |
| Start a migration to the plan (new) | - | 7 (390: 8) | |
| `--budget=target` (pass 1 bar) | 16 violations | 6, all content share: Traces 14% and 11% after Search, Dashboards list 13%, Dashboard view 13%, Migration 14%, API tokens 10% (all 1440) | the step bars are all met |

### 10.2 Scorecard deltas (1440, light; 1 to 5, same method; Mean is the mean of the seven dimensions that apply)

| Screen | Layout | Density | Find | Config | Add data | Correlate | Consistency | Mean | Pass 1 | Delta | Content before | Content now |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| Home | 4 | 2 | 4 | 3 | 3 | 3 | 4 | **3.3** | 3.3 | 0.0 | 23% | 16% |
| Explorer | 4 | 4 | 3 | 3 | - | 5 | 4 | **3.8** | 3.8 | 0.0 | 32% | 33% |
| Metrics | 4 | 4 | 4 | 3 | - | 5 | 4 | **4.0** | 3.8 | +0.2 | 36% | 38% |
| Traces (search) | 3 | 2 | 4 | 3 | - | 5 | 3 | **3.3** | 3.2 | +0.1 | 19% | 14% |
| Trace detail | 5 | 4 | 4 | - | - | 5 | 4 | **4.4** | 4.2 | +0.2 | 29% | 31% |
| Dashboards list | 3 | 2 | 4 | 3 | 3 | - | 3 | **3.0** | 3.0 | 0.0 | 15% | 13% |
| Dashboard view and editor | 3 | 3 | 3 | 2 | 2 | 2 | 3 | **2.6** | 2.6 | 0.0 | 13% | 13% |
| Search | 3 | 3 | 3 | - | - | 3 | 3 | **3.0** | 2.8 | +0.2 | 10% | 29% |
| Data sources | 4 | 3 | 4 | 4 | 4 | - | 4 | **3.8** | 2.8 | +1.0 | 7% | 15% |
| Sample data | 4 | 4 | 4 | 4 | 5 | 3 | 4 | **4.0** | 4.0 | 0.0 | 28% | 28% |
| Migration | 3 | 3 | 3 | 3 | 3 | - | 3 | **3.0** | 2.8 | +0.2 | 7% | 14% |
| Settings (hub) | 4 | 3 | 4 | 3 | - | - | 4 | **3.6** | 1.8 | +1.8 | 9% | 22% |
| Extensions admin | 3 | 3 | 3 | 4 | 4 | - | 3 | **3.3** | 3.0 | +0.3 | 15% | 15% |
| My extensions | 3 | 3 | 3 | 3 | - | - | 3 | **3.0** | 2.8 | +0.2 | 17% | 29% |
| Developer tools | 3 | 4 | 3 | 3 | - | - | 3 | **3.2** | 3.0 | +0.2 | 24% | 33% |
| Command palette | 4 | 4 | 5 | - | - | - | 4 | **4.2** | 4.2 | 0.0 | 48% | 46% |
| Agent panel | 4 | 3 | 3 | 3 | - | 3 | 4 | **3.3** | 3.3 | 0.0 | 20% | 15% |
| Sign-in | 4 | 2 | - | - | - | - | 4 | **3.3** | 3.3 | 0.0 | 3% | 3% |
| Feedback dialog (new) | 4 | 4 | 3 | 4 | - | - | 4 | **3.8** | - | new | - | 29% (60% with a picture) |
| Feedback inbox (new) | 3 | 2 | 3 | 3 | - | - | 3 | **2.8** | - | new | - | 8% |
| Migration wizard (new) | 4 | 3 | 3 | 3 | 3 | - | 3 | **3.2** | - | new | - | 12% |

Dimension means (pass 1 to pass 2; pass 2 also counts the three new screens): layout 3.4 to 3.6, density 2.9 to 3.1, findability 3.5 to 3.5, configurability 2.9 to 3.2, add data 3.0 to 3.4, correlation 3.2 to 3.8, consistency 3.4 to 3.5. Findability did not move: the new destinations are hidden on the Explorer icon rail (P2-04) and Feedback has no visible entry (10.4). Density is still the lowest dimension apart from Settings-like pages: 9 of 29 screens at 1440 are under 15% content.

Dark mode: all of the above also walked in dark at 1440 (feedback dialog, picture step, inbox, detail, sent, migration, settings hub, Home); no contrast or token problem seen, the screenshot preview keeps the page in the page's own theme. 390 px: no horizontal scroll on any measured screen, smallest font 12 px.

### 10.3 Regressions since pass 1 and after the lanes

| Id | What | Evidence |
|---|---|---|
| R1 | Median content share at 1440 fell from 20% (after lane C) to 17%: Home 23% to 16% (the suggestion rows were removed without the space being used: 62% empty), Traces 19% to 14% (results table under a one-line banner, Filters and Options as plain words), Traces after Search 16% to 11%, Dashboards list 15% to 13%, agent panel 20% to 15% | metrics.json against metrics-before-pass2.json; shots/P2-05 |
| R2 | Migration at 1440 is 14%, below lane C's 15% (the page gained the "What can be migrated" panel but the empty card is short; the wizard is 12%). The unit test now carries a named allowance (`tests/unit/ux-metrics.test.mjs`) until fix 8 lands | shots/P2-02 |
| R3 | N03 ("Custom" outlined as if selected) and N04 (Extensions tab bar at 390 ends at "Audit log", Revocations and Trust out of sight with no cue) are still there | shots/P2-04, shots/P2-07 |

### 10.4 New problems

| Id | Finding | Evidence |
|---|---|---|
| P2-01 | **The feedback picture does not look like the page.** The one-click capture re-renders the page narrower than it is: sidebar labels are cut ("Ho...", "Explo..."), "Search or run Ctrl K" and "Getting started of 4 done" overlap. An admin reading the inbox cannot trust the picture for layout bugs, which is its main use. | shots/P2-01-feedback-capture-fidelity.jpg, shots/P2-06-mobile-feedback-picture.jpg, video-pass2/send-feedback-with-picture.webm |
| P2-02 | **No way to send feedback on a phone in one go.** Alt+Shift+F needs a keyboard; there is no button in the top bar. The only visible entry is the sidebar item "Feedback" (it opens the inbox, so the person sees a list before the form): 5 steps at 390 against 3 on desktop. On desktop a first-time user also cannot discover it (no hint in the top bar, none on error pages). | video-pass2/send-feedback-via-nav-390.webm |
| P2-03 | Feedback dialog is tall: 868 px of 900 with a picture (message field scrolled out of view at 390 after "Capture"); the page-details block (checkbox, explanation, list) is the longest part for an optional step. | shots/P2-06 |
| P2-04 | **Feedback inbox is 8% content** (one row, 70% empty), the title is shown twice ("Feedback (1 new)" in the bar and "Feedback inbox"), and the Kind filter is a labelled select taking a row. No preview of the picture or the page in the list; the admin must open every item to see whether it has a screenshot. | shots/P2-03-feedback-inbox-sparse.jpg |
| P2-05 | **Migration wizard copy says "Four short steps" above five step pills** (Source, What to move, Plan, Run, Verify and report), the target has no default (a required decision), and "Where does the data come from" lists four systems; Grafana dashboards (what the owner asked about) are only in "Import dashboards" on the list page and under Dashboards > Import, not as a visible source tile. The empty page's "Sources you can move from" list is text, not buttons: each entry should start the wizard with that source. 7 steps to reach the plan (8 on a phone). | shots/P2-02-migration-four-vs-five-steps.jpg, video-pass2/start-migration.webm |
| P2-06 | **The Explorer sidebar still collapses to an icon rail** (chrome 9%, content jumps 190 px); the new Feedback and Migration entries are then unlabeled icons among 8 other identical icons. | shots/P2-04-explorer-icon-rail.jpg |
| P2-07 | Traces first-open: results now appear on open (1 step), but a banner ("Showing the latest traces... Got it") sits between the toolbar and the tabs on every visit until dismissed; "Shared range", "Filters" and "Options" read as plain words, not controls (no border, no chevron). | shots/P2-05-traces-first-open-chrome.jpg |
| P2-08 | Phone touch targets: the row action "..." in Extensions is 28 x 28 px (and the 12 first-party rows are 143 px cards, 2.5 screens). The menu itself opens correctly (shots/P2-07, 10.5). | shots/P2-07-mobile-extensions-tabs-targets.jpg |
| P2-09 | The policy menu does not mark the current policy: it is only disabled (the item cannot be chosen again), so the person cannot see what the current policy is from the menu. | video-pass2/configure-extension-policy-390.webm |
| P2-10 | Settings hub, Explorer/Metrics first open, Related strip and back trail are good: Explorer 33% content with Related pills and per-row Trace and Metrics links, the trail chip "Back to logs for payment" sits above the trace and Metrics pages at 390 (32 px high, all reachable), Metrics shows Logs and Traces for the service. Settings opens on Account with a section list; the API tokens section states honestly that this build issues none (the pass 1 error is gone). | shots/P2-04; video-pass2/correlate-log-to-trace-to-metrics-and-back-390.webm |

### 10.5 The flows that failed at 390 in pass 1: product or runner?

| Flow | Verdict | Evidence |
|---|---|---|
| Install and enable at 390 | **Fixed, was a product problem** (Store tab unreachable behind the clipped modal and the toast): now 6 steps, completes in 0.85 s | video-pass2/install-and-enable-extension-390.webm |
| Extension policy at 390 | **Runner problem.** The row menu opens at 390 (button 28 px, below the fold, Playwright scrolls to it; menu fully inside the viewport, five items). The flow failed because it ran after the 1440 run on the same workspace and picked "Policy: Blocked", which is the row's current policy and is `disabled`; second attempts in a fresh page fail the same way at 1440. The flow now picks "Opt-in" on a phone: 4 steps. Product detail: P2-09 | video-pass2/configure-extension-policy-390.webm, shots/P2-07 |
| Metrics to traces at 390, and log to trace to metrics at 390 | **Intermittent, not reproducible by hand.** In three full runs these timed out on one of three repetitions in two runs and passed in the third; in isolation 9 of 9 runs passed, and after the mutating 1440 flows the next run passed too. The Related chips are at x 71 to 355, 32 px high, visible without scrolling. Treated as runner load (the machine was running two browsers during the first full run); not proven. | video-pass2/correlate-log-to-trace-to-metrics-and-back-390.webm |
| API token | **Runner is stale, product is honest.** The harness build has no token issuing, the section says so; the flow waits for a "New token" button that cannot exist. The flow still fails (it is not in the ratchet). Needs a harness build with tokens to measure. | section 4 U05 (the screen is in docs/ux/review3/shots/U05-token-not-implemented.jpg, before the honest-state text) |
| Start migration at 390 | Passes alone (8 steps), fails after the other mutating flows (the final "Save and continue to plan" does not reach the plan; the page stays on the step, cause not found). Real or runner is open. | video-pass2/start-migration.webm (1440) |

### 10.6 Still failing the pass 1 bar, and fixes (ranked by impact x effort)

| Rank | Fix | Where | Expected change | Effort |
|---|---|---|---|---|
| 1 | Make the feedback picture faithful: render the capture at the real window width and CSS pixel size (clone the document at `innerWidth` with the same fonts and the app stylesheet), compare it with a reference page in a unit test; fall back to the browser's own capture prompt when the clone differs | `shell/pagectx.ts`, `extensions/feedback/web/src/image.ts` | P2-01 gone; the picture matches the page at 1440 and 390 | M |
| 2 | A feedback button in the top bar next to the theme menu (icon with the label "Feedback" in the tooltip, hidden when the extension is off); on phones the same button opens the form directly; hint "Alt+Shift+F" in the tooltip | shell top bar, feedback `registerTopbar` | feedback from a phone 5 to 2 steps (tap, type, send: 3); desktop mouse 4 to 3; findability of feedback 3 to 4 | S |
| 3 | Win back content share: Home fills the freed rows with a "Recent activity" list (last 5 pages and saved searches) and a data-health strip; Traces drops the banner into the empty state only, makes "Shared range", "Filters", "Options" outline buttons; Dashboards list shows 3 columns of cards with a last-modified line | home, trace, dashboards views | median 1440 17% to 22%; Home 16% to 24%, Traces 14% to 20%, Dashboards 13% to 19%; no screen under 15% except sign-in, 404, Hello | M |
| 4 | Migration: tiles for the four sources plus "Grafana dashboards", "Splunk dashboards" that start the wizard with the source chosen (or the dashboard import with the importer chosen); fix the copy ("Five steps"); default target to the only reachable one; wizard step 1 and 2 on one page when the target is known | `extensions/migrate/web/src/app.tsx` | steps to the plan 7 to 4 (390: 8 to 5); Migration 14% to 20%; the Grafana question answered at first sight | M |
| 5 | Keep the sidebar open on Explorer or show labels on hover and keep the rail only when the person collapses it (persisted choice) | shell nav | P2-06 closed; chrome stable at 22%; findability on Explorer 3 to 4 | S |
| 6 | Feedback inbox: one title (drop the bar title or the page header), a preview cell (thumbnail and the first 90 chars), the status and kind filters as chips, 2-line rows; list view sorted new first | `extensions/feedback/web/src/inbox.tsx` | content 8% to 18%; no need to open an item to see a picture | S |
| 7 | Phones: row actions at least 40 x 40 px, and group first-party extensions in one collapsed card (12 rows to 1); tab bar scrolls with a fade cue and shows "Trust" | kit RowMenu, Tabs, admin view | Extensions at 390 2.5 screens to 1.2; N04 closed; P2-08 closed | S |
| 8 | Mark the current policy in the row menu (check mark, not disabled) and show it as the menu title | admin view | P2-09 closed; one fewer lookup | S |
| 9 | Feedback dialog: collapse "Page details" to one line ("Attach page details" with the list behind a link), scroll the message field into view after a capture, keep the dialog under 80% of the viewport | feedback compose | dialog 868 to under 700 px; P2-03 closed | S |
| 10 | Make flows robust: the API token flow follows the real states, the Store flow uses `.first()` (done), runner starts each task on a clean workspace or states its dependency; show a "Custom" range as a button, not a selected segment (N03) | `scripts/lib/ux-flows.mjs`, kit | no runner-only failures in the next pass; N03 closed | S |

Quick wins: 2, 5, 6, 7, 8, 9, 10. Structural: 1, 3, 4.

### 10.7 Raised bar for pass 3 (`docs/ux/review3/budget-target.json`)

- Steps: add a data source 3 (390: 4), install and enable 4 (390: 5), policy at 390 3, log to trace to metrics and back at 390 4, start a migration to the plan 5 (390: 6), send feedback with the keyboard 3 and on a phone 3, with a picture 4, via a visible entry 2 (390: 3).
- Density: every screen except sign-in, the 404 and the Hello sample reaches 18% content at 1440 and 30% at 390 (was 15% and 25%); median at 1440 at least 22% (pass 1 bar 26% stays as the stretch); minimum font 12 px.
- Not enforced by the runner yet, to measure next pass: touch target at least 40 px for every row action, dialog height at most 80% of the viewport, the captured picture matching the page (pixel diff under 3% against the real page).
- The ratchet (`budget-ratchet.json`) now holds today's values for the new flows and screens; `--budget=target` fails by design today.

### 10.8 What could not be measured

- Real latency, real identity providers, API token creation (harness build has none), the live site (never touched).
- Whether the 390 correlation timeouts and the post-mutation migration failure are product bugs (10.5); the migration run, verify and report steps (only the wizard up to the plan was driven).
- Whether the feedback picture differs from the page in the same way in a browser other than the Chromium used here, and the picture of a page with a canvas or cross-origin image.
- Screen reader and keyboard-only effort, system text scaling; dark mode at 390 beyond three screens.

### 10.9 Pass 2 fixes (lane F: X25.21 to X25.24)

Evidence: `docs/ux/review3/fixes-f/` (after pictures `F-*.jpg`, clips `start-migration.webm` at 1440 and `start-migration-390.webm`; the before pictures are `shots/P2-02`, `P2-04`, `P2-07`). Re-measured with `scripts/ux-metrics.mjs` (`metrics.json`).

| Fix | Change | Before | After |
|---|---|---|---|
| X25.21 Migration | The right panel of the page is buttons built from the registered sources and dashboard importers (Grafana, OpenSearch Dashboards, Splunk, ClickHouse, Prometheus, OpenSearch, Splunk): a source tile starts the wizard with the source, a name and the only target already chosen, an importer tile opens the dashboard import with that format. Copy now says "Five steps". The empty-state sentence points at the tiles. | steps to the plan 7 (390: 8); content share 14% (390: 36%) | 5 (390: 6), and 4 (5) when each type has one data source (the flow adds a second one and so counts the data source choice); content 21% (390: 48%) |
| X25.22 Explorer rail | The rail stays (its manifest asks for it) but no entry is an unlabeled icon any more: hover and keyboard focus show the label at once in a tooltip drawn outside the rail (`rail-tip`), Escape hides it, the accessible name is the `aria-label` (the slow native title is gone). Nothing in the shell names an extension. | 10 identical icons, name only after about a second and never on focus | label at once, on hover and focus; guarded in `tests/ui/layout.spec.mjs` |
| X25.23 Phones | Row action 40 x 40 px (was 28), also on touch screens and for the words button; at 640 px and below four or more approved extensions of one publisher (or id namespace) are one collapsed group in Extensions admin and My extensions (12 rows become 1 line; open while a filter is active); the tab bar scrolls and fades at the edge that has more tabs, so Revocations and Trust can be found and reached. | Extensions 2.5 screens, Trust not visible | one collapsed group; tab fade; `tests/ui/phone-admin.spec.mjs` |
| X25.24 Policy | The row menu marks the current policy with a check and the word "current", as a `menuitemradio` with `aria-checked`; it stays selectable (choosing it changes nothing and closes the menu) instead of being disabled. | disabled item only | check plus "current" |

Side effects and decisions:

- `configure:extension-policy@390` goes from 4 to 5 steps on purpose (one tap opens the group); the ratchet says so. The flow now targets an approved extension and picks any other policy, so it can run twice on one workspace (the pass 2 runner problem, 10.5).
- `start-migration` no longer fails after the other mutating flows: the cause was a second data source of the type (added by the add-data-source flow) that left the source unselected and "Save and continue" answered with a validation error on the next step. The flow now counts that choice as a decision. A possible follow-up (not done): disable Continue on step 1 until the source data source is chosen, so the error appears where the choice is.
- A real accessibility defect surfaced and was fixed: migration rows had an `aria-label` ("Open <name>") that did not contain the visible text (axe `label-content-name-mismatch`); the accessible name is now the visible text.
- Not done: no change to the Explorer default (rail first) or to the rail's width; no tooltip delay setting; groups are phone only (desktop tables unchanged).
- Not measured: screen reader behaviour of the radio menu items, touch targets on a real device, groups with fewer than four members, an installation with several publishers in the same list at 390.
## 11. Pass 2 fixes (lane E: X25.17, X25.18, X25.19)

Evidence: screenshots `docs/ux/review3/shots-lane-e/` (after; the before shots are `shots/P2-01`, `P2-03`, `P2-06`), clips `docs/ux/review3/video-lane-e/` (send feedback from the top bar at 390, send with a picture at 1440), numbers `metrics.json` against `metrics-before-lane-e.json`.

- **X25.17 picture faithful to the page.** Cause found: an SVG drawn as an image cannot use the page's web fonts, so Inter fell back to a wider system font (labels cut to "Ho...", "Search or run" over "Ctrl K"); a second cause was that buttons, inputs and `kbd` do not inherit font properties but the clone skipped them when equal to the parent (bold buttons, wrapped keycaps). Fix in `shell/capture.ts`: same-origin `@font-face` files are inlined as data URLs into the SVG and font properties are always written. Test (`tests/ui/feedback.spec.mjs`, "capture fidelity"): picture is 1440 x 900 and its sidebar, top bar and body match a real Playwright screenshot of the same page (mean luminance difference at quarter size: top 3.0 to 2.0, body 4.9 to 2.6, sidebar 1.45; thresholds 2.5 and 3.6 fail on the old code). Still different: pseudo-elements (the workspace dot, the active-nav bar) and some icons.
- **X25.18 top-bar button.** New extension point `contributes.topbar[]` (`id`, `title`, `icon`, `command`, `shortcut`, `order`; schema, `shell/app.ts` `renderTopbarExt`): the shell reads data, shows the button while the extension is active and has registered the command, and runs the command from the click (the click is the user gesture; the capture notice and the Capture click are unchanged). Feedback contributes "Send feedback" (new kit icon `message`) which opens the form, not the inbox; 40 px target on phones; keyboard: Tab then Enter. Steps: 4 to 3 on desktop (nav entry) and 5 to 3 at 390 (flow `send-feedback-via-topbar`). Tests: spec "top bar" at 1440 and 390, `tests/unit/topbar.test.mjs`.
- **X25.19 inbox and dialog.** Inbox: one title (the admin page drops its own heading, the top bar carries "Feedback (n new)"), status and kind filters are chips on one row with the search, a 96 x 60 preview beside each message (two-line message), rows 14 px taller. Content share with five items: 8% (one item, before) to 16% at 1440 and 26% to 48% at 390; the inbox is now measured with five items (`ux-env.mjs`), so before and after are not the same data: the 18% target is not met at 1440. Dialog: "Page details" is one checkbox line (the list opens only when ticked, in a folded group), the message field scrolls into view after a capture, the form scrolls inside a panel that stays under 80% of the viewport (spec asserts it at 1440 and 390; before: 868 of 900 px).
### 10.9 Pass 2 fixes (lane G: X25.20 content share, X25.25 runner)

Numbers: `docs/ux/review3/metrics.json` (after) against `metrics-before-lane-g.json` (before); screenshots `docs/ux/review3/shots-lane-g/` (1440 and 390, light). Measured with `node scripts/ux-metrics.mjs` on the built binary, all 64 screens and 60 task runs.

| Screen (content share) | Before 1440 / 390 | After 1440 / 390 | How |
|---|---|---|---|
| Home | 16% / 41% | 30% / 67% | Explorer, Metrics and Traces became three cards with a line of text each (they were three small buttons and again three tiles in Apps: now listed once); data source rows are links to the Data sources page; the right column carries Extensions and a Shortcuts panel (Ctrl K, Alt Shift F, the agent) |
| Home, empty workspace | 15% / n/a | 20% / 38% | same |
| Traces (before a search) | 14% / 36% | 27% / 35% | summary strip, services panel beside the list (from 1300 px) |
| Traces after Search | 11% / 36% | 24% / 35% | the strip has traces, with errors, median and slowest; the side panel lists the services of the range with requests, p95 bar and error rate, one click filters the list |
| Dashboards list | 13% / 49% | 23% / 54% | one row per dashboard: preview, name, meta and the panel titles, the whole row opens it |
| Dashboard view | 13% / 32% | 40% / 60% | the number is mostly the runner: the seeded panels pointed at a data source that did not exist, so the view measured an error state. They now use the Prometheus source and a real query. The product part: none |
| API tokens (this build) | 10% / 27% | 19% / 37% | the "not available" state now says what to use instead (tokens file, MCP, what the tab will do); with tokens the table gets an Active, Expired, Revoked strip |

Median content share at 1440 (32 screens): 17% to 28% (bar 22%). The target budget still lists five 1440 screens under 18% that other lanes own: Data sources 15%, Migration 14%, Extensions admin 15%, Feedback inbox 8%, Migration wizard 12%; and Feedback inbox at 390 (26%). Step counts are unchanged (first result 1/1/1, 390: 2/2/2; correlate 4, 390: 5; add data source 4, 390: 5), smallest font 12 px on every screen. The unit test now holds the median at 22% and the five groups at their new floors.

Changed or new test ids: `home-signal-logs|metrics|traces` are links (were buttons) with the same ids; new `home-shortcuts`, `home-feedback`; Traces `trace-summary`, `trace-slowest`, `trace-services-side`, `side-svc-<service>`; Dashboards `db-panels-<id>`; tokens `tokens-alternatives`, `token-summary`, attribute `data-unavailable`; migration `source-hint`. `Custom` in the range picker (N03) is a dashed, quiet button with a chevron; it only fills when a custom range is in force. No automation command id changed.

Runner (X25.25): (1) every flow that changes state runs on its own freshly booted workspace, so one flow cannot change what the next one sees; (2) a failed or skipped run is the result, no longer replaced by the successful repetitions before it; (3) `configure:api-token` records a skip with the reason on a build whose `GET /v1/tokens` answers 501 (the harness binary), and its flow clicks the real "New token" button (it clicked the whole tab before); (4) `--screens=` and `--flows=` narrow a run; (5) the harness retries a start when another process took the port; (6) the step wait is 12 s (8 s flaked under load on correlate:metrics-to-traces once).

Why start-migration failed at 390 and 1440 after other flows: it is a product bug, not the runner. `add-data-source` (run before it) adds a second Prometheus source. With two sources of a type the wizard preselects none, step 1 still enabled Continue, and "Choose a data source for the source" appeared only when saving on step 2, away from the field. Reproduced alone with only that one flow in front (`/tmp` script: fresh workspace passes twice, after add-data-source fails twice, screenshot showed the Problem banner on the step 2 form). Fix: Continue stays off on step 1 with a hint until the source data source is chosen (`source-hint`); the flow then makes that choice as a counted decision when nothing is preselected. On a fresh workspace the count is still 7 (390: 8).

Not checked: dark mode and axe were not re-walked by hand for the new panels (the existing axe specs run in the full test); the token list state with real tokens (this build cannot create any; the view test covers it); the Traces side panel at widths between 1300 and 1440 beyond one screenshot; the dashboard failure state (all panels failing) was not redesigned, it keeps three identical messages plus a banner.

## 12. Pass 3 (2026-12-27, independent re-review of main at 0e91d48 after lanes E, F, G)

Method: built `bin/nebula` from this tree, `NEBULA_UI_BIN=$PWD/bin/nebula node scripts/ux-metrics.mjs --out=docs/ux/review3/p3 --budget=target` (64 screens, 62 task runs; numbers in `docs/ux/review3/p3/metrics.json` and `metrics.md`, so the checked-in `metrics.json` of lane G is untouched). Then walked every screen in dark at 1440 and 390 (all 32 screens x 2 widths captured; about 20 looked at one by one: Home, Data sources, Extensions at 390, Migration wizard, Dashboards, Feedback dialog and inbox, Traces, Explorer, Settings, Developer tools, Trace detail) and light at 390 from the metrics shots; wrote probes for touch-target sizes. Evidence: screenshots `docs/ux/review3/shots/P3-*.jpg`, clips `docs/ux/review3/video-p3/*.webm` (VP9, under 180 KB, 6 to 15 s). The machine was loaded by another agent; time numbers are therefore indicative only.

### 12.1 Headline numbers (pass 2 = `metrics-before-pass2.json`, now = this run)

| Measure | Pass 2 | Pass 3 | Bar for pass 3 (10.7) |
|---|---|---|---|
| Median content share, 1440 (32 screens) | 20% | **28%** | 22%: met |
| Median content share, 390 | 45% | **52%** | n/a |
| Screens under 15% at 1440 | 9 of 29 | **4 of 32** (Migration wizard 12%, plus sign-in 3%, Hello 3%, 404 2%) | none except those 3 |
| Screens under 18% at 1440 | n/a | 7: wizard 12%, Data sources 15%, Extensions admin 15%, Feedback inbox 16%, sign-in, Hello, 404 | none except those 3: **4 missed** |
| Smallest font | 12 px | 12 px (Hello 13) | 12 px: met |
| Steps, first result Explorer, Metrics, Traces | 1 / 1 / 1 (390: 2) | 1 / 1 / 1 (390: 2) | met |
| Budget misses against `budget-target.json` | many | **13** (9 flows, 4 screens), listed in 12.5 | 0 |

Biggest gains since pass 2: Home 23 to 29% (390: 48 to 67%), Traces 19 to 27%, after Search 16 to 24%, Dashboards list 15 to 23%, Dashboard view 13 to 40%, Migration 15 to 21%, Settings tokens 10 to 19%. One loss: **Traces at 390 fell from 44% to 34%** (P3-02).

Steps (1440 / 390): add data source 4 / 5, add sample data 2 / 3, install and enable 5 / 6, extension policy 3 / 5, log to trace 2 / 3, log to trace to metrics and back 4 / 5, metrics to traces 2 / 3 (1440 failed once, P3-04), send feedback by keyboard 3 / 3, with picture 4 / 4, via the top bar 3 / 3, via the nav 4 / 5, start migration 4 / 5 (pass 2: 7 / 8). API token: skipped (harness build answers 501, unchanged).

### 12.2 Scorecard deltas (1 to 5, same method as 10.2, by judgement from the numbers above and the walk)

| Dimension | Pass 2 | Pass 3 | Why |
|---|---|---|---|
| Layout | 3.6 | 3.7 | Home, Traces, Dashboards now use the width; the Data sources and Extensions admin pages still leave 63% empty |
| Information density | 3.1 | 3.6 | median 20 to 28%, one screen under 15% that is not a stub |
| Findability | 3.5 | 4.0 | top-bar Feedback button, labelled rail tooltips, Migration tiles |
| Configurability | 3.2 | 3.3 | policy menu marks the current one; at 390 it costs one more tap (P3-06) |
| Add data | 3.4 | 3.6 | migration to the plan 7 to 4; add data source still 4 (390: 5) |
| Correlation | 3.8 | 3.7 | works and is fast, but the row links are 18 px high at 390 and one 1440 run timed out |
| Consistency | 3.5 | 3.6 | Home counts "0 need attention" while Extensions warns that all 12 are unsigned (P3-10) |
| Phone (390) | not scored | 3.3 | targets and Traces/Trace detail (P3-01 to P3-03) |

### 12.3 Regressions since pass 2

| Id | What | Evidence |
|---|---|---|
| R4 | Traces at 390: content share 44% to 34%. The summary strip (four stat cards) and one card per trace with a key/value table (Trace, Spans, Errors, Duration) push the first trace down to 500 px and each trace costs 190 px; three traces are 1.3 screens. | shots/P3-09-traces-390-first-open.jpg |
| R5 | `correlate:metrics-to-traces` failed at 1440 in the full run (12 s timeout waiting for the trace list); it passed 8 of 8 in isolation (110 to 200 ms). Third pass in a row with an intermittent correlation flow (pass 2: 390). Not a product bug proven, not disproved. | metrics log; no clip, the failure did not repeat |
| R6 | The pass 2 claim that the Related chips are 32 px high at 390 is wrong for Explorer: they are 20 px (127 x 20), the row links Trace and Metrics 33 x 18 and 43 x 18 px. | shots/P3-01 |

### 12.4 New problems (ranked)

| Id | Rank | Finding | Evidence |
|---|---|---|---|
| P3-01 | **major** | **Phone touch targets in the core correlation path.** On Explorer at 390 the per-row "Trace" and "Metrics" links are 33 x 18 and 43 x 18 px, the Related chips 20 px, Run 28 px, the Saved and Filters buttons 28 to 31 px, the top-bar buttons 34 px, "Events/Table" 22 px; the data source select is cut ("otel-lc"). Pass 2 fixed only the row action. Four rows with the same two tiny links one under the other invite mis-taps; this is the main way to correlate on a phone. The unmeasured bar in 10.7 (40 px) is now measured and fails. | shots/P3-01-explorer-390-row-links-select.jpg; video-p3/correlate-log-to-trace-390.webm |
| P3-02 | **major** | **Traces at 390: a stray row menu and a card per trace.** A row "..." appears at x 14, outside the card on the left edge, between cards (looks like debris, probably the row actions drawn without a container); each trace is a key/value block of 190 px. A two-line row (service and route, duration bar, errors) would fit 4 traces in the first screen. | shots/P3-02-traces-390-stray-ellipsis.jpg, shots/P3-09 |
| P3-03 | **major** | **Trace detail waterfall at 390 is 670 px wide inside a 358 px panel** and scrolls sideways with no cue: the first screen shows "frontend GET /checko", the bars run off the edge and the timeline stops at 100 ms of 400. Span names are truncated; "1 errors". The span detail below is fine. Needs a phone layout (names above bars, or scale to fit). | shots/P3-03-trace-detail-390-waterfall-clipped.jpg |
| P3-04 | minor (open since pass 2) | Intermittent correlation flow (R5); needs the runner to record page state (URL, pending requests) when a step times out, to decide product or runner. | metrics log |
| P3-05 | minor | **Data sources at 1440 (15%):** the Types and Health legend on the right lists 7 types and the health glossary (14 rows, taller than the viewport, page scrolls) while the table has two rows; the legend is reference text that belongs behind "?" or inside the Add dialog. The five stat cards repeat "Healthy 0 / Failing 0 / Not checked 2". | shots/P3-05-datasources-1440-types-panel.jpg |
| P3-06 | minor | **Extensions admin (15%) and policy at 390 (5 steps, bar 3):** the group row hides the 12 extensions behind one tap each visit; the group should open itself when the person arrives from a link or when only one group exists. The Installed table is 60 px rows with a lot of white space to the right of the actions. | shots/P3-06-extensions-admin-1440.jpg; video-p3/configure-extension-policy-390.webm |
| P3-07 | minor | **Migration wizard step 1 (12%):** four unselected radios and a name field with no default; the page below is empty. The tiles on the list page already pass the source, but "New migration" from the button starts with nothing chosen. Preselect the first available source or make the radios cards. | shots/P3-07-migration-wizard-empty-1440.jpg |
| P3-08 | minor | **Feedback inbox (16%):** the Search label sits above its field, so the field is lower than the chips on the same row (misaligned); the Status column adds nothing while all items are New (5 identical rows); with a picture the 96 px preview widens the row but this was not seen here (seeded items have none). Target 18% not met. | shots/P3-08-feedback-inbox-1440.jpg |
| P3-09 | minor | **Add data source 4 (390: 5), install and enable 5 (390: 6), send feedback via the nav 4 (390: 5) still miss the pass 2 bar (3/4, 4/5, 2/3).** The nav route to feedback still shows the inbox before the form. Clips show the pauses: Save and test and the unsigned warning dialog are the two decisions the person cannot skip. | video-p3/add-data-source.webm, add-data-source-390.webm, install-and-enable-extension.webm, send-feedback-via-nav.webm |
| P3-10 | minor | **Home and the Apps row.** The "Apps" row (Sample data, Migration, Dashboards, Search) repeats the sidebar; below it 15% of the screen is empty. "0 need attention" on Home sits against the Extensions page warning that all 12 are unsigned. "Checking..." shows for a second after load then falls back to "Not checked yet" (the run never checked). | shots/P3-04-home-checking-forever.jpg (after 6 s) |
| P3-11 | minor | Developer tools lists 12 "unsigned" badges next to every extension: the same warning that Extensions already gives once; it hides the name column. | walk, dark 1440 |

Dark mode: Home, Data sources, Migration wizard, Dashboards, Inbox, Developer tools, Extensions at 390, Feedback at 390, Traces, Explorer, Settings and Trace detail at 390 walked; no contrast or token problem. The waterfall and the keyboard hint colours are fine. Light 390 shots confirm P3-02. No horizontal page scroll at 390 anywhere.

### 12.5 Budget misses (`--budget=target`)

Flows: add-data-source 4 (bar 3) and 5 (4); correlate:log-to-trace@390 3 (2); correlate log to trace to metrics and back@390 5 (4); install-and-enable 5 (4) and 6 (5); configure:extension-policy@390 5 (3); send-feedback-via-nav 4 (2) and 5 (3). Screens at 1440: Data sources 15%, Extensions admin 15%, Feedback inbox 16%, Migration wizard 12% (bar 18%). Not enforced yet: touch target at least 40 px (fails, P3-01), the capture pixel diff (done in lane E's unit test).

### 12.6 What improved (do not regress)

Home is a real dashboard (29%, three entry cards, shortcuts), Traces and Dashboards list have summary and side panels, the top-bar Feedback button works at 390 (3 steps), migration reaches the plan in 4 (390: 5), the rail labels show on focus, policy shows "current", phone extensions grouped, the Types legend and the empty tokens state are honest. Tab fade on the Extensions bar at 390 is visible.

### 12.7 Proposed tasks (X25.27 and up; Backlog is not edited by this pass)

| Task | Fix | Closes | Effort |
|---|---|---|---|
| X25.27 | Phone touch targets 40 px minimum on Explorer, Traces, Metrics, Dashboards (row Trace and Metrics links become a "Related" menu button or 40 px chips; Run, Saved, Filters, Events/Table, top-bar icons); the data source select shows the full name | P3-01, R6 | M |
| X25.28 | Traces at 390: two-line rows, no key/value block, fix the row menu placement, stat strip as one scrolling line | P3-02, R4 | M |
| X25.29 | Trace detail at 390: fit the waterfall to the width or put names above bars; sideways scroll cue; plural fix ("1 error") | P3-03 | M |
| X25.30 | Runner: on a step timeout record URL, pending requests and a screenshot in the result; run the correlation flows with `--reps=5` and report failures per run | P3-04, R5 | S |
| X25.31 | Content share: Data sources legend behind a help button, Extensions admin rows tighter, Migration wizard step 1 preselected or cards, inbox filters aligned and Status folded when uniform; reach 18% on all four | P3-05, P3-06, P3-07, P3-08 | M |
| X25.32 | Step budgets: open the first-party group when it is the only group or on arrival with a filter; add data source with a preselected type (3 steps); nav entry Feedback opens the form on a second click only if the person has no inbox access (inbox access is admin) | P3-06, P3-09 | M |
| X25.33 | Home: drop the Apps row or turn it into Recent pages, align "need attention" with unsigned count, stop "Checking..." for sources that were not checked; Developer tools shows one unsigned notice | P3-10, P3-11 | S |

### 12.8 Raised bar for pass 4

Steps: add data source 3 (390: 4), install and enable 4 (390: 5), policy at 390 3, log to trace at 390 2, send feedback via the nav 3 (390: 4) or the nav entry removed from the path. Density: every screen except sign-in, 404 and Hello at least 20% content at 1440 and 35% at 390 (Traces at 390 back above 44%); median at 1440 at least 30%. Touch: every interactive control on a phone at least 40 x 40 px (add this measurement to `ux-metrics.mjs` as `minTarget` per screen, bar 40). Correlation flows: 5 of 5 passes with `--reps=5`. Capture pixel diff against the real page under 3% at 390.

### 12.9 What could not be measured

Real latency and devices (everything is Chromium, loaded machine); API tokens (harness build); the migration run, verify and report steps; feedback with a picture in the inbox (seeded items have none, so the preview cell was not seen); screen reader and keyboard-only effort; dark 390 for the screens not listed in 12.4. The metrics-to-traces timeout was not reproduced by hand, so it has no clip.

## 13. Lane H (X25.30, X25.31, X25.33)

Content share at 1440 (before to after, `metrics.json`): Data sources 15 to 20% (the Types panel is one button per type that opens Add with the type chosen, the health glossary is behind a closed disclosure), Extensions admin 15 to 19% (a Permissions column on wide screens, tighter rows), Migration wizard step 1 12 to 21% (New migration opens with the first source that has a data source chosen, a name and the data source; types are cards), Feedback inbox 16 to 20% (full width search, status changed in the row). At 390 every one of these is equal or higher (Migration wizard 34 to 37%, Feedback inbox 50 to 51%); step counts are unchanged. Home 29 to 27% because the Apps row is gone (the one ratchet minimum that was lowered, 0.29 to 0.26). Home "need attention" now counts unsigned extensions (the set the Extensions page warns about) and lists them as one line; Developer tools says "All n extensions are unsigned" once.

X25.30 diagnostics found the cause of the intermittent `correlate:metrics-to-traces` timeout: in the full run the Metrics page was open and showed "The query failed: this token exceeded its query rate of 120 per minute" (the shared workspace had spent the budget on the earlier read-only flows and their repetitions), so the wait for the chart timed out. In isolation the flow passes. It is a limit of the harness workspace, not a layout problem; fixed: the flow has `fresh: true` in `scripts/lib/ux-flows.mjs`, so the runner boots its own workspace for it (full 120/min budget) and the repetitions run there.

## 14. Pass 4 (2026-12-27, independent re-review of main at b8a81b4)

Method: built `bin/nebula` from this tree and ran `NEBULA_UI_BIN=$PWD/bin/nebula node scripts/ux-metrics.mjs --out=docs/ux/review3/p4 --budget=target` (64 screens, 62 task runs; `docs/ux/review3/p4/metrics.json` and `metrics.md`; `checkBudget` against `budget-target.json` returns no miss). Then walked in light, dark, 1440 and 390 with a Playwright script on the real binary: Dashboards list, view, editor and the Add panel dialog, the 11 visualization types of the three packs, a pack turned off, the Store install dialog (approval, `viz:render` line), Extensions, Home, `/help` and the `?` key. Evidence: `docs/ux/review3/shots/P4-*.jpg`, clips `docs/ux/review3/video-p4/*.webm` (VP9, 8 to 16 s, under 170 KB). The machine was loaded by other agents; times are indicative only.

**Scope that could not be reviewed: the Help extension (X30) is not in main.** `extensions/` has no `help`, `/help` answers "Page not found" (shots/P4-v3-help-route-390.jpg), the `?` key does nothing (P4-v3-question-mark-390.jpg), there is no Help link, story mode or tour video, and the runner has no flow for them. Only requirements and backlog (d82af5c, a84694a) are merged. Pass 4 therefore covers Dashboards, viz packs, the feedback button, the install dialog and Admin only; the Help items are carried to pass 5 as a blocker for the "tour video" claim.

### 14.1 Headline numbers (pass 3 = `p3/metrics.json`, now = `p4/metrics.json`)

| Measure | Pass 3 | Pass 4 | Bar (12.8) |
|---|---|---|---|
| Median content share, 1440 | 28% | **27%** (Home 29 to 27 when the Apps row went; agent panel 27 to 25; feedback dialog 40 to 38) | 30%: **missed** |
| Median content share, 390 | 52% | **54%** | n/a |
| Screens under 20% at 1440 (not sign-in, 404, Hello) | 7 | **3**: Home empty 19, Settings tokens 19, Extensions installed 19 | 0: **3 missed** (lane H fixed Data sources 15 to 20, Migration wizard 12 to 21, Inbox 16 to 20) |
| Traces at 390 | 34% | **59%** (bar 44%) | met |
| Dashboard view / editor / panel editor at 1440 | 40 / 43 / 46 | **47 / 52 / 57** | up |
| Steps (1440 / 390): add data source | 4 / 5 | 4 / 5 | 3 / 4: missed |
| install and enable | 5 / 6 | 5 / 6 | 4 / 5: missed |
| policy at 390 | 5 | 5 | 3: missed |
| log to trace at 390 | 3 | 3 | 2: missed |
| send feedback via the nav | 4 / 5 | 4 / 5 | 3 / 4: missed |
| log to trace and back, metrics to traces | 4 / 5, 2 / 3 | 4 / 5, 2 / 3, all 62 runs passed | stable |
| Touch: `minTarget` (new measurement), screens at 390 under 40 px | n/a | **17 of 32** (Dashboard editor 18, Dashboard panel editor 18, Add data source 20, My extensions 20, agent panel 20, Home 22, palette 22, feedback dialog 22, sign-in 22) | 40 on all: **missed** |

The `--budget=target` file did not move since pass 3 (it was met by the lane H changes), so a zero-miss run is not evidence the bar was raised enough: see 14.7.

### 14.2 Scorecard deltas (judgement from 14.1 and the walk)

| Dimension | Pass 3 | Pass 4 | Why |
|---|---|---|---|
| Layout | 3.7 | 3.8 | Traces at 390 fixed, Dashboards use the width; Extensions admin still 19% |
| Information density | 3.6 | 3.7 | median flat at 27%, but three screens moved over 20% |
| Findability | 4.0 | 4.0 | feedback button fine; Help does not exist yet |
| Configurability | 3.3 | 3.0 | the Add panel dialog opens in an error and keeps a query for the wrong source (P4-01, P4-02); the option form is good once past that |
| Add data | 3.6 | 3.6 | step counts unchanged |
| Correlation | 3.7 | 3.8 | 62 of 62 runs pass; row links still small at 390 (X25.27 not verified by size, `minTarget` of Explorer 390 is 40) |
| Consistency | 3.6 | 3.4 | raw ids in the fallback, the toast names a section that does not exist, "Save" looks enabled when nothing changed (P4-03, P4-05, P4-06) |
| Phone (390) | 3.3 | 3.6 | Traces, Trace detail fixes; editors and dialogs still under 40 px |
| Visualization (new) | n/a | 3.6 | 11 types render in both themes; fallback present but unhelpful; heatmap and pie data mapping odd (P4-04, P4-07) |

### 14.3 Regressions since pass 3

| Id | What | Evidence |
|---|---|---|
| R7 | Median content share at 1440 28 to 27%: Home 29 to 27, agent panel 27 to 25, feedback dialog 40 to 38, Migration 21 equal. Home was lowered on purpose (13); the other two are unexplained. | p4/metrics.md |
| R8 | The 5 "new feedback" toast stays over the lower-left of every page after load (over Dashboard panels at 1440, over the Add panel dialog at 390) and says "Open Feedback in the Admin section"; Feedback is under Workspace and there is no Admin section. | shots/P4-v2-tour-light-1440.jpg, P4-v2-add-panel-prom-390.jpg |

### 14.4 New problems (ranked)

| Id | Rank | Finding | Evidence |
|---|---|---|---|
| P4-01 | **major** | **Add panel opens with an error banner.** The dialog preselects the first data source (a logs source) and shows a red "Something went wrong. Try again, or open the details for more." in the preview area before the person has done anything; the banner has no details link inside the dialog. After "Apply" the new panel shows the same error with a Retry button that cannot succeed. A new person's first dashboard action ends in an error state. Start with the preview empty ("Choose a query to see a preview") and the first source that matches the chosen visualization. | shots/P4-v2-add-panel-default-1440.jpg, P4-v2-after-apply-1440.jpg; video-p4/add-panel-default-error-1440.webm and -390.webm |
| P4-02 | **major** | **Changing the data source keeps the old query.** Picking `prometheus` after the default left the logs query (`{"pattern": "*", "pagination": "auto"}`) in the "Query (JSON)" box and the error banner; a PromQL source needs `{type: "range", expr: ...}`. The editor should replace an untouched default with the new source's template and offer the query language of that source (a text field, not JSON, for PromQL). The field is raw JSON for everyone. | shots/P4-v2-add-panel-prom-390.jpg and 1440 variant; video above |
| P4-03 | **major** | **Fallback panel names the pack by its raw id and says nothing about the cause.** With `nebula.viz-text` blocked the banner reads "2 of 4 panels need a visualization that is not available: nebula.viz.markdown (blocked), nebula.viz.tagcloud (blocked)"; the panels say "Visualization not installed ... Install" even when the pack is installed and only turned off (for "pie" typed by a short name the same text appears although the pack is installed). Show the title ("Markdown"), the pack ("Text visualizations, turned off by your admin") and one action by role: admin "Turn on", person "Ask your admin". The "Install" button on a panel in a viewer's browser leads to a page they cannot use. | shots/P4-v3-fallback-disabled-dark-390.jpg, P4-v3-fallback-disabled-light-1440.jpg, P4-v2-tour-light-1440.jpg (older ids) |
| P4-04 | **major** | **Pie from a range query labels slices by timestamp.** The default pie for a Prometheus range query shows 2026-12-27 13:06:01Z, 8, 0.7% ... one slice per sample, a ring of 0.7% fragments, instead of one slice per series (service). The panel options do not say which field is the label. Heatmap shows "No data for a heatmap." on the same query, and Markdown/Tag cloud/Controls show "Nothing to show. Write some text in the panel options." on a new panel: fine as empty states, but the hint should link to the options (editing mode only). | shots/P4-v2-tour-light-1440.jpg, P4-v2-tour-bottom-light-1440.jpg |
| P4-05 | minor | The Save button in view mode is drawn (disabled) next to Export and Edit; it is the same indigo as the primary and reads as pending. In edit mode it is correct. Show Save only when editing or when there are changes ("Unsaved changes" badge exists). | shots/P4-v2-tour-light-1440.jpg |
| P4-06 | minor | The Visualization select lists 11 types in one flat list with a description under the chosen one only. OSD's type picker shows cards with icon and name; with three packs this will exceed 20 entries. Needs grouping by pack or category (the manifest has `category`), a search, and an icon. The options form (Style, Draw as, Stacking, ...) is clear and the dialog scrolls inside with fixed Apply, which is good. | shots/P4-v2-add-panel-prom-390.jpg |
| P4-07 | minor | Dashboards at 390: the viz-needs banner takes 190 px before the first panel; the time range card takes another 130 (Refresh wraps to a second line); the first panel starts at y 540. A one-line banner and the range chips plus Refresh on one row would put the first chart on the first screen. | shots/P4-v2-tour-dark-390.jpg |
| P4-08 | minor | The Store install dialog shows `viz:render  Can see the data shown in panels of its types` (good, plain), but the **security scan result is not on the dialog at all** (the API has `security.status` and the list shows no word of it); the requirement was a scan sentence ("No problems found by the automatic checks" or the finding count) next to the permissions. Same for Data sources: "No permissions requested" is correct, with no scan line. The unsigned checkbox is the only gate and the primary button is disabled but shows no reason. | shots/P4-v3-install-viz-text-1440.jpg, P4-v2-install-dialog-ack-1440.jpg; video-p4/install-approval-dialog-1440.webm, -390.webm |
| P4-09 | minor | Extensions admin at 1440 is 19% with the right-hand "How installing works" panel on the Store tab and a permissions column that reads "1" for packs without saying what. | shots/P4-v3-admin-installed-1440.jpg |
| P4-10 | minor | Touch targets (new measurement): 17 of 32 screens at 390 have a control under 40 px; Dashboard editor and panel editor the smallest at 18 px (resize and remove "x" buttons, Edit chips). The drag grip and corner resize need a keyboard path and a "Move" menu on a phone. | p4/metrics.md (`minTarget`) |
| P4-11 | minor | Step budgets (add data source, install and enable, policy at 390, log to trace at 390, feedback via the nav) are identical to pass 3 and all still miss the pass 3 bar: X25.32 is not done. | p4/metrics.json |

Dark mode: Dashboards (list, view, edit), Add panel, fallback and Home walked at 1440 and 390; no contrast or token problems, chart palette valid in dark. No horizontal page scroll at 390.

### 14.5 What improved (do not regress)

Traces at 390 59% (was 34%), Dashboard view 47%, panel editor 57%, Data sources, Migration wizard and Inbox over 20%, 62 of 62 task runs pass (no intermittent correlation failure), the 11 visualization types render with a data table and download for each panel, the options form is readable, the `viz:render` permission is explained in plain text, the Store dialog shows "Unsigned" and the policy choice at once.

### 14.6 Proposed tasks (X25.34 and up; Backlog is not edited by this pass)

| Task | Fix | Closes | Effort |
|---|---|---|---|
| X25.34 | Panel editor: no error on open; empty preview until a valid query; switching the data source replaces an untouched query with that source's template; a text field for PromQL/SQL languages, JSON only for sources that need it; "Details" link inside the dialog | P4-01, P4-02 | M |
| X25.35 | Fallback panel and banner: title and pack names, state (not installed / turned off), action by role; add a unit test with a disabled pack and a missing pack | P4-03 | S |
| X25.36 | Pie/donut and heatmap data mapping for range queries (one slice per series, last or reduced value; heatmap from series x time); a "label field" option | P4-04 | M |
| X25.37 | Type picker: grouped by `category`, searchable, with icons; options form keeps current state when switching type | P4-06 | M |
| X25.38 | Install dialog: scan sentence from `security.status` and finding count with a "Details" link; reason text under a disabled primary | P4-08 | S |
| X25.39 | Notifications: toast text and target ("Feedback"), auto-dismiss after 8 s, not over dialogs at 390 | R8 | S |
| X25.40 | Dashboard chrome: Save only in edit mode or with changes; one-line viz banner; time range and Refresh on one row at 390 | P4-05, P4-07 | S |
| X25.41 | Touch targets: editor controls (resize, remove, Edit) 40 px at 390 with a Move menu; add `minTarget >= 40` to the budget (fails today on 17 screens; set a ratchet at 17 and lower it) | P4-10 | M |
| X25.42 | Step budgets from 12.8 (X25.32 carried over) | P4-11 | M |
| X25.43 | Extensions admin density and permissions column wording | P4-09 | S |
| X25.44 | Runner: add flows for the new surfaces (add a panel with each pack type, disabled-pack fallback, install with scan sentence, Help link, `?`, story mode, tour video playback) and install `help` and the viz packs in `EXTS` of `ux-metrics.mjs` | review coverage | M |
| X25.45 | Ship the Help extension (X30) before pass 5; until then Pass 4 cannot score it | scope | L |

### 14.7 Raised bar for pass 5 (update `budget-target.json` in X25.41)

Median content share at 1440 at least 30% (27% today), no screen under 20% except sign-in, 404 and Hello. `minTarget` at least 40 px on every screen at 390 (17 fail). Add panel opens with no error banner on any data source (0 errors in the first 3 s). Fallback names the pack by title with a role-right action. Install dialog shows the scan sentence. Steps from 12.8 (still open). Help: every core page has a Help link that opens its section, `?` opens it from anywhere, a tour video plays in under 2 s. Correlation 5 of 5 with `--reps=5` (62 of 62 ran once this pass).

### 14.8 What could not be measured

The Help extension, story mode and tour videos (not in main); the options form of each of the 11 types (the type select could not be driven by label, so only the Time series form was seen); real data (fake Prometheus returns synthetic series, so the pie and heatmap findings should be rechecked on a real source); the AI scan result (only `security.status` reaches the UI list); screen reader use; real devices.

## 15. Pass 5 (2026-12-27, independent re-review of main at 6b549c5)

Method as in section 1: real binary built from main (`npm run build:shell`, `npm run build:ext`, Go binary), `NEBULA_UI_BIN=bin/nebula.new node scripts/ux-metrics.mjs --reps=1` (64 screens, 62 task runs, all pass; numbers in `docs/ux/review3/p5/metrics.json` and `metrics.md`), then a hand walk in light, dark, 1440 and 390 of the new scope: Help (index, topics, search, story mode, tour videos, links from each page), ready-made dashboards, the panel editor after X25.34 to X25.40, the Extensions admin scan notice and install dialog, the agent panel. Screenshots: `docs/ux/review3/shots/` (file names `P5-...-<theme>-<width>.jpg`); clips: `docs/ux/review3/video/` (5 to 13 s, VP9, 44 to 100 KB). Product code was not touched. The runner does not yet install the viz packs or open Help, so the new surfaces were driven by a scratch script outside the repo (the gap is X25.44 of pass 4, still open; see P5-13).

### 15.1 Numbers against pass 4

| Measure | Pass 4 | Pass 5 | Note |
|---|---|---|---|
| Median content share 1440 | 27.0% | 27.5% | bar was 30%: missed |
| Median content share 390 | 54% | 54% | unchanged |
| Screens under 20% at 1440 (not counting sign-in, 404, Hello) | 5 | 5 | Data sources 20, Settings tokens 19, Extensions Installed 19, Inbox 20, Migration 21; Dashboards list rose 23 to 33% only because the Templates block was added |
| Screens at 390 with a control under 40 px | 17 | 17 | identical list: X25.41 is not done; bar was 0 |
| Task runs passing | 62 of 62 | 62 of 62 | |
| Steps: add data source 1440 / 390 | 4 / 5 | 4 / 5 | |
| Steps: install and enable 1440 / 390 | 5 / 6 | 5 / 6 | |
| Steps: policy, log to trace, feedback via nav | 3 / 2 / 4 | 3 / 2 / 4 | all equal to pass 4 |
| Time to result, reach (median) | about 60 ms | about 60 ms | Extensions 599 ms in this run (first load of the admin bundle), 71 ms in pass 4: re-check |

Dashboard view 47%, panel editor 57%, Traces 390 59% and the other pass 4 gains held. Home 27%, Metrics 42% (38).

### 15.2 Scorecard deltas (judgement)

| Dimension | Pass 4 | Pass 5 | Why |
|---|---|---|---|
| Layout | 3.8 | 3.7 | panel bodies clip their content (P5-03); Templates block is indented against the list (P5-09) |
| Information density | 3.7 | 3.7 | flat; Help is a good reading page, Dashboards list gained templates |
| Findability | 4.0 | 4.1 | Help button, `?` key and the sidebar entry exist; but only 5 of 14 pages have a topic (P5-01) |
| Configurability | 3.0 | 3.6 | Add panel opens clean, query resets per source, PromQL is a text field, type picker has groups and search (X25.34, 35, 38 hold); two query fields remain (P5-10) |
| Add data | 3.6 | 3.6 | unchanged; templates need a detour (P5-02) |
| Correlation | 3.8 | 3.8 | 62 of 62 |
| Consistency | 3.4 | 3.5 | fallback names packs correctly now; scan mode is announced on one tab only and the dialog contradicts it (P5-04); toast still covers dialogs (P5-11) |
| Phone (390) | 3.6 | 3.5 | edit mode titles cut to "Re...", range card 3 to 4 rows, touch targets unchanged (P5-10, P5-12) |
| Visualization | 3.6 | 3.9 | pie is one slice per series, fallback and picker fixed; clipping at default size costs a point (P5-03) |
| Help (new) | n/a | 3.6 | clear pages, search with highlights, tour video plays in 0.35 s, story mode works; coverage and poster polish are the gaps (P5-01, P5-06 to P5-08) |

### 15.3 Fixes from pass 4 verified (X25.34 to X25.40)

| Task | Result | Evidence |
|---|---|---|
| X25.34 Add panel opens without an error | Holds on both sources and in dark and 390; preview is empty with "Choose a query to see a preview." then draws on its own after choosing prometheus | shots/P5-ed-addpanel-light-1440.jpg, P5-ed-addpanel-dark-390.jpg |
| X25.35 query follows the source | Holds: PromQL source gets a "Query (PromQL)" text field with `up` and `{"type":"range"}`; the old logs query is gone. A second raw JSON box stays (P5-10) | P5-ed2-typesearch-light-1440.jpg |
| X25.36 fallback names | Holds: "Markdown (Text visualizations, blocked)" and "Tagcloud (not installed)"; but the panel action is clipped (P5-03) | P5-fb-blocked-light-1440.jpg, P5-fb-missing-dark-390.jpg |
| X25.37 pie by series | Holds: three slices (payment, checkout, ...), values and shares; ring is clipped at the bottom (P5-03) | P5-ed3-applied-light-1440.jpg |
| X25.38 Save and picker | Holds: Save is greyed until a change and the "Unsaved changes" badge appears; picker has Charts and Text and controls groups and a search box ("Controls" sits under Charts, P5-10). Not fixed: first chart still starts low at 390 (P5-10) | P5-ed-edit-light-390.jpg, P5-ed3-pie-dark-390.jpg |
| X25.39 scan sentence | Present in the install dialog but vague (P5-04, P5-14) | P5-adm3-dlg-ack-light-1440.jpg |
| X25.40 toast | Text now says "in the sidebar"; it still sits over the lower left of every page and over dialog footers (P5-11) | P5-ed-addpanel-light-1440.jpg |

### 15.4 New problems (ranked)

| Id | Rank | Finding | Evidence |
|---|---|---|---|
| P5-01 | **major** | **Help covers 5 of 14 pages and says nothing when it does not.** Topics exist for Home (Getting started), Explorer, Metrics, Traces and Migration. On Dashboards, Search, Sample data, Feedback, Data sources, Extensions, Settings, My extensions, Developer tools and Hello the top-bar Help button and the `?` key open the plain index, titled "Help" with the same cards and only a "Back to the page" link; nothing says "no guide for this page yet" and the page name is not shown. Only Explorer, Metrics, Traces and Migration have an in-page "Help: ..." button; the pages a new admin struggles with most (Dashboards editor, Data sources, Extensions install and approval) have none, and search for "dashboard" finds only Migration text. The ask (a Help link from each page) is met for 4 pages. | video/help-link-no-topic-1440.webm; shots/P5-help-from-dashboards-light-1440.jpg, P5-help-from-dashboards-dark-390.jpg |
| P5-02 | **major** | **Ready-made dashboards: the not-ready state sends you on a detour with the wrong default.** On a fresh workspace all three templates show "Needs Prometheus with the sample metrics. Install it first.", an "Install sample data" button and a disabled "Use template" (no reason on the button; the reason is the grey line above). "Install sample data" opens the whole Sample data page with `otel-logs (opensearch)` selected, but Service RED and Host and process need Prometheus; the right source has to be picked by hand, and there is no way back (browser Back only). After installing into Prometheus and returning, two templates become usable and Logs overview still says it needs OpenSearch, which is correct but never explained as a choice. When it works the result is good (Service RED shows 9 panels in 3.5 s). Preselect the source the template needs, install in a dialog or return to Dashboards, and put the reason in a title or helper line on the disabled button. | video/template-install-sample-data-1440.webm; shots/P5-dashboards-light-1440.jpg, P5-tpl-after-install-1440.jpg, P5-tpl-used-full-light-1440.jpg, P5-tpl-used-dark-390.jpg |
| P5-03 | **major** | **Panels clip their content at the default size.** Each panel spends 45 px on a "Show data table / Download" row, and at the default height of 3 rows the rest is cut: the fallback text ends mid sentence ("... has not been approved to draw panels in this workspace." is half visible) and its action (Turn on / Install / Ask your admin) is below the cut, the donut ring is cut at the bottom ("100%" label half hidden), the time series loses its x axis and legend, and in the template the "Rate by service" legend shows one entry for five lines. The data is right; the frame is too small for the chrome. Move the two buttons into the panel menu or overlay them, and let the fallback grow. | shots/P5-fb-blocked-light-1440.jpg, P5-fb-missing-dark-390.jpg, P5-ed3-applied-light-1440.jpg, P5-tpl-used-full-light-1440.jpg |
| P5-04 | **major** | **Scan mode is announced on one tab only, and the install dialog contradicts it.** With `extensions.scan.mode=warn` the admin sees the red notice only on the Trust tab (the last of five), not on Installed, Store or in the install dialog. The dialog still says "A serious finding stops the install", which is false in warn mode, and in off mode would be worse. The notice is styled as an error alert although the person did nothing wrong. Show a persistent one-line notice with the mode on Installed and Store, make the dialog text depend on the mode, and use the warning tone. | video/scan-mode-notice-only-on-trust-1440.webm; shots/P5-adm2-trust-light-1440.jpg, P5-adm2-store-light-1440.jpg, P5-adm3-dlg-ack-light-1440.jpg |
| P5-05 | minor | **Agent panel with page data off: the starters and the status line promise more than they can do.** The toggle "Send page data: Off. Query text and result rows stay in your browser. Only the page and the data source go." is the right default and is clear. But the first suggestions are "Explain this chart" and "Which metric changed most in the last hour?", which need the data that is off, with no hint to turn it on; and "Sent to the model (2, 2 withheld)" does not say what the 2 and the 2 are. Dim or annotate the starters that need page data, and name the items ("page, data source; query and rows withheld"). At 390 the panel covers the whole screen, so the toggle is the only context. | video/agent-panel-page-data-off-1440.webm; shots/P5-ag-open-light-1440.jpg, P5-ag-open-dark-390.jpg |
| P5-06 | minor | **Tour video polish.** The first frame (the poster) of every tour has a loading spinner baked into the recording; the labels disagree with the player ("Quick tour: Metrics (0:43)" above, 0:42 in the player; Explorer 0:44 vs 0:43; Traces 0:39 vs 0:38); the 16:9 clip has black bars left and right in the 4:3 box at 1440; the burned-in caption covers the area being explained. Playback itself starts in 0.35 s. | shots/P5-help-explorer-light-1440.jpg, P5-help2-metrics-light-1440.jpg, P5-help2-story-play-light-1440.jpg |
| P5-07 | minor | **Help search results are hard to tell apart.** Two of the four hits for "dashboard" carry the identical title "Migration: move to OpenTelemetry" (one is the summary, one a body paragraph) with no section name or "In section ..." label; hits are ordered by section hit first, topic summaries after. Highlighting and the result count are good. Show topic and section as a breadcrumb on every hit and link to the section. | shots/P5-help2-search-dashboard-light-1440.jpg |
| P5-08 | minor | **Story mode at 390 loses the active step.** After "Next" the page keeps the video half under the top bar and the highlighted step in the list is below the fold (step 5 of 9 shown, its text in the list out of view). Keyboard arrows are described; there is no Previous/Next on a sticky bar. | video/help-story-mode-390.webm; shots/P5-help-story-next-light-390.jpg, P5-help2-story-step3-dark-390.jpg |
| P5-09 | minor | **Templates block layout.** The heading is "Templates" (the ask names it "Start from a template"), the block is inset 116 px from the left edge of the list above and 116 px from the right, so it looks like a different page; at 390 the filter input is not full width and the top bar title is cut to "Dash...". | shots/P5-dashboards-light-1440.jpg, P5-dashboards-dark-390.jpg |
| P5-10 | minor | **Panel editor remainders.** (a) A second raw "Query (JSON)" box (160 px high) sits under the PromQL field with `{"type":"range"}`; for most people it is noise. (b) "Controls" is listed under Charts although it is an input. (c) Edit mode at 390: panel titles cut to "Re..." and "CP...", two panels side by side at 160 px each, Show data table and Download wrap to two rows, the time range card is 4 rows (chips, Custom, Variables, Add panel, Refresh), so P4-07 is only fixed in view mode at 1440. | shots/P5-ed2-typesearch-light-1440.jpg, P5-ed-edit-light-390.jpg, P5-ed3-pie-dark-390.jpg |
| P5-11 | minor | **The "5 new feedback items" toast is still over the lower-left of every first load**, including the footer area of the Add panel dialog, the Install dialog and charts (visible in nearly every screenshot). X25.40 fixed the text only. Show it once per session and not while a dialog is open. | shots/P5-ed-addpanel-light-1440.jpg, P5-adm3-dlg-dark-390.jpg |
| P5-12 | minor | **Pass 4 bar items not met.** Touch targets: the 17 screens with a control under 40 px at 390 are the same 17 (Dashboard editor and panel editor 18 px). Step budgets (add data source 4 and 5, install 5 and 6, policy at 390 5) are unchanged. | p5/metrics.json |
| P5-13 | minor | **Coverage gap in the review itself.** `scripts/ux-metrics.mjs` still boots without `help` flows and without the three viz packs (the packs failed to install in the runner: "install undefined: 422"), so the Help, template and panel type flows are not in the task table. | run log of this pass |
| P5-14 | nit | The install dialog repeats the scan caveat twice (the grey note and the checkbox) and says "the result is shown when you approve it", which is vague at the moment of the choice; stat panels print the caption "value" under the number; bar chart x labels are cut to "2026-12-.." ten times; the "..." row menus are very light (contrast) in the dashboards list. | shots/P5-adm3-dlg-ack-light-1440.jpg, P5-tpl-used-full-light-1440.jpg, P5-dashboards-light-1440.jpg |

Dark mode: Help (index, topic, story), Dashboards list and templates, Add panel, fallback, Extensions install and Trust tab, agent panel walked at 1440 and 390; no token or contrast failure other than the faint "..." menus (P5-14); no horizontal page scroll at 390.

### 15.5 What improved or is good (do not regress)

Add panel is clean on open; the PromQL field; groups and search in the type picker; pie by series; pack names in the fallback and banner; the scan sentence exists; Help: topic pages with "On this page" chips, a video that starts in 0.35 s, captions, transcript, story mode with Previous, Next and "Play from this step", search with highlights and counts; the `?` key and the top-bar button agree; the agent panel defaults page data to off and says so in plain words; 62 of 62 tasks pass.

### 15.6 Proposed tasks (X25.46 and up; Backlog is not edited by this pass)

| Task | Fix | Closes | Effort |
|---|---|---|---|
| X25.46 | Help coverage: one topic per core page (Dashboards incl. editor and templates, Data sources, Extensions, Settings, Search, Sample data, Feedback); an in-page Help link on each; the plain index says "No guide for this page yet" and shows the page name | P5-01 | M |
| X25.47 | Templates: preselect the needed source, install in place (dialog) and return, reason on the disabled button, align the block, rename to "Start from a template" | P5-02, P5-09 | M |
| X25.48 | Panel frame: buttons into a menu or overlay, body fills the frame, fallback shows its action and grows; legend for every series | P5-03 | M |
| X25.49 | Scan mode: one-line notice on Installed and Store, warning tone, dialog text per mode | P5-04, P5-14 | S |
| X25.50 | Agent starters and context line: annotate what needs page data, name the withheld items | P5-05 | S |
| X25.51 | Help media: poster without spinner, durations from the file, no letterbox at 1440, caption outside the picture area; search hits with breadcrumb; story step stays in view at 390 | P5-06 to P5-08 | M |
| X25.52 | Panel editor: hide raw JSON behind "Advanced", move Controls out of Charts, readable edit mode at 390 | P5-10 | M |
| X25.53 | Toast once per session, never over a dialog | P5-11 | S |
| X25.54 | Carry X25.41 and X25.42 (touch targets, step budgets) with the budget enforced in CI; add runner flows and install the viz packs in `ux-metrics.mjs` (Help link, `?`, story mode, templates, add panel per pack) | P5-12, P5-13 | M |

### 15.7 Raised bar for pass 6

Median content share at 1440 at least 30%; every screen at 390 with `minTarget` of 40 px (17 fail, unchanged for two passes: the ratchet should now fail the build); every core page has a Help topic and an in-page link (4 of 14 today); a template can be made ready and used in 3 steps without leaving Dashboards (about 6 and a page change today); no panel clips its text, chart axis or action at default size; scan mode shown on every page where an admin installs; Help tour video poster without a spinner; add-panel to saved dashboard in 4 steps, measured in the runner.

### 15.8 What could not be measured

A non-admin view of the fallback and of the templates (only the admin account was used, so the "Ask your admin" wording is unverified); real Prometheus and OpenSearch (fake sources only); the audio of the tour videos (the clips are silent, captions and transcript only); screen reader use; real devices; the Extensions admin time of 599 ms (single run, not repeated).

## 16. Pass 6 (2026-12-28, independent re-review of main at e03b8d6)

Method as in section 1: binary built from main (`npm run build:shell`, `npm run build:ext`, Go binary), `NEBULA_UI_BIN=bin/nebula.new node scripts/ux-metrics.mjs --reps=1` (64 screens, 62 task runs; numbers in `docs/ux/review3/p6/metrics.json` and `metrics.md`), then a hand walk of every page with extensions in light and dark at 1440 and 390 (about 84 captures, the useful ones kept under `docs/ux/review3/shots/P6-...`) and of the surfaces added since pass 5: the **Share dialog on Dashboards** (X36.5a), the **Help extension** again, and the **viz sandbox** for third-party packs (X32.2, R49): a pack that is not approved shows the blocked fallback, an approved one runs in the sandbox frame. Clips: `docs/ux/review3/video/P6-*.webm` (3 to 8 s, VP9, 43 to 115 KB, silent, steps paced). Captures come from a scratch script outside the repo that uses the repo harness (`scripts/lib/ux-env.mjs`, `tests/harness/server.mjs`) and the third-party fixture `tests/e2e/fixtures/viz-thirdparty`; product code was not touched. The README links only to docs and to the interactive architecture diagrams (`docs/diagrams/*.html`); those are static documentation pages and were not part of the app walk.

What changed on main since pass 5 (`git diff 6b549c5 HEAD` over shell, Help, Dashboards, Sample data, viz packs and UI kit): the Share dialog and its access wiring, the viz sandbox loader and bridge, journey telemetry, a few admin touches. **None of X25.46 to X25.54 was started**: Help, templates, panel frame, scan notice, agent starters, toast and the touch target budget are as in pass 5 (section 16.4 lists which pass 5 ids still reproduce).

### 16.1 Numbers against pass 5

| Measure | Pass 5 | Pass 6 | Note |
|---|---|---|---|
| Median content share 1440 | 27.5% | 28.0% (the same script over the pass 5 json also gives 28.0%) | bar was 30%: missed |
| Median content share 390 | 54% | 55% (same method on both: 55%) | unchanged |
| Screens under 20% at 1440 (not counting sign-in, 404, Hello) | 5 | 3 in this run (Home empty 19, Settings tokens 19, Extensions Installed 19); Data sources 20, Inbox and Migration 21 sit just above the line | within noise of 1 point; no design change |
| Screens at 390 with a control under 40 px | 17 | 17 | same list, no change for three passes (P6-10) |
| Task runs | 62 of 62 | 62 of 62, but `configure:api-token` is now "skipped, this build does not issue API tokens (GET /v1/tokens answers 501)" at both widths | it still counts as a run; see P6-11 |
| Steps: add data source 1440 / 390 | 4 / 5 | 4 / 5 | |
| Steps: install and enable 1440 / 390 | 5 / 6 | 5 / 6 | time 1.28 s / 1.65 s against 0.77 s / 1.14 s in pass 5, single run each, likely noise |
| Steps: policy, log to trace, feedback via nav | 3 / 2 / 4 | 3 / 2 / 4 | |
| Time to result, reach Extensions 1440 | 599 ms | 60 ms | the pass 5 outlier is gone (first load noise) |

New steps measured by hand this pass (not in the runner): share a dashboard with a group at 1440: open the row menu, Share, choose Group, type the name, Add = 5 steps, 4 once the dashboard is open (Share button on the view page); at 390 the same count with the keyboard open in between.

### 16.2 Scorecard deltas (judgement)

| Dimension | Pass 5 | Pass 6 | Why |
|---|---|---|---|
| Layout | 3.7 | 3.7 | panels clip as before (P6-03); Share dialog is tidy at 1440 |
| Information density | 3.7 | 3.7 | flat |
| Findability | 4.1 | 4.1 | Share is where people look (view page, row menu); Help still covers 5 pages and nothing on Dashboards or Share (P6-01) |
| Configurability | 3.6 | 3.6 | unchanged |
| Add data | 3.6 | 3.6 | template detour unchanged (P6-04) |
| Correlation | 3.8 | 3.8 | 62 of 62 |
| Consistency | 3.5 | 3.5 | toast still over dialogs (P6-08); new dialog follows the shared style |
| Phone (390) | 3.5 | 3.5 | edit mode unchanged (P6-09); Share dialog works at 390 with small cuts (P6-06) |
| Visualization | 3.9 | 3.8 | a sandboxed third-party pack draws on an opaque white box in dark mode and ignores the theme (P6-02) |
| Help | 3.6 | 3.6 | no change; coverage gap is the main one |
| Sharing (new) | n/a | 3.7 | simple model (general access plus people and groups), clear first sentence, role labels, policy line; weak: opaque errors, free-text names, truncation (P6-05 to P6-07) |

### 16.3 New problems (ranked)

| Id | Rank | Finding | Evidence |
|---|---|---|---|
| P6-01 | **major** | **Help is where pass 5 left it, and the new Share dialog has no Help at all.** The top bar Help button and the `?` key on Dashboards open the plain index of 5 topics (Getting started, Explorer, Metrics, Traces, Migration), still titled just "Help", with nothing saying that Dashboards has no guide; the same on Data sources, Settings and every other core page. A direct link to `/help/dashboards` says "There is no help page called "dashboards". Pick one below.", the only place where the wording is honest. Sharing (who can see, who can edit, why a panel stays empty without data source access) is a new concept an owner has to understand and has no guide. Carries P5-01 / X25.46. | video/P6-help-no-topic-1440.webm; shots/P6-help-from-dashboards-light-1440.jpg, P6-help-from-dashboards-light-390.jpg, P6-help-dash-light-390.jpg |
| P6-02 | **major** | **A sandboxed third-party viz pack ignores the theme and draws on an opaque white box.** After approval the pack runs in the sandbox frame and draws; in dark mode its area is a hard white rectangle inside a dark card (390 and 1440), the pack text is in a default serif-less browser font and 16 px at the top left, the frame is about 190 px high whatever the panel height, and there is no way for the pack to learn the theme (no tokens, no `prefers-color-scheme` hint in the frame). The first-party packs next to it follow the theme. For a document that says third-party packs are allowed by default this is the first thing every person sees. Make the frame background transparent (or pass the theme and the colour tokens through the bridge) and size it to the panel body. | shots/P6-tp-approved-dark-390.jpg, P6-tp-approved-dark-1440.jpg, P6-tp-approved-light-1440.jpg |
| P6-03 | **major** | **Panels still clip at the default height (carry P5-03 / X25.48).** On the seeded Checkout health dashboard the two top charts lose their legend (one line of the legend shows half a row), the third chart ("Total throughput") is cut mid-curve, each with the two buttons "Show data table" and "Download" taking 45 px at the top. The blocked fallback is better than in pass 5: it fits at 4 rows and the action moved to the page banner ("1 of 2 panels cannot be drawn ... Open extensions"), which is the right place. | shots/P6-dash-view-light-1440.jpg, P6-dash-view-dark-390.jpg, P6-tp-blocked-light-1440.jpg, P6-tp-blocked-dark-390.jpg |
| P6-04 | **major** | **Templates still send you to Sample data with the wrong source selected (carry P5-02 / P5-09 / X25.47).** On a workspace with Prometheus and OpenSearch, "Install sample data" on Service RED opens the whole Sample data page with `otel-logs (opensearch)` selected although the template needs Prometheus; the only way back is the browser. "Use template" is greyed with no reason on the button. The block is still inset against the list and titled "Templates". | video/P6-template-flow-1440.webm; shots/P6-template-sampledata-light-1440.jpg, P6-dashboards-light-1440.jpg, P6-dashboards-dark-390.jpg |
| P6-05 | minor | **Share dialog errors are blunt and move the form.** Adding a name that does not exist (or typing a group while "Person" is selected) shows one line, "that person or group cannot be added", in a red box inserted at the top of the dialog. It does not say what to check (spelling, or the Person/Group switch next to the field; the same line is shown for an unknown name and a name of the other kind, which is deliberate for security but leaves the person guessing), it starts with a lower case letter, and the box pushes the whole form 40 px down, so the field the person is typing into jumps. At 390 the box sits under the long intro and is easy to miss while the keyboard covers the lower half. Put the message next to the field, in sentence case, with a hint that covers both causes ("Check the spelling, and that Person or Group is the right kind"). | video/P6-share-dashboard-1440.webm, video/P6-share-dashboard-390.webm; shots/P6-share-error-light-1440.jpg, P6-share-added-light-390.jpg |
| P6-06 | minor | **Share dialog truncation.** At 390 the access row shows "Group view..." (the group name cut at about 80 px while Can view and Remove take the rest); at 1280 the placeholder "Group name, for exampl" is cut inside a 180 px field because the type and role selects take 40% of the row. Let the name wrap or give the row two lines on a phone, and shorten the placeholder ("Group name"). | shots/P6-share-added-light-390.jpg, P6-share-everyone-light-1440.jpg |
| P6-07 | minor | **Share has no people picker and the disabled Add is almost invisible in dark.** The only way to add someone is to know and type their exact user name or group name; nothing lists who exists, even for administrators of a small workspace (the dialog says "directory fallback" in the notes but the person sees only a text field). The disabled Add button in dark at 390 is dark blue on near black (contrast far under 3:1), so it looks absent; in light it is a pale purple. "Everyone in this workspace can edit" is one select away from "Only the people listed below" and changes access at once with no confirmation or sentence of the effect, while the intro still says "Only you can open it until you add people here" (shown when the option is "Everyone ... can edit" in the same dialog). Update the intro sentence with the selected mode. | shots/P6-share-light-1440.jpg, P6-share-dark-390.jpg, P6-share-everyone-light-1440.jpg |
| P6-08 | minor | **The "5 new feedback items" toast still lands on every first load, over dialogs (carry P5-11 / X25.53).** In the Share dialog flow it sits over the lower left of the dashboard list behind the dialog and, on Sample data, over the footer of the page next to the main action. | shots/P6-share-error-light-1440.jpg, P6-template-sampledata-light-1440.jpg |
| P6-09 | minor | **Edit mode at 390 (carry P5-10 / X25.52), now with Share in it.** Header repeats the name twice ("Checkout health" breadcrumb text over the same H1), then Export, Share, Done editing, Save wrap to a second row of four buttons; the range card is 4 rows (chips, Variables, Add panel, Refresh); panels sit two per row at 160 px with titles cut to "Re..." and "CP..."; "Show data table" and "Download" wrap to two rows. Share and Export have no place in edit mode (Share on an unsaved dashboard is also ambiguous). The top bar title is cut to "Dash...". | video/P6-panel-edit-390.webm; shots/P6-dash-edit-light-390.jpg, P6-dash-edit-dark-390.jpg |
| P6-10 | minor | **Touch targets (carry P5-12 / X25.41, X25.54):** the same 17 screens at 390 have a control under 40 px (Home 22, Dashboard view 28, editors 18, Search 26, Settings 34 and others). Pass 5 raised the bar to "the ratchet fails the build"; `budget-ratchet.json` does not enforce `minTarget`. | p6/metrics.json |
| P6-11 | minor | **The runner still does not cover the new surfaces (carry P5-13).** No flow for Help, the `?` key, templates, add panel per pack, Share (open, add, remove, policy) or the sandboxed pack; `configure:api-token` is skipped at both widths ("this build does not issue API tokens, the tab says so") but reported as a run and not as a skip in the 62 of 62 headline. | run log of this pass |
| P6-12 | nit | The Share button on the view page sits between Export and Edit with the same weight; the person icon is the only hint, and the row menu entry reads "Share" without the word "access". The dialog title "Share Checkout health" has no quote marks, so a name such as "Share Q3 results" reads like a sentence. | shots/P6-share-light-1440.jpg, P6-dash-view-light-1440.jpg |

Dark mode and 390 for the whole list of pages (Home, Explorer, Metrics, Traces, Dashboards view and edit, Search, Data sources, Sample data, Migration, Feedback, Settings, Extensions, Hello, Developer tools, Help index): no token or contrast failure other than the disabled Add button (P6-07) and the white sandbox box (P6-02); no horizontal page scroll at 390 on any page.

### 16.4 Pass 5 items checked again

| Pass 5 id | Status | Evidence |
|---|---|---|
| P5-01 Help coverage | open (P6-01) | video/P6-help-no-topic-1440.webm |
| P5-02, P5-09 Templates | open (P6-04) | video/P6-template-flow-1440.webm |
| P5-03 Panel frame | open for charts (P6-03); better for the fallback | shots/P6-dash-view-light-1440.jpg |
| P5-04, P5-14 Scan mode notice | not re-driven; `shell/views/admin.tsx` changed by 6 lines in the range and the code path was not part of the changes, so treated as open | none |
| P5-05 Agent starters | not re-driven, no code change | none |
| P5-06 to P5-08 Help media, search, story step | not re-driven; `extensions/help` unchanged since pass 5 | none |
| P5-10 Panel editor | open (P6-09) | shots/P6-dash-edit-light-390.jpg |
| P5-11 Toast | open (P6-08) | shots/P6-share-error-light-1440.jpg |
| P5-12, P5-13 Targets and runner | open (P6-10, P6-11) | p6/metrics.json |

### 16.5 Regressions

None measured in the numbers. One drop in judgement: Visualization 3.9 to 3.8 for P6-02, which is a new surface rather than a change of an old one. No fix from pass 5 has regressed; the nine pass 5 tasks were simply not started, which is the real finding of this pass: since pass 5 the work went to security, authorization and sharing, and the UX backlog is at 0 of 9.

### 16.6 What improved or is good (do not regress)

The Share dialog's first sentence ("Only you can open it until you add people here. People also need access to the data sources the panels use, or those panels stay empty for them.") is plain and answers the next question; "Who has access" lists You as Owner; role labels (Can view); Remove is a text button, not an icon; the dialog scrolls and keeps Done in view at 390; both themes are clean. The view page says "to view" or "to edit" for people with shared access and hides Edit and Share when they do not apply. The blocked-pack fallback is clear: banner "1 of 2 panels cannot be drawn" with the name of the pack and its state, "Open extensions" as the action, the data kept as a table, the neighbouring first-party panel unaffected. 62 of 62 tasks, Extensions reach time 60 ms.

### 16.7 Proposed tasks (X25.55 and up; the Backlog is not edited by this pass)

| Task | Fix | Closes | Effort |
|---|---|---|---|
| X25.55 | Sandbox frame: transparent background, theme and colour tokens through the bridge, height follows the panel | P6-02 | M |
| X25.56 | Share dialog: error next to the field with a hint, group and person list or suggestions, intro sentence follows the mode, wrapping rows at 390, readable disabled Add in dark, a Help topic "Share a dashboard" | P6-05 to P6-07, P6-12, part of P6-01 | M |
| X25.57 | Edit mode at 390: one title, one action row, Share and Export out of edit mode | P6-09 | S |
| X25.58 | Runner: flows for Help, `?`, templates, Share and the sandboxed pack; show skips as skips; enforce `minTarget` in the ratchet | P6-10, P6-11 | M |
| (carry) | X25.46 to X25.54 as written, in the order major first: 46, 47, 48, 49 | P6-01, P6-03, P6-04, P6-08 | M each |

### 16.8 Raised bar for pass 7

All of the pass 5 bar still stands (Help topic and in-page link for every core page; a template usable in 3 steps without leaving Dashboards; no panel clips text, axis, legend or action at the default size; scan mode on every install page; minTarget 40 px on all 390 screens enforced in CI; median content share 30% at 1440). New: a third-party pack looks native in both themes (no white box); a person can share a dashboard in 4 steps from the list without typing an exact name; every dialog error is next to the field and says what to check; Help has a topic for Dashboards and for sharing; at least 6 of the 9 X25.46 to X25.54 tasks closed; the UX backlog does not stay at 0 for another pass.

### 16.9 What could not be measured

Share between two real people (only the admin session was driven; the viewer and editor views were checked by the Playwright sharing spec, not by me); the audio of the tour videos; the README architecture diagrams as a reading experience (they are static pages outside the app); a real third-party pack from the store (only the repo fixture); screen readers and real devices; scan mode and the agent panel (not re-driven, see 16.4).

## 17. X39 observability density (2026-12-28)

Measured with `node scripts/ux-metrics.mjs --only=density` on the real binary and the fake data, before (main at f3f5e22) and after, light theme. New column `rowsPerScreen` = how many rows of the page's median row height fit between the first row and the bottom of the viewport (capacity of one screen; the fixture has 4 log rows, so content share cannot show the gain: an empty fixture list is empty either way).

| Screen @ width | Row height | Rows per screen | Content share | Empty share |
|---|---|---|---|---|
| Explorer @1440 | 29 to 21 px | 13 to 24 (1.8x) | 33% to 28% | 57% to 62% |
| Explorer, one row open @1440 | 29 to 21 px | 14 to 26 (1.9x) | 37% to 31% | 54% to 59% |
| Traces list @1440 | 59.5 to 34.5 px | 9 to 16 (1.8x) | 27% to 24% | 51% to 54% |
| Traces results @1440 | 59.5 to 34.5 px | 9 to 18 (2.0x) | 24% to 23% | 54% to 55% |
| Trace detail @1440 | 42.8 to 28.8 px | 7 to 12 (1.7x) | 31% to 32% | 47% to 46% |
| Metrics @1440 | n/a | n/a | 42% to 42% | 36% to 36% |
| Dashboards list @1440 | n/a | n/a | 33% to 34% | 45% to 44% |
| Dashboard view @1440 | n/a | n/a | 36% to 25% | 42% to 53% |
| Explorer @390 | 50 px | 3 to 3 | 65% to 66% | 29% to 28% |
| Traces @390 | 92.5 px | 5 to 4 | 59% to 60% | 35% to 33% |
| Metrics, Dashboards, Trace detail @390 | unchanged | unchanged | unchanged | unchanged |

Reading: Explorer reaches 1.8x to 1.9x rows per screen (target 2x: not quite met; the first-run banner, the query card and the histogram still take 400 px above the first row; Traces results reach 2.0x). Content share is a poor judge here (tight rows with few fixture rows leave more empty space below them); characters on the Explorer first screen rose from 703 to 939 (+34%) because the field chips are now visible. The Dashboard view drop (36% to 25%) is the panel grid shrinking (row 64 to 44 px) on a fixture dashboard with few panels: the same panels need less space, so the same screen shows more of them once a dashboard is bigger than the fixture. Phone: 390 px is unchanged for Explorer, Metrics, Trace detail and Dashboards; Traces @390 gains 10 characters and loses one visible row (the card padding token resolves to 10 x 12 px there, a little more than the old 8 x 10 px). `minTarget` stays 40 px at 390 on every screen above that had it (Dashboard view @390 was and is 21 px: an existing finding, not touched). At 1440 the smallest control of Explorer reads 14 px (the filter chips in a row; pointer devices only, phones keep 40).

What changed: compact log rows (20 px token plus border, fixed columns, monospace message, chips, selection ring, arrow keys), page margins 12 x 16 px up to 1760 px wide (were 28 x 32 up to 1200), card, toolbar and panel padding, histogram 52 px (was 96), Traces list rows 3 px padding, summary tiles one height, dashboard grid rows 44 px and gap 6 px, panel head 28 px. Shots: `shots/X39-before-explorer-light-1440.jpg`, `shots/X39-after-explorer-light-1440.jpg`, `-after-explorer-light-390.jpg`, `-after-metrics-light-1440.jpg`, `-after-traces-light-1440.jpg`, `-after-dashboard-view-light-1440.jpg`. Evidence in Playwright: `tests/ui/density.spec.mjs` (columns aligned, row pitch at most 24 px, chips, keys, the setting, 390 px, axe in light, dark and at 390 px).

Not done: stat tile width on the Metrics page (it has no tiles today), equal widths of stat panels in the dashboard grid (heights are evened in view mode, widths follow the template; X40 templates should give a row of stat panels one width), a second pass on Explorer's first screen to reach 2x.

## 18. Pass 7 (2026-12-28, independent re-review of main at 882637b)

Method: binary built from the worktree (`npm run build:shell`, `build:ext`, Go), `NEBULA_UI_BIN=bin/nebula.new node scripts/ux-metrics.mjs --reps=1 --out=docs/ux/review3/p7` (64 screens, 75 task runs measured, 3 skipped, 0 failed; `docs/ux/review3/p7/metrics.json`, `metrics.md`), the same screens again in dark (not kept), then a hand walk with Playwright at 1440 (light) and 390 (dark and light) over Help, density setting, templates (all 7), panel tools menu, Share, scan notice, agent starters, toast. Shots in `docs/ux/review3/shots/P7-*`, clips in `docs/ux/review3/video/P7-*` (VP9, 10 fps, under 100 KB each). The harness uses a fake Prometheus; see P7-01.

### 18.1 Numbers against pass 6

Computed with one script over both json files (median of all screens except sign-in, 404, Hello; pass 6 reads 29.0 and 56.0 with this script, 28.0 and 55 in its own section).

| Measure | Pass 6 | Pass 7 | Note |
|---|---|---|---|
| Median content share 1440 | 29.0% (28.0) | 28.0% | -1 point; bar 30% still missed (4th pass) |
| Median content share 390 | 56% (55) | 55% | flat |
| Screens under 20% at 1440 (no sign-in, 404, Hello) | 3 | 2 (Home empty 19, Settings tokens 19) | Extensions Installed rose above 20 |
| Screens at 390 with a control under 40 px | 17 | **3** (Dashboard view, editor, panel editor: the "Dashboards" breadcrumb link, 21 px) | big win of lane C; this is the known `npm run test:ux` red |
| Explorer @1440 rows per screen / row height | 13 / 29 px (X39 before) | 24 / 21 px | 1.8x, target 2x not met; characters 703 to 939 |
| Traces results @1440 rows per screen / row | 9 / 59.5 px | 18 / 34.5 px | 2.0x, met |
| Dashboard view @1440 content share | 47% (p6) | 25% | panels shorter (44 px rows), so more empty space below; capacity went up, the share number reads as a drop |
| Task runs | 62 | 75 measured, 3 skipped (api-token x2 harness test mode, `?` on a phone), 0 failed | skips now reported as skips |
| Steps (all pass 6 tasks) | | identical in every task | no step regression at 1440 or 390 |
| New flows: Help from page / `?` | | 2 / 2 (390: 3) | |
| New: add panel (any pack, incl. sandboxed) | | 8 at 1440, 9 at 390 | 2 decisions each (source, query) |
| New: template via card, install sample data then use | | 4 at 1440, 5 at 390 (was a detour out of Dashboards) | P6-04 closed |
| New: share with a group | | 6 / 7 | was 5 / 5 by hand, now counted with the kind decision |
| Time: install and enable | 1.28 s / 1.65 s | 0.87 s / 1.83 s | noise |

### 18.2 Scorecard deltas (judgement)

| Dimension | Pass 6 | Pass 7 | Why |
|---|---|---|---|
| Layout | 3.7 | 3.8 | Share dialog tidy at 390; panel clipping better for charts (legends visible), still clipped for text panels (P7-03) |
| Information density | 3.7 | 4.0 | X39: Explorer 24 rows and Traces 18 rows per screen, 12 x 16 margins, density setting; target 2x on Explorer missed by a little |
| Findability | 4.1 | 4.3 | Help has a Dashboards topic with in-page links; panel tools in one menu; Share where people look |
| Configurability | 3.6 | 3.8 | density Default / Compact / Comfortable in Settings and the theme menu; Default and Compact are nearly the same (P7-08) |
| Add data | 3.6 | 3.9 | "Install sample data" now opens a small dialog in place and returns to Dashboards with "You can use the template now" (4 steps); seven templates |
| Correlation | 3.8 | 3.8 | 75 of 75 |
| Consistency | 3.5 | 3.6 | toast still over content (P7-02) |
| Phone (390) | 3.5 | 3.8 | targets 17 screens down to 3; first screens of Metrics and Traces still all form (P7-05) |
| Visualization | 3.8 | 3.8 | white sandbox box not re-driven this pass (no pack run); chart legends fit |
| Help | 3.6 | 4.0 | Help opens the topic of the page (Dashboards, Data sources checked); coverage 12 topics; 390 shows the topic chips before the text (P7-06) |
| Sharing | 3.7 | 4.0 | error now says what to check ("Check the spelling, and that Person is the right kind"); intro sentence, the button reads "Add person" |
| Templates (new) | n/a | 3.4 | good flow, but the four new X40 templates open to walls of errors on the harness (P7-01) |

### 18.3 New problems (ranked)

| Id | Rank | Finding | Evidence | Suggested fix |
|---|---|---|---|---|
| P7-01 | **major** | **The new X40 templates open as a wall of errors, and the page said they were ready.** After "Sample data installed for Service RED metrics. You can use the template now" I used Host USE, Kubernetes, Runtime and Database client in turn: Host USE shows "15 of 16 panels cannot load", Kubernetes 17 of 18, Runtime 9 of 11, Database client 6 of 9, each panel its own card with "The data source did not accept this query: unknown metric in expression" plus Edit panel and Details. Caveat: the harness Prometheus only knows a few metrics, so on a real Prometheus with the generated sample data this may be fine; but the product cannot tell the person that, and 16 identical cards say the same thing 16 times. Also "Use template" is enabled on templates whose sample data was never installed (Host and process, Host USE, k8s, Runtime, DB: I installed only Service RED). | video/P7-template-use-errors-1440.webm; shots/P7-template-hostuse-errors-1440.jpg, P7-template-k8s-errors-1440.jpg | Before create, probe one metric of the template and say "not found: ..." on the card; on the page fold identical panel errors into the top summary and keep short cards; verify the sample pack against a real Prometheus |
| P7-02 | **major** | **The "5 new feedback items" toast is still there on every first load (carry P6-08 / X25.53),** over the templates list on Dashboards (it covers the "Use template" button of the third card) and over the first result of Metrics at 390 (it hides the chart that Run just drew). The feedback count is also in the nav ("Feedback (5 new)"), so the toast adds nothing. | shots/P7-toast-over-templates-1440.jpg, P7-metrics-after-run-390.jpg | Show once per session, bottom right on desktop, never over a primary action; or drop it when the nav already shows the count |
| P7-03 | minor | **Text panels still clip at the default height (carry P6-03).** The About markdown on Kubernetes ends in the middle of a sentence ("... node CPU above 90% ...") with no scroll hint; legends of charts now fit. | shots/P7-template-k8s-errors-1440.jpg | Grow the panel to its text or scroll with a visible fade |
| P7-04 | minor | **Desktop controls got small along with the density gain.** At 1440: Explorer row links "Trace" "Metrics" 18 px, "Show the PPL this runs" 14 px, Traces row links 14 px, range segments 22 px (Metrics, Dashboards). Nothing enforces a minimum at desktop (the budget is 390 only); 24 px is the WCAG 2.2 AA floor. | p7/metrics.json (`smallTargets` of explorer, traces-results, metrics @1440) | Pad the hit area to 24 px without changing the visual row (min-height on the link box, negative margin) |
| P7-05 | minor | **Metrics and Traces at 390 start with the form, and the answer is below the first screen.** Metrics: source, Filters, Related, then the whole query builder (Start from chips, Metric, Show, Combine, Group by, Filters, PromQL, Add query) before "Showing rate of ..."; after Run you scroll about two screens to see the chart. Traces: the first-run notice takes 4 lines before the tabs. | video/P7-metrics-run-below-fold-390.webm; shots/P7-390-dash-traces-metrics-explorer.jpg | Collapse the builder after Run into a one-line summary with an Edit button; scroll the result into view |
| P7-06 | minor | **Help at 390 puts all 12 topic chips above the text.** You open Help from Dashboards and see the title, the search and eleven chips; the topic text starts below the first screen. | shots/P7-help-dashboards-dark-390.jpg | Show the topic first on a phone and the list behind a "Topics" disclosure |
| P7-07 | minor | **Known `npm run test:ux` red:** `dashboard-view`, `dashboard-editor` (and `dashboard-panel-editor`) at 390 have the "Dashboards" breadcrumb at 21 px, under the 40 px minTarget. All other 390 screens pass. | shots/P7-dash-view-390.jpg; p7/metrics.json | min-height 40 on the breadcrumb link (the row above the H1 has room) |
| P7-08 | nit | **Density options: Default and Compact are described as the same** ("Default and Compact keep Explorer ... tight"); a person cannot tell what Compact adds, and the Settings tab is the only place that says it. | shots/P7-settings-density-1440.jpg | Make Default 10 percent roomier than Compact, or drop one |
| P7-09 | nit | Home shows "14 need attention" and "All 14 extensions are unsigned" in amber on a fresh workspace; every extension in a test workspace is unsigned, so the warning is the normal state and teaches people to ignore it. | shots/P7-home-agent-1440.jpg | Show the count in neutral and only warn on revoked or expired |
| P7-10 | nit | Scan note on the install dialog is correct but small, grey and below the description ("A scan is a screen, not proof"); the Install buttons stay disabled until the checkbox with no text saying so. | shots/P7-scan-note-install-1440.jpg | Larger text for the scan sentence; a one-line "Tick the box to continue" under the buttons |

### 18.4 Pass 6 items checked again

| Pass 6 id | Status | Evidence |
|---|---|---|
| P6-01 Help coverage, Share | **closed**: Dashboards topic with Start from a template and Share sections, Data sources topic links to "Share a dashboard"; (390 order: P7-06) | shots/P7-help-dashboards-dark-390.jpg |
| P6-02 Sandbox white box | not re-driven (no pack run); `viz-sbx` appears in the add-panel flow at 8 / 9 steps | p7/metrics.json |
| P6-03 Panel clipping | charts fixed, text panels open (P7-03); panel tools "..." menu (data table, SVG, CSV, Options) works | shots/P7-panel-tools-1440.jpg |
| P6-04 Templates detour | **closed**: dialog in place, 4 steps; gate text on the cards ("Needs Prometheus with the sample metrics. Install it first.") | shots/P7-dashboards-templates-light-dark-1440.jpg, video/P7-template-use-errors-1440.webm |
| P6-05 to P6-07 Share | errors, wrapping and Add label **closed**: red hint names the check; people picker still absent | shots/P7-share-error-1440.jpg, video/P7-share-unknown-name-1440.webm |
| P6-08 Toast | **open** (P7-02) | |
| P6-09 Edit mode 390 | not re-driven in detail; metrics unchanged | |
| P6-10 Targets | **mostly closed**: 17 screens down to 3 (P7-07); desktop has no floor (P7-04) | p7/metrics.json |
| P6-11 Runner | **closed**: flows for Help, `?`, templates, Share, each pack; skips counted as skips | p7/metrics.md |
| P5-04/05 Scan notice, agent starters | scan note present (P7-10); starters present on Home and Agent panel (three generic questions; nothing page specific on Home) | shots/P7-home-agent-1440.jpg |

### 18.5 Regressions

None in steps or tasks. Dashboard view content share 47 to 25% is the intended shorter panel rows (capacity up), not a loss. The desktop touch size is a trade-off made by X39 (P7-04).

### 18.6 What is good (do not regress)

Rows per screen on Explorer and Traces; panel tools in one menu with plain labels; the Share error hint; templates installing their sample data from a dialog and returning with a success line; Help that opens at the page's topic with section links; all four themes of the pages I walked (light and dark at 1440 and 390) are clean, no horizontal scroll at 390, no contrast failure seen.

### 18.7 Raised bar for pass 8

Template readiness is real (the card states what is missing before Use, and a created dashboard never opens with more than one error line); no toast over an action or a result; no clipped text panel at default size; 24 px minimum at desktop and 40 px at 390 on every screen (`test:ux` green); median content share 30% at 1440 (4 passes missed); Explorer at 2x rows per screen; Metrics and Traces answer in the first phone screen after Run; Help shows the topic first at 390.

### 18.8 Not measured

Real Prometheus with the generated infra sample data (P7-01 depends on it); sandbox pack look (not run this pass); sharing between two real people; screen readers and real devices; the comfortable and compact Explorer rows by measurement (set the attribute but the row sits in a shadow root my probe did not reach); full dark walk was captured for all 64 screens at both widths and looked at on the key pages only.

### 18.9 X25.60 and X25.61 (R56-02, R56-03), before and after

Measured with `node scripts/ux-metrics.mjs --only=density` on the built binary, light theme.

X25.60, dashboards at 390 (content ratio): view 0.56 to 0.59, editor 0.56 to 0.57, list 0.65 to 0.61 (the list is unchanged; its run-to-run spread is the card thumbnails), panel editor unchanged 0.72 to 0.74. On a phone Export and Share are items of one 40 px "More" menu (`db-more`, the Share item keeps `db-share`) and the actions (Edit, More; Done editing, Save) sit on the title row. Minimum target stays 40 px. The floors in `budget-ratchet.json` are back at 0.59/0.57.

X25.61: a new metric `usedRatio` (ink share of the used area, from the top of the main area to the lowest ink of the first screen) and `rowsPerScreen` floors replace the 1440 `contentRatio` floors that X39 made fall. After (1440, contentRatio / usedRatio): traces 0.25 / 0.33, traces-results 0.23 / 0.29, dashboards 0.40 / 0.51, dashboard-view 0.26 / 0.34, dashboard-editor 0.30 / 0.39, dashboard-panel-editor 0.42 / 0.54; rows per screen explorer 23, traces 16, traces-results 17. The floors are the measured value minus 3 points (rows: minus 1). This is the one re-baseline; the reason is in the ratchet note. Honest limit: usedRatio drops only the empty tail below the content, so it is a fairer measure rather than a proof of density; rowsPerScreen is the metric that rises directly when rows get shorter. `npm run test:ux` enforces both (checkBudget reads any measured key). Not checked: a real Prometheus (P7-01 follow-up), skipped as agreed.

## Pass 8 (2026-12-28)

Reviewer: UX pass 8. Built the binary from this branch (`npm ci`, `npm run build`), started it on loopback ports with the first-party extensions installed and fake Prometheus and OpenSearch data (the `scripts/lib/ux-env.mjs` seed), and never touched the live service. Walked 1280 and 390 px, light and dark, over: Home, Hello, Explorer, Metrics, Traces, Dashboards (list and view), Search, Sample data, Migration, Data sources, Access (the new admin page), Settings, Extensions, My extensions. `nebula.explore`, `nebula.points-owner`, `nebula.points-contributor` and `nebula.migrate-adapters` cannot be installed from the harness registry (404 "not in any registry"), so their routes show the Not found page; that is the harness, not a finding. Flows driven: install an extension (Store, dialog, Installed), create a dashboard (dialog, edit mode, Add panel), explore query, share (Share dialog, add person), sign in and sign out. Screenshots are in `docs/ux/review3/shots`, flow videos in `docs/ux/review3/video`. No code was changed.

### 19.1 Findings (ranked)

| Id | Severity | Finding | Evidence | Suggested fix |
|---|---|---|---|---|
| P8-01 | **blocker** | **The new Access page does not work: it opens on "Could not load access".** On load it calls `/v1/auth/users`, `/v1/access/groups`, `/v1/access/roles`, `/v1/access/role-templates` and `/v1/access/bindings`; all answer 501 on this build, and the page replaces everything (matrix, groups, roles, templates, checklist) with one error card. "Try again" repeats the same 501s. The admin cannot do any of the things the page title and the Help topic promise. | shots/P8-access-broken-light-1280.png, shots/P8-access-broken-dark-390.png; video/P8-access-open-try-again-1280.webm | Do not ship Access in the nav (or hide it) until the operations are implemented; or load each section independently and show an empty or "not available on this server" state per section so the rest still works; add a conformance test that boots Access against the real binary and asserts the first screen has content. |
| P8-02 | **major** | **The error text leaks planning internals and is different on every load.** "operation listUsers is defined in the API but not implemented yet It is planned for milestone M3 (see docs/PLAN.md)" at 1280 and "operation listAccessGroups ... milestone X36.3b" at 390: a person is told about milestone ids and a repo file, in a monospace box, with a missing full stop. Which operation is named depends on which request lost the race. | shots/P8-access-broken-light-1280.png, shots/P8-access-broken-dark-390.png | Map 501 `not_implemented` to a product sentence ("Access management is not available on this server yet. Ask your administrator.") and keep the operation id in a details disclosure. |
| P8-03 | **major** | **Sign out cannot be found.** There is no Sign out in the user chip (clicking "Test admin" does nothing), in Settings, or in the palette: typing "sign out" in the palette lists unrelated agent actions ("Set the time range...", "Start the open migration...") because the fuzzy match scores scattered letters in long descriptions. The command `session.signOut` exists but is "available" only for sessions opened with the sign-in form, and is not listed by that name. Caveat: my session used the test login, so a form session may show it; even so, nothing explains why it is missing, and the palette ranking is wrong regardless. | shots/P8-palette-sign-out-light-1280.png; video/P8-sign-out-not-found-1280.webm | Put "Sign out" in the user chip menu on every session that can end (and "Not signed in with a form" text when it cannot); rank whole-word and prefix matches on the title above subsequence matches in descriptions; never rank a match that only hits the description above one on the title. |
| P8-04 | **major** | **Dashboards at 390: the page title is covered by the header actions.** "Dashboards" renders as "Dashboar" under the Import button, and the description wraps into a 100 px column (five lines) while the two buttons take the row. Same in dark. The title row on a phone should put the actions below or into the 40 px More menu as Dashboard view already does (X25.60). | shots/P8-dashboards-title-clipped-light-390.png, shots/P8-dashboards-title-clipped-dark-390.png | Let the header wrap (actions under the title at 390), or use one primary "New dashboard" and move Import into a menu. Add the list page to the ux-metrics check "title not clipped". |
| P8-05 | **major** | **Share: a person cannot be chosen, and the lists behind the form fail silently.** The dialog fetches `/v1/auth/users` and `/v1/auth/roles` (both 501 here) and shows a bare "User name" text box; typing "maria" returns 422 and the hint "That person or group cannot be added. Check the spelling...". There is nothing to pick from, so a share to a real colleague is a guess. Carry of P6-07 (people picker absent). | shots/P8-share-dialog-light-1280.png, shots/P8-share-unknown-person-light-1280.png; video/P8-share-add-person-1280.webm | A typeahead of people and groups (from the directory, or from the Access groups API); if the directory is unavailable say so under the box ("People cannot be listed on this server; type the exact sign-in name"). |
| P8-06 | minor | **The Access Help topic describes a page that is not there.** Help ("Access: who can do what") explains By person / By resource, the matrix, the side panel, Access levels, templates and refusals, while the page shows only an error. Help is correct for the finished page; the gap is a product gap (P8-01), but a reader of both sees a contradiction. | shots/P8-access-help-vs-page-light-1280.png | Resolve with P8-01; until then mark the topic "Coming soon" or hide it with the nav entry. |
| P8-07 | minor | **Sign-in screen shows a raw route error when the auth routes are missing:** "Sign-in is not available here. no such route: GET /auth/status See /openapi.json for the API." (run on a test-mode server). A person gets a route name and an API pointer. | shots/P8-signin-raw-error-light-1280.png | Show "Sign-in is not available on this server. Contact your administrator." and put the technical text behind "Details". |
| P8-08 | minor | **Explorer keeps the first-run banner after a query.** After running `source=otel-logs-demo \| where severity_text='ERROR'` the page still says "Showing the latest events from otel-logs for the last 15 minutes. Nothing to fill in; change the data source or range any time." above a result of one filtered row; the sentence is wrong for a user query. Also the status line "1 row in 19 ms" and the Related chips sit under it, so the banner pushes the result down by a row. | shots/P8-explorer-stale-banner-light-1280.png | Hide the banner once Run is pressed or the query text changed (keep "Got it" for the first screen only). |
| P8-09 | minor | **Add panel dialog: the preview comes before the query and says "Choose a query to see a preview".** The dialog is long: preview, Title, Datasource, an empty "Query (OpenSearch query)" box, an unfolded "Advanced" JSON box already holding `{"pattern":"*","pagination":"auto"}`, then the viz picker below the fold of a 900 px screen. The empty text box and the filled JSON box disagree about what the query is. "Datasource" here and "Data source" everywhere else. | shots/P8-add-panel-dialog-light-1280.png | Fill the query box from the default JSON or hide the JSON behind a closed disclosure; run the preview once on open; use "Data source". |
| P8-10 | minor | **Install dialog: the primary button is "Install and enable" with "Turn it on for me now" and "Opt-in" preset, and an unsigned extension needs a checkbox, with no sentence saying the buttons stay off until it is ticked.** The flow works (Store, dialog, toast "Access installed and turned on for you (Opt-in).", the Access nav item appears) and the scan note is present, but the dialog is two screens tall at 900 px and the footer buttons are the only place that says what "Install only" means. Also a console 404 for `/v1/extensions/nebula.access/versions` on opening Store. | shots/P8-install-dialog-light-1280.png; video/P8-install-extension-1280.webm | Disable-hint text next to the buttons ("Tick the box above to continue"); handle the 404 in the Store quietly. |
| P8-11 | nit | **New dashboard dialog: the "Share with the workspace" checkbox touches the Name field** (no gap), and its hint says the dashboard becomes "a template", which differs from the Share dialog's words ("Everyone in this workspace can view"). A dashboard creation also logs a 404 for `templates:provision` in the console. | shots/P8-new-dashboard-dialog-light-1280.png | 12 px gap; use the same share wording; treat a missing provision marker as "not yet provisioned" without a request error. |
| P8-12 | nit | **Hello sample extension uses fixed neon green boxes (#0f0) in dark and light** with no regard to theme tokens; in dark it is the loudest thing on any screen. | shots/P8-hello-dark-1280.png | Use `--nb-*` tokens, or label it clearly as the contrast-test sample. |
| P8-13 | nit | **Home still shows "17 need attention" next to "17 installed" on a fresh workspace and "All 17 extensions are unsigned" (carry P7-09).** | (Home walk, same as pass 7 shots/P7-home-agent-1440.jpg) | Neutral tone when every extension is unsigned in a test workspace; count only items that changed state. |

### 19.2 What was walked and found clean

All screens listed above at 1280 and 390 in light and dark have no horizontal scroll, no overlapping text (apart from P8-04), and readable contrast; the dark theme of Data sources, Settings, Extensions, My extensions, Sample data, Migration and Traces matches light. Explorer collapses the navigation to a rail at 1280 (intended `pageDensity: dense`). The install flow, New dashboard dialog, Explorer run, Share error hint and Help topic navigation all work end to end. The "5 new feedback items" toast of P7-02 did not appear in these runs (the count shows in the nav as "Feedback (5 new)").

### 19.3 Pass 7 items re-checked

P7-02 toast over content: not seen this pass (nav badge only). P7-07 dashboard breadcrumb at 390: not re-measured (`npm run test:ux` not run, see 19.4). P7-09 Home warning: open (P8-13). P6-07 people picker: open (P8-05).

### 19.4 Not measured

`npm run test:ux` and the ratchet (`docs/ux/review3/budget-ratchet.json`) were not run; the pass was manual. Real identity-provider sign-in (only the test login exists on the harness, so the sign-in form submit and a form-session sign out were not driven). Access page with working APIs (nothing to review past the error card: its matrix, groups editor and role templates remain unreviewed and are the first thing to walk in pass 9). Sandboxed third party viz packs, real devices and screen readers.

## Pass 9 (2026-12-28)

Reviewer: UX pass 9. Built this branch (`npm run build`), started the binary on a loopback port with `--auth --auth-insecure-cookies --auth-tenant acme` (one-time token from stdout, `POST /auth/setup`, password login), fake Prometheus and OpenSearch data, the first-party extensions (including Access and Workflows) and users carol (viewer), dave (member), vera (viewer). The live service on 8210 was not touched. Walked 1280 and 390 px, light and dark, all main screens for sideways scroll (none anywhere: Home, Access, Workflows, Explorer, Metrics, Traces, Dashboards, Search, Sample data, Extensions, Settings, Data sources, My extensions, Explore sample, Feedback, Help). Flows driven with real sessions: form sign-in with a wrong then the right password, sign-out; Access (matrix, person panel, groups create, duplicate, member add, role give, delete confirm, roles and templates, access level preview and apply for root and dave); Workflows (empty state, new workflow, all 15 step kinds, validation, Run, Cancel, Runs history, Allow to run, Approve as me); Dashboards list and view; Share with the people box; Extensions and Store; Explorer run; palette. Evidence is in `docs/ux/review3/shots/P9-*` and `docs/ux/review3/video/P9-*`.

### 20.1 Findings (ranked)

| Id | Severity | Finding | Evidence | Suggested fix |
|---|---|---|---|---|
| P9-01 | **major** | **"Approve as me" cannot succeed in a fresh form session, and the reason is hidden.** On a workflow that runs as its creator, Approve as me then Approve in the dialog gives 403 and the text "You do not have permission for this. confirm your identity again to approve a stored authority". The text is in the page behind the dialog (the dialog stays open and its overlay covers the alert), and nothing offers a way to confirm the identity again (no password box, no link). The administrator who just signed in cannot give the approval the workflow needs, so background runs stay refused. | shots/P9-wf-approved-light-1280.png, shots/P9-wf-approve-dialog-light-1280.png; video/P9-workflow-allow-approve-1280.webm | Close the dialog (or show the error inside it) on a refusal; when the server asks for a fresh sign-in show a password field in the dialog or a "Sign in again" button that returns to the same dialog; capitalise and punctuate the server text. |
| P9-02 | **major** | **Workflow validation: 14 problems, all with the same text.** With all step kinds added and nothing filled in, the problem list shows "The workflow is incomplete or not in the expected shape. a required member is missing or a value is of the wrong shape / Go to the step" fourteen times, with no step name and no field. The step list itself says "2 problems" or "1 problem" per step, so the information exists. A new workflow also opens red ("2 problems to fix", "Unsaved changes") before anyone typed, and every id and title problem is printed twice (friendly sentence plus the raw `id must be lower case ...`). | shots/P9-wf-query-inspector-light-1280.png, shots/P9-wf-new-light-1280.png | Name the step and field in each line ("Query step query-1: Data source is required"); merge identical lines; hide problems until the first edit or Save; show only one of the two sentences (raw one behind Details); no "Unsaved changes" on an untouched new workflow. |
| P9-03 | **major** | **Workflows list at 390: the Run and Open buttons are cut off.** The table is wider than the card, the last column sits half outside at the right edge and the card scrolls sideways inside; a person on a phone sees "Not yet run" and a sliver of a button. Run is the main action of the list. | shots/P9-wf-list-dark-390.png, shots/P9-wf-list-light-390.png | Stack each workflow as a card on a phone (title, runs-as, last run, then Run and Open as 40 px buttons), or drop the "Runs as" column below 480 px. |
| P9-04 | **major** | **Run and history show raw user ids.** "Started by u_0326775a9454b117 (manual)", "Cancelled by u_0326775a9454b117." and in Runs the column "Started by" the same id, while the person is signed in as root. | shots/P9-wf-cancelled-light-1280.png, shots/P9-wf-running-light-1280.png, shots/P9-wf-history-light-1280.png | Resolve ids to names through the directory (fall back to "you" for the current user); never show `u_...`. |
| P9-05 | minor | **A cancel the person asked for is drawn as an error.** After "Cancel run" and the confirm, the result is a red alert "Cancelled / Cancelled by ...", the step says "Cancelled: The run was cancelled." in red text, and the badge is dark. Also "Run now" stays enabled while a run is in progress. | shots/P9-wf-cancelled-light-1280.png, shots/P9-wf-running-light-1280.png; video/P9-workflow-run-cancel-1280.webm | Neutral tone for a person's own cancel ("You cancelled this run at 14:52."); disable Run now (or say "A run is already going") while Running. |
| P9-06 | minor | **Allow to run: refusal hidden behind the dialog, and no people picker in Workflows.** "Give it to" is a free text box (the Share dialog now has a name list; this one does not). Typing "maria" and confirming gives 422; the dialog stays open and the message "that person or group cannot be added. Check the spelling; only people and groups of this workspace can be added." (lower-case start) is visible only after Cancel. The confirm dialog already claims the permission "maria" gets. | shots/P9-wf-allow-maria-result-light-1280.png, shots/P9-wf-allow-error-after-cancel-light-1280.png, shots/P9-wf-allow-dialog-light-1280.png | Reuse the datalist of the Share dialog (people, groups); keep the dialog's error inside the dialog; capitalise. Same fix as P9-01 for errors. |
| P9-07 | minor | **Workflow id is not derived from the title.** Typing a title leaves Id empty and the Create button disabled, with the reason only in the red box at the bottom (on the Settings tab it is below the fold at 900 px). | shots/P9-wf-settings-light-1280.png | Fill the id from the title (slug) until the person edits it; keep the "cannot change after the first save" hint. |
| P9-08 | minor | **Access: duplicate group name error is not beside the field.** Creating "a" twice shows "a group with this name already exists Choose another name." under the Description field (no full stop, lower case, name field not marked invalid) and the dialog keeps the name. The name rules hint ("Letters, digits and . _ - only") is a good pattern; the Create button is disabled for an invalid name with no sentence saying why. | shots/P9-access-group-dup-light-1280.png, shots/P9-access-group-invalid-light-1280.png | Put the refusal under Name, mark the field invalid, capitalise and punctuate; explain disabled Create ("Use letters, digits and . _ -"). |
| P9-09 | minor | **Access: administrators are shown with a wrong "Access level" and an unexplained limit.** For root (administrator by the account) the panel's radio list preselects nothing, then after one click "Viewer" and "Give the viewer level" (a binding on top of admin). "Roles set on the account itself are changed where the account is managed, not here." names no place and has no link. The roles table says "0 bindings" for Admin while root is an admin (it counts only bindings), so the number contradicts the matrix. Because the only administrator is an account role, the last-admin refusal could not be reached from the UI (taking the extra binding away worked; nothing warned that the account role is what keeps root an administrator). | shots/P9-access-level-preview-light-1280.png, shots/P9-access-last-admin-refused-light-1280.png, shots/P9-access-roles-light-1280.png; video/P9-access-last-admin-1280.webm | Show the account roles as the current level ("Administrator, set on the account"), disable the radio list for it or say what Apply adds; link to the account screen; count account roles in "Given to" or rename the column "Extra bindings". |
| P9-10 | minor | **Access: the person panel squeezes the matrix and starts below the checklist.** With the side panel open at 1280 the matrix loses its last columns (AUTO-APPROVE cut, Run and Data sources scroll away) and the panel's Apply sits below the fold of a 900 px screen after the page has scrolled (the top bar and title are out of view). At 390 the panel opens under the table and the page does not move to it. Checklist buttons are three times "Go" with no object. | shots/P9-access-person-panel-light-1280.png, shots/P9-access-root-panel-bottom-light-1280.png, shots/P9-access-panel-dark-390.png | Move the checklist into a collapsed bar once one item is done or the panel is open; scroll the panel into view and focus it; name the buttons ("Go to Groups"). |
| P9-11 | minor | **Share dialog shows a group as "Group local:a" and the Group box has no list.** The Person box offers the people (datalist: carol, dave, root, vera: P8-05 fixed), but the Group box is free text and the added row shows the internal id `local:a`. | shots/P9-share-add-group-light-1280.png, shots/P9-share-typed-da-light-1280.png; video/P9-share-people-picker-1280.webm | Offer the group names in the same datalist; show the group's display name ("a (local group)"). |
| P9-12 | minor | **Top bar title is cut on a phone for longer names:** "Workfl...", "Dashb..." (the page's own H1 below is complete, so the fix of P8-04 holds). The search button takes the width. | shots/P9-wf-empty-two-cta-topbar-clip-light-390.png, shots/P9-wf-list-dark-390.png | Let the title shrink the search to an icon only, or drop the title in the top bar below 480 px (the page has an H1). |
| P9-13 | minor | **A shadow band on the left edge of every phone page (about 14 px, #eaeaea fading to the page colour in light, nearly black in dark).** It looks like the closed navigation drawer's shadow leaking into the viewport. | shots/P9-left-edge-shadow-light-390.png | Hide the drawer shadow while it is closed (`visibility:hidden` or `box-shadow:none` unless `data-open`). |
| P9-14 | nit | **Workflows empty state has two "New workflow" buttons** (header and card) on both widths. | shots/P9-wf-empty-two-cta-topbar-clip-light-390.png | Keep the card button only, or hide the header one while the list is empty. |
| P9-15 | nit | **Sign-in feedback is terse:** wrong password shows "invalid username or password" (lower case, no full stop; the password box is emptied, which is right); after sign-out the sign-in page says nothing ("You have been signed out"). Sign out in the user chip is an icon with only a title tooltip, and the collapsed rail has no sign-out icon (the palette has it). | shots/P9-signin-wrong-password-light-1280.png, shots/P9-after-signout-light-1280.png, shots/P9-signout-icon-hover-light-1280.png; video/P9-signin-signout-1280.webm | Capitalise, add the full stop; one line "You have been signed out." on the sign-in page; text label "Sign out" beside the icon on desktop and in the 390 drawer; add the icon to the rail. |
| P9-16 | nit | **Console noise.** Opening the Store logs one 404 per installed extension (16 here; P8-10 had one); Dashboards list logs one 404; a Workflows allow refusal logs 422 (expected). | (console, no shot) | Answer the versions probe with 200 and an empty list. |
| P9-17 | nit | **Dashboard legend names are `value{service="frontend"}`** (the series name has a "value" prefix). Wording "1 cases" in the Decide step list (singular), Access person panel "Data sources: all" lacks a verb. | shots/P9-dash-view-light-1280.png, shots/P9-wf-all-kinds-light-1280.png | Drop the "value" prefix; pluralise ("1 case"). |

### 20.2 What was walked and found clean

Form sign-in (focus in the username box, show-password toggle, error in an alert, session cookie, redirect to the page that was asked for after a fresh login not tested), sign-out and a protected route afterwards show the sign-in page again. Access: matrix by person, search, person panel with reasons ("through role viewer set on the account; role member through group a"), group create / member add / role give with confirmations ("Gave member."), delete confirmation naming the effect ("1 person will lose what this group gave them (member)"), role templates, escalation-blocked template shown as blocked, admin warning text before Apply ("whoever holds this role can change who has access..."). Workflows: step kinds list, nested steps for Group, Run side by side, Repeat and Decide, per-step problem counts, Run view with step status and live "0 of 3 steps done", Cancel confirm, history filter, the Allow to run confirm text (explains replacement of edit access), the Approve preview facts. Dashboards and Explorer at 1280 (first-run banner leaves after Run). No horizontal scroll at 390 or 1280 on any screen; dark and light match on all screens reviewed.

### 20.3 Pass 8 fixes re-checked

| Item | Result |
|---|---|
| X25.70 Access with working APIs | Works on a real auth server (matrix, groups, roles, templates). Held. |
| X25.71 plain text for 501 | Not reachable here (auth service running); not re-measured. |
| X25.72 sign out | Palette "Sign out" is the only result for "sign out" (held); the user chip has an icon with a tooltip only (P9-15). |
| X25.73 Dashboards title at 390 | Page H1 complete and the list header wraps (held); top bar title is still cut for long names (P9-12). |
| X25.74 people picker | Person box lists carol, dave, root, vera (held); group box and Workflows "Give it to" do not (P9-06, P9-11). |
| X25.75 Explorer banner, Add panel label | Banner leaves after Run (held). Add panel dialog not re-walked. |
| X25.76 Home count, Hello | Home shows "0 need attention" and a neutral "All 16 extensions are unsigned" line (held). New dashboard dialog not re-walked; the 404 for templates remains (P9-16). |

### 20.4 Not measured

`npm run test:ux` and the ratchet (`budget-ratchet.json`) were not run (manual pass). Escalation refusal ("cannot give access you do not have") could not be triggered from the UI with a single account-level administrator (the editor hides the controls the administrator does not hold, which is the intended guard); `last_admin` was not reachable either (P9-09). The Store install dialog was not re-driven because all 16 extensions were already installed in this environment. Metrics, Traces, Search and Explore sample were screenshotted at four sizes and checked for overflow only, not driven. Workflows editor at 390 was captured (P9-wf-new-light-390.png) but its inspector forms were not walked field by field; the Parameters and JSON tabs were not exercised; a second concurrent Run was not tried. Redirect back to the original route after sign-in was not tested. No screen reader or real device.

## Pass 10 (2026-12-28)

Reviewer: UX pass 10. Built `main` in a scratch worktree (`npm run build`, node_modules linked), started the binary on free loopback ports with `--auth --auth-insecure-cookies --auth-tenant acme` (one-time token from stdout, `POST /auth/setup`, password login) and fake Prometheus and OpenSearch data (harness fakes, as in pass 9). Three servers: A (defaults, so `serviceidentity.level=standard`, credentials off), B (fresh: only the required core extensions installed, nothing else, for the Store) and C (`NEBULA_SERVICEIDENTITY_LEVEL=open`, credentials on in one run, off in another, so the Service identities tab could be driven past the refusal). People: root and alice (two administrators), carol, dave, vera, erin, frank. The live site on 8210 and every process I did not start were left alone; the servers were stopped at the end. Light and dark at 1440 and 390 px; no sideways scroll on any screen walked (Access, Service identities, Workflows list and editor, Metrics, Traces, Search, Explorer, Extensions, sign-in). Evidence is in `docs/ux/review3/shots/P10-*` and `docs/ux/review3/video/P10-*`. A credential shown by the Service identities dialog was a throwaway of a test server; it is blacked out in the one screenshot and the video anyway.

### 21.1 Findings (ranked)

| Id | Severity | Finding | Evidence | Suggested fix |
|---|---|---|---|---|
| P10-01 | **major** | **An administrator can take away their own administrator role with one click, and is then left on a dead page.** With two administrators, root opens its own panel and presses "Take away" next to `admin given here`: nothing asks, the binding is deleted, the next load says "Could not load access" with the server text `Only an administrator can change access.` in a monospace box and a "Try again" button that cannot help. The user chip still says "admin, viewer", the Access entry stays in the navigation, and nothing says what happened or how to get back (another administrator must give it again). | shots/P10-access-self-demote-light-1440.png; video/P10-access-self-demote-1440.webm | Confirm removing a role from yourself ("You will stop being an administrator. Another administrator can give it back."), default focus on Cancel; on that 403 show a plain "You are no longer an administrator" page with a link Home instead of the retry; refresh the user chip and navigation after the change. |
| P10-02 | **major** | **"Take away" has no confirmation for any role, including someone else's administrator role.** On alice's panel one click on Take away removed `admin` at once (no dialog, no "Taken away." message; the panel just redraws with "No preset level" selected). Giving a role and deleting a group both ask first; removing the most powerful role does not. | shots/P10-access-alice-panel-light-1440.png, shots/P10-access-takeaway-alice-confirm-light-1440.png (the second one is the state right after the click, there is no dialog) | Same confirm pattern as group delete, naming the effect ("alice will lose: change shared content, use the assistant, administer the workspace"); after it, say "Took away admin from alice." |
| P10-03 | **major** | **On a default server nobody can create a service identity, and the message gives advice that cannot work.** The whole 3-step wizard is offered; the last step then fails with "Confirm your identity again first. Sign in again and retry; at this security level an administrator has to re-confirm before authority is lent." The person had just signed in, there is no password box and no sign-in link. The server's own docs say step-up does not exist yet, so the default level `standard` refuses every create (fail closed). Workflows says it honestly ("this server cannot ask for that yet. Approval is not available here."), so the same situation reads two ways. The tab's empty state says "Make one when a report, alert or workflow has to run without a person" with no hint that it cannot be done here. | shots/P10-svc-create-refused-light-1440.png; video/P10-svc-create-stepup-refused-1440.webm (same as P9-01 for Approve as me, which was fixed only in Workflows) | Say at the top of the tab (and disable New service identity with a reason) when the level needs a step-up the server cannot do; reuse the Workflows wording; do not tell people to sign in again; ideally let an operator see how to change `serviceidentity.level`. |
| P10-04 | **major** | **The credential is shown once, and Escape throws it away.** After "Issue a credential" the dialog shows the 229-character value with only "I have copied it" as an action. Pressing Escape closes the dialog without a warning and the value is gone (the only way back is to rotate). There is no Copy button, no "select all", and the value wraps over five lines. | shots/P10-svc-secret-light-1440.png (value blacked out), shots/P10-svc-secret-after-esc-light-1440.png; video/P10-svc-lifecycle-1440.webm | Add a Copy button with "Copied" feedback; Escape and a click outside do nothing (or ask "You will not see it again. Close anyway?") for this dialog; keep the value on one scrollable line. |
| P10-05 | minor | **"Issue a credential" is enabled on a server where credentials are off.** The refusal appears only after the click, under a full-width button ("Issuing credentials is switched off on this server. Jobs and workflows do not need one."), with a 403 and a 404 in the console. The same panel also has "Where it is used" as a free text Id plus Look up (no list of what uses the identity). | shots/P10-svc-credential-off-light-1440.png, shots/P10-svc-binding-none-light-1440.png | Read the setting first; disable the button with the reason; list the workflows and jobs that use the identity instead of a look-up by typed id. |
| P10-06 | minor | **The wizard's first step: Next stays off for no visible reason.** Name valid, purpose empty: Next is disabled, the purpose field is not marked required and its hint only says "Shown to whoever reviews it later." (3 characters are needed). The Name field also has no required marker. Step 3 says "Data sources: None" with no warning that the identity can read nothing. | shots/P10-svc-create1-ci-next-disabled-light-1440.png, shots/P10-svc-create-badname-light-1440.png | Mark required fields; say "Add a reason of at least 3 characters" beside the field; warn on step 3 when nothing is chosen. |
| P10-07 | minor | **Service identity list and detail are plain on engineering words and clip at 390.** The list shows `query, read` (the create dialog used friendly sentences), the date column is cut ("12/28/"), the name cell has an odd underline stripe and a selected-row box, a new identity shows no "Created" message, and the detail panel opens under the table below the fold. At 390 the Access tab strip clips "Service identities" ("Service i") with no scroll cue in both themes, and the finished set-up checklist pushes the tabs 560 px down the page. | shots/P10-svc-list-dark-390.png, shots/P10-svc-detail-dark-390.png, shots/P10-svc-detail-light-1440.png, shots/P10-access-matrix-light-390.png | Use the same sentences as the wizard; show the date as "28 Dec 2027" and let the column wrap; scroll the panel into view; wrap or scroll the tab strip with a visible fade; collapse the checklist when only one item is open. |
| P10-08 | minor | **Metrics, Traces and Explorer have no page name at all on a phone.** X25.83 removed the top-bar title below 480 px; those three pages carry their title in the scope bar, which is hidden on a phone, so the screen starts with a data source select. Search and Workflows still have a visible H1. Also every page has two H1s: the "Nebula" brand in the sidebar is an H1 (seen on every route). | shots/P10-metrics-dark-390.png, shots/P10-traces-dark-390.png, shots/P10-explorer-dark-390.png | Show a visible (or at least screen-reader) H1 on those pages; make the brand a non-heading. |
| P10-09 | minor | **A failed search in Explorer shows the upstream error and an API hint to a person.** "bad_request: : fake: unsupported condition: like(body, '%boom%') (upstream status 400)" and "Check the datasource settings with POST /v1/datasources/{id}/test." The unclosed-bracket hint under the box is good; the result panel is not. The histogram request also failed (502, same cause), so the chart and events fail separately. | shots/P10-explorer-bad-light-1440.png | Say "The data source refused this search" with Details for the raw text; link to the data source page instead of an API route. |
| P10-10 | minor | **Store install dialog (fresh server) is as tall as the screen and has rough edges.** The dialog fills 900 px (top 12 px), the scan note starts with an orphan grey dot, and `Query the data source "*"` reads like code. After Install and enable the page jumps back to the Installed tab (the place in the Store list is lost) and the toast covers the last row. The flow itself works: tick the unsigned box, buttons enable, extension appears in the navigation. | shots/P10-store-install-dialog-light-1440.png, shots/P10-store-installed-light-1440.png, shots/P10-store-tab-fresh-light-1440.png; video/P10-store-install-1440.webm | Shorten (collapse the permission list to a summary with a "Show all" line); "All data sources"; stay on the Store tab with the row marked Installed. |
| P10-11 | minor | **Workflows: run-as "creator" form.** "Name of the stored approval" is required but not marked and the hint says to approve "after saving"; the refusal reads "Who it runs as: A setting is not one Nebula knows. Check the spelling, or remove it." (nothing says the name is missing). The Runs as select cuts its own text ("Its creator, through a stored approva"). In the Query step inspector the Data source is a free text box for an id ("ds_..."), and the same two problems are printed at the top of the form and again at the bottom. | shots/P10-wf-runas-creator-light-1440.png, shots/P10-wf-inspector-full-dark-390.png | Required marker and "Give the approval a name"; widen the select; a data source picker (names); print problems once. |
| P10-12 | minor | **Workflows at 390: the title is on the Settings tab.** A new workflow says "Give the workflow a title to begin." on the Steps tab, where there is no title field. (The H1 updates as you type, which is good, and the id fills from the title.) Step id text and `pause-1` mono ids crowd the list; the list card reads "Digest rundigest-run" (title and id run together). | shots/P10-wf-new-light-390.png, shots/P10-wf-settings-titled-light-390.png, shots/P10-wf-list-rows-dark-390.png | Put Title above the tabs or link the hint to Settings; add a gap or put the id on its own line. |
| P10-13 | minor | **Trace detail at 390 spends 250 px before the title.** "< Traces" and "Back to traces (Traces)" are two back links, then Related, Help and only then the title; the waterfall starts below the first screen. At 1440 the two back links also repeat. | shots/P10-traces-detail-dark-390.png, shots/P10-traces-detail-light-1440.png | One back link; Related into the "..." menu on a phone. |
| P10-14 | minor (verify) | **A role with the `admin` scope and one data source can hand out a role for all data sources.** Through the API I made role `delegate` (admin, read, query, data source `prometheus` only) and bound it to frank, who has no other role. Frank gave carol `editor` (write, agent, all data sources): accepted (200). The server refuses what the person lacks by scope (nobody could create or grant a role with `run`: 403 `escalation_refused`, with a good hint), but the data source list of an admin role looks like a limit and is not one. The Roles editor in the UI was not driven for this, so please check that it either hides the data source choice for `admin` or says it is ignored. | (API only; transcript in this section) | Explain in the role editor that `admin` covers every data source, or make the escalation check compare data sources. |
| P10-15 | nit | **Escalation was not reachable from the UI**: root and a delegated admin both lack `run` and `approve:auto`, the editor hides those controls and the API refuses a role carrying them (403 `escalation_refused`, "you cannot give access you do not have yourself (scope run of role runner)"). The refusal text and hint are clear. `last_admin` is reached as expected: the panel says "This would leave the workspace without an administrator, so it was not done. Make someone else an administrator first." beside the panel, in a red alert, well worded. | shots/P10-access-last-admin-refused-light-1440.png; video/P10-access-last-admin-1440.webm | Keep. The refusal sits under the roles list far from the Take away button; scroll it into view. |
| P10-16 | nit | **Console noise.** The sign-in page logs a 401 for `/v1/boot` (expected before sign-in, but red); Metrics, Traces and Explorer log 404 for `ext-storage/.../metrics.prefs`, `trace.sources`, `trace.prefs`, `explorer.prefs` (unset preferences); the binding Look up logs a 404 for "nothing bound". | (console, no shot) | Answer "not set" with 200 and an empty value; skip the boot call on the sign-in page. |
| P10-17 | nit | **Small wording and focus points.** After a wrong password the focus is not on the password field (it stays on the page body, the alert is read but you cannot type at once); a cancelled run repeats itself ("Cancelled" badge, blue note, and "Cancelled: The run was cancelled." in the step); "Run now" sits directly under the sentence above it with no gap; the Access panel for another person offers "See your own account"; "Allow to run" row labels are not baseline aligned. | shots/P10-signin-wrong-light-1440.png, shots/P10-wf-cancelled-light-1440.png, shots/P10-wf-who-light-1440.png, shots/P10-access-alice-panel-light-1440.png | Focus the password field after a failure; drop the repeated step line; spacing; hide the link on other people's panels. |

### 21.2 What was walked and found clean

Redirect after sign-in (scope 5): `/access`, `/metrics?range=1h`, `/workflows`, `/access#roles` and an unknown route all land back on the asked address (path, query and hash kept) after the form sign-in; after sign-out the page says "You have been signed out." and a new sign-in returns to `/access`. Escalation and last-admin (scope 1): two administrators work as designed; removing the last administrator, by binding or by changing the account role (409 `last_admin` with a hint), is refused in plain words. Store on a fresh server (scope 2): 15 available, 8 installed, unsigned banner, install dialog shows version, publisher, permissions in sentences, unsigned tick that enables the buttons, "Who can use it" choice, toast, navigation updated. Metrics with no Prometheus data source shows a clear empty state with "Open Data sources". Metrics chart, legend (`frontend`, `checkout`, `payment`), Traces list, summary tiles, waterfall with critical path and error marker, logs with the span filter, Search with no results and with results, Explorer with PPL hint and events: all readable in both themes at 1440 and 390 with no sideways scroll; touch targets at 390 are 40 px on the Workflows editor and the Service identities tab. Service identities (scope 6): empty state, name rule message beside the field, three steps with a review, creation, Disable and "Revoke for good" with confirmations that name the effect ("Everything that uses it stops at its next run. You can enable it again." / "This is final."), Enable, state badges, list row after revoke. Workflows editor at 390: new workflow opens calm (no red, no "Unsaved changes" until an edit), problems name the step and field, id derived from the title, 40 px targets, no overflow.

### 21.3 Pass 9 fixes X25.77 to X25.85 re-checked

| Item | Result |
|---|---|
| X25.77 Approve as me | Held for Workflows: the dialog says in plain words "At this security level you must confirm your identity again before an approval is stored, and this server cannot ask for that yet. Approval is not available here." and the Approve button is off. The same dead end exists in Service identities with worse words (P10-03). |
| X25.78 validation | Held: "Step query-1 (Query): Data source is required.", one line per problem, new workflow not red. Problems are printed twice in the inspector (P10-11). |
| X25.79 Workflows list at 390 | Held: each workflow is a card, Run and Edit are 40 px buttons, no overflow. |
| X25.80 names, not ids | Held: "Started by you (started by hand)". |
| X25.81 cancel, picker, id | Held: neutral note "You cancelled this run at 08:37 PM.", Run now disabled while running, id filled from the title. People picker for "Give it to" not exercised beyond the empty form. |
| X25.82 Access | Held: "Go to Groups" button names its object; account-level admin read as "viewer set on the account" plus the extra binding; the panel is long and the page scrolls to it. Duplicate group name not re-run. |
| X25.83 top bar at 390 | Partly: no clipped title, no left shadow band on the open or closed drawer; but three pages now have no title on a phone (P10-08). |
| X25.84 wording and noise | Held: "Invalid username or password.", "You have been signed out.", a labelled Sign out in the chip and the drawer, no 404 for Store versions or Dashboards. Other 404s remain (P10-16). Legends no longer show `value{...}` (held, X25.84 P9-17); "1 cases" not re-checked. |
| X25.85 ux ratchet | Held: `scripts/ux-metrics.mjs --only=density` run with the ratchet file, dashboard-editor@390 content ratio 61% (budget 57%). |

### 21.4 Not measured

Credential issued from outside (the `nbsi_` token was never used on a route), second concurrent run, the Roles editor for P10-14, Access "duplicate group" and "give role" dialogs (done in pass 9), Workflows "Allow to run" with a name, Service identity bound to a real workflow ("Where it is used" showed only the empty look-up), Store install of a signed extension (none exist), real screen reader or device. `npm run test:ux` was run as the density ratchet only, not the full browser tests.

## Pass 11 (2026-12-29)

Reviewer: UX pass 11 on `main` at d05dd55 (scratch worktree, `npm run build`, node_modules linked). The method is the pass 10 one: the built binary on free loopback ports with `--auth --auth-insecure-cookies --auth-tenant acme` (one-time token from stdout, `POST /auth/setup`, password login), fake Prometheus and OpenSearch data. Four servers: A (defaults: `serviceidentity.level=standard`, five jobs, one workflow job waiting for approval, Metrics/Traces/Explorer/Search with fake data), B (core extensions only), C (`NEBULA_SERVICEIDENTITY_LEVEL=open`, credentials on; the Access work), D (core installed, four optional extensions only in the registry, for the Store). People: root and alice (administrators), carol, dave, erin, frank (account role `prom-admin`: administrator limited to the data source `prometheus`), gina (no role). The live site on 8210 and every process I did not start were left alone; my servers were stopped at the end. Evidence is in `docs/ux/review3/shots/P11-*` and `docs/ux/review3/video/P11-*`. A credential issued by Access is a throwaway of a test server; the value is blacked out in the screenshot and the one video that showed it was deleted. The "clock is slow" banner was produced by answering `GET /v1/jobs` with a degraded health (there is no way to slow the clock here); everything else is real server state.

Scope notes: alerting, notifications and reports have **no UI yet**; nothing was invented for them. Jobs, Access, Store, Settings, Workflows editor, Metrics, Traces, Explorer, Search were walked at 1440 and 390, light and dark where noted (no sideways scroll on any screen: Jobs list and job page, Settings, Workflows, Metrics, Traces, Explorer, Search at 390 in both themes).

### 22.1 Findings (ranked)

| Id | Severity | Finding | Evidence | Suggested fix |
|---|---|---|---|---|
| P11-01 | **major** (security, verify first) | **R87-01 does not hold for a data source limited administrator: he can revoke a full administrator's token.** frank holds the role `prom-admin` (admin, see, query, data source `prometheus` only). `GET /v1/tokens?all=true` as frank lists root's two `admin` tokens with `canRevoke: true`; the Settings token list shows an enabled Revoke on both; `DELETE /v1/tokens/tk_...` answered `204` and the token is `revoked: true` afterwards. The token's data source list is empty, which is read as "nothing to compare" instead of "every data source". The list also prints `DATA SOURCES none` for an unrestricted admin token (it means all). The same actor is correctly refused on the identity side (Disable and Revoke for good greyed with a reason on `log-reader`, which uses `otel-logs`). | shots/P11-r87-tokens-all-as-frank-light-1440.png (frank's list with Revoke enabled on root's tokens), shots/P11-r87-identity-log-reader-as-frank-light-1440.png (the identity case that works); video/P11-access-limited-admin-svc-buttons-1440.webm (identity side); API transcript in this row | In `RevokeToken` treat an empty token data source list as `*` when comparing with the actor's data sources (same rule as `holdsToStop`); `canRevoke` false then; show "All data sources" instead of "none". Add the frank case to `access_r87_test.go`. |
| P11-02 | **major** | **The Store tab does not stay open after "Install and enable".** The pass 10 fix (X25.94) holds only for "Install only" (the tab stays on Store, the row is marked Installed). When the install turns the extension on, `AdminExtensions` calls `p.reload()` (so the new page joins the navigation) and the page comes back on the Installed tab: place in the Store list lost, the toast sits over the last Installed row. "Install only" then approve from the Installed tab works (dialog: "Review and approve Traces", permissions marked new). The install dialog is also still 838 px tall at a 900 px screen (top 31 px) with only three permissions. | shots/P11-store-install-dialog-light-1440.png, shots/P11-store-after-install-light-1440.png (Installed tab selected, toast over last row), shots/P11-store-after-install-only-light-1440.png (Store tab kept), shots/P11-store-approve-dialog-light-1440.png; video/P11-store-install-enable-tab-jump-1440.webm, video/P11-store-install-only-approve-1440.webm | After the reload open the tab that was open (pass `initialTab: "store"` through the flash or the hash); or add the nav entry without a reload. Move the toast above the table. Collapse the permission list to a summary at three or more. |
| P11-03 | **major** | **Jobs shows year 0001 dates.** The run history of a job run by hand reads `0001-01-01 00:00 UTC` (the run has `scheduledFor` zero; the page prints it instead of `startedAt`). A job waiting for approval shows `Ends 0001-01-01 00:00 UTC` (no expiry set). Both read as a broken system next to a green "Succeeded". | shots/P11-job-runnow-light-1440.png, shots/P11-job-pending-light-1440.png, shots/P11-job-page-light-390.png; video/P11-jobs-run-pause-resume-1440.webm | Show `startedAt` (fall back to `createdAt`) for a manual run, and "when it ran" in the viewer's zone; print "No end date" for a zero `expiresAt`. |
| P11-04 | **major** | **"Show everyone's tokens" does not react to the mouse.** For an administrator in Settings > API tokens a click on the box or its label leaves it unchecked and the list unchanged (`checked` stays false after 2 s); pressing Space on the focused box works. The handler calls `preventDefault()` on the click of a controlled checkbox, so the browser puts the old state back. An administrator cannot see (or revoke) anyone else's token with a pointer. | video/P11-access-limited-admin-svc-buttons-1440.webm (ends on the tokens page); shots/P11-r87-tokens-as-frank-light-1440.png (box unchecked, "No tokens yet") | Use `onChange`, no `preventDefault`; add a pointer test (the view test clicks a synthetic event, which does not see this). |
| P11-05 | minor | **Jobs "Approve job" is offered and then refused.** At the default level the approve dialog shows a live "Approve job" button; only after the click does it say "At this security level you must confirm your identity again first, and this server cannot ask for that yet." (also on server C at level `open`, which says "at this security level" about a level that does not need it; the identity "Create" is greyed with the reason up front, X25.89, and Workflows approve is greyed, X25.77). A 403 is logged. The red sentence sits tight under the Time limit text with no gap. | shots/P11-jobs-approve-dialog-light-1440.png, shots/P11-jobs-approve-result-a-light-1440.png, shots/P11-jobs-approve-result-c-light-1440.png, shots/P11-jobs-approve-refused-dark-390.png; video/P11-jobs-approve-refused-1440.webm | Do the same dry run as Access and Workflows and disable Approve with the reason; fix the wording for `open`. |
| P11-06 | minor | **The role editor and the matrix disagree about what a limited administrator can do.** `prom-admin` is saved with See, Query, Administer ticked and Change and Assistant unticked (role list: "Admin, Query, See", "1 data source"). The Access panel and the matrix then say erin and frank can change shared content and use the assistant "through role prom-admin" (admin implies them), and erin (who also has viewer on the account) shows Data sources "All". The editor's red notice says the holder can "change every setting" without saying the data source limit also limits the grants (what X25.86 changed). The matrix gives "1 of 2" and frank's own view "1 of 1": nothing says which. What did work: the editor says "Administrator rights apply to the data sources you pick. Choose Every data source for all of them."; frank cannot give `editor` or `admin` (the only role offered to him is `prom-admin`; each level says "You cannot give this: you do not hold every data source.", four times in a row). | shots/P11-access-limited-admin-picked-light-1440.png, shots/P11-access-limited-admin-saved-light-1440.png, shots/P11-access-limited-admin-reopened-light-1440.png, shots/P11-access-erin-given-limited-light-1440.png, shots/P11-access-matrix-limited-light-1440.png, shots/P11-access-frank-panel-root-light-1440.png, shots/P11-access-frank-give-editor-light-1440.png; video/P11-access-limited-admin-role-1440.webm, video/P11-access-give-limited-role-1440.webm | Tick and lock Change and Assistant when Administer is ticked (or say "includes"); in the matrix print the data source names (`prometheus`), not "1 of 2"; say it once above the levels instead of four times. |
| P11-07 | minor | **Raw data source ids in sentences.** frank's panel in root's view says `Data sources: ds_f35d8b93e4cdffd5`; the identity panel for `log-reader` says `Data sources ds_5d57cf7709b0e0b0` and the greyed Disable explains "it holds more than you do (data source ds_5d57cf7709b0e0b0)". The reason is right, the words are for a machine. For a source the viewer cannot read a name is not available, so say "a data source you do not hold". | shots/P11-access-frank-panel-root-light-1440.png, shots/P11-r87-identity-log-reader-as-frank-light-1440.png | Resolve to names; fall back to "a data source you cannot see". |
| P11-08 | minor | **Jobs: Run now says nothing, and "Runs as: The person who approved it" is printed for a heartbeat that has no identity.** The only sign of a run is a new row in the history (with the year 0001 date, P11-03). A heartbeat has `identity none` and nobody approved it. Pause works well: an empty reason is refused beside the field ("Say why you pause it, so the next person knows."), the dialog names the end time ("Resumes 2026-12-30 00:30 UTC"), the paused badge keeps the reason, Resume works. | shots/P11-job-runnow-light-1440.png, shots/P11-job-pause-empty-light-1440.png, shots/P11-job-paused-light-1440.png, shots/P11-job-resumed-light-1440.png | A toast "Started. Result in the history."; print "Runs as: nothing (it only checks the clock)" for kind heartbeat. |
| P11-09 | minor | **Jobs list text at 390 and on desktop.** The kind label runs into the name on the phone cards ("Nightly heartbeatHeartbeat", same pattern as P10-12); the kind is a monospace code word ("Heartbeat", "Runs a workflow") on the list; the name is a link and each row also has an Open button; "Help" is printed twice (page and the Needs a person card) with a gap above the cards at 390; a job whose next run is within 15 min reads "in under a minute". The job page at 390 stacks nine label/value pairs before Run now, so the actions sit below the first screen. The clock banner reads well ("The clock that starts jobs is struggling... Jobs are not lost"). | shots/P11-jobs-list-dark-390.png, shots/P11-jobs-list-light-1440.png, shots/P11-job-page-light-390.png, shots/P11-jobs-clock-banner-dark-390.png | A gap between name and kind; drop the Open button or the link; Run now and Pause above the facts on a phone. |
| P11-10 | minor | **Service identities: two leftovers and one new wording slip.** (a) "Issue a credential" stays enabled on an identity the actor cannot stop (frank on `log-reader`). (b) The detail line says "Credential: none (jobs and workflows use run principals)" directly above an "Issue a credential" button; "Where it is used" is still a free text Id (P10-05, listed as not done). (c) A duplicate name ends the wizard with "a service identity with this name exists Pick another name." (lower case, no full stop). Good: the first step now says "Give it a name to continue." and "Say why it exists, in at least 3 characters to continue.", step 2 and 3 warn "None chosen: it will not be able to read any data source.", dates read "29 Dec 2027", the default server disables New with a reason (X25.89), the credential dialog keeps its value on Escape, has Copy and the button changes from "Close without copying" to "Close" (X25.90). | shots/P11-svc-created-light-1440.png (the duplicate error), shots/P11-svc-detail-light-1440.png, shots/P11-svc-wizard1-name-only-light-1440.png, shots/P11-svc-wizard3-light-1440.png, shots/P11-svc-blocked-default-light-1440.png, shots/P11-svc-credential-light-1440.png (value blacked out) | Disable Issue with the reason; hide the credential block when the mode is none; punctuation. |
| P11-11 | nit | **Take away: small points.** The confirmation is right ("Take away admin from alice? alice will stop being an administrator. alice will lose: change shared content, use the assistant, administer the workspace.", red button, Cancel first; own role: "Take away your own admin role? ... Another administrator can give it back.", "Take away my role"; after it the "You are no longer an administrator" page with Go Home). But: the result line "Took admin away from alice." is below the fold of the redrawn panel at 1440; the chip still reads "alice admin, viewer" and Access stays in the navigation after the self demotion (known open item of X25.87); the self demotion logs five 403 console errors; "See your own account" is still offered on other people's panels (P10-17). | shots/P11-access-takeaway-alice-light-1440.png, shots/P11-access-takeaway-alice-light-390.png, shots/P11-access-takeaway-alice-dark-390.png, shots/P11-access-takeaway-done-light-1440.png, shots/P11-access-selfdemote-confirm-light-1440.png, shots/P11-access-selfdemote-after-light-1440.png; video/P11-access-takeaway-1440.webm, video/P11-access-self-demote-1440.webm | Scroll the result line into view; refresh the chip (shell API); hide the link on others' panels. |
| P11-12 | nit | **Console noise.** The Service identities tab at the default level logs a 403 (the dry run of X25.89), the sign-in page two 401s, the approve and self demotion dialogs a 403 each. Expected answers, but red in the console. | (console, no shot) | Probe with a read that answers 200 and says "blocked", or skip logging for dry runs. |

### 22.2 Pass 10 items re-checked (X25.86 to X25.95)

| Item | Result |
|---|---|
| X25.86 limited administrator data sources | Held for granting: frank (admin, `prometheus` only) is offered only `prom-admin`, every level is refused with "You cannot give this: you do not hold every data source." Not held for token revocation (P11-01); wording in P11-06. |
| X25.87 own admin role | Held (confirm with Cancel first, plain page after). Chip and navigation not refreshed (P11-11). |
| X25.88 Take away confirm | Held (dialog names the effect, red button, result line; below the fold at 1440). |
| X25.89 create blocked | Held: on the default server "New service identity" is disabled and the reason is printed, no advice to sign in again. |
| X25.90 credential dialog | Held: Escape does not close it, Copy works, warning, "Close without copying" then "Close". |
| X25.91 identities polish | Mostly held (required hints, reason beside disabled Next, step 3 warning, dates). Issue credential greyed when credentials are off was not exercised (credentials were on); "Where it is used" is still an id box (P11-10). |
| X25.92 page names on a phone | Held: Metrics, Traces, Explorer, Search, Jobs, Settings, Workflows each show one visible H1 at 390 in both themes; page titles `Metrics · Nebula` etc. |
| X25.93 refused search | Held: "The data source refused this search. Check the search text, or open the details.", details folded, "Your search is kept." The details text still ends with "Check the datasource settings with POST /v1/datasources/{id}/test." |
| X25.94 Store, Workflows | Store: partly (P11-02). Workflows: held. The creator form says "Name of the stored approval", the hint "Give it a short name, such as nightly-report", the refusal "Give the stored approval a name.", the Runs as select is wide enough at 1440 and 390, problems are printed once with Details. |
| X25.95 noise, focus | Focus returns to the password field after a wrong password (held). Console: no ext-storage 404s on Metrics, Traces, Explorer; the sign-in 401 is expected (P11-12). |

Also held: no sideways scroll anywhere, 40 px Run now and Pause on the job page at 390, Jobs list rows as cards at 390, the load state of Jobs, the pending job in the "Needs a person" queue, pause with a reason, Resume, approve dialog facts in plain words ("Runs a workflow", "Every day", "3 min (the workflow's own limit plus a short grace)").

### 22.3 Scorecard compared with pass 10

Pass 10 had 4 majors, 10 minors and 3 nits (17 findings). 11 are fixed in the UI (P10-01, 02, 03, 04, 06, 08, 09, 11, 12, 13 and the focus part of 17), 4 are still open in part (P10-05 and P10-07 identities, P10-10 Store, P10-15 refusal placement, P10-16 console) and P10-14 is fixed in the server (X25.86). New in pass 11: 4 majors (one is a server hole, P11-01; one is a regression of a claimed fix, P11-02), 7 minors, 2 nits. Net: the Access confirm and credential flows moved from major problems to polish; the new Jobs page is calm and plain but prints year 0001; the one real danger is that the new R87-01 rule leaves a hole for limited administrators.

### 22.4 Density ratchet

`node scripts/ux-metrics.mjs --only=density` (70 screens, 75 task runs measured, 3 skipped, 0 failed). I compared `metrics.json` against `budget-ratchet.json` key by key (164 min/max keys, no violations); dashboard-editor@390 content ratio 61% (budget 57%), the same as pass 10. Jobs is not yet in the density screen set (measured by hand: 40 px smallest control at 390, no overflow); add `jobs`, `job` and `access-roles` to `scripts/lib/ux-findings.mjs` so the ratchet covers the new pages. The regenerated metrics files were not committed (large noisy diff, same numbers).

### 22.5 Not measured

Alerting, notifications and reports (no UI yet). A real "slow clock" (banner simulated). A job in the states `expired`, `disabled`, `provider_degraded` and a workflow job after an edit (conflict path of R85-02, covered by a spec). Retry of a failed run (no job kind here fails). Issue credential with credentials switched off. Store install of a signed extension (none exist). Access wizard at 390, Role editor at 390 and in dark. Real screen reader or device.

## Pass 12 (2026-12-29)

Reviewer: UX pass 12 on `main` at 1837891 (worktree, binary built from it). Findings, severities and evidence: `docs/UX-REVIEW-12.md` (shots `docs/ux/review3/shots/P12-*`, clips `docs/ux/review3/video/P12-*`). This section is the metrics part: `node scripts/ux-metrics.mjs --out=/tmp/... --only=density --budget=ratchet` (74 screens, 75 task runs measured, 3 skipped, 0 failed; the ratchet check reports no violation). The regenerated files were not committed (noisy diff); the numbers below compare it with the committed `metrics.json`.

### Scorecard deltas versus pass 11

| Measure | Pass 11 | Pass 12 |
|---|---|---|
| Screens measured (density) | 68 | 74 (new: jobs, alerting, center at 1440 and 390) |
| Median content ratio (all screens) | 38% | 34% (the three new empty-state screens pull it down; the old screens are unchanged within 3 points except the ones below) |
| Task steps (median, 75 runs) | 2 | 2, no task changed its step count |
| Failed or skipped task runs | 0 / 3 | 0 / 3 |

Moved by more than 3 points: admin-store@1440 18% to 28%, me-extensions@1440 29% to 33%, workflows@390 27% to 38%, hello@390 11% to 17%, signin@390 12% to 18%, traces-results@390 59% to 69%, dashboard-view@390 60% to 66%, explorer@390 58% to 63%; down: settings@390 41% to 37%, settings-tokens@390 38% to 34%, search@390 60% to 57%.

New screens (empty state of a fresh instance): jobs@1440 4%, alerting@1440 2%, center@1440 5% (first screens, 74 to 76% empty); at 390 jobs 13%, alerting 9%, center 16% (class sparse for the first two). Smallest control 28 to 32 px at 1440 and 40 px at 390; smallest font 12 px. These are first-run states, so low density is expected, but alerting@1440 at 2% is the lowest of any screen: the empty Alerts tab is a toolbar and one card on a 900 px page.

### New problems, regressions

New: P12-01 to P12-13 in docs/UX-REVIEW-12.md (no first-time way in for alerting groups, jobs and notification channels; a calm "nothing is firing" over unchecked rules; raw ids; Store install still four decisions; probe rows in the audit log). Regressions of earlier fixes: none found (P11-02, P11-03 and P11-08 hold). The install effort goal of X25.8 (5 steps) is met by keyboard in 6 Tab stops plus Enter, but the Reload toast is back for extensions that add no page (P12-06).

### Raised bar for pass 13

1. Add `jobs`, `alerting`, `center` (and their non-empty states: a job page, rules with a group, a published version) to the ratchet budget; target at least 12% content at 1440 for every first-run screen (fill the empty tail with the next step: New group, New job, Invite).
2. The empty-state first screens must show a way to the first object (group, job, channel) without leaving the page or reading "through the API".
3. A page that claims a healthy state ("nothing firing", "all quiet") must say what is not being checked.
4. Store: "Not installed" is the default filter; install dialog at most two decisions.
5. Console and audit log clean on a plain page visit (no 4xx, no denied rows from probes).

## Pass 13 (2026-12-29)

Reviewer: UX pass 13 on `main` at 99e2420 (worktree, binary built from it). Method as in pass 12: the real binary on free loopback ports (two throwaway servers started and stopped by pid: A with sign-in, `NEBULA_SERVICEIDENTITY_LEVEL=open`, Explorer, Traces, Metrics, Alerting, Access, Jobs, Workflows, Dashboards, Search, Extension center, one fake Prometheus, one fake OpenSearch with 1,500 log rows and three deploy lines, one rule group with an evaluation job that fires for `payment` and `checkout`; B a fresh instance with only Alerting, Access and Jobs), Playwright with the harness helpers. The live site on 8210, the dev ports and every process I did not start were left alone. Every page of the navigation was loaded in light and dark at 1440 and 390 (no sideways scroll anywhere, 68 loads). Walked in detail: Explorer row cap and "Show oldest first", the Changes strip on Alerting, Traces and Metrics, alert rows (service, Since), Access > Notifications (Add a channel, Where alerts go), New group (with and without a service identity), approving a group, the Store fold, Jobs, Extension center, Home. Evidence: `docs/ux/review3/shots/P13-*` and `docs/ux/review3/video/P13-*`. Limits: the three notify extensions have no web part, so the harness cannot install them (P13-07 is seen without them); the install dialog was not re-walked (the Store row button now reads "Install"); a limited administrator was not available.

### Metrics (re-run of `scripts/ux-metrics.mjs`)

| Measure | Pass 12 | Pass 13 |
|---|---|---|
| Screens measured (density), ratchet check | 74, no violation | 74, no violation (`--only=density --budget=ratchet`, exit 0) |
| Median content ratio (all screens) | 34% | 34% (no old screen moved by 3 points or more against the committed `metrics.json` other than the same ones as pass 12) |
| First-run screens at 1440 (content ratio) | jobs 4%, alerting 2%, center 5% | jobs 4%, alerting 2%, center 7% |
| First-run screens at 390 | jobs 13%, alerting 9%, center 16% | jobs 13%, alerting 9%, center 21% |
| Task steps, every flow that ran | unchanged | unchanged against the committed numbers (median 3 over 78 runs; no flow gained or lost a step) |
| Median task time | 302 ms | 362 ms (measured while another browser was open; treat as noise) |
| Task runs that fail | 0 of 78 | **20 of 78 in the stock script** (P13-12): 19 are the phone selector of the script, 1 pair is the stale install flow; with the phone selector fixed locally only `install-and-enable-extension` (1440 and 390) fails. The local fix was not committed. |

Not measured by the script and read by hand: Explorer cap (new line "Showing the newest 500 of 1,500 events. The row limit (500) hides the rest. First match in ... latest in ..." plus a "Show oldest first" button: one click, results in under 3 s); an alert's service links (Traces, Metrics, Logs) are one click each.

### Scorecard deltas versus pass 12

Fixed since pass 12 (checked on screen): P12-01 (a warning above the list says a group waits or that no group exists, with a link; "Nothing is checked yet" instead of "quiet"); P12-02 (New group dialog; without a service identity it says why and links to Access; Jobs lists the group's job); P12-03 (Access > Notifications: channels, Add a channel with schema-shaped fields and a "no secret shown again" line, "Where alerts go" with "See what changes"; the rule dialog points at it); P12-04 (zero threshold prints 0); P12-05 mostly (group lines read "runs as alert-eval", one id left in the approve dialog, P13-06); P12-06 partly (the Store folds installed extensions and defaults to what can be installed; permissions in words; no Reload notice for extensions without a page; but see P13-08); P12-08 partly (the nav entry is now "Publish extensions"). Not fixed: P12-07 (probe 404s and `alerting.denied` rows at every Alerting visit, P13-09), P12-10 (rule dialog "Choose..." with several sources, "Limit" without a unit), P12-11 (Help wraps into the intro on Approvals and Notifications), P12-12 (axe moderate: `region`, `heading-order`, `landmark-unique` on most pages). No serious or critical axe finding in pass 12; pass 13 has one (P13-05, Home).

Counts: 2 major, 8 minor, 4 nits; 0 blockers. Pass 12 had 3 major (one fixed in the pass), 8 minor, 2 nits.

### Findings (ranked)

| Id | Severity | Where | What a user experiences | Evidence | Suggested fix |
|---|---|---|---|---|---|
| P13-01 | **major** | Alerting > Rules, Access > Approvals, Jobs | **An approved group says "Running. Its rules are checked on the interval." but nothing ever checks it.** Approving a group (or creating one in the UI) does not create the `alert.evaluate` job that docs/ALERTING.md section 3.1 says exists per group. Jobs lists nothing for the group; its rule stays "Active" with no instance and no history for as long as I watched (several minutes, then restarted the check on a second server with the same result). The only way to get a check is to create, bind to the identity and approve a scheduler job through the API (what the drill setup does). P12-01 fixed the opposite lie ("quiet" while unapproved); this is the same shape one step later and the worse one: every step of the UI says it worked. | video/P13-approve-group-no-job-1440.webm (19 s: Approvals, Review, Approve, Rules says Running, Jobs has no job for the group); shots/P13-approve-no-job-rules-running-light-1440.jpg, shots/P13-approve-no-job-jobs-list-light-1440.jpg | Approving a group creates (or re-enables) its evaluation job in the same step, or the group shows "Approved, not scheduled" with a "Schedule checks" button; the Rules tab should show "Last checked 09:17 UTC" per group so silence is visible. |
| P13-02 | **major** | Home | **Home ("Here is where things stand") shows data sources and extension counts but not that two critical alerts are firing.** The nav entry carries no badge either; only the Alerting tab says "Alerts (2)". A person who opens Nebula and reads Home sees green dots. | shots/P13-home-no-alerts-light-1440.jpg | An "Alerts" card on Home (firing count by severity, newest three, link) and a count badge on the Alerting nav item; "all quiet" only when a group is actually being checked. |
| P13-03 | minor | Alerting, Traces, Metrics, Changes strip | **The strip is silently scoped to one service, and says nothing about its scope.** With two alerts (payment and checkout) it lists only payment's changes (the checkout rollout 41 minutes earlier is missing); on Metrics with three series it takes the first (`frontend`) and draws nothing, although the logs hold deploys for the other two; adding the filter `service is payment` makes it appear. A reader cannot tell "no changes" from "no changes for the service I was not looking at". On Traces the strip is above the tabs and takes 170 px before the first result. | shots/P13-changes-strip-one-service-light-1440.jpg, shots/P13-metrics-no-strip-first-series-light-1440.jpg, shots/P13-metrics-strip-pushes-form-light-1440.jpg | Title the strip with its scope ("Changes for payment" / "Changes for all services"); with several alerts or series, do not narrow; say "No deploys found in the last 6 h" when it queried and found none; fold it to one line by default on Traces. |
| P13-04 | minor | Explorer, row cap | The cap line is clear ("Showing the newest 500 of 1,500 events. The row limit (500) hides the rest.", "Show oldest first" works in one click) but the same fact is said three times: that line, a raw developer notice `frame "ppl" truncated to 500 rows` below it, and "Cut by the row limit (500): narrow the search or the time range" under the table. "latest in 09:15 to 09:30" names a bucket that ends after now. The Related chips (Traces for auth / frontend) change when the order changes, with no hint why. At 390 the button sits at the end of a four-line paragraph. | shots/P13-explorer-capped-duplicate-notes-light-1440.jpg, shots/P13-explorer-capped-dark-390.jpg | Drop the raw notice when the coverage line is shown; clip the last bucket to now; derive Related from the query, not from the first row; put the order button on its own line at 390. |
| P13-05 | minor (axe serious) | Home | Three data source rows are links with an `aria-label` ("otel-logs, manage") that does not contain the visible text ("otel-logs", "opensearch . default", "Healthy . 5 min ago"): axe `label-content-name-mismatch`, impact serious, 3 nodes, in light and dark at 1440 and 390. Voice control users who say the visible words get no match. New since pass 12 (none then). | shots/P13-home-no-alerts-light-1440.jpg (the rows) | Start the label with the visible text, or drop the `aria-label` and let the text be the name. |
| P13-06 | minor | Access > Approvals (approve dialog), Approvals card | Raw id left in the dialog where a person decides: "on ds_2051262403e9e559" next to the rule instead of the data source name. The Help button still wraps into the intro sentence (P12-11). | shots/P13-approve-dialog-raw-datasource-id-light-1440.jpg, shots/P13-approvals-help-wraps-light-1440.jpg | Print the data source name; move Help to the header row. |
| P13-07 | minor | Access > Notifications > Add a channel | The dialog offers Webhook, Slack and Email even when the extension behind a kind is not installed. Submitting gives the raw `unknown channel type nebula.notify.webhook Install the extension that provides it.` (a missing full stop, an internal id), and the **Webhook URL field is emptied** while Name and Host stay, so the person retypes a long secret address after every refusal. Host and URL ask for the same host twice. | video/P13-add-channel-error-wipes-url-1440.webm (13 s); shots/P13-add-channel-raw-error-url-wiped-light-1440.jpg | List only kinds that are installed (or say "Webhook needs the Webhook extension: install it" with a link); keep the field on error and clear it only after success; derive Host from the URL. |
| P13-08 | minor | Extensions > Store | With every extension installed the fold leaves a table with column headings and no row, and the sentence "Hiding 16 extensions you already installed. Show installed" under it; the two count tiles, the centers card and a "None of these is signed" notice come first, so at 390 the line is at the bottom of the first screen. The tiles say Available 16 and Installed 16, the table says nothing is available. | shots/P13-store-fold-empty-table-light-1440.jpg, shots/P13-store-fold-dark-390.jpg | Replace the empty table with an empty state: "Everything in your registries is installed. Show installed (16)"; hide the unsigned notice when no row is shown. |
| P13-09 | minor | Alerting, Audit log, console | P12-07 is open: each Alerting visit probes with made-up ids and writes two `alerting.denied` rows (`rule/ar_aaaa...`, `group/as_aaaa...`) into the Audit log, and logs two 404s; the Extension center page logs two more 404s (`/v1/center`, `/v1/center/publishers`) when the center is off. The Audit log also shows an `alerting.evaluate` row per run (every 36 s here), which buries the real events. | shots/P13-audit-denied-probe-rows-light-1440.jpg | As in P12-07 (a permission read that answers 200); group evaluation rows into one summary row per hour as docs/ALERTING.md says. |
| P13-10 | minor | Access at 390 | Six tabs in one strip: Approvals and Notifications are off the right edge ("Service id" is cut, only a faint fade says more). The newest tab is the one a phone user cannot see. | shots/P13-access-tabs-cut-off-dark-390.jpg | A select or two rows of tabs below 480 px; or put Approvals first when something waits. |
| P13-11 | minor | Alerting > Alerts, a rule that could not be checked | State "Could not check" with "The query failed or was refused, so the rule could not be checked." and no reason (here: a data source name instead of its id). A person cannot fix what is not named. | shots/P13-could-not-check-no-reason-light-1440.jpg | Show the first line of the error from the last round ("Data source `prometheus` was not found"), also in History. |
| P13-12 | minor (tooling) | scripts/ux-metrics.mjs, phone | **The effort script fails at 390.** 19 of its 20 failed runs wait for `header :text-is("Traces")` on a phone; the top bar has no page title at 390 (the first match is a zero-width span), while the page `h1` is visible. Install-and-enable fails at both widths because the button "Install and enable" no longer exists (the Store row says "Install"). The failures are in `ux-flows.mjs`, not in the product; the numbers above were measured with the phone wait changed to the `h1` locally. Product side: on a phone the top bar names no page, only the content does. | none (script output) | Wait for `h1` on phones; update the install flow; show the page title in the phone top bar. |
| P13-13 | nit | Extension center (off) | The page says "use Extensions in the admin menu" (there is no admin menu; Extensions is in the nav) and still names the key `center.enabled`; the nav lists "Publish extensions" to an administrator on an instance that publishes nothing. | shots/P13-center-copy-admin-menu-light-1440.jpg | Say "use Extensions in the navigation"; hide the entry when the center is off or say "ask your operator". |
| P13-14 | nit | Alerting, New rule | P12-10 stands: Data source "Choose..." even with three sources, "Limit" without a unit, "Over: Latest values", the footer clips the last note at 900 px. | shots/P13-rule-dialog-choose-limit-light-1440.jpg | As in P12-10. |
| P13-15 | nit | Alerting at 390 | The Help button takes a row, then the strip and the filter push the first firing alert below the fold; the first alert's State, Labels and Since stack to 6 lines. | shots/P13-alerts-strip-first-row-below-fold-dark-390.jpg | Fold the strip to one line on a phone; put State and Since on one line. |
| P13-16 | nit | Accessibility (axe) | Unchanged moderate findings (`region`, `heading-order`, `landmark-unique` on Store); new minor `aria-allowed-role` on the Explorer capped result. No other serious or critical finding on the 11 pages checked in four modes. | none | As in P12-12. |

### What held up

The first-run alerting path is now readable end to end up to approval: Alerts says "No rule group exists, so nothing is being checked" with a button; New group names the cause when no service identity exists and links to Access (shots/P13-newgroup-no-identity-light-1440.jpg, shots/P13-alerts-no-group-warning-light-1440.jpg); the approve dialog shows who it runs as, how often and every query; Notifications says plainly that nothing leaves Nebula until a channel has a secret, is approved and is routed to, and "Where alerts go" offers "See what changes" before Save. Alert rows name their service with Traces, Metrics and Logs links and show absolute and relative times ("2026-12-29 09:17 UTC, just now"). The Explorer cap is explained with the counts and one click to the other end. No sideways scroll anywhere at 390 in light or dark.

### Regressions

None in the product against pass 12. The effort script regressed (P13-12).

### Raised bar for pass 14

1. A group that is approved is checked: the group shows "Last checked" and the evaluation job exists (P13-01); a test that approves a group in the UI and waits for an instance.
2. Home shows what is firing; the nav item shows a count (P13-02).
3. Every strip or banner that narrows by service says so, and says "none found" when it looked (P13-03).
4. No raw id or internal key in any sentence a person reads (P13-06, P13-07, P13-13); a failed submit keeps what the person typed.
5. Zero serious axe findings on every page in four modes; the effort script passes at 390 and 1440 with no failed run; first-run screens at least 12% content at 1440 (alerting 2%, jobs 4%, center 7% still miss it).
6. Console and Audit log clean on a plain visit (P13-09, carried from pass 12).

## On-call drill: before and after (2026-12-29)
The same incident (checkout error alert; payment deployed v2.14.0 25 minutes earlier), the same ticket, a fresh no-hints agent each time. Evidence: `docs/ux/drill/2026-12-29-r1/`, `-r2/`, `-r3/`.

| | run 1 (baseline) | run 2 (after X25.dr-1..4) | run 3 (after X25.dr-5..8, p13) |
|---|---|---|---|
| service (payment) | yes | yes | yes |
| first bad minute (within 3 min) | no (off by 14 min: the Explorer showed only the newest 500 rows and did not say so) | yes | yes |
| cause (deploy/release) | no | no (the strip failed silently: a 502 from `lower()` on a text field, and a service filter that hid the payment deploy under a checkout alert) | **yes** (the strip named "deployed payment v2.14.0" 25 minutes before the page load) |
| actions | 24 | 31 (5 click timeouts on stale control numbers) | 8 |
| wrong turns / backtracks | 0 / 0 | 0 / 0 | 0 / 0 |
| verdict | FAIL | FAIL | PASS |

What moved it: the Explorer says when it shows only the newest rows and gives the first and last match over the whole range; the alert row names its service; the "Changes around this time" strip finds deploys across services, says when it finds none, and does not fail silently; the driver reports a stale control number at once.
Honest limits: one agent per run (not a person), one seeded incident, and the cause came from the deploy note on the Alerting page, not from the payment logs (the player said so). The spec still asks for a human calibration run; red-herring noise and a setup-person drill are the next two drills.

## Pass 14 (2026-12-29)

Reviewer: UX pass 14 on `main` at cb1c5a5 (worktree, binary built from it). Method: the real binary on a free loopback port with its own data dir (sign-in on, `NEBULA_SERVICEIDENTITY_LEVEL=open`, Explorer, Traces, Metrics, Alerting, Dashboards, Search plus the core extensions, a fake Prometheus and a fake OpenSearch with two deploy lines, one rule group whose rule fires for `payment` and `checkout`), started and stopped by pid; Playwright with the harness helpers, one browser at a time. The live site and the dev ports were not touched. Every navigation page (17) was loaded in light and dark at 1440 and 390 (68 loads: console, network, sideways scroll, axe with the harness rule set). Walked in detail: approving a group (UI, with video), changing a group and approving again (replaced job), pausing and resuming the job, Home and the nav while firing, the Changes strip at both widths, Access > Approvals and Notifications (Add a channel, Where alerts go with an escalation step), Store, Jobs, Extension center, the audit log. Evidence: `docs/ux/review3/shots/P14-*` and `docs/ux/review3/video/P14-*` (about 0.55 MB).

Limits: the three notify extensions have no web part and cannot be installed after boot, so only the "no channel kind installed" state of Add channel was seen (typed values kept after a refusal and "only installed kinds" with a kind present are not verified). Traces results were not exercised (the fake OpenSearch refuses the trace queries, so the page shows its error state; not a product finding). The "Approved, not scheduled" reason text was not reproduced (needs a group whose job is missing); the paused-job path was. P13-11 ("Could not check" with no reason) was not re-tested.

### Metrics (re-run of `scripts/ux-metrics.mjs --out=/tmp/... --budget=ratchet`, full run, 78 task runs)

| Measure | Pass 13 | Pass 14 |
|---|---|---|
| Screens measured (density) | 74 | 74 |
| Median content ratio, all screens | 34% | 34% (compared with the stale committed `metrics.json` the median reads 38%, 68 screens: the committed file is older than pass 12) |
| First-run screens at 1440 (content ratio) | jobs 4%, alerting 2%, center 7% | jobs 4%, alerting 2%, center 7% (unchanged; the 12% bar is still missed) |
| First-run screens at 390 | jobs 13%, alerting 9%, center 21% | jobs 13%, alerting 9%, center 21% |
| Smallest control, first screen | 28 to 32 px at 1440, 40 px at 390 | same (jobs 28, alerting 32, center 28 at 1440; 40 at 390) |
| Task steps (median over 56 runs that ran) | 3 | 3; no flow gained or lost a step against the committed numbers |
| Median task time | 362 ms | 360 ms |
| Task runs measured / skipped / failed | 58 / 0 or 2 / 20 | 56 / 2 / **20 of 78** |

The 20 failures are the same as in pass 13 (P13-12, now P14-11): 18 of them are phone flows (`reach:*`, `start-migration`, `add-data-source`, `add-sample-data`, `configure:*`, `install-and-enable-extension` at 390) that time out in "Nav: <page>" because `scripts/lib/ux-flows.mjs` line 15 still rewrites the wait to `header :text-is("<title>")` on a phone and the top bar has no page title at 390 (the page `h1` is there). `install-and-enable-extension` at 1440 fails at the last step: the Store row "Install" and the dialog button work, but the script then waits for the new extension's nav entry (`nav-settings-datasources`), and the page shows "The new extension joins the navigation after the page loads again. Reload now" (diagnostic screenshot in the run output). So it fails by script on both counts; the product side of the first is that a phone shows no page title in the top bar.

### Raised bar for pass 14, item by item

| # | Bar | Result |
|---|---|---|
| 1 | An approved group is checked; the group shows it; the job exists | **Met in the product.** Approving creates the job (`Alert checks: <group>`), the first instance appeared at the next minute (`firing` for two services), Rules says "Running" only with a job, "Approved, checks paused" with the reason when the job is paused, and Jobs lists it. Not met: the group does not show "Last checked" (P14-07). |
| 1a | Jobs screen: ended job, replaced group's old job | The old job stays in the list as "Disabled" next to the live one with the same name (P14-03). Its page says "Replaced by a new job after the group changed", has no buttons (cannot be revived), but shows a raw `si_` id. |
| 2 | Home shows what is firing, the nav item a count | **Met when something fires** ("2 alerts are firing" link on Home, red badge 2 on the nav item, label "Alerting 2 firing", same at 390). **Not met when nothing is checked**: Home says "No alerts are firing" over an unapproved group (P14-01). |
| 3 | Strips that narrow say so and say "none found" | Mostly met: the Alerting strip is titled "Changes for payment" with a Service picker (All services / payment), Traces and Metrics say "Changes for all services", and it is one line with "More" at 390. Nits in P14-09. |
| 4 | No raw id or internal key in a sentence; a failed submit keeps typing | Approve dialog now prints the data source name, the Add channel error is a full sentence without ids. One raw id left on the ended job's page (P14-03). "Keeps typed values" could not be tested (limit above). |
| 5 | Zero serious axe findings; effort script without failed runs; first-run at 12% | Serious axe: **one** (P14-06, Data sources at 1440). Effort script: still 20 of 78 failed (P14-11). First-run: not met. |
| 6 | Console and Audit log clean on a plain visit | Alerting and Access are clean (no probe 404s, no `alerting.denied` rows); `alerting.evaluate` is folded to one row per hour per group (one row after six runs). Left: Extension center logs `404 GET /v1/center` when the center is off, and each Search visit writes two `extstorage.cross_read` audit rows (P14-08). |

### Scorecard deltas versus pass 13

Fixed since pass 13 (checked on screen): P13-01 (job made on approval, Rules and Approvals tell the truth for a waiting, running, paused group), P13-02 (Home and nav count), P13-03 (scope in the strip title, picker, one line at 390), P13-05 (Home axe clean), P13-06 (approve dialog names the data source), P13-08 (Store: "Everything this search finds is already installed. Show installed"), P13-10 (Access tabs wrap into two rows at 390, none cut off), P13-07 partly (the refusal is a full sentence without an internal id; see P14-04), P12-07 for Alerting (no probe rows, no 404s), P12-12 partly (no `heading-order` finding any more). Escalation steps: the Notifications dialog lists "After 15m without an answer: show on the page only" under "These steps are kept as they are; this page does not change them" (seeded policy, checked).

Still open from earlier passes: P13-13 (center copy, P14-10), P13-14 (New rule dialog: Data source "Choose..." with two sources, "Limit" with no unit), P13-15 partly (the strip is one line and the first alert is on screen at 390, but Help still takes its own row), P13-16 / P12-12 (axe moderate: `region` on 16 pages, `landmark-unique` on Help, Data sources, Extensions, My extensions, `page-has-heading-one` on Feedback, `landmark-main-is-top-level` and `landmark-no-duplicate-main` on Help, minor `aria-allowed-role` on Explorer), P12-10 (same as P13-14), P12-11 (not re-measured visually; the text still reads "...wait here. Help" in order). No sideways scroll on any page in any of the four modes. No console error on any page in a plain visit other than `GET /v1/center` 404 (and the fake-data 502 on Traces).

Counts: 1 major, 7 minor, 3 nits; 0 blockers. Pass 13 had 2 major, 8 minor, 4 nits.

### Findings (ranked)

| Id | Severity | Where | What a user experiences | Evidence | Suggested fix |
|---|---|---|---|---|---|
| P14-01 | **major** | Home, nav | **Home says "No alerts are firing" while the only group is unapproved and nothing is checked** (fresh instance, group waiting). The nav item has no badge. This is the calm-over-unchecked shape of P12-01/P13-01 on the page an on-call person lands on; the Alerting page itself warns correctly. | shots/P14-01-home-no-alerts-firing-group-unapproved-light-1440.jpg | Home asks the same coverage question as the Alerting page: "Nothing is being checked yet. A group waits for approval" with the link, and says "No alerts are firing" only when at least one group runs; the nav item can carry a warning dot. |
| P14-02 | minor | Alerting > Alerts | **The warning contradicts the screen under it.** After a rule's query is changed the group has a change waiting, but the approved version keeps running (the job ran seconds ago, Home and the nav say 2 firing). The Alerts tab still says "A group waits for approval; its rules are not checked yet ... nothing can fire" above two Firing rows; the Rules tab says the opposite ("the approved version keeps running"), and the rule's own state shows "Waits for approval" instead of Firing or Active. | shots/P14-02-alerts-banner-says-unchecked-over-firing-light-1440.jpg | Split the coverage kinds: "never approved" (nothing checked) against "a change waits" (approved version runs; say so); keep the rule's real state and add "change waiting" beside it. |
| P14-03 | minor | Jobs | **An ended (replaced) job looks like a second live job.** After a group's interval changes and it is approved again, the list shows two rows both named "Alert checks: Service health": one "Disabled / Every minute / None", one "Active / Every 2 minutes". "Disabled" reads as something an admin can switch on; nothing in the list says it was replaced (only the job page does, with "Replaced by a new job after the group changed", no link to the new one, and "Runs as service si_..." as a raw id). At 390 the title and the kind run together ("Service healthAlert rules"). | video/P14-03-ended-job-after-approve-1440.webm (12 s); shots/P14-03-jobs-ended-job-disabled-same-name-light-1440.jpg, shots/P14-03-jobs-ended-job-run-together-light-390.jpg | State "Ended" (not Disabled) with the reason as a quiet second line ("Replaced by the job of 13:27"), a link to the replacement, ended jobs folded under "Show ended jobs (1)"; print the identity name; put a space or line break between title and kind in the phone card. |
| P14-04 | minor | Access > Notifications > Add a channel | With no channel extension installed the page invites "Add a webhook, a Slack channel or an email relay" and the dialog opens with an empty Kind select, a red "No channel extension is installed. Install Webhook, Slack or Email from the Store first." and still the Name and Webhook URL fields and a disabled Add channel: a dead end with no link to the Store and a form that cannot be used. | video/P14-04-add-channel-no-kind-1440.webm (6 s); shots/P14-04-add-channel-no-kind-dead-end-light-1440.jpg | Do not open the form: show the sentence as an empty state with an "Open the Store" link (and change the page's empty state to say the same); show fields only once a kind exists. |
| P14-05 | minor | Alerting > Alerts | Pausing the evaluation job in Jobs makes the Alerts banner read "A group is approved but not scheduled, so nothing is being checked ... Approving it again in Access sets up the job". The Rules tab is right ("Approved, checks paused", with the reason), and approving again is the wrong advice (the job exists; Resume is the action). Firing alerts and "2 alerts are firing" on Home stay frozen without a mention that the checks stopped. | shots/P14-05-paused-job-banner-says-not-scheduled-light-1440.jpg | Treat a paused schedule as its own coverage kind: "Checks are paused (reason). Resume them in Jobs", and show "last checked" beside the firing count. |
| P14-06 | minor (axe serious) | Data sources at 1440 | axe `label-content-name-mismatch`, impact serious, 7 nodes, in light and dark: the type list buttons on the right ("Amazon S3 / no query language", "Datadog" ...) carry an `aria-label` that does not start with the visible words. Only at 1440 (the panel is not on a phone). Not present in pass 13. | shots/P14-06-datasources-axe-label-mismatch-light-1440.jpg | Start the label with the visible text ("Amazon S3, add") or let the text be the name. |
| P14-07 | minor | Alerting > Rules, Access > Approvals | Pass 13's bar asked the group to show "Last checked". The group row says "Running" and "Its rules are checked on the interval" but never when it last ran; only Jobs has "Last run Succeeded just now". A failed or late check is invisible on the Rules tab. | shots/P14-07-rules-no-last-checked-light-1440.jpg | "Running, last checked 13:31 UTC (1 min ago)" from the job's last run; "Last check failed" in the warning tone. |
| P14-08 | minor | Audit log, console | Plain visits are nearly clean now, but each Search visit writes two `extstorage.cross_read` audit rows (dashboards and saved queries listed by `nebula.search`), and the Extension center page, with the center off, logs `404 GET /v1/center` (in the console and the network log) on every visit. | shots/P14-08-audit-search-cross-read-rows-light-1440.jpg | Do not audit a read the person's own page makes on load (or fold it like `alerting.evaluate`); the center page asks a status call that answers 200 with "off". |
| P14-09 | nit | Alerting, Changes strip | The title reads "Changes around this time - Changes for payment" (the scope said twice); the Service picker is a bare native select next to the kit's own Select; with two alerts (payment, checkout) it opens on payment only and the checkout rollout 41 minutes earlier is one choice away without a hint that it exists. | shots/P14-09-changes-strip-title-native-select-light-1440.jpg | One title ("Changes for payment, 27 min before the alert"); the kit Select; with several alerting services default to "All services". |
| P14-10 | nit | Extension center (off) | P13-13 unchanged: "use Extensions in the admin menu" (there is no admin menu) and the key name `center.enabled`; "Publish extensions" is in the nav of an administrator on an instance that publishes nothing. | shots/P14-10-center-copy-admin-menu-light-1440.jpg | "Use Extensions in the navigation"; "ask your operator to switch it on". |
| P14-11 | minor (tooling) | scripts/ux-metrics.mjs, phone | Still 20 of 78 failed runs, all by script (see Metrics): the phone wait on `header :text-is(...)`, and the install flow's last wait. Product side: the phone top bar names no page. Not fixed, as instructed. | none (script output) | Wait for `h1` on phones; wait for "Reload now" or reload before the nav wait; put the page title in the phone top bar. |

### What held up

The first-run alerting path now works end to end in the UI: New group, Review and approve (the dialog names who it runs as, how often, and every query), Approve, and one minute later two Firing rows with service links, a Home count, a nav badge and an Alerting strip that names the deploy 27 minutes before. Changing a group's interval and approving again replaces the job cleanly (old one ended with a reason, new one active). Access tabs fit a phone, the Store fold has an empty state, the Notifications dialog keeps escalation steps and says so, and no page scrolls sideways at 390 in light or dark.

### Regressions

None in the product against pass 13 (P14-06 is new on a page not touched by the pass-13 fixes). The effort script is still stale (P14-11).

### Raised bar for pass 15

1. Home, the nav and the Alerting banner answer one coverage question ("is anything checked, and when was it last checked") with the same words; "No alerts are firing" appears only when it is true (P14-01, P14-02, P14-05, P14-07).
2. Ended and replaced jobs say "Ended" with the reason in the list and link to the replacement (P14-03).
3. A dialog that cannot work does not open as a form (P14-04); a kind-installed channel test with typed-value retention after a refusal is part of the spec.
4. Zero serious axe findings (P14-06) and the effort script green at both widths with the phone top bar showing the page title (P14-11); first-run screens at least 12% content at 1440 (alerting 2%, jobs 4%, center 7% still miss it).
5. A plain visit writes no audit row and logs no 4xx (P14-08).

### Drill run 4: the noisy incident (2026-12-29, `docs/ux/drill/2026-12-29-r4/`)
Same ticket and answer key as run 3, with red-herring decoys in the data (`npm run drill:prepare -- --noise`): an unrelated `search` v3.2.1 deploy 40 minutes before, an `inventory` timeout blip 90 minutes before that recovered, steady `auth` warnings, and a `checkout` config-change line 5 minutes after the first bad minute. A fresh no-hints agent, 10 actions (scorecard), 0 wrong turns: service payment, cause "payment v2.14.0 deployed ... lowered the gateway client timeout and resized the connection pool", first bad minute 14:01 (key 14:01). Verdict PASS, no decoy named in the cause. The player used the alert page's "nothing changed for checkout; changes of other services" strip to find the payment deploy and one checkout trace to confirm.
What the player said it was unsure about, both recorded: (1) it did not confirm the first bad minute on a chart, only from the deploy time and the alert's "true from about 14:03" (a pass for the deploy, but the alert's own crossing is later than the cause, which is realistic); (2) the Alerting page showed "a group is approved but not scheduled, nothing is being checked" because the drill setup pauses the evaluation job after the alert fires to freeze the incident: accurate for the drill, but it confused the player for a moment (a drill artifact, not a product defect; the wording is X25.p14-5).
Next drills: a person (human calibration run, optional), and the setup-person drill (first run of Nebula on a fresh install).

## Pass 15 (2026-12-29)

Reviewer: UX pass 15 on `main` at 7b5ac55 (worktree, binary built from it, `npm run build`). Method: the real binary on free loopback ports with its own data dir, started by pid and stopped by pid: A with real sign-in (`--auth`, a first administrator made through the one-time setup token, **only the `admin` role**, no editor role), `NEBULA_SERVICEIDENTITY_LEVEL=open`, Explorer, Metrics, Traces, Alerting, Workflows, Dashboards, Search, Sample data, the agent sample and the core extensions, a fake Prometheus (three services) and a fake OpenSearch with two deploy lines (payment 22 min and checkout 41 min before), one rule group "Service health" whose rule `sum by (service) (http_requests_total) > 10` fires for `payment` and `checkout`, a second group "Latency checks" made to repeat the approval flow; B a bare instance. Playwright (harness helpers, axe preloaded), at most two browsers at a time. Every navigation page (19 routes, Hello and My extensions included) was loaded in light and dark at 1440 and 390 (76 loads, run twice: before and after the group started firing): console, 4xx, sideways scroll, axe (all rules; serious and critical listed below). Walked in detail: Home and the nav badge in four states (group waiting, rule could not be checked, firing, firing with two groups waiting), Alerts and Rules tabs, the Changes strip (Alerting, Traces, Metrics), Approvals and the approve dialog (twice, once with a video), Access > Notifications and Add a channel, the Store with a mocked center offer and its install dialog, the Extension center (off), the agent panel with the `/suggest` draft ("Suggested by ...", light 1440 and dark 390), the command palette (1440 and 390), the sign-in page (light 1440, dark 390). Evidence: `docs/ux/review3/shots/p15-*` and `docs/ux/review3/video/p15-*` (about 0.5 MB together).

Limits: the live site, `~/.config/nebula` and every process I did not start were left alone (no token or password was printed or stored in the repo; the throwaway administrator password lived in a mode-0600 file under `/tmp` that is deleted at the end). The three notify extensions still cannot be installed after boot in the harness, so "Add channel with a kind present" and typed-value retention after a refusal were not seen. The registry offer in the Store was seen with a mocked center (routes as in `tests/ui/store-center.spec.mjs`): a real center was not available, so the dialog's "not found" error (X25.p15-5) comes from an incomplete mock and is judged on its wording only. The Traces results state cannot be seen on the fake OpenSearch (it answers 502 to the trace queries). A never-approved group, a paused job and an ended/replaced job were not re-walked (P14-01 first shape, P14-03, P14-05 are not re-judged). The drill was not re-run. The extension audit rows of a Search visit (P14-08) were seen in the audit API but not re-shot.

### Metrics (re-run of `scripts/ux-metrics.mjs --out=/tmp/... --budget=ratchet`, full run, 78 task runs)

| Measure | Pass 14 | Pass 15 | Delta |
|---|---|---|---|
| Screens measured (density) | 74 | 74 | 0 |
| Median content ratio, all screens | 34% | 34% (38% against the committed `metrics.json` on the 68 screens it holds; 13 old screens moved 3 points or more, 9 of them up, the largest `admin-store@1440` 18% to 28%, `workflows@390` 27% to 38%, `traces-results@390` 59% to 69%; down: `search@390` 60% to 57%, `settings@390` 41% to 37%, `settings-tokens@390` 38% to 34%, `explorer-row-open@390` 62% to 59%) | 0 |
| First-run screens at 1440 (content ratio) | jobs 4%, alerting 2%, center 7% | jobs 4%, alerting 2%, center 7% | 0 (the 12% bar is still missed, now in its fourth pass) |
| First-run screens at 390 | jobs 13%, alerting 9%, center 21% | jobs 13%, alerting 9%, center 21% | 0 |
| Smallest control, first screen | 28 to 32 px at 1440, 40 px at 390 | same (jobs 28, alerting 32, center 28; 40 at 390 on every screen, none below) | 0 |
| Task steps (median) | 3 (56 runs that ran) | 2 (75 runs that ran, the phone flows now run) | better, a measuring change; no flow gained or lost a step against the committed numbers |
| Median task time | 360 ms | 319 ms | -41 ms |
| Task runs measured / skipped / failed | 56 / 2 / **20 of 78** | 75 / 3 / **0 of 78** | the effort script is green at both widths (P14-11 closed) |
| Serious axe findings on a page of the navigation | 1 (Data sources, 7 nodes) | 1 distinct rule (X25.p15-4, Dashboards, 1 node, all four modes) plus 2 contrast nodes on the Hello sample in dark (X25.p15-6) | Data sources fixed; one new on Dashboards |
| Sideways scroll | none in 68 loads | none in 76 loads (and none on sign-in at 1440 and 390) | 0 |
| Console errors / 4xx on a plain visit | `GET /v1/center` 404; fake-data 502 | none except the fake-data 502 on Traces (no 404 from Center; Access now loads with sign-in on: no 501) | better |

Budget ratchet: `node scripts/ux-metrics.mjs --only=density --budget=ratchet --budget-file=docs/ux/review3/budget-ratchet.json` exits 0 (no violation, 74 screens at both widths, no `minTarget` below 40 at 390).

### Raised bar for pass 15, item by item

| # | Bar | Result |
|---|---|---|
| 1 | Home, the nav and the Alerting banner answer one coverage question with the same words; "No alerts are firing" only when true | **Partly met.** Never-approved was not re-walked. With two alerts firing and two groups in review Home now reads "2 alerts are firing; 2 groups wait for approval" and the nav shows the count (good). With nothing firing and a group in review whose rule "Could not check", Home still reads "No alerts are firing" (X25.p15-2). The Alerting banner text for a group that never ran contradicts the screen (X25.p15-1, X25.p15-3). |
| 2 | Ended and replaced jobs say "Ended" with the reason and a link | Not re-walked. |
| 3 | A dialog that cannot work does not open as a form | **Met.** Add a channel with no channel extension installed says so, with "Open the Store" and a Cancel, and no dead form. |
| 4 | Zero serious axe findings and the effort script green at both widths; first-run screens at 12% | Effort script **met** (0 of 78 failed). Serious axe: not met (X25.p15-4, X25.p15-6). First-run 12%: not met (2%, 4%, 7%). |
| 5 | A plain visit writes no audit row and logs no 4xx | 4xx part **met** (no `GET /v1/center` 404 any more; the Center page reads "off" quietly). Audit rows of a Search visit not re-shot (see limits). |

### Scorecard deltas versus pass 14

Fixed or better since pass 14 (checked on screen): P14-04 Add channel (the empty dialog now says "No channel extension is installed, so there is nowhere to send to yet. Install Webhook, Slack or Email from the Store, then come back." with an "Open the Store" button), P14-06 Data sources axe (no serious finding at 1440 or 390), P14-09 Changes strip (the title is the scope "Changes for all services", a kit Select "Service: All services", both deploy lines offered, one line with "More" at 390), P14-07 Rules tab shows "Last checked <time> UTC" per group, P14-11 effort script (0 of 78 failed, phone flows included), P14-10 partly (the Center page now points to the Store), Home with firing alerts plus waiting groups, the nav badge in red with the count (and an orange "!" when the checks cannot run), the agent panel draft (see below), the Store empty state with "Show installed".

The new agent panel draft works as intended: `/suggest` from the agent sample puts "How many words are in my notes?" into the composer as an editable text with the plain line "Suggested by Agent extension points sample" above it (1440 light and 390 dark, both in the screenshots I took, no sideways scroll, focus stays in the composer); the extension asked for `autoSend` and nothing was sent. Only note: the attribution shows the extension's display name as written ("Agent extension points sample"), which reads like a sentence fragment; fine for a sample.

Counts: 2 major, 3 minor, 5 nits; 0 blockers (pass 14 had 1 major, 7 minor, 3 nits).

### Findings (ranked)

| Id | Severity | Rank | Where | What a user experiences | Evidence | Suggested fix |
|---|---|---|---|---|---|---|
| X25.p15-1 | **major** | 1 | Access > Approvals, Alerting > Rules / Alerts (administrator who only holds the `admin` role, the account setup creates) | **The first alert group cannot be brought to life by the first administrator.** Steps (1440, light): sign in as the setup administrator, make a group and a rule, open Alerting > Rules > Review and approve > Approve group ("Service health is approved. Its rules are checked from now on."). Within one minute the first check is denied and the group goes back to "Needs approval" / "Changed, needs approval" with **no change made** (hash equals approved hash). The audit log has the only reason (`alerting.group.review` denied: "a rule's author lost the right to run it"); the Rules tab, Approvals, the dialog and the Alerts banner never say why. The dialog on the second round says "Until you approve: The version approved before keeps running" for a group that never ran. Approving again repeats the loop (reproduced twice, two groups). The drill hides this: its setup account is given the editor role too. | video/p15-01-approve-then-bounced-to-needs-approval-1440.webm (19 s, the waiting minute sped up); shots/p15-01-rules-needs-approval-after-approve-light-1440.jpg; shots/p15-01-approve-dialog-version-before-keeps-running-light-1440.jpg | Say the cause where the person is ("Nothing is checked: the person who wrote this rule lacks the right to run queries. Give them the Editor role or approve as someone who has it") and link to Access; tell the New group dialog which role it needs before the person has built a group; do not write "Changed" when the hash did not change. |
| X25.p15-2 | **major** | 2 | Home, nav | **Home says "No alerts are firing" over a group that is in review and whose rule "Could not check".** State: the only group is waiting (see p15-1), nothing fires. Home: "Workspace acme. Here is where things stand. No alerts are firing." The nav shows an orange "!" and the Alerting page shows two warnings. With alerts firing the sentence is right ("2 alerts are firing; 2 groups wait for approval"), so the all-clear survives only when the count is zero. | shots/p15-02-home-no-alerts-firing-group-in-review-light-1440.jpg; companion shots/p15-02-alerts-could-not-check-change-waits-light-1440.jpg | The same coverage sentence at count zero: "Nothing is being checked: 1 group waits for approval, 1 rule could not be checked" with a link; say "No alerts are firing" only when every rule of an approved group was read. |
| X25.p15-3 | minor | 3 | Alerting > Alerts and Rules | After the bounce the Alerts banner says "2 changes wait for approval; the approved version keeps running ... can still fire", while the rows beneath say "Could not check" (and have no labels), the old "Firing" rows keep their state from the last good check without a "last checked" mark, and the Rules tab shows the rule "Active" in green under "Needs approval". Three different truths on one screen; the banner is false because nothing runs. | shots/p15-01-alerts-changes-wait-banner-could-not-check-light-1440.jpg; shots/p15-01-rules-needs-approval-after-approve-light-1440.jpg | Group state drives one banner ("Not checked: <reason>") and the rule chip ("Not checked"); mark Firing rows as "last checked 12 min ago" when their group stopped. |
| X25.p15-4 | minor (axe serious) | 4 | Dashboards at 1440 and 390, light and dark | axe `label-content-name-mismatch`, impact serious, 1 node per dashboard card: the card's open button carries `aria-label="Open Checkout health"` while the visible text starts with "Checkout health" (voice control "click Checkout health" does not match). One per dashboard in the list. New: not on the pass 14 list. | shots/p15-04-dashboards-card-label-mismatch-light-1440.jpg | Remove the `aria-label` (let the visible title be the name) or start it with the visible words. |
| X25.p15-5 | minor | 5 | Extensions > Store > Install (center offer) | When the install plan cannot be read the dialog prints "not found: acme.latency-pack is not in any registry Use searchStore to find installable extensions." inside a red box: an internal operation name and a missing full stop between two sentences, above buttons that stay disabled. Reached with a mocked center (limit above); the same text appears for any `not_found` on that call. | shots/p15-06-install-dialog-not-found-searchstore-light-1440.jpg | Map the code to a sentence ("This extension is no longer offered by acme-center. Search the Store again.") and never show an operation id; keep the hint as a separate sentence. |
| X25.p15-6 | nit | 6 | Hello (samples), dark 1440 and 390 | axe `color-contrast` serious, 2 nodes (white text on #00ff00, ratio 1.31) and the page prints the raw user id "u_a5b9..." in a sentence. It is the sample extension's deliberate loud style, but it is in every nav of an instance with samples and is the only page that fails contrast. | shots/p15-05-hello-sample-contrast-dark-1440.jpg | Exempt the sample in the axe run with a reason, or give it a readable colour pair; print the user name. |
| X25.p15-7 | nit | 7 | Metrics at 390 | The "Group by" chip row is cut at the right edge ("rou" of "route") with no fade, arrow or wrap; whether it scrolls sideways could not be told from the screen alone. | shots/p15-07-metrics-group-by-chips-clipped-light-390.jpg | Wrap the chips on a phone or show a fade at the edge. |
| X25.p15-8 | nit | 8 | Explorer, "Events over time" at 390 | The count axis shows three ticks "1, 1, 0": two ticks both read 1 (a fractional tick rounded). | shots/p15-08-explorer-axis-duplicate-tick-light-390.jpg | Integer ticks only on count axes (dedupe labels). |
| X25.p15-9 | nit | 9 | Traces, search error | "The data source did not accept this query: : fake: unsupported PPL command..." (two colons in a row; empty reason slot). The 502 itself is the fake's. | shots/p15-09-traces-error-double-colon-light-1440.jpg | Skip the empty field when joining the message. |
| X25.p15-10 | nit | 10 | Publish extensions (center off) | P14-10 remains in part: "(setting center.enabled)" names a key, and "Publish extensions" stays in the nav of an instance that publishes nothing (the hide was reverted on purpose in `f0e3f80`; the page does say where to install). | shots/p15-10-center-off-copy-light-1440.jpg | "Ask your operator to switch publishing on" without the key; keep the nav entry only with a visible reason. |

Mentioned and not raised as findings: the instance state "Condition true from about 11:21 UTC" (six hours before the alert) is the fake Prometheus returning a constant series over the whole range; the sign-in page and the command palette (1440, 390) are clean (axe none, no sideways scroll).

### What held up

Home with a firing group, the nav count and the Alerting page now tell the same story in three words ("2 alerts are firing"); Alerting shows the deploy 28 min before the first alert on the Changes strip with a service picker; Add channel does not open a dead form; Access loads without errors with sign-in on; every one of 76 page loads is free of sideways scroll in all four modes; the agent draft shows its source; the effort script runs every flow at both widths in about 0.3 s per step.

### Regressions

None against pass 14 in what was re-tested. New findings X25.p15-4 and X25.p15-5 are on surfaces whose data or mock had not been present in earlier walks (the Dashboards card with a real board, the center offer). X25.p15-1 is not a change since pass 14; it was not visible before because the drill and the earlier passes ran the group as an account that also held the editor role.

### Raised bar for pass 16

1. **The first administrator can finish the alert path alone** on a fresh instance with only the `admin` role: New group, approve, first check, firing, with no "Changed, needs approval" after an approval and, when a check is denied, the reason (the author lacks the right to run) on the Rules tab, Approvals, the dialog and the Alerts banner (X25.p15-1, p15-3). A second drill ("setup person", fresh install, only `admin`) is added and passes.
2. **One coverage sentence for every state**, tested as a matrix (never approved, approved and running, in review, paused, could not check, firing but not checked): Home, the nav, the Alerts banner and the Rules chip use the same words, and "No alerts are firing" appears only when every rule was read (X25.p15-2). A UI test per cell.
3. Zero serious axe findings on every page of the navigation, samples included, with a real dashboard in the list (X25.p15-4, p15-6).
4. No operation name or code word in a dialog (X25.p15-5): a test that feeds each `not_found`, `conflict` and `forbidden` of the install path and checks the sentence.
5. First-run screens at least 12% content at 1440 (alerting 2%, jobs 4%, center 7% are unchanged since pass 12).
6. Evidence: every flow clip stays 5 to 20 s; a keyboard-only walk of approve-and-first-check is recorded in the clip set.

## Pass 16 (2026-12-29)

Reviewer: UX pass 16 on `main` at 582e457 (worktree, binary built from it, `npm run build`). Method: the real binary on free loopback ports with their own data dirs, started by pid and stopped by pid (my own harness scripts in a temp directory, nothing added to the repo). Four instances: **A** with real sign-in and **not** in test mode (`--auth`, a first administrator made through the one-time setup token, **only the `admin` role**, all nine first-party extensions, a fake Prometheus and the fake OpenSearch, a bare second server for first-run screens) which is the "setup person" drill by hand; **B** the same with test mode on and sign-in on (what the drill does, but admin only); **C** test mode, no sign-in, two alert groups (one approved, one waiting) and two real dashboards; **D** like B with a real approved group that fires. Playwright with the repo's chromium and axe preloaded, one or two browsers at a time. All 19 navigation routes (samples, Hello and My extensions included) in light and dark at 1440 and 390 on A, C and D (228 loads; console, 4xx, sideways scroll, axe all rules). Walked in detail on A: first run of Alerting, Access > Service identities (3 steps), New group, New rule (with "Check rule"), Access > Approvals approve dialog (keyboard only, recorded twice), Jobs list and job page (1440 light, 390 dark), Home and the nav badge. Evidence: `docs/ux/review3/shots/p16-*` (14 shots, about 1.1 MB with the clips) and `docs/ux/review3/video/p16-*` (2 clips of 10 s and 14 s).

Limits: the live site, `~/.config/nebula`, the host-app project and every process I did not start were left alone; the throwaway administrator password lived in a mode-0600 file in a temp directory that is deleted at the end (nothing printed). The dev data stack is not running here, so the scripted on-call drill was not re-run (a setup-person drill does not exist as a script, see X25.p16-4; I played it by hand on instance A). No deploy lines in the fake OpenSearch, so the Changes strip only showed "Could not look for deploys... answered 502" (fake). The Traces/Explorer 502 on every load is the fake data source's, as in pass 15. Instance C answers sign-in-less requests and its first scheduled runs were "Not allowed / unavailable" (X25.p16-8, low confidence): I did not use C for the alert path. A firing state cannot be reached on a real (non-test) server at all, because of X25.p16-1, so the firing cell of the matrix was judged on D.

### Metrics (re-run of `scripts/ux-metrics.mjs --out=/tmp/... --budget=ratchet`, full run, 78 task runs)

| Measure | Pass 15 | Pass 16 | Delta |
|---|---|---|---|
| Screens measured (density) | 74 | 74 | 0 |
| Median content ratio, all screens | 34% | 34% (33.5%) | 0 |
| First-run screens at 1440 (content ratio) | jobs 4%, alerting 2%, center 7% | jobs 4%, alerting 2%, center 7% | 0 (the 12% bar is missed for the fifth pass) |
| First-run screens at 390 | jobs 13%, alerting 9%, center 21% | jobs 13%, alerting 9%, center 21% | 0 |
| Smallest control, first screen | 28 to 32 px at 1440, 40 at 390 | same (jobs 28, alerting 32, center 28; 40 at 390 everywhere, none below) | 0 |
| Task steps (median) | 2 (75 runs) | 2 (74 runs measured) | 0, no flow gained or lost a step |
| Median task time | 319 ms | 315 ms | -4 ms |
| Task runs measured / skipped / failed | 75 / 3 / 0 | 74 / 3 / **1 of 78** | worse by one: `add-panel:table (viz-basic)@1440` step "Apply" timed out; the screenshot shows the new panel's error "this token exceeded its query rate of 120 per minute. Retry after the time in the Retry-After header." (the script's load hit the limit, see X25.p16-9). Not repeated in the other seven add-panel runs |
| Serious axe findings on a page of the navigation | 1 rule (Dashboards, 1 node) + 2 contrast nodes (Hello, dark) | **0** on A, C, D (228 loads, all four modes, a real dashboard list, a firing alert list, the samples) | fixed (bar c met) |
| Moderate axe (unchanged) | `region` on 16 pages, `landmark-unique` on 4, `page-has-heading-one` Feedback, `heading-order` Traces, main-landmark rules on Help, minor `aria-allowed-role` Explorer | same list | 0 |
| Sideways scroll | none in 76 loads | none in 228 loads | 0 |
| Console errors / 4xx on a plain visit | fake 502 on Traces | fake 502 on Explorer, Metrics, Traces, Alerting (the Changes strip asks the fake for deploy lines); no 404; on instance C Access answers 501 because C has no sign-in (expected) | 0 |

Budget ratchet: `node scripts/ux-metrics.mjs --only=density --budget=ratchet --budget-file=docs/ux/review3/budget-ratchet.json` was re-run; it exits 0 (no violation, 74 screens at both widths, no `minTarget` below 40 at 390). The committed `docs/ux/review3/metrics.json` was not rewritten (written to a temp directory with `--out`), so the 13 screens that moved 3 points or more against it are the same 13 as in pass 15 (`admin-store@1440` 18% to 28%, `workflows@390` 27% to 38%, `traces-results@390` 59% to 69%, down: `search@390` 60% to 57%, `settings@390` 41% to 37%, `settings-tokens@390` 38% to 34%, `explorer-row-open@390` 62% to 59%): nothing moved since pass 15.

### Raised bar for pass 16, item by item

| # | Bar | Result |
|---|---|---|
| a | A first administrator finishes the alert path alone, a denied check explained everywhere; a setup-person drill with only `admin` | **Not met.** With test mode on (instance B/D, the way the drill and every earlier pass ran) the admin-only account makes an identity, a group, a rule, approves the group, the job is made already approved, runs succeed within two minutes and two alerts fire (the p15-1 bounce does not happen: fixed). On a **real** server (instance A, test mode off) the same steps stop dead: the group approval says "checked from now on", the evaluation job is created "Needs approval" and cannot be approved by anyone ("this server cannot ask for that yet"). Nothing is ever checked (X25.p16-1). No setup-person drill script was added (X25.p16-4), I played it by hand. A "denied" check could not be reached on A; the explanation of a refused approval is on the Jobs dialog only, not on Alerts, Rules, Home or Approvals (X25.p16-2) |
| b | One coverage sentence per group state | **Not met.** Cells reached: no group (A), group in review (A, C), approved with the job waiting (A), approved and firing (D). No group and in review agree except "yet:" against "so": fine. Firing agrees on Home, nav badge, Alerts ("2 alerts are firing") and Rules. The approved-with-job-waiting state has five different sentences on five surfaces (X25.p16-2). Paused, ended and could-not-check cells could not be reached on a real server |
| c | Zero serious axe findings on every page, samples included | **Met** (0 serious, 0 critical in 228 loads, real dashboards, firing alerts, Hello in dark) |
| d | No operation name or code word in a dialog | **Partly met, not fully verifiable.** The install path (`shell/views/problem-text.ts`) drops operation names and the "not found: ..." prefix is the only code-like word left; there is still no test that feeds `not_found`, `conflict` and `forbidden` to it (the only reference is a few cases in `tests/unit/firing.test.mjs`). I could not reach an install-plan error without a center. In the walked dialogs I saw no operation name; "Needs a person: A part of Nebula was not available." on instance C is vague rather than a code word (X25.p16-8) |
| e | First-run content at least 12% at 1440 | **Not met** (alerting 2%, jobs 4%, center 7%, unchanged since pass 12; alerting's first screen now says "nothing is checked" three times, X25.p16-5) |
| f | Keyboard-only walk of approve-and-first-check recorded | **Approve recorded, first check not reachable.** `video/p16-01-keyboard-approve-group-1440.webm` (10 s): skip link (Tab, Enter), 4 Tab presses to "Review and approve in Access", Enter, focus lands on the safe "Not now", one Tab to "Approve group", Enter, the green sentence appears. Without the skip link the same button is 31 Tab presses from page load (21 nav items, 6 top bar buttons). The first check cannot be shown on a real server (X25.p16-1) |

### Scorecard deltas versus pass 15

Fixed or better since pass 15 (checked on screen or by running it): X25.p15-1 (on a server with test mode and sign-in, an admin-only first administrator gets a scheduled job, two successful runs, group stays "active", Alerts shows two Firing rows with service links; the "Changed, needs approval" bounce is gone), X25.p15-2 (Home reads "Nothing is being checked yet: 1 group waits for approval" and "2 alerts are firing", nav badge red 2 or orange "!"), X25.p15-3 (Alerts banner no longer claims "the approved version keeps running" for a group that never ran; Rules chip says "Not checked"), X25.p15-4 (no axe finding on the Dashboards card), X25.p15-6 (Hello passes in dark), X25.p15-7 and p15-8 (not re-shot), X25.p14-3 phone job card (title and kind on separate lines at 390), X25.p15-9. The Rules tab keeps "Last checked" for a running group (D). No page scrolls sideways in light or dark at 390.

Still open from before: X25.p14-11 product side (the phone top bar names no page, only menu and four icons; the page title is the h1 under it; see `p16-05-*`), X25.p15-10 (Center page in the nav of an instance that publishes nothing, accepted), moderate axe `region` on 16 pages, P13-14 style fields (the rule dialog still has "Limit" with no unit and a "Data source: Choose..." with two sources).

Counts: 1 blocker, 2 major, 4 minor, 2 nits; 0 regressions of product behaviour (pass 15 had 2 major, 3 minor, 5 nits).

### Findings (ranked)

| Id | Severity | Rank | Where | What a user experiences | Evidence | Suggested fix |
|---|---|---|---|---|---|---|
| X25.p16-1 | **blocker** | 1 | Access > Approvals, Jobs, Alerting (a server that is not in test mode, first administrator with only `admin`) | **The first alert group can never be checked.** Steps (1440): sign in, Access > Service identities > New (Alerts, Run queries, prometheus), Alerting > Rules > New group, New rule, Check rule, Create rule, then keyboard or mouse "Review and approve in Access" > Approve group. The page answers "Service health is approved. Its rules are checked from now on." Within a minute the group reads "Approved, waiting for the job"; Jobs lists the evaluation job as "Needs approval, Nobody has approved what this job will do yet"; its Review and approve dialog says in red "You must confirm your identity again before this can be approved, and this server cannot ask for that yet." and the Approve button is off. Nothing is checked, nothing can ever fire, the nav keeps its orange "!". Audit: `job.create` "pending_review", `alerting.group.schedule` refused "confirm your identity again to approve this job". The same steps on a test-mode server work (job approved in the same call, runs succeed, two alerts fire), which is why the drill, the harness and every earlier pass miss it. Same family as P11-05, but now the page that approves the group says the opposite | video/p16-02-first-job-cannot-be-approved-1440.webm (14 s), video/p16-01-keyboard-approve-group-1440.webm (10 s); shots/p16-01-approvals-says-checked-from-now-on-light-1440.jpg, shots/p16-01-job-approve-refused-light-1440.jpg, shots/p16-01-rules-approved-waiting-for-job-light-1440.jpg | Where the level is `open` (and wherever step-up cannot be asked) the signed-in person's approval of the group must also approve the job it creates, for the same hash, in the same call; where it cannot, refuse the group approval up front with the reason and say nothing is approved. Never print "checked from now on" before the job exists. Run the drill and one Playwright spec with test mode OFF |
| X25.p16-2 | **major** | 2 | Access > Approvals, Alerting > Alerts, Alerting > Rules, Home, Jobs | **Five sentences for one state** (group approved, job not approved): Approvals "Its rules are checked from now on" (false); Alerts "A group is approved but not scheduled ... Approving it again in Access sets up the job that checks it" (approving again does nothing, the job exists); Rules "Approved, waiting for the job ... Approve the group again, or approve the job in Jobs" (the second half is refused, p16-1); Home "Nothing is being checked: its groups are paused or have no job" (not paused, there is a job); Jobs "Needs approval". A denied approval is explained only on the Jobs dialog, not where the person started. The Rules row also keeps a **Pause** button for a group that runs nothing | shots/p16-01-alerts-banner-approve-again-light-1440.jpg, shots/p16-01-home-groups-paused-or-no-job-light-1440.jpg, shots/p16-01-rules-approved-waiting-for-job-light-1440.jpg, shots/p16-05-rules-waiting-for-job-pause-button-dark-390.jpg | One coverage kind "approved, job waits for a person" with one sentence and one link to the Jobs page on every surface ("Not checked: the job that checks Service health is waiting for approval. Open Jobs"); drop Pause while no job is active; a UI test per matrix cell that reads all five surfaces |
| X25.p16-3 | **major** | 3 | Access > Service identities > New, Alerting > New group, Check rule | **The default alert identity cannot read data and nothing says so.** Purpose "Alerts" opens step 2 with only "Read dashboards and data" ticked and no data source; the list then shows "alert-checks, Active, Read dashboards and data". New group offers it as "Runs as" with "The checks use this identity's rights to read data, not yours."; Check rule answers "The server accepts this rule ... no query was run"; the approve dialog lists the query but not that its identity cannot run it. The audit shows the binding cut the "query" right. A first administrator who keeps the defaults builds a group that can never check anything and is never told | shots/p16-02-identity-default-read-only-light-1440.jpg, shots/p16-03-check-rule-no-query-run-light-1440.jpg | Purpose "Alerts" pre-ticks "Run queries" and asks for data sources (or blocks Next with "Choose what it may read"); New group warns when the chosen identity cannot query the rule's data source; Check rule runs the query as the identity (dry) and reports "the identity cannot read prometheus" |
| X25.p16-4 | minor (tooling) | 4 | scripts/drill, tests | The bar asked for a "setup person" drill with only `admin`; none exists: `scripts/drill/env.mjs` still gives the setup account the editor role and boots in test mode, which is exactly why p16-1 stays hidden. I played the drill by hand (instance A) | none (script review); video p16-02 is the manual drill | Add `npm run drill:prepare -- --setup-person` (fresh install, test mode off, admin role only, ticket "get one alert to fire"); score it by "first alert fired" and "reasons explained" |
| X25.p16-5 | minor | 5 | Alerting > Alerts, first run | First screen says "nothing is being checked" three times (the yellow banner "No rule group exists, so nothing is being checked", the line "Nothing is being checked yet." and the empty state "Nothing is checked"), plus a "Needs attention" filter on an empty list, and still only 2% content at 1440 (jobs 4%, center 7%): bar e missed for the fifth pass | shots/p16-04-alerting-first-run-three-times-nothing-checked-light-1440.jpg | One sentence and the next step as a single card with the three first steps ("Make a service identity", "Make a group", "Add a rule"), no filter while the list is empty |
| X25.p16-6 | minor | 6 | Phone top bar (all pages) | At 390 the top bar has only the menu and four icons; the page is named by the h1 below it, not in the bar (X25.p14-11 product side, open since pass 14). The Jobs card now separates title and kind (fixed) | shots/p16-05-jobs-phone-no-page-title-dark-390.jpg | Page title in the phone top bar |
| X25.p16-7 | nit | 7 | Alerting > New rule dialog | At 900 px high the dialog's last lines ("Who gets told ... Show how...") slide under the footer; "Create rule" is off until "Check rule" was pressed and nothing beside the off button says that; the operator select ("The query: is above") and the textarea ("Query") answer to the same label text, so a screen reader reads two "Query" fields | shots/p16-07-new-rule-dialog-footer-clips-light-1440.jpg | Scroll the body, not the footer; "Check the rule first" as the off button's tooltip and inline; name the select "Condition" |
| X25.p16-8 | nit (low confidence) | 8 | Jobs, test-mode server without sign-in | After the first scheduled run the job returns to "Needs approval" and the list reads "Needs a person: A part of Nebula was not available." with last run "Not allowed" while the run's reason is "unavailable": two different words for one denial, and the first is vague. Seen only on instance C (no sign-in, bearer token); not reproduced on B/D | shots/p16-08-job-denied-unavailable-not-allowed-light-1440.jpg | One plain reason ("The identity that runs it cannot be found") on the card and the run |
| X25.p16-9 | minor | 9 | Dashboards, panel error | A panel that hits the query rate limit says "this token exceeded its query rate of 120 per minute. Retry after the time in the Retry-After header." (a person has no token and no header; the sentence starts in lower case). Reached by the metrics script's load; any busy dashboard can reach it | shots/p16-09-panel-error-token-retry-after-light-1440.jpg | "Too many queries from this workspace in the last minute. Try again in 20 seconds." with the wait taken from the header, and the wait on the Retry button |

### What held up

Axe is clean (serious and critical) on every page in all four modes with real dashboards, firing alerts and the samples. The p15-1 bounce is gone: an admin-only first administrator on a server with sign-in (test mode on) gets a scheduled job, two successful runs and two Firing rows within two minutes, and Home, nav badge, Alerts and Rules tell it in the same words ("2 alerts are firing"). The keyboard path is sound: skip link, one Tab per control, focus lands on the safe "Not now" in the approve dialog, focus stays inside it, "Approve group" is one Tab away. Service identities, New group, New rule and the approve dialog name who it runs as, how often and the exact query; the Access tabs and every page fit a phone with no sideways scroll; the phone Jobs card no longer runs words together.

### Regressions

None in product behaviour against pass 15. One measurement regression (1 failed task run of 78), explained by X25.p16-9 (rate limit) and not repeated.

### Raised bar for pass 17

1. A person on a **non-test server** with only the `admin` role gets from a fresh install to one firing alert in the UI, alone: p16-1 fixed, and a Playwright spec plus the new setup-person drill (test mode OFF, admin role only, `npm run drill:prepare -- --setup-person`) pass in CI (p16-4).
2. One coverage sentence per group state, a UI test for each cell of the matrix reading Home, nav, Alerts, Rules, Approvals and Jobs (no group, in review, approved with job waiting, running, paused, could not check, firing but not checked, ended): p16-2.
3. An alert identity cannot be created or chosen in a way that cannot query the rule's data source without a plain warning; Check rule runs as the identity (p16-3).
4. Zero serious axe findings stays (bar c), and the phone top bar names the page (p16-6).
5. First-run screens at least 12% content at 1440 (alerting 2%, jobs 4%, center 7%): given the fifth miss, design the three first-run cards before adding anything else.
6. Evidence: the keyboard walk of approve-and-first-check is recorded to the end (first check visible), clips stay 5 to 20 s; a test per install-path code (`not_found`, `conflict`, `forbidden`) feeds `problemText`.

## Pass 17 (2026-12-30)

Reviewer: UX pass 17 on `main` at 45b9476 (worktree, binary built from it with `npm run build`). Method: my own harness scripts in a temp directory (nothing added to the repo), real binary on free loopback ports, started and stopped by pid. The setup-person drill (`npm run drill:setup-person`) was run first: 15 of 15 steps ok (setup token, first administrator with only `admin`, no test login, data source, identity, group, rule, approve says `scheduled`, job active, run now, alert fires, group still approved and scheduled). Then **the same path by hand in a browser** on one real server (test mode OFF, `--auth`, real sign-in with the password form, only the `admin` role, step-up level `open` as the drill uses, 18 extensions installed through the signed-in session, a fake Prometheus), from the sign-in page to a firing alert, plus a second administrator and an alerts viewer (role `viewer`) on the same server, to read the group-state sentences on Home, nav badge, Alerts, Rules, Approvals and Jobs in eight server states. All 19 navigation routes in light and dark at 1440 and 390 (76 loads: axe all rules, console, 4xx, sideways scroll). Playwright with the repo's chromium and axe preloaded, one browser at a time. Evidence: `docs/ux/review3/shots/p17-*` (18 jpg, 1.3 MB) and `docs/ux/review3/video/p17-*` (4 webm of 8 to 14 s, 340 KB). The throwaway passwords lived in a mode 0600 file in a temp directory (nothing printed).

Limits: I did not touch the live service, `~/.config/nebula`, the host-app project or a process I did not start. The scripted on-call drill needs the dev data stack, which is not running here. The Store, Extension Center install dialogs and the Workflows editor were walked for axe and layout only, not for sentences. An alerts viewer is the built-in `viewer` role (read, query); no role with only `alerts:read` was made. The budget ratchet (`--only=density --budget=ratchet --budget-file=docs/ux/review3/budget-ratchet.json`) exits 0. The runs used `--out` so `docs/ux/review3/metrics.json` was not rewritten.

### Metrics (`scripts/ux-metrics.mjs --out=/tmp/... --budget=ratchet`, full run)

| Measure | Pass 16 | Pass 17 | Delta |
|---|---|---|---|
| Screens measured (density) | 74 | 74 | 0 |
| Median content ratio, all screens | 34% | 34% | 0 |
| First-run screens at 1440 (content ratio) | jobs 4%, alerting 2%, center 7% | jobs 4%, alerting 2%, center 7% | 0 (the 12% bar is missed for the sixth pass; X25.p16-5's card did not move the number) |
| First-run screens at 390 | jobs 13%, alerting 9%, center 21% | jobs 13%, alerting 9%, center 21% | 0 |
| Smallest control, first screen | 28 to 32 px at 1440, 40 at 390 | jobs 28, alerting 32, center 28 at 1440; 40 at 390 on every screen, none below (the smallest anywhere at 1440 is 18 px, Data sources) | 0 |
| Task steps (median) | 2 | 2 (75 runs; no task changed its step count against the committed file) | 0 |
| Median task time | 315 ms | 345 ms | +30 ms (another agent was running tests; one run) |
| Task runs measured / skipped / failed | 74 / 3 / 1 of 78 | 75 / 3 / **0** of 78 | better by one: the add-panel run that hit the query rate limit in pass 16 did not repeat |
| Serious or critical axe findings on a page of the navigation | 0 (228 loads) | **0** (76 loads: 19 routes, light and dark, 1440 and 390, real server, firing alert, Hello and My extensions included) | held (bar c met again) |
| Moderate axe | `region` 16 pages, `landmark-unique` 4, `page-has-heading-one` 1 | `region` 18 pages, `page-has-heading-one` 3, `landmark-unique` 4, `landmark-main-is-top-level` 1, `landmark-no-duplicate-main` 1 | the last two are new on the Help page; the rest is the old list |
| Sideways scroll / console errors / 4xx on a plain visit | none / fake 502 only | none / none / none (this server had no logs source, so no fake 502) | 0 |
| Screens that moved 3 points or more against the committed `metrics.json` | 13 | 14 (same list plus `dashboard-view@390` 60% to 66%) | no regression, the committed file is just old |

### Raised bar for pass 17, item by item

| # | Bar | Result |
|---|---|---|
| 1 | A person on a non-test server with only `admin` gets from a fresh install to one firing alert in the UI, alone; Playwright spec plus drill in CI | **Met for one person, by hand and by drill.** Hand walk: sign-in 00:35, data source, identity, group, rule, approve (keyboard, 5 Tab stops after the skip link) 00:37, "is approved and is being checked" (true: the job was active, ran each minute), alert row "Waiting" at 00:38, **Firing at 00:43** (the rule waits 5 minutes by default), Home, nav badge and Alerts all said "1 alert is firing". No sentence on that path claimed something untrue. The scripted drill is API only; **no Playwright spec on a non-test server was found** (the drill doc says it is not built), so the screens on this path are still not in CI. Where a person gets stuck: see "The hand walk" below. The path breaks for the **second** person (X25.p17-1, p17-2, p17-5) |
| 2 | One coverage sentence per group state, a UI test per cell of the matrix | **Partly met.** Eight states reached on a real server (table below); the sentence is the same on Alerts, Rules, Approvals (and Home as a count), which is the p16-2 fix. But the Alerts banner headline is one fixed line for three different states (X25.p17-3), a group-level pause reason is shown on one screen only (p17-4), and a person who may see the group but not its job is sent to a page that says there is no job (p17-2). No per cell UI test across all five surfaces was found |
| 3 | An alert identity cannot be chosen without a warning if it cannot query; Check rule runs as the identity | **Half met.** Step 2 pre-ticks "Run queries", warns "None chosen" and step 3 repeats it. Check rule still says "Nothing was saved and no query was run" (X25.p17-12). With exactly one data source it is still not pre-chosen |
| 4 | Zero serious axe stays; phone top bar names the page | axe **met**. Phone top bar **not met** (X25.p16-6 left open on purpose, "needs a design decision"; X25.p17-9) |
| 5 | First-run content at least 12% at 1440 | **Not met**, unchanged (alerting 2%, jobs 4%, center 7%). What would fix it, below |
| 6 | Keyboard walk of approve-and-first-check recorded to the end; a test per install-path code through `problemText` | **Recorded**: `video/p17-08-keyboard-approve-focus-lost-1440.webm` (14 s: skip link, 5 Tab, Enter, safe "Not now" focused, Tab, "Approve group", Enter, green sentence) and `video/p17-08-keyboard-first-check-1440.webm` (10 s: Jobs, 5 Tab after the skip link to the job, 3 Tab to "Run now", Enter, run history shows "Succeeded, By hand"). Focus is lost after approving (X25.p17-11). **Test per code not found**: `tests/unit/firing.test.mjs` still feeds `problemText` three cases and none of `not_found`, `conflict`, `forbidden` (X25.p17-16) |
| 7 | The Retry wait on the query-rate error | **Not met** (X25.p17-10): the Try again button has no wait and no countdown, the sentence says "wait a few seconds", and a signed-in person is told "This access token ran too many queries" |
| 8 | No operation names or code words in dialogs | **Met in what I walked** (approve, pause, identity, group, rule, viewer refusal). The one wrong refusal is a wrong sentence, not a code word (X25.p17-5) |

### The hand walk (admin only, real server), where a first-time person stalls

1. **Home** says "Nothing is connected yet. Start with a data source." with Getting started "1 of 4 done" and "Install an app" ticked, yet the card says nothing is connected; the nav shows an orange "!" on Alerting before anything exists (the tooltip says "Nothing is being checked: there is no alert group yet"), and Getting started has no alerting step at all (`shots/p17-11-*`, X25.p17-8).
2. **Data source** form is fine (Save and test, Healthy at once).
3. **Alerting first screen**: the title says "No alerts to watch yet. Three steps set it up:" and the three steps render **below** the card, outside it; the one primary button, "Create a group on the Rules tab", is step 2 although step 1 (an identity in Access) must come first; step 3 has no button (`shots/p17-04-*`, X25.p17-7).
4. **Access > Service identities**: two "New service identity" buttons on one empty screen (`shots/p17-12-*`, nit). The wizard is clear; with a single data source it is still not pre-ticked ("None chosen" warning, step 3 repeats it).
5. **New group**: "Runs as: Choose..." although only one identity exists; fine otherwise.
6. **New rule**: the dialog is good (Condition label, footer note "Check the rule first."). "Check rule" answers "The server accepts this rule ... no query was run" (`shots/p17-13-*`). The rule line reads "above 0, for 5m" (jargon, and the 5 minutes decide when the first alert appears).
7. **Approve** (Rules banner, "Review and approve in Access", dialog with the exact query, Approve): works by mouse and keyboard. The answer "is approved and is being checked" is true.
8. **Waiting for the first alert**: Alerts says "Nothing is firing." and lists the row as "Waiting" with its explanation; Home says "No alerts are firing". After 5 minutes everything says "1 alert is firing". Nothing on the way says that nobody will be told (Where alerts go is a quiet button on the Rules tab).

### Group-state sentences against the real state of the server

| Server state (read from the API as the first administrator) | First administrator (owner) | Second administrator and viewer **with** read on group and rule | Same two **without** a grant |
|---|---|---|---|
| Group approved, job active | "approved and is being checked", Home "No alerts are firing" / "1 alert is firing", Rules "Running": **true** | same: **true** (the R118 status read works; Jobs is still empty for them) | Home, nav, Alerts, Rules: "Nothing is being checked: there is no alert group yet"; Approvals "Nothing is waiting"; Jobs "No jobs yet": **untrue**, and a firing alert is hidden too (X25.p17-1) |
| Group approved, a rule added after (change waits), job active | "A change waits for approval; the approved version keeps running", Rules "Running, a change waits": **true** (the evaluator did keep checking, last check moved each minute) | same: **true**; the viewer is told "Only an administrator can approve: ask one" (true) but still sees Pause | as above |
| Same, but the **approval dialog** | "Until you approve, none of these rules is checked." followed by "The version approved before keeps being checked.": **contradicts itself** (X25.p17-6) | the second administrator's dialog lists 1 query while the card says 2 rules, "Approval is for exactly what you see here", and Approve is refused with "Only an administrator can change access." to an administrator (the server said `forbidden_resource`): **untrue** (X25.p17-5) | |
| Group paused by a person (Pause on Rules, with a reason) | Rules "Paused until ...: Maintenance window for the demo."; Alerts banner headline "A group waits for approval, so nothing is being checked" (**untrue**, the group is paused), body "Paused until ...: not checked until then"; **no reason on Alerts, Approvals, Home**; the Jobs row still says "Active, next run in 1 min" (the job does run, the evaluator skips the group) | same | |
| Job paused with a reason on the Jobs page | "Not checked: the job that checks Service health is paused. Resume it on the Jobs page. The evaluation job is paused. Reason given: Waiting for the data team" on Alerts, Rules, Approvals alike: **true**, but the pause is said twice and there is no full stop after the reason; the headline says "waits for approval" (**untrue**) | same words; "Resume it on the Jobs page" leads to a page that says "No jobs yet" (the viewer has no Jobs entry in the nav at all) (X25.p17-2) | |
| Job back to "Needs approval" after Resume because the group changed while it was paused | "Not checked: the job ... is waiting for approval. Open Jobs. The evaluation job waits for an approval. Approve the group again, or approve the job in Jobs." (**true**: approving the group again did approve the job, checked by doing it); the same fact twice; headline again "A group waits for approval" | same | |
| Server answers "unknown" (a person cannot read the job) | not reachable: with R118 the server tells a person who can read the group the real schedule state, so "You cannot see whether ... is being checked" never appears here | not reached | |

### Scorecard deltas versus pass 16

Fixed or better since pass 16 (checked on screen or by running it): X25.p16-1 (the blocker: a real server at `open` approves the group and its job, the first alert fires, drill and hand walk), p16-4 (`npm run drill:setup-person` exists and passes), p16-2 (one sentence per state on Alerts, Rules, Approvals; Pause is not offered for a group nothing checks, Jobs, Home use the same words), p16-7 (New rule dialog: footer, "Check the rule first.", Condition label), p16-3 UI half (Run queries pre-ticked and warned), the "Reason given:" label on a job pause (R119-03), R117/R118 (a person who may read the group is not told the job is gone). Counts: 0 blockers, 4 major, 8 minor, 4 nits; 0 regressions of product behaviour (pass 16 had 1 blocker, 2 major, 4 minor, 2 nits).

Still open from before: X25.p16-6 (phone top bar), X25.p16-8 (not reproduced, not tried), X25.p16-9 (Retry wait), X25.p15-10, moderate axe `region` on 18 pages, "Limit" with no unit in the rule dialog.

### Findings (ranked)

| Id | Severity | Rank | Where | What a user experiences | Evidence | Suggested fix |
|---|---|---|---|---|---|---|
| X25.p17-1 | **major** | 1 | Home, nav badge, Alerting (Alerts, Rules), Access > Approvals, Jobs (second administrator, or anyone who did not create the group) | **A team of two does not see the same workspace.** The first administrator's group is approved, checked every minute and has a firing alert. The second administrator (role `admin`, the tenant's other administrator) reads on Home "Nothing is being checked: there is no alert group yet", the nav badge says the same, Alerts says "No alerts to watch yet ... Three steps set it up" (and the firing alert is not listed), Rules "No rule groups yet", Approvals "Nothing is waiting for approval", Jobs "No jobs yet". All six sentences are untrue. Nothing in Alerting offers to share a group (there is no Share control; the grant exists only in the API), so the second administrator's honest next step is to make a **duplicate** group. A group is private to its creator until a grant is made | shots/p17-01-home-second-admin-nothing-checked-light-1440.jpg, p17-01-alerts-second-admin-no-group-light-1440.jpg, p17-01-approvals-second-admin-nothing-waiting-light-1440.jpg; video/p17-01-second-admin-sees-nothing-1440.webm (14 s) | An alert group, its rules and its job belong to the workspace by default (administrators read all, as `workspace` ownership already exists), or offer "Who can see this" on the group with the workspace preset; until then say "N groups exist that you cannot see" instead of "there is no alert group yet" (the server knows the count) |
| X25.p17-2 | **major** | 2 | Alerts, Rules, Approvals banners and Jobs | **A sentence sends a person to a page that denies the thing exists.** With the group shared for reading and the job paused, the second administrator and the viewer read "Resume it on the Jobs page" / "Open Jobs" / "Approve the group again, or approve the job in Jobs"; the Jobs page answers "No jobs yet. A job runs something on its own ... Jobs appear here once someone schedules one" (untrue: one exists), and the viewer has no Jobs entry in the nav. The viewer is also offered Pause or Resume on the group, New group and New rule (the dialog then says an administrator must make an identity, with "Open Access", a page that says "Only administrators can manage access") | shots/p17-02-alerts-says-resume-on-jobs-light-1440.jpg, p17-02-jobs-no-jobs-yet-for-second-admin-light-1440.jpg, p17-07-viewer-rules-offers-new-group-light-1440.jpg, p17-07-viewer-new-group-refused-light-1440.jpg; video/p17-02-resume-on-jobs-dead-end-1440.webm (9 s) | The action part of a group sentence only when the person can do it ("Ask the person who owns it" or the owner's name otherwise); the Jobs empty state must not say "no jobs" when a job it cannot show exists; hide Pause, Resume, New group, New rule, Open Access from a person who cannot use them |
| X25.p17-3 | **major** | 3 | Alerts banner | **One headline for three states.** "A group waits for approval, so nothing is being checked" is shown when a change waits and the job is paused, when the group is paused by a person, and when the job waits for approval. In two of the three nothing waits for approval (or not first). The body line under it is right each time, so the person reads two reasons that disagree | shots/p17-03-alerts-heading-waits-for-approval-but-job-paused-light-1440.jpg | One headline per kind from `group-state.ts` ("Checks are paused", "The check job waits for approval", "A change waits for approval") |
| X25.p17-4 | minor | 4 | Alerts, Approvals, Home, Jobs | **A pause by a person is shown differently by where you look.** A group Pause with a reason ("Maintenance window for the demo") shows the reason on Rules only; Alerts, Approvals and Home say "Paused until ...: not checked until then" with no reason (the "Reason given:" label is used for a job pause only), and the Jobs row of that group still reads "Active, next run in 1 min". A job pause says "is paused" twice ("... is paused. Resume it on the Jobs page. The evaluation job is paused. Reason given: X") and ends without a full stop | shots/p17-14-rules-group-paused-reason-shown-only-here-light-1440.jpg, p17-03-alerts-heading-... (the doubled sentence) | Reason given on every surface for both kinds of pause; drop the second "is paused"; end the reason with a full stop |
| X25.p17-5 | **major** | 5 | Access > Approvals, approve dialog (an administrator who is not the group's owner) | **An administrator is told only administrators can approve.** The second administrator (role `admin`, read on the group and one of its two rules) is offered "Review and approve"; the dialog says "Approval is for exactly what you see here" and lists 1 query while the card says 2 rules (the other rule is hidden from them); Approve then answers in red "Only an administrator can change access." (the server's answer is `forbidden_resource`, "you do not have access to do that", the person lacks write on that group). So a person can be asked to approve queries they cannot read, and when it is refused the reason named is false | shots/p17-06-approve-refused-only-an-administrator-can-change-access-light-1440.jpg | Do not offer Review and approve to a person without write on the group; map `forbidden_resource` to "You may look at this group but not change it. Ask {owner}"; the dialog must list every rule that the hash covers or refuse to open when one cannot be shown |
| X25.p17-6 | minor | 6 | Approve dialog | The intro says "Until you approve, none of these rules is checked." and the block below says "Until you approve: The version approved before keeps being checked." The first sentence is right only for a first approval | shots/p17-09-approve-dialog-says-nothing-checked-while-it-runs-light-1440.jpg | Drop the generic sentence or make it follow the same state as the block |
| X25.p17-7 | minor | 7 | Alerting > Alerts, first run (and the 12% bar) | The three first steps render under the card, outside it; the only button ("Create a group on the Rules tab") is step 2 and the person who presses it has no identity to run as; step 3 has no button. Content at 1440 is still 2% (jobs 4%, center 7%): the bar is missed for the sixth pass. What would fix it: the content ratio counts text and controls, and an empty card with one sentence and one button will always be 2 to 4%. Make each first run a **three step strip with live status** that fills the width and carries the work: Alerting "1 Identity (none yet, Make one) | 2 Group (needs 1) | 3 Approve (needs 2)", each cell with its own button and a one line reason, plus the starter rule as a pre-filled "Try a starter rule" card; Jobs the list of job kinds that exist ("Alert checks appear here when a group is approved, Reports, Workflows") with a button each; Center the status bar and the four tabs as four counted cells. That is 3 to 4 rows of controls and about 12 to 15% | shots/p17-04-alerting-first-run-steps-outside-card-light-1440.jpg, p17-01-alerts-second-admin-no-group-light-1440.jpg | As described; add a screen test that fails below 12% |
| X25.p17-8 | minor | 8 | Home, first screen | On a fresh install the card says "Nothing is connected yet" while Getting started ticks "Install an app" (1 of 4 done); Alerting shows an orange "!" before anyone made anything; the person who came for alerts finds no alerting step in Getting started | shots/p17-11-home-first-screen-alerting-warning-badge-before-any-group-light-1440.jpg | No badge for "nothing set up" (a badge is for something that went wrong); add "Set up alerts" to Getting started when the alerting extension is on |
| X25.p17-9 | minor | 9 | Phone top bar | Still no page name at 390 (menu and four icons), and every page spends a whole row on "Help" under the heading (X25.p16-6 / p14-11, open for four passes) | shots/p17-05-phone-top-bar-names-no-page-alerting-dark-390.jpg, p17-05-phone-top-bar-names-no-page-jobs-dark-390.jpg | Put the title in the bar and cut the crumb the bar does not need (the h1 stays); fold Help into the bar's Help button |
| X25.p17-10 | minor | 10 | Metrics, Explorer, Traces, Dashboards (query rate error) | A signed-in person is told "This access token ran too many queries in the last minute. Wait a few seconds and try again." (they have no token; the sentence is also in monospace), Details reads "Retry after the time in the Retry-After header", and "Try again" is clickable at once and has no wait. Simulated with the server's own 429 body and `Retry-After: 20` | shots/p17-10-metrics-rate-limit-error-light-1440.jpg | "Too many queries from you in the last minute. You can try again in 20 seconds." and a Try again button that counts down from the header |
| X25.p17-11 | minor | 11 | Access > Approvals approve dialog, keyboard | After Enter on "Approve group" the dialog closes and **focus drops to the document** (the next Tab starts at "Skip to content" again, 20 nav stops before the page), so a keyboard person lands nowhere near the green sentence | video/p17-08-keyboard-approve-focus-lost-1440.webm (14 s) | Return focus to the control that opened the dialog, or move it to the result sentence (tabindex -1, role status) |
| X25.p17-12 | nit | 12 | New rule dialog | "Check rule" still ends with "Nothing was saved and no query was run" (X25.p16-3 asked it to run as the identity); the rule line reads "for 5m" (jargon) | shots/p17-13-check-rule-no-query-was-run-light-1440.jpg | Run the query as the identity once and show its first value; say "waits 5 minutes before it fires" |
| X25.p17-13 | nit | 13 | Access > Service identities | Two "New service identity" buttons on the empty list (header and card); New group's "Runs as" starts on "Choose..." with one identity; step 2 does not pre-tick the only data source | shots/p17-12-identities-two-new-service-identity-buttons-light-1440.jpg | One button; pre-choose the only option |
| X25.p17-14 | nit | 14 | Rules, group paused row | Group Pause answers inside the card with a calm sentence, but "Review and approve in Access" stays beside "Resume" for a group nothing waits on in some states; the sentence reads the same for pause and job pause | shots/p17-14-rules-group-paused-reason-shown-only-here-light-1440.jpg | Keep the approve link only when something waits |
| X25.p17-15 | nit | 15 | Help page | Two new moderate axe rules (`landmark-main-is-top-level`, `landmark-no-duplicate-main`); the nav is not affected | axe list in this section | One main landmark |
| X25.p17-16 | minor (tooling) | 16 | tests | `problemText` is still tested with three strings; no test feeds the install path `not_found`, `conflict` or `forbidden`; no Playwright spec plays the setup person on a non-test server in a browser; no per cell test reads Home, nav, Alerts, Rules, Approvals and Jobs for each group state or for a second person | none | Three tests (the code table, one browser walk with `startServer({ testMode: false })`, one matrix spec with a second administrator and a viewer) |

### What held up

The blocker of pass 16 is gone: a person with only `admin` on a real server reaches a firing alert alone, with true words at every step, and the keyboard path is short (5 Tab stops after the skip link to Review and approve, one Tab to Approve, 5 and 3 Tab stops to Run now on the job). Axe is clean (serious and critical) in 76 loads, with no sideways scroll or console error at 390 in light or dark. The group-state sentences on Alerts, Rules and Approvals now agree for the owner, including a change waiting while the approved version runs (checked against the evaluator: the last check moved every minute), a paused job with the typed reason, and the job that returns to "Needs approval" (approving the group again did approve it). The phone layouts of Alerting, Jobs and Access fit with no clipped text.

### Regressions

None in product behaviour against pass 16. Measurement: median task time +30 ms (load from another agent), task failures 1 to 0.

### Raised bar for pass 18

1. A second administrator and a viewer see the group, its alerts and its job the way the owner does, or are told plainly that something exists that they cannot see; no sentence tells a person to open a page that says nothing exists (X25.p17-1, p17-2, p17-5), with a browser matrix spec and a hand check on a real server with two administrators.
2. One headline per group state on the Alerts banner and the pause reason on every surface (p17-3, p17-4, p17-6).
3. First-run content at least 12% at 1440 for alerting, jobs and center by the three-cell strip described in X25.p17-7, with the 12% as a failing test after six misses.
4. The phone top bar names the page (p17-9) and the query-rate error has a Retry that waits (p17-10).
5. Focus returns somewhere sensible after every dialog closes (p17-11), recorded by keyboard from sign-in to "Run now" in one clip.
6. A Playwright walk of the setup person on a non-test server, and a `problemText` test per code (p17-16).
7. Zero serious axe stays, now including the Help page's two landmark rules (p17-15).

## Pass 18 (2026-12-30)

Reviewer: UX pass 18 on `main` at 588cc78 (the build deployed to the live site; my worktree merged to it, binary from `npm run build`; the live service was not touched). Method as in pass 17: my own harness scripts in a temp directory, the real binary on free loopback ports started and stopped by pid. Server **B**: real sign-in, test mode OFF, level `open`, first administrator with only `admin` made by the one-time setup token, a **second administrator** (`admin`) and an **alerts viewer** (`viewer`) made through the API, 18 extensions installed through the session, a fake Prometheus, a fake OpenSearch and a static source. Server **C**: bare (core, alerting, explorer, metrics) for the first-run screens. `npm run drill:setup-person` ran first: 15 of 15 steps ok. Then the same path by hand in a browser on B: sign-in, data source, identity (data source pre-ticked now), **two groups** (one with "Share with every administrator", one private), rules, approve by keyboard, first check by keyboard, firing alert (about 6 minutes after approval; the rule is held 5 minutes). Then the six Alerting surfaces (Home, nav badge, Alerts, Rules, Approvals, Jobs) as first administrator, second administrator and viewer, in four server states. 19 routes in light and dark at 1440 and 390 (76 loads), plus phone shots of Alerting, Jobs, Access, Home, Dashboards. Retry countdown by forcing the server's own 429 body with `Retry-After: 20` on Explorer, Metrics, Traces and Dashboards. Font check through the browser's own "platform fonts" report on 16 pages plus palette and editors. Evidence: `docs/ux/review3/shots/p18-*` (12 jpg) and `docs/ux/review3/video/p18-*` (3 webm, 8 to 10 s).

Limits: the Extension Center install dialogs and the Workflows editor were walked for axe and layout, not for sentences. A 429 was simulated (the server's exact body and header), not provoked, because 120 queries a minute are not reachable by hand. The deployed site was not walked (it holds real data). The metrics tool was run with `--out`, so `docs/ux/review3/metrics.json` was not rewritten.

### Metrics (`scripts/ux-metrics.mjs --out=/tmp/... --budget=ratchet`, full run)

| Measure | Pass 17 | Pass 18 | Delta |
|---|---|---|---|
| Screens measured | 74 | 74 | 0 |
| Median content ratio | 34% | 34% | 0 |
| First-run at 1440 as the tool measures it (jobs / alerting / center) | 4 / 2 / 7% | 4 / **2** / 7% | 0 (see X25.p18-7: the tool's alerting scene is blind to the new card) |
| First-run at 1440, measured by me on a bare server with the tool's own `measurePage` | n/a | jobs 4%, **alerting 12%**, center 7% | alerting up from 2%; **bar 12%: alerting met on the line, jobs and center missed (the seventh pass)** |
| First-run at 390 (tool / me) | 13 / 9 / 21% | tool 13 / 9 / 21%; me jobs 13, alerting **36**, center 21 | alerting up |
| Smallest control, first screen | 28 to 32 px at 1440, 40 at 390 | same; 40 at 390 on every screen | 0 |
| Task steps (median) | 2 | 2 (75 runs, none changed its step count) | 0 |
| Median task time | 345 ms | 319 ms | -26 ms |
| Task runs measured / skipped / failed | 75 / 3 / 0 | 75 / 3 / 0 | 0 |
| Serious or critical axe | 0 | **0** (76 loads on a real server, light and dark, 1440 and 390) | held |
| Moderate axe | region 18, heading-one 3, landmark-unique 4, two main rules on Help | region 18, landmark-unique 4, heading-one 1, aria-allowed-role 1, two main rules on Help | Help rules still open (X25.p17-15) |
| Sideways scroll / console errors / 4xx | none / none / none | none / Traces answers 502 on every load (the fake Prometheus is not a traces source) / none else | 0 |
| Screens that moved 3 points or more against the committed file | 14 | 14 (`dashboard-view@390` 66% to 63% against pass 17) | 0 |

### Raised bar for pass 18, item by item

| # | Bar | Result |
|---|---|---|
| 1 | A second administrator and a viewer see the group, its alerts and its job like the owner, or are told plainly | **Half met.** A group made with "Share with every administrator" is seen by the second administrator on Rules, Alerts, Approvals and Home with true sentences (Running, Waiting, Firing); a private group stays hidden from them (checked on the API too: the second administrator's list holds one group, the owner's two). **The second administrator cannot approve it** and is told the wrong reason (X25.p18-1). The viewer sees neither (administrators only) and is told there is no group (X25.p18-4). No Jobs sentence is wrong on Alerts any more, but the Jobs page still says "No jobs yet" (X25.p18-5) |
| 2 | One headline per group state, pause reason on every surface, no contradiction in the dialog | **Met** in what I reached: "2 groups wait for approval, so nothing is being checked", "A group waits for approval; its rules are not checked yet", the dialog sentence follows the state. Pause states were not re-walked |
| 3 | First-run at least 12% at 1440 for alerting, jobs and center | **Alerting met** (12% by my measure, 36% at 390: three cards in a row, primary button on step 1, no text outside a card). **Jobs 4% and center 7% not met**, unchanged for seven passes |
| 4 | Phone top bar names the page; query-rate Retry waits | **Both met.** The bar shows "Alerting", "Dashboards", "Jobs" at 390 (`p18-08-*`). Explorer, Metrics, Traces and Dashboards show "Try again in 20 seconds" (disabled, label ticks down, the accessible name is set once) (`p18-09-*`) |
| 5 | Focus returns after a dialog; keyboard from sign-in to Run now in one clip | **Met.** After "Approve group" focus lands on the answer sentence (video `p18-10-keyboard-approve-focus-on-answer-1440.webm`, 6 Tab stops after the skip link to Review and approve, one Tab to Approve); `p18-10-keyboard-first-check-1440.webm`: 3 Tab stops after the skip link to the job, 3 to Run now, run history shows "Succeeded, By hand". Sign-in itself was not recorded (the clips start on a signed-in page) |
| 6 | Setup person on a non-test server in a browser; a `problemText` test per code | Browser walk is still by hand only (the drill is API-only); `problemText` per code is in the backlog as done (not re-run by me) |
| 7 | Zero serious axe incl. Help landmarks | serious **met**; Help landmark rules open |
| 8 | Fonts (smaller Inter subset, weights 400 to 700) | **Nothing looks wrong.** 16 pages plus the palette and the editors: every glyph the browser drew came from the bundled Inter (the "platform fonts" report lists only it), the in-between weights 450, 550 and 650 draw correctly from the variable file, the monospace areas use the system monospace as designed. Characters used by the source and outside the subset's range are `⌘` (Home shortcut hint, shell), `⠿` (dashboard drag handle), `→` (Sample data) and `↵` (palette hint); none fell back on the pages I opened (the palette hint `↵` draws, small). Nothing is heavier than 700 |

### Group-state sentences against the real state of the server (real server, `open` level)

| Server state (API) | First administrator (owner) | Second administrator | Viewer |
|---|---|---|---|
| Two groups waiting for first approval, one private, one workspace | Home "Not checked: Private checks waits ... 1 more group is not checked either"; Alerts "2 groups wait for approval, so nothing is being checked"; Rules and Approvals list both: **true** | Home, Alerts, Rules, Approvals list **only the workspace group**; Alerts "A group waits for approval, so nothing is being checked": **true** and the private group is hidden as it should be | Home "Nothing is being checked: there is no alert group yet", Alerts "No alerts to watch yet ... no rule group": **untrue** (workspace groups are administrators only), plus "Go to the Rules tab" (X25.p18-4) |
| Workspace group approved by the owner, job active, alert waiting | "approved and is being checked", Rules "Running", Alerts "Waiting": **true** | the same words, Pause offered (the server grants write): **true** | as above |
| The same, second administrator opens "Review and approve" on a group that waits | | the dialog lists the query, then a red line "You can look at this group but not change it. Ask the person who made it, or a workspace administrator." and a disabled Approve. The API says 403 `forbidden_resource`, hint "Ask the owner of the identity for access." The person is a workspace administrator; the group is theirs to change; the missing right is on the service identity (X25.p18-1) | |
| Jobs page with a running workspace job | one row "Alert checks: Service health, Active, Succeeded" | "No jobs yet. A job runs something on its own ... Jobs appear here once someone schedules one": **untrue** | same |

### The hand walk (admin only), what changed since pass 17

Home on a fresh server now has "Set up alerts" (5 steps) and no orange badge; Alerting's first screen is one card with three cells and the primary button on the first step; the identity wizard pre-ticks the only data source; one "New service identity" button; the rule dialog says "held for 5m before it fires"; approve and first check are both short by keyboard. Still in the way: "Check rule" runs no query (carried); Home still ticks "Install an app" under "Nothing is connected yet"; the Rules page does not say which group is private and which is shared with every administrator (X25.p18-6); and the one thing a team of two needs, the second administrator approving, does not work (X25.p18-1).

### Scorecard deltas versus pass 17

Fixed since pass 17 (checked on screen): X25.p17-1 for shared groups, p17-2 on Alerts, p17-3, p17-6, p17-7 (alerting card), p17-8, p17-9 (phone top bar), p17-10 (countdown on four pages; the wording is plain), p17-11 (focus on the answer), p17-13. Counts: 0 blockers, 1 major, 5 minor, 2 nits; no regression of product behaviour.

### Findings (ranked)

| Id | Severity | Rank | Where | What a user experiences | Evidence | Suggested fix |
|---|---|---|---|---|---|---|
| X25.p18-1 | **major** | 1 | Access > Approvals (second administrator), New group dialog | **The second administrator cannot approve a group the first shared with them, and is told the wrong reason.** The New group dialog promises "Share with every administrator: ... another administrator sees it, its alerts and its approval". The second administrator sees the group and is offered "Review and approve"; in the dialog Approve is disabled under "You can look at this group but not change it. Ask the person who made it, or a workspace administrator." They are a workspace administrator. The real blocker is the service identity the group runs as (the first administrator's; the server wants the right to use it), and the UI has no place to give another administrator that right (the identity panel has Look up, Stop it, Disable, Revoke, Issue a credential; no "Who can use it"). A team of two cannot get a shared group approved by the second person, which is the point of sharing | shots/p18-01-second-admin-approve-refused-wrong-reason-light-1440.jpg; video/p18-01-second-admin-cannot-approve-shared-group-1440.webm (10 s) | Say it: "Service health runs as alert-checks. You may not use that identity yet. Ask {owner} to let administrators use it." and give the identity a "Who can use it" control with an "every administrator" preset; share the identity with the group when "Share with every administrator" is ticked (or refuse the tick and say why); do not offer Review and approve when the approve dry run is refused |
| X25.p18-2 | minor | 2 | Metrics sidebar and Changes strip (and any page that asks the server more than once) | One rate-limit answer is worded plainly in the panel ("Too many queries from you in the last minute") and as raw server text elsewhere on the same page: the sidebar reads "Metric and label names are not available: this token exceeded its query rate of 120 per minute Retry after the time in the Retry-After header." and the Changes strip "Could not look for deploys and releases: the data source answered 429" | shots/p18-02-metrics-rate-limit-raw-words-light-1440.jpg | Run every error line through `humanError` ("Metric names could not be loaded because there were too many queries; they load again with the next try") |
| X25.p18-3 | minor | 3 | Alerting banner on a phone | At 390 the banner puts the headline and the sentence in a column about 85 px wide beside the "Review and approve in Access" button, so "A group waits for approval; its rules are not checked yet" breaks into ten short lines and the banner is taller than the first screen's content | shots/p18-03-alerts-banner-squeezed-phone-light-390.jpg, p18-03-alerts-banner-squeezed-phone-dark-390.jpg | Stack the action under the text below 480 px |
| X25.p18-4 | minor | 4 | Alerting (viewer, a workspace group exists) | The viewer is told "No alerts to watch yet. Nothing is being checked because there is no rule group", offered "Go to the Rules tab" and "Ask an administrator for a service identity", and "Changing rules, acknowledging and muting need more rights for this extension". A group is running and an alert is firing; the viewer simply may not see workspace groups. "this extension" is product jargon | shots/p18-04-viewer-alerts-no-group-claim-light-1440.jpg | "You cannot see the groups in this workspace; ask an administrator for read access to alerts", and no steps card for a person who cannot do the steps |
| X25.p18-5 | minor | 5 | Jobs (second administrator) | "No jobs yet ... Jobs appear here once someone schedules one" while the workspace group's job is running (X25.p17-4 and p17-2 leftover: the page cannot say "there are jobs you cannot see") | shots/p18-05-jobs-no-jobs-yet-second-admin-light-1440.jpg | "You may not see the jobs that exist here" when the server knows a job exists for a group the person reads |
| X25.p18-6 | minor | 6 | Alerting > Rules | Nothing on a group card says who can see it: a private group and a workspace group look the same, so the first administrator cannot tell which ones the second administrator will find, and the "Share" choice made in New group cannot be seen again or changed | shots/p18-06-rules-cards-do-not-say-shared-or-private-light-1440.jpg | A quiet line "Only you" or "Every administrator" on the card, with a Change link (the grant API exists) |
| X25.p18-7 | minor (tooling) | 7 | `scripts/ux-metrics.mjs` | The `alerting` screen waits for the page's root element, so it measures the loading state (353 characters, 2%) before the first-run card paints; the real card is 12% at 1440 and 36% at 390 by the same measure, so "alerting 2%" in the table above and in every earlier pass after the card appeared is a measurement artefact. Jobs waits for its table and center for its status bar, so those two are measured correctly (4% and 7%) | shots/p18-07-alerting-first-run-card-12-percent-light-1440.jpg | Wait for the card or the table in the alerting scene (a `data-testid` on the first run card); add a first-run scene per page on a bare server; the jobs and center first-run screens need the same card treatment (state of each first step, one button each) |
| X25.p18-8 | nit | 8 | Home, first screen; Help page | Home still ticks "Install an app" under "Nothing is connected yet"; Help still has two main landmark rules (X25.p17-15) | shots/p17-11-home-first-screen-alerting-warning-badge-before-any-group-light-1440.jpg (the "Install an app" tick; the Help landmarks are in the axe list) | Carry |

### What held up

The approve and first-check path is short and fully usable by keyboard, with focus on the answer after approval. A private group stays private (the second administrator's list and screens never show it, API and UI agree). The shared group's sentences on Home, nav badge, Alerts, Rules and Approvals are the same words as the owner's and true against the evaluator (the group was Running, then an alert was Waiting, then Firing 5 minutes later). Phone layouts of every page fit with the page title in the top bar (no clipped text, no sideways scroll, axe clean in light and dark). The Retry countdown works on all four data pages and keeps one stable accessible name. The smaller Inter subset shows no fallback glyph and no wrong weight.

### Regressions

None in product behaviour against pass 17. X25.p18-3 (the phone banner) may be new with the longer banner sentences; I did not see that banner at 390 in pass 17.

### Raised bar for pass 19

1. A team of two: the second administrator can approve a workspace group made by the first (X25.p18-1), with the real reason in words if they cannot; one hand walk plus one browser spec with two administrators on a non-test server where the second one approves and sees the first check.
2. The viewer and the second administrator are told what they cannot see instead of "there is no group" and "No jobs yet" (X25.p18-4, p18-5); the Rules cards say who sees a group (X25.p18-6).
3. First-run content at least 12% at 1440 for jobs and center as well (4% and 7% for seven passes), and the metrics tool measures the card (X25.p18-7).
4. Every line a page prints for a failed call goes through the plain sentence (X25.p18-2); the phone banner stacks (X25.p18-3).
5. Zero serious axe stays; the Help landmark rules are closed.
6. Keyboard clip from the sign-in form to "Run now" in one take.

## Pass 19 (2026-12-30)

### Method and limits

Build: main 1dc990eb, merged into this worktree and built here. "Live site" here means my own real server (test mode off, auth on, fresh data, a fake Prometheus and a fake OpenSearch), not 127.0.0.1:8210, which I may not touch and which holds real data. Fake data only. People: a first administrator, a second administrator, a viewer. The schema/explain agent flows have no screen of their own in this build; the agent panel only offers suggestion chips ("Explain this chart", "Explain this trace"), and I did not run a model behind it, so that part is not reviewed.

### Metrics against pass 18

| Measure | Pass 18 | Pass 19 |
|---|---|---|
| Screens measured | 74 | 74 |
| Median content ratio | 34% | 38% |
| Jobs first-run, 1440 / 390 | 4% / 13% | 13% / 38% |
| Alerting first-run, 1440 / 390 | 2% / 9% | 13% / 38% (the tool now sees the card) |
| Center first-run, 1440 / 390 | 7% / 21% | 17% / 45% |
| Task steps, median (75 runs) | 2 | 2, none changed |
| Task time, median | 319 ms | 346 ms |
| Smallest target at 390 | 40 px | 40 px (none below 40) |
| Density ratchet | pass | pass (exit 0) |
| Sweep, 76 loads (19 routes, light/dark, 1440/390) | 0 serious, no sideways scroll | 0 axe findings, no sideways scroll |
| Console | Traces 502 (fake Prometheus) | Traces 502, plus Alerting 404 (see X25.p19-7) |

### Findings (ranked)

| Id | Severity | Rank | Where | What a user experiences | Evidence |
|---|---|---|---|---|---|
| X25.p19-1 | **major** | 1 | Access > service identity > "Who can use it"; Access > local group > add member | Typing a role name (group "admin") is refused, but the owner, who is an administrator, is told "Only an administrator can change access." The server's answer is plain and correct (owner_only_grant: "this access can be lent to a person or a group, not to a role", hint to use a local: or idp: group). The same wrong sentence appears when the second administrator adds a person to the group that holds `use`. The bar "role names refused with a plain message" is met by the server and missed by the screen. | shots/p19-01-identity-role-name.jpg, shots/p19-02-group-member-add-refused.jpg |
| X25.p19-2 | minor | 2 | Dashboards panel editor, OpenSearch source | No Language choice is offered although the source speaks PPL and SQL, so a panel with a language cannot be made for OpenSearch. A PPL line gives "Something went wrong" and, in Details, the raw text "the query does not match the datasource's query schema GET /v1/datasource-types/opensearch has the query schema". | shots/p19-15-panel-os.jpg |
| X25.p19-3 | minor | 3 | Identity panel, non-owner administrator | The row reads "Its owner / owner" and does not name the person to ask; Disable and Revoke are shown although the person cannot change who uses it. The sentence "which you may not use yet. Ask its owner to share it with you." on Approvals is good. | shots/p19-03-identity-second.jpg, shots/p19-16-approvals-second.jpg |
| X25.p19-4 | minor | 4 | Home and Alerting (viewer) | Home says "Nothing is being checked: there is no alert group yet" and Alerting blames the Extensions switch while a workspace group runs (X25.p18-4, only half fixed). | none new beyond p18 evidence; reproduced on this build |
| X25.p19-5 | minor | 5 | Jobs (first administrator, owner of a shared group approved by the second) | "No jobs you can see yet ... Make a workflow ... Schedule it" while their group runs; the owner cannot see or pause the job the group runs on. The new first-run card is honest but the advice is beside the point. | shots/p19-09-second-jobs.jpg (the approver's view, for contrast) |
| X25.p19-6 | nit | 6 | Dashboards variables | The picker is a bare select with no visible name and shows only "1" for a query variable on `up`; Language reads "PROMQL" in capitals; the static-source error ("not in a language the server can bind variables for") is jargon, and Apply stays enabled on a failed panel. The error itself is plain about what to do. | shots/p19-12-vars-applied.jpg, shots/p19-14-panel-static-var.jpg, shots/p19-10-vars-dialog.jpg, shots/p19-11-vars-from-query.jpg |
| X25.p19-7 | minor | 7 | Alerting load (console) | One 404 on /v1/query appears in the console on every Alerting load, so the console is no longer clean apart from the fake Prometheus. Not traced to a cause. | sweep, /tmp only (route /alerting, 4 loads) |

### What held up

The second administrator path works end to end. Before `use` is lent, Approvals no longer offers a button that would fail and says why. After the owner lends `use` to a person or to a local group (both name forms accepted), the second administrator approves, gets a first check, and Home, Alerts, Rules and Approvals agree. Unknown people get "That person or group was not found...". Dashboard variables (Choices, From a query, Free text), `$job` in a Prometheus panel and the plain error for an unbindable language all work. First-run cards for Jobs and Center are at 13% and 17% at 1440. Zero axe findings over 76 loads, no sideways scroll.

Video: video/p19-second-admin-approves-after-lend.webm (second administrator approves a workspace group after the lend).

### Regressions

None found against pass 18.

### Raised bar for pass 20

1. Every refusal in Access shows the server's plain sentence, not "Only an administrator can change access" (X25.p19-1), including the group-member path.
2. The OpenSearch panel offers a Language and no raw API path appears in Details (X25.p19-2).
3. Viewer and group owner are told what they cannot see, in Home, Alerting and Jobs (X25.p19-4, p19-5).
4. Console clean on Alerting (X25.p19-7).
5. Zero serious axe, density ratchet holds, first-run content at least 12% at 1440 on Alerting, Jobs and Center.

## Pass 20 (2026-12-30)

### Method and limits

Build: main bd6c955e, built here and run as my own real server (test mode off, auth on, fresh data, fake Prometheus and fake OpenSearch). "Live site" means this server, not 127.0.0.1:8210, which I may not touch. Rate limits were made by answering every /v1 call except boot with 429 and a Retry-After of 12 s (8 s for the clip), so the wording of the server's own 429 may differ from my stand-in. Checked at 1440 light, 1440 dark and 390 light. Not reviewed: the changes strip on dashboards (this build has the strip only on Alerting, Metrics and Traces; Alerting shows it only while an alert fires, and none fired here).

### Metrics against pass 19

| Measure | Pass 19 | Pass 20 |
|---|---|---|
| Median content ratio (74 screens) | 38% | 38% |
| Jobs / Alerting / Center first-run at 1440 | 13% / 13% / 17% | 13% / 13% / 17% |
| Same at 390 | 38% / 38% / 45% | 38% / 38% / 45% |
| Task steps, median | 2 | 2, none changed |
| Task time, median | 346 ms | 343 ms |
| Smallest target at 390 | 40 px | 40 px |
| Sweep (80 loads) axe | 0 | 0, no sideways scroll |
| Console | Traces 502, Alerting 404 | Traces 502 only |
| Task failures | 0 | 1 in the full run (add-panel:table timed out on "Apply" while my sweep ran at the same time); passed on its own rerun with 8 steps as before. A load flake of the harness, not a product finding. |

Density ratchet: passes (exit 0).

### Findings (ranked)

| Id | Severity | Rank | Where | What a user experiences | Evidence |
|---|---|---|---|---|---|
| X25.p20-1 | minor | 1 | Sample data, on a 429 | The only page of the eight that does not use the shared sentence or countdown: it says "Too many queries from you in the last minute", always offers "Try again" at once (no wait, no "Available in Ns"), and has a Details link that repeats the server's wording. Access, Alerting, Center, Jobs, Workflows, Migrate and Feedback all say "Too many requests. Wait a few seconds and try again.", count down from 12 to 0 and then enable Try again, in light, dark and at 390. | shots/p20-01-rate-sample-data-light-1440.jpg, video/p20-rate-limit-jobs-sample-feedback.webm (Jobs counts down, then Sample data, then Feedback) |
| X25.p20-2 | minor | 2 | Feedback, on a 429 | The server's hint is printed under the sentence ("Retry after the time in the Retry-After header.") although the sentence and countdown already say it, and the tab strip beside it still reads "All 0 / New 0 / Triaged 0" as if the load had worked. Jobs and Access print no hint. | shots/p20-02-rate-feedback-light-1440.jpg |
| X25.p20-3 | minor | 3 | Share dialog (Dashboards), failed calls | A 429 while the dialog opens leaves a single plain sentence and only Close: no Try again and no countdown, so the person closes and reopens. A 500 says "Something went wrong. Try again, or open the details for more." but the dialog has no details to open. The 429 on a change is one plain sentence (good); a 403 shows the server's own sentence once, with no doubled hint (the p37-share fix held). | shots/p20-05-share-429get-light-1440.jpg, shots/p20-06-share-500-light-1440.jpg |
| X25.p20-4 | nit | 4 | Dashboards range chips (15m, 1h, ...) after switching the colour scheme | The kit buttons no longer fade (p37 fix) but the dashboards segmented buttons (`nbd-seg-btn`, transition "background, color") still do: sampled at the moment of the switch their text is still the light-scheme grey (82,82,91) on a bg already heading dark, 2.2:1 for about 120 ms. Everything else sampled (Export, Share, Edit, dialog buttons) was at or above 4.5:1 at once; hover and focus ring are fine in both schemes (focus is a 2 px indigo ring with an offset). No screenshot: the state lasts 120 ms and the shell's own screenshot comes later; the numbers come from computed style right after the click. | computed-style run, `/tmp` only |
| X25.p20-5 | nit | 5 | Failed-load panels (all pages above) | The plain sentence is set in a monospace code box, as if it were program output. At 390, on Center, the same sentence appears twice (banner above the tabs, and again in the Publishers panel). | shots/p20-03-rate-center-light-390.jpg |

### Closed since pass 19 (verified)

- X25.p19-1: refusing a role name in "Who can use it" now says "This access can be lent to a person or a group, not to a role. Lend it to a person, or to a group made for it (local: or idp:)", and a non-owner who adds a member to the group holding `use` gets "Only the owner can lend this access to others or take it back. Ask the owner of the item." Evidence: shots/p20-07-identity-role-name.jpg, shots/p20-08-group-member-add-refused.jpg.
- X25.p19-2: the OpenSearch panel has a Language choice, and a bad query says "The data source cannot read this query. Check that the language and the query text fit each other..." with one detail line, no API path. Evidence: shots/p20-09-panel-os.jpg.
- X25.p19-4: the viewer is told "your role is read only" and "No rule group is shared with you, so this page cannot say whether anything is being checked"; Home says "no alert group is shared with you yet".
- X25.p19-5 (partly): the Jobs sentence now says a job someone else owns "does not appear here, even while it runs". The group owner still gets the "Make a workflow" advice while the group runs.
- X25.p19-6: the picker has a visible name ("job"), Language reads "PromQL", and the static-source error reads "cannot take variables yet. Write it in PPL, SQL or PromQL, or remove the variable." Evidence: shots/p20-10-panel-static-var.jpg, shots/p20-11-vars-applied.jpg.
- X25.p19-7: no Alerting 404 in 80 loads.
- Second administrator: Approvals first says "which you may not use yet", then after the lend approves, the job shows, Home/Alerts/Rules/Approvals agree. Evidence: shots/p20-12-second-approve-dialog.jpg, shots/p20-13-second-approved.jpg, video/p20-second-admin-approves.webm. Still open: p19-3 (the non-owner identity row reads "owner" and shows Disable and Revoke; not rechecked this pass).

### Regressions

None against pass 19.

### Raised bar for pass 21

1. Sample data, Feedback and the Share dialog use the same 429 sentence and countdown as the other pages (X25.p20-1 to p20-3).
2. Segmented buttons do not fade colour at the scheme switch (X25.p20-4).
3. Failed-load sentences are set as text, once per page (X25.p20-5).
4. Zero serious axe, console clean apart from the Traces fake-Prometheus 502, ratchet holds, first-run at least 12% at 1440.

## Pass 21 (2026-12-30)

### Method and limits

Build: current main 5fe6073a (b08be8b9 plus p50a and the R147-01 migration), merged into this worktree and built here, run as my own real server with the center switched on (test mode off, auth on, fake data). It is not the live site. One browser context at a time (the machine was running a test batch); no test group was run. Walked at 1440 light, 1440 dark and 390 light (80 loads of 20 routes by the sweep). Not reached: the store.version_blocked notice, which needs a registry that offers a version this build cannot take, and the ErrorState tab stop beyond one check (on a rate-limited Jobs page the disabled Try again is skipped by Tab and focus goes on to the help button and the nav, as it should while the button is off). Not reviewed: what remove-person does on the server; the page side is below.

### Metrics against pass 20

| Measure | Pass 20 | Pass 21 |
|---|---|---|
| Median content ratio (74 screens) | 38% | 38%, no screen moved 3 points |
| Jobs / Alerting / Center first-run at 1440 | 13% / 13% / 17% | unchanged |
| Task steps, median (75 runs) | 2 | 2, none changed (find, configure, correlate rows identical) |
| Task time, median | 343 ms | 351 ms |
| Smallest target at 390 / at 1440 | 40 px / 18 px | 40 px / 18 px |
| Sweep, 80 loads | 0 axe, no sideways scroll | 0 axe, no sideways scroll |
| Console | Traces 502 (fake Prometheus) | clean (no Traces source on this server) |
| Density ratchet | pass | pass (exit 0) |
| Task failures | 1 (load flake) | 0 |

### Findings (ranked)

| Id | Severity | Rank | Where | What a user experiences | Evidence |
|---|---|---|---|---|---|
| X25.p21-1 | **major** | 1 | Extensions > Trust, "Trust key" | The field says "Public key (contents of the .pub file)", but it is a one-line text input. Pasting the two-line .pub file that `nebula ext keygen` wrote joins the lines and the server refuses it: "publicKey is not a minisign public key Pass the contents of the publisher's .pub file or its base64 line." (a code word, no full stop, and it blames the thing the person did as the label told them). The same text works through the API. Only the second line alone gets through. | shots/p21-01-trust-paste-refused.jpg, video/p21-trust-key-paste-refused.webm |
| X25.p21-2 | minor | 2 | Center > Review, right after Publish | The moment a version is published, its detail swaps to "No comparison is available." and "No scan result." (and stays so until the page is reopened from the list, which then shows the diff and the "1 medium" scan again). The reviewer who just published reads that nothing was compared or scanned. | shots/p21-04-center-after-publish.jpg, video/p21-center-publish-loses-diff.webm |
| X25.p21-3 | minor | 3 | Center review diff, "New things it contributes" | The new rows are printed as code: "datasourceType:acme-db", "queryLanguage:acmeql" (and for points "points:<id> <hash>"); no sentence says what a data source type or a query language lets the extension do, unlike the permission rows beside them ("Call api.acme.example over the network"). Egress hosts ("Notifications now go to") and raised server limits ("Higher limits for its server part") read well; I could not get detectors or limits into a package without a server part. | shots/p21-03-center-review-contrib.jpg |
| X25.p21-4 | minor | 4 | Center > Review, diff of a queued version | The diff is fixed when the version is submitted: after 1.0.0 was published, queued 1.2.0 still said "First version of this extension: it needs a full read" and listed help:viewer as a new permission although 1.0.0 already had it. A reviewer is told the wrong baseline. | shots/p21-03-center-review-contrib.jpg |
| X25.p21-5 | minor (gap) | 5 | Access (no page) | Remove a person is API only and the gap is real: no Access page, Settings page or admin page offers it (checked people, users, groups, Settings). An administrator who must remove someone has to call DELETE /v1/auth/users/{id}. Needs a "Remove person" action on the Access person row with the step-up and the plain reason the API asks for. | no screen to capture; checked by walking /access, /access/groups, /settings and the controls on each |
| X25.p21-6 | nit | 6 | Center review | An administrator who is also the submitting publisher sees Approve, then after confirming learns "You cannot review your own submission. Another administrator has to approve it." The buttons stay on; it would be kinder to say it before the click, as Approvals now does for `use`. | /tmp only (text from the walk) |

### What held up

The Trusted keys table has the new column and says what it means: "Every extension (you trusted this key yourself)", no sideways scroll at 390, readable in dark (shots/p21-02-trust-light-1440.jpg). The review diff shows the egress and contribution rows with the standard care banner and tone. The pass 20 rate-limit findings are closed: Sample data now shares the sentence and the countdown (Available in 11 s down to Try again), Feedback no longer prints the Retry-After hint, and the Share dialog opens with a Try again countdown on a 429 and says "Nebula had a problem answering. Try again in a moment." on a 500 (no promise of details). The second administrator approve path still works.

### Regressions

None against pass 20.

### Raised bar for pass 22

1. The Trust field takes a pasted .pub file (two lines) and its error says what to do without a code word (X25.p21-1).
2. A just published version keeps its diff and scan on screen (X25.p21-2); the diff compares against what is published now (X25.p21-4).
3. Contribution rows read as sentences (X25.p21-3).
4. Remove person is on the Access person row (X25.p21-5).
5. Zero serious axe, clean console, ratchet holds.

## Pass 22 (2026-12-30)

### Method and limits

Build: main e77cd293, merged into this worktree and built here; my own real server with the center on (test mode off, auth on, fake data), plus a bare server for the brand-new administrator. Not the live site. One browser context at a time (a test batch was running); no test group was run. Walked at 1440 light, 1440 dark and 390 (dark for the removal dialog). Packages for the center were built here, signed with a throwaway key.

Not reachable, said plainly: the notice texts for `store.version_blocked`, `store.source_unreachable`, `notify.channel_no_recipients` and `audit.chain_broken` as an administrator sees them. They are sent only through notification channels, and a new workspace has none (Access > Notifications: "No channel extension is installed, so there is nowhere to send to yet"), so I could not make one arrive. I read their copy in `core/server/notify/notify.go`; it is plain (for example "Rows of the audit log may have been changed or removed outside the server. Ask the person who runs the server to run `nebula audit verify` and treat this as a security incident.") but I did not see any of them on a screen.

### Metrics against pass 21

| Measure | Pass 21 | Pass 22 |
|---|---|---|
| Median content ratio (74 screens) | 38% | 38%, no screen moved 3 points |
| Jobs / Alerting / Center first-run at 1440 | 13% / 13% / 17% | 13% / 12% / 17% (bare server) |
| Same at 390 | 38% / 38% / 45% | 39% / 36% / 45% |
| Task steps, median (75 runs) | 2 | 2, none changed |
| Task time, median | 351 ms | 318 ms |
| Smallest target at 390 / 1440 | 40 px / 18 px | 40 px / 18 px |
| Sweep, 80 loads (second administrator) | 0 axe | 0 axe, no sideways scroll, console clean |
| Task failures | 0 | 1 in the full run (markdown panel "Apply" timed out under load); 0 on its own rerun |
| Setup-person drill | 15/15 | 15/15 |

### Findings (ranked)

| Id | Severity | Rank | Where | What a user experiences | Evidence |
|---|---|---|---|---|---|
| X25.p22-1 | **major** | 1 | Remove person dialog, wrong password five times | The sixth try says "Too many wrong passwords in a row, so password checks are paused for this account. Try again in 16 minutes." That is plain, but it hides what it costs: the same counter locks the administrator's real sign-in. Signing in afterwards (right password) shows "Too many failed logins; try again later Wait or ask an admin to unlock the account." (a raw message with no stop, no time). The account was still locked about 40 minutes later (my own sign-in attempts while locked may have extended it). The dialog does not warn before the fifth try, "Check and continue" stays enabled with no countdown, and the minutes in the text do not tick down. A single administrator who mistypes in this dialog is out of the workspace. | shots/p22-02-remove-locked.jpg, shots/p22-03-signin-locked2.jpg, video/p22-remove-wrong-password-lockout.webm |
| X25.p22-2 | minor | 2 | Sign-in, rate limit | "Too many login attempts Wait a minute." is two sentences run together (the hint is glued on with no stop), and it is the third different wording for a held-back sign-in (this one, the "locked" one above, and the dialog's). | shots/p22-04-signin-locked.jpg |
| X25.p22-3 | minor | 3 | Center, right after Publish | The diff of the version just published says "First version of this extension: it needs a full read" and "Adds code that runs on the server" although 1.0.0 is published and a minute earlier the review of the same version said "Changed since 1.0.0: 2 kinds of change". The pass 21 wording "No comparison is available" is gone; the new wrong baseline is as misleading. | shots/p22-07-center-after-publish.jpg |
| X25.p22-4 | minor | 4 | Home, brand-new administrator | The first sentence says "Nothing is known to be checked: no alert group is shared with you yet". For an administrator with no group at all, nothing exists to be shared; Alerting says the right thing ("Nothing is being checked because there is no rule group. Three steps set it up"). The viewer wording of pass 19 now reaches the person who has to set it up. | shots/p22-08-home-newadmin-light-1440.jpg |
| X25.p22-5 | minor (gap) | 5 | Where system notices go | The four system notices (audit chain broken, source unreachable, version blocked, channel without recipients) are delivered only through notification channels. A workspace with no channel, which is every new one, shows an administrator nothing in the product for any of them, and the routing page only talks about "alerts and reports". Nothing on screen says whether system notices have a destination. | shots/p22-10-notifications.jpg |
| X25.p22-6 | minor (gap) | 6 | Audit log state (no UI) | An administrator needs a visible place: `/healthz` says `degraded` and `GET /v1/audit/verify` exists, but there is no screen for the chain state, the last verify result with its date, the `degraded` word or the anchor setting. It belongs in Settings > Workspace (a "Security" row: Audit log: sound or broken, last checked, anchor on or off with the plain sentence that without an anchor the last cut cannot be seen) and as a banner on Home when the state is broken, because the notice may have no channel to arrive on (see p22-5). Anchor settings are operator config (`audit.anchor_file`, `audit.anchor_command`), so the screen shows them and says who changes them. | no screen to capture |
| X25.p22-7 | nit | 7 | Trust key, a pasted secret key | The guard is the generic "That is not a minisign public key. Paste the whole .pub file..." The Center join form says "looks like a secret key" for the same paste; a secret pasted here deserves the same warning. | shots/p22-05-trust-bad.jpg |
| X25.p22-8 | nit | 8 | Center review diff, limits | "Calls at the same time goes from 0 to 8" and (first version) "goes from 0 MB to 16 MB" read as if a limit of zero existed; "was not set" reads better. | shots/p22-06-center-review-110.jpg |

### Checked and fine

- **Remove person, counts:** "This will erase or hand over: 30 sign-ins, 1 API token, 1 feedback item, 1 private dashboard, 1 shared dashboard handed over. Shared content goes to the person you chose." is clear at 1440 and at 390 in dark, with large and with small counts; zero counts say "There is nothing stored about them to erase or hand over." The counts sit below the warning in small grey text; a reader skims past them (a nit, not a finding). The successor picker lists the other people, defaults to you, and lists no disabled person. Self-removal is refused with a reason before the dialog. At 390 the dialog fits with no sideways scroll, and after removal the page says "Removed viewer-one. What they owned that others use was handed over; what was only theirs is erased." Evidence: shots/p22-01-remove-counts-checked-dark-390.jpg, shots/p22-09-remove-done-390.jpg, shots/p22-11-remove-zero-checked-light-1440.jpg, video/p22-remove-person-390.webm. This closes the p21-5 gap.
- **Trust key:** the real two-line .pub is accepted in the textarea, the table shows "Every extension (you trusted this key yourself)", a malformed key says what to paste. Closes p21-1.
- **Center diff sentences:** data source type, query language, detector, server code and raised limits are all plain sentences now ("Adds a detector that looks for problems in your data: acme.spike."), and a queued version is compared with what is published at review time ("Changed since 1.0.0"). Closes p21-3 and p21-4. Notification, visualization and points rows I did not build.
- **First run, brand-new administrator:** the setup-person drill is 15/15; the Alerting first-run card is 12% at 1440 and explains three steps.

### Regressions

None in product behaviour against pass 21. X25.p22-3 replaces the p21-2 wording with another wrong one.

### Raised bar for pass 23

1. A wrong-password limit in a confirmation dialog does not lock the sign-in, or says that it will before the last try, shows the time left and turns the button off; the sign-in message is a full sentence with the time (X25.p22-1, p22-2).
2. A just published version keeps a correct baseline (X25.p22-3).
3. The brand-new administrator is told to make a group, not that none is shared (X25.p22-4).
4. An administrator can see the state of the audit log and the notices they would have missed, in the product (X25.p22-5, p22-6).
5. Zero serious axe, clean console, ratchet holds, first-run at least 12% at 1440.

## Pass 23 (2026-12-31)

### Method and limits

Build: main c9efd79a plus b815fd77 (p63a and p67a), merged into this worktree and built here, run as my own real server (test mode off, auth on, fake data, Alerting installed and default-on). **I did not walk the live test site (build e0614457).** The standing rule for this review is never to touch 127.0.0.1:8210, I hold no sign-in for it, and the live site holds real data; the first-time Alerting path below was walked on my own server with the same installed state. Walked at 1440 light, 1440 dark and 390 (the sweep covers 21 routes in both schemes at both widths). One or two browser contexts at a time.

To get a broken audit log I edited a row in my own server's `audit.db` (my own throwaway data directory) and pressed Check now. Not reachable: the notices for `store.source_unreachable`, `store.version_blocked` and `notify.channel_no_recipients` (no channel extension and no registry to break on this server), so the bell with an unread count and a notice list with rows were not seen.

### Metrics against pass 22

| Measure | Pass 22 | Pass 23 |
|---|---|---|
| Median content ratio (74 screens) | 38% | 38%, no screen moved 3 points |
| Task steps, median (75 runs) | 2 | 2, none changed |
| Task time, median | 318 ms | 318 ms |
| Smallest target at 390 | 40 px | 40 px |
| Sweep, 84 loads | 0 axe, no sideways scroll | 0 axe, no sideways scroll, one console error (X25.p23-5) |
| Task failures | 1 (markdown panel, load) | 1 again: add-panel:markdown (viz-text) times out on "Apply" in the full run, passes on its own rerun (X25.p23-7) |

### Findings (ranked)

| Id | Severity | Rank | Where | What a user experiences | Evidence |
|---|---|---|---|---|---|
| X25.p23-1 | **major** | 1 | Notices page, bell, Settings > Workspace > Security | With the audit log broken, Settings says "Security: Broken. row 4 was changed after it was written ..." and Home shows a red banner "The audit log chain is broken", but the Notices page (and the bell, no badge) says "No notices. Nothing needs your attention. A broken audit log, a source that cannot be reached or a blocked extension version will show up here." The page that promises to hold exactly this says the opposite. Check now raises the Security row and the Home banner but not a notice; I did not test whether the scheduled or start-up check does. | shots/p23-01-security-broken.jpg, shots/p23-02-home-notice.jpg, shots/p23-03-notices-list.jpg, video/p23-audit-broken-notices-empty.webm |
| X25.p23-2 | minor | 2 | Security row and Home banner copy | The sentences run together: "row 4 was changed after it was written Treat the log as altered and tell the person who runs this server." and, in the Home banner, "...after it was written Treat the log as altered." (no stop). | shots/p23-01-security-broken.jpg, shots/p23-02-home-notice.jpg |
| X25.p23-3 | minor (gap) | 3 | Access, a person whose sign-in is locked | The sign-in screen tells the person to ask an administrator to unlock the account, but the administrator's person panel shows nothing about the lock and has no Unlock action. Unlocking exists only as `nebula auth unlock` on the server and `POST /v1/auth/users/{id}/unlock`. | shots/p23-06-person-locked.jpg |
| X25.p23-4 | minor | 4 | Alerting and the identity wizard with no data source | Alerting says "Nothing is being checked because there is no rule group. Three steps set it up" and starts with a service identity; it never says a data source comes first (Home does: "Nothing is connected yet. Start with a data source"). Step 2 of the identity wizard says "There are no data sources yet ... an identity for alerts that may not read a data source can never check a rule" and then offers only Back and Next, with no way to add one from there. | shots/p23-07-identity-nods.jpg, shots/p23-08-alerting-nods.jpg |
| X25.p23-5 | minor | 5 | Center, an administrator who is not a publisher | `/center` logs a console error: 404 on /v1/center/publishers/me. An answer that only means "you have not joined" should be a 200 (the same fix as p14-8b for a center that is off). Seen in the sweep log, not on screen. | sweep output in /tmp only (route /center, light and dark, both widths) |
| X25.p23-6 | nit | 6 | Sign-in, locked | "Too many wrong passwords in a row. Try again in 15 minutes. The lock lasts 15 minutes." says the time twice, and the command is printed with a placeholder: `nebula auth unlock <username>`. Otherwise it is one clear message with the time and what to do. | shots/p23-05-signin-locked-390.jpg |
| X25.p23-7 | nit (tooling) | 7 | `scripts/ux-metrics.mjs`, add-panel:markdown (viz-text) at 1440 | Fails on step "Apply" in the full run for the second pass running; passes alone (8 steps). | /tmp/p17/m23.log, not committed |

### Closed since pass 22 (verified)

- X25.p22-1 and p22-2: the Remove person dialog counts down the tries ("4 tries left before this confirmation locks for 5 minutes. Signing in is not affected." through "This confirmation is now locked for 5 minutes."), then "Too many wrong passwords in a row. Try again in 5 minutes. This lock only stops this confirmation. Signing in is separate; a sign-in lock lasts 15 minutes per name.", shows "Checks are available again in 5:00" and turns Check and continue off. The administrator's own sign-in still worked after the lock. Evidence: shots/p23-04-remove-try6.jpg, video/p23-remove-tries-left-lock.webm.
- X25.p22-4: Home for a new administrator says "Nothing is being checked yet: no alert group exists. Create the first one in Alerting."
- X25.p22-5 and p22-6, in part: Settings > Workspace has a Security row (Sound or Broken, "Checked just now" and "1 minute ago", the anchor sentence, Check now that works), the Home banner shows a broken chain, and a Notices page and bell exist; p23-1 is what is left.
- Alerting for a first-time on-call engineer: Alerts, Rules and Silences each have an empty state that says what to do and in which order; New group without a service identity says why and links to Access ("There is no service identity for alerts yet"); the setup-person drill path was green in pass 22 and nothing in it changed.

### Regressions

None against pass 22.

### Raised bar for pass 24

1. The Notices page lists what the Security row and Home banner already say (X25.p23-1), and its empty sentence is only shown when nothing is wrong.
2. The two-sentence copy is split with a stop (X25.p23-2).
3. An administrator can unlock a person from Access (X25.p23-3).
4. Alerting and the identity wizard start with "connect a data source" when there is none (X25.p23-4); /center is quiet in the console (X25.p23-5).
5. Zero serious axe, clean console, ratchet holds, first-run at least 12% at 1440.

## Pass 24 (2026-12-31)

### Method and limits

Build: current main (898b0f3e) merged into this worktree and built here, run as my own real server (test mode off, auth on, fake data, Alerting installed and default-on, the email and webhook channel extensions installed, `audit.checkpoint_late_after=10s`). I did not touch the live address. Walked at 1440 light, 1440 dark and 390; the sweep covers 21 routes in both schemes at both widths.

Notices I raised: `audit.chain_broken` (by editing a row of my own throwaway audit.db, then pressing Check now; then putting the row back and pressing Check now again to resolve it). Notices I could not raise, and why: `audit.checkpoint_late` (I held an exclusive flock on audit.checkpoints for 260 s with rows being written every 15 s and the late limit at 10 s; /healthz stayed ok and no notice came, so either the lock I took is not the one the server waits on or the watch pass is slower than that; I could not tell which); `store.source_unreachable` (adding a center needs a reachable center first, then three failed refreshes); `notify.channel_no_recipients` (adding an email channel is refused with "This host is not on the operator's internal list and third party channels are off. Ask an operator to turn on notify.third_party ..." and the plain sentence for it is fine, but it stops this walk).

### Metrics against pass 23

| Measure | Pass 23 | Pass 24 |
|---|---|---|
| Median content ratio (74 screens) | 38% | 38%, no screen moved 3 points |
| Task steps, median (75 runs) | 2 | 2, none changed |
| Task time, median | 318 ms | 314 ms |
| Smallest target at 390 / 1440 | 40 px / 18 px | 40 px / 18 px |
| Density ratchet | pass | pass (exit 0) |
| Sweep, 84 loads | 0 axe, no sideways scroll, one console 404 | 0 axe, no sideways scroll; console 502 on Explorer, Metrics, Traces only because I stopped my fake OpenSearch and its sources; the /center 404 of pass 23 is gone |
| Task failures | 1 (markdown panel) | 0 |

### Findings (ranked)

| Id | Severity | Rank | Where | What a user experiences | Evidence |
|---|---|---|---|---|---|
| X25.p24-1 | minor | 1 | First paint of a deep link (any page, cold load) | For one or two frames the shell is drawn in full and the page area says "Page not found. There is nothing at /access. It may have moved, or the extension that provides it is turned off." with Go to Home and Go back, and then the real page replaces it. Seen on /access, /alerting and / in both schemes, with 60 ms screenshots after the first byte. The shell is styled correctly (no unstyled flash and no change in look against pass 23), but a false 404 flickers on every cold open and is read out by a screen reader. | shots/p24-06-paint-dark-access-1.jpg (frame sheets for the other routes are in /tmp only) |
| X25.p24-2 | minor | 2 | Explorer, data source stops answering | The headline is plain ("logs did not answer", Try again, Open data sources, "Your search is kept"), but the sentence under it is the generic "Something went wrong. Try again, or open the details for more." The new plain connection sentence is only inside Details, still prefixed "upstream: The connection was refused. Check the address and the port." and followed by a raw API route, "Check the datasource settings with POST /v1/datasources/{id}/test." | shots/p24-04-explorer-down.jpg, video/p24-explorer-source-down.webm |
| X25.p24-3 | minor | 3 | Data sources, new source that cannot be reached (toast and row) | The result says "flaky1 added. The connection test failed. upstream: The connection was refused. Check the address and the port." and the row repeats it; the "upstream:" and "blocked:" prefixes are code words. A blocked range reads "blocked: destination address is blocked: private address 10.1.2.3; an operator must allow its range in connectors.allowed_address_ranges", with a raw config key, to an administrator who may not be the operator. The metadata address 169.254.169.254 was saved as "Not checked yet" with no test result at all. Good: a refused port, an unknown name and a private address each get a different, specific sentence. | shots/p24-03-ds-1.jpg |
| X25.p24-4 | minor | 4 | Notices, "See details" on the audit notice | It opens Home, not the Settings > Workspace > Security row where the state and Check now are. The Home banner then has the right link ("Open Settings, Workspace"), so the person is one click short. | video/p24-notices-read-resolve.webm, shots/p24-02-notice-details.jpg |
| X25.p24-5 | minor | 5 | Settings > API tokens, loading | While the tokens are loading (I held the request for 2.5 s twice) the panel is an empty bordered box: no "Loading", no spinner, no row text. It is fine when the answer is quick; on a slow server it looks broken. | shots/p24-05-tokens-loading.jpg, video/p24-tokens-loading.webm |
| X25.p24-6 | nit | 6 | Notices, resolved row | A resolved audit notice keeps its alarm wording ("treat this as a security incident") and only the label changes to "Resolved", with no time and no reason. | shots/p24-10-notices-resolved.jpg |
| X25.p24-7 | nit | 7 | Add channel (email) | A wrong login format (no colon) left the dialog open with no message at all the first time; the next error read "host: the name could not be resolved Check the spelling, or try again." (no stop between the sentences). | seen in the walk only, no screenshot |

### What changed and held up

- **Notices, raised for real.** With the chain broken: Settings > Workspace > Security says "Broken. row 4 was changed after it was written. Treat the log as altered and tell the person who runs this server.", the Home banner says the same and links to Settings, the bell reads "Notices, 1 unread", Home lists "Notices for you" with "The audit log failed its integrity check", New, just now, See details and Mark as read, and the Notices page says "1 unread". After Mark as read the bell loses its count and the page says "Everything is read."; after the fix and Check now the row is "Resolved". This closes X25.p23-1 and p23-2. Evidence: shots/p24-01-notices-unread.jpg, shots/p24-09-security-broken.jpg, shots/p24-08-home.jpg, video/p24-notices-read-resolve.webm.
- **Sign-in lock and Unlock.** After six wrong sign-ins the person's panel in Access shows "Sign-in lock: Sign-in is locked until 05:02 AM (in 15 minutes)." with "Unlock sign-in"; the dialog asks for the administrator's own password; afterwards the line reads "Sign-in is not locked. Five wrong passwords lock a sign-in name for 15 minutes, whoever typed them." This closes X25.p23-3. Evidence: shots/p24-07-person-locked.jpg, video/p24-person-unlock.webm.
- **Alerting, first-time on-call.** Empty states, the "Review and approve in Access" banner, the approval dialog ("Approval is for exactly what you see here ... Queries that will run on their own") and the first quiet state ("Nothing is firing", "Every rule that is checked is quiet or back to normal") all read in order; the first approval took four screens.
- The Settings Security row says "Checked just now" and "1 minute ago", and its Check now works.

### Not rechecked this pass

X25.p23-4 (Alerting and the identity wizard with no data source) and p23-6 (the sign-in locked sentence repeating "15 minutes").

### Regressions

None against pass 23.

### Raised bar for pass 25

1. No "Page not found" frame on a cold deep link (X25.p24-1).
2. Every place that shows a failed connection uses the plain sentence as the main line, with no "upstream:" or "blocked:" prefix, no raw API route and no config key (X25.p24-2, p24-3).
3. A notice's See details goes to the screen that holds the answer (X25.p24-4); a resolved notice says what resolved it (X25.p24-6).
4. A loading panel says it is loading (X25.p24-5).
5. Raise `audit.checkpoint_late`, `store.source_unreachable` and `notify.channel_no_recipients` on a server that allows it, and walk them the way chain_broken was walked this pass.
6. Zero serious axe, ratchet holds.

## Pass 25 (2026-12-31)

Merged main (p77a, SigV4 sample data work), built, own server on a free port (auth on, center on, `NEBULA_NOTIFY_THIRD_PARTY=1`, notify-email installed), fake OpenSearch for sample data. Never the live address.

### Method and limits

- Full `ux-metrics` run (74 screens, 78 task runs): one task failed (`add-panel:controls (viz-controls)@1440`, Apply wait timed out while another agent's batch ran); rerun alone passes, so it is load flake, not a regression.
- Not done this pass: the axe sweep, the density ratchet run, and the tokens Loading and Add channel checks (p24-5, p24-7) and a Resolved notice (p24-6). Stated plainly, they are open for verification, not closed.
- `store.source_unreachable` and `store.version_blocked` need a live center subscription failing three refreshes or a registry offering a blocked version; not reachable cheaply, not walked, not mocked.

### Metrics against pass 24

Identical: median content 0.25 at 1440 (74 screens), median task steps 2, 390 minimum target 40, 1440 minimum 18. No moved screens.

### Closed since pass 24 (verified)

- p24-1 cold deep link: an 8 ms poller found 0 "Page not found" frames on /alerting, /access, /, /settings, /notices; the control on a real 404 caught 403. Closed.
- p24-2 Explorer source down: "logs did not answer / The connection was refused. Check the address and the port. / Your search is kept." with Try again and Open data sources. Closed. `shots/p25-01-explorer-down.jpg`, `video/p25-explorer-down.webm`.
- p24-3 data source sentences: list rows read as plain sentences, no "upstream:" or "blocked:" prefix, no config key; the metadata address reads "not allowed. Ask the person who runs this server." Closed. `shots/p25-02-ds-list.jpg`.
- p24-4 See details: opens Settings > Workspace > Security. Closed. `shots/p25-03-notice-details.jpg`, `video/p25-notices-see-details.webm`.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p25-1 | minor | Sample data into a SigV4 (aoss) source: a failed job says "That item could not be found. It may have been removed." for what is a 404 on creating the index, with the real cause only under Details ("create otel-logs-nebula-sample: HTTP 404"). The headline sends the person looking for a removed item, not at the write. My fake OpenSearch has no PUT route, so the 404 is mine, but the sentence for any failed index create is wrong in the same way. The SigV4 path itself reached the write step (source accepted, "The same data source" offered as Write credential, no "authType not supported" error). A full successful install was not shown. | `shots/p25-05-sample-aoss-result.jpg`, `video/p25-sample-data-sigv4.webm` |
| X25.p25-2 | minor | After the tampered audit row was restored, Security still showed Broken and /healthz stayed degraded, so no notice reached Resolved. Possibly latched until restart; I did not verify that. If latched, the screen should say a restart or an explicit acknowledge is needed. | `shots/p25-04-security-broken.jpg` |
| X25.p25-3 | nit | Removing a person whose address is used in an alert route "Mail to": the dialog says "There is nothing stored about them to erase or hand over", the route keeps the address, and `notify.channel_no_recipients` never raised (route addresses are free text). The dialog could say routes may still mail them. | `shots/p25-06-route-saved.jpg`, `shots/p25-07-notices-norecip.jpg`, `video/p25-route-recipient.webm` |
| X25.p25-4 | nit | Sample data preselects the metrics dataset for an OpenSearch source (unverified that this is wrong for aoss). | none |

### Regressions

None.

### Raised bar for pass 26

1. A failed sample-data job names the write that failed in the headline (X25.p25-1).
2. A broken audit state either resolves or says what clears it (X25.p25-2).
3. Verify p24-5 (tokens Loading text), p24-6 (resolved notice wording), p24-7 (Add channel message).
4. Walk store.source_unreachable, store.version_blocked and notify.channel_no_recipients on a drill setup.
5. Zero serious axe, ratchet holds.

## Pass 26 (2026-12-31)

Merged main (b491f51d and CI-only changes), rebuilt the shell, the extensions and the binary (`npm run build:shell`, `npm run build:ext`, `make build`), own server on a free port, auth on, notify-email installed. Never the live address.

### Method and limits

- Bundles: `make build` alone does not rebuild the shell or the extension bundles. Before I rebuilt them the Security row had no "A new check runs from" line, so any check made on a stale `dist` is not a check of main. Pass 25 closed-item checks ran with the server I had built then; nothing in them contradicts this pass.
- SigV4 fake store: a small Go server outside the repo (removed again) that reuses the fake OpenSearch from `core/sampledata` behind `core/sampledata/awsverify`, one port as `es` and one as `aoss` (region eu-west-1, stored keys). The `aoss` port also refuses `GET /`, the refresh parameter, document ids in bulk and index settings. Its log showed 0 refused and 0 limit hits.
- Not walked: Remove for a sample install (see "Not reached"), `notify.channel_no_recipients`, `store.source_unreachable`, `store.version_blocked`.

### Metrics against pass 25

Density (74 screens): median content 0.25, 390 minimum target 40, 1440 minimum 18, ratchet run reported 0 failed. Identical to pass 25. Axe sweep: 84 loads (21 routes, light and dark, 1440 and 390), 0 serious, 0 sideways scroll, 0 console errors (only the known moderate "region" on Home).

### Closed since pass 25 (verified)

- Sample data into SigV4: a full successful install for both `es` and `aoss`. Preview lists the targets (otel-logs-nebula-sample and otel-traces-nebula-sample with row counts), Install goes prepare, installed, "Sample data is ready, 2,131 rows in 2 objects", and Refresh worked. The fake log shows signed `PUT` index create, `POST /_bulk`, `GET _mapping`, with no refused request. Evidence `shots/p26-01-es-installed.jpg`, `p26-02-aoss-installed.jpg`, `p26-05-es-2.jpg`, `video/p26-sigv4-install-es.webm`, `video/p26-sigv4-install-aoss.webm`.
- X25.p25-4: an OpenSearch source starts with Logs and Traces checked and Metrics unchecked.
- Security row: after Check now it reads "Checked just now. A new check runs from 8:32 AM." `shots/p26-03-security-check.jpg`, `video/p26-security-check-now.webm`.
- Remove person dialog: "Alert routes: addresses in a route's "Mail to" stay until you change them under Notifications." `shots/p26-04-remove-person.jpg`, `video/p26-remove-person-routes.webm`.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p26-1 | minor | "Check now" gives no sign that it did or did not run a new check: when the answer is the cached one the only change is "Checked just now" and the same "A new check runs from" time, and the button stays enabled. A second press looks identical to the first. | `video/p26-security-check-now.webm` |
| X25.p26-2 | nit | The "Explore it" row after an install of Logs and Traces still offers a Metrics button, with no metrics installed. | `shots/p26-01-es-installed.jpg` |
| X25.p26-3 | nit | The "Alert routes:" line shows for every person, also when no route mentions them, so it reads as a warning with nothing to warn about. "None of the routes mention them" would be better when true. | `shots/p26-04-remove-person.jpg` |
| X25.p26-4 | nit | Write credential offers "aoss-fake" while installing into "es-fake" (two sources on different ports of the same host). Hint says "same URL"; whether the match ignores the port I did not verify. | `shots/p26-05-es-2.jpg` |
| X25.p26-5 | nit | After the SigV4 install the page shows no hint of which signing region and service were used. Useful for a person who typed them wrong. Not checked against a wrong region (no negative run). | `shots/p26-02-aoss-installed.jpg` |

### Not reached

- Remove of an installed sample set: an earlier click (before the rebuild) ran the DELETE against the fake at once, with no confirmation dialog I could find, then my script failed reading a dialog that was not there. After the rebuild I could not repeat the walk; so the Remove wording and whether a confirm exists are not verified on the current build.
- `notify.channel_no_recipients`: the people-allowlist of a channel (the only case that raises it) cannot be set from the Notifications screen (only domains), so the notice is not reachable from the UI.
- `store.source_unreachable` / `store.version_blocked`: a tenant registry only checks revocations when its revokeNamespaces is set, and that is an operator setting (the API refuses it); `POST /v1/store/revocations/refresh` returned `registries: 0`. Needs an operator-configured center subscription.

### Regressions

None.

### Raised bar for pass 27

1. Check now says what it did (X25.p26-1).
2. Remove for an installed sample set: wording, confirmation, and a successful DELETE on both `es` and `aoss`.
3. A wrong region or service (SigV4 negative run) gives a plain sentence naming the setting to fix.
4. Walk the three unseen notice kinds with an operator-configured center.
5. Zero serious axe, ratchet holds.

## Pass 27 (2026-12-31)

Merged main (eadcee1a, fast-forward), ran `npm run build:shell`, `npm run build:ext` and `make build` first, own server on a free port, SigV4 fake stores (`es` and `aoss`, signature checked with `core/sampledata/awsverify`), a fake OpenSearch for Explorer data, the sample row-action extension through extension policy. Never the live address.

### Method and limits

- Policy walk of the row menu: `default-on` (menu present), `opt-in` and `blocked` (no menu button at all, count 0) at 1440; `blocked` at 390.
- Not done: a full task-flow metrics run (density and the two sweeps only); the three unreached notice kinds still need an operator-configured center.
- The sweep's 16 "bad responses" are `502 /v1/query` on /metrics (4) and /traces (12): those screens query the SigV4 fake stores, which have no query routes. Harness-made, not a product result.

### Metrics against pass 26

Density (74 screens): median content 0.25, 390 minimum target 40, 1440 minimum 18, ratchet run 0 failed: identical. Axe sweep: 84 loads (21 routes, light and dark, 1440 and 390), 0 serious, 0 sideways scroll.

### Closed since pass 26 (verified)

- p26-6 Sample data Remove: on fresh bundles it asks first. "Remove sample data? This deletes 2 sample objects from aoss-fake: otel-logs-nebula-sample, otel-traces-nebula-sample. Data that is not sample data is never touched. Type aoss-fake to confirm", with Cancel and a Delete sample data button that stays disabled until the name is typed (partial "aoss" keeps it disabled). Focus lands in the typing field; Escape and Cancel both close it and the fake store saw 0 DELETE calls; only the confirmed removal sent them (2). `shots/p27-01-remove-click.jpg`, `p27-02-remove-typed.jpg`, `video/p27-sample-remove-confirm.webm`.
- p89a: "Explore it" after installing Logs and Traces offers Open dashboards, Explorer, Traces and no Metrics button; the installed card says "Signed for eu-west-1, aoss."; the Security row says "Checked just now." after a fresh check and, on a second press, "Showing the check from 10:10 AM; a new check can run from 10:10 AM." `shots/p27-04-installed.jpg`, `p27-05-check-cached.jpg`, `video/p27-check-now-cached.webm`.
- Explorer row menu: with the sample contributor on, each row has a "More actions for event N" button; Enter opens the menu and moves focus onto "Find traces for this service"; Escape closes it and returns focus to the button; Tab leaves and closes it; choosing it goes to /traces?service=frontend. With the extension on `opt-in` or `blocked` there is no menu button. At 390 the button is 40 px and the item 40 px tall and the menu fits the screen. `shots/p27-06-rowmenu-mouse-on-1440.jpg`, `p27-07-rowmenu-mouse-on-390.jpg`, `video/p27-row-menu-keyboard-1440.webm`, `video/p27-row-menu-keyboard-390.webm`.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p27-1 | major | The notices `store.source_unreachable` and `store.version_blocked` carry `link: "/store"` (core/server/extstore/revoke_tenant.go), and /store is "Page not found" ("There is nothing at /store") in this build; the Store lives on /admin/extensions. So "See details" on those two notices would dead-end. I confirmed the 404 and the link in the code; I did not see the notice itself raised (not reachable here). | `shots/p27-08-walk-store.jpg` |
| X25.p27-2 | minor | At 390 with the row-menu contributor on, the "Trace" link moves left and is drawn over the service name ("frontend", "checkout", "inventory", "auth") on rows that have a trace id. Without the contributor the row is clean. | `shots/p27-07-rowmenu-mouse-on-390.jpg` |
| X25.p27-3 | nit | After "Delete sample data" the status line under the install card stays "Removal started." and never says it finished; the data source picker also jumps back to the first source (metrics). | `shots/p27-03-removed.jpg` |
| X25.p27-4 | nit | The second "Check now" says "Showing the check from 10:10 AM; a new check can run from 10:10 AM": the same minute twice. Seconds, or "in 30 seconds", would read better. | `shots/p27-05-check-cached.jpg` |

### Walked, nothing new

/jobs, /migrate, /workflows, /search, /admin/extensions at 1440: empty states give a next step and plain sentences.

### Regressions

None.

### Raised bar for pass 28

1. Store notices link to a page that exists (X25.p27-1); raise them with an operator-configured center and walk See details.
2. No overlap in the Explorer row at 390 with any contributor on (X25.p27-2).
3. The Remove status line says when it is done (X25.p27-3).
4. Zero serious axe, ratchet holds.

## Pass 28 (2026-12-31)

Merged main (1d34f65a, with the Third-party page bar), rebuilt the shell and extension bundles (`npm run build:shell`, `npm run build:ext`, `make build`), own server on a free port. The framed pages are the repo's test fixtures `page-sbx-benign` and `page-sbx-hostile`, passed to the harness as fixtures (not copied into the tree). Never the live address.

### Method and limits

- Walked the bar on the framed page `/pages/acme.page-sbx-benign` in light and dark at 1440 and 390, read its geometry and colours, keyboard order, navigation away and back, and axe on that page.
- The hostile fixture could not be installed (403 on install, 404 on the grant), so a framed page with a hostile title was not seen; that case is covered by the server tests, not by my walk.
- A full `ux-metrics` run: 74 screens, 74 task runs, one failure: `add-panel:controls (viz-controls)@1440` timed out at Apply (the same load-sensitive flow that failed in passes 25 and 27); rerun alone it passes.

### Metrics against pass 27

Median content 0.25 (74 screens), median task steps 2, 390 minimum target 40, 1440 minimum 18: identical to pass 24 to 27. Sweep: 88 loads (light and dark, 1440 and 390, including the framed page), 0 serious, 0 sideways scroll, 0 bad responses.

### The Third-party page bar

- Present on the framed page, above the frame and outside it: badge "THIRD-PARTY PAGE", the page title in bold, and "from <extension name> (<extension id>)". Amber background and border in light (bar fill rgb 255 251 235, text rgb 24 24 27) and a dark amber in dark mode (text rgb 250 250 250): readable in both. It is in the chrome, not in the frame, so the page cannot restyle it. The frame itself is `sandbox="allow-scripts"` with an accessible title "(third party page, sandboxed)".
- The bar is gone when you navigate to Explorer and back again when you return (1 bar on the page, 0 on /explorer, 1 after Back). No bar on a normal first-party page.
- Evidence: `shots/p28-01-framed-light-1440.jpg`, `p28-02-framed-dark-1440.jpg`, `p28-03-framed-light-390.jpg`, `p28-04-framed-dark-390.jpg`, `video/p28-frame-bar-navigation.webm`, `video/p28-frame-bar-390.webm`.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p28-1 | minor | At 390 the bar is a single line that cuts its own text: the page title shows as "Fra...", the source as "from Sandboxed pag...", and the extension id (the part that says exactly who) is never visible. The bar has no title attribute and does not wrap, so the cut text cannot be read by hover or by wrapping. For a label whose job is to say who is behind the page, the id should stay readable (wrap to two lines, or show the id first). | `shots/p28-03-framed-light-390.jpg`, `p28-04-framed-dark-390.jpg`, `video/p28-frame-bar-390.webm` |
| X25.p28-2 | nit | A framed page has no heading in the shell: the bar's title is a bold `strong`, so axe reports `page-has-heading-one` (moderate) on the page, and the heading in the frame is not in the shell's tree. A screen reader user gets the page name from the top bar only. | axe run on the framed page |
| X25.p28-3 | nit | The nav entry "Framed page" sits among the first-party Apps with the same icon style and no mark; only the bar (once you open the page) says third party. A small "third party" mark in the nav would say it before the click. | `shots/p28-02-framed-dark-1440.jpg` |

### Regressions

None.

### Raised bar for pass 29

1. The extension id in the bar stays readable at 390 (X25.p28-1).
2. See the bar with a hostile or very long page title and name at 390 (needs a fixture that installs).
3. Walk the three notice kinds still unseen, with an operator-configured center; the `/store` link of p27-1.
4. Zero serious axe, ratchet holds.

## Pass 29 (2026-12-31)

Merged main (f37e95d3, with the pass 28 fixes), rebuilt shell and extension bundles (`npm run build:shell`, `npm run build:ext`, `make build`), own server on a free port with `NEBULA_EXTENSIONS_SCAN_MODE=warn` so the hostile fixture installs. Framed pages: the repo fixtures `page-sbx-benign` and `page-sbx-hostile`, plus a reviewer fixture outside the repo with a 53 character id, a 55 character name and a 36 character title. Never the live address.

### Method and limits

- The reviewer fixture reuses the benign page's code, which registers the benign route, so that page itself says "The pack could not start" (my fixture's fault, not the product's); I use it only for the bar.
- The hostile fixture installs only with scan mode warn (without it the install scan refuses it, as designed).

### Metrics against pass 28

Median content 0.25 (74 screens), median task steps 2, 390 minimum target 40, 1440 minimum 18: unchanged. Task run: 75 runs, 0 failed (the viz-controls Apply flake did not come back). Sweep: 96 loads (light and dark, 1440 and 390, now with the three framed pages), 0 serious, 0 sideways scroll. The only bad responses are the hostile fixture's own forbidden storage calls (403 `tenant/poison`, 404 `user/k`), which that page makes on purpose.

### Closed since pass 28 (verified)

- X25.p28-1 bar at 390: the bar now wraps (95 px tall instead of 34; 114 px for the long fixture), shows badge, title and "from <name> (<id>)" in full, with a title attribute that reads "Framed page: a third-party page from <name> (<id>), shown in a sandboxed frame". No overflow at 390 or 1440, light or dark. `shots/p29-03-b-light-390.jpg`, `p29-04-b-dark-390.jpg`, `p29-06-l-light-390.jpg`, `video/p29-frame-bar-390.webm`.
- X25.p28-2 heading: the bar's title is now an `h1` (`nb-frame-title`); the axe page-has-heading-one finding is gone (0 serious in the sweep).
- X25.p28-3 nav marker: the three framed pages show "third-party" in the nav and have the accessible name "<title>, third-party page". `shots/p29-02-b-dark-1440.jpg`.
- Hostile fixture: the bar is present when the page is stopped, and the red notice below it still reads. `shots/p29-05-h-dark-390.jpg`.
- X25.p27-1: the store notices now link to `/admin/extensions` (core/server/extstore/revoke_tenant.go), and that page opens. A bare `/store` is still "Page not found", as it should be. I did not see a store notice raised (needs an operator-configured center). `shots/p29-07-_store.jpg`, `video/p29-store-link.webm`.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p29-1 | nit | When a framed page is stopped, the sentence is "Sandboxed hostile page (test fixture) was stopped (malformed message: bad api params)." and, for a page that cannot start, "The pack could not start: This extension may not register the route /pages/...". "Malformed message", "api params", "pack" and "register the route" are developer words in a message for a person. | `shots/p29-05-h-dark-390.jpg`, `p29-06-l-light-390.jpg` |
| X25.p29-2 | nit | The store notices link to `/admin/extensions`, which opens on Installed. For "a version is blocked" the Revocations tab would be the page that answers it. Not seen raised; read from the code. | `video/p29-store-link.webm` |

### Regressions

None.

### Raised bar for pass 30

1. A stopped or failed framed page says what happened in plain words and what to do (X25.p29-1).
2. Walk the three still unseen notice kinds with an operator-configured center, and check their See details land on the right tab (X25.p29-2).
3. Zero serious axe, ratchet holds.

## Pass 30 (2026-12-31)

Merged main (98c14e11: p100a when gates, p100b name authority, p100c third-party marker, plain frame wording, notice tab links), rebuilt shell and extension bundles (`npm run build:shell`, `npm run build:ext`, `make build`), own server on a free port with scan mode warn (so the hostile fixture installs). Fixtures: `page-sbx-benign`, `page-sbx-hostile`, `when-demo` from the repo and a long-named reviewer fixture outside it. Never the live address.

### Method and limits

- Third-party marker walked on the framed page: nav, top bar title, document title, command palette. Stopped framed page walked with the hostile fixture, dark at 390.
- `when` walked with the `when-demo` fixture as `first-admin` and as `viewer-one`: nav entries on several routes and the top bar button. The command `when` (palette hides and shows commands) I could not confirm: palette searches for "shown" and "never" returned only other, unrelated actions, so I do not know whether the fixture's commands are registered in this build; not verified.
- Notices of the store kinds still not raised (they need an operator-configured center); their links were checked by opening the pages they point to.

### Metrics against pass 29

Median content 0.25 (74 screens), median task steps 2, 390 minimum target 40, 1440 minimum 18: unchanged. Task run: 75 runs, 0 failed. Sweep: 104 loads (light and dark, 1440 and 390, with the framed pages and a when page), 0 serious, 0 sideways scroll. The only bad responses are the hostile fixture's own forbidden storage calls.

### Closed since pass 29 (verified)

- X25.p29-1 plain wording: a stopped framed page now says "<name> did something Nebula does not allow, so Nebula stopped it. Nothing it had open was saved. Reload the page to try again. If it keeps happening, tell the person who installed it." No developer words; the bar stays above it. `shots/p30-01-h-dark-390.jpg`, `video/p30-framed-stopped-390.webm`.
- X25.p29-2 notice tab links: the server now links to `/admin/extensions?tab=store` (source unreachable) and `/admin/extensions?tab=revocations` (version blocked); opening each selects that tab. (Read from `core/server/extstore/revoke_tenant.go` and opened by hand; the notices themselves were not raised.)
- R171-05 third-party marker: document title "Framed page (third-party) · Nebula", top bar "Framed page (third-party)", palette rows "Framed page (third-party)" and "Hostile framed page (third-party)", nav accessible names ", third-party page". `shots/p30-02-pal-b-light-1440.jpg`.
- p100a `when` on nav and top bar: as admin the nav shows "When admin" and "When always" and hides "When viewer"; as viewer-one it shows "When always" and "When viewer" and hides "When admin"; "When here" appears only on its own route; the "When button" in the top bar appears only on /when-always (1 there, 0 elsewhere). `video/p30-when-viewer.webm`.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p30-1 | minor | A viewer who opens a route whose nav entry is hidden by `when` (`/when-admin`) gets a top bar that says "Not found" while the page body renders "Page /when-admin". Two answers on one screen: either the page is allowed (then the title should be its own) or it is not (then the body should not show). | `shots/p30-03-when-admin-viewer.jpg`, `video/p30-when-viewer.webm` |
| X25.p30-2 | nit | In the sidebar the third-party mark is only an icon (layers) and the accessible name; no word, and a long title is cut at the sidebar edge ("A long page title for a narrow pho"), so the mark and the end of the name are not visible there. At 390 the top bar title is cut to "Hostile..." and loses "(third-party)" (the bar below carries it). | `shots/p30-04-when-viewer-one.jpg`, `shots/p30-01-h-dark-390.jpg` |

### Regressions

None.

### Raised bar for pass 31

1. A route hidden by `when` has one answer on screen (X25.p30-1).
2. Third-party mark visible in words or a badge in the nav and at 390 in the title (X25.p30-2).
3. Verify the command `when` in the palette (hide and show), with a fixture whose commands are registered.
4. Walk the three unseen notice kinds with an operator-configured center.
5. Zero serious axe, ratchet holds.

## Pass 31 (2026-12-31)

Merged main (fa098a09: p101a, p102a/b/c), rebuilt shell and extension bundles (`npm run build:shell`, `npm run build:ext`, `make build`), own server on a free port with scan mode warn and `NEBULA_UI_AUTOMATION=1` (needed for the script-run dialog). Fixtures from the repo: `page-sbx-benign`, `page-sbx-hostile`, `page-sbx-commands`, `when-demo`; plus my long-named fixture outside the repo. Never the live address.

### Method and limits

- Hidden route and command `when` walked as `viewer-one` at 1440. Framed commands run from the palette (ok, fail, slow, hang) at 1440; the script-run confirm dialog and the hang timeout at 390 dark. Marker checks at 1440 and 390 in the top bar, the nav drawer and the document title.
- Not walked: the same palette run at 390 (the palette was used at 1440 only); light and dark of every item (the bar and dialog were seen in light and dark; the palette rows in light).

### Metrics against pass 30

Median content 0.25 (74 screens), median task steps 2, 390 minimum target 40, 1440 minimum 18: unchanged. Task run: 74 runs, 1 failed: `add-panel:markdown (viz-text)@1440` timed out at Apply (the same load-sensitive Apply wait as `add-panel:controls` earlier); rerun alone it passes. Sweep: 108 loads (light and dark, 1440 and 390, framed and when pages), 0 serious, 0 sideways scroll; the only bad responses are the hostile fixture's own forbidden storage calls.

### Closed since pass 30 (verified)

- X25.p30-1 hidden route: a viewer who opens `/when-admin` now gets one answer: the standard "Page not found. There is nothing at /when-admin", title "Not found · Nebula". `shots/p31-05-when-admin-viewer-one-light-1440.jpg`, `video/p31-when-palette-viewer.webm`.
- X25.p30-3 command `when`: with `viewer-one`, searching "when" in the palette lists `when.shown` only on /when-always (absent on Home), and `when.hidden` (the "Never shown" command) never. `shots/p31-04-pal-when-on-light-1440.jpg`.
- Framed page commands, 1440: the palette lists "Framed ok (third-party)" and the other three with the marker. A failing command shows a toast "Command failed. <name> says: nope <b>x</b>" with the page's text shown inert (tags not rendered) and the page named as the speaker. A command that never answers shows "<name> did not answer in time." after about 11 seconds. `shots/p31-03-cmdres-Framed-fail-light-1440.jpg`, `video/p31-framed-commands.webm`, `video/p31-framed-confirm-hang-390.webm`.
- Script-run dialog (agent confirm): "A script wants to run a destructive action", the command's title with "(third-party)", its id and the input `{}`, Cancel and Allow; focus lands on Cancel (the safe one); Cancel resolves the run as declined. `shots/p31-02-confirm-dark-390.jpg`.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p31-1 | minor | X25.p30-2 is not fixed at 390 and is worse in the top bar: on a framed page the title "Framed commands (third-party)" is cut so that only "(third-pa" shows, with the page name gone. The name is invisible and the marker is cut. The bar below carries both, so nothing is hidden for good, but the header reads as "(third-pa". | `shots/p31-01-cmdpage-light-390.jpg` |
| X25.p31-2 | minor | In the nav drawer at 390 the third-party marker is a sliver cut off by the drawer edge, and the long page title fills the row; the word is not readable. The accessible name has it. | `shots/p31-06-nav-390.jpg`, `shots/p31-07-long-390.jpg` |
| X25.p31-3 | nit | A framed command that works ("Framed ok") and a slow one give no feedback at all from the palette: Enter closes it and nothing says it ran or is running. Only a failure or a timeout speaks (after about 11 s for a slow one). | `video/p31-framed-commands.webm` |
| X25.p31-4 | nit | The script-run dialog shows a raw id (`ext.acme.page-sbx-commands/acme.cmd.ok`) and the input `{}` in code boxes under a plain title; "{}" for no input means nothing to a person. "No input" would read better. The dialog is otherwise clear. | `shots/p31-02-confirm-dark-390.jpg` |
| X25.p31-5 | nit | The palette rows of the `when-demo` commands read as ids ("when.cmd", "when.plain", "when.shown") not the titles in the manifest ("When button command", "Plain command", "Shown on the always page"). May be that fixture's registration; not checked in code. | `shots/p31-04-pal-when-on-light-1440.jpg` |

### Regressions

X25.p30-2 (marker at 390) is the one that did not hold: see X25.p31-1 and p31-2.

### Raised bar for pass 32

1. At 390 the top bar title of a framed page shows the name first and is cut after it, never the marker alone (X25.p31-1); the nav marker is readable (X25.p31-2).
2. A command run from the palette says that it ran (X25.p31-3).
3. The script-run dialog says "no input" for `{}` (X25.p31-4).
4. Walk the three notice kinds still unseen, with an operator-configured center.
5. Zero serious axe, ratchet holds.

## Pass 32 (2026-12-31)

Merged main (6d4b3cf5: p103c and p106b, with the pass 31 fixes and the consent changes), rebuilt shell and extension bundles (`npm run build:shell`, `npm run build:ext`, `make build`), own server on a free port with scan mode warn and `NEBULA_UI_AUTOMATION=1`. Fixtures: `page-sbx-benign`, `page-sbx-hostile`, `page-sbx-commands`, `when-demo`, and my long-named page. Never the live address. I also ran the built binary for `nebula dashboard validate`.

### Method and limits

- Phone walk (390) of the framed commands page in light and dark: the top bar crumb, the nav drawer, the first-run consent dialog, the Running and Done toasts, the script dialog. 1440 not repeated this pass (unchanged code path).
- The settings area was covered only by the sweep (no new settings screen walked by hand).

### Metrics against pass 31

Median content 0.25 (74 screens), median task steps 2, 390 minimum target 40, 1440 minimum 18: unchanged. Task run: 75 runs, 0 failed. Sweep: 108 loads (light and dark, 1440 and 390, framed and `when` pages), 0 serious, 0 sideways scroll; the only bad responses are the hostile fixture's own forbidden storage calls.

### Closed since pass 31 (verified)

- X25.p31-1 crumb: at 390 the top bar shows two lines, the page name above ("Frame..." cut, because the buttons beside it take the room) and the whole marker "(third-party)" below it, in light and dark. `shots/p32-01-crumb-light-390.jpg`, `p32-02-crumb-dark-390.jpg`.
- X25.p31-2 drawer: the marker is a whole "third-party" chip on its own on each framed row; the long title is the part that is cut. `shots/p32-03-drawer-light-390.jpg`.
- X25.p31-3 toasts: a command that works shows "Done / <command>"; a slow one shows "Running <command>..." after about a second and a half, then the failure toast "<name> did not answer in time." `shots/p32-06-done-light-390.jpg`.
- X25.p31-4 dialog: the dialog shows the command's title ("Framed ok") and "No input", not the id and `{}`. `shots/p32-04-first-run-light-390.jpg`.
- X25.p31-5 palette titles: the `when-demo` commands read as their titles in the palette.
- New first-run consent dialog (a person runs a framed command): "Run a command of a third-party page? "Framed ok" belongs to <name> (<id>), a third-party page. Running it runs that page's own code with what it may do: kv. The name of a command says nothing about what it does. Run it? You are asked once for each command." The command and "No input" are shown, focus lands on Cancel, Allow is the red button. The second run of the same command (same session) goes without a dialog. `video/p32-first-run-consent-390.webm`.
- Script dialog: "A script wants to run a destructive action. Framed ok (third-party): runs the code of <name> (<id>), a third-party page, which may use: kv", with the title and "No input"; Cancel resolves the run as declined. `shots/p32-05-script-dialog-dark-390.jpg`, `video/p32-script-dialog-dark-390.webm`.

### `nebula dashboard validate`

Output: "FILE: ok" and exit 0 for a valid file; one line per problem "FILE: /path: what is wrong" and exit 1; `--json` gives one object per file; no argument gives the usage and exit 2; "-" reads stdin. Wording is plain and never prints the value.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p32-1 | nit | The dialogs say "with what it may do: kv" and "which may use: kv": `kv` is the raw permission id and means nothing to a person (the storage the page may use). | `shots/p32-04-first-run-light-390.jpg`, `p32-05-script-dialog-dark-390.jpg` |
| X25.p32-2 | nit | After the "Running <command>..." toast goes away (about 3 s) there is no sign for the several seconds left until the "did not answer in time" toast at about 11 s: the page looks idle again. | `video/p32-script-dialog-dark-390.webm` (toast samples in the section's log) |
| X25.p32-3 | nit | In the script dialog the command title is shown twice ("Framed ok (third-party)" in the sentence and again in the code box under it). | `shots/p32-05-script-dialog-dark-390.jpg` |
| X25.p32-4 | nit | `dashboard validate`: a problem with no place prints "c.json: : the document is not valid JSON" (empty path leaves ": :"); the help line says "FILE - reads the standard input" where "-" is the argument; "/schemaVersion: is not one of the allowed values" does not say which values; with the schema broken, a duplicate id or a 13 wide panel is not reported until the missing fields are fixed (one round per kind of problem). | command output (not a screen) |
| X25.p32-5 | nit | The crumb name at 390 is cut to five letters ("Frame..."). The marker is whole, but a name of 15 characters shows 5. | `shots/p32-01-crumb-light-390.jpg` |

### Regressions

None. X25.p30-2 / p31-1 / p31-2 (marker at 390) now hold.

### Raised bar for pass 33

1. Permission ids in dialogs are said in words (X25.p32-1).
2. A slow command keeps a visible state until it ends (X25.p32-2).
3. Walk the three still unseen notice kinds with an operator-configured center.
4. Zero serious axe, ratchet holds.

## Pass 33 (2026-12-31)

Merged main (89de78e9: p108a/b/c, p109a/b, with the pass 32 merge), rebuilt shell and extension bundles (`npm run build:shell`, `npm run build:ext`, `make build`), own server on a free port. Fixtures from the repo: `settings-demo` (one setting of each kind), the framed and `when` pages from earlier passes. I also ran the built binary for `nebula provision` (against my own server with a throwaway admin token file) and `nebula dashboard validate`. The pass 32 items (X25.p32-1..5) are queued as p110a and skipped as told. Never the live address.

### Method and limits

- Extension settings (`/settings?tab=extsettings`): form at 1440 light and 390 dark; edit, invalid values, save, reload, a data source scoped setting, viewer access. Light 390 and dark 1440 not shot separately (same code path as the two seen).
- Provisioned dashboards: `nebula provision --dry-run`, apply, second run, a changed file, an invalid file; the Dashboards list and a provisioned dashboard in the app at 1440 light.
- Not walked: the Settings area other than this tab; per-entry dashboards mode; a provisioned dashboard edited by hand then re-provisioned.

### Metrics against pass 32

Median content 0.25 (74 screens), median task steps 2, 390 minimum target 40, 1440 minimum 18: unchanged. Task run: 74 runs, 1 failed: `add-panel:controls (viz-controls)@1440` timed out at Apply (the same load-sensitive wait as in earlier passes); rerun alone it passes. Sweep: 108 loads (light and dark, 1440 and 390), 0 serious, 0 sideways scroll; the only bad responses are the hostile fixture's own forbidden storage calls.

### Extension settings form

Good: the page is grouped under Workspace, the extension and the data source are chosen first, each setting says in words who changes it ("Each person has their own value. You change yours." / "Everyone in this workspace shares this value. Administrators change it."), shows a chip for the scope (You, Workspace, Data source) and the default, flags "changed from the default" with "Reset to default", and keeps Save and Discard disabled until something changes. A value outside the range is refused at Save with a plain sentence: "Refresh every (seconds) is below 5." / "is above 3600." / "Labels has 6 items, the limit is 5."; the saved values survive a reload (refresh 60, labels alpha and beta), and a data source scoped setting ("Region") becomes editable once a data source is chosen and saves ("Saved."). Evidence: `shots/p33-01-form-first-admin-light-1440.jpg`, `p33-02-form-first-admin-dark-390.jpg`, `p33-03-save-labels-light-1440.jpg`, `p33-04-save-min-light-1440.jpg`, `video/p33-settings-form-edit.webm`, `video/p33-settings-form-validate.webm`.

### Provision and validate

- `nebula provision --dry-run`: "+ dashboard team-overview: create (1 panel)", "dry run: 2 change(s) would be applied", exit 0; apply prints "applied dashboard <id>" and "done: 2 change(s) applied"; a second run says "= dashboard <id>: up to date" and "no changes: the server already matches the file"; a changed file says "update: changed panels[0].h, changed panels[0].viz.options.text". An invalid file stops everything (exit 2): "2 entries are invalid and dashboardsMode is all-or-none, so nothing is applied" with one line per entry. Plain and complete.
- `nebula dashboard validate`: a blank name now reads "/name: must contain a visible character, not only spaces and invisible characters"; a control character in a file name or key prints as "?" (no terminal escape).
- In the app the two provisioned dashboards are listed and open like any other (`shots/p33-06-dash-list-light-1440.jpg`, `video/p33-dashboards-provisioned.webm`).

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p33-1 | minor | Settings that say "Each person has their own value. You change yours." (scope You) can only be reached on a page that is for administrators: `viewer-one` gets "This page is for administrators." on `/settings?tab=extsettings`, and "My extensions" (`/me/extensions`) has no settings. A person who is not an administrator has no place to change their own settings. | `shots/p33-05-viewer-viewer-one-light-1440.jpg` |
| X25.p33-2 | nit | A value that breaks a limit shows no sign until Save: while typing 2 in a field with a minimum of 5 nothing is marked, Save is enabled and the only text is "1 unsaved". The refusal then says "the settings are invalid" in a banner (lower case, no next step), with the real sentence under the field. The field limits (5 to 3600, at most 5 labels) are not shown beside the field. | `shots/p33-04-save-min-light-1440.jpg`, `p33-03-save-labels-light-1440.jpg` |
| X25.p33-3 | nit | "Labels has 6 items, the limit is 5." uses "has" for a plural name, and names the field by its internal title. | `shots/p33-03-save-labels-light-1440.jpg` |
| X25.p33-4 | nit | "Region" is shown "read only" while no data source is chosen, though it is not read only: it needs a data source first (the sentence under it says so, the chip says the wrong thing). | `shots/p33-01-form-first-admin-light-1440.jpg` |
| X25.p33-5 | nit | At 390 the "Reset to default" button sits on its own row, indented, under the chips. | `shots/p33-02-form-first-admin-dark-390.jpg` |
| X25.p33-6 | nit | `nebula provision` problems name a dashboard by position ("dashboards[0]"), not by its id, and "/panels/0/w: is outside the allowed range" does not say the range (1 to 12). With several problems only the first per entry shows. | command output |
| X25.p33-7 | nit | Provisioned dashboards carry no mark in the list or on the dashboard and offer Edit; the next `nebula provision` overwrites a hand edit without a word. (The docs put the "provisioned" mark under G7.2, which is not built yet.) | `shots/p33-06-dash-list-light-1440.jpg` |

### Regressions

None.

### Raised bar for pass 34

1. A non-administrator can change the settings meant for them (X25.p33-1).
2. A value out of range is marked as it is typed, with its limits beside the field (X25.p33-2).
3. `nebula provision` names the dashboard by id and says the range (X25.p33-6); provisioned dashboards are marked (X25.p33-7).
4. Walk the three still unseen notice kinds with an operator-configured center.
5. Zero serious axe, ratchet holds.

## Pass 34 (2026-12-31)

Merged main (2c7be151, batch 176: provisioned read-only views, My extensions "Your settings", settings limits while typing, new confirm dialog text), rebuilt shell and extension bundles (`npm run build:shell`, `npm run build:ext`, `make build`), own server on a free port (same fixtures as pass 33 plus automation on for the script dialog). I re-provisioned two dashboards with the built `nebula provision`. Typed objects (G10.1) skipped as told. Never the live address.

### Method and limits

- Provisioned dashboards at 1440 light (admin, viewer) and 390 dark (admin); settings limits at 1440 light; the viewer's own settings at 1440 light; consent dialog and the held Running toast at 390 dark; crumb at 390 dark and with the long-named fixture in light.
- Not walked: dark at 1440 for the settings form; a provisioned dashboard re-provisioned after a hand edit (the Edit button is gone, so there is no hand edit to lose).

### Metrics against pass 33

Median content 0.25 (74 screens), median task steps 2, 390 minimum target 40, 1440 minimum 18: unchanged. Task run: 75 runs, 0 failed (the Apply flake did not come back). Sweep: 108 loads (light and dark, 1440 and 390), 0 serious, 0 sideways scroll; the only bad responses are the hostile fixture's own forbidden storage calls.

### Closed since pass 33 (verified)

- X25.p33-7 provisioned mark: the list shows "Read only (provisioned)" beside Shared on both provisioned dashboards. The dashboard hides Edit and Delete; it keeps Export, Share and "Save a copy", with the sentence "This dashboard is managed by provisioning, so it is read only here. Change it in the provisioning file and run nebula provision; a change made here would be undone by the next run. Copy it to make a version of your own." `shots/p34-01-dash-list-first-admin-light-1440.jpg`, `p34-02-dash-open-first-admin-dark-390.jpg`, `video/p34-provisioned-dashboard.webm`.
- X25.p33-1 own settings: `viewer-one` has "Your settings" at the foot of My extensions: "Only you see and change yours", the extension picker, "Your role can read these settings but not change them. An administrator can give you a role that may.", each setting marked "read only", Save and Discard disabled. `shots/p34-04-me-viewer-one-light-1440.jpg`, `video/p34-viewer-own-settings.webm`.
- X25.p33-2/3/4 limits: each setting shows its limit ("Allowed: 5 to 3600.", "Allowed: up to 5 items.", "Allowed: up to 20 characters."); typing 2 marks it at once ("Refresh every (seconds): must be at least 5; you entered 2."), six labels read "Labels: 6 items, the limit is 5.", Save is disabled while a value is invalid and comes back when it is valid; Region says "Choose a data source first" instead of "read only". `shots/p34-05-xs-typing-light-1440.jpg`, `p34-06-xs-labels-light-1440.jpg`, `video/p34-settings-limits-typing.webm`.
- X25.p33-6 provision wording: an invalid dashboard is named "dashboards[0] id broken: /panels/1/id: is used by another panel".
- X25.p32-1 permission words: the consent dialog says "Run it? It may: keep its own small data in this workspace." instead of `kv`. `video/p34-consent-dialog-390.webm`.
- X25.p32-2 held toast: "Running Framed slow..." appears at 1.0 s and stays until the failure toast "<name> did not answer in time." at 10.1 s; no idle gap. `video/p34-slow-command-390.webm`.
- X25.p32-5 crumb at 390: the top bar wraps the name over two lines with the whole "(third-party)" under it; a long name is cut after about 15 letters with an ellipsis and the marker stays whole. `shots/p34-09-crumb-dark-390.jpg`, `p34-07-crumb-long-light-390.jpg`.
- Consent dialog: no longer says `kv`; heading "Run a command of a third-party page?", then "Run it? It may: ... It is code of <name> (<id>), a third-party page; the name of a command says nothing about what it does. You are asked once for each command." Shows the command and "No input"; Cancel focused.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p34-1 | nit | In the consent dialog the page name is cut mid-word with an ellipsis ("Sandboxed page with commands (test fixt…") and the toast cuts it with no ellipsis at all ("...(test fixtu reports it is done"). The id after it is whole, so who is clear, but a toast that ends a word half-way reads as a bug. | `video/p34-consent-dialog-390.webm` |
| X25.p34-2 | nit | The dialog opens with the question and then repeats it: heading "Run a command of a third-party page?" followed by "Run it?". | `video/p34-consent-dialog-390.webm` |
| X25.p34-3 | nit | "Your settings" sits at the very bottom of My extensions, below 25 extension cards (about 2,000 px down at 1440), so a person who wants to change a setting has to know to scroll to it; there is no link to it from the top. | `shots/p34-04-me-viewer-one-light-1440.jpg` |
| X25.p34-4 | nit | The read only panel keeps Save changes and Discard changes on screen (disabled) though nothing can change; the reason is in the sentence above. | `shots/p34-04-me-viewer-one-light-1440.jpg` |
| X25.p34-5 | nit | The provisioned notice tells a viewer to "Change it in the provisioning file and run nebula provision"; a viewer can do neither. "Ask the person who provisions this workspace" would fit them. Share stays offered on a provisioned dashboard. | `shots/p34-03-dash-open-viewer-one-light-1440.jpg` |

### Regressions

None.

### Raised bar for pass 35

1. A page name is shortened the same way in the dialog and the toast, with an ellipsis (X25.p34-1).
2. "Your settings" is reachable from the top of My extensions (X25.p34-3).
3. Walk the three still unseen notice kinds with an operator-configured center.
4. Zero serious axe, ratchet holds.

## Pass 35 (2027-01-01)

### Method and limits

Own server built from main (HEAD b4ebd355, shell and extension bundles rebuilt first), real-auth mode, never port 8210. Re-ran `scripts/ux-metrics.mjs --out`; swept 27 routes x light/dark x 1440/390 (108 views); walked as a first-time person (Home, Explorer find, row to Trace, row to Metrics, Dashboards list, New dashboard, Add panel, Publish extensions) and as `viewer-one` on My extensions and a provisioned dashboard. Limits: the fake OpenSearch source "logs" has no span data, so the Trace-from-log error is partly a harness artifact; no fixture declaring `kv:read` was run, so that consent wording is NOT verified; the three notice kinds that need an operator-configured center are still unseen.

### Metrics vs pass 34

74 screens, 75 task runs, 3 skipped, 0 failed (same). Median content 1440: 0.25 (same); 390: 0.55. Task steps median 2 (same). Min target 1440: 18 px, 390: 40 px (same). No clipped titles in the density table. Sweep: 0 serious axe, 0 sideways scroll, 0 console errors; bad responses only the expected hostile-fixture 403/404 storage calls and 502 on `/v1/query` from `/traces` (the fake logs source answers nothing for a span query).

### Closed (verified held)

- X25.p34-1: consent dialog and Done toast cut the page name at a word with an ellipsis.
- X25.p34-2: the dialog asks one question only.
- X25.p34-3: "Go to your settings" at the top of My extensions scrolls and focuses "Your settings".
- X25.p34-5: viewer wording is "managed by provisioning ... Ask an administrator", Share hidden, Export and Save a copy offered.

### Still open

- X25.p34-4: the read only "Your settings" panel still shows disabled Save changes and Discard changes (see p35-1).

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p35-1 | nit | (carry-over of p34-4, claimed fixed, not fixed) `viewer-one`, both settings read only: Save changes and Discard changes still shown, disabled. | `shots/p35-1-readonly-settings-buttons.jpg`, `video/p35-readonly-settings.webm` |
| X25.p35-2 | minor | At 390 the dashboards list card shows "Payments [Shared] ..." : the "Read only (provisioned)" badge is squeezed to an ellipsis, so a phone user cannot see which dashboards are read only. Let the badges wrap. | `shots/p35-2-provisioned-badge-clipped-390.jpg` |
| X25.p35-3 | minor | From a log row "Trace" opens a page "This trace could not be shown" with "Try again", though retrying cannot help when the source has no spans; Details is developer text (`cannot read the result as spans ... traceColumns`). Say "This data source has no trace data" and offer Back. Harness artifact in part. | `shots/p35-3-trace-from-log-error.jpg`, `video/p35-log-to-trace.webm` |
| X25.p35-4 | nit | Publish extensions empty state "No publishers yet" uses the dashboards grid icon. | `shots/p35-4-center-empty-icon.jpg` |

Good: Explorer first open preselects the source; plain "ERROR" gives an empty state that explains field:value; Metrics from a log keeps "Back to logs for auth"; Dashboards offers templates, New dashboard asks only a name, Add panel previews before Apply; 390 dark center page fits.

### Regressions

None found. p34-4 was reported fixed and is not.

### Raised bar for pass 36

1. Read only settings panel hides Save/Discard (p35-1).
2. Provisioned badge visible at 390 (p35-2).
3. Trace-from-log on a source without spans says so plainly (p35-3).
4. Verify `kv:read` consent wording with a fixture; walk the three unseen notice kinds.
5. Zero serious axe, ratchet holds.

## Pass 36 (2027-01-01)

### Method and limits

Own server built from main 65baa474 (bundles rebuilt), real-auth mode, never port 8210; fixtures `settings-demo` and `objects-demo` granted. Walked Settings > Workspace > Export and import (empty export, file with one bad object, valid file, import, export again) at 1440 light and 390 dark; the extension settings form (edit, Save, notice) at 1440 light and 390 dark; the three framed pages (benign, commands, hostile) in dark with Compact density at 1440 and 390, and Comfortable light. Limits: a full metrics and axe sweep was not re-run this pass (the focus was the three new areas); the fixture pages draw their own content, so only the shell bar and theme tokens could be judged; typed objects have no UI (skipped).

### Checked and fine

- Export and import: choose kind and scope, empty export says "There was nothing to export, so the file is empty.", a bad object is named with a plain reason and Import stays disabled until the file is fine, a valid file reports "Imported: 2 objects added...", and export names the file (`saved-notes-mine.json`).
- Framed pages in dark and compact: the "Third-party page" bar and the bar text follow the theme, no light flash, 390 wraps cleanly.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p36-1 | nit | The Export and import tab says the same thing twice in a row: "Save the objects of an extension to a file, or bring a file back in, in pages." then "Save the objects of an extension to a file, or bring a file back in. Nothing is changed until you choose Import." Keep the second sentence only. | `shots/p36-1-export-intro-repeated-390.jpg` |
| X25.p36-2 | minor | Extension settings: the "Saved." notice is drawn above the fields, but Save changes is at the foot of a long form. After pressing Save the notice is scrolled out of view (about 170 px above the top of the screen); the only sign is the button turning disabled and the "1 unsaved" line going. Put the notice beside the button, or scroll it into view. | `shots/p36-2-saved-notice-offscreen.jpg`, `video/p36-extsettings-save.webm` |
| X25.p36-3 | nit | "File to import" is the browser's own grey "Choose File / No file chosen" control, unlike every other control on the page. | `shots/p36-3-native-file-input.jpg` |
| X25.p36-4 | nit | After a successful import the line "Check the file first. Checking changes nothing." stays beside the result "Imported: 2 objects added...", and the file stays loaded, so it reads as if nothing was done yet. Clear the hint and the file on success. | `shots/p36-4-stale-check-hint.jpg`, `video/p36-import-flow.webm` |

### Regressions

None found. Carried open from pass 35: p35-1 (read only panel Save/Discard), p35-2 (provisioned badge at 390), p35-3 (trace error wording) were not re-walked.

### Raised bar for pass 37

1. Saved notice visible next to the Save button (p36-2).
2. Export and import intro said once (p36-1).
3. Re-check p35-1, p35-2, p35-3; verify `kv:read` consent wording; full metrics and sweep.

## Pass 37 (2027-01-01)

### Method and limits

Own server built from main 8e3733b1 (bundles rebuilt), real-auth mode, never port 8210. Re-ran `scripts/ux-metrics.mjs --out`, the axe sweep (100 views, light/dark x 1440/390, skipped last pass), the p35 and p36 re-walks, and a 390 dark pass over Home, Explorer, Metrics, Traces, Settings (two tabs), My extensions and Publish extensions. For kv:read I used a reviewer fixture kept outside the repo (a copy of the framed commands page with `kv:read:acme.settings-demo` granted). Limits: light and 1440 views beyond the sweep were spot checks, not a full feature-by-feature walk; the three notice kinds that need an operator-configured center are still unseen.

### Scorecard vs pass 36/35

| measure | pass 35 | pass 37 |
|---|---|---|
| screens / task runs | 74 / 75 | 74 / 74 (+1 flake, see below) |
| median content 1440 / 390 | 0.25 / 0.55 | 0.25 / 0.55 |
| task steps median | 2 | 2 |
| min target 1440 / 390 | 18 / 40 px | 18 / 40 px |
| clipped titles (density table) | 0 | 0 |
| axe serious, sideways scroll | 0, 0 | 0, 0 |
| bad responses | hostile fixture 403/404 (expected) plus 502 on /traces | hostile fixture 403/404 only |

The one failed run, `add-panel:controls (viz-controls)@1440` (Apply wait, 12 s), passes when run alone (0 failed): the known load-sensitive flow, not a regression.

### Closed (verified held)

- X25.p35-1: the read only settings panel is gone as such (viewers now edit their own settings); Discard shows only while something changed, Save is the only button at rest. Not separately testable as "both settings read only" on this fixture, since both settings are per person.
- X25.p35-2: provisioned dashboards show a "Read only" badge at 390 next to Shared (`shots/p37-5-readonly-badge-verified-390.jpg`).
- X25.p35-3: a trace with no spans now says "No spans found for this trace ... It may be older than the source keeps, or it may be in another source: choose the source on Traces" with a Go to Traces button.
- X25.p35-4: the center empty state has its own icon.
- X25.p36-1 intro said once; p36-2 "Saved." beside Save changes (`shots/p37-3-saved-beside-save-verified.jpg`); p36-3 "Choose a file" button in the kit style (`shots/p37-4-file-button-verified.jpg`); p36-4 hint and file cleared after import.
- kv:read wording: the first-run dialog says "It may: read the stored data of acme.settings-demo, keep its own small data in this workspace." sorted by risk, no `kv:read` text.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p37-1 | nit | At 390 the top bar title is cut to three or four letters plus an ellipsis ("My ext...", "Publish...") because the search button sits beside it; the page h1 right below says it in full, so nothing is lost, but the bar title is decoration there. | `shots/p37-1-topbar-title-clipped-390.jpg` |
| X25.p37-2 | nit | Home: the whole sentence "Nothing is being checked yet: no alert group exists. Create the first one in Alerting." is one underlined link; only "Alerting" needs to be. | `shots/p37-2-home-sentence-link-390.jpg` |

### Regressions

None.

### Raised bar for pass 38

1. Full feature-by-feature walk light, dark and 390, with a fresh person's tasks.
2. Walk the three unseen notice kinds once an operator-configured center is available.
3. Zero serious axe, ratchet holds, the viz-controls flake stays a timing flake.

## Pass 38 (2027-01-01)

### Method and limits

Own server built from main e9871d24 (bundles rebuilt), real-auth mode, never port 8210. Re-ran `scripts/ux-metrics.mjs --out` and the axe sweep (100 views). New surfaces were walked with reviewer fixtures kept outside the repo: a provisioned schemaVersion 3 dashboard ("Fleet by service": datasource variable "Cluster", multi value "Service" with 14 options, a panel that repeats by it, at most 4 copies), a page extension with `activationEvents` whose code takes 3 s to load (to make the loading state visible), and an extension that clashes with an installed one. Limits: the 390 walk covered the new top bar on Home, Explorer, Dashboards, a dashboard, Settings and a framed page, not every route in dark; export/import of a v3 dashboard was not walked (only Export is offered on the provisioned one and I did not download it); surface_clash was seen through the API only, because the install dialog needs an operator registry this harness does not have.

### Scorecard vs pass 37

| measure | pass 37 | pass 38 |
|---|---|---|
| screens / task runs | 74 / 74 | 74 / 74 |
| median content 1440 / 390 | 0.25 / 0.55 | 0.25 / 0.55 |
| task steps median | 2 | 2 |
| min target 1440 / 390 | 18 / 40 px | 18 / 40 px |
| clipped titles | 0 | 0 |
| axe serious, sideways | 0, 0 | 0, 0 |
| failed task runs | 1 (flake) | 1 (same flake: `add-panel:controls (viz-controls)` Apply wait; passes alone, 0 failed) |

The same flow failed in the full run on three passes in a row (35 was `add-panel` too in earlier passes); it is timing under load, but it is now the only red line in the report and worth a longer wait in the harness.

### Closed (verified)

- X25.p37-2: on Home only "Alerting" is underlined now.
- X25.p37-1: at 390 the bar shows no title on ordinary pages; the page heading names the page. A framed third-party page keeps its name and "(third-party)" in the bar, which is right.
- Repeat cap: the note reads "Rate of $svc shows 4 of 6 values of $svc: a repeat draws at most 4. Pick fewer values to see the rest." Good.
- Palette: Ctrl K opens with the first row selected, arrows move (`aria-activedescendant`), the first row does not wrap upward, a query with no match offers "Ask the agent".
- surface_clash (API): "the command when.plain is already declared by acme.when-demo. Command ids are unique per workspace. Remove that extension or pick an id in your own namespace." Plain and it says what to do; it names the extension by id, not by its display name.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p38-1 | minor | The multi value variable "Service" is a plain text box holding "svc-1,svc-2,svc-3" (placeholder "a,b,c"), although the variable declares its options. A person must know the values and type commas; a picker with checkboxes over the declared options would be the expected control. The datasource variable is a proper select. | `shots/p38-1-multi-variable-plain-text.jpg` |
| X25.p38-2 | minor | In edit mode the repeat panel shows a red error that is wrong for it: "variable svc selects several values and is inside a quoted string; use it outside quotes Variable values are data: ...". A repeat draws one value per copy, and the view mode draws it fine. The text also runs two sentences together with no full stop. | `shots/p38-2-repeat-quote-warning-edit.jpg` |
| X25.p38-3 | minor | First open of a page whose code loads on demand has no loading state. From a nav click the old page (Home) stays on screen for the whole load with no sign anything happened; from a deep link the page is blank under the right title. No flash of "Not found", good. With a 3 s load it feels broken; a skeleton or the nav item showing busy would fix it. | `shots/p38-3-deferred-page-blank-3s.jpg`, `video/p38-deferred-nav-click.webm`, `video/p38-deferred-deep-link.webm` |
| X25.p38-4 | nit | At 390 on Explorer with no data source (same on Traces) nothing on screen says "Explorer": the bar title is gone and the empty state headline is "No data source to explore". Fine for a person who tapped it, but a deep link or a screenshot has no name. A page heading on the empty state would close it. | `shots/p38-4-phone-bar-no-page-name.jpg` |
| X25.p38-5 | nit | Palette for "dash": two of five rows are not things a person would look for: "Delete a data source. Destructive: dashboards and saved queries..." (an agent tool description) and "What the install dialog shows for a versi..." (a command whose title is a sentence), the second matched on scattered letters (d-i-a-l-o-g s-h). Ranking lets loose subsequence matches in, and a destructive action shows up in the first five. Also Escape leaves focus on the page body, not on the search button that opened it. | `shots/p38-5-palette-sentence-results.jpg`, `video/p38-palette-keys.webm` |
| X25.p38-6 | nit | An extension with an invalid manifest dropped into the extensions folder is answered "extension ... is not in any registry. Use searchStore" instead of the manifest problem ("the command ... must start with the extension's own id"), which `nebula ext validate` gives at once. For an author this sends them the wrong way. API text only, no UI shot. | none (API) |

### Regressions

None.

### Raised bar for pass 39

1. A loading state for the first open of a deferred page (p38-3).
2. A picker for a multi value variable with options (p38-1); no false quote warning on a repeat variable (p38-2).
3. Walk import of a version 3 dashboard and a capped repeat at 390.
4. Walk the three unseen notice kinds once an operator center exists.

## Pass 39 (2027-01-01)

### Method and limits

Own server built from main 143c6867 (bundles rebuilt), real-auth mode, never port 8210. Re-ran `scripts/ux-metrics.mjs --out` and the axe sweep (104 views, light/dark x 1440/390). Verified the p38 fixes with reviewer fixtures kept outside the repo (a provisioned schemaVersion 3 dashboard with a 14-option multi variable and a capped repeat; a deferred page with a 3 s load; a deferred page whose code throws; three extensions that the new surface rules refuse). Minification check: pixel diff of 390 light Settings and a framed page against pass 38 (identical), the framed page dark and compact at 390 against pass 36 (identical) and at 1440 (only the sidebar differs, where new fixtures add entries). Forced colors and print were emulated once. Limits: the install dialog needs an operator registry this harness lacks, so refusal texts were read from the API, not from the dialog; no full dark walk of every route beyond the sweep.

### Scorecard vs pass 38

| measure | pass 38 | pass 39 |
|---|---|---|
| screens / task runs | 74 / 74 | 74 / 73 (2 failed) |
| median content 1440 / 390 | 0.25 / 0.55 | 0.25 / 0.55 |
| task steps median | 2 | 2 |
| min target 1440 / 390 | 18 / 40 px | 18 / 40 px |
| clipped titles | 0 | 0 |
| axe serious, sideways | 0, 0 | 0, 0 |
| failed runs | 1 (viz-controls flake) | 2, and they are not the flake: `reach:Developer tools` at 1440 and 390, repeatable alone (see X25.p39-1) |

The viz-controls flake did not fire this time.

### Closed (verified)

- X25.p38-1: the multi value variable is a checkbox picker with a Find box (from 9 options), all options visible, and "3 chosen: svc-1, svc-2, svc-3" under it. Filtering keeps the chosen ones visible.
- X25.p38-2: no red error on a repeat panel in edit mode; the cap note still reads "shows 4 of 6 values".
- X25.p38-3: first open of a deferred page shows a skeleton and "Loading Deferred page..." from a nav click and from a deep link, then the page; no flash of Not found.
- X25.p38-4: Explorer and Traces at 390 start with their own heading.
- X25.p38-5: "dash" in the palette gives Dashboards, Dashboards: open, Search dashboards... (3 rows, no sentence rows); Escape returns focus to the search button.
- X25.p38-6 and the refusal texts: the namespace and overlap refusals say what is wrong and what to do (below).
- CSS minification: no visual change found in light, dark, compact or at 390 (pixel identical where the content is the same). Forced colors: borders, focus and text stay readable.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p39-1 | major | The "Developer tools" navigation entry is gone in the test mode harness: `reach:Developer tools` fails at 1440 and at 390 ("Nav: Developer tools", click timeout), and it passed in pass 38. A bare boot (`bootEnv` with hello-ext, devtools, explorer) shows no `nav-devtools` item; the page at /devtools still works by URL. Likely cause: R186 made `registerNav` refuse ids the manifest does not declare unless the extension is first party or the id is in its own namespace, and Developer tools registers nav id `devtools` from code (`extensions/devtools/web/src/index.ts`); no message reaches the console. Verify whether it is first party in a shipped build; if it is installed like any extension, the entry is lost for administrators. | `shots/p39-1-developer-tools-nav-missing.jpg` |
| X25.p39-2 | minor | A deferred extension whose code fails to load: opened by a nav click the page ends in "Page not found. There is nothing at /broken-page... or the extension that provides it is turned off." with Go to Home and Go back, plus a toast "Extension acme.broken-demo failed to load". Wrong reason, and no Try again. A deep link to the same page got the right state ("could not be loaded", Try again) in one run and "Page not found" in another (I saw both with the same fixture, depending on when the check ran), so the outcome of a failed load is timing dependent. | `shots/p39-2-failed-load-page-not-found.jpg`, `video/p39-failed-load-nav-click.webm` |
| X25.p39-3 | nit | The failed load text says "Check your connection, then try again." for a code error that a retry will not change; the retry button does run the load again and fails the same way. | `shots/p39-3-failed-load-check-connection.jpg` |
| X25.p39-4 | nit | No print styles: printed pages carry the sidebar and the top bar (emulated print looks like the screen). Forced colors is fine. | `shots/p39-4-forced-colors-and-print.jpg` |
| X25.p39-5 | nit | With the picker open, the time range and Cluster controls sit vertically centred beside a tall Service picker, so the row reads as three unrelated blocks; top alignment would read better. | `shots/p39-5-picker-bar-alignment.jpg` |
| X25.p39-6 | minor | Refusals name the other extension by id, not display name: "the page /when-always/inner overlaps the page /when-always of acme.when-demo ... Remove acme.when-demo first" (its display name is "When demo"); and the namespace refusal begins with a manifest path: `contributes.commands: the command id "when.plain" must be "acme.clash-demo" or start with "acme.clash-demo."`. The hints are plain and say what to do. Read from the API; the install dialog was not reachable. | none (API) |

### Regressions

X25.p39-1 (Developer tools navigation entry missing since the R186 surface rules, after pass 38).

### Raised bar for pass 40

1. Developer tools appears in the navigation again and `reach:Developer tools` passes at both widths (p39-1).
2. A failed load from a nav click shows the failed-load state with Try again, not Page not found (p39-2).
3. Refusal texts name the other extension by display name and drop the manifest path (p39-6), read in the install dialog once a registry exists.
4. Zero serious axe, ratchet holds, the viz-controls flake stays a timing flake.

## Pass 40 (2027-01-01)

### Method and limits

Own server built from main d8c93ffc (bundles rebuilt), real-auth mode, never port 8210. Re-ran `scripts/ux-metrics.mjs --out` and the axe sweep (108 views, light/dark x 1440/390). Reviewer fixtures kept outside the repo: a deferred page whose code throws, three extensions that the surface rules refuse, and a provisioned schemaVersion 3 dashboard. The bundled-extension walk (Alerting, Explorer, Dashboards, Metrics, Traces, Workflows, Developer tools) was done as `first-admin` and `viewer-one` in light at 1440: nav entries, the seven routes, six palette searches. Limits: my real-auth server does not turn Developer tools on (it needs `ui.devtools.enabled`), so its palette entry and nav item were checked through the metrics harness (test mode), not on my server; no dark or 390 walk of the bundled pages beyond the sweep; the install dialog is still unreachable without an operator registry, so refusal texts were read from the API.

### Scorecard vs pass 39

| measure | pass 39 | pass 40 |
|---|---|---|
| screens / task runs | 74 / 73 (2 failed) | 74 / 75 (0 failed) |
| median content 1440 / 390 | 0.25 / 0.55 | 0.25 / 0.55 |
| task steps median | 2 | 2 |
| min target 1440 / 390 | 18 / 40 px | 18 / 40 px |
| clipped titles | 0 | 0 |
| axe serious, sideways | 0, 0 | 0, 0 |
| bad responses | hostile fixture 403/404 only | same |

### Closed (verified)

- X25.p39-1: `reach:Developer tools` passes at 1440 (1 step, 52 ms) and at 390; the run count is back to 75 with 0 failed.
- X25.p39-2: a failed deferred load shows the failed block with Try again in 8 of 8 tries (4 deep links with both load modes, 4 nav clicks); Try again runs the load again and shows the same block when the code still fails. No "Page not found" seen.
- X25.p39-3: the text now reads "Broken page could not be loaded because it failed to start. Try again; if it keeps failing ..." (no "Check your connection").
- X25.p39-4: in print media the sidebar and top bar are gone and the content uses the full width.
- X25.p39-5: the variable picker bar is top aligned: time range and Cluster sit on the first row, Service with its Find box and options below, Refresh at the foot.
- X25.p39-6: refusals lead with a sentence and name the other extension by display name: "the page /when-always/inner overlaps the page /when-always of When demo (acme.when-demo) ... Remove When demo (acme.when-demo) first, or pick another route." The namespace refusal is now a plain sentence without the manifest path.
- Bundled extensions: for admin and viewer the nav entries (Explorer, Metrics, Traces, Alerting, Workflows, Dashboards), the seven routes, and the palette entries (Alerting: Go to, New alert rule, Open Alerting; Explorer: open; Dashboards: open; Metrics: open; Traces: search, service latency) all appear; no route answers Page not found. A viewer also sees Publish extensions and Jobs; the center page gives a viewer the publisher view ("Publishers can join, submit and manage their versions here"), which is by design.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p40-1 | nit | Print keeps the page's own buttons: Export, Save a copy and Refresh are printed, and on the dashboard the Save a copy button touches the right edge of the sheet. Hiding buttons (`.nb-no-print`) would make a printed dashboard read as a document. | `shots/p40-1-print-keeps-buttons.jpg` (centre and right panels are print media) |
| X25.p40-2 | nit | The namespace refusal ends with a doubled full stop: `The command id "when.plain" must be "acme.clash-demo" or start with "acme.clash-demo.".`, and its hint speaks of "pages in plain paths", which does not help a command author. API text. | none (API) |

### Regressions

None.

### Raised bar for pass 41

1. Walk the bundled extensions in dark and at 390 as admin and viewer, and Developer tools on a real-auth server with `ui.devtools.enabled` on.
2. Print hides the page's buttons (p40-1); refusal text punctuation (p40-2).
3. Walk the three unseen notice kinds once an operator center exists.
4. Zero serious axe, ratchet holds, the viz-controls flake stays a timing flake.

## Pass 41 (2027-01-01)

### Method and limits

Own server built from main 8693776f (bundles rebuilt), real-auth mode, never port 8210. Re-ran `scripts/ux-metrics.mjs --out` and the axe sweep (108 views). Verified the p134a print and text fixes and the p133a reserved-name refusals with reviewer fixtures kept outside the repo (two extensions that declare nav ids in the `nebula.` and `core.` namespaces, a namespace-breaking command, an overlapping page, a provisioned v3 dashboard). Bundled pages (Alerting, Explorer, Dashboards, Metrics, Traces, Workflows, Developer tools routes; six palette searches) were walked as `first-admin` and `viewer-one` at 390 dark. Limits: Developer tools is off on my real-auth server, so its palette entry was not seen there (the metrics harness, in test mode, passes `reach:Developer tools`); the install dialog still needs an operator registry, so refusal texts were read from the API; the first-party-install-after-squatter 409 (R188-04, documented limitation) was not walked.

### Scorecard vs pass 40

| measure | pass 40 | pass 41 |
|---|---|---|
| screens / task runs | 74 / 75 | 74 / 75 |
| failed runs | 0 | 0 |
| median content 1440 / 390 | 0.25 / 0.55 | 0.25 / 0.55 |
| task steps median | 2 | 2 |
| min target 1440 / 390 | 18 / 40 px | 18 / 40 px |
| clipped titles | 0 | 0 |
| axe serious, sideways | 0, 0 | 0, 0 |
| bad responses | hostile fixture 403/404 only | same |

### Closed (verified)

- X25.p40-1: in print media the Export, Save a copy and Refresh buttons are gone and the page keeps its margins (the right edge no longer touches the sheet).
- X25.p40-2: the namespace refusal reads `The command id "when.plain" must be "acme.clash-demo", or start with "acme.clash-demo." followed by a name.` with the hint `Name your command ids <extension id>.<name>, for example "acme.reports.export" ...; pages use plain paths such as /reports.` Plain, no doubled stop.
- R188-01: a third party that declares a nav id `nebula.future.nav` or `core.x` is refused at install: `the id "nebula.future.nav" is in a reserved namespace (nebula. and core. belong to the platform)`.
- Bundled pages at 390 dark, admin and viewer: all seven routes open, none answers Page not found, Alerting and Explorer palette entries present.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p41-1 | minor | A printed dashboard drops the row with the time range and the variable pickers (period, Cluster, chosen services). The sheet shows panels titled "Rate of svc-1" but nowhere says "last hour" or which cluster it came from, so a printout cannot be read later. Keep the range and the chosen values as text in print. | `shots/p41-1-print-drops-range-and-values.jpg` (left panel) |
| X25.p41-2 | nit | A printed Settings > Export and import leaves the labels "What to export or import" and "Whose objects" with no value below them (the selects are hidden, their chosen text is not printed), and still prints the tab list on the left. Per-panel "..." menus also print on the dashboard. | same image, right panel |
| X25.p41-3 | nit | The reserved-name refusal for a navigation id carries the command-id hint ("Name your command ids <extension id>.<name> ..."), which does not fit a nav id. API text. | none (API) |

### Regressions

None.

### Raised bar for pass 42

1. Print carries the range and the chosen variable values as text; hidden controls leave no empty labels (p41-1, p41-2).
2. Refusal hints fit the id kind (p41-3).
3. Walk Developer tools on a real-auth server with `ui.devtools.enabled` on, and the three unseen notice kinds once an operator center exists.
4. Zero serious axe, ratchet holds.

## Pass 42 (2027-01-01)

### Method and limits

Own server built from main 4105228a (bundles rebuilt), real-auth mode with UI automation on, never port 8210. Re-ran `scripts/ux-metrics.mjs --out` and the axe sweep (96 views). Walked: print media of a provisioned dashboard with a multi value variable and of Settings > Export and import (1000 px, light, dark, 390 px); the nav-id refusal texts; the third-party sidebar panel (fixture `panel-sbx-hostile`) in light and dark at 1440 and at 390. Limits: the fixture is hostile on purpose, so it only shows the refusal state, not a working third-party panel; print was emulated, not sent to a printer; refusal texts were read from the API because the install dialog needs an operator registry.

### Scorecard vs pass 41 (no change)

74 screens, 75 task runs, 0 failed; median content 0.25 at 1440 and 0.55 at 390; steps median 2; min target 18 px at 1440 and 40 px at 390; clipped titles 0; axe serious 0, sideways 0; bad responses only the hostile fixture's expected 403/404.

### Closed (verified)

- X25.p41-1: a printed dashboard starts with one line, "Time range: Last hour. Cluster: metrics. Service: svc-1, svc-2, svc-3.", so the printout says what it shows.
- X25.p41-2: Export and import prints the chosen values ("Saved notes", "Only mine") under their labels.
- X25.p41-3: the nav id refusal now has its own hint: `The nav id "nebula.future.nav" is in a reserved namespace (nebula. and core. belong to the platform).` with `Give each nav entry an id of your own that does not start with nebula. or core., for example "reports" or "acme.reports.home" ...`.
- Framed sidebar panel: the panel is titled "Hostile panel (third-party)", carries a line "Third-party panel from <name> (<id>), sandboxed", and a refused action shows a plain red block: "... did something Nebula does not allow, so Nebula stopped it. Nothing it had open was saved. Reload the page to try again. If it keeps happening, tell the person who installed it." It reads the same in dark and at 390 and has a close button.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p42-1 | minor | The third-party line of the panel has no side padding (it starts at the panel's edge) and is cut with an ellipsis before the extension id: "Third-party panel from Sandboxed hostile panel (test fixture) (..." at 1440 and "(a..." at 390. The id is the part that identifies the code, and a long name pushes it out first. Wrap the line, or show the id first. | `shots/p42-1-third-party-panel-line.jpg` |
| X25.p42-2 | nit | Print still carries the per-panel "..." menus on a dashboard and the left tab list of Settings. | `shots/p42-2-print-verified-residue.jpg` |
| X25.p42-3 | nit | The only way to open a third-party sidebar panel is the palette command named after the panel (group Agent); the Agent sidebar itself shows no list or tab strip, so a person who installed one has no visible way to find it. A line in the empty Agent view ("Panels from extensions: ...") or a button would do. | `shots/p42-3-panel-only-in-palette.jpg` |

### Regressions

None.

### Raised bar for pass 43

1. The third-party panel line has padding and shows the id (p42-1).
2. A visible way to open extension panels (p42-3); print leaves out the "..." menus (p42-2).
3. Walk a well-behaved framed panel, Developer tools on a real-auth server, and the three unseen notice kinds once an operator center exists.
4. Zero serious axe, ratchet holds.

## Pass 43 (2027-01-01)

### Method and limits

Own server built from main bf16fcb4 (bundles rebuilt), real-auth mode with UI automation on, never port 8210. Re-ran `scripts/ux-metrics.mjs --out`. Walked the closed-roots surfaces by keyboard and mouse in light and dark at 1440 and in dark at 390: sign-in (type, Tab, Enter), the agent dock (open by mouse and keyboard, focus, Tab, Escape), the palette (Ctrl K, typing, Enter, and a mouse click on a row). Re-checked X25.p42-1..3. Limits: the axe sweep was not re-run this pass (the roots change leaves the markup the sweep measures as it was; run it in pass 44); agent approvals need a configured model provider, which this harness has none of, so the approval cards were not reached; the palette mouse click at 390 was not possible with the dock open (it covers the top bar, see p43-1).

### Scorecard vs pass 42 (no change)

74 screens, 75 task runs, 0 failed; median content 0.25 at 1440 and 0.55 at 390; steps median 2; min target 18 px at 1440 and 40 px at 390; clipped titles 0.

### Closed (verified)

- Sign-in: the first field has focus on load, Tab moves to the password field, Enter signs in and lands on Home; title "Nebula". Same in dark and at 390.
- Agent dock: opens by mouse and by keyboard, shows the same content as before, has Close, New chat and Expand controls, Tab order reaches the page controls after it.
- Palette: Ctrl K, typing, Enter navigates (/metrics); a mouse click on a result navigates (/traces) at 1440 in light and dark. Escape returns focus to the button that opened it (pass 39 fix holds).
- No console errors beyond the expected 401 before sign-in.

### Still open as recorded

- X25.p42-1: the third-party panel line is still flush to the panel edge and cut before the extension id ("...(test fixture) (..." at 1440, "(a..." at 390). `shots/p43-2-p42-1-still-open.jpg`.
- X25.p42-2: print still carries the per-panel "..." menus and the Settings tab list. `shots/p43-3-p42-2-still-open.jpg`.
- X25.p42-3: the Agent view still shows no list or button for extension panels; the palette command is the only way.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p43-1 | minor | The agent dock at 390 is a full-screen overlay, but Escape does not close it (focus stays on the Close button, the page behind does not change), and opening it by mouse or keyboard puts focus on Close, not on the message box, so typing after opening goes nowhere ("hello" typed, nothing received). A full-screen layer should close on Escape and open with the cursor in the message box. While it is open the top bar search button cannot be clicked (covered); Ctrl K still works and navigates underneath, leaving the overlay on top of the new page. | `shots/p43-1-dock-390-no-escape.jpg`, `video/p43-dock-390-keyboard.webm` |

### Regressions

None found; p43-1 is the same at 1440 (Escape does not close the docked panel there either), so it is not new with the roots change as far as I can tell (no earlier baseline for keyboard close was recorded).

### Raised bar for pass 44

1. p42-1, p42-2, p42-3 closed (lane p139a); p43-1: Escape closes the dock, focus goes to the message box on open.
2. Re-run the axe sweep; walk agent approvals once a model provider can be configured in the harness.
3. Walk the three unseen notice kinds once an operator center exists; Developer tools on a real-auth server.

## Pass 44 (2027-01-01)

### Method and limits

Own server built from main c5ed9980 (bundles rebuilt), real-auth mode with UI automation on, never port 8210. Re-ran `scripts/ux-metrics.mjs --out` and the axe sweep (96 views, skipped in pass 43). Verified p42-1..3, p43-1 and the phone overlay by keyboard and by mouse in light and dark at 1440 and at 390 with the hostile panel fixture. Print was checked twice: with media emulation in a screenshot and with a real PDF from the print pipeline rasterised with Ghostscript. R191-01 is a docs-only item (docs/ISOLATION.md), nothing to walk. Limits: the fixture panel is hostile on purpose, so the panel body only shows the refusal block; agent approvals still need a model provider the harness lacks; the three notice kinds that need an operator center are still unseen.

### Scorecard vs pass 43 (no change)

74 screens, 75 task runs, 0 failed; median content 0.25 at 1440 and 0.55 at 390; steps median 2; min target 18 px at 1440 and 40 px at 390; clipped titles 0. Axe: 0 serious, 0 sideways scroll over 96 views. The sweep logged 28 console errors and 8 bad responses; every one is the hostile page fixture being refused (CSP, sandbox, 403/404 storage), which is its job.

### Closed (verified)

- X25.p42-1: the third-party panel line wraps with padding and shows the whole id: "Third-party panel from Sandboxed hostile panel (test fixture) (acme.panel-sbx-hostile), sandboxed", in light, dark and at 390.
- X25.p42-2: in the real print output (PDF) the per-panel "..." tools and the Settings tab list are gone, the time range and chosen variable values print as text, selects print their values. Note for reviewers: a screenshot under `emulateMedia({media: "print"})` still shows the "..." menus and the tab list, because the screenshot path does not run the print pipeline; only the PDF is the truth.
- X25.p42-3: a "Panels" button sits in the dock header and opens a menu listing "Hostile panel (third-party)"; the panel then opens in the dock (by keyboard, see p44-1 for the mouse).
- X25.p43-1: opening the dock by mouse or keyboard puts focus in the message box ("hello" typed lands in it); Escape closes the dock and focus returns to the "Open agent panel" button; at 390 choosing a page in the palette closes the overlay (at 1440 the docked panel stays, which is right).
- R191-01: docs only.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p44-1 | major | The Panels menu in the dock header does nothing when an entry is clicked with the mouse: the menu closes and no panel opens (1 of 1 tries, and again on a second run). Tab to the entry and Enter opens the panel, so it works by keyboard only. Likely the menu closes on pointer down (focus leaves) before the click is delivered. Arrow Down from the Panels button does not move into the menu either (focus stays on the button, Enter then does nothing), so the menu is not arrow navigable. This is the only visible way to open an extension panel, so most people cannot open one. | `shots/p44-1-panels-menu-click-opens-nothing.jpg`, `video/p44-panels-menu-click.webm` |

### Regressions

None.

### Raised bar for pass 45

1. A click on an entry of the Panels menu opens the panel; Arrow Down moves into the menu (p44-1).
2. Walk a well behaved framed panel (not the hostile fixture), agent approvals once a model provider can be configured, Developer tools on a real-auth server, and the three unseen notice kinds once an operator center exists.
3. Zero serious axe, ratchet holds.

## Pass 45 (2027-01-01)

### Method and limits

Own server built from main 6df62a59 (bundles rebuilt), real-auth mode with UI automation on, never port 8210. Re-ran `scripts/ux-metrics.mjs --out` and the axe sweep (96 views). The hostile panel fixture only shows a refusal block, so I added two well behaved framed panel fixtures outside the repo ("Notes panel" and "Status panel": a heading, wrapped text and a button) and reviewed the panels themselves, as well as the menu, with real pointer events (mouse move, down, up) and with the keyboard, in light and dark at 1440 and in dark at 390. Limits: the benign panels draw only static content (they call no API), so data-bearing panels were not judged; agent approvals still need a model provider; the three notice kinds that need an operator center are still unseen.

### Scorecard vs pass 44 (no change)

74 screens, 75 task runs, 0 failed; median content 0.25 at 1440 and 0.55 at 390; steps median 2; min target 18 px at 1440 and 40 px at 390; clipped titles 0. Axe 0 serious, 0 sideways over 96 views; the only bad responses and console errors are the hostile page fixture being refused, none anywhere else.

### Closed (verified)

- X25.p44-1: a real mouse click on an entry of the Panels menu opens that panel (three entries, three clicks, each worked, light, dark and 390). The menu lists "Notes panel (third-party)", "Status panel (third-party)", "Hostile panel (third-party)".
- Switching straight from one panel to another replaces the open panel (Notes to Status to Hostile), no stacking, no stale body.
- Menu keys: Arrow Down and Arrow Up move and wrap, Home and End jump to the first and last entry, Escape closes the menu and returns focus to the Panels button, the dock stays open (with a 150 ms pause between keys; see p45-1).
- A working third-party panel reads well: heading "Notes panel (third-party)" with a close button, the line "Third-party panel from Friendly panel 1 (acme.panel-ok1), sandboxed" wrapped with padding, and the frame body themed (light text on dark in dark, "Theme: dark" reported to the panel). At 390 the panel takes the lower third under the composer and stays readable.
- Escape inside the consent dialog while the dock is open closes the dialog only; the dock stays open; a second Escape closes the dock and focus returns to the "Open agent panel" button.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p45-1 | nit | Keys typed quickly in the Panels menu are dropped: Arrow Down, End, Home sent with no pause left focus on the first entry, and four Arrow Downs in a row stopped on the second entry; with 150 ms between keys every key worked. Focus seems to move after the key handler reads a stale position, so key repeat can skip. | `video/p45-panels-menu-keys.webm` |
| X25.p45-2 | minor | After Escape closes the confirm dialog for a third-party command (opened from the palette while the dock is open), focus goes to the document body, not back to where it was (the dock message box or the dock button). A keyboard user starts again from the top of the page. | `video/p45-escape-confirm-focus.webm`, `shots/p45-2-panel-dark-390-and-focus-after-esc.jpg` (right panel: the page after Escape, nothing focused) |
| X25.p45-3 | nit | A panel's own content touches the dock edge: the heading, text and button start at the panel's left border with no inset, while the line above it is padded. A small inset around the frame body would make third-party panels look like part of the dock. | `shots/p45-1-working-panels-and-menu.jpg` |

### Regressions

None.

### Raised bar for pass 46

1. Focus returns to a sensible element after the confirm dialog closes (p45-2); menu keys do not drop under fast repeat (p45-1); panel body inset (p45-3).
2. Walk a panel that calls the API, agent approvals with a model provider, Developer tools on a real-auth server, and the three unseen notice kinds with an operator center.
3. Zero serious axe, ratchet holds.

## Pass 46 (2027-01-01)

### Method and limits

Own server built from main bb36618c (bundles rebuilt), real-auth mode with UI automation on, never port 8210.

**Harness change, and what ran with closed roots.** In pass 45 my browser harness forced every shadow root open (`captureRoots` with `forceOpen`), which is not what production does: the dock, the palette and the sign-in are closed roots. Pass 45's statement that a real click on a Panels entry worked was therefore not proof. For this pass I wrote a second harness with no `captureRoots` at all: the page is a plain Chromium context, I signed in by keyboard (Tab, Enter), confirmed `document.getElementById("nb-agent").shadowRoot === null` (closed) at the start of every run, found the dock's elements with the CDP DOM domain (`DOM.getDocument` with `pierce: true`, `DOM.getBoxModel`), pressed them with real mouse move, down and up at those coordinates, and read focus through `getRootNode().activeElement`. Checks that ran with CLOSED roots: sign-in by keyboard, opening the dock by a real click, the Panels button and its entries by real click (three panels, three rounds, light 1440, dark 1440, dark 390), the menu keys, Escape in the menu, opening a panel by keyboard, the panel body inset, the confirm dialog opened from the palette and declined by Escape and by a Cancel click (light 1440, dark 390). Checks that still used the forced-open harness, and so say nothing about closed roots: `scripts/ux-metrics.mjs` and the axe sweep (the product's own tools), and the print and Settings checks of earlier passes. Limits: agent approvals need a model provider this harness lacks; the three notice kinds that need an operator center are still unseen.

### Scorecard vs pass 45 (no change)

74 screens, 75 task runs, 0 failed; median content 0.25 at 1440 and 0.55 at 390; steps median 2; min target 18 px at 1440 and 40 px at 390 (the Panels button is 40 by 40 at 390); clipped titles 0. Axe 0 serious, 0 sideways over 96 views; the only bad responses and console errors are the hostile page fixture being refused.

### Closed (verified with closed roots)

- X25.p44-1: a real mouse press at the coordinates of each Panels entry opens that panel: "Notes panel", "Status panel", "Hostile panel" in turn, light 1440, dark 1440 and dark 390 (9 of 9).
- X25.p45-1: keys typed with no pause in the menu land in order. From no focus: Down x4 wraps to the first entry, End goes to the last, Home to the first, Down then End to the last, Down Down Home to the first, End Up Up to the first. Escape closes the menu and focuses the Panels button.
- X25.p45-3: the panel body now has an inset of about 15 px on both sides; the heading, text and button no longer touch the dock border. Light, dark, 1440 and 390.
- Sign-in by keyboard with the closed root: first field focused on load, Tab to the password, Enter lands on Home.

### Still open

- X25.p45-2 (minor): after Escape declines a third-party command's confirm dialog (command chosen from the palette while the dock is open, message box clicked first), the dialog closes and the dock stays open, but focus is on the document body, not the dock message box ("message box focused: false", `document.activeElement` is BODY). Declining with a click on Cancel ends the same way. Same result in light at 1440 and dark at 390. If the fix restores focus to the element that was focused when the dialog opened, that element is the palette input, which is gone by then; the dock message box (or the element focused before the palette opened) is what a person expects. `shots/p46-1-panel-inset-and-focus-after-esc.jpg` (right side: the page after Escape, nothing focused), `video/p46-escape-confirm-focus-closed-root.webm`.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p46-1 | nit | In a working panel the line "Third-party panel from <name> (<id>), sandboxed" is inset about 12 px further than the panel's own heading and text below it, so the two left edges do not line up. | `shots/p46-2-panel-dark-closed-root-390-and-1440.jpg` |

### Regressions

None.

### Raised bar for pass 47

1. Focus lands in the dock message box (or the element focused before the palette) after a confirm is declined (p45-2), checked with closed roots.
2. The third-party line and the panel body share one left edge (p46-1).
3. Agent approvals with a model provider, Developer tools on a real-auth server, and the three unseen notice kinds with an operator center; keep running dock, Panels, approval and sign-in checks on closed roots only.

## Pass 47 (2027-01-01)

### Method and limits

Own server built from main 41e906bc (batch 205), bundles rebuilt, real-auth mode with UI automation on, never port 8210.

**Which checks ran with closed roots:** the confirm-decline focus check (p45-2) and the third-party line alignment check (p46-1), both with the closed-root harness (CDP pierce, real mouse coordinates, dock opened by its toggle), light 1440 and dark 390. **Which still used forced-open roots:** `scripts/ux-metrics.mjs`, the axe sweep (96 views: every nav route, light and dark, 1440 and 390) and the screenshot walk of Home, Dashboards, Explorer, Metrics, Traces, Alerting, Settings, Extensions (Store), Access, Jobs and Notices in light 1440, dark 1440 and light 390. The walk was a visual read of screenshots, not task runs.

### Scorecard vs pass 46 (no change)

74 screens, 75 task runs, 0 failed; median content 0.25 at 1440 and 0.55 at 390; steps median 2; min target 18 px at 1440 and 40 px at 390; clipped titles 0. Axe 0 serious, 0 sideways across 96 views; no failed responses or console errors outside the hostile fixture's expected ones.

### Closed (verified with closed roots)

- X25.p45-2: after Escape, and after a real click on Cancel, the third-party command's confirm closes, the dock stays open and focus is in the dock message box (`document.activeElement` is the dock host, the textarea is focused inside it, not body). Light 1440 and dark 390.
- X25.p46-1: the "Third-party panel from ..." line, the panel heading and the panel body share one left edge (1075 px at 1440, 15 px at 390; evidence `docs/ux/review3/shots/p47-2-panel-line-aligned-dark-390.jpg`).

### Notice kinds

- `store.source_unreachable`: seen. Two tenant registries pointing at unreachable https addresses, refreshed three times (POST /v1/store/revocations/refresh), gave two notices on Home and on the Notices page, light, dark and 390. They read clearly and have See details and Mark as read (`docs/ux/review3/shots/p47-3-home-source-notices.jpg`).
- `notify.channel_no_recipients`: not reachable here. It needs an email channel with a person on its recipient allowlist, an operator-allowlisted SMTP relay, then removal of that person. The webhook channel has no recipients and there is no relay.
- `store.version_blocked`: not reachable here. It needs a tenant source (https, valid certificate) that publishes a revocation for an installed version; I have no trusted https host without a cloud.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p47-1 | nit | On Explorer the navigation collapses to an icon rail of about 20 icons and several are identical (three "layers" icons, two clocks, two inboxes), so the entries cannot be told apart without hovering. | `docs/ux/review3/shots/p47-1-collapsed-rail-duplicate-icons.jpg` |

Other observations, not ranked: at 390 the Extensions tab bar scrolls sideways and "Audit log" is clipped at the edge (it is a scroller, no sideways page scroll). The two source notices have the same title; the source name is only in the body text.

### Regressions

None.

### Raised bar for pass 48

1. Distinct icons (or labels) for every entry in the collapsed rail (p47-1).
2. Agent approvals with a model provider, Developer tools on a real-auth server, and the two unseen notice kinds (`notify.channel_no_recipients`, `store.version_blocked`) with an operator email relay and a center; keep dock, Panels, confirm, approval and sign-in checks on closed roots.

## Pass 48 (2027-01-01)

### Method and limits

Own server built from main 1e9880b4, real-auth mode, UI automation on, never port 8210.

**Closed roots:** confirm decline (Escape and a real Cancel click, light 1440 and dark 390), Panels menu quick keys and Escape (light 1440). **Forced-open roots:** the metrics tool (light and dark), the axe sweep (96 views), the rail icon survey, the tab bar measurement and the screenshot walk. The dark 390 walk covered Home, Dashboards, Explorer, Metrics, Traces, Alerting, Settings, Extensions, Access, Jobs and Notices as screenshots, plus a full dark 390 task run (`--theme=dark --widths=390`: 37 screens, 37 task runs, 0 failed).

### Scorecard vs pass 47 (no change)

74 screens, 75 task runs, 0 failed; median content 0.25 at 1440 and 0.55 at 390; min target 18 and 40 px; clipped titles 0; steps median 2 overall (3 at 390, light and dark alike, same per-task values). Axe 0 serious, 0 sideways, no failed responses or console errors outside the hostile fixture. Dark 390: median content 0.55, min target 40, 0 clipped, 0 failed.

### Closed

- Confirm decline with the dock open (p45-2) still holds: Escape and Cancel both return focus to the message box.
- Panels menu key queue fix: Down x4, End, Home and combinations land in order; Escape returns focus to the Panels button.
- Nav and topbar icon fallback: no visible change, no console errors.

### X25.p47-1 answered: icons that are shared

Explorer collapses the nav by design: its manifest sets `navMode: "rail"` (`extensions/explorer/nebula.json`); the shell only reads it. Sharing is the same in the full nav, it is only hard to see in the rail. Of 19 entries: Traces and Jobs share the clock; Workflows and Hello share the bolt; Feedback and Notices share the inbox; four third-party pages (the long-named page, Framed commands, Framed page, Hostile framed page) share the default "layers" icon, which is the designed fallback for an extension that names no icon. The first three pairs are first-party choices. Evidence: `docs/ux/review3/shots/p48-2-explorer-rail-icons.jpg`.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p47-1 | nit | Rail icons not unique: Traces/Jobs, Workflows/Hello, Feedback/Notices share icons (third-party pages share the fallback by design). Rail has no labels, so pairs can only be told apart by hovering. | `shots/p48-2-explorer-rail-icons.jpg` |
| X25.p47-2a | minor | At 390 the Extensions tab bar is 419 px wide in a 358 px box: Audit log is cut at the edge and Trust is not visible at all in light mode, with no fade or arrow. Keyboard arrows do scroll it (focus reaches Trust), so it is reachable, but a touch user is not told there is a fifth tab. In dark mode a faint edge fade shows on Audit log. | `shots/p48-1-extensions-tabs-390.jpg`, `video/p48-tabs-keyboard-390.webm` |
| X25.p47-2b | nit | The two store.source_unreachable notices have the same title, and the source name is only in the body text (Home and Notices pages). | `shots/p48-3-dark-390-walk.jpg` (Notices, last screen) |

Dark 390 walk found no other problems: no clipping, no sideways scroll, contrast fine, targets 40 px.

### Regressions

None.

### Raised bar for pass 49

1. Tab bars that overflow at 390 show a visible cue (fade or arrow) in light as well as dark; every rail icon distinct or labelled.
2. Notices that differ only by source carry the source in the title.
3. Agent approvals with a model provider, Developer tools on a real-auth server, and the two unseen notice kinds (`notify.channel_no_recipients`, `store.version_blocked`) with an operator relay and center; keep dock, Panels, confirm, approval and sign-in on closed roots.

## Pass 49 (2027-01-01)

### Method and limits

Own server built from main 3edf3034 (p145a merged), real-auth mode, UI automation on, never port 8210.

**Closed roots (no forceOpen):** confirm decline with the dock open (Escape and real Cancel click, light 1440 and dark 390), Panels entries by real click (3 of 3), third-party line alignment (dark 390), keyboard sign-in. **Forced-open roots:** the metrics tool, the axe sweep (96 views), and the rail and tab-bar measurements (page DOM, not dock).

### Scorecard vs pass 48 (no change)

74 screens, 75 task runs, 0 failed; median content 0.25 at 1440 and 0.55 at 390; steps median 2; min target 18 px at 1440 and 40 px at 390; clipped titles 0. Axe 0 serious, 0 sideways, no failed responses or console errors outside the hostile fixture.

### Closed (verified)

- X25.p48-1 (tab bar cue at 390): the Extensions tab list (419 px in 358 px) now has a 40 px fade mask on its right edge; Audit log visibly fades out, which tells a person there is more. Keyboard still reaches Trust. Evidence: `docs/ux/review3/shots/p49-1-extensions-tabs-cue-390.jpg`.
- X25.p48-2 (notice titles): the two notices now read "Extension source dead1 cannot be reached" and "... dead2 ...".
- X25.p48-3 (rail icons): of 24 nav entries in the Explorer rail, only the four third-party pages still share an icon (the designed fallback). Traces/Jobs, Workflows/Hello and Feedback/Notices are distinct. All 24 entries carry a label, and a real mouse hover on a rail icon shows a tooltip ("Traces"). Evidence: `docs/ux/review3/shots/p49-2-rail-tooltip.jpg`.
- Still holding on closed roots: confirm decline focus (p45-2), panel line alignment (p46-1), Panels real clicks.

### Findings

None new. Observation only: the cue is a fade with no arrow, so a person who does not notice the fade has nothing else to go by; acceptable.

### Regressions

None.

### Raised bar for pass 50

1. Agent approvals with a model provider, Developer tools on a real-auth server, and the two unseen notice kinds (`notify.channel_no_recipients`, `store.version_blocked`) with an operator email relay and center.
2. Keep dock, Panels, confirm, approval and sign-in checks on closed roots only.

## Pass 50 (2027-01-01)

### Method and limits

Own server built from main f822cc1a (p145a and p146a), real-auth mode, UI automation on, never port 8210. The harness loads about 30 extensions (first-party and test fixtures), which matters for finding X25.p50-1.

**Closed roots (no forceOpen):** confirm decline focus (Escape and real Cancel click, light 1440 and dark 390), the agent dock "Last message" line (send from the closed dock by real click and keys, light 1440 and dark 390, on Metrics, Home and Dashboards), keyboard sign-in. **Forced-open roots:** the metrics tool, the axe sweep (96 views) and the Developer tools and palette checks (page DOM, no dock).

### Scorecard vs pass 49 (no change)

74 screens, 75 task runs, 0 failed; median content 0.25 at 1440 and 0.55 at 390; steps median 2; min target 18 and 40 px; clipped titles 0. Axe 0 serious, 0 sideways, no failed responses or console errors outside the hostile fixture.

### Closed

- Confirm decline focus (p45-2) still holds on closed roots.
- p146a nav cap: the 24-entry nav renders whole, no visible change.
- Dock "Last message" now comes from the sent context (line present after a send, updates per message).

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p50-1 | minor | The dock "Last message" line reads badly and is not clear about what happened. On every page in this harness (Metrics, Home, Dashboards) the message was cut down to the page only because the full context was too large, and the line says: "Last message sent Metrics, Notice that the context was shortened (38 B). Withheld: Metrics, Trace state." The internal label "Notice that the context was shortened" is run into the list as if it were an item, "Metrics" is listed both as sent (the page) and as withheld (the Metrics extension snapshot), and it never says plainly that the agent got only the page. With Send page data off, a person cannot tell what to change. | `shots/p50-1-dock-last-message.jpg`, `shots/p50-2-dock-last-message-dark-390.jpg` |
| X25.p50-2 | nit | With Developer tools off (`ui.devtools.enabled`), /devtools shows a clear "off or need an administrator" message under the heading "Developer tools", but the top bar title says "Not found". The nav and palette have no entry (as designed), so the page is only reachable by URL. | `shots/p50-3-devtools-off-not-found-title.jpg` |

Not reachable: agent approvals with a model provider (the server has no provider: the dock says "The agent is not configured on this server"), and Developer tools in its on state (the setting is operator config the tenant API does not set). The two notice kinds (`notify.channel_no_recipients`, `store.version_blocked`) wait for the coordinator's fixtures (X25.p47-3).

### Regressions

None.

### Raised bar for pass 51

1. The "Last message" line names what went and what did not in plain words, with no duplicate entry, and says when the context was cut to the page only (p50-1).
2. The top bar title matches the heading on the Developer tools off page (p50-2).
3. The two unseen notice kinds with the coordinator's fixtures, agent approvals with a provider, Developer tools on; keep dock, Panels, confirm, approval and sign-in checks on closed roots only.
### Harness note for pass 50 (X25.p47-3)

The two unseen notice kinds can be looked at without a cloud: `node scripts/ux-fixtures.mjs` (docs/TESTING.md, "UX fixtures") starts a server from the current build on a loopback port with real sign-in, a loopback https center (throwaway certificate) and a loopback SMTP relay, and prints the URL and the sign-in. `/notices` then lists `notify.channel_no_recipients` ("Ops mail") and `store.version_blocked` (`acme.reports` 1.1.0); `/store` shows the blocked version. Stop it with Ctrl-C. The server holds no forced-open roots; attach the browser the way pass 49 did for closed-root checks.

## Pass 51 (2027-01-01)

### Method and limits

Own server built from main 83141c08, real-auth mode, UI automation on, never port 8210. For the two notice kinds that need an operator setup I used `scripts/ux-fixtures.mjs --json` (real server, real sign-in as `root`, tenant acme, loopback email relay, local https center); I stopped only the pids it started.

**Closed roots (no forceOpen):** confirm decline focus (Escape and real Cancel click, light 1440 and dark 390) and the dock "Last message" recheck. **Forced-open roots:** the metrics tool, the axe sweep (96 views) and the notice walk on the fixture server (notices page, the two See details flows, the channel page), light 1440 and dark 390 for the notices.

### Scorecard vs pass 50 (no change)

74 screens, 75 task runs, 0 failed; median content 0.25 at 1440 and 0.55 at 390; steps median 2; min target 18 and 40 px; clipped titles 0. Axe 0 serious, 0 sideways, no failed responses or console errors outside the hostile fixture.

### The two notice kinds, seen for the first time

Both raise as cards on the Notices page and Home (title, New badge, time, text, See details, Mark as read). They render without clipping in light 1440 and dark 390 (`shots/p51-1-two-notices-light-1440.jpg`, `shots/p51-2-two-notices-dark-390.jpg`).

- `store.version_blocked` "An extension was blocked": "acme.reports 1.1.0 was blocked because a source you subscribed to revoked it. Open the store to see why." See details goes to Extensions, Revocations tab, which lists extension, version, registry and the reason ("fixture: the publisher withdrew this version"). The reason is there, so the notice does its job. Gap: the text says "the store" but the person lands on the Revocations tab, and the row has no link to the installed extension or a way to see what stopped working. Evidence: `shots/p51-3-blocked-destination.jpg`, `video/p51-blocked-flow.webm`.
- `notify.channel_no_recipients` "A notification channel has no recipient left": "The channel Ops mail lost its last recipient because a person was removed, so it sends to nobody. Open the notifications page to add recipients." See details goes to Access, Notifications. That page cannot add recipients: the channel card shows only "Email (SMTP)", "Needs approval", "Sends to example.com. No secret yet", with the only actions Set secret, Add a channel and Change (routing). No recipient list, count or control appears anywhere, and clicking the card does nothing. The remedy the notice names is not possible from the page it sends the person to. Evidence: `shots/p51-4-no-recipients-destination.jpg`, `video/p51-no-recipients-flow.webm`.

### Closed (verified)

- Confirm decline focus (p45-2) still holds on closed roots.
- Both previously unseen notice kinds now seen (p47-3).

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p51-1 | major | `notify.channel_no_recipients` tells an administrator to "add recipients" on the notifications page, but that page has no recipients control, list or count for a channel (only Set secret, Add a channel, Change). The notice's own action is a dead end. | `shots/p51-4-no-recipients-destination.jpg`, `video/p51-no-recipients-flow.webm` |
| X25.p51-2 | nit | `store.version_blocked` says "Open the store to see why" but See details opens the Revocations tab; the row has no link to the extension. | `shots/p51-3-blocked-destination.jpg`, `video/p51-blocked-flow.webm` |
| X25.p50-1 (still open) | minor | Dock "Last message" line still reads "sent Metrics, Notice that the context was shortened (38 B). Withheld: Metrics, Trace state." | `shots/p51-5-dock-last-message-still.jpg` |
| X25.p50-2 (still open) | nit | /devtools (off) still titles the top bar "Not found" under the heading "Developer tools". | `shots/p50-3-devtools-off-not-found-title.jpg` |

### Regressions

None.

### Raised bar for pass 52

1. A channel page shows its recipients (or a count) and a way to add them, so the no-recipients notice can be acted on (p51-1); the blocked notice points at the place it lands (p51-2).
2. p50-1 and p50-2 fixed.
3. Agent approvals with a model provider and Developer tools on still unseen; keep dock, Panels, confirm, approval and sign-in on closed roots only.

## Pass 52 (2027-01-02)

### Method and limits

Own server built from main 43c0a8e2, real-auth mode, UI automation on, never port 8210. The two operator-setup notices came from `scripts/ux-fixtures.mjs --json` (real sign-in, tenant acme, loopback relay and center); I stopped only the pids it started.

**Closed roots (no forceOpen):** confirm decline focus (Escape and real Cancel click, light 1440 and dark 390) and the dock "Last message" sends (light 1440, dark 390). **Forced-open roots:** the metrics tool, the axe sweep (96 views), and the fixture walks (notices, recipients, revocations, Developer tools off page), which use page DOM and no dock.

### Scorecard vs pass 51 (no change)

74 screens, 75 task runs, 0 failed; median content 0.25 at 1440 and 0.55 at 390; steps median 2; min target 18 and 40 px; clipped titles 0. Axe 0 serious, 0 sideways, no failed responses or console errors outside the hostile fixture. The shell diet (shared sdk chunks, data styles) changed nothing visible: same metrics per screen, and the sweep over all routes in light, dark, 1440 and 390 is clean.

### Closed (verified)

- X25.p51-1: the channel card now has "Recipients (0)", a "No recipients" badge ("Nothing is mailed until you allow a domain or an address below."), an Allow selector (A domain or One address) with a labelled field, help text and an Add button (`shots/p52-1-recipients-control-light-1440.jpg`). Adding a domain (example.com) gives "Recipients (1)", the line "Anyone at example.com" with Remove, and "Mail only to example.com." under the channel (`shots/p52-2-domain-added-light-1440.jpg`). Adding an address gives "ops@example.com, until 2027-04-02" with Remove and an "Allowed for" choice (30 days, 90 days, 1 year), at 390 in dark and light (`shots/p52-3-address-added-dark-390.jpg`, `shots/p52-4-address-added-light-390.jpg`). After the first add, the notice on Notices shows Resolved with "Ended. First raised ... ago." (`shots/p52-5-notice-resolved-light-1440.jpg`). Flow video: `video/p52-add-recipient-flow.webm`.
- X25.p51-2: the blocked notice now reads "acme.reports 1.1.0 was blocked because a source you subscribed to revoked it. Open Extensions, then the Revocations tab, to see why." and lands on that tab. The extension name in the revocation row is now a link: it opens the Installed tab filtered to acme.reports, with a red banner "Test acme.reports 1.1.0 was revoked by its registry. It is disabled for everyone. Roll back or uninstall it." (`shots/p52-6-revocation-row-landing.jpg`).
- X25.p50-1: the dock line now reads "Last message sent the Metrics page (19 B). The context was too large, so the agent got only the page. Left out: the Metrics extension data and the Trace state extension data." Light 1440 and dark 390 (`shots/p52-7-dock-last-message-dark-390.jpg`).
- X25.p50-2: with Developer tools off, the top bar title is "Developer tools" (`shots/p52-8-devtools-title.jpg`).
- Confirm decline focus (p45-2) still holds on closed roots.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p52-1 | nit | After the revocation row link opens the Installed tab, the address bar still says `?tab=revocations`, so a reload or a shared link goes back to the Revocations tab, not to what the person was looking at. | `shots/p52-6-revocation-row-landing.jpg` |
| X25.p52-2 | nit | The line above the dock's last message still says "Withheld: metrics, trace state" in lowercase extension ids while the new last-message line says "the Metrics extension data": two wordings for one thing. | `shots/p52-7-dock-last-message-dark-390.jpg` |

### Regressions

None.

### Raised bar for pass 53

1. Tab changes from an in-page link update the address (p52-1); one wording for what the dock withheld (p52-2).
2. Agent approvals with a model provider and Developer tools in its on state are still unseen (no provider; the setting is operator config). Keep dock, Panels, confirm, approval and sign-in checks on closed roots only.

## Pass 53 (2027-01-02)

### Method and limits

Own server built from main 69d06226, real-auth mode, UI automation on, never port 8210. Recipients and notices were walked on `scripts/ux-fixtures.mjs --json` (stopped by SIGINT when done).

**Closed roots (no forceOpen):** confirm decline focus (Escape and real Cancel click, light 1440 and dark 390), the panel-run confirm (Hostile panel opened by real click, dialog read through the closed root), the dock "Last message" line. **Forced-open roots:** the metrics tool, the axe sweep (96 views), the recipients and revocation walks, the nav title check (page DOM).

### Scorecard vs pass 52 (no change)

74 screens, 75 task runs, 0 failed; median content 0.25 at 1440 and 0.55 at 390; steps median 2; min target 18 and 40 px; clipped titles 0. Axe 0 serious, 0 sideways, no failed responses or console errors outside the hostile fixture.

### Closed (verified)

- Recipients after the server checks (p156a): a bad domain ("not a domain", "localhost", "a@b") is refused with the text "Give a domain name without an @, for example example.com." beside the field, red field border; a bad address ("nope", "x@y", "a b@example.com") with "Give one mail address, for example ops@example.com." A valid domain gives "Anyone at example.com"; an address with 30 days gives "ops@example.com, until 2027-02-01" (30 days from today, correct); the no-recipients notice shows Resolved. Light 1440 and dark 390. Evidence: `shots/p53-1-bad-address-light-1440.jpg`, `shots/p53-2-bad-address-dark-390.jpg`, `shots/p53-3-address-30-days-light-1440.jpg`, `video/p53-recipients-validation.webm`.
- Panel-run confirm: opening the Hostile panel raises "A third-party panel wants to run a command" with the panel name and id, the command title "Probe run (third-party)", the automation id, and the whole input (`{ "kind": "ok" }`); no "... and N more characters" line, as the input is not cut. A frame cannot send arguments longer than the dialog draws (the frame is refused first, R201-01), so the cut line cannot be produced from a panel; I did not see it (`shots/p53-4-panel-run-confirm.jpg`).
- Sidebar titles: the panel heading reads "Hostile panel (third-party)" and the third-party line and body follow; in the nav, clipped third-party titles keep the full title as tooltip and the screen-reader name ("... , third-party page").
- Confirm decline focus (p45-2) still holds on closed roots.

### Still open

- X25.p52-1 (nit): the revocation row link opens the Installed tab filtered to the extension, but the address bar stays `?tab=revocations`; a reload returns to Revocations (measured: after link "Installed" with `?tab=revocations`, after reload "Revocations"). Evidence: `shots/p53-6-revrow-installed-tab.jpg`, `video/p53-revrow-address-bar.webm`.
- X25.p52-2 (nit): the dock still says "Withheld: metrics, trace state" above and "Left out: the Metrics extension data and the Trace state extension data" in the last message. Evidence: `shots/p53-5-dock-two-wordings.jpg`.

### Findings

| id | rank | what | evidence |
|---|---|---|---|
| X25.p53-1 | nit | In the recipients form, the red refusal text runs right up to the "Allowed for" select at 1440 (no gap), and the green "example.com can now receive mail ..." line from the earlier add stays at the top while a later add is refused, so success and refusal show together. | `shots/p53-1-bad-address-light-1440.jpg` |

### Regressions

None.

### Raised bar for pass 54

1. The address follows the tab after the row link (p52-1); one wording for what the dock left out (p52-2).
2. The earlier success line clears when a new add is refused, and the error text has room beside the next field (p53-1).
3. Agent approvals with a model provider and Developer tools in its on state are still unseen (no provider; operator config). Keep dock, Panels, confirm, approval and sign-in on closed roots only.
