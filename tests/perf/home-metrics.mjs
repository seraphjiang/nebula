// Browser-side metrics of the homepage: headless Chromium, fresh context (empty cache) per run, against a running server.
// Usage: node tests/perf/home-metrics.mjs <url> [runs]   Prints one JSON line: medians over the runs plus the requested files.
//   readyMs            navigation start until the shell sets <html data-ready>
//   fcpMs              first contentful paint
//   requestsToReady    requests finished by the time the shell is ready (document, css, scripts, /v1/boot, ...)
//   transferToReady    bytes on the wire for those (response headers + body, as Chromium reports them)
//   requestsTotal / transferTotal   the same after the network has been idle for 500 ms (lazy parts such as the agent panel)
//   longTasks / longTaskMs          main-thread tasks over 50 ms during the load, and their summed duration
import { existsSync, readdirSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

const [url, runsArg] = process.argv.slice(2);
const runs = Number(runsArg ?? 5);
const out = (o) => process.stdout.write(JSON.stringify(o) + "\n");

let chromium;
try { ({ chromium } = await import("playwright-core")); } catch { out({ skipped: "playwright-core is not installed" }); process.exit(0); }
const cache = process.env.PLAYWRIGHT_BROWSERS_PATH ?? join(homedir(), ".cache/ms-playwright");
const dirs = existsSync(cache) ? readdirSync(cache).filter((d) => d.startsWith("chromium-")).sort() : [];
const exe = dirs.length ? join(cache, dirs.at(-1), "chrome-linux64/chrome") : undefined;
if (!exe || !existsSync(exe)) { out({ skipped: "no Chromium found (npx playwright install chromium)" }); process.exit(0); }

const median = (xs) => { if (!xs.length) return null; const s = [...xs].sort((a, b) => a - b), m = s.length >> 1; return s.length % 2 ? s[m] : (s[m - 1] + s[m]) / 2; };
const r1 = (n) => (n == null ? null : Math.round(n * 10) / 10);

const browser = await chromium.launch({ executablePath: exe, args: ["--no-sandbox"] });
const samples = [];
let files = [];
try {
  for (let i = 0; i < runs + 1; i++) {
    const ctx = await browser.newContext();
    await ctx.addInitScript(() => {
      window.__lt = [];
      try { new PerformanceObserver((l) => window.__lt.push(...l.getEntries().map((e) => e.duration))).observe({ type: "longtask", buffered: true }); } catch { /* unsupported */ }
    });
    const page = await ctx.newPage();
    const done = []; // finished requests, in order: { url, bytes }
    let readyAt = null, readyCount = 0, readyBytes = 0;
    page.on("requestfinished", async (req) => {
      let bytes = 0;
      try { const s = await req.sizes(); bytes = s.responseBodySize + s.responseHeadersSize; } catch { /* aborted */ }
      done.push({ url: new URL(req.url()).pathname, bytes });
    });
    const t0 = performance.now();
    await page.goto(url);
    await page.waitForSelector("html[data-ready]", { timeout: 20000 });
    readyAt = performance.now() - t0;
    await new Promise((r) => setTimeout(r, 50)); // let the last finished-events of the critical requests land
    readyCount = done.length; readyBytes = done.reduce((a, d) => a + d.bytes, 0);
    await page.waitForLoadState("networkidle");
    await new Promise((r) => setTimeout(r, 300));
    const m = await page.evaluate(() => ({ fcp: performance.getEntriesByName("first-contentful-paint")[0]?.startTime ?? null, lt: window.__lt ?? [] }));
    if (i > 0) { // the first run warms the browser itself and is dropped
      samples.push({ readyMs: readyAt, fcpMs: m.fcp, reqReady: readyCount, bytesReady: readyBytes, reqTotal: done.length, bytesTotal: done.reduce((a, d) => a + d.bytes, 0), lt: m.lt.length, ltMs: m.lt.reduce((a, b) => a + b, 0) });
      files = done.map((d) => d.url);
    }
    await ctx.close();
  }
  const col = (k) => samples.map((s) => s[k]).filter((x) => x != null);
  out({ runs, readyMs: r1(median(col("readyMs"))), readyP95Ms: r1([...col("readyMs")].sort((a, b) => a - b)[Math.min(runs - 1, Math.ceil(runs * 0.95) - 1)]), fcpMs: r1(median(col("fcpMs"))),
    requestsToReady: median(col("reqReady")), transferToReady: median(col("bytesReady")), requestsTotal: median(col("reqTotal")), transferTotal: median(col("bytesTotal")),
    longTasks: median(col("lt")), longTaskMs: r1(median(col("ltMs"))), requested: files });
} finally {
  await browser.close();
}
