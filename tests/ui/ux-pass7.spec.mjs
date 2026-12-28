// UX review pass 7 (docs/UX-REVIEW-3.md section 18, X25.62 to X25.69). One test per finding that is not covered in the spec of its own page:
//   X25.62 identical panel errors fold into the summary (the template probe is in dashboard-templates.spec.mjs)
//   X25.64 a text panel scrolls with a fade when its text is longer than the panel
//   X25.66 Metrics and Traces at 390: the form folds to a line after Run / Search and the result is on screen
//   X25.67 Help at 390: the topic comes first, the list is behind a disclosure
//   X25.65 desktop hit areas are at least 24 px
//   X25.69 Home does not warn amber about unsigned extensions only; the install dialog says why Install is off
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { startFakeProm } from "../harness/fakeprom.mjs";
import { startFakeTraces } from "../harness/faketrace.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { root } from "../harness/env.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b42[02]\b/, /\b50[234]\b/, /Failed to load resource/] } });
test.describe.configure({ mode: "serial" });
const T = "2026-01-01T00:00:00Z";
const grants = (e) => JSON.parse(readFileSync(join(root, "extensions", e, "nebula.json"), "utf8")).permissions ?? [];

let srv, prom, tr, call, promId;
test.beforeAll(async () => {
  prom = await startFakeProm(); tr = await startFakeTraces();
  srv = await startServer({ env: ALLOW_LOOPBACK, extensions: ["dashboards", "explorer", "trace", "metrics", "hello-ext"] });
  const { token } = await httpLogin(srv.url, "admin", "acme");
  for (const [dir, id] of [["dashboards", "nebula.dashboards"], ["explorer", "nebula.explorer"], ["trace", "nebula.trace"], ["metrics", "nebula.metrics"]]) await installExtension(srv.url, token, id, dir === "dashboards" ? ["datasource:*", "kv", "access:share"] : grants(dir));
  await installCoreExtensions(srv.url, token);
  call = async (method, path, body) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: body && JSON.stringify(body) });
    const t = await r.text();
    if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`);
    return t ? JSON.parse(t) : null;
  };
  await call("POST", "/v1/datasources", { name: "otel-logs", type: "opensearch", config: { baseUrl: tr.url } });
  promId = (await call("POST", "/v1/datasources", { name: "prometheus", type: "prometheus", config: { baseUrl: prom.url } })).id;
});
test.afterAll(async () => { await srv?.stop(); await prom?.stop(); await tr?.stop(); });

const put = (id, panels) => call("PUT", `/v1/ext-storage/nebula.dashboards/user/dashboards:${id}`, { value: { id, name: id, timeRange: { from: "now-1h", to: "now" }, panels, variables: [], requires: [], schemaVersion: 2, updatedAt: T } });
const open = async (path, browser, width = 1440) => {
  const o = await openOn(browser, srv.url, "admin", "acme", path);
  await o.page.setViewportSize({ width, height: width < 500 ? 844 : 900 });
  await o.page.waitForSelector("html[data-ready]");
  return o;
};
/** The element is inside the visible part of the window. */
const inView = (loc) => loc.evaluate((el) => { const r = el.getBoundingClientRect(); return r.top >= 0 && r.top < innerHeight - 40 && r.bottom > 0; });

test("X25.62: identical panel errors are folded into one summary and the cards stay short", async ({ browser }) => {
  const ds = { id: promId };
  const mk = (i) => ({ id: "p" + i, title: "Bad " + i, viz: { type: "nebula.viz.stat", options: {} }, queries: [{ ref: "A", datasourceId: ds.id, query: { type: "range", expr: "nope_metric_" + i + "{}" } }], x: (i % 3) * 4, y: 0, w: 4, h: 3 });
  await put("fold", [mk(0), mk(1), mk(2)]);
  const { page, context } = await open("/dashboards/fold", browser);
  await expect(page.getByTestId("db-banner")).toBeVisible({ timeout: 15000 });
  await expect(page.getByTestId("db-banner")).toContainText("None of the 3 panels can load");
  await expect(page.getByTestId("gp-err-folded")).toHaveCount(3);
  await expect(page.locator("[data-panel] .gp-err-sum", { hasText: "did not accept this query" })).toHaveCount(0); // said once, in the banner
  await expect(page.getByTestId("gp-fix")).toHaveCount(3); // each card still offers the way out
  await context.close();
});

test("X25.64: a text panel longer than its box scrolls and shows a fade until the end", async ({ browser }) => {
  const text = Array.from({ length: 40 }, (_, i) => `Line ${i} of the notes about this dashboard.`).join("\n\n");
  await put("text", [{ id: "about", title: "About", viz: { type: "nebula.viz.markdown", options: { text } }, queries: [], x: 0, y: 0, w: 12, h: 3 }]);
  const { page, context } = await open("/dashboards/text", browser);
  const body = page.getByTestId("gp-text");
  await expect(body).toBeVisible({ timeout: 15000 });
  await expect(body).toHaveAttribute("data-more", "true", { timeout: 10000 });
  expect(await body.evaluate((e) => getComputedStyle(e).maskImage)).toContain("linear-gradient");
  await page.getByTestId("viz-markdown").evaluate((e) => { e.scrollTop = e.scrollHeight; }); // the text type's own scroller
  await expect(body).toHaveAttribute("data-more", "false", { timeout: 10000 });
  expect(await body.evaluate((e) => getComputedStyle(e).maskImage)).toBe("none");
  await context.close();
});

test("X25.66: Metrics at 390 folds the builder after Run and the chart is on screen", async ({ browser }) => {
  const { page, context } = await open("/metrics", browser, 390);
  await expect(page.getByTestId("query-summary")).toHaveCount(0); // a result that arrives by itself leaves the form open
  await page.getByTestId("run").click();
  await expect(page.getByTestId("query-summary")).toBeVisible({ timeout: 15000 });
  await expect(page.locator(".mx-queries")).toBeHidden();
  await expect.poll(() => inView(page.getByTestId("chart-area"))).toBe(true);
  await page.getByTestId("edit-query").click();
  await expect(page.locator(".mx-queries")).toBeVisible();
  await expect(page.getByTestId("query-summary")).toHaveCount(0);
  await context.close();
});

test("X25.66: Metrics at 1440 never folds", async ({ browser }) => {
  const { page, context } = await open("/metrics", browser);
  await page.getByTestId("run").click();
  await expect(page.getByTestId("metrics-chart")).toBeVisible({ timeout: 15000 });
  await expect(page.getByTestId("query-summary")).toHaveCount(0);
  await expect(page.locator(".mx-queries")).toBeVisible();
  await context.close();
});

test("X25.66: Traces at 390 folds the search form after Search and shows the results", async ({ browser }) => {
  const { page, context } = await open("/traces", browser, 390);
  await expect(page.getByTestId("query-summary")).toHaveCount(0);
  await page.getByTestId("search").click();
  await expect(page.getByTestId("query-summary")).toBeVisible({ timeout: 15000 });
  await expect(page.getByTestId("search-form")).toBeHidden();
  await expect.poll(() => inView(page.getByTestId("trace-results"))).toBe(true);
  await page.getByTestId("edit-query").click();
  await expect(page.getByTestId("search-form")).toBeVisible();
  await context.close();
});

test("X25.67: Help at 390 shows the topic text before a list that is behind a Topics disclosure", async ({ browser }) => {
  const { page, context } = await open("/help/dashboards", browser, 390);
  const more = page.getByTestId("help-topics-more");
  await expect(more).toBeVisible({ timeout: 15000 });
  await expect(more).not.toHaveAttribute("open", "");
  await expect(page.getByTestId("help-topic-explorer")).toBeHidden();
  const y = await page.getByTestId("help-article").evaluate((e) => e.getBoundingClientRect().top);
  expect(y, "the topic text starts in the first screen").toBeLessThan(500);
  await more.locator("summary").click();
  await expect(page.getByTestId("help-topic-explorer")).toBeVisible();
  await context.close();
  // on a desktop the list is a plain column
  const d = await open("/help/dashboards", browser, 1440);
  await expect(d.page.getByTestId("help-topics-more")).toHaveCount(0);
  await expect(d.page.getByTestId("help-topic-explorer")).toBeVisible();
  await d.context.close();
});

test("X25.65: desktop row links and range segments have a 24 px hit area", async ({ browser }) => {
  const sizes = async (page, sel) => page.locator(sel).evaluateAll((els) => els.filter((e) => e.getBoundingClientRect().width > 0).map((e) => Math.round(e.getBoundingClientRect().height)));
  let o = await open("/metrics", browser);
  await o.page.getByTestId("run").click();
  await expect(o.page.getByTestId("metrics-chart")).toBeVisible({ timeout: 15000 });
  for (const h of await sizes(o.page, ".nbd-seg-btn")) expect(h).toBeGreaterThanOrEqual(24);
  for (const h of await sizes(o.page, ".mx-link")) expect(h).toBeGreaterThanOrEqual(24);
  await o.context.close();
  o = await open("/traces", browser);
  await o.page.getByTestId("search").click();
  await expect(o.page.getByTestId("trace-results")).toBeVisible({ timeout: 15000 });
  const t = await sizes(o.page, ".tr-link");
  expect(t.length).toBeGreaterThan(0);
  for (const h of t) expect(h).toBeGreaterThanOrEqual(24);
  await o.context.close();
  o = await open("/explorer", browser);
  await o.page.getByTestId("event-row").first().waitFor({ timeout: 15000 });
  const e = await sizes(o.page, ".ex-link, .ex-linkbtn");
  expect(e.length).toBeGreaterThan(0);
  for (const h of e) expect(h).toBeGreaterThanOrEqual(24);
  await o.context.close();
});

test("X25.69: unsigned extensions alone are a neutral count on Home, not an amber warning", async ({ browser }) => {
  const { page, context } = await open("/", browser);
  const stat = page.getByTestId("home-attention");
  await expect(stat).toBeVisible({ timeout: 15000 });
  await expect(page.getByTestId("home-unsigned")).toBeVisible();
  await expect(stat).not.toHaveAttribute("data-tone", "warning");
  await expect(page.getByTestId("home-unsigned").locator(".nb-dot")).not.toHaveAttribute("data-tone", "warning");
  await context.close();
});

test("X25.69: the install dialog says why Install is off and shows the scan sentence as body text", async ({ browser }) => {
  const { page, context } = await open("/admin/extensions", browser);
  await page.getByRole("tab", { name: "Store" }).click();
  await page.getByTestId("install-nebula.hello").click();
  const dlg = page.getByRole("dialog");
  await expect(dlg.getByTestId("install-disabled-hint")).toContainText("Tick the box");
  await expect(dlg.getByTestId("install-enable")).toBeDisabled();
  const px = await dlg.getByTestId("scan-note").evaluate((e) => parseFloat(getComputedStyle(e).fontSize));
  expect(px).toBeGreaterThanOrEqual(13);
  await dlg.getByTestId("install-unsigned-ack").check();
  await expect(dlg.getByTestId("install-disabled-hint")).toHaveCount(0);
  await expect(dlg.getByTestId("install-enable")).toBeEnabled();
  await context.close();
});
