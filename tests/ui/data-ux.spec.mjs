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
      if (name === "explorer") await page.getByTestId("event-row").first().waitFor();
      if (name === "metrics") await page.getByTestId("run").click().then(() => page.getByTestId("metrics-chart").waitFor().catch(() => {}));
      await page.waitForTimeout(400);
      const m = await overflow(page);
      expect(m.bad, "elements past the right edge").toEqual([]);
      expect(m.sw, "document wider than the viewport").toBeLessThanOrEqual(m.iw);
      await context.close();
    });
  }
});

const gstate = async (page, ext) => (await page.evaluate(async (id) => window.nebula.commands.run(id, {}), `ext.nebula.${ext}.get-state`));

test.describe("toolbars and layout", () => {
  for (const [name, path] of PAGES) {
    test(`${name}: the main toolbar groups sit on one row at 1280 px`, async ({ browser }) => {
      const { page, context } = await open(browser, path);
      const tops = await page.locator(".nbd-toolbar-main > .nbd-group").evaluateAll((els) => els.map((e) => Math.round(e.getBoundingClientRect().top)));
      expect(tops.length).toBeGreaterThanOrEqual(2);
      expect(Math.max(...tops) - Math.min(...tops), `group tops ${tops}`).toBeLessThanOrEqual(4);
      await context.close();
    });
  }

  test("explorer: the fields sidebar sits beside the results and its bar resizes with the keyboard", async ({ browser }) => {
    const { page, context } = await open(browser, "/explorer");
    await page.getByTestId("event-row").first().waitFor();
    const side = await page.getByTestId("field-sidebar").boundingBox(), main = await page.getByTestId("histogram-panel").boundingBox();
    expect(side.x + side.width, "sidebar ends before the results begin").toBeLessThanOrEqual(main.x + 1);
    expect(Math.abs(side.y - main.y), "same top").toBeLessThan(40);
    const bar = page.getByTestId("split-explorer.main");
    const before = Number(await bar.getAttribute("aria-valuenow"));
    await bar.focus(); await page.keyboard.press("ArrowRight"); await page.keyboard.press("ArrowRight");
    expect(Number(await bar.getAttribute("aria-valuenow"))).toBeGreaterThan(before);
    await context.close();
  });

  test("explorer: histogram is a real panel (wide, with a value axis) and a plain search runs on Enter", async ({ browser }) => {
    const { page, context } = await open(browser, "/explorer");
    await page.getByTestId("histogram").waitFor();
    const b = await page.getByTestId("histogram").boundingBox();
    expect(b.width).toBeGreaterThan(500); expect(b.height).toBeGreaterThan(80);
    await page.getByTestId("query-text").fill("severity_text:ERROR");
    await page.getByTestId("query-text").press("Enter");
    await expect(page.getByTestId("pill-0")).toHaveText("severity_text:ERROR");
    await expect(page.getByTestId("status")).toContainText("1 rows");
    await context.close();
  });
});

test.describe("keyboard", () => {
  test("explorer: Ctrl+Enter runs the query, and the hint is shown next to Run", async ({ browser }) => {
    const { page, context } = await open(browser, "/explorer");
    await page.getByTestId("event-row").first().waitFor();
    await expect(page.locator(".nbd-toolbar-actions .nb-kbd").first()).toBeVisible();
    await page.getByTestId("query-text").fill("source=otel-logs-demo | where severity_text = 'ERROR'");
    await page.getByTestId("query-text").press("Control+Enter");
    await expect(page.getByTestId("status")).toContainText("1 rows");
    await context.close();
  });
  test("metrics: Ctrl+Enter runs; traces: Ctrl+Enter searches", async ({ browser }) => {
    let o = await open(browser, "/metrics");
    await o.page.getByTestId("query-text-A").fill("process_cpu_usage");
    await o.page.getByTestId("query-text-A").press("Control+Enter");
    await expect(o.page.getByTestId("status")).toContainText("3 series");
    await o.context.close();
    o = await open(browser, "/traces");
    await o.page.getByTestId("f-service").press("Control+Enter");
    await expect(o.page.getByTestId("trace-results")).toBeVisible();
    await o.context.close();
  });
});

