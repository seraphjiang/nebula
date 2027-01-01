// Unit tests for the pure logic of the Explorer extension (field stats, histogram, query rewriting, share links, spans)
// and for its store with a fake extension context (no browser).
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const tmp = mkdtempSync(join(tmpdir(), "explorer-logic-"));
const load = async (rel) => {
  const out = join(tmp, rel.replace(/[/.]/g, "_") + ".mjs");
  await build({ entryPoints: [join(root, rel)], outfile: out, bundle: true, format: "esm", logLevel: "silent", alias: { "@nebula/sdk": join(root, "packages/sdk/src/index.ts") } });
  return import(pathToFileURL(out).href);
};
const L = await load("extensions/explorer/web/src/logic.ts");
const T = await load("packages/sdk/src/time.ts");
const S = await load("extensions/explorer/web/src/store.ts");

const frame = (fields, values, meta) => ({ fields: fields.map(([name, type]) => ({ name, type })), values, meta });
const logs = frame([["@timestamp", "time"], ["service", "string"], ["trace_id", "string"], ["attributes", "json"]], [
  ["2026-12-26T10:00:00Z", "2026-12-26T10:10:00Z", "2026-12-26T10:20:00Z", "2026-12-26T10:50:00Z"],
  ["a", "a", "b", "a"], ["t1", null, "t3", ""], [{ x: 1 }, { x: 2 }, null, null]]);

test("fieldStats: top values with counts and percentages, nulls and empty ignored, objects not counted", () => {
  const st = L.fieldStats(logs, 2);
  const svc = st.find((s) => s.name === "service");
  assert.deepEqual(svc.top, [{ value: "a", count: 3, pct: 75 }, { value: "b", count: 1, pct: 25 }]);
  assert.equal(svc.distinct, 2);
  const tr = st.find((s) => s.name === "trace_id");
  assert.equal(tr.nonNull, 2); assert.equal(tr.samples, true);
  assert.deepEqual(st.find((s) => s.name === "attributes").top, []);
});

test("buckets: rows counted per time bucket inside the range, stats frames read back in time order", () => {
  const from = Date.parse("2026-12-26T10:00:00Z"), to = Date.parse("2026-12-26T11:00:00Z");
  const b = L.bucketRows(logs, "@timestamp", from, to, 6);
  assert.deepEqual(b.map((x) => x.count), [1, 1, 1, 0, 0, 1]);
  const stats = frame([["count()", "number"], ["span(@timestamp,1h)", "time"]], [[5, 3], ["2026-12-26T11:00:00Z", "2026-12-26T10:00:00Z"]]);
  assert.deepEqual(L.bucketsFromStats(stats).map((x) => x.count), [3, 5]);
  assert.deepEqual(L.bucketRows(logs, "nope", from, to), []);
});

test("densify fills the empty buckets of a stats result across the range", () => {
  const w = L.intervalMs("5m");
  assert.equal(w, 300000);
  const from = Date.parse("2026-12-26T10:00:00Z"), to = Date.parse("2026-12-26T10:30:00Z");
  const d = L.densify([{ t: from + w, count: 7 }, { t: from + 3 * w, count: 2 }], from, to, w);
  assert.deepEqual(d.map((x) => x.count), [0, 7, 0, 2, 0, 0, 0]);
  assert.equal(L.densify([{ t: 1, count: 1 }], from, to, 0).length, 1, "an unknown interval leaves the data alone");
});

test("time parsing and interval choice", () => {
  const now = Date.parse("2026-12-26T12:00:00Z");
  assert.equal(L.parseTime("now-15m", now), now - 15 * 60000);
  assert.ok(Number.isNaN(L.parseTime("yesterday", now)));
  assert.equal(L.resolve({ from: "now", to: "now-1h" }, now), null, "from must be before to");
  assert.equal(L.intervalFor(3600e3), "1m");
  assert.equal(L.intervalFor(24 * 3600e3), "30m");
  assert.equal(L.intervalFor(1e12), "1d");
});

test("histogramQuery only rewrites plain PPL searches", () => {
  assert.equal(L.histogramQuery("ppl", "source=logs | where x = 1", "@timestamp", "5m"), "source=logs | where x = 1 | stats count() by span(@timestamp, 5m)");
  assert.equal(L.histogramQuery("ppl", "source=logs |", "@timestamp", "5m"), "source=logs | stats count() by span(@timestamp, 5m)");
  assert.equal(L.histogramQuery("ppl", "source=logs | stats count() by service", "@timestamp", "5m"), null);
  assert.equal(L.histogramQuery("ppl", "source=logs | head 5", "@timestamp", "5m"), null);
  assert.equal(L.histogramQuery("sql", "SELECT 1", "@timestamp", "5m"), null);
  assert.match(L.histogramQuery("ppl", "source=logs", "event time", "5m"), /span\(`event time`, 5m\)/);
});

test("addFilter appends a where clause, escapes quotes, supports exclusion, and refuses SQL", () => {
  assert.equal(L.addFilter("ppl", "source=l | head 5", "service", "a'b"), "source=l | head 5 | where service = 'a''b'");
  assert.equal(L.addFilter("ppl", "source=l", "attributes.http route", "x", true), "source=l | where `attributes.http route` != 'x'");
  assert.equal(L.addFilter("sql", "SELECT 1", "a", "b"), null);
  assert.equal(L.addFilter("ppl", "  ", "a", "b"), null);
});

test("trace links: id recognised under common names and only when it looks like an id", () => {
  assert.equal(L.traceIdOf({ trace_id: "abc123def4567890" }), "abc123def4567890");
  assert.equal(L.traceIdOf({ TraceId: "abc123def4567890" }), "abc123def4567890");
  assert.equal(L.traceIdOf({ trace_id: "not an id; drop table" }), undefined);
  assert.equal(L.traceIdOf({ trace_id: null }), undefined);
  assert.equal(L.traceLink("abcdef12", "ds 1"), "/traces/abcdef12?ds=ds%201");
});

test("spanRows orders a trace as a tree with depth", () => {
  const f = frame([["traceId", "string"], ["spanId", "string"], ["parentSpanId", "string"], ["serviceName", "string"], ["operation", "string"], ["startTime", "time"], ["durationMs", "number"], ["status", "string"]], [
    ["t", "t", "t"], ["c", "r", "g"], ["r", "", "c"], ["s2", "s1", "s3"], ["op", "op", "op"],
    ["2026-12-26T10:00:00.100Z", "2026-12-26T10:00:00.000Z", "2026-12-26T10:00:00.200Z"], [50, 400, 10], ["OK", "OK", "ERROR"]]);
  assert.deepEqual(L.spanRows(f).map((s) => [s.spanId, s.depth]), [["r", 0], ["c", 1], ["g", 2]]);
});

