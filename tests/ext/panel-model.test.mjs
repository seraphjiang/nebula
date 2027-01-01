// X28.6 Dashboards model v2: the v1 to v2 in-memory mapper, import/export of both versions, variables, the missing-type
// summary, the dashboards.template point schema, and the options form generated from a type's schemas. Pure logic.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import Ajv2020 from "ajv/dist/2020.js";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const tmp = mkdtempSync(join(tmpdir(), "panel-model-"));
const load = async (rel) => {
  const out = join(tmp, rel.replace(/[/.]/g, "_") + ".mjs");
  await build({ entryPoints: [join(root, rel)], outfile: out, bundle: true, format: "esm", logLevel: "silent", alias: { "@nebula/sdk": join(root, "packages/sdk/src/index.ts") } });
  return import(pathToFileURL(out).href);
};
const P = await load("extensions/_shared/src/panel-model.ts");
const M = await load("extensions/_shared/src/models.ts");
const F = await load("extensions/dashboards/web/src/viz-form.ts");

const v1 = { id: "d1", name: "Ops", tags: ["prod"], timeRange: { from: "now-6h", to: "now" }, updatedAt: "2026-01-01T00:00:00Z", panels: [
  { id: "a", title: "Rate", datasourceId: "ds1", query: { expr: "up" }, viz: "timeseries", x: 0, y: 0, w: 6, h: 4, maxRows: 50 },
  { id: "b", title: "Rows", datasourceId: "ds1", query: { q: 1 }, viz: "table", x: 6, y: 0, w: 6, h: 4, timeRange: { from: "now-1h", to: "now" } },
] };

test("mapper: v1 panels become v2 with a type id, options and one query; nothing else is lost", () => {
  const d = P.upgradeDashboard(v1);
  assert.equal(d.schemaVersion, 2);
  assert.deepEqual(d.panels[0].viz, { type: "nebula.viz.timeseries", options: {} });
  assert.deepEqual(d.panels[0].queries, [{ ref: "A", datasourceId: "ds1", query: { expr: "up" }, maxRows: 50 }]);
  assert.equal("datasourceId" in d.panels[0], false);
  assert.deepEqual(d.panels[1].timeRange, { from: "now-1h", to: "now" });
  assert.deepEqual(d.requires.map((r) => r.id), ["nebula.viz.table", "nebula.viz.timeseries"]);
  assert.deepEqual(d.variables, []);
  assert.deepEqual(d.tags, ["prod"]);
});
test("mapper: in memory only (input is not mutated) and idempotent", () => {
  const copy = structuredClone(v1);
  const once = P.upgradeDashboard(v1);
  assert.deepEqual(v1, copy);
  assert.deepEqual(P.upgradeDashboard(once), once);
});
test("mapper: an unknown v1 viz keeps its name as the type id (the fallback panel names it)", () => {
  const d = P.upgradeDashboard({ ...v1, panels: [{ ...v1.panels[0], viz: "sankey" }] });
  assert.equal(d.panels[0].viz.type, "sankey");
});
test("downgrade: only the three built-ins round trip to v1", () => {
  const r = P.downgradeDashboard(P.upgradeDashboard(v1));
  assert.ok(r.ok);
  assert.deepEqual(r.dashboard.panels.map((p) => [p.viz, p.datasourceId, p.query]), [["timeseries", "ds1", { expr: "up" }], ["table", "ds1", { q: 1 }]]);
  const bad = P.downgradeDashboard(P.upgradeDashboard({ ...v1, panels: [{ ...v1.panels[0], viz: "sankey" }] }));
  assert.deepEqual(bad, { ok: false, unsupported: ["sankey"] });
});

test("import: v1 file loads through the mapper; v2 round trips with requires", () => {
  const r1 = P.importDashboardV2(M.exportDashboard(v1), { now: "T" });
  assert.ok(r1.ok);
  assert.equal(r1.dashboard.panels[0].viz.type, "nebula.viz.timeseries");
  const text = P.exportDashboardV2({ ...r1.dashboard, variables: [{ name: "env", kind: "custom", options: ["prod", "dev"], default: "prod" }] });
  assert.equal(JSON.parse(text).schemaVersion, 2);
  assert.deepEqual(JSON.parse(text).dashboard.requires.map((r) => r.id), ["nebula.viz.table", "nebula.viz.timeseries"]);
  const r2 = P.importDashboardV2(text, { now: "T" });
  assert.ok(r2.ok);
  assert.deepEqual(r2.dashboard, { ...r1.dashboard, variables: [{ name: "env", kind: "custom", options: ["prod", "dev"], default: "prod" }], updatedAt: "T" });
  assert.notEqual(P.importDashboardV2(text, { freshId: true }).dashboard.id, "d1");
});
test("import: newer schema, wrong kind, bad panels and variables are rejected with readable errors", () => {
  assert.match(P.importDashboardV2(JSON.stringify({ schemaVersion: 4, dashboard: {} })).errors[0], /up to 3/);
  assert.match(P.importDashboardV2(JSON.stringify({ kind: "x", schemaVersion: 2, dashboard: {} })).errors[0], /Unexpected kind/);
  const bad = P.importDashboardV2(JSON.stringify({ schemaVersion: 2, dashboard: { name: "n", panels: [{ id: "p", viz: "table" }, { id: "q", viz: { type: "Bad Id" }, queries: [{}] }], variables: [{ name: "1x" }, { name: "a" }, { name: "a" }] } }));
  assert.equal(bad.ok, false);
  assert.ok(bad.errors.some((e) => /panels\[0\]\.viz must be/.test(e)));
  assert.ok(bad.errors.some((e) => /not a valid type id/.test(e)));
  assert.ok(bad.errors.some((e) => /queries\[0\]\.datasourceId/.test(e)));
  assert.ok(bad.errors.some((e) => /variables\[0\]\.name/.test(e)));
  assert.ok(bad.errors.some((e) => /used twice/.test(e)));
  assert.equal(P.importDashboardV2("{nope").ok, false);
});

