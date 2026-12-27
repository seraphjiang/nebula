// X25.20 and X25.25 (docs/UX-REVIEW-3.md, "Pass 2 fixes (lane G)"): content share won back by design on Home, Traces, Dashboards and the token screen,
// the migration wizard says on step 1 that the source data source must be chosen, "Custom" is a button, and the runner skips the token flow honestly.
import { test, expect } from "../harness/fixtures.mjs";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { root } from "../harness/env.mjs";
import { openOn } from "../harness/agent.mjs";
import { startFakeProm } from "../harness/fakeprom.mjs";
import { startFakeTraces } from "../harness/faketrace.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";
import { httpLogin } from "../harness/auth.mjs";

/** Start a server with these first-party extensions installed and approved with the permissions they ask for (as the runner of scripts/ux-metrics.mjs does). */
async function boot(ids, env = {}) {
  const srv = await startServer({ env, extensions: ids });
  const token = (await httpLogin(srv.url, "admin", "acme")).token;
  for (const id of ids) await installExtension(srv.url, token, JSON.parse(readFileSync(join(root, "extensions", id, "nebula.json"), "utf8")).id ?? "nebula." + id, JSON.parse(readFileSync(join(root, "extensions", id, "nebula.json"), "utf8")).permissions ?? []);
  await installCoreExtensions(srv.url, token);
  return { srv, token };
}

test.use({ allowedErrors: { any: [/\b404\b/, /\b403\b/, /\b40[04]\b/, /\b50[1234]\b/] } });

test("X25.20: Home offers Explorer, Metrics and Traces once, as cards with a line of text each, and lists the shortcuts", async ({ browser }) => {
  const { srv } = await boot(["explorer", "metrics", "trace", "dashboards"]);
  try {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/");
    const home = page.locator('[data-view="home"]');
    for (const id of ["logs", "metrics", "traces"]) {
      const card = home.getByTestId(`home-signal-${id}`);
      await expect(card).toBeVisible();
      expect((await card.innerText()).split("\n").length).toBeGreaterThanOrEqual(2); // a title and what it opens on
    }
    for (const route of ["/explorer", "/metrics", "/traces"]) expect(await home.locator(`a[href="${route}"]`).count(), route).toBe(1);
    await expect(home.getByTestId("home-shortcuts")).toContainText("Ctrl K");
    await home.getByTestId("home-signal-traces").click();
    await expect(page).toHaveURL(/\/traces/);
    await context.close();
  } finally { await srv.stop(); }
});

