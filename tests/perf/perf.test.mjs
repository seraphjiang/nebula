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
