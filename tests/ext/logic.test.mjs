// Unit tests for the pure logic of the sample extensions (Explore, Dashboards, Search): schema validation,
// chart maths, grid layout, dashboard export/import, search ranking. TS sources are bundled on the fly.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const tmp = mkdtempSync(join(tmpdir(), "ext-logic-"));
const load = async (rel) => {
  const out = join(tmp, rel.replace(/[/.]/g, "_") + ".mjs");
  await build({ entryPoints: [join(root, rel)], outfile: out, bundle: true, format: "esm", logLevel: "silent", alias: { "@nebula/sdk": join(root, "packages/sdk/src/index.ts") } });
  return import(pathToFileURL(out).href);
};
const S = await load("extensions/_shared/src/schema.ts");
const C = await load("extensions/_shared/src/chart-math.ts");
const M = await load("extensions/_shared/src/models.ts");
const R = await load("extensions/_shared/src/search-core.ts");
const D = await load("extensions/search/web/src/docs.ts");

const staticSchema = {
  type: "object", additionalProperties: false,
  properties: { mode: { enum: ["echo", "frames", "generate"], default: "echo" }, text: { type: "string" }, rows: { type: "integer", minimum: 0, maximum: 1000000 } },
};

test("schema: validates the static connector query schema with useful paths", () => {
  assert.deepEqual(S.validate(staticSchema, { mode: "generate", rows: 10 }), []);
  assert.match(S.validate(staticSchema, { mode: "nope" })[0], /\$\.mode: must be one of/);
  assert.match(S.validate(staticSchema, { rows: 1.5 })[0], /\$\.rows: must be integer/);
  assert.match(S.validate(staticSchema, { rows: -1 })[0], /\$\.rows: must be >= 0/);
  assert.match(S.validate(staticSchema, { bogus: 1 })[0], /\$\.bogus: is not allowed/);
  assert.match(S.validate(staticSchema, [])[0], /must be object/);
  assert.deepEqual(S.validate(undefined, 5), [], "no schema means anything goes");
  assert.deepEqual(S.validate({ anyOf: [{ type: "string" }, { type: "integer" }] }, 3), []);
  assert.equal(S.validate({ anyOf: [{ type: "string" }, { type: "integer" }] }, true).length, 1);
  assert.match(S.validate({ type: "object", required: ["q"] }, {})[0], /\$\.q: is required/);
});

test("schema: form model only for flat schemas; starting query prefers examples then defaults", () => {
  const f = S.formModel(staticSchema);
  assert.deepEqual(f.map((x) => [x.name, x.kind]), [["mode", "enum"], ["text", "string"], ["rows", "integer"]]);
  assert.equal(S.formModel({ type: "object", properties: { nested: { type: "object" } } }), null);
  assert.equal(S.formModel({ type: "string" }), null);
  assert.deepEqual(S.startingQuery(staticSchema), { mode: "echo" });
  assert.deepEqual(S.startingQuery(staticSchema, [{ query: { mode: "generate", rows: 5 } }]), { mode: "generate", rows: 5 });
  assert.equal(S.parseJson("{").ok, false);
  assert.deepEqual(S.parseJson('{"a":1}'), { ok: true, value: { a: 1 } });
});

test("chart maths: ticks, time ticks, labels, downsampling keeps spikes, nearest index", () => {
  assert.deepEqual(C.niceTicks(0, 100, 5), [0, 20, 40, 60, 80, 100]);
  assert.deepEqual(C.niceTicks(0.1, 0.5, 4), [0.1, 0.2, 0.3, 0.4, 0.5]);
  assert.deepEqual(C.niceTicks(3, 3), [3]);
  assert.deepEqual(C.niceTicks(NaN, 3), []);
  const t0 = Date.UTC(2026, 0, 1, 0, 0, 0);
  const tt = C.timeTicks(t0 + 1000, t0 + 3600e3, 6);
  assert.ok(tt.length >= 3 && tt.length <= 8 && tt.every((t) => t % 600e3 === 0 || t % 300e3 === 0), String(tt.length));
  assert.equal(C.formatTime(t0 + 3600e3 * 5 + 60e3 * 7, 3600e3), "05:07");
  assert.equal(C.formatTime(t0, 5 * 864e5), "01-01");
  assert.equal(C.formatNumber(12345), "12.3k");
  assert.equal(C.formatNumber(0.00123), "0.00123");
  const pts = Array.from({ length: 10000 }, (_, i) => ({ t: i, v: i === 4321 ? 1000 : i % 7 }));
  const ds = C.downsample(pts, 200);
  assert.ok(ds.length <= 260 && ds.length >= 100, String(ds.length));
  assert.ok(ds.some((p) => p.v === 1000), "the spike must survive downsampling");
  assert.ok(ds.every((p, i) => i === 0 || p.t >= ds[i - 1].t), "stays sorted");
  assert.equal(C.nearestIndex([{ t: 0 }, { t: 10 }, { t: 20 }], 14), 1);
  assert.equal(C.nearestIndex([{ t: 0 }, { t: 10 }, { t: 20 }], 16), 2);
  assert.equal(C.nearestIndex([], 1), -1);
});

