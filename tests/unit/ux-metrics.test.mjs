import { test } from "node:test";
import assert from "node:assert/strict";
import { clipRect, unionArea, occupancy, median, density, densityClass, effort, combineRuns, checkBudget, densityTable, effortTable } from "../../scripts/lib/ux-metrics-lib.mjs";

test("clipRect clips to the viewport and drops rectangles outside it", () => {
  assert.deepEqual(clipRect({ x: -10, y: -10, w: 30, h: 30 }, 100, 100), { x: 0, y: 0, w: 20, h: 20 });
  assert.equal(clipRect({ x: 200, y: 0, w: 10, h: 10 }, 100, 100), null);
});

test("unionArea counts overlap once", () => {
  assert.equal(unionArea([]), 0);
  assert.equal(unionArea([{ x: 0, y: 0, w: 10, h: 10 }]), 100);
  assert.equal(unionArea([{ x: 0, y: 0, w: 10, h: 10 }, { x: 5, y: 5, w: 10, h: 10 }]), 175);
  assert.equal(unionArea([{ x: 0, y: 0, w: 10, h: 10 }, { x: 2, y: 2, w: 3, h: 3 }]), 100);
});

test("occupancy is the share of grid cells touched", () => {
  const region = { x: 0, y: 0, w: 64, h: 64 }; // 4x4 cells of 16
  assert.equal(occupancy([], region), 0);
  assert.equal(occupancy([{ x: 0, y: 0, w: 16, h: 16 }], region), 1 / 16);
  assert.equal(occupancy([{ x: 0, y: 0, w: 64, h: 16 }], region), 4 / 16);
  assert.equal(occupancy([{ x: 15, y: 15, w: 2, h: 2 }], region), 4 / 16); // straddles four cells
  assert.equal(occupancy([{ x: 100, y: 100, w: 5, h: 5 }], region), 0);
});

test("median", () => { assert.equal(median([]), 0); assert.equal(median([3, 1, 2]), 2); assert.equal(median([1, 2, 3, 4]), 2.5); });

const raw = { vw: 100, vh: 100, chrome: [{ x: 0, y: 0, w: 20, h: 100 }, { x: 20, y: 0, w: 80, h: 10 }], main: { x: 20, y: 10, w: 80, h: 90 },
  ink: [{ x: 20, y: 10, w: 80, h: 16 }], chars: 120, controls: 4, fontSizes: [13, 14, 12], lineHeights: [20, 20], rowHeights: [30, 40] };
test("density derives the shares and figures", () => {
  const d = density(raw);
  assert.equal(d.chromeShare, 0.28); // 2000 + 800
  assert.equal(d.mainShare, 0.72);
  assert.equal(d.minFont, 12);
  assert.equal(d.rowHeight, 35);
  assert.equal(d.charsPerControl, 30);
  assert.ok(d.contentRatio > 0 && d.contentRatio < d.mainShare);
  assert.ok(Math.abs(d.chromeShare + d.contentRatio + d.emptyShare - 1) < 0.02);
});

test("densityClass", () => {
  assert.equal(densityClass({ contentRatio: 0.1, chars: 80, controls: 3, rowHeight: 0 }), "sparse");
  assert.equal(densityClass({ contentRatio: 0.4, chars: 900, controls: 20, rowHeight: 30 }), "balanced");
  assert.equal(densityClass({ contentRatio: 0.7, chars: 900, controls: 20, rowHeight: 30 }), "dense");
  assert.equal(densityClass({ contentRatio: 0.4, chars: 900, controls: 80, rowHeight: 20 }), "dense");
});

test("effort counts steps by kind and sums time", () => {
  const e = effort([{ kind: "click", label: "Nav", ms: 100 }, { kind: "type", label: "Name", ms: 0 }, { kind: "decision", label: "Type" }, { kind: "key", label: "Ctrl+K", ms: 50 }]);
  assert.deepEqual([e.steps, e.clicks, e.typed, e.decisions, e.keys, e.ms], [4, 1, 1, 1, 1, 150]);
  assert.equal(e.path, "Nav > Name > Type > Ctrl+K");
  const c = combineRuns([[{ kind: "click", label: "a", ms: 10 }], [{ kind: "click", label: "a", ms: 30 }], [{ kind: "click", label: "a", ms: 20 }]]);
  assert.equal(c.ms, 20); assert.equal(c.runs, 3); assert.equal(c.steps, 1);
});

