// X2: build-time ratchet (informational, generous). Runs in e2e-dev, not in a quick group (three shell and three Go builds cost about 8 s). The shell build (esbuild into a scratch directory) and the Go build of cmd/nebula (-ldflags "-s -w", into a
// scratch directory, with the normal build cache) are timed, the median of 3; each may take at most 2 times its recorded baseline (tests/perf/build-baseline.json),
// and never less than a floor (floorMs in the file, set from the numbers measured under load), so a loaded full run does not fail it, while a build that became
// several times slower does. On this box the floor binds; the failure message says which term did. The COLD Go build (a fresh GOCACHE, the number that matters on CI) takes 25 s on the 16 vCPU box and is not run here: record it with
// NEBULA_PERF_RECORD=1 NEBULA_PERF_COLD=1 node --test tests/perf/build-time.test.mjs. All output goes to a directory this test made, which is the only thing removed.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, writeFileSync, mkdtempSync, rmSync, existsSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, dirname, basename, resolve } from "node:path";
import { execFileSync } from "node:child_process";
import { loadavg } from "node:os";
import { fileURLToPath } from "node:url";
import { buildShell, root } from "../../scripts/build.mjs";

const file = join(dirname(fileURLToPath(import.meta.url)), "build-baseline.json");
const RUNS = 3, FACTOR = 2;
export const median = (xs) => { const s = [...xs].sort((a, b) => a - b); return s[(s.length - 1) >> 1]; };
/** The ceiling and which of the two terms binds. */
export const ceiling = (baseMs, floorMs) => { const mult = FACTOR * baseMs; return { ms: Math.max(mult, floorMs), binds: mult >= floorMs ? "multiplier" : "floor" }; };
/** Run a Go build; a failure shows the tail of its stderr (a compile error), not just an exit code. */
const goBuild = (out, env = process.env) => {
  try { execFileSync("go", ["build", "-ldflags", "-s -w", "-o", out, "./cmd/nebula"], { cwd: root, stdio: ["ignore", "ignore", "pipe"], env }); } catch (e) { throw new Error("go build failed: " + String(e.stderr ?? e.message).slice(-1500)); }
};
const time = async (f) => { const t = performance.now(); await f(); return Math.round(performance.now() - t); };

test("the ceiling is max(2 x baseline, floor) and says which term binds", () => {
  assert.deepEqual(ceiling(130, 1500), { ms: 1500, binds: "floor" });
  assert.deepEqual(ceiling(40000, 60000), { ms: 80000, binds: "multiplier" });
  assert.equal(median([1100, 1200, 90000]), 1200);
});

test("the shell build and the Go build stay under the recorded ceilings (max of 2 x baseline and the floor)", { timeout: 600000 }, async () => {
  const own = mkdtempSync(join(tmpdir(), "nebula-build-time-"));
  try {
    const shell = [], go = [];
    for (let i = 0; i < RUNS; i++) shell.push(await time(() => buildShell(root, { out: join(own, "shell" + i) })));
    for (let i = 0; i < RUNS; i++) go.push(await time(() => goBuild(join(own, "nebula" + i))));
    const m = { shellMs: median(shell), goMs: median(go) };
    console.log(`# build time: shell ${JSON.stringify(shell)} ms (median ${m.shellMs}), go ${JSON.stringify(go)} ms (median ${m.goMs})`);
    const load = Math.round(loadavg()[0] * 10) / 10;
    if (process.env.NEBULA_PERF_RECORD) {
      let cur = {};
      try { cur = JSON.parse(readFileSync(file, "utf8")); } catch { /* first record */ }
      let goColdMs = cur.goColdMs;
      if (process.env.NEBULA_PERF_COLD) goColdMs = await time(() => goBuild(join(own, "cold"), { ...process.env, GOCACHE: join(own, "gocache") })); // a fresh build cache inside the directory this test made
      const now = { ...m, shellSamplesMs: shell, goSamplesMs: go, loadAverage: load, measuredOn: new Date().toISOString().slice(0, 10) };
      const out = process.env.NEBULA_PERF_LOADED ? { ...cur, loaded: now } : { ...cur, ...now, goColdMs };
      out._comment = "X2 build-time baseline (tests/perf/build-time.test.mjs), milliseconds, the median of 3. shellMs: buildShell into a scratch dir (esbuild). goMs: go build -ldflags '-s -w' ./cmd/nebula with a warm cache. goColdMs: the same with a fresh GOCACHE (recorded by hand, not run by the test). `loaded`: the same measured while the box ran 24 busy processes (load average like the full run's 12 to 20). Ceiling of each: max(2 x baseline, floorMs); the floors are set from the loaded numbers (about 3 x the loaded median), so the floor binds on this box. Re-record with NEBULA_PERF_RECORD=1 and say why in the commit.";
      out.factor = FACTOR;
      writeFileSync(file, JSON.stringify(out, null, 2) + "\n");
      return;
    }
    const base = JSON.parse(readFileSync(file, "utf8"));
    for (const k of ["shellMs", "goMs"]) {
      const lim = ceiling(base[k], base.floorMs[k]);
      assert.ok(m[k] <= lim.ms, `${k}: median ${m[k]} ms is over the ceiling ${lim.ms} ms (${lim.binds} binds; baseline ${base[k]} ms x ${FACTOR}, floor ${base.floorMs[k]} ms; load average ${load})`);
    }
  } finally {
    if (basename(own).startsWith("nebula-build-time-") && dirname(resolve(own)) === resolve(tmpdir())) rmSync(own, { recursive: true, force: true }); // `own` is the mkdtemp result above
  }
});