test("share links round-trip and reject garbage", () => {
  const s = { datasourceId: "ds1", language: "ppl", text: "source=l | where a = 'b&c'", range: { from: "now-6h", to: "now" }, timeField: "ts" };
  assert.deepEqual(L.fromParams(L.toParams(s)), s);
  assert.deepEqual(L.fromParams(new URLSearchParams("lang=PPL%3B&from=x&to=y&q=")), {});
  assert.equal(L.fromParams(new URLSearchParams("q=" + "x".repeat(10000))).text.length, L.MAX_SHARE_TEXT);
});

// ---- the store against a fake extension context ----
function fakeCtx({ queryLog = [], fail, user = { id: "u-alice", roles: ["admin"] }, storage = new Map() } = {}) {
  const dsList = [{ id: "d-os", name: "Logs", type: "opensearch", queryLanguages: ["ppl", "sql"], default: true }, { id: "d-ch", name: "CH", type: "clickhouse", queryLanguages: ["sql"] }, { id: "d-pr", name: "Prom", type: "prometheus", queryLanguages: ["promql"] }];
  const json = (body, status = 200) => new Response(JSON.stringify(body), { status });
  const svc = T.newTimeService();
  const ctx = {
    user,
    time: svc.handle().api,
    data: { listDatasources: async () => dsList },
    storage: {
      get: async (scope, key) => storage.get(scope + "|" + key),
      list: async (scope, prefix) => [...storage].filter(([k]) => k.startsWith(scope + "|" + prefix)).map(([k, v]) => ({ key: k.split("|")[1], value: v, updatedAt: "" })),
      set: async (scope, key, v) => void storage.set(scope + "|" + key, v), delete: async (scope, key) => void storage.delete(scope + "|" + key),
    },
    ui: { navigate: (p) => (ctx.navigated = p) },
    api: { fetch: async (path, init) => {
      const body = init.body ? JSON.parse(init.body) : undefined;
      queryLog.push({ path, body });
      if (path === "/v1/query-languages") return json({ items: [{ id: "ppl", label: "PPL", datasourceTypes: ["opensearch"] }, { id: "sql", label: "SQL", datasourceTypes: ["opensearch", "clickhouse"] }, { id: "promql", label: "PromQL", datasourceTypes: ["prometheus"] }] });
      if (path === "/v1/query/analyze") return json({ language: body.language, valid: !/bad/.test(body.text), diagnostics: /bad/.test(body.text) ? [{ severity: "error", message: "unknown command", pos: { offset: 0, line: 1, column: 1 } }] : [], explanation: { summary: "ok" }, completions: [{ label: "head", kind: "command" }] });
      if (path === "/v1/query") {
        if (fail) return json({ code: "upstream_error", message: "boom", hint: "check it" }, 502);
        if (/stats count\(\) by span/.test(body.text)) return json({ frames: [frame([["count()", "number"], ["span(@timestamp,1m)", "time"]], [[2, 3], ["2026-12-26T10:00:00Z", "2026-12-26T10:01:00Z"]])] });
        return json({ frames: [logs], language: body.language, datasource: body.datasource, text: body.text, warnings: ["w1"] });
      }
      return json({ message: "no route" }, 404);
    } },
  };
  return { ctx, storage, queryLog };
}
const fresh = async (o) => { const f = fakeCtx(o); const x = S.createExplorer(f.ctx, { analyzeDelayMs: 0, prefsDelayMs: 0 }); await x.init(); return { ...f, x }; };
const tick = () => new Promise((r) => setTimeout(r, 10));

test("store: init lists only PPL/SQL datasources, picks the default, offers the languages of that datasource", async () => {
  const { x } = await fresh();
  const st = x.get();
  assert.deepEqual(st.datasources.map((d) => d.id), ["d-os", "d-ch"]);
  assert.equal(st.dsId, "d-os");
  assert.deepEqual(x.langsOf(x.ds()), ["ppl", "sql"]);
  await x.setDatasource("d-ch");
  assert.deepEqual(x.langsOf(x.ds()), ["sql"]);
  assert.equal(x.get().lang, "sql", "the language follows the datasource");
  assert.equal(x.get().mode, "search", "an empty bar is a plain search, compiled to SQL for a SQL-only source");
  assert.throws(() => x.setLanguage("ppl"));
});

test("store: run sends language, range and time field, then a histogram query; fills result, histogram and top values", async () => {
  const { x, queryLog } = await fresh();
  x.setText("source=logs"); x.setRange({ from: "now-1h", to: "now" });
  await x.run();
  const qs = queryLog.filter((q) => q.path === "/v1/query").map((q) => q.body);
  assert.equal(qs.length, 2);
  assert.deepEqual([qs[0].datasource, qs[0].language, qs[0].text, qs[0].timeField, qs[0].timeRange], ["d-os", "ppl", "source=logs | sort - @timestamp", "@timestamp", { from: "now-1h", to: "now" }]);
  assert.match(qs[1].text, /^source=logs \| stats count\(\) by span\(@timestamp, 1m\)$/);
  const st = x.get();
  assert.equal(st.status, "ok");
  assert.equal(st.hist.source, "query");
  assert.deepEqual(st.out.warnings, ["w1"]);
  assert.equal(x.summary().rows[0].rows, 4);
});

test("store: SQL runs once, without the PPL-only time field; histogram falls back to the returned rows", async () => {
  const { x, queryLog } = await fresh();
  x.setLanguage("sql"); x.setText("SELECT * FROM logs"); x.setRange({ from: "2026-12-26T10:00:00Z", to: "2026-12-26T11:00:00Z" });
  await x.run();
  const qs = queryLog.filter((q) => q.path === "/v1/query");
  assert.equal(qs.length, 1);
  assert.equal(qs[0].body.timeField, undefined);
  assert.equal(x.get().hist.source, "rows");
});

test("store: errors keep message and hint; empty text and bad ranges never reach the server", async () => {
  const { x, queryLog } = await fresh({ fail: true });
  x.setText(""); await x.run();
  assert.equal(x.get().compiled.text, "source=otel-logs-demo", "an empty bar searches everything in the default source");
  assert.equal(x.get().status, "error");
  x.setText("source=l"); await x.run();
  assert.deepEqual([x.get().status, x.get().error, x.get().errorHint], ["error", "boom", "check it"]);
  assert.throws(() => x.setRange({ from: "now", to: "now-1h" }), /invalid time range/);
  assert.equal(queryLog.filter((q) => q.path === "/v1/query").length, 4, "the empty-search run and the real run each send the search and its histogram query");
});

test("store: diagnostics come from analyze and never block", async () => {
  const { x } = await fresh();
  x.setText("source=l | bad"); await tick();
  assert.equal(x.get().analysis.valid, false);
  assert.equal(x.get().analysis.diagnostics[0].message, "unknown command");
  x.setText("source=l | head 1"); await tick();
  assert.equal(x.get().analysis.valid, true);
});

