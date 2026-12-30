// X2: build-time ratchet (informational, generous). The shell build (esbuild into a scratch directory) and the Go build of cmd/nebula (-ldflags "-s -w", into a
// scratch directory, with the normal build cache) are timed, the median of 3; each may take at most 2 times its recorded baseline (tests/perf/build-baseline.json),
// and never less than a floor of 10 s (shell) or 60 s (Go), so a loaded full run or a cold cache on a slow runner does not fail it, while a build that became
// several times slower does. The COLD Go build (a fresh GOCACHE, the number that matters on CI) takes 25 s on the 16 vCPU box and is not run here: record it with
// NEBULA_PERF_RECORD=1 NEBULA_PERF_COLD=1 node --test tests/perf/build-time.test.mjs. All output goes to a directory this test made, which is the only thing removed.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, writeFileSync, mkdtempSync, rmSync, existsSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, dirname, basename, resolve } from "node:path";
import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { buildShell, root } from "../../scripts/build.mjs";

const file = join(dirname(fileURLToPath(import.meta.url)), "build-baseline.json");
const RUNS = 3, FACTOR = 2, FLOOR = { shellMs: 10000, goMs: 60000 };
export const median = (xs) => { const s = [...xs].sort((a, b) => a - b); return s[(s.length - 1) >> 1]; };
export const ceiling = (baseMs, floorMs) => Math.max(FACTOR * baseMs, floorMs);
const time = async (f) => { const t = performance.now(); await f(); return Math.round(performance.now() - t); };

test("the ceiling is 2 times the baseline and never below its floor", () => {
  assert.equal(ceiling(130, FLOOR.shellMs), 10000);
  assert.equal(ceiling(40000, FLOOR.goMs), 80000);
  assert.equal(median([1100, 1200, 90000]), 1200);
});

test("the shell build and the Go build stay within 2x of the recorded baseline", { timeout: 600000 }, async () => {
  const own = mkdtempSync(join(tmpdir(), "nebula-build-time-"));
  try {
    const shell = [], go = [];
    for (let i = 0; i < RUNS; i++) shell.push(await time(() => buildShell(root, { out: join(own, "shell" + i) })));
    for (let i = 0; i < RUNS; i++) go.push(await time(() => execFileSync("go", ["build", "-ldflags", "-s -w", "-o", join(own, "nebula" + i), "./cmd/nebula"], { cwd: root, stdio: "ignore" })));
    const m = { shellMs: median(shell), goMs: median(go) };
    console.log(`# build time: shell ${JSON.stringify(shell)} ms (median ${m.shellMs}), go ${JSON.stringify(go)} ms (median ${m.goMs})`);
    if (process.env.NEBULA_PERF_RECORD) {
      let goColdMs = existsSync(file) ? JSON.parse(readFileSync(file, "utf8")).goColdMs : undefined;
      if (process.env.NEBULA_PERF_COLD) { // a fresh build cache inside the directory this test made
        goColdMs = await time(() => execFileSync("go", ["build", "-ldflags", "-s -w", "-o", join(own, "cold"), "./cmd/nebula"], { cwd: root, stdio: "ignore", env: { ...process.env, GOCACHE: join(own, "gocache") } }));
      }
      writeFileSync(file, JSON.stringify({ _comment: "X2 build-time baseline (tests/perf/build-time.test.mjs), milliseconds, the median of 3 on the 16 vCPU box. shellMs: buildShell into a scratch dir (esbuild). goMs: go build -ldflags '-s -w' ./cmd/nebula with a warm cache. goColdMs: the same with a fresh GOCACHE (recorded by hand, not run by the test). Ceiling: max(2 x baseline, 10 s shell / 60 s go). Re-record with NEBULA_PERF_RECORD=1 and say why in the commit.", ...m, goColdMs, handTimedMs: { "npm run build:ext": 2090, "npm run ui:build": 2420 }, measuredOn: new Date().toISOString().slice(0, 10), factor: FACTOR, floorMs: FLOOR }, null, 2) + "\n");
      return;
    }
    const base = JSON.parse(readFileSync(file, "utf8"));
    for (const k of ["shellMs", "goMs"]) assert.ok(m[k] <= ceiling(base[k], FLOOR[k]), `${k}: median ${m[k]} ms is over the ceiling ${ceiling(base[k], FLOOR[k])} ms (baseline ${base[k]} ms x ${FACTOR})`);
  } finally {
    if (basename(own).startsWith("nebula-build-time-") && dirname(resolve(own)) === resolve(tmpdir())) rmSync(own, { recursive: true, force: true }); // `own` is the mkdtemp result above
  }
});