const P = (id, x, y, w, h) => ({ id, title: id, datasourceId: "d", query: {}, viz: "table", x, y, w, h });
const noOverlap = (ps) => ps.every((a, i) => ps.every((b, j) => i === j || !M.overlaps(a, b)));

test("grid: moving a panel onto another pushes it and never overlaps; stays inside 12 columns", () => {
  const ps = [P("a", 0, 0, 6, 3), P("b", 6, 0, 6, 3), P("c", 0, 3, 12, 2)];
  const moved = M.movePanel(ps, "a", 6, 0); // a lands on b
  assert.ok(noOverlap(moved));
  const a = moved.find((p) => p.id === "a");
  assert.deepEqual([a.x, a.y], [6, 0], "the moved panel keeps its target spot");
  assert.ok(moved.find((p) => p.id === "b").y >= 3, "b is pushed below a");
  const far = M.movePanel(ps, "b", 50, -9);
  const b = far.find((p) => p.id === "b");
  assert.deepEqual([b.x, b.y], [6, 0], "clamped to the right edge and top");
  assert.ok(far.every((p) => p.x >= 0 && p.x + p.w <= M.COLS));
});

test("grid: resize clamps to min size and the grid width, panels below flow down", () => {
  const ps = [P("a", 0, 0, 6, 3), P("b", 0, 3, 6, 3)];
  const r = M.resizePanel(ps, "a", 20, 2);
  assert.equal(r[0].w, M.COLS);
  assert.ok(r[1].y >= r[0].y + r[0].h && noOverlap(r));
  const small = M.resizePanel(ps, "a", -50, -50);
  assert.deepEqual([small[0].w, small[0].h], [M.MIN_W, M.MIN_H]);
  assert.ok(small[1].y <= 3, "gravity pulls b up when a shrinks");
  assert.equal(M.layoutHeight(M.addPanel(ps, { id: "n", title: "n", datasourceId: "d", query: {}, viz: "stat" })), 10);
});

test("grid: settle is idempotent on any valid layout (property check over random layouts)", () => {
  let seed = 7;
  const rnd = () => ((seed = (seed * 1664525 + 1013904223) >>> 0) / 2 ** 32);
  for (let n = 0; n < 200; n++) {
    const ps = Array.from({ length: 1 + Math.floor(rnd() * 8) }, (_, i) => P("p" + i, Math.floor(rnd() * 12), Math.floor(rnd() * 10), 2 + Math.floor(rnd() * 8), 2 + Math.floor(rnd() * 4)));
    const once = M.settle(ps), twice = M.settle(once);
    assert.ok(noOverlap(once), JSON.stringify(ps));
    assert.deepEqual(twice, once);
    assert.deepEqual(once.map((p) => p.id), ps.map((p) => p.id), "order preserved");
  }
});

const dash = { id: "d1", name: "Ops", description: "Latency", tags: ["prod"], timeRange: { from: "now-6h", to: "now" }, updatedAt: "2026-01-01T00:00:00Z",
  panels: [{ ...P("p1", 0, 0, 6, 4), viz: "timeseries", query: { mode: "generate", rows: 5 } }] };

test("dashboard export/import: round trip, fresh id, versioned", () => {
  const text = M.exportDashboard(dash);
  assert.equal(JSON.parse(text).schemaVersion, M.DASHBOARD_SCHEMA_VERSION);
  assert.equal(JSON.parse(text).kind, "nebula.dashboard");
  const r = M.importDashboard(text, { now: "T" });
  assert.ok(r.ok);
  assert.deepEqual({ ...r.dashboard, updatedAt: "" }, { ...dash, updatedAt: "" });
  const copy = M.importDashboard(text, { freshId: true });
  assert.notEqual(copy.dashboard.id, "d1");
  assert.equal(copy.dashboard.name, "Ops");
});