test("store: sidebar filters edit the PPL text; SQL gets a note instead", async () => {
  const { x } = await fresh();
  x.setText("source=l"); x.addFilter("service", "a");
  assert.equal(x.get().text, "source=l | where service = 'a'");
  x.setLanguage("sql"); x.setText("SELECT 1");
  assert.equal(x.addFilter("service", "a"), null);
  assert.match(x.get().notice, /PPL/);
});

test("store: save, share (tenant), reopen, delete; share links restore state on a fresh store", async () => {
  const { x, storage } = await fresh();
  x.setText("source=l | where a = 1"); x.setRange({ from: "now-6h", to: "now" });
  await x.save("Errors", "user"); await x.save("Team view", "tenant");
  assert.deepEqual([...storage.keys()].map((k) => k.split("|")[0]).sort(), ["tenant", "user"]);
  assert.deepEqual(x.get().saved.map((s) => [s.name, s.scope]), [["Errors", "user"], ["Team view", "tenant"]]);
  x.setText("other"); x.setRange({ from: "now-5m", to: "now" });
  await x.openSaved(x.get().saved[0].id);
  assert.equal(x.get().text, "source=l | where a = 1"); assert.equal(x.get().range.from, "now-6h");
  const link = x.shareLink();
  const y = S.createExplorer(fakeCtx().ctx, { analyzeDelayMs: 0 });
  await y.init(new URLSearchParams(link.slice(link.indexOf("?") + 1)));
  assert.deepEqual([y.get().dsId, y.get().lang, y.get().text, y.get().range], ["d-os", "ppl", "source=l | where a = 1", { from: "now-6h", to: "now" }]);
  assert.equal(y.get().override.from, "now-6h", "a link range is this page's own, it does not change the shared range");
  await x.deleteSaved(x.get().saved[0].id);
  assert.equal(x.get().saved.length, 1);
  await assert.rejects(() => x.save("  "), /name/);
});

test("store: openTrace navigates to the trace route", async () => {
  const f = fakeCtx(); const x = S.createExplorer(f.ctx); await x.init();
  x.openTrace("abcdef0123456789");
  assert.equal(f.ctx.navigated, "/traces/abcdef0123456789?ds=d-os");
});

// ---- R11-01: queries are built from the scanner, not regex surgery on user text ----
const HQ = (t) => L.histogramQuery("ppl", t, "@timestamp", "5m");
test("R11-01 histogram: quotes, pipes in strings, comments, unterminated text and non row-preserving commands", () => {
  assert.equal(HQ("source=l | where msg = 'a | stats b'"), "source=l | where msg = 'a | stats b' | stats count() by span(@timestamp, 5m)", "a pipe inside a string is not a command");
  assert.equal(HQ("source=l | where msg = 'it''s | head 1'"), "source=l | where msg = 'it''s | head 1' | stats count() by span(@timestamp, 5m)");
  assert.equal(HQ("source=l | where msg = 'a\\\\'"), "source=l | where msg = 'a\\\\' | stats count() by span(@timestamp, 5m)", "an escaped backslash closes the string");
  assert.equal(HQ("source=l | where msg = 'a\\'"), null, "a backslash-quote does not close it");
  assert.equal(HQ("source=l | where x = 'abc"), null, "unterminated string");
  assert.equal(HQ("source=l | where a = 1 // note"), null, "trailing line comment would swallow the appended stats");
  assert.equal(HQ("source=l | where a = 1 -- note"), null);
  assert.equal(HQ("source=l /* x */ | where a = 1"), null);
  assert.equal(HQ("source=l | head 5"), null);
  assert.equal(HQ("source=l | eval x=1 | head 5"), null);
  assert.equal(HQ("source=l | join left=a right=b ON a.id = b.id [ source=o ]"), null, "join is not row preserving");
  assert.equal(HQ("source=l | where a in (1, 2) | sort - a | fields a, b"), "source=l | where a in (1, 2) | sort - a | fields a, b | stats count() by span(@timestamp, 5m)");
  assert.equal(HQ("source=l | where (a = 1"), null, "unbalanced brackets");
  assert.equal(HQ("source=l | | where a = 1"), null, "empty command");
  assert.equal(HQ("stats count() by a"), null);
  assert.equal(L.histogramQuery("ppl", "source=l", "ts`; drop", "5m"), null, "a time field with a backtick cannot be quoted");
  assert.equal(L.histogramQuery("ppl", "source=l", "@timestamp", "5m); x"), null, "the interval is validated too");
});
test("R11-01 addFilter: values with quote, backslash, pipe, backtick, newline, comment markers", () => {
  const F = (v, f = "service") => L.addFilter("ppl", "source=l", f, v);
  assert.equal(F("a|b"), "source=l | where service = 'a|b'");
  assert.equal(F("a`b"), "source=l | where service = 'a`b'");
  assert.equal(F("--x // /* y"), "source=l | where service = '--x // /* y'");
  assert.equal(F("a'b"), "source=l | where service = 'a''b'");
  assert.equal(F("end\\"), "source=l | where service = 'end\\\\'", "a trailing backslash is doubled so it cannot escape the closing quote");
  assert.equal(F("x' | eval y=1 | where 'a"), "source=l | where service = 'x'' | eval y=1 | where ''a'", "an injection attempt stays inside one literal");
  assert.equal(F("line1\nline2"), null, "control characters are refused, not guessed");
  assert.equal(F("v", "a`b"), null);
  assert.equal(F("v", "x y"), "source=l | where `x y` = 'v'");
  // the scanner agrees with itself: what addFilter produced is one more segment, the injected pipes are inside the literal
  const out = L.addFilter("ppl", "source=l", "service", "x' | eval y=1 | where 'a");
  assert.equal(L.splitPipes(out).length, 2);
  assert.equal(L.addFilter("ppl", "source=l | where a = 'unterminated", "s", "v"), null);
  assert.equal(L.addFilter("ppl", "source=l // c", "s", "v"), null, "a comment would swallow the filter");
  assert.equal(L.addFilter("ppl", "select 1", "s", "v"), null);
});

