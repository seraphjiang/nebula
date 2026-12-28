// nebula.viz-basic: contract (manifest, schemas, defaults, registration), every type against its fixtures, and each type's behaviour.
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readdirSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import Ajv2020 from "ajv/dist/2020.js";
import type { Frame } from "@nebula/sdk";
import { act, click, fire, key, mountType, update } from "./harness";
import timeseries, { defaults as tsDef, stack } from "../web/src/timeseries";
import bar, { defaults as barDef } from "../web/src/bar";
import pie, { arc, defaults as pieDef } from "../web/src/pie";
import stat, { defaults as statDef, sparkPath } from "../web/src/stat";
import gauge from "../web/src/gauge";
import goal from "../web/src/goal";
import { gaugeDefaults, goalDefaults } from "../web/src/meter";
import table, { defaults as tableDef } from "../web/src/table";
import heatmap, { defaults as heatDef, gridOf, gridOfFrames } from "../web/src/heatmap";
import pack, { TYPES } from "../web/src/index";
import { withDefaults } from "../web/src/runtime";
import { categoriesOf, reduce, seriesOf, toneOf } from "../web/src/common";

const pk = process.env.VIZ_PACK_DIR!; // set by run.mjs (the bundle lives in a build directory)
const rd = (p: string) => JSON.parse(readFileSync(join(pk, p), "utf8"));
const manifest = rd("nebula.json");
const fx = (type: string, name: string): Frame => rd(`fixtures/${type}/${name}.frame.json`);
const DEFAULTS: Record<string, unknown> = { timeseries: tsDef, bar: barDef, pie: pieDef, stat: statDef, gauge: gaugeDefaults, goal: goalDefaults, table: tableDef, heatmap: heatDef };
const IMPL = { timeseries, bar, pie, stat, gauge, goal, table, heatmap };
const TYPE_IDS = Object.keys(IMPL);

// ---------------- contract ----------------
test("nebula.json is generated from the type folders and is valid against the manifest schema", () => {
  execFileSync(process.execPath, [join(pk, "gen-manifest.mjs"), "--check"], { stdio: "pipe" });
  const schema = JSON.parse(readFileSync(resolve(pk, "../../schema/extension.manifest.schema.json"), "utf8"));
  const validate = new Ajv2020({ strict: false, allErrors: true }).compile(schema);
  assert.equal(validate(manifest), true, JSON.stringify(validate.errors));
  assert.deepEqual(manifest.permissions, ["viz:render"], "a pack asks only for viz:render");
});
test("every declared type has an implementation and the other way round; ids are unique and versioned", () => {
  const ids = manifest.contributes.visualizations.map((v: { id: string }) => v.id);
  assert.deepEqual([...ids].sort(), Object.keys(TYPES).sort());
  assert.equal(new Set(ids).size, ids.length);
  for (const v of manifest.contributes.visualizations) { assert.match(v.version, /^\d+\.\d+\.\d+$/); assert.equal(v.engines.viz, "^1.0.0"); assert.ok(v.optionsSchema && v.editorSchema); }
});
test("each type folder has options and editor schemas, a preview and fixtures; the options schema is valid and its defaults equal the code defaults", () => {
  const meta = new Ajv2020({ strict: false });
  for (const t of TYPE_IDS) {
    for (const f of ["options.schema.json", "editor.schema.json", "preview.png", "type.json"]) assert.ok(readFileSync(join(pk, "web/src", t, f)).length > 10, `${t}/${f}`);
    const schema = rd(`web/src/${t}/options.schema.json`);
    assert.ok(meta.validateSchema(schema), `${t} options schema is a valid schema`);
    const fromSchema = (s: { properties: Record<string, { default?: unknown; properties?: Record<string, { default?: unknown }> }> }) => Object.fromEntries(Object.entries(s.properties).map(([k, v]) => [k, v.default]));
    assert.deepEqual(fromSchema(schema), DEFAULTS[t], `${t}: schema defaults equal TS defaults`);
    assert.equal(new Ajv2020({ strict: false }).compile(schema)(DEFAULTS[t]), true, `${t}: defaults validate`);
    assert.equal(new Ajv2020({ strict: false }).compile(schema)({ nope: 1 }), false, `${t}: unknown option refused`);
    const preview = readFileSync(join(pk, "web/src", t, "preview.png")); assert.deepEqual([...preview.subarray(0, 4)], [0x89, 0x50, 0x4e, 0x47], `${t} preview is a png`); assert.ok(preview.length < 20000, `${t} preview is small`);
    assert.ok(readdirSync(join(pk, "fixtures", t)).some((f) => f.endsWith(".frame.json")));
  }
  // editor fields point at real options
  for (const t of TYPE_IDS) {
    const props = Object.keys(rd(`web/src/${t}/options.schema.json`).properties);
    for (const s of rd(`web/src/${t}/editor.schema.json`).sections) for (const f of s.fields) assert.ok(props.includes(f.path.split("/")[1]), `${t}: ${f.path} is an option`);
  }
});
test("withDefaults fills missing options and ignores values of the wrong type", () => {
  assert.deepEqual(withDefaults(tsDef, {}), tsDef);
  const o = withDefaults(tsDef, { mode: "area", lineWidth: "fat", legend: { show: false }, extra: 1 }) as typeof tsDef & { extra: number };
  assert.equal(o.mode, "area"); assert.equal(o.lineWidth, 2); assert.equal(o.legend.show, false); assert.equal(o.extra, 1);
  assert.deepEqual(withDefaults(tsDef, null), tsDef);
  assert.deepEqual(withDefaults(tsDef, { thresholds: "x" }).thresholds, []);
});
test("activate registers every type through ctx.viz and disposes them; a host without ctx.viz is fine", async () => {
  const reg: string[] = [], gone: string[] = [];
  const viz = { register: (id: string) => { reg.push(id); return { dispose: () => gone.push(id) }; } };
  const d = await pack.activate({ viz } as never) as { dispose(): void };
  assert.deepEqual(reg.sort(), Object.keys(TYPES).sort());
  d.dispose(); assert.equal(gone.length, reg.length);
  assert.equal(await pack.activate({} as never), undefined);
});

