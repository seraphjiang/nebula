// X28.7: the dashboards nebula.sample-data contributes to dashboards.template. Templates are data: they must validate against the closed shape,
// use only registered wave 1 type ids, carry no HTML in markdown, fill their tokens only with values the sample sinks accept, produce dashboards
// the Dashboards model accepts, and match what nebula.json declares (the point schema is checked with the schema Dashboards publishes).
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, readFileSync, readdirSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import Ajv2020 from "ajv/dist/2020.js";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const tmp = mkdtempSync(join(tmpdir(), "sample-templates-"));
const load = async (rel) => {
  const out = join(tmp, rel.replace(/[/.]/g, "_") + ".mjs");
  await build({ entryPoints: [join(root, rel)], outfile: out, bundle: true, format: "esm", logLevel: "silent", loader: { ".json": "json" }, alias: { "@nebula/sdk": join(root, "packages/sdk/src/index.ts") } });
  return import(pathToFileURL(out).href);
};
const T = await load("extensions/sample-data/web/src/templates.ts");
const SD = await load("extensions/sample-data/web/src/store.ts");
const P = await load("extensions/_shared/src/panel-model.ts");
const json = (rel) => JSON.parse(readFileSync(join(root, rel), "utf8"));
const manifest = json("extensions/sample-data/nebula.json");
const declared = manifest.contributes.points["dashboards.template"];
const packTypes = new Map(); // wave 1 type id -> pack
for (const pack of ["viz-basic", "viz-text", "viz-controls"]) for (const v of json(`extensions/${pack}/nebula.json`).contributes.visualizations) packTypes.set(v.id, pack);
const WAVE1 = ["timeseries", "bar", "pie", "stat", "gauge", "table", "heatmap", "markdown"].map((t) => "nebula.viz." + t);
const installed = (type, datasets, options = {}) => ({ id: type + "1", datasourceId: type + "-ds", datasourceName: type, type, state: "installed", datasets, options });
const catalog = { sinks: [{ type: "prometheus", options: [{ name: "prefix", default: "sample_" }] }, { type: "opensearch", options: [{ name: "namespace", default: "nebula-sample" }] }] };

test("the bundled templates validate, use only wave 1 type ids that a pack registers, and every wave 1 type is used", () => {
  assert.deepEqual(T.TEMPLATES.map((t) => t.id), ["otel-red", "otel-logs-overview", "otel-host-process", "otel-host-use", "otel-k8s-cluster", "otel-runtime", "otel-db-client"]);
  const used = new Set();
  for (const t of T.TEMPLATES) {
    assert.deepEqual(T.validateTemplate(t.file), [], t.id);
    for (const p of t.file.panels) { used.add(p.viz.type); assert.ok(WAVE1.includes(p.viz.type), `${t.id}/${p.id} uses ${p.viz.type}`); assert.ok(packTypes.has(p.viz.type)); }
  }
  assert.deepEqual([...used].sort(), [...WAVE1].sort());
});

test("nebula.json declares exactly the bundled templates, valid for the point schema, with requires equal to the types the file uses", () => {
  const ajv = new Ajv2020({ strict: false });
  const ok = ajv.compile(P.TEMPLATE_POINT_SCHEMA);
  assert.deepEqual(declared.map((d) => d.id), T.TEMPLATES.map((t) => t.id));
  for (const d of declared) {
    assert.ok(ok(d), JSON.stringify(ok.errors));
    const t = T.TEMPLATES.find((x) => x.id === d.id);
    assert.deepEqual([...d.requires].sort(), [...new Set(t.file.panels.map((p) => p.viz.type))].sort(), d.id + " requires");
    assert.deepEqual(d.requires, t.file.requires.map((r) => r.id));
    assert.equal(d.path, `templates/${d.id}.json`);
    assert.equal(d.title, t.title);
  }
  assert.ok(readdirSync(join(root, "extensions/sample-data/templates")).every((f) => declared.some((d) => d.path.endsWith(f))), "no template file without a declaration");
});

test("validation refuses what a template must never carry", () => {
  const base = () => structuredClone(T.TEMPLATES[0].file);
  const bad = (mut, re) => { const f = base(); mut(f); assert.match(T.validateTemplate(f).join("\n"), re); };
  bad((f) => { f.onLoad = "alert(1)"; }, /Unknown dashboard key "onLoad"/);
  bad((f) => { f.panels[1].script = "x"; }, /unknown key "script"/);
  bad((f) => { f.panels[1].viz.type = "osd:pie"; }, /registered nebula\.viz/);
  bad((f) => { f.panels[1].viz.render = "function(){}"; }, /unknown viz key "render"/);
  bad((f) => { f.panels[0].viz.options.text = 'hi <img src=x onerror=alert(1)>'; }, /raw HTML/);
  bad((f) => { f.panels[1].queries[0].datasourceId = "ds-someone-elses"; }, /@metrics or @logs/);
  bad((f) => { f.panels[2].id = f.panels[1].id; }, /duplicate/);
  bad((f) => { f.schemaVersion = 1; }, /schemaVersion/);
  assert.match(T.validateTemplate("x").join(), /not an object/);
});

