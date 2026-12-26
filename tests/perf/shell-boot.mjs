// Shell boot time: navigation start until the shell sets <html data-ready> (headless Chromium, cold cache each run).
// Usage: node tests/perf/shell-boot.mjs <url> [runs]   Prints {"samplesMs":[...]} or {"skipped":"reason"} as JSON.
// Chromium comes from PLAYWRIGHT_BROWSERS_PATH or the default Playwright cache (npx playwright install chromium).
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

const browser = await chromium.launch({ executablePath: exe, args: ["--no-sandbox"] });
const samples = [];
try {
  for (let i = 0; i < runs + 1; i++) {
    const ctx = await browser.newContext(); // fresh context: empty HTTP cache
    const page = await ctx.newPage();
    const t0 = performance.now();
    await page.goto(url);
    await page.waitForSelector("html[data-ready]", { timeout: 20000 });
    const ms = performance.now() - t0;
    if (i > 0) samples.push(Math.round(ms * 10) / 10); // first run warms the browser itself and is dropped
    await ctx.close();
  }
  out({ samplesMs: samples });
} finally {
  await browser.close();
}
