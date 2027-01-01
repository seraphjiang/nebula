import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { gzipSync } from "node:zlib";
import { fileURLToPath } from "node:url";

// Budgets in gzip bytes. Raise deliberately, never casually. The JS bundle already embeds the CSS
// (needed for adoptStyles), and preact is an external peer so it is not counted.
// M2.8 design system: tokens for two themes, ~35 components, 40 inline icons. Measured 16.6 KB / 7.4 KB gzip at the time of raising.
// M2f SplitPane (separator behaviour, layout store, nav rail and split styles): 19.2 KB / 8.3 KB gzip at the time of raising.
// M8.9 charts (TimeSeries, bars, stat, table, heatmap, FrameViz, unit formatting) are a separate entry, dist/charts.js, loaded only where a chart is
// drawn, so the kit and the shell do not pay for them. It includes its own stylesheet and a second copy of DataTable. Measured 11.1 KB gzip; the
// X21 polish (flatter controls, quiet danger, designed nav states, palette and Home styles, motion tokens): ui.css 8.3 -> 9.9 KB gzip measured, budget 10 KB. The command palette (fuzzy match,
// sections, input forms) is its own entry, dist/palette.js, so the kit entry stays at its old size and only the shell loads it (in the lazy agent chunk).
// X21.4 dist/data.js (data toolbar, range picker, chart panel, workbench, error state, chips; own stylesheet, SplitPane included): 8.9 KB gzip measured, budget 10 KB.
// kit gained 8 --nb-series-N tokens per mode (about +0.3 KB in ui.css).
// UX shell pass: ChatPanel got a multi-line composer, suggested prompts and a send hint (+0.15 KB gzip); index.js 21.14 KB measured, budget 21.5 KB.
// Merge of the X21.7 lanes: Checkbox/Radio/RowMenu/StatusDot and the shell kit link classes. Measured ui.css 10.05 KB, data.js 10.16 KB gzip.
// M9.6 merge (two icons for migration, arrow-right-left and download): data.js 11060 B gzip measured, budget 11.2 KB.
// X25 lanes E/G merged (message icon, Custom range button): data.js 11474 B gzip measured, budget 11.6 KB.
// X25.5/X25.6: dialog sticky footer and viewport sizing, toast placement: ui.css 10.26 KB gzip measured, budget 10.4 KB.
// X25.22 to X25.24 (lane F, merged with main): index.js 22175 B gzip measured (main's changes; lane F does not touch it), budget 21.8 KB; ui.css 10781 B gzip measured
// (the rail tooltip and the tab bar scroll cue are about 0.25 KB of it), budget 10.7 KB.
// X28.2b dist/viz.js (VizHost, fallback panel, data table toggle, downloads, event mapping, CSV with formula escaping; own stylesheet): a separate lazy entry like
// charts, so the kit and the shell do not pay for it. 12220 B gzip measured; it carries its own copies of DataTable, Button, EmptyState and the icons it draws
// (entries do not share code in this build, same as charts.js), budget 12.5 KB.
// X30.1: the help icon (for the Help top bar button) pushes dist/index.js to 22358 B gzip measured (about 35 B of it the icon); budget 22 KB.
// X25.54 (lane C): the 40 px touch rules for switches, checkboxes, the chat input and palette rows on a phone: ui.css 10961 B gzip measured, budget 10.8 KB.
// X39 (observability density: the --nb-obs-* token set in three blocks, .nb-tiles, the dense page margins; index.js embeds the stylesheet): ui.css 11001 to 12263 B gzip measured, index.js 22404 to 23707 B; budgets about 3% above.
const BUDGET = { "dist/index.js": 24.4 * 1024 /* p146a (R197-03/04: log a failed chat block once, find a tab without a selector): 24,911 B gzip measured, 24.3 -> 24.4 KB */ /* p145a (X25.p48-1, X25.p48-3: the tab bar edge fade and scroll-into-view, four nav icons): 24,672 B gzip measured, 24 -> 24.3 KB */, "dist/ui.css": 12.4 * 1024, "dist/charts.js": 12 * 1024, "dist/palette.js": 6 * 1024, "dist/data.js": 12.2 * 1024 /* p145a (same Tabs code and icons, own copy): 12,374 B gzip measured, 12 -> 12.2 KB */ /* p134a (X25.p40-1 print rule for the data toolbar): 12,213 B gzip measured, 11.9 -> 12 KB */ /* X25.p16-9 (ErrorState retry countdown): data.js 11,954 B gzip measured, budget 11.6 -> 11.9 KB */, "dist/viz.js": 13.3 * 1024 /* p145a (same Tabs code and icons, own copy): 13,532 B gzip measured, 13.2 -> 13.3 KB */ /* X25.48: panel tools menu (fixed placement, click-away) and the compact fallback replace the two toolbar buttons */ };

for (const [file, max] of Object.entries(BUDGET)) {
  test(`size budget: ${file} <= ${max} B gzip`, () => {
    const buf = readFileSync(fileURLToPath(new URL(`../${file}`, import.meta.url)));
    const gz = gzipSync(buf, { level: 9 }).length;
    console.log(`  ${file}: ${gz} B gzip (budget ${max})`);
    assert.ok(gz <= max, `${file} is ${gz} B gzip, over budget ${max}`);
  });
}

test("bundle keeps preact external (not inlined)", () => {
  const js = readFileSync(fileURLToPath(new URL("../dist/index.js", import.meta.url)), "utf8");
  assert.match(js, /from"preact/);
  assert.ok(!js.includes("__PREACT"), "preact runtime must not be bundled");
});

test("the charts are not in the kit bundle (lazy: separate entry)", () => {
  const js = readFileSync(fileURLToPath(new URL("../dist/index.js", import.meta.url)), "utf8");
  assert.ok(!js.includes("nbc-legend"), "chart styles belong to dist/charts.js");
});

test("the visualization host is not in the kit bundle and holds no visualization type (lazy: separate entry)", () => {
  const kit = readFileSync(fileURLToPath(new URL("../dist/index.js", import.meta.url)), "utf8");
  assert.ok(!kit.includes("nbv-fallback"), "host styles belong to dist/viz.js");
  const viz = readFileSync(fileURLToPath(new URL("../dist/viz.js", import.meta.url)), "utf8");
  assert.ok(!/nebula\.viz\.[a-z]/.test(viz), "no type id is named in the host (every type is an extension)");
});