// ---------------- every type against its fixtures ----------------
const LITERAL = /#[0-9a-f]{3,8}\b|rgba?\(|hsla?\(/i;
for (const t of TYPE_IDS) {
  const impl = (IMPL as Record<string, typeof timeseries>)[t]!;
  const names = readdirSync(join(pk, "fixtures", t)).map((f) => f.replace(".frame.json", ""));
  test(`${t}: mounts with {} options on each fixture, updates, resizes, exports and destroys cleanly`, async () => {
    for (const n of names) {
      const m = mountType(impl, [fx(t, n)], {});
      assert.ok(m.html().length > 0, `${t}/${n} rendered`);
      assert.ok(!LITERAL.test(m.html()), `${t}/${n}: no literal colours in the markup`);
      m.inst.resize({ width: 0, height: 0 }); assert.doesNotThrow(() => m.inst.update({ size: { width: 0, height: 0 } }));
      m.inst.resize({ width: 1600, height: 900 }); m.inst.resize({ width: 280, height: 160 });
      await act(() => { m.inst.update({ input: { frames: [] } }); });
      assert.ok(m.html().length > 0);
      m.inst.destroy(); m.inst.destroy();
      assert.equal(m.qa("[data-nbv]").length, 0, "destroy removes the view");
    }
  });
  test(`${t}: empty and missing frames show a status message, saved options of the wrong type do not throw`, () => {
    for (const fr of [[fx(t, "empty")], []]) { const m = mountType(impl, fr, { mode: 5, limit: "x", legend: 3 }); assert.ok(m.qa("[role=status]").length >= 1, `${t}: status`); m.inst.destroy(); }
  });
  test(`${t}: the first focusable element or group has an accessible name`, () => {
    const m = mountType(impl, [fx(t, names.find((n) => n !== "empty")!)], {});
    const el = m.q("[tabindex='0'], button, [role=group]");
    assert.ok(el, "a focus stop exists");
    assert.ok((el.getAttribute("aria-label") ?? el.textContent ?? "").length > 3, `${t} focus stop is named`);
    m.inst.destroy();
  });
}
test("export: svg for drawing types, json options for all, other kinds refused", async () => {
  const m = mountType(timeseries, [fx("timeseries", "wide")], {});
  const svg = await m.inst.export("svg"); assert.equal(svg.type, "image/svg+xml"); assert.match(await svg.text(), /^<svg[^>]+xmlns=/);
  assert.equal(JSON.parse(await (await m.inst.export("json")).text()).constructor, Object);
  await assert.rejects(m.inst.export("png")); await assert.rejects(m.inst.export("csv"));
  const t = mountType(table, [fx("table", "categories")], {});
  await assert.rejects(t.inst.export("svg"), "the table offers no svg");
});