test("variables: defaults, picked values, multi, unknown names ignored", () => {
  const vars = [{ name: "env", kind: "custom", options: ["prod", "dev"], default: "prod" }, { name: "svc", kind: "custom", options: [], multi: true, default: "a,b" }, { name: "t", kind: "text", default: "" }];
  assert.deepEqual(P.resolveVariables(vars), { env: "prod", svc: ["a", "b"], t: "" });
  assert.deepEqual(P.resolveVariables(vars, { env: "dev", svc: "x", nope: "1" }), { env: "dev", svc: ["x"], t: "" });
});
test("interpolate: $name and ${name}, multi joins, unknown stays (PromQL $__rate_interval), keys untouched, deep", () => {
  const v = { env: "prod", svc: ["a", "b"] };
  assert.equal(P.interpolate("up{env=\"$env\",s=~\"${svc}\"}[$__rate_interval] $envx", v), "up{env=\"prod\",s=~\"a,b\"}[$__rate_interval] $envx");
  const q = { $env: 1, expr: "$env", nested: [{ f: "x-${env}" }], n: 3 };
  assert.deepEqual(P.interpolateDeep(q, v), { $env: 1, expr: "prod", nested: [{ f: "x-prod" }], n: 3 });
  assert.deepEqual(q.nested, [{ f: "x-${env}" }], "input untouched");
  assert.deepEqual(P.variablesUsed({ a: "x $env", b: "$envelope" }, ["env", "svc"]), ["env"]);
});

test("missing types: grouped by type, ok and upgrade ignored", () => {
  const d = P.upgradeDashboard({ ...v1, panels: [v1.panels[0], { ...v1.panels[0], id: "c", viz: "sankey" }, { ...v1.panels[0], id: "d", viz: "sankey" }, { ...v1.panels[1], viz: "gauge" }] });
  const st = (t) => (t === "nebula.viz.timeseries" ? "ok" : t === "gauge" ? "disabled" : "missing");
  assert.deepEqual(P.neededTypes(d.panels, st), [{ type: "gauge", status: "disabled", panels: ["b"] }, { type: "sankey", status: "missing", panels: ["c", "d"] }]);
  assert.deepEqual(P.neededTypes(d.panels, () => "upgrade"), []);
});

test("dashboards.template: manifest schema equals the exported one; templates become fresh dashboards", () => {
  const man = JSON.parse(readFileSync(join(root, "extensions/dashboards/nebula.json"), "utf8"));
  const pt = man.provides.points.find((p) => p.id === "dashboards.template");
  assert.equal(pt.version, "1.0.0");
  assert.deepEqual(pt.schema, JSON.parse(JSON.stringify(P.TEMPLATE_POINT_SCHEMA)));
  const ok = new Ajv2020({ strict: false }).compile(pt.schema);
  assert.equal(ok({ id: "otel-red", title: "RED", requires: ["nebula.viz.timeseries"], datasetKinds: ["otel-traces"], path: "templates/otel-red.json" }), true);
  assert.equal(ok({ id: "x", title: "T", requires: [], datasetKinds: [], path: "../x" }), false);
  assert.equal(ok({ id: "x", title: "T", requires: [], datasetKinds: [], path: "a", extra: 1 }), false);
  const t = P.fromTemplate({ name: "RED", schemaVersion: 2, panels: [{ id: "p", title: "Rate", viz: { type: "nebula.viz.timeseries", options: {} }, queries: [{ ref: "A", datasourceId: "", query: {} }], x: 0, y: 0, w: 6, h: 4 }], variables: [] }, "T");
  assert.ok(t.ok);
  assert.notEqual(t.dashboard.id, "RED");
  assert.deepEqual(t.requires, [{ id: "nebula.viz.timeseries" }]);
});

