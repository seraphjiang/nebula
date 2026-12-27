import { test } from "node:test";
import assert from "node:assert/strict";
import { parseGoBench, flatten, compare, globMatch, direction } from "./lib.mjs";

const SAMPLE = `goos: linux
pkg: nebula.dev/nebula/core/server/spec
BenchmarkParse-16        	     122	   2102263 ns/op	  777712 B/op	   13850 allocs/op
BenchmarkParse-16        	     120	   1902263 ns/op	  777712 B/op	   13850 allocs/op
pkg: nebula.dev/nebula/core/server/vault
BenchmarkSealOpen-16     	  108972	      1991 ns/op	  22.60 MB/s	    2736 B/op	       9 allocs/op
PASS
`;

test("parseGoBench reads ns, bytes and allocs, keeps the fastest of repeated runs, handles MB/s columns", () => {
  const b = parseGoBench(SAMPLE);
  assert.deepEqual(Object.keys(b).sort(), ["spec/Parse", "vault/SealOpen"]);
  assert.equal(b["spec/Parse"].nsPerOp, 1902263);
  assert.equal(b["spec/Parse"].allocsPerOp, 13850);
  assert.equal(b["vault/SealOpen"].bytesPerOp, 2736);
  assert.equal(b["vault/SealOpen"].allocsPerOp, 9);
});

const results = {
  bench: parseGoBench(SAMPLE),
  load: { endpoints: { healthz: { rps: 1000, p50Ms: 1, p95Ms: 5, p99Ms: 9, errorRate: 0 }, agentStream: { skipped: "x" } }, server: { rssPeakKB: 1000, bootMs: 30 } },
  shell: { gzipBytes: 5000, rawBytes: 10000, boot: { median: 70 } },
  rebuild: { skipped: "no node" },
};

test("flatten leaves out skipped scenarios and skipped suites", () => {
  const f = flatten(results);
  assert.equal(f["load.healthz.p95Ms"], 5);
  assert.equal(f["shell.bootMedianMs"], 70);
  assert.ok(!Object.keys(f).some((k) => k.includes("agentStream") || k.startsWith("rebuild.")));
});

test("globMatch and direction", () => {
  assert.ok(globMatch("load.*.p95Ms", "load.healthz.p95Ms"));
  assert.ok(!globMatch("load.*.p95Ms", "load.healthz.p99Ms"));
  assert.ok(globMatch("shell.gzipBytes", "shell.gzipBytes"));
  assert.ok(!globMatch("shell.gzipBytes", "shellXgzipBytes")); // dots are literal
  assert.equal(direction("load.x.rps"), "higher");
  assert.equal(direction("load.x.p95Ms"), "lower");
});

test("absolute budgets: max, min, required and not measured", () => {
  const f = flatten(results);
  const ok = compare(f, { metrics: { "load.healthz.p95Ms": { max: 10 }, "load.healthz.rps": { min: 500 }, "rebuild.shellMs": { max: 1 } } });
  assert.ok(ok.ok);
  assert.equal(ok.rows.find((r) => r.key === "rebuild.shellMs").status, "skip");
  const bad = compare(f, { metrics: { "load.healthz.p95Ms": { max: 4 }, "load.healthz.rps": { min: 2000 }, "rebuild.shellMs": { max: 1, required: true } } });
  assert.equal(bad.violations.length, 3);
});

test("regression against a baseline respects direction, per-metric limits and the noise floor", () => {
  const base = flatten(results);
  const worse = flatten({ ...results, load: { ...results.load, endpoints: { healthz: { rps: 400, p50Ms: 1, p95Ms: 12, p99Ms: 9, errorRate: 0 } } }, shell: { gzipBytes: 6000, rawBytes: 10000, boot: { median: 90 } } });
  const budgets = { regression: { maxPct: 50, perMetric: [{ match: "shell.gzipBytes", maxPct: 10 }], noiseFloor: [{ match: "shell.bootMedianMs", below: 150 }], ignore: ["load.*.p50Ms"] } };
  const r = compare(worse, budgets, base);
  const keys = r.violations.map((v) => v.key).sort();
  assert.deepEqual(keys, ["load.healthz.p95Ms", "load.healthz.rps", "shell.gzipBytes"]); // boot 70 -> 90 is under the noise floor
  assert.equal(r.violations.find((v) => v.key === "load.healthz.rps").deltaPct, 60);
  assert.ok(compare(base, budgets, base).ok, "identical run never regresses");
  assert.ok(compare(worse, { metrics: {} }, base).ok, "no regression section means no regression check");
});

