#!/usr/bin/env node
// Test runner: runs the groups of tests/groups.json in parallel by their dependency DAG (design: docs/TEST-RUNNER.md).
//   npm test                          every group
//   npm run test:group -- go-lint ui-e2e   named groups (a shard template id means all its shards) plus what they need
//   --changed [--base REF]            only the groups the change since REF (default: merge-base with main) affects
//   --jobs N        max groups at once (default: number of cores; the load aware cpu budget applies on top)
//   --fail-fast     stop starting groups after the first red one (they are reported as not-run, and the run is red)
//   --keep-going    do not hold the slow browser stage (tier 2) back after a red cheap group (default: hold it, report it not-run)
//   --quick         only the cheap deterministic groups (`quick: true` in the manifest, about a minute): `npm run test:quick`
//   NEBULA_TEST_SERIAL=1   run the old serial chain (`npm run test:serial`) instead
//   --no-retry      disable the named-spec retry policy
//   --list [--json]                 print the group ids
//   --matrix                        JSON array of the group ids the CI matrix runs (one job each; build groups run as dependencies)
//   --check-parity [--deep]         serial chain and groups run the same test units (--deep: Playwright shards cover every spec)
//   --out DIR       report directory (default reports/test-runner)
// Exit code 0 only when every selected group passed; a red, skipped or not-run group makes it 1.
import { spawn, spawnSync, execFileSync } from "node:child_process";
import { createWriteStream, mkdirSync, mkdtempSync, rmSync, readFileSync, writeFileSync, existsSync } from "node:fs";
import { cpus, loadavg, tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { loadManifest, closure, resolveIds, selectChanged, schedule, verdict, junit, table, retryPlan, loadAwareCapacity, failingNames } from "./test-runner/lib.mjs";
import { requireEsbuild } from "./lib/esbuild-check.mjs";
import { serialUnits, groupUnits, compare, shardCompleteness } from "./test-runner/coverage.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const manifestPath = process.env.NEBULA_TEST_MANIFEST ? resolve(process.env.NEBULA_TEST_MANIFEST) : join(root, "tests/groups.json"); // the override is for tests of the runner itself

// Leave headroom for whatever else runs on the machine: at most cores - 2 groups, and the load aware cpu budget keeps 2 cores free of our own work.
const RESERVE = Math.min(2, Math.floor(cpus().length / 4));
const DEFAULT_JOBS = Math.max(2, cpus().length - RESERVE);
function parseArgs(argv) {
  const o = { ids: [], jobs: Number(process.env.NEBULA_TEST_JOBS) || DEFAULT_JOBS, quick: false, keepGoing: false, failFast: false, changed: false, base: "", list: false, json: false, parity: false, deep: false, retry: true, out: join(root, "reports/test-runner") };
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    if (a === "--") continue;
    else if (a === "--jobs") o.jobs = Number(argv[++i]);
    else if (a === "--fail-fast") o.failFast = true;
    else if (a === "--keep-going") o.keepGoing = true;
    else if (a === "--quick") o.quick = true;
    else if (a === "--changed") o.changed = true;
    else if (a === "--base") o.base = argv[++i];
    else if (a === "--list") o.list = true;
    else if (a === "--json") o.json = true;
    else if (a === "--matrix") o.matrix = true;
    else if (a === "--check-parity") o.parity = true;
    else if (a === "--deep") o.deep = true;
    else if (a === "--no-retry") o.retry = false;
    else if (a === "--out") o.out = resolve(argv[++i]);
    else if (a.startsWith("--")) { console.error("unknown option " + a); process.exit(2); }
    else o.ids.push(a);
  }
  if (!(o.jobs >= 1)) { console.error("--jobs needs a positive number"); process.exit(2); }
  return o;
}

if (process.env.NEBULA_TEST_SERIAL && process.env.NEBULA_TEST_SERIAL !== "0") {
  // the opt-out: the old chain, one step after the other (what `npm run test:serial` runs)
  const r = spawnSync("npm", ["run", process.argv.includes("--quick") ? "test:quick:serial" : "test:serial"], { cwd: root, stdio: "inherit" });
  process.exit(r.status ?? 1);
}

