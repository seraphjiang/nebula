// Test inventory: how many tests each layer has, how to run it, and which ones need the dev data stack.
// Run: npm run test:inventory            (counts: Go and node tests by static scan, Playwright by `--list`, contract by running it)
//      npm run test:inventory -- --json  (machine readable)
// Static scans count declared test functions; a test that loops over cases counts once, so the node numbers are a floor.
// Playwright is exact (its own listing). "gated" tests are listed but skipped unless an environment variable is set.
import { readFileSync, readdirSync, statSync, existsSync } from "node:fs";
import { spawnSync } from "node:child_process";
import { join, dirname, relative } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const json = process.argv.includes("--json");
const read = (f) => readFileSync(join(root, f), "utf8");
const pkg = JSON.parse(read("package.json"));

function* walk(dir, skip = /(^|\/)(node_modules|dist|\.git|reports|\.claude)(\/|$)/) {
  for (const n of readdirSync(join(root, dir))) {
    const p = join(dir, n);
    if (skip.test(p)) continue;
    if (statSync(join(root, p)).isDirectory()) yield* walk(p, skip);
    else yield p;
  }
}

// ---- Go ----
export function goCounts() {
  const files = [...walk(".")].filter((f) => f.endsWith("_test.go"));
  const c = { files: files.length, tests: 0, benchmarks: 0, fuzz: 0, gated: 0, packages: new Set() };
  for (const f of files) {
    const t = read(f);
    const tests = (t.match(/^func Test\w*\(/gm) || []).length;
    c.tests += tests;
    c.benchmarks += (t.match(/^func Benchmark\w*\(/gm) || []).length;
    c.fuzz += (t.match(/^func Fuzz\w*\(/gm) || []).length;
    if (/NEBULA_DEVDATA/.test(t)) c.gated += tests;
    c.packages.add(dirname(f));
  }
  return { ...c, packages: c.packages.size };
}

// ---- node tests (static) ----
const DECL = /^\s*(?:test|it)(?:\.(?:skip|only|todo|fail|serial))?\s*\(/gm;
export const declared = (f) => (read(f).match(DECL) || []).length;
const filesOf = (script) => (pkg.scripts[script] || "").split(/\s+/).filter((a) => /\.(mjs|js)$/.test(a) && existsSync(join(root, a)));
const sum = (files) => files.reduce((a, f) => a + declared(f), 0);

export function nodeCounts() {
  const unitFiles = filesOf("test:unit");
  const e2eFiles = filesOf("test:e2e");
  const vanillaNode = filesOf("test:vanilla");
  const viewFiles = [...walk("tests/views")].filter((f) => /\.(spec|test)\.(ts|tsx|mjs)$/.test(f));
  const uiKitFiles = [...walk("packages/ui/test")].filter((f) => /\.spec\.(ts|tsx)$/.test(f));
  const extFiles = [...walk("tests/ext")].filter((f) => f.endsWith(".test.mjs"));
  const contract = spawnSync("node", ["tests/contract/check.mjs"], { cwd: root, encoding: "utf8" });
  const contractChecks = (contract.stdout.match(/^(PASS|FAIL)\s/gm) || []).length;
  const browserExt = extFiles.filter((f) => e2eFiles.includes(f));
  return {
    contract: { tests: contractChecks, files: 1, exact: true },
    unit: { tests: sum(unitFiles), files: unitFiles.length },
    uiKit: { tests: sum(uiKitFiles), files: uiKitFiles.length },
    views: { tests: sum(viewFiles), files: viewFiles.length },
    e2e: { tests: sum(e2eFiles), files: e2eFiles.length },
    ext: { tests: sum(extFiles), files: extFiles.length, ofWhichBrowser: sum(browserExt) },
    vanillaNode: { tests: sum(vanillaNode), files: vanillaNode.length },
  };
}

// ---- Playwright (exact, from its own listing; the global setup does not run for --list) ----
export function playwrightCounts(config) {
  const run = (env) => spawnSync("npx", ["playwright", "test", "-c", config, "--list", "--reporter=json"], { cwd: root, encoding: "utf8", env: { ...process.env, ...env }, maxBuffer: 1 << 26 });
  const r = run({});
  let j;
  try { j = JSON.parse(r.stdout); } catch { return { error: (r.stderr || r.stdout).slice(0, 300) }; }
  const out = { total: 0, files: new Set(), gatedDevdata: 0, skippedOther: 0, remote: 0, reasons: {} };
  const walkSuite = (s) => {
    for (const x of s.suites ?? []) walkSuite(x);
    for (const sp of s.specs ?? []) {
      out.total++;
      out.files.add(sp.file);
      if (/@remote/.test(sp.title) || /@remote/.test(s.title || "")) out.remote++;
      const t = sp.tests?.[0];
      if (t?.expectedStatus === "skipped") {
        const why = (t.annotations || []).find((a) => a.type === "skip")?.description || "skipped";
        if (/NEBULA_DEVDATA/.test(why)) out.gatedDevdata++; else { out.skippedOther++; out.reasons[why] = (out.reasons[why] || 0) + 1; }
      }
    }
  };
  for (const s of j.suites ?? []) walkSuite(s);
  return { ...out, files: out.files.size, runnable: out.total - out.gatedDevdata - out.skippedOther };
}

export function inventory() {
  const go = goCounts(), node = nodeCounts();
  const ui = playwrightCounts("tests/harness/playwright.config.mjs");
  const vanilla = playwrightCounts("tests/vanilla/playwright.config.mjs");
  return { go, node, playwright: { ui, vanilla } };
}

function print(inv) {
  const { go, node, playwright: pw } = inv;
  const row = (layer, n, cmd, note = "") => console.log(`${layer.padEnd(34)} ${String(n).padStart(5)}  ${cmd.padEnd(34)} ${note}`);
  console.log("Nebula test inventory\n");
  console.log(`${"layer".padEnd(34)} ${"tests".padStart(5)}  ${"command".padEnd(34)} notes`);
  row("Go tests", go.tests, "npm run test:go", `${go.files} files in ${go.packages} packages, ${go.gated} need the dev stack (NEBULA_DEVDATA=1)`);
  row("Go benchmarks", go.benchmarks, "npm run bench", `${go.fuzz} fuzz targets`);
  row("Contract checks", node.contract.tests, "npm run test:contract", "OpenAPI, manifests, SDK types (exact)");
  row("Node unit (sdk, perf, ci, ext logic)", node.unit.tests, "npm run test:unit", `${node.unit.files} files`);
  row("UI kit (@nebula/ui)", node.uiKit.tests, "npm run test:ui", `${node.uiKit.files} files`);
  row("Shell views (happy-dom)", node.views.tests, "npm run test:views", `${node.views.files} files`);
  row("Node e2e (real binary, Chromium)", node.e2e.tests, "npm run test:e2e", `${node.e2e.files} files, includes ${node.ext.ofWhichBrowser} extension kit and conformance tests`);
  if (pw.ui.error) console.log("Playwright UI: " + pw.ui.error);
  else {
    row("Playwright UI harness, runnable", pw.ui.runnable, "npm run test:ui:e2e", `${pw.ui.files} files, ${pw.ui.remote} also run on a remote target (--grep @remote)`);
    row("  gated by NEBULA_DEVDATA=1", pw.ui.gatedDevdata, "NEBULA_DEVDATA=1 npm run test:ui:e2e", "needs the dev stack (OpenSearch, ClickHouse)");
    if (pw.ui.skippedOther) row("  skipped for other reasons", pw.ui.skippedOther, "", Object.keys(pw.ui.reasons).join("; "));
  }
  if (pw.vanilla.error) console.log("Playwright vanilla: " + pw.vanilla.error);
  else row("Vanilla suite (Playwright + guard)", pw.vanilla.total + node.vanillaNode.tests, "npm run test:vanilla", `no extensions, ${pw.vanilla.total} browser/API + ${node.vanillaNode.tests} guard`);
  const total = go.tests + node.contract.tests + node.unit.tests + node.uiKit.tests + node.views.tests + node.e2e.tests + (pw.ui.total ?? 0) + (pw.vanilla.total ?? 0) + node.vanillaNode.tests;
  console.log(`\nTotal ${total} tests (${go.benchmarks} Go benchmarks extra). Node counts are declared tests: a looped test counts once.`);
  console.log(`Need the dev stack (npm run devdata:up): ${go.gated} Go + ${pw.ui.gatedDevdata ?? "?"} Playwright; CI runs the Go ones in the datastack job.`);
  console.log("Extension tests: npm run ext:test -- extensions/<dir>, or nebula ext test <dir> (packages/testkit).");
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const inv = inventory();
  if (json) console.log(JSON.stringify(inv, null, 2)); else print(inv);
}
