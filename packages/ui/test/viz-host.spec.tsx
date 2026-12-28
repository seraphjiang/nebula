// VizHost with fake types (ADR 0002): ok, missing, disabled, blocked, incompatible, throws, slow mount and load, zero size, theme change, events,
// options validation, data table, downloads, switcher, auto pick, upgrade. Real browser checks (axe, 390 px, both themes) are in tests/ui/viz-host.spec.mjs.
import { test } from "node:test";
import assert from "node:assert/strict";
import { VizHost, bindVizHost, mapEvent, framesToCsv, csvCell, fileName, fallbackText, type VizHostApi, type VizInfoLike, type VizInstanceLike, type VizPropsLike, type VizTypeLike, type VizResolutionLike, type VizFrameLike, type VizHostProps } from "../src/viz.js";
import { useState } from "preact/hooks";
import { mountShadow, act, win, click, doc } from "./harness.js";

const T0 = Date.parse("2026-01-01T00:00:00Z");
const ts: VizFrameLike = { name: "q", meta: { shape: "timeseries" }, fields: [{ name: "time", type: "time" }, { name: "cpu", type: "number" }], values: [[T0, T0 + 60000, T0 + 120000], [1, 2, 3]] };
const table: VizFrameLike = { meta: { shape: "table" }, fields: [{ name: "svc", type: "string" }, { name: "n", type: "number" }], values: [["a", "b"], [5, 9]] };
const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));

// ---- the fake host api and a controllable ResizeObserver ----
const observers = new Set<{ cb: (e: unknown[]) => void; el: Element }>();
(win as unknown as Record<string, unknown>).ResizeObserver = class { constructor(public cb: (e: unknown[]) => void) {} observe(el: Element) { observers.add({ cb: this.cb, el }); } disconnect() { for (const o of observers) if (o.cb === this.cb) observers.delete(o); } unobserve() {} };
const resizeTo = (width: number, height: number) => act(() => { for (const o of [...observers]) o.cb([{ contentRect: { width, height } }]); });

interface Log { mounts: VizPropsLike[]; updates: Partial<VizPropsLike>[]; resizes: { width: number; height: number }[]; destroys: number; roots: ShadowRoot[]; emit?: VizPropsLike["emit"] }
function fakeType(over: Partial<VizTypeLike> = {}, log: Log = { mounts: [], updates: [], resizes: [], destroys: 0, roots: [] }) {
  const t: VizTypeLike = {
    mount(root, props) {
      log.mounts.push(props); log.roots.push(root); log.emit = props.emit;
      const el = doc.createElement("div"); el.setAttribute("data-fake", "1"); el.textContent = "drawn"; root.appendChild(el);
      const inst: VizInstanceLike = { update: (p) => { log.updates.push(p); }, resize: (s) => { log.resizes.push(s); }, export: async (k) => new Blob([k], { type: k === "svg" ? "image/svg+xml" : "image/png" }), focus() {}, destroy() { log.destroys++; } };
      return inst;
    }, ...over,
  };
  return { t, log };
}
const info = (id: string, over: Partial<VizInfoLike> = {}): VizInfoLike => ({ id, version: "1.2.0", title: id.split(".").pop()!, state: "enabled", capabilities: ["export-png", "brush", "click"], interactions: ["filter", "timeRange", "hover"], accepts: [{ shape: "timeseries" }, { shape: "table" }], optionsSchema: { type: "object", properties: { legend: { default: "bottom" } } }, ...over });
function fakeApi(types: { info: VizInfoLike; impl?: VizTypeLike; res?: VizResolutionLike }[], load?: (id: string) => Promise<void>) {
  const subs = new Set<() => void>(); const impls = new Map(types.filter((x) => x.impl).map((x) => [x.info.id, x.impl!]));
  const api: VizHostApi & { fire(): void; impls: typeof impls } = {
    impls, fire: () => subs.forEach((s) => s()),
    list: (o) => types.map((x) => x.info).filter((i) => i.state === "enabled" && (!o?.shape || i.accepts?.some((a) => a.shape === o.shape))),
    get: (id) => types.find((x) => x.info.id === id)?.info,
    resolve: (ref) => { const x = types.find((y) => y.info.id === ref.type); return x?.res ?? (x ? ({ status: "ok", info: x.info } as VizResolutionLike) : { status: "missing", type: ref.type }); },
    impl: (id) => impls.get(id),
    onChange: (cb) => { subs.add(cb); return { dispose: () => subs.delete(cb) }; },
    load,
  };
  return api;
}
async function host(p: VizHostProps) {
  const m = await mountShadow(<VizHost {...p} />, "light");
  await resizeTo(600, 300);
  return m;
}
const fb = (m: { q: (s: string) => Element | null }) => m.q('[data-testid="viz-fallback"]') as HTMLElement | null;

