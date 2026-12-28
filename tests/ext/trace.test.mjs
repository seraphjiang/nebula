// Unit tests for the Trace extension: span model (tree, critical path, self time), summaries (RED, dependencies), the query builders
// (filters never reach a query as raw text) and the store with a fake extension context (no browser).
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const tmp = mkdtempSync(join(tmpdir(), "trace-logic-"));
const load = async (rel) => {
  const out = join(tmp, rel.replace(/[/.]/g, "_") + ".mjs");
  await build({ entryPoints: [join(root, rel)], outfile: out, bundle: true, format: "esm", logLevel: "silent", alias: { "@nebula/sdk": join(root, "packages/sdk/src/index.ts") } });
  return import(pathToFileURL(out).href);
};
const M = await load("extensions/trace/web/src/model.ts");
const Q = await load("extensions/trace/web/src/queries.ts");
const S = await load("extensions/trace/web/src/store.ts");
const TM = await load("packages/sdk/src/time.ts");

const TID = "e0e568a7bca32cbaefa36d41635570eb";
const T0 = Date.parse("2026-12-26T10:00:00Z");
const iso = (ms) => new Date(T0 + ms).toISOString();
const COLS = ["traceId", "spanId", "parentSpanId", "serviceName", "operation", "startTime", "durationMs", "status", "kind", "attributes"];
const TYPES = ["string", "string", "string", "string", "string", "time", "number", "string", "string", "json"];
const traceFrame = (spans) => ({ fields: COLS.map((name, i) => ({ name, type: TYPES[i] })), values: COLS.map((_, c) => spans.map((s) => s[c])), meta: { shape: "trace" } });
// frontend(0..100) -> checkout(10..90) -> payment(20..70, error) ; checkout -> db(75..88) ; frontend -> cache(5..9)
const SPANS = [
  [TID, "a1a1a1a1", "", "frontend", "GET /", iso(0), 100, "OK", "SERVER", { "http.route": "/" }],
  [TID, "b2b2b2b2", "a1a1a1a1", "checkout", "POST /checkout", iso(10), 80, "OK", "SERVER", {}],
  [TID, "c3c3c3c3", "b2b2b2b2", "payment", "charge", iso(20), 50, "ERROR", "CLIENT", { events: [{ name: "exception", time: iso(30), attributes: { "exception.message": "card declined" } }], "http.status": 500 }],
  [TID, "d4d4d4d4", "b2b2b2b2", "db", "SELECT", iso(75), 13, "OK", "CLIENT", {}],
  [TID, "e5e5e5e5", "a1a1a1a1", "cache", "GET", iso(5), 4, "OK", "CLIENT", {}],
];

test("spansFromFrame reads spans, errors, attributes and events (events leave the attributes)", () => {
  const spans = M.spansFromFrame(traceFrame(SPANS));
  assert.equal(spans.length, 5);
  const c = spans.find((s) => s.spanId === "c3c3c3c3");
  assert.equal(c.isError, true); assert.equal(c.durationMs, 50); assert.equal(c.endMs, c.startMs + 50);
  assert.deepEqual(c.events.map((e) => e.name), ["exception"]);
  assert.equal(c.events[0].attributes["exception.message"], "card declined");
  assert.deepEqual(Object.keys(c.attributes), ["http.status"]);
  assert.equal(M.spansFromFrame(traceFrame(SPANS), 2).length, 2, "bounded");
  assert.equal(M.isErrorStatus("STATUS_CODE_ERROR"), true); assert.equal(M.isErrorStatus("OK"), false);
});