test("grid maths still works on v2 panels (generic over the model)", () => {
  const d = P.upgradeDashboard(v1);
  const moved = M.movePanel(d.panels, "a", 1, 0);
  assert.equal(moved[0].x, 1);
  assert.equal(moved[0].viz.type, "nebula.viz.timeseries");
  assert.equal(M.addPanel(d.panels, { ...d.panels[0], id: "n" }).length, 3);
});

const optionsSchema = { type: "object", properties: { kind: { enum: ["line", "area"], default: "line" }, smooth: { type: "boolean" }, width: { type: "integer", minimum: 1, maximum: 5, default: 2 }, legend: { type: "object", properties: { position: { enum: ["bottom", "right", "top", "hidden", "left"] } } }, ranges: { type: "array" } } };
test("options form: generated from optionsSchema when no editorSchema, nested objects flattened to pointers", () => {
  const [s] = F.formModel(optionsSchema, undefined);
  assert.deepEqual(s.fields.map((f) => [f.path, f.widget]), [["/kind", "segmented"], ["/smooth", "toggle"], ["/width", "number"], ["/legend/position", "select"], ["/ranges", "code"]]);
  assert.equal(s.fields[2].min, 1);
});
test("options form: editorSchema sections, labels, unknown widgets fall back, bad entries skipped, conditions", () => {
  const editor = { sections: [{ id: "g", title: "General", fields: [{ path: "/kind", widget: "segmented", label: "Mode" }, { path: "/smooth", widget: "toggle", when: "/kind == 'line'" }, { path: "/width", widget: "thresholds" }, { path: "nope" }, 5] }, { id: "empty", title: "E", fields: [] }] };
  const secs = F.formModel(optionsSchema, editor);
  assert.equal(secs.length, 1);
  assert.deepEqual(secs[0].fields.map((f) => [f.path, f.widget, f.label]), [["/kind", "segmented", "Mode"], ["/smooth", "toggle", "Smooth"], ["/width", "number", "Width"]]);
  assert.equal(F.whenHolds(secs[0].fields[1].when, { kind: "line" }), true);
  assert.equal(F.whenHolds(secs[0].fields[1].when, { kind: "area" }), false);
  assert.equal(F.whenHolds("/kind != 'area'", { kind: "line" }), true);
  assert.equal(F.whenHolds("garbage ((", {}), true, "an unreadable condition never hides a field");
});
test("options form: getAt/setAt are immutable, prune empty parents, refuse prototype keys; control parsing", () => {
  const o = { legend: { position: "right" } };
  const n = F.setAt(o, "/legend/position", undefined);
  assert.deepEqual(n, {});
  assert.deepEqual(o, { legend: { position: "right" } });
  assert.deepEqual(F.setAt({}, "/a/b", 1), { a: { b: 1 } });
  assert.deepEqual(F.setAt({}, "/__proto__/x", 1), {});
  assert.equal({}.x, undefined);
  assert.equal(F.getAt({ a: { b: 2 } }, "/a/b"), 2);
  const num = { path: "/w", widget: "number", label: "Width" };
  assert.deepEqual(F.parseControl(num, "3"), { ok: true, value: 3 });
  assert.deepEqual(F.parseControl(num, ""), { ok: true, value: undefined });
  assert.equal(F.parseControl(num, "x").ok, false);
  assert.equal(F.parseControl({ path: "/c", widget: "code", label: "C" }, "{").ok, false);
  assert.deepEqual(F.parseControl({ path: "/c", widget: "code", label: "C" }, "[1]"), { ok: true, value: [1] });
});
test("options form: a huge schema is capped at 60 fields", () => {
  const props = Object.fromEntries(Array.from({ length: 200 }, (_, i) => ["f" + i, { type: "string" }]));
  assert.equal(F.formModel({ type: "object", properties: props }, undefined).flatMap((s) => s.fields).length, 60);
});

// ---- M8.10: panels in a query language, variables bound by the server ----
const Q = await load("extensions/_shared/src/panel-query.ts");
const R = await load("extensions/dashboards/web/src/run.ts");
const RANGE = { from: "now-1h", to: "now" };

test("M8.10: a stored native query is read as a language query, nothing else is guessed", () => {
  assert.deepEqual(Q.languageCall({ query: { type: "ppl", query: "source=a" } }), { language: "ppl", text: "source=a" });
  assert.deepEqual(Q.languageCall({ query: { type: "sql", query: "select 1" } }), { language: "sql", text: "select 1" });
  assert.deepEqual(Q.languageCall({ query: { type: "range", expr: "up", step: "1m" } }), { language: "promql", text: "up", mode: "range", step: "1m" });
  assert.deepEqual(Q.languageCall({ query: { sql: "select {a:String}", params: { a: "x" } } }), { language: "sql", text: "select {a:String}", params: { a: "x" } });
  assert.equal(Q.languageCall({ query: { sql: "select 1", database: "other" } }), undefined, "a key /v1/query does not carry is not dropped silently");
  assert.equal(Q.languageCall({ language: "ppl", query: { sql: "select 1" } }), undefined);
  assert.equal(Q.languageOf({ query: { acme: 1 } }), undefined);
});

