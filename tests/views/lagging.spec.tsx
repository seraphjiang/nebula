// X22: Dashboards, Search and Sample data on the kit. Rendered with a fake extension context (happy-dom): empty and error states, starter actions,
// grouped results, the stepper and the install success state.
import { test } from "node:test";
import assert from "node:assert/strict";
import { Dashboards } from "../../extensions/dashboards/web/src/app";
import { stack } from "../../extensions/dashboards/web/src/grid";
import { Search } from "../../extensions/search/web/src/app";
import { SampleData } from "../../extensions/sample-data/web/src/app";
import { ago } from "../../extensions/_shared/src/ago";
import { describeHealth } from "../../extensions/datasources/web/src/health";
import { click, mountShadow, settle, type } from "./harness";

interface KV { value: unknown }
function ctxOf(opts: { dashboards?: unknown[]; queries?: unknown[]; datasources?: unknown[]; failList?: boolean } = {}) {
  const nav: string[] = [];
  const saved = new Map<string, unknown>();
  const ds = opts.datasources ?? [];
  const ctx = {
    ui: { navigate: (p: string) => { nav.push(p); } },
    agent: undefined,
    storage: {
      list: async (): Promise<KV[]> => { if (opts.failList) throw new Error("storage is down"); return (opts.dashboards ?? []).map((value) => ({ value })); },
      listFrom: async (ext: string): Promise<KV[]> => (ext === "nebula.dashboards" ? opts.dashboards : opts.queries ?? []).map((value) => ({ value })) as KV[],
      set: async (_s: string, k: string, v: unknown) => { saved.set(k, v); },
      delete: async () => undefined, get: async () => undefined,
    },
    data: {
      listDatasources: async () => ds,
      datasourceType: async () => ({ querySchema: { type: "object", properties: {} }, examples: [] }),
    },
  };
  return { ctx: ctx as never, nav, saved };
}
const dash = (id: string, name: string, panels = 1) => ({ id, name, timeRange: { from: "now-1h", to: "now" }, updatedAt: new Date().toISOString(), panels: Array.from({ length: panels }, (_, i) => ({ id: "p" + i, title: "P", datasourceId: "d", query: {}, viz: "timeseries", x: 0, y: i * 4, w: 6, h: 4 })) });

test("Dashboards: no dashboards shows a real empty state with create, starter (when a data source exists) and import", async () => {
  const { ctx, nav, saved } = ctxOf({ dashboards: [], datasources: [{ id: "ds1", name: "logs", type: "opensearch" }] });
  const m = await mountShadow(<Dashboards ctx={ctx} />);
  await settle();
  assert.match(m.q("h1").textContent!, /Dashboards/);
  assert.match(m.text(), /Build your first dashboard/);
  assert.equal(m.qa('[data-testid="db-new"]').length, 1);
  assert.equal(m.qa('[data-testid="db-starter"]').length, 1, "starter offered because a data source exists");
  await click(m.q('[data-testid="db-starter"]'));
  const made = [...saved.values()][0] as { name: string; schemaVersion: number; panels: { queries: { datasourceId: string }[] }[] };
  assert.equal(made.schemaVersion, 2, "new dashboards are saved as v2 (X28.6)");
  assert.equal(made.panels[0]!.queries[0]!.datasourceId, "ds1");
  assert.match(nav[0]!, /^\/dashboards\/.+\?edit=1$/);
  m.unmount();
  const none = await mountShadow(<Dashboards ctx={ctxOf({ dashboards: [] }).ctx} />);
  await settle();
  assert.equal(none.qa('[data-testid="db-starter"]').length, 0, "no starter without a data source");
  none.unmount();
});

test("Dashboards: cards with a quiet menu, filter with its own empty state, delete asks first; a failing load shows Try again", async () => {
  const { ctx } = ctxOf({ dashboards: [dash("a", "Alpha"), dash("b", "Beta", 3)] });
  const m = await mountShadow(<Dashboards ctx={ctx} />);
  await settle();
  assert.equal(m.qa(".db-card").length, 2);
  assert.match(m.text(), /3 panels/);
  assert.equal(m.qa("input[type=checkbox]:not(.nb-checkbox)").length, 0, "no native checkbox");
  const f = m.q<HTMLInputElement>('input[aria-label="Filter dashboards"]');
  await type(f, "zzz");
  assert.match(m.text(), /No dashboard matches/);
  await type(f, "alp");
  assert.equal(m.qa(".db-card").length, 1);
  await click(m.q('[data-testid="db-menu-a"]'));
  await click(m.q('[data-testid="db-delete-a"]'));
  assert.match(m.q('[role="dialog"]').textContent!, /Delete Alpha\?/);
  m.unmount();
  const bad = await mountShadow(<Dashboards ctx={ctxOf({ failList: true }).ctx} />);
  await settle();
  assert.match(bad.text(), /Could not load dashboards/);
  assert.match(bad.text(), /storage is down/);
  assert.equal(bad.qa('[data-testid="retry"]').length, 1);
  bad.unmount();
});

