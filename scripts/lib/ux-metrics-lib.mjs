// Pure functions behind scripts/ux-metrics.mjs (no browser, deterministic; unit tested in tests/unit/ux-metrics.test.mjs).
// Rectangles are {x, y, w, h} in CSS pixels, relative to the viewport.

/** Clip a rectangle to {0,0,vw,vh}; returns null when nothing is left. */
export function clipRect(r, vw, vh) {
  const x1 = Math.max(0, r.x), y1 = Math.max(0, r.y), x2 = Math.min(vw, r.x + r.w), y2 = Math.min(vh, r.y + r.h);
  return x2 > x1 && y2 > y1 ? { x: x1, y: y1, w: x2 - x1, h: y2 - y1 } : null;
}

/** Area of the union of rectangles, exact (coordinate compression). */
export function unionArea(rects) {
  const rs = rects.filter((r) => r && r.w > 0 && r.h > 0);
  if (!rs.length) return 0;
  const xs = [...new Set(rs.flatMap((r) => [r.x, r.x + r.w]))].sort((a, b) => a - b);
  let area = 0;
  for (let i = 0; i + 1 < xs.length; i++) {
    const x1 = xs[i], x2 = xs[i + 1];
    const spans = rs.filter((r) => r.x <= x1 && r.x + r.w >= x2).map((r) => [r.y, r.y + r.h]).sort((a, b) => a[0] - b[0]);
    let covered = 0, end = -Infinity;
    for (const [a, b] of spans) { if (b <= end) continue; covered += b - Math.max(a, end); end = b; }
    area += covered * (x2 - x1);
  }
  return area;
}

/** Share (0..1) of `region` grid cells (cell px square) touched by at least one rectangle: how much of the area carries ink. */
export function occupancy(rects, region, cell = 16) {
  const cols = Math.ceil(region.w / cell), rows = Math.ceil(region.h / cell);
  if (cols <= 0 || rows <= 0) return 0;
  const hit = new Set();
  for (const r of rects) {
    const c = clipRect({ x: r.x - region.x, y: r.y - region.y, w: r.w, h: r.h }, region.w, region.h);
    if (!c) continue;
    for (let cy = Math.floor(c.y / cell); cy <= Math.floor((c.y + c.h - 1e-6) / cell); cy++)
      for (let cx = Math.floor(c.x / cell); cx <= Math.floor((c.x + c.w - 1e-6) / cell); cx++) hit.add(cy * cols + cx);
  }
  return hit.size / (cols * rows);
}

export const median = (a) => { if (!a.length) return 0; const s = [...a].sort((x, y) => x - y), m = s.length >> 1; return s.length % 2 ? s[m] : (s[m - 1] + s[m]) / 2; };
export const round = (n, d = 2) => Math.round(n * 10 ** d) / 10 ** d;

/**
 * Density figures from raw page facts.
 *  raw: { vw, vh, chrome: rect[], main: rect, ink: rect[] (text, control and graphic rectangles, any position),
 *         chars, controls, fontSizes: number[], lineHeights: number[], rowHeights: number[] }
 * contentRatio is the share of the whole viewport that is main-area ink cells; chromeShare is nav, top bar and panels.
 */
export function density(raw) {
  const { vw, vh } = raw, view = vw * vh;
  const chrome = raw.chrome.map((r) => clipRect(r, vw, vh)).filter(Boolean);
  const chromeShare = unionArea(chrome) / view;
  const main = clipRect(raw.main, vw, vh) ?? { x: 0, y: 0, w: 0, h: 0 };
  const occ = occupancy(raw.ink, main);
  const mainShare = (main.w * main.h) / view;
  const contentRatio = mainShare * occ;
  // X25.61 (R56-03): usedRatio = share of the USED part of the main area that carries ink; the used part runs from the top of main to the lowest ink in the first screen.
  // contentRatio falls when denser panels (X39) leave more empty first screen below the content; usedRatio does not count that empty tail, so it rises when the content is packed tighter.
  const inkBottom = Math.max(main.y, ...raw.ink.map((r) => Math.min(main.y + main.h, vh, r.y + r.h)));
  const used = { x: main.x, y: main.y, w: main.w, h: Math.max(0, inkBottom - main.y) };
  const usedRatio = used.h > 0 ? occupancy(raw.ink, used) : 0;
  return {
    viewport: `${vw}x${vh}`,
    chromeShare: round(chromeShare), mainShare: round(mainShare), inkOccupancy: round(occ),
    contentRatio: round(contentRatio), usedRatio: round(usedRatio), usedHeight: Math.round(used.h), emptyShare: round(Math.max(0, 1 - chromeShare - contentRatio)),
    chars: raw.chars, controls: raw.controls,
    minFont: raw.fontSizes.length ? Math.min(...raw.fontSizes) : 0,
    medianFont: round(median(raw.fontSizes), 1),
    lineHeight: round(median(raw.lineHeights), 1),
    rowHeight: round(median(raw.rowHeights), 1),
    // X39: how many rows of this height fit between the first row and the bottom of the viewport (the capacity of a first screen, whatever the data has)
    rowsPerScreen: raw.rowHeights.length && raw.firstRowTop != null && median(raw.rowHeights) > 0 ? Math.max(0, Math.floor((vh - raw.firstRowTop) / median(raw.rowHeights))) : 0,
    charsPerControl: raw.controls ? round(raw.chars / raw.controls, 1) : null,
  };
}

