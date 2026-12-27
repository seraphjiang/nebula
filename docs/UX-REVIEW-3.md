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