test("buildTree: parents from parentSpanId, missing parent is a root, children by start, cycles are cut", () => {
  const roots = M.buildTree(M.spansFromFrame(traceFrame(SPANS)));
  assert.equal(roots.length, 1);
  assert.deepEqual(roots[0].children.map((c) => c.span.spanId), ["e5e5e5e5", "b2b2b2b2"], "ordered by start time");
  assert.deepEqual(roots[0].children[1].children.map((c) => [c.span.spanId, c.depth]), [["c3c3c3c3", 2], ["d4d4d4d4", 2]]);
  const orphan = M.buildTree(M.spansFromFrame(traceFrame([[TID, "x", "gone", "s", "o", iso(0), 1, "OK", "", {}], [TID, "y", "x", "s", "o", iso(1), 1, "OK", "", {}]])));
  assert.deepEqual(orphan.map((r) => r.span.spanId), ["x"]);
  const cyc = M.buildTree(M.spansFromFrame(traceFrame([[TID, "p", "q", "s", "o", iso(0), 1, "OK", "", {}], [TID, "q", "p", "s", "o", iso(1), 1, "OK", "", {}], [TID, "self", "self", "s", "o", iso(2), 1, "OK", "", {}]])));
  assert.equal(cyc.length, 2, "one of the cycle and the self-parent become roots; nothing is lost or looped");
  const count = (ns) => ns.reduce((a, n) => a + 1 + count(n.children), 0);
  assert.equal(count(cyc), 3);
});

test("visibleRows hides collapsed subtrees and counts them; criticalPath follows the latest-ending child", () => {
  const roots = M.buildTree(M.spansFromFrame(traceFrame(SPANS)));
  assert.deepEqual(M.visibleRows(roots, new Set()).map((r) => r.node.span.spanId), ["a1a1a1a1", "e5e5e5e5", "b2b2b2b2", "c3c3c3c3", "d4d4d4d4"]);
  const closed = M.visibleRows(roots, new Set(["b2b2b2b2"]));
  assert.deepEqual(closed.map((r) => r.node.span.spanId), ["a1a1a1a1", "e5e5e5e5", "b2b2b2b2"]);
  assert.deepEqual([closed[2].expanded, closed[2].hidden], [false, 2]);
  assert.equal(M.visibleRows(roots, new Set(["e5e5e5e5"])).find((r) => r.node.span.spanId === "e5e5e5e5").expanded, true, "a leaf cannot be collapsed");
  // payment ends at 70, db at 88: the chain that decides the end is a1 -> b2 -> d4
  assert.deepEqual([...M.criticalPath(roots)], ["a1a1a1a1", "b2b2b2b2", "d4d4d4d4"]);
});

test("selfTime subtracts the union of children; bounds and traceInfo summarise", () => {
  const spans = M.spansFromFrame(traceFrame(SPANS)), roots = M.buildTree(spans);
  const b2 = roots[0].children[1];
  assert.equal(M.selfTimeMs(b2), 80 - (50 + 13), "children 20-70 and 75-88 do not overlap");
  assert.equal(M.selfTimeMs(roots[0]), 100 - (4 + 80));
  const info = M.traceInfo(spans, roots);
  assert.deepEqual([info.spans, info.errors, info.durationMs, info.rootService, info.services], [5, 1, 100, "frontend", ["cache", "checkout", "db", "frontend", "payment"]]);
});

test("redRows: rates, error ratios and ordering; dependencyEdges: only calls across services", () => {
  const f = { fields: ["service", "requests", "errors", "avgMs", "p50", "p95", "p99"].map((name) => ({ name, type: name === "service" ? "string" : "number" })),
    values: [["a", "b"], [100, 400], [5, 0], [10, 20], [8, 15], [30, 40], [50, 60]] };
  const r = M.redRows(f, 100);
  assert.deepEqual(r.map((x) => x.service), ["b", "a"]);
  assert.deepEqual([r[1].errorRate, r[1].ratePerSec, r[0].p95], [0.05, 1, 40]);
  const e = M.dependencyEdges(M.spansFromFrame(traceFrame(SPANS)));
  assert.deepEqual(e.map((x) => `${x.caller}>${x.callee}:${x.calls}/${x.errors}`).sort(), ["checkout>db:1/0", "checkout>payment:1/1", "frontend>cache:1/0", "frontend>checkout:1/0"]);
  assert.deepEqual(M.dependencyEdges(M.spansFromFrame(traceFrame([[TID, "a", "", "s", "o", iso(0), 1, "OK", "", {}], [TID, "b", "a", "s", "o", iso(0), 1, "OK", "", {}]]))), [], "same service is not a dependency");
});

