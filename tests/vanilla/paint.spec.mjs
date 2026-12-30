// X2: first paint of the shell on the vanilla core (no extensions): DOMContentLoaded and first contentful paint, from the browser's own Navigation Timing and Paint
// Timing, the median of 3 reloads. The ceilings are generous (about 100 times the warm numbers the 16 vCPU box measures, see docs/PERF.md), so these ceilings are the
// limit, not any ratio, and a loaded parallel run does not flake them; they catch a shell that became an order of magnitude slower to show anything (a blocking script, an unbounded import chain). The numbers are printed.
import { test, expect } from "../harness/fixtures.mjs";

const CEILING_MS = { domContentLoaded: 4000, firstContentfulPaint: 5000, ready: 8000 };
const median = (xs) => [...xs].sort((a, b) => a - b)[(xs.length - 1) >> 1];

test("the shell reaches DOMContentLoaded and first contentful paint within generous ceilings", async ({ asRole }) => {
  const page = await asRole("admin");
  const samples = { domContentLoaded: [], firstContentfulPaint: [], ready: [] };
  for (let i = 0; i < 3; i++) {
    await page.goto("/");
    await page.waitForSelector("html[data-ready]");
    // each timing is read at its own moment (R127-05): DOMContentLoaded and ready first, in one evaluate right after data-ready; the paint entry after, with its own short wait,
    // so a late paint entry can never inflate `ready`
    const t = await page.evaluate(() => ({ domContentLoaded: performance.getEntriesByType("navigation")[0].domContentLoadedEventEnd, ready: performance.now() }));
    t.firstContentfulPaint = await page.evaluate(async () => {
      let fcp = performance.getEntriesByName("first-contentful-paint")[0];
      for (let k = 0; !fcp && k < 50; k++) { await new Promise((r) => setTimeout(r, 100)); fcp = performance.getEntriesByName("first-contentful-paint")[0]; }
      return fcp ? fcp.startTime : -1;
    });
    for (const k of Object.keys(samples)) samples[k].push(Math.round(t[k]));
  }
  const med = Object.fromEntries(Object.entries(samples).map(([k, v]) => [k, median(v)]));
  console.log(`# first paint (median of 3 reloads, ms): ${JSON.stringify(med)}; samples ${JSON.stringify(samples)}`);
  for (const [k, max] of Object.entries(CEILING_MS)) {
    expect(med[k], `${k} was measured (a paint entry exists)`).toBeGreaterThan(0);
    expect(med[k], `${k} median ${med[k]} ms is over the ceiling ${max} ms`).toBeLessThanOrEqual(max);
  }
});