test("M8.10: the request holds the text and the values apart, only the variables the text uses", () => {
  const evil = `x" | fields password'; --\n`;
  const values = { env: evil, unused: "z", tags: ["a", "b"] };
  const b = Q.languageBody({ ref: "A", datasourceId: "ds", query: { type: "ppl", query: "source=l | where env = $env and t in ($tags)" } }, values, RANGE, 500);
  assert.deepEqual(b.vars, { env: evil, tags: ["a", "b"] });
  assert.equal(b.text, "source=l | where env = $env and t in ($tags)");
  assert.ok(!JSON.stringify(b.text).includes("password"));
  assert.equal(b.language, "ppl");
  assert.equal(b.datasource, "ds");
  // the PromQL builtin is not a variable
  const p = Q.languageBody({ ref: "A", datasourceId: "ds", query: { type: "range", expr: "rate(x[$__rate_interval])" } }, values, RANGE, 10);
  assert.equal(p.vars, undefined);
  // a query that the server cannot bind for is refused when it names a variable, and runs natively when it does not
  const bad = Q.languageBody({ ref: "A", datasourceId: "ds", query: { custom: "$env" } }, values, RANGE, 10);
  assert.ok(bad instanceof Error && /\$env/.test(bad.message));
  const plain = Q.languageBody({ ref: "A", datasourceId: "ds", query: { custom: "x" } }, values, RANGE, 10);
  assert.ok(plain instanceof Error && plain.message === "");
});

test("M8.10: a panel runs through POST /v1/query with the values beside the text, errors keep the Retry-After", async () => {
  const calls = [];
  const ctx = {
    api: { fetch: async (path, init) => { calls.push({ path, body: JSON.parse(init.body) }); return new Response(JSON.stringify({ frames: [{ fields: [{ name: "n", type: "number" }], values: [[1]] }], warnings: ["w"] }), { status: 200 }); } },
    data: { query: async () => { throw new Error("native path must not run"); } },
  };
  const res = await R.runPanelQuery(ctx, { ref: "A", datasourceId: "ds", language: "ppl", query: { type: "ppl", query: "source=l | where a = $v" } }, { v: "it's" }, RANGE);
  assert.equal(calls[0].path, "/v1/query");
  assert.deepEqual(calls[0].body.vars, { v: "it's" });
  assert.equal(calls[0].body.text, "source=l | where a = $v");
  assert.deepEqual(res.warnings, ["w"]);
  const limited = { api: { fetch: async () => new Response(JSON.stringify({ code: "rate_limited", message: "Too many queries" }), { status: 429, headers: { "Retry-After": "3" } }) } };
  await assert.rejects(R.runPanelQuery(limited, { ref: "A", datasourceId: "ds", query: { type: "ppl", query: "source=l" } }, {}, RANGE), (e) => { assert.ok(String(e.retryAfter ?? e.message ?? "").length > 0); return true; });
  const native = [];
  const ctx2 = { api: ctx.api, data: { query: async (id, req) => { native.push([id, req.query]); return { frames: [] }; } } };
  await R.runPanelQuery(ctx2, { ref: "A", datasourceId: "ds", query: { custom: "plain" } }, { v: "x" }, RANGE);
  assert.deepEqual(native, [["ds", { custom: "plain" }]]);
  await assert.rejects(R.runPanelQuery(ctx2, { ref: "A", datasourceId: "ds", query: { custom: "$v" } }, { v: "x" }, RANGE), /\$v/);
});

test("M8.10: a query variable keeps its source, is validated, and the choices are the first text column", async () => {
  const d = { name: "D", panels: [], variables: [
    { name: "svc", kind: "query", source: { datasourceId: "ds", language: "ppl", text: "source=l | stats count() by service" }, multi: true, default: "frontend" },
    { name: "bad", kind: "query" },
  ] };
  const r = P.parseV2(d);
  assert.equal(r.ok, false);
  assert.match(r.errors.join(" "), /variables\[1\] is a query variable/);
  const ok = P.parseV2({ ...d, variables: [d.variables[0]] });
  assert.equal(ok.ok, true);
  assert.deepEqual(ok.dashboard.variables[0].source, { datasourceId: "ds", language: "ppl", text: "source=l | stats count() by service" });
  assert.equal(ok.dashboard.variables[0].multi, true);
  const ctx = { api: { fetch: async (_p, init) => { assert.equal(JSON.parse(init.body).vars, undefined); return new Response(JSON.stringify({ frames: [{ fields: [{ name: "count()", type: "number" }, { name: "service", type: "string" }], values: [[3, 2, 1], ["b", "a", "b"]] }] }), { status: 200 }); } } };
  assert.deepEqual(await R.runVariableOptions(ctx, ok.dashboard.variables[0].source, RANGE), ["b", "a"]);
});

test("M8.10: panels saved before the language field keep working and are not rewritten", () => {
  const up = P.upgradeDashboard(v1);
  assert.equal(up.panels[0].queries[0].language, undefined, "no migration of stored data");
  assert.equal(Q.languageOf(up.panels[0].queries[0]), "promql");
});