// ---- R11-02: saved query owner and who may change it ----
test("R11-02 saved queries record the owner; workspace queries are changed only by owner or admin; private ones are mine", async () => {
  const storage = new Map();
  const mk = async (user) => { const f = fakeCtx({ user, storage }); const x = S.createExplorer(f.ctx, { analyzeDelayMs: 0 }); await x.init(); x.setText("source=l"); return x; };
  const admin = await mk({ id: "u-admin", roles: ["admin"] });
  await admin.save("Team", "tenant");
  assert.equal([...storage.entries()].find(([k]) => k.startsWith("tenant|"))[1].createdBy, "u-admin");
  const bob = await mk({ id: "u-bob", roles: ["member"] });
  await bob.loadSaved();
  const team = bob.get().saved.find((q) => q.name === "Team");
  assert.equal(team.createdBy, "u-admin");
  assert.equal(bob.canModify(team), false);
  await assert.rejects(() => bob.deleteSaved(team.id), /owner or an administrator/);
  await assert.rejects(() => bob.save("Team", "tenant"), /owner or an administrator/);
  assert.equal([...storage.keys()].filter((k) => k.startsWith("tenant|")).length, 1, "nothing changed");
  await bob.save("Mine", "user");
  const mine = bob.get().saved.find((q) => q.name === "Mine");
  assert.equal(bob.canModify(mine), true);
  const other = await mk({ id: "u-admin2", roles: ["admin"] });
  await other.loadSaved();
  assert.equal(other.canModify(other.get().saved.find((q) => q.name === "Team")), true, "an administrator may");
  await other.save("Team", "tenant");
  assert.equal([...storage.entries()].find(([k]) => k.startsWith("tenant|"))[1].createdBy, "u-admin", "replacing keeps the original owner");
  await bob.deleteSaved(mine.id);
});

// ---- X21.4: starters and links between logs, metrics and traces ----
const LK = await load("extensions/_shared/src/links.ts");
test("X21.4 starters are built from the example's source for PPL and SQL, nothing for an unknown shape", () => {
  const ppl = L.startersFor("ppl", "source=otel-logs-demo | head 100");
  assert.deepEqual(ppl.map((s) => s.label), ["Latest events", "Errors only", "Count by service", "Errors by service"]);
  assert.ok(ppl.every((s) => s.text.startsWith("source=otel-logs-demo")));
  const sql = L.startersFor("sql", "SELECT * FROM otel.otel_logs LIMIT 100");
  assert.match(sql[1].text, /FROM otel\.otel_logs GROUP BY service/);
  assert.deepEqual(L.startersFor("sql", "SELECT 1 AS ok"), []);
});
test("X21.4 metricsLink escapes the service into a PromQL label value; serviceOf accepts only plausible names", () => {
  const link = LK.metricsLink('pay"ment\\x', { from: "now-6h", to: "now" });
  const q = new URL("http://x" + link).searchParams;
  assert.equal(q.get("from"), "now-6h");
  assert.equal(q.get("q"), 'up{service="pay\\"ment\\\\x"}', "no names known: the Metrics first-open fallback (the targets that are up)");
  const names = { datasourceId: "p1", metrics: ["up", "http_requests_total"], labels: ["job", "service"] };
  assert.equal(new URL("http://x" + LK.metricsLink("pay", { from: "now-1h", to: "now" }, names)).searchParams.get("q"), 'sum by (service) (rate(http_requests_total{service="pay"}[5m]))');
  assert.equal(LK.serviceOf({ service: "checkout" }), "checkout");
  assert.equal(LK.serviceOf({ "service.name": "a b" }), "a b");
  assert.equal(LK.serviceOf({ service: "x".repeat(200) }), undefined);
  assert.equal(LK.serviceOf({ service: "<script>" }), undefined);
  assert.equal(LK.tracesLink("checkout", { from: "now-1h", to: "now" }), "/traces?service=checkout&from=now-1h&to=now");
});
test("R35-01 metricsLink uses the datasource's own metric and label names and escapes hostile values (quote, backslash, newline)", () => {
  const r = { from: "now-1h", to: "now" }, q = (l) => new URL("http://x" + l).searchParams;
  const otel = { datasourceId: "prom", metrics: ["up", "otel_server_requests_total", "otel_server_duration_bucket"], labels: ["job", "service_name"] };
  const l = LK.metricsLink("pay", r, otel);
  assert.equal(q(l).get("q"), 'sum by (service_name) (rate(otel_server_requests_total{service_name="pay"}[5m]))');
  assert.equal(q(l).get("ds"), "prom");
  const hostile = LK.metricsLink('a"b\\c\nd}{x', r, otel);
  assert.equal(q(hostile).get("q"), 'sum by (service_name) (rate(otel_server_requests_total{service_name="a\\"b\\\\c\\nd}{x"}[5m]))');
  assert.ok(!q(hostile).get("q").includes("\n"), "no raw newline in the query text");
  // only a gauge family: the first template of the Metrics page, filtered on the service label
  assert.match(q(LK.metricsLink("pay", r, { metrics: ["up"], labels: ["job"] })).get("q"), /^up\{job="pay"\}$/);
  assert.match(LK.logsLink("a b", r), /q=service%3A%22a\+b%22/);
});
test("X25.12 the journey trail: kept across a pivot, a reload and a Back; dropped by any other arrival; never holds foreign addresses", async () => {
  const mem = new Map();
  globalThis.sessionStorage = { getItem: (k) => mem.get(k) ?? null, setItem: (k, v) => void mem.set(k, v), removeItem: (k) => void mem.delete(k) };
  const J = await load("extensions/_shared/src/journey.ts");
  assert.deepEqual(J.trailAt("/explorer"), []);
  J.pivot({ signal: "logs", label: "logs for payment", href: "/explorer?q=service%3Apayment&from=now-1h&to=now" }, "/traces/abc?ds=d1");
  assert.equal(J.trailAt("/traces/abc").length, 1, "arrival by a pivot keeps the trail");
  assert.equal(J.trailAt("/traces/abc").length, 1, "a reload of the page keeps it");
  J.pivot({ signal: "traces", label: "trace abc", href: "/traces/abc?ds=d1" }, "/metrics?q=up&from=now-1h&to=now");
  const t = J.trailAt("/metrics");
  assert.deepEqual(t.map((h) => h.signal), ["logs", "traces"]);
  assert.equal(J.backTo(0), "/explorer?q=service%3Apayment&from=now-1h&to=now");
  assert.deepEqual(J.trailAt("/explorer"), [], "going back to the first hop empties the trail");
  J.pivot({ signal: "logs", label: "logs", href: "/explorer?q=x" }, "/metrics?q=up");
  assert.equal(J.trailAt("/traces").length, 0, "arriving at another page some other way (sidebar) drops the trail");
  J.pivot({ signal: "logs", label: "logs", href: "https://evil.example/x" }, "/metrics?q=up");
  assert.equal(J.trailAt("/metrics").length, 0, "an address outside the three pages is never kept");
  assert.equal(J.signalOf("/traces/abc"), "traces");
});
test("R37-05 a planted trail: only in-app paths to the three signal pages are followed; the chip names the destination; sign-out clears trail and mark", async () => {
  const mem = new Map();
  globalThis.sessionStorage = { getItem: (k) => mem.get(k) ?? null, setItem: (k, v) => void mem.set(k, v), removeItem: (k) => void mem.delete(k) };
  const J = await load("extensions/_shared/src/journey.ts");
  const bad = ["//evil.example/x", "/explorer/../v1/tokens", "/explorer\\..\\x", "/explorer//x", "/explorerx", "https://evil.example/explorer", "javascript:alert(1)", "/explorer?q=a\nb".replace("a\nb", "a\u0001b").replace("?q=", "/\u0001?q="), "/v1/auth/users", "/traces/./x", 7, null, "/metrics?" + "q=".padEnd(2600, "a")];
  for (const href of bad) assert.equal(J.safeHref(href), false, "refused: " + String(href).slice(0, 40));
  for (const href of ["/explorer?q=service%3Apay", "/traces/abc?ds=d1", "/metrics", "/metrics?q=up"]) assert.equal(J.safeHref(href), true, href);
  // planted straight into sessionStorage (any extension can): bad hops are dropped on read, good ones survive
  mem.set("nebula.journey", JSON.stringify({ trail: bad.map((href) => ({ signal: "logs", label: "Back to logs", href })).concat([{ signal: "logs", label: "ok", href: "/explorer?q=x" }]), here: "/metrics" }));
  const t = J.trailAt("/metrics");
  assert.deepEqual(t.map((h) => h.href), ["/explorer?q=x"]);
  // a hop that is not safe is never followed or marked, even if it got into the stored trail some other way
  assert.equal(J.backTo(5), undefined);
  assert.equal(mem.has("nebula.pivot"), false, "nothing was marked to run");
  // the chip says where it goes
  assert.equal(J.describeHref("/explorer?q=service%3Apayment%20AND%20level%3Aerror"), "Logs: service:payment AND level:error");
  assert.equal(J.describeHref("/traces/abc123?ds=d1"), "Traces: trace abc123");
  assert.equal(J.describeHref("/metrics"), "Metrics");
  assert.equal(J.describeHref("//evil.example"), "");
  assert.ok(J.describeHref("/explorer?q=" + "x".repeat(300)).length <= 50);
  // sign-out (shell/recent.ts clearRecents) removes the trail and the mark of the person who leaves
  mem.set("nebula.journey", "{}"); mem.set("nebula.pivot", "{}");
  globalThis.localStorage = { getItem: () => null, setItem() {}, removeItem() {} };
  globalThis.document = { documentElement: { dataset: {} } };
  const Rc = await load("shell/recent.ts");
  Rc.clearRecents();
  assert.equal(mem.has("nebula.journey") || mem.has("nebula.pivot"), false, "trail and pivot mark are gone");
});
test("X21.4 a pivot mark is bound to the exact link, runs once, and expires", () => {
  const mem = new Map();
  globalThis.sessionStorage = { getItem: (k) => mem.get(k) ?? null, setItem: (k, v) => void mem.set(k, v), removeItem: (k) => void mem.delete(k) };
  const link = LK.metricsLink("checkout", { from: "now-1h", to: "now" });
  const qs = (l) => new URL("http://x" + l).searchParams;
  assert.equal(LK.takePivot("metrics", qs(link)), false, "nothing marked: a pasted link does not run");
  LK.markPivot(link);
  assert.equal(LK.takePivot("traces", qs(link)), false, "another target");
  assert.equal(LK.takePivot("metrics", qs(link)), false, "the mark is consumed by the first look");
  LK.markPivot(link);
  assert.equal(LK.takePivot("metrics", qs(link)), true);
  assert.equal(LK.takePivot("metrics", qs(link)), false, "once");
  // a different link on the same target within the window does not run, and consumes the mark
  LK.markPivot(link);
  assert.equal(LK.takePivot("metrics", qs(LK.metricsLink("other", { from: "now-1h", to: "now" }))), false, "different link");
  assert.equal(LK.takePivot("metrics", qs(link)), false, "consumed by the mismatch");
  LK.markPivot(LK.tracesLink("checkout"));
  assert.equal(LK.takePivot("traces", qs("/traces?service=checkout&from=now-1h&to=now")), false, "extra params differ");
  LK.markPivot(LK.tracesLink("a b", { from: "now-1h", to: "now" }));
  assert.equal(LK.takePivot("traces", new URLSearchParams("to=now&from=now-1h&service=a+b")), true, "param order does not matter");
  LK.markPivot(LK.tracesLink("checkout"));
  const real = Date.now; Date.now = () => real() + 60000;
  try { assert.equal(LK.takePivot("traces", qs(LK.tracesLink("checkout"))), false, "expired"); } finally { Date.now = real; }
});