// ---------------- common ----------------
test("seriesOf: wide frames give one series per number column, long frames one per string value", () => {
  assert.equal(seriesOf([fx("timeseries", "wide")]).length, 3);
  const long = seriesOf([fx("heatmap", "long")]); assert.deepEqual(long.map((s) => s.name), ["api", "web", "db"]); assert.equal(long[0]!.points.length, 8);
});
test("categoriesOf: columns as series, a split field pivots, time x keeps order", () => {
  const c = categoriesOf(fx("bar", "categories")); assert.deepEqual(c.cats, ["checkout", "cart", "search", "payment", "email"]); assert.equal(c.series.length, 2);
  const split = categoriesOf({ fields: [{ name: "svc", type: "string" }, { name: "lvl", type: "string" }, { name: "n", type: "number" }], values: [["a", "a", "b"], ["x", "y", "x"], [1, 2, 3]] }, { seriesField: "lvl" });
  assert.deepEqual(split.series.map((s) => [s.name, s.values]), [["x", [1, 3]], ["y", [2, 0]]]);
  assert.equal(categoriesOf(fx("bar", "timeseries")).timeX, true);
});
test("reduce and toneOf", () => {
  const v = [3, 1, 2];
  assert.deepEqual(["last", "first", "mean", "min", "max", "sum", "count"].map((r) => reduce(v, r as never)), [2, 3, 2, 1, 3, 6, 3]);
  assert.ok(Number.isNaN(reduce([], "last")));
  const th = [{ value: 50, tone: "warning" as const }, { value: 90, tone: "danger" as const }];
  assert.deepEqual([10, 50, 95].map((x) => toneOf(x, th)), [undefined, "warning", "danger"]);
});

