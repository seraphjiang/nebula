// Size report: what the homepage costs and what every bundle weighs, for every build and iteration (docs/PERF.md, "Size tracking").
//   npm run size                      measure the current build, print Markdown, check the homepage budget against the history
//   npm run size -- --build           run the builds first (shell, extensions, ui kit)
//   npm run size -- --browser         add browser metrics (headless Chromium: ready time, requests, transfer, long tasks)
//   npm run size -- --record          append one line to docs/perf/size-history.jsonl and regenerate docs/perf/SIZE.md
//   npm run size -- --trend           only regenerate docs/perf/SIZE.md from the history
//   npm run size -- --json [--out F]  machine readable report (--no-check: report the regression check but never fail on it)
// Gate: the homepage critical path gzip may grow at most 10% versus the last recorded value, unless NEBULA_SIZE_ALLOW_GROWTH=1.
import { execFileSync, spawn, spawnSync } from "node:child_process";
import { appendFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync, readdirSync } from "node:fs";
import { get as httpGet } from "node:http";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { checkRegression, closure, flattenReport, listFiles, measureBuffer, measureFile, parseHistory, reportMarkdown, sumSizes, trendMarkdown } from "./size-lib.mjs";

export const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
export const HISTORY = join(root, "docs/perf/size-history.jsonl");
export const TREND = join(root, "docs/perf/SIZE.md");

const table = (dir, files) => {
  const rows = files.map((file) => ({ file, ...measureFile(join(dir, file)) }));
  return { files: rows, total: sumSizes(rows) };
};

/** Static view of the shell: which files the homepage and the sign-in page need, and what every file weighs. */
export function measureShell(rootDir = root, shellDir) {
  const dir = shellDir ?? join(rootDir, "dist/shell");
  if (!existsSync(join(dir, "app.js"))) throw new Error("dist/shell is missing: run `npm run build:shell` (or `npm run size -- --build`)");
  const entry = ["index.html", "shell.css", "boot.js"];
  const kit = existsSync(join(dir, "kit.json")) ? JSON.parse(readFileSync(join(dir, "kit.json"), "utf8")) : undefined; // preact and the UI kit: shared with every extension (X23)
  // sdk.js is supplied through the import map to the app and every extension: it is on the path of both.
  return {
    home: table(dir, [...entry, "sdk.js", ...closure(dir, "app.js", kit)]),
    login: table(dir, [...entry, ...closure(dir, "login.js", kit)]),
    shell: table(dir, listFiles(dir)),
  };
}

export function measureExtensions(rootDir = root) {
  const out = {};
  for (const id of readdirSync(join(rootDir, "extensions")).sort()) {
    const web = join(rootDir, "extensions", id, "web");
    const files = ["index.js", "index.css"].filter((f) => existsSync(join(web, f)));
    if (!files.length) continue;
    out[id] = table(web, files);
  }
  if (!Object.keys(out).length) throw new Error("no extension bundles found: run `npm run build:ext` (or `npm run size -- --build`)");
  return out;
}

export function measureUI(rootDir = root) {
  const dir = join(rootDir, "packages/ui/dist");
  const files = ["index.js", "ui.css"].filter((f) => existsSync(join(dir, f)));
  return files.length ? table(dir, files) : undefined; // optional: only after `npm run ui:build`
}

/** Builds the server (stripped) into a scratch dir and returns { path, bytes, gzip, cleanup }. */
export function buildGo(rootDir = root) {
  const dir = mkdtempSync(join(tmpdir(), "nebula-size-"));
  const bin = join(dir, "nebula");
  const r = spawnSync("go", ["build", "-trimpath", "-buildvcs=false", "-ldflags", "-s -w", "-o", bin, "./cmd/nebula"], { cwd: rootDir, env: { ...process.env, CGO_ENABLED: "0" }, encoding: "utf8" });
  if (r.status !== 0) { rmSync(dir, { recursive: true, force: true }); throw new Error("go build failed: " + (r.stderr || r.stdout).split("\n")[0]); }
  const m = measureFile(bin);
  return { path: bin, bytes: m.raw, gzip: m.gzip, cleanup: () => rmSync(dir, { recursive: true, force: true }) };
}

