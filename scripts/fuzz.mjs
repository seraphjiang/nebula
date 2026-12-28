#!/usr/bin/env node
// Short, bounded fuzz runs of the Go fuzz targets (X35.2): each target runs for FUZZ_TIME (default 10s) with a hard wall clock cap, so a
// fuzzer that does not stop cannot hang the test runner. A failing input is written by go to testdata/fuzz of the package; commit it.
// `node scripts/fuzz.mjs`        runs every target below
// `FUZZ_TIME=60s node scripts/fuzz.mjs`   a longer nightly run
import { spawnSync } from "node:child_process";

export const TARGETS = [
  { pkg: "./core/server/scheduler", name: "FuzzCronNext" },
  { pkg: "./core/server/scheduler", name: "FuzzTriggerEnvelope" },
];

const time = process.env.FUZZ_TIME || "10s";
const secs = Number(/^(\d+)s$/.exec(time)?.[1] ?? 10);
let bad = 0;
for (const t of TARGETS) {
  const r = spawnSync("go", ["test", "-run", "^$", "-fuzz", `^${t.name}$`, "-fuzztime", time, t.pkg], { stdio: "inherit", timeout: (secs + 120) * 1000 });
  if (r.status !== 0) { bad++; console.error(`fuzz ${t.name} failed (status ${r.status}, signal ${r.signal})`); }
}
process.exit(bad ? 1 : 0);