test("checkBudget reports max and min violations only", () => {
  const v = checkBudget({ steps: 5, contentRatio: 0.2, missing: 1 }, { steps: { max: 3 }, contentRatio: { min: 0.3 }, other: { max: 1 }, missing: { max: 2 } });
  assert.deepEqual(v.map((x) => x.key), ["steps", "contentRatio"]);
});

test("tables render one row per entry", () => {
  assert.equal(densityTable({ home: density(raw) }).split("\n").length, 3);
  assert.equal(effortTable({ t: effort([{ kind: "click", label: "a", ms: 1 }]) }).split("\n").length, 3);
});

// The committed numbers of the last review pass must satisfy the committed ratchet, and both budgets must name real measurements.
import { readFileSync } from "node:fs";
const rv = (f) => JSON.parse(readFileSync(new URL("../../docs/ux/review3/" + f, import.meta.url), "utf8"));
test("committed metrics satisfy the ratchet and the budgets name measured keys", () => {
  const m = rv("metrics.json"), ratchet = rv("budget-ratchet.json"), target = rv("budget-target.json");
  for (const [k, rule] of Object.entries(ratchet.tasks)) assert.deepEqual(checkBudget(m.tasks[k], rule), [], k);
  for (const [k, rule] of Object.entries(ratchet.density)) assert.deepEqual(checkBudget(m.density[k], rule), [], k);
  for (const k of Object.keys(target.tasks)) assert.ok(m.tasks[k], "target names an unmeasured task: " + k);
  for (const k of Object.keys(target.density)) assert.ok(m.density[k], "target names an unmeasured screen: " + k);
});

// X25.10/X25.11/X25.13 (lane C): the formerly sparse pages reach the target bar (15% content, 12 px minimum font) at both widths.
test("sparse pages carry at least 15% content and no text under 12 px", () => {
  const m = rv("metrics.json");
  for (const w of [1440, 390]) for (const s of ["search", "datasources", "migrate", "settings", "admin-store", "me-extensions", "devtools"]) {
    const d = m.density[`${s}@${w}`];
    // X25.21 (lane F) lifted migrate@1440 from 14% to 21% (the source tiles), so the pass 2 allowance is gone
    assert.ok(d.contentRatio >= 0.15, `${s}@${w} content ${d.contentRatio}`);
    assert.ok(d.minFont >= 12, `${s}@${w} min font ${d.minFont}`);
  }
  const share = Object.entries(m.density).filter(([k]) => k.endsWith("@1440")).map(([, d]) => d.contentRatio).sort((a, b) => a - b);
  // pass 2 measured 17% (Home, Traces, Dashboards and the agent panel had lost share); lane G (X25.20) brought it to 28%, the bar of the target budget is 22%
  assert.ok(share[Math.floor(share.length / 2)] >= 0.22, "median content share at 1440 must not fall below 22%");
});

// X25.20 (lane G): the five screens that lost share are held at the new values by design (cards, summary strips, side panels, rows with a preview), not by padding.
test("X25.20 Home, Traces, Dashboards, the dashboard view and the token screen keep their content share", () => {
  const m = rv("metrics.json");
  const floor1440 = { home: 0.26, "home-empty": 0.18, traces: 0.18, "traces-results": 0.18, dashboards: 0.2, "dashboard-view": 0.18, "settings-tokens": 0.18 };
  for (const [s, f] of Object.entries(floor1440)) assert.ok(m.density[`${s}@1440`].contentRatio >= f, `${s}@1440 content ${m.density[`${s}@1440`].contentRatio}`);
  for (const s of ["home", "traces", "traces-results", "dashboards", "dashboard-view", "settings-tokens"]) assert.ok(m.density[`${s}@390`].contentRatio >= 0.3, `${s}@390`);
});

// X25.25: the runner records an honest skip (with the reason) for a flow the build cannot do, and a failure is never replaced by the repetitions before it.
test("X25.25 the token flow is a recorded skip on a build without tokens, never an invented step count", () => {
  const m = rv("metrics.json");
  for (const w of [1440, 390]) { const t = m.tasks[`configure:api-token@${w}`]; assert.ok(t.skipped && /501/.test(t.skipped) && t.steps === undefined, `configure:api-token@${w}`); }
  for (const [k, t] of Object.entries(m.tasks)) if (!k.startsWith("configure:api-token")) assert.equal(t.failed, undefined, `${k} failed: ${t.failed}`);
});

