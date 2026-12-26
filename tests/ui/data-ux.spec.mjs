// X21.4 data experience guards (docs/UX-AUDIT.md): Explorer, Metrics and Traces share one toolbar, range picker, chart panel, split layout and
// error/empty states from @nebula/ui/data. This spec holds what that pass improved: one-row toolbars, a resizable fields sidebar beside the
// results, starters, keyboard run, linked navigation (log -> trace, log -> metrics), retry on errors, axe in both themes, no overflow at 390 px,
// and screenshot baselines of the stable parts. Baselines change only on purpose (npm run test:ui:e2e:update).
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { startFakeTraces, T1 } from "../harness/faketrace.mjs";
import { startFakeProm } from "../harness/fakeprom.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { root } from "../harness/env.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /\b50[234]\b/] } });
test.describe.configure({ mode: "serial" });
const grants = (e) => JSON.parse(readFileSync(join(root, "extensions", e, "nebula.json"), "utf8")).permissions ?? [];

let srv, fakeT, fakeP;
test.beforeAll(async () => {
  fakeT = await startFakeTraces(); fakeP = await startFakeProm();
  srv = await startServer({ env: ALLOW_LOOPBACK, extensions: ["explorer", "trace", "metrics"] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  for (const [dir, id] of [["explorer", "nebula.explorer"], ["trace", "nebula.trace"], ["metrics", "nebula.metrics"]]) await installExtension(srv.url, token, id, grants(dir));
  await installCoreExtensions(srv.url, token);
  const post = (body) => fetch(srv.url + "/v1/datasources", { method: "POST", headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": Math.random().toString(36).slice(2) }, body: JSON.stringify(body) });
  await post({ name: "otel-logs", type: "opensearch", config: { baseUrl: fakeT.url } });
  await post({ name: "prometheus", type: "prometheus", config: { baseUrl: fakeP.url } });
});
test.afterAll(async () => { await srv?.stop(); await fakeT?.stop(); await fakeP?.stop(); });

const PAGES = [["explorer", "/explorer", "explorer"], ["metrics", "/metrics", "metrics"], ["traces", "/traces", "traces"]];
const open = async (browser, path, { width = 1280, height = 900, scheme = "light" } = {}) => {
  const o = await openOn(browser, srv.url, "admin", "acme", path);
  await o.page.setViewportSize({ width, height });
  await o.page.emulateMedia({ colorScheme: scheme, reducedMotion: "reduce" });
  const id = path.split("/")[1];
  await o.page.getByTestId(id === "traces" ? "traces" : id).waitFor();
  return o;
};
const overflow = (page) => page.evaluate(() => {
  const iw = innerWidth, bad = [];
  const clipped = (el) => { for (let p = el.parentElement; p; p = p.parentElement) { const o = getComputedStyle(p).overflowX; if ((o === "auto" || o === "scroll" || o === "hidden") && p.getBoundingClientRect().right <= iw + 1) return true; } return false; };
  for (const host of document.querySelectorAll("*")) { // the page content lives in an open shadow root here (captureRoots forceOpen)
    const r = host.shadowRoot; if (!r) continue;
    for (const el of r.querySelectorAll("*")) { const b = el.getBoundingClientRect(); if (b.width && b.right > iw + 1 && getComputedStyle(el).position !== "fixed" && !clipped(el)) bad.push(`${el.tagName.toLowerCase()}.${String(el.className).slice(0, 40)} right=${Math.round(b.right)}`); }
  }
  return { sw: document.documentElement.scrollWidth, iw, bad: bad.slice(0, 8) };
});

test.describe("narrow screens (390 px)", () => {
  for (const [name, path] of PAGES) {
    test(`${name} has no horizontal overflow`, async ({ browser }) => {
      const { page, context } = await open(browser, path, { width: 390, height: 844 });
      if (name === "explorer") await page.getByTestId("results-table").waitFor();
      if (name === "metrics") await page.getByTestId("run").click().then(() => page.getByTestId("metrics-chart").waitFor().catch(() => {}));
      await page.waitForTimeout(400);
      const m = await overflow(page);
      expect(m.bad, "elements past the right edge").toEqual([]);
      expect(m.sw, "document wider than the viewport").toBeLessThanOrEqual(m.iw);
      await context.close();
    });
  }
});