const PL = await load("extensions/_shared/src/plain.ts");
test("X21.7c plain() drops sentences that name an API path and keeps the rest", () => {
  assert.equal(PL.plain("Fix the listed problems. POST /v1/query/analyze checks text without running it."), "Fix the listed problems.");
  assert.equal(PL.plain("parse error at line 1. Check the quotes."), "parse error at line 1. Check the quotes.");
  assert.equal(PL.plain(undefined), "");
  assert.equal(PL.plain("GET /v1/x failed"), "");
});

// ---- X24.2: plain search, compile, assist helpers, columns, widen, remembered choices ----
test("X24.2 modeOf infers search, PPL and SQL from the text", () => {
  assert.equal(L.modeOf(""), "search"); assert.equal(L.modeOf("timeout error"), "search"); assert.equal(L.modeOf("severity:ERROR"), "search");
  assert.equal(L.modeOf("source=x | head 5"), "ppl"); assert.equal(L.modeOf("  | where a = 1"), "ppl"); assert.equal(L.modeOf("SELECT * FROM t"), "sql"); assert.equal(L.modeOf("select 1"), "sql");
});
test("X24.2 parseSearch and compileSearch: field:value, negation, comparison, any-of, phrases, free text", () => {
  const c = (t, lang = "ppl") => L.compileSearch(L.parseSearch(t), "logs", lang).text;
  assert.equal(c(""), "source=logs");
  assert.equal(c("severity_text:ERROR -service:auth"), "source=logs | where severity_text = 'ERROR' | where service != 'auth'");
  assert.equal(c("status:>=500"), "source=logs | where status >= 500");
  assert.equal(c("service:(a OR b)"), "source=logs | where (service = 'a' or service = 'b')");
  assert.equal(c('body:"two words"'), "source=logs | where body = 'two words'");
  assert.equal(c("timeout"), "source=logs | where like(body, '%timeout%')");
  assert.equal(c("service:a status:>=500", "sql"), "SELECT * FROM logs WHERE service = 'a' AND status >= 500 LIMIT 100");
  assert.ok(L.compileSearch(L.parseSearch("hello"), "t", "sql").notes.length, "free text is not supported on SQL only sources, and says so");
});
test("X24.2 an injection attempt in a search stays inside one literal (scanner check)", () => {
  const t = L.compileSearch(L.parseSearch(`service:"x' | eval y=1"`), "logs", "ppl").text;
  assert.equal(t, "source=logs | where service = 'x'' | eval y=1'");
  assert.equal(L.splitPipes(t).length, 2);
});
test("X24.2 typos get a close known field and nothing for a new field; terms can be removed", () => {
  const known = ["service", "severity_text", "body"];
  assert.equal(L.suggestField("severty_text", known), "severity_text");
  assert.equal(L.suggestField("zzzzzz", known), undefined);
  assert.equal(L.suggestField("service", known), undefined);
  assert.deepEqual(L.fieldTypos(L.parseSearch("severty_text:ERROR"), known), [{ field: "severty_text", suggestion: "severity_text" }]);
  assert.equal(L.replaceField("-severty_text:ERROR x", "severty_text", "severity_text"), "-severity_text:ERROR x");
  assert.equal(L.removeTerm("a:b c:d", "a:b"), "c:d");
});
test("X24.2 autoColumns follows OTel names and picks sensible ones for an unknown schema", () => {
  const f = frame([["@timestamp", "time"], ["severity_text", "string"], ["service", "string"], ["body", "string"]], [["2026-12-26T10:00:00Z"], ["ERROR"], ["a"], ["boom"]]);
  assert.deepEqual(L.autoColumns(f), { time: "@timestamp", severity: "severity_text", service: "service", message: "body" });
  const u = frame([["ts", "time"], ["kind", "string"], ["text", "string"]], [["2026-12-26T10:00:00Z", "2026-12-26T10:00:01Z", "2026-12-26T10:00:02Z"], ["a", "a", "b"], ["a long sentence here that is the message", "another long sentence for the message", "third long message sentence here"]]);
  assert.equal(L.autoColumns(u).message, "text");
  assert.equal(L.sevClass("ERROR"), "error"); assert.equal(L.sevClass("warning"), "warn"); assert.equal(L.sevClass("info"), "other");
});
test("X24.2 store: a plain search compiles and runs as PPL; the sidebar adds a term; modes can be forced", async () => {
  const { x, queryLog } = await fresh();
  x.setText("severity_text:ERROR"); await x.run();
  const qs = queryLog.filter((q) => q.path === "/v1/query").map((q) => q.body);
  assert.equal(qs[qs.length - 2].text, "source=otel-logs-demo | where severity_text = 'ERROR' | sort - @timestamp"); // X25.dr-1: the newest end is asked for by name
  assert.equal(x.get().mode, "search");
  assert.equal(x.addFilter("service", "a"), "severity_text:ERROR service:a");
  x.setText("source=l"); assert.equal(x.get().mode, "ppl");
  x.setMode("search"); assert.equal(x.get().mode, "search"); x.setMode(null); assert.equal(x.get().mode, "ppl");
});
test("X24.2 store: the range is the shared ctx.time; unlinking keeps it local", async () => {
  const f = fakeCtx(); const x = S.createExplorer(f.ctx, { analyzeDelayMs: 0, prefsDelayMs: 0 }); await x.init();
  assert.equal(x.get().range.from, "now-15m", "Logs default is 15 minutes");
  x.setRange({ from: "now-6h", to: "now" });
  assert.equal(f.ctx.time.range.from, "now-6h");
  x.setLinked(false); x.setRange({ from: "now-5m", to: "now" });
  assert.equal(x.get().range.from, "now-5m"); assert.equal(x.get().linked, false);
  assert.equal(x.summary().rangeLinked, false);
});
test("X24.2 store: the first automatic run widens once when empty and says so, without touching the shared range", async () => {
  const f = fakeCtx();
  const inner = f.ctx.api.fetch;
  f.ctx.api.fetch = async (path, init) => {
    const b = init.body ? JSON.parse(init.body) : {};
    if (path === "/v1/query" && b.timeRange?.from === "now-15m") return new Response(JSON.stringify({ frames: [frame([["@timestamp", "time"]], [[]])] }));
    return inner(path, init);
  };
  const x = S.createExplorer(f.ctx, { analyzeDelayMs: 0, prefsDelayMs: 0, autoRun: true }); await x.init();
  await new Promise((r) => setTimeout(r, 50));
  const st = x.get();
  assert.equal(st.range.from, "now-24h"); assert.equal(st.widened.from.from, "now-15m"); assert.equal(st.status, "ok");
  assert.equal(f.ctx.time.range.from, "now-15m", "the shared range is not changed by the automatic widening");
  x.undoWiden();
  assert.equal(f.ctx.time.range.from, "now-15m");
  assert.equal(x.get().widened, null);
});
test("X24.2 store: choices are remembered per user (view, columns, last data source, recent, source) and restored", async () => {
  const f = fakeCtx(); const x = S.createExplorer(f.ctx, { analyzeDelayMs: 0, prefsDelayMs: 0 }); await x.init();
  await x.setDatasource("d-ch"); x.setView("table"); x.addColumn("service"); x.setText("SELECT * FROM mine LIMIT 3"); await x.run();
  await new Promise((r) => setTimeout(r, 20));
  const p = f.storage.get("user|explorer.prefs");
  assert.equal(p.ds, "d-ch"); assert.equal(p.view, "table"); assert.ok(p.columns["d-ch"].includes("service")); assert.deepEqual(p.recent, ["SELECT * FROM mine LIMIT 3"]); assert.equal(p.sources["d-ch"], "mine");
  const g = fakeCtx({ storage: f.storage }); const y = S.createExplorer(g.ctx, { analyzeDelayMs: 0, prefsDelayMs: 0 }); await y.init();
  assert.equal(y.get().dsId, "d-ch"); assert.equal(y.get().view, "table"); assert.deepEqual(y.get().recent, ["SELECT * FROM mine LIMIT 3"]); assert.ok(y.get().columns.includes("service"));
  assert.equal(y.get().compiled.text, "SELECT * FROM mine LIMIT 100", "a plain search now uses the remembered source");
});
test("X24.2 store: a data source that does not answer is told apart from a refused query", async () => {
  const f = fakeCtx(); const x = S.createExplorer(f.ctx, { analyzeDelayMs: 0, prefsDelayMs: 0 }); await x.init();
  const inner = f.ctx.api.fetch;
  f.ctx.api.fetch = async (path, init) => path === "/v1/query" ? new Response(JSON.stringify({ code: "datasource_unreachable", message: "cannot reach" }), { status: 502 }) : inner(path, init);
  x.setText("a:b"); await x.run();
  assert.equal(x.get().errKind, "datasource");
  assert.equal(x.get().text, "a:b", "the search is kept");
});