test("Search: start screen counts what is indexed and offers example searches that return results; results are grouped by kind", async () => {
  const { ctx } = ctxOf({ dashboards: [dash("a", "Checkout health")], queries: [{ id: "q1", name: "checkout errors", datasourceId: "ds1", query: {}, updatedAt: "" }], datasources: [{ id: "ds1", name: "logs", type: "opensearch", capabilities: [] }] });
  const m = await mountShadow(<Search ctx={ctx} initial="" />);
  await settle();
  assert.match(m.q('[data-testid="sx-count"]').textContent!, /3 items indexed/);
  const chips = m.qa(".nbd-chip");
  assert.ok(chips.length >= 2, "example searches are drawn from the corpus");
  await click(chips[0]!);
  assert.ok(m.qa('[role="option"]').length >= 1, "an example always finds something");
  await type(m.q("input[role=combobox]"), "checkout");
  const kinds = m.qa('[role="option"]').map((o) => o.getAttribute("data-kind"));
  assert.deepEqual(kinds, ["dashboard", "query"], "dashboards group first");
  assert.equal(m.qa(".sx-gh").length, 2);
  await type(m.q("input[role=combobox]"), "qqqzzz");
  assert.match(m.text(), /No results for "qqqzzz"/);
  m.unmount();
});

test("Search: nothing indexed gives an empty state with a way forward", async () => {
  const { ctx, nav } = ctxOf({});
  const m = await mountShadow(<Search ctx={ctx} initial="" />);
  await settle();
  assert.match(m.text(), /Nothing to search yet/);
  await click(m.qa("button").find((b) => /Create a dashboard/.test(b.textContent!))!);
  assert.deepEqual(nav, ["/dashboards"]);
  m.unmount();
});

const catalog = { datasets: [{ id: "logs", label: "Logs", description: "OpenTelemetry log records" }, { id: "traces", label: "Traces", description: "Spans" }], presets: [{ id: "small", label: "Small" }], modes: [{ id: "deterministic", label: "Deterministic", description: "same documents every time" }, { id: "random", label: "Random", description: "new seed" }], defaultSeed: 1, sinks: [{ type: "opensearch", datasets: ["logs", "traces"], options: [] }] };
function storeOf(over: Record<string, unknown> = {}, installs: unknown[] = []) {
  const st = { loading: false, setupError: "", isAdmin: true, catalog, datasources: [{ id: "d1", name: "demo", type: "opensearch" }], installs, dsId: "d1", writeDsId: "", datasets: ["logs", "traces"], preset: "small", mode: "deterministic", seed: "", options: {}, plan: null, busy: "", error: "", hint: "", notice: "", removing: "", ...over };
  const went: string[] = [];
  const x = { get: () => st, subscribe: () => () => undefined, ds: () => st.datasources[0], sink: () => catalog.sinks[0], existing: () => (installs as { datasourceId: string }[])[0], go: (p: string) => { went.push(p); },
    select() {}, setDatasets() {}, toggleDataset() {}, setPreset() {}, setMode() {}, setSeed() {}, setOption() {}, setWrite() {}, preview: async () => undefined, install: async () => undefined, askRemove() {}, cancelRemove() {}, remove: async () => undefined, download: async () => undefined, init: async () => undefined };
  return { x: x as never, went };
}

test("Sample data: four numbered steps, kit checkboxes and radios, one explanation per option, the actions bar", async () => {
  const { x } = storeOf();
  const m = await mountShadow(<SampleData x={x} />);
  assert.deepEqual(m.qa(".sd-step h2").map((h) => h.textContent), ["Choose where it goes", "Choose the datasets", "Preview", "Install"]);
  assert.equal(m.qa('input[type="checkbox"]').every((c) => c.classList.contains("nb-checkbox")), true);
  assert.equal(m.qa('input[type="radio"]').every((c) => c.classList.contains("nb-radio")), true);
  assert.equal(m.qa('input[type="radio"]').length, 2);
  assert.equal(m.qa("progress").length, 0, "no native progress element");
  assert.equal(m.qa('[data-testid="actions"] [data-testid="preview"]').length, 1);
  assert.equal(m.qa('[data-testid="actions"] [data-testid="install"]').length, 1);
  assert.equal((m.text().match(/same documents every time/g) ?? []).length, 2, "once as the option's description and once in the mode note, not a third time");
  m.unmount();
});