// ---------------- timeseries ----------------
test("timeseries: line chart draws one path per series, legend hides and shows (Shift solos)", async () => {
  const m = mountType(timeseries, [fx("timeseries", "wide")]);
  assert.equal(m.qa("path.nbc-line").length, 3); assert.equal(m.qa("path.nbc-area").length, 0);
  // P9-17: the legend names a series by its label value, not value{svc="api"}
  assert.equal(m.qa("[data-series^='value{']").length, 0, "no legend entry reads value{...}");
  const btn = m.q("[data-series='api']"); await click(btn);
  assert.equal(m.qa("path.nbc-line").length, 2); assert.equal(btn.getAttribute("aria-pressed"), "false");
  await fire(m.q("[data-series='web']"), "click", { shiftKey: true });
  assert.equal(m.qa("path.nbc-line").length, 1, "shift shows only this series");
});
test("timeseries: area mode, step interpolation, line width, thresholds, fixed axis, legend off", () => {
  const a = mountType(timeseries, [fx("timeseries", "wide")], { mode: "area" }); assert.equal(a.qa("path.nbc-area").length, 3);
  const s = mountType(timeseries, [fx("timeseries", "wide")], { interpolation: "step", lineWidth: 4 });
  const d = s.q("path.nbc-line").getAttribute("d")!; assert.ok(/H[\d.]+V[\d.]+/.test(d), "step path uses H and V"); assert.equal(s.q("path.nbc-line").getAttribute("style"), "stroke-width: 4px;");
  const t = mountType(timeseries, [fx("timeseries", "wide")], { thresholds: [{ value: 60, tone: "danger" }] });
  assert.equal(t.qa("[data-testid=threshold]").length, 1); assert.match(t.q("[data-testid=threshold]").getAttribute("stroke")!, /--nb-danger/);
  const f = mountType(timeseries, [fx("timeseries", "wide")], { min: 0, max: 200, legend: { show: false } });
  assert.equal(f.qa("[data-testid=legend]").length, 0); assert.ok(f.qa(".nbc-tick").some((x) => x.textContent === "200%"));
});
test("timeseries: stacked and percent bands add up", () => {
  const ser = seriesOf([fx("timeseries", "wide")]);
  const st = stack(ser, false); const t0 = st.map((b) => b[0]!); assert.equal(t0[0]!.lo, 0); assert.equal(t0[1]!.lo, t0[0]!.hi);
  const top = st[2]![5]!.hi; assert.ok(Math.abs(top - ser.reduce((s, x) => s + x.points[5]!.v, 0)) < 1e-9);
  assert.ok(Math.abs(stack(ser, true)[2]![7]!.hi - 100) < 1e-9, "percent tops out at 100");
  const m = mountType(timeseries, [fx("timeseries", "wide")], { stacking: "percent" });
  assert.equal(m.q("[data-testid=viz-timeseries]").getAttribute("data-stacking"), "percent"); assert.ok(m.qa(".nbc-tick").some((x) => x.textContent === "100%"));
});
test("timeseries: keyboard inspects values, Enter emits click, Shift+Enter twice emits a time brush, no brush from a click", async () => {
  const m = mountType(timeseries, [fx("timeseries", "wide")]);
  const plot = m.q(".nbc-plot");
  await key(plot, "End"); assert.match(m.q("[role=status]").textContent!, /api/);
  await key(plot, "Enter"); assert.equal(m.events.at(-1)!.type, "click");
  const sel = (m.events.at(-1) as { selection: { fields: Record<string, unknown>; timeRange: { from: number; to: number } } }).selection;
  assert.ok(sel.fields.time && sel.timeRange.to > sel.timeRange.from);
  await key(plot, "Home"); await key(plot, "Enter", { shiftKey: true }); await key(plot, "End"); await key(plot, "Enter", { shiftKey: true });
  const b = m.events.at(-1) as { type: string; axis: string; from: number; to: number }; assert.deepEqual([b.type, b.axis], ["brush", "time"]); assert.ok(b.to > b.from);
  const before = m.events.length; await key(plot, "Escape"); assert.equal(m.events.length, before);
});
test("timeseries: long frames split by a string column become series; many series are capped with a note", () => {
  assert.equal(mountType(timeseries, [fx("heatmap", "long")]).qa("path.nbc-line").length, 3);
  const many: Frame = { meta: { shape: "timeseries" }, fields: [{ name: "time", type: "time" }, ...Array.from({ length: 30 }, (_, i) => ({ name: "s" + i, type: "number" as const }))], values: [["2026-01-01T00:00:00Z", "2026-01-01T00:01:00Z"], ...Array.from({ length: 30 }, (_, i) => [i, i + 1])] };
  const m = mountType(timeseries, [many]); assert.equal(m.qa("path.nbc-line").length, 24); assert.match(m.text(), /Showing the first 24 of 30/);
});