// ---- R34-01..04: hostile values in the plain search compiler ----
test("R34-01 SQL compile refuses backslash and control characters, and a hostile source", () => {
  const sql = (t, src = "logs") => L.compileSearch(L.parseSearch(t), src, "sql");
  for (const t of ['a:"x\\"', 'a:"x\\" b:"; DROP TABLE t; --"', 'a:"x\ny"', 'a:"x\u0000y"', 'a:(ok "z\\")']) {
    const c = sql(t);
    assert.ok(!/\\|[\u0000-\u001f]/.test(c.text), `no backslash or control char reaches SQL: ${JSON.stringify(c.text)}`);
    assert.ok(c.notes.length, "says why");
  }
  assert.equal(sql("a:it's").text, "SELECT * FROM logs WHERE a = 'it''s' LIMIT 100");
  for (const src of ["t; DROP TABLE x", "x | delete", "a b", "", "x\n", "t'--"]) {
    for (const lang of ["sql", "ppl"]) {
      const c = L.compileSearch(L.parseSearch("a:b"), src, lang);
      assert.equal(c.text, "", `source ${JSON.stringify(src)} is not compiled (${lang})`);
      assert.ok(c.notes.length);
    }
  }
  assert.ok(L.compileSearch(L.parseSearch("a:b"), "otel-logs.*_1", "ppl").text.startsWith("source=otel-logs.*_1"));
  assert.equal(L.validSource("x y"), false); assert.equal(L.validSource(undefined), false);
});
test("R34-01 a source from a crafted share link or saved query text cannot become the compiled source", () => {
  const p = L.fromParams(new URLSearchParams({ q: 'source=x; DROP', lang: "ppl", ds: "d" }));
  // the share link carries query text only; a plain search from it compiles against the validated source, never against it
  assert.equal(L.compileSearch(L.parseSearch(p.text), "logs", "sql").text.includes("DROP"), false);
  assert.equal(L.sourceOfText("source=a;b | x"), "a");
  assert.equal(L.sourceOfText("SELECT * FROM t;DROP"), "t");
  assert.equal(L.validSource(L.sourceOfText("source=a b")), true);
});
test("R34-02 searchValue never turns a double quote into another character", () => {
  assert.equal(L.searchValue('say "hi"'), null);
  assert.equal(L.termText("body", 'say "hi"'), null);
  assert.equal(L.searchValue("two words"), '"two words"');
  assert.equal(L.termText("a", "b", true), "-a:b");
});
test("R34-03 an open quote or bracket gives a plain hint", () => {
  const n = (t) => L.compileSearch(L.parseSearch(t), "logs", "ppl", "body", t).notes;
  assert.ok(n('a:"open').some((x) => /quotation mark/.test(x)));
  assert.ok(n("a:(x OR y").some((x) => /bracket/.test(x)));
  assert.deepEqual(n('a:"fine" b:(x y)'), []);
  assert.ok(!n('a:"open').join(" ").includes("\\"), "no raw regex text");
});
test("R34-04 SQL != with several values keeps NULL rows", () => {
  assert.equal(L.compileSearch(L.parseSearch("-a:(x OR y)"), "t", "sql").text, "SELECT * FROM t WHERE (a IS NULL OR a NOT IN ('x', 'y')) LIMIT 100");
});