const doc = JSON.parse(readFileSync(manifestPath, "utf8"));
const groups = loadManifest(manifestPath);
const opts = parseArgs(process.argv.slice(2));

if (opts.matrix) {
  // one CI job per group; groups that only produce artifacts run as dependencies inside the jobs that need them, and groups with ci: "<job>" have their own job
  console.log(JSON.stringify(groups.filter((g) => !g.produces.length && !g.ci).map((g) => g.id)));
  process.exit(0);
}
if (opts.list) {
  const ids = (opts.ids.length ? closure(groups, resolveIds(groups, opts.ids)) : groups).map((g) => g.id);
  console.log(opts.json ? JSON.stringify(ids) : ids.join("\n"));
  process.exit(0);
}

if (!opts.parity) requireEsbuild(); // X25.incident-esbuild: a missing or wrong native esbuild fails here, fast and plain, not as a wall of failures in a group

if (opts.parity) {
  const serial = serialUnits(root);
  const { missing, extra, duplicated } = compare(serial, groupUnits(root, groups), groups);
  console.log(`serial chain: ${serial.size} test units; groups: ${groups.length}`);
  let bad = false;
  if (missing.length) { bad = true; console.error("NOT RUN by any group (coverage dropped):\n  " + missing.join("\n  ")); }
  if (extra.length) { bad = true; console.error("run by a group but not by the serial chain (update test:serial or the manifest):\n  " + extra.join("\n  ")); }
  if (duplicated.length) { bad = true; console.error("claimed by more than one group:\n  " + duplicated.join("\n  ")); }
  if (opts.deep) {
    for (const t of doc.groups.filter((g) => g.shards > 1)) {
      const cfg = /-c\s+(\S+)/.exec(t.command)?.[1];
      if (!cfg) continue;
      const r = shardCompleteness(root, cfg, t.shards);
      console.log(`shards of ${t.id}: ${r.total} tests, ${r.missing.length} missing, ${r.duplicated} duplicated`);
      if (r.missing.length || r.duplicated) bad = true;
    }
  }
  if (!bad) console.log("parity ok: every test unit of the serial chain runs in exactly one group");
  process.exit(bad ? 1 : 0);
}

// ---- selection
let selected = groups;
let note = "";
if (opts.ids.length) selected = closure(groups, resolveIds(groups, opts.ids));
if (opts.quick) { selected = closure(groups, groups.filter((g) => g.quick).map((g) => g.id)); note = "quick: the cheap deterministic groups only"; }
if (opts.changed) {
  const git = (...a) => execFileSync("git", a, { cwd: root, encoding: "utf8" }).split("\n").filter(Boolean);
  let base = opts.base;
  if (!base) { try { base = execFileSync("git", ["merge-base", "HEAD", "main"], { cwd: root, encoding: "utf8" }).trim(); } catch { base = "HEAD"; } }
  const changed = [...new Set([...git("diff", "--name-only", base), ...git("ls-files", "-o", "--exclude-standard")])];
  let affected = [];
  if (changed.length) {
    const r = execFileSync("go", ["run", "./cmd/nebula-affected"], { cwd: root, input: changed.join("\n"), encoding: "utf8" });
    affected = JSON.parse(r).affected;
  }
  const sel = selectChanged(groups, { changed, affected, ignore: doc.ignore ?? [] });
  const pool = opts.ids.length ? selected : groups;
  selected = closure(groups, sel.ids.filter((id) => pool.some((g) => g.id === id)));
  note = sel.all ? `--changed: ${sel.all}, running everything` : `--changed: ${changed.length} changed files, ${affected.length} affected build targets`;
  if (!selected.length) { console.log(`--changed: ${changed.length} changed files need no tests (${changed.slice(0, 5).join(", ")})`); process.exit(0); }
}

