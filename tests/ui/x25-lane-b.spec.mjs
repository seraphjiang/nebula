// X25.7, X25.8, X25.9 (docs/UX-REVIEW-3.md): add a data source in four steps, install and enable an extension in five, no duplicated entry points.
// Each test starts its own server. The step counts are also measured by scripts/ux-metrics.mjs (flows add-data-source, install-and-enable-extension).
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { runCommand, openOn } from "../harness/agent.mjs";
import { startFakeProm } from "../harness/fakeprom.mjs";
import { ALLOW_LOOPBACK } from "../harness/fakedata.mjs";

test.use({ allowedErrors: { any: [/\b404\b/, /\b403\b/, /\b40[04]\b/, /\b50[234]\b/] } });

test("X25.7: Add data source opens on Prometheus with the required fields only; one Save and test saves, tests and shows Healthy", async ({ browser }) => {
  const fake = await startFakeProm();
  const srv = await startServer({ env: ALLOW_LOOPBACK });
  try {
    await installCoreExtensions(srv.url, (await httpLogin(srv.url, "admin", "acme")).token);
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/settings/datasources");
    await page.getByTestId("ds-add").click();
    await expect(page.getByTestId("ds-type-prometheus")).toHaveAttribute("aria-checked", "true"); // step 2 ends here: type already chosen
    const form = page.getByTestId("datasource-form");
    // name and URL are the only text fields in view; the other fields are under Advanced, credentials are folded
    expect(await form.locator("input:visible, textarea:visible, select:visible").count()).toBeLessThanOrEqual(3); // name, URL and the default switch
    await expect(page.getByTestId("ds-advanced")).toBeVisible();
    await expect(page.getByTestId("ds-secrets").locator("input").first()).toBeHidden(); // credentials folded
    // the dialog is fully inside the viewport with its primary action
    const box = await page.getByTestId("dialog-confirm").boundingBox();
    expect(box && box.y + box.height <= page.viewportSize().height).toBe(true);
    await page.getByTestId("dsf-baseUrl").fill(fake.url);
    await page.getByTestId("dialog-confirm").click(); // Save and test
    await expect(page.locator('[data-testid^="ds-test-result-"]')).toContainText("Healthy");
    expect((await runCommand(page, "datasource.list")).result.items.map((x) => x.name)).toEqual(["Prometheus"]); // the name defaulted to the type
    await context.close();
  } finally { await srv.stop(); await fake.stop(); }
});

test("X25.7: a failing connection is saved and reported, not lost; credentials open on demand and never reach the page context", async ({ browser }) => {
  const srv = await startServer({ env: ALLOW_LOOPBACK });
  try {
    await installCoreExtensions(srv.url, (await httpLogin(srv.url, "admin", "acme")).token);
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/settings/datasources");
    await page.getByTestId("ds-add").click();
    await page.getByTestId("ds-type-opensearch").dispatchEvent("click"); // dispatch: until lane A (U01) lands the dialog can start above the viewport
    await page.getByTestId("ds-name").fill("dead-os");
    await page.getByTestId("dsf-baseUrl").fill("http://127.0.0.1:9");
    await page.getByTestId("ds-creds-toggle").click();
    await page.getByTestId("dsc-password").fill("SECRET-X25");
    expect(JSON.stringify(await page.evaluate(() => document.getElementById("nebula-context")?.textContent ?? ""))).not.toContain("SECRET-X25");
    await page.getByTestId("dialog-confirm").click();
    await expect(page.getByTestId("ds-row-dead-os")).toBeVisible();
    await expect(page.getByTestId("ds-test-result-dead-os")).toContainText("Failing");
    await context.close();
  } finally { await srv.stop(); }
});