// ---------------- bar ----------------
test("bar: vertical one rect per category and series; horizontal is a table with a row per category; sorted largest first", () => {
  const v = mountType(bar, [fx("bar", "categories")], { sort: false }); assert.equal(v.qa("rect[data-testid=bar]").length, 10);
  const h = mountType(bar, [fx("bar", "categories")], { orientation: "horizontal", valueField: "requests" });
  assert.equal(h.qa("tbody tr").length, 5); assert.equal(h.q("tbody th").textContent, "checkout");
  const s = mountType(bar, [{ fields: [{ name: "k", type: "string" }, { name: "n", type: "number" }], values: [["a", "b", "c"], [1, 9, 5]] }], { orientation: "horizontal" });
  assert.deepEqual(s.qa("tbody th").map((x) => x.textContent), ["b", "c", "a"]);
});
test("bar: stacked draws bars on top of each other; percent shows %; limit and note", () => {
  const st = mountType(bar, [fx("bar", "categories")], { stacking: "stacked", sort: false });
  const r = st.qa("rect[data-testid=bar]"); assert.equal(r.length, 10);
  assert.equal(r[0]!.getAttribute("x"), r[1]!.getAttribute("x"), "stacked bars share the x position");
  const p = mountType(bar, [fx("bar", "categories")], { stacking: "percent" }); assert.ok(p.qa(".nbc-tick").some((x) => x.textContent === "100%"));
  const l = mountType(bar, [fx("bar", "categories")], { limit: 2 }); assert.equal(l.qa("rect[data-testid=bar]").length, 4); assert.match(l.text(), /Showing 2 of 5/);
  const g = mountType(bar, [fx("bar", "categories")], { stacking: "none", sort: false, legend: { show: true } });
  assert.notEqual(g.qa("rect[data-testid=bar]")[0]!.getAttribute("x"), g.qa("rect[data-testid=bar]")[1]!.getAttribute("x"), "grouped bars sit side by side");
  assert.equal(g.qa("[data-testid=legend] li").length, 2);
});
test("bar: time buckets keep their order; keyboard moves between bars and Enter emits the category", async () => {
  const t = mountType(bar, [fx("bar", "timeseries")], { valueField: "value" }); assert.equal(t.qa("rect[data-testid=bar]").length, 30);
  const m = mountType(bar, [fx("bar", "categories")], { sort: false }); const plot = m.q(".nbc-plot");
  await key(plot, "ArrowRight"); await key(plot, "ArrowRight"); assert.match(m.q("[role=status]").textContent!, /^cart/);
  await key(plot, "Enter"); const e = m.events.at(-1) as { selection: { fields: Record<string, unknown> } }; assert.equal(e.selection.fields.service, "cart");
  const h = mountType(bar, [fx("bar", "categories")], { orientation: "horizontal", sort: false }); await key(h.q(".nbc-plot"), "ArrowDown"); await key(h.q(".nbc-plot"), "Enter");
  assert.equal((h.events.at(-1) as { selection: { fields: Record<string, unknown> } }).selection.fields.service, "checkout");
  await click(h.qa("tbody tr")[3]!); assert.equal((h.events.at(-1) as { selection: { fields: Record<string, unknown> } }).selection.fields.service, "payment");
});

// ---------------- pie ----------------
test("pie: arcs add up, a full circle is closed, slices fold into Other, legend has name, value and percent", () => {
  assert.match(arc(50, 50, 40, 20, 0, Math.PI / 2), /^M50\.00 10\.00A40 40 0 0 1 90\.00 50\.00L70\.00 50\.00A20 20 0 0 0 50\.00 30\.00Z$/);
  assert.ok(arc(50, 50, 40, 0, 0, Math.PI * 2).endsWith("Z"));
  const m = mountType(pie, [fx("pie", "categories")], { valueField: "requests" }); assert.equal(m.qa("[data-testid=slice]").length, 5);
  assert.match(m.q("[data-testid=legend] li").textContent!, /checkout.*920.*40\.1%/);
  const o = mountType(pie, [fx("pie", "categories")], { valueField: "requests", limit: 3 });
  assert.equal(o.qa("[data-testid=slice]").length, 3); assert.match(o.q("[data-testid=legend]").textContent!, /Other/);
  const one = mountType(pie, [{ fields: [{ name: "k", type: "string" }, { name: "n", type: "number" }], values: [["only"], [5]] }]); assert.equal(one.qa("[data-testid=slice]").length, 1);
  assert.match(mountType(pie, [{ fields: [{ name: "k", type: "string" }, { name: "n", type: "number" }], values: [["z"], [0]] }]).text(), /No positive values/);
});
test("pie: donut hole and pie, click on a slice or its legend row and keyboard emit the slice", async () => {
  const d = mountType(pie, [fx("pie", "categories")], { donut: 0.6 }); assert.match(d.q("[data-testid=slice]").getAttribute("d")!, /A\d+(\.\d+)? \d+(\.\d+)? 0 \d 0/);
  const p = mountType(pie, [fx("pie", "categories")], { donut: 0 }); assert.ok(!/ 0 \d 0 /.test(p.q("[data-testid=slice]").getAttribute("d")!));
  await click(p.qa("[data-testid=slice]")[1]!); assert.equal((p.events.at(-1) as { selection: { fields: Record<string, unknown> } }).selection.fields.service, "cart");
  await click(p.qa("[data-testid=legend] button")[2]!); assert.equal((p.events.at(-1) as { selection: { fields: Record<string, unknown> } }).selection.fields.service, "search");
  const plot = p.q(".nbc-plot"); await key(plot, "ArrowRight"); await key(plot, "Enter"); assert.equal((p.events.at(-1) as { selection: { fields: Record<string, unknown> } }).selection.fields.service, "checkout");
});