test("dashboard import: rejects newer versions, wrong kind, bad shapes; migrates version 0", () => {
  const bad = (v) => M.importDashboard(typeof v === "string" ? v : JSON.stringify(v));
  assert.match(bad({ schemaVersion: 99, dashboard: dash }).errors[0], /version 99/);
  assert.match(bad({ kind: "other", dashboard: dash }).errors[0], /Unexpected kind/);
  assert.match(bad("{nope").errors[0], /Not valid JSON/);
  assert.match(bad([]).errors[0], /Expected a JSON object/);
  const r = bad({ schemaVersion: 1, dashboard: { name: "", panels: [{ viz: "pie" }, 3] } });
  assert.ok(!r.ok && r.errors.length >= 3, r.errors.join("|"));
  // version 0: no schemaVersion, panels used `ds` and `type`
  const v0 = bad({ name: "Old", panels: [{ id: "x", title: "T", ds: "static1", type: "table", x: 0, y: 0, w: 6, h: 3, query: {} }] });
  assert.ok(v0.ok, JSON.stringify(v0));
  assert.equal(v0.dashboard.panels[0].datasourceId, "static1");
  assert.equal(v0.dashboard.panels[0].viz, "table");
  // hostile ids are replaced, duplicates made unique
  const dup = bad({ schemaVersion: 1, dashboard: { name: "D", panels: [{ ...dash.panels[0], id: "../x" }, { ...dash.panels[0], id: "a" }, { ...dash.panels[0], id: "a" }] } });
  const ids = dup.dashboard.panels.map((p) => p.id);
  assert.equal(new Set(ids).size, 3);
  assert.ok(ids.every((i) => /^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(i)));
});

test("ids are storage-key safe", () => {
  for (const n of ["", "My Dashboard!", "ÄÖ ü", "../../etc", "x".repeat(300)]) assert.match(M.newId(n), /^[a-z0-9][a-z0-9-]{0,40}$/);
  assert.notEqual(M.newId("a"), M.newId("a"));
});

const docs = [
  { id: "1", kind: "dashboard", title: "Checkout latency", body: "p99 latency of the checkout service\nerrors", tags: ["prod"], url: "/dashboards/1" },
  { id: "2", kind: "dashboard", title: "Billing overview", body: "latency is mentioned once here", url: "/dashboards/2" },
  { id: "3", kind: "query", title: "Slow requests", body: "checkout service requests slower than one second", url: "/explore?q=3" },
  { id: "4", kind: "datasource", title: "Metrics", body: "prometheus counters gauges", tags: ["prometheus"], url: "/explore?ds=4" },
  { id: "5", kind: "query", title: "latency", body: "", url: "/explore?q=5" },
];
const ix = R.buildIndex(docs);

test("search: title matches outrank body matches; exact title outranks the rest; all-terms beats partial", () => {
  const h = R.search(ix, "latency");
  assert.equal(h[0].doc.id, "5", "exact title");
  assert.ok(h.findIndex((x) => x.doc.id === "1") < h.findIndex((x) => x.doc.id === "2"), "title+body beats one body mention");
  const two = R.search(ix, "checkout latency");
  assert.equal(two[0].doc.id, "1");
  assert.ok(two.some((x) => x.doc.id === "3") && two.some((x) => x.doc.id === "2"), "partial matches are still returned, lower");
  assert.ok(two[0].score > two.at(-1).score);
});

test("search: prefix, camelCase, kinds filter, limit, no match, stable order", () => {
  assert.deepEqual(R.search(ix, "prom").map((x) => x.doc.id), ["4"], "prefix of a term");
  assert.deepEqual(R.search(ix, "p").map((x) => x.doc.id), [], "one letter is too short to prefix-expand");
  assert.deepEqual(R.tokenize("fooBar baz_qux-9"), ["foo", "bar", "baz", "qux", "9"]);
  assert.deepEqual(R.search(ix, "latency", { kinds: ["query"] }).map((x) => x.doc.id), ["5"]);
  assert.equal(R.search(ix, "latency", { limit: 1 }).length, 1);
  assert.deepEqual(R.search(ix, "zzzz"), []);
  assert.deepEqual(R.search(ix, "   "), []);
  assert.deepEqual(R.search(ix, "checkout").map((x) => x.doc.id), R.search(ix, "checkout").map((x) => x.doc.id));
  const s = R.search(ix, "second")[0];
  assert.match(s.snippet, /second/);
  assert.deepEqual(s.matched, ["second"]);
});