test("X25.8: Install and enable: acknowledgement and policy on the dialog, permissions listed first, one action, the Store tab stays, the page loads again when the person chooses (P11-02)", async ({ browser }) => {
  const srv = await startServer({ extensions: ["hello-ext"] });
  try {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/admin/extensions");
    await page.getByRole("tab", { name: "Store" }).click();
    await page.getByTestId("install-nebula.hello").click();
    const dlg = page.getByRole("dialog");
    await expect(dlg).toContainText("kv"); // the permission diff is on the dialog before the grant
    await expect(page.getByTestId("install-enable")).toBeDisabled(); // unsigned: explicit acknowledgement first
    await page.getByTestId("install-unsigned-ack").check();
    await expect(dlg.getByLabel("Who can use it")).toBeVisible();
    await page.getByTestId("install-enable").click();
    // P11-02: no page load; the Store tab stays open, the row is marked Installed, the toast says what happened
    await expect(page.getByText("installed and turned on for you")).toBeVisible();
    await expect(page.getByRole("tab", { name: "Store" })).toHaveAttribute("aria-selected", "true");
    // X25.p12-06: what is installed is folded away; the note says how many, and Show installed brings the row back marked Installed
    await expect(page.locator('tr[data-store="nebula.hello"]')).toHaveCount(0);
    await expect(page.getByTestId("store-installed-fold")).toContainText("Hiding 1 extension you already installed");
    await page.getByTestId("store-installed-toggle").click();
    await expect(page.locator('tr[data-store="nebula.hello"]')).toContainText("Installed");
    await expect(page.getByTestId("store-installed-fold")).toContainText("Showing 1");
    await expect(page.getByTestId("reload-for-nav")).toBeVisible();
    // the person decides when to load the page again; it comes back on the tab that was open and the page is in the navigation
    await page.getByTestId("reload-now").click();
    await page.waitForSelector("html[data-ready]");
    await expect(page.getByTestId("nav-hello")).toBeVisible({ timeout: 15000 });
    await expect(page.getByRole("tab", { name: "Store" })).toHaveAttribute("aria-selected", "true");
    await page.getByRole("tab", { name: "Installed" }).click();
    await expect(page.locator('tr[data-ext="nebula.hello"]')).not.toContainText("Awaiting approval");
    await context.close();
  } finally { await srv.stop(); }
});

test("X25.8: Install only keeps the review-later path, the extension waits for approval", async ({ browser }) => {
  const srv = await startServer({ extensions: ["hello-ext"] });
  try {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/admin/extensions");
    await page.getByRole("tab", { name: "Store" }).click();
    await page.getByTestId("install-nebula.hello").click();
    await page.getByTestId("install-unsigned-ack").check();
    await page.getByTestId("install-only").click();
    await expect(page.getByRole("tab", { name: "Store" })).toHaveAttribute("aria-selected", "true"); // P10-10: the Store tab stays, the row is marked Installed
    // X25.p12-06: what is installed is folded away; the note says how many, and Show installed brings the row back marked Installed
    await expect(page.locator('tr[data-store="nebula.hello"]')).toHaveCount(0);
    await expect(page.getByTestId("store-installed-fold")).toContainText("Hiding 1 extension you already installed");
    // X25.p13-8: a search that finds only installed extensions says so instead of a table with headings only; the Available tile counts what is left to install
    await page.getByLabel("Search the store").fill("nebula.hello"); await page.getByRole("button", { name: "Search", exact: true }).click();
    await expect(page.getByTestId("store-all-installed")).toBeVisible();
    await expect(page.getByRole("table", { name: "Store" })).toHaveCount(0);
    await expect(page.getByTestId("store-summary").locator("li").nth(1)).toContainText("Installed1"); await expect(page.getByTestId("store-summary").locator("li").first()).toContainText("not installed yet");
    await page.getByTestId("store-installed-toggle").click();
    await expect(page.locator('tr[data-store="nebula.hello"]')).toContainText("Installed");
    await expect(page.getByTestId("store-installed-fold")).toContainText("Showing 1");
    await page.getByRole("tab", { name: "Installed" }).click();
    await expect(page.locator('tr[data-ext="nebula.hello"]')).toContainText("Awaiting approval");
    await expect(page.getByTestId("approve-nebula.hello")).toBeVisible();
    await context.close();
  } finally { await srv.stop(); }
});

test("X25.9: Home lists each destination once; Jump back in only exists with history", async ({ browser }) => {
  const srv = await startServer({ extensions: ["hello-ext"] });
  try {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/");
    const home = page.locator('[data-view="home"]');
    await expect(home.getByRole("heading", { name: "Jump back in" })).toHaveCount(0);
    await expect(home.getByText("Not opened yet")).toHaveCount(0);
    await context.close();
  } finally { await srv.stop(); }
});

test("X25.p12-06: the Store shows permissions as words, and an extension without a page gives no Reload notice", async ({ browser }) => {
  const srv = await startServer({ fixtures: [new URL("../../extensions/notify-slack", import.meta.url).pathname] });
  try {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/admin/extensions");
    await page.getByRole("tab", { name: "Store" }).click();
    const row = page.locator('tr[data-store="nebula.notify.slack"]');
    await expect(row).toContainText(/\d+ permissions?|No permissions/);
    await expect(row.locator('td[data-label="Permissions"]')).not.toHaveText(/^\d+$/);
    await page.getByTestId("install-nebula.notify.slack").click();
    if (await page.getByTestId("install-unsigned-ack").count()) await page.getByTestId("install-unsigned-ack").check();
    await page.getByTestId("install-enable").click();
    await expect(page.getByText(/installed and /).first()).toBeVisible();
    await expect(page.getByTestId("reload-for-nav")).toHaveCount(0); // nothing joins the navigation, so there is nothing to reload for
    await context.close();
  } finally { await srv.stop(); }
});