// ---------------- stat ----------------
test("stat: reducers, unit, prefix and suffix, thresholds colour, one tile per series, sparkline", async () => {
  const m = mountType(stat, [fx("stat", "one")]); assert.equal(m.q("[data-testid=stat-value]").textContent, "184 ms");
  const ts = mountType(stat, [fx("stat", "timeseries")], { reducer: "max" }); assert.equal(ts.qa("[data-testid=stat-tile]").length, 3);
  assert.equal(ts.qa("svg path.nbc-spark").length, 3); assert.equal(mountType(stat, [fx("stat", "timeseries")], { sparkline: false }).qa("svg").length, 0);
  assert.equal(mountType(stat, [fx("stat", "timeseries")], { maxTiles: 2 }).qa("[data-testid=stat-tile]").length, 2);
  const u = mountType(stat, [fx("stat", "one")], { unit: "s", prefix: "~", suffix: "!" }); assert.match(u.q("[data-testid=stat-value]").textContent!, /^~.*!$/);
  const th = mountType(stat, [fx("stat", "one")], { thresholds: [{ value: 100, tone: "warning" }, { value: 500, tone: "danger" }], colorMode: "background" });
  assert.equal(th.q("[data-testid=stat-tile]").getAttribute("data-tone"), "warning"); assert.equal(th.q("[data-testid=stat-tile]").getAttribute("data-mode"), "background");
  await click(m.q("[data-testid=stat-tile]")); assert.equal((m.events.at(-1) as { selection: { fields: Record<string, unknown> } }).selection.fields.value, 184);
  assert.match(sparkPath([{ t: 0, v: 1 }, { t: 10, v: 3 }]), /^M0\.0 22\.0L100\.0 2\.0$/);
});
test("stat: no data message", () => assert.match(mountType(stat, [fx("stat", "empty")]).text(), /No data/));

// ---------------- gauge and goal ----------------
test("gauge: value, scale, tone from thresholds, arc length follows the value and clamps", () => {
  const f: Frame = { fields: [{ name: "cpu", type: "number", unit: "percent" }], values: [[75]] };
  const m = mountType(gauge, [f], { thresholds: [{ value: 70, tone: "warning" }] });
  assert.equal(m.q("[data-testid=viz-gauge]").getAttribute("data-tone"), "warning"); assert.equal(m.q("[data-testid=stat-value]").textContent, "75%");
  assert.match(m.q("[data-testid=viz-gauge]").getAttribute("aria-label")!, /75%.*from 0%? to 100%/);
  const len = (v: number, o: object = {}) => mountType(gauge, [{ fields: [{ name: "x", type: "number" }], values: [[v]] }], o).q("[data-testid=gauge-value]")?.getAttribute("d") ?? "";
  assert.notEqual(len(25), len(75)); assert.equal(len(500), len(100), "above max clamps"); assert.equal(len(-5), "", "below min draws no value arc");
  assert.ok(mountType(gauge, [f], { style: "half" }).q("[data-testid=gauge-value]"));
  assert.match(mountType(gauge, [fx("gauge", "empty")]).text(), /No value/);
});
test("goal: percent of target, fill width, vertical, done turns success", () => {
  const f: Frame = { fields: [{ name: "sales", type: "number" }], values: [[40]] };
  const m = mountType(goal, [f], { target: 200 });
  assert.equal(m.q("[data-testid=goal-percent]").textContent, "20%"); assert.match(m.q("[data-testid=goal-fill]").getAttribute("style")!, /width: 20%/);
  assert.match(m.q("[data-testid=viz-goal]").getAttribute("aria-label")!, /40 of 200, 20%/);
  assert.match(mountType(goal, [f], { target: 200, orientation: "vertical" }).q("[data-testid=goal-fill]").getAttribute("style")!, /height: 20%/);
  assert.equal(mountType(goal, [{ fields: [{ name: "s", type: "number" }], values: [[250]] }], { target: 200 }).q("[data-testid=viz-goal]").getAttribute("data-tone"), "success");
  assert.match(mountType(goal, [f], { target: 200 }).q("[data-testid=goal-fill]").getAttribute("style")!, /background/);
  assert.equal(mountType(goal, [f], { showPercent: false }).qa("[data-testid=goal-percent]").length, 0);
});