test("search docs: dashboards index panel titles and query text; datasources index query schema fields", () => {
  const d = D.dashboardDoc({ ...dash, panels: [{ ...dash.panels[0], title: "Tail latency" }] });
  assert.equal(d.url, "/dashboards/d1");
  const q = D.queryDoc({ id: "q 1", name: "Rows", datasourceId: "s1", query: { mode: "generate" }, updatedAt: "" }, { id: "s1", name: "Demo", type: "static", capabilities: [] });
  assert.equal(q.url, "/explore?q=q%201");
  const ds = D.datasourceDoc({ id: "s1", name: "Demo", type: "static", capabilities: ["query"] }, { type: "static", configSchema: {}, querySchema: { properties: { sleepMs: { description: "Delay before answering" } } }, examples: [{ name: "echo", query: {} }] });
  const ix2 = R.buildIndex([d, q, ds]);
  assert.equal(R.search(ix2, "tail")[0].doc.kind, "dashboard");
  assert.equal(R.search(ix2, "generate")[0].doc.kind, "query");
  assert.equal(R.search(ix2, "sleepMs")[0].doc.kind, "datasource");
  assert.equal(R.search(ix2, "delay")[0].doc.id, "s1");
});

// ---- the Search extension's entry: agent action and graceful absence of ctx.agent ----
const searchOut = join(tmp, "search-entry.mjs");
await build({ entryPoints: [join(root, "extensions/search/web/src/index.ts")], outfile: searchOut, bundle: true, format: "esm", logLevel: "silent", platform: "node",
  jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text" }, alias: { "@nebula/ui/viz": join(root, "packages/ui/src/viz.ts"), "@nebula/ui/data": join(root, "packages/ui/src/data.ts"), "@nebula/ui": join(root, "packages/ui/src/index.ts") }, external: ["@nebula/sdk"],
  plugins: [{ name: "sdk-stub", setup: (b) => b.onResolve({ filter: /^@nebula\/sdk$/ }, () => ({ path: join(root, "packages/sdk/src/index.ts") })) }] });
const searchExt = (await import(pathToFileURL(searchOut).href)).default;

const fakeCtx = (agent) => {
  const reg = { routes: [], nav: [], commands: [] };
  const entries = (v) => v.map((x, i) => ({ key: x.id, value: x, updatedAt: "t" + i }));
  return { reg, ctx: {
    agent,
    ui: { registerRoute: (r) => reg.routes.push(r), registerNav: (n) => reg.nav.push(n), registerCommand: (c) => reg.commands.push(c), navigate() {} },
    storage: { listFrom: async (ext, scope, prefix) => (ext === "nebula.dashboards" ? entries([dash]) : ext === "nebula.explore" ? entries([{ id: "q1", name: "Checkout slow", datasourceId: "s1", query: { mode: "generate" }, updatedAt: "" }]) : []) },
    data: { listDatasources: async () => [{ id: "s1", name: "Demo", type: "static", capabilities: [] }], datasourceType: async () => ({ type: "static", configSchema: {}, querySchema: { properties: { rows: { description: "row count" } } } }) },
  } };
};

test("search extension: registers a structured agent action that returns ranked results", async () => {
  let action;
  const { ctx, reg } = fakeCtx({ registerAction: (a) => { action = a; return { dispose() {} }; }, publishContext: () => ({ dispose() {} }) });
  searchExt.activate(ctx);
  assert.equal(reg.routes[0].path, "/search");
  assert.ok(reg.nav.length === 1 && reg.commands.length === 1);
  assert.equal(action.id, "search");
  assert.equal(action.safe, true, "read only: runs without a click in the agent panel (M7.4)");
  assert.deepEqual(S.validate(action.schema, { text: "ops" }), []);
  assert.ok(S.validate(action.schema, { text: "" }).length > 0 && S.validate(action.schema, {}).length > 0);
  assert.ok(S.validate(action.schema, { text: "x", limit: 500 }).length > 0 && S.validate(action.schema, { text: "x", extra: 1 }).length > 0);
  const out = await action.run({ text: "ops", limit: 5 });
  assert.equal(out.results[0].kind, "dashboard");
  assert.equal(out.results[0].url, "/dashboards/d1");
  assert.equal(out.results[0].id, "d1");
  assert.ok(out.total >= 1 && typeof out.results[0].score === "number" && out.results[0].matched.includes("ops"));
  const q = await action.run({ text: "checkout", kinds: ["query"] });
  assert.deepEqual(q.results.map((r) => [r.kind, r.id]), [["query", "q1"]]);
  assert.equal((await action.run({ text: "row count" })).results[0].kind, "datasource");
  assert.deepEqual((await action.run({ text: "nothing-here-xyz" })).results, []);
});