// ---- execution
mkdirSync(opts.out, { recursive: true });
const run = mkdtempSync(join(tmpdir(), "nebula-test-run-"));
mkdirSync(join(run, "bin"), { recursive: true });
const goEnv = (k) => execFileSync("go", ["env", k], { encoding: "utf8" }).trim();
// Pinned before any per-group TMPDIR change, so every group shares one Go build cache and one browser cache (both are safe for concurrent use).
const pinned = { GOCACHE: process.env.GOCACHE || goEnv("GOCACHE"), GOMODCACHE: process.env.GOMODCACHE || goEnv("GOMODCACHE") };
const sub = (s, g) => s.replaceAll("{{root}}", () => root).replaceAll("{{run}}", () => run).replaceAll("{{reports}}", () => join(opts.out, g.id)).replaceAll("{{group}}", () => g.id);
const goPkgs = (() => {
  if (!selected.some((g) => g.go)) return null;
  return groupGo();
})();
function groupGo() {
  const all = execFileSync("go", ["list", "./..."], { cwd: root, encoding: "utf8" }).trim().split("\n").map((p) => p.replace(/^nebula\.dev\/nebula/, ".") || ".");
  const named = new Set(groups.flatMap((g) => (Array.isArray(g.go) ? g.go : [])));
  return (g) => (Array.isArray(g.go) ? g.go : all.filter((p) => !named.has(p))).join(" ");
}
const byId = new Map(groups.map((g) => [g.id, g]));
const artifactEnv = (g) => {
  const env = {};
  const seen = new Set();
  const walk = (id) => { if (seen.has(id)) return; seen.add(id); const x = byId.get(id); x.produces.forEach((a) => Object.assign(env, doc.artifacts?.[a]?.env ?? {})); x.needs.forEach(walk); };
  g.needs.forEach(walk);
  return env;
};
const tails = {};
const children = new Set();
const logOf = (g) => join(opts.out, `${g.id}.log`);

function sh(command, g, env, log, timeoutMs) {
  return new Promise((res) => {
    const p = spawn("bash", ["-c", command], { cwd: root, env, detached: true, stdio: ["ignore", "pipe", "pipe"] });
    children.add(p.pid);
    p.stdout.pipe(log, { end: false });
    p.stderr.pipe(log, { end: false });
    const timer = setTimeout(() => { log.write(`\n[test-runner] timeout after ${timeoutMs / 1000}s, killing the group\n`); try { process.kill(-p.pid, "SIGKILL"); } catch { /* gone */ } }, timeoutMs);
    p.on("close", (code, sig) => { clearTimeout(timer); res({ code: code ?? 1, sig }); });
    p.on("error", () => { clearTimeout(timer); res({ code: 127 }); });
  });
}


async function exec(g) {
  const t0 = Date.now();
  mkdirSync(join(opts.out, g.id), { recursive: true });
  const tmp = join(run, "tmp", g.id);
  mkdirSync(tmp, { recursive: true });
  const env = { ...process.env, PATH: join(root, "node_modules/.bin") + ":" + process.env.PATH, ...pinned, TMPDIR: tmp, NEBULA_TEST_GROUP: g.id, NEBULA_UI_REPORT_DIR: join(opts.out, g.id), NEBULA_RUN_DIR: run, CI_GROUP_RUN: "1", NEBULA_TEST_SLOW: process.env.NEBULA_TEST_SLOW ?? "2" };
  for (const [k, v] of Object.entries(artifactEnv(g))) env[k] = sub(String(v), g);
  for (const [k, v] of Object.entries(g.env)) env[k] = sub(String(v), g);
  const cover = process.env.CI ? `-covermode=atomic -coverprofile=${join(opts.out, g.id, "coverage.out")}` : "";
  const command = sub(g.command, g).replaceAll("{{gocover}}", cover).replaceAll("{{go}}", g.go && goPkgs ? goPkgs(g) : "./...");
  const log = createWriteStream(logOf(g));
  log.write(`[test-runner] ${g.id}: ${command}\n`);
  const timeoutMs = (g.timeoutSec ?? 1500) * 1000;
  let r = await sh(command, g, env, log, timeoutMs);
  let flaky;
  if (r.code !== 0 && opts.retry) {
    const text = readFileSync(logOf(g), "utf8");
    const plan = retryPlan(g, text);
    if (plan) {
      log.write(`\n[test-runner] flake policy: retrying only ${plan.files.join(", ")}\n`);
      const again = await sh(sub(plan.command, g), g, env, log, timeoutMs);
      if (again.code === 0) { r = again; flaky = plan.files; }
    }
  }
  await new Promise((res) => log.end(res));
  const ms = Date.now() - t0;
  if (r.code !== 0) { const t = readFileSync(logOf(g), "utf8"); tails[g.id] = t.slice(-4000); }
  return { ok: r.code === 0, ms, flaky, error: r.code !== 0 ? `exit ${r.code}${r.sig ? " " + r.sig : ""}` : undefined };
}