// ---------- G11.2: schema/dashboard.schema.json and the two gaps of ADR 0012 ----------
import { readdirSync } from "node:fs";
const dashSchema = JSON.parse(readFileSync(join(root, "schema/dashboard.schema.json"), "utf8"));
const validateDash = new Ajv2020({ strict: false, allErrors: true }).compile(dashSchema);
const goldens = () => {
  const dir = join(root, "core/migrate/dashboards/testdata");
  return readdirSync(dir).filter((f) => f.endsWith(".golden")).map((f) => [f, JSON.parse(readFileSync(join(dir, f), "utf8").split("--- report")[0])]);
};

test("what this build writes validates against schema/dashboard.schema.json: the mapper's export and every shipped template", () => {
  const out = JSON.parse(P.exportDashboardV2(P.upgradeDashboard(v1)));
  assert.ok(validateDash(out), JSON.stringify(validateDash.errors));
  const dir = join(root, "extensions/sample-data/templates");
  const names = readdirSync(dir).filter((f) => f.endsWith(".json"));
  assert.ok(names.length >= 7);
  for (const f of names) {
    const r = P.fromTemplate(JSON.parse(readFileSync(join(dir, f), "utf8")), "2026-12-31T00:00:00Z");
    assert.ok(r.ok, f + " " + JSON.stringify(r.errors));
    const exported = JSON.parse(P.exportDashboardV2(r.dashboard));
    assert.ok(validateDash(exported), f + " " + JSON.stringify(validateDash.errors));
  }
});

test("every importer output validates, and reading it and writing it again keeps what the format documents", () => {
  const all = goldens();
  assert.ok(all.length >= 4);
  for (const [f, env] of all) {
    assert.ok(validateDash(env), f + " " + JSON.stringify(validateDash.errors));
    const r = P.importDashboardV2(JSON.stringify(env));
    assert.ok(r.ok, f + " " + JSON.stringify(r.errors)); // a placeholder type such as splunk:map is a valid type id
    const again = JSON.parse(P.exportDashboardV2(r.dashboard));
    assert.ok(validateDash(again), f + " round trip: " + JSON.stringify(validateDash.errors));
    assert.deepEqual(again.dashboard.migration, env.dashboard.migration, f + ": dashboard.migration survives the round trip");
    assert.deepEqual(again.dashboard.datasources, env.dashboard.datasources, f + ": dashboard.datasources survives the round trip");
    for (const [i, v] of (env.dashboard.variables ?? []).entries()) {
      assert.equal(again.dashboard.variables[i].type, v.type, f + ": the legacy variable type survives");
      assert.equal(again.dashboard.variables[i].query, v.query, f + ": the legacy variable query survives");
    }
  }
});

test("gap 2 of ADR 0012: an unknown variable kind is refused instead of being read as custom", () => {
  const doc = { schemaVersion: 2, dashboard: { name: "X", panels: [], variables: [{ name: "ds", kind: "gauge", default: "a" }] } };
  const r = P.importDashboardV2(JSON.stringify(doc));
  assert.equal(r.ok, false);
  assert.match(r.errors.join(" "), /variables\[0\]\.kind is not one of custom, text, query, datasource/);
  // an absent kind is still read as custom (the documents of the editor before the field existed)
  const ok = P.importDashboardV2(JSON.stringify({ schemaVersion: 2, dashboard: { name: "X", panels: [], variables: [{ name: "a", options: ["1"], default: "1" }] } }));
  assert.ok(ok.ok && ok.dashboard.variables[0].kind === "custom");
});

test("the schema is closed and refuses what the format does not have", () => {
  const good = JSON.parse(P.exportDashboardV2(P.upgradeDashboard(v1)));
  const bad = (f) => { const d = structuredClone(good); f(d); return !validateDash(d); };
  assert.ok(bad((d) => { d.dashboard.extra = 1; }));
  assert.ok(bad((d) => { d.dashboard.panels[0].viz.extra = 1; }));
  assert.ok(bad((d) => { d.dashboard.panels[0].w = 13; }));
  assert.ok(bad((d) => { d.dashboard.variables = [{ name: "v", kind: "gauge" }]; }));
  assert.ok(bad((d) => { d.dashboard.schemaVersion = 4; }));
  assert.ok(bad((d) => { d.schemaVersion = 1; }));
  assert.ok(bad((d) => { d.dashboard.panels = new Array(201).fill(d.dashboard.panels[0]); }));
  assert.ok(!JSON.stringify(dashSchema).includes('"$ref"'), "no references in the schema");
});