test("search extension: activates without ctx.agent and reports unreadable sources instead of failing", async () => {
  const { ctx, reg } = fakeCtx(undefined);
  searchExt.activate(ctx);
  assert.equal(reg.routes.length, 1, "no ctx.agent: route still registered");
  const C2 = await load("extensions/search/web/src/corpus.ts");
  ctx.storage.listFrom = async () => { throw new Error("needs the kv:read permission"); };
  const c = await C2.loadCorpus(ctx);
  assert.equal(c.docs.filter((d) => d.kind === "datasource").length, 1, "datasources are still searchable");
  assert.ok(c.problems.some((p) => /dashboards/i.test(p.what) && /needs the kv:read/.test(p.detail || p.why)));
});

// ---- punch list 2: plain language instead of developer text
const PLN = await load("extensions/_shared/src/plain.ts");
const RSN = await load("extensions/_shared/src/reason.ts");
test("X25.71: humanError maps not_implemented to a product sentence and keeps the original in detail", () => {
  const e = Object.assign(new Error("operation listUsers is defined in the API but not implemented yet"), { code: "not_implemented" });
  const h = PLN.humanError(e);
  assert.match(h.summary, /not available on this server yet/);
  assert.doesNotMatch(h.summary, /operation|milestone|PLAN/i);
  assert.match(h.detail, /listUsers/);
});

test("humanError: API paths, ids and JSON go to detail, the summary is a sentence with a next action", () => {
  const e = new Error("no such datasource: x");
  e.hint = "List datasources with GET /v1/datasources";
  const h = PLN.humanError(e);
  assert.match(h.summary, /data source no longer exists/);
  assert.doesNotMatch(h.summary, /\/v1|GET/);
  assert.match(h.detail, /GET \/v1\/datasources/, "the original stays available behind Details");
  assert.match(PLN.humanError("Failed to fetch").summary, /Could not reach Nebula/);
  const dev = PLN.humanError('upstream returned {"code":500,"msg":"x"}');
  assert.doesNotMatch(dev.summary, /[{}]/);
  assert.match(dev.detail, /"code":500/);
  assert.deepEqual(PLN.humanError("The query has no rows."), { summary: "The query has no rows.", detail: "" }, "an already human message is kept as is");
  assert.equal(PLN.humanError("").detail, "");
});

test("search docs: result summaries come from titles and counts, never indexed JSON", () => {
  const d = { id: "d1", name: "Ops", panels: ["Latency", "Errors", "Traffic", "Saturation"].map((t, i) => ({ id: "p" + i, title: t, viz: "timeseries", datasourceId: "x", query: { mode: "echo" }, x: 0, y: i, w: 6, h: 3 })), timeRange: { from: "now-1h", to: "now" } };
  const doc = D.dashboardDoc(d);
  assert.equal(doc.summary, "4 panels: Latency, Errors, Traffic, +1 more");
  assert.doesNotMatch(doc.summary, /[{}]/);
  assert.equal(D.dashboardDoc({ ...d, panels: [] }).summary, "No panels yet");
  assert.match(D.queryDoc({ id: "q", name: "Q", datasourceId: "x", query: {} }, { id: "x", name: "Logs", type: "t" }).summary, /Saved query on Logs/);
});

test("X25.p24-2/3: a failed connection reads as a plain sentence, with no code prefix, config key or API route", () => {
  const e = Object.assign(new Error("upstream: The connection was refused. Check the address and the port."), { hint: "Check the datasource settings with POST /v1/datasources/{id}/test." });
  const h = PLN.humanError(e);
  assert.equal(h.summary, "The connection was refused. Check the address and the port.");
  assert.doesNotMatch(h.summary + h.detail, /upstream|POST|\/v1\//);
  const b = RSN.cleanReason("blocked: destination address is blocked: private address 10.1.2.3; an operator must allow its range in connectors.allowed_address_ranges");
  assert.equal(b, "This address is not allowed: private address 10.1.2.3. Ask the person who runs this server to allow its range.");
  assert.equal(RSN.cleanReason(""), "");
});