test("X25.dr-1: coverage says what the rows are of the whole result, and the order is asked for in PPL for a plain search only", () => {
  const b = (t, count) => ({ t, count });
  const hist = { source: "query", from: 0, to: 40, buckets: [b(0, 0), b(10, 3), b(20, 0), b(30, 7)] };
  const c = L.coverageOf(5, true, hist);
  assert.deepEqual({ shown: c.shown, total: c.total, capped: c.capped, first: c.first, last: c.last, width: c.width }, { shown: 5, total: 10, capped: true, first: 10, last: 40, width: 10 });
  assert.equal(c.last, 40); assert.equal(c.lastAt, 30);
  assert.equal(L.coverageOf(5, true, { ...hist, to: 35 }).last, 35, "X25.p13-4: the last bucket never runs past the end of the range (now)");
  assert.equal(L.coverageOf(10, false, hist).capped, false);
  assert.equal(L.coverageOf(5, false, hist).capped, true, "fewer rows than the histogram counts is capped even when the server did not say so");
  assert.equal(L.coverageOf(5, true, { ...hist, source: "rows" }).total, null, "counts from the rows themselves say nothing about the rest");
  assert.equal(L.coverageOf(0, false, hist), null);
  assert.equal(L.orderedText("ppl", "search", "source=a | where x = 'y'", "@timestamp", "newest"), "source=a | where x = 'y' | sort - @timestamp");
  assert.equal(L.orderedText("ppl", "search", "source=a", "@timestamp", "oldest"), "source=a | sort + @timestamp");
  assert.equal(L.orderedText("ppl", "ppl", "source=a | where x = 'y'", "@timestamp", "oldest"), "source=a | where x = 'y' | sort + @timestamp", "X25.dr-7: typed PPL that only filters rows is ordered too, so the button is there after any search");
  assert.equal(L.orderedText("ppl", "ppl", "source=a | head 5", "@timestamp", "oldest"), "source=a | head 5", "PPL that cuts or aggregates keeps the order the person wrote");
  assert.equal(L.orderedText("ppl", "ppl", "source=a | stats count() by service", "@timestamp", "oldest"), "source=a | stats count() by service");
  assert.equal(L.canOrder("ppl", "search", "source=a"), true); assert.equal(L.canOrder("ppl", "ppl", "source=a | head 5"), false); assert.equal(L.canOrder("sql", "sql", "SELECT 1"), false);
  for (const t of ["source=a | fields body", "source=a | rename body as b", "source=a | eval x = 1", "source=a | parse body 'x(?<y>.)'", "source=a | where x = 1 | fields body"]) { assert.equal(L.canOrder("ppl", "ppl", t), false, "R95-02: " + t); assert.equal(L.orderedText("ppl", "ppl", t, "@timestamp", "oldest"), t); }
  assert.equal(L.canOrder("ppl", "ppl", "source=a | where x = 'a|b' | where y = 2"), true, "R95-02: filters only, a quoted pipe is no segment");
  assert.equal(L.orderedText("sql", "search", "SELECT * FROM a", "@timestamp", "oldest"), "SELECT * FROM a");
  assert.equal(L.orderedText("ppl", "search", "source=a | sort - level", "@timestamp", "oldest"), "source=a | sort - level");
});

test("X25.dr-8: a bare word is free text searched in the message; the words that are not field terms are named for the empty-result hint", () => {
  assert.deepEqual(L.freeWords("service:payment ERROR"), ["ERROR"]);
  assert.deepEqual(L.freeWords("severity_text:ERROR"), []);
  assert.deepEqual(L.freeWords("a b service:x"), ["a", "b"]);
  assert.deepEqual(L.freeWords(""), []);
});

test("X25.p13-4: the service of the Related links is the most common one, whatever the order of the rows", () => {
  const rows = [{ service: "b" }, { service: "a" }, { service: "b" }, { service: "c" }];
  assert.equal(L.dominantService(rows), "b"); assert.equal(L.dominantService([...rows].reverse()), "b");
  assert.equal(L.dominantService([{ service: "z" }, { service: "m" }]), "m", "a tie goes to the first by name"); assert.equal(L.dominantService([]), undefined);
});