/** Density class: sparse below 0.30 content ratio and under 250 chars, dense above 0.62 or over 2600 chars or under 22 px rows with 60+ controls. */
export function densityClass(d) {
  if (d.contentRatio < 0.3 && d.chars < 250) return "sparse";
  if (d.contentRatio > 0.62 || d.chars > 2600 || (d.controls > 60 && d.rowHeight > 0 && d.rowHeight < 22)) return "dense";
  return "balanced";
}

/**
 * Navigation effort of one task. steps: [{kind: "click"|"type"|"key"|"decision", label, ms}] where ms is the time from the
 * action until the page showed the expected result (0 when nothing was awaited).
 */
export function effort(steps) {
  const by = (k) => steps.filter((s) => s.kind === k).length;
  return {
    steps: steps.length, clicks: by("click"), typed: by("type"), keys: by("key"), decisions: by("decision"),
    ms: Math.round(steps.reduce((a, s) => a + (s.ms || 0), 0)),
    path: steps.map((s) => s.label).join(" > "),
  };
}

/** Combine repeated runs of the same task: steps from the first run (they are deterministic), median time. */
export function combineRuns(runs) {
  const base = effort(runs[0]);
  return { ...base, ms: Math.round(median(runs.map((r) => effort(r).ms))), runs: runs.length };
}

/** Compare measured numbers against a budget; returns the list of violations (empty when within budget). */
export function checkBudget(measured, budget) {
  const out = [];
  for (const [k, rule] of Object.entries(budget)) {
    const v = measured[k];
    if (v == null) continue;
    if (rule.max != null && v > rule.max) out.push({ key: k, value: v, limit: `<= ${rule.max}` });
    if (rule.min != null && v < rule.min) out.push({ key: k, value: v, limit: `>= ${rule.min}` });
  }
  return out;
}

const cell = (v) => (v == null ? "n/a" : String(v));
/** Markdown table of the density figures: results = {screenName: density}. */
export function densityTable(results) {
  const head = "| Screen | Viewport | Content | Used | Chrome | Empty | Chars | Controls | Min font | Min target | Row h | Rows/screen | Class |\n|---|---|---|---|---|---|---|---|---|---|---|---|---|";
  const rows = Object.entries(results).map(([n, d]) => `| ${n} | ${d.viewport} | ${pct(d.contentRatio)} | ${d.usedRatio == null ? "n/a" : pct(d.usedRatio)} | ${pct(d.chromeShare)} | ${pct(d.emptyShare)} | ${d.chars} | ${d.controls} | ${d.minFont}px | ${d.minTarget == null ? "-" : d.minTarget + "px"} | ${cell(d.rowHeight)} | ${d.rowsPerScreen || "n/a"} | ${densityClass(d)} |`);
  return [head, ...rows].join("\n");
}
const pct = (v) => Math.round(v * 100) + "%";

/** Markdown table of task effort: results = {taskName: effort}. */
export function effortTable(results) {
  const head = "| Task | Steps | Clicks | Typed | Keys | Decisions | Time to result | Path |\n|---|---|---|---|---|---|---|---|";
  const rows = Object.entries(results).map(([n, e]) => `| ${n} | ${e.steps} | ${e.clicks} | ${e.typed} | ${e.keys} | ${e.decisions} | ${e.ms} ms | ${e.path} |`);
  return [head, ...rows].join("\n");
}
