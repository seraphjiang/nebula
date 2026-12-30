// X2: boot-time budgets of the real binary. Spawn until /healthz answers 200, with the WASM host and the extension host on (the core extensions installed in the
// registry). Two numbers, each with its own recorded baseline in tests/perf/boot-baseline.json:
//   - warm boot: the median of 5 restarts on the same scratch data directory;
//   - first boot: the median of 3 starts on a fresh EMPTY data directory (migrations, extension install), the start that regresses first when a migration gets slow.
// The ceiling of each is max(3 x its baseline, its floor). The floors come from what a loaded machine needs (the full run's load average is 12 to 20, so the numbers
// were also measured under load, see `loaded` in the file and docs/PERF.md), so on this box the FLOOR is the limit, not the multiplier: the test says which one
// binds. Record: NEBULA_PERF_RECORD=1 node --test tests/perf/boot-time.test.mjs (add NEBULA_PERF_LOADED=1 while the box is under load to record the `loaded` block).
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, writeFileSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir, loadavg } from "node:os";
import { join, dirname, basename, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { startServer, buildBinary } from "../harness/server.mjs";

const file = join(dirname(fileURLToPath(import.meta.url)), "boot-baseline.json");
const WARM_RUNS = 5, FIRST_RUNS = 3, HEADROOM = 3;
export const median = (xs) => { const s = [...xs].sort((a, b) => a - b); return s[(s.length - 1) >> 1]; };
/** The ceiling and which of the two terms binds. */
export const limit = (baselineMs, floorMs) => { const mult = HEADROOM * baselineMs; return { ms: Math.max(mult, floorMs), binds: mult >= floorMs ? "multiplier" : "floor" }; };

test("the ceiling is max(3 x baseline, floor) and says which term binds; the median ignores one slow sample", () => {
  assert.deepEqual(limit(200, 3000), { ms: 3000, binds: "floor" });
  assert.deepEqual(limit(2000, 3000), { ms: 6000, binds: "multiplier" });
  assert.equal(median([300, 310, 5000, 290, 305]), 305);
});

test("the real binary boots to healthz under the recorded ceilings: first boot on an empty data directory and warm restarts (wasm and extension host on)", { timeout: 600000 }, async () => {
  let binDir = null, srv = null;
  try {
    const bin = process.env.NEBULA_UI_BIN || await buildBinary(binDir = mkdtempSync(join(tmpdir(), "nebula-boot-time-bin-")));
    const first = [], warm = [];
    for (let i = 0; i < FIRST_RUNS; i++) {
      const s = await startServer({ bin, testMode: false, args: ["--wasm"], core: true, extensions: ["hello-ext"] }); // a fresh, empty data directory each time
      first.push(Math.round(s.bootMs));
      if (i > 0) await s.stop();
      else srv = s;
    }
    for (let i = 0; i < WARM_RUNS; i++) { await srv.restart({ testMode: false }); warm.push(Math.round(srv.bootMs)); }
    const m = { firstBootMs: median(first), medianMs: median(warm) };
    const load = Math.round(loadavg()[0] * 10) / 10;
    console.log(`# boot to healthz (load average ${load}): first boot ${JSON.stringify(first)} ms, median ${m.firstBootMs}; warm restarts ${JSON.stringify(warm)} ms, median ${m.medianMs}`);
    if (process.env.NEBULA_PERF_RECORD) {
      let cur = {};
      try { cur = JSON.parse(readFileSync(file, "utf8")); } catch { /* first record */ }
      const now = { ...m, firstBootSamplesMs: first, samplesMs: warm, loadAverage: load, measuredOn: new Date().toISOString().slice(0, 10) };
      const out = process.env.NEBULA_PERF_LOADED ? { ...cur, loaded: now } : { ...cur, ...now };
      out._comment = "X2 boot-time baseline (tests/perf/boot-time.test.mjs), ms from spawn to /healthz 200 on the real binary with --wasm and the core extensions in the registry. firstBootMs: median of 3 starts on a fresh empty data directory; medianMs: median of 5 warm restarts. `loaded`: the same measured while the box ran 16 busy processes (load average like the full run's 12 to 20). Ceiling of each: max(3 x baseline, floor); the floors are set from the loaded numbers, so the floor binds on this box. Re-record with NEBULA_PERF_RECORD=1 and say why in the commit.";
      writeFileSync(file, JSON.stringify(out, null, 2) + "\n");
      return;
    }
    const base = JSON.parse(readFileSync(file, "utf8"));
    for (const [what, got, baseMs, floorMs, samples] of [["first boot", m.firstBootMs, base.firstBootMs, base.firstBootFloorMs, first], ["warm boot", m.medianMs, base.medianMs, base.floorMs, warm]]) {
      const lim = limit(baseMs, floorMs);
      assert.ok(got <= lim.ms, `${what} median ${got} ms is over the ceiling ${lim.ms} ms (${lim.binds} binds; baseline ${baseMs} ms, floor ${floorMs} ms); samples ${JSON.stringify(samples)}`);
    }
  } finally {
    try { await srv?.stop(); } finally { if (binDir && basename(binDir).startsWith("nebula-boot-time-bin-") && dirname(resolve(binDir)) === resolve(tmpdir())) rmSync(binDir, { recursive: true, force: true }); }
  }
});