const cores = cpus().length;
const running = new Set();
const capacity = () => loadAwareCapacity({ cores, floor: Math.max(4, Math.round(cores * 0.75)), load1: loadavg()[0], ownCpu: [...running].reduce((a, g) => a + (g.cpu ?? 1), 0), reserve: RESERVE, browserPerCores: 4 });
const t0 = Date.now();
console.log(`${selected.length} groups, jobs ${opts.jobs}, ${cores} cores, load ${loadavg()[0].toFixed(1)}${note ? ", " + note : ""}; logs in ${opts.out}`);
const onSig = () => { for (const c of children) try { process.kill(-c, "SIGKILL"); } catch { /* gone */ } process.exit(130); };
process.on("SIGINT", onSig); process.on("SIGTERM", onSig);
const results = await schedule(selected, {
  exec, jobs: opts.jobs, capacity, failFast: opts.failFast, stopTier: opts.keepGoing ? Infinity : 2,
  onEvent: (e) => {
    if (e.type === "start") { running.add(e.group); console.log(`  start  ${e.group.id} (${running.size} running, load ${loadavg()[0].toFixed(1)})`); }
    if (e.type === "end") { running.delete(e.group); console.log(`  ${e.result.status.padEnd(6)} ${e.group.id} ${(e.result.ms / 1000).toFixed(1)}s${e.result.flaky ? " (retried " + e.result.flaky.join(", ") + ")" : ""}`); }
    if (e.type === "skipped") console.log(`  skip   ${e.group.id}`);
  },
});
const wall = Date.now() - t0;
const out = table(results, selected, wall);
console.log("\n" + out);
const v = verdict(results);
for (const r of results.filter((x) => x.status === "failed")) {
  const names = failingNames(readFileSync(logOf(byId.get(r.id)), "utf8"));
  console.log(`\n--- FAILED ${r.id}: ${byId.get(r.id).title}\n${names.length ? "failing tests:\n" + names.map((n) => "  " + n).join("\n") + "\n" : ""}last lines of ${logOf(byId.get(r.id))}:\n${(tails[r.id] ?? "").split("\n").slice(-25).join("\n")}`);
}
const unrun = results.filter((x) => ["skipped", "not-run"].includes(x.status));
if (unrun.length) console.log(`\nNOT RUN (${unrun.length}, counted as red): ${unrun.map((r) => r.id + " (" + (r.reason ?? r.status) + ")").join(", ")}`);
const load = loadavg();
writeFileSync(join(opts.out, "summary.json"), JSON.stringify({ ok: v.ok, wallMs: wall, jobs: opts.jobs, cores, loadAtEnd: load, selected: selected.map((g) => g.id), results, flaky: results.filter((r) => r.flaky).map((r) => ({ id: r.id, specs: r.flaky })) }, null, 2));
writeFileSync(join(opts.out, "junit.xml"), junit(results, { tails }));
writeFileSync(join(opts.out, "summary.txt"), out + "\n");
rmSync(run, { recursive: true, force: true });
process.exit(v.ok ? 0 : 1);
