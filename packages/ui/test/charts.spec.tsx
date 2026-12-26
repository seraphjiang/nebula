import { test } from "node:test";
import assert from "node:assert/strict";
import { TimeSeries, BarChart, StatPanel, FrameTable, Heatmap, FrameViz, pickViz, compatibleViz, frameSeries, frameHeat, frameItems, frameStat, formatValue, linePath, downsample, nearestIndex, niceTicks, type FrameLike } from "../src/charts.js";
import { mountShadow, key, click, act, win } from "./harness.js";

const T0 = Date.parse("2026-01-01T00:00:00Z");
const pts = (n: number, f: (i: number) => number, step = 60000) => Array.from({ length: n }, (_, i) => ({ t: T0 + i * step, v: f(i) }));
const A = { name: "cpu{svc=\"a\"}", points: pts(30, (i) => i), unit: "percent" };
const B = { name: "cpu{svc=\"b\"}", points: pts(30, (i) => 30 - i), unit: "percent" };
const tsFrame: FrameLike = { name: "q", meta: { shape: "timeseries" }, fields: [{ name: "time", type: "time" }, { name: "value", type: "number", labels: { svc: "a" } }, { name: "value", type: "number", labels: { svc: "b" } }],
  values: [A.points.map((p) => new Date(p.t).toISOString()), A.points.map((p) => p.v), B.points.map((p) => p.v)] };
const tableFrame: FrameLike = { meta: { shape: "table" }, fields: [{ name: "service", type: "string" }, { name: "count", type: "number" }], values: [["a", "b", "c"], [5, 3, 9]] };

// ---- pure ----
test("formatValue: units scale and read naturally", () => {
  assert.equal(formatValue(0.5, "percentunit"), "50%");
  assert.equal(formatValue(0.25, "s"), "250 ms");
  assert.equal(formatValue(90, "s"), "90 s");
  assert.equal(formatValue(300, "s"), "5 min");
  assert.equal(formatValue(1536, "bytes"), "1.5 KiB");
  assert.equal(formatValue(12000, "reqps"), "12k req/s");
  assert.equal(formatValue(3, "widgets"), "3 widgets");
  assert.equal(formatValue(1234567), "1.23M");
});
test("linePath breaks the line at a gap, downsample keeps spikes, nearestIndex and niceTicks", () => {
  const p = [{ t: 0, v: 1 }, { t: 1, v: 2 }, { t: 2, v: 3 }, { t: 100, v: 4 }, { t: 101, v: 5 }];
  assert.equal((linePath(p, (t) => t, (v) => v).match(/M/g) ?? []).length, 2, "one run before the gap, one after");
  const big = pts(1000, (i) => (i === 500 ? 999 : 1));
  assert.ok(downsample(big, 100).some((q) => q.v === 999), "the spike survives");
  assert.ok(downsample(big, 100).length <= 130);
  assert.equal(nearestIndex(pts(5, (i) => i), T0 + 130000), 2);
  assert.deepEqual(niceTicks(0, 10, 5), [0, 2, 4, 6, 8, 10]);
});
test("frames: series with labels, items, stat, heat grid, viz choice by shape", () => {
  const s = frameSeries(tsFrame);
  assert.equal(s.length, 2);
  assert.equal(s[1]!.name, 'value{svc="b"}');
  assert.equal(s[0]!.points.length, 30);
  assert.deepEqual(frameItems(tableFrame), [{ label: "a", value: 5 }, { label: "b", value: 3 }, { label: "c", value: 9 }]);
  assert.equal(frameStat({ fields: [{ name: "n", type: "number" }], values: [[42]] })?.value, 42);
  assert.equal(pickViz(tsFrame), "timeseries");
  assert.equal(pickViz(tableFrame), "bar");
  assert.equal(pickViz({ fields: [{ name: "n", type: "number" }], values: [[42]] }), "stat");
  assert.equal(pickViz({ meta: { shape: "trace" }, fields: [{ name: "spanId", type: "string" }], values: [["x", "y"]] }), "table");
  assert.equal(pickViz({ fields: [{ name: "a", type: "string" }, { name: "b", type: "string" }], values: [["x"], ["y"]] }), "table");
  assert.ok(compatibleViz(tsFrame).includes("table") && compatibleViz(tsFrame).includes("bar"));
  const heat = frameHeat({ fields: [{ name: "t", type: "time" }, { name: "k", type: "string" }, { name: "v", type: "number" }], values: [[T0, T0, T0 + 60000], ["x", "y", "x"], [1, 2, 3]] })!;
  assert.deepEqual(heat.ys, ["x", "y"]);
  assert.equal(heat.z[0]![1], 3);
  assert.ok(Number.isNaN(heat.z[1]![1]), "no value reported is NaN, not zero");
});