test("G4.1: a row action route is filled from the row, and only into an own path", () => {
  const row = { service: "pay ment", "service.name": "a/b", trace_id: "abc", obj: { a: 1 }, empty: "" };
  assert.equal(L.fillRoute("/traces?service={service}", row), "/traces?service=pay%20ment");
  assert.equal(L.fillRoute("/traces?trace={trace_id}&s={service.name}", row), "/traces?trace=abc&s=a%2Fb");
  assert.equal(L.fillRoute("/traces?x={missing}", row), null, "a row without the field does not offer the action");
  assert.equal(L.fillRoute("/x?a={obj}", row), null, "an object is not a plain value");
  assert.equal(L.fillRoute("/x?a={empty}", row), null);
  assert.equal(L.fillRoute("//evil.example/{trace_id}", row), null, "not an own path");
  assert.equal(L.fillRoute("https://evil.example/", row), null);
});
test("G4.1: the Explorer manifest declares explorer.row-actions v1 with id, label and route", async () => {
  const { readFileSync } = await import("node:fs");
  const m = JSON.parse(readFileSync(new URL("../../extensions/explorer/nebula.json", import.meta.url), "utf8"));
  const pt = m.provides.points.find((p) => p.id === "explorer.row-actions");
  assert.equal(pt.version, "1.0.0");
  assert.deepEqual(pt.schema.required, ["id", "label", "route"]);
  const c = JSON.parse(readFileSync(new URL("../../extensions/explorer-actions-sample/nebula.json", import.meta.url), "utf8"));
  assert.equal(c.web, undefined, "manifest only");
  assert.deepEqual(c.dependencies[0].points, { "explorer.row-actions": "^1.0.0" });
});

test("R165-01: a row action route never has a dot segment, decoded or not, a backslash, or an inherited field", () => {
  const row = { dots: "..", dot: ".", enc: "%2e%2e", slash: "a/b", back: "a\\b", ok: "x y", own: "v" };
  for (const t of ["/..//evil.example", "/a/%2e%2e//e.com", "/a/%2E%2e/b", "/a/./b", "/a/..", "/..", "/.", "/a/.%2e/b", "/a/..?x=1", "/a/b?x=../c", "/a#/..", "/a\\b", "/a/%5Cb", "/a/%zz", "/x/{dots}", "/x/{dot}/y", "/x?p={dots}"]) {
    assert.equal(L.fillRoute(t, row), null, t);
  }
  assert.equal(L.fillRoute("/x/{enc}", row), "/x/%252e%252e", "a value that is the text %2e%2e is encoded again, so it is only text");
  // inherited and special names are not fields of the row
  for (const n of ["constructor", "__proto__", "toString", "hasOwnProperty", "valueOf"]) assert.equal(L.fillRoute(`/x/{${n}}`, {}), null, n);
  assert.equal(L.fillRoute("/x/{inh}", Object.create({ inh: "v" })), null, "a field that only the prototype has is not a field of the row");
  assert.equal(L.fillRoute("/x/{constructor}", { constructor: "own" }), "/x/own", "an own field with that name is a normal value");
  // values with a slash or backslash are encoded, so they stay one segment
  assert.equal(L.fillRoute("/x/{slash}", row), "/x/a%2Fb");
  assert.equal(L.fillRoute("/x/{back}", row), null, "a backslash in a value is refused, even encoded");
  assert.equal(L.fillRoute("/x/{ok}/..y/.z/...", row), "/x/x%20y/..y/.z/...", "names that only start with dots are fine");
  assert.equal(L.fillRoute("/traces?service={own}", row), "/traces?service=v");
});
test("R165-01: the manifest route schema refuses dot segments, encoded dots and backslashes", async () => {
  const { readFileSync } = await import("node:fs");
  const Ajv = (await import("ajv/dist/2020.js")).default;
  const m = JSON.parse(readFileSync(new URL("../../extensions/explorer/nebula.json", import.meta.url), "utf8"));
  const schema = m.provides.points.find((p) => p.id === "explorer.row-actions").schema;
  const v = new Ajv({ strict: false }).compile(schema);
  const c = (route) => ({ id: "a", label: "A", route });
  for (const r of ["/traces?service={service}", "/a/..y", "/a/.b/c", "/a/{x}/...", "/x?next=a..b"]) assert.equal(v(c(r)), true, r);
  for (const r of ["/..//evil.example", "/a/%2e%2e//e", "/a/%2E/b", "/a/./b", "/a/..", "/..", "/a/..?x", "/a/../b", "/a\\b", "/a/%5cb", "//evil", "/ x"]) assert.equal(v(c(r)), false, r);
});

test("R181-04b / R182-02: correlate gives undefined when asking again may help (no connection, 5xx, 408, 429) and empty links when the server meant its refusal (404, 422)", async () => {
  const { x, ctx } = await fresh();
  const real = ctx.api.fetch;
  const answer = (status) => { ctx.api.fetch = async (path, init) => (path === "/v1/correlations/expand" ? new Response(JSON.stringify({ message: "no" }), { status }) : real(path, init)); };
  for (const st of [500, 502, 503, 408, 429]) { answer(st); assert.equal(await x.correlate([{ service: "a" }]), undefined, String(st)); }
  for (const st of [400, 403, 404, 422]) { answer(st); assert.deepEqual(await x.correlate([{ service: "a" }]), [{ links: [] }], String(st)); }
  ctx.api.fetch = async (path, init) => { if (path === "/v1/correlations/expand") throw new TypeError("network"); return real(path, init); };
  assert.equal(await x.correlate([{ service: "a" }]), undefined);
  assert.deepEqual(await x.correlate([]), []);
});

// R182-01: the server's default logs link writes service:"<value>" and refuses a value with a double quote. The table is the one the Go test reads
// (core/server/correlation/testdata/logs-link-values.json): each accepted value, put into that query, is read by the Explorer's own parser as exactly
// one field term with exactly that value; each refused value holds a quote (which the Explorer cannot hold inside quotes).
test("R182-01: an accepted logs link value is one service term with that exact value in the Explorer's parser; a refused one holds a quote", async () => {
  const { readFileSync } = await import("node:fs");
  const table = JSON.parse(readFileSync(join(root, "core/server/correlation/testdata/logs-link-values.json"), "utf8"));
  assert.ok(table.length >= 8);
  for (const { value, accepted } of table) {
    if (!accepted) { assert.ok(value.includes('"'), value); continue; }
    const terms = L.parseSearch(`service:"${value}"`);
    assert.equal(terms.length, 1, value);
    assert.equal(terms[0].kind, "field"); assert.equal(terms[0].field, "service"); assert.deepEqual(terms[0].values, [value], value);
  }
  // and the quote is what breaks it: the old escaped form is read as more than one term
  assert.notEqual(L.parseSearch('service:"checkout\\" OR service:\\"x"').length, 1);
  assert.equal(L.corrRetryable({ status: 422 }), false); assert.equal(L.corrRetryable(new Error("x")), true);
});