test.describe("range picker", () => {
  test("presets set the range, custom opens a form that validates and applies, Escape closes", async ({ browser }) => {
    const { page, context } = await open(browser, "/explorer");
    await page.getByTestId("event-row").first().waitFor();
    await page.getByTestId("range-6h").click();
    expect((await gstate(page, "explorer")).range).toEqual({ from: "now-6h", to: "now" });
    await expect(page.getByTestId("range-6h")).toHaveAttribute("aria-pressed", "true");
    await page.getByTestId("range-custom").click();
    const pop = page.getByTestId("range-popover");
    await expect(pop).toBeVisible();
    await page.getByTestId("range-from").fill("yesterday-ish");
    await expect(pop.getByRole("alert")).toBeVisible();
    await expect(page.getByTestId("range-apply")).toBeDisabled();
    await page.getByTestId("range-from").fill("now-3h");
    await page.getByTestId("range-apply").click();
    await expect(pop).toHaveCount(0);
    expect((await gstate(page, "explorer")).range).toEqual({ from: "now-3h", to: "now" });
    await expect(page.getByTestId("range-custom")).toContainText("now-3h");
    await page.getByTestId("range-custom").click();
    await page.keyboard.press("Escape");
    await expect(pop).toHaveCount(0);
    await expect(page.getByTestId("range-custom")).toBeFocused();
    await context.close();
  });
});

test.describe("linked navigation", () => {
  test("a log row links to its trace and to the metrics of its service; metrics link back to traces of a service", async ({ browser }) => {
    const { page, context } = await open(browser, "/explorer");
    await page.getByTestId("event-row").first().waitFor();
    await page.getByTestId("row-toggle-0").click(); // rows open in place; the pivots are in the opened row
    await page.getByTestId("trace-link-0").click();
    await expect(page).toHaveURL(new RegExp(`/traces/${T1}`));
    await expect(page.getByTestId("trace-page")).toBeVisible();
    await page.goBack();
    await page.getByTestId("metrics-link-0").waitFor(); // the page comes back as it was left, the row still open
    await page.getByTestId("metrics-link-0").click();
    await expect(page).toHaveURL(/\/metrics\?q=/);
    await expect(page.getByTestId("query-text-A")).toHaveValue(/service="frontend"/);
    await expect(page.getByTestId("metrics-chart")).toBeVisible();
    await context.close();
  });
  test("metrics: Traces for a service opens the trace search with that service filled and run", async ({ browser }) => {
    const { page, context } = await open(browser, "/metrics");
    await page.getByTestId("query-text-A").fill("sum by (service) (rate(http_requests_total[5m]))");
    await page.getByTestId("run").click();
    await page.getByTestId("traces-link-checkout").click();
    await expect(page).toHaveURL(/\/traces\?service=checkout/);
    await expect(page.getByTestId("f-service")).toHaveValue("checkout");
    await expect(page.getByTestId("trace-results")).toBeVisible();
    await context.close();
  });
  test("traces: the Services tab pivots to metrics", async ({ browser }) => {
    const { page, context } = await open(browser, "/traces");
    await page.getByRole("tab", { name: "Services" }).click();
    await page.getByTestId("red-menu-payment").click();
    await page.getByTestId("red-metrics-payment").click();
    await expect(page).toHaveURL(/\/metrics\?q=.*payment/);
    await context.close();
  });
});

test.describe("loading, errors and empty states", () => {
  test("explorer: a slow query shows a skeleton panel, a failing one an error state with Try again", async ({ browser }) => {
    const { page, context } = await open(browser, "/explorer");
    await page.getByTestId("event-row").first().waitFor();
    await page.getByTestId("ds-select").selectOption({ index: 0 }); // resets the result: the next run is a first load
    await page.route("**/v1/query", async (r) => { await new Promise((x) => setTimeout(x, 700)); await r.continue(); });
    await page.getByTestId("run").click();
    await expect(page.getByTestId("loading")).toBeVisible();
    await expect(page.getByTestId("event-row").first()).toBeVisible();
    await page.unroute("**/v1/query");
    await page.getByTestId("query-text").fill("source=(((");
    await page.getByTestId("run").click();
    await expect(page.getByTestId("error")).toBeVisible();
    await expect(page.getByTestId("retry")).toBeVisible();
    await page.getByTestId("query-text").fill("source=otel-logs-demo");
    await page.getByTestId("retry").click();
    await expect(page.getByTestId("event-row").first()).toBeVisible();
    await context.close();
  });
  test("metrics: an error shows Try again; traces: an empty search offers a way out", async ({ browser }) => {
    let o = await open(browser, "/metrics");
    await o.page.getByTestId("query-text-A").fill("boom");
    await o.page.getByTestId("run").click();
    await expect(o.page.getByTestId("error")).toContainText("parse error");
    await expect(o.page.getByTestId("retry")).toBeVisible();
    await o.context.close();
    o = await open(browser, "/traces");
    await o.page.getByTestId("f-service").fill("no-such-service");
    await o.page.getByTestId("search").click();
    await expect(o.page.getByText("No traces match")).toBeVisible();
    await o.context.close();
  });
});