test("ok: mounts into a shadow root with validated options (defaults filled) and the box size", async () => {
  const { t, log } = fakeType(); const api = fakeApi([{ info: info("x.viz.line"), impl: t }]);
  const m = await host({ viz: api, type: "x.viz.line", options: { stack: true }, frames: [ts], timeRange: { from: T0, to: T0 + 1 } });
  assert.equal(log.mounts.length, 1);
  assert.deepEqual(log.mounts[0]!.options, { stack: true, legend: "bottom" });
  assert.deepEqual(log.mounts[0]!.size, { width: 600, height: 300 });
  assert.equal(log.mounts[0]!.mode, "view");
  assert.ok(log.roots[0]!.querySelector("[data-fake]"), "drawn into the shadow root the host created");
  assert.equal(m.q('[data-testid="viz-host"]')!.getAttribute("data-state"), "ready");
  assert.equal(fb(m), null);
  m.unmount();
  assert.equal(log.destroys, 1, "unmount destroys the instance");
});
test("a page validator replaces default filling; its errors show the error panel and Reset options, never mount", async () => {
  const { t, log } = fakeType(); const api = fakeApi([{ info: info("x.viz.line"), impl: t }]);
  let reset = 0;
  const m = await host({ viz: api, type: "x.viz.line", options: { bad: 1 }, frames: [ts], validate: () => ({ options: null, errors: ["/legend must be string"] }), onResetOptions: () => reset++ });
  assert.equal(log.mounts.length, 0);
  assert.equal(fb(m)!.getAttribute("data-state"), "error");
  assert.match(fb(m)!.textContent!, /not valid.*legend/);
  await click(m.q('[data-testid="viz-fallback-reset"]')!); assert.equal(reset, 1);
  m.unmount();
});
test("missing: names the type, admin sees Install, others are told to ask; the data stays visible as a table", async () => {
  const api = fakeApi([]); let asked = "";
  const m = await host({ viz: api, type: "x.viz.sankey", frames: [table], title: "Flows", admin: true, onInstall: (t) => { asked = t; } });
  assert.equal(fb(m)!.getAttribute("data-state"), "missing");
  assert.match(fb(m)!.textContent!, /Sankey.*not installed/);
  assert.ok(m.q('[data-testid="viz-fallback-table"] table'), "data as a table");
  await click(m.q('[data-testid="viz-fallback-install"]')!); assert.equal(asked, "x.viz.sankey");
  m.unmount();
  const m2 = await host({ viz: api, type: "x.viz.sankey", frames: [table] });
  assert.equal(m2.q('[data-testid="viz-fallback-install"]'), null);
  assert.match(fb(m2)!.textContent!, /Ask your admin/);
  m2.unmount();
});
test("disabled and blocked and incompatible states, each with its own action", async () => {
  const i = info("x.viz.pie"); let on = "", tries = 0;
  const run = async (res: VizResolutionLike, p: Partial<VizHostProps> = {}) => host({ viz: fakeApi([{ info: i, res }]), type: "x.viz.pie", frames: [table], admin: true, onEnable: (t) => { on = t; }, ...p });
  let m = await run({ status: "disabled", info: i });
  assert.equal(fb(m)!.getAttribute("data-state"), "disabled"); await click(m.q('[data-testid="viz-fallback-enable"]')!); assert.equal(on, "x.viz.pie"); m.unmount();
  m = await run({ status: "blocked", info: i });
  assert.equal(fb(m)!.getAttribute("data-state"), "blocked"); assert.match(fb(m)!.textContent!, /which is blocked/); assert.equal(m.q('[data-testid="viz-fallback-enable"]'), null); m.unmount();
  m = await run({ status: "incompatible", info: i, message: "Saved with version 2.0.0, but 1.2.0 is installed." });
  assert.match(fb(m)!.textContent!, /Saved with version 2\.0\.0/); assert.ok(m.q('[data-testid="viz-fallback-retry"]')); void tries; m.unmount();
});
test("disabled with no data still shows the fallback (the type state beats emptiness)", async () => {
  const i = info("x.viz.pie"); const m = await host({ viz: fakeApi([{ info: i, res: { status: "disabled", info: i } }]), type: "x.viz.pie", frames: [] });
  assert.equal(fb(m)!.getAttribute("data-state"), "disabled"); m.unmount();
});
test("no packs at all: the table fallback and the install prompt, never blank", async () => {
  for (const viz of [undefined, fakeApi([])]) {
    const m = await host({ viz, frames: [table], admin: true });
    assert.equal(fb(m)!.getAttribute("data-state"), "none");
    assert.match(fb(m)!.textContent!, /No visualization packs installed/);
    assert.match(fb(m)!.textContent!, /Install a visualization pack/);
    assert.ok(m.q("table"));
    m.unmount();
  }
});
test("mount throws: error panel with Retry; Retry remounts and recovers", async () => {
  let broken = true; const { t, log } = fakeType(); const real = t.mount.bind(t);
  t.mount = (r, p) => { if (broken) throw new Error("boom <b>x</b>"); return real(r, p); };
  const m = await host({ viz: fakeApi([{ info: info("x.viz.line"), impl: t }]), type: "x.viz.line", frames: [ts] });
  assert.equal(fb(m)!.getAttribute("data-state"), "error");
  assert.match(fb(m)!.textContent!, /boom/);
  assert.equal(fb(m)!.querySelector("b"), null, "message is text, never markup");
  assert.ok(m.q("table"), "the data table is still offered");
  broken = false; await click(m.q('[data-testid="viz-fallback-retry"]')!);
  assert.equal(log.mounts.length, 1); assert.equal(fb(m), null);
  m.unmount();
});
test("update throws: the panel turns into the error state and the instance is destroyed", async () => {
  const { t, log } = fakeType(); const real = t.mount.bind(t);
  t.mount = (r, p) => { const i = real(r, p); i.update = () => { throw new Error("bad update"); }; return i; };
  const api = fakeApi([{ info: info("x.viz.line"), impl: t }]);
  const m = await host({ viz: api, type: "x.viz.line", frames: [ts] });
  await act(() => { m.host.querySelector("div")!; });
  await resizeTo(700, 300);
  assert.equal(fb(m)!.getAttribute("data-state"), "error"); assert.match(fb(m)!.textContent!, /bad update/);
  assert.equal(log.destroys, 1); m.unmount();
});
test("a mount that takes longer than the limit is an error (watchdog)", async () => {
  const { t } = fakeType(); const real = t.mount.bind(t);
  t.mount = (r, p) => { const s = Date.now(); while (Date.now() - s < 25) { /* busy */ } return real(r, p); };
  const m = await host({ viz: fakeApi([{ info: info("x.viz.line"), impl: t }]), type: "x.viz.line", frames: [ts], mountTimeoutMs: 10 });
  assert.equal(fb(m)!.getAttribute("data-state"), "error"); assert.match(fb(m)!.textContent!, /took .* to draw/); m.unmount();
});
test("slow load: skeleton after 150 ms, then the type draws; a load that never ends times out into the error state", async () => {
  const { t, log } = fakeType(); let go!: () => void;
  const api = fakeApi([{ info: info("x.viz.line") }], () => new Promise<void>((ok) => { go = () => { api.impls.set("x.viz.line", t); ok(); }; }));
  const m = await host({ viz: api, type: "x.viz.line", frames: [ts] });
  assert.equal(m.q('[data-testid="viz-host"]')!.getAttribute("data-state"), "loading");
  assert.equal(m.q(".nb-skeleton"), null, "no skeleton flash before 150 ms");
  await act(async () => { await wait(190); });
  assert.ok(m.q('[data-testid="viz-loading"]'));
  await act(async () => { go(); await wait(5); });
  assert.equal(log.mounts.length, 1); assert.equal(m.q('[data-testid="viz-loading"]'), null);
  m.unmount();
  const never = fakeApi([{ info: info("x.viz.line") }], () => new Promise<void>(() => {}));
  const m2 = await host({ viz: never, type: "x.viz.line", frames: [ts], loadTimeoutMs: 30 });
  await act(async () => { await wait(60); });
  assert.equal(fb(m2)!.getAttribute("data-state"), "error"); assert.match(fb(m2)!.textContent!, /did not finish/); m2.unmount();
});
test("zero size (hidden tab): no mount, no resize; mounts when the box appears; a later 0 does nothing", async () => {
  const { t, log } = fakeType();
  const m = await mountShadow(<VizHost viz={fakeApi([{ info: info("x.viz.line"), impl: t }])} type="x.viz.line" frames={[ts]} />, "light");
  await resizeTo(0, 0); assert.equal(log.mounts.length, 0);
  await resizeTo(500, 200); assert.equal(log.mounts.length, 1);
  await resizeTo(640, 220); assert.deepEqual(log.resizes.at(-1), { width: 640, height: 220 });
  const n = log.resizes.length; await resizeTo(0, 0); assert.equal(log.resizes.length, n); assert.equal(log.destroys, 0);
  m.unmount();
});
test("theme change: the type gets update({theme}) with the new mode, no remount", async () => {
  const { t, log } = fakeType();
  const m = await host({ viz: fakeApi([{ info: info("x.viz.line"), impl: t }]), type: "x.viz.line", frames: [ts] });
  assert.equal(log.mounts[0]!.theme.mode, "light"); assert.equal(log.mounts[0]!.theme.series.length, 8);
  const root = m.shadow.querySelector(".nb-root")!;
  await act(async () => { root.setAttribute("data-theme", "dark"); await wait(5); });
  assert.equal(log.mounts.length, 1);
  assert.equal(log.updates.at(-1)?.theme?.mode, "dark");
  m.unmount();
});
test("data and options changes call update with the new input, never mount again", async () => {
  const { t, log } = fakeType(); const api = fakeApi([{ info: info("x.viz.line"), impl: t }]);
  let set!: (v: { frames: VizFrameLike[]; options: unknown }) => void;
  function W() { const [v, s] = useState<{ frames: VizFrameLike[]; options: unknown }>({ frames: [ts], options: { legend: "top" } }); set = s; return <VizHost viz={api} type="x.viz.line" frames={v.frames} options={v.options} />; }
  const m = await mountShadow(<W />, "light"); await resizeTo(600, 300);
  await act(() => { set({ frames: [table], options: { legend: "right" } }); });
  assert.equal(log.mounts.length, 1);
  const u = log.updates.at(-1)!;
  assert.equal(u.input?.frames[0], table); assert.deepEqual(u.options, { legend: "right" });
  m.unmount();
});
test("events: mapped by what the manifest declares; undeclared ones are dropped and audited once", async () => {
  const { t, log } = fakeType(); let range: unknown, filt: unknown; const und: string[] = []; let hover = 0;
  const m = await host({ viz: fakeApi([{ info: info("x.viz.line", { interactions: ["filter", "timeRange"], capabilities: [] }), impl: t }]), type: "x.viz.line", frames: [ts],
    onBrush: (r) => { range = r; }, onFilter: (f) => { filt = f; }, onHover: () => { hover++; }, onUndeclared: (id, e) => und.push(id + ":" + e) });
  log.emit!({ type: "brush", axis: "time", from: 200, to: 100 }); assert.deepEqual(range, { from: 100, to: 200 });
  log.emit!({ type: "click", selection: { frame: 0, fields: { svc: "a" } } }); assert.equal((filt as { field: string }).field, "svc");
  log.emit!({ type: "hover", selection: null }); log.emit!({ type: "hover", selection: null }); assert.equal(hover, 0);
  assert.deepEqual(und, ["x.viz.line:hover"], "audited once");
  log.emit!({ type: "brush", axis: "time", from: NaN, to: 1 }); assert.deepEqual(range, { from: 100, to: 200 }, "malformed events are dropped");
  m.unmount();
});
test("no data: host draws the empty state and does not mount the type", async () => {
  const { t, log } = fakeType();
  const m = await host({ viz: fakeApi([{ info: info("x.viz.line"), impl: t }]), type: "x.viz.line", frames: [{ ...ts, values: [[], []] }], timeRange: { from: 0, to: 1 } });
  assert.equal(log.mounts.length, 0); assert.match(m.q('[data-testid="viz-host"]')!.textContent!, /No data/); assert.match(m.q('[data-testid="viz-host"]')!.textContent!, /wider range/);
  m.unmount();
});
test("data table toggle (aria-pressed, aria-controls) shows the same frames; capped rows say so", async () => {
  const { t } = fakeType(); const big: VizFrameLike = { fields: [{ name: "n", type: "number" }], values: [Array.from({ length: 600 }, (_, i) => i)] };
  const m = await host({ viz: fakeApi([{ info: info("x.viz.line"), impl: t }]), type: "x.viz.line", frames: [big], title: "Load" });
  assert.equal(m.q('[data-testid="viz-data-toggle"]'), null, "X25.48: the toggle lives in the panel menu, not in a row of its own");
  await click(m.q('[data-testid="viz-tools"]')!);
  const b = m.q('[data-testid="viz-data-toggle"]')!;
  assert.equal(b.getAttribute("aria-pressed"), "false"); assert.equal(b.textContent, "Show data table");
  await click(b);
  assert.equal(m.q('[data-testid="viz-data-toggle"]'), null, "the menu closes after the choice");
  await click(m.q('[data-testid="viz-tools"]')!);
  const b2 = m.q('[data-testid="viz-data-toggle"]')!;
  assert.equal(b2.getAttribute("aria-pressed"), "true"); assert.equal(b2.textContent, "Hide data table"); assert.equal(b2.getAttribute("aria-controls"), m.q('[data-testid="viz-data"]')!.id);
  assert.equal(m.qa('[data-testid="viz-data"] tbody tr').length, 500); assert.match(m.q('[data-testid="viz-data"]')!.textContent!, /first 500 of 600/);
  m.unmount();
});
test("downloads: CSV and JSON by the host (formulas escaped), PNG by the type only when declared", async () => {
  const { t } = fakeType(); const got: { k: string; name: string; text?: string }[] = [];
  const evil: VizFrameLike = { fields: [{ name: "svc", type: "string" }, { name: "n", type: "number" }], values: [['=HYPERLINK("x")', "ok, \"q\""], [1, -2]] };
  const m = await host({ viz: fakeApi([{ info: info("x.viz.line"), impl: t }]), type: "x.viz.line", frames: [evil], title: "Évil ../panel", onExport: async (k, b, name) => { got.push({ k, name, text: k === "csv" ? await b.text() : undefined }); } });
  await click(m.q('[data-testid="viz-tools"]')!);
  assert.deepEqual(m.qa("[data-export]").map((x) => x.getAttribute("data-export")), ["png", "csv", "json"], "svg is not offered: not in capabilities");
  await act(async () => { (m.q('[data-export="csv"]') as HTMLElement).click(); await wait(10); });
  assert.equal(got[0]!.k, "csv"); assert.match(got[0]!.text!, /"'=HYPERLINK\(""x""\)"/); assert.match(got[0]!.text!, /"ok, ""q"""/); assert.ok(!got[0]!.name.includes("/") && got[0]!.name.endsWith(".csv"));
  await click(m.q('[data-testid="viz-tools"]')!);
  await act(async () => { (m.q('[data-export="png"]') as HTMLElement).click(); await wait(10); });
  assert.equal(got[1]!.k, "png");
  m.unmount();
});
test("switcher lists enabled types that accept the frames; choosing one remounts that type and tells the page", async () => {
  const a = fakeType(), b = fakeType(); let picked = "";
  const api = fakeApi([{ info: info("x.viz.line", { title: "Line" }), impl: a.t }, { info: info("x.viz.bar", { title: "Bars" }), impl: b.t }, { info: info("x.viz.map", { title: "Map", accepts: [{ shape: "trace" }] }), impl: b.t }]);
  const m = await host({ viz: api, type: "x.viz.line", frames: [ts], switcher: true, onSwitchType: (id) => { picked = id; } });
  assert.deepEqual(m.qa("[data-viz-type]").map((x) => x.textContent), ["Line", "Bars"]);
  await click(m.q('[data-viz-type="x.viz.bar"]')!);
  assert.equal(picked, "x.viz.bar"); assert.equal(a.log.destroys, 1); assert.equal(b.log.mounts.length, 1);
  m.unmount();
});
test("no explicit type: the highest scoring enabled type wins, a throwing score counts as 0.5", async () => {
  const lo = fakeType({ score: () => 0.2 }), hi = fakeType({ score: () => 0.9 }), bad = fakeType({ score: () => { throw new Error("x"); } });
  const api = fakeApi([{ info: info("x.viz.a"), impl: lo.t }, { info: info("x.viz.b"), impl: hi.t }, { info: info("x.viz.c"), impl: bad.t }]);
  const m = await host({ viz: api, frames: [ts] });
  assert.equal(hi.log.mounts.length, 1); assert.equal(lo.log.mounts.length, 0); m.unmount();
});
test("a saved older version runs migrate in memory before validation; the type is installed later (registry change)", async () => {
  const { t, log } = fakeType({ migrate: (from, o) => ({ ...(o as object), migratedFrom: from }) }); const i = info("x.viz.line", { optionsSchema: undefined });
  const api = fakeApi([{ info: i, impl: undefined, res: { status: "upgrade", info: i, from: "1.0.0" } }]);
  const m = await host({ viz: api, type: "x.viz.line", version: "1.0.0", options: { a: 1 }, frames: [ts] });
  assert.equal(log.mounts.length, 0, "not loaded yet, no load() on this fake: waits");
  api.impls.set("x.viz.line", t); await act(() => { api.fire(); });
  assert.equal(log.mounts.length, 1); assert.deepEqual(log.mounts[0]!.options, { a: 1, migratedFrom: "1.0.0" });
  m.unmount();
});
test("a11y structure: toolbar and groups are labelled, buttons are real buttons, status region is polite, fallback is a labelled group or alert", async () => {
  const { t } = fakeType();
  const m = await host({ viz: fakeApi([{ info: info("x.viz.line"), impl: t }]), type: "x.viz.line", frames: [ts], title: "CPU", switcher: true });
  assert.equal(m.q('[role="toolbar"]')!.getAttribute("aria-label"), "CPU tools");
  assert.equal(m.q('[data-testid="viz-note"]')!.getAttribute("aria-live"), "polite");
  for (const b of m.qa(".nbv-bar button")) assert.equal(b.tagName, "BUTTON");
  assert.equal(m.q('[data-testid="viz-tools"]')!.getAttribute("aria-expanded"), "false");
  m.unmount();
  const f = await host({ viz: fakeApi([]), type: "x.viz.z", frames: [table], title: "Flows" });
  assert.match(fb(f)!.getAttribute("aria-label")!, /^Flows: /); f.unmount();
});