// ---------------- table ----------------
test("table: renders every column, sorts on a header press (asc, desc, off), numbers right aligned with units", async () => {
  const m = mountType(table, [fx("table", "categories")]);
  assert.deepEqual(m.qa("thead th").map((x) => x.textContent!.trim().replace(/[\u25B2\u25BC]/g, "").trim()), ["service", "requests", "errors"]);
  assert.equal(m.qa("tbody tr").length, 5); assert.ok(m.qa("tbody td")[1]!.className.includes("num")); assert.match(m.qa("tbody td")[1]!.textContent!, /920 req\/s/);
  const first = () => m.qa("tbody tr")[0]!.textContent!;
  await click(m.q("[data-testid='sort-errors']")); assert.match(first(), /email/); assert.equal(m.qa("thead th")[2]!.getAttribute("aria-sort"), "ascending");
  await click(m.q("[data-testid='sort-errors']")); assert.match(first(), /search/); assert.equal(m.qa("thead th")[2]!.getAttribute("aria-sort"), "descending");
  await click(m.q("[data-testid='sort-errors']")); assert.match(first(), /checkout/); assert.equal(m.qa("thead th")[2]!.getAttribute("aria-sort"), null);
  assert.equal(mountType(table, [fx("table", "categories")], { sortable: false }).qa("button").length, 0);
});
test("table: pages, totals row, hidden columns, row click emits the whole row", async () => {
  const rows = Array.from({ length: 60 }, (_, i) => i);
  const big: Frame = { fields: [{ name: "i", type: "number" }, { name: "name", type: "string" }], values: [rows, rows.map((i) => "n" + i)] };
  const m = mountType(table, [big], { pageSize: 25, totals: true });
  assert.equal(m.qa("tbody tr").length, 25); assert.match(m.text(), /1 to 25 of 60/);
  assert.equal(m.q("[data-testid=total]").textContent, "1770");
  await click(m.q("[data-testid=next]")); assert.match(m.q("tbody tr").textContent!, /^25/); await click(m.q("[data-testid=next]")); assert.equal(m.qa("tbody tr").length, 10);
  assert.equal(m.q<HTMLButtonElement>("[data-testid=next]").disabled, true); await click(m.q("[data-testid=prev]")); assert.match(m.text(), /26 to 50 of 60/);
  const h = mountType(table, [fx("table", "categories")], { hidden: ["errors"] }); assert.equal(h.qa("thead th").length, 2);
  await click(h.qa("tbody tr")[1]!); const s = (h.events.at(-1) as { selection: { fields: Record<string, unknown>; row: number } }).selection; assert.equal(s.row, 1); assert.deepEqual(s.fields, { service: "cart", requests: 640, errors: 4 });
  assert.match(mountType(table, [{ ...big, meta: { truncated: true } }]).text(), /cut by the row limit/);
});
test("table: values are text, not markup (no injection)", () => {
  const m = mountType(table, [{ fields: [{ name: "x", type: "string" }], values: [["<img src=x onerror=alert(1)>"]] }]);
  assert.equal(m.qa("img").length, 0); assert.match(m.q("tbody td").textContent!, /<img/);
});