test.describe("accessibility", () => {
  for (const scheme of ["light", "dark"]) {
    for (const [name, path] of PAGES) {
      test(`${name} (${scheme}): no serious axe violations, idle and with results`, async ({ browser, a11y }) => {
        const { page, context } = await open(browser, path, { scheme });
        if (name === "explorer") await page.getByTestId("event-row").first().waitFor();
        if (name === "metrics") await page.getByTestId("metrics-chart").waitFor();
        await a11y(page);
        if (name === "traces") { await page.getByTestId("search").click(); await page.getByTestId("trace-results").waitFor(); await a11y(page); }
        if (name === "explorer") { await page.getByTestId("range-custom").click(); await a11y(page); }
        await context.close();
      });
    }
  }
});

test.describe("screenshot baselines", () => {
  for (const scheme of ["light", "dark"]) {
    for (const [name, path] of PAGES) {
      test(`${name} ${scheme}: toolbar and query card`, async ({ browser }) => {
        const { page, context } = await open(browser, path, { scheme });
        if (name === "explorer") await page.getByTestId("event-row").first().waitFor();
        if (name === "metrics") await page.getByTestId("metrics-chart").waitFor();
        await page.waitForTimeout(300);
        const region = name === "traces" ? page.locator(".nbd-toolbar").first() : page.locator(".nbd-toolbar").first();
        await expect(region).toHaveScreenshot(`${name}-toolbar-${scheme}.png`, { maxDiffPixelRatio: 0.04 });
        await context.close();
      });
    }
  }
});

// X21.7c (docs/UX-CRITIQUE.md): at 390 px the data pages are one toolbar row plus a Filters panel with the result first, tables become cards,
// the Traces tables align, and the trace page has one header.
test.describe("narrow screens: toolbar row, Filters panel, results first, cards", () => {
  for (const [name, path] of PAGES) {
    test(`${name}: one toolbar row; the other options open from Filters`, async ({ browser }) => {
      const { page, context } = await open(browser, path, { width: 390, height: 844 });
      const row = await page.locator(".nbd-toolbar :is(.nbd-toolbar-main > .nbd-group[data-primary], .nbd-toolbar > .nbd-filters-btn, .nbd-toolbar > .nbd-toolbar-actions)").evaluateAll((els) => els.filter((e) => e.getBoundingClientRect().width > 0).map((e) => Math.round(e.getBoundingClientRect().top)));
      expect(row.length, "primary group, Filters button and actions are all shown").toBe(3);
      expect(Math.max(...row) - Math.min(...row), `tops ${row}`).toBeLessThanOrEqual(4);
      await expect(page.getByTestId("range-picker")).toBeHidden();
      const f = page.getByTestId("toolbar-filters");
      await expect(f).toHaveAttribute("aria-expanded", "false");
      await f.click();
      await expect(f).toHaveAttribute("aria-expanded", "true");
      await expect(page.getByTestId("range-picker")).toBeVisible();
      await page.getByTestId("range-6h").click();
      await expect(f).toContainText("6 hours");
      const m = await overflow(page);
      expect(m.bad).toEqual([]);
      await context.close();
    });
  }
  test("explorer: the results come before the fields sidebar, and saved queries start folded", async ({ browser }) => {
    const { page, context } = await open(browser, "/explorer", { width: 390, height: 844 });
    await page.getByTestId("event-row").first().waitFor();
    const r = await page.getByTestId("event-row").first().boundingBox(), side = await page.getByTestId("field-sidebar").boundingBox();
    expect(r.y, "results above the fields").toBeLessThan(side.y);
    expect(r.y, "results start in the first screen").toBeLessThan(844);
    await expect(page.getByTestId("save-name")).toHaveCount(0);
    await page.getByTestId("saved-open").click();
    await expect(page.getByTestId("save-name")).toBeVisible();
    await context.close();
  });
  test("traces: the list is cards that fit, with a label before every value", async ({ browser }) => {
    const { page, context } = await open(browser, "/traces", { width: 390, height: 844 });
    await page.getByTestId("search-latest").click();
    await page.getByTestId("trace-results").waitFor();
    const cell = page.locator('[data-testid="trace-row-0"] td[data-label="Duration"]');
    await expect(cell).toBeVisible();
    const box = await cell.boundingBox();
    expect(box.x + box.width, "the Duration cell is inside the viewport").toBeLessThanOrEqual(390);
    expect(await page.locator('[data-testid="trace-row-0"] td[data-label]').count()).toBeGreaterThanOrEqual(6);
    const m = await overflow(page);
    expect(m.bad).toEqual([]);
    await context.close();
  });
});

