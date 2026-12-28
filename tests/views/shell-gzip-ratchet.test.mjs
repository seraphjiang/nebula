// R52-05 ratchet for the shell gzip budget. `shell.gzipBytes` in tests/perf/budgets.json (the whole embedded dist, 300 KB since the
// budget was raised from 150 KB) leaves headroom that anything could quietly grow into. This test measures the embedded dist
// (core/server/shellassets/dist, as built by `npm run build:shell`) and fails when it is larger than the recorded baseline in
// tests/perf/shell-gzip-baseline.json, while the budget stays where it is. A deliberate increase raises the baseline in the same
// commit with the reason (and must stay under the budget); a decrease should lower it (the test says so). X38.9, deciding the real
// budget (the homepage critical path is already gated by tests/views/size.test.mjs), stays open: see docs/CI.md.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync, statSync, existsSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";

const root = join(dirname(fileURLToPath(import.meta.url)), "../..");
const dist = join(root, "core/server/shellassets/dist");
const baseline = JSON.parse(readFileSync(join(root, "tests/perf/shell-gzip-baseline.json"), "utf8"));
const budget = JSON.parse(readFileSync(join(root, "tests/perf/budgets.json"), "utf8")).metrics["shell.gzipBytes"];

function walk(d) {
  return readdirSync(d).flatMap((n) => {
    const p = join(d, n);
    return statSync(p).isDirectory() ? walk(p) : [p];
  });
}
// Same file set as cmd/nebula-bench/shell.go bundleSizes (no .gitkeep, no source maps), each file gzipped alone at the best level.
function measure() {
  let n = 0;
  for (const p of walk(dist)) {
    if (p.endsWith(".gitkeep") || p.endsWith(".map")) continue;
    n += gzipSync(readFileSync(p), { level: 9 }).length;
  }
  return n;
}

test("the shell gzip budget stays at 300 KB and the baseline is under it", () => {
  assert.equal(budget?.max, 307200, "the budget moved: raise or lower it in tests/perf/budgets.json and here only with a reason (X38.9)");
  assert.ok(baseline.gzipBytes > 0 && baseline.gzipBytes <= budget.max, `baseline ${baseline.gzipBytes} must be positive and within the budget`);
});

test("the embedded shell has not grown past the recorded baseline", { skip: existsSync(dist) ? false : "no built shell: run npm run build:shell" }, () => {
  const got = measure();
  console.log(`  shell gzip (embedded dist, node zlib level 9): ${got} B, baseline ${baseline.gzipBytes} B, budget ${budget.max} B`);
  assert.ok(got <= baseline.gzipBytes, `the embedded shell is ${got} B gzip, ${got - baseline.gzipBytes} B over the recorded baseline ${baseline.gzipBytes} (tests/perf/shell-gzip-baseline.json). Shrink it, or raise the baseline in this commit with the reason (budget ${budget.max} B, X38.9).`);
  if (got < baseline.gzipBytes - 2048) console.log(`  note: ${baseline.gzipBytes - got} B below the baseline, lower it to ${got} to keep the ratchet tight`);
});
