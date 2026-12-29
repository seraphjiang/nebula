// Bundle size budgets (gzip) for the sample extensions. Numbers are printed so CI logs and reports show them.
import { test, after } from "node:test";
import { mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { join } from "node:path";
import assert from "node:assert/strict";
import { buildExt } from "../../scripts/build.mjs";

// X23 (shared kit): preact and @nebula/ui are served once by the shell (dist/shell/kit-*.js, content hashed, immutable) and reached through the
// import map, so an extension bundle holds only its own code plus the kit's embedded stylesheet-free glue. Before X23 every extension carried its own
// copy of preact and the kit parts it used (about 25 KB gzip each, and every kit change raised nine budgets); the old budgets were
// explore 26.6, dashboards 38.4, search 26.8, explorer 41.6, metrics 45.2, trace 42.2, datasources 32.9, devtools 27.5, sample-data 30.4 KB JS gzip.
// Budgets are gzip bytes of index.js (level 6, as buildExt reports) and index.css, about 3% above the measured size so a kit change no longer touches them.
// A kit change is budgeted once, in tests/views/size.test.mjs (the shell's kit-*.js files). `--bundle-kit` builds are not budgeted here.
// X23 + X21.9 merge: the extensions lane's plain-language errors (humanError, Details, FriendlyError), row menus and mobile waterfall add 0.4 to 1 KB JS gzip per extension; budgets re-set about 3% above measured.
const BUDGET = {
  // measured after X23: explore 8.4 KB JS / 1.7 KB CSS, dashboards 13.2 / 2.4, search 4.8 / 2.2, explorer 16.1 / 3.2, metrics 13.6 / 2.6,
  // trace 18.2 / 3.2, datasources 9.0 / 2.3, devtools 10.9 / 2.0, sample-data 7.5 / 2.4 (JS gzip / CSS gzip)
  "extensions/explore": { js: 9400, css: 2200 },
  // X28.6 Dashboards v2: panel model and v1 mapper, variables, templates point, panel editor (type picker, options form from the schema, query field, live preview),
  // viz adapter and fallback. Measured 22.9 KB JS (22,896 B) / 3.2 KB CSS (3,206 B) gzip, was about 13.2 / 2.7 before. Budget about 3% above. Shrinks again when the adapter becomes lane 2's VizHost.
  // X28.7: the Templates gallery (preview thumbnail, readiness, reason and action), the operator provisioning effect and the text panel without queries: js 19,546 B gzip measured (budget unchanged, there is room),
  // css 3,299 B (about +0.1 KB for .db-tpl-prev and .db-tpl-act) against the old 3,300 budget, raised to 3,400.
  // X36.5a: the Share dialog (who has access, general access, add a person or group) and the access state on the page: js 22,351 B gzip measured (budget unchanged),
  // css 3,605 B (+0.3 KB for the .sh-* rules) against 3,500, raised to 3,700. Not on the homepage critical path (loaded on /dashboards only).
  // X25.48/X25.57: the panel body fills its frame, and edit mode on a phone wraps the panel title (a few rules): css 3,913 B against 3,700, raised to 3,950; X25.56 (Share rows wrap, readable disabled Add, error row): 3,970 B, raised to 4,100.
  // X25.47 + X25.55..57 merged: lane C templates dialog on top of lane A panel tools, editor and Share changes: js 23,654 B gzip measured, budget 23,600 -> 23,800.
  "extensions/dashboards": { js: 24_900 /* X25.p15-9 (plain.ts drops an empty field from a rejected query): js 24,812 B gzip measured */, css: 5000 }, /* X25.85: phone edit-mode rules (hidden keyboard hint, grip and buttons on one row): css 4,953 B gzip measured against 4,800, raised to 5,000 (the two new rules); budget about 1% above */ /* X25.73/X25.74/X25.76 (UX pass 8): list header wrap rules and the Share people hint: js 24,706 B and css 4,770 B gzip measured, raised 24,650 -> 24,800 and 4,700 -> 4,800 */ /* X25.60: the phone header rules (actions on the title row, 40 px More menu) css 4,617 B measured against 4,600, raised to 4,700 */ /* pass 7 X25.64/X25.65: text fade and 24 px hit areas, css 4,446 B measured against 4,300 */ // X39 merge with lane A and C: js 23,654 B gzip on main plus evenTiles, the token reads and the stat-tile predicate = 23,928 B measured, raised 23,800 -> 24,650 (about 3% above); // X39 (density tokens for panel chrome and the grid, evenTiles): css 4166 B gzip measured against 4100, raised to 4300
  "extensions/search": { js: 6800, css: 2900 }, // X25.11: browse-all list and tips panel
  // X24.2 Explorer redesign: plain search compiler and assist, events list, pills, saved menu, prefs. Measured 25.0 KB JS / 4.6 KB CSS gzip (was 16.1 / 3.2); budget about 3% above.
  // X24.3: the scope pieces Explorer, Metrics and Traces share (extensions/_shared/scope.css and src/scope*.ts) add about 0.15 KB CSS gzip to the Explorer (css 4.83, js unchanged).
  // R34: +0.3 KB gzip for source validation, SQL quoting refusal and the open-quote hint
  // X25.12: Related strip, Back trail (shared journey.ts, journey-strip.tsx, journey.css), Related links on each row, metric-name lookup and the Metrics builder for the pivot link: +2.3 KB JS / +0.2 KB CSS gzip
  // X25.27: phone targets (40 px rules for the row links, Related chips, query bar buttons, field list; shared scope.css and journey.css): explorer css 5.25 to 5.5 KB gzip measured (5507 B), js unchanged except plural() (28.8 KB)
  // X25.dr-1 raise: the coverage line (shown of total, first and last match, oldest first) and the explicit newest/oldest sort of a plain search +0.25 KB gzip: measured 31,056 B JS, budget 30,800 -> 31,150.
  // X25.dr-7/dr-8 raise: oldest first for any row-keeping PPL and the free-text hint of an empty result +35 B gzip: measured 31,185 B JS, budget 31,150 -> 31,300.
  "extensions/explorer": { js: 31_500 /* X25.p13-4 (dominantService, one cap sentence, range end): js 31,324 B gzip measured */, css: 6_850 /* X25.92 P10-08: the page name row of the scope bar on a phone (shared scope.css): css 6,775 B gzip measured against 6,750 */ }, // X39 (compact log rows as a fixed column grid, field chips, arrow keys, detail markup that axe accepts, histogram height token): js 30178 B and css 6530 B gzip measured against 29950 / 5800, raised to 30800 / 6750 (about 3% above). // X30.2 (contextual Help link, shared help-link.tsx/css): js 28853 to 29090 B, css 5507 to 5619 B gzip measured; budgets about 3% above // R37-05: journey.ts safeHref/describeHref and the destination in the back chip (shared by the three data pages),
  // X24.3 Metrics: query builder (compile and parse back, templates, filter pills, group by), shared range with auto-widen, remembered builder, banner. Measured 20.6 KB JS / 3.4 KB CSS gzip (was 13.6 / 2.6 before X24.3 with a 14.8 / 2.9 budget).
  // X25.12: Related strip and Back trail (+0.1 KB JS / +0.1 KB CSS gzip)
  // X25.27: phone target rules: metrics css 3.70 to 3.75 KB gzip measured (3747 B)
  // X25.dr-2 raise: the shared "changes around this time" strip (changes.ts, changes-strip.tsx, changes.css) +1.6 KB JS and +0.14 KB CSS gzip: measured 24,718 B JS and 4,583 B CSS, budgets 23,100 -> 24,850 and 4,450 -> 4,700.
  // X25.dr-5 raise: the strip always says something (none, no source, failed, other services) +0.55 KB gzip: measured 25,283 B JS, budget 24,850 -> 25,400.
  "extensions/metrics": { js: 25_900 /* X25.p15-9 (the same plain.ts change): js 25,817 B gzip measured */, /* X25.p13-3: the shared Changes strip says what it covers, has a service picker and a phone toggle (js 25,723 B, css 4,903 B gzip measured) */  /* pass 7 X25.66 phone fold (usePhoneFold) and its summary row: js 22,871 B measured against 22,600; css 4,363 B measured (24 px hit areas, fold row) against 4,250, raised to 4,450 */ css: 5_000 }, // X39 (density tokens on the query card and builder): css 4115 B gzip measured against 3980, raised to 4250; js 22517 B unchanged. // X30.2 (Help link): js 21669 to 21925 B, css 3747 to 3862 B gzip measured // R37-05, as explorer,
  // X24.3 Traces: first-open list, filter bar, shared range with auto-widen, banner, duration units. Measured 21.0 KB JS / 3.8 KB CSS gzip (was 18.2 / 3.2).
  // X25.12: Related strip, Back trail, folded filters, metric-name lookup and the Metrics builder for the pivot link: +2.6 KB JS / +0.1 KB CSS gzip
  // X25.27 to X25.29: phone list grid, stacked waterfall (names above bars, name cut, 46 px rows), plural() and clip(): trace js 24.4 to 24.53 KB (24528 B) and css 4.5 to about 5.2 KB gzip measured (5175 B by gzip -c)
  // X25.dr-2 raise: the same strip on the Traces page: measured 27,744 B JS and 6,088 B CSS, budgets 26,150 -> 27,900 and 5,950 -> 6,200.
  // X25.dr-5 raise: the same: measured 28,340 B JS, budget 27,900 -> 28,450.
  "extensions/trace": { js: 28_850, /* X25.p13-3: the shared Changes strip says what it covers, has a service picker and a phone toggle (js 28,726 B, css 6,394 B gzip measured) */  /* pass 7 X25.66 phone fold: js 25,867 B measured against 25,550; css 5,876 B measured against 5,800, raised to 5,950 */ css: 6_500 }, // X39 (density tokens on the filter bar, tables, uniform summary tiles): css 5616 B gzip measured against 5450, raised to 5800; js 25492 B unchanged. // X30.2 (Help link on the search bar and the trace page): js 24528 to 24778 B, css 5154 to 5292 B gzip measured // X25.20 (summary strip and services panel: js 24.3, css 4.4 KB gzip measured) on top of R37-05, as explorer,
  "extensions/datasources": { js: 11700, css: 3500 }, // X25.46 Help link: js 11537 B, css 3337 B gzip measured; // X25.7 type tiles and Save and test (+0.4 KB) and X25.11 summary strip and types panel (re-measured on merge)
  "extensions/devtools": { js: 11300, css: 2500 },
  // X28.7: the three dashboard templates (JSON under extensions/sample-data/templates, bundled so they work offline and are served with the extension), their validator and binder (web/src/templates.ts)
  // and the point contribution: sample-data js 8.5 KB (about 8.4 to 8.7 before) to 11,420 B gzip measured (+ about 2.9 KB, most of it the template JSON), css 2,514 B (go-dashboards button, no new rules). Budget about 3% above.
  // X40: four more templates (host USE, Kubernetes, runtime, database client; about 5.3 KB gzip of bundled JSON, mostly PromQL text and panel descriptions with the OTel names) and a longer RED: 16,729 B measured. Budget about 3% above.
  "extensions/sample-data": { js: 17_900, css: 2900 }, // X40 templates: js 17,358 B gzip measured on main (98c257d) already over its 17,250 budget before this merge (not caused by X39); raised to 17,900 (about 3% above)
  // M9.6 Migration (nebula.migrate): list, five step wizard, query and dashboard tools, thirteen commands; kit shared via import map.
  // X25.21 (lane F): source and importer tiles, startFrom/startImporter, default target: 13,084 B JS and 3,075 B CSS gzip measured, budgets 13,000 to 13,400 and 3,000 to 3,200
  "extensions/migrate": { js: 13_900, css: 3_400 }, // X30.2 (Help link on the list and the wizard): js 13229 to 13490 B, css 3168 to 3311 B gzip measured
  // X26.1 Feedback (nebula.feedback): compose dialog with preview and blur boxes, page details list, admin inbox with detail, 20 commands, two agent tools. Measured 13.2 KB JS / 2.8 KB CSS gzip; X25.19 (chips, inbox preview, collapsed page details) raised it to 13.7 KB JS / 3.2 KB CSS, budget about 3% above.
  "extensions/feedback": { js: 14_800, css: 3_700 }, // X25.46 Help link in both headers: css 3536 B gzip measured (js 14358 B, fits the old budget, raised for headroom); // R40-02 (status select commits on blur or Enter, Undo): JS measured 14112 B gzip, budget was 14100, now about 3% above; X25.31 (full width search, status select in the row): CSS measured 3318 B gzip, budget was 3300
  // X36.4 Access (nebula.access): the matrix by person and by resource, the side panel with presets, the groups editor, the role editor with the template gallery, the first run checklist,
  // the access model (reach of roles, what the actor may hand on, presets, warnings, plain refusals) and the store. Measured 14,521 B JS / 2,977 B CSS gzip (index.js 45 KB raw, the kit comes from the import map); budget about 3% above.
  "extensions/access": { js: 30_700 /* R94-01 (escalation steps kept and said in words): js 30,588 B gzip measured; */ /* X25.p13-6/7/10 (data source names in the approve dialog, installed channel kinds, host asked once, phone tabs): js 30,364 B, css 3,750 B gzip measured */ /* X25.p12-03 (X34.3b) Notifications tab (channel list, add a channel for webhook, Slack and email with write-only secret, send a test with the delivery result, turn off and on, replace secret, routing view and the where-alerts-go editor with a dry run): 29,848 B gzip measured against 23,500, budget 23.5 -> 30 KB; */ /* X34.3a Approvals tab (alert groups that wait for a person: list, the review dialog with who it runs as, interval, what changed and every query, the dry run, conflict and refusal sentences, the deep link): 23,364 B gzip measured against 21,300, budget 21.3 -> 23.5 KB; */ /* X25.96+ UX pass 11 (data source names in sentences, the role editor shows what Administer includes, the picker for Where it is used, session refresh after a self demotion): 21,087 B measured against 20,700, budget 21,300 */ /* X25.87-91 (UX pass 10): take-away confirm with computed effect, self-demote and no-longer-admin page, create/credential availability probe with reasons, copy-once credential dialog, plain scope sentences, date format: 20,308 B measured against 19,500, budget 20,700 */ /* X35.3e: the Service identities tab (list, three step form, detail with stop buttons and the credential dialog, binding lookup, plain refusals): 18,958 B measured against 15,300, budget 19,500; */ /* X25.82 (UX pass 9): account level note, Given to counts the account, named checklist buttons: 15,170 B measured against 15,000 */, css: 3_850 /* X25.p12-03 notifications rules: 3,543 B measured against 3,500; X34.3a Approvals tab: 3,439 B measured against 3,300 */ },
  // X41.3 Workflows (nebula.workflows): list with last run, step outline and inspector for the 15 step kinds, parameters, settings, JSON tab, inline validation in plain words,
  // start form, run view with per step output, history, who can run it and the stored approval. New extension, so this is a first budget, not a raise:
  // measured 21,975 B JS / 3,122 B CSS gzip (index.js 68 KB raw, the kit comes from the import map); budget about 3% above.
  // X35.6b adds the link page of a delivered report (about 0.8 KB gzip). X35.4b Jobs (nebula.jobs): list with provider banner, needs-a-person queue and approve dialog, job page with facts, run now, pause and resume, run history and cancel.
  // New extension, so a first budget, not a raise: measured 8,312 B JS / 2,659 B CSS gzip (the CSS is the shared help-link rules plus the card layout); budget about 3% above.
  "extensions/jobs": { js: 10_200 /* X25.p14-3 (ended note, identity name, live job link): js 10,035 B gzip measured */, css: 2_800 },
  // X34.3a Alerting (nebula.alerting): alerts with acknowledge and history, groups with the approval review and pause, a rule editor that checks before it creates, silences with the reach shown first,
  // and the permission probe. New extension, so a first budget, not a raise: measured 11,079 B JS / 2,700 B CSS gzip (approving moved to Access); budget about 1% above (tight on purpose: a larger page needs a reason).
  // X25.p12-01 raise: the coverage warning of the Alerts tab (no group, waiting, paused, partial) +0.6 KB gzip: measured 11,705 B JS, budget 11,200 -> 11,850.
// X25.p12-02 raise: the New group dialog (name, interval, identity by name, the no-identity guidance) and the reason beside a disabled New rule +0.85 KB gzip: measured 12,556 B JS, budget 11,850 -> 12,700.
  // X25.p12-03/05 raise: the rule dialog routing note, the Where alerts go button and the identity names (+0.15 KB gzip): measured 12,708 B JS, budget 12,700 -> 12,850.
  // X25.dr-2/dr-4 raise: the strip, the service with its links, the firing time and when the condition began: measured 15,405 B JS and 2,943 B CSS gzip, budgets 12,850 -> 15,550 and 2,800 -> 3,100.
  // X25.dr-5 raise: the strip words and "began" read from the rule's own query (onsetOf, pointsOf, samples): measured 16,523 B JS, budget 15,550 -> 16,650.
  "extensions/alerting": { js: 18_400 /* X25.p15-2/3 (one coverage answer per group state: groupChecks, failing rules, rows of a stopped group, Not checked chip): js 18,258 B gzip measured, budget 18,000 -> 18,400 */ /* X25.p14-2, 5, 7, 9 (keeps-running wording, job paused, last checked, firing services): js 17,879 B gzip measured */ /* X25.p13b (the shared Changes strip keys each answer to its question, a superseded question asks nothing): js 17,430 B gzip measured; */ /* merge of alerting-p13 (schedule-aware group state, ctx.permissions) and ux-p13: js 17,353 B measured against 17,300, budget 17,300 -> 17,400; X25.p13-11 (whyNotChecked): js 17,096 B */, css: 3_300 /* X25.p13-3: the shared Changes strip (picker, coverage, phone toggle): js 16,951 B, css 3,211 B gzip measured */ },
  // X45.2e Extension center (nebula.center): status bar, publishers (invite shown once, status, keys, namespaces), submit with the gate result, review queue with the permission diff,
  // published versions with yank, unyank, deprecate and revoke. New extension, so a first budget, not a raise: measured 16,203 B JS / 3,023 B CSS gzip; budget about 1% above (tight on purpose: a larger page needs a reason).
  // X45.6 raise: key hand-over (new key, validity, the exact text to sign per extension, signature fields) and key revoke (acknowledged) for publishers and administrators, +2.2 KB gzip: measured 18,445 B JS / 3,070 B CSS, budget about 1% above.
  "extensions/center": { js: 18_650, css: 3_150 },
  "extensions/workflows": { js: 25_700 /* X25.94 P10-11/12: a data source picker by name, a plain refusal for the stored approval, one print of a problem, the Settings link: js 25,487 B gzip measured against 25,300 */, css: 3_500 }, // UX pass 9 (P9-01..P9-07, P9-14, P9-17) and R72: names from the directory, validation lines naming step and field, card layout of the list at 390 px, errors inside dialogs, a people picker, calm cancel; js 23,550 to 25,137 B gzip measured (+1,587 B), css 3,122 to 3,418 B (+296 B); before: R70-01/R70-02: the approval dialog asks the server for a preview (dryRun, version bound), lists the server ceiling, step targets (dashboards, actions, other items) and expands child workflows: js 22,779 to 23,405 B gzip measured (+626 B), budget about 3% above, css unchanged at 3,122 B. R69-02: confirm dialogs for Allow to run and Approve as me (authority preview: scopes, data sources, child workflows, end date) and R69-03 path encoding: js 21,975 to 22,779 B gzip measured (+804 B); budget about 3% above; css unchanged at 3,122 B
  // X30.1 Help (nebula.help): topic list, article with video and transcript, safe markdown parser and renderer, search, ? key, three commands. Measured 6346 B JS / 2607 B CSS gzip.
  "extensions/help": { js: 8_700, /* pass 7 X25.67 topics disclosure on a phone: js 8,525 B measured against 8,400 */ css: 3_300 }, // X25.51 (caption line under the video, file duration, breadcrumbs, sticky story step): js 8139 B, css 3110 B gzip measured; // X25.46 "No guide" notice, coverage sentence and page name: js 7866 B, css 2968 B gzip measured; // X30.5 story mode (timeline, steps, keys, story parser): 6346 to 7500 B JS, 2607 to 2943 B CSS gzip measured
};
// Builds into its own directory: the size tests never rewrite extensions/*/web/index.js that other groups read (docs/TEST-RUNNER.md).
const scratch = (() => { const root = join(import.meta.dirname, "../.."); mkdirSync(join(root, "dist"), { recursive: true }); return mkdtempSync(join(root, "dist/extsize-")); })();
after(() => rmSync(scratch, { recursive: true, force: true }));
for (const [dir, b] of Object.entries(BUDGET)) {
  test(`${dir} stays within its bundle budget`, async () => {
    const out = await buildExt(dir, undefined, { outDir: join(scratch, dir.replace(/\W/g, "_")) });
    const js = out.find((s) => s.file === "index.js"), css = out.find((s) => s.file === "index.css");
    console.log(`# size ${dir}: js ${js.bytes} B (${js.gzip} B gzip, budget ${b.js}), css ${css.bytes} B (${css.gzip} B gzip, budget ${b.css})`);
    assert.ok(js.gzip <= b.js, `${dir} index.js is ${js.gzip} B gzip, budget ${b.js}`);
    assert.ok(css.gzip <= b.css, `${dir} index.css is ${css.gzip} B gzip, budget ${b.css}`);
  });
}

// X28.3 / X28.4 visualization packs: no separate stylesheet (each type adopts its CSS text into its own shadow root, so the CSS is inside index.js).
// ADR 0002 section 10 caps a basic type at 25 KB gzip; the packs are far under. Measured: viz-basic 14,232 B gzip for 8 types (about 1.8 KB per
// type; includes the drawing code moved from packages/ui/src/charts plus stacking, step lines, thresholds, pagination and the pack stylesheet), viz-text 3,946 B
// (markdown parser and tag cloud), viz-controls 2,922 B. Budgets about 3% above measured.
const PACK_BUDGET = { "extensions/viz-basic": 15_300, "extensions/viz-text": 4_100, "extensions/viz-controls": 3_050 };
for (const [dir, js] of Object.entries(PACK_BUDGET)) {
  test(`${dir} stays within its bundle budget`, async () => {
    const out = await buildExt(dir);
    const bundle = out.find((s) => s.file === "index.js");
    console.log(`# size ${dir}: js ${bundle.bytes} B (${bundle.gzip} B gzip, budget ${js})`);
    assert.ok(bundle.gzip <= js, `${dir} index.js is ${bundle.gzip} B gzip, budget ${js}`);
    assert.ok(!out.some((s) => s.file === "index.css"), `${dir} has no separate stylesheet`);
  });
}