test.describe("traces tables and the trace page", () => {
  test("rows are aligned: one bottom edge per row and header cells over their content", async ({ browser }) => {
    const { page, context } = await open(browser, "/traces", { width: 1440, height: 900 });
    await page.getByTestId("search-latest").click();
    await page.getByTestId("trace-results").waitFor();
    for (const sel of ['[data-testid="trace-row-0"] > td', '[data-testid="trace-row-1"] > td']) {
      const bottoms = await page.locator(sel).evaluateAll((els) => els.map((e) => Math.round(e.getBoundingClientRect().bottom)));
      expect(new Set(bottoms).size, `cell bottoms ${bottoms}`).toBe(1);
    }
    const left = await page.evaluate(() => {
      const t = document.querySelector("[data-testid=trace-results]") ?? [...document.querySelectorAll("*")].map((h) => h.shadowRoot?.querySelector("[data-testid=trace-results]")).find(Boolean);
      const th = t.querySelector("thead th"), td = t.querySelector("tbody td");
      return [th.getBoundingClientRect().left, td.getBoundingClientRect().left, getComputedStyle(td).textAlign, getComputedStyle(th).textAlign];
    });
    expect(Math.abs(left[0] - left[1]), `header ${left[0]} vs cell ${left[1]}`).toBeLessThanOrEqual(1);
    expect(left[2]).toBe(left[3]);
    await page.getByRole("tab", { name: "Services" }).click();
    await page.getByTestId("red-table").waitFor();
    const rb = await page.locator('[data-testid="red-table"] tbody tr:first-child > *').evaluateAll((els) => els.map((e) => Math.round(e.getBoundingClientRect().bottom)));
    expect(new Set(rb).size, `service cell bottoms ${rb}`).toBe(1);
    await context.close();
  });
  test("trace detail: one header with a shortened, copyable id; the critical path is outlined only when it tells something", async ({ browser }) => {
    const { page, context } = await open(browser, "/traces", { width: 1440, height: 900 });
    await page.getByTestId("search-latest").click();
    await page.getByTestId("trace-open-0").click();
    await page.getByTestId("trace-page").waitFor();
    const id = page.getByTestId("trace-id");
    await expect(id).toContainText("...");
    const full = await id.getAttribute("data-full");
    expect(full.length).toBeGreaterThan(20);
    expect(await id.getAttribute("title")).toBe(full);
    await expect(page.getByTestId("copy-trace-id")).toBeVisible();
    await expect(page.getByTestId("back")).toContainText("Traces");
    // the outline and its legend entry go together, and the outline is never on every span
    const crit = await page.locator('[data-testid="waterfall"] [data-critical="true"]').count();
    const spans = await page.locator('[data-testid="waterfall"] [role=treeitem]').count();
    expect(await page.locator(".wf-bar.wf-crit").count()).toBe(crit);
    expect(crit).toBeLessThan(spans);
    await expect(page.getByTestId("waterfall").getByText("critical path")).toHaveCount(crit > 0 ? 1 : 0);
    await context.close();
  });
});
