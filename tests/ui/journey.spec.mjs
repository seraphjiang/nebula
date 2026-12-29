// X25.12 one-click correlation (docs/UX-REVIEW-3.md F03, docs/UX-FLOWS.md S9): a Related strip (Logs / Traces / Metrics) on every signal page and on
// each log row, a "Back to <previous>" chip with a small trail that is page-context aware and survives a reload, and a journey of at most 4 steps from
// the logs and back. Traces open on the latest traces with the filters folded.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { startFakeTraces, T2 } from "../harness/faketrace.mjs";
import { startFakeProm } from "../harness/fakeprom.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { root } from "../harness/env.mjs";
async function showFilters(page) { const t = page.getByTestId("filters-toggle"); if ((await t.getAttribute("aria-expanded")) !== "true") await t.click(); }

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

// X24.3: Metrics opens as the builder; typing PromQL means choosing "Edit as PromQL" first
const promql = async (page, text) => { const box = page.getByTestId("query-text-A"); if (!(await box.count())) await page.getByTestId("edit-promql").click(); await box.fill(text); };
const PAGES = [["explorer", "/explorer", "explorer"], ["metrics", "/metrics", "metrics"], ["traces", "/traces", "traces"]];
const open = async (browser, path, { width = 1280, height = 900, scheme = "light" } = {}) => {
  const o = await openOn(browser, srv.url, "admin", "acme", path);
  await o.page.setViewportSize({ width, height });
  await o.page.emulateMedia({ colorScheme: scheme, reducedMotion: "reduce" });
  const id = path.split("?")[0].split("/")[1];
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


test.describe("journey: logs, trace, metrics and back", () => {
  test("log row Related to trace to metrics, then back to the logs in one step (4 steps from Explorer), trail survives a reload", async ({ browser }) => {
    const { page, context } = await open(browser, "/explorer");
    await page.getByTestId("event-row").first().waitFor();
    await expect(page.getByTestId("related-traces")).toBeVisible(); // the page-level strip
    await expect(page.getByTestId("back-chip")).toHaveCount(0); // nothing to go back to on a first arrival
    await page.getByTestId("row-related-trace-0").click(); // step 1: no need to open the row
    await expect(page).toHaveURL(new RegExp(`/traces/${T2}`)); // X25.dr-1: row 0 is the newest log line
    await expect(page.getByTestId("back-chip")).toContainText("Back to logs");
    await expect(page.getByTestId("related-metrics")).toBeVisible();
    await page.reload(); // the trail is not the browser's history
    await expect(page.getByTestId("back-chip")).toContainText("Back to logs");
    await page.getByTestId("related-metrics").click(); // step 2
    await expect(page).toHaveURL(/\/metrics\?q=/);
    await expect(page.getByTestId("metrics-chart")).toBeVisible(); // a pivot runs
    await expect(page.getByTestId("back-chip")).toContainText("Back to trace");
    await expect(page.getByTestId("back-hop-logs")).toBeVisible();
    await expect(page.getByTestId("related-logs")).toBeVisible();
    await page.getByTestId("back-hop-logs").click(); // step 3: straight to the logs as they were left
    await expect(page).toHaveURL(/\/explorer\?/);
    await expect(page.getByTestId("event-row").first()).toBeVisible();
    await expect(page.getByTestId("back-chip")).toHaveCount(0); // the trail ended where it began
    await context.close();
  });
  test("Back to the previous signal steps one hop; arriving by the sidebar drops the trail", async ({ browser }) => {
    const { page, context } = await open(browser, "/explorer");
    await page.getByTestId("event-row").first().waitFor();
    await page.getByTestId("row-related-metrics-0").click();
    await expect(page.getByTestId("metrics-chart")).toBeVisible();
    await page.getByTestId("related-traces").click();
    await expect(page.getByTestId("trace-results")).toBeVisible();
    await expect(page.getByTestId("back-chip")).toContainText("Back to metrics");
    await page.getByTestId("back-chip").click();
    await expect(page.getByTestId("metrics-chart")).toBeVisible();
    await expect(page.getByTestId("back-chip")).toContainText("Back to logs");
    await page.evaluate(() => window.nebula.commands.run("nav.go", { path: "/traces" }));
    await page.getByTestId("trace-results").waitFor();
    await expect(page.getByTestId("back-chip")).toHaveCount(0);
    await context.close();
  });
  test("the shared range and the service travel with the pivot", async ({ browser }) => {
    const { page, context } = await open(browser, "/explorer");
    await page.getByTestId("event-row").first().waitFor();
    await page.getByTestId("range-6h").click();
    await page.getByTestId("event-row").first().waitFor();
    await page.getByTestId("related-metrics").click();
    await expect(page.getByTestId("range-6h")).toHaveAttribute("aria-pressed", "true");
    await expect(page.getByTestId("filter-pill-0")).toContainText("service is");
    await context.close();
  });
  test("a pasted trail-less link shows no Back chip and runs nothing by itself", async ({ browser }) => {
    const { page, context } = await open(browser, "/metrics?q=" + encodeURIComponent('up{service="frontend"}') + "&from=now-1h&to=now");
    await expect(page.getByTestId("back-chip")).toHaveCount(0);
    await expect(page.getByTestId("metrics-chart")).toHaveCount(0);
    await context.close();
  });
});

test.describe("traces open on the latest traces with the filters folded", () => {
  test("first result with no click; Filters opens the bar and stays open while filtering", async ({ browser }) => {
    const { page, context } = await open(browser, "/traces");
    await expect(page.getByTestId("trace-results")).toBeVisible();
    await expect(page.getByTestId("filter-bar")).toHaveCount(0);
    await expect(page.getByTestId("filters-toggle")).toHaveAttribute("aria-expanded", "false");
    await page.getByTestId("filters-toggle").click();
    await expect(page.getByTestId("filter-bar")).toBeVisible();
    await page.getByTestId("f-service").fill("payment");
    await page.getByTestId("f-service").fill(""); // the bar does not fold while the field is being edited
    await expect(page.getByTestId("filter-bar")).toBeVisible();
    await context.close();
  });
  test("a link with a service opens with the filter bar showing it", async ({ browser }) => {
    const { page, context } = await open(browser, "/traces?service=checkout");
    await expect(page.getByTestId("f-service")).toHaveValue("checkout");
    await context.close();
  });
});

test.describe("journey strip: accessibility and narrow screens", () => {
  for (const scheme of ["light", "dark"]) {
    test(`trace detail with the trail (${scheme}): no serious axe violations`, async ({ browser, a11y }) => {
      const { page, context } = await open(browser, "/explorer", { scheme });
      await page.getByTestId("event-row").first().waitFor();
      await a11y(page);
      await page.getByTestId("row-related-trace-0").click();
      await page.getByTestId("back-chip").waitFor();
      await a11y(page);
      await context.close();
    });
  }
  test("390 px: the strip wraps without horizontal overflow and its links are reachable", async ({ browser }) => {
    const { page, context } = await open(browser, "/explorer", { width: 390, height: 844 });
    await page.getByTestId("event-row").first().waitFor();
    await page.getByTestId("row-related-trace-0").click();
    await page.getByTestId("back-chip").waitFor();
    const o = await overflow(page);
    expect(o.bad, JSON.stringify(o)).toEqual([]);
    await context.close();
  });
});