// ---- pure ----
test("mapEvent: declared interactions only, normalised, never throws", () => {
  assert.deepEqual(mapEvent({ type: "brush", axis: "time", from: 5, to: 1 }, ["timeRange"]), { kind: "range", from: 1, to: 5 });
  assert.equal(mapEvent({ type: "brush", axis: "time", from: 5, to: 1 }, []).kind, "ignored");
  assert.equal(mapEvent({ type: "click", selection: { frame: 0, fields: { a: { nested: 1 } } } }, ["filter"]).kind, "ignored", "no primitive field to filter on");
  assert.equal(mapEvent({ type: "nope" } as never, ["filter"]).kind, "ignored");
  assert.equal(mapEvent(null as never, []).kind, "ignored");
  assert.equal(mapEvent({ type: "options", patch: { a: 1 } }, ["options"]).kind, "options");
  assert.equal(mapEvent({ type: "click", selection: { frame: 0, fields: { a: 1 } } }, [], ["click"]).kind, "filter", "capability click also allows it");
});
test("CSV: RFC 4180, formula starters quoted, times as ISO, numbers stay numbers, CRLF", () => {
  assert.equal(csvCell("=1+1"), "'=1+1"); assert.equal(csvCell("@x"), "'@x"); assert.equal(csvCell("-1"), "'-1"); assert.equal(csvCell(-1), "-1");
  assert.equal(csvCell("a,b"), '"a,b"'); assert.equal(csvCell('say "hi"'), '"say ""hi"""'); assert.equal(csvCell("l1\nl2"), '"l1\nl2"'); assert.equal(csvCell(null), "");
  assert.equal(csvCell(T0, "time"), "2026-01-01T00:00:00.000Z");
  const out = framesToCsv([ts, table]); assert.ok(out.startsWith("time,cpu\r\n2026-01-01T00:00:00.000Z,1\r\n")); assert.ok(out.includes("\r\n\r\nsvc,n\r\n"));
  assert.equal(fileName("../Évil panel/x", "csv"), "Evil-panelx.csv".replace("Evil", "Evil")); // path characters never survive
});
test("fallback wording per state", () => {
  assert.match(fallbackText({ state: "missing", type: "a.b", typeTitle: "Sankey", admin: true }).detail, /Sankey, which is not installed/);
  assert.equal(fallbackText({ state: "disabled", type: "a.b", admin: true }).action, "enable");
  assert.equal(fallbackText({ state: "disabled", type: "a.b" }).action, undefined);
  assert.equal(fallbackText({ state: "blocked", type: "a.b", admin: true }).action, undefined);
  // human names, never the raw id; the pack and the reason by state; the person is told who to ask (P4-03)
  const off = fallbackText({ state: "disabled", type: "nebula.viz.markdown", pack: "nebula.viz-text" });
  assert.match(off.detail, /^Markdown is part of Text visualizations, which is turned off\. Ask your admin to turn it on\.$/);
  assert.doesNotMatch(off.detail, /nebula\./);
  assert.match(fallbackText({ state: "blocked", type: "nebula.viz.tagcloud", pack: "nebula.viz-text" }).detail, /Tagcloud is part of Text visualizations, which is blocked/);
  assert.equal(fallbackText({ state: "missing", type: "sankey", admin: true }).action, "install");
  assert.equal(fallbackText({ state: "missing", type: "sankey" }).action, undefined);
});

