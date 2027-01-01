// X25.p33-7 (the UI half of G7.2): a dashboard or data source that `nebula provision` manages is marked read only, offers no Edit or Delete, and says where to change it.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installExtension, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";
import { checkA11y } from "../harness/a11y.mjs";

test.use({ allowedErrors: { any: [/\b40[034]\b/, /\b409\b/, /\b42[02]\b/, /\b50[234]\b/, /ERR_CONNECTION|Failed to load resource/] } });
const T = "2026-01-01T00:00:00Z";
let srv, token;
test.beforeAll(async () => {
  srv = await startServer({ env: ALLOW_LOOPBACK, extensions: ["dashboards"] });
  token = (await httpLogin(srv.url, "admin", "acme")).token;
  await installExtension(srv.url, token, "nebula.dashboards", ["datasource:*", "kv", "access:share"]);
  await installCoreExtensions(srv.url, token);
  const call = async (method, path, body, source) => {
    const r = await fetch(srv.url + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": "k" + Math.random(), ...(source ? { "X-Nebula-Source": source } : {}) }, body: body && JSON.stringify(body) });
    const t = await r.text();
    if (!r.ok) throw new Error(`${method} ${path}: ${r.status} ${t}`);
    return t ? JSON.parse(t) : null;
  };
  const doc = (id, name) => ({ id, name, timeRange: { from: "now-1h", to: "now" }, panels: [], variables: [], requires: [], schemaVersion: 2, updatedAt: T });
  await call("PUT", "/v1/ext-storage/nebula.dashboards/tenant/dashboards:managed", { value: doc("managed", "Managed board") }, "provision");
  await call("PUT", "/v1/ext-storage/nebula.dashboards/tenant/dashboards:managed-long", { value: doc("managed-long", "Payments platform overview for the whole organisation") }, "provision");
  await call("PUT", "/v1/ext-storage/nebula.dashboards/tenant/dashboards:plain", { value: doc("plain", "Plain board") });
  await call("POST", "/v1/datasources", { name: "managed-logs", type: "opensearch", config: { baseUrl: "http://127.0.0.1:9" } }, "provision");
  await call("POST", "/v1/datasources", { name: "plain-logs", type: "opensearch", config: { baseUrl: "http://127.0.0.1:9" } });
});
test.afterAll(async () => { await srv?.stop(); });

test("dashboards: a provisioned one is marked, offers no Edit layout or Delete, opens read only and says where to change it", async ({ browser }, testInfo) => {
  const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/dashboards");
  await expect(page.getByTestId("db-open-managed")).toBeVisible();
  await expect(page.getByTestId("db-managed-managed")).toContainText("Read only");
  await expect(page.getByTestId("db-managed-plain")).toHaveCount(0);
  await page.getByTestId("db-menu-managed").click();
  await expect(page.getByRole("menuitem", { name: "Export JSON" })).toBeVisible();
  await expect(page.getByTestId("db-share-managed")).toHaveCount(0);
  await expect(page.getByRole("menuitem", { name: "Edit layout" })).toHaveCount(0);
  await expect(page.getByTestId("db-delete-managed")).toHaveCount(0);
  await page.keyboard.press("Escape");
  // the list may still be settling (the provisioned marks are read after it): open the menu again if a late render closed it
  await expect(async () => {
    await page.keyboard.press("Escape");
    await page.getByTestId("db-menu-plain").click();
    await expect(page.getByRole("menuitem", { name: "Edit layout" })).toBeVisible({ timeout: 2000 });
    await expect(page.getByTestId("db-delete-plain")).toBeVisible({ timeout: 2000 });
  }).toPass({ timeout: 15000 });
  await page.keyboard.press("Escape");
  await checkA11y(page, testInfo);
  // the page: the notice, no Edit button, a copy to make a version of one's own, and ?edit=1 does not open the editor
  await page.goto(srv.url + "/dashboards/managed?edit=1");
  await expect(page.getByTestId("db-provisioned")).toContainText("nebula provision");
  await expect(page.getByTestId("db-copy")).toBeVisible();
  await expect(page.getByTestId("db-share")).toHaveCount(0); // X25.p34-5: managed by the file, not shared from here
  await expect(page.getByRole("button", { name: "Done editing" })).toHaveCount(0);
  await expect(page.getByTestId("db-add-panel")).toHaveCount(0);
  await page.goto(srv.url + "/dashboards/plain");
  await expect(page.getByTestId("dashboard")).toBeVisible();
  await expect(page.getByTestId("db-provisioned")).toHaveCount(0);
  await context.close();
});

test("X25.p34-5: a viewer is told to ask an administrator, not to run nebula provision, and is not offered Share", async ({ browser }) => {
  const { page, context } = await openOn(browser, srv.url, "viewer", "acme", "/dashboards/managed");
  await expect(page.getByTestId("db-provisioned")).toContainText("Ask an administrator");
  await expect(page.getByTestId("db-provisioned")).not.toContainText("nebula provision");
  await expect(page.getByTestId("db-share")).toHaveCount(0);
  await context.close();
});

test("X25.p35-2: at 390 the Read only badge of a provisioned dashboard is whole, not an ellipsis, and nothing scrolls sideways", async ({ browser }) => {
  const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/dashboards");
  await page.setViewportSize({ width: 390, height: 900 });
  const b = page.getByTestId("db-managed-managed-long"); // a long name beside the badge is what squeezed it
  await expect(b).toBeVisible();
  await expect(b).toContainText("Read only");
  const m = await b.locator(".nb-badge").evaluate((e) => ({ clipped: e.scrollWidth > e.clientWidth + 1, right: e.getBoundingClientRect().right, left: e.getBoundingClientRect().left, vw: window.innerWidth, text: e.textContent }));
  expect(m.clipped).toBe(false);
  expect(m.text).toBe("Read only");
  expect(m.left).toBeGreaterThanOrEqual(0);
  expect(m.right).toBeLessThanOrEqual(m.vw);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true);
  await context.close();
});

test("data sources: a provisioned one is marked, offers no Edit, default or Delete, and says where to change it", async ({ browser }, testInfo) => {
  const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/settings/datasources");
  await expect(page.getByTestId("ds-row-managed-logs")).toBeVisible();
  await expect(page.getByTestId("ds-managed-managed-logs")).toContainText("Read only");
  await expect(page.getByTestId("ds-row-managed-logs")).toContainText("nebula provision");
  await expect(page.getByTestId("ds-managed-plain-logs")).toHaveCount(0);
  await page.getByTestId("ds-menu-managed-logs").click();
  await expect(page.getByTestId("ds-copy-managed-logs")).toBeVisible();
  for (const t of ["ds-edit-managed-logs", "ds-delete-managed-logs", "ds-default-managed-logs"]) await expect(page.getByTestId(t)).toHaveCount(0);
  await page.keyboard.press("Escape");
  await page.getByTestId("ds-menu-plain-logs").click();
  await expect(page.getByTestId("ds-edit-plain-logs")).toBeVisible();
  await expect(page.getByTestId("ds-delete-plain-logs")).toBeVisible();
  await page.keyboard.press("Escape");
  await checkA11y(page, testInfo);
  await context.close();
});