const freePort = () => new Promise((res, rej) => { const s = createServer(); s.listen(0, "127.0.0.1", () => { const p = s.address().port; s.close(() => res(p)); }); s.on("error", rej); });

/** Bytes on the wire (response bodies as sent, Content-Length) for the files the homepage requested, per Accept-Encoding the client offers. */
export async function measureWire(base, urls) {
  const out = { identity: 0, gzip: 0, br: 0, encodings: {} };
  const get = (u, ae) => new Promise((res, rej) => {
    httpGet(base + u, { headers: { "Accept-Encoding": ae, Accept: u === "/" ? "text/html" : "*/*" } }, (r) => { // raw socket bytes: no decoding here
      let n = 0; r.on("data", (c) => { n += c.length; }); r.on("end", () => res({ n, enc: r.headers["content-encoding"] ?? "none" })); r.on("error", rej);
    }).on("error", rej);
  });
  for (const u of urls.filter((u) => u === "/" || u.startsWith("/_shell/"))) {
    for (const [k, ae] of [["identity", "identity"], ["gzip", "gzip"], ["br", "br, gzip"]]) {
      const { n, enc } = await get(u, ae);
      out[k] += n;
      if (k === "br") out.encodings[enc] = (out.encodings[enc] ?? 0) + 1;
    }
  }
  return out;
}

/** Starts the binary on an ephemeral loopback port with an in-memory store, runs home-metrics.mjs, stops only its own process. */
export async function measureBrowser(bin, runs = 5, rootDir = root) {
  const port = await freePort(), home = mkdtempSync(join(tmpdir(), "nebula-size-home-"));
  const srv = spawn(bin, ["serve", "--dev", "--dev-local-only", "--addr", `127.0.0.1:${port}`, "--home", home], { stdio: "ignore" });
  try {
    const base = `http://127.0.0.1:${port}`;
    for (let i = 0; ; i++) {
      try { if ((await fetch(base + "/healthz")).ok) break; } catch { /* not up yet */ }
      if (i > 400) return { skipped: "server did not become healthy" };
      await new Promise((r) => setTimeout(r, 25));
    }
    const r = spawnSync("node", [join(rootDir, "tests/perf/home-metrics.mjs"), base + "/#token=dev-user", String(runs)], { cwd: rootDir, encoding: "utf8", timeout: 120000 });
    if (r.status !== 0) return { skipped: "home-metrics.mjs: " + (r.stderr || "failed").trim().split("\n")[0] };
    let m;
    try { m = JSON.parse(r.stdout.trim().split("\n").pop()); } catch { return { skipped: "home-metrics.mjs printed no JSON" }; }
    if (m.requested) m.wire = await measureWire(base, m.requested);
    return m;
  } finally {
    srv.kill("SIGTERM");
    rmSync(home, { recursive: true, force: true });
  }
}

const git = (...a) => gitIn(root, ...a);
const gitIn = (cwd, ...a) => { try { return execFileSync("git", a, { cwd, encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] }).trim(); } catch { return ""; } };

export function readHistory() {
  return existsSync(HISTORY) ? parseHistory(readFileSync(HISTORY, "utf8")) : [];
}

export function writeTrend(history = readHistory()) {
  mkdirSync(dirname(TREND), { recursive: true });
  writeFileSync(TREND, trendMarkdown(history));
}