test("bindVizHost: a page passes its ctx.viz facade (no impl accessor); the shell bound it to the host api, so the type mounts; an unbound facade shows the data as a table", async () => {
  const { t, log } = fakeType(); const api = fakeApi([{ info: info("x.viz.line"), impl: t }]);
  // what ctx.viz is: list, get, resolve, onChange. No impl, no load (R41-01).
  const facade = (): Pick<VizHostApi, "list" | "get" | "resolve" | "onChange"> => ({ list: api.list, get: api.get, resolve: api.resolve, onChange: api.onChange });
  const bound = facade(); bindVizHost(bound, api);
  bindVizHost(bound, fakeApi([]));          // a second binding is ignored: the first wins
  const m = await host({ viz: bound, type: "x.viz.line", frames: [ts] });
  assert.equal(log.mounts.length, 1, "mounted through the bound host api");
  assert.equal(m.q('[data-testid="viz-host"]')!.getAttribute("data-state"), "ready");
  m.unmount();
  const loose = facade();                   // never bound (an extension with a kit copy of its own)
  const m2 = await host({ viz: loose, type: "x.viz.line", frames: [table] });
  assert.equal(log.mounts.length, 1, "no implementation reachable: nothing mounted");
  assert.ok(fb(m2), "fallback shown");
  assert.ok(m2.q('[data-testid="viz-fallback-table"] table'), "with the data as a table");
  m2.unmount();
});