// ---------------- heatmap ----------------
test("heatmap: grid from long frames, cell count, log scale and fixed range, categorical axes, title per cell", () => {
  const g = gridOf(fx("heatmap", "long"))!; assert.equal(g.xs.length, 8); assert.deepEqual(g.ys, ["api", "web", "db"]); assert.equal(g.z.length, 3);
  const m = mountType(heatmap, [fx("heatmap", "long")]); assert.equal(m.qa("[data-testid=cell]").length, 24); assert.match(m.q("[data-testid=cell] title").textContent!, /api at 2026-01-01.*ms/);
  assert.equal(mountType(heatmap, [fx("heatmap", "long")], { scale: "log" }).q("[data-testid=viz-heatmap]").getAttribute("data-scale"), "log");
  assert.match(mountType(heatmap, [fx("heatmap", "long")], { min: 0, max: 1000 }).q("[data-testid=range]").textContent!, /^0 s to 1 s/);
  const cat: Frame = { fields: [{ name: "day", type: "string" }, { name: "hour", type: "string" }, { name: "n", type: "number" }], values: [["mon", "mon", "tue"], ["9", "10", "9"], [1, 2, 3]] };
  const c = gridOf(cat)!; assert.equal(c.time, false); assert.deepEqual(c.xs, ["mon", "tue"]); assert.ok(Number.isNaN(c.z[1]![1]!), "a missing cell is NaN");
  assert.equal(mountType(heatmap, [cat]).qa("[data-testid=cell]").length, 3);
  assert.equal(gridOf({ fields: [{ name: "a", type: "string" }, { name: "n", type: "number" }], values: [["x"], [1]] }), null);
});
test("heatmap: arrow keys announce cells, Enter and click emit the cell with its time range", async () => {
  const m = mountType(heatmap, [fx("heatmap", "long")]); const plot = m.q(".nbc-plot");
  await key(plot, "ArrowRight"); await key(plot, "ArrowDown"); assert.match(m.q("[role=status]").textContent!, /^web at /);
  await key(plot, "Enter"); const e = m.events.at(-1) as { selection: { fields: Record<string, unknown>; timeRange: { from: number; to: number } } };
  assert.equal(e.selection.fields.service, "web"); assert.ok(e.selection.timeRange.to > e.selection.timeRange.from);
  await click(m.qa("[data-testid=cell]")[0]!); assert.equal((m.events.at(-1) as { selection: { fields: Record<string, unknown> } }).selection.fields.service, "api");
  await key(plot, "Escape"); assert.equal(m.q("[role=status]").textContent, "");
});

// ---------------- theme and update ----------------
test("a change of options through update redraws", async () => {
  const m = mountType(timeseries, [fx("timeseries", "wide")]); assert.equal(m.qa("path.nbc-area").length, 0);
  await update(m, { options: { mode: "area" } }); assert.equal(m.qa("path.nbc-area").length, 3);
  await update(m, { options: { mode: "line" }, theme: { ...m.props.theme, mode: "dark" } }); assert.equal(m.qa("path.nbc-area").length, 0);
});

// ---------------- range queries (P4-04): one frame per series, a time field and a labelled number field ----------------
const T0 = Date.parse("2026-01-01T00:00:00Z");
const rangeFrames = (): Frame[] => ["frontend", "checkout", "payment"].map((svc, i) => ({
  name: "up", meta: { shape: "timeseries" },
  fields: [{ name: "time", type: "time" }, { name: "value", type: "number", labels: { __name__: "up", service: svc } }],
  values: [[0, 1, 2, 3].map((k) => T0 + k * 60000), [1, 2, 3, 4].map((k) => k * (i + 1))],
})) as unknown as Frame[];
test("pie from a range query: one slice per series named by its label, the value reduced (last by default), never one per timestamp", () => {
  const m = mountType(pie, rangeFrames());
  assert.equal(m.qa("[data-testid=slice]").length, 3);
  const legend = m.q("[data-testid=legend]").textContent!;
  assert.match(legend, /frontend/); assert.match(legend, /checkout/); assert.match(legend, /payment/); assert.doesNotMatch(legend, /2026/);
  assert.match(m.qa("[data-testid=legend] li")[0]!.textContent!, /payment.*12/, "last value of the biggest series, largest first");
  const mean = mountType(pie, rangeFrames(), { reducer: "mean" }); assert.match(mean.qa("[data-testid=legend] li")[0]!.textContent!, /payment.*7\.5/);
});
test("heatmap from a range query: a row per series, a cell per sample", () => {
  const g = gridOfFrames(rangeFrames())!;
  assert.deepEqual(g.ys, ["frontend", "checkout", "payment"], "the label every series shares (job) is not part of the row name"); assert.equal(g.xs.length, 4); assert.equal(g.z[2]![3], 12);
  assert.equal(mountType(heatmap, rangeFrames()).qa("[data-testid=cell]").length, 12);
  assert.match(mountType(heatmap, []).text(), /No data/);
});
