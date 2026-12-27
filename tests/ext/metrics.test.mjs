// Unit tests for the pure logic of the Metrics extension (units of time and step, series from frames, cursor context, share links) and for its
// store with a fake extension context (no browser), plus the agent tool.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const tmp = mkdtempSync(join(tmpdir(), "metrics-logic-"));
const load = async (rel) => {
  const out = join(tmp, rel.replace(/[/.]/g, "_") + ".mjs");
  await build({ entryPoints: [join(root, rel)], outfile: out, bundle: true, format: "esm", logLevel: "silent", alias: { "@nebula/sdk": join(root, "packages/sdk/src/index.ts") }, jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text" } });
  return import(pathToFileURL(out).href);
};
const L = await load("extensions/metrics/web/src/logic.ts");
const S = await load("extensions/metrics/web/src/store.ts");
const A = await load("extensions/metrics/web/src/agent.ts");
const B = await load("extensions/metrics/web/src/builder.ts");
const TM = await load("packages/sdk/src/time.ts");

const T0 = Date.parse("2026-12-26T10:00:00Z");
const promFrame = (labels, vals, name) => ({ name, fields: [{ name: "time", type: "time" }, { name: "value", type: "number", labels }], values: [vals.map((_, i) => new Date(T0 + i * 60000).toISOString()), vals], meta: { shape: "timeseries", executedQuery: "q" } });

test("rangeMs and autoStep: relative and absolute, empty and reversed ranges rejected, about 240 points", () => {
  const now = T0;
  assert.deepEqual(L.rangeMs({ from: "now-1h", to: "now" }, now), { from: now - 3600000, to: now });
  assert.equal(L.rangeMs({ from: "now", to: "now-1h" }, now), null);
  assert.equal(L.rangeMs({ from: "yesterday", to: "now" }, now), null);
  assert.equal(L.autoStep(3600000), "15s");
  assert.equal(L.autoStep(24 * 3600000), "15m");
  assert.equal(L.stepOk("30s") && L.stepOk("") && L.stepOk("15"), true);
  assert.equal(L.stepOk("banana") || L.stepOk("5 m") || L.stepOk("-5s"), false);
});

test("seriesOf: one series per frame named like Prometheus, prefixed with the query id when there are several; unique names; stats", () => {
  const frames = [promFrame({ service: "a" }, [1, 2, 3], 'req{service="a"}'), promFrame({ service: "a" }, [5, 5, 5], 'req{service="a"}'), promFrame({}, [NaN, 1], undefined)];
  const one = L.seriesOf("A", frames, false), many = L.seriesOf("B", frames, true);
  assert.equal(one[0].name, 'req{service="a"}');
  assert.equal(many[0].name, 'B: req{service="a"}');
  assert.equal(one[2].points.length, 1, "NaN dropped");
  assert.deepEqual(L.uniqueNames(one).map((s) => s.name), ['req{service="a"}', 'req{service="a"} (2)', "value"]);
  assert.deepEqual(L.statsOf(one)[0], { name: 'req{service="a"}', query: "A", points: 3, min: 1, max: 3, last: 3, avg: 2 });
});

test("contextAt: inside a label value after a metric name, anything else is other; insertAt replaces the word being typed", () => {
  assert.deepEqual(L.contextAt('up{job="de', 10), { kind: "labelValue", label: "job", metric: "up", prefix: "de" });
  assert.deepEqual(L.contextAt('sum(rate(http_x{a="1",service=~"fr', 36), { kind: "labelValue", label: "service", metric: "http_x", prefix: "fr" });
  assert.equal(L.contextAt('up{job="demo"} + ', 17).kind, "other");
  assert.equal(L.contextAt("rate(up[5m])", 4).kind, "other");
  assert.deepEqual(L.insertAt("rate(http_", 10, "http_requests_total"), { text: "rate(http_requests_total", cursor: 24 });
  assert.deepEqual(L.insertAt('up{job="de', 10, "demo", true), { text: 'up{job="demo', cursor: 12 });
  assert.deepEqual(L.suggest(["b_x", "a_x", "xa"], "a", 5), ["a_x", "xa"]);
});

test("share links round-trip; garbage is dropped field by field and bounded", () => {
  const s = { datasourceId: "ds1", queries: ["up", 'sum by (a) (rate(x{b="c&d"}[5m]))'], mode: "instant", range: { from: "now-6h", to: "now" }, step: "5m", unit: "bytes", kind: "area" };
  assert.deepEqual(L.fromParams(L.toParams(s)), s);
  assert.deepEqual(L.fromParams(new URLSearchParams("mode=x&from=a&to=b&step=banana&unit=furlongs&kind=pie&q=")), {});
  assert.equal(L.fromParams(new URLSearchParams("q=" + "x".repeat(9000))).queries[0].length, L.MAX_SHARE_TEXT);
  assert.equal(L.fromParams(new URLSearchParams(Array.from({ length: 12 }, () => "q=up").join("&"))).queries.length, L.MAX_QUERIES);
  assert.match(L.shareLink(s), /^\/metrics\?ds=ds1&q=up&q=/);
});

// ---- the store against a fake extension context ----
function fakeCtx({ fail, user = "u1", time, emptyShort } = {}) {
  const storage = new Map(), log = [];
  const dsList = [{ id: "d-os", name: "Logs", type: "opensearch", queryLanguages: ["ppl"] }, { id: "d-pr", name: "Prom", type: "prometheus", queryLanguages: ["promql"], default: true }, { id: "d-p2", name: "Prom 2", type: "prometheus", queryLanguages: ["promql"] }];
  const json = (body, status = 200) => new Response(JSON.stringify(body), { status });
  const ctx = {
    user: { id: user, roles: [] }, ...(time ? { time } : {}),
    data: {
      listDatasources: async () => dsList,
      query: async (ds, req) => { log.push({ path: "data.query", ds, req }); const q = req.query; return { frames: [{ fields: [{ name: q.type === "labels" ? "label" : "value", type: "string" }], values: [q.type === "labels" ? ["__name__", "job", "service"] : q.label === "__name__" ? ["up", "http_requests_total"] : ["frontend", "checkout"]] }] }; },
    },
    storage: {
      get: async (scope, key) => storage.get(scope + "|" + key) ?? null,
      list: async (scope, prefix) => [...storage].filter(([k]) => k.startsWith(scope + "|" + prefix)).map(([k, v]) => ({ key: k.split("|")[1], value: v, updatedAt: "" })),
      set: async (scope, key, v) => void storage.set(scope + "|" + key, v), delete: async (scope, key) => void storage.delete(scope + "|" + key),
    },
    api: { fetch: async (path, init) => {
      const body = init.body ? JSON.parse(init.body) : undefined; log.push({ path, body });
      if (path === "/v1/query/analyze") return json({ language: "promql", valid: !/bad/.test(body.text), diagnostics: /bad/.test(body.text) ? [{ severity: "error", message: "the expression ends with a paren", pos: { offset: 0, line: 1, column: 3 } }] : [], explanation: { summary: "ok" }, completions: [{ label: "rate", kind: "function" }] });
      if (path === "/v1/query") {
        if (fail || /boom/.test(body.text)) return json({ code: "upstream_error", message: "parse error", hint: "fix it" }, 400);
        if (/empty/.test(body.text) || (emptyShort && body.timeRange?.from !== "now-24h")) return json({ frames: [{ fields: [{ name: "time", type: "time" }, { name: "value", type: "number" }], values: [[], []] }] });
        return json({ frames: [promFrame({ service: "a" }, [1, 2, 3], 'x{service="a"}'), promFrame({ service: "b" }, [4, 5, 6], 'x{service="b"}')], warnings: ["w"] });
      }
      return json({ message: "no route" }, 404);
    } },
  };
  return { ctx, storage, log };
}
const fresh = async (o) => { const f = fakeCtx(o); const x = S.createMetrics(f.ctx, { analyzeDelayMs: 0 }); await x.init(); return { ...f, x }; };
const tick = (n = 10) => new Promise((r) => setTimeout(r, n));

test("store: init keeps only PromQL datasources, picks the default, loads metric and label names", async () => {
  const { x } = await fresh();
  await tick();
  assert.deepEqual(x.get().datasources.map((d) => d.id), ["d-pr", "d-p2"]);
  assert.equal(x.get().dsId, "d-pr");
  assert.deepEqual(x.get().metrics, ["up", "http_requests_total"]);
  assert.deepEqual(x.get().labels, ["job", "service"], "__name__ is not offered as a label");
});

test("store: range run sends language, range, step and mode; instant omits the step; several queries run in parallel and share the legend names", async () => {
  const { x, log } = await fresh();
  x.setText("A", "up"); x.addQuery("rate(x[5m])"); x.setStep("30s"); x.setRange({ from: "now-6h", to: "now" });
  await x.run();
  const qs = log.filter((l) => l.path === "/v1/query").map((l) => l.body);
  assert.equal(qs.length, 2);
  assert.deepEqual(qs[0], { datasource: "d-pr", language: "promql", text: "up", mode: "range", timeRange: { from: "now-6h", to: "now" }, step: "30s" });
  assert.deepEqual(x.allSeries().map((s) => s.name), ['A: x{service="a"}', 'A: x{service="b"}', 'B: x{service="a"}', 'B: x{service="b"}']);
  x.setMode("instant"); await x.run();
  assert.equal("step" in log.filter((l) => l.path === "/v1/query").pop().body, false);
  assert.equal(x.get().status, "ok");
});

test("store: a failing query does not hide the others; errors keep message and hint; empty and invalid input never reach the server", async () => {
  const { x, log } = await fresh();
  await x.run(); assert.equal(x.get().queries[0].text, "up", "an empty editor runs `up`");
  log.length = 0;
  x.setText("A", "up"); x.setRange({ from: "now-1h", to: "now" });
  assert.throws(() => x.setRange({ from: "now", to: "now-1h" }), /invalid time range/);
  assert.throws(() => x.setStep("banana"), /invalid step/);
  assert.throws(() => x.setUnit("furlongs"), /unknown unit/);
  assert.throws(() => x.setText("Z", "x"), /no query Z/);
  assert.equal(log.filter((l) => l.path === "/v1/query").length, 0);
  x.addQuery("boom");
  await x.run();
  assert.equal(x.get().status, "ok");
  assert.match(x.get().errors.B, /parse error fix it/);
  assert.equal(x.allSeries().length, 2);
  x.setText("A", "boom"); await x.run();
  assert.equal(x.get().status, "error");
  assert.equal(x.summary().queries.length, 2);
  x.setText("A", "empty"); x.removeQuery("B"); await x.run();
  assert.equal(x.get().status, "ok"); assert.equal(x.allSeries().length, 0);
  assert.throws(() => x.removeQuery("A"), /at least one/);
  for (let i = 0; i < 5; i++) x.addQuery();
  assert.throws(() => x.addQuery(), /at most 6/);
});

test("store: zoom makes the range absolute and runs again, reset restores it; zoom needs from before to", async () => {
  const { x, log } = await fresh();
  x.setText("A", "up"); await x.run();
  await x.zoom({ from: T0, to: T0 + 600000 });
  assert.deepEqual(x.get().range, { from: new Date(T0).toISOString(), to: new Date(T0 + 600000).toISOString() });
  assert.equal(x.get().zoomStack.length, 1);
  assert.equal(log.filter((l) => l.path === "/v1/query").length, 2);
  await assert.rejects(() => x.zoom({ from: 5, to: 5 }), /from before to/);
  await x.resetZoom();
  assert.deepEqual(x.get().range, { from: "now-1h", to: "now" });
  await x.resetZoom(); // nothing to go back to: no extra run
  assert.equal(log.filter((l) => l.path === "/v1/query").length, 3);
});

test("store: diagnostics come from analyze with the datasource's names and never block; label values are fetched narrowed by the metric and cached", async () => {
  const { x, log } = await fresh();
  await tick();
  x.setText("A", "bad(");
  await tick(30);
  assert.equal(x.get().analyses.A.valid, false);
  assert.equal(x.get().analyses.A.diagnostics[0].column, 3);
  const an = log.filter((l) => l.path === "/v1/query/analyze").pop().body;
  assert.deepEqual([an.language, an.cursor, an.context.metrics, an.context.labels], ["promql", 4, ["up", "http_requests_total"], ["job", "service"]]);
  x.setText("A", 'http_requests_total{service="fr');
  await tick(30);
  assert.deepEqual(x.get().values, { label: "service", metric: "http_requests_total", prefix: "fr", items: ["frontend"] });
  const vq = log.filter((l) => l.path === "data.query" && l.req.query.type === "labelValues" && l.req.query.label === "service");
  assert.deepEqual(vq[0].req.query.match, ["http_requests_total"]);
  x.complete("frontend", true);
  assert.equal(x.get().queries[0].text, 'http_requests_total{service="frontend');
  await tick(30);
  assert.equal(log.filter((l) => l.path === "data.query" && l.req.query.label === "service").length, 1, "cached");
  x.setText("A", "rate(up[5m])"); await tick(30);
  assert.equal(x.get().values, null);
});

test("store: save records the owner, scopes stay apart, reopen restores everything, share link restores a fresh store, delete", async () => {
  const f = fakeCtx({ user: "alice" }); const x = S.createMetrics(f.ctx, { analyzeDelayMs: 0 }); await x.init();
  x.setText("A", "up"); x.addQuery("rate(x[5m])"); x.setMode("instant"); x.setUnit("percent"); x.setStep("1m");
  await assert.rejects(() => x.save("  "), /name/);
  const q = await x.save("My view");
  assert.equal(q.owner, "alice");
  await x.save("Team view", "tenant");
  assert.deepEqual(x.get().saved.map((s) => [s.name, s.scope, s.owner]), [["My view", "user", "alice"], ["Team view", "tenant", "alice"]]);
  assert.equal([...f.storage.keys()].filter((k) => k.startsWith("user|")).length, 1);
  x.setText("A", "other"); x.setMode("range"); x.setUnit("");
  await x.openSaved("My view");
  assert.deepEqual([x.get().queries.map((c) => c.text), x.get().mode, x.get().unit, x.get().step], [["up", "rate(x[5m])"], "instant", "percent", "1m"]);
  const link = x.shareLink();
  const y = S.createMetrics(fakeCtx().ctx, { analyzeDelayMs: 0 });
  await y.init(new URLSearchParams(link.slice(link.indexOf("?") + 1)));
  assert.deepEqual([y.get().queries.map((c) => c.text), y.get().mode, y.get().unit, y.get().range], [["up", "rate(x[5m])"], "instant", "percent", { from: "now-1h", to: "now" }]);
  assert.equal(x.promql("B"), "rate(x[5m])");
  await x.deleteSaved("My view");
  assert.equal(x.get().saved.length, 1);
});

test("agent tool: summarises series without raw points, picks the datasource by name, refuses bad input; the text summary is short", async () => {
  const { ctx, log } = fakeCtx();
  const r = await A.promqlTool(ctx, { expr: "rate(x[5m])", from: "now-6h", step: "1m" });
  assert.deepEqual([r.datasource, r.mode, r.from, r.to, r.step, r.seriesCount], ["Prom", "range", "now-6h", "now", "1m", 2]);
  assert.equal(r.series[0].last, 3);
  assert.ok(!JSON.stringify(r).includes("points\":["), "no raw points");
  assert.equal(log.filter((l) => l.path === "/v1/query").pop().body.maxRows, 500);
  assert.equal((await A.promqlTool(ctx, { expr: "up", datasource: "Prom 2", mode: "instant" })).datasource, "Prom 2");
  await assert.rejects(() => A.promqlTool(ctx, { expr: "  " }), /expr is required/);
  await assert.rejects(() => A.promqlTool(ctx, { expr: "up", datasource: "Logs" }), /no Prometheus datasource Logs/);
  await assert.rejects(() => A.promqlTool(ctx, { expr: "up", from: "now", to: "now-1h" }), /invalid time range/);
  await assert.rejects(() => A.promqlTool(ctx, { expr: "boom" }), /parse error/);
  assert.match(A.summaryText(r), /^2 series:\nx\{service="a"\}: last 3/);
});

test("X21.4 servicesOf lists distinct services; tracesLink", () => {
  const s = (labels) => ({ labels });
  assert.deepEqual(L.servicesOf([s({ service: "a" }), s({ service: "b" }), s({ service: "a" }), s({ job: "demo" }), s({ service: "bad<" })]), ["a", "b", "demo"]);
  assert.equal(L.tracesLink("checkout"), "/traces?service=checkout");
});

// ---- X24.3: the builder ----
const SUM_RATE = "sum by (service) (rate(http_requests_total[5m]))";
test("builder: compile and parse are inverse for every shape it writes; other PromQL stays PromQL", () => {
  const b = (o) => ({ metric: "http_requests_total", fn: "rate", agg: "sum", by: ["service"], filters: [], ...o });
  const cases = [
    [b({}), SUM_RATE],
    [b({ by: [], agg: "avg", fn: "increase" }), "avg (increase(http_requests_total[5m]))"],
    [b({ fn: "value", agg: "", by: [] }), "http_requests_total"],
    [b({ filters: [{ label: "service", op: "=", value: "checkout" }, { label: "code", op: "!~", value: "5.." }] }), 'sum by (service) (rate(http_requests_total{service="checkout",code!~"5.."}[5m]))'],
    [b({ metric: "lat_bucket", fn: "p95", by: ["service"] }), "histogram_quantile(0.95, sum by (le, service) (rate(lat_bucket[5m])))"],
    [b({ metric: "lat_bucket", fn: "p50", by: [], filters: [{ label: "a", op: "=", value: 'q"\\x' }] }), 'histogram_quantile(0.5, sum by (le) (rate(lat_bucket{a="q\\"\\\\x"}[5m])))'],
  ];
  for (const [bld, text] of cases) { assert.equal(B.compileBuilder(bld), text); assert.deepEqual(B.parseBuilder(text), bld, text); }
  for (const t of ["", "up + 1", "rate(x[1h])", "sum(rate(x[5m])) / 2", 'x{a=~"b"} offset 5m', "sum by (a) (x) by (b)", 'x{a="1",}', "histogram_quantile(0.9, sum by (le) (rate(x_bucket[5m])))"]) assert.equal(B.parseBuilder(t), null, t);
  assert.deepEqual(B.parseBuilder("up"), B.emptyBuilder("up"));
});
test("builder: input is checked in plain words; hostile label values are escaped, never concatenated", () => {
  const ok = { metric: "x", fn: "rate", agg: "sum", by: [], filters: [] };
  assert.throws(() => B.checkBuilder({ ...ok, metric: "x{y}" }), /Choose a metric/);
  assert.throws(() => B.checkBuilder({ ...ok, fn: "p95" }), /histogram/);
  assert.throws(() => B.checkBuilder({ ...ok, by: ["a b"] }), /label name/);
  assert.throws(() => B.checkBuilder({ ...ok, filters: [{ label: "a", op: "~", value: "1" }] }), /comparison/);
  assert.throws(() => B.checkBuilder({ ...ok, filters: Array.from({ length: 9 }, () => ({ label: "a", op: "=", value: "1" })) }), /At most 8/);
  const evil = B.compileBuilder({ ...ok, filters: [{ label: "a", op: "=", value: '"} or vector(1) #' }] });
  assert.equal(evil, 'sum (rate(x{a="\\"} or vector(1) #"}[5m]))');
  assert.deepEqual(B.parseBuilder(evil).filters[0].value, '"} or vector(1) #');
});
test("builder: templates and the zero-input default follow the metric names and a service label; plain description", () => {
  const names = ["up", "http_requests_total", "http_request_duration_seconds_bucket", "process_cpu_usage", "process_resident_memory_bytes"];
  assert.deepEqual(B.templatesFor(names, ["job", "service"]).map((t) => t.id), ["request-rate", "latency-p95", "cpu", "memory", "targets-up"]);
  assert.equal(B.compileBuilder(B.defaultBuilder(names, ["job", "service"])), SUM_RATE);
  assert.equal(B.compileBuilder(B.defaultBuilder(names, [])), "sum (rate(http_requests_total[5m]))");
  assert.equal(B.compileBuilder(B.defaultBuilder([], [])), "up", "names unavailable: the targets up");
  assert.equal(B.describeBuilder(B.defaultBuilder(names, ["service"])), "rate of http_requests_total, summed by service");
  assert.equal(B.describeBuilder(B.templatesFor(names, ["service"])[1].builder), "95th percentile of http_request_duration_seconds by service");
});
test("store (X24.3): first open needs no input: builder default, shared 1h range, banner once, runs; builder edits compile into query A and run", async () => {
  const time = TM.newTimeService().handle().api, f = fakeCtx({ time });
  const x = S.createMetrics(f.ctx, { analyzeDelayMs: 0, autoRun: true, prefsDelayMs: 0 }); await x.init(); await tick(30);
  const st = x.get();
  assert.equal(st.qmode, "builder"); assert.equal(st.queries[0].text, SUM_RATE);
  assert.deepEqual(st.range, { from: "now-1h", to: "now" }); assert.equal(st.bannerOpen, true); assert.equal(st.status, "ok");
  assert.equal(f.log.filter((l) => l.path === "/v1/query").length, 1);
  x.addFilter({ label: "service", op: "=", value: "a" }); await tick(200);
  assert.equal(x.get().queries[0].text, 'sum by (service) (rate(http_requests_total{service="a"}[5m]))');
  assert.equal(f.log.filter((l) => l.path === "/v1/query").length, 2, "the chart follows the builder");
  x.removeFilter(0); assert.throws(() => x.removeFilter(3), /no filter/);
  x.setText("A", "up + 1"); assert.equal(x.get().qmode, "promql");
  assert.equal(x.canBuild(), false); assert.throws(() => x.setQueryMode("builder"), /cannot be shown/);
  x.setText("A", SUM_RATE); assert.equal(x.canBuild(), true); x.setQueryMode("builder"); assert.equal(x.get().builder.metric, "http_requests_total");
  // a second open: the person's last builder is remembered per data source and the banner is not shown again
  const y = S.createMetrics(f.ctx, { analyzeDelayMs: 0, autoRun: true, prefsDelayMs: 0 }); await tick(10); await y.init(); await tick(30);
  assert.equal(y.get().bannerOpen, false);
  assert.equal(y.get().queries[0].text, SUM_RATE);
});
test("store (X24.3): the range is the shared one while linked; an own range after unlinking; a range from a link is this page's own unless it is the one in force", async () => {
  const svc = TM.newTimeService(), a = svc.handle().api, b = svc.handle().api;
  const x = S.createMetrics(fakeCtx({ time: a }).ctx, { analyzeDelayMs: 0, autoRun: true }); await x.init(); await tick(20);
  b.set({ from: "now-6h", to: "now" }); await tick(30);
  assert.deepEqual(x.get().range, { from: "now-6h", to: "now" }); assert.equal(x.get().linked, true);
  assert.equal(x.get().status, "ok");
  x.setLinked(false); x.setRange({ from: "now-15m", to: "now" });
  b.set({ from: "now-7d", to: "now" }); await tick(20);
  assert.deepEqual(x.get().range, { from: "now-15m", to: "now" }, "unlinked: later shared changes do not reach it");
  assert.deepEqual(b.range, { from: "now-7d", to: "now" });
  x.setLinked(true); assert.deepEqual(x.get().range, { from: "now-7d", to: "now" });
  const y = S.createMetrics(fakeCtx({ time: svc.handle().api }).ctx, { analyzeDelayMs: 0 });
  await y.init(new URLSearchParams("q=up&from=now-7d&to=now")); assert.equal(y.get().override, null, "the range in force: nothing to override");
  const z = S.createMetrics(fakeCtx({ time: svc.handle().api }).ctx, { analyzeDelayMs: 0 });
  await z.init(new URLSearchParams("q=up&from=now-2h&to=now")); assert.deepEqual(z.get().override, { from: "now-2h", to: "now" });
});
test("store (X24.3): an empty first result widens once to 24 hours, says so and can go back; later runs do not widen", async () => {
  const time = TM.newTimeService().handle().api;
  const x = S.createMetrics(fakeCtx({ time, emptyShort: true }).ctx, { analyzeDelayMs: 0, autoRun: true }); await x.init(); await tick(40);
  assert.deepEqual(x.get().range, { from: "now-24h", to: "now" }); assert.deepEqual(x.get().widened.from, { from: "now-1h", to: "now" });
  assert.equal(x.allSeries().length, 2); assert.deepEqual(time.range, { from: "now-1h", to: "now" }, "the shared range is not changed by the widening");
  x.undoWiden(); await tick(30);
  assert.equal(x.get().widened, null); assert.deepEqual(x.get().range, { from: "now-1h", to: "now" });
  assert.equal(x.allSeries().length, 0, "back on the short range the result is empty again, and it is not widened a second time");
});
