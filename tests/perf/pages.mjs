// Page load time of every page of the shell (X38.4), in headless Chromium against the real binary with every first-party
// extension installed (core extensions, viz packs, help, sample data with the dashboard templates, dashboards, explorers...).
//   node tests/perf/pages.mjs [--runs N] [--out FILE] [--widths 1440,390] [--url URL --token T]   (default: starts its own server)
// For each route and viewport width (light theme) it measures, cold (fresh browser context, empty HTTP cache) and warm (the
// same context, second visit, HTTP cache primed), the median over N runs of:
//   readyMs    navigation start until the shell sets <html data-ready> (the app is interactive and its boot data is loaded)
//   settledMs  navigation start until the last response of the page finished (data of the page has arrived), network idle
//   lcpMs      largest contentful paint
//   bytes      bytes transferred over the network (document, scripts, styles, fetches; 0 for cache hits)
//   requests   requests made
// Prints {"skipped": reason} and exits 0 when Playwright or Chromium is missing, like shell-boot.mjs.
import { existsSync, readdirSync, readFileSync, writeFileSync, mkdtempSync, rmSync } from "node:fs";
import { homedir, tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const argv = process.argv.slice(2);
const val = (n, d) => { const i = argv.indexOf("--" + n); return i >= 0 ? argv[i + 1] : d; };
const runs = Number(val("runs", 3));
const widths = val("widths", "1440,390").split(",").map(Number);
const outFile = val("out");
const emit = (o) => { const s = JSON.stringify(o, null, 2) + "\n"; if (outFile) writeFileSync(outFile, s); else process.stdout.write(s); };

let chromium;
try { ({ chromium } = await import("playwright-core")); } catch { emit({ skipped: "playwright-core is not installed" }); process.exit(0); }
const cache = process.env.PLAYWRIGHT_BROWSERS_PATH ?? join(homedir(), ".cache/ms-playwright");
const dirs = existsSync(cache) ? readdirSync(cache).filter((d) => d.startsWith("chromium-")).sort() : [];
const exe = dirs.length ? join(cache, dirs.at(-1), "chrome-linux64/chrome") : undefined;
if (!exe || !existsSync(exe)) { emit({ skipped: "no Chromium found (npx playwright install chromium)" }); process.exit(0); }

const median = (xs) => { const v = xs.filter((x) => x != null).sort((a, b) => a - b); if (!v.length) return null; const m = v.length >> 1; return v.length % 2 ? v[m] : (v[m - 1] + v[m]) / 2; };
const r1 = (n) => (n == null ? null : Math.round(n * 10) / 10);
const log = (m) => console.error("[pages] " + m);

// ---- the server: every first-party extension installed ----
const { buildBinary, startServer, installExtension } = await import("../harness/server.mjs");
const { httpLogin } = await import("../harness/auth.mjs");
const SKIP = new Set(["hello-ext", "points-owner", "points-contributor", "agent-sample"]); // fixtures and samples for tests, not product pages
const extDirs = readdirSync(join(root, "extensions")).filter((d) => !d.startsWith("_") && !SKIP.has(d) && existsSync(join(root, "extensions", d, "nebula.json")) && existsSync(join(root, "extensions", d, "web/src/index.ts")));
const tmp = mkdtempSync(join(tmpdir(), "nebula-pages-"));
let server;
try {
  process.env.NEBULA_UI_BIN = process.env.NEBULA_UI_BIN || await buildBinary(tmp);
  log(`starting a server with ${extDirs.length} first-party extensions`);
  server = await startServer({ extensions: extDirs });
  const { token } = await httpLogin(server.url, "admin", "perf");
  const manifests = extDirs.map((d) => JSON.parse(readFileSync(join(root, "extensions", d, "nebula.json"), "utf8")));
  for (const m of manifests) await installExtension(server.url, token, m.id, m.permissions ?? []);
  // synthetic data: a static datasource, so data pages have something to list
  await fetch(server.url + "/v1/datasources", { method: "POST", headers: { Authorization: "Bearer " + token, "Content-Type": "application/json" }, body: JSON.stringify({ name: "perf-static", type: "static", config: {} }) });
  const { storageState } = await httpLogin(server.url, "admin", "perf"); // a second login: the cookie jar for the browser
  const routes = new Map([["/", "Home"], ["/settings", "Settings"], ["/settings/me", "Settings: me"], ["/me/extensions", "My extensions"], ["/admin/extensions", "Admin: extensions"]]);
  for (const m of manifests) for (const n of m.contributes?.nav ?? []) if (n.route && !routes.has(n.route)) routes.set(n.route, n.title ?? n.route);

  const browser = await chromium.launch({ executablePath: exe, args: ["--no-sandbox"] });
  const init = () => {
    window.__lcp = null;
    try { new PerformanceObserver((l) => { for (const e of l.getEntries()) window.__lcp = e.startTime; }).observe({ type: "largest-contentful-paint", buffered: true }); } catch { /* unsupported */ }
  };
  async function visit(ctx, route) {
    const page = await ctx.newPage();
    await page.addInitScript(init);
    const t0 = performance.now();
    await page.goto(server.url + route, { waitUntil: "commit" });
    await page.waitForSelector("html[data-ready]", { timeout: 30000 });
    const readyMs = performance.now() - t0;
    await page.waitForLoadState("networkidle", { timeout: 30000 }).catch(() => {});
    await page.waitForTimeout(150);
    const m = await page.evaluate(() => {
      const nav = performance.getEntriesByType("navigation")[0];
      const res = performance.getEntriesByType("resource");
      return { lcp: window.__lcp, settled: Math.max(nav?.responseEnd ?? 0, ...res.map((e) => e.responseEnd)), bytes: (nav?.transferSize ?? 0) + res.reduce((a, e) => a + (e.transferSize || 0), 0), requests: res.length + 1, url: location.pathname };
    });
    await page.close();
    return { readyMs, settledMs: m.settled, lcpMs: m.lcp, bytes: m.bytes, requests: m.requests, landed: m.url };
  }
  const agg = (xs) => ({ readyMs: r1(median(xs.map((x) => x.readyMs))), settledMs: r1(median(xs.map((x) => x.settledMs))), lcpMs: r1(median(xs.map((x) => x.lcpMs))), bytes: Math.round(median(xs.map((x) => x.bytes))), requests: median(xs.map((x) => x.requests)) });

  const pages = {};
  let n = 0;
  for (const [route, title] of routes) {
    pages[route] = { title };
    for (const w of widths) {
      const opts = { storageState, viewport: { width: w, height: w > 600 ? 900 : 844 }, colorScheme: "light", isMobile: w <= 600 };
      const cold = [], warm = [];
      // warm: one context, first visit primes the cache (and is dropped), then N measured visits
      const wctx = await browser.newContext(opts);
      await visit(wctx, route);
      for (let i = 0; i < runs; i++) warm.push(await visit(wctx, route));
      await wctx.close();
      for (let i = 0; i < runs + 1; i++) {
        const ctx = await browser.newContext(opts); // fresh context: empty cache
        const r = await visit(ctx, route);
        await ctx.close();
        if (i > 0 || runs === 1) cold.push(r); // the first cold visit of a route also warms the server side; dropped unless runs is 1
      }
      pages[route][String(w)] = { cold: agg(cold), warm: agg(warm), landed: cold[0].landed };
      n++;
      log(`${route} @${w}: cold ready ${pages[route][String(w)].cold.readyMs} ms, warm ${pages[route][String(w)].warm.readyMs} ms`);
    }
  }
  await browser.close();
  emit({ runs, widths, theme: "light", extensions: manifests.map((m) => m.id), measured: n, pages });
} finally {
  await server?.stop();
  rmSync(tmp, { recursive: true, force: true });
}