const apiResults = {
  api: { endpoints: {
    listExtensions: { method: "GET", path: "/v1/extensions", kind: "read", runs: { 1: { rps: 900, p50Ms: 1, p95Ms: 2, p99Ms: 3, errorRate: 0 }, 8: { rps: 3000, p50Ms: 2, p95Ms: 6, p99Ms: 9, errorRate: 0 } } },
    feedbackGet: { method: "GET", path: "/v1/feedback/{id}", kind: "read", skipped: "needs seeded data" },
  } },
  pages: { pages: { "/explorer": { title: "Explorer", 1440: { cold: { readyMs: 300, settledMs: 250, lcpMs: 200, bytes: 500000, requests: 80 }, warm: { readyMs: 200, settledMs: 190, lcpMs: 150, bytes: 90000, requests: 80 } } } } },
};

test("flatten covers every endpoint run and every page, cold and warm", () => {
  const f = flatten(apiResults);
  assert.equal(f["api.listExtensions.c8.rps"], 3000);
  assert.equal(f["api.listExtensions.c1.p99Ms"], 3);
  assert.equal(f["page./explorer.w1440.cold.readyMs"], 300);
  assert.equal(f["page./explorer.w1440.warm.bytes"], 90000);
  assert.ok(!Object.keys(f).some((k) => k.includes("feedbackGet")), "a skipped endpoint is not a measurement");
});

test("pattern budgets apply to every endpoint and page and fail on a slow or failing one", () => {
  const budgets = { patterns: { "api.*.errorRate": { max: 0 }, "api.*.rps": { min: 5 }, "page.*.readyMs": { max: 1000 }, "page.*.cold.bytes": { max: 1000000 } } };
  assert.ok(compare(flatten(apiResults), budgets).ok);
  const bad = structuredClone(apiResults);
  bad.api.endpoints.listExtensions.runs[8].errorRate = 0.01;
  bad.api.endpoints.listExtensions.runs[1].rps = 2;
  bad.pages.pages["/explorer"][1440].cold.readyMs = 5000;
  bad.pages.pages["/explorer"][1440].cold.bytes = 2000000;
  assert.deepEqual(compare(flatten(bad), budgets).violations.map((v) => v.key).sort(),
    ["api.listExtensions.c1.rps", "api.listExtensions.c8.errorRate", "page./explorer.w1440.cold.bytes", "page./explorer.w1440.cold.readyMs"]);
});

test("the shipped budgets.json has a pattern for every measured key family", async () => {
  const { readFileSync } = await import("node:fs");
  const b = JSON.parse(readFileSync(new URL("./budgets.json", import.meta.url), "utf8"));
  const f = flatten(apiResults);
  for (const k of Object.keys(f).filter((k) => !k.endsWith(".p50Ms") && !k.endsWith(".warm.bytes"))) assert.ok(Object.keys(b.patterns).some((g) => globMatch(g, k)), `no budget pattern matches ${k}`);
});

test("report: medianMerge takes the median of every number and render writes the tables", async () => {
  const { medianMerge, render } = await import("./report.mjs");
  const mk = (rps, ready) => ({ mode: "smoke", api: { clients: [8], durationPerRunS: 1, measured: 1, skipped: 1, endpoints: {
    listExtensions: { method: "GET", path: "/v1/extensions", kind: "read", runs: { 8: { rps, p50Ms: 1, p95Ms: 2, p99Ms: 3, errors: 0 } } },
    feedbackGet: { method: "GET", path: "/v1/feedback/{id}", kind: "read", skipped: "needs a session" } } },
    pages: { runs: 1, widths: [1440], extensions: ["a"], pages: { "/x": { title: "X", 1440: { cold: { readyMs: ready, settledMs: 1, lcpMs: 1, bytes: 2048, requests: 3 }, warm: { readyMs: 1, settledMs: 1, lcpMs: 1, bytes: 0, requests: 3 } } } } } });
  const merged = medianMerge([mk(100, 300), mk(300, 100), mk(200, 200)]);
  assert.equal(merged.api.endpoints.listExtensions.runs[8].rps, 200);
  assert.equal(merged.pages.pages["/x"][1440].cold.readyMs, 200);
  assert.equal(merged.api.endpoints.feedbackGet.skipped, "needs a session");
  const md = render(merged, { runs: 3 });
  assert.match(md, /\| `GET \/v1\/extensions` \(listExtensions\) \| read \| 200 \|/);
  assert.match(md, /\| `\/x` \(X\) \| 1440 \| 200 \|/);
  assert.match(md, /feedbackGet\): needs a session/);
});