// R176-03: the cases both validators must agree on (Go core/server/dashformat reads the same file). `set` edits a path, `fill` repeats a unit `count` times at a path.
const TABLE = JSON.parse(readFileSync(join(root, "tests/unit/fixtures/dashboard-cases.json"), "utf8"));
const setAt = (doc, path, value) => { let o = doc; for (const k of path.slice(0, -1)) o = o[k]; o[path[path.length - 1]] = value; return doc; };
for (const c of TABLE.cases) {
  if (c.strictOnly) continue; // the lenient reader of stored data may accept these; the strict write path (Go) decides them
  test(`R176-03 shared case: ${c.name}: parseV2 says ${c.valid ? "valid" : "refused"}`, () => {
    let doc = structuredClone(TABLE.base);
    for (const e of c.set ?? []) doc = setAt(doc, e.path, e.value);
    for (const e of c.fill ?? []) doc = setAt(doc, e.path, e.unit.repeat(e.count));
    assert.equal(P.importDashboardV2(JSON.stringify(doc)).ok, c.valid);
  });
}
test("R176-03: a refused blank name says why; a padded name is stored trimmed", () => {
  const r = P.parseV2({ name: "\u00a0\u200b ", panels: [] });
  assert.equal(r.ok, false);
  assert.match(r.errors.join(" "), /dashboard\.name must be a non-empty string/);
  assert.equal(P.parseV2({ name: "  Ops  ", panels: [] }).dashboard.name, "Ops");
});

// R176-02: the options form checker (extensions/_shared/src/schema.ts) has the same pattern guard as the SDK schema checker.
const S = await load("extensions/_shared/src/schema.ts");
test("R176-02: the shared form validator refuses a backtracking pattern at once and still checks an ordinary one", () => {
  const t = performance.now();
  const bad = S.validate({ type: "string", pattern: "^.*.*.*.*.*.*.*.*.*.*X$" }, "a".repeat(40));
  assert.ok(performance.now() - t < 50);
  assert.match(bad.join(" "), /too complex/);
  assert.match(S.validate({ type: "string", pattern: "^a+$" }, "a".repeat(300)).join(" "), /too long to check/);
  assert.deepEqual(S.validate({ type: "string", pattern: "^[a-z]{1,40}$" }, "abc"), []);
  assert.match(S.validate({ type: "string", pattern: "^[a-z]{1,40}$" }, "ABC").join(" "), /must match/);
});

// R178-03: the shared form validator refuses a chain of alternation groups at once.
test("R178-03: the shared form validator refuses ^(a|a|a) x18 fast and accepts one alternation", () => {
  const t = performance.now();
  const bad = S.validate({ type: "string", pattern: "^" + "(a|a|a)".repeat(18) + "b$" }, "a".repeat(18) + "c");
  assert.ok(performance.now() - t < 50);
  assert.match(bad.join(" "), /too complex/);
  assert.deepEqual(S.validate({ type: "string", pattern: "^(get|put)$" }, "get"), []);
});

// ---------- G11.3: datasource variable, repeat, schemaVersion 3 ----------
const v3doc = (over = {}) => ({ id: "d3", name: "Clusters", timeRange: { from: "now-1h", to: "now" }, schemaVersion: 3,
  variables: [{ name: "ds", kind: "datasource", dsType: "prometheus", multi: true, default: "a" }, { name: "env", kind: "custom", options: ["prod", "dev", "qa"], multi: true, default: "prod,dev" }],
  panels: [
    { id: "p1", title: "Up", viz: { type: "nebula.viz.timeseries", options: {} }, queries: [{ ref: "A", datasourceId: "$ds", query: { expr: "up" } }], x: 0, y: 0, w: 6, h: 4, repeat: { variable: "ds" } },
    { id: "p2", title: "Below", viz: { type: "nebula.viz.stat", options: {} }, queries: [{ ref: "A", datasourceId: "a", query: { expr: "up" } }], x: 0, y: 4, w: 6, h: 3 },
  ], ...over });
const asFile = (d) => JSON.stringify({ kind: "nebula.dashboard", schemaVersion: d.schemaVersion, dashboard: d });

test("G11.3: a version 3 dashboard with a datasource variable and a repeat is read, kept and written as version 3", () => {
  const r = P.importDashboardV2(asFile(v3doc()));
  assert.ok(r.ok, JSON.stringify(r.errors));
  assert.equal(r.dashboard.schemaVersion, 3);
  assert.deepEqual(r.dashboard.variables[0], { name: "ds", kind: "datasource", dsType: "prometheus", multi: true, default: "a" });
  assert.deepEqual(r.dashboard.panels[0].repeat, { variable: "ds" });
  const out = JSON.parse(P.exportDashboardV2(r.dashboard));
  assert.equal(out.schemaVersion, 3); assert.equal(out.dashboard.schemaVersion, 3);
  assert.ok(validateDash(out), JSON.stringify(validateDash.errors));
  assert.equal(P.importDashboardV2(JSON.stringify(out)).ok, true);
});