/** Appends one entry. A repeated record of the same commit with identical numbers is not added twice. */
export function record(report, { sha = git("rev-parse", "--short", "HEAD"), subject = git("log", "-1", "--format=%s"), ts = new Date().toISOString() } = {}) {
  const history = readHistory();
  const metrics = flattenReport(report);
  const last = history.at(-1);
  if (last && last.sha === sha && JSON.stringify(last.metrics) === JSON.stringify(metrics)) return { added: false, entry: last };
  const entry = { v: 1, sha, subject: subject.slice(0, 120), ts, metrics };
  mkdirSync(dirname(HISTORY), { recursive: true });
  appendFileSync(HISTORY, JSON.stringify(entry) + "\n");
  writeTrend([...history, entry]);
  return { added: true, entry };
}

/** Runs the builds (optional) and measures one checkout. `go` adds the stripped binary. Returns { report, goBin } (caller cleans goBin). */
export function buildAll(rootDir) {
  for (const a of [["run", "build:shell"], ["run", "build:ext"], ["run", "ui:build"]]) {
    const r = spawnSync("npm", a, { cwd: rootDir, encoding: "utf8" });
    if (r.status !== 0 && a[1] !== "ui:build") throw new Error(`npm ${a.join(" ")} failed: ${(r.stderr || r.stdout).trim().split("\n").slice(-1)[0]}`); // the ui kit build is optional in old commits
  }
}

export function measureCheckout(rootDir, { build = false, withGo = true } = {}) {
  if (build) buildAll(rootDir);
  const report = { sha: gitIn(rootDir, "rev-parse", "--short", "HEAD"), ...measureShell(rootDir), extensions: measureExtensions(rootDir), ui: measureUI(rootDir) };
  let go;
  if (withGo) { go = buildGo(rootDir); report.go = { bytes: go.bytes, gzip: go.gzip }; }
  return { report, go };
}

async function main() {
  const argv = process.argv.slice(2);
  const flag = (n) => argv.includes("--" + n);
  const val = (n, d) => { const i = argv.indexOf("--" + n); return i >= 0 ? argv[i + 1] : d; };
  if (flag("trend")) { writeTrend(); console.error("wrote " + TREND); return; }
  let report, go;
  try { ({ report, go } = measureCheckout(root, { build: flag("build"), withGo: !flag("no-go") })); }
  catch (e) { // a missing Go toolchain must not hide the bundle numbers
    if (!/go build failed/.test(e.message)) throw e;
    console.error("size: Go binary skipped: " + e.message);
    ({ report } = measureCheckout(root, { withGo: false }));
  }
  try {
    if (flag("browser") && go) {
      report.browser = await measureBrowser(go.path, Number(val("browser-runs", 5)));
      if (report.browser.requested) {
        // the files Chromium really fetched (document, css, scripts, lazy chunks), weighed from the build output
        const names = [...new Set(report.browser.requested.map((u) => (u === "/" ? "index.html" : u.startsWith("/_shell/") ? u.slice(8) : null)).filter((n) => n && existsSync(join(root, "dist/shell", n))))].sort();
        report.homeLoaded = table(join(root, "dist/shell"), names);
      }
    }
    else if (flag("browser")) report.browser = { skipped: "needs the Go binary (drop --no-go)" };
  } finally { go?.cleanup(); }
  const flat = flattenReport(report);
  const chk = checkRegression(flat, readHistory(), { allow: process.env.NEBULA_SIZE_ALLOW_GROWTH === "1" });
  if (flag("json")) {
    const j = JSON.stringify({ ...report, metrics: flat, check: chk }, null, 2) + "\n";
    if (val("out")) writeFileSync(resolve(val("out")), j); else process.stdout.write(j);
  } else process.stdout.write(reportMarkdown(report) + "\n");
  if (flag("record")) {
    const r = record(report);
    console.error(r.added ? `size: recorded ${r.entry.sha} in docs/perf/size-history.jsonl and refreshed docs/perf/SIZE.md` : "size: same commit and same numbers as the last entry, nothing added");
  }
  console.error("size: " + chk.note);
  if (!chk.ok && !flag("no-check")) process.exit(1);
}

if (process.argv[1] === fileURLToPath(import.meta.url)) main().catch((e) => { console.error("size: " + (e.message ?? e)); process.exit(1); });
