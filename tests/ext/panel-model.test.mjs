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
  assert.match(P.importDashboardV2(JSON.stringify({ schemaVersion: 3, dashboard: {} })).errors[0], /up to 2/);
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