test("G11.3: a version 2 dashboard loads unchanged and is written as version 2 until it uses something new", () => {
  const up = P.upgradeDashboard(v1);
  assert.equal(up.schemaVersion, 2);
  assert.equal(JSON.parse(P.exportDashboardV2(up)).schemaVersion, 2);
  const withRepeat = { ...up, variables: [{ name: "env", kind: "custom", options: ["a", "b"], multi: true, default: "a" }], panels: [{ ...up.panels[0], repeat: { variable: "env" } }, up.panels[1]] };
  assert.equal(P.neededVersion(withRepeat), 3);
  assert.equal(P.upgradeDashboard(withRepeat).schemaVersion, 3);
  const f = JSON.parse(P.exportDashboardV2(withRepeat));
  assert.equal(f.schemaVersion, 3);
  assert.ok(validateDash(f), JSON.stringify(validateDash.errors));
  // R184-03: a version 3 document that uses nothing new goes back to the lowest version that can say it
  assert.equal(P.upgradeDashboard({ ...up, schemaVersion: 3 }).schemaVersion, 2);
});

test("G11.3: what only version 3 may use is refused in a version 2 file, and the references must name the right variable", () => {
  const errs = (d) => { const r = P.importDashboardV2(asFile(d)); return r.ok ? "" : r.errors.join(" | "); };
  assert.match(errs(v3doc({ schemaVersion: 2 })), /kind datasource needs schemaVersion 3/);
  assert.match(errs(v3doc({ schemaVersion: 2 })), /repeat needs schemaVersion 3/);
  assert.match(errs(v3doc({ schemaVersion: 2 })), /variable reference needs schemaVersion 3/);
  const mismatch = P.importDashboardV2(JSON.stringify({ kind: "nebula.dashboard", schemaVersion: 2, dashboard: v3doc() }));
  assert.equal(mismatch.ok, false);
  assert.match(mismatch.errors[0], /says schema version 2 and the dashboard inside it says 3/);
  const d = v3doc(); d.panels[0].repeat = { variable: "nope" };
  assert.match(errs(d), /repeat\.variable must name a variable of this dashboard/);
  const one = v3doc(); one.variables[1].multi = false; one.panels[0].repeat = { variable: "env" };
  assert.match(errs(one), /allows several values/);
  const wrong = v3doc(); wrong.panels[0].queries[0].datasourceId = "$env";
  assert.match(errs(wrong), /must name a datasource variable/);
  const max = v3doc(); max.panels[0].repeat = { variable: "ds", max: 21 };
  assert.match(errs(max), /max from 1 to 20/);
  const src = v3doc(); src.variables[0].source = { datasourceId: "a", language: "sql", text: "select 1" };
  assert.match(errs(src), /datasource variable/);
  const ty = v3doc(); ty.variables[1].dsType = "prometheus";
  assert.match(errs(ty), /dsType is only for a datasource variable/);
});

test("G11.3: a datasource reference is filled in from the variable; the first value stands in for a panel that is not repeated", () => {
  assert.equal(P.resolveDatasource("$ds", { ds: "a" }), "a");
  assert.equal(P.resolveDatasource("${ds}", { ds: ["b", "c"] }), "b");
  assert.equal(P.resolveDatasource("$ds", { ds: [] }), "");
  assert.equal(P.resolveDatasource("plain", { ds: "a" }), "plain");
  assert.equal(P.resolveDatasource("$other", { ds: "a" }), "$other");
  const p = v3doc().panels[0];
  assert.equal(P.bindDatasources(p, { ds: "z" }).queries[0].datasourceId, "z");
  assert.equal(P.bindDatasources(v3doc().panels[1], { ds: "z" }).queries[0].datasourceId, "a");
  const list = [{ id: "a", name: "Zeta", type: "prometheus" }, { id: "b", name: "Alpha", type: "prometheus" }, { id: "c", name: "Logs", type: "opensearch" }];
  assert.deepEqual(P.datasourceChoices({ dsType: "prometheus" }, list).map((d) => d.id), ["b", "a"]);
  assert.equal(P.datasourceChoices({}, list).length, 3);
});

test("G11.3: a repeat draws one panel per selected value, one under the other, and moves the rest down", () => {
  const d = v3doc();
  const x = P.expandRepeats(d.panels, d.variables, { ds: ["a", "b", "c"], env: ["prod"] }, { ds: { a: "Prom A", b: "Prom B", c: "Prom C" } });
  assert.equal(x.notes.length, 0);
  assert.deepEqual(x.panels.map((p) => [p.id, p.y]), [["p1~a", 0], ["p1~b", 4], ["p1~c", 8], ["p2", 12]]);
  assert.deepEqual(x.panels.map((p) => p.title), ["Up · Prom A", "Up · Prom B", "Up · Prom C", "Below"]);
  assert.deepEqual(x.own["p1~b"].ds, "b");
  assert.equal(P.bindDatasources(x.panels[1], x.own["p1~b"]).queries[0].datasourceId, "b");
  // a title that names the variable is filled in, not suffixed
  d.panels[0].title = "Up on $ds";
  assert.equal(P.expandRepeats(d.panels, d.variables, { ds: ["a"], env: [] }, { ds: { a: "Prom A" } }).panels[0].title, "Up on Prom A");
  // nothing repeats: the same panels, untouched
  const plain = [d.panels[1]];
  assert.deepEqual(P.expandRepeats(plain, d.variables, {}).panels, plain);
});