// X25.12: the correlation journey is held at its target (the step counts come from the real flows, scripts/lib/ux-flows.mjs)
test("X25.12 the logs to traces to metrics and back journey is at most 4 steps and Traces shows a first result in 1", () => {
  const m = rv("metrics.json"), t = (k) => m.tasks[k];
  assert.ok(t("correlate:log-to-trace-to-metrics-and-back@1440").steps <= 4, "round trip");
  assert.equal(t("correlate:log-to-trace-to-metrics-and-back@1440").keys ?? 0, 0, "no browser Back needed");
  assert.ok(t("correlate:log-to-trace@1440").steps <= 2);
  assert.ok(t("first-result:Traces@1440").steps <= 1);
  assert.ok(t("first-result:Traces@390").steps <= 2);
});

// X25.21 (lane F): a source tile starts the migration wizard with the source and target chosen
test("X25.21 start migration is at most 5 steps (6 on a phone), was 7 and 8", () => {
  const m = rv("metrics.json");
  assert.ok(m.tasks["start-migration@1440"].steps <= 5);
  assert.ok(m.tasks["start-migration@390"].steps <= 6);
});

// X25.30: a step that times out records the page URL, a snippet of the visible text and a screenshot path
import { mkdtempSync, existsSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { diagnose, diagLine } from "../../scripts/lib/ux-diag.mjs";
import { Task } from "../../scripts/lib/ux-flows.mjs";
import { writeFileSync } from "node:fs";

const fakePage = (over = {}) => ({
  url: () => "http://127.0.0.1:1/traces?service=cart",
  evaluate: async () => "Traces   \n  No traces match\t your filters ".repeat(40),
  screenshot: async ({ path }) => writeFileSync(path, "png"),
  locator: () => ({ first() { return this; }, click: async () => {}, waitFor: async () => { throw new Error("Timeout 12000ms exceeded.\n  waiting for locator"); }, }),
  waitForTimeout: async () => {},
  ...over,
});

test("diagnose returns the url, a collapsed and clipped text snippet and an existing screenshot file", async () => {
  const dir = join(mkdtempSync(join(tmpdir(), "diag-")), "d");
  const d = await diagnose(fakePage(), { dir, name: "correlate:metrics-to-traces@1440 run1", maxText: 80 });
  assert.equal(d.url, "http://127.0.0.1:1/traces?service=cart");
  assert.ok(d.text.length <= 80 && d.text.startsWith("Traces No traces match your filters"), d.text);
  assert.ok(d.screenshot.startsWith(dir) && existsSync(d.screenshot) && !/[:@ ]/.test(d.screenshot.slice(dir.length)));
  assert.match(diagLine(d), /url http:\/\/127\.0\.0\.1:1\/traces.*screenshot /);
});

test("diagnose never throws: a closed page gives empty fields, a failed screenshot keeps url and text", async () => {
  const closed = fakePage({ url: () => { throw new Error("closed"); }, evaluate: async () => { throw new Error("closed"); }, screenshot: async () => { throw new Error("closed"); } });
  assert.deepEqual(await diagnose(closed, { dir: join(tmpdir(), "diag-never") }), { url: "", text: "", screenshot: "" });
  const noShot = await diagnose(fakePage({ screenshot: async () => { throw new Error("x"); } }), { dir: join(tmpdir(), "diag-noshot") });
  assert.equal(noShot.screenshot, ""); assert.ok(noShot.url && noShot.text);
});

test("a Task step that times out carries the diagnostics on the error, and a passing step does not", async () => {
  const dir = mkdtempSync(join(tmpdir(), "diag-task-"));
  const t = new Task(fakePage(), { diagDir: dir, diagName: "flow-1440-run1" });
  await assert.rejects(() => t.click("a", "Open trace", "[data-testid=trace-results]"), (e) => {
    assert.match(e.message, /^step "Open trace": Timeout 12000ms exceeded\.$/);
    assert.equal(e.diagnostics.url, "http://127.0.0.1:1/traces?service=cart");
    assert.match(e.diagnostics.text, /No traces match/);
    assert.ok(existsSync(e.diagnostics.screenshot) && e.diagnostics.screenshot.endsWith("flow-1440-run1-step1.png"));
    return true;
  });
  const ok = new Task(fakePage({ locator: () => ({ first() { return this; }, click: async () => {}, waitFor: async () => {} }) }), { diagDir: dir });
  await ok.click("a", "fine", "h1"); assert.equal(ok.steps.length, 1);
});

// X25.54 (P5-12, P6-10): the 40 px touch bar is in the ratchet for every screen at 390, so a new screen or a smaller control fails `npm run test:ux`.
test("every screen at 390 has the minTarget >= 40 rule in the ratchet and meets it", () => {
  const m = rv("metrics.json"), ratchet = rv("budget-ratchet.json");
  const phone = Object.keys(m.density).filter((k) => k.endsWith("@390"));
  assert.ok(phone.length >= 32);
  for (const k of phone) {
    assert.equal(ratchet.density[k]?.minTarget?.min, 40, "ratchet lacks minTarget 40 for " + k);
    assert.ok(m.density[k].minTarget == null || m.density[k].minTarget >= 40, `${k}: smallest control ${m.density[k].minTarget}px`);
  }
});

// X25.58: the runner covers Help, the ? key, templates, Share, a panel of each viz pack and the sandboxed pack; a skipped flow is recorded as a skip with its reason, never counted as a run.
test("the runner has flows for the new surfaces and records skips with a reason", async () => {
  const { FLOWS } = await import("../../scripts/lib/ux-flows.mjs");
  for (const n of ["help:open-from-page", "help:question-mark-key", "templates:install-sample-data-and-use", "share:add-group", "add-panel:table (viz-basic)", "add-panel:markdown (viz-text)", "add-panel:controls (viz-controls)", "add-panel:sandboxed third party pack"]) assert.ok(FLOWS[n], n);
  const m = rv("metrics.json"), ratchet = rv("budget-ratchet.json");
  const skipped = Object.entries(m.tasks).filter(([, v]) => v.skipped);
  assert.ok(skipped.length >= 3);
  for (const [k, v] of skipped) { assert.ok(v.skipped.length > 20, "a skip names its reason: " + k); assert.equal(ratchet.tasks[k], undefined, "a skipped flow has no step budget: " + k); }
  for (const k of Object.keys(m.tasks).filter((x) => /^(help:|templates:|share:|add-panel)/.test(x) && !m.tasks[x].skipped)) assert.ok(ratchet.tasks[k]?.steps?.max, "ratchet has steps for " + k);
});

test("usedRatio ignores the empty tail of the first screen and rises when content is packed tighter (X25.61)", () => {
  const main = { x: 100, y: 50, w: 400, h: 400 };
  const base = { vw: 500, vh: 450, chrome: [], main, chars: 0, controls: 0, fontSizes: [], lineHeights: [], rowHeights: [] };
  const loose = density({ ...base, ink: [{ x: 100, y: 50, w: 400, h: 16 }, { x: 100, y: 130, w: 400, h: 16 }] });
  const tight = density({ ...base, ink: [{ x: 100, y: 50, w: 400, h: 16 }, { x: 100, y: 66, w: 400, h: 16 }] });
  assert.ok(tight.usedRatio > loose.usedRatio);
  assert.equal(tight.usedRatio, 1);
  assert.ok(tight.contentRatio < 0.2); // the empty tail below the content is not counted in usedRatio
});

// harness-viz-controls-wait: a flow step can name a longer wait for its condition; the default stays 12 s, and the panel flows use the long one for the render.
test("a flow step may name a longer wait; the add-panel Apply step does", async () => {
  const { Task } = await import("../../scripts/lib/ux-flows.mjs");
  const waits = [];
  const page = { locator: () => ({ first: () => ({ click: async () => {}, fill: async () => {}, waitFor: async (o) => { waits.push(o.timeout); } }), waitFor: async () => {} }), waitForTimeout: async () => {}, screenshot: async () => Buffer.alloc(0), url: () => "" };
  const t = new Task(page);
  await t.click("a", "plain", "b");
  await t.click("a", "slow", "b", 40000);
  assert.deepEqual(waits, [12000, 40000]);
  const src = readFileSync(new URL("../../scripts/lib/ux-flows.mjs", import.meta.url), "utf8");
  assert.match(src, /data-state=ready\]', 40000\)/, "the Apply step waits for the rendered panel for 40 s");
});
