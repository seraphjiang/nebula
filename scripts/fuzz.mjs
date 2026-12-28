#!/usr/bin/env node
// Short, bounded fuzz runs of the Go fuzz targets (X35.2): each target runs for FUZZ_TIME (default 10s) with a hard wall clock cap, so a
// fuzzer that does not stop cannot hang the test runner. A failing input is written by go to testdata/fuzz of the package; commit it.
// `node scripts/fuzz.mjs`        runs every target below
// `FUZZ_TIME=60s node scripts/fuzz.mjs`   a longer nightly run
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { resolve } from "node:path";

export const TARGETS = [
  { pkg: "./core/server/scheduler", name: "FuzzCronNext" },
  { pkg: "./core/server/scheduler", name: "FuzzTriggerEnvelope" },
];

/** Seconds of a FUZZ_TIME value: a Go duration made of h, m and s parts ("90s", "10m", "1h30m"). null when it is not one (an iteration count
 *  such as "5000x" or garbage); the caller refuses that rather than guess a cap. */
export function fuzzSeconds(time) {
  if (!/^(\d+(\.\d+)?[hms])+$/.test(time)) return null;
  let total = 0;
  for (const m of time.matchAll(/(\d+(?:\.\d+)?)([hms])/g)) total += Number(m[1]) * { h: 3600, m: 60, s: 1 }[m[2]];
  return Math.ceil(total);
}

export const MAX_SECONDS = 24 * 3600; // a single target never runs longer than a day, whatever FUZZ_TIME says
/** Wall clock cap in ms for one target: the fuzz time plus 120 s of build and shutdown. */
export const capMs = (secs) => (Math.min(secs, MAX_SECONDS) + 120) * 1000;

function main() {
  const time = process.env.FUZZ_TIME || "10s";
  const secs = fuzzSeconds(time);
  if (secs === null || secs <= 0 || secs > MAX_SECONDS) {
    console.error(`FUZZ_TIME=${time}: use a duration such as 30s, 10m or 1h (at most 24h)`);
    process.exit(2);
  }
  let bad = 0;
  for (const t of TARGETS) {
    const r = spawnSync("go", ["test", "-run", "^$", "-fuzz", `^${t.name}$`, "-fuzztime", time, t.pkg], { stdio: "inherit", timeout: capMs(secs) });
    if (r.status !== 0) { bad++; console.error(`fuzz ${t.name} failed (status ${r.status}, signal ${r.signal})`); }
  }
  process.exit(bad ? 1 : 0);
}

// run only when executed directly, not when imported (the tests import TARGETS and fuzzSeconds)
if (process.argv[1] && fileURLToPath(import.meta.url) === resolve(process.argv[1])) main();