test("traceRows merges root spans (OpenSearch) into the aggregate; fmtMs formats", () => {
  const agg = { fields: ["traceId", "startTime", "durationMs", "spans", "errors"].map((name) => ({ name, type: "string" })), values: [[TID], [iso(0)], [12], [2], [1]] };
  const roots = { fields: ["trace_id", "service", "name", "duration_ms"].map((name) => ({ name, type: "string" })), values: [[TID], ["frontend"], ["GET /"], [100]] };
  const [row] = M.traceRows(agg, roots);
  assert.deepEqual([row.rootService, row.rootOperation, row.durationMs, row.spans, row.errors], ["frontend", "GET /", 100, 2, 1]);
  assert.equal(M.traceRows(agg)[0].durationMs, 12);
  assert.deepEqual([M.fmtMs(0.4), M.fmtMs(12.345), M.fmtMs(250), M.fmtMs(1500), M.fmtMs(0)], ["400 \u00b5s", "12.3 ms", "250 ms", "1.50 s", "0 ms"]);
});

// ---- queries ----
const SRC = Q.DEFAULT_SOURCES;
test("search (OpenSearch): structured PPL, literals escaped, injection stays inside one literal", () => {
  const f = { ...Q.EMPTY_FILTERS, service: "front'end", operation: "GET | stats", minMs: 100, status: "error", tags: [{ key: "http.route", value: "/a'b\\" }] };
  const r = Q.searchReq("opensearch", SRC.opensearch, f);
  assert.equal(r.language, "ppl"); assert.equal(r.timeField, "@timestamp");
  assert.equal(r.text, "source=otel-traces-demo | where service = 'front''end' and name = 'GET | stats' and duration_ms >= 100 and status_code = 'ERROR' and attributes.http.route = '/a''b\\\\' | eval err = if(upper(status_code) = 'ERROR', 1, 0) | stats count() as spans, sum(err) as errors, max(duration_ms) as durationMs, min(@timestamp) as startTime by trace_id | rename trace_id as traceId | sort - startTime | head 25");
  assert.throws(() => Q.searchReq("opensearch", SRC.opensearch, { ...Q.EMPTY_FILTERS, service: "a\nb" }), /control characters/);
  assert.throws(() => Q.searchReq("opensearch", SRC.opensearch, { ...Q.EMPTY_FILTERS, tags: [{ key: "a b; drop", value: "x" }] }), /not a valid tag key/);
  assert.throws(() => Q.searchReq("opensearch", { traces: "x | head 1", logs: "l" }, Q.EMPTY_FILTERS), /not a valid index name/);
  assert.throws(() => Q.searchReq("opensearch", SRC.opensearch, { ...Q.EMPTY_FILTERS, minMs: -1 }), /0 or more/);
  assert.throws(() => Q.searchReq("opensearch", SRC.opensearch, { ...Q.EMPTY_FILTERS, minMs: 5, maxMs: 2 }), /above max/);
  assert.throws(() => Q.searchReq("opensearch", SRC.opensearch, { ...Q.EMPTY_FILTERS, minMs: NaN }), /milliseconds/);
});
test("search (ClickHouse): bound parameters, never the user's text in the SQL", () => {
  const evil = "x' OR 1=1; DROP TABLE t --";
  const r = Q.searchReq("clickhouse", SRC.clickhouse, { ...Q.EMPTY_FILTERS, service: evil, operation: evil, minMs: 5, maxMs: 90, status: "ok", tags: [{ key: "http.route", value: evil }], limit: 10 });
  assert.equal(r.language, "sql");
  assert.ok(!r.text.includes("DROP") && !r.text.includes("OR 1=1"));
  assert.match(r.text, /ServiceName = \{service:String\} AND SpanName = \{operation:String\} AND Duration >= \{minMs:Float64\} \* 1000000 AND Duration <= \{maxMs:Float64\} \* 1000000 AND StatusCode != 'ERROR' AND SpanAttributes\[\{tk0:String\}\] = \{tv0:String\}/);
  assert.deepEqual(r.params, { service: evil, operation: evil, minMs: 5, maxMs: 90, tk0: "http.route", tv0: evil });
  assert.match(r.text, /FROM otel\.otel_traces WHERE TraceId IN \(SELECT TraceId FROM otel\.otel_traces WHERE Timestamp >= \{from:DateTime64\(3\)\}/);
  assert.match(r.text, /LIMIT 10$/);
  assert.throws(() => Q.searchReq("clickhouse", { traces: "t; DROP", logs: "l" }, Q.EMPTY_FILTERS), /table name/);
});
test("trace, logs, roots, red and spans requests", () => {
  const t = Q.traceReq("opensearch", SRC.opensearch, TID);
  assert.equal(t.text, `source=otel-traces-demo | where trace_id = '${TID}' | sort @timestamp | head 5000`);
  assert.deepEqual([t.shape, t.ranged, t.traceColumns.operation], ["trace", false, "name"]);
  const c = Q.traceReq("clickhouse", SRC.clickhouse, TID);
  assert.deepEqual([c.params, c.ranged, c.shape], [{ traceId: TID }, false, "trace"]);
  assert.throws(() => Q.traceReq("opensearch", SRC.opensearch, "x' | head 1"), /not a trace id/);
  assert.throws(() => Q.logsReq("clickhouse", SRC.clickhouse, TID, "z' OR 1=1"), /not a trace or span id/);
  assert.equal(Q.logsReq("opensearch", SRC.opensearch, TID, "ab12cd34ab12cd34").text, `source=otel-logs-demo | where trace_id = '${TID}' and span_id = 'ab12cd34ab12cd34' | sort @timestamp | head 200`);
  const lc = Q.logsReq("clickhouse", SRC.clickhouse, TID);
  assert.deepEqual(lc.params, { traceId: TID }); assert.match(lc.text, /WHERE TraceId = \{traceId:String\} ORDER BY/);
  assert.match(Q.logsReq("clickhouse", SRC.clickhouse, TID, undefined, true).text, new RegExp(`WHERE TraceId = '${TID}' ORDER`));
  assert.equal(Q.rootsReq("clickhouse", SRC.clickhouse, [TID]), null);
  assert.match(Q.rootsReq("opensearch", SRC.opensearch, [TID, "abcdef0123"]).text, new RegExp(`where trace_id = '${TID}' or trace_id = 'abcdef0123' \\| where parent_span_id = ''`));
  assert.match(Q.redReq("opensearch", SRC.opensearch).text, /where kind = 'SERVER'.*percentile\(duration_ms, 95\) as p95, .* by service/);
  assert.match(Q.redReq("clickhouse", SRC.clickhouse).text, /SpanKind = 'SERVER'.*GROUP BY ServiceName/);
  assert.match(Q.spansReq("opensearch", SRC.opensearch, 100).text, /sort - @timestamp \| head 100 \| fields trace_id, span_id/);
  const link = Q.explorerLink("ds1", "clickhouse", SRC.clickhouse, TID);
  assert.match(link, /^\/explorer\?ds=ds1&lang=sql&q=SELECT\+Timestamp/);
  assert.ok(!decodeURIComponent(link).includes("{traceId"), "the Explorer has no parameters, so the id is written in");
});
test("parseTags", () => {
  assert.deepEqual(Q.parseTags("a=b\n c = d=e ,x"), [{ key: "a", value: "b" }, { key: "c", value: "d=e" }, { key: "x", value: "" }]);
});

// ---- the store ----
function fakeCtx({ queryLog = [], fail, frames = {}, time } = {}) {
  const dsList = [{ id: "d-os", name: "Logs", type: "opensearch", default: true }, { id: "d-ch", name: "CH", type: "clickhouse" }, { id: "d-pr", name: "Prom", type: "prometheus" }];
  const json = (body, status = 200) => new Response(JSON.stringify(body), { status });
  const mem = new Map();
  const ctx = {
    ...(time ? { time } : {}),
    data: { listDatasources: async () => dsList },
    storage: { get: async (s, k) => mem.get(s + k), list: async (s, prefix = "") => [...mem].filter(([k]) => k.startsWith(s + prefix)).map(([k, v]) => ({ key: k.slice(s.length), value: v, updatedAt: "" })), set: async (s, k, v) => void mem.set(s + k, v) },
    ui: { navigate: (p) => (ctx.navigated = p) },
    api: { fetch: async (path, init) => {
      const body = JSON.parse(init.body); queryLog.push({ path, body });
      if (fail) return json({ code: "upstream_error", message: "boom", hint: "check it" }, 502);
      const f = frames(body);
      return f ? json({ frames: [f], language: body.language, datasource: body.datasource }) : json({ frames: [] });
    } },
  };
  return { ctx, queryLog, mem };
}
const table = (names, values) => ({ fields: names.map((name) => ({ name, type: "string" })), values, meta: { shape: "table" } });
const router = (body) => {
  if (body.shape === "trace" && body.text.includes(TID)) return traceFrame(SPANS);
  if (/by trace_id/.test(body.text)) return table(["traceId", "startTime", "durationMs", "spans", "errors"], [[TID, "abcdef0123456789"], [iso(0), iso(1)], [100, 5], [5, 1], [1, 0]]);
  if (/parent_span_id = ''/.test(body.text)) return table(["trace_id", "service", "name", "duration_ms"], [[TID], ["frontend"], ["GET /"], [100]]);
  if (/source=otel-logs-demo/.test(body.text)) return table(["@timestamp", "service", "severity_text", "body", "span_id"], [[iso(1)], ["payment"], ["ERROR"], ["card declined"], ["c3c3c3c3"]]);
  if (/percentile/.test(body.text)) return table(["service", "requests", "errors", "avgMs", "p50", "p95", "p99"], [["a"], [10], [1], [5], [4], [9], [12]]);
  if (/fields trace_id, span_id/.test(body.text)) return traceFrame(SPANS);
  return null;
};
const fresh = async (o) => { const f = fakeCtx({ frames: router, ...o }); const x = S.createTrace(f.ctx); await x.init(); return { ...f, x }; };

test("store: init keeps only OpenSearch and ClickHouse datasources and picks the default", async () => {
  const { x } = await fresh();
  assert.deepEqual(x.get().datasources.map((d) => d.id), ["d-os", "d-ch"]);
  assert.equal(x.get().dsId, "d-os");
  assert.throws(() => x.setDatasource("d-pr"), /unsupported/);
});
test("store: search sends the built query with range and time field, then fills the roots; errors keep message and hint", async () => {
  const { x, queryLog } = await fresh();
  x.setForm({ service: "frontend", status: "error", minMs: "50", tags: "http_route=/checkout" });
  await x.search();
  const qs = queryLog.map((q) => q.body);
  assert.equal(qs.length, 2);
  assert.deepEqual([qs[0].datasource, qs[0].language, qs[0].timeField, qs[0].timeRange], ["d-os", "ppl", "@timestamp", { from: "now-1h", to: "now" }]);
  assert.match(qs[0].text, /where service = 'frontend' and duration_ms >= 50 and status_code = 'ERROR' and attributes\.http_route = '\/checkout'/);
  const s = x.get().search;
  assert.equal(s.phase, "ok"); assert.equal(s.rows.length, 2);
  assert.deepEqual([s.rows[0].rootService, s.rows[0].durationMs], ["frontend", 100]);
  x.setForm({ minMs: "abc" }); await x.search();
  assert.equal(x.get().search.phase, "error"); assert.match(x.get().search.error, /Min duration/);
  assert.equal(queryLog.length, 2, "a bad form never reaches the server");
  const bad = await fresh({ fail: true }); await bad.x.search();
  assert.match(bad.x.get().search.error, /boom check it/);
});
test("store: loadTrace builds the tree and critical path, loads linked logs, and selects, collapses, expands", async () => {
  const { x, queryLog } = await fresh();
  await x.loadTrace(TID); await new Promise((r) => setTimeout(r, 20));
  const t = x.get().trace;
  assert.equal(t.phase, "ok"); assert.equal(t.info.spans, 5); assert.deepEqual([...t.critical], ["a1a1a1a1", "b2b2b2b2", "d4d4d4d4"]);
  assert.equal(t.selected, "a1a1a1a1");
  assert.equal(queryLog[0].body.timeRange, undefined, "a trace is found by id, not by time");
  assert.equal(t.logs.phase, "ok"); assert.equal(t.logs.rows[0].body, "card declined");
  assert.match(t.logs.link, /^\/explorer\?ds=d-os&lang=ppl&q=/);
  x.toggle("b2b2b2b2"); assert.deepEqual(x.rows().map((r) => r.node.span.spanId), ["a1a1a1a1", "e5e5e5e5", "b2b2b2b2"]);
  x.selectSpan("c3c3c3c3"); assert.deepEqual(x.rows().map((r) => r.node.span.spanId), ["a1a1a1a1", "e5e5e5e5", "b2b2b2b2", "c3c3c3c3", "d4d4d4d4"], "selecting a hidden span opens the way to it");
  x.collapseAll(); assert.deepEqual(x.get().trace.collapsed.size, 2);
  x.expandAll(); assert.equal(x.get().trace.collapsed.size, 0);
  assert.throws(() => x.selectSpan("nope"), /no span/);
  await x.loadLogs(true); assert.match(queryLog.at(-1).body.text, /span_id = 'c3c3c3c3'/);
  const sm = JSON.stringify(x.summary()); assert.ok(sm.includes("c3c3c3c3") && !sm.includes("card declined"));
});
test("store: bad ids and unknown datasources are refused before any request; an empty trace says so", async () => {
  const { x, queryLog } = await fresh();
  await x.loadTrace("x' | head 1"); assert.match(x.get().trace.error, /not a trace id/);
  await x.loadTrace(TID, "nope"); assert.match(x.get().trace.error, /not available/);
  assert.equal(queryLog.length, 0);
  await x.loadTrace("abcdef0123456789"); assert.match(x.get().trace.error, /No spans found/);
});
test("store: services (RED) and dependencies", async () => {
  const { x } = await fresh();
  await x.loadRed(); assert.deepEqual(x.get().red.rows.map((r) => [r.service, r.errorRate, r.p95]), [["a", 0.1, 9]]);
  await x.loadDeps(); assert.equal(x.get().deps.edges.length, 4); assert.equal(x.get().deps.sampled, 5);
});
test("store: ClickHouse uses bound params and the source settings persist, invalid names are refused", async () => {
  const { x, queryLog, mem } = await fresh();
  x.setDatasource("d-ch"); x.setForm({ service: "a'b" }); await x.search();
  assert.deepEqual(queryLog[0].body.params, { service: "a'b" }); assert.equal(queryLog[0].body.language, "sql");
  await assert.rejects(() => x.setSources("clickhouse", { traces: "t; drop", logs: "l" }), /not a valid/);
  await x.setSources("opensearch", { traces: "my-traces", logs: "my-logs" });
  assert.equal(mem.get("usertrace.sources").opensearch.traces, "my-traces");
  const y = S.createTrace(fakeCtx({ frames: router }).ctx); assert.equal(y.get().sources.opensearch.traces, "otel-traces-demo");
});

// ---- X24.3: the list opens by itself, the range is the shared one, a duration filter takes units ----
const tick = (n = 20) => new Promise((r) => setTimeout(r, n));
test("parseDuration: plain milliseconds or ms, s, m units; anything else is none", () => {
  assert.deepEqual(["500", "500ms", "1.5s", " 2 m ", "0"].map(S.parseDuration), [500, 500, 1500, 120000, 0]);
  assert.deepEqual(["", "abc", "-5", "5h", "1..5s"].map(S.parseDuration), [null, null, null, null, null]);
});
test("store (X24.3): the Traces page opens on the latest traces (shared range, banner once), a duration with units reaches the query", async () => {
  const time = TM.newTimeService().handle().api, queryLog = [];
  const f = fakeCtx({ frames: router, time, queryLog }); const x = S.createTrace(f.ctx, { autoRun: true, prefsDelayMs: 0 }); await x.init();
  await x.openList();
  assert.equal(x.get().search.phase, "ok"); assert.equal(x.get().search.rows.length, 2);
  assert.deepEqual(x.get().range, { from: "now-1h", to: "now" }); assert.equal(x.get().bannerOpen, true);
  assert.deepEqual(queryLog.find((l) => /by trace_id/.test(l.body.text)).body.timeRange, { from: "now-1h", to: "now" });
  x.setForm({ minMs: "1.5s", status: "error" }); await x.search();
  assert.match(queryLog.filter((l) => /by trace_id/.test(l.body.text)).pop().body.text, /where duration_ms >= 1500 and status_code = 'ERROR'/);
  x.setForm({ minMs: "fast" }); await x.search();
  assert.match(x.get().search.error, /Min duration must be a duration such as 500, 500ms or 1.5s/);
  await tick(); const y = S.createTrace(f.ctx, { autoRun: true, prefsDelayMs: 0 }); await y.init(); await y.openList();
  assert.equal(y.get().bannerOpen, false, "seen once, remembered");
});
test("store (X24.3): another page choosing a range changes this list; unlinked keeps its own; a link's range is this page's own", async () => {
  const svc = TM.newTimeService(), other = svc.handle().api, queryLog = [];
  const x = S.createTrace(fakeCtx({ frames: router, time: svc.handle().api, queryLog }).ctx, { autoRun: true }); await x.init(); await x.openList();
  other.set({ from: "now-6h", to: "now" }); await tick();
  assert.deepEqual(x.get().range, { from: "now-6h", to: "now" });
  assert.deepEqual(queryLog.filter((l) => /by trace_id/.test(l.body.text)).pop().body.timeRange, { from: "now-6h", to: "now" }, "searched again");
  x.setLinked(false); x.setRange({ from: "now-15m", to: "now" }); other.set({ from: "now-7d", to: "now" }); await tick();
  assert.deepEqual(x.get().range, { from: "now-15m", to: "now" });
  x.setLinked(true);
  const y = S.createTrace(fakeCtx({ frames: router, time: svc.handle().api }).ctx); await y.init();
  await y.applyLink(new URLSearchParams("service=payment&from=now-2h&to=now"));
  assert.deepEqual(y.get().override, { from: "now-2h", to: "now" }); assert.equal(y.get().form.service, "payment"); assert.equal(y.get().search.phase, "idle", "a pasted link only fills the filters");
});
test("store (X24.3): an empty first list widens once to 24 hours with the way back", async () => {
  const time = TM.newTimeService().handle().api;
  const frames = (b) => (b.timeRange?.from === "now-24h" || !/by trace_id/.test(b.text) ? router(b) : table(["traceId", "startTime", "durationMs", "spans", "errors"], [[], [], [], [], []]));
  const x = S.createTrace(fakeCtx({ frames, time }).ctx, { autoRun: true }); await x.init(); await x.openList(); await tick(40);
  assert.deepEqual(x.get().range, { from: "now-24h", to: "now" }); assert.deepEqual(x.get().widened.from, { from: "now-1h", to: "now" });
  assert.equal(x.get().search.rows.length, 2); assert.deepEqual(time.range, { from: "now-1h", to: "now" });
  x.undoWiden(); await tick(40);
  assert.equal(x.get().widened, null); assert.equal(x.get().search.rows.length, 0, "short range again, not widened twice");
});
