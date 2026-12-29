// Size budget for the shell bundle. "Initial" = an entry file plus the chunks it imports statically (what a first paint costs);
// the admin and "my extensions" screens are lazy chunks, budgeted separately. Budgets are gzip bytes: raise them deliberately.
import { test, after } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { gzipSync } from "node:zlib";
import { join } from "node:path";
import { buildShell, root } from "../../scripts/build.mjs";

// M2.8 design system (was: app 7, login 19, lazy 22, total 44 KB). The shell chrome now ships icons, a theme menu, sections and
// breadcrumbs; the login and lazy chunks embed the design system's stylesheet; shell.css (7.9 KB gzip) now carries the whole
// token + component sheet for the light-DOM chrome. Measured 10.5 / 26.8 / 29.1 / 61.7 KB gzip at the time of raising.
// M2e (commands, page context, themes): the command registry and its schema validator, the theme manager and the window.nebula wiring are in the
// first paint (initial app 10.5 -> 15.8 KB; budget 16.5); the command definitions, the context builder and the automation install are lazy chunks
// loaded before the app reports ready (lazy 29.1 -> 34.9 KB; budget 36); the total also carries two theme files and the layered kit stylesheet
// (66 -> 76.2 KB; budget 78). Login is unchanged.
// M2f layout (nav rail/resize state, the separator behaviour, the layout commands, kit styles for split panes): initial app 15.8 -> 18.0 KB (budget 18.5),
// login 28 -> 28.8 (the kit stylesheet grew; budget 29.5), lazy 34.9 -> 38.1 (budget 39: the agent sidebar resize/maximize and layout commands), total 76.2 -> 83.3 (budget 84).
// M8.5 (data sources screen: schema-generated form, dialogs, six commands): lazy 36 -> 42.3 KB gzip measured (budget 44), total 78 -> 84.0 KB (budget 86).
// The first paint is unchanged (the screen is its own lazy chunk).
// M2g (agent extension points in the host context: gating, audit, five registration calls; validated layout store): initial app 18.0 -> 19.0 KB gzip (budget 19.5).
// M2d.5 devtools (shell/diagnostics.ts: the recording fetch wrapper for window.nebula.diagnostics, must be in place before the first request): initial app measured 19.2 KB gzip (budget 19.5).
// Settings page + provisioning UI, extension-point/plan chips and the layout slots: lazy screens 42.3 -> 47.6 KB gzip measured (budget 50), total 84 -> 96.1 KB (budget 100). The first paint (initial app 19.9 KB incl. diagnostics) is unchanged by these lazy chunks.
// X19.1 (datasource management moved to extensions/datasources): lazy screens 47.6 -> 41.0 KB gzip measured (budget 42), total 96.1 -> 89.4 KB (budget 91).
// Combined with X15 dependency dialogs and the M3.4 tokens tab: lazy 41.0 -> 43.7 KB gzip measured (budget 44), total 89.4 -> 93.6 KB (budget 94).
// X21 UX pass (docs/UX-AUDIT.md): kit stylesheet +0.7 KB gzip is embedded in login and every lazy chunk, and the new Home (checklist, health, recent pages) is a lazy chunk:
// login 29.5 -> 30.4 KB, lazy +2.8 KB, initial app +0.3 KB (density command and menu entry). The bundled UI font (fonts/inter-latin.woff2, 48 KB, never on the JS critical path,
// preloaded) is not counted in the total: it does not compress and is cached for a year. Measured after merging main: initial 20.1, login 30.0, lazy 47.7, total 103.3 KB (total includes the
// palette entry, 5 KB, and the Home chunk). Budgets: initial 20.5, login 31, lazy 50, total 108 KB.
// Shell UX pass (nav groups, Home strip, agent composer and suggestions, palette snapping, kit link/chat/icon additions): the kit stylesheet and four icons
// are in the initial app and the login chunk. Measured initial 20.8, login 31.5, lazy 49.9, total 108.3 KB; budgets: initial 21.5, login 32.5, lazy 50, total 112 KB.
// X21.7 merge (Home v3, agent context disclosure, palette rows, token and dependency dialogs): lazy screens measured 51.3 KB gzip (budget 52), total 112.5 KB (budget 112 + font excluded).
// X23 (shared kit): extensions get preact and @nebula/ui from separate hashed files (kit-*.js, served once, immutable) through the import map, so the kit is
// budgeted once here instead of once per extension. The SHELL does not use them: it bundles its own private Preact and kit (R31-01, docs/ISOLATION.md), so its
// numbers stay where they were: before X23 initial 20.9, login 32.0, lazy 50.4, total 110.3 KB gzip; now initial 21.8, login 32.9, lazy 52.9, total 114.6 KB
// (the seal, kit mode and engines.ui check, and the funnel module every shell view imports first). Kit files together (all seven entries: preact, hooks,
// jsx-runtime, ui, data, charts, palette): 49.7 KB, not counted in the shell total and downloaded only by pages that load extensions.
// X23 + X21.9 merge (row menus, grouped admin tables, sign-in and nav work in the private shell copy): measured initial 21.9, login 33.8, lazy 57.6, total 120.6 KB gzip; lazy and total budgets raised to 60 and 126 KB.
// X24.0 ctx.time (host service, time.ts) and per-kind navigation mode (layout.ts): initial app measured 22.7 KB gzip (was 21.9), budget raised to 23.5 KB.
// X26.1 feedback (shell services for extensions: ctx.ui.openDialog, ctx.page.capture and ctx.page.context, the client error log): the first paint gets the
// host registry additions and the error log (initial app 23.1 -> 24.9 KB gzip measured, budget 25.5; login 34.0 -> 34.1, budget 35); the dialog host, the DOM
// capture (shell/capture.ts) and the page context builder (shell/pagectx.ts, which reuses the agent context code) are lazy chunks loaded on first use
// (lazy 58 -> 64.6 KB measured, budget 66; total 122 -> 130.1 KB, budget 133).
// X25.10: the Settings hub (sections, appearance, agent provider) and the Store summary added lazy shell code; budgets raised 66 to 71 KB (lazy) and 133 to 139 KB (total) together with the merged feedback work.
// X25 lanes A+C merge (full-window dialogs, toast placement, 12 px minimum font, Settings hub): sign-in measured 35.98 KB gzip (was 34.9); budget raised to 36.5 KB. App 25.6, lazy 70.7, total 138.3 KB stay inside.
// R36-01..03 (page service guard, top-layer confirm and dialogs, pinned tokens, dialog rate limit): initial app measured 26.1 KB gzip (token snapshot, input
// listener, guard wiring in app.ts; budget 25.5 -> 26.5); lazy chunks 71.7 KB (pageguard.ts, toplayer, attribution; 71 -> 72.5); total 138.8 KB (139 -> 140).
// R37-01..03: the shell-owned surface watcher (toplayer.ts watchSurface, noticeShown), notice verification and the dialog back-off: lazy 72.7 KB gzip, total 140.0 KB; budgets raised to 73.5 and 141 KB.
// Lanes F and G merged: Home cards, token alternatives, summary strips, rail tooltip, phone groups. Budgets raised.
// R38-01 (shell/native.ts, captured DOM originals used by every click-time check) and R38-02 (person-close tracking): app measured 28.15 KB gzip, total 145.1 KB; budgets raised to 28.5 and 146 KB.
// R39-01/R39-02: shell/native.ts gained the captured activation and querySelectorAll accessors, capture.ts the font URL and escaping checks: lazy 75.06 KB gzip measured (budget 75 -> 75.5).
// X25.27: the 40 px phone rules of the kit (styles.css, data.css, charts.css, in the lazy chunks that embed them): lazy screens measured 76926 B gzip (75.1 KB; was under 75 KB), total 149006 B (within 146 KB), app 28855 B unchanged in budget; lazy budget raised to 75.5 KB.
// Lanes F, G, H, I merged (Home cards, 40 px phone rules, summary strips): measured total 149718 B gzip, lazy 77277 B, app 29065 B, login 37267 B; budgets raised to total 150.5 KB, lazy 78 KB, app 29 KB, login 36.6 KB.
// X28.2b: the new @nebula/ui/viz kit entry (VizHost, fallback, data table, downloads; it embeds its own DataTable, Button, EmptyState like charts and data do) adds kit-ui-viz,
// 8873 B gzip (22833 B raw). Kit files measured 61221 B gzip (was 52348 B, budget 52 KB), budget raised to 60 KB. The extra is only fetched where a panel is drawn (it is an import map entry, not on the critical path).
// X28 G2 (merge of lanes 1, 2, 3, 4, 6, then the real VizRegistry in the shell loader and the kit bridge): measured on the merged main before any G2 change: initial app 29528 B gzip,
// lazy screens 79158 B, total shell 156172 B, kit files 61494 B (total and kit were already over their budgets, the lanes were merged without running this test). After G2: app 29603 B
// (the ctx.viz host wiring; the registry and semver are lazy chunks, packages/sdk/src/versions.ts keeps host.ts from pulling the SDK index into the first load), total 157126 B, kit 61592 B
// (kit-ui-viz 8994 B + bridge). Budgets raised to the measured values plus a small margin: total 150.5 -> 154 KB, kit 60 -> 60.5 KB. The viz code is only fetched where a panel is drawn.
// X30.1 (help point): the help registry is its own lazy chunk (packages/sdk/src/help.ts, fetched only when an enabled extension contributes help or may show it), plus the host stub, loadHelp and the help icon: total measured 153652 -> 155637 B gzip before the viz merge (total budget 150.5 -> 153 KB); the homepage critical path grew 311 B (50575 -> 50886 B).
// X30 after merging main (main alone measured app 29527 B, total 156173 B, home +9.7%): the help hook adds app 29732 B (loadHelp, the help icon; the registry itself is a lazy chunk), total 158090 B, home +204 B; main alone is already over lazy (79157 B vs 78 KB) and kit (61509 B vs 60 KB). Mine: lazy 80864 B (the 1.7 KB help registry chunk is counted here, it is fetched only with a help viewer), kit 61544 B (the help icon). Budgets raised to initial app 29.5 KB, lazy 82 KB, kit 60.5 KB, total 160 KB.
// R44-01/R44-04 (viz:render wording, scan caveat, scan mode notice): total 153.96 -> 155.2 KB gzip measured (budget 154 -> 155.5; boot.js now mints the /ext/ cookie through the server and warns on cross tab takeover, R44-02).
// R44 merged on top of help: app 30340 B (+132 B over 29.5 KB: server-minted /ext/ cookie handling and its notice), total 160834 B.
// X33.2 (journey telemetry, docs/TRACE.md): the shell hooks (route step, command and dialog hooks, traceparent parent, error hook, indicator) add app 30494 -> 31343 B and login 38086 -> 38174 B
// (a shared chunk); the recorder (packages/sdk/src/journey.ts) and its shell module are one lazy chunk that is fetched only when telemetry.journey.mode is not off: lazy 80569 -> 84493 B, total 161145 -> 165905 B.
// X32.2 (sandboxed frame runtime for third-party visualization packs): the frame host, the bridge validator and the channel (shell/viz/sandbox/, about 5.6 KB gzip) are one lazy
// chunk fetched only when a panel uses a pack that runs in a frame; the loader proxy adds a little to the viz loader chunk. Total measured 165905 -> 172059 B gzip, so the total budget
// goes 163 -> 169 KB. Initial app, login and lazy screens did not move (the frame host is not on any first paint path).
// X25.54 (lane C): the 40 px touch rules of the shell kit CSS (hub tabs, Home section links, sign-in footer links; kit.tsx is part of the login closure): login 38451 B gzip measured, budget 37.4 -> 37.7 KB.
// X39 (observability density tokens in the kit stylesheet, about 0.9 KB gzip in every kit copy): app 31735 to 31768 B, login 38282 to 39105 B, total without the kit 172404 to 174225 B, kit files 62716 to 63640 B; budgets raised to 31.3 / 38.4 / 38.4 / 84 / 171.5 / 62.6 KB.
const BUDGET = { initialApp: 35.9 * 1024 /* merge of r116b and r117b (the NoClickActions list plus the unknown, paused and rate sentences): initial app 36,608 B gzip against 36,557, budget 35.7 -> 35.9 KB; total shell without the kit 189,474 B against 189,235, total 184.8 -> 185.2 KB;  R116-04/06 (NoClickActions list, the stable block id record): initial app 36,358 B gzip against 36,236, budget 35.5 -> 35.6 KB; */ /* X25.p16-2 (Home reads the shared group sentences, extensions/_shared/src/group-state.ts): initial app 36,236 B gzip against 35,562, budget 34.8 -> 35.5 KB; */ /* R115-01 to R115-03 (the fail closed validator, once per block and per turn limits of safe actions, the registerAction rule in the SDK host): initial app 35,562 B gzip against 35,430, budget 34.6 -> 34.8 KB; */ /* M6.3 (the access:admin guard line for /v1/integrations and /v1/webhooks in the SDK host): initial app 35,337 B gzip against 35,328, budget 34.5 -> 34.6 KB; */ /* M6.2 (mcpProxyServer, the mcp:<server> guard for the MCP proxy routes in the SDK host): initial app 35,319 B gzip against 35,226, budget 34.4 -> 34.5 KB; */ /* R101-05 (Home counts the rules it did not ask and the lists it could not read, so it never shows an all-clear for them): initial app 35,077 B gzip against 35,021, budget 34.2 -> 34.4 KB; */ /* X25.p14-1 (alertState and alertLine in shell/firing.ts: nothing being checked is not an all-clear, the nav badge says so): initial app 34,854 B gzip against 34,406, budget 33.6 -> 34.2 KB; */ /* R94-02, R96-04 (notify guard, normalised path segments in the SDK host): initial app 34,296 B gzip against 34,201, budget 33.4 -> 33.6 KB; */ /* X25.p13-2 (the firing count for the Alerting nav badge, shell/firing.ts and watchFiring) and R95-01 (the datasource query guard in the SDK host): initial app 34,062 B gzip against 33,587, budget 32.8 -> 33.4 KB; */ /* X34.2d-3 (ctx.alerts in the SDK host, the alerting guard alertingPermission and the alerts and notify permission texts): initial app 33,473 B gzip against 32,870, budget 32.1 -> 32.8 KB; */ /* X25.96+ P11-11 (the nebula:session-changed listener in shell/app.ts, user chip refresh): initial app 32,801 B against 32,665, budget 31.9 -> 32.1 KB; */ /* R77-01 (the agent:admin guard isAgentAdminWrite and its permission text in the SDK host and shell): initial app 32,634 B gzip against 32,358, budget 31.6 -> 31.9 KB; */ /* R75-01 (the SDK host guard now covers /v1/service-identities and /v1/scheduler/trigger-keys, the credentials read and the spec-derived rules): initial app 32,289 B gzip against 32,256, budget 31.5 -> 31.6 KB; */ /* X25.70-76 (UX pass 8): the user chip says why there is no Sign out, Home counts an all-unsigned workspace as neutral: 32,210 B measured against 32,154, budget 31.4 -> 31.5 KB; */ /* R60-01: the access:admin guard regex in the SDK host covers the legacy /v1/auth routes too: 32,082 B measured against 32,051 */, initialLogin: 39.8 * 1024 /* R118-04 (the true cap sentence in the kit, 'up to 5 automatic runs per message in all'): login 40,679 B gzip against budget 39.7 KB = 40,653 B, 39.7 -> 39.8 KB */ /* R116-06 (block id in the chat panel, the same login closure): 40,639 B against 40,269, budget 39.4 -> 39.7 KB; */ /* R106-01/04 (the draft attribution note in the chat composer, the core.* emit guard): login own code 40,269 B against 40,243, kit 64,512 against 64,512, total 186,680 against 186,675; budgets +0.1 KB each; */  /* R95-01 (isDatasourceQuery in the SDK host, bundled into the login closure): 40,085 B measured against 40,038, budget 39.1 -> 39.3 KB; */ /* X25.95 (P10-17, UX pass 10): the focus effect after a wrong password: 39,775 B measured against 39,731 (38.8 -> 39.1 KB) */ /* X25.84 (UX pass 9): sentence-cased sign-in errors and the signed-out note: 39,502 B measured against a 39,322 budget (38.4 -> 38.8 KB) */, loginWithKit: 39.8 * 1024 /* R118-04, same measure as initialLogin */ /* R116-06: same login chunks, 40,639 B; */ /* X25.95: same login chunks, 39,775 B measured */ /* X25.84: same login chunks as initialLogin, 39,502 B measured */, lazyScreens: 93 * 1024 /* merge of X39 with lanes B and C: 87,289 B measured (86,080 on lane B before X39's kit CSS in the lazy chunks) */, total: 185.2 * 1024 /* R116-04/06 (NoClickActions, block id record): total without the kit 189,223 B gzip against 188,554, budget 184.2 -> 184.8 KB; */ /* X25.p16-2 (shared group sentences in the shell): total without the kit 188,554 B gzip, 183.4 -> 184.2 KB */ /* R115-01 to R115-03 (the same shell code): total shell without the kit 187,734 B measured against 187,289, budget 182.9 -> 183.4 KB; */ /* M7.4 (the collapsed Result block of the frontend action card): total shell without the kit 187,216 B measured against 187,187, budget 182.8 -> 182.9 KB; */ /* M6.2 (the same SDK host guard): total shell without the kit 187,151 B measured against 187,085, budget 182.7 -> 182.8 KB; */ /* X25.p15-11 (shell/firing.ts counts the rules that could not be checked, one more clause in alertLine): total 187,024 B against 186,929, budget 182.6 -> 182.7 KB; */ /* X25.p15-2/5 (Home coverage rule, install problem text): total 186,929 B against 186,880; */ /* R107-01/02 (ctx.agent.ask as a direct call, the explicit core listen list, the once-only slash ask): total 186,802 B against 186,777; */ /* R101-05 (the same shell code): total shell without the kit 186,465 B measured against 186,368, budget 182.0 -> 182.3 KB; */ /* X25.p14-1 (the same shell code, plus the Home line): total shell without the kit 186,243 B measured against 185,753, budget 181.4 -> 182.0 KB; */ /* R94-02, R96-04 (the same SDK host guard): total shell without the kit 185,622 B measured against 185,549, budget 181.2 -> 181.4 KB; */ /* X25.p13-2 (nav badge, firing count, Home line) and R95-01 (query guard): total shell without the kit 185,347 B measured against 184,730, budget 180.4 -> 181.2 KB; */ /* X25.p12-06 (the Store folds installed extensions, says permissions in words, and skips the reload notice for an extension without a page; with the policy and approve routes in the SDK guard from X25.p12-03): total shell without the kit 184,627 B measured against 184,525, budget 180.2 -> 180.4 KB; */ /* R93-09 (one Alert line in the update approval dialog): total shell without the kit 184,433 B measured against 184,422, budget 180.1 -> 180.2 KB; */ /* R92-04 merged with main (X45.3b, X34.2d-3): the center:admin guard isCenterCall and its permission text add 68 B gzip to the shell; total shell without the kit 184,374 B measured against 184,320, budget 180 -> 180.1 KB; */ /* X34.2d-3 (the same SDK host and permission text change): 179,600 B measured against 179,200, budget 175 -> 175.5 KB; */ /* X25.96+ UX pass 11 (the Store tab stays after install, session refresh, jobs list): 179,011 B measured, budget 174.6 -> 175 KB; */ /* merge of R87-01 (the Access identity and token buttons) with X34.2b (ctx.notify and the notify permission texts): 178,693 B measured against 178,688, budget 174.5 -> 174.6 KB; */ /* R77-01 (agent:admin guard and permission text): 178,411 B measured against 178,176, budget 174 -> 174.5 KB; */ /* X25.82 to X25.84 (UX pass 9): labelled Sign out button, signed-out note, sentence-cased sign-in errors, closed-drawer and phone top bar rules in the kit CSS: 178,018 B measured (budget 173.5 -> 174 KB); */ /* X25.70-76 (UX pass 8): sign-out palette entry, plain sign-in error, user chip hint, palette rank rule: 177,555 B measured against 177,356 (budget 173.2 -> 173.5 KB); */ /* X43.2 (packages/sdk/src/trace.ts: correlation id and traceparent on every host API call, runInAction in shell commands): 177,036 B measured, +759 B over 176,277 (budget 172.3 -> 173.2 KB);  175,591 B measured after the merge; X25.65/X25.69 pass 7: 24 px desktop hit areas, compact density tokens, install hint: 176,277 B */, kit: 63.1 * 1024 /* M2b.6 (the chat composer takes a draft prop and focuses it: kit files 64,445 B gzip against 64,409, budget 62.9 -> 63.0 KB); */ /* X25.82-84 (UX pass 9 general lane) merged with the workflow lane: kit files 64,308 B measured against 64,307.2 (one byte over), budget 62.8 -> 62.9 KB; */ /* 63,775 B measured; pass 7 hit-area and compact token CSS in the kit stylesheet: 64,146 B */ }; // X25.48 (panel tools menu in kit-ui-viz, compact fallback, tabbable data table): kit files 60.5 -> 61.2 KB gzip, budget 61.5 /* X45.3b (centers in the Store, lazy files) and X34.2d-3 merged: lazy screens 88 -> 93 KB, total 175.5 -> 180 KB, reasons in each branch commit; */
// Its own build output, so the budget test reads exactly what it measured and never wipes the dist/shell other groups use (docs/TEST-RUNNER.md).
mkdirSync(join(root, "dist"), { recursive: true });
const out = mkdtempSync(join(root, "dist/size-shell-"));
after(() => rmSync(out, { recursive: true, force: true }));
const gz = (f) => gzipSync(readFileSync(join(out, f)), { level: 9 }).length;
const bare = (f) => [...readFileSync(join(out, f), "utf8").matchAll(/(?:^|[;}])\s*(?:import|export)\s*(?:[^"'`;]*?from)?\s*"((?:@nebula\/|preact)[^"]*)"/g)].map((m) => kitFiles[m[1]]).filter(Boolean);
const staticImports = (f) => [...readFileSync(join(out, f), "utf8").matchAll(/(?:^|[;}])\s*(?:import|export)\s*(?:[^"'`;]*?from)?\s*"\.\/([^"]+\.js)"/g)].map((m) => m[1]);
const dynamicImports = (f) => [...readFileSync(join(out, f), "utf8").matchAll(/import\("\.\/([^"]+\.js)"\)/g)].map((m) => m[1]);
function closure(f, seen = new Set(), withKit = false) { if (seen.has(f)) return seen; seen.add(f); for (const c of [...staticImports(f), ...(withKit ? bare(f) : [])]) closure(c, seen, withKit); return seen; }

const files = await buildShell(root, { out });
const kitFiles = JSON.parse(readFileSync(join(out, "kit.json"), "utf8")).files;
const report = (name, set) => { const n = [...set].reduce((a, f) => a + gz(f), 0); console.log(`  ${name}: ${n} B gzip (${[...set].join(", ")})`); return n; };

test("initial load of the app stays within budget", () => {
  assert.ok(report("app", closure("app.js")) <= BUDGET.initialApp);
});
test("initial load of the sign-in page stays within budget", () => {
  assert.ok(report("login (own code)", closure("login.js")) <= BUDGET.initialLogin);
  assert.ok(report("login with the shared kit", closure("login.js", new Set(), true)) <= BUDGET.loginWithKit);
});
test("the heavy screens are lazy chunks, not part of the initial app", () => {
  const initial = closure("app.js");
  const lazy = new Set(dynamicImports("app.js").flatMap((f) => [...closure(f)]).filter((f) => !initial.has(f)));
  assert.ok(lazy.size > 0, "app.js must load the screens through dynamic import");
  assert.ok(report("lazy screens (beyond app)", lazy) <= BUDGET.lazyScreens);
  const admin = [...lazy].find((f) => /Install and approve|Audit log/.test(readFileSync(join(out, f), "utf8")));
  assert.ok(admin, "admin screens live in a lazy chunk");
});
test("whole shell build stays within budget", () => {
  const n = files.filter((f) => !f.file.startsWith("fonts/") && !f.file.startsWith("kit-")).reduce((a, f) => a + f.gzip, 0);
  const k = files.filter((f) => f.file.startsWith("kit-")).reduce((a, f) => a + f.gzip, 0);
  console.log(`  total shell without the kit: ${n} B gzip across ${files.length} files; kit files: ${k} B gzip`);
  assert.ok(n <= BUDGET.total);
  assert.ok(k <= BUDGET.kit, `kit files ${k} B gzip, budget ${BUDGET.kit}`);
});

// Regression gate on the homepage critical path (index.html + shell.css + boot.js + sdk.js + app.js and its static chunks):
// gzip may grow at most 10% versus the last value recorded in docs/perf/size-history.jsonl. A deliberate, larger growth
// is accepted with NEBULA_SIZE_ALLOW_GROWTH=1 and then recorded (`npm run size:record`) so it becomes the new reference.
test("homepage critical path gzip did not grow more than 10% since the last recorded run", async () => {
  const { measureShell, readHistory } = await import("../perf/size-report.mjs");
  const { checkRegression, flattenReport } = await import("../perf/size-lib.mjs");
  const cur = flattenReport(measureShell(root, out));
  const r = checkRegression(cur, readHistory(), { allow: process.env.NEBULA_SIZE_ALLOW_GROWTH === "1" });
  console.log("  " + r.note);
  assert.ok(r.ok, r.note);
});