// ---- TimeSeries ----
const svgOf = (m: { q: <T extends Element>(s: string) => T }) => {
  const svg = m.q<SVGSVGElement>('svg[data-testid="plot"]');
  (svg as unknown as { getBoundingClientRect: () => unknown }).getBoundingClientRect = () => ({ left: 0, top: 0, width: 560, height: 220, right: 560, bottom: 220 });
  return svg;
};
const ptr = (el: Element, type: string, clientX: number) => act(() => { el.dispatchEvent(new win.MouseEvent(type, { bubbles: true, clientX, button: 0 }) as never); });

test("TimeSeries: summary, legend toggles series, hidden series leave the chart, all hidden shows a way back", async () => {
  const m = await mountShadow(<TimeSeries series={[A, B]} label="CPU" unit="percent" />);
  const svg = m.q('svg[data-testid="plot"]');
  assert.match(svg.getAttribute("aria-label")!, /CPU: line chart, 2 series, 30 points/);
  assert.match(svg.getAttribute("aria-label")!, /max 29%/);
  assert.equal(m.qa(".nbc-line").length, 2);
  const [la, lb] = m.qa('[data-testid="legend"] button');
  assert.equal(la!.getAttribute("aria-pressed"), "true");
  await click(la!);
  assert.equal(la!.getAttribute("aria-pressed"), "false");
  assert.equal(m.qa(".nbc-line").length, 1);
  await click(m.qa('[data-testid="legend"] button')[1]!);
  assert.equal(m.qa(".nbc-line").length, 0);
  assert.match(m.q('[role="status"]').textContent!, /All series are hidden/);
  await click(m.qa('[data-testid="legend"] button')[0]!);
  assert.equal(m.qa(".nbc-line").length, 1);
  void lb; m.unmount();
});
test("TimeSeries: shift-click isolates one series", async () => {
  const m = await mountShadow(<TimeSeries series={[A, B]} label="CPU" />);
  await act(() => { m.qa('[data-testid="legend"] button')[1]!.dispatchEvent(new win.MouseEvent("click", { bubbles: true, shiftKey: true }) as never); });
  assert.equal(m.qa(".nbc-line").length, 1);
  assert.equal(m.qa('[data-testid="legend"] button')[0]!.getAttribute("aria-pressed"), "false");
  m.unmount();
});
test("TimeSeries: crosshair and tooltip follow the pointer; keyboard steps, Home/End, Escape; live region speaks values", async () => {
  const m = await mountShadow(<TimeSeries series={[A, B]} label="CPU" unit="percent" />);
  const svg = svgOf(m);
  assert.equal(m.q('[data-testid="crosshair"]'), null);
  await ptr(svg, "pointermove", 54 + (560 - 54 - 12) / 2);
  assert.ok(m.q('[data-testid="crosshair"]'));
  assert.match(m.q('[data-testid="tooltip"]').textContent!, /cpu\{svc="a"\}/);
  assert.equal(m.q('[data-testid="tooltip"]').getAttribute("aria-hidden"), "true", "the tooltip is not announced on every pointer move");
  await ptr(svg, "pointerleave", 0);
  assert.equal(m.q('[data-testid="crosshair"]'), null);
  const plot = m.q('[role="group"].nbc-plot');
  await key(plot, "Home");
  assert.match(m.q('.nb-sr[role="status"]').textContent!, /2026-01-01 00:00:00Z: cpu\{svc="a"\} 0%/);
  await key(plot, "ArrowRight");
  assert.match(m.q('.nb-sr[role="status"]').textContent!, /00:01:00Z/);
  await key(plot, "End");
  assert.match(m.q('.nb-sr[role="status"]').textContent!, /29%/);
  await key(plot, "Escape");
  assert.equal(m.q('[data-testid="crosshair"]'), null);
  m.unmount();
});
test("TimeSeries: dragging emits a time range; a tiny drag does not; without onZoom nothing happens", async () => {
  const got: { from: number; to: number }[] = [];
  const m = await mountShadow(<TimeSeries series={[A]} label="CPU" onZoom={(r) => got.push(r)} />);
  const svg = svgOf(m);
  await ptr(svg, "pointerdown", 100); await ptr(svg, "pointermove", 300);
  assert.ok(m.q('[data-testid="selection"]'), "the selection is drawn while dragging");
  await ptr(svg, "pointerup", 300);
  assert.equal(got.length, 1);
  assert.ok(got[0]!.from >= A.points[0]!.t && got[0]!.to <= A.points[29]!.t && got[0]!.from < got[0]!.to);
  assert.equal(m.q('[data-testid="selection"]'), null);
  await ptr(svg, "pointerdown", 200); await ptr(svg, "pointerup", 203);
  assert.equal(got.length, 1, "a click is not a zoom");
  // right to left drag selects the same kind of range
  await ptr(svg, "pointerdown", 400); await ptr(svg, "pointermove", 150); await ptr(svg, "pointerup", 150);
  assert.equal(got.length, 2); assert.ok(got[1]!.from < got[1]!.to);
  m.unmount();
  const m2 = await mountShadow(<TimeSeries series={[A]} label="CPU" />);
  const s2 = svgOf(m2); await ptr(s2, "pointerdown", 100); await ptr(s2, "pointermove", 300);
  assert.equal(m2.q('[data-testid="selection"]'), null, "no onZoom, no selection");
  m2.unmount();
});
test("TimeSeries: keyboard zoom needs two Enters; Escape cancels the first", async () => {
  const got: { from: number; to: number }[] = [];
  const m = await mountShadow(<TimeSeries series={[A]} label="CPU" onZoom={(r) => got.push(r)} />);
  const plot = m.q('[role="group"].nbc-plot');
  await key(plot, "Home"); await key(plot, "Enter"); await key(plot, "Escape"); await key(plot, "End"); await key(plot, "Enter");
  assert.equal(got.length, 0);
  await key(plot, "Home"); await key(plot, "Enter"); await key(plot, "End"); await key(plot, "Enter");
  assert.deepEqual(got, [{ from: A.points[0]!.t, to: A.points[29]!.t }]);
  m.unmount();
});
test("TimeSeries: data table is the accessible fallback and shows formatted values", async () => {
  const m = await mountShadow(<TimeSeries series={[A, B]} label="CPU" />);
  assert.equal(m.q('[data-testid="data-table"]'), null);
  await click(m.q('[data-testid="table-toggle"]'));
  const t = m.q('[data-testid="data-table"]');
  assert.equal(t.querySelectorAll("tbody tr").length, 30);
  assert.equal(t.querySelectorAll("thead th").length, 3);
  assert.match(t.querySelector("tbody tr")!.textContent!, /2026-01-01 00:00:00Z/);
  assert.equal(m.q('[data-testid="table-toggle"]').getAttribute("aria-expanded"), "true");
  m.unmount();
});
test("TimeSeries: kinds render bars and area; empty and many series are handled; colours are tokens only", async () => {
  const bars = await mountShadow(<TimeSeries series={[A, B]} label="x" kind="bars" />);
  assert.ok(bars.qa("svg rect").length >= 60);
  bars.unmount();
  const area = await mountShadow(<TimeSeries series={[A]} label="x" kind="area" />);
  assert.equal(area.qa(".nbc-area").length, 1);
  assert.match(area.q(".nbc-area").getAttribute("d")!, /Z/);
  assert.doesNotMatch(area.q(".nbc-line").getAttribute("d")!, /Z/);
  area.unmount();
  const none = await mountShadow(<TimeSeries series={[]} label="x" />);
  assert.match(none.q('[role="status"]').textContent!, /No time series/);
  none.unmount();
  const many = await mountShadow(<TimeSeries series={Array.from({ length: 30 }, (_, i) => ({ name: "s" + i, points: pts(3, () => i) }))} label="x" />);
  assert.equal(many.qa(".nbc-line").length, 24);
  assert.match(many.shadow.textContent!, /first 24 of 30/);
  const html = many.shadow.innerHTML;
  assert.doesNotMatch(html, /#[0-9a-f]{6}|rgb\(/i, "no literal colours in the markup");
  many.unmount();
});
test("TimeSeries: a gap in the data is a gap in the line", async () => {
  const gapped = { name: "g", points: [...pts(5, () => 1), ...pts(5, () => 2).map((p) => ({ ...p, t: p.t + 3600000 }))] };
  const m = await mountShadow(<TimeSeries series={[gapped]} label="x" />);
  assert.equal((m.q(".nbc-line").getAttribute("d")!.match(/M/g) ?? []).length, 2);
  m.unmount();
});

// ---- other panels ----
test("BarChart: sorted, a real table, units, limit note", async () => {
  const m = await mountShadow(<BarChart label="Requests" items={[{ label: "a", value: 5 }, { label: "b", value: 50 }, { label: "c", value: 20 }]} limit={2} />);
  assert.deepEqual(m.qa("tbody th").map((e) => e.textContent), ["b", "c"]);
  assert.equal(m.qa('[data-testid="bar"]')[0]!.getAttribute("style")?.replace(/\s/g, ""), "width:100%;");
  assert.match(m.shadow.textContent!, /Showing 2 of 3/);
  m.unmount();
  const e = await mountShadow(<BarChart label="x" items={[]} />);
  assert.match(e.q('[role="status"]').textContent!, /No values/);
  e.unmount();
});
test("StatPanel: value with unit, tone from thresholds, no data, aria label", async () => {
  const th = [{ value: 50, tone: "warning" as const }, { value: 90, tone: "danger" as const }];
  const m = await mountShadow(<StatPanel value={95} label="CPU" unit="percent" thresholds={th} />);
  assert.equal(m.q('[data-testid="stat-value"]').textContent, "95%");
  assert.equal(m.q(".nbc-stat").getAttribute("data-tone"), "danger");
  assert.equal(m.q(".nbc-stat").getAttribute("aria-label"), "CPU: 95%");
  m.unmount();
  const lo = await mountShadow(<StatPanel value={10} label="CPU" thresholds={th} spark={pts(10, (i) => i)} />);
  assert.equal(lo.q(".nbc-stat").getAttribute("data-tone"), null);
  assert.ok(lo.q(".nbc-spark"));
  lo.unmount();
  const none = await mountShadow(<StatPanel value={null} label="CPU" />);
  assert.equal(none.q('[data-testid="stat-value"]').textContent, "No data");
  none.unmount();
});
test("FrameTable: headers, number alignment, sort by header, empty", async () => {
  const m = await mountShadow(<FrameTable frame={tableFrame} caption="Counts" />);
  assert.deepEqual(m.qa("thead th").map((e) => e.textContent), ["service", "count"]);
  assert.equal(m.qa("tbody tr").length, 3);
  await click(m.qa("thead th button")[1]!);
  assert.equal(m.qa("tbody tr")[0]!.textContent, "b3", "ascending by count");
  m.unmount();
  const e = await mountShadow(<FrameTable frame={{ fields: [], values: [] }} />);
  assert.match(e.q('[role="status"]').textContent!, /No rows/);
  e.unmount();
});
test("Heatmap: cells carry values, arrow keys move, data table lists every value, NaN cells are skipped", async () => {
  const data = { xs: [T0, T0 + 60000, T0 + 120000], ys: ["x", "y"], z: [[1, 2, 3], [4, NaN, 6]] };
  const m = await mountShadow(<Heatmap data={data} label="Latency" unit="ms" />);
  assert.equal(m.qa('[data-testid="cell"]').length, 5);
  assert.match(m.q('[data-testid="cell"] title').textContent!, /x at 2026-01-01 00:00:00Z: 1 ms/);
  const plot = m.q('[role="group"].nbc-plot');
  await key(plot, "ArrowRight"); await key(plot, "ArrowDown");
  assert.match(m.q('.nb-sr[role="status"]').textContent!, /y at 2026-01-01 00:01:00Z: no value/);
  await click(m.q('[data-testid="table-toggle"]'));
  assert.equal(m.qa('[data-testid="data-table"] tbody tr').length, 3);
  m.unmount();
});

// ---- FrameViz ----
test("FrameViz: picks by shape, several time series frames share one chart, switcher changes the view, empty", async () => {
  const m = await mountShadow(<FrameViz frames={tsFrame} switcher label="CPU" />);
  assert.equal(m.q(".nbc-viz").getAttribute("data-viz"), "timeseries");
  assert.equal(m.qa(".nbc-line").length, 2);
  await click(m.q('.nbc-viz-switch [data-viz="table"]'));
  assert.ok(m.q('[data-testid="viz-table"]'));
  assert.equal(m.q('.nbc-viz-switch [data-viz="table"]').getAttribute("aria-pressed"), "true");
  m.unmount();
  const two = await mountShadow(<FrameViz frames={[tsFrame, { ...tsFrame, name: "other" }]} />);
  assert.equal(two.qa('[data-testid="viz-timeseries"]').length, 1);
  assert.equal(two.qa(".nbc-line").length, 4);
  two.unmount();
  const bar = await mountShadow(<FrameViz frames={tableFrame} />);
  assert.ok(bar.q('[data-testid="viz-bar"]'));
  bar.unmount();
  const stat = await mountShadow(<FrameViz frames={{ fields: [{ name: "n", type: "number", unit: "bytes" }], values: [[2048]] }} />);
  assert.equal(stat.q('[data-testid="stat-value"]').textContent, "2 KiB");
  stat.unmount();
  const none = await mountShadow(<FrameViz frames={[]} />);
  assert.match(none.q('[role="status"]').textContent!, /No data/);
  none.unmount();
  const forced = await mountShadow(<FrameViz frames={tableFrame} viz="table" />);
  assert.ok(forced.q('[data-testid="viz-table"]'));
  forced.unmount();
});