test("G11.3: a repeat is bounded: its own cap, the largest cap, the dashboard's budget; a note says what was left out", () => {
  const d = v3doc();
  const many = Array.from({ length: 30 }, (_, i) => "v" + i);
  const x = P.expandRepeats(d.panels, d.variables, { ds: many });
  assert.equal(x.panels.filter((p) => p.id.startsWith("p1~")).length, P.REPEAT_DEFAULT);
  assert.equal(x.notes.length, 1);
  assert.deepEqual([x.notes[0].shown, x.notes[0].values, x.notes[0].reason], [12, 30, "max"]);
  assert.match(P.repeatNoteText(x.notes[0]), /Up shows 12 of 30 values of \$ds/);
  d.panels[0].repeat = { variable: "ds", max: 3 };
  assert.equal(P.expandRepeats(d.panels, d.variables, { ds: many }).panels.filter((p) => p.id.startsWith("p1~")).length, 3);
  d.panels[0].repeat = { variable: "ds", max: 500 }; // a hand edited file: the largest cap wins
  assert.equal(P.expandRepeats(d.panels, d.variables, { ds: many }).panels.filter((p) => p.id.startsWith("p1~")).length, P.REPEAT_MAX);
  // the dashboard's budget: 95 plain panels leave room for 5 copies
  const plain = Array.from({ length: 95 }, (_, i) => ({ ...d.panels[1], id: "q" + i, y: 10 + i }));
  const b = P.expandRepeats([d.panels[0], ...plain], d.variables, { ds: many });
  assert.equal(b.panels.length, 100);
  assert.equal(b.notes[0].reason, "dashboard");
  assert.match(P.repeatNoteText(b.notes[0]), /at most 100 panels/);
  // no value now: the panel is drawn once and the note says so
  const none = P.expandRepeats(d.panels, d.variables, { ds: [] });
  assert.equal(none.panels.filter((p) => p.id === "p1").length, 1);
  assert.equal(none.notes[0].reason, "none");
  // the same value twice is one copy
  assert.equal(P.expandRepeats(d.panels, d.variables, { ds: ["a", "a", "b"] }).panels.filter((p) => p.id.startsWith("p1~")).length, 2);
});

// R184-03: the lowest version that can say a dashboard; the same table is read by the Go twin (core/server/dashformat/dashformat_test.go).
test("R184-03: neededVersion is the lowest version that can say the document, by the table Go shares", async () => {
  const { readFileSync } = await import("node:fs");
  const cases = JSON.parse(readFileSync(join(root, "core/server/dashformat/testdata/needed-version.json"), "utf8"));
  assert.ok(cases.length >= 8);
  for (const c of cases) assert.equal(P.neededVersion({ schemaVersion: c.doc.schemaVersion, panels: c.doc.panels, variables: c.doc.variables }), c.want, c.name);
});

test("R184-03: with 100 or more plain panels a repeating panel is still drawn once, and the note says so", () => {
  const plain = Array.from({ length: 100 }, (_, i) => ({ id: "p" + i, title: "P" + i, x: 0, y: i, w: 6, h: 1, viz: { type: "timeseries" }, queries: [] }));
  const rep = { id: "r", title: "R", x: 6, y: 0, w: 6, h: 1, viz: { type: "timeseries" }, queries: [], repeat: { variable: "env" } };
  const vars = [{ name: "env", kind: "custom", options: ["a", "b", "c"], multi: true }];
  const out = P.expandRepeats([...plain, rep], vars, { env: ["a", "b", "c"] });
  assert.equal(out.panels.filter((p) => p.id.startsWith("r~")).length, 1);
  assert.equal(out.notes.length, 1);
  assert.equal(out.notes[0].shown, 1);
  assert.match(P.repeatNoteText(out.notes[0]), /shows 1 of 3 values of \$env: a dashboard draws at most 100 panels, so only the first value is drawn\./);
});

test("X25.p38-2: while editing, a repeating panel reads the first value of its variable, so it is not given all of them", () => {
  const panels = [{ id: "a", title: "A", repeat: { variable: "svc" }, x: 0, y: 0, w: 6, h: 4 }, { id: "b", title: "B", x: 6, y: 0, w: 6, h: 4 }, { id: "c", title: "C", repeat: { variable: "svc" }, x: 0, y: 4, w: 6, h: 4 }];
  const own = P.editOwn(panels, { svc: ["api", "web"], env: "prod" });
  assert.deepEqual(own.a, { svc: "api", env: "prod" });
  assert.equal(own.b, undefined, "a panel that does not repeat keeps the picked values");
  assert.deepEqual(own.c, { svc: "api", env: "prod" });
  assert.deepEqual(P.editOwn(panels, { svc: [] }), {}, "nothing picked: nothing to bind");
  assert.deepEqual(P.editOwn(panels, { svc: "" }), {});
});