test("X25.20: Traces results come with a summary strip and the services of the range beside the list; a service row filters the list", async ({ browser }) => {
  const fake = await startFakeTraces();
  const { srv, token: tok } = await boot(["trace"], ALLOW_LOOPBACK);
  try {
    const r = await fetch(srv.url + "/v1/datasources", { method: "POST", headers: { Authorization: "Bearer " + tok, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: JSON.stringify({ name: "otel-logs", type: "opensearch", config: { baseUrl: fake.url } }) });
    expect(r.ok).toBe(true);
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/traces");
    await page.setViewportSize({ width: 1440, height: 900 });
    await expect(page.getByTestId("trace-results")).toBeVisible();
    const sum = page.getByTestId("trace-summary");
    await expect(sum).toContainText("With errors");
    await expect(sum).toContainText("Slowest");
    const side = page.getByTestId("trace-services-side");
    await expect(side).toBeVisible();
    const list = await page.getByTestId("trace-results").boundingBox(), sb = await side.boundingBox();
    expect(sb.x).toBeGreaterThan(list.x + list.width - 2); // beside the list, not under it
    await page.getByTestId("side-svc-frontend").click();
    await expect(page.getByTestId("f-service")).toHaveValue("frontend");
    await context.close();
  } finally { await srv.stop(); await fake.stop(); }
});

test("X25.20: the dashboards list is a list of rows with a preview, the panel titles and the range", async ({ browser }) => {
  const { srv, token: tok } = await boot(["dashboards"]);
  try {
    const board = { id: "checkout", name: "Checkout", timeRange: { from: "now-1h", to: "now" }, updatedAt: new Date().toISOString(), panels: [0, 1, 2, 3, 4, 5].map((i) => ({ id: "p" + i, title: "Panel " + i, datasourceId: "x", query: {}, viz: "timeseries", x: 0, y: i * 4, w: 12, h: 4 })) };
    const r = await fetch(srv.url + "/v1/ext-storage/nebula.dashboards/user/dashboards:checkout", { method: "PUT", headers: { Authorization: "Bearer " + tok, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: JSON.stringify({ value: board }) });
    expect(r.ok).toBe(true);
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/dashboards");
    await page.setViewportSize({ width: 1440, height: 900 });
    const row = page.getByTestId("db-open-checkout");
    await expect(row).toBeVisible();
    await expect(page.getByTestId("db-panels-checkout")).toContainText("Panel 0, Panel 1, Panel 2, Panel 3 and 2 more");
    const box = await row.boundingBox();
    expect(box.width).toBeGreaterThan(900); // the row spans the page, it is not a narrow card
    await context.close();
  } finally { await srv.stop(); }
});

test("X25.25: with two sources of the type the migration wizard keeps Continue off on step 1 and says why; choosing one turns it on", async ({ browser }) => {
  const fake = await startFakeProm();
  const { srv, token: tok } = await boot(["migrate"], ALLOW_LOOPBACK);
  try {
    for (const name of ["prom-a", "prom-b"]) {
      const r = await fetch(srv.url + "/v1/datasources", { method: "POST", headers: { Authorization: "Bearer " + tok, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: JSON.stringify({ name, type: "prometheus", config: { baseUrl: fake.url } }) });
      expect(r.ok, name).toBe(true);
    }
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/migrate");
    await page.getByTestId("new-migration").first().click();
    await page.getByTestId("name").fill("Two sources");
    await page.getByTestId("source-type-prometheus").check();
    await expect(page.getByTestId("next-1")).toBeDisabled();
    await expect(page.getByTestId("source-hint")).toContainText("Choose the source data source");
    await page.getByTestId("source-ds").selectOption({ index: 1 });
    await expect(page.getByTestId("next-1")).toBeEnabled();
    await expect(page.getByTestId("source-hint")).toHaveCount(0);
    await context.close();
  } finally { await srv.stop(); await fake.stop(); }
});

test("X25.20: the token screen of a server without tokens still tells what to use instead", async ({ browser }) => {
  const { srv } = await boot([]);
  try {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/settings");
    await page.getByRole("tab", { name: "API tokens" }).click();
    const box = page.getByTestId("settings-tokens");
    await expect(box).toHaveAttribute("data-unavailable", "true");
    await expect(page.getByTestId("tokens-alternatives")).toContainText("auth.tokens_file");
    await context.close();
  } finally { await srv.stop(); }
});

test("X25.25: Custom is drawn as a button that opens a form, not as a selected segment", async ({ browser }) => {
  const fake = await startFakeTraces();
  const { srv, token: tok } = await boot(["trace"], ALLOW_LOOPBACK);
  try {
    const r = await fetch(srv.url + "/v1/datasources", { method: "POST", headers: { Authorization: "Bearer " + tok, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random() }, body: JSON.stringify({ name: "otel-logs", type: "opensearch", config: { baseUrl: fake.url } }) });
    expect(r.ok).toBe(true);
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/traces");
    const custom = page.getByTestId("range-custom").first();
    await expect(custom).toBeVisible();
    await expect(custom).toHaveAttribute("aria-pressed", "false"); // a preset is active, so Custom is not
    expect(await custom.evaluate((e) => getComputedStyle(e).borderTopStyle)).toBe("dashed");
    await context.close();
  } finally { await srv.stop(); await fake.stop(); }
});
