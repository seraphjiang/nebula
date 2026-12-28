// X25.5 / X25.6 (docs/UX-REVIEW-3.md U01-U03): dialogs live at viewport level (inside it, scrim over the whole window, Add always visible)
// and toasts never cover the main action column.
import { test, expect } from "../harness/fixtures.mjs";
import { startServer, installCoreExtensions } from "../harness/server.mjs";
import { httpLogin } from "../harness/auth.mjs";
import { openOn } from "../harness/agent.mjs";

test.use({ allowedErrors: { any: [/\b404\b/, /\b403\b/] } });
const ready = async (page) => { await page.waitForSelector("html[data-ready]"); await page.locator(".nb-route-loading").waitFor({ state: "detached" }); };
const inside = async (page, loc) => {
  const b = await loc.boundingBox();
  const vp = page.viewportSize();
  expect(b, "dialog has a box").toBeTruthy();
  expect(b.y, "top inside viewport").toBeGreaterThanOrEqual(0);
  expect(b.x, "left inside viewport").toBeGreaterThanOrEqual(0);
  expect(b.y + b.height, "bottom inside viewport").toBeLessThanOrEqual(vp.height + 0.5);
  expect(b.x + b.width, "right inside viewport").toBeLessThanOrEqual(vp.width + 0.5);
};

for (const width of [1440, 390]) {
  test(`dialogs from extension pages sit inside the viewport at ${width}px (add data source, approve install)`, async ({ browser }) => {
    const srv = await startServer({ extensions: ["hello-ext"] });
    try {
      await installCoreExtensions(srv.url, (await httpLogin(srv.url, "admin", "acme")).token);
      const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/settings/datasources");
      await page.setViewportSize({ width, height: width === 390 ? 844 : 720 });
      await ready(page);
      await page.getByTestId("ds-add").click();
      const dlg = page.getByRole("dialog");
      await expect(dlg).toBeVisible();
      await inside(page, dlg);
      const add = dlg.getByTestId("dialog-confirm"); // Save and test
      await expect(add).toBeVisible();
      await inside(page, add);
      const ov = await page.getByTestId("overlay").boundingBox();
      expect(ov).toMatchObject({ x: 0, y: 0, width, height: page.viewportSize().height }); // the scrim covers the whole window
      // the scrim is above the top bar and navigation too: the element at the top-left corner and at the top bar is the overlay
      const top = await page.evaluate(() => { const e = document.elementFromPoint(300, 10); return e?.getAttribute?.("data-testid") ?? e?.className ?? ""; });
      expect(top, "the top bar is under the scrim").not.toMatch(/topbar/);
      await page.keyboard.press("Escape");
      await expect(dlg).toHaveCount(0);

      await page.goto(srv.url + "/admin/extensions"); await ready(page);
      await page.getByRole("tab", { name: "Store" }).click();
      await page.getByTestId("install-nebula.hello").click();
      await inside(page, page.getByRole("dialog"));
      await page.getByTestId("install-unsigned-ack").check();
      await page.getByTestId("install-only").click();
      await page.getByRole("tab", { name: "Installed" }).click(); // the Store tab stays after an install (P10-10); approving is on Installed
      await page.getByTestId("approve-nebula.hello").click();
      const ap = page.getByRole("dialog");
      await expect(ap).toBeVisible();
      await inside(page, ap);
      await inside(page, ap.getByRole("button", { name: "Approve and grant" }));
      await context.close();
    } finally { await srv.stop(); }
  });
}

test("a row action is clickable right after a toast (install, then Review and approve)", async ({ browser }) => {
  const srv = await startServer({ extensions: ["hello-ext"] });
  try {
    const { page, context } = await openOn(browser, srv.url, "admin", "acme", "/admin/extensions");
    await page.setViewportSize({ width: 1440, height: 900 });
    await ready(page);
    await page.getByRole("tab", { name: "Store" }).click();
    await page.getByTestId("install-nebula.hello").click();
    await page.getByTestId("install-unsigned-ack").check();
    await page.getByTestId("install-only").click();
    await page.getByRole("tab", { name: "Installed" }).click(); // the Store tab stays after an install (P10-10); approving is on Installed
    const approve = page.getByTestId("approve-nebula.hello");
    await expect(approve).toBeVisible();
    // no timeout waiting: the click must land (Playwright's actionability check fails if another element receives the pointer)
    await approve.click({ timeout: 800 });
    await expect(page.getByRole("dialog")).toBeVisible();
    // the toast region lets pointer events through outside its own boxes
    expect(await page.evaluate(() => getComputedStyle(document.querySelector(".nb-toasts")).pointerEvents)).toBe("none");
    await context.close();
  } finally { await srv.stop(); }
});
