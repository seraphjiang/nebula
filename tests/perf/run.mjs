// One command for the whole performance suite: Go benchmarks + load driver + shell metrics + dev rebuild latency,
// merged into one JSON file, then (optionally) checked against the budgets.
//   node tests/perf/run.mjs [--smoke] [--out perf-results.json] [--no-rebuild] [--baseline FILE] [--no-compare]
// Smoke is the default shape CI uses (about 40 s). `--full` uses longer benchmark and load times for steadier numbers.
import { execFileSync, spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { parseGoBench } from "./lib.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const argv = process.argv.slice(2);
const flag = (n) => argv.includes("--" + n);
const val = (n, d) => { const i = argv.indexOf("--" + n); return i >= 0 ? argv[i + 1] : d; };
const full = flag("full");
const out = resolve(val("out", "perf-results.json"));

const log = (m) => console.error("[perf] " + m);
const tmp = mkdtempSync(join(tmpdir(), "nebula-perf-"));
try {
  log("go benchmarks");
  const benchtime = full ? "1s" : "200ms";
  const count = full ? "3" : "1";
  const b = spawnSync("go", ["test", "-run", "^$", "-bench", ".", "-benchmem", "-benchtime", benchtime, "-count", count, "./core/..."], { cwd: root, encoding: "utf8", maxBuffer: 64 << 20 });
  if (b.status !== 0) { console.error(b.stdout, b.stderr); process.exit(1); }
  const bench = parseGoBench(b.stdout);
  if (Object.keys(bench).length === 0) { console.error("no benchmarks parsed"); process.exit(1); }

  const driverOut = join(tmp, "driver.json");
  const suites = flag("no-rebuild") ? "load,shell" : "load,shell,rebuild";
  const dargs = ["run", "./cmd/nebula-bench", "-suites", suites, "-out", driverOut];
  if (full) dargs.push("-clients", "32", "-duration", "8s", "-boot-runs", "10"); else dargs.push("-smoke");
  execFileSync("go", dargs, { cwd: root, stdio: ["ignore", "inherit", "inherit"] });
  const driver = JSON.parse(readFileSync(driverOut, "utf8"));
  const results = { ...driver, bench, mode: full ? "full" : "smoke" };
  writeFileSync(out, JSON.stringify(results, null, 2) + "\n");
  log("wrote " + out);
} finally {
  rmSync(tmp, { recursive: true, force: true });
}

if (!flag("no-compare")) {
  const cargs = [join(root, "tests/perf/compare.mjs"), "--results", out];
  const baseline = val("baseline");
  if (baseline) cargs.push("--baseline", baseline);
  const c = spawnSync("node", cargs, { stdio: "inherit" });
  process.exit(c.status ?? 1);
}