test("binding fills the data source ids and sample names from the installs, and only with values the sinks accept", () => {
  const b = T.bindsFrom([installed("prometheus", ["metrics"], { prefix: "sample_" }), installed("opensearch", ["logs", "traces"], { namespace: "demo-sample" })], catalog);
  assert.deepEqual(b, { metrics: { id: "prometheus-ds", prefix: "sample_" }, logs: { id: "opensearch-ds", index: "otel-logs-demo-sample" } });
  const red = T.bindTemplate(T.TEMPLATES[0].file, b);
  assert.equal(red.ready, true);
  const text = JSON.stringify(red.dashboard);
  assert.ok(!text.includes("{{") && !text.includes("@metrics"), "no token is left");
  assert.match(text, /sum\(rate\(sample_http_server_requests_total\[5m\]\)\)/);
  const logs = JSON.stringify(T.bindTemplate(T.TEMPLATES[1].file, b).dashboard);
  assert.match(logs, /source=otel-logs-demo-sample \| stats count\(\)/);
  // the bound file is a dashboard the Dashboards model accepts, with fresh ids
  for (const t of T.TEMPLATES) {
    const r = P.fromTemplate(T.bindTemplate(t.file, b).dashboard, "2026-01-01T00:00:00Z");
    assert.ok(r.ok, JSON.stringify(r.errors));
    assert.equal(r.dashboard.panels.length, t.file.panels.length);
    assert.ok(r.dashboard.panels.every((p) => p.queries.every((q) => q.datasourceId.endsWith("-ds"))));
  }
  // a prefix or namespace that the sinks would refuse never reaches a query
  assert.deepEqual(T.bindsFrom([installed("prometheus", ["metrics"], { prefix: 'x"} or vector(1) #' })], catalog), {});
  assert.deepEqual(T.bindsFrom([installed("opensearch", ["logs"], { namespace: "a | b" })], catalog), {});
  // without an install nothing is bound and the template is not ready (symbolic names stay for the preview)
  const none = T.bindTemplate(T.TEMPLATES[0].file, {});
  assert.equal(none.ready, false);
  assert.match(JSON.stringify(none.dashboard), /@metrics/);
  // an install that is not finished, or of another kind, binds nothing
  assert.deepEqual(T.bindsFrom([{ ...installed("prometheus", ["metrics"]), state: "installing" }, installed("clickhouse", ["logs", "metrics"])], catalog), {});
});

// X40: the standard monitoring templates. Each loads, uses registered types, has queries that are balanced PromQL on the metrics source,
// and names the OTel metric next to the Prometheus name it queries (the PromQL grammar and the generated series are checked in Go:
// core/server/sampledata/templates_test.go).
const X40 = {
  "otel-host-use": ["system.cpu.utilization", "node_cpu_seconds_total", "system.filesystem.utilization", "node_filesystem_avail_bytes", "system.network.errors"],
  "otel-k8s-cluster": ["k8s.deployment.available", "kube_deployment_status_replicas_available", "k8s.pod.phase", "kube_pod_status_phase", "k8s.container.restarts", "k8s.pod.cpu.usage", "k8s_pod_cpu_usage"],
  "otel-runtime": ["jvm.memory.used", "jvm_memory_used_bytes", "jvm.gc.duration", "go_goroutines"],
  "otel-db-client": ["db.client.operation.duration", "db_client_operation_duration_seconds_bucket"],
  "otel-red": ["http.server.active_requests", "http_server_active_requests"],
};
for (const [id, mentions] of Object.entries(X40)) {
  test(`X40 template ${id}: loads, registered types, PromQL on @metrics, OTel and Prometheus names listed`, () => {
    const t = T.TEMPLATES.find((x) => x.id === id);
    assert.ok(t, "registered in templates.ts");
    assert.deepEqual(T.validateTemplate(t.file), []);
    assert.deepEqual(t.datasetKinds, ["otel-metrics"]);
    const exprs = [];
    for (const p of t.file.panels) {
      assert.ok(packTypes.has(p.viz.type), `${p.id}: ${p.viz.type} is registered`);
      for (const q of p.queries) {
        assert.equal(q.datasourceId, "@metrics");
        assert.equal(q.query.type, "range");
        exprs.push(q.query.expr);
      }
    }
    assert.ok(exprs.length >= 6, "at least six queries");
    for (const e of exprs) {
      assert.ok(e.includes("{{prefix}}"), "every metric carries the prefix token: " + e);
      let depth = 0, sq = 0;
      for (const c of e) { depth += c === "(" ? 1 : c === ")" ? -1 : 0; sq += c === "[" ? 1 : c === "]" ? -1 : 0; assert.ok(depth >= 0 && sq >= 0, e); }
      assert.equal(depth + sq, 0, "balanced: " + e);
    }
    const text = (t.file.description || "") + " " + t.file.panels.map((p) => p.description || "").join(" ");
    for (const m of mentions) assert.ok(text.includes(m), `${id} names ${m}`);
    assert.match(t.file.description, /Alert on/);
    const bound = T.bindTemplate(t.file, { metrics: { id: "prometheus-ds", prefix: "sample_" } });
    assert.equal(bound.ready, true);
    assert.ok(!JSON.stringify(bound.dashboard).includes("{{"));
    const declaredEntry = declared.find((d) => d.id === id);
    assert.deepEqual(declaredEntry.datasetKinds, ["otel-metrics"]);
  });
}

test("X25.p25-4: an OpenSearch source (aoss, es) starts with logs and traces, not metrics; the other types keep what they can store", () => {
  const all = ["logs", "traces", "metrics"];
  assert.deepEqual(SD.pick("opensearch", all, all), ["logs", "traces"]);
  assert.deepEqual(SD.pick("opensearch", all, ["metrics"]), ["logs", "traces"]);
  assert.deepEqual(SD.pick("opensearch", all, ["logs"]), ["logs"]);
  assert.deepEqual(SD.pick("prometheus", ["metrics"], all), ["metrics"]);
  assert.deepEqual(SD.pick("clickhouse", all, all), all);
});
