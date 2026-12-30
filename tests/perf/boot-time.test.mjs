// X2: boot-time budget of the real binary. Spawn until /healthz answers 200, with the WASM host and the extension host on (the core extensions installed in
// the registry), the median of 5 restarts on the same scratch data directory (never real data). The first start is dropped (cold file cache). The ceiling is
// 3 times the recorded baseline median (tests/perf/boot-baseline.json), never below 3 s, so a loaded full run does not flake it but a boot that became
// slow, for instance one that scans or migrates something at start, fails. Record a new baseline: NEBULA_PERF_RECORD=1 node --test tests/perf/boot-time.test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, writeFileSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, dirname, basename, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { startServer, buildBinary } from "../harness/server.mjs";

const file = join(dirname(fileURLToPath(import.meta.url)), "boot-baseline.json");
const RUNS = 5, HEADROOM = 3, FLOOR_MS = 3000;
export const median = (xs) => { const s = [...xs].sort((a, b) => a - b); return s[(s.length - 1) >> 1]; };
export const ceilingMs = (baselineMs) => Math.max(HEADROOM * baselineMs, FLOOR_MS);

test("the ceiling is 3 times the baseline and never below 3 s; the median ignores one slow sample", () => {
  assert.equal(ceilingMs(200), 3000);
  assert.equal(ceilingMs(2000), 6000);
  assert.equal(median([300, 310, 5000, 290, 305]), 305);
});

test("the real binary boots to healthz within 3x of the recorded median (wasm and extension host on)", { timeout: 300000 }, async () => {
  let binDir = null, srv = null;
  try {
    const bin = process.env.NEBULA_UI_BIN || await buildBinary(binDir = mkdtempSync(join(tmpdir(), "nebula-boot-time-bin-")));
    srv = await startServer({ bin, testMode: false, args: ["--wasm"], core: true, extensions: ["hello-ext"] });
    const samples = [];
    for (let i = 0; i < RUNS + 1; i++) {
      if (i > 0) await srv.restart({ testMode: false });
      if (i > 0) samples.push(Math.round(srv.bootMs));
    }
    const med = median(samples);
    console.log(`# boot to healthz: samples ${JSON.stringify(samples)} ms, median ${med} ms`);
    if (process.env.NEBULA_PERF_RECORD) {
      writeFileSync(file, JSON.stringify({ _comment: "X2 boot-time baseline (tests/perf/boot-time.test.mjs): median ms from spawn to /healthz 200 over 5 restarts of the real binary with --wasm and the core extensions in the registry. The test fails above max(3 x medianMs, 3000). Re-record with NEBULA_PERF_RECORD=1 and say why in the commit.", medianMs: med, samplesMs: samples, measuredOn: new Date().toISOString().slice(0, 10), headroom: HEADROOM, floorMs: FLOOR_MS }, null, 2) + "\n");
      return;
    }
    const base = JSON.parse(readFileSync(file, "utf8"));
    assert.ok(med <= ceilingMs(base.medianMs), `boot median ${med} ms is over the ceiling ${ceilingMs(base.medianMs)} ms (baseline ${base.medianMs} ms x ${HEADROOM}); samples ${JSON.stringify(samples)}`);
  } finally {
    try { await srv?.stop(); } finally { if (binDir && basename(binDir).startsWith("nebula-boot-time-bin-") && dirname(resolve(binDir)) === resolve(tmpdir())) rmSync(binDir, { recursive: true, force: true }); }
  }
});