test("Sample data: an installed source shows a plain success state with links to Explorer, Metrics and Traces; a running one shows a progress bar", async () => {
  const inst = { id: "i1", datasourceId: "d1", datasourceName: "demo", type: "opensearch", state: "installed", datasets: ["logs"], preset: "small", mode: "deterministic", seed: 7, options: {}, targets: [{ signal: "logs", kind: "index", name: "otel-logs" }], rows: 1200, progress: { stage: "", done: 0, total: 0 }, installedBy: "admin", updatedAt: "" };
  const { x, went } = storeOf({}, [inst]);
  const m = await mountShadow(<SampleData x={x} />);
  assert.match(m.q('[data-testid="success-d1"]').textContent!, /Sample data is ready/);
  // X25.p26-2: only what the install holds is offered: logs alone give Explorer, no Metrics and no Traces
  assert.equal(m.qa('[data-testid="go-metrics"]').length + m.qa('[data-testid="go-traces"]').length, 0);
  await click(m.q('[data-testid="go-explorer"]'));
  assert.doesNotMatch(m.text(), /Signed for/, "no signing line without SigV4");
  m.unmount();
  const sg = await mountShadow(<SampleData x={storeOf({}, [{ ...inst, signing: "eu-west-1, aoss" }]).x} />);
  assert.match(sg.text(), /Installed by .*\. Signed for eu-west-1, aoss\./, "X25.p26-5: the region and service of a SigV4 install");
  sg.unmount();
  const both = storeOf({}, [{ ...inst, datasets: ["logs", "traces"] }, { ...inst, id: "i2", datasourceId: "d2", type: "prometheus", datasets: ["metrics"] }]);
  const b = await mountShadow(<SampleData x={both.x} />);
  assert.equal(b.qa('[data-testid="go-metrics"]').length, 1, "Metrics for the Prometheus install only");
  assert.equal(b.qa('[data-testid="go-traces"]').length, 1, "Traces when traces were installed");
  await click(b.q('[data-testid="go-metrics"]')); await click(b.q('[data-testid="go-traces"]'));
  assert.deepEqual(went.concat(both.went), ["/explorer", "/metrics", "/traces"]);
  b.unmount();
  const run = storeOf({}, [{ ...inst, state: "installing", progress: { stage: "logs", done: 300, total: 1200 } }]);
  const r = await mountShadow(<SampleData x={run.x} />);
  const bar = r.q('[data-testid="progress-d1"] [role="progressbar"]');
  assert.equal(bar.getAttribute("aria-valuenow"), "300");
  assert.equal(r.qa('[data-testid="success-d1"]').length, 0);
  r.unmount();
});

test("Sample data: no data source gives an empty state with a link; a setup error has Try again; non-admins are told", async () => {
  const none = storeOf({ datasources: [] });
  const a = await mountShadow(<SampleData x={none.x} />);
  assert.match(a.text(), /No supported data source/);
  await click(a.qa("button").find((b) => /Add a data source/.test(b.textContent!))!);
  assert.deepEqual(none.went, ["/settings/datasources"]);
  a.unmount();
  const bad = await mountShadow(<SampleData x={storeOf({ setupError: "catalog unavailable" }).x} />);
  assert.match(bad.text(), /catalog unavailable/);
  assert.equal(bad.qa('[data-testid="retry"]').length, 1);
  bad.unmount();
  const viewer = await mountShadow(<SampleData x={storeOf({ isAdmin: false }).x} />);
  assert.match(viewer.text(), /Administrators only/);
  viewer.unmount();
});

test("pure helpers: ago, health descriptions and the stacked mobile layout", () => {
  const now = Date.parse("2026-03-04T12:00:00Z");
  assert.equal(ago("2026-03-04T11:59:40Z", now), "just now");
  assert.equal(ago("2026-03-04T11:55:00Z", now), "5 min ago");
  assert.equal(ago("2026-03-04T09:00:00Z", now), "3 h ago");
  assert.equal(ago("2026-03-03T11:00:00Z", now), "yesterday");
  assert.equal(ago(undefined, now), "");
  assert.deepEqual(describeHealth({ id: "a", status: "ok", checkedAt: "2026-03-04T11:57:00Z" }, { now }), { tone: "success", label: "Healthy", detail: "checked 3 min ago" });
  assert.equal(describeHealth(undefined).label, "Not checked yet");
  assert.equal(describeHealth({ id: "a", status: "error", reason: "timeout", message: "slow" }).label, "Timed out");
  assert.equal(describeHealth({ id: "a", status: "skipped", reason: "metered" }).detail, "Billed per call. Use Test.");
  assert.equal(describeHealth({ id: "a", status: "ok" }, { noTest: true }).label, "No test available");
  const s = stack([{ id: "b", x: 6, y: 0, w: 6, h: 4 }, { id: "a", x: 0, y: 0, w: 6, h: 2 }, { id: "c", x: 0, y: 5, w: 12, h: 4 }] as never);
  assert.deepEqual(s.map((p) => [p.id, p.x, p.y, p.w, p.h]), [["a", 0, 0, 12, 3], ["b", 0, 3, 12, 4], ["c", 0, 7, 12, 4]]);
});
